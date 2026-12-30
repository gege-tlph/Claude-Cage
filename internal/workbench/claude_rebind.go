package workbench

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// claudeRebindHistory records the confirmed in-place changes of a card's Code
// login (更换绑定账号, upstream 1374c0a0): the identities the card had before,
// whose saved conversations in the one guest directory GuestID the card's
// current login continues (resumeSelection).
//
// Desktop: the import of the card's Desktop's local Code sessions chosen with
// the last change, until it ran (upstream d9349f03). Imported: how many it
// added, and ImportedGeneration the Desktop window that listed its sessions
// before them.
type claudeRebindHistory struct {
	Desktop            *desktopHistoryImport `json:"desktop,omitempty"`
	Imported           int                   `json:"imported,omitempty"`
	ImportedGeneration int                   `json:"imported_generation,omitempty"`
	GuestID            string                `json:"guest_id"`
	Subjects           []string              `json:"subjects"`
}

// desktopHistoryImport moves the local session index of Desktop Instance from
// the identity From (of organization Organization) to To. It runs when that
// Desktop is signed in to To; Failure is why the last run did not, and a
// failed one runs again after the Desktop's login changes.
type desktopHistoryImport struct {
	Instance     string `json:"instance"`
	From         string `json:"from"`
	Organization string `json:"organization"`
	To           string `json:"to"`
	Failed       bool   `json:"failed,omitempty"`
	Failure      string `json:"failure,omitempty"`
}

// Why an import did not run (desktopHistoryImport.Failure).
const (
	desktopImportLogin   = "login"   // a login changed while it ran
	desktopImportOwner   = "owner"   // the earlier Desktop login is not known
	desktopImportUnknown = "unknown" // anything else
)

func (h *claudeRebindHistory) clearDesktop() {
	h.Desktop, h.Imported, h.ImportedGeneration = nil, 0, 0
}

// claudeReplacement previews an in-place change. It is never saved: Identity
// ties a confirmation to the card, its directory and both identities, so a
// second window cannot confirm a change it did not see.
type claudeReplacement struct {
	ID           string `json:"id"`
	Identity     string `json:"identity"`
	Email        string `json:"email"`
	Organization string `json:"organization"`
	Plan         string `json:"plan,omitempty"`
}

// rebindLockWait bounds the wait for the operation lock and for a status
// check of the account that is running.
const rebindLockWait = 30 * time.Second

// Failures of 更换绑定账号, in three parts.
const rebindAction = "更换绑定账号"

var (
	errRebindChanged   = usererror.Fail(rebindAction, "原因是账号卡片的登录在确认前又变了", "在账号卡片点「更换绑定账号」重新确认", nil)
	errRebindDuplicate = usererror.Fail(rebindAction, "原因是新登录的账号已属于另一张账号卡片", "在账号浏览器中登录另一个账号后重新授权 Code", nil)
	errRebindInUse     = usererror.Fail(rebindAction, "原因是此账号还有终端或登录在运行", "关闭此账号的终端后重试", nil)
	errRebindBusy      = usererror.Fail(rebindAction, "原因是另一个操作仍在进行", "等它结束后重试", nil)
)

// errCodeLoginTaken: a card's Code login, from a sign-in outside an account
// browser, is another card's identity.
var errCodeLoginTaken = usererror.Fail("授权 Code", "原因是登录身份已属于另一张账号卡片", "用另一个账号重新授权 Code", nil)

func codeLoginTaken(a *claudeAccount) error {
	if a.BrowserProfile {
		return errAccountBrowserTaken
	}
	return errCodeLoginTaken
}

// replacement previews the change of a managed card whose directory is
// signed in to another identity (status changed) to that identity, unless
// another card has it.
func (list claudeAccountList) replacement(a *claudeAccount, reading claudeGuestSnapshot) (*claudeReplacement, error) {
	old, next := a.subject(), reading.subject()
	if a.Source != "managed" || a.Status != "changed" || old == "" || next == "" || old == next || a.Organization != "" && strings.TrimSpace(reading.Organization) == "" {
		return nil, errRebindChanged
	}
	if list.bySubject(next) != nil {
		return nil, errRebindDuplicate
	}
	token := sha256.Sum256([]byte(strings.Join([]string{a.ID, a.guestID(), a.DesktopInstanceID, old, next}, "\n")))
	return &claudeReplacement{a.ID, fmt.Sprintf("%x", token), reading.email(), strings.TrimSpace(reading.Organization), reading.Plan}, nil
}

