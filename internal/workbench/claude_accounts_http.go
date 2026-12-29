package workbench

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

type accountProbeError struct {
	message  string
	cause    error
	exitCode int
}

func (e *accountProbeError) Error() string {
	if e.message != "" {
		return e.message
	}
	return "无法读取账号状态，请确认环境已启动并检查 Claude Code"
}
func (e *accountProbeError) Unwrap() error { return e.cause }

var errClaudeAccessLost = errors.New("Cage lite 已锁定，请先解锁")

// Each control sends only the field it changed, so a client that does not
// know manual_usage_only leaves it as saved.
type claudeSchedulingUpdate struct {
	Mode            *string `json:"mode,omitempty"`
	SwitchPolicy    *string `json:"switch_policy,omitempty"`
	ManualUsageOnly *bool   `json:"manual_usage_only,omitempty"`
}

type claudeAccountInput struct {
	ProxyNodeID *string `json:"proxy_node_id,omitempty"`
	// ProxyViaID goes with ProxyNodeID: the 前置 for that exit, "" for none.
	// Left out, the account keeps its 前置.
	ProxyViaID *string `json:"proxy_via_id,omitempty"`
	// ConfirmApply: the user agreed to the restart of the core that the new
	// route needs (errAccountRouteConfirm).
	ConfirmApply bool `json:"confirm_apply,omitempty"`
	// ConfirmClose: the user agreed that the account's browser and Desktop
	// close for the new route (accountRouteConfirmError), or before its
	// adding is undone (draftWindowsOpenError).
	ConfirmClose            bool                   `json:"confirm_close,omitempty"`
	DesktopDedicatedNetwork *bool                  `json:"desktop_dedicated_network,omitempty"`
	Action                  string                 `json:"action"`
	Identity                string                 `json:"identity"`
	ID                      string                 `json:"id"`
	Name                    *string                `json:"name,omitempty"`
	Label                   string                 `json:"label"`
	Enabled                 *bool                  `json:"enabled"`
	HandoffGroup            *string                `json:"handoff_group"`
	Scheduling              claudeSchedulingUpdate `json:"scheduling"`
	Order                   []string               `json:"order"`
	HistoryIsolated         *bool                  `json:"history_isolated,omitempty"`
	// ImportDesktopHistory: 更换绑定账号 also imports the card's Desktop's
	// local Code sessions.
	ImportDesktopHistory bool `json:"import_desktop_history,omitempty"`
}

func (s *Server) listClaudeAccounts(w http.ResponseWriter, r *http.Request) {
	s.replyClaudeAccounts(w, r, "")
}

func (s *Server) replyClaudeAccounts(w http.ResponseWriter, r *http.Request, applyJob string) {
	if r.URL.Query().Get("panel") == "visible" {
		m := &s.claudeAccounts
		m.mu.Lock()
		if m.panelRunning {
			m.panelUntil = time.Now().Add(claudePanelLease)
		}
		m.mu.Unlock()
	}
	view, list, err := s.claudePanelView(r.Context())
	if err != nil {
		requestError(w, err)
		return
	}
	view.ApplyJob = applyJob
	jsonReply(w, view)
	s.pollClaudeAccounts(list)
}

// consentFromWindow tells whether a request may carry the user's answer to
// 「应用账号线路？」 (confirm_apply, confirm_close): it comes from a window,
// this computer's or a desktop client's over SSH, and not from cage agent,
// whose requests carry the window's cookie too (review L2, 2026-12-03).
// Another request's answer is dropped, so the window asks.
func (s *Server) consentFromWindow(r *http.Request) bool {
	return s.hasPluginControlView(r) && requestInitiator(r) != jobInitiatorAgent
}

