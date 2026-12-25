package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/lima-vm/lima/v2/pkg/guestidentity"
)

const (
	deviceImportPath  = "/api/environment/device-reset/import"
	packageMachineID  = "0a1b2c3d4e5f60718293a4b5c6d7e8f9"
	terminalDisplayID = "5a5a5a5a5a5a5a5a5a5a5a5a"
)

// deviceImportFixture is an environment without any sign-in that takes the
// identity of a package: its hardware record, and a guest that writes its
// system identifiers, brings the hardware's up at a start and reads them back.
type deviceImportFixture struct {
	s        *Server
	before   *guestprofile.Profile
	old      guestidentity.Identity
	target   guestidentity.Identity
	hardware guestidentity.Identity
	// The guest's own state.
	hostname, machineID, mac string
	browserUsed              bool
	// desktop is what the default Claude Desktop's check prints.
	desktop    string
	desktopErr error
	reading    claudeGuestSnapshot
	readingErr error
	// fail makes a step fail once; steps lists the ones that ran.
	fail  map[string]error
	steps []string
	// reset and check are the guest's last requests; serial is the system
	// serial number it shows ("": the hardware's).
	reset, check map[string]any
	serial       string
}

func newDeviceImportFixture(t *testing.T) *deviceImportFixture {
	t.Helper()
	s := testServer(t)
	s.ready = true
	profile, err := guestprofile.Create(s.profile, guestprofile.Options{Hostname: "OLD-HOST1", GraphicsBackend: "opengl"})
	if err != nil {
		t.Fatal(err)
	}
	old, err := guestidentity.New()
	if err != nil {
		t.Fatal(err)
	}
	old.Hostname = profile.Hostname
	target, err := guestidentity.New()
	if err != nil {
		t.Fatal(err)
	}
	f := &deviceImportFixture{
		s: s, before: profile, old: *old, target: *target, hardware: *old,
		hostname: old.Hostname, machineID: old.MachineID(), mac: old.MACAddress, fail: map[string]error{}, desktop: `{"signed_in": false}`,
	}
	step := func(name string) error {
		f.steps = append(f.steps, name)
		err := f.fail[name]
		delete(f.fail, name)
		return err
	}
	s.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) {
		return f.reading, f.readingErr
	}
	s.deviceReset = deviceResetHooks{
		defaultDesktop: func(context.Context) ([]byte, error) { return []byte(f.desktop + "\n"), f.desktopErr },
		currentLima: func(context.Context, string) (vm.IdentityInfo, error) {
			if err := f.fail["identity"]; err != nil {
				delete(f.fail, "identity")
				return vm.IdentityInfo{}, err
			}
			id := f.hardware
			return vm.IdentityInfo{VMType: "qemu", Identity: &id}, nil
		},
		rotateLima: func(_ context.Context, _ string, next *guestidentity.Identity) (*guestidentity.Identity, bool, error) {
			previous := f.hardware
			if err := step("hardware"); err != nil {
				return nil, false, err
			}
			f.hardware = *next
			return &previous, false, nil
		},
		stopEnv: func(context.Context) error { return step("stop") },
		startEnv: func(bool) error {
			if err := step("start"); err != nil {
				return err
			}
			f.hostname, f.mac = f.hardware.Hostname, f.hardware.MACAddress
			return nil
		},
		runGuestReset: func(_ context.Context, req map[string]any) ([]byte, error) {
			switch req["action"] {
			case "inspect":
				return []byte(`{"version":1}`), nil
			case "check":
				if req["machine_id"] == nil {
					return json.Marshal(map[string]any{"status": "ok", "differs": []string{}, "browser_used": f.browserUsed && req["display"] == terminalDisplayID})
				}
				if err := step("check"); err != nil {
					return nil, err
				}
				f.check = req
				differs := []string{}
				for _, item := range [][2]any{{"hostname", f.hostname}, {"machine_id", f.machineID}, {"new_mac", f.mac}} {
					if req[item[0].(string)] != item[1] {
						differs = append(differs, item[0].(string))
					}
				}
				if f.serial != "" {
					differs = append(differs, "product_serial")
				}
				return json.Marshal(map[string]any{"status": "ok", "differs": differs, "browser_used": false})
			case "reset":
				f.reset = req
				if err := step("guest"); err != nil {
					return nil, err
				}
				f.hostname, f.machineID = req["hostname"].(string), req["machine_id"].(string)
				if err := f.fail["guest reply"]; err != nil {
					delete(f.fail, "guest reply")
					return nil, err
				}
				return json.Marshal(map[string]any{"status": "ok", "batch_id": "", "os_rotated": true, "outcomes": []any{}})
			}
			return nil, errors.New("unexpected guest request")
		},
	}
	return f
}

