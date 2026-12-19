package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// Guest UDP follows the applied route by itself: the gate opens it only
// after datagrams went through the route and were seen to leave from its exit
// node, never from a hop before it. A route that does not carry them keeps
// TCP only, and nothing is reported as a fault. UDPOff keeps UDP closed.
//
// The core hands the entry's datagrams to the exit node alone and drops them
// when that node cannot send UDP; the probe measures it. An address TCP left
// from in the same check is the exit's. With an exit that changes addresses,
// another one counts when it meets the saved exit rule and is the address of
// none of the hops before the exit (udpLeftExit).
//
// A safety check probes beside its other checks, before the network opens.
// Later the exit monitor repeats the probe: UDP ends when the route stops
// carrying it, and starts when the route begins to. Between its rounds the
// gate watches the guest's own datagrams (cage/udp_watch.go) and ends UDP by
// itself.

// Why an open network has TCP only (udpView.Reason).
const (
	udpNoReply   = "no_reply"   // no datagram came back
	udpLargeLost = "large_lost" // small ones did, 1200-byte ones did not
	udpOtherExit = "other_exit" // they are not proven to leave from the exit node
	udpNoEntry   = "no_entry"   // the core was started without a UDP entry
	udpRefused   = "refused"    // the gate did not take the route
)

const (
	// A route without UDP is probed again after udpRetryFirst, the delay of
	// the first recheck of a closed network, then twice as long each time up
	// to udpRetryMost. The delays start over once UDP was open for
	// udpStable, so a route that comes and goes settles on TCP.
	udpRetryFirst = 15 * time.Second
	udpRetryMost  = 10 * time.Minute
	udpStable     = 10 * time.Minute
)

// udpCheckWait is how long, from the probe's start, a check that has
// everything else waits for it. The other checks take about as long, so a
// route that carries UDP costs no time; a slower answer opens UDP after TCP,
// and never before the proof. Shorter in tests.
var udpCheckWait = 3 * time.Second

// udpView is what the window shows of UDP while the network is open.
type udpView struct {
	State     string    `json:"state"` // open, checking, tcp_only, off or restart
	Reason    string    `json:"reason,omitempty"`
	CheckedAt time.Time `json:"checked_at,omitzero"`
}

// udpRouteState is the workbench's side of it, under Server.mu except the two
// locks.
type udpRouteState struct {
	op        sync.Mutex // orders the gate's UDP changes with the switch
	probing   int
	reason    string
	checkedAt time.Time
	failures  int
	revision  string       // the applied route they count for
	openedAt  time.Time    // since when UDP is open, zero while it is not
	next      time.Time    // when a route without UDP is probed again
	policyOp  sync.Mutex   // one write of the browser's policy at a time
	policy    webRTCPolicy // the one last written
	hops      udpHopAddresses
}

// udpHopAddresses are the addresses the hops before the exit leave from, as
// measured for one gate epoch.
type udpHopAddresses struct {
	run   string
	epoch uint64
	at    time.Time
	ips   []string
}

// udpHopsKept is how long those are used before they are measured again.
const udpHopsKept = 10 * time.Minute

// udpProbeRun is one running or finished probe.
type udpProbeRun struct {
	started time.Time
	cancel  context.CancelFunc
	done    chan struct{}
	result  cage.UDPProbeResult
	err     error
}

// udpWantedLocked: the switch is on and the window is not closing.
func (s *Server) udpWantedLocked() bool { return !s.preferences.UDPOff && !s.closing }

func (s *Server) udpViewLocked() *udpView {
	gate := s.safety.Gate
	if gate == nil || gate.Mode != cage.GateOpen {
		return nil
	}
	view := &udpView{State: "tcp_only", Reason: s.udpRoute.reason, CheckedAt: s.udpRoute.checkedAt}
	switch {
	case s.preferences.UDPOff:
		return &udpView{State: "off"}
	case !gate.SupportsUDP:
		return &udpView{State: "restart"}
	case gate.UDP:
		view.State, view.Reason = "open", ""
	case s.udpRoute.checkedAt.IsZero():
		view.State, view.Reason = "checking", ""
	}
	return view
}

// udpOpenLocked: guest datagrams go out through the exit node now.
func (s *Server) udpOpenLocked() bool {
	view := s.udpViewLocked()
	return view != nil && view.State == "open"
}

// safetyViewLocked is the safety state with the UDP state of this moment.
func (s *Server) safetyViewLocked() safetyState {
	view := s.safety
	view.UDP = s.udpViewLocked()
	return view
}