func (s *Server) mutateClaudeAccounts(w http.ResponseWriter, r *http.Request) {
	var input claudeAccountInput
	if !readJSON(w, r, &input) {
		return
	}
	if !s.consentFromWindow(r) {
		input.ConfirmApply, input.ConfirmClose = false, false
	}
	var err error
	applyJob := ""
	switch input.Action {
	case "preview_rebind", "rebind":
		var preview *claudeReplacement
		preview, err = s.rebindClaudeAccount(r.Context(), input)
		if err == nil && input.Action == "preview_rebind" {
			jsonReply(w, preview)
			return
		}
	case "login_exit":
		applyJob, err = s.applyLoginExit(input)
	case "join":
		err = s.joinClaudeDefault(r.Context(), input.Identity)
	case "cancel":
		_, err = s.cancelClaudeDraft(input.ID, input.ConfirmClose)
	case "delete":
		_, err = s.deleteClaudeAccount(r.Context(), input.ID)
	case "history":
		err = s.setClaudeHistory(r.Context(), input.ID, input.HistoryIsolated)
	case "usage_panel":
		view, list, viewErr := s.claudePanelView(r.Context())
		if viewErr != nil {
			requestError(w, viewErr)
			return
		}
		s.startClaudePanelUsage(list)
		m := &s.claudeAccounts
		m.mu.Lock()
		view.UsagePanelRunning = m.panelRunning
		m.mu.Unlock()
		jsonReply(w, view)
		return
	case "refresh", "refresh_default":
		err = s.refreshClaudeUsage(r.Context(), input)
	case "update", "scheduling":
		if input.ProxyNodeID != nil {
			// A usage lookup on the previous route is waited for before the
			// operation lock, which would otherwise hold off every other
			// operation for as long as the lookup runs (up to 20 s); none
			// starts after that until the windows are closed and the route
			// saved.
			end, err := s.beginAccountRouteSwitch(r.Context(), input.ID)
			if err != nil {
				return
			}
			defer end()
		}
		var restart bool
		var closing *accountWindows
		restart, closing, err = s.updateClaudeAccounts(r.Context(), input)
		if closing != nil {
			// The user agreed: the account's Desktops, and its browser,
			// close first, then its route changes.
			if err = s.closeAccountWindows(s.operationContext(), *closing); err == nil {
				var still *accountWindows
				restart, still, err = s.updateClaudeAccounts(r.Context(), input)
				if still != nil {
					err = accountWindowsCloseError(still.account, still.open)
				}
			}
		}
		if r.Context().Err() != nil {
			return
		}
		// Saved first: the job applies the saved accounts. It runs once this
		// request lets go of the operation lock.
		if err == nil && restart {
			applyJob = s.applyAccountRoutesNow(true)
		}
	default:
		err = errors.New("未知 Claude 账号操作")
	}
	if err != nil {
		if errors.Is(err, errAccountRouteConfirm) {
			w.Header().Set("X-Cage-Recovery", accountRouteRecovery(err))
		}
		if errors.As(err, new(draftWindowsOpenError)) {
			w.Header().Set("X-Cage-Recovery", draftCloseRecovery)
		}
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	s.replyClaudeAccounts(w, r, applyJob)
}

// claudeUsageRunning is the end of the usage lookup running for the
// account id, nil when none runs.
func (s *Server) claudeUsageRunning(id string) <-chan struct{} {
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return nil
	}
	a := list.find(id)
	if a == nil {
		return nil
	}
	if active := m.usageActive[claudeIdentityHash(a.Email, a.Organization)]; active != nil {
		return active.done
	}
	return nil
}

// beginAccountRouteSwitch takes the operation lock for a change of the
// account id's route once no usage lookup runs for it, and from then on
// keeps new lookups of its identity from starting (errClaudeRouteSwitching)
// until end: the change closes the account's windows and saves its route
// meanwhile, and does not wait for a lookup while it holds the lock. The
// check that none runs and the mark are made in one hold of m.mu. Polling,
// not a blocking Lock() (op_shared.go): it still waits, without holding off
// what runs beside the install. A lookup that started meanwhile lets the
// lock go again until it ends.
func (s *Server) beginAccountRouteSwitch(ctx context.Context, id string) (end func(), err error) {
	m := &s.claudeAccounts
	for {
		if done := s.claudeUsageRunning(id); done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				return nil, context.Cause(ctx)
			}
		}
		if err := s.waitOpLock(ctx, false); err != nil {
			return nil, err
		}
		m.mu.Lock()
		subject, running := "", false
		if list, err := s.loadClaudeAccounts(); err == nil {
			if a := list.find(id); a != nil {
				subject = claudeIdentityHash(a.Email, a.Organization)
				running = m.usageActive[subject] != nil
			}
		}
		if !running {
			m.routeSwitch = subject
			m.mu.Unlock()
			return func() {
				m.mu.Lock()
				if m.routeSwitch == subject {
					m.routeSwitch = ""
				}
				m.mu.Unlock()
				s.op.Unlock()
			}, nil
		}
		m.mu.Unlock()
		s.op.Unlock()
	}
}

// updateClaudeAccounts changes an account or the scheduling and saves them.
// restart: the core must restart for the account's new route. closing: the
// account's Desktops, and its browser, that must close first, with the user's
// consent; nothing changed then. The caller holds the operation lock for a
// route.
func (s *Server) updateClaudeAccounts(ctx context.Context, input claudeAccountInput) (restart bool, closing *accountWindows, err error) {
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	// Wait for a usage lookup on the previous route, then reload its result.
	for err == nil && input.ProxyNodeID != nil {
		a := list.find(input.ID)
		if a == nil {
			break
		}
		active := m.usageActive[claudeIdentityHash(a.Email, a.Organization)]
		if active == nil {
			break
		}
		m.mu.Unlock()
		select {
		case <-active.done:
		case <-ctx.Done():
			return false, nil, ctx.Err()
		}
		m.mu.Lock()
		list, err = s.loadClaudeAccounts()
	}
	defer m.mu.Unlock()
	if err == nil && input.Action == "scheduling" {
		update := input.Scheduling
		if update.Mode != nil {
			list.Scheduling.Mode = *update.Mode
		}
		if update.SwitchPolicy != nil {
			list.Scheduling.SwitchPolicy = *update.SwitchPolicy
		}
		if update.ManualUsageOnly != nil {
			list.Scheduling.ManualUsageOnly = *update.ManualUsageOnly
		}
		if !list.Scheduling.valid() || (update == (claudeSchedulingUpdate{}) && input.Order == nil) {
			err = errors.New("请选择有效的调度模式和切换授权")
		}
		if err == nil && input.Order != nil {
			if len(input.Order) != len(list.Accounts) {
				err = errors.New("账号列表已变化，请刷新后排序")
			} else {
				ordered := make([]claudeAccount, 0, len(input.Order))
				seen := map[string]bool{}
				for _, id := range input.Order {
					a := list.find(id)
					if a == nil || seen[id] {
						err = errors.New("账号顺序无效")
						break
					}
					seen[id] = true
					ordered = append(ordered, *a)
				}
				if err == nil {
					list.Accounts = ordered
				}
			}
		}
	} else if err == nil {
		err = list.change(input)
		if err == nil && input.ProxyNodeID != nil {
			restart, err = s.setAccountNode(&list, input)
			var open accountWindowsOpenError
			if errors.As(err, &open) {
				a := *list.find(input.ID)
				return false, &accountWindows{account: a, desktops: accountDesktopUnits(&list, a), open: open.open}, nil
			}
		}
	}
	if err == nil {
		err = s.saveClaudeAccounts(list)
	}
	return restart, nil, err
}

