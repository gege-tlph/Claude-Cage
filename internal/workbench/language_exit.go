package workbench

import (
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// 与出口国家不一致: a browser whose language is not the one 自动语言 would
// give it for its exit's country. The workbench browser goes out through the
// environment's exit; an account's browser through the account's own exit,
// or the environment's when it has none. Nothing is judged while 自动语言 is
// on, nor for an exit whose country is unknown or has no language in
// regionLanguage.

// languageExit is an exit whose browsers' language does not match its
// country: the environment's, or the account's own when Account is set. The
// account's number, label and email name it in 设置 › 时区与语言, masked
// there as the account cards are.
type languageExit struct {
	Country string `json:"country"`
	Account string `json:"account,omitempty"`
	Number  uint32 `json:"number,omitempty"`
	Label   string `json:"label,omitempty"`
	Email   string `json:"email,omitempty"`
}

// languageMismatch tells whether 自动语言 would put another language in a
// browser for an exit in country.
func languageMismatch(browserLanguage, country string) bool {
	_, suggested := languageSuggestion(strings.ToUpper(strings.TrimSpace(country)))
	return suggested != "" && strings.TrimSpace(browserLanguage) != "" && !sameLanguage(browserLanguage, suggested)
}

// sameLanguage compares two language tags by their language: en-US and
// en-GB are one, as are ja and ja-JP. Chinese compares its script too where
// both tags give one, so zh-CN and zh-TW differ and zh matches either.
func sameLanguage(a, b string) bool {
	as, bs := languageSubtags(a), languageSubtags(b)
	if as[0] == "" || as[0] != bs[0] {
		return false
	}
	if as[0] != "zh" {
		return true
	}
	sa, sb := chineseScript(as[1:]), chineseScript(bs[1:])
	return sa == "" || sb == "" || sa == sb
}

func languageSubtags(tag string) []string {
	return strings.Split(strings.ToLower(strings.ReplaceAll(strings.TrimSpace(tag), "_", "-")), "-")
}

// chineseScript is the script a Chinese tag's subtags name or imply by
// region: "hans", "hant", or "" for none.
func chineseScript(subtags []string) string {
	for _, subtag := range subtags {
		switch subtag {
		case "hans", "cn", "sg", "my":
			return "hans"
		case "hant", "tw", "hk", "mo":
			return "hant"
		}
	}
	return ""
}

// environmentExitCountry is the country of the environment's exit: its last
// location check, else the country its IP change rule is bound to.
func environmentExitCountry(cfg cage.Config, location *Location) string {
	if location != nil && location.CountryCode != "" {
		return strings.ToUpper(strings.TrimSpace(location.CountryCode))
	}
	if policy := cfg.ExitPolicy.Normalized(); policy.Mode == "dynamic" && policy.Scope != "any" {
		return policy.CountryCode
	}
	return ""
}

// accountExitRegion is the country and timezone last verified for an account
// route, else the country its exit's IP change rule names.
func accountExitRegion(profile, route string) (country, timezone string) {
	if loc, ok := cage.LoadNodeLocation(profile, route); ok {
		country, timezone = loc.CountryCode, loc.Timezone
	}
	if country == "" {
		if store, err := managedproxy.Load(profile); err == nil {
			// A route through a chosen 前置 has its exit's policy.
			if policy, ok := store.ExitPolicies[store.AccountExit(route)]; ok {
				country = strings.ToUpper(strings.TrimSpace(policy.CountryCode))
			}
		}
	}
	return country, timezone
}

// languageJudge holds what every judgment reads: the browser language of the
// environment's saved settings, whether 自动语言 is off, and the country of
// the environment's exit.
type languageJudge struct {
	profile, browser, environment string
	judged                        bool
}

func (s *Server) languageJudge(cfg cage.Config) languageJudge {
	s.mu.Lock()
	auto, location := s.preferences.AutoLanguage, s.location
	s.mu.Unlock()
	return languageJudge{profile: s.profile, browser: cfg.BrowserLanguage, environment: environmentExitCountry(cfg, location), judged: !auto}
}

// environmentMismatch is the environment's exit when its country does not
// match the browser language, else nil.
func (j languageJudge) environmentMismatch() *languageExit {
	if !j.judged || !languageMismatch(j.browser, j.environment) {
		return nil
	}
	return &languageExit{Country: j.environment}
}

// account is the exit an account's browser goes out through when its country
// does not match the browser language, else nil. An account on a manual
// network of its own is not judged.
func (j languageJudge) account(a claudeAccount) *languageExit {
	if !j.judged {
		return nil
	}
	if a.ProxyNodeID == "" {
		if a.DesktopDedicatedNetwork {
			return nil
		}
		return j.environmentMismatch()
	}
	country, _ := accountExitRegion(j.profile, a.route())
	if !languageMismatch(j.browser, country) {
		return nil
	}
	return &languageExit{Country: country, Account: a.ID, Number: a.Number, Label: a.Label, Email: a.Email}
}

// languageExits lists the exits whose country does not match the browser
// language: the environment's first, then each account's own in the
// accounts' order. An account going out through the environment's exit is
// covered by the first.
func (s *Server) languageExits(cfg cage.Config) []languageExit {
	judge := s.languageJudge(cfg)
	if !judge.judged {
		return nil
	}
	var exits []languageExit
	if exit := judge.environmentMismatch(); exit != nil {
		exits = append(exits, *exit)
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	m.mu.Unlock()
	if err != nil {
		return exits
	}
	for _, a := range list.Accounts {
		if a.ProxyNodeID == "" {
			continue
		}
		if exit := judge.account(a); exit != nil {
			exits = append(exits, *exit)
		}
	}
	return exits
}

// browserLanguageCheck is the checklist's item for the environment's exit:
// absent while 自动语言 is on or when the country is not judged.
func browserLanguageCheck(cfg cage.Config, autoLanguage bool, location *Location) (cage.SafetyCheck, bool) {
	country := environmentExitCountry(cfg, location)
	if _, suggested := languageSuggestion(country); autoLanguage || suggested == "" || strings.TrimSpace(cfg.BrowserLanguage) == "" {
		return cage.SafetyCheck{}, false
	}
	check := cage.SafetyCheck{ID: "browser_language_exit", Title: "浏览器语言", State: cage.CheckPassed, Evidence: "与出口国家一致"}
	if languageMismatch(cfg.BrowserLanguage, country) {
		check.State, check.Evidence = cage.CheckFailed, "与出口国家不一致"
	}
	return check, true
}
