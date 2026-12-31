package workbench

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// The account browser (upstream 3fef1ebc, 67548fdf, b1b9c671): an account's
// own Chromium in the environment, with a profile that persists, in its own
// display and the account's network. A numbered Desktop of the account shares
// that display. A first sign-in creates it, without a Desktop. It goes out
// through the account's route, exit and 前置 as a pair; the route is checked
// before it opens, and a route that can't be used keeps it closed rather than
// letting it go out another way. Every account has one, an account on a manual
// network included, and so has 普通终端, the environment's default login
// (terminal_browser.go). A Claude sign-in returns to the terminal that started
// it, on localhost, so its page opens in the browser on that terminal's
// network, never in the workbench browser.
const (
	accountBrowserOpener     = "/usr/local/lib/desktop-auth-browser.py"
	accountBrowserIPPage     = "https://api.ip.sb/ip"
	accountBrowserClaudePage = "https://claude.ai/" // signed out, claude.ai itself sends it on to its login page

	openAccountBrowser = "打开账号浏览器" // the operation its failures name
)

// Failures, in three parts. Upstream's sentences are rewritten our way.
var (
	// The Code login in an account's browser is not the account's own.
	errAccountBrowserIdentity = errors.New("授权 Code 失败，原因是登录身份不是此账号的。解决建议：在账号浏览器中换回原账号后重新授权。")
	// A browser not yet signed in logged in as another card's account.
	errAccountBrowserTaken = errors.New("授权 Code 失败，原因是登录身份已属于另一张账号卡片。解决建议：在账号浏览器中登录另一个账号后重新授权。")
	// A Code login elsewhere is for an account that signs in in its browser.
	errAccountBrowserElsewhere = errors.New("授权 Code 失败，原因是这个登录身份的账号使用账号浏览器。解决建议：在该账号卡片点「授权 Code」。")
	// What opens the browser fails in three parts, drawn on the browser's page
	// (ui window-failure.mjs); the tools name the buttons there.
	errAccountBrowserExit    = usererror.Fail(openAccountBrowser, "原因是账号出口没有通过出口检查", "在「网络与代理」查看该节点，或在账号设置里换一个出口", nil, usererror.ToolAccountExit, usererror.ToolSettingsNetwork, usererror.ToolLog)
	errAccountBrowserPage    = usererror.Fail(openAccountBrowser, "原因是账号浏览器没有响应", "关闭账号浏览器后重新打开", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	errAccountBrowserMissing = usererror.Fail(openAccountBrowser, "原因是此账号还没有账号浏览器", "在账号卡片点「账号浏览器」", nil)
	errAccountBrowserStart   = usererror.Fail(openAccountBrowser, "原因是浏览器窗口没有启动", "重新打开；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	errAccountBrowserBehind  = usererror.Fail(openAccountBrowser, "原因是窗口 3 秒内没有切到前面", "重新打开；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	errAccountBrowserRoute   = usererror.Fail(openAccountBrowser, "原因是此账号的线路网络还没有准备好", "重新打开；仍失败时导出诊断包", nil, usererror.ToolDiagnostics, usererror.ToolLog)
	errAccountBrowserLogin   = usererror.Fail(openAccountBrowser, "原因是此账号的授权还在进行", "完成或取消授权后再打开", nil)
	errAccountBrowserDesktop = usererror.Fail(openAccountBrowser, "原因是此账号的 Desktop 正在运行", "关闭此账号的 Desktop 后再打开", nil)
	errAccountBrowserBusy    = usererror.Fail(openAccountBrowser, "原因是另一个操作仍在进行", "等它结束后重新打开", nil)
	errAccountBrowserStopped = usererror.Fail(openAccountBrowser, "原因是环境没有运行", "启动环境后重新打开", nil, usererror.ToolStart)
	// The sign-in ended, or its page was opened over 15 minutes ago
	// (desktop-auth-browser.py keeps it that long).
	errAccountBrowserResume = usererror.Fail("返回授权页", "原因是这次授权已结束，或授权页已打开超过 15 分钟", "在账号卡片重新授权", nil)
	errAccountBrowserRecord = errors.New("准备账号浏览器失败，原因是账号记录已变化。解决建议：重新选择账号后再授权。")
	// A manual network is the namespace named by the account's numbered
	// Desktop; a display of another name has none.
	errAccountBrowserManualNetwork = usererror.Fail(openAccountBrowser, manualNetworkReason, manualNetworkNext, nil, usererror.ToolAccountExit)
	// Deleting the Desktop would stop the browser the sign-in runs in, and
	// its page with it (deleteAccountDesktop).
	errAccountBrowserDeleteLogin = errors.New("删除 Desktop 失败，原因是此 Desktop 的账号正在账号浏览器里授权。解决建议：完成或取消授权后再删除。")
)

// accountBrowserInput: account_id gives an account its browser; without it, a
// new account is added for the route chosen in 添加账号 (exit and 前置) and
// named by its number. confirm_apply: the user agreed to the restart of the
// core the new route needs (errAccountRouteConfirm), as for a sign-in.
type accountBrowserInput struct {
	AccountID    string  `json:"account_id"`
	ProxyNodeID  string  `json:"proxy_node_id"`
	ProxyViaID   *string `json:"proxy_via_id,omitempty"`
	ConfirmApply bool    `json:"confirm_apply,omitempty"`
	// Label names a new account. Only the migration plugin sends one.
	Label string `json:"-"`
}

func (s *Server) newAccountBrowser(w http.ResponseWriter, r *http.Request) {
	var input accountBrowserInput
	if s.fromTransfer(r) {
		var named struct {
			accountBrowserInput
			Label string `json:"label"`
		}
		if !readJSON(w, r, &named) {
			return
		}
		input = named.accountBrowserInput
		if input.Label = strings.TrimSpace(named.Label); input.AccountID != "" || !validClaudeLabel(input.Label) {
			httpFailure(w, usererror.Fail("添加账号", "原因是账号名称不是 1 至 64 个字符，或含有控制字符", "换一个账号名称", nil), http.StatusBadRequest)
			return
		}
	} else if !readJSON(w, r, &input) {
		return
	}
	if !s.consentFromWindow(r) {
		input.ConfirmApply = false
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "当前环境不支持账号浏览器", http.StatusNotImplemented)
		return
	}
	if !s.op.TryLock() {
		if input.AccountID != "" {
			httpFailure(w, s.nameBrowserFailure(errAccountBrowserBusy, input.AccountID), http.StatusConflict)
			return
		}
		http.Error(w, errTerminalBusy.Error(), http.StatusConflict)
		return
	}
	entry, restart, err := s.addAccountBrowser(r.Context(), input)
	// Saved first: the job applies the saved accounts once this request lets
	// go of the operation lock.
	applyJob := ""
	if err == nil && restart {
		applyJob = s.applyAccountRoutesNow(true)
	}
	s.op.Unlock()
	if err != nil {
		if errors.Is(err, errAccountRouteConfirm) {
			w.Header().Set("X-Cage-Recovery", accountRouteConfirm)
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if input.AccountID != "" {
			err = s.nameBrowserFailure(err, input.AccountID)
		}
		requestError(w, err)
		return
	}
	jsonReply(w, struct {
		desktopEntry
		ApplyJob string `json:"apply_job,omitempty"`
	}{entry, applyJob})
}

// addAccountBrowser saves the account's browser; restart says the core must
// restart for the new account's route, which the user confirmed. The caller
// holds the operation lock.
func (s *Server) addAccountBrowser(ctx context.Context, input accountBrowserInput) (desktopEntry, bool, error) {
	restart := false
	if input.AccountID == "" && input.ProxyNodeID != "" {
		// Checked before anything is saved, as for a sign-in on a new route.
		if err := s.ferryAccountExit(input.ProxyNodeID, ""); err != nil {
			return desktopEntry{}, false, err
		}
		via, err := s.nextAccountVia(input.ProxyNodeID, "", input.ProxyViaID)
		if err != nil {
			return desktopEntry{}, false, err
		}
		if restart = s.accountRouteRestarts(input.ProxyNodeID, via); restart && !input.ConfirmApply {
			return desktopEntry{}, false, errAccountRouteConfirm
		}
		input.ProxyViaID = &via
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return desktopEntry{}, false, err
	}
	id, err := s.configureAccountBrowser(&list, input)
	if err == nil {
		err = s.saveClaudeAccounts(list)
	}
	if err != nil {
		return desktopEntry{}, false, err
	}
	return list.desktopEntry(id), restart, nil
}

// ownNetwork: the account does not go out with the environment: it has an exit
// of its own, or a manual network.
func (a claudeAccount) ownNetwork() bool {
	return a.ProxyNodeID != "" || a.DesktopDedicatedNetwork
}

// accountBrowserEligible: an account that can have a browser of its own: every
// registered one, an account on a manual network included. The environment's
// default login (普通终端账号) has one only on a network of its own; without
// one 普通终端's browser is its browser (terminal_browser.go).
func (a claudeAccount) accountBrowserEligible() bool {
	return a.Source == "managed" || a.Source == "default" && a.ownNetwork()
}

// configureAccountBrowser registers the account's browser display: its
// numbered Desktop's, or one of its own (upstream b1b9c671). The default
// Desktop's display has none: an account signed in there gets a display of its
// own, on the environment's exit or on the account's own; the environment's
// default login, without a network of its own, gets 普通终端's. An account on a
// manual network gets the display its network is named after
// (desktop-<display>), never another one.
// A Desktop that runs without the browser keeps running; the browser fails to
// open there until it is closed (linux-account-desktop.sh).
func (s *Server) configureAccountBrowser(list *claudeAccountList, input accountBrowserInput) (string, error) {
	accountID := input.AccountID
	if accountID == "" {
		accountID = randomToken()[:24]
		for list.find(accountID) != nil || list.PendingLogin == accountID || list.TerminalBrowser == accountID || list.displayOwner(accountID) != nil {
			accountID = randomToken()[:24]
		}
		via := ""
		if input.ProxyViaID != nil {
			via = *input.ProxyViaID
		}
		list.Accounts = append(list.Accounts, claudeAccount{ID: accountID, Label: input.Label, Source: "managed", Status: "signed_out", ProxyNodeID: input.ProxyNodeID, ProxyViaID: via})
	}
	a := list.find(accountID)
	if a == nil {
		return "", errAccountBrowserRecord
	}
	if a.Source == "default" && !a.ownNetwork() {
		list.ensureTerminalBrowser()
		return list.TerminalBrowser, nil
	}
	if !a.accountBrowserEligible() {
		return "", errAccountBrowserRecord
	}
	if a.BrowserProfile {
		return a.BrowserInstanceID, nil
	}
	if s.claudeLoginActive(a.ID) {
		return "", errAccountBrowserLogin
	}
	id := a.DesktopInstanceID
	if !validClaudeID(id) {
		// The one it had on an earlier network of its own (loadClaudeAccounts).
		id = a.BrowserInstanceID
	}
	if !validClaudeID(id) {
		// v0.3.3 takes a profile folder named after an account for its
		// numbered Desktop (migrateDesktopInstances). One whose browser that
		// version is not told of (browserApart) gets another name.
		id = a.ID
		taken := list.displayOwner(id) != nil || list.DesktopRedirects[id] != "" || id == list.PendingDesktop
		if taken && a.DesktopDedicatedNetwork {
			return "", errAccountBrowserManualNetwork
		}
		if taken || !a.DesktopDedicatedNetwork && (a.Source == "default" || a.DefaultDirectory) {
			id = list.newDisplay()
		}
	}
	a.BrowserProfile, a.BrowserInstanceID = true, id
	// The default login runs in the default directory anyway, and goes on
	// there once it is archived into an account of its own.
	a.DefaultDirectory = a.DefaultDirectory || a.Source == "default"
	return id, nil
}

// prepareAccountBrowser gives a Code sign-in its account's browser before the
// CLI opens its link. A new sign-in (开始授权, or 在此终端登录) becomes an
// account of its own here, on the route chosen for it, so that two sign-ins
// never share a browser; signing in again reuses the account's. The
// environment's default login signs in again in 普通终端's, on whose network its
// terminal runs. An account that cannot have one is returned as it is.
func (s *Server) prepareAccountBrowser(id, guest string) (claudeAccount, error) {
	var empty claudeAccount
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return empty, err
	}
	a := list.find(id)
	if a == nil {
		// id is the pending sign-in of 开始授权, whose guest directory has its
		// ID, or empty for a terminal's sign-in into a new directory.
		if !validClaudeID(guest) || list.find(guest) != nil || list.displayOwner(guest) != nil || (id != "" && (id != list.PendingLogin || id != guest)) {
			return empty, errAccountBrowserRecord
		}
		a = &claudeAccount{ID: guest, Source: "managed", Status: "signed_out"}
		if id != "" {
			a.ProxyNodeID, a.ProxyViaID = list.PendingProxyNode, list.PendingProxyVia
			list.PendingLogin, list.PendingProxyNode, list.PendingProxyVia = "", "", ""
		}
		list.Accounts = append(list.Accounts, *a)
		a = &list.Accounts[len(list.Accounts)-1]
	}
	if a.terminalLogin() {
		return s.terminalBrowserFor(&list, *a)
	}
	if !a.accountBrowserEligible() || a.BrowserProfile && !a.DefaultDirectory {
		return *a, nil
	}
	if _, err = s.configureAccountBrowser(&list, accountBrowserInput{AccountID: a.ID}); err != nil {
		return empty, err
	}
	if a.Source == "managed" {
		// It signs in to its own directory here, which its launches use from
		// now on.
		a.DefaultDirectory = false
	}
	if err = s.saveClaudeAccounts(list); err != nil {
		return empty, err
	}
	return *list.find(a.ID), nil
}

// accountBrowserForLink is the account whose browser a sign-in page, or a
// page a program on an account's route opened, goes to: the one on the network
// of the program that opened it. id is the account or the display the page
// named, or empty for a plain terminal (plainLaunch). Without an account, and
// for the environment's default login without an exit, that is 普通终端's
// browser; for any other account its own, made for it here if needed, on its
// exit when it has one. A browser made here moves no launch to another
// directory: the only account's `cage claude` stays in the default one
// (soleCodeAccount, DefaultDirectory).
//
// desktop: the default Desktop opened the page, for a sign-in of its own. On
// the environment's network the only account gets no browser for that, and the
// page opens in 普通终端's.
//
// The caller holds the operation lock.
func (s *Server) accountBrowserForLink(id string, desktop bool) (claudeAccount, error) {
	var empty claudeAccount
	// The pending sign-in of 开始授权 becomes its account here, as when its
	// terminal starts (prepareAccountBrowser).
	if pending, err := s.accountForRoute(id); err == nil && id != "" && pending.Source == "" {
		return s.prepareAccountBrowser(id, id)
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return empty, err
	}
	if id == "" || id == list.TerminalBrowser {
		return s.terminalBrowserFor(&list, list.terminalAccount())
	}
	a := list.find(id)
	if a == nil {
		a = list.displayOwner(id)
	}
	if a == nil {
		return empty, errAccountBrowserRecord
	}
	if a.terminalLogin() {
		return s.terminalBrowserFor(&list, *a)
	}
	if a.BrowserProfile {
		return *a, nil
	}
	sole := list.soleCodeAccount(a.ID)
	if desktop && !a.ownNetwork() && sole {
		return s.terminalBrowserFor(&list, list.terminalAccount())
	}
	a.DefaultDirectory = a.DefaultDirectory || sole
	if _, err = s.configureAccountBrowser(&list, accountBrowserInput{AccountID: a.ID}); err != nil {
		return empty, err
	}
	if err = s.saveClaudeAccounts(list); err != nil {
		return empty, err
	}
	return *list.find(a.ID), nil
}

// defaultDesktopBrowser is the browser the default Desktop's own pages open in
// (accountBrowserForLink), by its display, and what its mark names: the account
// that Desktop runs for, "environment" while it runs for none, as guest-open.sh
// names it, then the Desktop that waits for its first sign-in, if any: once
// opened, that one may have asked for the email (claude-open). The display is
// empty when there is no such browser yet, or it is another account's.
func (list *claudeAccountList) defaultDesktopBrowser() (display, names string) {
	if !list.hasDefaultDesktop() {
		return "", ""
	}
	a := list.defaultDesktopAccount()
	switch {
	case a == nil:
		display, names = list.TerminalBrowser, "environment"
	case a.terminalLogin():
		// An earlier default login can still have its card; the browser is
		// then the present one's.
		if list.terminalAccount().ID != a.ID {
			return "", ""
		}
		display, names = list.TerminalBrowser, a.ID
	case a.BrowserProfile:
		display, names = a.BrowserInstanceID, a.ID
	case !a.ownNetwork() && list.soleCodeAccount(a.ID):
		display, names = list.TerminalBrowser, a.ID
	default:
		return "", ""
	}
	if list.PendingDesktop != "" {
		names += " " + list.PendingDesktop
	}
	return display, names
}

func (s *Server) defaultDesktopBrowser() (display, names string) {
	s.claudeAccounts.mu.Lock()
	defer s.claudeAccounts.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return "", ""
	}
	return list.defaultDesktopBrowser()
}