// draftWindowsOpenError: the draft to undo has its browser or Desktop
// running (open, units of accountDesktopUnits). A window asks first
// (draftCloseRecovery) and, once the user agreed, they close and the draft
// goes (live test 12-13: the refusal came only after the question); other
// callers get the refusal.
type draftWindowsOpenError struct {
	account claudeAccount
	open    []accountDesktop
}

// draftCloseRecovery is the X-Cage-Recovery of draftWindowsOpenError; the
// reply carries confirm_close.
const draftCloseRecovery = "account-cancel-confirm-close"

func (e draftWindowsOpenError) Error() string {
	return accountWindowsRunningError(e.account, e.open, false).Error()
}

// Terminal admission holds op through publication. Cancellation must not
// remove a draft between selecting the login profile and publishing its PTY.
// confirmClose: the user agreed that the draft's browser and Desktop close
// first, as for a new route; one that does not close keeps the draft.
func (s *Server) cancelClaudeDraft(id string, confirmClose bool) (claudeAccountList, error) {
	if !validClaudeID(id) {
		return claudeAccountList{}, errors.New("未找到待撤销的账号")
	}
	// Deferred before the locks are taken, so the guest call runs after both
	// are released. The removed draft's directory is never handed out again.
	var discard string
	defer func() {
		if discard != "" {
			s.discardUnusedClaudeProfile(context.Background(), discard)
		}
	}()
	if !s.op.TryLock() {
		return claudeAccountList{}, errors.New("环境正在处理其他操作，请稍后重试")
	}
	defer s.op.Unlock()
	list, closing, err := s.removeClaudeDraft(id, confirmClose, &discard)
	if closing != nil {
		// Closed without the account lock, which the page's reads take; the
		// draft is checked again afterwards.
		if s.closeAccountWindows(s.operationContext(), *closing) != nil {
			return list, draftWindowsOpenError{account: closing.account, open: closing.open}
		}
		list, _, err = s.removeClaudeDraft(id, false, &discard)
	}
	return list, err
}

// removeClaudeDraft removes the draft unless something still uses it.
// closing: with confirmClose, its Desktops that must close first; nothing
// changed then. discard gets the guest directory of a removed draft. The
// caller holds the operation lock.
func (s *Server) removeClaudeDraft(id string, confirmClose bool, discard *string) (claudeAccountList, *accountWindows, error) {
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return list, nil, err
	}
	a := list.find(id)
	if a == nil {
		return list, nil, nil
	}
	if a.Email != "" {
		return list, nil, errors.New("已绑定的账号可以暂停参与分配，不能撤销添加")
	}
	if m.refreshing[id] != nil {
		return list, nil, errors.New("账号状态检查尚未结束，请稍后重试")
	}
	for _, session := range s.terminals.snapshot() {
		if session["claude_account_id"] == id && session["closed"] == false {
			return list, nil, errors.New("请先结束该账号的登录或工作终端，再撤销添加")
		}
	}
	if s.accountDesktopsSupported() && s.vmRunning() {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
		defer cancel()
		// The units of its Desktops, as for 删除账号: the instance ID is not
		// always the account's own (createDesktop on an ID conflict; review
		// L1).
		open, err := s.accountDesktopsRunning(ctx, &list, a)
		if err != nil {
			return list, nil, errors.New("无法确认 Desktop 已关闭，请重新连接环境后再撤销账号")
		}
		if len(open) > 0 {
			if confirmClose {
				return list, &accountWindows{account: *a, desktops: accountDesktopUnits(&list, *a), open: open}, nil
			}
			return list, nil, draftWindowsOpenError{account: *a, open: open}
		}
	}
	if a.DesktopInstanceID != "" {
		delete(list.DesktopLabels, a.DesktopInstanceID)
	}
	guestID, node := a.guestID(), a.ProxyNodeID
	list.Accounts = slices.DeleteFunc(list.Accounts, func(a claudeAccount) bool { return a.ID == id })
	if list.desktopCount() == 0 {
		list.DefaultDesktopRemoved = false
	}
	err = s.saveClaudeAccounts(list)
	if err == nil {
		delete(m.attempted, id)
		*discard = guestID
		if node != "" {
			s.stopAccountNetworkLink(id)
		}
	}
	return list, nil, err
}

