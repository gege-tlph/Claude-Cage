package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// recordOf is what `cage run` writes after a login transfer, with fields over
// those of a whole one.
func recordOf(id, op string, fields map[string]any) map[string]any {
	out := map[string]any{"version": 1, "id": id, "op": op, "account": "", "result": "ok", "code": "", "excluded": []any{}}
	for name, value := range fields {
		out[name] = value
	}
	return out
}

// stoppedRun is what `cage run` writes when the transfer itself did not run, or
// not to its end: the record then says neither what was asked for nor for whom.
func stoppedRun(t *testing.T, code string) map[string]any {
	t.Helper()
	dir := t.TempDir()
	record, err := BeginLoginTransfer(dir)
	if err == nil {
		err = record.Fail(dir, code)
	}
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]any{}
	data, _ := os.ReadFile(filepath.Join(dir, loginTransferFile))
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func leftOf(kinds ...any) []any {
	out := []any{}
	for i := 0; i < len(kinds); i += 2 {
		out = append(out, map[string]any{"kind": kinds[i], "count": kinds[i+1]})
	}
	return out
}

// notice is the reply's part for the window.
func (r pageReply) notice(t *testing.T) transferNotice {
	t.Helper()
	var reply struct {
		Notice *transferNotice `json:"_cage"`
	}
	if err := json.Unmarshal([]byte(r.body), &reply); err != nil {
		t.Fatal(err)
	}
	if reply.Notice == nil {
		return transferNotice{}
	}
	return *reply.Notice
}

func leftKinds(left []LoginTransferLeft) string {
	out := []string{}
	for _, item := range left {
		out = append(out, item.Kind)
	}
	return strings.Join(out, ",")
}

// What needs a second environment is refused in words of its own, without
// asking the plugin or the user. The page always offers a separate container.
func TestTransferRefusesWhatIsNotSupported(t *testing.T) {
	h := newTransferTest(t)
	for _, c := range []struct{ tool, arguments, want string }{
		{"create_profile", `{"preview":"p","label":"a"}`, "新建独立容器失败，原因是当前版本不支持独立容器。解决建议：改选「只添加账号」，或在没有账号的环境里选「覆盖本机设备信息」。"},
		{"profile_status", `{}`, "恢复整盘备份失败，原因是当前版本不支持整盘备份。"},
		{"restore_disk", `{}`, "恢复整盘备份失败，原因是当前版本不支持整盘备份。"},
		{"backup_status", `{}`, "备份整盘失败，原因是当前版本不支持整盘备份。"},
		{"export_package", `{"source":"disk"}`, "备份整盘失败，原因是当前版本不支持整盘备份。"},
		{"open_profile", `{"id":"x"}`, "打开独立环境失败，原因是当前版本不支持独立容器。"},
	} {
		if reply := h.call(c.tool, c.arguments); !reply.IsError || !strings.HasPrefix(reply.text(), c.want) {
			t.Errorf("%s: %+v", c.tool, reply)
		}
	}
	if len(h.called()) != 0 || len(h.questions()) != 0 {
		t.Errorf("called %q, asked %+v", h.called(), h.questions())
	}
}

// A package's route is not imported: the environment's own is used, and that
// is said where the page had asked for the package's.
func TestTransferKeepsTheEnvironmentsRoute(t *testing.T) {
	h := newTransferTest(t)
	h.answer("use_local_network", transferTestAnswer{Content: map[string]any{"exit_node_id": ""}})
	h.answer("migration_status", transferTestAnswer{Content: map[string]any{"running": false}})
	for _, c := range []struct {
		name, tool  string
		packageExit bool
		want        string
	}{
		{"the page asks for the package's route", "prepare_network", true, "package_exit"},
		{"the user chose the environment's", "use_local_network", true, ""},
		{"the package has none", "prepare_network", false, ""},
	} {
		h.answer("preview_package", transferTestAnswer{Content: map[string]any{"preview": "p", "can_replace": c.packageExit}})
		h.call("preview_package", "{}")
		reply := h.call(c.tool, `{"preview":"p"}`)
		if reply.IsError || reply.Content["exit_node_id"] != "" || leftKinds(reply.notice(t).Excluded) != c.want {
			t.Errorf("%s: %s", c.name, reply.body)
		}
		if got := h.called(); slices.Contains(got, "prepare_network") || got[len(got)-1] != "use_local_network" {
			t.Errorf("%s: called %q", c.name, got)
		}
		if asked := h.questions(); asked[len(asked)-1].Tool != "use_local_network" {
			t.Errorf("%s: asked about %s", c.name, asked[len(asked)-1].Tool)
		}
		// Said again once the work is done, with what a device leaves behind.
		want := strings.TrimSuffix("cpu_model,region,"+c.want, ",")
		if got := leftKinds(h.call("migration_status", `{"preview":"p"}`).notice(t).Excluded); got != want {
			t.Errorf("%s: %q at the end, want %q", c.name, got, want)
		}
		if got := leftKinds(h.call("import_here", `{"preview":"p"}`).notice(t).Excluded); got != want {
			t.Errorf("%s: %q with the account after the device, want %q", c.name, got, want)
		}
	}
}

// What the import of a device left out comes from its own result.
func TestTransferTellsWhatTheDeviceLeftOut(t *testing.T) {
	h := newTransferTest(t)
	h.answer("migration_status", transferTestAnswer{Content: map[string]any{"running": true}})
	if reply := h.call("migration_status", "{}"); reply.notice(t).Excluded != nil {
		t.Errorf("under way: %s", reply.body)
	}
	h.answer("migration_status", transferTestAnswer{Content: map[string]any{"running": false}})
	for mode, want := range map[string]string{"import": "cpu_model,region,smbios", "quick": "cpu_model,region"} {
		if err := writePrivate(h.deviceResetLastResultPath(), map[string]any{"mode": mode, "excluded": []string{"cpu_model", "region", "smbios"}}); err != nil {
			t.Fatal(err)
		}
		if got := leftKinds(h.call("migration_status", "{}").notice(t).Excluded); got != want {
			t.Errorf("%s: %q", mode, got)
		}
	}
}

