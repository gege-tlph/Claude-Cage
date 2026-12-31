package workbench

import (
	"context"
	"net"
	"net/http"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
)

func lookupLocation(ctx context.Context, client *http.Client, address net.IP, options exitpolicy.LookupOptions) (Location, error) {
	loc, err := exitpolicy.LookupWithOptions(ctx, client, address, options)
	if err != nil {
		return Location{}, err
	}
	locale, browser := languageSuggestion(loc.CountryCode)
	return Location{
		IP: loc.IP, Country: loc.Country, CountryCode: loc.CountryCode,
		Region: loc.Region, RegionCode: loc.RegionCode, City: loc.City,
		Timezone: loc.Timezone, Source: loc.Source, CheckedAt: loc.CheckedAt,
		SuggestedLocale: locale, SuggestedBrowserLanguage: browser,
	}, nil
}

// locationOptions is p's lookup options for cfg: the provider whose location
// for an address last passed cfg's exit rule is asked first, so the exit check
// and the automatic time zone keep one provider's answer
// (exitpolicy.Placements). Every lookup of the environment's exit chooses an
// automatic time zone the same way (exitpolicy.AutoTimezone). takesTimezone
// is set where cfg takes the zone over; an exit check only shows it, and does
// not wait for more providers.
func (s *Server) locationOptions(p Preferences, cfg cage.Config, takesTimezone bool) exitpolicy.LookupOptions {
	options := p.locationOptions()
	options.First = s.exitPlacements.First(cfg.ExitPolicy)
	if p.AutoTimezone {
		options.Timezone = &exitpolicy.AutoTimezone{Rule: cfg.ExitPolicy, Current: cfg.Timezone, Ask: takesTimezone}
	}
	return options
}

// checkExitLocation is rule's verdict on loc for ip, against the location
// that last passed for the same address (exitpolicy.Policy.Recheck). A pass
// is remembered with its provider.
func (s *Server) checkExitLocation(rule cage.ExitPolicy, ip string, loc Location) (cage.CheckState, string) {
	observed := loc.exitLocation()
	var earlier *cage.ExitLocation
	if known, ok := s.exitPlacements.Get(ip); ok {
		earlier = &known
	}
	state, message := rule.Recheck(ip, &observed, earlier)
	if state == cage.CheckFailed && s.ferryExitStaysIn(rule, loc) {
		country := cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: rule.CountryCode}
		state, message = country.Recheck(ip, &observed, earlier)
	}
	if state == cage.CheckPassed {
		s.exitPlacements.Remember(observed)
	}
	return state, message
}

// disagreeingAnswerReuse is how long a kept answer that disagrees with the
// provider whose location passed is used again: the network check's three
// samples of one exit address share one lookup, and the next check (network
// recovery waits 15 seconds) looks the address up again.
const disagreeingAnswerReuse = 10 * time.Second

// placementDisagrees reports whether loc, an answer kept from an earlier
// lookup, came from another provider than the location that passed for ip and
// fails rule where that one passes. Such an answer is looked up again.
func (s *Server) placementDisagrees(rule cage.ExitPolicy, ip string, loc Location) bool {
	known, ok := s.exitPlacements.Get(ip)
	if !ok {
		return false
	}
	observed := loc.exitLocation()
	return rule.SourcesDisagree(ip, &observed, &known)
}