// A login that never signed in leaves the private directory the official CLI
// created for it. The guest helper archives the whole directory
// outside the active accounts, and leaves recognizable account data in place.
func (s *Server) discardUnusedClaudeProfile(ctx context.Context, guestID string) {
	if !validClaudeID(guestID) {
		return
	}
	discard := s.claudeAccounts.discardProfile
	if discard == nil {
		if !s.vmRunning() {
			return
		}
		discard = func(ctx context.Context, id string) error {
			_, err := s.guest(ctx, "exec /usr/local/libexec/claude-account discard-login "+id)
			return err
		}
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := discard(ctx, guestID); err != nil {
		diagnostics.Log("warn", "accounts", fmt.Sprintf("discard unused claude login profile failed: %v", err))
	}
}

// Removes a Claude account from Cage's registry and scheduling while preserving
// guest CLI history and files. Refuses while terminals, mobile CLI turns,
// Desktop services, or network namespace processes are still using it.
func (s *Server) deleteClaudeAccount(ctx context.Context, id string) (claudeAccountList, error) {
	if !validClaudeID(id) {
		return claudeAccountList{}, errors.New("未找到待删除的账号")
	}
	// A usage lookup of the account is waited for without the operation
	// lock, so a switch or an install is not held behind this delete. Another
	// operation that has the lock is still refused at once.
	for {
		if done := s.claudeUsageRunning(id); done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				return claudeAccountList{}, errors.New("账号状态检查尚未结束，请稍后重试")
			}
		}
		if !s.op.TryLock() {
			return claudeAccountList{}, errors.New("环境正在处理其他操作，请稍后重试")
		}
		if s.claudeUsageRunning(id) == nil {
			break
		}
		s.op.Unlock()
	}
	defer s.op.Unlock()
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return list, err
	}
	a := list.find(id)
	if a == nil {
		return list, nil
	}
	// A lookup can register only under m.mu; one that did in between is
	// still running.
	if m.usageActive[claudeIdentityHash(a.Email, a.Organization)] != nil {
		return list, errors.New("账号状态检查尚未结束，请稍后重试")
	}
	if m.refreshing[id] != nil {
		return list, errors.New("账号状态检查尚未结束，请稍后重试")
	}
	for _, session := range s.terminals.snapshot() {
		if session["claude_account_id"] == id && session["closed"] == false {
			return list, errors.New("请先结束该账号的登录或工作终端，再删除账号")
		}
	}
	if s.activeAccountRuns()[id] > 0 {
		return list, errors.New("请等待该账号的 CLI 任务结束后再删除账号")
	}
	if s.accountDesktopsSupported() && s.vmRunning() {
		checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		open, err := s.accountDesktopsRunning(checkCtx, &list, a)
		if err != nil {
			return list, errors.New("无法确认 Desktop 已关闭，请重新连接环境后再删除账号")
		}
		if len(open) > 0 {
			// Named are the windows that run: the account's browser, its
			// Desktop, and the default Desktop running as it, its own or the
			// restored one.
			return list, accountWindowsRunningError(*a, open, true)
		}
		if a.ProxyNodeID != "" {
			if err := s.checkAccountNetworkIdle(checkCtx, a.ID, "无法确认账号进程状态，暂未删除账号", "该账号仍有后台进程，请结束后再删除账号"); err != nil {
				return list, err
			}
		}
	}
	removed := *a
	if list.RestoredDefault != nil && list.RestoredDefault.AccountID == id {
		list.RestoredDefault.AccountID = ""
	}
	list.Accounts = slices.DeleteFunc(list.Accounts, func(item claudeAccount) bool { return item.ID == id })
	if removed.Email != "" {
		list.dismissDefault(claudeIdentityHash(removed.Email, removed.Organization))
	}
	if removed.DesktopInstanceID != "" && removed.DesktopInstanceID != "default" {
		delete(list.DesktopLabels, removed.DesktopInstanceID)
		for old, target := range list.DesktopRedirects {
			if old == removed.DesktopInstanceID || target == removed.DesktopInstanceID {
				delete(list.DesktopRedirects, old)
			}
		}
	}
	if list.desktopCount() == 0 {
		list.DefaultDesktopRemoved = false
	}
	err = s.saveClaudeAccounts(list)
	if err == nil {
		delete(m.attempted, id)
		delete(m.notices, id)
		if m.lastPick == id {
			m.lastPick = ""
		}
		for project, pick := range m.recent {
			if pick.id == id {
				delete(m.recent, project)
			}
		}
		if removed.ProxyNodeID != "" {
			s.stopAccountNetworkLink(id)
		}
	}
	return list, err
}