// dropDesktopMarks is the start of a guest script: it takes the mark of the
// default Desktop's browser (accountBrowserCommand) away from every display
// but the one given, and from that one when it names anything else.
func dropDesktopMarks(display, names string) string {
	return `for mark in /run/desktop-*/default-desktop; do
  [ "$mark" = /run/desktop-` + display + `/default-desktop ] && [ "$(cat "$mark" 2>/dev/null)" = "` + names + `" ] || rm -f -- "$mark"
done
`
}

// accountLinkLockWait bounds the wait of a page already taken for the
// operation lock. A variable for tests.
var accountLinkLockWait = 30 * time.Second

// accountLinkID names a page a program in the environment opened, held by
// the browser controller for the workbench to take (browser-agent.mjs).
var accountLinkID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// browserAccountLink opens, in an account's browser, a page a program in the
// environment opened that belongs there (browser-agent.mjs /open-link): a
// Claude sign-in page, or any page of a program on an account's route. Only
// the page's ID crossed the event stream; its address comes from the
// controller here and goes to the account's display on stdin. A page that
// cannot open there opens nowhere else.
//
// Every window of the workbench asks for the page, and the controller gives it
// to one. Only that one waits for the operation lock and answers with what
// became of the page: the others get a 404, whatever runs meanwhile.
func (s *Server) browserAccountLink(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if !accountLinkID.MatchString(input.ID) {
		http.NotFound(w, r)
		return
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "当前环境不支持账号浏览器", http.StatusNotImplemented)
		return
	}
	s.mu.Lock()
	ready, token := s.ready, s.credentials.Token
	s.mu.Unlock()
	// The page went with the environment.
	if !ready {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	body, _ := json.Marshal(map[string]string{"id": input.ID})
	data, err := s.guestAPI(ctx, token, "POST", "/take-link", body)
	cancel()
	var link struct {
		URL     string `json:"url"`
		Route   string `json:"route"`
		Account string `json:"account"`
		Desktop bool   `json:"desktop"`
	}
	// Taken by another window of the workbench, or expired: nothing to do.
	if err != nil || json.Unmarshal(data, &link) != nil || link.URL == "" {
		http.NotFound(w, r)
		return
	}
	owner := link.Route
	if owner == "" {
		owner = link.Account
	}
	if owner != "" && !validClaudeID(owner) {
		http.NotFound(w, r)
		return
	}
	// The controller holds the page no more: a short operation, such as the
	// start of another browser, must not lose it.
	ctx, cancel = context.WithTimeout(r.Context(), accountLinkLockWait)
	err = s.waitOpLock(ctx, false)
	cancel()
	if err != nil {
		requestError(w, s.nameBrowserFailure(errAccountBrowserBusy, owner))
		return
	}
	defer s.op.Unlock()
	s.openLinkPage(w, r, owner, link.URL, link.Desktop)
}

