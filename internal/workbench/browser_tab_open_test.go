package workbench

// Upstream open PR #1645 (not merged upstream), adapted: a browser sample that
// timed out while a tab was opening keeps the lease (#1571).

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func tabOpenMonitorServer(t *testing.T) (*Server, *cage.EgressGate) {
	t.Helper()
	s := testServer(t)
	if _, err := guestprofile.Create(s.profile, guestprofile.Options{}); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	proxy, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	proxy.Port = listener.Addr().(*net.TCPAddr).Port
	if err = proxy.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	cfg.ProxyURL = proxy.Endpoint()
	cfg.ExitPolicy = cage.ExitPolicy{Mode: "dynamic", Scope: "any", CountryCode: "US"}
	if err = writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(s.profile, "state", "lima", cage.InstanceName(s.profile, s.environmentDir()))
	if err = os.MkdirAll(filepath.Join(s.profile, "proxy"), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(s.profile, "proxy", "config.yaml"), []byte("mixed-port: "+strconv.Itoa(proxy.Port)+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = writePrivate(filepath.Join(dir, "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	gate, err := cage.NewEgressGate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	stop, err := cage.StartGateControl(s.configPath, dir, gate)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	if err = gate.BeginCheck(); err != nil {
		t.Fatal(err)
	}
	grantTestGate(t, gate)
	s.ready = true
	s.publishGate(gate.Status())
	s.safety.VerifiedAt = time.Now().Add(-time.Minute)
	s.locations = map[string]Location{"8.8.8.8": {IP: "8.8.8.8", Country: "United States", CountryCode: "US", CheckedAt: time.Now()}}
	generated, loadable := true, true
	offset := 0
	observation := guestObservation{
		TZ: cfg.Timezone, SystemTimezone: cfg.Timezone, Lang: cfg.Locale, LCAll: cfg.Locale,
		LocaleValid: true, LocaleGenerated: &generated, LocaleLoadable: &loadable,
		UTCOffsetExpected: &offset, UTCOffsetActual: &offset, UTCOffsetSystem: &offset,
	}
	s.safetyProbeControl = func(context.Context, string) ([]byte, error) {
		return json.Marshal(observation)
	}
	return s, gate
}

func attachBrowserFixture(t *testing.T, s *Server, handler http.HandlerFunc) *atomic.Int32 {
	t.Helper()
	var requests atomic.Int32
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		handler(w, r)
	}))
	t.Cleanup(guest.Close)
	s.browserControl = newBrowserClient(t.Context())
	t.Cleanup(s.browserControl.close)
	s.browserControl.http.Transport.(*http.Transport).DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, strings.TrimPrefix(guest.URL, "http://"))
	}
	return &requests
}

func TestTabOpenKeepsEgressWhenBrowserControlBlips(t *testing.T) {
	for _, tc := range []struct {
		name       string
		status     int
		body       string
		opening    bool
		wantOpen   bool
		wantReason string
	}{
		{
			name:     "structured timeout while a tab is opening",
			status:   503,
			body:     `{"error":"secret-token","stage":"create_target","code":"cdp_timeout"}`,
			opening:  true,
			wantOpen: true,
		},
		{
			name:     "legacy timeout text while a tab is opening",
			status:   400,
			body:     `{"error":"Browser command timed out: Target.activateTarget"}`,
			opening:  true,
			wantOpen: true,
		},
		{
			name:       "timeout after the tab open has finished",
			status:     503,
			body:       `{"error":"浏览器控制命令超时","stage":"activate_target","code":"cdp_timeout"}`,
			wantReason: "浏览器控制命令超时",
		},
		{
			name:       "unclassified failure while a tab is opening",
			status:     400,
			body:       `{"error":"secret-token"}`,
			opening:    true,
			wantReason: "HTTP 400",
		},
		{
			name:       "audit command failure while a tab is opening",
			status:     500,
			body:       `{"error":"浏览器检测未能完成","stage":"attach_target","code":"internal"}`,
			opening:    true,
			wantReason: "HTTP 500",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, gate := tabOpenMonitorServer(t)
			before := gate.Status()
			attachBrowserFixture(t, s, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/audit" {
					t.Errorf("unexpected browser request %s", r.URL.Path)
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			if tc.opening {
				release := s.beginBrowserTabOpen()
				t.Cleanup(release)
			}
			s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) { return "8.8.8.8", nil })
			after := gate.Status()
			if tc.wantOpen {
				if after.Mode != cage.GateOpen || !after.Until.Equal(before.Until) || after.Epoch != before.Epoch {
					t.Fatalf("tab-open control failure closed egress: before=%+v after=%+v", before, after)
				}
				if s.currentNetworkErrorLocked() != transientBrowserSampleMessage {
					t.Fatalf("missing concrete recheck message: %q", s.currentNetworkErrorLocked())
				}
				data, err := os.ReadFile(filepath.Join(s.profile, "logs", "events.jsonl"))
				if err != nil || !strings.Contains(string(data), "result=deferred cause=cdp_timeout") || strings.Contains(string(data), "secret-token") {
					t.Fatalf("diagnostic missing the fixed code or leaked the guest body: %v %s", err, data)
				}
				records := monitorTimingRecords(t, s, "safety")
				if len(records) != 1 || records[0]["result"] != "browser_control_retry" {
					t.Fatalf("monitor result: %v", records)
				}
				return
			}
			if after.Mode != cage.GateClosed || !strings.Contains(after.Reason, tc.wantReason) {
				t.Fatalf("persistent failure did not close egress: %+v", after)
			}
		})
	}
}