// The page says that sign-ins are restored only as far as they were read back
// in the environment.
func TestImportSaysWhatWasReadBack(t *testing.T) {
	restored := map[string]any{"label": "a", "network": "kept", "cookies": "restored", "cookie_count": 0, "browser_state": true, "code": "missing", "desktop": "missing"}
	with := func(fields map[string]any) map[string]any {
		out := map[string]any{}
		for _, from := range []map[string]any{restored, fields} {
			for name, value := range from {
				out[name] = value
			}
		}
		return out
	}
	for name, c := range map[string]struct {
		before, record map[string]any
		content        map[string]any
		want           map[string]any
		excluded       string
		failure        string
		web            bool // the window says that claude.ai's sign-in is there
		unconfirmed    bool // Claude Code's is there, and there is no account to try it with
	}{
		"a Chrome profile, whole": {
			content: with(map[string]any{"imported_exit": map[string]any{"name": "n", "ip": "192.0.2.1"}}),
			record:  recordOf("1", "restore", map[string]any{"browser": "restored", "cookies": 40, "storage": true, "claude_web": true}),
			want:    with(map[string]any{"cookie_count": 40.0}),
		},
		"its cookies that end with the browser": {
			content:  restored,
			record:   recordOf("1", "restore", map[string]any{"browser": "restored", "cookies": 40, "storage": true, "claude_web": true, "excluded": leftOf("session_cookies", 5)}),
			want:     with(map[string]any{"cookie_count": 40.0}),
			excluded: "session_cookies",
		},
		"some of its cookies cannot be read": {
			content:  restored,
			record:   recordOf("1", "restore", map[string]any{"browser": "restored", "cookies": 40, "storage": true, "excluded": leftOf("unreadable_cookies", 1)}),
			want:     with(map[string]any{"cookie_count": 40.0, "browser_state": false}),
			excluded: "unreadable_cookies",
		},
		"a Firefox profile: its cookies only": {
			content:  restored,
			record:   recordOf("1", "restore", map[string]any{"browser": "restored", "cookies": 12, "claude_web": true, "excluded": leftOf("firefox_storage", 3, "container_cookies", 2)}),
			want:     with(map[string]any{"cookie_count": 12.0, "browser_state": false}),
			excluded: "firefox_storage,container_cookies",
			web:      true,
		},
		"a list of cookies, which the page counts": {
			content: with(map[string]any{"browser_state": false}),
			record:  recordOf("1", "restore", map[string]any{"browser": "restored", "cookies": 9, "claude_web": true}),
			want:    with(map[string]any{"cookie_count": 9.0, "browser_state": false}),
		},
		"a list of cookies, not all of it": {
			content:  with(map[string]any{"browser_state": false}),
			record:   recordOf("1", "restore", map[string]any{"browser": "restored", "cookies": 8, "claude_web": true, "excluded": leftOf("container_cookies", 1)}),
			want:     with(map[string]any{"cookie_count": 8.0, "browser_state": false}),
			excluded: "container_cookies",
			web:      true,
		},
		"site databases left behind": {
			content:  restored,
			record:   recordOf("1", "restore", map[string]any{"browser": "restored", "cookies": 7, "storage": true, "excluded": leftOf("indexeddb", 1)}),
			want:     with(map[string]any{"cookie_count": 7.0, "browser_state": false}),
			excluded: "indexeddb",
		},
		"this package was there before": {
			content: restored,
			record:  recordOf("1", "restore", map[string]any{"browser": "kept", "cookies": 7, "storage": true}),
			want:    with(map[string]any{"cookies": "kept"}),
		},
		"the plugin asked for the rest alone, its browser is there": {
			content: with(map[string]any{"cookies": "kept", "browser_state": nil, "desktop": "restored"}),
			record:  recordOf("1", "restore", map[string]any{"browser": "kept", "desktop": "restored"}),
			want:    with(map[string]any{"cookies": "kept", "browser_state": false, "desktop": "restored"}),
		},
		"the plugin asked for the rest alone, its browser is not there": {
			content: with(map[string]any{"cookies": "kept", "browser_state": nil, "desktop": "restored"}),
			record:  recordOf("1", "restore", map[string]any{"desktop": "restored"}),
			want:    with(map[string]any{"cookies": "empty", "browser_state": false, "desktop": "restored"}),
		},
		"none of the package's cookies is of use any more": {
			content:  restored,
			record:   recordOf("1", "restore", map[string]any{"browser": "missing", "excluded": leftOf("session_cookies", 4)}),
			want:     with(map[string]any{"cookies": "empty", "browser_state": false}),
			excluded: "session_cookies",
		},
		"the environment was stopped": {
			content: with(map[string]any{"cookies": "pending", "browser_state": nil}),
			record:  stoppedRun(t, "not_running"),
			want:    with(map[string]any{"cookies": "pending", "browser_state": nil}),
			failure: "导入账号数据失败，原因是环境没有运行。",
		},
		"the environment was stopped halfway": {
			content: with(map[string]any{"cookies": "pending", "browser_state": nil}),
			record:  stoppedRun(t, "interrupted"),
			want:    with(map[string]any{"cookies": "pending", "browser_state": nil}),
			failure: "导入账号数据失败，原因是登录数据的搬运中途停了。",
		},
		"a request that is not known": {
			content: with(map[string]any{"cookies": "pending", "browser_state": nil}),
			record:  stoppedRun(t, "run_refused"),
			want:    with(map[string]any{"cookies": "pending", "browser_state": nil}),
			failure: "导入账号数据失败，原因是插件发来的请求不认识。解决建议：重试；仍失败时导出诊断包。",
		},
		"no record": {
			content: with(map[string]any{"code": "restored", "desktop": "queued"}),
			want:    with(map[string]any{"cookies": "pending", "code": "pending", "desktop": "pending"}),
			failure: "导入账号数据失败，原因是没有读到登录数据的恢复结果。",
		},
		"no record, and a browser the plugin calls kept": {
			content: with(map[string]any{"cookies": "kept", "browser_state": nil, "desktop": "restored"}),
			want:    with(map[string]any{"cookies": "pending", "browser_state": nil, "desktop": "pending"}),
			failure: "导入账号数据失败，原因是没有读到登录数据的恢复结果。",
		},
		"the record of an earlier transfer": {
			before:  recordOf("1", "restore", map[string]any{"browser": "restored", "cookies": 7, "storage": true}),
			record:  recordOf("1", "restore", map[string]any{"browser": "restored", "cookies": 7, "storage": true}),
			content: restored,
			want:    with(map[string]any{"cookies": "pending"}),
			failure: "导入账号数据失败，原因是没有读到登录数据的恢复结果。",
		},
		"the record of something else": {
			record:  recordOf("1", "snapshot", map[string]any{"browser": "included"}),
			content: restored,
			want:    with(map[string]any{"cookies": "pending"}),
			failure: "导入账号数据失败，原因是没有读到登录数据的恢复结果。",
		},
		"a package without sign-ins": {
			content: with(map[string]any{"cookies": "empty", "browser_state": nil}),
			want:    with(map[string]any{"cookies": "empty", "browser_state": nil}),
		},
		"the plugin gave up": {
			content: with(map[string]any{"cookies": "pending", "code": "pending", "browser_state": nil}),
			record:  recordOf("1", "restore", map[string]any{"result": "failed", "code": "browser_used", "browser": "failed", "failures": map[string]any{"browser": "browser_used"}}),
			want:    with(map[string]any{"cookies": "pending", "code": "pending", "browser_state": false}),
			failure: "恢复浏览器登录数据失败，原因是此账号的浏览器里已经有数据，没有覆盖。解决建议：删除这张账号卡片，再用同一个环境包导入。",
		},
		"the browser was used, Claude Code is there and may have renewed its sign-in": {
			content: with(map[string]any{"cookies": "pending", "code": "pending", "browser_state": nil}),
			record: recordOf("1", "restore", map[string]any{"result": "failed", "code": "browser_used", "browser": "failed", "claude_code": "restored",
				"failures": map[string]any{"browser": "browser_used"}}),
			want:        with(map[string]any{"cookies": "pending", "code": "restored", "browser_state": false}),
			failure:     "恢复浏览器登录数据失败，原因是此账号的浏览器里已经有数据，没有覆盖。解决建议：在此账号的浏览器里直接登录。",
			unconfirmed: true,
		},
		"the browser was used, the rest was there or failed": {
			content: with(map[string]any{"cookies": "pending", "code": "pending", "desktop": "pending", "browser_state": nil}),
			record: recordOf("1", "restore", map[string]any{"result": "failed", "code": "browser_used", "browser": "failed", "claude_code": "failed", "desktop": "restored",
				"failures": map[string]any{"browser": "browser_used", "claude_code": "code_used"}}),
			want:    with(map[string]any{"cookies": "pending", "code": "failed", "desktop": "restored", "browser_state": false}),
			failure: "恢复浏览器登录数据失败，原因是此账号的浏览器里已经有数据，没有覆盖。解决建议：在此账号的浏览器里直接登录。",
		},
		"nothing was done, a window is open": {
			content: with(map[string]any{"cookies": "pending", "code": "pending", "desktop": "pending", "browser_state": nil}),
			record:  recordOf("1", "restore", map[string]any{"result": "failed", "code": "window_open"}),
			want:    with(map[string]any{"cookies": "pending", "code": "pending", "desktop": "pending", "browser_state": false}),
			failure: "导入账号数据失败，原因是此账号的浏览器或 Desktop 还开着。",
		},
		"the browser was used, the package has no sign-in to Desktop": {
			content: with(map[string]any{"cookies": "pending", "desktop": "pending", "browser_state": nil}),
			record: recordOf("1", "restore", map[string]any{"result": "failed", "code": "browser_used", "browser": "failed", "desktop": "missing",
				"failures": map[string]any{"browser": "browser_used"}}),
			want:    with(map[string]any{"cookies": "pending", "desktop": "pending", "browser_state": false}),
			failure: "恢复浏览器登录数据失败，原因是此账号的浏览器里已经有数据，没有覆盖。解决建议：删除这张账号卡片，再用同一个环境包导入。",
		},
		"the Desktop was used, the rest is there": {
			content: with(map[string]any{"cookies": "kept", "browser_state": nil, "desktop": "failed"}),
			record: recordOf("1", "restore", map[string]any{"result": "failed", "code": "desktop_used", "browser": "kept", "desktop": "failed",
				"failures": map[string]any{"desktop": "desktop_used"}}),
			want:    with(map[string]any{"cookies": "kept", "browser_state": false, "desktop": "failed"}),
			failure: "恢复 Claude Desktop 授权失败，原因是此账号的 Desktop 里已经有数据，没有覆盖。解决建议：在此账号的 Desktop 里直接登录。",
		},
		"Claude Code was signed in to since": {
			content: with(map[string]any{"cookies": "kept", "browser_state": nil, "code": "failed"}),
			record: recordOf("1", "restore", map[string]any{"result": "failed", "code": "code_used", "browser": "kept", "claude_code": "failed",
				"failures": map[string]any{"claude_code": "code_used"}}),
			want:    with(map[string]any{"cookies": "kept", "browser_state": false, "code": "failed"}),
			failure: "恢复 Claude Code 授权失败，原因是此账号的 Claude Code 已经登录，没有覆盖。解决建议：直接使用现有登录。",
		},
		"the browser was used to sign in to Claude Code": {
			content: with(map[string]any{"cookies": "pending", "browser_state": nil}),
			record: recordOf("1", "restore", map[string]any{"result": "failed", "code": "browser_used", "browser": "failed", "claude_code": "failed",
				"failures": map[string]any{"browser": "browser_used", "claude_code": "code_used"}}),
			want:    with(map[string]any{"cookies": "pending", "browser_state": false}),
			failure: "恢复浏览器登录数据失败，原因是此账号的浏览器里已经有数据，没有覆盖。解决建议：在此账号的浏览器里直接登录。",
		},
		"the Desktop's sign-in was not converted": {
			content: with(map[string]any{"desktop": "queued"}),
			record: recordOf("1", "restore", map[string]any{"browser": "restored", "cookies": 7, "storage": true, "desktop": "failed",
				"failures": map[string]any{"desktop": "undecryptable"}}),
			want:    with(map[string]any{"cookie_count": 7.0, "desktop": "failed"}),
			failure: "恢复 Claude Desktop 授权失败，原因是登录数据解不开。解决建议：在原来的电脑上重新导出环境包。",
		},
		"a part the record does not name": {
			content: with(map[string]any{"cookies": "kept", "browser_state": nil, "code": "restored", "desktop": "restored"}),
			record:  recordOf("1", "restore", map[string]any{"desktop": "restored"}),
			want:    with(map[string]any{"cookies": "empty", "browser_state": false, "code": "failed", "desktop": "restored"}),
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTransferTest(t)
			if c.before != nil {
				if err := writePrivate(filepath.Join(h.profile, loginTransferFile), c.before); err != nil {
					t.Fatal(err)
				}
			}
			h.answer("preview_package", transferTestAnswer{Content: map[string]any{"preview": "p", "can_replace": false, "cookie_count": 9}})
			h.call("preview_package", "{}")
			h.answer("import_here", transferTestAnswer{Content: c.content, Record: c.record})
			reply := h.call("import_here", "{}")
			want := map[string]any{}
			data, _ := json.Marshal(c.want)
			_ = json.Unmarshal(data, &want)
			if reply.IsError || !reflect.DeepEqual(reply.Content, want) {
				t.Errorf("got  %v\nwant %v", reply.Content, want)
			}
			notice := reply.notice(t)
			if leftKinds(notice.Excluded) != c.excluded || notice.CodeUnconfirmed != c.unconfirmed || strings.Contains(reply.body, `"claude_web":true`) != c.web {
				t.Errorf("notice %+v: %s", notice, reply.body)
			}
			if (notice.Failure != nil) != (c.failure != "") || notice.Failure != nil && !strings.HasPrefix(notice.Failure.Error(), c.failure) {
				t.Errorf("failure %v", notice.Failure)
			}
		})
	}
}

