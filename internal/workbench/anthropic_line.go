package workbench

import (
	"context"
	"fmt"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

const (
	anthropicRetryFirst = 30 * time.Second
	anthropicRetryMost  = 10 * time.Minute
)

// anthropicView is what a status says about the environment's line to
// Anthropic. It never closes the network: other sites may still work.
type anthropicView struct {
	State     string                `json:"state"` // checking, reached or unreachable
	Reason    cage.AnthropicFailure `json:"reason,omitempty"`
	CheckedAt time.Time             `json:"checked_at,omitzero"`
}

// anthropicLineState belongs to one opening of the network, by its gate's run
// and epoch: another node, a pause or a restart starts a new one. Server.mu.
type anthropicLineState struct {
	run       string
	epoch     uint64
	cancel    context.CancelFunc // ends the running probe
	failure   cage.AnthropicFailure
	checkedAt time.Time
	failures  int
	next      time.Time // when a line that failed is probed again
}

func (l *anthropicLineState) of(gate *cage.GateStatus) bool {
	return gate != nil && gate.Mode == cage.GateOpen && l.run == gate.RunID && l.epoch == gate.Epoch
}

func (s *Server) anthropicViewLocked() *anthropicView {
	line := &s.anthropicLine
	switch {
	case !line.of(s.safety.Gate):
		return nil
	case line.checkedAt.IsZero():
		return &anthropicView{State: "checking"}
	case line.failure == "":
		return &anthropicView{State: "reached", CheckedAt: line.checkedAt}
	}
	return &anthropicView{State: "unreachable", Reason: line.failure, CheckedAt: line.checkedAt}
}

// leave ends a probe of another opening than gate's. The core may already
// carry another node by then, whose exit has not passed its rule.
func (l *anthropicLineState) leave(gate *cage.GateStatus) {
	if l.cancel != nil && !l.of(gate) {
		l.cancel()
		l.cancel = nil
	}
}

// followAnthropicLine probes the line in the background, once for each
// opening of the network and again while it fails. A line that reached
// Anthropic is left alone. Nothing is sent before the network is open: until
// then the exit has not passed its rule.
func (s *Server) followAnthropicLine(cfg cage.Config) {
	activity, done, err := s.beginActivity(context.Background())
	if err != nil {
		return // the window is closing
	}
	ctx, cancel := context.WithCancel(activity)
	probe, open, due := s.anthropicProbeDue(cfg, cancel)
	if !due {
		cancel()
		done()
		return
	}
	go func() {
		defer done()
		defer cancel()
		if ctx.Err() != nil {
			return
		}
		failure, err := probe(ctx, cfg)
		if s.anthropicProbed(ctx, open, failure) {
			level, verdict := "info", "reached"
			if failure != "" {
				level, verdict = "warn", string(failure)
			}
			_ = diagnostics.New(s.profile).Record(level, "safety-probe", fmt.Sprintf("stage=anthropic verdict=%s error=%v", verdict, err))
		}
	}()
}

// anthropicProbeDue claims the next probe of the open network, which cancel
// ends.
func (s *Server) anthropicProbeDue(cfg cage.Config, cancel context.CancelFunc) (probe func(context.Context, cage.Config) (cage.AnthropicFailure, error), open cage.GateStatus, due bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	gate, line := s.safety.Gate, &s.anthropicLine
	if s.probeAnthropic == nil || gate == nil || gate.Mode != cage.GateOpen || gate.Configuration != cfg.Fingerprint() {
		return nil, open, false
	}
	if !line.of(gate) {
		line.leave(gate)
		*line = anthropicLineState{run: gate.RunID, epoch: gate.Epoch}
	}
	if line.cancel != nil || !line.checkedAt.IsZero() && (line.failure == "" || time.Now().Before(line.next)) {
		return nil, open, false
	}
	line.cancel = cancel
	return s.probeAnthropic, *gate, true
}

// anthropicProbed takes the verdict of a probe of open, unless the network
// has closed or opened again since.
func (s *Server) anthropicProbed(ctx context.Context, open cage.GateStatus, failure cage.AnthropicFailure) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	line, now := &s.anthropicLine, time.Now()
	if ctx.Err() != nil || !line.of(&open) {
		return false
	}
	line.cancel, line.failure, line.checkedAt = nil, failure, now
	if failure == "" {
		line.failures = 0
		return true
	}
	line.next = now.Add(min(anthropicRetryMost, anthropicRetryFirst<<min(line.failures, 5)))
	line.failures++
	return true
}