func TestBrowserSettingsMismatchStillClosesDuringTabOpen(t *testing.T) {
	s, gate := tabOpenMonitorServer(t)
	attachBrowserFixture(t, s, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(browserObservation{Timezone: "Etc/UTC", ExpectedTimezone: "Etc/UTC", Language: "fr", Platform: "Linux x86_64"})
	})
	release := s.beginBrowserTabOpen()
	t.Cleanup(release)
	s.monitorSafetyWithProbe(func(context.Context, cage.Config) (string, error) { return "8.8.8.8", nil })
	after := gate.Status()
	if after.Mode != cage.GateClosed || !strings.Contains(after.Reason, "语言不一致") {
		t.Fatalf("a real browser mismatch stayed open: %+v", after)
	}
}

func TestBrowserControlRecheckRenewsAfterTabOpen(t *testing.T) {
	s, gate := tabOpenMonitorServer(t)
	var healthy atomic.Bool
	attachBrowserFixture(t, s, func(w http.ResponseWriter, _ *http.Request) {
		if !healthy.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"浏览器控制命令超时","stage":"create_target","code":"cdp_timeout"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(browserObservation{Timezone: "Etc/UTC", ExpectedTimezone: "Etc/UTC", Language: "en-US", Platform: "Linux x86_64"})
	})
	release := s.beginBrowserTabOpen()
	defer release()
	probe := func(context.Context, cage.Config) (string, error) { return "8.8.8.8", nil }
	before := gate.Status()
	s.monitorSafetyWithProbe(probe)
	if gate.Status().Mode != cage.GateOpen || !gate.Status().Until.Equal(before.Until) {
		t.Fatal("first blip closed egress", gate.Status())
	}
	healthy.Store(true)
	s.monitorSafetyWithProbe(probe)
	after := gate.Status()
	if after.Mode != cage.GateOpen || !after.Until.After(before.Until) {
		t.Fatalf("browser recovery did not renew the lease: before=%s after=%s", before.Until, after.Until)
	}
	if s.currentNetworkErrorLocked() != "" {
		t.Fatalf("recovered check kept the tab-open message: %q", s.currentNetworkErrorLocked())
	}
}

func TestTabOpenRetriesControllerThatHasNotStarted(t *testing.T) {
	s := testServer(t)
	s.ready = true
	s.credentials.Token = "guest-token"
	var requests *atomic.Int32
	requests = attachBrowserFixture(t, s, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if requests.Load() == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"Browser is starting"}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"tab-1"}`))
	})
	response := request(s, "POST", "/api/browser/new", s.origin, `{"url":"https://www.bing.com/"}`, true)
	if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "tab-1") {
		t.Fatalf("tab open did not retry a controller that was still starting: %d %s", response.Code, response.Body.String())
	}
	if requests.Load() != 2 {
		t.Fatalf("starting controller was tried %d times", requests.Load())
	}
}

func TestTabOpenTimeoutIsConcreteAndNotRetried(t *testing.T) {
	s := testServer(t)
	s.ready = true
	s.credentials.Token = "guest-token"
	requests := attachBrowserFixture(t, s, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":"Browser command timed out: Target.activateTarget","secret":"secret-token"}`))
	})
	response := request(s, "POST", "/api/browser/new", s.origin, `{"url":"https://www.bing.com/"}`, true)
	// The browser answered: a refusal for a known reason (409), not a lost
	// connection (502) that the interface would show as disconnected.
	if response.Code != http.StatusConflict || !strings.Contains(response.Body.String(), "浏览器控制命令超时") || strings.Contains(response.Body.String(), "secret-token") {
		t.Fatalf("timeout response: %d %s", response.Code, response.Body.String())
	}
	if requests.Load() != 1 {
		t.Fatalf("a command timeout was retried %d times", requests.Load())
	}
}

// Upstream d6fb5766: whether a failed browser sample keeps the network open,
// and whether a tab open is tried again, is decided by the error's type. The
// same sentence from anywhere else no longer counts.
func TestTransientBrowserFailureIsReadFromTheErrorType(t *testing.T) {
	starting := browserRejection{browserStarting{errors.New("打开网页失败：浏览器仍在启动。请等待启动完成后再操作。")}}
	for _, tc := range []struct {
		name               string
		err                error
		transient, notTook bool
	}{
		{"browser still starting", browserProbeError{starting}, true, true},
		{"502", serviceHTTPFailure("读取浏览器设置", http.StatusBadGateway), true, false},
		{"503", serviceHTTPFailure("读取浏览器设置", http.StatusServiceUnavailable), true, false},
		{"504", serviceHTTPFailure("读取浏览器设置", http.StatusGatewayTimeout), true, false},
		{"500", serviceHTTPFailure("读取浏览器设置", http.StatusInternalServerError), false, false},
		{"same sentence, other source", errors.New("浏览器仍在启动；原因是环境里的服务没有响应（HTTP 502）"), false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := transientBrowserSampleFailure(tc.err); got != tc.transient {
				t.Fatalf("transient = %t, want %t", got, tc.transient)
			}
			if got := tabOpenNotTaken(tc.err); got != tc.notTook {
				t.Fatalf("not taken = %t, want %t", got, tc.notTook)
			}
		})
	}
	// The type adds nothing to what the user reads.
	if got := serviceHTTPFailure("传递文件", http.StatusBadGateway).Error(); strings.Contains(got, "service HTTP") {
		t.Fatalf("cause leaked into the message: %q", got)
	}
}
