package workbench

import (
	"context"
	"net/netip"
	"path/filepath"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// Only the A/B dial's clear answer turns the mode on, once per network
// within bindRelayRecheck, never with the switch off; turning the switch off
// forgets the verdict and applies the core again.
func TestBindRelayStartsOnlyOnTheProbesFinding(t *testing.T) {
	s, _ := appliedProxyHealthServer(t)
	if err := managedproxy.Write(filepath.Join(managedproxy.Dir(s.profile), "config.yaml"), []byte("interface-name: test-nic0\nproxies: []\n")); err != nil {
		t.Fatal(err)
	}
	var probes, reapplies int
	needed := false
	oldProbe, oldTargets, oldNetwork, oldReapply := probeBindRelay, bindRelayProbeTargets, bindRelayNetwork, reapplyForBindRelay
	t.Cleanup(func() {
		probeBindRelay, bindRelayProbeTargets, bindRelayNetwork, reapplyForBindRelay = oldProbe, oldTargets, oldNetwork, oldReapply
	})
	probeBindRelay = func(_ context.Context, name string, _ []netip.AddrPort) managedproxy.BindRelayProbe {
		probes++
		if name != "test-nic0" {
			t.Errorf("probed %q", name)
		}
		return managedproxy.BindRelayProbe{Needed: needed, Why: "test"}
	}
	bindRelayProbeTargets = func(string) []netip.AddrPort { return nil }
	network := "192.168.1.0/24"
	bindRelayNetwork = func(string) string { return network }
	reapplyForBindRelay = func(*Server) error { reapplies++; return nil }
	suspect := func() {
		t.Helper()
		s.bindRelaySuspected()
		if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
			t.Fatal(job)
		}
	}

	s.preferences.BindRelayOff = true
	suspect()
	if probes != 0 {
		t.Fatal("probed with the switch off")
	}
	s.preferences.BindRelayOff = false
	suspect()
	if probes != 1 || reapplies != 0 {
		t.Fatalf("no difference: probes=%d reapplies=%d", probes, reapplies)
	}
	if _, ok := managedproxy.LoadBindRelayVerdict(s.profile); ok {
		t.Fatal("verdict saved without a finding")
	}
	needed = true
	suspect()
	if probes != 1 {
		t.Fatal("same network checked again at once")
	}
	network = "10.0.0.0/24"
	suspect()
	v, ok := managedproxy.LoadBindRelayVerdict(s.profile)
	if probes != 2 || reapplies != 1 || !ok || v.Interface != "test-nic0" || v.Network != network {
		t.Fatalf("finding: probes=%d reapplies=%d verdict=%+v %v", probes, reapplies, v, ok)
	}

	oldInUse := bindRelayInUse
	t.Cleanup(func() { bindRelayInUse = oldInUse })
	bindRelayInUse = func(string) bool { return true }
	old := s.preferences
	next := old
	next.BindRelayOff = true
	// The settings job applies the node again itself (O-1): no job here.
	if !s.bindRelaySwitched(old, next) {
		t.Fatal("switching off in relay mode did not ask for the node to be applied again")
	}
	if _, ok := managedproxy.LoadBindRelayVerdict(s.profile); ok {
		t.Fatal("switching off kept the verdict")
	}
	if reapplies != 1 {
		t.Fatalf("switching off submitted its own apply: %d", reapplies)
	}
	if s.bindRelaySwitched(old, next) {
		t.Fatal("no verdict left, yet asked to apply again")
	}
}
