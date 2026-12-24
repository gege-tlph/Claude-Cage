package exitpolicy

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// A provider that knows only an address's country still names a time zone,
// the one at the country's centre. Where a country keeps several clocks that
// zone can be hours off, so an automatic time zone is not taken from it while
// another provider places the address within the country.

// AutoTimezone is the choice of the time zone for an environment that follows
// its exit.
type AutoTimezone struct {
	// Rule is the exit rule. An answer it refuses is returned as it is.
	Rule Policy
	// Current is the time zone in use.
	Current string
	// Ask lets the lookup go on to the providers after the one that answered.
	// Without it the choice adds no query and no wait.
	Ask bool
}

// timezoneLimit bounds the queries for a time zone after the lookup itself
// succeeded: a start and a settings save wait for them.
const timezoneLimit = 5 * time.Second

// choose is the time zone for found, the lookup's answer for address. It is
// found's own, unless found knows only the country, and that has several
// clocks. Then the providers in next are asked in turn for one that places the
// address within the same country. When none does, Current stays if it is a
// zone of that country, else found's own is used.
func (a AutoTimezone) choose(ctx context.Context, client *http.Client, address net.IP, found Location, next []locationProvider) string {
	zones := strings.Fields(countryZones[found.CountryCode])
	if !found.CountryOnly || len(zones) == 0 {
		return found.Timezone
	}
	if state, _ := a.Rule.BindMissing(found).Evaluate(found.IP, &found); state != Passed {
		return found.Timezone
	}
	if a.Ask {
		ctx, cancel := context.WithTimeout(ctx, timezoneLimit)
		defer cancel()
		for _, provider := range next {
			if ctx.Err() != nil {
				break
			}
			if provider.name == IPInfoFallbackHost {
				continue // receives the address only when the others all fail
			}
			loc, err := provider.query(ctx, client, address)
			if err == nil && !loc.CountryOnly && loc.CountryCode == found.CountryCode {
				return loc.Timezone
			}
		}
	}
	if slices.Contains(zones, a.Current) {
		return a.Current
	}
	return found.Timezone
}

// countryOnly reports whether an answer places its address no closer than the
// country: it names neither a region nor a city. GeoJS and IP.SB put an address
// they know only to be in the US at 37.751, -97.822, and IP.SB can name a
// region and a city beside it that its time zone does not follow.
func countryOnly(country, region, city string, latitude, longitude json.RawMessage) bool {
	if strings.TrimSpace(region) == "" && strings.TrimSpace(city) == "" {
		return true
	}
	return country == "US" && coordinate(latitude) == 37.751 && coordinate(longitude) == -97.822
}

// coordinate reads a coordinate given as a number or as a string, 0 for none.
func coordinate(raw json.RawMessage) float64 {
	value, _ := strconv.ParseFloat(strings.Trim(string(raw), `"`), 64)
	return value
}

// countryZones lists the time zones of the countries that keep more than one
// clock, as zone.tab of the IANA time zone database names them. China is left
// out, as the exit rule never accepts it, and so are Antarctica and the
// uninhabited US islands.
var countryZones = map[string]string{
	"AU": "Australia/Lord_Howe Antarctica/Macquarie Australia/Hobart Australia/Melbourne Australia/Sydney " +
		"Australia/Broken_Hill Australia/Brisbane Australia/Lindeman Australia/Adelaide Australia/Darwin " +
		"Australia/Perth Australia/Eucla",
	"BR": "America/Noronha America/Belem America/Fortaleza America/Recife America/Araguaina America/Maceio " +
		"America/Bahia America/Sao_Paulo America/Campo_Grande America/Cuiaba America/Santarem " +
		"America/Porto_Velho America/Boa_Vista America/Manaus America/Eirunepe America/Rio_Branco",
	"CA": "America/St_Johns America/Halifax America/Glace_Bay America/Moncton America/Goose_Bay " +
		"America/Blanc-Sablon America/Toronto America/Iqaluit America/Atikokan America/Winnipeg " +
		"America/Resolute America/Rankin_Inlet America/Regina America/Swift_Current America/Edmonton " +
		"America/Cambridge_Bay America/Inuvik America/Vancouver America/Creston America/Dawson_Creek " +
		"America/Fort_Nelson America/Whitehorse America/Dawson",
	"CD": "Africa/Kinshasa Africa/Lubumbashi",
	"CL": "America/Santiago America/Coyhaique America/Punta_Arenas Pacific/Easter",
	"EC": "America/Guayaquil Pacific/Galapagos",
	"ES": "Europe/Madrid Africa/Ceuta Atlantic/Canary",
	"FM": "Pacific/Chuuk Pacific/Pohnpei Pacific/Kosrae",
	"GL": "America/Nuuk America/Danmarkshavn America/Scoresbysund America/Thule",
	"ID": "Asia/Jakarta Asia/Pontianak Asia/Makassar Asia/Jayapura",
	"KI": "Pacific/Tarawa Pacific/Kanton Pacific/Kiritimati",
	"MN": "Asia/Ulaanbaatar Asia/Hovd",
	"MX": "America/Mexico_City America/Cancun America/Merida America/Monterrey America/Matamoros " +
		"America/Chihuahua America/Ciudad_Juarez America/Ojinaga America/Mazatlan America/Bahia_Banderas " +
		"America/Hermosillo America/Tijuana",
	"NZ": "Pacific/Auckland Pacific/Chatham",
	"PF": "Pacific/Tahiti Pacific/Marquesas Pacific/Gambier",
	"PG": "Pacific/Port_Moresby Pacific/Bougainville",
	"PT": "Europe/Lisbon Atlantic/Madeira Atlantic/Azores",
	"RU": "Europe/Kaliningrad Europe/Moscow Europe/Kirov Europe/Volgograd Europe/Astrakhan Europe/Saratov " +
		"Europe/Ulyanovsk Europe/Samara Asia/Yekaterinburg Asia/Omsk Asia/Novosibirsk Asia/Barnaul " +
		"Asia/Tomsk Asia/Novokuznetsk Asia/Krasnoyarsk Asia/Irkutsk Asia/Chita Asia/Yakutsk Asia/Khandyga " +
		"Asia/Vladivostok Asia/Ust-Nera Asia/Magadan Asia/Sakhalin Asia/Srednekolymsk Asia/Kamchatka " +
		"Asia/Anadyr",
	"UA": "Europe/Simferopol Europe/Kyiv",
	"US": "America/New_York America/Detroit America/Kentucky/Louisville America/Kentucky/Monticello " +
		"America/Indiana/Indianapolis America/Indiana/Vincennes America/Indiana/Winamac " +
		"America/Indiana/Marengo America/Indiana/Petersburg America/Indiana/Vevay America/Chicago " +
		"America/Indiana/Tell_City America/Indiana/Knox America/Menominee America/North_Dakota/Center " +
		"America/North_Dakota/New_Salem America/North_Dakota/Beulah America/Denver America/Boise " +
		"America/Phoenix America/Los_Angeles America/Anchorage America/Juneau America/Sitka " +
		"America/Metlakatla America/Yakutat America/Nome America/Adak Pacific/Honolulu",
}
