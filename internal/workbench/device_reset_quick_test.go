package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/lima-vm/lima/v2/pkg/guestidentity"
)

// quickResetFixture is a running environment for a quick switch: a device
// profile, a hardware identity and a guest whose reset moves the selected
// data into a recovery batch.
type quickResetFixture struct {
	s      *Server
	old    *guestidentity.Identity
	batch  string
	cancel context.CancelFunc
	calls  []string
}

func newQuickResetFixture(t *testing.T) *quickResetFixture {
	t.Helper()
	s := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	s.lifeContext, s.lifeCancel = ctx, cancel
	profile, err := guestprofile.Create(s.profile, guestprofile.Options{Hostname: "ORIGINAL"})
	if err != nil {
		t.Fatal(err)
	}
	id, err := guestidentity.New()
	if err != nil {
		t.Fatal(err)
	}
	id.Hostname = profile.Hostname
	f := &quickResetFixture{s: s, old: id, batch: strings.Repeat("e", 32), cancel: cancel}
	s.deviceReset = deviceResetHooks{
		currentLima: func(context.Context, string) (vm.IdentityInfo, error) {
			return vm.IdentityInfo{VMType: "qemu", Identity: id}, nil
		},
		runGuestReset: func(_ context.Context, req map[string]any) ([]byte, error) {
			if req["action"] == "inspect" {
				return []byte(`{"version":1}`), nil
			}
			f.calls = append(f.calls, "guest-"+req["action"].(string))
			return json.Marshal(map[string]any{
				"status": "ok", "batch_id": f.batch, "os_rotated": true,
				"outcomes": []map[string]string{{"id": "claude_code", "status": "cleaned"}},
			})
		},
		stopEnv: func(context.Context) error { f.calls = append(f.calls, "stop"); return nil },
		rotateLima: func(_ context.Context, _ string, next *guestidentity.Identity) (*guestidentity.Identity, bool, error) {
			f.calls = append(f.calls, "rotate")
			return next, false, nil
		},
		startEnv: func(bool) error { f.calls = append(f.calls, "start"); return nil },
	}
	return f
}

func (f *quickResetFixture) profileHostname(t *testing.T) string {
	t.Helper()
	p, err := guestprofile.Load(f.s.profile)
	if err != nil || p == nil {
		t.Fatalf("device profile: %+v, %v", p, err)
	}
	return p.Hostname
}

// blockProfile makes the device profile's place a folder with content, so
// guestprofile.Replace cannot put the new profile there.
func blockProfile(t *testing.T, s *Server) {
	t.Helper()
	path := filepath.Join(s.profile, guestprofile.Filename)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "held"), 0700); err != nil {
		t.Fatal(err)
	}
}

// 审查 A3: the hardware identity goes back when the new device profile
// cannot be saved, also after a cancel, and a failed rollback is reported.
func TestQuickResetRollsBackHardwareWhenProfileIsNotSaved(t *testing.T) {
	for _, tc := range []struct {
		name        string
		rollbackErr error
		reason      string
		tool        string
	}{
		{name: "rolled back", reason: "原因是保存新设备配置失败", tool: usererror.ToolStart},
		{name: "rollback failed", rollbackErr: errors.New("lima.yaml locked"), reason: "原因是保存新设备配置失败，硬件身份也未能改回", tool: usererror.ToolDiagnostics},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newQuickResetFixture(t)
			var rolledBack bool
			f.s.deviceReset.rotateLima = func(ctx context.Context, _ string, next *guestidentity.Identity) (*guestidentity.Identity, bool, error) {
				if next.MachineID() != f.old.MachineID() {
					// The new identity is written; then the job is canceled
					// and the profile cannot be replaced.
					blockProfile(t, f.s)
					f.cancel()
					return next, false, nil
				}
				if ctx.Err() != nil {
					t.Error("the hardware rollback ran under the canceled job's context")
				}
				rolledBack = true
				return next, false, tc.rollbackErr
			}

			err := f.s.executeQuickDeviceReset([]string{"claude_code"}, false)
			failure, ok := usererror.AsFailure(err)
			if !ok || failure.Reason != tc.reason || !slices.Contains(failure.Tools, tc.tool) {
				t.Fatalf("profile save failure: %v (%+v)", err, failure)
			}
			if !rolledBack {
				t.Fatal("the hardware identity was not set back")
			}
			if tc.rollbackErr != nil && !errors.Is(err, tc.rollbackErr) {
				t.Fatalf("rollback failure dropped: %v", err)
			}
			last := f.s.loadLastDeviceResetResult()
			if last == nil || !last.Incomplete || last.Stage != "保存设备配置" || last.BatchID != f.batch || last.BatchState != "retained" {
				t.Fatalf("unfinished reset state: %+v", last)
			}
		})
	}
}
