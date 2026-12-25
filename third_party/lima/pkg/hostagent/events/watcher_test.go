// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package events

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func hostAgentLogs(t *testing.T) (stdout, stderr *os.File) {
	t.Helper()
	dir := t.TempDir()
	for name, file := range map[string]**os.File{"ha.stdout.log": &stdout, "ha.stderr.log": &stderr} {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		*file = f
	}
	return stdout, stderr
}

func eventLine(running bool) string {
	return fmt.Sprintf("{\"time\":%q,\"status\":{\"running\":%t}}\n", time.Now().Format(time.RFC3339Nano), running)
}

// A start or a stop that ends while the hostagent still writes its logs, as
// one that fails does, is not held by the end of the watch.
func TestWatchEndsWhileTheLogsAreWritten(t *testing.T) {
	stdout, stderr := hostAgentLogs(t)
	stop, written := make(chan struct{}), make(chan struct{})
	// Closed after each write, as at the hostagent's end: Windows then tells
	// of the change at once.
	add := func(path, text string) {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0); err == nil {
			_, _ = f.WriteString(text)
			f.Close()
		}
	}
	go func() {
		defer close(written)
		for {
			select {
			case <-stop:
				return
			default:
				add(stdout.Name(), eventLine(false))
				add(stderr.Name(), "{\"level\":\"info\",\"msg\":\"x\"}\n")
			}
		}
	}()
	defer func() { close(stop); <-written }()
	for i := range 200 {
		ctx, cancel := context.WithTimeout(context.Background(), time.Duration(1+i%7)*time.Millisecond)
		done := make(chan error, 1)
		go func() {
			done <- Watch(ctx, stdout.Name(), stderr.Name(), time.Now().Add(time.Hour), false, func(Event) bool { return false })
		}()
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("watch %d: %v", i, err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("watch %d did not end", i)
		}
		cancel()
	}
}

// An event read while the hostagent is still writing it is one event, not an
// error; one written later in the same file, or after the file was replaced,
// arrives as well.
func TestWatchReadsWholeEvents(t *testing.T) {
	stdout, stderr := hostAgentLogs(t)
	seen := make(chan bool, 10)
	done := make(chan error, 1)
	go func() {
		done <- Watch(t.Context(), stdout.Name(), stderr.Name(), time.Time{}, false, func(ev Event) bool {
			seen <- ev.Status.Running
			return ev.Status.Running
		})
	}()
	next := func(want bool) {
		t.Helper()
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("running = %t, want %t", got, want)
			}
		case err := <-done:
			t.Fatalf("the watch ended: %v", err)
		case <-time.After(10 * time.Second):
			t.Fatal("the event did not arrive")
		}
	}
	write := func(text string) {
		t.Helper()
		if _, err := stdout.WriteString(text); err != nil {
			t.Fatal(err)
		}
	}
	write(eventLine(false))
	next(false)
	line := eventLine(true)
	write(line[:len(line)/2])
	time.Sleep(600 * time.Millisecond)
	write(line[len(line)/2:])
	next(true)
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watch did not end after the last event")
	}
}