func (f *deviceImportFixture) body(t *testing.T, change func(map[string]any)) []byte {
	t.Helper()
	request := map[string]any{
		"migration": map[string]any{
			"hardware": map[string]any{
				"hostname": f.target.Hostname, "uuid": f.target.UUID,
				"macAddress": f.target.MACAddress, "gatewayMacAddress": f.target.GatewayMACAddress,
				"systemSerial": f.target.SystemSerial, "boardSerial": f.target.BoardSerial, "chassisSerial": f.target.ChassisSerial,
			},
			"machineId": packageMachineID,
		},
		"width": 1600, "height": 900,
		"display": map[string]any{"browser_width": 1200, "browser_height": 800, "webgl": "disabled", "canvas": "blocked"},
	}
	if change != nil {
		change(request)
	}
	data, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func (f *deviceImportFixture) post(t *testing.T, change func(map[string]any)) *httptest.ResponseRecorder {
	t.Helper()
	return desktopRequestForTest(f.s, http.MethodPost, deviceImportPath, f.body(t, change))
}

func (f *deviceImportFixture) run(t *testing.T) Job {
	t.Helper()
	w := f.post(t, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("import: %d %s", w.Code, w.Body)
	}
	var job Job
	if err := json.Unmarshal(w.Body.Bytes(), &job); err != nil || job.Kind != "device-migration" || job.ID == "" {
		t.Fatalf("job: %s, %v", w.Body, err)
	}
	// Windows tries a device profile it cannot replace for about 6 s.
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if job = f.s.jobs.snapshot(); !job.Running {
			return job
		}
	}
	t.Fatal("the import did not end")
	return Job{}
}

func lastDeviceResetFields(t *testing.T, s *Server) map[string]any {
	t.Helper()
	data, err := os.ReadFile(s.deviceResetLastResultPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	fields := map[string]any{}
	if err != nil || json.Unmarshal(data, &fields) != nil {
		t.Fatalf("last result: %s, %v", data, err)
	}
	return fields
}

func profileFields(t *testing.T, s *Server) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.profile, guestprofile.Filename))
	fields := map[string]any{}
	if err != nil || json.Unmarshal(data, &fields) != nil {
		t.Fatalf("device profile: %s, %v", data, err)
	}
	return fields
}

// assertImported: the environment has the package's identity everywhere, and
// keeps what the package does not name.
func (f *deviceImportFixture) assertImported(t *testing.T) {
	t.Helper()
	if f.hardware != f.target {
		t.Fatalf("hardware %+v, want %+v", f.hardware, f.target)
	}
	if f.hostname != f.target.Hostname || f.machineID != packageMachineID || f.mac != f.target.MACAddress {
		t.Fatalf("system identity: %s %s %s", f.hostname, f.machineID, f.mac)
	}
	got, err := guestprofile.Load(f.s.profile)
	if err != nil {
		t.Fatal(err)
	}
	want := *f.before
	want.Hostname = f.target.Hostname
	want.DisplayWidth, want.DisplayHeight, want.BrowserWidth, want.BrowserHeight = 1600, 900, 1200, 800
	want.WebGL, want.Canvas, want.GraphicsBackend = "disabled", "blocked", ""
	if *got != want {
		t.Fatalf("device profile %+v, want %+v", *got, want)
	}
	last := lastDeviceResetFields(t, f.s)
	if last["mode"] != "import" || last["incomplete"] != nil || last["stage"] != nil || last["completed_at"] == float64(0) || last["smbios_rotated"] != true {
		t.Fatalf("result: %v", last)
	}
}

