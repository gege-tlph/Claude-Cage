package workbench

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// What the migration plugin's page is told. The page says an account's
// sign-ins are restored, or in the file, by the plugin's answer, and the
// plugin knows only what it asked for. Cage lite knows what was read back in
// the environment (transferRecord), so every answer goes through here: what
// is not confirmed is taken back, what was left out is named, and a failure
// the plugin cannot explain gets its cause.

// transferRecordFile is where `cage run` records how a login transfer ended.
const transferRecordFile = "login-transfer.json"

// transferRecord is that record, as far as it is needed here.
type transferRecord struct {
	Version int `json:"version"`
	// ID is another for each run: the same one before and after a call means
	// that nothing was transferred meanwhile.
	ID string `json:"id"`
	Op string `json:"op"`
	// Account is the display of the account's browser or Desktop.
	Account string `json:"account"`
	Result  string `json:"result"`
	Code    string `json:"code"`
	// "included" or "missing" in a file; "restored", "kept", "missing" or
	// "failed" in an account.
	Browser    string `json:"browser"`
	ClaudeCode string `json:"claude_code"`
	Desktop    string `json:"desktop"`
	// Failures has the code of each of these parts that failed.
	Failures map[string]string `json:"failures"`
	Cookies  int               `json:"cookies"`
	Storage  bool              `json:"storage"`
	Excluded []transferLeft    `json:"excluded"`
}

// transferLeft is something an account, a package or a device has that was not
// carried over.
type transferLeft struct {
	Kind  string `json:"kind"`
	Count int    `json:"count,omitempty"`
}

// The kinds this file adds to those of the record.
const (
	leftTerminalBrowser = "terminal_browser"
	leftOwnBrowser      = "own_network_browser"
	leftPackageExit     = "package_exit"
	leftCPUModel        = "cpu_model"
	leftRegion          = "region"
)

// transferNotice is what goes with an answer for the window to show beside the
// page, which has no words for it.
type transferNotice struct {
	Excluded []transferLeft `json:"excluded"`
	// CodeUnconfirmed: Claude Code's sign-in is in place, but no usage check
	// has gone through with it.
	CodeUnconfirmed bool               `json:"code_unconfirmed"`
	Failure         *usererror.Failure `json:"failure,omitempty"`
}

// transferReply is a tool's answer to the page with its notice, which the
// window takes out as _cage.
type transferReply struct {
	*mcp.CallToolResult
	notice *transferNotice
}

func (r transferReply) MarshalJSON() ([]byte, error) {
	data, err := json.Marshal(r.CallToolResult)
	if err != nil || r.notice == nil {
		return data, err
	}
	reply := map[string]any{}
	if err := json.Unmarshal(data, &reply); err != nil {
		return nil, err
	}
	if r.notice.Excluded == nil {
		r.notice.Excluded = []transferLeft{}
	}
	reply["_cage"] = r.notice
	return json.Marshal(reply)
}

// transferSession is what the answers of one page depend on.
type transferSession struct {
	// choices are the accounts of the last list, by what the page chooses.
	choices map[string]string
	// packageExit: the package has a route of its own. exitLeft: the page
	// asked to use it, and the environment's is used instead.
	packageExit, exitLeft bool
	// refusal is what the workbench last answered a program of the plugin
	// with, when it refused.
	refusal *transferRefusal
	// deviceSince is when the last device migration began, deviceDone whether
	// that of this package has ended well.
	deviceSince time.Time
	deviceDone  bool
}

type transferRefusal struct {
	text    string
	failure *usererror.Failure
}

// transferActions names each tool in a failure.
var transferActions = map[string]string{
	"export_choices":    "读取账号列表",
	"export_current":    "导出账号数据",
	"export_status":     "导出账号数据",
	"export_package":    "导出环境包",
	"preview_package":   "打开环境包",
	"cancel_preview":    "清除预览",
	"use_local_network": "配置网络",
	"import_here":       "导入账号数据",
	"migrate_device":    "覆盖设备信息",
	"migration_status":  "覆盖设备信息",
	"list_profiles":     "读取环境列表",
}

