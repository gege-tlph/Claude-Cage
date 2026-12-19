package workbench

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// #1424: another location provider that places a passing exit address
// elsewhere is a disagreement between providers, not an exit out of range,
// and the provider whose answer passed is asked first again.
func TestExitCheckKeepsTheProviderWhoseAnswerPassed(t *testing.T) {
	const ip = "8.8.8.8"
	s := testServer(t)
	var (
		mu       sync.Mutex
		connects []string
	)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		connects = append(connects, r.Host)
		mu.Unlock()
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer proxy.Close()
	cfg := cage.DefaultConfig()
	cfg.ProxyURL = proxy.URL
	cfg.ExitPolicy = cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "SG"}

	s.locations = map[string]Location{ip: {IP: ip, CountryCode: "SG", Source: "GeoJS", CheckedAt: time.Now()}}
	if state, message := s.checkExitPolicy(t.Context(), cfg, ip); state != cage.CheckPassed {
		t.Fatalf("%s %q", state, message)
	}
	if known, ok := s.exitPlacements.Get(ip); !ok || known.Source != "GeoJS" || known.CountryCode != "SG" {
		t.Fatalf("passing location not remembered: %+v", known)
	}

	// Another provider's answer from this check's own lookup serves its other
	// samples: Unknown, naming both, with no new lookup.
	s.locations[ip] = Location{IP: ip, CountryCode: "US", Source: "IP.SB", CheckedAt: time.Now()}
	if state, message := s.checkExitPolicy(t.Context(), cfg, ip); state != cage.CheckUnknown || message != "出口定位源不一致（上次 GeoJS：SG，本次 IP.SB：US）" {
		t.Fatalf("%s %q", state, message)
	}
	mu.Lock()
	looked := len(connects)
	mu.Unlock()
	if looked != 0 {
		t.Fatalf("a disagreeing answer of this check was looked up again %d times", looked)
	}
	// Kept longer, it is not reused: the lookup asks GeoJS first.
	s.locations[ip] = Location{IP: ip, CountryCode: "US", Source: "IP.SB", CheckedAt: time.Now().Add(-time.Minute)}
	if state, _ := s.checkExitPolicy(t.Context(), cfg, ip); state != cage.CheckUnknown {
		t.Fatalf("failed lookup gave %s", state)
	}
	mu.Lock()
	first := append([]string(nil), connects...)
	mu.Unlock()
	if len(first) == 0 || first[0] != "get.geojs.io:443" {
		t.Fatalf("lookup did not ask the passing provider first: %v", first)
	}

	// A fresh answer from another provider: Unknown, naming both.
	if state, message := s.checkExitLocation(cfg.ExitPolicy, ip, Location{IP: ip, CountryCode: "US", Source: "IP.SB"}); state != cage.CheckUnknown || message != "出口定位源不一致（上次 GeoJS：SG，本次 IP.SB：US）" {
		t.Fatalf("%s %q", state, message)
	}
	// The same provider changing its answer, or no earlier pass for an
	// address: the rule as it is.
	if state, message := s.checkExitLocation(cfg.ExitPolicy, ip, Location{IP: ip, CountryCode: "US", Source: "GeoJS"}); state != cage.CheckFailed || !strings.HasPrefix(message, "出口超出") {
		t.Fatalf("%s %q", state, message)
	}
	if state, _ := s.checkExitLocation(cfg.ExitPolicy, "8.8.4.4", Location{IP: "8.8.4.4", CountryCode: "US", Source: "IP.SB"}); state != cage.CheckFailed {
		t.Fatalf("an address with no earlier pass gave %s", state)
	}
	if known, _ := s.exitPlacements.Get(ip); known.Source != "GeoJS" {
		t.Fatalf("a failing answer replaced the passing one: %+v", known)
	}
}

// A settings probe or start that meets the disagreement reports it as it is.
func TestLocationProbeReportsDisagreeingProviders(t *testing.T) {
	const ip = "8.8.8.8"
	s := testServer(t)
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ExitPolicy = cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "SG"}
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	s.exitPlacements.Remember(cage.ExitLocation{IP: ip, CountryCode: "SG", Source: "ipwho.is", CheckedAt: time.Now()})
	loc := Location{IP: ip, CountryCode: "US", Source: "IP.SB", Timezone: "America/New_York", CheckedAt: time.Now()}
	if err := s.finishLocationProbe(t.Context(), &cage.GateStatus{}, cfg, loc, nil); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	reason := s.safety.Error
	s.mu.Unlock()
	if reason != "出口定位源不一致（上次 ipwho.is：SG，本次 IP.SB：US）" {
		t.Fatalf("reason = %q", reason)
	}
}