func (s *Server) claudeLoginActive(id string) bool {
	for _, session := range s.terminals.snapshot() {
		if session["kind"] == "claude-login" && session["claude_account_id"] == id && session["closed"] == false {
			return true
		}
	}
	return false
}

// claudeLoginGuest is the login directory of the account's running sign-in,
// empty without one.
func (s *Server) claudeLoginGuest(id string) string {
	s.terminals.mu.Lock()
	defer s.terminals.mu.Unlock()
	for _, t := range s.terminals.sessions {
		t.mu.Lock()
		closed, _ := t.activityLocked()
		kind, account, guest := t.kind, t.claudeAccountID, t.loginGuestID
		t.mu.Unlock()
		if kind == "claude-login" && account == id && !closed && guest != "" {
			return guest
		}
	}
	return ""
}

func (s *Server) recoverClaudePending(ctx context.Context, id string, force bool) error {
	m := &s.claudeAccounts
	m.mu.Lock()
	recent := time.Since(m.attempted[id]) < time.Minute
	m.mu.Unlock()
	if !force && recent {
		return nil
	}
	return s.refreshClaudeAccount(ctx, id)
}

func (s *Server) pollClaudeAccounts(list claudeAccountList) {
	s.pollClaudeAccountsFrom(list, false)
}

// claudePollInterval says whether and how often a poll reads an account.
// The panel keeps its pace for accounts in allocation. In the background,
// an account a misread took out (changed, signed out) is read every couple
// of minutes, a ready one only rarely: launches verify identity themselves.
func claudePollInterval(a claudeAccount, background bool) (time.Duration, bool) {
	switch {
	case a.CodeUnlinked:
		return 0, false
	case a.Status != "ready" && background:
		return claudeBackgroundRecheck, true
	case a.Status != "ready" && !a.Enabled:
		return claudeIdleRecheck, true
	case a.Source == "default" || !a.Enabled:
		return 0, false
	case background:
		return claudeBackgroundReadyRecheck, true
	default:
		return time.Minute, true
	}
}

func (s *Server) pollClaudeAccountsFrom(list claudeAccountList, background bool) {
	s.mu.Lock()
	ready := s.ready && !s.closing
	s.mu.Unlock()
	epoch, unlocked := s.account.access()
	if !unlocked || !ready || (list.PendingLogin == "" && (len(list.Accounts) == 0 || list.Scheduling.ManualUsageOnly && !slices.ContainsFunc(list.Accounts, claudeAccount.browserDraft))) {
		return
	}
	now := time.Now()
	m := &s.claudeAccounts
	m.mu.Lock()
	if m.panelRunning || len(m.usageActive) > 0 || len(m.refreshing) > 0 || m.dataHold {
		m.mu.Unlock()
		return
	}
	// The preference may have changed since the caller read the list: the
	// next check is chosen and claimed from the saved list, under this lock.
	list, err := s.loadClaudeAccounts()
	if err != nil {
		m.mu.Unlock()
		return
	}
	id := ""
	var oldest time.Time
	for _, a := range list.Accounts {
		attempt := m.attempted[a.ID]
		// A sign-in in an account's browser may have finished just before
		// the workbench stopped: a browser not yet bound is read once after
		// a start, never while it signs in, with manual quota checks too
		// (upstream b1b9c671, 0d30e4d6).
		if a.browserDraft() && attempt.IsZero() && !s.claudeLoginActive(a.ID) {
			id = a.ID
			break
		}
		// With manual quota checks only a pending login is still checked.
		if list.Scheduling.ManualUsageOnly {
			continue
		}
		interval, polled := claudePollInterval(a, background)
		if polled && m.usageActive[claudeIdentityHash(a.Email, a.Organization)] == nil && now.Sub(attempt) >= interval && (id == "" || attempt.Before(oldest)) {
			id, oldest = a.ID, attempt
		}
	}
	if pending := list.PendingLogin; pending != "" && !s.claudeLoginActive(pending) {
		at := m.attempted[pending]
		if now.Sub(at) >= time.Minute && (id == "" || at.Before(oldest)) {
			id = pending
		}
	}
	if id == "" {
		m.mu.Unlock()
		return
	}
	guestID := id
	shellLogin := false
	if a := list.find(id); a != nil {
		guestID, shellLogin = a.guestID(), a.Source == "default"
	}
	call := m.claim(id)
	m.mu.Unlock()
	ctx, finish, err := s.beginActivity(epoch)
	if err != nil {
		m.finish(id, call, err)
		return
	}
	go func() {
		defer finish()
		if shellLogin {
			// The shell login is observed, and archived, through its own path.
			_, _, err := s.inspectClaudeDefault(ctx, true)
			m.finish(id, call, err)
			return
		}
		s.runClaudeRefresh(ctx, id, guestID, call, false)
	}()
}

