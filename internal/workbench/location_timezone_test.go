package workbench

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// countryAnswer is GeoJS's answer for an address it knows only to be in the
// US, and cityAnswer another provider's for the same address.
const (
	countryAnswer = `{"country":"United States","country_code":"US","ip":"8.8.8.8","latitude":"37.751","longitude":"-97.822","timezone":"America/Chicago"}`
	cityAnswer    = `{"success":true,"country":"United States","country_code":"US","ip":"8.8.8.8","city":"San Jose","timezone":"America/Los_Angeles"}`
)

// exitAnswers has every environment lookup find 8.8.8.8, the location
// providers answer with bodies by host, and records the hosts asked.
func exitAnswers(t *testing.T, bodies map[string]string) (*http.Client, *[]string) {
	t.Helper()
	hosts := &[]string{}
	client := &http.Client{Transport: browserTransport(func(r *http.Request) (*http.Response, error) {
		*hosts = append(*hosts, r.URL.Host)
		if body := bodies[r.URL.Host]; body != "" {
			return locationResponse(200, body), nil
		}
		return locationResponse(429, "{}"), nil
	})}
	old := probeEnvironmentLocation
	t.Cleanup(func() { probeEnvironmentLocation = old })
	probeEnvironmentLocation = func(ctx context.Context, _ cage.Config, options exitpolicy.LookupOptions) (Location, error) {
		return lookupLocation(ctx, client, net.ParseIP("8.8.8.8"), options)
	}
	return client, hosts
}

func saveTimezone(t *testing.T, s *Server, zone string) cage.Config {
	t.Helper()
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Timezone = zone
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

// The start goes on to its next step (the encrypted DNS check, which this
// fixture's proxy fails) whichever provider answers.
func TestStartTakesAnAutomaticTimezoneFromACity(t *testing.T) {
	country := map[string]string{"get.geojs.io": countryAnswer}
	usual := []string{"ipwho.is", "api.ip.sb", "ipwhois.app", "get.geojs.io", "ipapi.co"}
	for _, tc := range []struct {
		name, saved, want string
		answers           map[string]string
		manual            bool
		keeps             bool // a start that leaves the saved settings alone
		asked             []string
	}{
		{name: "a later provider names the city", saved: "America/New_York", want: "America/Los_Angeles", answers: map[string]string{"get.geojs.io": countryAnswer, "ipapi.co": cityAnswer}, asked: usual},
		{name: "no city, a zone of the country in use", saved: "America/Los_Angeles", want: "America/Los_Angeles", answers: country, asked: usual},
		{name: "no city, moved from another country", saved: "Asia/Tokyo", want: "America/Chicago", answers: country, asked: usual},
		{name: "a first start", saved: "Etc/UTC", want: "America/Chicago", answers: country, asked: usual},
		{name: "a time zone set by hand", saved: "Asia/Tokyo", want: "Asia/Tokyo", answers: country, manual: true, asked: usual[:4]},
		{name: "a start that takes no time zone", saved: "Asia/Tokyo", want: "Asia/Tokyo", answers: map[string]string{"get.geojs.io": countryAnswer, "ipapi.co": cityAnswer}, keeps: true, asked: usual[:4]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := firstStartWithIsolatedProxy(t)
			s.preferences.AutoTimezone, s.preferences.AutoLanguage = !tc.manual, true
			saveTimezone(t, s, tc.saved)
			_, hosts := exitAnswers(t, tc.answers)
			if _, err := s.submitJob("start", func() error { return s.startEnvironment(!tc.keeps) }); err != nil {
				t.Fatal(err)
			}
			s.jobs.workers.Wait()
			if job := s.jobs.snapshot(); !strings.Contains(job.Error, "加密 DNS") {
				t.Fatalf("the start did not go on past the exit check: %+v", job)
			}
			cfg, err := loadConfig(s.configPath)
			if err != nil || cfg.Timezone != tc.want || !tc.keeps && cfg.BrowserLanguage != "en-US" {
				t.Fatalf("saved zone %q and language %q, want %q (%v)", cfg.Timezone, cfg.BrowserLanguage, tc.want, err)
			}
			if !slices.Equal(*hosts, tc.asked) {
				t.Fatalf("asked %v, want %v", *hosts, tc.asked)
			}
		})
	}
}

// The settings page puts the check's zone into its form as it is. The save
// keeps that zone when no provider names a city any more.
func TestSettingsCheckAndSaveChooseOneTimezone(t *testing.T) {
	s := testServer(t)
	s.preferences.AutoTimezone = true
	setupUnreachableManagedProxy(t, s)
	old := saveTimezone(t, s, "America/New_York")
	oldPreflight := startPreflightProxy
	t.Cleanup(func() { startPreflightProxy = oldPreflight })
	startPreflightProxy = func(context.Context, string, managedproxy.Store, string) (*managedproxy.PreflightProxy, error) {
		return &managedproxy.PreflightProxy{Endpoint: "socks5://cage:onetime@127.0.0.1:19876"}, nil
	}
	answers := map[string]string{"get.geojs.io": countryAnswer, "ipapi.co": cityAnswer}
	exitAnswers(t, answers)

	view := settingsView(old, s.preferences)
	view.DNSBootstrapURLs = []string{"https://223.6.6.6/dns-query"}
	body, _ := json.Marshal(view)
	w := request(s, "POST", "/api/settings/probe", s.origin, string(body), true)
	var shown Location
	if err := json.Unmarshal(w.Body.Bytes(), &shown); w.Code != 200 || err != nil || shown.Timezone != "America/Los_Angeles" || shown.Source != "GeoJS" {
		t.Fatalf("check: %d %s", w.Code, w.Body)
	}

	delete(answers, "ipapi.co")
	view.Timezone = shown.Timezone
	next, prefs, err := proposedSettings(view, old, s.profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.apply(savedProfile{next, prefs}, true); err != nil {
		t.Fatal(err)
	}
	if cfg, err := loadConfig(s.configPath); err != nil || cfg.Timezone != "America/Los_Angeles" {
		t.Fatalf("saved zone %q (%v)", cfg.Timezone, err)
	}
}

// An exit check only shows the zone, so it does not go on to more providers.
func TestExitCheckShowsTheTimezoneInUse(t *testing.T) {
	s := testServer(t)
	client, hosts := exitAnswers(t, map[string]string{"get.geojs.io": countryAnswer, "ipapi.co": cityAnswer})
	cfg := cage.DefaultConfig()
	for _, tc := range []struct {
		saved, want string
		auto        bool
	}{
		{"America/Los_Angeles", "America/Los_Angeles", true},
		{"Asia/Tokyo", "America/Chicago", true},
		{"America/Los_Angeles", "America/Chicago", false},
	} {
		*hosts = nil
		cfg.Timezone = tc.saved
		loc, err := lookupLocation(t.Context(), client, net.ParseIP("8.8.8.8"), s.locationOptions(Preferences{AutoTimezone: tc.auto}, cfg, false))
		if err != nil || loc.Timezone != tc.want || slices.Contains(*hosts, "ipapi.co") {
			t.Fatalf("%+v: zone %q (%v), asked %v", tc, loc.Timezone, err, *hosts)
		}
	}
}
