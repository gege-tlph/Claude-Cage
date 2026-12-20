package workbench

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

type anthropicFixture struct {
	*udpFixture
	failure atomic.Value
	probes  atomic.Int32
	hold    chan struct{} // set: a probe waits for it
}

func newAnthropicFixture(t *testing.T) *anthropicFixture {
	t.Helper()
	f := &anthropicFixture{udpFixture: newUDPFixture(t)}
	f.failure.Store(cage.AnthropicFailure(""))
	f.probeAnthropic = func(ctx context.Context, _ cage.Config) (cage.AnthropicFailure, error) {
		// One lock covers the state a window knows and the end of its probe.
		f.Server.mu.Lock()
		if f.safety.Gate.Mode != cage.GateOpen && ctx.Err() == nil {
			t.Error("probed while the network was closed")
		}
		f.Server.mu.Unlock()
		f.probes.Add(1)
		if f.hold != nil {
			select {
			case <-f.hold:
			case <-ctx.Done():
			}
		}
		failure := f.failure.Load().(cage.AnthropicFailure)
		if failure != "" {
			return failure, errors.New("test")
		}
		return "", nil
	}
	return f
}

// open starts a new opening of the network, as another node would.
func (f *anthropicFixture) open() {
	f.t.Helper()
	if err := f.gate.BeginCheck(); err != nil {
		f.t.Fatal(err)
	}
	f.publishGate(f.gate.Status())
	f.followAnthropicLine(f.cfg)
	if got := f.view(); got != "" {
		f.t.Fatalf("%q during the check", got)
	}
	grantTestGate(f.t, f.gate)
	f.publishGate(f.gate.Status())
}

func (f *anthropicFixture) view() string {
	f.Server.mu.Lock()
	defer f.Server.mu.Unlock()
	v := f.safetyViewLocked().Anthropic
	if v == nil {
		return ""
	}
	return v.State + ":" + string(v.Reason)
}

func (f *anthropicFixture) wait(want string) {
	f.t.Helper()
	for deadline := time.Now().Add(5 * time.Second); f.view() != want; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			f.t.Fatalf("stayed %q, want %q", f.view(), want)
		}
	}
}

func (f *anthropicFixture) due() {
	f.Server.mu.Lock()
	f.anthropicLine.next = time.Now()
	f.Server.mu.Unlock()
}

func TestAnthropicLineIsProbedOnlyOnAnOpenNetwork(t *testing.T) {
	f := newAnthropicFixture(t)
	f.hold = make(chan struct{})
	f.open()
	f.followAnthropicLine(f.cfg)
	f.wait("checking:")
	f.followAnthropicLine(f.cfg) // a monitor round meanwhile
	close(f.hold)
	f.wait("reached:")
	// A line that works is left alone.
	f.followAnthropicLine(f.cfg)
	if n := f.probes.Load(); n != 1 {
		t.Fatalf("%d probes", n)
	}
	if f.gate.Status().Mode != cage.GateOpen {
		t.Fatal("the probe changed the network")
	}
}

func TestAnthropicLineThatFailsIsProbedAgain(t *testing.T) {
	f := newAnthropicFixture(t)
	f.failure.Store(cage.AnthropicCut)
	f.open()
	f.followAnthropicLine(f.cfg)
	f.wait("unreachable:cut")
	if f.gate.Status().Mode != cage.GateOpen {
		t.Fatal("a failed probe closed the network")
	}
	f.followAnthropicLine(f.cfg)
	if n := f.probes.Load(); n != 1 {
		t.Fatalf("%d probes before the pause was over", n)
	}
	f.failure.Store(cage.AnthropicFailure(""))
	f.due()
	f.followAnthropicLine(f.cfg)
	f.wait("reached:")
}

func TestAnthropicVerdictEndsWithItsOpening(t *testing.T) {
	f := newAnthropicFixture(t)
	f.failure.Store(cage.AnthropicCut)
	f.hold = make(chan struct{})
	f.open()
	f.followAnthropicLine(f.cfg)
	f.wait("checking:")
	// Another node is applied while the first probe still runs: the probe
	// ends with the network it belongs to, not with its own answer.
	f.open()
	if got := f.view(); got != "" {
		t.Fatalf("%q carried over", got)
	}
	f.activities.Wait()
	close(f.hold)
	if got := f.view(); got != "" {
		t.Fatalf("a verdict on the node before: %q", got)
	}
	f.failure.Store(cage.AnthropicFailure(""))
	f.followAnthropicLine(f.cfg)
	f.wait("reached:")
	// Another route's configuration is not this network's.
	other := f.cfg
	other.Timezone = "Asia/Tokyo"
	f.open()
	f.followAnthropicLine(other)
	if got := f.view(); got != "" {
		t.Fatalf("%q for another configuration", got)
	}
}