// A Claude Code sign-in in place may no longer be accepted. It counts as
// confirmed only once the account's usage was read with it: Claude Code calls a
// request that was refused, or failed, a success without a reading. The account
// then takes part in allocation, unless the user had turned that off.
func TestImportConfirmsTheCodeSignIn(t *testing.T) {
	const id = "0123456789abcdef01234567"
	for name, c := range map[string]struct {
		account   claudeAccount
		status    string
		checked   string // what the plugin's own request has already found
		confirmed bool
		enabled   bool
	}{
		"accepted":                     {status: "reported", confirmed: true, enabled: true},
		"accepted, one window":         {status: "partial", confirmed: true, enabled: true},
		"refused":                      {status: "unavailable"},
		"only an earlier reading":      {status: "cached"},
		"an account without a quota":   {status: "not_applicable"},
		"the check failed":             {status: "error"},
		"no account named":             {status: "unverified"},
		"checked by the plugin":        {status: "error", checked: "reported", confirmed: true, enabled: true},
		"the plugin read nothing":      {status: "error", checked: "unavailable"},
		"signed in before, turned off": {account: claudeAccount{Email: "a@example.org", Status: "ready"}, status: "reported", confirmed: true},
	} {
		t.Run(name, func(t *testing.T) {
			h := newTransferTest(t)
			h.ready = true
			a := c.account
			a.ID, a.Source, a.BrowserProfile, a.BrowserInstanceID = "abcdef0123456789abcdef01", "managed", true, id
			save := func() {
				t.Helper()
				if err := h.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{a}}); err != nil {
					t.Fatal(err)
				}
			}
			save()
			signedIn := h.signedInAccounts()
			since := time.Now()
			if c.checked != "" {
				a.Email, a.Status, a.UsageStatus, a.UsageCheckedAt = "a@example.org", "ready", c.checked, since.Unix()
				save()
			}
			h.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) {
				return claudeGuestSnapshot{LoggedIn: true, Email: "a@example.org"}, nil
			}
			h.claudeAccounts.usageProbe = func(context.Context, string, string) (claudeGuestSnapshot, error) {
				return claudeGuestSnapshot{LoggedIn: true, Email: "a@example.org", UsageStatus: c.status}, nil
			}
			if got := h.confirmTransferredLogin(t.Context(), id, since, signedIn); got != c.confirmed {
				t.Errorf("confirmed %v", got)
			}
			list, err := h.loadClaudeAccounts()
			if err != nil || list.Accounts[0].Enabled != c.enabled {
				t.Errorf("%+v %v", list.Accounts[0], err)
			}
		})
	}
	t.Run("in place, but its browser was used", func(t *testing.T) {
		h := newTransferTest(t)
		h.ready = true
		if err := h.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: "abcdef0123456789abcdef01", Source: "managed", BrowserProfile: true, BrowserInstanceID: id}}}); err != nil {
			t.Fatal(err)
		}
		checks := 0
		h.claudeAccounts.usageProbe = func(context.Context, string, string) (claudeGuestSnapshot, error) {
			checks++
			return claudeGuestSnapshot{LoggedIn: true, Email: "a@example.org", UsageStatus: "reported"}, nil
		}
		h.claudeAccounts.probe = func(context.Context, string) (claudeGuestSnapshot, error) {
			return claudeGuestSnapshot{LoggedIn: true, Email: "a@example.org"}, nil
		}
		h.answer("import_here", transferTestAnswer{Content: map[string]any{"cookies": "pending", "code": "pending"},
			Record: recordOf("1", "restore", map[string]any{"account": id, "result": "failed", "code": "browser_used", "browser": "failed", "claude_code": "restored",
				"failures": map[string]any{"browser": "browser_used"}})})
		reply := h.call("import_here", "{}")
		if notice := reply.notice(t); reply.Content["code"] != "restored" || notice.CodeUnconfirmed || notice.Failure == nil || checks != 1 {
			t.Errorf("%d checks: %s", checks, reply.body)
		}
		if list, err := h.loadClaudeAccounts(); err != nil || !list.Accounts[0].Enabled {
			t.Errorf("%+v %v", list.Accounts, err)
		}
	})
	h := newTransferTest(t)
	h.answer("import_here", transferTestAnswer{Content: map[string]any{"cookies": "empty", "code": "restored"},
		Record: recordOf("1", "restore", map[string]any{"account": id, "claude_code": "restored"})})
	if notice := h.call("import_here", "{}").notice(t); !notice.CodeUnconfirmed || notice.Failure != nil {
		t.Errorf("an account that is not there: %+v", notice)
	}
}

