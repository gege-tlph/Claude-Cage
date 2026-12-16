package workbench

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// storedPreferences reads workbench.json as the next start would.
func storedPreferences(t *testing.T, s *Server) Preferences {
	t.Helper()
	var stored Preferences
	b, err := os.ReadFile(filepath.Join(s.profile, "workbench.json"))
	if err != nil || json.Unmarshal(b, &stored) != nil {
		t.Fatalf("workbench.json: %s %v", b, err)
	}
	return stored
}

func switchGPU(t *testing.T, s *Server, on bool) {
	t.Helper()
	body := `{"on":false}`
	if on {
		body = `{"on":true}`
	}
	response := httptest.NewRecorder()
	request := httptest.NewRequest("POST", "/api/display/gpu", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	s.gpuDisplaySwitch(response, request)
	if response.Code != 200 {
		t.Fatalf("GPU switch: %d %s", response.Code, response.Body.String())
	}
}

// GPU 加速 turned off from the status bar while the browser's home page
// waits on the guest: both are kept, in memory and in the file.
func TestBrowserHomeSaveKeepsGPUSwitchedMeanwhile(t *testing.T) {
	setGPUDisplayHost(t, "ready")
	s := testServer(t)
	s.ready = true
	s.preferences.GPUDisplay = true
	entered, release := make(chan struct{}), make(chan struct{})
	s.browserControl = browserClientForTest(t, s, browserTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/homepage" {
			t.Errorf("unexpected guest call %s", r.URL.Path)
		}
		close(entered)
		<-release
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true}`)), Header: http.Header{}}, nil
	}))
	saved := make(chan int)
	go func() {
		saved <- request(s, "POST", "/api/browser/preferences", s.origin, `{"browser_home_url":"https://example.test/new"}`, true).Code
	}()
	<-entered
	switchGPU(t, s, false)
	close(release)
	if code := <-saved; code != 200 {
		t.Fatal("home page save:", code)
	}
	s.mu.Lock()
	kept := s.preferences
	s.mu.Unlock()
	if kept.GPUDisplay || kept.BrowserHomeURL != "https://example.test/new" {
		t.Fatalf("kept %+v", kept)
	}
	if stored := storedPreferences(t, s); stored != kept {
		t.Fatalf("saved %+v, kept %+v", stored, kept)
	}
}

// A settings save writes back only what it changed: GPU 加速 switched in the
// status bar after the save was asked for stays as switched.
func TestSettingsSaveKeepsGPUSwitchedMeanwhile(t *testing.T) {
	setGPUDisplayHost(t, "ready")
	s := testServer(t)
	s.preferences.GPUDisplay = true
	cfg, err := cage.Load(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	base := s.preferences
	s.mu.Unlock()
	proposed := base
	proposed.Clock12Hour = true
	switchGPU(t, s, false)
	if err := s.applyFrom(savedProfile{cfg, proposed}, &base, false, false); err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	kept := s.preferences
	s.mu.Unlock()
	if kept.GPUDisplay || !kept.Clock12Hour {
		t.Fatalf("kept %+v", kept)
	}
	if stored := storedPreferences(t, s); stored != kept {
		t.Fatalf("saved %+v, kept %+v", stored, kept)
	}
	// Changed by the save itself, the field takes the save's value.
	base = kept
	proposed = kept
	proposed.GPUDisplay = true
	if err := s.applyFrom(savedProfile{cfg, proposed}, &base, false, false); err != nil {
		t.Fatal(err)
	}
	if stored := storedPreferences(t, s); !stored.GPUDisplay || !stored.Clock12Hour || stored != s.preferences {
		t.Fatalf("saved %+v, kept %+v", stored, s.preferences)
	}
}

// Writers of different fields, many at once: every one's last value is in
// force and in the file.
func TestPreferenceWritersInterleave(t *testing.T) {
	s := testServer(t)
	const rounds = 50
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := range rounds {
			if _, err := s.updatePreferences(func(p *Preferences) (bool, error) {
				p.Clock12Hour = i%2 == 0
				time.Sleep(time.Millisecond)
				return true, nil
			}); err != nil {
				t.Error(err)
			}
		}
	}()
	for i := range rounds {
		if _, err := s.updatePreferences(func(p *Preferences) (bool, error) {
			p.DebianMirror = []string{"official", "china"}[i%2]
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	<-done
	s.mu.Lock()
	kept := s.preferences
	s.mu.Unlock()
	if kept.Clock12Hour != ((rounds-1)%2 == 0) || kept.DebianMirror != []string{"official", "china"}[(rounds-1)%2] {
		t.Fatalf("kept %+v", kept)
	}
	if stored := storedPreferences(t, s); stored != kept {
		t.Fatalf("saved %+v, kept %+v", stored, kept)
	}
}