// unsupportedTransfer answers for what needs a second environment beside this
// one, which there is none of here. The plugin is not asked.
func unsupportedTransfer(tool string, arguments json.RawMessage) *usererror.Failure {
	switch tool {
	case "export_package":
		var input struct {
			Source string `json:"source"`
		}
		if json.Unmarshal(arguments, &input) != nil || input.Source != "disk" {
			return nil
		}
		fallthrough
	case "backup_status":
		return usererror.Fail("备份整盘", "原因是当前版本不支持整盘备份", "用「导出轻量包」搬账号和设备信息", nil)
	case "restore_disk", "profile_status":
		return usererror.Fail("恢复整盘备份", "原因是当前版本不支持整盘备份", "在原来的电脑上用「导出轻量包」导出账号和设备信息", nil)
	case "create_profile":
		return usererror.Fail("新建独立容器", "原因是当前版本不支持独立容器", "改选「只添加账号」，或在没有账号的环境里选「覆盖本机设备信息」", nil)
	case "open_profile":
		return usererror.Fail("打开独立环境", "原因是当前版本不支持独立容器", "在侧栏打开当前环境的账号", nil)
	}
	return nil
}

func (s *Server) transferRecord() *transferRecord {
	data, err := os.ReadFile(filepath.Join(s.profile, transferRecordFile))
	var record transferRecord
	if err != nil || json.Unmarshal(data, &record) != nil || record.Version != 1 || record.ID == "" {
		return nil
	}
	return &record
}

// transferMark is the last record's ID, for transferredSince.
func (s *Server) transferMark() string {
	if record := s.transferRecord(); record != nil {
		return record.ID
	}
	return ""
}

// transferredSince is the record of the login transfer that ran since mark,
// nil when none did.
func (s *Server) transferredSince(mark string) *transferRecord {
	if record := s.transferRecord(); record != nil && record.ID != mark {
		return record
	}
	return nil
}

// transferParts are the parts of an account in the order they are told in,
// with how a failure of each is called.
var transferParts = []struct{ name, restoring string }{
	{"browser", "恢复浏览器登录数据"},
	{"claude_code", "恢复 Claude Code 授权"},
	{"desktop", "恢复 Claude Desktop 授权"},
}