// An export's result says what the environment had, not what the plugin
// takes for a sign-in, and is kept for a page that was left meanwhile.
func TestExportSaysWhatIsInTheFile(t *testing.T) {
	h := newTransferTest(t)
	const terminal, apart, plain = "0123456789abcdef01234567", "123456789abcdef012345678", "23456789abcdef0123456789"
	list := claudeAccountList{TerminalBrowser: "3456789abcdef0123456789a", Accounts: []claudeAccount{
		{ID: "456789abcdef0123456789ab", Source: "managed", Status: "signed_out"}, // nothing to call it by: the plugin leaves it out
		{ID: terminal, Source: "default", Status: "ready", Email: "terminal@example.org"},
		{ID: apart, Source: "managed", Label: "apart", BrowserProfile: true, BrowserInstanceID: "56789abcdef0123456789abc", DesktopDedicatedNetwork: true},
		{ID: plain, Source: "managed", Label: "plain", BrowserProfile: true, BrowserInstanceID: "6789abcdef0123456789abcd"},
		// Signed in from 普通终端, then given a directory of its own.
		{ID: "789abcdef0123456789abcde", Source: "managed", Label: "archived", Email: "archived@example.org", Organization: "o", ProfileID: "89abcdef0123456789abcdef"},
		{ID: "9abcdef0123456789abcdef0", Source: "managed", Label: "elsewhere", Email: "archived@example.org", Organization: "other"},
		{ID: "abcdef0123456789abcdef01", Source: "managed", Label: "both", Email: "both@example.org", BrowserProfile: true, BrowserInstanceID: "bcdef0123456789abcdef012"},
	}}
	// As an earlier version left the file: a save gives each account a name.
	if err := writePrivate(filepath.Join(h.profile, "claude-accounts.json"), list.stored()); err != nil {
		t.Fatal(err)
	}
	status := func(by func(*http.Request)) (int, map[string]any) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/api/host-tools/transfer-status", nil)
		by(r)
		w := httptest.NewRecorder()
		h.transferStatus(w, r)
		var reply map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &reply)
		return w.Code, reply
	}
	window, remoteClient, agent := pluginCallers(h.Server)
	if _, reply := status(window); reply["state"] != "none" {
		t.Errorf("before any export: %v", reply)
	}
	for _, by := range []func(*http.Request){remoteClient, agent(window), func(*http.Request) {}} {
		if code, _ := status(by); code != http.StatusForbidden {
			t.Errorf("another view reads the export: %d", code)
		}
	}
	h.answer("export_choices", transferTestAnswer{Content: map[string]any{"accounts": []any{
		map[string]any{"selection": "t", "label": "terminal@example.org"}, map[string]any{"selection": "a", "label": "apart"}, map[string]any{"selection": "p", "label": "plain"},
		map[string]any{"selection": "r", "label": "archived"}, map[string]any{"selection": "e", "label": "elsewhere"}, map[string]any{"selection": "b", "label": "both"}}}})
	h.call("export_choices", "{}")

	included := map[string]any{"browser": true, "code": true, "desktop": true}
	for i, c := range []struct {
		name, selection string
		status          transferTestAnswer
		state           string
		want            map[string]any
		excluded, text  string
	}{
		{"an account with everything", "p", transferTestAnswer{Content: map[string]any{"running": false, "included": included},
			Record: recordOf("1", "snapshot", map[string]any{"browser": "included", "claude_code": "included", "desktop": "included"})}, "done", included, "", ""},
		{"a Desktop never signed in", "p", transferTestAnswer{Content: map[string]any{"running": false, "included": included},
			Record: recordOf("2", "snapshot", map[string]any{"browser": "included", "claude_code": "included", "desktop": "missing", "excluded": leftOf("indexeddb", 1)})}, "done",
			map[string]any{"browser": true, "code": true, "desktop": false}, "indexeddb", ""},
		{"the default login", "t", transferTestAnswer{Content: map[string]any{"running": false, "included": map[string]any{"browser": false, "code": true, "desktop": false}},
			Record: recordOf("3", "snapshot", map[string]any{"claude_code": "included"})}, "done",
			map[string]any{"browser": false, "code": true, "desktop": false}, "terminal_browser", ""},
		{"a browser stored apart", "a", transferTestAnswer{Content: map[string]any{"running": false, "included": map[string]any{"browser": false, "code": true, "desktop": false}},
			Record: recordOf("4", "snapshot", map[string]any{"claude_code": "included"})}, "done",
			map[string]any{"browser": false, "code": true, "desktop": false}, "own_network_browser", ""},
		{"the default login with a directory of its own", "r", transferTestAnswer{Content: map[string]any{"running": false, "included": map[string]any{"browser": false, "code": true, "desktop": false}},
			Record: recordOf("6", "snapshot", map[string]any{"claude_code": "included"})}, "done",
			map[string]any{"browser": false, "code": true, "desktop": false}, "terminal_browser", ""},
		{"an account that 普通终端 is not signed in to", "e", transferTestAnswer{Content: map[string]any{"running": false, "included": map[string]any{"browser": false, "code": true, "desktop": false}},
			Record: recordOf("7", "snapshot", map[string]any{"claude_code": "included"})}, "done",
			map[string]any{"browser": false, "code": true, "desktop": false}, "", ""},
		{"the default login with a browser of its own", "b", transferTestAnswer{Content: map[string]any{"running": false, "included": included},
			Record: recordOf("8", "snapshot", map[string]any{"browser": "included", "claude_code": "included", "desktop": "included"})}, "done", included, "", ""},
		{"nothing read back", "p", transferTestAnswer{Content: map[string]any{"running": false, "included": included}}, "failed", nil, "",
			"导出账号数据失败，原因是没有读到登录数据的核对结果，文件已经保存。解决建议：删除这个文件，再重新导出。"},
		{"cancelled", "p", transferTestAnswer{Content: map[string]any{"running": false, "cancelled": true, "included": map[string]any{}}}, "cancelled", nil, "", ""},
		{"failed in the environment", "p", transferTestAnswer{Error: pluginSaysTransfer, Record: recordOf("5", "snapshot", map[string]any{"result": "failed", "code": "too_large"})}, "failed", nil, "",
			"导出账号数据失败，原因是浏览器的登录数据超过 20 MiB。解决建议：在账号浏览器里清理不用的网站 Cookie 后再导出。"},
	} {
		h.answer("export_current", transferTestAnswer{Content: map[string]any{"running": true}})
		h.answer("export_status", c.status)
		h.claudeAccounts.mu.Lock()
		h.claudeAccounts.defaultReading = claudeGuestSnapshot{LoggedIn: true, Email: "archived@example.org", Organization: "o"}
		if c.selection == "b" {
			h.claudeAccounts.defaultReading = claudeGuestSnapshot{LoggedIn: true, Email: "both@example.org"}
		}
		h.claudeAccounts.mu.Unlock()
		release := h.hold("export_status")
		h.call("export_current", `{"source":"local","selection":"`+c.selection+`"}`)
		if _, reply := status(window); reply["state"] != "running" {
			t.Errorf("%s, under way: %v", c.name, reply)
		}
		release()
		awaitTransfer(t, "the export ended", func() bool { return h.transfer.busy() == "" })
		reply := h.call("export_status", "{}")
		if reply.IsError != (c.text != "") || reply.IsError && reply.text() != c.text || c.want != nil && !reflect.DeepEqual(reply.Content["included"], c.want) || leftKinds(reply.notice(t).Excluded) != c.excluded {
			t.Errorf("%d %s: %s", i, c.name, reply.body)
		}
		_, last := status(window)
		if last["state"] != c.state || last["at"] == nil || c.want != nil && !reflect.DeepEqual(last["included"], c.want) || c.text != "" && last["error"] != c.text {
			t.Errorf("%d %s, afterwards: %v", i, c.name, last)
		}
	}
}

