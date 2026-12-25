package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/lima-vm/lima/v2/pkg/guestidentity"
)

// The identity in a migration package replaces this environment's. The steps
// are the quick switch's (switchDeviceInPlace) with the package's values in
// place of random ones; no data is cleaned, the SSH host keys stay, and the
// restarted environment is read back before the import is done. Nothing is
// kept for the next try: every step can run again, so the same package
// finishes an import that stopped anywhere.
const (
	deviceImportJob    = "device-migration"
	deviceImportAction = "覆盖设备信息"
)

// deviceImportRequest is what the environment-import plugin sends.
type deviceImportRequest struct {
	Device  guestprofile.Migration `json:"migration"`
	Width   int                    `json:"width"`
	Height  int                    `json:"height"`
	Display struct {
		Width  int    `json:"browser_width"`
		Height int    `json:"browser_height"`
		WebGL  string `json:"webgl"`
		Canvas string `json:"canvas"`
	} `json:"display"`
}

func (input deviceImportRequest) validate() error {
	if err := input.Device.Validate(); err != nil {
		return err
	}
	if input.Width == 0 || input.Height == 0 || input.Display.Width == 0 || input.Display.Height == 0 || input.Display.WebGL == "" || input.Display.Canvas == "" {
		return errors.New("incomplete display settings")
	}
	return guestprofile.Options{
		Hostname:     input.Device.Hardware.Hostname,
		DisplayWidth: input.Width, DisplayHeight: input.Height,
		BrowserWidth: input.Display.Width, BrowserHeight: input.Display.Height,
		WebGL: input.Display.WebGL, Canvas: input.Display.Canvas,
	}.Validate()
}

// importedDevice is what switchDeviceInPlace writes for an import.
type importedDevice struct {
	hardware  guestidentity.Identity
	machineID string
	// profile is the environment's own, with the package's values.
	profile *guestprofile.Profile
}

// Kinds of what an import leaves as the target computer has it.
const (
	excludedCPUModel = "cpu_model"
	excludedRegion   = "region"
	excludedSMBIOS   = "smbios"
)

// excluded names what the package's device had and this environment does not
// take over: the processor's name follows the host's processor, the plugin
// sends neither country nor time zone, and Apple's framework sets the serial
// numbers and the UUID the system sees itself.
func (d *importedDevice) excluded(runtimeKind string) []string {
	if d == nil {
		return nil
	}
	kinds := []string{excludedCPUModel, excludedRegion}
	if runtimeKind != "qemu" {
		kinds = append(kinds, excludedSMBIOS)
	}
	return kinds
}

func (s *Server) deviceImportHandler(w http.ResponseWriter, r *http.Request) {
	if !s.hasTrustedView(r) {
		http.Error(w, "请在已信任的 Cage lite 窗口覆盖设备信息", http.StatusForbidden)
		return
	}
	if s.clientOnly || containerenv.Configured(s.profile) {
		http.Error(w, "请在虚拟机所在电脑上覆盖设备信息", http.StatusConflict)
		return
	}
	var input deviceImportRequest
	if !readJSON(w, r, &input) {
		return
	}
	if err := input.validate(); err != nil {
		requestError(w, usererror.Fail(deviceImportAction, "原因是包里的设备信息无效", "在原来的电脑上重新导出环境包", err))
		return
	}
	s.mu.Lock()
	ready := s.ready && !s.closing
	s.mu.Unlock()
	if !ready {
		http.Error(w, "请先启动环境，再覆盖设备信息", http.StatusConflict)
		return
	}
	s.launchRequest(w, r, deviceImportJob, func() error { return s.importDevice(input) })
}

func (s *Server) importDevice(input deviceImportRequest) error {
	ctx := s.operationContext()
	s.setMessage("正在检查当前环境…")
	if err := s.checkNoSignIns(ctx); err != nil {
		return err
	}
	profile, err := guestprofile.Load(s.profile)
	if err != nil {
		return usererror.Fail(deviceImportAction, "原因是设备配置没有读到", "导出诊断包后，用同一个环境包重试", err, usererror.ToolDiagnostics, usererror.ToolLog)
	}
	if profile == nil {
		return usererror.Fail(deviceImportAction, "原因是此环境没有设备配置", "用「彻底换新机」重建环境后，用同一个环境包重试", nil)
	}
	profile.Hostname = input.Device.Hardware.Hostname
	profile.DisplayWidth, profile.DisplayHeight = input.Width, input.Height
	profile.BrowserWidth, profile.BrowserHeight = input.Display.Width, input.Display.Height
	profile.WebGL, profile.Canvas = input.Display.WebGL, input.Display.Canvas
	if profile.WebGL == "disabled" {
		profile.GraphicsBackend = "" // one without 3D is refused
	}
	if err := profile.Validate(); err != nil {
		return usererror.Fail(deviceImportAction, "原因是包内的显示设置不能用于此环境", "改选「只添加账号」", err, usererror.ToolLog)
	}
	return deviceImportFailure(s.switchDeviceInPlace([]string{}, false, &importedDevice{
		hardware: input.Device.Hardware, machineID: input.Device.MachineID, profile: profile,
	}))
}

