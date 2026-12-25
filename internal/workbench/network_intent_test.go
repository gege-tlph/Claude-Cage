package workbench

import (
	"context"
	"encoding/json"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

func reloadedIntentServer(t *testing.T, previous *Server) *Server {
	t.Helper()
	reloaded := &Server{profile: previous.profile, configPath: previous.configPath, origin: previous.origin, token: previous.token, session: previous.session, preferences: previous.preferences}
	return reloaded
}

func TestReloadedManualPauseSurvivesAutomaticSubscriptionRefresh(t *testing.T) {
	for _, record := range []string{"saved", "corrupt", "missing"} {
		t.Run(record, func(t *testing.T) {
			original, gate, started, finish := pendingProxyApply(t)
			pauseProxyNetwork(t, original)
			intentPath := filepath.Join(original.profile, "network-intent.json")
			if record == "corrupt" {
				if err := os.WriteFile(intentPath, []byte(`{"paused":false}`), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if record == "missing" {
				if err := os.Remove(intentPath); err != nil {
					t.Fatal(err)
				}
			}
			reloaded := reloadedIntentServer(t, original)
			err := reloaded.restoreNetworkIntent()
			if record == "corrupt" {
				if err == nil {
					t.Fatal("corrupt intent was accepted")
				}
			} else if err != nil {
				t.Fatal(err)
			}
			if !reloaded.networkPaused {
				t.Fatal("service reload discarded manual pause")
			}
			if record == "saved" {
				if err := host.CheckPrivateFile(intentPath); err != nil {
					t.Fatal("intent is not private", err)
				}
				if reloaded.safety.pauseVersion != original.safety.pauseVersion {
					t.Fatal("pause generation was lost")
				}
			}
			reloaded.op.Lock()
			reloaded.refreshProxySubscriptions()
			reloaded.op.Unlock()
			awaitProxyStart(t, started)
			finish()
			assertProxyStayedPaused(t, reloaded, gate)
			again := reloadedIntentServer(t, reloaded)
			_ = again.restoreNetworkIntent()
			if !again.networkPaused {
				t.Fatal("automatic refresh persisted a resume")
			}
		})
	}
}

func TestExplicitResumePersistsAcrossServiceReload(t *testing.T) {
	for _, kind := range []string{"start", "safety", "restore"} {
		t.Run(kind, func(t *testing.T) {
			s, gate := interfaceMonitorServer(t)
			pauseProxyNetwork(t, s)
			finished := make(chan struct{})
			response := httptest.NewRecorder()
			s.launch(response, kind, func() error { close(finished); return nil })
			if response.Code != 200 {
				t.Fatal(response.Code, response.Body.String())
			}
			select {
			case <-finished:
			case <-time.After(3 * time.Second):
				t.Fatal("explicit resume job did not finish")
			}
			s.op.Lock()
			s.op.Unlock()
			reloaded := reloadedIntentServer(t, s)
			if err := reloaded.restoreNetworkIntent(); err != nil {
				t.Fatal(err)
			}
			if reloaded.networkPaused {
				t.Fatal("explicit resume was not persisted")
			}
			if gate.Status().Mode != cage.GateClosed {
				t.Fatal("recording intent itself granted networking")
			}
		})
	}
}

func TestPauseAndResumeStorageFailuresKeepGateClosed(t *testing.T) {
	for _, operation := range []string{"pause", "resume"} {
		t.Run(operation, func(t *testing.T) {
			s, gate := grantedToolUpdateServer(t)
			s.setJobForTest(Job{})
			if err := os.Mkdir(filepath.Join(s.profile, "network-intent.json"), 0700); err != nil {
				t.Fatal(err)
			}
			var response *httptest.ResponseRecorder
			if operation == "pause" {
				response = request(s, "POST", "/api/safety/close", s.origin, "{}", true)
			} else {
				response = httptest.NewRecorder()
				s.launch(response, "start", func() error { t.Error("resume ran without durable intent"); return nil })
			}
			if response.Code != 400 || !strings.Contains(response.Body.String(), "无法保存") {
				t.Fatalf("storage failure not reported: %d %s", response.Code, response.Body.String())
			}
			if !s.networkPaused || gate.Status().Mode != cage.GateClosed {
				t.Fatal("storage failure left external networking enabled")
			}
		})
	}
}

func TestQueuedSettingsApplyCannotClearLaterPersistentPause(t *testing.T) {
	s, gate := interfaceMonitorServer(t)
	pauseProxyNetwork(t, s)
	// Keep the real settings write, but there is no live VM to stop in this fixture.
	if err := os.Remove(filepath.Join(s.profile, "state", "lima", cage.InstanceName(s.profile, s.environmentDir()), "cage-running.json")); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Timezone = "Asia/Tokyo"
	next := savedProfile{Config: cfg, Preferences: s.preferences}
	finished := make(chan error, 1)
	s.op.Lock()
	response := httptest.NewRecorder()
	s.launch(response, "settings", func() error { err := s.apply(next, false); finished <- err; return err })
	if response.Code != 200 {
		s.op.Unlock()
		t.Fatal(response.Code)
	}
	pauseProxyNetwork(t, s)
	s.op.Unlock()
	select {
	case err := <-finished:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("settings apply did not finish")
	}
	s.op.Lock()
	s.op.Unlock()
	if !s.networkPaused || gate.Status().Mode != cage.GateClosed {
		t.Fatal("older settings action cleared a later pause")
	}
	reloaded := reloadedIntentServer(t, s)
	if err := reloaded.restoreNetworkIntent(); err != nil {
		t.Fatal(err)
	}
	if !reloaded.networkPaused {
		t.Fatal("older settings action persisted a resume")
	}
	actual, err := loadConfig(s.configPath)
	if err != nil || actual.Timezone != "Asia/Tokyo" {
		t.Fatal("settings did not complete", err)
	}
}

// Saving settings restarts a running environment, but only the user's own
// request to go online ends a pause.
func TestSavingSettingsKeepsAPause(t *testing.T) {
	timezone := func(v *savedProfile) { v.Config.Timezone = "Asia/Tokyo" }
	draft := func(v *savedProfile) {
		v.Config.ExitPolicy = cage.ExitPolicy{Mode: "static", IP: "8.8.8.8"}
	}
	for _, tc := range []struct {
		name            string
		edit            func(*savedProfile)
		stopped, online bool
		validate, draft bool
	}{
		{name: "running environment", edit: timezone},
		{name: "stopped environment", edit: timezone, stopped: true},
		{name: "static address to verify later", edit: draft, validate: true, draft: true},
		{name: "network not paused", edit: timezone, online: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gate := startReadyServer(t)
			fakeStopCage(t, s, false)
			binding, running := proxyBindingMatches, proxyCoreRunning
			t.Cleanup(func() { proxyBindingMatches, proxyCoreRunning = binding, running })
			proxyBindingMatches = func(context.Context, string, string, managedproxy.NodeScope) bool { return true }
			proxyCoreRunning = func(context.Context, string, managedproxy.Store) bool { return true }
			if tc.stopped {
				if err := os.Remove(filepath.Join(s.instanceDir(), "cage-running.json")); err != nil {
					t.Fatal(err)
				}
			}
			if !tc.online {
				if err := s.pauseNetworkNow("paused by the user"); err != nil {
					t.Fatal(err)
				}
			}
			version := s.safety.pauseVersion
			cfg, err := loadConfig(s.configPath)
			if err != nil {
				t.Fatal(err)
			}
			// The core runs with the DNS of the settings: a start leaves it.
			p, err := managedproxy.Load(s.profile)
			if err != nil {
				t.Fatal(err)
			}
			p.GuestDNS, p.BootstrapDNS = cfg.DNSEndpoints(), cfg.BootstrapEndpoints()
			if err = p.Save(s.profile); err != nil {
				t.Fatal(err)
			}
			next := savedProfile{Config: cfg, Preferences: s.preferences}
			tc.edit(&next)
			if _, err := s.submitJob("settings", func() error { return s.applyWithOptions(next, tc.validate, tc.draft) }); err != nil {
				t.Fatal(err)
			}
			job := awaitJobIdle(t, &s.jobs)
			saved, err := loadConfig(s.configPath)
			if err != nil || saved.Timezone != next.Config.Timezone || saved.ExitPolicy.Mode != next.Config.ExitPolicy.Mode || saved.ExitPolicy.IP != next.Config.ExitPolicy.IP || !job.SettingsSaved {
				t.Fatalf("settings not saved: %v, %+v", err, job)
			}
			if gate.Status().Mode != cage.GateClosed {
				t.Fatal("network opened")
			}
			if tc.online {
				// The restart ends in the full check, as before.
				if s.networkPaused || !strings.Contains(job.Message, "联网检查未通过") {
					t.Fatalf("no check after the restart: %+v", job)
				}
				return
			}
			if tc.draft {
				if job.Message != "已保存待验证的静态 IP" {
					t.Fatalf("draft: %+v", job)
				}
			} else if job.Error != "" || job.Message != "设置已应用" {
				t.Fatalf("save reported a failure: %+v", job)
			}
			if !s.networkPaused || s.safety.pauseVersion != version {
				t.Fatal("saving settings ended the pause")
			}
			reloaded := reloadedIntentServer(t, s)
			if err := reloaded.restoreNetworkIntent(); err != nil || !reloaded.networkPaused {
				t.Fatalf("a resume was recorded: %v", err)
			}
		})
	}
}

// The status says since when the user keeps the network paused, also after
// Cage started again. A pause that comes with stopping the environment has no
// such time, and does not take that of a pause before it.
func TestStatusTellsSinceWhenTheUserPausedTheNetwork(t *testing.T) {
	s, _ := grantedToolUpdateServer(t)
	s.setJobForTest(Job{})
	since := func(s *Server) time.Time {
		t.Helper()
		response := httptest.NewRecorder()
		s.status(response, httptest.NewRequest("GET", "/api/status", nil))
		var status struct {
			At time.Time `json:"network_paused_at"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		return status.At
	}
	if at := since(s); !at.IsZero() {
		t.Fatalf("an open network is paused since %v", at)
	}
	if err := s.pauseNetworkNow("正在停止环境"); err != nil {
		t.Fatal(err)
	}
	if at := since(s); !s.networkPaused || !at.IsZero() {
		t.Fatalf("a stop's pause: paused = %v since %v", s.networkPaused, at)
	}

	before := time.Now().Truncate(time.Second)
	response := httptest.NewRecorder()
	s.pauseNetwork(response, httptest.NewRequest("POST", "/api/safety/close", nil))
	paused := since(s)
	if response.Code != http.StatusOK || paused.Before(before) || paused.After(time.Now()) {
		t.Fatalf("the user's pause: %d, since %v", response.Code, paused)
	}
	if err := s.pauseNetworkNow("正在停止环境"); err != nil {
		t.Fatal(err)
	}
	if at := since(s); !at.Equal(paused) {
		t.Fatalf("after a stop: since %v, want %v", at, paused)
	}
	reloaded := reloadedIntentServer(t, s)
	if err := reloaded.restoreNetworkIntent(); err != nil {
		t.Fatal(err)
	}
	if !reloaded.networkPaused || !reloaded.networkPausedAt.Equal(paused) {
		t.Fatalf("after Cage started again: paused = %v since %v, want %v", reloaded.networkPaused, reloaded.networkPausedAt, paused)
	}

	s.mu.Lock()
	err := s.saveNetworkIntentLocked(false)
	s.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.pauseNetworkNow("正在停止环境"); err != nil {
		t.Fatal(err)
	}
	if at := since(s); !at.IsZero() {
		t.Fatalf("a stop's pause after the user resumed: since %v", at)
	}
}