// The plugin's own words stay where they name the cause; the others get it,
// and its fields for a developer go to the log only.
func TestTransferFailuresNameTheirCause(t *testing.T) {
	h := newTransferTest(t)
	detail := func(kind, place string, fields ...string) string {
		return " " + strings.Join(append([]string{"operation=export_status", "type=" + kind, "location=" + place}, fields...), " · ")
	}
	agent := func(operation, code string) string {
		return " operation=" + operation + " · type=AgentFailure · location=current.py:72 · returncode=1 · code=" + code
	}
	since := time.Now()
	h.setJobForTest(Job{ID: "j", Kind: "desktop-instance", Error: "x", started: since, Failure: usererror.Fail("打开账号浏览器", "原因是账号出口没有通过出口检查", "换一个出口", nil)})
	for _, c := range []struct{ tool, text, want string }{
		{"export_status", "两次输入的密码不一致，未导出。", "导出账号数据失败，原因是两次输入的密码不一致。解决建议：重新导出，两次输入同一个密码。"},
		{"export_package", "请选择新的文件名，已有文件不会被覆盖。", "导出环境包失败，原因是已经有同名文件，没有覆盖。解决建议：换一个文件名保存。"},
		{"export_status", "请先启动并解锁当前环境，再导出登录态。", "导出账号数据失败，原因是环境没有运行，或 Cage lite 已锁定。解决建议：启动环境并解锁后重试。"},
		{"export_status", "部分账号窗口未能恢复，未完成导出。请从账号面板重新打开，已有登录数据已保留。", "导出账号数据失败，原因是账号的浏览器或 Desktop 没有重新打开，文件没有保存。解决建议：在账号卡片打开它们，再重新导出。"},
		{"export_status", "未找到账号导出任务，请核对保存文件。", "导出账号数据失败，原因是插件程序中途退出。解决建议：删除刚保存的文件（如果有），再重新导出。"},
		{"export_status", "账号列表路径无效。", "导出账号数据失败，原因未识别（最后一条错误：账号列表路径无效。）。解决建议：重试；仍失败时导出诊断包。"},
		{"import_here", "该环境包已导入，请从当前工作台的「浏览器」打开该账号，无需重复导入。", "导入账号数据失败，原因是这个环境包已经导入过。解决建议：在账号卡片打开账号浏览器；环境里已经没有这些数据时，先删除账号卡片，再导入。"},
		{"import_here", "当前环境已有同邮箱或同名账号，请在账号面板核对。", "当前环境已有同邮箱或同名账号，请在账号面板核对。"},
		{"export_current", "请先解锁本机工作台。" + agent("call", "account_locked"), "导出账号数据失败，原因是 Cage lite 已锁定。解决建议：解锁后重试。"},
		{"export_status", pluginSaysTimeout + detail("TimeoutExpired", "native.py:98"), "导出账号数据失败，原因是系统窗口里的操作没有在 50 秒内完成。解决建议：重试，选位置和输两遍密码合计不超过 50 秒。"},
		{"preview_package", pluginSaysTimeout + detail("TimeoutExpired", "native.py:98"), "打开环境包失败，原因是系统窗口里的操作没有在 45 秒内完成。解决建议：重试，选文件和输密码合计不超过 45 秒。"},
		{"export_choices", pluginSaysTimeout + detail("TimeoutExpired", "native.py:246"), "读取账号列表失败，原因是读取设备信息超时。解决建议：重试；仍失败时导出诊断包。"},
		{"export_status", pluginSaysTimeout + detail("TimeoutExpired", "native.py:162"), "导出账号数据失败，原因是读取设备信息超时。解决建议：重试；仍失败时导出诊断包。"},
		{"import_here", pluginSaysTimeout + detail("TimeoutExpired", "current.py:52"), "导入账号数据失败，原因是操作没有在限定时间内完成。解决建议：等工作台的任务结束后重试。"},
		{"export_status", pluginSaysNothing + detail("OSError", "native.py:189", "winerror=1", "errno=22"), "导出账号数据失败，原因是所选磁盘不支持直接保存，常见于 exFAT、FAT32 的 U 盘。解决建议：先保存到电脑的硬盘，再复制过去。"},
		{"export_package", pluginSaysNothing + detail("PermissionError", "native.py:182", "winerror=5", "errno=13"), "导出环境包失败，原因是没有写入所选文件夹的权限。解决建议：换一个文件夹保存。"},
		{"export_status", pluginSaysNothing + detail("OSError", "native.py:184", "winerror=112", "errno=28"), "导出账号数据失败，原因是磁盘空间不足。解决建议：清理这台电脑的磁盘，或换一个位置后重试。"},
		{"export_choices", pluginSaysNothing + detail("KeyError", "current.py:310"), "读取账号列表失败，原因未识别（最后一条错误：operation=export_status · type=KeyError · location=current.py:310）。解决建议：重试；仍失败时导出诊断包。"},
		{"export_status", "账号窗口任务未完成，未导出登录态。", "导出账号数据失败，原因是账号出口没有通过出口检查。解决建议：换一个出口。"},
		{"export_status", pluginSaysRefused[0] + agent("job", "job_failed"), "导出账号数据失败，原因是账号出口没有通过出口检查。解决建议：换一个出口。"},
		{"import_here", pluginSaysRefused[0] + agent("status", "cli_failed"), "导入账号数据失败，原因未识别（最后一条错误：" + pluginSaysRefused[0] + "）。解决建议：重试；仍失败时导出诊断包。"},
		{"export_package", pluginSaysDevice, "导出环境包失败，原因是没有读到这台设备的信息。解决建议：启动环境后重试；仍失败时导出诊断包。"},
		{"import_here", pluginSaysTransfer, "导入账号数据失败，原因是环境没有运行搬运程序。解决建议：确认环境正在运行，再重试。"},
	} {
		if got := h.transferText(c.tool, c.text, h.transferMark(), since); got != c.want {
			t.Errorf("%s %q:\ngot  %s\nwant %s", c.tool, c.text, got, c.want)
		}
	}
	// An earlier job's failure is not this one's.
	if got := h.transferText("export_status", "账号窗口任务未完成，未导出登录态。", "", time.Now().Add(time.Minute)); strings.Contains(got, "出口") || !strings.Contains(got, "原因是工作台的任务没有完成") {
		t.Errorf("%s", got)
	}
	for _, code := range []string{"run_refused", "window_open", "undecryptable", "unreadable", "too_large", "browser_used", "code_used", "desktop_used", "disk_full", "interrupted", "unknown_request", "internal", "", "new"} {
		failure := (&LoginTransfer{Op: "snapshot", Result: "failed", Code: code}).failure("导出账号数据")
		if failure == nil || !strings.HasPrefix(failure.Reason, "原因是") || failure.Next == "" {
			t.Errorf("%q: %+v", code, failure)
		}
	}
}

