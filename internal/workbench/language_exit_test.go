package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func TestLanguageMismatchComparesLanguagesNotTags(t *testing.T) {
	cases := []struct {
		browser, country string
		want             bool
	}{
		{"zh-CN", "US", true},
		{"en-US", "US", false},
		{"en-US", "GB", false},
		{"en-US", "JP", true},
		{"ja", "JP", false},
		{"JA", "jp", false},
		{"ja-JP", "JP", false},
		{"ja_JP", "JP", false},
		{"de-DE", "AT", false},
		{"zh-CN", "TW", true},
		{"zh-CN", "HK", true},
		{"zh-TW", "HK", false},
		{"zh-Hant", "TW", false},
		{"zh-Hans-HK", "HK", true},
		{"zh", "TW", false},
		{"zh-CN", "SG", true},
		// Unknown, or without a language in regionLanguage: not judged.
		{"zh-CN", "", false},
		{"zh-CN", "ZZ", false},
		{"zh-CN", "AQ", false},
		{"", "US", false},
	}
	for _, c := range cases {
		if got := languageMismatch(c.browser, c.country); got != c.want {
			t.Errorf("languageMismatch(%q, %q) = %t, want %t", c.browser, c.country, got, c.want)
		}
	}
}

func TestEnvironmentExitCountryPrefersTheLastCheck(t *testing.T) {
	cfg := cage.DefaultConfig()
	cfg.ExitPolicy = cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "us"}
	if got := environmentExitCountry(cfg, &Location{CountryCode: "jp"}); got != "JP" {
		t.Fatalf("checked location: got %q, want JP", got)
	}
	if got := environmentExitCountry(cfg, nil); got != "US" {
		t.Fatalf("bound rule: got %q, want US", got)
	}
	for _, policy := range []cage.ExitPolicy{{Mode: "dynamic", Scope: "any", CountryCode: "US"}, {Mode: "static", IP: "8.8.8.8"}} {
		cfg.ExitPolicy = policy
		if got := environmentExitCountry(cfg, &Location{}); got != "" {
			t.Fatalf("%+v without a check: got %q, want none", policy, got)
		}
	}
}

func TestBrowserLanguageCheckOnlyWithAutoLanguageOff(t *testing.T) {
	cfg := cage.DefaultConfig()
	cfg.BrowserLanguage = "zh-CN"
	cfg.ExitPolicy = cage.ExitPolicy{Mode: "dynamic", Scope: "any"}
	us := &Location{CountryCode: "US"}
	if _, ok := browserLanguageCheck(cfg, true, us); ok {
		t.Fatal("judged while 自动语言 is on")
	}
	for _, location := range []*Location{nil, {}, {CountryCode: "AQ"}} {
		if _, ok := browserLanguageCheck(cfg, false, location); ok {
			t.Fatalf("judged an exit without a known language: %+v", location)
		}
	}
	check, ok := browserLanguageCheck(cfg, false, us)
	if !ok || check.ID != "browser_language_exit" || check.Critical || check.State != cage.CheckFailed || check.Evidence != "与出口国家不一致" {
		t.Fatalf("zh-CN through a US exit: %+v %t", check, ok)
	}
	cfg.BrowserLanguage = "ja"
	check, ok = browserLanguageCheck(cfg, false, &Location{CountryCode: "JP"})
	if !ok || check.Critical || check.State != cage.CheckPassed || check.Evidence != "与出口国家一致" {
		t.Fatalf("ja through a JP exit: %+v %t", check, ok)
	}
}

