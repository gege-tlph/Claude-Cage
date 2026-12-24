package containerenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
)

func TestMountPropagationDistinguishesPrivateAndIsolatedSharedRoot(t *testing.T) {
	host := "24 1 8:1 / / rw,relatime shared:1 - ext4 /dev/root rw\n"
	private := "755 705 0:65 / / rw,relatime - overlay overlay rw\n"
	state, err := rootMountPropagation(private, host)
	if err != nil || state.SharedGroup != 0 {
		t.Fatalf("private root: %+v %v", state, err)
	}
	shared := "755 705 0:65 / / rw,relatime shared:457 - overlay overlay rw\n"
	state, err = rootMountPropagation(shared, host)
	if err != nil || state.SharedGroup != 457 || !state.DetachedFromHost {
		t.Fatalf("isolated root: %+v %v", state, err)
	}
	for _, unsafe := range []string{
		"755 705 0:65 / / rw,relatime shared:457 master:1 - overlay overlay rw\n",
		"755 705 0:65 / / rw,relatime shared:1 - overlay overlay rw\n",
		"755 705 0:65 / / rw,relatime shared:broken - overlay overlay rw\n",
	} {
		if _, err := rootMountPropagation(unsafe, host); err == nil {
			t.Fatalf("accepted unsafe propagation: %s", unsafe)
		}
	}
}

func TestDirectShareRequiresAnEnabledHostFusePolicy(t *testing.T) {
	const kernel = "sys/module/apparmor/parameters/enabled"
	host := fstest.MapFS{kernel: {Data: []byte("Y\n")}}
	if hasFusePolicy(host) {
		t.Fatal("no fusermount3 policy installed")
	}
	host["etc/apparmor.d/fusermount3"] = &fstest.MapFile{}
	if !hasFusePolicy(host) {
		t.Fatal("Ubuntu FUSE policy missed")
	}
	for _, mode := range []string{"disable", "force-complain"} {
		marker := "etc/apparmor.d/" + mode + "/fusermount3"
		host[marker] = &fstest.MapFile{}
		if hasFusePolicy(host) {
			t.Fatalf("policy is in %s mode", mode)
		}
		delete(host, marker)
	}
	host[kernel].Data = []byte("N\n")
	if hasFusePolicy(host) {
		t.Fatal("AppArmor disabled")
	}
}

func TestShareMountLaunchesSSHFSWithUnprivilegedOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the mount runs in a Linux guest")
	}
	bin := t.TempDir()
	for name, script := range map[string]string{
		"id":    `case "$1" in -un) echo "$OWNER";; -u|-g) echo 1000;; *) exit 1;; esac`,
		"sshfs": `printf '%s\n' sshfs "$@"`,
		"sudo":  `printf '%s\n' sudo "$@"`,
	} {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	source, target := "/host/it's a #project $(echo bad)", "/home/work/项目 ' $HOME"
	options := "slave,allow_other,cache=no,nodev,nosuid,uid=1000,gid=1000,entry_timeout=20"
	run := func(m ShareMount, owner string) ([]string, error) {
		cmd := exec.Command("/bin/sh", "-c", m.Command(source, options))
		cmd.Env = []string{"PATH=" + bin, "OWNER=" + owner}
		out, err := cmd.CombinedOutput()
		return strings.Split(strings.TrimSuffix(string(out), "\n"), "\n"), err
	}
	ordinary := NewShareMount(t.TempDir(), target)
	want := []string{"sshfs", ":" + source, target, "-o", options}
	if got, err := run(ordinary, "dev"); err != nil || !slices.Equal(got, want) {
		t.Fatalf("ordinary guest %q, err=%v", got, err)
	}
	direct := ShareMount{target: target, direct: true}
	want = []string{"sudo", "-n", "/usr/bin/setpriv", "--clear-groups", "/sbin/mount.fuse3", ":" + source, target, "-t", "sshfs", "-o", options + ",setuid=dev,drop_privileges"}
	if got, err := run(direct, "dev"); err != nil || !slices.Equal(got, want) {
		t.Fatalf("direct mount %q, err=%v", got, err)
	}
	for _, bad := range []string{"", "root", "dev,setuid=root"} {
		if got, err := run(direct, bad); err == nil || got[0] == "sudo" {
			t.Fatalf("unsafe owner %q reached mount: %q", bad, got)
		}
	}
}