// startUDPProbe probes the running core's route in the background. It is nil
// when UDP is switched off or the gate has none.
func (s *Server) startUDPProbe(parent context.Context, cfg cage.Config, gate cage.GateStatus) *udpProbeRun {
	s.mu.Lock()
	if !gate.SupportsUDP || !s.udpWantedLocked() {
		s.mu.Unlock()
		return nil
	}
	s.udpRoute.probing++
	s.mu.Unlock()
	probe := s.probeUDPRoute
	if probe == nil {
		probe = cage.ProbeUDPRoute
	}
	ctx, cancel := context.WithTimeout(parent, cage.UDPProbeBudget+time.Second)
	run := &udpProbeRun{started: time.Now(), cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(run.done)
		defer cancel()
		run.result, run.err = probe(ctx, cfg, s.profile)
		s.mu.Lock()
		s.udpRoute.probing--
		s.mu.Unlock()
	}()
	return run
}

// udpVerdict compares a finished probe with the addresses TCP left from in
// the same check. Every address the probe's servers saw must be one of them.
func udpVerdict(run *udpProbeRun, exits []string) (route *cage.UDPRoute, reason string) {
	switch {
	case errors.Is(run.err, managedproxy.ErrNoUDPEntry):
		return nil, udpNoEntry
	case errors.Is(run.err, cage.ErrUDPLargeLost):
		return nil, udpLargeLost
	case run.err != nil:
		return nil, udpNoReply
	}
	if run.result.Route.IP == "" || !slices.Contains(run.result.IPs, run.result.Route.IP) {
		return nil, udpNoReply
	}
	for _, ip := range run.result.IPs {
		if ip == "" || !slices.Contains(exits, ip) {
			return nil, udpOtherExit
		}
	}
	return &run.result.Route, ""
}

// udpLeftExit settles addresses TCP did not leave from: true when the exit
// rule allows its address to change, each of ips meets that rule, and every
// hop before the exit was measured to leave from another address.
func (s *Server) udpLeftExit(ctx context.Context, cfg cage.Config, open cage.GateStatus, ips []string) bool {
	policy := cfg.ExitPolicy.Normalized()
	if policy.Mode == "static" || len(ips) == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	for _, ip := range ips {
		loc, err := s.locationForIP(ctx, cfg, ip)
		if err != nil {
			return false
		}
		observed := loc.exitLocation()
		if state, _ := policy.Evaluate(ip, &observed); state != cage.CheckPassed {
			return false
		}
	}
	hops, err := s.udpHopIPs(ctx, cfg, open)
	if err != nil {
		_ = diagnostics.New(s.profile).Record("info", "safety-probe", "stage=udp hops=unknown error="+err.Error())
		return false
	}
	return !slices.ContainsFunc(ips, func(ip string) bool { return slices.Contains(hops, ip) })
}

// udpHopIPs measures the address each hop before the exit leaves from.
func (s *Server) udpHopIPs(ctx context.Context, cfg cage.Config, open cage.GateStatus) ([]string, error) {
	s.mu.Lock()
	kept := s.udpRoute.hops
	s.mu.Unlock()
	if kept.run == open.RunID && kept.epoch == open.Epoch && time.Since(kept.at) < udpHopsKept {
		return kept.ips, nil
	}
	store, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	if err != nil {
		return nil, err
	}
	endpoints, err := store.IntermediateEndpoints(func(group string) string {
		return managedproxy.ActiveMember(ctx, s.profile, group)
	})
	if err != nil {
		return nil, err
	}
	var ips []string
	for _, endpoint := range endpoints {
		ip, err := probeHopExitIP(ctx, cfg, endpoint)
		if err != nil {
			return nil, err
		}
		ips = append(ips, ip)
	}
	s.mu.Lock()
	s.udpRoute.hops = udpHopAddresses{run: open.RunID, epoch: open.Epoch, at: time.Now(), ips: ips}
	s.mu.Unlock()
	return ips, nil
}

// probeHopExitIP is replaced in tests.
var probeHopExitIP = cage.ProbeExitIPThrough

// udpProbed records a verdict for the window and the next probe.
func (s *Server) udpProbed(run *udpProbeRun, stage, reason string) {
	s.mu.Lock()
	s.udpRoute.settle(reason, time.Now())
	s.mu.Unlock()
	if reason == "" {
		reason = "passed"
	}
	_ = diagnostics.New(s.profile).Record("info", "safety-probe", fmt.Sprintf("stage=udp during=%s verdict=%s %s error=%v", stage, reason, run.result, run.err))
}