func TestDeviceImportGivesTheEnvironmentThePackagesIdentity(t *testing.T) {
	f := newDeviceImportFixture(t)
	fieldsBefore := slices.Sorted(maps.Keys(profileFields(t, f.s)))
	job := f.run(t)
	if job.Error != "" {
		t.Fatalf("import failed: %s", job.Error)
	}
	f.assertImported(t)
	if want := []string{"guest", "stop", "hardware", "start", "check"}; !slices.Equal(f.steps, want) {
		t.Fatalf("steps %v, want %v", f.steps, want)
	}
	// Nothing is cleaned, and the SSH host keys and the control extension stay.
	if items, _ := f.reset["items"].([]string); len(items) != 0 || f.reset["rotate_ssh"] != false || f.reset["old_extension_suffix"] != nil {
		t.Fatalf("guest request: %v", f.reset)
	}
	if f.reset["old_mac"] != f.old.MACAddress || f.reset["new_mac"] != f.target.MACAddress {
		t.Fatalf("network addresses: %v", f.reset)
	}
	if smbios, _ := f.check["smbios"].(map[string]string); !maps.Equal(smbios, map[string]string{
		"product_uuid": f.target.UUID, "product_serial": f.target.SystemSerial, "board_serial": f.target.BoardSerial, "chassis_serial": f.target.ChassisSerial,
	}) {
		t.Fatalf("read back: %v", f.check)
	}
	// Earlier versions refuse an unknown field in this file.
	if got := slices.Sorted(maps.Keys(profileFields(t, f.s))); !slices.Equal(got, fieldsBefore) && !slices.Equal(got, slices.DeleteFunc(slices.Clone(fieldsBefore), func(name string) bool { return name == "graphics_backend" })) {
		t.Fatalf("guest-profile.json fields %v, had %v", got, fieldsBefore)
	}
	last := lastDeviceResetFields(t, f.s)
	if excluded, _ := json.Marshal(last["excluded"]); string(excluded) != `["cpu_model","region"]` {
		t.Fatalf("left out: %s", excluded)
	}
	after, _ := last["after"].(map[string]any)
	if after["machine_id_prefix"] != packageMachineID[:8] || after["hostname"] != f.target.Hostname {
		t.Fatalf("summary: %v", after)
	}
	for _, text := range []string{f.target.UUID, f.target.SystemSerial, packageMachineID} {
		if data, _ := json.Marshal(last); strings.Contains(string(data), text) {
			t.Fatalf("the result keeps a whole identifier: %s", data)
		}
	}
}

// The virtual serial numbers of Apple's framework cannot be set.
func TestDeviceImportNamesTheSerialsAppleVirtualizationKeeps(t *testing.T) {
	f := newDeviceImportFixture(t)
	f.s.deviceReset.currentLima = func(context.Context, string) (vm.IdentityInfo, error) {
		id := f.hardware
		return vm.IdentityInfo{VMType: "vz", Identity: &id}, nil
	}
	if job := f.run(t); job.Error != "" {
		t.Fatal(job.Error)
	}
	last := lastDeviceResetFields(t, f.s)
	if f.check["smbios"] != nil {
		t.Fatalf("serial numbers compared: %v", f.check)
	}
	if excluded, _ := json.Marshal(last["excluded"]); string(excluded) != `["cpu_model","region","smbios"]` || last["smbios_rotated"] != nil {
		t.Fatalf("result: %v", last)
	}
}