// accountPageReply says in whose browser a sign-in page opens, and by which
// job: the workbench shows that browser's page at once and waits there.
type accountPageReply struct {
	DesktopInstanceID string `json:"desktop_instance_id"`
	AccountID         string `json:"account_id"`
	Job               Job    `json:"job"`
}

// openLinkPage opens address in the browser of owner (accountBrowserForLink)
// and replies before it has: the browser starts in a job of its own, which
// waits for the operation lock the caller holds. It reports whether the job
// was admitted.
func (s *Server) openLinkPage(w http.ResponseWriter, r *http.Request, owner, address string, desktop bool) bool {
	a, err := s.accountBrowserForLink(owner, desktop)
	if err != nil {
		requestError(w, s.accountBrowserFailure(err, a, owner))
		return false
	}
	display := a.BrowserInstanceID
	job, err := s.submitJobWithTarget(requestInitiator(r), "desktop-instance-browser", display, func() error {
		// As accountDesktop reloads its account: the caller's lock was let go
		// in between.
		s.claudeAccounts.mu.Lock()
		list, err := s.loadClaudeAccounts()
		s.claudeAccounts.mu.Unlock()
		if err != nil {
			return err
		}
		current := list.browserAccount(display)
		if current == nil {
			return s.accountBrowserFailure(errAccountBrowserRecord, a, owner)
		}
		return s.accountBrowserFailure(s.openAccountPage(s.operationContext(), *current, address, desktop), *current, owner)
	})
	if errors.Is(err, errJobBusy) {
		err = s.nameBrowserFailure(errAccountBrowserBusy, owner)
	}
	if err != nil {
		requestError(w, err)
		return false
	}
	w.Header().Set("Cache-Control", "no-store")
	jsonReply(w, accountPageReply{DesktopInstanceID: display, AccountID: a.ID, Job: job})
	return true
}