// settle notes that UDP is open (no reason) or not, and why. Server.mu is
// held.
func (u *udpRouteState) settle(reason string, now time.Time) {
	u.reason, u.checkedAt = reason, now
	if !u.openedAt.IsZero() && now.Sub(u.openedAt) >= udpStable {
		u.failures = 0
	}
	if reason == "" {
		if u.openedAt.IsZero() {
			u.openedAt = now
		}
		u.next = time.Time{}
		return
	}
	u.openedAt = time.Time{}
	u.next = now.Add(min(udpRetryMost, udpRetryFirst<<min(u.failures, 6)))
	u.failures++
}

// noteLostUDPLocked takes over that the gate ended UDP by itself: nothing
// the guest sent was answered any more.
func (s *Server) noteLostUDPLocked(gate cage.GateStatus) {
	if gate.Mode == cage.GateOpen && gate.UDPLost && !gate.UDP && !s.udpRoute.openedAt.IsZero() {
		s.udpRoute.settle(udpNoReply, time.Now())
	}
}

// watchLostUDP runs between the exit monitor's rounds. It takes over that
// the gate ended UDP, and probes a route that lost it as soon as that is
// due.
func (s *Server) watchLostUDP() {
	if !s.monitorSafetyOp.TryLock() {
		return
	}
	defer s.monitorSafetyOp.Unlock()
	s.mu.Lock()
	gate, exit, u := s.safety.Gate, s.safety.ExitIP, &s.udpRoute
	idle := gate == nil || gate.Mode != cage.GateOpen || !gate.SupportsUDP || !s.udpWantedLocked() ||
		s.networkMonitorBlockedLocked() || !gate.UDP && time.Now().Before(u.next)
	s.mu.Unlock()
	if idle {
		return
	}
	// A failure here is the exit monitor's to report.
	client, err := s.gateClient()
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), 30*time.Second)
	s.mu.Lock()
	s.monitorCancel = cancel // a job that starts ends it, as it does the monitor
	s.mu.Unlock()
	defer func() { cancel(); s.mu.Lock(); s.monitorCancel = nil; s.mu.Unlock() }()
	state, err := client.Status(ctx)
	if err != nil || state.RunID != gate.RunID || state.Epoch != gate.Epoch {
		return
	}
	if gate.UDP {
		if !state.UDP {
			s.publishGate(state)
			s.syncBrowserUDP()
			_ = diagnostics.New(s.profile).Record("info", "safety-probe", "stage=udp during=use verdict="+udpNoReply)
		}
		return
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return
	}
	s.followUDPRoute(ctx, client, cfg, exit, false)
}

// setGateUDP gives the gate a probed route, or withdraws UDP with nil. The
// switch is read again here: turned off meanwhile, it wins.
func (s *Server) setGateUDP(ctx context.Context, client *cage.GateClient, state cage.GateStatus, route *cage.UDPRoute) (cage.GateStatus, error) {
	s.udpRoute.op.Lock()
	defer s.udpRoute.op.Unlock()
	if route != nil {
		s.mu.Lock()
		wanted := s.udpWantedLocked()
		s.mu.Unlock()
		if !wanted {
			return state, nil
		}
	}
	return client.SetUDP(ctx, state, route)
}

// checkUDPRoute ends a safety check's probe just before the network opens:
// the gate gets the route and opens TCP and UDP together. late reports a
// probe still running after udpCheckWait, for openLateUDP once the network
// is open. An address that needs more proof (udpLeftExit) is late as well:
// the network does not wait for it. No outcome fails the check.
func (s *Server) checkUDPRoute(ctx context.Context, client *cage.GateClient, cfg cage.Config, checking cage.GateStatus, run *udpProbeRun, exits []string) (late bool) {
	if run == nil {
		return false
	}
	s.mu.Lock()
	if s.udpRoute.revision != cfg.ProxyRevision {
		s.udpRoute.revision, s.udpRoute.failures = cfg.ProxyRevision, 0
	}
	s.udpRoute.openedAt = time.Time{}
	s.mu.Unlock()
	timer := time.NewTimer(time.Until(run.started.Add(udpCheckWait)))
	defer timer.Stop()
	select {
	case <-run.done:
	case <-ctx.Done():
		return false
	case <-timer.C:
		s.udpUnsettled()
		return true
	}
	route, reason := udpVerdict(run, exits)
	if reason == udpOtherExit && cfg.ExitPolicy.Normalized().Mode != "static" {
		s.udpUnsettled()
		return true
	}
	if route != nil {
		if _, err := s.setGateUDP(ctx, client, checking, route); err != nil {
			run.err, reason = err, udpRefused
		}
	}
	s.udpProbed(run, "check", reason)
	return false
}

