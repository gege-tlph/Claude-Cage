package cage

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// udpWatchTimes are the steps of a udpWatch.
//
// A route can stop carrying UDP while TCP goes on. Waiting for the exit
// monitor's next round would lose every datagram until then, so the gate
// notices by itself: datagrams went out and none came back for silence.
// That alone proves nothing (a program may write to an address that never
// answers), so it probes the route. While the probe's own servers do not
// answer either, new flows are refused and the open ones wait: a short
// interruption ends none of them. UDP ends when nothing answered for lost.
type udpWatchTimes struct {
	silence, probe, lost time.Duration
	// After a probe that passed, the same silence is probed again this much
	// later, then twice as long each time up to most. Any answer to the
	// guest starts over.
	again, most time.Duration
}

var defaultUDPWatch = udpWatchTimes{silence: 2 * time.Second, probe: 3 * time.Second, lost: 14 * time.Second, again: 10 * time.Second, most: 2 * time.Minute}

// udpWatch follows the datagrams of one permit.
type udpWatch struct {
	times   udpWatchTimes
	since   atomic.Int64 // when the first unanswered datagram went out, 0 for none
	suspect atomic.Bool  // a probe failed, and nothing answered since

	mu    sync.Mutex
	armed bool // a timer or a probe is under way
	quiet time.Duration
	after time.Time   // no probe before this
	check func() bool // the route answers
	ended func() bool // the permit is no longer in force
	lost  func()
}

// watchUDP ends permit in g once its route stops answering.
func (g *EgressGate) watchUDP(permit *udpPermit, entry managedproxy.UDPEntry) {
	times := g.udpWatchTimes
	permit.relay.watch = &udpWatch{
		times: times,
		check: func() bool {
			ctx, cancel := context.WithTimeout(context.Background(), times.probe)
			defer cancel()
			_, err := probeUDPEntry(ctx, entry, nil)
			// Lost large datagrams are the monitor's to judge: the route
			// answers.
			return err == nil || errors.Is(err, ErrUDPLargeLost)
		},
		ended: permit.revoked.Load,
		lost:  func() { g.loseUDP(permit) },
	}
}

// loseUDP ends permit's flows and UDP with it. TCP stays as it is.
func (g *EgressGate) loseUDP(permit *udpPermit) {
	g.mu.Lock()
	if g.udp != permit {
		g.mu.Unlock()
		return
	}
	ended := g.replaceUDPLocked(nil)
	g.udpLost = true
	g.mu.Unlock()
	closeGateConnections(ended)
}

func (w *udpWatch) sent() {
	if w == nil || w.since.Load() != 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	if !w.since.CompareAndSwap(0, now.UnixNano()) || w.armed {
		return
	}
	w.armed = true
	time.AfterFunc(max(w.times.silence, w.after.Sub(now)), w.look)
}

func (w *udpWatch) answered() {
	if w == nil || w.since.Load() == 0 {
		return
	}
	w.mu.Lock()
	w.since.Store(0)
	w.suspect.Store(false)
	w.quiet, w.after = 0, time.Time{}
	w.mu.Unlock()
}

// look runs when a silence may have lasted long enough.
func (w *udpWatch) look() {
	w.mu.Lock()
	since := w.since.Load()
	if since == 0 {
		w.armed = false
		w.mu.Unlock()
		return
	}
	now := time.Now()
	if wait := max(w.times.silence-now.Sub(time.Unix(0, since)), w.after.Sub(now)); wait > 0 {
		time.AfterFunc(wait, w.look)
		w.mu.Unlock()
		return
	}
	w.mu.Unlock()
	// The silence itself may be much older than an interruption, when a
	// program writes to an address that never answers.
	end := now.Add(w.times.lost - w.times.silence)
	alive := false
	for {
		passed := w.check()
		w.mu.Lock()
		alive = passed || w.since.Load() != since // or the guest was answered
		w.suspect.Store(!alive)
		if alive || !time.Now().Before(end) || w.ended() {
			break
		}
		w.mu.Unlock()
	}
	if alive {
		w.quiet = min(w.times.most, max(w.times.again, 2*w.quiet))
		w.after = time.Now().Add(w.quiet)
		w.since.Store(0)
	}
	w.armed = false
	w.mu.Unlock()
	if !alive {
		w.lost()
	}
}

// udpTakesFlowsLocked: a new flow would go out now.
func (g *EgressGate) udpTakesFlowsLocked() bool {
	return g.udp != nil && !g.udp.relay.watch.suspect.Load() && g.udpFlows < maxUDPFlows
}

// UDPUnreachable tells the guest's network to answer a datagram to dst,
// which belongs to no open flow, with "port unreachable": the network is
// open on TCP alone, or its UDP is interrupted, and a program that hears so
// at once turns to TCP instead of waiting. Every other refusal stays silent.
func (g *EgressGate) UDPUnreachable(dst netip.AddrPort) bool {
	if !g.udpPublic(dst) {
		return false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.state.Mode != GateOpen || !g.validLocked(g.epoch) || g.udp != nil && !g.udp.relay.watch.suspect.Load() {
		return false
	}
	g.state.Counters.UDPDenied++
	return true
}
