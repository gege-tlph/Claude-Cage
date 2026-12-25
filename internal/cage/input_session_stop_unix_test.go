//go:build !windows

package cage

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

// The browser ends by itself just as its session is stopped: a stop of the
// environment closes it and stops the service a moment later. The session
// ends then too, with its input method, however the two fall together.
func TestInputSessionEndsWhenStoppedAsItsProgramEnds(t *testing.T) {
	bash := guestBash(t)
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	stubs := t.TempDir()
	for name, body := range map[string]string{
		"ibus-daemon":  `for a; do case $a in --address=unix:path=*) exec python3 -c 'import socket, sys, time; s = socket.socket(socket.AF_UNIX); s.bind(sys.argv[1]); time.sleep(60)' "${a#--address=unix:path=}" ;; esac; done`,
		"native-input": `touch "$HOME/.cache/input-method/ready"; exec sleep 60`,
	} {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte("#!/bin/bash\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.NewReplacer("/usr/local/libexec/native-input", stubs+"/native-input", "! /usr/bin/python3 -c", "! : -c").Replace(nativeIMESession)
	const runs, together = 960, 32
	turns := make(chan int)
	var wait sync.WaitGroup
	for range together {
		wait.Add(1)
		go func() {
			defer wait.Done()
			for i := range turns {
				home, err := os.MkdirTemp("", "s")
				if err != nil {
					t.Error(err)
					continue
				}
				started := filepath.Join(home, "started")
				cmd := exec.Command(bash, "-c", script, "input-session", bash, "-c", `: > "$1"; sleep 0.1; exit 1`, "app", started)
				cmd.Env = append(os.Environ(), "HOME="+home, "PATH="+stubs+":"+os.Getenv("PATH"), "DBUS_SESSION_BUS_ADDRESS=unix:path=/none", "PHONE_INPUT=")
				cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
				if err := cmd.Start(); err != nil {
					t.Error(err)
					continue
				}
				ended := make(chan struct{})
				go func() { _ = cmd.Wait(); close(ended) }()
				for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
					if _, err := os.Stat(started); err == nil {
						break
					}
				}
				time.Sleep(95*time.Millisecond + time.Duration(i%48)*500*time.Microsecond)
				_ = cmd.Process.Signal(syscall.SIGTERM)
				select {
				case <-ended:
				case <-time.After(10 * time.Second):
					left, _ := exec.Command("ps", "-o", "pid,args", "-g", fmt.Sprint(cmd.Process.Pid)).Output()
					t.Errorf("run %d: the session did not end\n%s", i, left)
				}
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				_ = os.RemoveAll(home)
			}
		}()
	}
	for i := range runs {
		turns <- i
	}
	close(turns)
	wait.Wait()
}