// udpUnsettled: the verdict of an earlier check no longer holds and the one
// of this check is still to come.
func (s *Server) udpUnsettled() {
	s.mu.Lock()
	s.udpRoute.checkedAt, s.udpRoute.openedAt = time.Time{}, time.Time{}
	s.mu.Unlock()
}

// openLateUDP opens UDP on an open network once the check's probe, which the
// check did not wait for, passes.
func (s *Server) openLateUDP(client *cage.GateClient, cfg cage.Config, open cage.GateStatus, run *udpProbeRun, exits []string) {
	ctx, done, err := s.beginActivity(context.Background())
	if err != nil {
		run.cancel()
		return
	}
	go func() {
		defer done()
		select {
		case <-run.done:
		case <-ctx.Done():
			run.cancel()
			return
		}
		s.applyUDPVerdict(ctx, client, cfg, open, run, "check", exits)
	}()
}

// applyUDPVerdict gives a finished probe's outcome to a gate that is open.
func (s *Server) applyUDPVerdict(ctx context.Context, client *cage.GateClient, cfg cage.Config, open cage.GateStatus, run *udpProbeRun, stage string, exits []string) {
	route, reason := udpVerdict(run, exits)
	if reason == udpOtherExit && s.udpLeftExit(ctx, cfg, open, run.result.IPs) {
		route, reason = &run.result.Route, ""
	}
	if ctx.Err() != nil {
		return
	}
	if route != nil || open.UDP {
		state, err := s.setGateUDP(ctx, client, open, route)
		if errors.Is(err, cage.ErrObservationSuperseded) {
			return // another transition owns the gate, and probes by itself
		}
		if err != nil {
			run.err = errors.Join(run.err, err)
			if route != nil {
				reason = udpRefused
			}
		} else {
			s.publishGate(state)
			s.syncBrowserUDP()
		}
	}
	s.udpProbed(run, stage, reason)
}

// followUDPRoute is the exit monitor's UDP part, after it renewed the lease:
// exit is the address TCP leaves from now. An open UDP is measured on every
// round. One lost round is measured again at once before UDP ends; datagrams
// not proven to leave from the exit end it on the first.
func (s *Server) followUDPRoute(ctx context.Context, client *cage.GateClient, cfg cage.Config, exit string, now bool) {
	s.syncBrowserUDP()
	s.mu.Lock()
	gate := s.safety.Gate
	due := gate != nil && gate.Mode == cage.GateOpen && gate.SupportsUDP && exit != "" && s.udpWantedLocked() &&
		s.udpRoute.probing == 0 && (gate.UDP || now || !time.Now().Before(s.udpRoute.next))
	s.mu.Unlock()
	if !due {
		return
	}
	open, exits := *gate, []string{exit}
	for attempt := 0; ; attempt++ {
		run := s.startUDPProbe(ctx, cfg, open)
		if run == nil {
			return
		}
		<-run.done
		if ctx.Err() != nil {
			return
		}
		if route, reason := udpVerdict(run, exits); route == nil && open.UDP && reason != udpOtherExit && attempt == 0 {
			continue
		}
		s.applyUDPVerdict(ctx, client, cfg, open, run, "monitor", exits)
		return
	}
}

// udpSwitched follows the switch on an open network: off ends UDP at once,
// on probes the route now. TCP connections stay either way.
func (s *Server) udpSwitched(old, next Preferences) {
	if old.UDPOff == next.UDPOff {
		return
	}
	s.mu.Lock()
	s.udpRoute.failures, s.udpRoute.next = 0, time.Time{}
	exit := s.safety.ExitIP
	s.mu.Unlock()
	client, err := s.gateClient()
	if err != nil {
		return // no gate runs: the next check reads the switch
	}
	if !next.UDPOff {
		cfg, err := loadConfig(s.configPath)
		if err != nil {
			return
		}
		ctx, done, err := s.beginActivity(context.Background())
		if err != nil {
			return
		}
		go func() { defer done(); s.followUDPRoute(ctx, client, cfg, exit, true) }()
		return
	}
	ctx, cancel := s.controlContext()
	defer cancel()
	// A grant between the status and the change owns a newer epoch.
	for range 3 {
		state, err := client.Status(ctx)
		if err != nil || state.Mode == cage.GateClosed || !state.SupportsUDP {
			return
		}
		state, err = s.setGateUDP(ctx, client, state, nil)
		if errors.Is(err, cage.ErrObservationSuperseded) {
			continue
		}
		if err != nil {
			_ = diagnostics.New(s.profile).Record("warn", "safety-probe", "stage=udp during=switch error="+err.Error())
			return
		}
		s.publishGate(state)
		s.syncBrowserUDP()
		return
	}
}