// accountBrowserFailure is why the browser of a did not open, in three parts
// for the browser's page: an error from the steps before it (the route, the
// display's files) too.
func accountBrowserFailure(err error, a claudeAccount) error {
	if err == nil || errors.Is(err, context.Canceled) {
		return err
	}
	f, ok := usererror.AsFailure(err)
	if !ok || f.Lead == "" {
		f = accountStepFailure(openAccountBrowser, err)
	}
	return accountToolFailure(f, a)
}

// accountToolFailure gives the 账号出口 button of f the card of a to open, and
// takes the button away without one.
func accountToolFailure(f *usererror.Failure, a claudeAccount) *usererror.Failure {
	if !slices.Contains(f.Tools, usererror.ToolAccountExit) {
		return f
	}
	if a.ID == "" {
		return f.Without(usererror.ToolAccountExit)
	}
	return f.For(a.ID)
}

// accountBrowserFailure is accountBrowserFailure with the name of the account
// the browser is of: owner is that account, or its display, or empty for
// 普通终端's, when a was not found.
func (s *Server) accountBrowserFailure(err error, a claudeAccount, owner string) error {
	return s.nameBrowserFailure(accountBrowserFailure(err, a), cmp.Or(a.BrowserInstanceID, owner))
}

// nameBrowserFailure adds to a failure the account whose browser did not
// open, under the name of its row in the sidebar (desktopEntry). An account
// without a display yet has its card's name.
func (s *Server) nameBrowserFailure(err error, owner string) error {
	f, ok := usererror.AsFailure(err)
	if !ok || f.Account != nil || f.Lead != errAccountBrowserStart.Lead && f.Lead != errAccountBrowserResume.Lead {
		return err
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	list, loadErr := s.loadClaudeAccounts()
	m.mu.Unlock()
	if loadErr != nil {
		return err
	}
	account, ok := list.browserRow(owner)
	if !ok {
		return err
	}
	return f.Of(account)
}

// browserRow is the name of the row an account's browser has, or would have,
// in the sidebar. owner is as in accountBrowserFailure.
func (list *claudeAccountList) browserRow(owner string) (usererror.Account, bool) {
	display := owner
	if owner == "" {
		display = list.TerminalBrowser
	}
	card := list.find(owner)
	if owner == "" && display == "" {
		a := list.terminalAccount()
		card = &a
		if a.ID == "" {
			return usererror.Account{Label: "普通终端"}, true
		}
	}
	if card != nil {
		if display = card.BrowserInstanceID; display == "" || card.terminalLogin() {
			row := usererror.Account{Number: card.Number, Label: cmp.Or(card.Label, card.Email)}
			return row, row != usererror.Account{}
		}
	}
	if display != list.TerminalBrowser && list.displayOwner(display) == nil {
		return usererror.Account{}, false
	}
	entry := list.desktopEntry(display)
	return usererror.Account{Number: entry.Number, Label: entry.Label}, true
}

// accountStepFailure names what stopped a step before an account's browser or
// Desktop opened (action), from an error that is a sentence of another
// operation.
func accountStepFailure(action string, err error) *usererror.Failure {
	exit := func(reason, next string) *usererror.Failure {
		return usererror.Fail(action, reason, next, err, usererror.ToolAccountExit, usererror.ToolSettingsNetwork)
	}
	switch {
	case errors.Is(err, errAccountBrowserRecord):
		return usererror.Fail(action, "原因是账号记录已变化", "重新选择账号后再授权", err)
	case errors.Is(err, managedproxy.ErrAccountViaNotApplied):
		return exit("原因是此账号的线路还没有应用", "稍后再试，或在账号设置里点「应用」")
	case errors.Is(err, managedproxy.ErrAccountExitGone):
		return exit("原因是此账号的代理节点已移除", "在账号设置里重新选择出口")
	case errors.Is(err, managedproxy.ErrAccountViaGone):
		return exit("原因是此账号的前置节点已移除", "在账号设置里重新选择前置")
	case errors.Is(err, errFerryExitStopped):
		return exit("原因是此账号的 Ferry 出口已停用", "登录 Ferry，或在账号设置里重新选择出口")
	case errors.Is(err, errAccountRouteFailed):
		return exit("原因是此账号的线路网络还没有准备好", "重新打开；仍失败时导出诊断包")
	}
	return usererror.Unrecognized(action, err.Error(), "重新打开；仍失败时导出诊断包", err, usererror.ToolDiagnostics, usererror.ToolLog)
}

// checkAccountBrowserRoute runs, before the browser opens, the check the
// egress gate runs for each connection through the account's route (exit and
// 前置 as a pair). It does not choose another exit.
func (s *Server) checkAccountBrowserRoute(parent context.Context, route string) error {
	ctx, cancel := context.WithTimeout(parent, 24*time.Second)
	defer cancel()
	gate, err := cage.OpenGateClient(s.instanceDir())
	if err == nil {
		err = gate.CheckAccountNode(ctx, route)
	}
	if err == nil || errors.Is(parent.Err(), context.Canceled) {
		return parent.Err()
	}
	name := ""
	if store, loadErr := managedproxy.Load(s.profile); loadErr == nil {
		node, _ := store.Find(store.AccountExit(route))
		name = node.Name
	}
	return accountExitFailure(name, err)
}

// accountExitFailure is errAccountBrowserExit with the node the account goes
// out through and why its check did not pass, as far as both are known. An
// exit that was not checked because the environment's network is closed is not
// blamed.
func accountExitFailure(node string, cause error) *usererror.Failure {
	var refused *cage.AccountNodeError
	errors.As(cause, &refused)
	if refused != nil && refused.GateClosed {
		return usererror.Fail(openAccountBrowser, "原因是环境的外网未放行", "检测通过后再打开", cause, usererror.ToolRecheck, usererror.ToolLog)
	}
	reason, next, why := "原因是账号出口没有通过出口检查", errAccountBrowserExit.Next, ""
	if node != "" {
		reason = "原因是所选节点没有通过出口检查"
	}
	if refused != nil && refused.Failure != nil {
		why, next = refused.Failure.Reason, cmp.Or(refused.Failure.Next, next)
	}
	switch named := strings.Contains(why, usererror.SelectedNode); {
	case named && node != "":
		// It names the node itself.
		reason = "原因是" + why
	case why != "" && !named:
		reason += "：" + why
	}
	f := usererror.Fail(openAccountBrowser, reason, next, errors.Join(errAccountBrowserExit, cause), errAccountBrowserExit.Tools...)
	f.Subject = node
	return f
}

// Start the registered profile and send the address under the same operation
// lock used to change its route or delete it.
func (s *Server) openAccountBrowserPage(ctx context.Context, a claudeAccount, address string) error {
	return s.openAccountPage(ctx, a, address, false)
}

// openAccountPage is openAccountBrowserPage for a page of the default Desktop
// too (desktop), whose sign-in returns to that Desktop.
func (s *Server) openAccountPage(ctx context.Context, a claudeAccount, address string, desktop bool) error {
	if !a.BrowserProfile {
		return errAccountBrowserMissing
	}
	if err := s.changeAccountDesktop(ctx, a.BrowserInstanceID, a, "browser"); err != nil {
		return err
	}
	return s.sendAccountBrowser(ctx, a, address, desktop)
}

// resumeAccountBrowserLogin opens the account's pending Code sign-in page
// again in its browser, the page the CLI opened for the terminal that is
// signing in (desktop-auth-browser.py keeps it 15 minutes, never on disk).
func (s *Server) resumeAccountBrowserLogin(ctx context.Context, a claudeAccount) error {
	// The directory the running sign-in writes to: the account's own, or a
	// new one for the environment's default login.
	login := s.claudeLoginGuest(a.ID)
	if !a.BrowserProfile || !validClaudeID(a.BrowserInstanceID) || !validClaudeID(login) {
		return errAccountBrowserResume
	}
	if s.accountBrowserResume != nil {
		return s.accountBrowserResume(ctx, a)
	}
	if _, err := s.guest(ctx, "exec "+accountBrowserOpener+" --account-id "+a.BrowserInstanceID+" --login-id "+login+" --resume-login"); err != nil {
		return errAccountBrowserResume
	}
	return nil
}

// Send the URL on stdin so SSH command arguments and sudo logs do not carry
// official authorization links. The guest opens it in the account display,
// whose unit runs in the account's network (accountBrowserCommand).
func (s *Server) sendAccountBrowser(parent context.Context, a claudeAccount, address string, desktop bool) error {
	if !a.BrowserProfile || !validClaudeID(a.BrowserInstanceID) {
		return errAccountBrowserMissing
	}
	if s.accountBrowserSend != nil {
		return s.accountBrowserSend(parent, a, address, desktop)
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	display, names := s.defaultDesktopBrowser()
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", inGuestBash(accountBrowserCommand(a.BrowserInstanceID, desktop, display, names)))
	cmd.Stdin = strings.NewReader(address)
	if err := cmd.Run(); err != nil {
		return errAccountBrowserPage
	}
	return nil
}

// accountBrowserCommand opens the address on standard input in the browser of
// the display id. desktop marks that display: a sign-in the default Desktop
// started there goes back to it, not to the Desktop of this display
// (claude-open in linux-account-desktop.sh). A sign-in by email starts without
// a page, so the default Desktop's browser always has a mark of its own
// (browser and names: defaultDesktopBrowser).
func accountBrowserCommand(id string, desktop bool, browser, names string) string {
	run := "/run/desktop-" + id
	command := "exec " + accountBrowserOpener + " --account-id " + id + " --stdin"
	if desktop {
		command = "touch " + run + "/desktop-return && " + command
	}
	if id == browser {
		command = "echo " + names + " > " + run + "/default-desktop\n" + command
	}
	return dropDesktopMarks(browser, names) + command
}