// checkNoSignIns: only an environment nobody signed in to takes another
// identity; a sign-in would go on as another machine's. The plugin asks the
// saved accounts alone, so this looks again, at the default login, the default
// Claude Desktop and the regular terminal's browser too.
func (s *Server) checkNoSignIns(ctx context.Context) error {
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	m.mu.Unlock()
	switch {
	case err != nil:
		return usererror.Fail(deviceImportAction, "原因是账号列表没有读到", "导出诊断包后，用同一个环境包重试", err, usererror.ToolDiagnostics, usererror.ToolLog)
	case len(list.Accounts) > 0:
		return usererror.Fail(deviceImportAction, "原因是环境里已有账号", "改选「只添加账号」", nil)
	case list.PendingLogin != "" || list.PendingDesktop != "":
		return usererror.Fail(deviceImportAction, "原因是有一个登录还没有完成", "完成或取消这个登录后重试", nil)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	reading, err := s.probeClaude(ctx, "default")
	switch {
	case err != nil:
		return usererror.Fail(deviceImportAction, "原因是普通终端的登录状态没有读到", "重启环境后，用同一个环境包重试", err, usererror.ToolRestart, usererror.ToolLog)
	case reading.LoggedIn:
		return usererror.Fail(deviceImportAction, "原因是普通终端已经登录", "在普通终端退出登录后重试，或改选「只添加账号」", nil)
	}
	if err := s.checkDefaultDesktop(ctx); err != nil {
		return err
	}
	if list.TerminalBrowser == "" {
		return nil
	}
	seen, err := s.checkGuestDevice(ctx, map[string]any{"display": list.TerminalBrowser})
	switch {
	case err != nil:
		return usererror.Fail(deviceImportAction, "原因是普通终端的浏览器没有读到", "重启环境后，用同一个环境包重试", err, usererror.ToolRestart, usererror.ToolLog)
	case seen.BrowserUsed:
		return usererror.Fail(deviceImportAction, "原因是普通终端的浏览器里有数据", "用「快速换机」清理「Claude Desktop 登录与应用数据」后重试，或改选「只添加账号」", nil)
	}
	return nil
}

// checkDefaultDesktop: a sign-in to the default Claude Desktop that is in no
// saved account. The rule is the login transfer's own (login_transfer.py).
func (s *Server) checkDefaultDesktop(ctx context.Context) error {
	ask := s.deviceReset.defaultDesktop
	if ask == nil {
		ask = func(ctx context.Context) ([]byte, error) { return s.guest(ctx, defaultDesktopCommand()) }
	}
	var answer struct {
		SignedIn *bool  `json:"signed_in"`
		Code     string `json:"code"`
		Line     int    `json:"line"`
	}
	data, err := ask(ctx)
	if err == nil {
		err = json.Unmarshal(data, &answer)
	}
	switch {
	case err == nil && answer.Code == "window_open":
		return usererror.Fail(deviceImportAction, "原因是默认 Claude Desktop 还开着，登录状态没有读到", "关闭 Claude Desktop 后，用同一个环境包重试", nil)
	case err != nil || answer.SignedIn == nil:
		if err == nil {
			err = fmt.Errorf("default Claude Desktop: %q, line %d", answer.Code, answer.Line)
		}
		return usererror.Fail(deviceImportAction, "原因是默认 Claude Desktop 的登录状态没有读到", "重启环境后，用同一个环境包重试", errors.Join(err, ctx.Err()), usererror.ToolRestart, usererror.ToolLog)
	case *answer.SignedIn:
		return usererror.Fail(deviceImportAction, "原因是默认 Claude Desktop 已经登录", "在 Claude Desktop 里退出登录并关闭它后重试，或改选「只添加账号」", nil)
	}
	return nil
}

var defaultDesktopCommand = sync.OnceValue(func() string {
	return "exec " + shellescape.QuoteCommand([]string{"/usr/bin/python3", "-I", "-c", inlinePython("login_transfer.py", loginTransferScript), "default-desktop"})
})

type guestDeviceCheck struct {
	Status      string   `json:"status"`
	Differs     []string `json:"differs"`
	BrowserUsed bool     `json:"browser_used"`
}

// checkGuestDevice asks the environment which of the given identifiers it
// does not have, or whether a display's browser was used. It changes nothing.
func (s *Server) checkGuestDevice(ctx context.Context, request map[string]any) (guestDeviceCheck, error) {
	var seen guestDeviceCheck
	request["action"] = "check"
	data, err := s.runGuestDeviceReset(ctx, request)
	if err == nil && (json.Unmarshal(data, &seen) != nil || seen.Status != "ok") {
		err = errors.New("the environment's device check gave no answer")
	}
	if err != nil {
		// A command a cancel ended reports its exit alone.
		err = errors.Join(err, ctx.Err())
	}
	return seen, err
}

// verifyImportedDevice reads the restarted environment back: the hardware it
// was started with, and what its system has.
func (s *Server) verifyImportedDevice(ctx context.Context, device *importedDevice) error {
	const retry = "重启环境后，用同一个环境包重试"
	failed := func(reason string, err error) error {
		return usererror.Fail(deviceImportAction, reason, retry, err, usererror.ToolRestart, usererror.ToolLog)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	info, err := s.hookCurrentLima(ctx, cage.InstanceName(s.profile, s.environmentDir()))
	if err != nil || info.Identity == nil {
		return failed("原因是重启后没有读到设备信息", err)
	}
	if *info.Identity != device.hardware {
		return failed("原因是重启后虚拟机身份与环境包不一致", nil)
	}
	request := map[string]any{"hostname": device.hardware.Hostname, "machine_id": device.machineID, "new_mac": device.hardware.MACAddress}
	if info.VMType == "qemu" {
		request["smbios"] = map[string]string{
			"product_uuid": device.hardware.UUID, "product_serial": device.hardware.SystemSerial,
			"board_serial": device.hardware.BoardSerial, "chassis_serial": device.hardware.ChassisSerial,
		}
	}
	seen, err := s.checkGuestDevice(ctx, request)
	if err != nil {
		return failed("原因是重启后没有读到设备信息", err)
	}
	if len(seen.Differs) == 0 {
		return nil
	}
	diagnostics.Log("error", "device-reset", "imported device differs after the restart: "+strings.Join(seen.Differs, " "))
	switch seen.Differs[0] {
	case "hostname":
		return failed("原因是重启后主机名与环境包不一致", nil)
	case "machine_id":
		return failed("原因是重启后系统标识与环境包不一致", nil)
	case "new_mac":
		return failed("原因是重启后网卡地址与环境包不一致", nil)
	}
	return failed("原因是重启后硬件标识与环境包不一致", nil)
}

// deviceImportFailure words a failure of the quick switch's steps for an
// import: its name, and the next try with the same package. A stop or a start
// that says itself what failed keeps its words.
func deviceImportFailure(err error) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	failure, ok := usererror.AsFailure(err)
	if !ok {
		return usererror.Unrecognized(deviceImportAction, err.Error(), "启动环境后，用同一个环境包重试", err, usererror.ToolStart, usererror.ToolLog)
	}
	if failure.Lead != usererror.LeadOf("快速换机") || len(failure.Tools) == 0 {
		return err
	}
	failure = failure.Doing(deviceImportAction)
	switch failure.Reason {
	case "原因是环境内重置未完成", "原因是环境内重置返回了无效结果": // nothing is reset here
		failure.Reason = "原因是环境内的系统标识没有更新完"
	}
	switch failure.Tools[0] {
	case usererror.ToolRestart:
		failure.Next = "重启环境后，用同一个环境包重试"
	case usererror.ToolDiagnostics:
		failure.Next = "导出诊断包后，用同一个环境包重试"
	default:
		failure.Next = "启动环境后，用同一个环境包重试"
	}
	return failure
}

// recordDeviceImport puts an import on record before the environment changes:
// one that ends before the guest answers is shown as unfinished as well.
func (s *Server) recordDeviceImport(before deviceResetSummary) error {
	err := s.saveLastDeviceResetResult(&deviceResetResult{
		Mode: "import", Incomplete: true, Stage: "更新系统标识", Before: before, CleanedItems: []string{},
	})
	if err != nil {
		return usererror.Fail(deviceImportAction, "原因是换机记录没有保存", "确认 Cage lite 配置目录可以读写，再用同一个环境包重试", fmt.Errorf("record: %w", err), usererror.ToolLog, usererror.ToolDiagnostics)
	}
	return nil
}
