package workbench

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// The account browser (upstream 3fef1ebc, 67548fdf): an account's own
// Chromium in the environment, with a profile that persists, in the same unit
// and network as the account's Desktop. It goes out through the account's
// route, exit and 前置 as a pair; the route is checked before it opens, and a
// route that can't be used keeps it closed rather than letting it go out
// another way.
const (
	accountBrowserOpener     = "/usr/local/lib/desktop-auth-browser.py"
	accountBrowserIPPage     = "https://api.ip.sb/ip"
	accountBrowserClaudePage = "https://claude.ai/login"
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
	errAccountBrowserAccount   = errors.New("打开账号浏览器失败，原因是此账号使用默认 Desktop 或手动网络。解决建议：添加一个账号，再打开它的账号浏览器。")
	errAccountBrowserLogin     = errors.New("打开账号浏览器失败，原因是此账号的授权还在进行。解决建议：完成或取消授权后再打开。")
	errAccountBrowserDesktop   = errors.New("打开账号浏览器失败，原因是此账号的 Desktop 正在运行。解决建议：关闭此账号的 Desktop 后再打开。")
	errAccountBrowserState     = errors.New("打开账号浏览器失败，原因是无法读取此账号 Desktop 的状态。解决建议：确认环境已启动后重试。")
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
	id, err := s.configureAccountBrowser(ctx, &list, input)
	if err == nil {
		err = s.saveClaudeAccounts(list)
	}
	if err != nil {
		return desktopEntry{}, false, err
	}
	return list.desktopEntry(id), restart, nil
}

func (s *Server) configureAccountBrowser(ctx context.Context, list *claudeAccountList, input accountBrowserInput) (string, error) {
	accountID := input.AccountID
	if accountID == "" {
		accountID = randomToken()[:24]
		for list.find(accountID) != nil || list.PendingLogin == accountID || list.desktopOwner(accountID) != nil {
			accountID = randomToken()[:24]
		}
		via := ""
		if input.ProxyViaID != nil {
			via = *input.ProxyViaID
		}
		list.Accounts = append(list.Accounts, claudeAccount{ID: accountID, Source: "managed", Status: "signed_out", ProxyNodeID: input.ProxyNodeID, ProxyViaID: via})
	}
	a := list.find(accountID)
	if a == nil || a.Source != "managed" || a.DesktopInstanceID == "default" || a.DesktopDedicatedNetwork {
		return "", errAccountBrowserAccount
	}
	if a.BrowserProfile {
		return a.DesktopInstanceID, nil
	}
	if s.claudeLoginActive(a.ID) {
		return "", errAccountBrowserLogin
	}
	entry, err := list.createDesktop(a.ID)
	if err != nil {
		return "", err
	}
	// A Desktop started without the browser keeps running as it was: the
	// browser comes with its next start.
	if input.AccountID != "" && (s.desktopUnitState != nil || s.vmRunning()) {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		state, err := s.accountUnitState(ctx, "desktop-"+entry.ID+".service")
		if err != nil {
			return "", errAccountBrowserState
		}
		switch state {
		case "inactive", "failed", "":
		default:
			return "", errAccountBrowserDesktop
		}
	}
	a = list.find(accountID)
	a.BrowserProfile = true
	return entry.ID, nil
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
	if err := s.changeAccountDesktop(ctx, a.DesktopInstanceID, a, "browser"); err != nil {
		return err
	}
	return s.sendAccountBrowser(ctx, a, address)
}

// Send the URL on stdin so SSH command arguments and sudo logs do not carry
// official authorization links. The guest opens it in the account display,
// whose unit runs in the account's network.
func (s *Server) sendAccountBrowser(parent context.Context, a claudeAccount, address string) error {
	if !a.BrowserProfile || !validClaudeID(a.DesktopInstanceID) {
		return errAccountBrowserMissing
	}
	if s.accountBrowserSend != nil {
		return s.accountBrowserSend(parent, a, address)
	}
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	command := "exec " + accountBrowserOpener + " --account-id " + a.DesktopInstanceID + " --stdin"
	cmd := s.sshCommand(ctx, "-T", s.sshTarget(), "--", command)
	cmd.Stdin = strings.NewReader(address)
	if err := cmd.Run(); err != nil {
		return errAccountBrowserPage
	}
	return nil
}