func (m *claudeAccountManager) claim(id string) *claudeRefresh {
	if m.refreshing == nil {
		m.refreshing = make(map[string]*claudeRefresh)
		m.attempted = make(map[string]time.Time)
	}
	m.attempted[id] = time.Now()
	call := &claudeRefresh{done: make(chan struct{})}
	m.refreshing[id] = call
	return call
}

func (m *claudeAccountManager) finish(id string, call *claudeRefresh, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if errors.Is(err, errClaudeAccessLost) {
		delete(m.attempted, id)
	}
	delete(m.refreshing, id)
	call.err = err
	close(call.done)
}

// finishAccountLogin runs when a sign-in from the accounts page or from a
// host command ends. One in an account's browser that failed or was closed
// is not confirmed: the account's credentials may still be the earlier
// login's, and reading them would report a sign-in that did not happen. The
// page shows why the login terminal ended instead (upstream eeda42c2).
func (s *Server) finishAccountLogin(session *terminalSession) {
	session.mu.Lock()
	id, notice := session.claudeAccountID, session.loginNotice
	failed := session.browserInstanceID != "" && (!session.exitOK || session.dismissed)
	session.mu.Unlock()
	if failed {
		m := &s.claudeAccounts
		m.mu.Lock()
		if m.loginAccount == id {
			m.loginNotice = notice
		}
		m.mu.Unlock()
		return
	}
	ctx, cancel := context.WithTimeout(s.lifetimeContext(), 2*claudeAccountProbeTimeout)
	defer cancel()
	_ = s.confirmClaudeLogin(ctx, id)
}

// A poll begun before login completed might have observed the previous
// identity. Wait for it before requesting a post-login observation.
func (s *Server) confirmClaudeLogin(ctx context.Context, id string) error {
	m := &s.claudeAccounts
	err := s.refreshClaude(ctx, id, true)
	if err != nil && !errors.Is(err, errClaudeAccessLost) {
		// Raw registry and process errors may contain private paths or output.
		// The read's own error only picks the reason; the line names this
		// step, and the next step is the card's own button.
		notice := "确认登录失败，原因是读取账号状态失败。解决建议：在账号卡片点「检查状态」。"
		var route *accountRouteError
		var failure *usererror.Failure
		switch {
		case errors.As(err, &failure) && failure.Lead == usererror.LeadOf("确认登录"):
			notice = failure.Error()
		case errors.Is(err, context.DeadlineExceeded):
			notice = "确认登录失败，原因是读取账号状态超时。解决建议：等待环境启动完成后在账号卡片点「检查状态」。"
		case errors.As(err, &route):
			notice = "确认登录失败，原因是账号出口不可用。解决建议：检查账号出口后在账号卡片点「检查状态」。"
		}
		m.mu.Lock()
		if m.loginAccount == "" || m.loginAccount == id {
			m.loginNotice = notice
		}
		m.mu.Unlock()
	}
	return err
}

// Login completion, panel polls, and manual refreshes share one probe per
// account. A cancelled waiter does not cancel another request's probe.
func (s *Server) refreshClaudeAccount(ctx context.Context, id string) error {
	return s.refreshClaude(ctx, id, false)
}

func (s *Server) refreshClaude(ctx context.Context, id string, finished bool) error {
	m := &s.claudeAccounts
	m.mu.Lock()
	var list claudeAccountList
	var err error
	for {
		list, err = s.loadClaudeAccounts()
		if err != nil {
			m.mu.Unlock()
			return err
		}
		if finished {
			// A poll can archive a draft under an existing account while
			// its terminal is exiting. Resolve its current owner each time.
			if id != "" && id == m.recoveredDraft {
				id = m.recoveredOwner
			}
			for _, a := range list.Accounts {
				if id != "" && a.ProfileID == id {
					id = a.ID
					break
				}
			}
		}
		call := m.refreshing[id]
		if call == nil {
			break
		}
		m.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-call.done:
			if !finished {
				return call.err
			}
		}
		m.mu.Lock()
	}
	guestID := id
	if a := list.find(id); a != nil {
		if a.Source == "default" {
			m.mu.Unlock()
			_, _, err = s.inspectClaudeDefault(ctx, true)
			return err
		}
		guestID = a.guestID()
	} else if id == "" || list.PendingLogin != id {
		m.mu.Unlock()
		return errors.New("未找到 Claude 账号")
	}
	call := m.claim(id)
	m.mu.Unlock()
	s.runClaudeRefresh(ctx, id, guestID, call, finished)
	return call.err
}

const claudeAccountProbeTimeout = 20 * time.Second

