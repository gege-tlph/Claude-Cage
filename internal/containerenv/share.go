package containerenv

import (
	"io/fs"
	"os"
	"runtime"
	"strings"

	"al.essio.dev/pkg/shellescape"
)

const ShareOptions = "slave,allow_other,cache=no,nodev,nosuid"

// ShareMount uses the same guest mount and cleanup rules for the initial
// transfer folder and any additional project opened through the workbench.
type ShareMount struct {
	target string
	direct bool
}

func NewShareMount(profile, target string) ShareMount {
	m := ShareMount{target: target}
	if runtime.GOOS != "linux" || !Configured(profile) {
		return m
	}
	m.direct = hasFusePolicy(os.DirFS("/"))
	return m
}

// hasFusePolicy reads the host from its root: AppArmor is on and its
// fusermount3 policy is installed and enforced, not disabled or in
// force-complain mode.
func hasFusePolicy(host fs.FS) bool {
	// On Ubuntu the host's fusermount3 policy can also apply to a setuid
	// helper inside a rootless container. Never edit the host's policy.
	if _, err := fs.Stat(host, "etc/apparmor.d/fusermount3"); err != nil {
		return false
	}
	for _, mode := range []string{"disable", "force-complain"} {
		if _, err := fs.Lstat(host, "etc/apparmor.d/"+mode+"/fusermount3"); err == nil {
			return false
		}
	}
	enabled, err := fs.ReadFile(host, "sys/module/apparmor/parameters/enabled")
	return err == nil && strings.TrimSpace(string(enabled)) == "Y"
}

// A disconnected FUSE mount can make stat fail with ENOTCONN. Read
// mountinfo without canonicalizing, then verify a failed detach before
// creating the directory. Print the guest owner for the SFTP server.
func (m ShareMount) Prepare() string {
	q := shellescape.Quote(m.target)
	mounted := "findmnt -rn --nocanonicalize --mountpoint " + q + " >/dev/null 2>&1"
	detach := "sudo -n umount -l -- " + q + " 2>/dev/null"
	if !m.direct {
		detach = "fusermount3 -uz " + q + " 2>/dev/null || " + detach
	}
	return "if " + mounted + " || mountpoint -q -- " + q + " 2>/dev/null; then " +
		detach + " || ! " + mounted + "; fi && sudo mkdir -p -- " + q +
		" && sudo chown \"$(id -u):$(id -g)\" -- " + q + " && id -u && id -g"
}

// Seal gives the directory under the mount to root while the share is up. The
// guest removes the mount when the share ends, and programs still running
// there would otherwise go on writing into that directory, on the VM's own
// disk, where the next mount hides what they wrote. Prepare gives it back.
//
// The mount is taken off in a mount namespace that ends with the script, so
// the share itself is not touched. A directory that is not on the VM's own
// disk belongs to another share, and to the host. The mode stays, as the
// mount of another project can be below.
func (m ShareMount) Seal() string {
	return "sudo -n unshare -m /bin/sh -c " + shellescape.Quote(`umount -l -- "$1"; `+
		`[ "$(stat -c %d -- "$1")" = "$(stat -c %d /)" ] && chown 0:0 -- "$1"`) +
		" sh " + shellescape.Quote(m.target) + " >/dev/null 2>&1"
}

// Command accepts the trusted SSHFS options built by the controller. Paths
// are independent, quoted arguments, never part of the option list.
func (m ShareMount) Command(source, options string) string {
	paths := shellescape.Quote(":"+source) + " " + shellescape.Quote(m.target)
	if !m.direct {
		return "exec sshfs " + paths + " -o " + options
	}
	// mount.fuse3 opens /dev/fuse and passes its descriptor to sshfs after
	// switching user and dropping all capabilities. It leaves supplementary
	// groups intact, so clear sudo's groups before invoking it.
	return `[ "$(id -u)" -gt 0 ] && owner=$(id -un) || exit 1; case "$owner" in ''|root|*[!A-Za-z0-9_.-]*) exit 1;; esac; ` +
		`exec sudo -n /usr/bin/setpriv --clear-groups /sbin/mount.fuse3 ` + paths +
		" -t sshfs -o " + options + `,setuid="$owner",drop_privileges`
}