// rebindClaudeAccount previews (preview_rebind) or confirms (rebind) the
// in-place change of a card's Code login. The card keeps its number, note,
// command name, browser, Desktop, route and scheduling, and takes the
// identity its directory is signed in to. A confirmation holds the account's
// route switch (beginAccountRouteSwitch: the operation lock, and no usage
// lookup of the old identity runs or starts), waits for a status check of the
// account that is running, and needs no terminal, sign-in or CLI task of the
// account.
func (s *Server) rebindClaudeAccount(parent context.Context, input claudeAccountInput) (*claudeReplacement, error) {
	epoch, ok := s.account.access()
	if !ok {
		return nil, errClaudeAccessLost
	}
	base, cancelBase := context.WithCancel(parent)
	stop := context.AfterFunc(epoch, cancelBase)
	defer func() { stop(); cancelBase() }()
	first, err := s.accountForRoute(input.ID)
	if err != nil || first.Source != "managed" || first.Status != "changed" || first.subject() == "" {
		return nil, errRebindChanged
	}
	// The official CLI reads the login with no lock held.
	probeCtx, cancelProbe := context.WithTimeout(base, claudeAccountProbeTimeout)
	reading, err := s.probeClaude(probeCtx, first.guestID())
	cancelProbe()
	if epoch.Err() != nil {
		return nil, errClaudeAccessLost
	}
	if err != nil {
		// A read the probe classified keeps its reason; route failures say theirs.
		var probe *accountProbeError
		if errors.As(err, &probe) || errors.Is(err, errAccountRouteFailed) || errors.Is(err, errUnsupportedAccountNetwork) {
			return nil, err
		}
		return nil, &accountProbeError{cause: err, exitCode: -1}
	}
	m := &s.claudeAccounts
	same := func(a *claudeAccount) bool {
		return a != nil && a.guestID() == first.guestID() && a.subject() == first.subject()
	}
	if input.Action == "preview_rebind" {
		m.mu.Lock()
		defer m.mu.Unlock()
		list, err := s.loadClaudeAccounts()
		if err != nil {
			return nil, err
		}
		a := list.find(input.ID)
		if !same(a) {
			return nil, errRebindChanged
		}
		return list.replacement(a, reading)
	}
	lockCtx, cancelLock := context.WithTimeout(base, rebindLockWait)
	defer cancelLock()
	end, err := s.beginAccountRouteSwitch(lockCtx, input.ID)
	if err != nil {
		if epoch.Err() != nil {
			return nil, errClaudeAccessLost
		}
		return nil, errRebindBusy
	}
	defer end()
	// A status check of the account that is running saves the list it read:
	// it ends first.
	m.mu.Lock()
	for call := m.refreshing[input.ID]; call != nil; call = m.refreshing[input.ID] {
		m.mu.Unlock()
		select {
		case <-call.done:
		case <-lockCtx.Done():
			if epoch.Err() != nil {
				return nil, errClaudeAccessLost
			}
			return nil, errRebindBusy
		}
		m.mu.Lock()
	}
	defer m.mu.Unlock()
	ctx, cancel := context.WithTimeout(base, claudeAccountProbeTimeout)
	defer cancel()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return nil, err
	}
	a := list.find(input.ID)
	if !same(a) {
		return nil, errRebindChanged
	}
	preview, err := list.replacement(a, reading)
	if err != nil {
		return nil, err
	}
	if preview.Identity != input.Identity {
		return nil, errRebindChanged
	}
	selection := claudeSelection{ID: a.ID, GuestID: a.guestID()}
	if err := s.checkCLIAccountUse(selection, true); err != nil {
		return nil, err
	}
	if login, err := s.terminals.existingProfileLogin(selection, true); login != nil || err != nil || s.activeAccountRuns()[a.ID] > 0 {
		return nil, errRebindInUse
	}
	// The login is read again inside the directory while admission is held;
	// other services' grants leave the active credentials (rebind-login).
	expected := reading.subject()
	var confirmed claudeGuestSnapshot
	if m.rebindLogin != nil {
		confirmed, err = m.rebindLogin(ctx, a.guestID(), expected)
	} else {
		confirmed, err = s.readClaudeGuestReport(ctx, a.guestID(), "exec /usr/local/libexec/claude-account rebind-login "+a.guestID()+" "+expected)
	}
	if epoch.Err() != nil {
		return nil, errClaudeAccessLost
	}
	if err != nil {
		var probe *accountProbeError
		if errors.As(err, &probe) {
			return nil, err
		}
		return nil, usererror.Unrecognized(rebindAction, lastErrorLine(err.Error()), "在账号卡片点「检查状态」后重试", err)
	}
	if confirmed.subject() != expected {
		return nil, errRebindChanged
	}
	old := a.subject()
	if a.Rebind == nil || a.Rebind.GuestID != a.guestID() {
		a.Rebind = &claudeRebindHistory{GuestID: a.guestID()}
	}
	if !slices.Contains(a.Rebind.Subjects, old) {
		a.Rebind.Subjects = append(a.Rebind.Subjects, old)
	}
	// A change without the import, or a later one, drops the earlier import.
	a.Rebind.clearDesktop()
	if input.ImportDesktopHistory && validDesktopInstance(a.DesktopInstanceID) && a.Organization != "" {
		a.Rebind.Desktop = &desktopHistoryImport{Instance: a.DesktopInstanceID, From: old, Organization: a.Organization, To: expected}
	}
	if strings.EqualFold(a.Label, a.Email) {
		a.Label = preview.Email
	}
	desktop := &claudeDesktopLogin{Email: a.Email, Organization: a.Organization, Plan: a.Plan}
	a.Email, a.Organization, a.CodeUnlinked = preview.Email, preview.Organization, false
	// The old identity's quota is not the new one's.
	a.Quota, a.UsageStatus, a.UsageReason, a.UsageCheckedAt = nil, "", "", 0
	// The Desktop stays signed in to the old identity until it signs in again.
	if a.DesktopStatus == "ready" {
		a.setDesktop("identity_conflict", "", desktop)
	}
	if err := list.observe(a.ID, confirmed, time.Now()); err != nil {
		return nil, err
	}
	list.undismissDefault(expected)
	if ctx.Err() != nil || epoch.Err() != nil {
		return nil, errClaudeAccessLost
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		return nil, err
	}
	if m.loginAccount == a.ID || m.loginAccount == "" {
		m.loginNotice = ""
	}
	return preview, nil
}