// failure is why the transfer failed, nil when it did not. For an import with
// parts that failed it is about the first of them.
func (r *transferRecord) failure(action string) *usererror.Failure {
	code := r.Code
	if r.Op == "restore" {
		for _, part := range transferParts {
			if failed := r.Failures[part.name]; failed != "" {
				action, code = part.restoring, failed
				break
			}
		}
	}
	if r.Result == "ok" && code == "" {
		return nil
	}
	importing := r.Op == "restore"
	again := "在账号浏览器和 Desktop 里重新登录后再导出"
	if importing {
		again = "在原来的电脑上重新导出环境包"
	}
	switch code {
	case "run_refused":
		return usererror.Fail(action, "原因是插件发来的请求不认识", "重试；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	case "not_running":
		return usererror.Fail(action, "原因是环境没有运行", "启动环境后重试", nil, usererror.ToolStart)
	case "window_open":
		return usererror.Fail(action, "原因是此账号的浏览器或 Desktop 还开着", "关闭这些窗口后重试", nil)
	case "undecryptable":
		return usererror.Fail(action, "原因是登录数据解不开", again, nil)
	case "unreadable":
		return usererror.Fail(action, "原因是登录数据的格式读不出", again, nil)
	case "too_large":
		return usererror.Fail(action, "原因是浏览器的登录数据超过 20 MiB", "在账号浏览器里清理不用的网站 Cookie 后再导出", nil)
	case "browser_used":
		return usererror.Fail(action, "原因是此账号的浏览器里已经有数据，没有覆盖", "删除这张账号卡片，再用同一个环境包导入", nil)
	case "desktop_used":
		return usererror.Fail(action, "原因是此账号的 Desktop 里已经有数据，没有覆盖", "删除这张账号卡片，再用同一个环境包导入", nil)
	case "disk_full":
		return usererror.Fail(action, "原因是环境磁盘空间不足", "清理环境磁盘后重试", nil, usererror.ToolResources)
	case "interrupted":
		return usererror.Fail(action, "原因是登录数据的搬运中途停了", "确认环境正在运行，再重试", nil, usererror.ToolLog)
	}
	return usererror.Fail(action, "原因是登录数据的搬运程序出错", "重试；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
}

// What the plugin says for a failure whose cause only Cage lite knows.
const (
	pluginSaysTransfer = "未能完整读取或恢复登录数据。请检查账号浏览器和 Desktop，原有数据已保留。"
	pluginSaysDevice   = "无法读取当前设备，请先启动本机环境并确认已安装支持容器迁移的版本。"
	pluginSaysTimeout  = "操作超时，请检查工作台任务状态。"
	pluginSaysDeadline = "操作超时，请检查当前网络设置。"
	pluginSaysNothing  = "操作未完成。"
)

var (
	// The workbench refused something the plugin asked for.
	pluginSaysRefused = []string{
		"工作台未完成操作，请检查工作台任务和网络状态。",
		"未能确认账号浏览器是否已创建，请先检查账号面板。",
		"账号已保留，名称尚未恢复，请用同一包重试。",
		"账号窗口未完成操作，未导出登录态。",
	}
	// A job it started failed.
	pluginSaysJob = []string{
		"账号窗口任务未完成，未导出登录态。",
		"未确认设备迁移完成，请检查工作台任务并使用同一环境包重试。",
	}
	// server.py appends these fields to a failure: a closed set of names,
	// numbers and places in its own files.
	pluginDetail = regexp.MustCompile(` operation=[a-z._-]+ · type=[A-Za-z_]+(?: · [a-z]+=[^\s·]+)*$`)
)

// transferText is what the page shows for a failure of tool. text is the
// plugin's, which stays as it is where it names the cause itself. mark and
// since are from before the call.
func (s *Server) transferText(tool, text, mark string, since time.Time) string {
	detail := strings.TrimSpace(pluginDetail.FindString(text))
	text = strings.TrimSpace(pluginDetail.ReplaceAllString(text, ""))
	if detail != "" {
		diagnostics.Log("warn", "transfer", tool+" failed: "+detail)
	}
	if failure := s.transferCause(tool, text, detail, mark, since); failure != nil {
		return failure.Error()
	}
	return text
}

func (s *Server) transferCause(tool, text, detail, mark string, since time.Time) *usererror.Failure {
	action := transferActions[tool]
	saving := tool == "export_current" || tool == "export_status" || tool == "export_package"
	field := func(names ...string) bool {
		return slices.ContainsFunc(strings.Split(detail, " · "), func(field string) bool { return slices.Contains(names, field) })
	}
	switch {
	case text == pluginSaysTransfer:
		record := s.transferredSince(mark)
		if record == nil {
			return usererror.Fail(action, "原因是环境没有运行搬运程序", "确认环境正在运行，再重试", nil, usererror.ToolLog)
		}
		if failure := record.failure(action); failure != nil {
			return failure
		}
		return usererror.Fail(action, "原因是登录数据的搬运程序出错", "重试；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	case slices.Contains(pluginSaysRefused, text):
		s.transfer.mu.Lock()
		refusal := s.transfer.session.refusal
		s.transfer.mu.Unlock()
		switch {
		case refusal == nil:
			return usererror.Unrecognized(action, text, "重试；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
		case refusal.failure != nil:
			return refusal.failure.Doing(action)
		}
		return usererror.Unrecognized(action, refusal.text, "按错误处理后重试", nil, usererror.ToolLog)
	case slices.Contains(pluginSaysJob, text):
		if job := s.jobs.failedSince(since); job != nil {
			if job.Failure != nil {
				return job.Failure.Doing(action)
			}
			return usererror.Unrecognized(action, job.Error, "按错误处理后重试", nil, usererror.ToolLog)
		}
		return usererror.Fail(action, "原因是工作台的任务没有完成", "看日志里的原因，再重试", nil, usererror.ToolLog)
	case text == pluginSaysDevice:
		return usererror.Fail(action, "原因是没有读到这台设备的信息", "启动环境后重试；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	case text == pluginSaysTimeout && strings.Contains(detail, "location=native.py"):
		return usererror.Fail(action, "原因是系统窗口在 50 秒内没有完成", "重试，在 50 秒内选好文件并输入密码", nil)
	case text == pluginSaysTimeout || text == pluginSaysDeadline:
		return usererror.Fail(action, "原因是操作没有在限定时间内完成", "等工作台的任务结束后重试", nil, usererror.ToolLog)
	case text == pluginSaysNothing && field("winerror=112", "winerror=39", "errno=28"):
		return usererror.Fail(action, "原因是磁盘空间不足", "清理这台电脑的磁盘，或换一个位置后重试", nil)
	case text == pluginSaysNothing && saving && field("winerror=1", "winerror=50", "errno=95", "errno=45", "errno=1"):
		// The plugin publishes the finished file with a hard link.
		return usererror.Fail(action, "原因是所选磁盘不支持直接保存，常见于 exFAT、FAT32 的 U 盘", "先保存到电脑的硬盘，再复制过去", nil)
	case text == pluginSaysNothing && saving && field("winerror=5", "errno=13"):
		return usererror.Fail(action, "原因是没有写入所选文件夹的权限", "换一个文件夹保存", nil)
	case text == pluginSaysNothing:
		return usererror.Unrecognized(action, detail, "重试；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	}
	return nil
}

// callTransfer asks about and makes one call of the page. Once let through it
// is seen to its end, also when the page is gone meanwhile.
func (s *Server) callTransfer(ctx context.Context, run *transferRun, name string, arguments json.RawMessage) (any, error) {
	t := &s.transfer
	if failure := unsupportedTransfer(name, arguments); failure != nil {
		return toolFailure(failure), nil
	}
	if name == "export_status" {
		return t.exportAnswer()
	}
	askedForExit := name == "prepare_network"
	if askedForExit {
		// The plugin would import the package's route and restart the core.
		// The account goes out with this environment instead.
		name = "use_local_network"
	}
	if work := t.busy(); work != "" && transferWork[name] != "" {
		return toolFailure(transferBusyError{work}.failure(transferActions[name])), nil
	}
	if err := run.plugin.ApproveFromView(ctx, name, arguments); err != nil {
		return nil, err
	}
	done, err := t.begin(run, name)
	if err != nil {
		return nil, err
	}
	defer done()
	ctx, cancel := context.WithTimeout(run.ctx, transferCallWait)
	defer cancel()
	since, mark := time.Now(), s.transferMark()
	signedIn := map[string]bool{}
	if transferWork[name] != "" {
		t.mu.Lock()
		t.session.refusal = nil
		if name == "migrate_device" {
			t.session.deviceSince = since
		}
		t.mu.Unlock()
	}
	if name == "import_here" {
		signedIn = s.signedInAccounts()
	}
	result, err := run.plugin.CallApproved(ctx, name, arguments, transferCallWait)
	if err != nil {
		return nil, err
	}
	if result.IsError {
		if name == "migration_status" {
			t.mu.Lock()
			since = t.session.deviceSince
			t.mu.Unlock()
		}
		return toolFailure(plainError(s.transferText(name, toolText(result), mark, since))), nil
	}
	reply := transferReply{CallToolResult: result}
	switch name {
	case "export_choices":
		s.keepTransferChoices(result)
	case "export_current":
		if toolField(result, "running") == true {
			t.mu.Lock()
			t.export = transferExport{started: true, running: true}
			t.mu.Unlock()
			go s.watchTransferExport(run, mark, since, t.chosen(arguments))
		}
	case "preview_package":
		t.mu.Lock()
		t.session.packageExit, t.session.exitLeft, t.session.deviceDone = toolField(result, "can_replace") == true, false, false
		t.mu.Unlock()
	case "use_local_network":
		t.mu.Lock()
		t.session.exitLeft = askedForExit && t.session.packageExit
		t.mu.Unlock()
		reply.notice = t.withoutExit(nil)
	case "migration_status":
		if toolField(result, "running") != true {
			t.mu.Lock()
			t.session.deviceDone = true
			t.mu.Unlock()
			reply.notice = t.withoutExit(&transferNotice{Excluded: s.deviceLeft()})
		}
	case "import_here":
		notice := s.importAnswer(ctx, result, mark, since, signedIn)
		t.mu.Lock()
		deviceDone := t.session.deviceDone
		t.mu.Unlock()
		if deviceDone {
			// The page went on from the device: one notice for both.
			notice.Excluded = append(notice.Excluded, s.deviceLeft()...)
		}
		reply.notice = t.withoutExit(notice)
	}
	return reply, nil
}

type plainError string

func (e plainError) Error() string { return string(e) }

func toolText(result *mcp.CallToolResult) string {
	for _, content := range result.Content {
		if text, ok := content.(*mcp.TextContent); ok {
			return text.Text
		}
	}
	return ""
}

// withoutExit adds the package's route to notice when it was asked for and is
// not used.
func (t *transferPlugin) withoutExit(notice *transferNotice) *transferNotice {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.session.exitLeft {
		return notice
	}
	if notice == nil {
		notice = &transferNotice{}
	}
	notice.Excluded = append(notice.Excluded, transferLeft{Kind: leftPackageExit})
	return notice
}

// deviceLeft is what of a package's device the last import of one left as this
// computer has it (device_reset.go).
func (s *Server) deviceLeft() []transferLeft {
	kinds := []string{leftCPUModel, leftRegion}
	var last struct {
		Mode     string   `json:"mode"`
		Excluded []string `json:"excluded"`
	}
	if data, err := os.ReadFile(s.deviceResetLastResultPath()); err == nil && json.Unmarshal(data, &last) == nil && last.Mode == "import" && len(last.Excluded) > 0 {
		kinds = last.Excluded
	}
	left := make([]transferLeft, len(kinds))
	for i, kind := range kinds {
		left[i] = transferLeft{Kind: kind}
	}
	return left
}

// keepTransferChoices remembers which account each choice of the list is. The
// plugin names them by a word of its own, in the order of the account file as
// it stands, without those that have no name there.
func (s *Server) keepTransferChoices(result *mcp.CallToolResult) {
	var answer struct {
		Accounts []struct {
			Selection string `json:"selection"`
			Label     string `json:"label"`
		} `json:"accounts"`
	}
	data, _ := json.Marshal(result.StructuredContent)
	_ = json.Unmarshal(data, &answer)
	var list claudeAccountList
	if file, err := os.ReadFile(filepath.Join(s.profile, "claude-accounts.json")); err == nil {
		_ = decodeClaudeAccounts(file, &list)
	}
	choices, i := map[string]string{}, 0
	for _, a := range list.Accounts {
		label := strings.TrimSpace(cmp.Or(a.Label, a.Email, a.Name))
		if label == "" {
			continue
		}
		if i == len(answer.Accounts) || answer.Accounts[i].Label != label {
			choices = nil
			break
		}
		choices[answer.Accounts[i].Selection] = a.ID
		i++
	}
	if i != len(answer.Accounts) {
		choices = nil
	}
	if choices == nil {
		diagnostics.Log("warn", "transfer", "the plugin's accounts are not those of the account list")
	}
	s.transfer.mu.Lock()
	s.transfer.session.choices = choices
	s.transfer.mu.Unlock()
}

// chosen is the account an export is of, or empty.
func (t *transferPlugin) chosen(arguments json.RawMessage) string {
	var input struct {
		Selection string `json:"selection"`
	}
	_ = json.Unmarshal(arguments, &input)
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.session.choices[input.Selection]
}

// browserLeft names the browser of an exported account that the plugin does not
// find in the account file: 普通终端's, or one stored apart (browserApart).
func (s *Server) browserLeft(id string) []transferLeft {
	s.claudeAccounts.mu.Lock()
	list, err := s.loadClaudeAccounts()
	s.claudeAccounts.mu.Unlock()
	a := list.find(id)
	if err != nil || a == nil {
		return nil
	}
	switch {
	case a.browserApart():
		return []transferLeft{{Kind: leftOwnBrowser}}
	case list.TerminalBrowser != "" && list.terminalAccount().ID == a.ID:
		return []transferLeft{{Kind: leftTerminalBrowser}}
	}
	return nil
}

// watchTransferExport waits for the export under way and keeps its result.
func (s *Server) watchTransferExport(run *transferRun, mark string, since time.Time, account string) {
	finish := func(reply transferReply, err error) {
		s.transfer.mu.Lock()
		s.transfer.export = transferExport{started: true, at: time.Now(), result: reply, err: err}
		s.transfer.mu.Unlock()
	}
	for {
		select {
		case <-run.ctx.Done():
			finish(transferReply{}, errTransferClosed)
			return
		case <-time.After(s.transfer.pollEvery()):
		}
		// Without a limit: the plugin answers one call after another, and an
		// answer given up on would take the result with it.
		result, err := run.plugin.CallApproved(run.ctx, "export_status", json.RawMessage(`{}`), 0)
		if err == nil && !result.IsError && toolField(result, "running") == true {
			continue
		}
		switch {
		case err != nil && run.ctx.Err() != nil:
			finish(transferReply{}, errTransferClosed)
		case err != nil:
			finish(transferReply{}, err)
		default:
			finish(s.exportResult(result, mark, since, account), nil)
		}
		return
	}
}

// exportResult is the plugin's result of an account's export with what the
// environment confirmed.
func (s *Server) exportResult(result *mcp.CallToolResult, mark string, since time.Time, account string) transferReply {
	if result.IsError {
		return transferReply{CallToolResult: toolFailure(plainError(s.transferText("export_status", toolText(result), mark, since)))}
	}
	if toolField(result, "cancelled") == true {
		return transferReply{CallToolResult: result}
	}
	record := s.transferredSince(mark)
	included, _ := toolField(result, "included").(map[string]any)
	if record == nil || record.Op != "snapshot" || record.Result != "ok" || included == nil {
		return transferReply{CallToolResult: toolFailure(usererror.Fail("导出账号数据", "原因是没有读到登录数据的核对结果，文件已经保存", "删除这个文件，再重新导出", nil, usererror.ToolLog))}
	}
	// The plugin counts a Desktop that was opened and never signed in.
	for name, state := range map[string]string{"browser": record.Browser, "code": record.ClaudeCode, "desktop": record.Desktop} {
		included[name] = included[name] == true && state == "included"
	}
	return transferReply{CallToolResult: result, notice: &transferNotice{Excluded: append(slices.Clone(record.Excluded), s.browserLeft(account)...)}}
}

// exportAnswer is the plugin's answer to a look at the export.
func (t *transferPlugin) exportAnswer() (any, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case !t.export.started:
		return toolFailure(usererror.Fail("查看导出结果", "原因是没有正在进行的导出", "重新导出", nil)), nil
	case t.export.running:
		return toolAnswer(map[string]any{"running": true}), nil
	case t.export.err != nil:
		return nil, t.export.err
	}
	return t.export.result, nil
}

// importAnswer corrects the plugin's result of an import by what was read back
// in the environment, and confirms Claude Code's sign-in.
func (s *Server) importAnswer(ctx context.Context, result *mcp.CallToolResult, mark string, since time.Time, signedIn map[string]bool) *transferNotice {
	answer, _ := result.StructuredContent.(map[string]any)
	if answer == nil {
		return &transferNotice{}
	}
	// The address a package's route was seen at is this environment's.
	delete(answer, "imported_exit")
	claims := func(name string) bool { return answer[name] == "restored" || answer[name] == "queued" }
	record := s.transferredSince(mark)
	if record == nil || record.Op != "restore" {
		if !claims("cookies") && !claims("code") && !claims("desktop") && answer["cookies"] != "pending" {
			return &transferNotice{} // the package has no sign-ins: nothing was transferred
		}
		for _, name := range []string{"cookies", "code", "desktop"} {
			if claims(name) {
				answer[name] = "pending"
			}
		}
		return &transferNotice{Failure: usererror.Fail("导入账号数据", "原因是没有读到登录数据的恢复结果", "确认环境正在运行，再用同一个环境包重试", nil, usererror.ToolLog)}
	}
	if claims("cookies") {
		switch record.Browser {
		case "restored":
			answer["cookie_count"] = record.Cookies
		case "kept":
			answer["cookies"] = "kept"
		case "missing":
			answer["cookies"] = "empty" // none that is still of use
		default:
			answer["cookies"] = "pending"
		}
	}
	answer["browser_state"] = answer["browser_state"] == true && record.Storage && len(record.Excluded) == 0
	for name, state := range map[string]string{"code": record.ClaudeCode, "desktop": record.Desktop} {
		if !claims(name) {
			continue
		}
		switch state {
		case "restored", "kept":
			answer[name] = "restored"
		default:
			answer[name] = "failed"
		}
	}
	notice := &transferNotice{Excluded: slices.Clone(record.Excluded), Failure: record.failure("导入账号数据")}
	if answer["code"] == "restored" {
		notice.CodeUnconfirmed = !s.confirmTransferredLogin(ctx, record.Account, since, signedIn)
	}
	return notice
}

// signedInAccounts are the accounts that have signed in to Claude Code.
func (s *Server) signedInAccounts() map[string]bool {
	s.claudeAccounts.mu.Lock()
	defer s.claudeAccounts.mu.Unlock()
	list, _ := s.loadClaudeAccounts()
	signedIn := map[string]bool{}
	for _, a := range list.Accounts {
		signedIn[a.ID] = a.Email != ""
	}
	return signedIn
}

// confirmTransferredLogin reports whether a usage check went through with the
// sign-in put into the account with this display. The plugin asks for one
// itself, within the time its import has left. An account new to Claude Code
// then takes part in allocation, as after any completed sign-in.
func (s *Server) confirmTransferredLogin(ctx context.Context, display string, since time.Time, signedIn map[string]bool) bool {
	read := func() (a claudeAccount, confirmed bool) {
		s.claudeAccounts.mu.Lock()
		defer s.claudeAccounts.mu.Unlock()
		list, err := s.loadClaudeAccounts()
		owner := list.displayOwner(display)
		if err != nil || owner == nil {
			return claudeAccount{}, false
		}
		return *owner, owner.Status == "ready" && owner.UsageCheckedAt >= since.Unix() &&
			!slices.Contains([]string{"", "error", "unverified", "identity_changed"}, owner.UsageStatus)
	}
	a, confirmed := read()
	if a.ID == "" {
		return false
	}
	if !confirmed {
		if err := s.refreshClaudeUsage(ctx, claudeAccountInput{Action: "refresh", ID: a.ID}); err != nil {
			diagnostics.Log("warn", "transfer", fmt.Sprintf("imported sign-in not confirmed: %v", err))
		}
		if a, confirmed = read(); !confirmed {
			return false
		}
	}
	if enabled := true; !a.Enabled && !signedIn[a.ID] {
		if _, _, err := s.updateClaudeAccounts(ctx, claudeAccountInput{Action: "update", ID: a.ID, Enabled: &enabled}); err != nil {
			diagnostics.Log("warn", "transfer", fmt.Sprintf("imported account not enabled: %v", err))
		}
	}
	return true
}

// transferStatus tells the window about the last export of an account, which
// its page may have left before it ended.
func (s *Server) transferStatus(w http.ResponseWriter, r *http.Request) {
	if !s.transferHere(r) {
		httpFailure(w, errTransferElsewhere, http.StatusForbidden)
		return
	}
	s.transfer.mu.Lock()
	export := s.transfer.export
	s.transfer.mu.Unlock()
	reply := struct {
		// State is "none", "running", "done", "cancelled" or "failed".
		State    string             `json:"state"`
		At       int64              `json:"at,omitempty"`
		Included map[string]any     `json:"included,omitempty"`
		Excluded []transferLeft     `json:"excluded"`
		Failure  *usererror.Failure `json:"failure,omitempty"`
		Error    string             `json:"error,omitempty"`
	}{State: "none", Excluded: []transferLeft{}}
	if !export.at.IsZero() {
		reply.At = export.at.Unix()
	}
	switch result := export.result; {
	case !export.started:
	case export.running:
		reply.State = "running"
	case export.err != nil:
		reply.State, reply.Error = "failed", export.err.Error()
		reply.Failure, _ = usererror.AsFailure(export.err)
	case result.IsError:
		reply.State, reply.Error = "failed", toolText(result.CallToolResult)
	case toolField(result.CallToolResult, "cancelled") == true:
		reply.State = "cancelled"
	default:
		reply.State = "done"
		reply.Included, _ = toolField(result.CallToolResult, "included").(map[string]any)
		if result.notice != nil && len(result.notice.Excluded) > 0 {
			reply.Excluded = result.notice.Excluded
		}
	}
	jsonReply(w, reply)
}

// transferNetwork tells the window, when the page is about to import, whether
// the environment is online, and if not whether starting it is what is
// missing. It changes nothing: above all it does not end a pause.
func (s *Server) transferNetwork(w http.ResponseWriter, r *http.Request) {
	if !s.transferHere(r) {
		httpFailure(w, errTransferElsewhere, http.StatusForbidden)
		return
	}
	if !readJSON(w, r, &struct{}{}) {
		return
	}
	const action = "配置网络"
	setup, err := s.initializationState()
	if err != nil {
		requestError(w, err)
		return
	}
	running, job := s.vmRunning(), s.jobs.snapshot()
	s.mu.Lock()
	online := running && s.ready && s.networkOpenLocked(time.Now())
	paused, reason := s.networkPaused, s.currentNetworkErrorLocked()
	s.mu.Unlock()
	var reply struct {
		Ready bool `json:"ready"`
		// CanStart: the environment is stopped; the window may offer to start
		// it. Failure is then why the last start failed, if it did.
		CanStart bool `json:"can_start"`
		// Waiting: something is under way; ask again.
		Waiting bool               `json:"waiting"`
		Failure *usererror.Failure `json:"failure,omitempty"`
	}
	switch {
	case setup.Required:
		reply.Failure = usererror.Fail(action, "原因是环境还没有安装", "先完成安装和联网，再点「下一步：配置网络」", nil, usererror.ToolContinueInstall)
	case paused:
		reply.Failure = usererror.Fail(action, "原因是外网已手动暂停", "恢复外网，再点「下一步：配置网络」", nil)
	case online:
		reply.Ready = true
	case job.Running:
		reply.Waiting = true
	case !running:
		reply.CanStart = true
		if job.Kind == "start" && job.Error != "" {
			if reply.Failure = job.Failure; reply.Failure == nil {
				reply.Failure = usererror.Unrecognized("启动环境", job.Error, "按错误处理后重试", nil, usererror.ToolLog)
			}
		}
	case reason != "":
		reply.Failure = usererror.Unrecognized(action, reason, "在「网络与代理」里处理，再点「下一步：配置网络」", nil, usererror.ToolSettingsNetwork, usererror.ToolLog)
	default:
		reply.Waiting = true
	}
	jsonReply(w, reply)
}

// transferRequest checks a request that says it comes from a program the
// migration plugin started, and keeps what it is refused with. It answers
// itself, and returns nil, when the token is not the plugin's.
func (s *Server) transferRequest(w http.ResponseWriter, r *http.Request) (_ http.ResponseWriter, done func()) {
	token := r.Header.Get(transferHeader)
	if token == "" {
		return w, func() {}
	}
	if !s.transfer.authenticates(token) {
		httpFailure(w, errTransferClosed, http.StatusForbidden)
		return nil, nil
	}
	response := &transferResponse{diagnosticResponse: &diagnosticResponse{ResponseWriter: w}}
	return response, func() {
		if response.status < http.StatusBadRequest {
			return
		}
		refusal := &transferRefusal{text: strings.TrimSpace(string(response.text))}
		if data, err := base64.RawURLEncoding.DecodeString(response.Header().Get("X-Cage-Failure")); err == nil && len(data) > 0 {
			var failure usererror.Failure
			if json.Unmarshal(data, &failure) == nil {
				refusal.failure = &failure
			}
		}
		s.transfer.mu.Lock()
		s.transfer.session.refusal = refusal
		s.transfer.mu.Unlock()
	}
}

// fromTransfer: the request comes from a program the migration plugin started.
// transferRequest has refused any other token.
func (s *Server) fromTransfer(r *http.Request) bool {
	return s.transfer.authenticates(r.Header.Get(transferHeader))
}

// transferResponse keeps the start of a refusal's text.
type transferResponse struct {
	*diagnosticResponse
	text []byte
}

func (w *transferResponse) Write(b []byte) (int, error) {
	n, err := w.diagnosticResponse.Write(b)
	if w.status >= http.StatusBadRequest {
		w.text = append(w.text, b[:min(len(b), 1024-len(w.text))]...)
	}
	return n, err
}

// failedSince is the last job begun since then that failed, nil when none did.
func (m *jobManager) failedSince(since time.Time) *Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, job := range []Job{m.state, m.previous} {
		if job.Error != "" && !job.Running && !job.started.Before(since) {
			return &job
		}
	}
	return nil
}

// toolAnswer is a tool's answer as the migration plugin gives it.
func toolAnswer(content map[string]any) *mcp.CallToolResult {
	return &mcp.CallToolResult{StructuredContent: content, Content: []mcp.Content{&mcp.TextContent{Text: "完成"}}}
}

// toolFailure is a tool's failure, whose text the page shows.
func toolFailure(err error) *mcp.CallToolResult {
	return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}
}

func toolField(result *mcp.CallToolResult, name string) any {
	content, _ := result.StructuredContent.(map[string]any)
	return content[name]
}
