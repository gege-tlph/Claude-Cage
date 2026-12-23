package vm

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// startStage: how far a start came, as its serial console shows it.
type startStage int

const (
	stageFirmware startStage = iota + 1 // the guest's firmware ran
	stageKernel                         // the guest's kernel ran
	stageStarted                        // the start succeeded
)

func (s startStage) String() string {
	return [...]string{"nothing ran", "the guest's firmware ran", "the guest's kernel ran", "the guest started"}[s]
}

// displayTries: the display modes that one Start gave up. Why the first of
// them failed is not known until another one does better, as the processor
// or the host can be the cause as well; so a mode is kept off this host
// (recordGPUFallback) only once a later try of the same Start came further
// than it. A Start that never shows that leaves no record, however it ends:
// its process can be ended at any moment (a stop of the environment does).
type displayTries struct {
	dir   string
	modes []string // every mode given up, in order

	mu      sync.Mutex
	pending []displayTry // those not on record
}

// displayTry is a mode given up, and the stage a later try has to reach to
// show that the mode was the cause.
type displayTry struct {
	choice gpuChoice
	proof  startStage
}

// giveUp takes the mode of a try that failed with err.
func (t *displayTries) giveUp(choice gpuChoice, err error, end startEnd) {
	proof := stageKernel
	switch {
	case errors.Is(err, errNoFirmware):
		proof = stageFirmware
	case end.kernel:
		proof = stageStarted
	}
	t.modes = append(t.modes, choice.mode)
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pending = append(t.pending, displayTry{choice: choice, proof: proof})
}

// reached puts the modes on record that a try with display, now at stage,
// shows to have failed. One that cannot be written stays pending.
func (t *displayTries) reached(stage startStage, display gpuChoice) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pending = slices.DeleteFunc(t.pending, func(try displayTry) bool {
		if stage < try.proof {
			return false
		}
		if err := recordGPUFallback(t.dir, try.choice); err != nil {
			diagnostics.Log("warn", "vm/start", "the failure of "+try.choice.name()+" could not be kept: "+diagnostics.Redact(err.Error()))
			return false
		}
		diagnostics.Log("warn", "vm/start", try.choice.name()+" is not used again on this host ("+try.choice.fingerprint+"): "+stage.String()+" with "+display.name())
		return true
	})
}

// drop forgets the modes that no later try showed to have failed: the next
// start tries them again.
func (t *displayTries) drop() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.pending) == 0 {
		return
	}
	var modes []string
	for _, try := range t.pending {
		modes = append(modes, try.choice.mode)
	}
	t.pending = nil
	diagnostics.Log("warn", "vm/start", "display modes given up in this start and not kept off this host: "+strings.Join(modes, ", "))
}

// watch follows the console of a try with display and calls reached as the
// firmware and the kernel show there: a guest takes minutes to start, and
// the start can be ended before that. The returned function ends it.
func (t *displayTries) watch(ctx context.Context, start serialStart, display gpuChoice) (stop func()) {
	t.mu.Lock()
	idle := len(t.pending) == 0
	t.mu.Unlock()
	if idle {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(time.Second)
		defer tick.Stop()
		var seen startStage
		for seen < stageKernel {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				if stage := consoleStage(readConsole(t.dir, start)); stage > seen && ctx.Err() == nil {
					seen = stage
					t.reached(stage, display)
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}

// consoleStage: the stage a start's console shows, 0 while it is empty.
func consoleStage(console []byte) startStage {
	switch kernel, _ := hostCPUBootFailure(console); {
	case kernel:
		return stageKernel
	case len(console) > 0:
		return stageFirmware
	}
	return 0
}
