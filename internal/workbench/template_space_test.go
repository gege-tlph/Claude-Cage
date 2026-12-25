package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

// The template is compressed once the environment has been up for a while,
// not while a job runs, and tried again only when it can still work out.
func TestTemplateCompressionTakesItsTurn(t *testing.T) {
	s := testServer(t)
	var planned []time.Duration
	var state string
	var result error
	calls := 0
	s.templateSpace.later = func(delay time.Duration, _ func()) { planned = append(planned, delay) }
	s.templateSpace.compress = func(dir string) (int64, int64, error) {
		calls++
		state = dir
		return 2 << 20, 1 << 20, result
	}
	step := func(name string, wantCalls int, want ...time.Duration) {
		t.Helper()
		planned, calls = nil, 0
		s.compressTemplate()
		if calls != wantCalls || len(planned) != len(want) || len(want) == 1 && planned[0] != want[0] {
			t.Errorf("%s: %d calls, planned %v; want %d, %v", name, calls, planned, wantCalls, want)
		}
		if s.templateSpace.running != nil {
			t.Errorf("%s: still marked as running", name)
		}
	}

	s.planTemplateCompression(templateSpaceDelay)
	s.planTemplateCompression(templateSpaceDelay)
	if len(planned) != 1 || planned[0] != templateSpaceDelay {
		t.Fatalf("two connections planned %v", planned)
	}
	step("environment stopped meanwhile", 0)
	s.ready = true
	step("environment up", 1)
	if state != filepath.Join(s.profile, "state") {
		t.Errorf("compressed the template in %s", state)
	}
	result = errors.New("no space")
	step("failed", 1)
	result = cage.ErrTemplateLater
	step("template in use", 1, templateSpaceRetry)
	s.templateSpace.planned = false
	s.setJobForTest(Job{ID: "a", Kind: "device-reset", Running: true})
	step("a job runs", 0, templateSpaceRetry)
	s.templateSpace.planned = false
	s.setJobForTest(Job{})
	s.closing = true
	step("closing", 0)

	s.clientOnly = true
	planned = nil
	s.planTemplateCompression(templateSpaceDelay)
	if len(planned) != 0 {
		t.Error("planned without an environment on this computer")
	}
}

// holdTemplate starts a compression of the template that ends when release
// is called.
func holdTemplate(t *testing.T, s *Server) (release func()) {
	t.Helper()
	started, end, ended := make(chan struct{}), make(chan struct{}), make(chan struct{})
	s.ready = true
	s.templateSpace.compress = func(string) (int64, int64, error) {
		close(started)
		<-end
		return 0, 0, nil
	}
	go func() { defer close(ended); s.compressTemplate() }()
	<-started
	return func() { close(end); <-ended }
}

// Windows refuses to rename the template's folder while it is compressed:
// what moves it away waits for the end, and a cancel ends the wait.
func TestTemplateMovesWaitForCompression(t *testing.T) {
	s := testServer(t)
	release := holdTemplate(t, s)
	// A second one planned meanwhile leaves the first, and its mark, alone.
	s.compressTemplate()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := s.awaitTemplate(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled wait: %v", err)
	}
	release()
	if err := s.awaitTemplate(ctx); err != nil {
		t.Fatalf("nothing runs: %v", err)
	}

	waits := func(name string, s *Server, run func() error) {
		t.Helper()
		base := filepath.Join(s.profile, "state", "lima", vmname.Template, "marker.txt")
		before, err := os.ReadFile(base)
		if err != nil {
			t.Fatal(err)
		}
		release := holdTemplate(t, s)
		stopped := make(chan struct{})
		first := true
		s.deviceReset.stopEnv = func(context.Context) error {
			if first {
				first = false
				close(stopped)
			}
			return nil
		}
		done := make(chan error, 1)
		go func() { done <- run() }()
		<-stopped
		select {
		case err := <-done:
			t.Errorf("%s: did not wait: %v", name, err)
			release()
			return
		case <-time.After(200 * time.Millisecond):
		}
		if now, err := os.ReadFile(base); err != nil || string(now) != string(before) {
			t.Errorf("%s: the template moved while it was compressed: %v", name, err)
		}
		release()
		if err := <-done; err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if now, err := os.ReadFile(base); err == nil && string(now) == string(before) {
			t.Errorf("%s: the template did not move", name)
		}
	}

	s = testServer(t)
	seedFakeLimaEnvironment(t, s.profile, "OLD-WAIT1")
	s.deviceReset.startEnv = func(bool) error { return nil }
	waits("rebuild", s, func() error { return s.executeRebuildDeviceReset(guestprofile.Options{Hostname: "NEW-WAIT1"}, false) })

	s = testServer(t)
	_, id := limaRestoreForTest(t, s)
	waits("restore", s, func() error { return s.restoreDeviceArchive(id) })
}

func TestStorageMoveWaitsForTemplateCompression(t *testing.T) {
	storageOutsideAppData(t)
	s := testServer(t)
	location, err := cage.GetStorageLocation(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(t.TempDir(), "storage")
	release := holdTemplate(t, s)
	body, _ := json.Marshal(map[string]any{"directory": target, "previous": location.Directory, "migrate": false})
	if r := request(s, "POST", "/api/environment/storage", s.origin, string(body), true); r.Code != http.StatusOK {
		t.Fatal(r.Code, r.Body.String())
	}
	deadline := time.Now().Add(5 * time.Second)
	for s.jobs.snapshot().Message != "正在等待基础模板压缩完成…" {
		if !s.busy() || time.Now().After(deadline) {
			t.Fatalf("did not wait: %+v", s.jobs.snapshot())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Fatalf("the move began: %v", err)
	}
	release()
	if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
		t.Fatal(job)
	}
	if location, err := cage.GetStorageLocation(s.profile); err != nil || !location.Custom {
		t.Fatal(location, err)
	}
}

// A start plans the compression, and a rebuild waits for one that runs.
func TestStartPlansAndRebuildAwaitsTemplateCompression(t *testing.T) {
	source, err := os.ReadFile("runtime.go")
	if err != nil {
		t.Fatal(err)
	}
	attach, _, _ := strings.Cut(string(source[strings.Index(string(source), "func (s *Server) attach("):]), "\n}\n")
	if !strings.Contains(attach, "s.planTemplateCompression(templateSpaceDelay)") {
		t.Error("attach does not plan the compression")
	}
	s := testServer(t)
	base := filepath.Join(s.profile, "state", "lima", vmname.Template)
	if err := os.MkdirAll(base, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{filepath.Join(base, "lima.yaml"): "vmType: qemu\n", filepath.Join(base, "diffdisk"): "disk", filepath.Join(s.profile, "state", ".agent-vm-base-version"): "fixture"} {
		if err := os.WriteFile(name, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	release := holdTemplate(t, s)
	r := httptest.NewRequest("POST", s.origin+"/api/start", strings.NewReader(`{"reset_disk_token":"`+hostCLIProof(s.token)+`"}`))
	r.Header.Set("Origin", s.origin)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(connectionHeader, "local")
	r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
	r.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)})
	w := httptest.NewRecorder()
	if s.handler().ServeHTTP(w, r); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	deadline := time.Now().Add(10 * time.Second)
	for s.jobs.snapshot().Message != "正在等待基础模板压缩完成…" {
		if !s.busy() || time.Now().After(deadline) {
			t.Fatalf("did not wait: %+v", s.jobs.snapshot())
		}
		time.Sleep(5 * time.Millisecond)
	}
	s.jobs.cancelRunning()
	release()
	awaitJobIdle(t, &s.jobs)
}