// The plugin lists no account at all when it refuses the name of one, and does
// not say which. The same words for an import are about the name typed for it.
func TestAccountListNamesTheLabelThePluginRefuses(t *testing.T) {
	h := newTransferTest(t)
	const refused = "请填写 1 到 64 个可见字符作为账号名称。"
	long := strings.Repeat("a", 60) + "@example.org"
	for _, c := range []struct{ label, email, want string }{
		{"公司\u3000主号", "", "读取账号列表失败，原因是账号 #02 的备注里有全角空格或不换行空格。解决建议：在账号卡片换成普通空格后重试。"},
		{"dev\u00a01", "", "读取账号列表失败，原因是账号 #02 的备注里有全角空格或不换行空格。解决建议：在账号卡片换成普通空格后重试。"},
		{"dev 👨\u200d💻", "", "读取账号列表失败，原因是账号 #02 的备注里有组合表情或不可见字符。解决建议：在账号卡片去掉这些字符后重试。"},
		{long, long, "读取账号列表失败，原因是账号 #02 的备注超过 64 个字符。解决建议：在账号卡片改短备注后重试。"},
		{"", long, "读取账号列表失败，原因是账号 #02 的备注超过 64 个字符。解决建议：在账号卡片改短备注后重试。"},
		// Not told apart from the others here.
		{"dev 💻", "", "读取账号列表失败，原因是有账号的备注里有组合表情或不可见字符。解决建议：在账号卡片去掉这些字符后重试。"},
	} {
		// As an earlier version saved them.
		list := claudeAccountList{LastNumber: 2, Accounts: []claudeAccount{
			{ID: "0123456789abcdef01234567", Number: 1, Source: "managed", Label: "公司 主号 ❤️"},
			{ID: "123456789abcdef012345678", Number: 2, Source: "managed", Label: c.label, Email: c.email},
		}}
		if err := writePrivate(filepath.Join(h.profile, "claude-accounts.json"), list.stored()); err != nil {
			t.Fatal(err)
		}
		h.answer("export_choices", transferTestAnswer{Error: refused})
		if reply := h.call("export_choices", "{}"); !reply.IsError || reply.text() != c.want {
			t.Errorf("%q:\ngot  %s\nwant %s", c.label, reply.text(), c.want)
		}
		if got := h.transferText("import_here", refused, "", time.Now()); got != refused {
			t.Errorf("the name typed for an import: %s", got)
		}
	}
}

// A job of the workbench that the plugin waited for and that did not end well
// is told by what the job says. `cage agent job` ends with an error for it, so
// the plugin only knows that something failed, and starts other jobs after it.
func TestTransferTellsWhyItsJobFailed(t *testing.T) {
	s := agentTestController(t)
	s.transfer.run, s.transfer.token = &transferRun{}, strings.Repeat("ab", 24)
	since := time.Now()
	failure := usererror.Fail(deviceImportAction, "原因是普通终端已经登录", "在普通终端退出登录后重试", nil)
	for _, c := range []struct {
		name string
		job  Job
		// How internal/agentcli tells the job, as the plugin passes it on.
		code string
		want string
	}{
		{"failed", Job{Error: failure.Error(), Failure: failure}, "job_failed", "覆盖设备信息失败，原因是普通终端已经登录。解决建议：在普通终端退出登录后重试。"},
		{"another package manager was at work", Job{Error: "x", Recovery: PackageManagerBusyRecovery, Failure: failure}, "cli_failed", "覆盖设备信息失败，原因是普通终端已经登录。解决建议：在普通终端退出登录后重试。"},
		{"without a cause", Job{Error: "x"}, "job_failed", "覆盖设备信息失败，原因未识别（最后一条错误：x）。解决建议：按错误处理后重试。"},
		{"stopped by the user", Job{Canceled: true}, "job_canceled", "覆盖设备信息失败，原因是任务已停止。解决建议：重试。"},
	} {
		c.job.ID, c.job.Kind, c.job.started = "0123456789ab", deviceImportJob, since
		s.setJobForTest(c.job)
		t.Setenv(LoginTransferEnv, s.transfer.token)
		parityAgent(t, s, http.MethodGet, "/api/agent/jobs/"+c.job.ID, nil, http.StatusOK)
		// One that another agent asks about is not the plugin's.
		other := Job{ID: "ba9876543210", Kind: "desktop-instance", Error: "another agent's"}
		s.setJobForTest(other)
		t.Setenv(LoginTransferEnv, "")
		parityAgent(t, s, http.MethodGet, "/api/agent/jobs/"+other.ID, nil, http.StatusOK)
		got := s.transferText("migration_status", pluginSaysRefused[0]+" operation=job · type=AgentFailure · location=current.py:72 · returncode=1 · code="+c.code, "", since)
		if got != c.want {
			t.Errorf("%s:\ngot  %s\nwant %s", c.name, got, c.want)
		}
	}
}

