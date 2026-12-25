// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package instance

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"gotest.tools/v3/assert"

	hostagentevents "github.com/lima-vm/lima/v2/pkg/hostagent/events"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

// A hostagent that writes why it exits and is gone at once: the start
// reports that reason, not only that the process ended.
func TestStartReportsTheReasonOfAnExitedHostAgent(t *testing.T) {
	dir := t.TempDir()
	stdout, stderr := filepath.Join(dir, "ha.stdout.log"), filepath.Join(dir, "ha.stderr.log")
	assert.NilError(t, os.WriteFile(stdout, nil, 0o600))
	assert.NilError(t, os.WriteFile(stderr, nil, 0o600))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	begin := time.Now()
	watched, exited := make(chan error, 1), make(chan error, 1)
	go func() {
		watched <- watchHostAgentEvents(ctx, &limatype.Instance{Name: "test", Dir: dir}, stdout, stderr, begin, false)
	}()
	// The watch waits at the end of the empty log.
	time.Sleep(100 * time.Millisecond)
	line, err := json.Marshal(hostagentevents.Event{Time: time.Now(), Status: hostagentevents.Status{Exiting: true, Errors: []string{"no such disk"}}})
	assert.NilError(t, err)
	assert.NilError(t, os.WriteFile(stdout, append(line, '\n'), 0o600))
	exited <- errors.New("hostagent process exited")
	assert.ErrorContains(t, waitHostAgentEvents(watched, exited, cancel, 5*time.Second), "no such disk")
}

func TestStartWithAnExitedHostAgent(t *testing.T) {
	exit := errors.New("hostagent process exited")
	// Without a last event the exit is the reason, after a bounded wait that
	// ends the watch.
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	watched, exited := make(chan error, 1), make(chan error, 1)
	exited <- exit
	go func() {
		<-ctx.Done()
		watched <- errors.New("did not receive an event")
	}()
	err := waitHostAgentEvents(watched, exited, cancel, 20*time.Millisecond)
	assert.Assert(t, errors.Is(err, exit), "%v", err)
}

// A hostagent whose last event says that the VM runs has exited all the same.
func TestStartWithAHostAgentThatRanAndExited(t *testing.T) {
	exit := errors.New("hostagent process exited")
	watched, exited := make(chan error, 1), make(chan error)
	done := make(chan error, 1)
	go func() { done <- waitHostAgentEvents(watched, exited, func() {}, time.Minute) }()
	exited <- exit // taken: the wait for the last event has begun
	watched <- nil
	assert.Assert(t, errors.Is(<-done, exit))
}
