package workbench

import (
	"archive/tar"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// writeReleaseArchive writes a release as a vendor ships it: its files in
// one folder, the program executable.
func writeReleaseArchive(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := tar.NewWriter(f)
	if err := w.WriteHeader(&tar.Header{Name: "App-linux/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := w.WriteHeader(&tar.Header{Name: "App-linux/" + name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// 修复 of an archive application whose release is the one in use: the copy
// is unpacked and checked beside it, and current turns to it only then. A
// copy without the program, or a run stopped before current turns, leaves
// the release in use and current as they were.
func TestDesktopAppArchiveRepairKeepsTheReleaseInUse(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	// GNU find and tar, as in the environment.
	if out, err := exec.Command(bash, "-c", "find . -maxdepth 0 -printf '' && tar --version").CombinedOutput(); err != nil || !strings.Contains(string(out), "GNU tar") {
		t.Skipf("GNU find and tar not available: %v %s", err, out)
	}
	stubs := t.TempDir()
	commands := map[string]string{
		// Root's steps as the test's user; ownership stays the user's.
		"sudo": "#!/bin/sh\ncase \"$1\" in chown) exit 0;; esac\nexec \"$@\"\n",
		// A run stopped just before current turns.
		"ln": "#!/bin/sh\n[ -z \"$TEST_LN_FAIL\" ] || exit 1\nexec /bin/ln \"$@\"\n",
	}
	// Git Bash on Windows copies where ln -s would link: current is a file
	// holding the link's text there.
	emulated := runtime.GOOS == "windows"
	if emulated {
		commands["ln"] = "#!/bin/bash\n[ -z \"$TEST_LN_FAIL\" ] || exit 1\n[ \"$1\" = -sfn ] || exit 2\nprintf '%s' \"$2\" > \"$3\"\n"
		commands["readlink"] = "#!/bin/bash\n[ -f \"$1\" ] || exit 1\ncat \"$1\"\n"
	}
	for name, body := range commands {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	work := t.TempDir()
	root := filepath.Join(work, "opt", "app")
	// The stubs go first inside bash too: Git for Windows' bin\bash.exe
	// launcher puts /usr/bin ahead of the PATH it was given, where the real
	// ln would copy the release instead of the stub's link text.
	driver := "set -euo pipefail\nstop_with() { printf '%s\\n' \"$1\" >&2; exit 1; }\n" + linuxAppPlace +
		"root=$1 archive=$2 stubs=$4\nif command -v cygpath >/dev/null; then root=$(cygpath -u \"$root\"); archive=$(cygpath -u \"$archive\"); stubs=$(cygpath -u \"$stubs\"); fi\n" +
		"PATH=$stubs:$PATH\nplace_release \"$root\" \"$archive\" \"$3\" bin/run\n"
	place := func(version string, files map[string]string, env ...string) (string, error) {
		t.Helper()
		archive := filepath.Join(work, "app.tar")
		writeReleaseArchive(t, archive, files)
		cmd := exec.Command(bash, "-c", driver, "place", root, archive, version, stubs)
		cmd.Env = append(append(os.Environ(), "PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH")), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	release := func(marker string) map[string]string {
		return map[string]string{"bin/run": "#!/bin/sh\necho " + marker + "\n"}
	}
	current := func() string {
		t.Helper()
		path := filepath.Join(root, "current")
		var link string
		if emulated {
			b, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			link = string(b)
		} else if link, err = os.Readlink(path); err != nil {
			t.Fatal(err)
		}
		return link
	}
	program := func(folder string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(folder), "bin", "run"))
		if err != nil {
			t.Fatalf("%s: %v", folder, err)
		}
		return strings.TrimSpace(strings.TrimPrefix(string(b), "#!/bin/sh\necho "))
	}
	releases := func() string {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(root, "releases"))
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return strings.Join(names, ",")
	}
	step := func(name, version string, files map[string]string, wantCurrent, wantProgram, wantReleases string, env ...string) string {
		t.Helper()
		out, err := place(version, files, env...)
		if wantCurrent == "" {
			if err == nil {
				t.Fatalf("%s: placed\n%s", name, out)
			}
		} else if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if got := current(); wantCurrent != "" && got != wantCurrent {
			t.Fatalf("%s: current %s, want %s", name, got, wantCurrent)
		}
		if got := program(current()); got != wantProgram {
			t.Fatalf("%s: current runs %s, want %s", name, got, wantProgram)
		}
		if got := releases(); got != wantReleases {
			t.Fatalf("%s: releases %s, want %s", name, got, wantReleases)
		}
		return out
	}

	step("install", "1.0", release("first"), "releases/1.0", "first", "1.0")
	// The same version again goes beside the one in use, which goes once
	// current has turned.
	step("repair", "1.0", release("second"), "releases/1.0@r", "second", "1.0@r")
	out := step("repair without the program", "1.0", map[string]string{"bin/other": "x"}, "", "second", "1.0@r")
	if !strings.Contains(out, "desktop-app-program-missing") {
		t.Fatalf("no marker:\n%s", out)
	}
	if current() != "releases/1.0@r" {
		t.Fatal("current moved off the release kept")
	}
	step("repair again", "1.0", release("third"), "releases/1.0", "third", "1.0")
	// Another version keeps the one before it to return to.
	step("update", "2.0", release("fourth"), "releases/2.0", "fourth", "1.0,2.0")
	// Stopped before current turns: the release in use and current are as
	// they were, beside the checked copy; the next run puts it right.
	if _, err := place("2.0", release("fifth"), "TEST_LN_FAIL=1"); err == nil {
		t.Fatal("the stopped run went through")
	}
	if current() != "releases/2.0" || program("releases/2.0") != "fourth" {
		t.Fatalf("a stopped repair changed the release in use: %s runs %s", current(), program(current()))
	}
	if err := os.MkdirAll(filepath.Join(root, "releases", ".incoming", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	step("repair after the stop", "2.0", release("sixth"), "releases/2.0@r", "sixth", "2.0@r")
}

// The install refuses an application that is opening, running or closing,
// and one whose opening the guest is still running, each by name.
func TestDesktopAppInstallNamesTheUnitState(t *testing.T) {
	for _, tc := range []struct{ output, reason, next string }{
		{"desktop-app-opening\n", "原因是应用仍在打开（等待 60 秒未结束）", "关闭应用后重试"},
		{"desktop-app-running state=activating\n", "原因是应用正在打开", "关闭应用后重试"},
		{"desktop-app-running state=deactivating\n", "原因是应用正在关闭", "等关闭结束后重试"},
		{"desktop-app-running state=active\n", "原因是应用正在运行", "关闭应用后重试"},
	} {
		f := desktopAppScriptFailure("重新安装 A", errors.New("exit status 1"), tc.output)
		if f == nil || f.Reason != tc.reason || f.Next != tc.next {
			t.Fatalf("%q: %+v", tc.output, f)
		}
	}
	for _, want := range []string{`exec 9>"$lock_dir/launch.lock"`, "flock -w 60 9 || stop_with desktop-app-opening", `stop_with "desktop-app-running state=$state"`} {
		if !strings.Contains(linuxAppInstall, want) {
			t.Fatalf("the install lacks %q", want)
		}
	}
}