// The plugin's program may end by itself, or be ended, in the middle. It is
// started again and then knows nothing of the work, or does not get that far:
// either way the page and the window say what is left to do.
func TestTransferTellsThatThePluginEnded(t *testing.T) {
	h := newTransferTest(t)
	window, _, _ := pluginCallers(h.Server)
	h.answer("export_current", transferTestAnswer{Content: map[string]any{"running": true}})
	h.hold("export_status.end")
	h.call("export_current", `{"source":"local","selection":"x"}`)
	awaitTransfer(t, "the export ended", func() bool { return h.transfer.busy() == "" })
	const exporting = "导出账号数据失败，原因是插件程序中途退出。解决建议：删除刚保存的文件（如果有），再重新导出。"
	if reply := h.call("export_status", "{}"); reply.status != http.StatusBadGateway || reply.Message != exporting {
		t.Errorf("the export's page: %d %s", reply.status, reply.Message)
	}
	r := httptest.NewRequest(http.MethodGet, "/api/host-tools/transfer-status", nil)
	window(r)
	w := httptest.NewRecorder()
	h.transferStatus(w, r)
	var last struct {
		State, Error string
		Failure      *usererror.Failure
	}
	if err := json.Unmarshal(w.Body.Bytes(), &last); err != nil || last.State != "failed" || last.Error != exporting || last.Failure == nil {
		t.Errorf("the export afterwards: %v %s", err, w.Body)
	}
	h.hold("import_here.end")
	if reply := h.call("import_here", "{}"); reply.Message != "导入账号数据失败，原因是插件程序中途退出。解决建议：用同一个环境包再导入一次。" {
		t.Errorf("the import's page: %d %s", reply.status, reply.Message)
	}
	h.hold("export_choices.end")
	if reply := h.call("export_choices", "{}"); reply.Message != "读取账号列表失败，原因是插件程序中途退出。解决建议：重试。" {
		t.Errorf("the list of accounts: %d %s", reply.status, reply.Message)
	}
	if err := transferBroken("import_here", hostbridge.ErrCallTimedOut); err.Error() != "导入账号数据失败，原因是插件在 100 秒内没有返回结果。解决建议：用同一个环境包再导入一次。" || errors.Is(err, hostbridge.ErrCallTimedOut) {
		t.Errorf("no answer in time: %v", err)
	}
}

// An account whose Claude Code or Desktop is signed in to another account is
// not exported under its name. Nobody is asked, and the plugin is not either.
func TestExportRefusesAnotherAccountsSignIn(t *testing.T) {
	h := newTransferTest(t)
	named := func(id string, a claudeAccount) claudeAccount {
		a.ID, a.Source, a.Label, a.Email, a.Organization = id, "managed", id[:4], id[:4]+"@example.org", "o"
		return a
	}
	list := claudeAccountList{Accounts: []claudeAccount{
		named("0123456789abcdef01234567", claudeAccount{Status: "ready", DesktopStatus: "ready", DesktopInstanceID: "a123456789abcdef01234567"}),
		named("123456789abcdef012345678", claudeAccount{Status: "ready", DesktopStatus: "identity_conflict", DesktopInstanceID: "b123456789abcdef01234567"}),
		named("23456789abcdef0123456789", claudeAccount{Status: "changed"}),
		// Neither is exported.
		named("3456789abcdef0123456789a", claudeAccount{Status: "changed", CodeUnlinked: true, DesktopStatus: "identity_conflict"}),
		named("456789abcdef0123456789ab", claudeAccount{Status: "changed"}),
	}}
	list.Accounts[4].Source = "default"
	if err := writePrivate(filepath.Join(h.profile, "claude-accounts.json"), list.stored()); err != nil {
		t.Fatal(err)
	}
	accounts := []any{}
	for _, a := range list.Accounts {
		accounts = append(accounts, map[string]any{"selection": a.Label, "label": a.Label})
	}
	h.answer("export_choices", transferTestAnswer{Content: map[string]any{"accounts": accounts}})
	h.call("export_choices", "{}")
	h.answer("export_current", transferTestAnswer{Content: map[string]any{"running": true}})
	h.answer("export_status", transferTestAnswer{Content: map[string]any{"running": false, "cancelled": true}})
	for i, want := range []string{
		"",
		"导出账号数据失败，原因是此账号的 Desktop 登录的是另一个账号。解决建议：在 Desktop 里换回这个账号，再重新导出。",
		"导出账号数据失败，原因是此账号的 Claude Code 登录的是另一个账号。解决建议：在账号卡片重新授权 Code 或更换绑定账号，再重新导出。",
		"",
		"导出账号数据失败，原因是此账号的 Claude Code 登录的是另一个账号。解决建议：在普通终端重新登录这个账号，再重新导出。",
	} {
		calls, asked := len(h.called()), len(h.questions())
		reply := h.call("export_current", `{"source":"local","selection":"`+list.Accounts[i].Label+`"}`)
		if reply.IsError != (want != "") || reply.IsError && reply.text() != want {
			t.Errorf("%d: %s", i, reply.body)
		}
		if want != "" && (len(h.called()) != calls || len(h.questions()) != asked) {
			t.Errorf("%d: the plugin or the user was asked", i)
		}
		awaitTransfer(t, "the export ended", func() bool { return h.transfer.busy() == "" })
	}
}

// tokenRequest is a request of a program the plugin started.
func (h *transferTest) tokenRequest(method, path, body, token string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, h.origin+path, strings.NewReader(body))
	r.Header.Set("Origin", h.origin)
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set(jobInitiatorHeader, jobInitiatorAgent)
	r.AddCookie(&http.Cookie{Name: h.cookieName(), Value: h.session})
	r.AddCookie(&http.Cookie{Name: h.cookieName() + "-desktop", Value: trustedViewProof(h.Server.token)})
	if token != "" {
		r.Header.Set(transferHeader, token)
	}
	w := httptest.NewRecorder()
	h.handler().ServeHTTP(w, r)
	return w
}

