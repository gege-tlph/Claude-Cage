package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// The account browser (upstream 3fef1ebc, 67548fdf, b1b9c671): an account's
// own Chromium in the environment, with a profile that persists, in its own
// display and the account's network. A numbered Desktop of the account shares
// that display. A first sign-in creates it, without a Desktop. It goes out
// through the account's route, exit and 前置 as a pair; the route is checked
// before it opens, and a route that can't be used keeps it closed rather than
// letting it go out another way. Every account has one, the environment's
// default login and an account on a manual network included: every Claude
// sign-in page opens in an account browser, never in the workbench browser.
const (
	accountBrowserOpener     = "/usr/local/lib/desktop-auth-browser.py"
	accountBrowserIPPage     = "https://api.ip.sb/ip"
	accountBrowserClaudePage = "https://claude.ai/" // signed out, claude.ai itself sends it on to its login page
)

// Failures, in three parts. Upstream's sentences are rewritten our way.
var (
	// The Code login in an account's browser is not the account's own.
	errAccountBrowserIdentity = errors.New("授权 Code 失败，原因是登录身份不是此账号的。解决建议：在账号浏览器中换回原账号后重新授权。")
	// A browser not yet signed in logged in as another card's account.
	errAccountBrowserTaken = errors.New("授权 Code 失败，原因是登录身份已属于另一张账号卡片。解决建议：在账号浏览器中登录另一个账号后重新授权。")
	// A Code login elsewhere is for an account that signs in in its browser.
	errAccountBrowserElsewhere = errors.New("授权 Code 失败，原因是这个登录身份的账号使用账号浏览器。解决建议：在该账号卡片点「授权 Code」。")
	errAccountBrowserExit      = errors.New("打开账号浏览器失败，原因是账号出口没有通过出口检查。解决建议：在「网络与代理」查看该节点，或在账号设置里换一个出口。")
	errAccountBrowserPage      = errors.New("在账号浏览器中打开页面失败，原因是账号浏览器没有响应。解决建议：关闭账号浏览器后重新打开。")
	errAccountBrowserMissing   = errors.New("打开账号浏览器失败，原因是此账号还没有账号浏览器。解决建议：在账号卡片点「账号浏览器」。")
	errAccountBrowserStart     = errors.New("打开账号浏览器失败，原因是浏览器窗口没有启动。解决建议：重新打开；仍失败时导出诊断包。")
	errAccountBrowserLogin     = errors.New("打开账号浏览器失败，原因是此账号的授权还在进行。解决建议：完成或取消授权后再打开。")
	errAccountBrowserDesktop   = errors.New("打开账号浏览器失败，原因是此账号的 Desktop 正在运行。解决建议：关闭此账号的 Desktop 后再打开。")
	// The account's Desktop is the default one: a browser display is none.
	errAccountDesktopElsewhere = errors.New("打开 Claude Desktop 失败，原因是此账号的 Desktop 是默认 Desktop。解决建议：从默认 Desktop 打开。")
	// The sign-in ended, or its page was opened over 15 minutes ago
	// (desktop-auth-browser.py keeps it that long).
	errAccountBrowserResume = errors.New("返回授权页失败，原因是这次授权已结束，或授权页已打开超过 15 分钟。解决建议：在账号卡片重新授权。")
	errAccountBrowserRecord = errors.New("准备账号浏览器失败，原因是账号记录已变化。解决建议：重新选择账号后再授权。")
	// A sign-in page of the environment's default login, before it has an
	// account to open in.
	errAccountBrowserNoDefault = usererror.Fail("打开登录页", "原因是普通终端还没有账号", "在 Claude 账号管理点「添加账号」", nil)
	// A manual network is the namespace named by the account's numbered
	// Desktop; a display of another name has none.
	errAccountBrowserManualNetwork = usererror.Fail("打开账号浏览器", manualNetworkReason, manualNetworkNext, nil)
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
}

