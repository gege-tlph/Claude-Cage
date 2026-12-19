package exitpolicy

import (
	"fmt"
	"strings"
	"sync"
)

// Location providers do not always agree on one address: one places it in
// SG, the next in the US. When the first one cannot answer, a rule bound on
// its answer fails on the next one's while the exit has not moved (#1424).
// Placements keeps each address's passing location with its provider, so the
// same provider is asked first next time, and Recheck tells such a
// disagreement apart from an exit that left the allowed range.

// Placements remembers, per exit address, the location that last passed the
// exit rule and the provider that gave it. The zero value is ready to use.
type Placements struct {
	mu   sync.Mutex
	byIP map[string]Location
}

// placementLimit bounds the addresses remembered; the oldest goes first.
const placementLimit = 64

// Get returns the location that last passed for ip.
func (p *Placements) Get(ip string) (Location, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	loc, ok := p.byIP[ip]
	return loc, ok
}

// Remember records loc, a location that passed. One without an address or a
// provider is not recorded.
func (p *Placements) Remember(loc Location) {
	if loc.IP == "" || loc.Source == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.byIP == nil {
		p.byIP = map[string]Location{}
	}
	if _, ok := p.byIP[loc.IP]; !ok && len(p.byIP) >= placementLimit {
		oldest := ""
		for ip, known := range p.byIP {
			if oldest == "" || known.CheckedAt.Before(p.byIP[oldest].CheckedAt) {
				oldest = ip
			}
		}
		delete(p.byIP, oldest)
	}
	p.byIP[loc.IP] = loc
}

// First is LookupOptions.First for rule: the provider whose location for an
// address last passed, while that location still passes rule. A rule that
// changed since is checked with the usual order.
func (p *Placements) First(rule Policy) func(string) string {
	return func(address string) string {
		earlier, ok := p.Get(address)
		if !ok {
			return ""
		}
		if state, _ := rule.Evaluate(address, &earlier); state != Passed {
			return ""
		}
		return earlier.Source
	}
}

// SourceConflictLead begins the message of a disagreement between providers.
const SourceConflictLead = "出口定位源不一致"

// Recheck is Evaluate for an address whose location may have passed before
// (earlier, nil when none). When location fails p only because another
// provider places the same address elsewhere (SourcesDisagree), the result
// is Unknown, and the message names both providers and where each placed it
// instead of an out-of-range failure. Anything else is Evaluate's result.
func (p Policy) Recheck(ip string, location, earlier *Location) (State, string) {
	if p.SourcesDisagree(ip, location, earlier) {
		return Unknown, sourceConflict(*earlier, *location)
	}
	return p.Evaluate(ip, location)
}

// SourcesDisagree reports whether location fails p while earlier, the
// location that passed for the same address from a different provider, still
// passes it. A changed address, a provider that changed its own answer,
// mainland evidence and a single provider's answer are not a disagreement:
// the rule applies to them as it is.
func (p Policy) SourcesDisagree(ip string, location, earlier *Location) bool {
	if location == nil || earlier == nil || location.IP != ip || earlier.IP != ip ||
		location.Source == "" || earlier.Source == "" || location.Source == earlier.Source {
		return false
	}
	if state, _ := CheckExitCountry(ip, location); state != Passed {
		return false
	}
	if state, _ := p.Evaluate(ip, location); state != Failed {
		return false
	}
	state, _ := p.Evaluate(ip, earlier)
	return state == Passed
}

// sourceConflict names both providers and where each placed the address, at
// the first level where they differ: country code, then state or province,
// then city.
func sourceConflict(earlier, now Location) string {
	before, after := earlier.CountryCode, now.CountryCode
	if strings.EqualFold(before, after) {
		before, after = earlier.Region, now.Region
		if strings.EqualFold(placeName(before), placeName(after)) {
			before, after = earlier.City, now.City
		}
	}
	return fmt.Sprintf("出口定位源不一致（上次 %s：%s，本次 %s：%s）", earlier.Source, placeName(before), now.Source, placeName(after))
}

// placeName is a provider's place name on one line, at most 40 characters.
func placeName(name string) string {
	name = strings.Join(strings.Fields(name), " ")
	if runes := []rune(name); len(runes) > 40 {
		name = string(runes[:40]) + "…"
	}
	return name
}
