package workbench

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

const savedSettings = `{"workspace":"","keyboard":"native","host_plugins_off":"notes,mail","direct_lan":"192.168.7.0/24","debian_mirror":"ustc","outbound_interface":"Ethernet 7","gpu_display":true,"gpu_display_restored":true}`

func shortPreferencesRead(t *testing.T) {
	t.Helper()
	wait, step := preferencesReadWait, preferencesReadStep
	preferencesReadWait, preferencesReadStep = 50*time.Millisecond, time.Millisecond
	t.Cleanup(func() { preferencesReadWait, preferencesReadStep = wait, step })
}

// Without a workbench.json the defaults of a new install stay and are saved.
func TestPreferencesWithoutAFile(t *testing.T) {
	s := testServer(t)
	s.preferences = Preferences{Keyboard: "mac", AutoLanguage: true}
	s.loadPreferences()
	if err := s.prepareEnvironment(); err != nil {
		t.Fatal(err)
	}
	if stored := storedPreferences(t, s); !stored.AutoLanguage || stored.Keyboard != "mac" {
		t.Fatalf("saved %+v", stored)
	}
	if s.preferencesNotice() != nil {
		t.Fatal("a new install reports its settings as lost")
	}
}

// A workbench.json that cannot be read leaves the workbench on its defaults.
// The start of the environment runs on the same ones, also once the file can
// be read again, and does not fail over the file.
func TestStartUsesTheWorkbenchDisplayDensity(t *testing.T) {
	shortPreferencesRead(t)
	setGPUDisplayHost(t, "unavailable")
	sharp := `{"balanced_display":false,"gpu_display_restored":true}`
	for name, tc := range map[string]struct {
		saved, later, want string
	}{
		"unreadable":              {"", "", "1.5"},
		"readable again":          {"", sharp, "1.5"},
		"damaged beyond repair":   {`{"balanced_display":`, "", "1.5"},
		"one field of other type": {`{"keyboard":7,"balanced_display":true}`, "", "1.5"},
		"saved":                   {sharp, "", "2"},
	} {
		t.Run(name, func(t *testing.T) {
			s := maintenanceCommandServer(t)
			t.Cleanup(s.jobs.close)
			s.preferences = Preferences{Keyboard: "mac", BalancedDisplay: true}
			path := filepath.Join(s.profile, "workbench.json")
			// A folder in the file's place cannot be read on any system.
			write := func(text string) {
				err := os.Mkdir(path, 0o700)
				if text != "" {
					_ = os.Remove(path)
					err = os.WriteFile(path, []byte(text), 0o600)
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			write(tc.saved)
			// A start from the command line reads the file itself.
			if got := guestDisplayScale(s.profile); got != tc.want {
				t.Errorf("a start of its own: %s, want %s", got, tc.want)
			}
			s.loadPreferences()
			if (s.preferencesUnread != nil) != (tc.saved == "") {
				t.Fatalf("read: %v", s.preferencesUnread)
			}
			if tc.later != "" {
				write(tc.later)
			}
			t.Setenv("TEST_MAINTENANCE_COMMAND", "display-scale")
			t.Setenv("TEST_PROFILE", s.profile)
			if _, err := s.submitJob("start", func() error { return s.runCage("vm-start") }); err != nil {
				t.Fatal(err)
			}
			if job := awaitJobIdle(t, &s.jobs); job.Error != "" || !strings.Contains(job.Log, "density="+tc.want+"\n") {
				t.Fatalf("the workbench's start: %q, %q; want %s", job.Log, job.Error, tc.want)
			}
		})
	}
}

// A damaged workbench.json is set aside, whole, before the start saves the
// defaults, and the home screen says where it is. What can still be read is
// kept: one field of another type does not cost the rest.
func TestDamagedPreferencesAreSetAside(t *testing.T) {
	for name, tc := range map[string]struct{ saved, mirror string }{
		"cut off":         {savedSettings[:len(savedSettings)-1], ""},
		"empty":           {"", ""},
		"one other field": {strings.Replace(savedSettings, `"native"`, `7`, 1), "ustc"},
	} {
		t.Run(name, func(t *testing.T) {
			s := testServer(t)
			path := filepath.Join(s.profile, "workbench.json")
			if err := os.WriteFile(path, []byte(tc.saved), 0o600); err != nil {
				t.Fatal(err)
			}
			s.loadPreferences()
			if err := s.prepareEnvironment(); err != nil {
				t.Fatal(err)
			}
			if stored := storedPreferences(t, s); stored.DebianMirror != tc.mirror {
				t.Fatalf("saved %+v", stored)
			}
			kept, _ := filepath.Glob(path + ".bad-*")
			if len(kept) != 1 {
				t.Fatalf("set aside: %v", kept)
			}
			if data, err := os.ReadFile(kept[0]); err != nil || string(data) != tc.saved {
				t.Fatalf("set aside %q, %v", data, err)
			}
			notice := s.preferencesNotice()
			if notice == nil || notice.Level != usererror.LevelWarn || !strings.Contains(notice.Reason, filepath.Base(kept[0])) {
				t.Fatalf("notice: %+v", notice)
			}
			// The settings can be changed again right away.
			if _, err := s.updatePreferences(func(p *Preferences) (bool, error) { p.Clock12Hour = true; return true, nil }); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(kept[0]); err != nil {
				t.Fatal(err)
			}
			if s.preferencesNotice() != nil {
				t.Fatal("the notice names a file that is gone")
			}
		})
	}
}

// The card asks to check the settings and save them again: done, it goes.
func TestDamagedPreferencesNoticeEndsWithASave(t *testing.T) {
	s := testServer(t)
	path := filepath.Join(s.profile, "workbench.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.loadPreferences()
	if err := s.prepareEnvironment(); err != nil {
		t.Fatal(err)
	}
	if s.preferencesNotice() == nil {
		t.Fatal("damaged settings without a notice")
	}
	cfg, err := cage.Load(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	base := s.preferences
	proposed := base
	proposed.Clock12Hour = true
	if err := s.applyFrom(savedProfile{cfg, proposed}, &base, false, false); err != nil {
		t.Fatal(err)
	}
	if notice := s.preferencesNotice(); notice != nil {
		t.Fatalf("after the settings were saved: %+v", notice)
	}
	if kept, _ := filepath.Glob(path + ".bad-*"); len(kept) != 1 {
		t.Fatalf("set aside: %v", kept)
	}
}

// Settings that could not be read (a directory stands in for a file no read
// succeeds on) are left alone for the whole run: the start goes on with the
// defaults, the current project changes for this run, and a change of the
// settings is refused with the reason, before anything else happens.
func TestUnreadPreferencesAreNotWritten(t *testing.T) {
	shortPreferencesRead(t)
	s := testServer(t)
	path := filepath.Join(s.profile, "workbench.json")
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	s.loadPreferences()
	if err := s.prepareEnvironment(); err != nil {
		t.Fatal(err)
	}
	if notice := s.preferencesNotice(); notice == nil || notice.Level != usererror.LevelWarn {
		t.Fatalf("notice: %+v", notice)
	}
	if next, err := s.settlePreferences(func(p *Preferences) (bool, error) { p.Workspace = "project"; return true, nil }); err != nil || next.Workspace != "project" || s.workspace() != "project" {
		t.Fatalf("current project of this run: %+v, %v", next, err)
	}
	refused := func(err error) {
		t.Helper()
		if failure, ok := usererror.AsFailure(err); !ok || !strings.Contains(failure.Reason, "workbench.json") {
			t.Fatalf("change of unread settings: %v", err)
		}
	}
	_, err := s.updatePreferences(func(p *Preferences) (bool, error) { p.Clock12Hour = true; return true, nil })
	refused(err)
	refused(s.applyFrom(savedProfile{}, nil, false, false))
	if s.preferences.Clock12Hour {
		t.Fatal("a refused change is in force")
	}
	for route, body := range map[string]string{"/api/host/debian-mirrors": `{"preference":"ustc"}`, "/api/terminals/auto-dismiss": `{"on":true}`} {
		if w := request(s, http.MethodPost, route, s.origin, body, true); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "workbench.json") {
			t.Fatalf("%s: %d %s", route, w.Code, w.Body)
		}
	}
	// Deleted with all data, nothing is left to keep.
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := s.updatePreferences(func(p *Preferences) (bool, error) { p.Clock12Hour = true; return true, nil }); err != nil {
		t.Fatal(err)
	}
	if !storedPreferences(t, s).Clock12Hour || s.preferencesNotice() != nil {
		t.Fatal("the settings stay held without a file")
	}
}
