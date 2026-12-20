// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"bufio"
	"context"
	"encoding/json"
	"net"
	"sync"
	"time"
)

// qmpEventsSock is a second QMP monitor that only shutdownWatch reads: a
// monitor serves one client at a time, and qmp.sock must stay free for the
// commands of Stop and others.
const qmpEventsSock = "qmp-events.sock"

// shutdownWatch reads the reason of QEMU's SHUTDOWN events from the events
// monitor until QEMU closes it.
type shutdownWatch struct {
	done   chan struct{}
	mu     sync.Mutex
	reason string
}

func watchShutdown(ctx context.Context, sock string) *shutdownWatch {
	w := &shutdownWatch{done: make(chan struct{})}
	go func() {
		defer close(w.done)
		conn := dialEvents(ctx, sock)
		if conn == nil {
			return
		}
		defer conn.Close()
		go func() { <-ctx.Done(); conn.Close() }()
		w.read(conn)
	}()
	return w
}

// dialEvents connects as soon as QEMU listens: QEMU creates the socket
// before it runs the guest.
func dialEvents(ctx context.Context, sock string) net.Conn {
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); {
		if conn, err := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, "unix", sock); err == nil {
			return conn
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

func (w *shutdownWatch) read(conn net.Conn) {
	lines := bufio.NewScanner(conn)
	lines.Buffer(make([]byte, 64<<10), 1<<20)
	if !lines.Scan() { // the greeting
		return
	}
	if _, err := conn.Write([]byte(`{"execute":"qmp_capabilities"}` + "\n")); err != nil {
		return
	}
	for lines.Scan() {
		var message struct {
			Event string `json:"event"`
			Data  struct {
				Reason string `json:"reason"`
			} `json:"data"`
		}
		if json.Unmarshal(lines.Bytes(), &message) == nil && message.Event == "SHUTDOWN" {
			w.mu.Lock()
			w.reason = message.Data.Reason
			w.mu.Unlock()
		}
	}
}

// lastReason waits up to wait for the monitor to close, then returns the
// reason of the last SHUTDOWN event, "" without one.
func (w *shutdownWatch) lastReason(wait time.Duration) string {
	select {
	case <-w.done:
	case <-time.After(wait):
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reason
}
