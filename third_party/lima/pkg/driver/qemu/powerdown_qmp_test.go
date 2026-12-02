// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/digitalocean/go-qemu/qmp"
)

// fakeQMP serves one QMP connection on a temporary unix socket: "hung"
// accepts and says nothing, "closed" accepts and closes at once, "ok" greets
// and answers every command. release ends a hung connection.
func fakeQMP(t *testing.T, mode string) (path string, release func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "cqp-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path = filepath.Join(dir, "qmp.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	hung := make(chan struct{})
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		switch mode {
		case "hung":
			<-hung
			return
		case "closed":
			return
		}
		enc, dec := json.NewEncoder(conn), json.NewDecoder(conn)
		_ = enc.Encode(map[string]any{"QMP": map[string]any{}})
		for {
			var request map[string]any
			if dec.Decode(&request) != nil {
				return
			}
			_ = enc.Encode(map[string]any{"return": map[string]any{}})
		}
	}()
	return path, func() { close(hung) }
}

// go-qemu's Disconnect blocks forever before a successful Connect. The
// shutdown's disconnect must return whatever state QMP is in.
func TestQMPPowerButtonDisconnectNeverBlocks(t *testing.T) {
	for _, mode := range []string{"hung", "closed", "ok"} {
		t.Run(mode, func(t *testing.T) {
			path, release := fakeQMP(t, mode)
			mon, err := qmp.NewSocketMonitor("unix", path, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			connect, disconnect := qmpPowerButton(mon, path)
			result := make(chan error, 1)
			go func() {
				press, err := connect()
				if err == nil {
					err = press()
				}
				result <- err
			}()
			switch mode {
			case "hung":
				time.Sleep(50 * time.Millisecond) // Connect is waiting for the greeting
			default:
				select {
				case err := <-result:
					if (mode == "ok") != (err == nil) {
						t.Fatalf("connect and press: %v", err)
					}
				case <-time.After(5 * time.Second):
					t.Fatal("connect and press did not return")
				}
			}
			done := make(chan struct{})
			go func() { disconnect(); close(done) }()
			select {
			case <-done:
			case <-time.After(3 * time.Second):
				t.Fatal("disconnect blocked")
			}
			if mode == "hung" {
				// Killing QEMU closes the socket; the waiting Connect returns.
				release()
				select {
				case err := <-result:
					if err == nil {
						t.Fatal("connect after the shutdown ended: want an error")
					}
				case <-time.After(5 * time.Second):
					t.Fatal("connect did not return after the socket closed")
				}
			}
		})
	}
}
