package workbench

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

func TestDiskRecoveryWithGateClosedRequiresFreshPreview(t *testing.T) {
	s := testServer(t)
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	s.ready = false
	mux := newDiscoverableMux()
	cleaned := 0
	s.registerGuestDiskRecovery(mux, func(_ context.Context, cmd string) ([]byte, error) {
		switch cmd {
		case inspectGuestSpace:
			return []byte(`{"total":1048576,"available":0,"packages":1024}`), nil
		case cleanGuestPackages:
			cleaned++
			return nil, nil
		default:
			t.Fatalf("unexpected command %q", cmd)
			return nil, nil
		}
	})
	call := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/environment/disk-space", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	inspect := call(`{"action":"inspect"}`)
	var preview struct {
		Plan string `json:"plan_id"`
	}
	if inspect.Code != http.StatusOK || json.Unmarshal(inspect.Body.Bytes(), &preview) != nil || preview.Plan == "" {
		t.Fatalf("preview: %d %s", inspect.Code, inspect.Body.String())
	}
	if call(`{"action":"clean-packages","plan_id":"stale"}`).Code != 409 || cleaned != 0 {
		t.Fatal("unconfirmed cleanup")
	}
	confirm := `{"action":"clean-packages","plan_id":"` + preview.Plan + `"}`
	if call(confirm).Code != 200 || call(confirm).Code != 409 || cleaned != 1 || s.ready {
		t.Fatal("unexpected cleanup, replay or readiness change")
	}
}

// A failed APT clean is a three-part failure the page shows as a card (审查
// A6), with the operation log for the command's output.
func TestDiskRecoveryReportsAFailedCleanInThreeParts(t *testing.T) {
	s := testServer(t)
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	mux := newDiscoverableMux()
	s.registerGuestDiskRecovery(mux, func(_ context.Context, cmd string) ([]byte, error) {
		if cmd == cleanGuestPackages {
			return nil, errors.New("E: Could not get lock /var/cache/apt/archives/lock")
		}
		return []byte(`{"total":1048576,"available":0,"packages":1024}`), nil
	})
	call := func(body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/api/environment/disk-space", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, r)
		return w
	}
	var preview struct {
		Plan string `json:"plan_id"`
	}
	if err := json.Unmarshal(call(`{"action":"inspect"}`).Body.Bytes(), &preview); err != nil || preview.Plan == "" {
		t.Fatalf("preview: %v", err)
	}
	w := call(`{"action":"clean-packages","plan_id":"` + preview.Plan + `"}`)
	data, err := base64.RawURLEncoding.DecodeString(w.Header().Get("X-Cage-Failure"))
	var failure usererror.Failure
	if w.Code != http.StatusBadRequest || err != nil || json.Unmarshal(data, &failure) != nil {
		t.Fatalf("clean failure: %d %s %v", w.Code, w.Body.String(), err)
	}
	if failure.Lead != "清理 APT 安装包缓存失败" || failure.Reason != "原因是 APT 清理命令未成功" || failure.Next == "" ||
		len(failure.Tools) != 1 || failure.Tools[0] != usererror.ToolLog || !strings.HasPrefix(w.Body.String(), failure.Error()) {
		t.Fatalf("clean failure: %+v, %q", failure, w.Body.String())
	}
}
