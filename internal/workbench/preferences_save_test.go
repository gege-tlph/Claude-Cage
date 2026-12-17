package workbench

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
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

// heldBody holds a request at its first read of the body: the handler has
// taken what it takes before reading the request.
type heldBody struct {
	io.Reader
	reading, release chan struct{}
	once             sync.Once
}

func holdBody(body string) *heldBody {
	return &heldBody{Reader: strings.NewReader(body), reading: make(chan struct{}), release: make(chan struct{})}
}

func (b *heldBody) Read(p []byte) (int, error) {
	b.once.Do(func() {
		close(b.reading)
		<-b.release
	})
	return b.Reader.Read(p)
}

func heldRequest(s *Server, method, path string, body io.Reader) *http.Request {
	r := httptest.NewRequest(method, s.origin+path, body)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Origin", s.origin)
	r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
	return r
}

// 本机 Claude 退出后关闭标签 switched in the terminal menu while a settings
// save runs, in either order of the two writes: both changes are in force,
// in the file and after a restart.
func TestSettingsSaveKeepsTerminalSwitchedMeanwhile(t *testing.T) {
	s := testServer(t)
	cfg, err := cage.Load(s.configPath)
	if err != nil {
		t.Fatal(err)
	}
	settingsBody := func() string {
		s.mu.Lock()
		p := s.preferences
		s.mu.Unlock()
		p.Clock12Hour = true
		body, _ := json.Marshal(settingsView(cfg, p))
		var form map[string]any
		_ = json.Unmarshal(body, &form)
		// The settings page leaves the switch out.
		delete(form, "auto_dismiss_host_terminals")
		body, _ = json.Marshal(form)
		return string(body)
	}
	save := func(body io.Reader) {
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, heldRequest(s, "POST", "/api/settings", body))
		if w.Code != 200 {
			t.Errorf("settings save: %d %s", w.Code, w.Body.String())
		}
	}
	toggle := func(body io.Reader) {
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, heldRequest(s, "POST", "/api/terminals/auto-dismiss", body))
		if w.Code != 200 {
			t.Errorf("terminal switch: %d %s", w.Code, w.Body.String())
		}
	}
	reset := func() {
		t.Helper()
		if _, err := s.updatePreferences(func(p *Preferences) (bool, error) {
			p.Clock12Hour, p.AutoDismissHostTerminals = false, false
			return true, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(order string) {
		t.Helper()
		if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
			t.Fatalf("%s: settings job: %+v", order, job)
		}
		s.mu.Lock()
		kept := s.preferences
		s.mu.Unlock()
		if !kept.AutoDismissHostTerminals || !kept.Clock12Hour {
			t.Fatalf("%s: kept %+v", order, kept)
		}
		stored := storedPreferences(t, s)
		if stored != kept {
			t.Fatalf("%s: saved %+v, kept %+v", order, stored, kept)
		}
		stored.settleDisplay()
		if !stored.AutoDismissHostTerminals || !stored.Clock12Hour {
			t.Fatalf("%s: after a restart %+v", order, stored)
		}
	}

	// The settings save has taken the preferences in force, the switch
	// turns on, then the save goes on.
	reset()
	held := holdBody(settingsBody())
	saved := make(chan struct{})
	go func() { defer close(saved); save(held) }()
	<-held.reading
	toggle(strings.NewReader(`{"on":true}`))
	close(held.release)
	<-saved
	check("switch inside the save")

	// The switch's request has begun, the settings save runs to its end,
	// then the switch goes on.
	reset()
	held = holdBody(`{"on":true}`)
	toggled := make(chan struct{})
	go func() { defer close(toggled); toggle(held) }()
	<-held.reading
	save(strings.NewReader(settingsBody()))
	if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
		t.Fatalf("settings job: %+v", job)
	}
	close(held.release)
	<-toggled
	check("save inside the switch")
}