// resumeSelection maps a saved conversation of a card to the card's current
// login, only across confirmed in-place changes in the same directory. A
// launch in flight, another directory or an ordinary change of login never
// gains this; the official CLI still checks the new subject at launch.
func (list claudeAccountList) resumeSelection(saved claudeSelection) claudeSelection {
	a := list.find(saved.ID)
	if a == nil || a.Rebind == nil || a.Source != "managed" || a.guestID() != saved.GuestID || a.Rebind.GuestID != saved.GuestID {
		return saved
	}
	if a.Status == "ready" && !a.CodeUnlinked && validClaudeSubject(saved.Subject) && slices.Contains(a.Rebind.Subjects, saved.Subject) {
		saved.Subject = a.subject()
	}
	return saved
}

// desktopImportRun is an import due on a Desktop, taken from the saved list.
type desktopImportRun struct {
	AccountID, GuestID string
	Task               desktopHistoryImport
}

// desktopImportDue is the import of the account a, due now that its Desktop
// instance is observed: only on that Desktop, signed in to the identity the
// card was changed to, the card signed in to it too. A failed one runs again
// only after the Desktop's login changed. The guest checks the live Desktop
// and Code logins again before it writes.
func desktopImportDue(a *claudeAccount, instance string, observation desktopObservation, loginChanged bool) *desktopImportRun {
	login := observation.Identity
	if a == nil || a.Rebind == nil || a.Rebind.Desktop == nil || a.Rebind.GuestID != a.guestID() ||
		a.DesktopInstanceID != instance || !validDesktopInstance(instance) || observation.BrowserOnly ||
		a.Status != "ready" || a.DesktopStatus != "ready" || login == nil || !login.LoggedIn {
		return nil
	}
	task := *a.Rebind.Desktop
	if task.Instance != instance || login.subject() != task.To || a.subject() != task.To || !slices.Contains(a.Rebind.Subjects, task.From) || task.Failed && !loginChanged {
		return nil
	}
	return &desktopImportRun{AccountID: a.ID, GuestID: a.guestID(), Task: task}
}