// An environment with a sign-in anywhere keeps its identity: the plugin sees
// the accounts and the sign-ins in progress, not the default login nor the
// regular terminal's browser.
func TestDeviceImportRefusesAnEnvironmentInUse(t *testing.T) {
	account := claudeAccount{ID: strings.Repeat("b", 24), Source: "managed", Label: "Existing", Number: 1}
	for _, tc := range []struct {
		name   string
		setup  func(*testing.T, *deviceImportFixture)
		reason string
	}{
		{"account", func(t *testing.T, f *deviceImportFixture) {
			f.save(t, claudeAccountList{Accounts: []claudeAccount{account}})
		}, "原因是环境里已有账号"},
		{"sign-in in progress", func(t *testing.T, f *deviceImportFixture) {
			f.save(t, claudeAccountList{Accounts: []claudeAccount{}, PendingLogin: strings.Repeat("c", 24)})
		}, "原因是有一个登录还没有完成"},
		{"Desktop sign-in in progress", func(t *testing.T, f *deviceImportFixture) {
			f.save(t, claudeAccountList{Accounts: []claudeAccount{}, PendingDesktop: strings.Repeat("d", 24)})
		}, "原因是有一个登录还没有完成"},
		{"default login", func(_ *testing.T, f *deviceImportFixture) {
			f.reading = claudeGuestSnapshot{LoggedIn: true, Email: "user@example.invalid"}
		}, "原因是普通终端已经登录"},
		{"default login not read", func(_ *testing.T, f *deviceImportFixture) {
			f.readingErr = errors.New("no reply")
		}, "原因是普通终端的登录状态没有读到"},
		{"regular terminal's browser", func(t *testing.T, f *deviceImportFixture) {
			f.save(t, claudeAccountList{Accounts: []claudeAccount{}, TerminalBrowser: terminalDisplayID})
			f.browserUsed = true
		}, "原因是普通终端的浏览器里有数据"},
		{"default Claude Desktop", func(_ *testing.T, f *deviceImportFixture) {
			f.desktop = `{"signed_in": true}`
		}, "原因是默认 Claude Desktop 已经登录"},
		{"default Claude Desktop open", func(_ *testing.T, f *deviceImportFixture) {
			f.desktop = `{"code": "window_open"}`
		}, "原因是默认 Claude Desktop 还开着，登录状态没有读到"},
		{"default Claude Desktop damaged", func(_ *testing.T, f *deviceImportFixture) {
			f.desktop = `{"code": "unreadable", "line": 7}`
		}, "原因是默认 Claude Desktop 的登录状态没有读到"},
		{"default Claude Desktop without an answer", func(_ *testing.T, f *deviceImportFixture) { f.desktop = "{}" },
			"原因是默认 Claude Desktop 的登录状态没有读到"},
		{"default Claude Desktop not asked", func(_ *testing.T, f *deviceImportFixture) {
			f.desktopErr = errors.New("no reply")
		}, "原因是默认 Claude Desktop 的登录状态没有读到"},
		{"account list not read", func(t *testing.T, f *deviceImportFixture) {
			if err := os.WriteFile(filepath.Join(f.s.profile, "claude-accounts.json"), []byte("not json"), 0600); err != nil {
				t.Fatal(err)
			}
		}, "原因是账号列表没有读到"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeviceImportFixture(t)
			tc.setup(t, f)
			profile := profileFields(t, f.s)
			job := f.run(t)
			if job.Failure == nil || job.Failure.Lead != "覆盖设备信息失败" || job.Failure.Reason != tc.reason || job.Failure.Next == "" {
				t.Fatalf("failure: %+v (%s)", job.Failure, job.Error)
			}
			if len(f.steps) != 0 || f.hardware != f.old || !maps.Equal(profileFields(t, f.s), profile) || lastDeviceResetFields(t, f.s) != nil {
				t.Fatalf("the environment changed: %v", f.steps)
			}
		})
	}
	t.Run("display of a browser never opened", func(t *testing.T) {
		f := newDeviceImportFixture(t)
		f.save(t, claudeAccountList{Accounts: []claudeAccount{}, TerminalBrowser: terminalDisplayID})
		if job := f.run(t); job.Error != "" {
			t.Fatal(job.Error)
		}
		f.assertImported(t)
	})
}

func (f *deviceImportFixture) save(t *testing.T, list claudeAccountList) {
	t.Helper()
	if err := f.s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
}

