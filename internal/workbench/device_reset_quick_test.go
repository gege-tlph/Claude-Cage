package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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

// The steps of a quick switch, in order, as the hooks saw them; a failure
// stops the ones after it (审查 A4).
func TestQuickResetStopsAtTheStepThatFailed(t *testing.T) {
	moved := errors.New("guest reply lost after the move")
	stopFailed := errors.New("hostagent did not exit")
	for _, tc := range []struct {
		name  string
		setup func(*quickResetFixture)
		// want: the hooks called, the error's cause, the stage recorded
		// ("" when nothing was recorded) and the failure's first tool.
		calls []string
		cause error
		stage string
		tool  string
	}{
		{
			name: "guest reset fails after moving data",
			setup: func(f *quickResetFixture) {
				f.s.deviceReset.runGuestReset = func(_ context.Context, req map[string]any) ([]byte, error) {
					if req["action"] == "inspect" {
						return []byte(`{"version":1}`), nil
					}
					f.calls = append(f.calls, "guest-reset")
					return nil, moved
				}
			},
			calls: []string{"guest-reset"}, cause: moved, tool: usererror.ToolRestart,
		},
		{
			name: "stop fails",
			setup: func(f *quickResetFixture) {
				f.s.deviceReset.stopEnv = func(context.Context) error { f.calls = append(f.calls, "stop"); return stopFailed }
			},
			calls: []string{"guest-reset", "stop"}, cause: stopFailed, stage: "停止环境", tool: usererror.ToolRestart,
		},
		{
			name: "canceled between the guest reset and the stop",
			setup: func(f *quickResetFixture) {
				reset := f.s.deviceReset.runGuestReset
				f.s.deviceReset.runGuestReset = func(ctx context.Context, req map[string]any) ([]byte, error) {
					out, err := reset(ctx, req)
					if req["action"] == "reset" {
						f.cancel()
					}
					return out, err
				}
			},
			calls: []string{"guest-reset"}, cause: context.Canceled, stage: "停止环境",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newQuickResetFixture(t)
			tc.setup(f)

			err := f.s.executeQuickDeviceReset([]string{"claude_code"}, true)
			if !errors.Is(err, tc.cause) {
				t.Fatalf("error %v, want %v", err, tc.cause)
			}
			if !slices.Equal(f.calls, tc.calls) {
				t.Fatalf("steps %v, want %v", f.calls, tc.calls)
			}
			if tc.tool != "" {
				failure, ok := usererror.AsFailure(err)
				if !ok || err.Error() != failure.Error() || failure.Lead != "快速换机失败" || len(failure.Tools) == 0 || failure.Tools[0] != tc.tool {
					t.Fatalf("not a quick switch failure with %s: %v (%+v)", tc.tool, err, failure)
				}
			}
			if got := f.profileHostname(t); got != "ORIGINAL" {
				t.Fatalf("device profile changed: %s", got)
			}
			last := f.s.loadLastDeviceResetResult()
			if tc.stage == "" {
				if last != nil {
					t.Fatalf("a result was recorded before the guest answered: %+v", last)
				}
				return
			}
			// The recovery batch is kept: an irreversible switch deletes it
			// only after the restarted environment is verified.
			if last == nil || !last.Incomplete || last.Stage != tc.stage || last.BatchID != f.batch || last.BatchState != "retained" || last.Irreversible {
				t.Fatalf("unfinished reset state: %+v", last)
			}
		})
	}
}

// keepImportNote leaves what the migration plugin and Cage lite note of a
// package they put into this environment, and says whether it is still there.
func keepImportNote(t *testing.T, s *Server) func() bool {
	t.Helper()
	note := filepath.Join(s.profile, "browser-imports", strings.Repeat("a", 64)+".json")
	if err := writePrivate(note, map[string]any{"complete": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := BeginLoginTransfer(s.profile); err != nil {
		t.Fatal(err)
	}
	return func() bool { return pathExists(note) && pathExists(filepath.Join(s.profile, loginTransferFile)) }
}

// The accounts stay when their sign-ins are cleared, and the plugin would say
// of a package that it is imported already. Its notes go with the sign-ins, and
// only with them.
func TestDeviceResetForgetsImportedPackages(t *testing.T) {
	for cleaned, kept := range map[string]bool{"claude_code": false, "claude_desktop": false, "browser_profile": true, "editor_state": true} {
		f := newQuickResetFixture(t)
		run := f.s.deviceReset.runGuestReset
		f.s.deviceReset.runGuestReset = func(ctx context.Context, req map[string]any) ([]byte, error) {
			data, err := run(ctx, req)
			return []byte(strings.ReplaceAll(string(data), "claude_code", cleaned)), err
		}
		noted := keepImportNote(t, f.s)
		if err := f.s.executeQuickDeviceReset([]string{cleaned}, false); err != nil {
			t.Fatal(err)
		}
		if noted() != kept {
			t.Errorf("%s cleared: the notes are there %v", cleaned, !kept)
		}
	}

	// A batch and an old environment bring back what was there before.
	s := testServer(t)
	s.ready = true
	id := strings.Repeat("a", 32)
	s.deviceReset = deviceResetHooks{
		runGuestReset: func(context.Context, map[string]any) ([]byte, error) {
			return []byte(`{"status":"ok","batch_id":"` + id + `","replaced_batch_id":"","outcomes":[]}`), nil
		},
		startEnv: func(bool) error { return nil },
	}
	noted := keepImportNote(t, s)
	if w := desktopRequestForTest(s, http.MethodPost, "/api/environment/device-reset/restore", []byte(`{"kind":"batch","id":"`+id+`"}`)); w.Code != http.StatusOK || noted() {
		t.Errorf("a batch restored: %d, notes there %v", w.Code, noted())
	}
	waitDeviceResetJob(t, s)
}
