package exitpolicy

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

// One body every provider accepts for 8.8.8.8.
const anyProviderJSON = `{"success":true,"ip":"8.8.8.8","country":"US","country_name":"United States","country_code":"US","timezone":"America/Los_Angeles"}`

func providerClient(hosts *[]string, answers func(host string) bool) *http.Client {
	return &http.Client{Transport: locationTransport(func(r *http.Request) (*http.Response, error) {
		*hosts = append(*hosts, r.URL.Host)
		if answers(r.URL.Host) {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(anyProviderJSON))}, nil
		}
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody}, nil
	})}
}

func TestLocationNamesTheProviderThatAnswered(t *testing.T) {
	names := ProviderNames()
	for host, want := range map[string]string{
		"ipwho.is": "ipwho.is", "api.ip.sb": "IP.SB", "ipwhois.app": "ipwhois.app",
		"get.geojs.io": "GeoJS", "ipapi.co": "ipapi.co", "ipinfo.io": "ipinfo.io",
	} {
		var hosts []string
		client := providerClient(&hosts, func(h string) bool { return h == host })
		loc, err := LookupWithOptions(context.Background(), client, net.ParseIP("8.8.8.8"), LookupOptions{IPInfoFallback: true})
		if err != nil || loc.Source != want || !names[loc.Source] {
			t.Fatalf("%s: source=%q err=%v (provider names %v)", host, loc.Source, err, names)
		}
	}
	if len(names) != len(providerNames) {
		t.Fatalf("provider names repeat: %v", providerNames)
	}
}

func TestLookupAsksTheFirstProviderFirst(t *testing.T) {
	defaults := []string{"ipwho.is", "api.ip.sb", "ipwhois.app", "get.geojs.io", "ipapi.co"}
	for _, tc := range []struct {
		name, first string
		fallback    bool
		want        []string
	}{
		{name: "none", want: defaults},
		{name: "unknown provider", first: "example", want: defaults},
		{name: "already first", first: "ipwho.is", want: defaults},
		{name: "a later provider", first: "GeoJS", want: []string{"get.geojs.io", "ipwho.is", "api.ip.sb", "ipwhois.app", "ipapi.co"}},
		// The opt-in still decides whether ipinfo.io receives the address.
		{name: "ipinfo.io with its fallback off", first: IPInfoFallbackHost, want: defaults},
		{name: "ipinfo.io with its fallback on", first: IPInfoFallbackHost, fallback: true, want: append([]string{"ipinfo.io"}, defaults...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hosts, asked []string
			client := providerClient(&hosts, func(string) bool { return false })
			first := func(address string) string {
				asked = append(asked, address)
				return tc.first
			}
			if _, err := LookupWithOptions(context.Background(), client, net.ParseIP("8.8.8.8"), LookupOptions{IPInfoFallback: tc.fallback, First: first}); err == nil {
				t.Fatal("every provider failed")
			}
			if !slices.Equal(hosts, tc.want) || !slices.Equal(asked, []string{"8.8.8.8"}) {
				t.Fatalf("hosts=%v asked for %v", hosts, asked)
			}
		})
	}
	var hosts []string
	client := providerClient(&hosts, func(string) bool { return true })
	loc, err := LookupWithOptions(context.Background(), client, net.ParseIP("8.8.8.8"), LookupOptions{First: func(string) string { return "IP.SB" }})
	if err != nil || loc.Source != "IP.SB" || !slices.Equal(hosts, []string{"api.ip.sb"}) {
		t.Fatalf("source=%q hosts=%v err=%v", loc.Source, hosts, err)
	}
}