// Every step that fails is named and leaves what the next try needs: the same
// package then finishes the import.
func TestDeviceImportFinishesWithTheSamePackageAfterAFailure(t *testing.T) {
	broken := errors.New("broken for the test")
	for _, tc := range []struct {
		name  string
		setup func(*testing.T, *deviceImportFixture)
		// repair undoes what setup broke besides the failing step.
		repair func(*testing.T, *deviceImportFixture)
		reason string
		tool   string
		stage  any
		// hardware and profile: the package's identity is in place already.
		hardware, profile bool
		canceled          bool
	}{
		{name: "identity not read", setup: func(_ *testing.T, f *deviceImportFixture) { f.fail["identity"] = broken },
			reason: "原因是无法读取环境的虚拟机身份", tool: usererror.ToolDiagnostics},
		{name: "result not recorded", setup: func(t *testing.T, f *deviceImportFixture) {
			if err := os.MkdirAll(filepath.Join(f.s.deviceResetLastResultPath(), "held"), 0700); err != nil {
				t.Fatal(err)
			}
		}, repair: func(t *testing.T, f *deviceImportFixture) {
			if err := os.RemoveAll(f.s.deviceResetLastResultPath()); err != nil {
				t.Fatal(err)
			}
		}, reason: "原因是换机记录没有保存", tool: usererror.ToolLog},
		{name: "guest", setup: func(_ *testing.T, f *deviceImportFixture) { f.fail["guest"] = broken },
			reason: "原因是环境内的系统标识没有更新完", tool: usererror.ToolRestart, stage: "更新系统标识"},
		{name: "guest reply lost", setup: func(_ *testing.T, f *deviceImportFixture) { f.fail["guest reply"] = broken },
			reason: "原因是环境内的系统标识没有更新完", tool: usererror.ToolRestart, stage: "更新系统标识"},
		{name: "guest answers without a change", setup: func(_ *testing.T, f *deviceImportFixture) {
			guest := f.s.deviceReset.runGuestReset
			f.s.deviceReset.runGuestReset = func(ctx context.Context, req map[string]any) ([]byte, error) {
				if req["action"] != "reset" {
					return guest(ctx, req)
				}
				f.s.deviceReset.runGuestReset = guest
				return []byte(`{"status":"ok","os_rotated":false,"outcomes":[]}`), nil
			}
		}, reason: "原因是环境内的系统标识没有更新完", tool: usererror.ToolRestart, stage: "更新系统标识"},
		{name: "stop", setup: func(_ *testing.T, f *deviceImportFixture) { f.fail["stop"] = broken },
			reason: "原因是停止环境失败", tool: usererror.ToolRestart, stage: "停止环境"},
		{name: "canceled at the stop", setup: func(_ *testing.T, f *deviceImportFixture) {
			stop := f.s.deviceReset.stopEnv
			f.s.deviceReset.stopEnv = func(ctx context.Context) error {
				f.s.deviceReset.stopEnv = stop
				f.s.jobs.cancelRunning()
				return ctx.Err()
			}
		}, stage: "停止环境", canceled: true},
		{name: "hardware", setup: func(_ *testing.T, f *deviceImportFixture) { f.fail["hardware"] = broken },
			reason: "原因是写入硬件身份失败", tool: usererror.ToolStart, stage: "写入硬件身份"},
		{name: "profile", setup: func(t *testing.T, f *deviceImportFixture) {
			rotate := f.s.deviceReset.rotateLima
			f.s.deviceReset.rotateLima = func(ctx context.Context, name string, next *guestidentity.Identity) (*guestidentity.Identity, bool, error) {
				f.s.deviceReset.rotateLima = rotate
				blockProfile(t, f.s)
				return rotate(ctx, name, next)
			}
		}, repair: func(t *testing.T, f *deviceImportFixture) {
			if err := os.RemoveAll(filepath.Join(f.s.profile, guestprofile.Filename)); err != nil {
				t.Fatal(err)
			}
			if err := guestprofile.Replace(f.s.profile, f.before); err != nil {
				t.Fatal(err)
			}
		}, reason: "原因是保存新设备配置失败", tool: usererror.ToolStart, stage: "保存设备配置"},
		{name: "start", setup: func(_ *testing.T, f *deviceImportFixture) { f.fail["start"] = broken },
			reason: "原因是环境重新启动后的验证未通过", tool: usererror.ToolStart, stage: "重新启动环境", hardware: true, profile: true},
		{name: "system not read back", setup: func(_ *testing.T, f *deviceImportFixture) { f.fail["check"] = broken },
			reason: "原因是重启后没有读到设备信息", tool: usererror.ToolRestart, stage: "核对设备信息", hardware: true, profile: true},
		{name: "canceled at the check", setup: func(_ *testing.T, f *deviceImportFixture) {
			guest := f.s.deviceReset.runGuestReset
			f.s.deviceReset.runGuestReset = func(ctx context.Context, req map[string]any) ([]byte, error) {
				if req["machine_id"] == nil || req["action"] != "check" {
					return guest(ctx, req)
				}
				f.s.deviceReset.runGuestReset = guest
				f.s.jobs.cancelRunning()
				return nil, errors.New("exit status 255")
			}
		}, stage: "核对设备信息", canceled: true, hardware: true, profile: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeviceImportFixture(t)
			tc.setup(t, f)
			job := f.run(t)
			switch {
			case tc.canceled:
				if !job.Canceled || job.Error != "" {
					t.Fatalf("canceled import: %+v", job)
				}
			case job.Failure == nil || job.Failure.Lead != "覆盖设备信息失败" || job.Failure.Reason != tc.reason ||
				!strings.HasSuffix(job.Failure.Next, "用同一个环境包重试") || len(job.Failure.Tools) == 0 || job.Failure.Tools[0] != tc.tool:
				t.Fatalf("failure: %+v (%s)", job.Failure, job.Error)
			}
			want := f.old
			if tc.hardware {
				want = f.target
			}
			if f.hardware != want {
				t.Fatalf("hardware after the failure: %+v", f.hardware)
			}
			if tc.repair != nil {
				tc.repair(t, f)
			}
			if tc.stage != nil {
				if last := lastDeviceResetFields(t, f.s); last["mode"] != "import" || last["incomplete"] != true || last["stage"] != tc.stage || last["completed_at"] != float64(0) {
					t.Fatalf("result: %v", last)
				}
			}
			if p, err := guestprofile.Load(f.s.profile); err != nil || (p.Hostname == f.target.Hostname) != tc.profile {
				t.Fatalf("device profile after the failure: %+v, %v", p, err)
			}
			if job := f.run(t); job.Error != "" || job.Canceled {
				t.Fatalf("second try: %s", job.Error)
			}
			f.assertImported(t)
		})
	}
}