// The plugin's programs get what only a migration needs. Everyone else gets
// the replies there were before, and a wrong token gets none.
func TestTransferTokenOpensOnlyWhatAMigrationNeeds(t *testing.T) {
	h := newTransferTest(t)
	h.call("export_choices", "{}")
	token := h.transfer.token
	for _, path := range []string{"/api/status", "/api/claude-accounts"} {
		if w := h.tokenRequest("GET", path, "", strings.Repeat("0", 48)); w.Code != http.StatusForbidden {
			t.Errorf("a wrong token at %s: %d", path, w.Code)
		}
	}
	if w := h.tokenRequest("GET", "/api/status", "", ""); w.Code != http.StatusOK || strings.Contains(w.Body.String(), "portable_browser_state") {
		t.Errorf("without a token: %d %s", w.Code, w.Body)
	}
	if w := h.tokenRequest("GET", "/api/status", "", token); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"portable_browser_state":1`) {
		t.Errorf("with the token: %d %s", w.Code, w.Body)
	}

	const add = "/api/claude-account-browsers"
	if w := h.tokenRequest("POST", add, `{"label":"Work"}`, ""); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "label") {
		t.Errorf("a name without a token: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{"label":""}`, `{"label":"` + strings.Repeat("x", 65) + `"}`, `{"label":"a\tb"}`, `{"account_id":"0123456789abcdef01234567","label":"a"}`, `{"label":"a","more":1}`} {
		if w := h.tokenRequest("POST", add, body, token); w.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	w := h.tokenRequest("POST", add, `{"label":" Work "}`, token)
	var entry desktopEntry
	if err := json.Unmarshal(w.Body.Bytes(), &entry); err != nil || w.Code != http.StatusOK || entry.Label != "Work" || !entry.BrowserProfile || entry.AccountID == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}

	metadata := "/api/desktop-instances/" + entry.ID + "/metadata"
	if w := h.tokenRequest("POST", metadata, `{"label":"Mail","browser":false}`, ""); w.Code != http.StatusBadRequest {
		t.Errorf("browser without a token: %d %s", w.Code, w.Body)
	}
	if w := h.tokenRequest("POST", metadata, `{"label":"Mail"}`, ""); w.Code != http.StatusNotFound {
		t.Errorf("a Desktop that is not there yet: %d %s", w.Code, w.Body)
	}
	for _, body := range []string{`{"label":"Browser name","browser":true}`, `{"label":"Mail","browser":false}`} {
		if w := h.tokenRequest("POST", metadata, body, token); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"label":"Work"`) {
			t.Errorf("%s: %d %s", body, w.Code, w.Body)
		}
	}
	list, err := h.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if a := list.Accounts[0]; a.Label != "Work" || a.Enabled || list.desktopEntry(entry.ID).Label != "Work" {
		t.Errorf("the account's name changed: %+v", a)
	}
	if desktop, err := list.createDesktop(entry.AccountID); err != nil || desktop.ID != entry.ID || desktop.Label != "Mail" {
		t.Errorf("its Desktop: %+v %v", desktop, err)
	}
}

// When the workbench refuses a program of the plugin, the page says why.
func TestTransferPassesOnTheRefusal(t *testing.T) {
	h := newTransferTest(t)
	h.call("export_choices", "{}")
	refused := func(body string) string {
		t.Helper()
		release := h.hold("import_here")
		h.answer("import_here", transferTestAnswer{Error: pluginSaysRefused[0] + " operation=request · type=AgentFailure · location=current.py:78 · returncode=1 · code=request_rejected"})
		reply := make(chan pageReply, 1)
		calls := len(h.called())
		go func() { reply <- h.call("import_here", "{}") }()
		awaitTransfer(t, "the import runs", func() bool { return len(h.called()) > calls })
		if body != "" {
			h.op.Lock()
			w := h.tokenRequest("POST", "/api/claude-account-browsers", body, h.transfer.token)
			h.op.Unlock()
			if w.Code < 400 {
				t.Errorf("%s: %d", body, w.Code)
			}
		}
		release()
		return (<-reply).text()
	}
	if got := refused(`{"label":"a"}`); got != "导入账号数据失败，原因未识别（最后一条错误："+errTerminalBusy.Error()+"）。解决建议：按错误处理后重试。" {
		t.Errorf("busy: %s", got)
	}
	if got := refused(`{"label":""}`); got != "导入账号数据失败，原因是账号名称不是 1 至 64 个字符，或含有控制字符。解决建议：换一个账号名称。" {
		t.Errorf("a name: %s", got)
	}
	if got := refused(""); strings.Contains(got, "账号名称") {
		t.Errorf("the refusal before is told again: %s", got)
	}
}

// `cage agent` sends the token it was started with, and none otherwise.
func TestAgentSendsTheTransferToken(t *testing.T) {
	s := agentTestController(t)
	status := func() string { return string(parityAgent(t, s, "GET", "/api/status", nil, http.StatusOK)) }
	if strings.Contains(status(), "portable_browser_state") {
		t.Error("the state is told without a token")
	}
	s.transfer.run, s.transfer.token = &transferRun{}, strings.Repeat("ab", 24)
	t.Setenv(LoginTransferEnv, s.transfer.token)
	if !strings.Contains(status(), `"portable_browser_state":1`) {
		t.Error("the token did not arrive")
	}
}

// Whether an import can go on, without changing anything about the network.
func TestTransferNetwork(t *testing.T) {
	type answer struct {
		Ready    bool               `json:"ready"`
		CanStart bool               `json:"can_start"`
		Waiting  bool               `json:"waiting"`
		Failure  *usererror.Failure `json:"failure"`
	}
	ask := func(t *testing.T, s *Server, by func(*http.Request)) (int, answer) {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/api/host-tools/transfer-network", strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		by(r)
		w := httptest.NewRecorder()
		s.transferNetwork(w, r)
		var reply answer
		_ = json.Unmarshal(w.Body.Bytes(), &reply)
		return w.Code, reply
	}
	t.Setenv("DISPLAY", ":0")
	installed := func(t *testing.T, s *Server) {
		t.Helper()
		if err := writePrivate(filepath.Join(s.profile, "initialization.json"), initializationRecord{Version: 1, Completed: true}); err != nil {
			t.Fatal(err)
		}
	}
	s := testServer(t)
	window, remoteClient, agent := pluginCallers(s)
	for _, by := range []func(*http.Request){remoteClient, agent(window), func(*http.Request) {}} {
		if code, _ := ask(t, s, by); code != http.StatusForbidden {
			t.Errorf("another view: %d", code)
		}
	}
	if _, reply := ask(t, s, window); reply.Failure == nil || reply.Failure.Error() != "配置网络失败，原因是环境还没有安装。解决建议：先完成安装和联网，再点「下一步：配置网络」。" || reply.CanStart {
		t.Errorf("not installed: %+v", reply)
	}
	installed(t, s)
	if _, reply := ask(t, s, window); reply != (answer{CanStart: true}) {
		t.Errorf("stopped: %+v", reply)
	}
	// Stopping the environment pauses the network with it, and so may the user
	// have before: a start ends either.
	s.networkPaused = true
	for _, at := range []time.Time{{}, time.Now()} {
		s.networkPausedAt = at
		if _, reply := ask(t, s, window); reply != (answer{CanStart: true}) {
			t.Errorf("stopped by the user, paused at %v: %+v", at, reply)
		}
	}
	s.setJobForTest(Job{ID: "a", Kind: "stop", Running: true})
	if _, reply := ask(t, s, window); reply != (answer{Waiting: true}) {
		t.Errorf("stopping: %+v", reply)
	}
	s.networkPaused, s.networkPausedAt = false, time.Time{}
	s.setJobForTest(Job{ID: "a", Kind: "start", Running: true})
	if _, reply := ask(t, s, window); reply != (answer{Waiting: true}) {
		t.Errorf("starting: %+v", reply)
	}
	s.setJobForTest(Job{ID: "a", Kind: "start", Error: "x", Failure: usererror.Fail("启动环境", "原因是 a", "b", nil)})
	if _, reply := ask(t, s, window); !reply.CanStart || reply.Failure == nil || reply.Failure.Reason != "原因是 a" {
		t.Errorf("after a failed start: %+v", reply)
	}

	open, _ := openEnvironmentServer(t)
	installed(t, open)
	markTestVMRunning(t, open)
	window, _, _ = pluginCallers(open)
	open.ready = true
	if _, reply := ask(t, open, window); reply != (answer{Ready: true}) {
		t.Errorf("online: %+v", reply)
	}
	open.networkPaused = true
	if _, reply := ask(t, open, window); reply.Failure == nil || !strings.Contains(reply.Failure.Reason, "暂停") || reply.Ready || reply.CanStart {
		t.Errorf("paused: %+v", reply)
	}
	if !open.networkPaused {
		t.Error("asking ended the pause")
	}
	open.networkPaused, open.networkIntentError = false, "线路不通"
	open.safety.Gate = nil
	if _, reply := ask(t, open, window); reply.Failure == nil || !strings.Contains(reply.Failure.Error(), "线路不通") {
		t.Errorf("offline: %+v", reply)
	}
}
