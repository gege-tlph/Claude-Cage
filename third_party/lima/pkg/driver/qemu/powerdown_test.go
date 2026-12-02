// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// A guest stopped right after it started has no handler for the power button
// yet and loses the first press. Later presses reach it once it boots far
// enough, so it powers off before the timeout instead of being killed.
func TestAwaitPowerdownPressesAgainUntilTheGuestExits(t *testing.T) {
	saved := powerButtonRepeat
	powerButtonRepeat = 10 * time.Millisecond
	t.Cleanup(func() { powerButtonRepeat = saved })

	qWaitCh := make(chan error, 1)
	exitErr := errors.New("exit status 0")
	var presses atomic.Int32
	press := func() error {
		// The guest handles the third press in all, the second repeat.
		if presses.Add(1) == 2 {
			qWaitCh <- exitErr
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	err, exited, closed, pressErr := awaitPowerdown(ctx, qWaitCh, connected(press))
	if !exited || closed || pressErr != nil || !errors.Is(err, exitErr) {
		t.Fatalf("got err=%v exited=%v closed=%v, want the guest's exit", err, exited, closed)
	}
	if presses.Load() < 2 {
		t.Fatalf("pressed again %d times, want at least 2", presses.Load())
	}
}

func TestAwaitPowerdownStopsAtTheTimeoutAndOnAClosedChannel(t *testing.T) {
	saved := powerButtonRepeat
	powerButtonRepeat = 10 * time.Millisecond
	t.Cleanup(func() { powerButtonRepeat = saved })

	// The guest never handles the button: the caller's timeout ends the wait
	// and it kills QEMU. A failing press does not end the wait early.
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
	defer cancel()
	var presses atomic.Int32
	// The first press is answered; the later ones fail.
	_, exited, closed, pressErr := awaitPowerdown(ctx, make(chan error), connected(func() error {
		if presses.Add(1) > 1 {
			return errors.New("QMP is busy")
		}
		return nil
	}))
	if exited || closed || pressErr != nil || presses.Load() < 2 {
		t.Fatalf("exited=%v closed=%v presses=%d, want a timeout after repeated presses", exited, closed, presses.Load())
	}

	// A hung QEMU never answers the connection or a press. The wait still
	// ends at the timeout, or the caller could never kill it.
	hung := make(chan struct{})
	defer close(hung)
	done := make(chan bool, 1)
	for name, connect := range map[string]func() (func() error, error){
		"connect":     func() (func() error, error) { <-hung; return func() error { return nil }, nil },
		"first press": connected(func() error { <-hung; return nil }),
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 60*time.Millisecond)
		go func() {
			_, exited, _, pressErr := awaitPowerdown(ctx, make(chan error), connect)
			done <- exited || pressErr != nil
		}()
		select {
		case early := <-done:
			if early {
				t.Fatalf("hung QEMU (%s): reported an exit or a failure", name)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("hung QEMU (%s): the wait did not end at the timeout", name)
		}
		cancel()
	}

	qWaitCh := make(chan error)
	close(qWaitCh)
	if _, exited, closed, _ := awaitPowerdown(t.Context(), qWaitCh, connected(func() error { return nil })); !exited || !closed {
		t.Fatalf("closed channel: exited=%v closed=%v", exited, closed)
	}
}

// connected returns a QMP connection step that succeeds with press.
func connected(press func() error) func() (func() error, error) {
	return func() (func() error, error) { return press, nil }
}

// A failed connection or first press ends the wait at once: the caller kills
// QEMU instead of waiting for the timeout.
func TestAwaitPowerdownReportsAFailedConnectionAtOnce(t *testing.T) {
	refused := errors.New("connection refused")
	for name, connect := range map[string]func() (func() error, error){
		"connect":     func() (func() error, error) { return nil, refused },
		"first press": connected(func() error { return refused }),
	} {
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		_, exited, _, pressErr := awaitPowerdown(ctx, make(chan error), connect)
		cancel()
		if exited || !errors.Is(pressErr, refused) {
			t.Fatalf("%s: exited=%v pressErr=%v, want the failure", name, exited, pressErr)
		}
	}
}
