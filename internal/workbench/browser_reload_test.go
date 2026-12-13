package workbench

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"
)

// The status says browser_reloading from the grant until the browser has
// reloaded its error-page tabs, so the veil lifts on the pages, not the errors.
func TestGrantReloadsErrorPageTabsBeforeTheVeilLifts(t *testing.T) {
	s, _ := grantedToolUpdateServer(t)
	s.setJobForTest(Job{})
	release := make(chan struct{})
	called := make(chan struct{}, 2)
	s.browserTabReload = func(ctx context.Context) error {
		called <- struct{}{}
		<-release
		return nil
	}
	reloading := func() bool {
		t.Helper()
		response := httptest.NewRecorder()
		s.status(response, httptest.NewRequest("GET", "/api/status", nil))
		var status struct {
			Reloading *bool `json:"browser_reloading"`
		}
		if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil || status.Reloading == nil {
			t.Fatalf("status lacks browser_reloading: %s", response.Body.String())
		}
		return *status.Reloading
	}
	if reloading() {
		t.Fatal("reloading before any grant")
	}
	s.beginBrowserTabReload()
	if !reloading() {
		t.Fatal("not reloading right after the grant")
	}
	<-called
	// A second grant while the first reload runs keeps the veil until both end.
	s.beginBrowserTabReload()
	<-called
	release <- struct{}{}
	deadline := time.Now().Add(2 * time.Second)
	for {
		s.mu.Lock()
		left := s.browserReloads
		s.mu.Unlock()
		if left == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("first reload never ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !reloading() {
		t.Fatal("veil lifted while a reload still runs")
	}
	release <- struct{}{}
	for reloading() {
		if time.Now().After(deadline) {
			t.Fatal("still reloading after both ended")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
