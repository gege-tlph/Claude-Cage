package workbench

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

func TestNormalizedLocaleAcceptsGlibcSynonymsOnly(t *testing.T) {
	for _, same := range []string{"en_US.UTF-8", "en_US.utf8", "en_US.UTF8", "en_US.utf-8", " en_US.UTF-8 "} {
		if !sameLocale(same, "en_US.UTF-8") {
			t.Errorf("%q rejected as a spelling of en_US.UTF-8", same)
		}
	}
	for _, other := range []string{"", "en_us.UTF-8", "en_GB.UTF-8", "en_US", "en_US.ISO-8859-1", "C.UTF-8"} {
		if sameLocale(other, "en_US.UTF-8") {
			t.Errorf("%q accepted as en_US.UTF-8", other)
		}
	}
	if got := normalizedLocale("sr_RS.UTF-8@latin"); got != "sr_RS.utf8@latin" {
		t.Fatalf("modifier spelling: %q", got)
	}
	if got := normalizedLocale("de_DE.8859-1"); got != "de_DE.iso88591" {
		t.Fatalf("numeric codeset spelling: %q", got)
	}
}

// Issue #1449: variables naming the configured locale, and even a process
// that loads them, are not evidence that the locale was generated.
func TestGuestSettingsRequireGeneratedLocale(t *testing.T) {
	cfg := cage.DefaultConfig()
	good := guestObservation{TZ: cfg.Timezone, SystemTimezone: cfg.Timezone, Lang: "en_US.utf8", LCAll: "en_US.UTF8", LocaleValid: true,
		LocaleExpected: "en_US.utf-8", LocaleGenerated: boolp(true), LocaleLoadable: boolp(true),
		LocaltimeTarget: "/usr/share/zoneinfo/" + cfg.Timezone, UTCOffsetExpected: intp(0), UTCOffsetActual: intp(0), UTCOffsetSystem: intp(0)}
	if !guestSettingsMatch(good, cfg) {
		t.Fatalf("glibc spellings of the configured locale rejected: %s", linuxGuestSettingsMismatch(good, cfg))
	}
	missing := good
	missing.LocaleGenerated = boolp(false)
	detail := linuxGuestSettingsMismatch(missing, cfg)
	if guestSettingsMatch(missing, cfg) || !strings.Contains(detail, "没有生成") || !strings.Contains(detail, "en_US.utf8") {
		t.Fatalf("ungenerated locale not diagnosed: %q", detail)
	}
	if strings.Contains(detail, "时区") || strings.Contains(detail, "UTC 偏移") {
		t.Fatalf("locale failure misattributed to the time zone: %q", detail)
	}
	// Unlike upstream, evidence that could not be read does not close internet
	// access (an older environment whose locale -a fails); the passed evidence
	// names what was not read.
	unread := good
	unread.LocaleGenerated, unread.LocaleLoadable = nil, nil
	if !guestSettingsMatch(unread, cfg) {
		t.Fatalf("missing locale evidence closed internet access: %q", linuxGuestSettingsMismatch(unread, cfg))
	}
	if evidence := guestLocaleEvidence(unread); evidence != "语言环境的已生成列表未读到；语言环境的加载结果未读到" {
		t.Fatalf("passed evidence hides what was not read: %q", evidence)
	}
	if evidence := guestLocaleEvidence(good); evidence != "语言环境已生成并可加载" {
		t.Fatalf("passed evidence: %q", evidence)
	}
	failed := good
	failed.LocaleLoadable, failed.LocaleError = boolp(false), "unsupported locale setting"
	if detail := linuxGuestSettingsMismatch(failed, cfg); !strings.Contains(detail, "无法加载") || strings.Contains(detail, "unsupported locale setting") {
		t.Fatalf("load failure not named, or the raw error shown: %q", detail)
	}
}

// Run the shipped probe against a guest whose locale -a lacks en_US.utf8
// while setlocale reports success, the false pass reported in #1449.
func TestSafetyProbeReportsUngeneratedLocale(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Linux probe")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed")
	}
	dir := t.TempDir()
	list := filepath.Join(dir, "locales")
	if err := os.WriteFile(filepath.Join(dir, "locale"), []byte("#!/bin/sh\n[ \"$1\" = -a ] && [ -s \"$LOCALE_LIST\" ] && exec cat \"$LOCALE_LIST\"\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	timezone := filepath.Join(dir, "timezone")
	if err := os.WriteFile(timezone, []byte("Etc/UTC\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The probe also reads /etc/localtime. Give it a UTC file of its own, as
	// TestLinuxTimezoneRejectsStaleSystemFile does: the host's zone, or macOS
	// linking it outside /usr/share/zoneinfo, must not fail a test about locales.
	localtime := filepath.Join(dir, "localtime")
	if err := os.WriteFile(localtime, fixedOffsetTZif(0), 0o600); err != nil {
		t.Fatal(err)
	}
	script := "import locale\nlocale.setlocale = lambda category, value=None: value or 'C'\n" + strings.ReplaceAll(guestSafetyProbe, "/etc/timezone", filepath.ToSlash(timezone))
	script = strings.ReplaceAll(script, "/etc/localtime", filepath.ToSlash(localtime))
	cfg := cage.DefaultConfig()
	input, _ := json.Marshal(map[string]any{"stage": "environment", "timezone": cfg.Timezone, "locale": cfg.Locale})
	observe := func(listed string) guestObservation {
		t.Helper()
		if err := os.WriteFile(list, []byte(listed), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(python, "-I", "-c", script, base64.StdEncoding.EncodeToString(input))
		cmd.Env = append(os.Environ(), "PATH="+dir+string(os.PathListSeparator)+os.Getenv("PATH"), "LOCALE_LIST="+list, "LANG="+cfg.Locale, "LC_ALL="+cfg.Locale, "TZ="+cfg.Timezone)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("probe failed: %v %s", err, output)
		}
		var v guestObservation
		if err := json.Unmarshal(output, &v); err != nil {
			t.Fatalf("probe output %q: %v", output, err)
		}
		return v
	}
	absent := observe("C\nC.utf8\nPOSIX\nen_GB.utf8\n")
	if absent.LocaleGenerated == nil || *absent.LocaleGenerated || absent.LocaleExpected != cfg.Locale || !absent.LocaleValid {
		t.Fatalf("probe did not report the missing locale: %+v", absent)
	}
	if guestSettingsMatch(absent, cfg) || !strings.Contains(linuxGuestSettingsMismatch(absent, cfg), "没有生成") {
		t.Fatalf("ungenerated locale passed: %s", linuxGuestSettingsMismatch(absent, cfg))
	}
	// locale -a itself failing leaves the list unread, not failed.
	unreadable := observe("")
	if unreadable.LocaleGenerated != nil || unreadable.LocaleLoadable == nil || !*unreadable.LocaleLoadable || !guestSettingsMatch(unreadable, cfg) {
		t.Fatalf("unreadable locale list failed the check: %+v %s", unreadable, linuxGuestSettingsMismatch(unreadable, cfg))
	}
	present := observe("C\nC.utf8\nPOSIX\nen_US.utf8\n")
	if present.LocaleGenerated == nil || !*present.LocaleGenerated || present.LocaleLoadable == nil || !*present.LocaleLoadable {
		t.Fatalf("generated locale not recognized under glibc's spelling: %+v", present)
	}
	if issue := guestLocaleIssue(present, cfg); issue != "" {
		t.Fatalf("generated locale rejected: %s", issue)
	}
}