// What the restarted environment reads back decides: one identifier that is
// not the package's makes the import unfinished, never done.
func TestDeviceImportReadsTheIdentityBack(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*deviceImportFixture)
		reason string
	}{
		{"hostname", func(f *deviceImportFixture) { f.hostname = "OTHER" }, "原因是重启后主机名与环境包不一致"},
		{"machine-id", func(f *deviceImportFixture) { f.machineID = strings.Repeat("1", 32) }, "原因是重启后系统标识与环境包不一致"},
		{"network address", func(f *deviceImportFixture) { f.mac = f.old.MACAddress }, "原因是重启后网卡地址与环境包不一致"},
		{"serial number", func(f *deviceImportFixture) { f.serial = "OTHER0000001" }, "原因是重启后硬件标识与环境包不一致"},
		{"virtual machine", func(f *deviceImportFixture) { f.hardware = f.old }, "原因是重启后虚拟机身份与环境包不一致"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDeviceImportFixture(t)
			start := f.s.deviceReset.startEnv
			f.s.deviceReset.startEnv = func(sync bool) error {
				err := start(sync)
				tc.change(f)
				return err
			}
			job := f.run(t)
			if job.Failure == nil || job.Failure.Lead != "覆盖设备信息失败" || job.Failure.Reason != tc.reason {
				t.Fatalf("failure: %+v (%s)", job.Failure, job.Error)
			}
			if last := lastDeviceResetFields(t, f.s); last["incomplete"] != true || last["stage"] != "核对设备信息" {
				t.Fatalf("result: %v", last)
			}
		})
	}
}