// While a share is up, the directory under its mount goes to root, so that
// nothing can be written there once the share ends. Neither the mount nor a
// directory that belongs to another share is touched.
func TestSealTakesOnlyTheDirectoryUnderTheMount(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("sh is unavailable")
	}
	target := "/c/work/it's a #项目 $(echo bad)"
	for name, tt := range map[string]struct {
		device  string // of the directory under the mount; none can be read when empty
		unshare string
		umount  string
		want    []string
	}{
		"own disk":              {device: "1", want: []string{"unshare -m", "umount -l -- " + target, "chown 0:0 -- " + target}},
		"share already ended":   {device: "1", umount: "exit 32", want: []string{"unshare -m", "umount -l -- " + target, "chown 0:0 -- " + target}},
		"inside another share":  {device: "7", want: []string{"unshare -m", "umount -l -- " + target}},
		"dead mount below":      {want: []string{"unshare -m", "umount -l -- " + target}},
		"namespace not allowed": {device: "1", unshare: "echo denied >&2; exit 1", want: []string{"unshare -m"}},
	} {
		t.Run(name, func(t *testing.T) {
			bin := t.TempDir()
			log := filepath.ToSlash(filepath.Join(bin, "calls"))
			for tool, script := range map[string]string{
				"sudo":    `[ "$1" = -n ] && shift; exec "$@"`,
				"unshare": `echo "unshare $1" >>"$LOG"; ` + tt.unshare + "\nshift; exec \"$@\"",
				"umount":  `echo "umount $*" >>"$LOG"; ` + tt.umount,
				"stat":    `case "$*" in "-c %d /") echo 1;; *) [ -n "$DEVICE" ] || { echo "not connected" >&2; exit 1; }; echo "$DEVICE";; esac`,
				"chown":   `echo "chown $*" >>"$LOG"`,
			} {
				if err := os.WriteFile(filepath.Join(bin, tool), []byte("#!/bin/sh\n"+script+"\n"), 0700); err != nil {
					t.Fatal(err)
				}
			}
			// PATH is set by the script: a POSIX shell on Windows has its own spelling of it.
			cmd := exec.Command(sh, "-c", `PATH="$(cd "$BIN" && pwd):$PATH"; export PATH; `+ShareMount{target: target}.Seal())
			cmd.Env = append(os.Environ(), "BIN="+filepath.ToSlash(bin), "LOG="+log, "DEVICE="+tt.device)
			if out, _ := cmd.CombinedOutput(); len(out) != 0 {
				t.Errorf("the script writes %q", out)
			}
			calls, err := os.ReadFile(log)
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Split(strings.TrimSpace(string(calls)), "\n"); !slices.Equal(got, tt.want) {
				t.Errorf("calls %q, want %q", got, tt.want)
			}
		})
	}
}

// The same with the real tools, and another file system in place of the share.
// It needs a user who may use sudo, so it runs in CI only.
func TestSealedDirectoryRefusesFilesUntilPrepared(t *testing.T) {
	if runtime.GOOS != "linux" || os.Getenv("CI") == "" || os.Getuid() == 0 || exec.Command("sudo", "-n", "unshare", "-m", "true").Run() != nil {
		t.Skip("needs CI on Linux with a user who may use sudo")
	}
	parent := t.TempDir()
	if devices, err := exec.Command("stat", "-c", "%d", "--", parent, "/").Output(); err != nil {
		t.Fatal(err)
	} else if ids := strings.Fields(string(devices)); len(ids) != 2 || ids[0] != ids[1] {
		t.Skip("the temporary directory is not on the disk of the root directory")
	}
	target := filepath.Join(parent, "项目 ' $HOME")
	mount := NewShareMount(t.TempDir(), target)
	run := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s %q: %v: %s", name, args, err, out)
		}
	}
	t.Cleanup(func() {
		_ = exec.Command("sudo", "-n", "umount", "-l", "--", target).Run()
		_ = exec.Command("sudo", "-n", "rm", "-rf", "--one-file-system", "--", target).Run()
	})
	file := filepath.Join(target, "file")
	for range 2 {
		run("/bin/sh", "-c", mount.Prepare())
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatalf("a prepared directory: %v", err)
		}
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		run("sudo", "-n", "mount", "-t", "tmpfs", "-o", "mode=0777", "tmpfs", target)
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
		run("/bin/sh", "-c", mount.Seal())
		run("mountpoint", "-q", "--", target)
		if _, err := os.Stat(file); err != nil {
			t.Fatalf("sealing changed the mount: %v", err)
		}
		run("sudo", "-n", "umount", "--", target)
		if err := os.WriteFile(file, nil, 0600); !os.IsPermission(err) {
			t.Fatalf("writing after the share ended: %v", err)
		}
	}
}
