package exitpolicy

import (
	"context"
	"io"
	"net"
	"net/http"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

// Answers of the providers for two public addresses in California. GeoJS
// knows only the country of both. IP.SB names a city for 8.8.8.8, at the
// country's centre and with the centre's time zone.
const (
	hostedIPWhois = `{"ip":"203.0.113.5","success":true,"country":"United States","country_code":"US","region":"California","region_code":"CA","city":"Los Angeles","timezone":{"id":"America/Los_Angeles"}}`
	hostedGeoJS   = `{"accuracy":1000,"area_code":"0","asn":203020,"continent_code":"NA","country":"United States","country_code":"US","country_code3":"USA","ip":"203.0.113.5","latitude":"37.751","longitude":"-97.822","timezone":"America\/Chicago"}`

	resolverIPWhois = `{"ip":"8.8.8.8","success":true,"country":"United States","country_code":"US","region":"California","region_code":"CA","city":"San Jose","timezone":{"id":"America/Los_Angeles"}}`
	resolverGeoJS   = `{"accuracy":1000,"area_code":"0","asn":15169,"continent_code":"NA","country":"United States","country_code":"US","country_code3":"USA","ip":"8.8.8.8","latitude":"37.751","longitude":"-97.822","timezone":"America\/Chicago"}`
	resolverIPSB    = `{"region":"California","city":"Mountain View","asn":15169,"latitude":37.751,"ip":"8.8.8.8","continent_code":"NA","offset":-21600,"country":"United States","timezone":"America\/Chicago","country_code":"US","longitude":-97.822}`
)

// providerAnswers is a client whose providers answer with bodies by host. A
// body "slow" never comes; a host without one refuses with a rate limit. It
// records the hosts asked.
func providerAnswers(bodies map[string]string) (*http.Client, *[]string) {
	hosts := &[]string{}
	return &http.Client{Timeout: 8 * time.Second, Transport: locationTransport(func(r *http.Request) (*http.Response, error) {
		*hosts = append(*hosts, r.URL.Host)
		body, ok := bodies[r.URL.Host]
		if body == "slow" {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}
		if !ok {
			return &http.Response{StatusCode: http.StatusTooManyRequests, Body: http.NoBody}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}, hosts
}

func TestAutomaticTimezoneNeedsMoreThanACountryWithSeveralClocks(t *testing.T) {
	const (
		losAngeles, newYork, chicago = "America/Los_Angeles", "America/New_York", "America/Chicago"
		tokyo, utc                   = "Asia/Tokyo", "Etc/UTC"

		ipwhois, ipsb, ipwhoisApp, geojs, ipapi = "ipwho.is", "api.ip.sb", "ipwhois.app", "get.geojs.io", "ipapi.co"
	)
	answer := func(ip, country, city, zone string) string {
		return `{"success":true,"ip":"` + ip + `","country_code":"` + country + `","city":"` + city + `","timezone":"` + zone + `"}`
	}
	inUS := Policy{Mode: "dynamic", Scope: "country", CountryCode: "US"}
	hosted := map[string]string{ipwhois: hostedIPWhois, geojs: hostedGeoJS}
	resolver := map[string]string{ipsb: resolverIPSB, geojs: resolverGeoJS}
	for _, tc := range []struct {
		name    string
		ip      string
		rule    Policy
		first   string // the provider asked first, the usual one when empty
		answers map[string]string
		current string
		passive bool // no further queries
		opted   bool // into ipinfo.io
		want    string
		source  string
		hosts   []string
		took    time.Duration
	}{
		{
			name: "from Tokyo to a city in Los Angeles", ip: "203.0.113.5", rule: inUS, answers: hosted, current: tokyo,
			want: losAngeles, source: "ipwho.is", hosts: []string{ipwhois},
		},
		{
			name: "from Tokyo with the country's answer first", ip: "203.0.113.5", rule: inUS, first: "GeoJS", answers: hosted, current: tokyo,
			want: losAngeles, source: "GeoJS", hosts: []string{geojs, ipwhois},
		},
		{
			name: "a zone saved from the country's answer is put right", ip: "203.0.113.5", rule: inUS, first: "GeoJS", answers: hosted, current: chicago,
			want: losAngeles, source: "GeoJS", hosts: []string{geojs, ipwhois},
		},
		{
			name: "from Tokyo with no city from any provider", ip: "203.0.113.5", rule: inUS, answers: map[string]string{geojs: hostedGeoJS}, current: tokyo,
			want: chicago, source: "GeoJS", hosts: []string{ipwhois, ipsb, ipwhoisApp, geojs, ipapi},
		},
		{
			name: "country centres do not replace Los Angeles", ip: "8.8.8.8", rule: inUS, answers: resolver, current: losAngeles,
			want: losAngeles, source: "IP.SB", hosts: []string{ipwhois, ipsb, ipwhoisApp, geojs, ipapi},
		},
		{
			name: "a city named beside the country's centre is not one", ip: "8.8.8.8", rule: inUS, first: "IP.SB",
			answers: map[string]string{ipsb: resolverIPSB, ipwhois: resolverIPWhois}, current: newYork,
			want: losAngeles, source: "IP.SB", hosts: []string{ipsb, ipwhois},
		},
		{
			name: "a first start with no city from any provider", ip: "8.8.8.8", rule: inUS, answers: resolver, current: utc,
			want: chicago, source: "IP.SB", hosts: []string{ipwhois, ipsb, ipwhoisApp, geojs, ipapi},
		},
		{
			name: "an unbound rule", ip: "203.0.113.5", rule: Policy{}, first: "GeoJS", answers: hosted, current: utc,
			want: losAngeles, source: "GeoJS", hosts: []string{geojs, ipwhois},
		},
		{
			name: "a city in another country", ip: "203.0.113.5", rule: inUS, first: "GeoJS",
			answers: map[string]string{geojs: hostedGeoJS, ipwhois: answer("203.0.113.5", "SC", "Victoria", "Indian/Mahe"), ipsb: answer("203.0.113.5", "US", "Seattle", losAngeles)}, current: newYork,
			want: losAngeles, source: "GeoJS", hosts: []string{geojs, ipwhois, ipsb},
		},
		{
			name: "an answer the rule refuses", ip: "203.0.113.5", rule: Policy{Mode: "dynamic", Scope: "country", CountryCode: "JP"}, first: "GeoJS", answers: hosted, current: tokyo,
			want: chicago, source: "GeoJS", hosts: []string{geojs},
		},
		{
			name: "a check adds no query", ip: "203.0.113.5", rule: inUS, first: "GeoJS", answers: hosted, current: newYork, passive: true,
			want: newYork, source: "GeoJS", hosts: []string{geojs},
		},
		{
			name: "a check after a move to the country", ip: "203.0.113.5", rule: inUS, first: "GeoJS", answers: hosted, current: tokyo, passive: true,
			want: chicago, source: "GeoJS", hosts: []string{geojs},
		},
		{
			name: "a provider that does not answer", ip: "203.0.113.5", rule: inUS, first: "GeoJS",
			answers: map[string]string{geojs: hostedGeoJS, ipwhois: "slow", ipsb: answer("203.0.113.5", "US", "Los Angeles", losAngeles)}, current: newYork,
			want: newYork, source: "GeoJS", hosts: []string{geojs, ipwhois}, took: 5 * time.Second,
		},
		{
			name: "a city in a country with several clocks", ip: "8.8.8.8", rule: inUS, answers: map[string]string{ipwhois: resolverIPWhois}, current: newYork,
			want: losAngeles, source: "ipwho.is", hosts: []string{ipwhois},
		},
		{
			name: "a region without a city", ip: "203.0.113.80", rule: inUS, answers: map[string]string{geojs: `{"country":"United States","country_code":"US","region":"Virginia","ip":"203.0.113.80","latitude":"39.0469","longitude":"-77.4903","timezone":"America\/New_York"}`}, current: losAngeles,
			want: newYork, source: "GeoJS", hosts: []string{ipwhois, ipsb, ipwhoisApp, geojs},
		},
		{
			name: "no city in a country with one clock", ip: "8.8.8.8", rule: Policy{Mode: "dynamic", Scope: "any"}, answers: map[string]string{ipwhois: answer("8.8.8.8", "JP", "", tokyo)}, current: losAngeles,
			want: tokyo, source: "ipwho.is", hosts: []string{ipwhois},
		},
		{
			name: "ipinfo.io is not asked while another provider answers", ip: "8.8.8.8", rule: inUS, opted: true, answers: resolver, current: losAngeles,
			want: losAngeles, source: "IP.SB", hosts: []string{ipwhois, ipsb, ipwhoisApp, geojs, ipapi},
		},
		{
			name: "ipinfo.io's own city", ip: "8.8.8.8", rule: inUS, opted: true,
			answers: map[string]string{"ipinfo.io": `{"ip":"8.8.8.8","city":"Mountain View","region":"California","country":"US","timezone":"America/Los_Angeles"}`}, current: newYork,
			want: losAngeles, source: "ipinfo.io", hosts: []string{ipwhois, ipsb, ipwhoisApp, geojs, ipapi, "ipinfo.io"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				client, hosts := providerAnswers(tc.answers)
				options := LookupOptions{
					IPInfoFallback: tc.opted,
					First:          func(string) string { return tc.first },
				}
				plain, err := LookupWithOptions(t.Context(), client, net.ParseIP(tc.ip), options)
				if err != nil {
					t.Fatal(err)
				}
				*hosts = nil
				options.Timezone = &AutoTimezone{Rule: tc.rule, Current: tc.current, Ask: !tc.passive}
				started := time.Now()
				loc, err := LookupWithOptions(t.Context(), client, net.ParseIP(tc.ip), options)
				if err != nil || loc.Timezone != tc.want || loc.Source != tc.source {
					t.Fatalf("zone %q from %s (%v), want %q from %s", loc.Timezone, loc.Source, err, tc.want, tc.source)
				}
				if !slices.Equal(*hosts, tc.hosts) {
					t.Fatalf("asked %v, want %v", *hosts, tc.hosts)
				}
				if took := time.Since(started); took != tc.took {
					t.Fatalf("took %v, want %v", took, tc.took)
				}
				// The exit rule judges the provider's answer, whatever zone is used.
				loc.Timezone, loc.CheckedAt, plain.CheckedAt = plain.Timezone, time.Time{}, time.Time{}
				if loc != plain {
					t.Fatalf("location %+v, want %+v", loc, plain)
				}
			})
		})
	}
}

func TestAutomaticTimezoneStopsWithItsCaller(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client, _ := providerAnswers(map[string]string{"ipwho.is": strings.NewReplacer("California", "", "San Jose", "").Replace(resolverIPWhois), "api.ip.sb": "slow", "ipwhois.app": "slow"})
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		started := time.Now()
		loc, err := LookupWithOptions(ctx, client, net.ParseIP("8.8.8.8"), LookupOptions{Timezone: &AutoTimezone{Current: "America/Denver", Ask: true}})
		if err != nil || loc.Timezone != "America/Denver" || time.Since(started) != time.Second {
			t.Fatalf("%+v, %v after %v", loc, err, time.Since(started))
		}
	})
}

func TestCountryZonesListCountriesWithSeveralClocks(t *testing.T) {
	year := time.Now().Year()
	for country, names := range countryZones {
		clocks := map[[2]int]bool{}
		seen := map[string]bool{}
		for _, name := range strings.Fields(names) {
			zone, err := time.LoadLocation(name)
			if err != nil || seen[name] {
				t.Fatalf("%s lists %q twice or it is unknown: %v", country, name, err)
			}
			seen[name] = true
			_, january := time.Date(year, time.January, 1, 0, 0, 0, 0, time.UTC).In(zone).Zone()
			_, july := time.Date(year, time.July, 1, 0, 0, 0, 0, time.UTC).In(zone).Zone()
			clocks[[2]int{january, july}] = true
		}
		if len(clocks) < 2 {
			t.Fatalf("%s keeps one clock", country)
		}
	}
	for _, country := range []string{"US", "CA", "RU", "BR", "AU", "MX", "ID"} {
		if countryZones[country] == "" {
			t.Fatalf("%s is missing", country)
		}
	}
}
