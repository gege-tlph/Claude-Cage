package workbench

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// Keep the real request, job, source persistence and gate-control paths. Only
// external subscription traffic and the installed proxy process are replaced.
func pendingProxyApply(t *testing.T) (*Server, *cage.EgressGate, <-chan struct{}, func()) {
	t.Helper()
	s, gate := interfaceMonitorServer(t)
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	p.Sources[0].URL = "https://subscription.example/nodes"
	p.Sources[0].Interval = 1
	p.Sources[0].Updated = time.Now().Add(-2 * time.Hour)
	p.Sources[0].Attempted = p.Sources[0].Updated
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	validate, start, fetch, running := validateProxyCore, startProxyCore, fetchProxySource, proxyCoreRunning
	t.Cleanup(func() {
		validateProxyCore, startProxyCore, fetchProxySource, proxyCoreRunning = validate, start, fetch, running
	})
	// A pause closes the network and leaves the core running.
	proxyCoreRunning = func(context.Context, string, managedproxy.Store) bool { return true }
	validateProxyCore = func(_ context.Context, profile string, candidate managedproxy.Store) error {
		_, err := candidate.Runtime(profile)
		return err
	}
	fetchProxySource = func(_ context.Context, _ *http.Client, _ string) ([]byte, string, error) {
		return []byte(`proxies: [{name: qa, type: socks5, server: 192.0.2.1, port: 1, password: updated-test-value}]`), "", nil
	}
	started, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	finish := func() { once.Do(func() { close(release) }) }
	startProxyCore = func(ctx context.Context, _ string, _ managedproxy.Store) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	t.Cleanup(func() { finish(); s.op.Lock(); s.op.Unlock() })
	return s, gate, started, finish
}

func awaitProxyStart(t *testing.T, started <-chan struct{}) {
	t.Helper()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("proxy application did not reach core startup")
	}
}

func pauseProxyNetwork(t *testing.T, s *Server) {
	t.Helper()
	if w := request(s, "POST", "/api/safety/close", s.origin, "{}", true); w.Code != 200 {
		t.Fatalf("pause rejected: %d %s", w.Code, w.Body.String())
	}
}