func (s *Server) runClaudeRefresh(parent context.Context, id, guestID string, call *claudeRefresh, finished bool) {
	m := &s.claudeAccounts
	var err error
	var notice, recoveredOwner string
	defer func() { m.finish(id, call, err) }()
	epoch, unlocked := s.account.access()
	if !unlocked {
		err = errClaudeAccessLost
		return
	}
	ctx, cancel := context.WithTimeout(parent, claudeAccountProbeTimeout)
	stop := context.AfterFunc(epoch, cancel)
	defer func() { stop(); cancel() }()
	reading, probeErr := s.probeClaude(ctx, guestID)
	if epoch.Err() != nil {
		err = errClaudeAccessLost
		return
	}
	if probeErr != nil {
		if errors.Is(probeErr, errAccountRouteFailed) || errors.Is(probeErr, errUnsupportedAccountNetwork) {
			err = probeErr
			return
		}
		diagnostics.Log("warn", "accounts", fmt.Sprintf("probe claude account failed: %v", probeErr))
		var classified *accountProbeError
		if errors.As(probeErr, &classified) {
			err = classified
			return
		}
		err = &accountProbeError{cause: probeErr, exitCode: -1}
		return
	}
	// A ready account leaves allocation only when a second read, a few
	// seconds later, still shows it signed out or as another account.
	if !finished && s.refreshWouldDemote(id, reading) {
		select {
		case <-ctx.Done():
		case <-time.After(claudeChangeConfirmDelay):
		}
		second, secondErr := s.probeClaude(ctx, guestID)
		if secondErr != nil || epoch.Err() != nil || ctx.Err() != nil {
			diagnostics.Log("warn", "accounts", fmt.Sprintf("account %s recheck not completed; state kept", shortAccountID(id)))
			err = errors.New("账号状态未能复核，状态未改，请稍后再检查")
			return
		}
		if s.refreshWouldDemote(id, second) {
			found := "another account"
			if second.email() == "" {
				found = "signed out"
			}
			diagnostics.Log("warn", "accounts", fmt.Sprintf("account %s confirmed by recheck: %s", shortAccountID(id), found))
		} else {
			diagnostics.Log("warn", "accounts", fmt.Sprintf("account %s: first read did not name it, recheck did; state kept", shortAccountID(id)))
		}
		reading = second
	}
	// Runs after the account lock is released; the cleared pending ID is
	// never handed to another login.
	discard := false
	defer func() {
		if discard && err == nil {
			s.discardUnusedClaudeProfile(ctx, guestID)
		}
	}()
	m.mu.Lock()
	defer m.mu.Unlock()
	if epoch.Err() != nil {
		err = errClaudeAccessLost
		return
	}
	if ctx.Err() != nil {
		err = errors.New("账号状态检查已取消")
		return
	}
	list, err := s.loadClaudeAccounts()
	if err == nil {
		if id != "" && id == list.PendingLogin {
			switch {
			case reading.subject() != "":
				if existing := list.bySubject(reading.subject()); existing != nil {
					if existing.Source == "default" || existing.CodeUnlinked {
						existing.CodeUnlinked = false
						// Keep the identity and terminal labels stable while future
						// sessions use this independently authenticated directory.
						existing.Source, existing.ProfileID = "managed", id
						// A login the user just completed takes part in allocation.
						existing.Enabled = true
						err = list.observe(existing.ID, reading, time.Now())
						notice = "已为已有账号绑定独立登录，保留原备注"
					} else {
						// Rebinding ProfileID would strand conversations pinned to
						// the old directory. Recover its missing login in the guest.
						recovered, recoveryErr := s.recoverClaudeLogin(ctx, existing.ID, existing.guestID(), id, reading.subject())
						if epoch.Err() != nil {
							err = errClaudeAccessLost
							return
						}
						if ctx.Err() != nil {
							err = errors.New("账号状态检查已取消")
							return
						}
						if recoveryErr == nil && recovered.subject() == reading.subject() {
							existing.Enabled = true
							err = list.observe(existing.ID, recovered, time.Now())
							recoveredOwner = existing.ID
							notice = "已恢复已有账号的登录，保留原目录和会话"
						} else {
							notice = "此身份已在账号列表中，本次登录未更新原账号。请先等待该账号的 CLI 任务结束，并关闭仍使用它的终端，再从原账号卡片重新登录。"
						}
					}
				} else {
					list.Accounts = append(list.Accounts, claudeAccount{ID: id, Source: "managed", Label: reading.email(), ProxyNodeID: list.PendingProxyNode, ProxyViaID: list.PendingProxyVia, Enabled: true})
					list.undismissDefault(reading.subject())
					err = list.observe(id, reading, time.Now())
					notice = "已保存 Claude 账号，可在创建实例时选择"
				}
				list.PendingLogin, list.PendingProxyNode, list.PendingProxyVia = "", "", ""
			case reading.LoggedIn:
				// Credentials without a confirmed identity: the directory is
				// neither discarded nor given to another login.
				err = usererror.Fail("确认登录", "原因是 Claude Code 已登录，但还没确认是哪个账号，这次登录已保留", "不用重新登录，几分钟内会自动再确认", nil)
			case finished:
				// A new attempt may already be entering this guest profile.
				// Keep its ID unless terminal admission is certainly idle.
				if s.op.TryLock() {
					if !s.claudeLoginActive(id) {
						list.PendingLogin, list.PendingProxyNode, list.PendingProxyVia = "", "", ""
						notice = "本次登录未完成，没有添加账号"
						discard = true
					}
					s.op.Unlock()
				}
				if !discard {
					// A login or shutdown overlapped this check: the next idle
					// read checks the identity again without the poll delay.
					delete(m.attempted, id)
					return
				}
			}
		} else if a := list.find(id); a != nil && (a.BrowserProfile || a.Source == "managed" && a.Email != "" && (finished || a.Status == "changed" || a.Rebind != nil)) {
			// The Code login in an account's own browser binds in place: its
			// directory, Chromium data and route stay (upstream 3fef1ebc).
			// A managed card signed in to another identity from its own
			// card, or already waiting for 更换绑定账号 or changed that
			// way before, stays one card (upstream 1374c0a0): the identity
			// is not archived to a card of its own.
			draft := a.Email == "" || a.CodeUnlinked
			err = list.observe(id, reading, time.Now())
			switch a.Status {
			case "ready":
				a.CodeUnlinked = false
				if a.Label == "" {
					// Named like any other signed-in account.
					a.Label = a.Email
				}
				list.undismissDefault(reading.subject())
				if finished && draft {
					// Like a sign-in from 开始授权, the login the user just
					// completed takes part in allocation.
					a.Enabled = true
					if a.BrowserProfile {
						notice = "账号浏览器已绑定 Claude 账号"
					}
				}
			case "duplicate":
				notice = codeLoginTaken(a).Error()
			case "changed":
				// A verified Code login of another identity waits on the card
				// for 更换绑定账号; until then the card takes no part in
				// allocation. One that another card has says so at once.
				a.CodeUnlinked = false
				if _, previewErr := list.replacement(a, reading); finished && errors.Is(previewErr, errRebindDuplicate) {
					notice = codeLoginTaken(a).Error()
				}
			}
		} else if a := list.find(id); a != nil && reading.subject() != "" && (a.CodeUnlinked || a.Email != "" && claudeIdentityHash(a.Email, a.Organization) != reading.subject()) {
			_, err = s.archiveCodeReading(ctx, &list, guestID, reading)
			if err == nil {
				if m.loginAccount == "" || m.loginAccount == id {
					m.loginNotice = "已按 Claude 确认的身份归档"
				}
			}
			return
		} else {
			err = list.observe(id, reading, time.Now())
		}
	}
	if err == nil {
		if finished && notice == "" && reading.subject() == "" {
			notice = "本次登录未完成。"
		}
		err = s.saveClaudeAccounts(list)
		if err == nil && recoveredOwner != "" {
			m.recoveredDraft, m.recoveredOwner = id, recoveredOwner
		}
		if err == nil && notice != "" && (m.loginAccount == "" || m.loginAccount == id || (m.loginAccount == m.recoveredDraft && m.recoveredOwner == id)) {
			m.loginNotice = notice
		}
	}
	if err == nil && finished && reading.subject() != "" {
		s.ferryNoteSignIn(reading)
	}
}