func (s *Server) newAccountBrowser(w http.ResponseWriter, r *http.Request) {
	var input accountBrowserInput
	if !readJSON(w, r, &input) {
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

// accountBrowserEligible: an account that can have its own browser: every
// registered one, the environment's default login (普通终端账号) and an
// account on a manual network included.
func (a claudeAccount) accountBrowserEligible() bool {
	return a.Source == "managed" || a.Source == "default"
}

// configureAccountBrowser registers the account's browser display: its
// numbered Desktop's, or one of its own (upstream b1b9c671). The default
// Desktop's display has none: an account signed in there, the environment's
// default login among them, gets a display of its own, on the environment's
// exit or on the account's own. An account on a manual network gets the
// display its network is named after (desktop-<display>), never another one.
// A Desktop that runs without the browser keeps running; the browser fails to
// open there until it is closed (linux-account-desktop.sh).
func (s *Server) configureAccountBrowser(list *claudeAccountList, input accountBrowserInput) (string, error) {
	accountID := input.AccountID
	if accountID == "" {
		accountID = randomToken()[:24]
		for list.find(accountID) != nil || list.PendingLogin == accountID || list.displayOwner(accountID) != nil {
			accountID = randomToken()[:24]
		}
		via := ""
		if input.ProxyViaID != nil {
			via = *input.ProxyViaID
		}
		list.Accounts = append(list.Accounts, claudeAccount{ID: accountID, Source: "managed", Status: "signed_out", ProxyNodeID: input.ProxyNodeID, ProxyViaID: via})
	}
	a := list.find(accountID)
	if a == nil || !a.accountBrowserEligible() {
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
		id = a.ID
		if list.displayOwner(id) != nil || list.DesktopRedirects[id] != "" || id == list.PendingDesktop {
			if a.DesktopDedicatedNetwork {
				return "", errAccountBrowserManualNetwork
			}
			id = randomToken()[:24]
		}
	}
	a.BrowserProfile, a.BrowserInstanceID = true, id
	return id, nil
}

// prepareAccountBrowser gives a Code sign-in its account's browser before the
// CLI opens its link. A new sign-in (开始授权, or 在此终端登录) becomes an
// account of its own here, on the route chosen for it, so that two sign-ins
// never share a browser; signing in again reuses the account's. An account
// that cannot have one is returned as it is.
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
	if a.BrowserProfile || !a.accountBrowserEligible() {
		return *a, nil
	}
	if _, err = s.configureAccountBrowser(&list, accountBrowserInput{AccountID: a.ID}); err != nil {
		return empty, err
	}
	if err = s.saveClaudeAccounts(list); err != nil {
		return empty, err
	}
	return *list.find(a.ID), nil
}

// defaultLinkAccount is the account a sign-in page of the environment's
// default login opens for (a plain terminal, or a program run without an
// account): the account signed in there now, the 普通终端账号 card first, or
// else the 普通终端账号 card. defaultSubject is the last reading of the
// default login.
func (list claudeAccountList) defaultLinkAccount(defaultSubject string) *claudeAccount {
	var signedIn, card *claudeAccount
	for i := range list.Accounts {
		a := &list.Accounts[i]
		if defaultSubject != "" && a.signedInByDefault(defaultSubject) && (signedIn == nil || a.Source == "default" && signedIn.Source != "default") {
			signedIn = a
		}
		if a.Source == "default" && card == nil {
			card = a
		}
	}
	if signedIn != nil {
		return signedIn
	}
	return card
}

// accountBrowserForLink is the account whose browser a sign-in page, or a
// page a program on an account's route opened, goes to: the account named,
// or with none the environment's default login (defaultLinkAccount). It gets
// its browser here when it has none yet; an account that kept the default
// directory for Code (keepsDefaultConfig) then signs in to Code in its own,
// as after 账号浏览器. The caller holds the operation lock.
func (s *Server) accountBrowserForLink(id string) (claudeAccount, error) {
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
	var a *claudeAccount
	if id != "" {
		// A program names its account, or the account's display.
		if a = list.find(id); a == nil {
			a = list.displayOwner(id)
		}
		if a == nil {
			return empty, errAccountBrowserRecord
		}
	} else if a = list.defaultLinkAccount(m.defaultReading.subject()); a == nil {
		return empty, errAccountBrowserNoDefault
	}
	if a.BrowserProfile {
		return *a, nil
	}
	if _, err = s.configureAccountBrowser(&list, accountBrowserInput{AccountID: a.ID}); err != nil {
		return empty, err
	}
	if err = s.saveClaudeAccounts(list); err != nil {
		return empty, err
	}
	return *list.find(a.ID), nil
}

// accountLinkID names a page a program in the environment opened, held by
// the browser controller for the workbench to take (browser-agent.mjs).
var accountLinkID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// browserAccountLink opens, in an account's browser, a page a program in the
// environment opened that belongs there (browser-agent.mjs /open-link): a
// Claude sign-in page, or any page of a program on an account's route. Only
// the page's ID crossed the event stream; its address comes from the
// controller here and goes to the account's display on stdin. A page that
// cannot open there opens nowhere else.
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
	if !ready {
		http.Error(w, "请先启动工作环境", http.StatusConflict)
		return
	}
	if !s.op.TryLock() {
		requestError(w, errTerminalBusy)
		return
	}
	defer s.op.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	body, _ := json.Marshal(map[string]string{"id": input.ID})
	data, err := s.guestAPI(ctx, token, "POST", "/take-link", body)
	cancel()
	var link struct {
		URL     string `json:"url"`
		Route   string `json:"route"`
		Account string `json:"account"`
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
	a, err := s.accountBrowserForLink(owner)
	if err == nil {
		err = s.openAccountBrowserPage(r.Context(), a, link.URL)
	}
	if err != nil {
		requestError(w, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	jsonReply(w, map[string]string{"desktop_instance_id": a.BrowserInstanceID, "account_id": a.ID})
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
	if err != nil {
		return errAccountBrowserExit
	}
	return nil
}

// Start the registered profile and send the address under the same operation
// lock used to change its route or delete it.
func (s *Server) openAccountBrowserPage(ctx context.Context, a claudeAccount, address string) error {
	if !a.BrowserProfile {
		return errAccountBrowserMissing
	}
	if err := s.changeAccountDesktop(ctx, a.BrowserInstanceID, a, "browser"); err != nil {
		return err
	}
	return s.sendAccountBrowser(ctx, a, address)
}

// resumeAccountBrowserLogin opens the account's pending Code sign-in page
// again in its browser, the page the CLI opened for the terminal that is
// signing in (desktop-auth-browser.py keeps it 15 minutes, never on disk).
func (s *Server) resumeAccountBrowserLogin(ctx context.Context, a claudeAccount) error {
	if !a.BrowserProfile || !validClaudeID(a.BrowserInstanceID) || !validClaudeID(a.guestID()) || !s.claudeLoginActive(a.ID) {
		return errAccountBrowserResume
	}
	if s.accountBrowserResume != nil {
		return s.accountBrowserResume(ctx, a)
	}
	if _, err := s.guest(ctx, "exec "+accountBrowserOpener+" --account-id "+a.BrowserInstanceID+" --login-id "+a.guestID()+" --resume-login"); err != nil {
		return errAccountBrowserResume
	}
	return nil
}

// Send the URL on stdin so SSH command arguments and sudo logs do not carry
// official authorization links. The guest opens it in the account display,
// whose unit runs in the account's network.
func (s *Server) sendAccountBrowser(parent context.Context, a claudeAccount, address string) error {
	if !a.BrowserProfile || !validClaudeID(a.BrowserInstanceID) {
		return errAccountBrowserMissing
	}
	if s.accountBrowserSend != nil {
		return s.accountBrowserSend(parent, a, address)
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	command := "exec " + accountBrowserOpener + " --account-id " + a.BrowserInstanceID + " --stdin"
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", command)
	cmd.Stdin = strings.NewReader(address)
	if err := cmd.Run(); err != nil {
		return errAccountBrowserPage
	}
	return nil
}