// importDesktopHistory runs an import with no lock held, then records how it
// ended, unless the card's import changed meanwhile.
func (s *Server) importDesktopHistory(ctx context.Context, run desktopImportRun, generation int) error {
	task := run.Task
	cmd := "exec /usr/bin/python3 -I -c " + shellescape.Quote(cage.DesktopHistoryScript())
	for _, arg := range []string{task.Instance, run.GuestID, task.From, task.Organization, task.To} {
		cmd += " " + shellescape.Quote(arg)
	}
	data, stderr, err := s.guestControlWithStderr(ctx, cmd)
	count, parseErr := strconv.Atoi(strings.TrimSpace(string(data)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, loadErr := s.loadClaudeAccounts()
	if loadErr != nil {
		return loadErr
	}
	a := list.find(run.AccountID)
	if a == nil || a.Rebind == nil || a.Rebind.Desktop == nil || a.guestID() != run.GuestID ||
		a.Rebind.Desktop.Instance != task.Instance || a.Rebind.Desktop.From != task.From || a.Rebind.Desktop.To != task.To {
		return nil
	}
	if err != nil || parseErr != nil || count < 0 {
		diagnostics.Log("warn", "accounts", fmt.Sprintf("desktop history import failed: err=%v stderr=%q", err, sanitizeAccountNetworkStderr(stderr)))
		a.Rebind.Desktop.Failed, a.Rebind.Desktop.Failure = true, desktopImportReason(stderr)
	} else {
		a.Rebind.Imported, a.Rebind.Desktop = count, nil
		a.Rebind.ImportedGeneration = generation
	}
	return s.saveClaudeAccounts(list)
}

// desktopImportReason reads why desktop-history.py stopped.
func desktopImportReason(stderr string) string {
	switch {
	case strings.Contains(stderr, "Login changed") || strings.Contains(stderr, "Desktop account changed"):
		return desktopImportLogin
	case strings.Contains(stderr, "Cannot identify the previous Desktop login") || strings.Contains(stderr, "Invalid previous account"):
		return desktopImportOwner
	}
	return desktopImportUnknown
}

func (a *claudeAccount) needsHistoryReload(v desktopObservation) bool {
	return a.Rebind != nil && a.Rebind.Imported > 0 && a.Rebind.ImportedGeneration == v.Generation &&
		v.Running && !v.BrowserOnly && v.Identity != nil && v.Identity.LoggedIn && v.Identity.subject() == a.subject()
}

// reopenImportedDesktop restarts the Desktop window that listed its local
// sessions before an import added more, and only that window: one restarted,
// signed out or changed again since is left alone.
func (s *Server) reopenImportedDesktop(w http.ResponseWriter, r *http.Request) {
	var input struct {
		ID         string `json:"id"`
		AccountID  string `json:"account_id"`
		Generation int    `json:"generation"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if !validDesktopInstance(input.ID) || !validClaudeID(input.AccountID) || input.Generation <= 0 {
		http.Error(w, errDesktopReopenChanged.Error(), http.StatusConflict)
		return
	}
	s.launchRequest(w, r, "desktop-instance-reopen", func() error {
		ctx := s.operationContext()
		s.claudeAccounts.mu.Lock()
		list, err := s.loadClaudeAccounts()
		s.claudeAccounts.mu.Unlock()
		if err != nil {
			return err
		}
		a := list.desktopOwner(input.ID)
		if a == nil || a.ID != input.AccountID {
			return errDesktopReopenChanged
		}
		observed, err := s.inspectDesktops(ctx)
		if err != nil {
			return err
		}
		v := observed[input.ID]
		if input.Generation != v.Generation || !a.needsHistoryReload(v) {
			return errDesktopReopenChanged
		}
		if err := s.stopDesktopInstance(ctx, input.ID); err != nil {
			return err
		}
		return s.startBoundDesktop(ctx, input.ID, *a)
	})
}

var errDesktopReopenChanged = usererror.Fail("重新打开 Desktop", "原因是这个 Desktop 窗口已重新打开过或换了登录", "打开 Desktop 查看导入的会话", nil)