func (s *Server) recoverClaudeLogin(ctx context.Context, accountID, target, source, subject string) (claudeGuestSnapshot, error) {
	// Refresh holds the account lock. TryLock preserves terminal admission's
	// op -> account lock order and keeps the original login exclusion in force.
	if !s.op.TryLock() {
		return claudeGuestSnapshot{}, errTerminalBusy
	}
	defer s.op.Unlock()
	if s.activeAccountRuns()[accountID] > 0 {
		return claudeGuestSnapshot{}, errors.New("请先结束该账号正在执行的 CLI 任务，再重新登录")
	}
	if login, err := s.terminals.existingClaudeLogin(accountID, true); err != nil {
		return claudeGuestSnapshot{}, err
	} else if login != nil {
		return claudeGuestSnapshot{}, errors.New("请先完成原账号的登录")
	}
	if recover := s.claudeAccounts.recoverLogin; recover != nil {
		return recover(ctx, target, source, subject)
	}
	if !validClaudeID(target) || !validClaudeID(source) || len(subject) != 64 || strings.Trim(subject, "0123456789abcdef") != "" {
		return claudeGuestSnapshot{}, errors.New("Claude 登录恢复参数无效")
	}
	return s.readClaudeGuestReport(ctx, target, "exec /usr/local/libexec/claude-account recover-login "+target+" "+source+" "+subject)
}

// refreshWouldDemote reports whether observing this reading would take a
// ready account out of allocation (signed out, or another account).
func (s *Server) refreshWouldDemote(id string, reading claudeGuestSnapshot) bool {
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return false
	}
	a := list.find(id)
	if a == nil || a.Status != "ready" || a.Email == "" {
		return false
	}
	email := reading.email()
	return email == "" || !strings.EqualFold(a.Email, email) || a.Organization != strings.TrimSpace(reading.Organization)
}

const (
	claudeBackgroundRecheck      = 2 * time.Minute
	claudeIdleRecheck            = 5 * time.Minute
	claudeBackgroundReadyRecheck = 10 * time.Minute
)

// recheckClaudeAccounts runs one background account poll; the panel keeps
// polling on its own requests.
func (s *Server) recheckClaudeAccounts() {
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	m.mu.Unlock()
	if err == nil {
		s.pollClaudeAccountsFrom(list, true)
	}
}