func assertProxyStayedPaused(t *testing.T, s *Server, gate *cage.EgressGate) {
	t.Helper()
	s.op.Lock()
	defer s.op.Unlock()
	s.mu.Lock()
	paused, job := s.networkPaused, s.jobs.snapshot()
	s.mu.Unlock()
	if job.Running || job.Error != "" {
		t.Fatalf("proxy update did not complete: %+v", job)
	}
	if !paused || gate.Status().Mode != cage.GateClosed {
		t.Fatal("proxy update revoked manual pause")
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil || p.Revision == "test-revision" {
		t.Fatal("proxy update did not persist a new revision", err)
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil || gate.Status().Configuration != cfg.Fingerprint() {
		t.Fatal("paused gate was not synchronized to the applied proxy", err)
	}
}

// A scheduled update through the node, or of the Ferry source through its
// 前置, waits for the applied core without recording a failure; one over this
// computer's network goes as before.
func TestAutomaticSubscriptionWaitsForAppliedCore(t *testing.T) {
	for _, via := range []string{"node", "ferry", "host"} {
		t.Run(via, func(t *testing.T) {
			s, _, started, finish := pendingProxyApply(t)
			pauseProxyNetwork(t, s)
			before, err := managedproxy.Load(s.profile)
			if err != nil {
				t.Fatal(err)
			}
			switch via {
			case "node":
				s.mu.Lock()
				s.preferences.SubscriptionsViaNode = true
				s.mu.Unlock()
			case "ferry":
				if err := saveFerryState(s.profile, ferryState{Source: before.Sources[0].ID}); err != nil {
					t.Fatal(err)
				}
			}
			running := false
			proxyCoreRunning = func(context.Context, string, managedproxy.Store) bool { return running }
			assertDeferred := func() {
				t.Helper()
				s.op.Lock()
				s.refreshProxySubscriptions()
				s.op.Unlock()
				if job := s.jobs.snapshot(); job.ID != "" {
					t.Fatalf("started a subscription job before the route was ready: %+v", job)
				}
				after, err := managedproxy.Load(s.profile)
				if err != nil || !after.Sources[0].Attempted.Equal(before.Sources[0].Attempted) || after.Sources[0].Error != "" {
					t.Fatalf("deferral changed the source or delayed the next refresh: %v", err)
				}
			}
			if via != "host" {
				assertDeferred() // The core is not answering during startup.
				running = true
				if via == "ferry" {
					cfg, err := loadConfig(s.configPath)
					if err != nil {
						t.Fatal(err)
					}
					saved := cfg.ProxyRevision
					cfg.ProxyRevision = "stale"
					if err := writePrivate(s.configPath, cfg); err != nil {
						t.Fatal(err)
					}
					assertDeferred() // A core answering for an unapplied route is not enough.
					cfg.ProxyRevision = saved
					if err := writePrivate(s.configPath, cfg); err != nil {
						t.Fatal(err)
					}
					// The Ferry download itself goes through ferrySourceClient;
					// the follow and import paths have their own tests.
					return
				}
			}
			s.op.Lock()
			s.refreshProxySubscriptions()
			s.op.Unlock()
			if job := s.jobs.snapshot(); job.ID == "" {
				t.Fatal("the scheduled update did not start")
			}
			if via == "node" {
				awaitProxyStart(t, started)
			}
			finish()
			if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
				t.Fatalf("scheduled update did not complete: %s", job.Error)
			}
		})
	}
}

func TestAutomaticSubscriptionUpdatePreservesManualPause(t *testing.T) {
	for _, pauseBefore := range []bool{true, false} {
		name := "paused before automatic refresh"
		if !pauseBefore {
			name = "paused while automatic refresh applies"
		}
		t.Run(name, func(t *testing.T) {
			s, gate, started, finish := pendingProxyApply(t)
			if pauseBefore {
				pauseProxyNetwork(t, s)
			}
			s.op.Lock()
			s.refreshProxySubscriptions()
			s.op.Unlock()
			awaitProxyStart(t, started)
			if !pauseBefore {
				pauseProxyNetwork(t, s)
			}
			finish()
			assertProxyStayedPaused(t, s, gate)
			p, _ := managedproxy.Load(s.profile)
			if p.Sources[0].Nodes[0].Config["password"] != "updated-test-value" {
				t.Fatal("automatic refresh did not consume the new subscription")
			}
		})
	}
}

func TestManualProxySelectionHonorsLaterPause(t *testing.T) {
	s, gate, started, finish := pendingProxyApply(t)
	pauseProxyNetwork(t, s)
	p, _ := managedproxy.Load(s.profile)
	if w := request(s, "POST", "/api/proxy/select", s.origin, `{"node_id":"`+p.Selected+`"}`, true); w.Code != 200 {
		t.Fatalf("selection rejected: %d %s", w.Code, w.Body.String())
	}
	awaitProxyStart(t, started)
	pauseProxyNetwork(t, s)
	finish()
	assertProxyStayedPaused(t, s, gate)
	reloaded := reloadedIntentServer(t, s)
	if err := reloaded.restoreNetworkIntent(); err != nil || !reloaded.networkPaused {
		t.Fatal("later manual pause was not durable", err)
	}
}

func TestProxyApplyReportsSavedNodeWhenGateCannotSynchronize(t *testing.T) {
	s, gate, started, finish := pendingProxyApply(t)
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	// A real environment setting requires a restart, even when the proxy core
	// itself was applied successfully. The selected node must not be rolled back.
	cfg.Timezone = "Asia/Tokyo"
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	p, _ := managedproxy.Load(s.profile)
	if w := request(s, "POST", "/api/proxy/select", s.origin, `{"node_id":"`+p.Selected+`"}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	awaitProxyStart(t, started)
	finish()
	job := awaitJobIdle(t, &s.jobs)
	if !job.SettingsSaved || !strings.Contains(job.Error, "代理节点已保存") || gate.Status().Mode != cage.GateClosed {
		t.Fatal("failed synchronization concealed the saved node or opened the gate", job)
	}
	saved, err := managedproxy.Load(s.profile)
	if err != nil || saved.Revision == p.Revision || saved.Selected != p.Selected || !s.vmRunning() {
		t.Fatal("failed synchronization rolled back the node or restarted the environment", err)
	}
}

func TestManualProxySelectionMayResumeExistingPause(t *testing.T) {
	s, _, started, finish := pendingProxyApply(t)
	pauseProxyNetwork(t, s)
	// No VM is running in this case, so selecting a node may prepare networking
	// without trying to start a real guest as part of this unit test.
	path := filepath.Join(s.profile, "state", "lima", cage.InstanceName(s.profile, s.environmentDir()), "cage-running.json")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	p, _ := managedproxy.Load(s.profile)
	if w := request(s, "POST", "/api/proxy/select", s.origin, `{"node_id":"`+p.Selected+`"}`, true); w.Code != 200 {
		t.Fatalf("selection rejected: %d %s", w.Code, w.Body.String())
	}
	awaitProxyStart(t, started)
	finish()
	s.op.Lock()
	defer s.op.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.jobs.snapshot().Running || s.jobs.snapshot().Error != "" || s.networkPaused {
		t.Fatalf("explicit selection failed to resume the existing pause: %+v", s.jobs.snapshot())
	}
	reloaded := reloadedIntentServer(t, s)
	if err := reloaded.restoreNetworkIntent(); err != nil || reloaded.networkPaused {
		t.Fatal("explicit node resume was not durable", err)
	}
}

// Saving a node's REALITY key exchange never ends a pause. A node nothing
// dials is only saved: the core keeps running, and an open network stays
// open. A node of the route restarts the core, and the pause still stays.
func TestEditNodeKeepsPauseAndRestartsOnlyForNodesInUse(t *testing.T) {
	const reality = "vless://0b1e2a3c-0000-4000-8000-000000000003@r.example.com:443?security=reality&pbk=private-test-key#R"
	setup := func(t *testing.T, onRoute bool) (*Server, *cage.EgressGate, *int, *int, string) {
		t.Helper()
		s, gate := interfaceMonitorServer(t)
		grantTestGate(t, gate)
		s.publishGate(gate.Status())
		p, err := managedproxy.Load(s.profile)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Import("订阅", "https://sub.example.com/x", []byte(reality), "remote", 0, ""); err != nil {
			t.Fatal(err)
		}
		node := p.Sources[len(p.Sources)-1].Nodes[0].ID
		if onRoute {
			p.Selected = node
		}
		if err := p.Save(s.profile); err != nil {
			t.Fatal(err)
		}
		validate, start, running, check, core := validateProxyCore, startProxyCore, proxyCoreRunning, safetyCheckAfterApply, proxyCorePath
		t.Cleanup(func() {
			validateProxyCore, startProxyCore, proxyCoreRunning, safetyCheckAfterApply, proxyCorePath = validate, start, running, check, core
		})
		proxyCorePath = func() (string, error) { return "mihomo", nil }
		proxyCoreRunning = func(context.Context, string, managedproxy.Store) bool { return true }
		validateProxyCore = func(_ context.Context, profile string, candidate managedproxy.Store) error {
			_, err := candidate.Runtime(profile)
			return err
		}
		starts, checks := 0, 0
		startProxyCore = func(context.Context, string, managedproxy.Store) error { starts++; return nil }
		safetyCheckAfterApply = func(*Server) error { checks++; return nil }
		return s, gate, &starts, &checks, node
	}
	edit := func(t *testing.T, s *Server, node string) managedproxy.Store {
		t.Helper()
		body := `{"id":"remote","node_id":"` + node + `","reality_mlkem":"off"}`
		if w := request(s, "POST", "/api/proxy/edit-node", s.origin, body, true); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
			t.Fatal(job.Error)
		}
		p, err := managedproxy.Load(s.profile)
		if err != nil {
			t.Fatal(err)
		}
		saved, _ := p.Find(node)
		if saved.RealityMLKEM == nil || *saved.RealityMLKEM {
			t.Fatal("the key exchange was not saved")
		}
		return p
	}
	paused := func(s *Server) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.networkPaused
	}

	t.Run("node nothing dials, paused", func(t *testing.T) {
		s, gate, starts, checks, node := setup(t, false)
		pauseProxyNetwork(t, s)
		p := edit(t, s, node)
		if !paused(s) || gate.Status().Mode != cage.GateClosed {
			t.Fatal("saving the node ended the pause")
		}
		if *starts != 0 || *checks != 0 || p.Revision != "test-revision" {
			t.Fatalf("the core was restarted: %d starts, %d checks, revision %q", *starts, *checks, p.Revision)
		}
	})
	t.Run("node nothing dials, network open", func(t *testing.T) {
		s, gate, starts, checks, node := setup(t, false)
		before := gate.Status()
		edit(t, s, node)
		if after := gate.Status(); after.Mode != cage.GateOpen || after.Epoch != before.Epoch {
			t.Fatalf("saving a node nothing dials closed the network: %+v", after)
		}
		if *starts != 0 || *checks != 0 {
			t.Fatalf("the core was restarted: %d starts, %d checks", *starts, *checks)
		}
	})
	t.Run("source nothing dials removed, network open", func(t *testing.T) {
		s, gate, starts, checks, node := setup(t, false)
		before := gate.Status()
		if w := request(s, "POST", "/api/proxy/delete", s.origin, `{"id":"remote"}`, true); w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
			t.Fatal(job.Error)
		}
		p, err := managedproxy.Load(s.profile)
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := p.Find(node); ok || p.Revision != "test-revision" {
			t.Fatalf("the source is still there (%v), or was applied: revision %q", ok, p.Revision)
		}
		if after := gate.Status(); after.Mode != cage.GateOpen || after.Epoch != before.Epoch || *starts != 0 || *checks != 0 {
			t.Fatalf("removing a source nothing dials cut the network off: %+v, %d starts, %d checks", after, *starts, *checks)
		}
	})
	t.Run("node of the route, paused", func(t *testing.T) {
		s, gate, starts, checks, node := setup(t, true)
		pauseProxyNetwork(t, s)
		p := edit(t, s, node)
		if *starts != 1 || p.Revision == "test-revision" {
			t.Fatalf("the route's node was not applied: %d starts, revision %q", *starts, p.Revision)
		}
		if !paused(s) || gate.Status().Mode != cage.GateClosed || *checks != 0 {
			t.Fatalf("applying the route's node ended the pause: %d checks", *checks)
		}
	})
}
