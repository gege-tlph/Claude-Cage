package containerenv

import (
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
	// On Ubuntu the host's fusermount3 policy can also apply to a setuid
	// helper inside a rootless container. Never edit the host's policy.
	const policy = "/etc/apparmor.d/fusermount3"
	if _, err := os.Stat(policy); err != nil {
		return m
	}
	if _, err := os.Lstat("/etc/apparmor.d/disable/fusermount3"); err == nil {
		return m
	}
	enabled, err := os.ReadFile("/sys/module/apparmor/parameters/enabled")
	m.direct = err == nil && strings.TrimSpace(string(enabled)) == "Y"
	return m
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