func TestRecheckTellsProvidersThatDisagreeFromAnExitThatMoved(t *testing.T) {
	const ip = "8.8.8.8"
	sg := Policy{Mode: "dynamic", Scope: "country", CountryCode: "SG"}
	seattle := Policy{Mode: "dynamic", Scope: "city", CountryCode: "US", Region: "Washington", City: "Seattle"}
	at := func(source, country, region, city string) *Location {
		return &Location{IP: ip, Source: source, CountryCode: country, Region: region, City: city}
	}
	for _, tc := range []struct {
		name            string
		rule            Policy
		now, earlier    *Location
		want            State
		message         string
		disagree        bool
		messageContains string
	}{
		{name: "another provider places the exit in another country", rule: sg,
			earlier: at("ipwho.is", "SG", "", ""), now: at("IP.SB", "US", "", ""),
			want: Unknown, disagree: true, message: "出口定位源不一致（上次 ipwho.is：SG，本次 IP.SB：US）"},
		{name: "another provider places the exit in another state", rule: seattle,
			earlier: at("ipwho.is", "US", "Washington", "Seattle"), now: at("IP.SB", "US", "New York", "Buffalo"),
			want: Unknown, disagree: true, message: "出口定位源不一致（上次 ipwho.is：Washington，本次 IP.SB：New York）"},
		{name: "another provider places the exit in another city", rule: seattle,
			earlier: at("ipwho.is", "US", "Washington", "Seattle"), now: at("GeoJS", "US", "washington", "Tacoma"),
			want: Unknown, disagree: true, message: "出口定位源不一致（上次 ipwho.is：Seattle，本次 GeoJS：Tacoma）"},
		{name: "providers that agree", rule: sg,
			earlier: at("ipwho.is", "SG", "", ""), now: at("IP.SB", "SG", "", ""), want: Passed},
		{name: "no earlier location", rule: sg,
			now: at("IP.SB", "US", "", ""), want: Failed, messageContains: "出口超出"},
		{name: "the same provider changed its answer", rule: sg,
			earlier: at("ipwho.is", "SG", "", ""), now: at("ipwho.is", "US", "", ""), want: Failed, messageContains: "出口超出"},
		{name: "a changed address", rule: sg,
			earlier: &Location{IP: "8.8.4.4", Source: "ipwho.is", CountryCode: "SG"}, now: at("IP.SB", "US", "", ""), want: Failed, messageContains: "出口超出"},
		{name: "mainland evidence", rule: sg,
			earlier: at("ipwho.is", "SG", "", ""), now: at("IP.SB", "CN", "", ""), want: Failed, message: "出口位于中国大陆"},
		{name: "an earlier location the rule no longer allows", rule: Policy{Mode: "dynamic", Scope: "country", CountryCode: "JP"},
			earlier: at("ipwho.is", "SG", "", ""), now: at("IP.SB", "US", "", ""), want: Failed, messageContains: "出口超出"},
		{name: "answers without a provider", rule: sg,
			earlier: at("", "SG", "", ""), now: at("", "US", "", ""), want: Failed, messageContains: "出口超出"},
		{name: "a static rule decides by address", rule: Policy{Mode: "static", IP: ip},
			earlier: at("ipwho.is", "SG", "", ""), now: at("IP.SB", "US", "", ""), want: Passed},
		{name: "a rule that allows any non-mainland exit", rule: Policy{Mode: "dynamic", Scope: "any"},
			earlier: at("ipwho.is", "SG", "", ""), now: at("IP.SB", "US", "", ""), want: Passed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			state, message := tc.rule.Recheck(ip, tc.now, tc.earlier)
			if state != tc.want || tc.message != "" && message != tc.message || !strings.Contains(message, tc.messageContains) {
				t.Fatalf("Recheck = %s %q", state, message)
			}
			if got := tc.rule.SourcesDisagree(ip, tc.now, tc.earlier); got != tc.disagree {
				t.Fatalf("SourcesDisagree = %t", got)
			}
			if tc.disagree && !strings.HasPrefix(message, SourceConflictLead) {
				t.Fatalf("message %q does not begin with %q", message, SourceConflictLead)
			}
		})
	}
}

func TestSourceConflictKeepsPlaceNamesShort(t *testing.T) {
	long := strings.Repeat("长", 60)
	message := sourceConflict(Location{Source: "ipwho.is", CountryCode: "US", Region: "Washington"}, Location{Source: "IP.SB", CountryCode: "US", Region: long + "\n x"})
	if !strings.Contains(message, "本次 IP.SB："+strings.Repeat("长", 40)+"…）") {
		t.Fatalf("message = %q", message)
	}
}

func TestPlacements(t *testing.T) {
	var p Placements
	sg := Policy{Mode: "dynamic", Scope: "country", CountryCode: "SG"}
	if got := p.First(sg)("8.8.8.8"); got != "" {
		t.Fatalf("nothing remembered, first = %q", got)
	}
	p.Remember(Location{IP: "8.8.8.8", CountryCode: "SG"})
	p.Remember(Location{CountryCode: "SG", Source: "ipwho.is"})
	if _, ok := p.Get("8.8.8.8"); ok {
		t.Fatal("a location without a provider or an address was remembered")
	}
	p.Remember(Location{IP: "8.8.8.8", CountryCode: "SG", Source: "IP.SB", CheckedAt: time.Now()})
	if got := p.First(sg)("8.8.8.8"); got != "IP.SB" {
		t.Fatalf("first = %q", got)
	}
	// A rule changed since: its own order.
	if got := p.First(Policy{Mode: "dynamic", Scope: "country", CountryCode: "US"})("8.8.8.8"); got != "" {
		t.Fatalf("changed rule, first = %q", got)
	}
	if got := p.First(sg)("8.8.4.4"); got != "" {
		t.Fatalf("another address, first = %q", got)
	}

	start := time.Now()
	for i := range placementLimit {
		p.Remember(Location{IP: fmt.Sprintf("9.9.%d.%d", i/250, i%250+1), CountryCode: "SG", Source: "GeoJS", CheckedAt: start.Add(time.Duration(i+1) * time.Second)})
	}
	if _, ok := p.Get("8.8.8.8"); ok {
		t.Fatal("the oldest address stayed past the limit")
	}
	if _, ok := p.Get("9.9.0.1"); !ok {
		t.Fatal("a newer address was dropped")
	}
	if len(p.byIP) != placementLimit {
		t.Fatalf("remembered %d addresses", len(p.byIP))
	}
}
