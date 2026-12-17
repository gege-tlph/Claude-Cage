package workbench

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// #1808: after apt-bootstrap.sh retried an interrupted download, only the
// last attempt's output explains the failure. An earlier eof must not make
// a disk-full failure read as a dropped connection.
func TestAPTFailureReadsOnlyTheLastAttempt(t *testing.T) {
	log := "E: Failed to fetch https://deb.debian.org/apt.deb  OpenSSL error: error:0A000126:SSL routines::unexpected eof while reading\n" +
		"E: Unable to fetch some archives, maybe run apt-get update or try with --fix-missing?\n" +
		"APT_RETRY interrupted download\n" +
		"E: Write error (28: No space left on device)\n" +
		"APT_FAILED exit=100 command=apt-get install -y --only-upgrade --no-install-recommends apt libapt-pkg7.0\n"
	ev := parseAPTFailure(log)
	if ev == nil || len(ev.tail) != 1 || !strings.Contains(ev.tail[0], "No space left") {
		t.Fatalf("tail = %+v", ev)
	}
	if err := packageInstallFailure("安装或更新环境软件", errors.New("exit status 100"), log); err == nil || !strings.Contains(err.Error(), "磁盘空间不足") || strings.Contains(err.Error(), "unexpected eof") {
		t.Fatalf("maintenance: %v", err)
	}
	if f := installFailure("安装 Linux 基础软件包", errors.New("exit status 100"), log, failureFacts{}); f == nil || !strings.Contains(f.Reason, "磁盘空间不足") {
		t.Fatalf("install: %+v", f)
	}
	// An older environment's bootstrap reports the dropped download itself.
	old := "E: Failed to fetch https://deb.debian.org/apt.deb  unexpected eof while reading\nE: Unable to fetch some archives\nAPT_FAILED exit=100 command=apt-get install -y apt\n"
	if f := installFailure("安装 Linux 基础软件包", errors.New("exit status 100"), old, failureFacts{}); f == nil || !strings.Contains(f.Reason, "下载连接中断") {
		t.Fatalf("older bootstrap: %+v", f)
	}
}

func TestPackageInstallFailureUsesLastAPTAttempt(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the Debian bootstrap requires a POSIX shell")
	}
	for _, eof := range []string{"SSL connection failed: unexpected eof while reading", "unexpected eof while reading"} {
		dir := t.TempDir()
		for name, body := range map[string]string{
			"sudo":       `exec "$@"`,
			"dpkg":       "exit 1",
			"dpkg-query": "echo 3.0.3",
			"apt-get": `case "$*" in *install*) ;; *) exit 0;; esac
if [ ! -f "$TMPDIR/interrupted" ]; then
  touch "$TMPDIR/interrupted"
  echo "E: Failed to fetch https://deb.debian.org/apt.deb  $EOF_REASON" >&2
  echo 'E: Unable to fetch some archives' >&2
else
  echo 'E: Write error (28: No space left on device)' >&2
fi
exit 100`,
		} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0700); err != nil {
				t.Fatal(err)
			}
		}
		script := strings.ReplaceAll(cage.APTBootstrapScript, ". /etc/os-release", "ID=debian; VERSION_ID=13")
		cmd := exec.Command("sh", "-c", script)
		cmd.Env = []string{"PATH=" + dir + ":/usr/bin:/bin", "TMPDIR=" + dir, "EOF_REASON=" + eof}
		out, cause := cmd.CombinedOutput()
		err := packageInstallFailure("安装基础软件包", cause, string(out))
		if cause == nil || err == nil || !strings.Contains(err.Error(), "磁盘空间不足") || strings.Contains(err.Error(), "unexpected eof") {
			t.Errorf("failed to report the final error: %v\n%s", err, out)
		}
	}
}