func TestDeviceImportRefusesARequestItCannotApply(t *testing.T) {
	hardware := func(name string, value any) func(map[string]any) {
		return func(r map[string]any) {
			r["migration"].(map[string]any)["hardware"].(map[string]any)[name] = value
		}
	}
	display := func(name string, value any) func(map[string]any) {
		return func(r map[string]any) { r["display"].(map[string]any)[name] = value }
	}
	for name, change := range map[string]func(map[string]any){
		"unknown field":          func(r map[string]any) { r["country"] = "US" },
		"unknown hardware field": hardware("cpu", "x"),
		"no hardware":            func(r map[string]any) { delete(r, "migration") },
		"hostname":               hardware("hostname", "bad host"),
		"uuid":                   hardware("uuid", "1234"),
		"network address":        hardware("macAddress", "00:11:22:33:44:55"),
		"same addresses": func(r map[string]any) {
			h := r["migration"].(map[string]any)["hardware"].(map[string]any)
			h["gatewayMacAddress"] = h["macAddress"]
		},
		"serial":               hardware("systemSerial", "a b"),
		"machine-id":           func(r map[string]any) { r["migration"].(map[string]any)["machineId"] = strings.Repeat("G", 32) },
		"empty machine-id":     func(r map[string]any) { r["migration"].(map[string]any)["machineId"] = strings.Repeat("0", 32) },
		"no size":              func(r map[string]any) { r["width"], r["height"] = 0, 0 },
		"size":                 func(r map[string]any) { r["width"] = 100 },
		"browser over display": display("browser_width", 1700),
		"webgl":                display("webgl", "fake"),
		"no canvas":            display("canvas", ""),
	} {
		t.Run(name, func(t *testing.T) {
			f := newDeviceImportFixture(t)
			if w := f.post(t, change); w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), f.target.UUID) {
				t.Fatalf("status %d: %s", w.Code, w.Body)
			}
			if f.s.jobs.snapshot().ID != "" || len(f.steps) != 0 {
				t.Fatal("a refused request started")
			}
		})
	}
	t.Run("not ready", func(t *testing.T) {
		f := newDeviceImportFixture(t)
		f.s.ready = false
		if w := f.post(t, nil); w.Code != http.StatusConflict {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
	})
	t.Run("container", func(t *testing.T) {
		f := newDeviceImportFixture(t)
		if err := os.WriteFile(filepath.Join(f.s.profile, "container.json"), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
		if w := f.post(t, nil); w.Code != http.StatusConflict {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
	})
	t.Run("not the window", func(t *testing.T) {
		f := newDeviceImportFixture(t)
		if w := request(f.s, http.MethodPost, deviceImportPath, f.s.origin, string(f.body(t, nil)), true); w.Code != http.StatusForbidden {
			t.Fatalf("status %d: %s", w.Code, w.Body)
		}
	})
	t.Run("created by an early version", func(t *testing.T) {
		f := newDeviceImportFixture(t)
		if err := os.Remove(filepath.Join(f.s.profile, guestprofile.Filename)); err != nil {
			t.Fatal(err)
		}
		job := f.run(t)
		if job.Failure == nil || job.Failure.Reason != "原因是此环境没有设备配置" || len(f.steps) != 0 {
			t.Fatalf("failure: %+v (%s), steps %v", job.Failure, job.Error, f.steps)
		}
	})
}

// A quick switch asks the guest for exactly this and records exactly this.
func TestQuickResetRequestAndResultStayTheSame(t *testing.T) {
	f := newQuickResetFixture(t)
	var sent []map[string]any
	reset := f.s.deviceReset.runGuestReset
	f.s.deviceReset.runGuestReset = func(ctx context.Context, req map[string]any) ([]byte, error) {
		sent = append(sent, maps.Clone(req))
		return reset(ctx, req)
	}
	if err := f.s.executeQuickDeviceReset([]string{"claude_code"}, false); err != nil {
		t.Fatal(err)
	}
	if len(sent) != 2 || sent[0]["action"] != "inspect" || len(sent[0]) != 1 {
		t.Fatalf("guest requests: %v", sent)
	}
	next, err := guestprofile.Load(f.s.profile)
	if err != nil {
		t.Fatal(err)
	}
	keys := slices.Sorted(maps.Keys(sent[1]))
	if want := []string{"action", "hostname", "irreversible", "items", "machine_id", "new_mac", "old_extension_suffix", "old_mac", "rotate_os", "rotate_ssh"}; !slices.Equal(keys, want) {
		t.Fatalf("reset request: %v, want %v", keys, want)
	}
	if sent[1]["rotate_ssh"] != true || sent[1]["hostname"] != next.Hostname || next.Hostname == "ORIGINAL" || sent[1]["irreversible"] != false {
		t.Fatalf("reset request: %v", sent[1])
	}
	if want := []string{"guest-reset", "stop", "rotate", "start"}; !slices.Equal(f.calls, want) {
		t.Fatalf("steps %v, want %v", f.calls, want)
	}
	keys = slices.Sorted(maps.Keys(lastDeviceResetFields(t, f.s)))
	if want := []string{"after", "batch_id", "batch_state", "before", "cleaned_items", "completed_at", "irreversible", "mode", "os_rotated", "smbios_rotated"}; !slices.Equal(keys, want) {
		t.Fatalf("result: %v, want %v", keys, want)
	}
}
