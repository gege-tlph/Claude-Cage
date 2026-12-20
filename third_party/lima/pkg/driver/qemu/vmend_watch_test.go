// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"bufio"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/vmend"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

// fakeEventsMonitor serves one QMP client: the greeting, the reply to
// qmp_capabilities, then lines, then it closes.
func fakeEventsMonitor(t *testing.T, lines ...string) string {
	t.Helper()
	// A short directory: a socket's path has to fit 108 bytes.
	dir, err := os.MkdirTemp("", "ev")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, qmpEventsSock)
	listener, err := net.Listen("unix", sock)
	if err != nil {
		t.Skipf("no unix sockets here: %v", err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte(`{"QMP":{"version":{},"capabilities":["oob"]}}` + "\n"))
		if command, err := bufio.NewReader(conn).ReadString('\n'); err != nil || !strings.Contains(command, "qmp_capabilities") {
			return
		}
		_, _ = conn.Write([]byte(`{"return":{}}` + "\n"))
		for _, line := range lines {
			_, _ = conn.Write([]byte(line + "\n"))
		}
	}()
	return sock
}

func TestShutdownWatchKeepsTheLastReason(t *testing.T) {
	for name, c := range map[string]struct {
		lines []string
		want  string
	}{
		"reset": {[]string{
			`{"timestamp":{"seconds":1,"microseconds":2},"event":"RESET","data":{"guest":true,"reason":"guest-reset"}}`,
			`{"timestamp":{"seconds":1,"microseconds":3},"event":"SHUTDOWN","data":{"guest":true,"reason":"guest-reset"}}`,
		}, vmend.GuestReset},
		"power off": {[]string{
			`{"timestamp":{"seconds":1,"microseconds":2},"event":"SHUTDOWN","data":{"guest":true,"reason":"guest-shutdown"}}`,
		}, vmend.GuestShutdown},
		"no event":  {nil, ""},
		"bad lines": {[]string{`not json`, `{"event":"STOP"}`}, ""},
		"last wins": {[]string{
			`{"event":"SHUTDOWN","data":{"reason":"host-qmp-system-reset"}}`,
			`{"event":"SHUTDOWN","data":{"reason":"guest-panic"}}`,
		}, vmend.GuestPanic},
	} {
		t.Run(name, func(t *testing.T) {
			w := watchShutdown(t.Context(), fakeEventsMonitor(t, c.lines...))
			if got := w.lastReason(10 * time.Second); got != c.want {
				t.Fatalf("lastReason = %q, want %q", got, c.want)
			}
		})
	}
}

func TestShutdownWatchWithoutMonitor(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	w := watchShutdown(ctx, filepath.Join(t.TempDir(), qmpEventsSock))
	cancel()
	select {
	case <-w.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the watch did not end with its context")
	}
	if got := w.lastReason(0); got != "" {
		t.Fatalf("lastReason = %q", got)
	}
}

func endedProcess(t *testing.T) *os.ProcessState {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.ProcessState
}

func TestRecordEnd(t *testing.T) {
	ended := endedProcess(t)
	for name, stopping := range map[string]bool{"by itself": false, "stopped by the driver": true} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			l := &LimaQemuDriver{Instance: &limatype.Instance{Dir: dir}}
			l.stopping.Store(stopping)
			w := watchShutdown(t.Context(), fakeEventsMonitor(t, `{"event":"SHUTDOWN","data":{"reason":"guest-reset"}}`))
			l.recordEnd(w, ended)
			record, ok := vmend.Read(dir)
			if stopping {
				if ok {
					t.Fatalf("a record of a requested stop: %+v", record)
				}
				return
			}
			if !ok || record.Reason != vmend.GuestReset || record.Code != 0 || time.Since(record.Time) > time.Minute {
				t.Fatalf("record = %+v, %t", record, ok)
			}
		})
	}
}