// Each browser against its own exit: the workbench's and an account's without
// an exit against the environment's, an account with one against its own.
func TestLanguageExitsJudgeEachBrowserAgainstItsExit(t *testing.T) {
	s := testServer(t)
	id := func(c string) string { return strings.Repeat(c, 24) }
	japan, sameAsEnvironment, singapore, unknown := id("1"), id("2"), id("3"), id("4")
	policyDir := filepath.Join(managedproxy.Dir(s.profile), "account-policy")
	if err := os.MkdirAll(policyDir, 0o700); err != nil {
		t.Fatal(err)
	}
	for node, country := range map[string]string{japan: "JP", sameAsEnvironment: "US"} {
		if err := os.WriteFile(filepath.Join(policyDir, node+".location.json"), []byte(`{"country_code":"`+country+`"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Without a verified location, the country its exit's rule names.
	store, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	store.ExitPolicies = map[string]exitpolicy.Policy{singapore: {Mode: "dynamic", Scope: "country", CountryCode: "SG"}}
	if err := store.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	accounts := []claudeAccount{
		{ID: id("a"), Number: 1, Label: "跟随环境"},
		{ID: id("b"), Number: 2, Label: "备用账号", Email: "spare@example.test", ProxyNodeID: japan},
		{ID: id("c"), Number: 3, ProxyNodeID: sameAsEnvironment},
		{ID: id("d"), Number: 4, ProxyNodeID: singapore},
		{ID: id("e"), Number: 5, ProxyNodeID: unknown},
		{ID: id("f"), Number: 6, DesktopDedicatedNetwork: true},
	}
	for i := range accounts {
		accounts[i].Source, accounts[i].Enabled, accounts[i].Status = "managed", true, "ready"
	}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: accounts, Scheduling: (claudeScheduling{}).defaults()}); err != nil {
		t.Fatal(err)
	}
	cfg := cage.DefaultConfig()
	cfg.BrowserLanguage = "zh-CN"
	cfg.ExitPolicy = cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: "US"}

	got := s.languageExits(cfg)
	want := []languageExit{
		{Country: "US"},
		{Country: "JP", Account: id("b"), Number: 2, Label: "备用账号", Email: "spare@example.test"},
		{Country: "US", Account: id("c"), Number: 3},
		{Country: "SG", Account: id("d"), Number: 4},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("zh-CN, environment US:\n got %+v\nwant %+v", got, want)
	}
	judge := s.languageJudge(cfg)
	for i, want := range []*languageExit{{Country: "US"}, &want[1], &want[2], &want[3], nil, nil} {
		if got := judge.account(accounts[i]); !reflect.DeepEqual(got, want) {
			t.Errorf("account %d: got %+v, want %+v", accounts[i].Number, got, want)
		}
	}
	// The settings read the saved configuration's language.
	saved, err := loadConfig(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	saved.BrowserLanguage, saved.ExitPolicy = cfg.BrowserLanguage, cfg.ExitPolicy
	if err := writePrivate(s.configPath, saved); err != nil {
		t.Fatal(err)
	}
	w := request(s, "GET", "/api/settings", "", "", true)
	var view struct {
		LanguageExit []languageExit `json:"language_exit"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || !reflect.DeepEqual(view.LanguageExit, want) {
		t.Fatalf("GET /api/settings: %d %s", w.Code, w.Body)
	}

	// ja matches a Japanese exit as ja-JP does; the checked location comes
	// before the rule's country.
	cfg.BrowserLanguage = "ja"
	s.location = &Location{CountryCode: "JP"}
	got = s.languageExits(cfg)
	want = []languageExit{
		{Country: "US", Account: id("c"), Number: 3},
		{Country: "SG", Account: id("d"), Number: 4},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("ja, environment JP:\n got %+v\nwant %+v", got, want)
	}
	if got := s.languageJudge(cfg).account(accounts[0]); got != nil {
		t.Fatalf("account through a matching environment exit: %+v", got)
	}

	// Without the environment exit's country, only accounts with their own.
	s.location, cfg.ExitPolicy = nil, cage.ExitPolicy{Mode: "dynamic", Scope: "any"}
	if got := s.languageExits(cfg); len(got) != 2 || got[0].Account != id("c") {
		t.Fatalf("environment exit unknown: %+v", got)
	}
	if got := s.languageJudge(cfg).account(accounts[0]); got != nil {
		t.Fatalf("account through an unknown environment exit: %+v", got)
	}

	// 自动语言 on: nothing is judged.
	s.preferences.AutoLanguage = true
	cfg.BrowserLanguage = "zh-CN"
	s.location = &Location{CountryCode: "US"}
	if got := s.languageExits(cfg); got != nil {
		t.Fatalf("自动语言 on: %+v", got)
	}
	for _, a := range accounts {
		if got := s.languageJudge(cfg).account(a); got != nil {
			t.Fatalf("自动语言 on, account %d: %+v", a.Number, got)
		}
	}
}
