package workbench

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/offlinepack"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

//go:embed display-packages.sh
var displayPackagesScript string

const (
	// displayPackagesRoot is the copy's place in the guest;
	// gpu-display-setup.sh installs from it and removes it.
	displayPackagesRoot = "/var/cache/display-packages"
	// displayPackagesLimit bounds the copy: past it the start goes on and
	// downloads the packages.
	displayPackagesLimit = 3 * time.Minute
)

// findFullPackage is the full package's data beside this program, nil without
// it. Tests replace it.
var findFullPackage = func() (string, *offlinepack.Manifest, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	return offlinepack.Find(exe, version.Version, runtime.GOARCH)
}

// copyDisplayPackages gives an environment made by an earlier version the
// display's packages from the full package, so that its start does not
// download them (gpu-display-setup.sh). Without a full package, a display
// device or a missing package nothing is copied. A failure stops nothing:
// the start downloads the packages, as with the normal package.
func copyDisplayPackages(ctx context.Context, s *Server, stdout io.Writer) {
	if containerenv.Configured(s.profile) {
		return
	}
	dir, m, err := findFullPackage()
	if err == nil && m == nil {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, displayPackagesLimit)
	defer cancel()
	copied := false
	if err == nil {
		copied, err = displayPackagesInto(ctx, s, dir, m, stdout)
	}
	if err == nil {
		return
	}
	diagnostics.Log("warn", "display", "the full package's display packages were not copied: "+err.Error())
	if copied {
		cleanup, finish := context.WithTimeout(context.WithoutCancel(ctx), 20*time.Second)
		defer finish()
		_, _ = displayPackagesRun(cleanup, s, "sudo rm -rf "+displayPackagesRoot, nil)
	}
}

// displayPackagesInto reports whether it wrote to the guest.
func displayPackagesInto(ctx context.Context, s *Server, dir string, m *offlinepack.Manifest, stdout io.Writer) (bool, error) {
	out, err := displayPackagesRun(ctx, s, "step=missing\n"+displayPackagesScript, nil)
	if err != nil || len(displayPackagesNames(out, "CAGE_DISPLAY_MISSING")) == 0 {
		return false, err
	}
	const archives = "apt/archives/"
	indexes := m.Subset(func(p string) bool { return strings.HasPrefix(p, "apt/") && !strings.HasPrefix(p, archives) })
	unpack := "sudo tar -x --no-same-owner -C " + displayPackagesRoot
	if err = displayPackagesSend(ctx, s, "set -e; umask 022; sudo rm -rf "+displayPackagesRoot+"; sudo install -d -m 0755 "+displayPackagesRoot+"; "+unpack, dir, indexes); err != nil {
		return true, err
	}
	if out, err = displayPackagesRun(ctx, s, "step=select\n"+displayPackagesScript, nil); err != nil {
		return true, err
	}
	wanted := map[string]bool{}
	for _, name := range displayPackagesNames(out, "CAGE_DISPLAY_DEB") {
		wanted[archives+name] = true
	}
	debs := m.Subset(func(p string) bool { return wanted[p] })
	if len(debs.Files) == 0 {
		return true, errors.New("the full package has none of the missing packages")
	}
	if absent := len(wanted) - len(debs.Files); absent > 0 {
		// APT then refuses the installation from the copy, and the online one
		// takes the archives that are there.
		diagnostics.Log("warn", "display", fmt.Sprintf("the full package lacks %d of %d display packages", absent, len(wanted)))
	}
	if stdout != nil {
		_, _ = fmt.Fprintf(stdout, "Copying the display packages from the full package: %d files, %d MB\n", len(debs.Files), debs.TotalBytes()/1_000_000)
	}
	return true, displayPackagesSend(ctx, s, "set -e; umask 022; "+unpack+"; sudo touch "+displayPackagesRoot+"/ready", dir, debs)
}

// displayPackagesNames are the words after marker in the guest's lines.
func displayPackagesNames(out []byte, marker string) []string {
	var names []string
	for _, line := range strings.Split(string(out), "\n") {
		if fields := strings.Fields(line); len(fields) > 1 && fields[0] == marker {
			names = append(names, fields[1:]...)
		}
	}
	return names
}

// displayPackagesSend checks the files of m against it and streams them to
// command as a tar archive.
func displayPackagesSend(ctx context.Context, s *Server, command, dir string, m *offlinepack.Manifest) error {
	if err := offlinepack.Verify(dir, m, nil); err != nil {
		return err
	}
	pr, pw := io.Pipe()
	streamed := make(chan error, 1)
	go func() {
		err := offlinepack.WriteTar(pw, dir, m, nil)
		pw.CloseWithError(err)
		streamed <- err
	}()
	_, err := displayPackagesRun(ctx, s, command, pr)
	// A guest that ended early leaves the writer blocked: release it.
	pr.CloseWithError(io.ErrClosedPipe)
	if serr := <-streamed; err == nil && serr != nil {
		err = serr
	}
	return err
}

// displayPackagesRun runs script in the guest: from standard input, or as the
// command when input is what it reads.
func displayPackagesRun(ctx context.Context, s *Server, script string, input io.Reader) ([]byte, error) {
	command := script
	if input == nil {
		command, input = "exec /bin/bash -s", strings.NewReader(script)
	}
	cmd := maintenanceSSH(s, ctx, "-T", s.sshTarget(), "--", inGuestBash(command))
	var out, errs bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = input, &out, &errs
	err := cmd.Run()
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if lines := strings.TrimSpace(errs.String()); lines != "" {
			err = fmt.Errorf("%w: %s", err, lines[max(0, len(lines)-400):])
		}
	}
	return out.Bytes(), err
}
