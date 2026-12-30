package workbench

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
)

//go:embed desktop-inspection.py
var desktopInspection string

type desktopObservation struct {
	Generation  int                  `json:"generation,omitempty"`
	Running     bool                 `json:"running"`
	Identity    *claudeGuestSnapshot `json:"identity"`
	BrowserOnly bool                 `json:"browser_only,omitempty"`
	// BrowserRunning: a window of the account's own browser is open.
	BrowserRunning bool          `json:"browser_running,omitempty"`
	Crash          *desktopCrash `json:"crash,omitempty"`
}

// desktopCrash is how a numbered Desktop or an account's browser that had
// opened ended by itself, until its next start. The fields are those of
// desktopAppState; Browser: it ran the account's browser alone.
type desktopCrash struct {
	FailureID     string `json:"failure_id"`
	FailureReason string `json:"failure_reason"`
	FailureStatus int    `json:"failure_status,omitempty"`
	MemoryMiB     int    `json:"memory_mib,omitempty"`
	Browser       bool   `json:"browser,omitempty"`
}

func validDesktopInstance(id string) bool { return id == "default" || validClaudeID(id) }

func (list claudeAccountList) validateDesktopBindings() error {
	used := map[string]bool{}
	if list.PendingDesktop != "" {
		if !validClaudeID(list.PendingDesktop) {
			return errors.New("待登录 Desktop 记录无效")
		}
		used[list.PendingDesktop] = true
	}
	if id := list.TerminalBrowser; id != "" {
		if used[id] || !validClaudeID(id) || list.find(id) != nil {
			return errors.New("普通终端浏览器记录无效")
		}
		used[id] = true
	}
	for _, a := range list.Accounts {
		// A browser shares the display of its account's numbered Desktop, or
		// has one no other account or Desktop uses.
		if id := a.BrowserInstanceID; id != "" && id != a.DesktopInstanceID {
			if used[id] || !validClaudeID(id) {
				return errors.New("多个账号引用了同一个浏览器或实例标识无效")
			}
			used[id] = true
		}
		if id := a.DesktopInstanceID; id != "" {
			if used[id] || !validDesktopInstance(id) {
				return errors.New("多个账号引用了同一个 Desktop 或实例标识无效")
			}
			used[id] = true
		}
	}
	for id, target := range list.DesktopRedirects {
		if !validDesktopInstance(id) || !validDesktopInstance(target) || id == target || used[id] {
			return errors.New("Desktop 实例归属记录无效")
		}
	}
	for id, label := range list.DesktopLabels {
		if !validDesktopInstance(id) || strings.TrimSpace(label) != label || !validDesktopLabel(label) {
			return errors.New("Desktop 名称记录无效")
		}
	}
	if d := list.RestoredDefault; d != nil && (!list.hasDefaultDesktop() || used["default"] || (d.AccountID != "" && list.find(d.AccountID) == nil)) {
		return errors.New("已恢复的默认 Desktop 记录无效")
	}
	if list.DefaultDesktopRemoved {
		if used["default"] || list.DesktopLabels["default"] != "" || list.DesktopRedirects["default"] != "" {
			return errors.New("已删除的默认 Desktop 记录无效")
		}
	}
	return nil
}

func (list *claudeAccountList) hasDefaultDesktop() bool {
	return !list.DefaultDesktopRemoved && list.DesktopRedirects["default"] == ""
}

// A record that cannot be read leaves the decision to the start job, which
// reports the read error itself.
func (s *Server) hasDefaultDesktop() bool {
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	m.mu.Unlock()
	return err != nil || list.hasDefaultDesktop()
}

func (list *claudeAccountList) hasDesktop(id string) bool {
	if id == "default" {
		return list.hasDefaultDesktop()
	}
	return validClaudeID(id) && (list.desktopOwner(id) != nil || list.PendingDesktop == id)
}

func (list *claudeAccountList) desktopCount() int {
	count := 0
	if list.hasDefaultDesktop() {
		count++
	}
	for _, a := range list.Accounts {
		if a.DesktopInstanceID != "" && a.DesktopInstanceID != "default" {
			count++
		}
	}
	if list.PendingDesktop != "" {
		count++
	}
	return count
}

func (list *claudeAccountList) desktopOwner(id string) *claudeAccount {
	for i := range list.Accounts {
		if list.Accounts[i].DesktopInstanceID == id {
			return &list.Accounts[i]
		}
	}
	return nil
}

// displayOwner is the account a display belongs to: by its Desktop, or by its
// browser when the account has no Desktop there (upstream b1b9c671).
func (list *claudeAccountList) displayOwner(id string) *claudeAccount {
	if owner := list.desktopOwner(id); owner != nil {
		return owner
	}
	for i := range list.Accounts {
		if list.Accounts[i].BrowserInstanceID == id {
			return &list.Accounts[i]
		}
	}
	return nil
}

func (list *claudeAccountList) desktopEntry(id string) desktopEntry {
	var entry desktopEntry
	if id != "" && id == list.TerminalBrowser {
		// Under the 普通终端账号 card's name once there is one.
		a := list.terminalAccount()
		entry = desktopEntry{ID: id, AccountID: a.ID, Number: a.Number, Label: a.Label,
			BrowserProfile: true, BrowserStandalone: true, TerminalBrowser: true, AccountBound: a.Email != ""}
		if a.ID == "" {
			entry.Label = "普通终端"
		}
		return entry
	}
	if a := list.displayOwner(id); a != nil {
		// The default Desktop's display never runs the account's browser.
		entry = desktopEntry{ID: id, AccountID: a.ID, Number: a.Number, Label: a.Label, Dedicated: a.DesktopDedicatedNetwork || a.ProxyNodeID != "",
			BrowserProfile: a.BrowserProfile && id != "default", BrowserStandalone: a.BrowserInstanceID == id && a.DesktopInstanceID != id,
			AccountBound: a.Email != "", ProxyNodeID: a.ProxyNodeID, ProxyViaID: a.ProxyViaID}
	} else {
		label := "待登录 Desktop"
		if id == "default" {
			label = "默认 Desktop"
		}
		entry = desktopEntry{ID: id, Label: label}
	}
	// One given before the account has a Desktop there does not name the
	// browser that is on the display meanwhile.
	if custom := list.DesktopLabels[id]; custom != "" && !entry.BrowserStandalone {
		entry.Label = custom
	}
	return entry
}

func (list *claudeAccountList) renameDesktop(id, raw string) (desktopEntry, error) {
	if validDesktopLabel(strings.TrimSpace(raw)) && (!validDesktopInstance(id) || list.DesktopRedirects[id] != "" || !list.hasDesktop(id)) {
		return desktopEntry{}, os.ErrNotExist
	}
	return list.labelDesktop(id, raw)
}

// labelDesktop names the Desktop on a display, also before there is one.
func (list *claudeAccountList) labelDesktop(id, raw string) (desktopEntry, error) {
	label := strings.TrimSpace(raw)
	if !validDesktopLabel(label) {
		return desktopEntry{}, errors.New("Desktop 名称需要 1 至 100 个字符，不能含控制字符")
	}
	if list.DesktopLabels == nil {
		list.DesktopLabels = map[string]string{}
	}
	list.DesktopLabels[id] = label
	return list.desktopEntry(id), nil
}

func (list *claudeAccountList) deleteDesktop(id string) bool {
	if !list.hasDesktop(id) || list.desktopCount() <= 1 {
		return false
	}
	// Its sessions' import goes with it.
	if a := list.desktopOwner(id); a != nil && a.Rebind != nil {
		a.Rebind.clearDesktop()
	}
	if id == "default" {
		list.DefaultDesktopRemoved = true
		list.RestoredDefault = nil
		if owner := list.desktopOwner("default"); owner != nil {
			owner.DesktopInstanceID = ""
			owner.setDesktop("", "", nil)
		}
		delete(list.DesktopLabels, "default")
		for old, target := range list.DesktopRedirects {
			if old == "default" || target == "default" {
				delete(list.DesktopRedirects, old)
			}
		}
		return true
	}
	if list.PendingDesktop == id {
		list.PendingDesktop = ""
	}
	// The account keeps its browser, its sign-ins and site data on this
	// display (linux-account-desktop.sh deletes the Desktop's data only).
	if owner := list.desktopOwner(id); owner != nil {
		owner.DesktopInstanceID = ""
		owner.setDesktop("", "", nil)
		if owner.BrowserProfile {
			owner.BrowserInstanceID = id
		}
	}
	if list.DesktopRedirects["default"] == id {
		list.DefaultDesktopRemoved = true
	}
	delete(list.DesktopLabels, id)
	for old, target := range list.DesktopRedirects {
		if old == id || target == id {
			delete(list.DesktopRedirects, old)
		}
	}
	return true
}

func (list *claudeAccountList) createDesktop(account string) (desktopEntry, error) {
	if account == "" {
		if list.PendingDesktop == "" {
			list.PendingDesktop = randomToken()[:24]
		}
		return list.desktopEntry(list.PendingDesktop), nil
	}
	a := list.find(account)
	if a == nil {
		return desktopEntry{}, errors.New("未找到所属账号")
	}
	if a.DesktopInstanceID == "" {
		id := a.ID
		// The account's browser and its Desktop share one display.
		if a.BrowserInstanceID != "" {
			id = a.BrowserInstanceID
		} else if list.displayOwner(id) != nil || list.DesktopRedirects[id] != "" || id == list.PendingDesktop {
			id = randomToken()[:24]
		}
		a.DesktopInstanceID = id
	}
	return list.desktopEntry(a.DesktopInstanceID), nil
}

// restoreDefaultDesktop brings back a default Desktop that was deleted or
// merged into an account's Desktop (upstream 5f976a4e), for paired phones,
// which open the default display only. Only the local window may: the old
// app data in the environment is archived, not deleted. An account's own
// Desktop stays as it is.
func (s *Server) restoreDefaultDesktop(w http.ResponseWriter, r *http.Request) {
	// Only the window on this computer: the cage agent channel carries the
	// same trusted cookie (review S2, 2026-12-03).
	if !s.approvalFromWindow(r) {
		http.Error(w, "恢复默认 Desktop 失败，原因是请求不是来自本机的 Cage lite 窗口。解决建议：在电脑上的 Cage lite 窗口里恢复。", http.StatusForbidden)
		return
	}
	var input struct {
		Confirm bool `json:"confirm"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if !input.Confirm {
		http.Error(w, "恢复默认 Desktop 失败，原因是还没有确认。解决建议：重新操作，并在提示中确认。", http.StatusBadRequest)
		return
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "此环境尚未支持独立 Desktop", http.StatusNotImplemented)
		return
	}
	if !s.vmRunning() {
		http.Error(w, "恢复默认 Desktop 失败，原因是环境没有运行。解决建议：启动环境后重试。", http.StatusConflict)
		return
	}
	if !s.op.TryLock() {
		http.Error(w, "恢复默认 Desktop 失败，原因是另一个操作仍在进行。解决建议：等它结束后重试。", http.StatusConflict)
		return
	}
	defer s.op.Unlock()
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	m.mu.Unlock()
	if err != nil {
		requestError(w, err)
		return
	}
	// Already back: a repeated request archives nothing again.
	if list.hasDefaultDesktop() {
		jsonReply(w, list.desktopEntry("default"))
		return
	}
	// The guest script may take up to 100 seconds. The account list stays
	// readable meanwhile, as in deleteAccountDesktop (review S3); s.op keeps
	// every other Desktop operation out.
	if err := s.changeAccountDesktop(s.operationContext(), "default", claudeAccount{}, "restore-default"); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	// Read again: what changed while the script ran is kept.
	m.mu.Lock()
	list, err = s.loadClaudeAccounts()
	if err == nil && !list.hasDefaultDesktop() {
		list.DefaultDesktopRemoved = false
		list.RestoredDefault = &restoredDefaultDesktop{}
		delete(list.DesktopRedirects, "default")
		err = s.saveClaudeAccounts(list)
	}
	m.mu.Unlock()
	if err != nil {
		requestError(w, err)
		return
	}
	s.desktopStatus.invalidate()
	jsonReply(w, list.desktopEntry("default"))
}

func (s *Server) newAccountDesktop(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AccountID string `json:"account_id"`
	}
	if !readJSON(w, r, &input) {
		return
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "此环境尚未支持独立 Desktop", 501)
		return
	}
	// Polling, not a blocking Lock() (op_shared.go). A client that has gone
	// gets no reply, and nothing is created.
	if s.waitOpLock(r.Context(), false) != nil {
		return
	}
	defer s.op.Unlock()
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		requestError(w, err)
		return
	}
	entry, err := list.createDesktop(input.AccountID)
	if err == nil {
		err = s.saveClaudeAccounts(list)
	}
	if err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, entry)
}

func (s *Server) updateAccountDesktopMetadata(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validDesktopInstance(id) {
		http.NotFound(w, r)
		return
	}
	var input struct {
		Label *string `json:"label"`
	}
	migrating, browser := s.fromTransfer(r), false
	if migrating {
		// The migration plugin sends the names of an account's browser and of
		// its Desktop apart.
		var named struct {
			Label   *string `json:"label"`
			Browser bool    `json:"browser"`
		}
		if !readJSON(w, r, &named) {
			return
		}
		input.Label, browser = named.Label, named.Browser
	} else if !readJSON(w, r, &input) {
		return
	}
	if input.Label == nil {
		http.Error(w, "请填写 Desktop 名称", http.StatusBadRequest)
		return
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "此环境尚未支持独立 Desktop", http.StatusNotImplemented)
		return
	}
	if !s.op.TryLock() {
		http.Error(w, "另一个操作仍在进行，请稍候", http.StatusConflict)
		return
	}
	defer s.op.Unlock()
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	list, err := s.loadClaudeAccounts()
	if err != nil {
		requestError(w, err)
		return
	}
	if browser {
		// A browser has no name but the account's, which the user chose.
		jsonReply(w, list.desktopEntry(id))
		return
	}
	rename := list.renameDesktop
	if a := list.displayOwner(id); migrating && a != nil && a.BrowserInstanceID == id {
		rename = list.labelDesktop // its Desktop will open on this display
	}
	entry, err := rename(id, *input.Label)
	if errors.Is(err, os.ErrNotExist) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		requestError(w, err)
		return
	}
	jsonReply(w, entry)
}

func (s *Server) deleteAccountDesktop(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validDesktopInstance(id) {
		http.NotFound(w, r)
		return
	}
	if !s.accountDesktopsSupported() {
		http.Error(w, "此环境尚未支持独立 Desktop", http.StatusNotImplemented)
		return
	}
	if !s.vmRunning() {
		http.Error(w, "请先启动环境", http.StatusConflict)
		return
	}
	if !s.op.TryLock() {
		http.Error(w, "另一个操作仍在进行，请稍候", http.StatusConflict)
		return
	}
	defer s.op.Unlock()
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	exists := err == nil && list.hasDesktop(id)
	// A display named as the account's browser is deleted as persistent
	// (desktopProfile): the browser's Chromium data and keyring stay, also
	// while that browser is off there (BrowserProfile false), as for the
	// default login without an exit.
	var owner claudeAccount
	if a := list.desktopOwner(id); a != nil && a.BrowserInstanceID == id {
		owner = *a
	}
	// The browser stops with the Desktop: a sign-in running in it would lose
	// its page. A browser that is off there serves no sign-in.
	signingIn := owner.BrowserProfile && s.claudeLoginActive(owner.ID)
	remaining := 0
	if err == nil {
		remaining = list.desktopCount()
	}
	m.mu.Unlock()
	if err != nil {
		requestError(w, err)
		return
	}
	if !exists {
		http.NotFound(w, r)
		return
	}
	if signingIn {
		http.Error(w, errAccountBrowserDeleteLogin.Error(), http.StatusConflict)
		return
	}
	if remaining <= 1 {
		http.Error(w, "至少保留一个 Desktop 实例，不能删除最后一个", http.StatusBadRequest)
		return
	}
	if err := s.changeAccountDesktop(s.operationContext(), id, owner, "delete"); err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	m.mu.Lock()
	list, err = s.loadClaudeAccounts()
	deleted := false
	if err == nil {
		deleted = list.deleteDesktop(id)
		if deleted {
			err = s.saveClaudeAccounts(list)
		}
	}
	m.mu.Unlock()
	if err != nil {
		requestError(w, err)
		return
	}
	if !deleted {
		http.Error(w, "至少保留一个 Desktop 实例，不能删除最后一个", http.StatusBadRequest)
		return
	}
	if id == "default" {
		s.desktopStatus.invalidate()
	}
	jsonReply(w, map[string]bool{"ok": true})
}

// Directory presence identifies a previously created Desktop. Unused account
// records alone do not create instances during upgrade.
func (list *claudeAccountList) migrateDesktopInstances(observed map[string]desktopObservation) bool {
	changed := false
	for i := range list.Accounts {
		a := &list.Accounts[i]
		_, exists := observed[a.ID]
		if exists && a.DesktopInstanceID == "" && list.displayOwner(a.ID) == nil && a.ID != list.PendingDesktop && list.DesktopRedirects[a.ID] == "" {
			a.DesktopInstanceID = a.ID
			changed = true
		}
	}
	return changed
}

// Reconcile only a native client's completed identity observation. A missing
// observation, failed callback, navigation or unavailable guest proves nothing.
func (list *claudeAccountList) bindDesktop(id string, observation claudeGuestSnapshot) (changed bool, destination string, restart bool) {
	if id == "default" && list.DefaultDesktopRemoved {
		return false, id, false
	}
	owner := list.desktopOwner(id)
	if !observation.LoggedIn {
		if owner != nil && owner.DesktopStatus != "signed_out" {
			owner.setDesktop("signed_out", "", nil)
			return true, id, false
		}
		return false, id, false
	}
	subject := observation.subject()
	if subject == "" || observation.Organization == "" {
		return false, id, false
	}
	// A card changed by 更换绑定账号 keeps its displays, the restored default
	// one included: a Desktop still signed in to its earlier login does not
	// move the display back to that login (upstream 1374c0a0).
	if id == "default" && list.RestoredDefault != nil {
		if a := list.find(list.RestoredDefault.AccountID); a != nil && a.Rebind != nil && a.subject() != subject {
			return false, id, false
		}
		target := list.accountForDesktopLogin(list.bySubject(subject), observation)
		if list.RestoredDefault.AccountID == target.ID {
			return false, id, false
		}
		// Restart this display with the signed-in account's Code profile and
		// route; the account's own Desktop stays as it is (upstream 4f1aeefd).
		list.RestoredDefault.AccountID = target.ID
		return true, id, true
	}
	if owner != nil && claudeIdentityHash(owner.Email, owner.Organization) == subject {
		if owner.DesktopStatus != "ready" || owner.DesktopConflict != "" {
			owner.setDesktop("ready", "", nil)
			return true, id, false
		}
		return false, id, false
	}
	if owner != nil && (owner.BrowserProfile && id != "default" || owner.Rebind != nil) {
		other := list.bySubject(subject)
		if owner.Email == "" && other == nil {
			owner.Email, owner.Organization = observation.email(), strings.TrimSpace(observation.Organization)
			if owner.Label == "" {
				// Named like any other signed-in account.
				owner.Label = owner.Email
			}
			owner.setDesktop("ready", "", nil)
			owner.CodeUnlinked = true
			list.undismissDefault(subject)
			return true, id, false
		}
		// This display owns persistent web data and a chosen route. A
		// different login cannot inherit the profile or change its route.
		// The card names the account the login belongs to, when it has one.
		conflict := ""
		if other != nil && other != owner {
			conflict = other.ID
		}
		login := claudeDesktopLogin{Email: observation.email(), Organization: strings.TrimSpace(observation.Organization)}
		if known := owner.DesktopLogin; known != nil && claudeIdentityHash(known.Email, known.Organization) == subject {
			login = *known
		}
		if owner.DesktopStatus != "identity_conflict" || owner.DesktopConflict != conflict || owner.DesktopLogin == nil || *owner.DesktopLogin != login {
			owner.setDesktop("identity_conflict", conflict, &login)
			return true, id, false
		}
		return false, id, false
	}
	if owner == nil && id != "default" && id != list.PendingDesktop {
		return false, id, false
	}
	if owner != nil {
		owner.DesktopInstanceID = ""
		owner.setDesktop("", "", nil)
	}
	if list.PendingDesktop == id {
		list.PendingDesktop = ""
	}
	existing := list.bySubject(subject)
	existingCodeProfile := id == "default" && existing != nil && validClaudeID(existing.guestID())
	target := list.accountForDesktopLogin(existing, observation)
	// An account with a browser and no Desktop already owns a display and
	// its sign-ins: Desktop opens there instead of taking this window's.
	if target.BrowserInstanceID != "" && target.DesktopInstanceID == "" && id != "default" {
		target.DesktopInstanceID = target.BrowserInstanceID
	}
	dest := target.DesktopInstanceID
	if dest != "" && dest != id {
		if list.DesktopRedirects == nil {
			list.DesktopRedirects = map[string]string{}
		}
		// Flatten aliases so a viewer holding an older ID can reconnect directly.
		for old, v := range list.DesktopRedirects {
			if v == id {
				list.DesktopRedirects[old] = dest
			}
		}
		list.DesktopRedirects[id] = dest
		delete(list.DesktopLabels, id)
		return true, dest, true
	}
	target.DesktopInstanceID = id
	target.setDesktop("ready", "", nil)
	// The default Desktop needs a new process to read the existing Code profile.
	return true, id, owner != nil || target.ProxyNodeID != "" || existingCodeProfile
}

// accountForDesktopLogin returns the account a Desktop login belongs to,
// adding it when the account is new.
func (list *claudeAccountList) accountForDesktopLogin(target *claudeAccount, observation claudeGuestSnapshot) *claudeAccount {
	if target == nil {
		list.Accounts = append(list.Accounts, claudeAccount{ID: randomToken()[:24], Source: "managed", Status: "signed_out", CodeUnlinked: true, Label: observation.email(), Email: observation.email(), Organization: observation.Organization})
		target = &list.Accounts[len(list.Accounts)-1]
	}
	list.undismissDefault(observation.subject())
	return target
}

// environmentSettled reports an environment that has finished starting and
// is not stopping (stopEnvironment clears ready before it closes the guest
// links). Only then does a guest read that fails mean the guest is wrong.
func (s *Server) environmentSettled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.ready && !s.closing
}

// inspectDesktops reads the instances. It follows every change of the accounts,
// so it also takes away the marks of the default Desktop's browser that such a
// change ended (dropDesktopMarks).
func (s *Server) inspectDesktops(ctx context.Context) (map[string]desktopObservation, error) {
	data, err := s.guest(ctx, dropDesktopMarks(s.defaultDesktopBrowser())+"exec /usr/bin/python3 -I -c "+shellescape.Quote(desktopInspection))
	var observations map[string]desktopObservation
	if err != nil || json.Unmarshal(data, &observations) != nil {
		return nil, errors.New("无法读取 Desktop 运行状态")
	}
	return observations, nil
}

// desktopCatalogCheck bounds each guest round trip of a catalog refresh: the
// inspection, and the reconciliation that follows it.
const desktopCatalogCheck = 90 * time.Second

// refreshDesktopCatalog reads the instances over SSH without the operation
// lock, so the list refresh that follows every account change keeps no
// sign-out or new terminal waiting for its round trip. It reconciles only an
// observation made under the account registry still current
// (desktopCatalogRevision). A poll (loginEvent false) that cannot take the
// lock at once, or whose registry changed meanwhile, returns what it observed
// unreconciled. A login notification may be the only one: it waits for the
// lock until ctx ends (waitOpLock) and reads again when the registry changed.
func (s *Server) refreshDesktopCatalog(ctx context.Context, loginEvent bool) (map[string]desktopObservation, error) {
	for {
		revision := s.desktopCatalogRevision.Load()
		check, cancel := context.WithTimeout(ctx, desktopCatalogCheck)
		observed, err := s.inspectDesktops(check)
		cancel()
		if err != nil {
			return nil, err
		}
		if loginEvent {
			if err := s.waitOpLock(ctx, false); err != nil {
				return observed, err
			}
		} else if !s.op.TryLock() {
			return observed, nil
		}
		if revision != s.desktopCatalogRevision.Load() {
			s.op.Unlock()
			if loginEvent && ctx.Err() == nil {
				continue
			}
			return observed, ctx.Err()
		}
		defer s.op.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if loginEvent {
			defer s.desktopCatalogRevision.Add(1)
		}
		check, cancel = context.WithTimeout(ctx, desktopCatalogCheck)
		defer cancel()
		return observed, s.reconcileDesktops(check, observed)
	}
}

// Called with the operation lock. Persist the new owner before using its route
// or Code configuration, and close the old execution scope before rebinding it.
func (s *Server) reconcileDesktops(ctx context.Context, observed map[string]desktopObservation) error {
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	if err == nil && list.migrateDesktopInstances(observed) {
		err = s.saveClaudeAccounts(list)
	}
	m.mu.Unlock()
	if err != nil {
		return err
	}
	ids := make([]string, 0, len(observed))
	for id := range observed {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	for _, id := range ids {
		v := observed[id]
		if !v.Running || v.Identity == nil {
			continue
		}
		m.mu.Lock()
		list, err := s.loadClaudeAccounts()
		if err != nil {
			m.mu.Unlock()
			return err
		}
		if redirect := list.DesktopRedirects[id]; redirect != "" || (id == "default" && list.DefaultDesktopRemoved) {
			m.mu.Unlock()
			// A previously retired default service can be reopened by legacy UI.
			if id == "default" {
				if err := s.stopDesktopInstance(ctx, id); err != nil {
					return err
				}
				v.Running = false
				observed[id] = v
			}
			continue
		}
		changed, dest, restart := list.bindDesktop(id, *v.Identity)
		// The import chosen with 更换绑定账号 runs once the Desktop is
		// signed in to the new identity, after the lock is let go.
		var due *desktopImportRun
		if !restart && dest == id {
			due = desktopImportDue(list.desktopOwner(id), id, v, changed)
		}
		// A numbered Desktop's account signs in to Code in that display's
		// browser too (upstream b1b9c671), on a manual network too; not the
		// only account while it can keep the default directory
		// (soleCodeAccount), which gets it from its first sign-in.
		if owner := list.desktopOwner(dest); owner != nil && validClaudeID(dest) && !owner.BrowserProfile && owner.accountBrowserEligible() && !list.soleCodeAccount(owner.ID) {
			owner.BrowserProfile, owner.BrowserInstanceID = true, dest
			changed = true
		}
		if !changed {
			m.mu.Unlock()
			if due != nil {
				if err := s.importDesktopHistory(ctx, *due, v.Generation); err != nil {
					return err
				}
			}
			continue
		}
		if restart {
			if err := s.stopDesktopInstance(ctx, id); err != nil {
				m.mu.Unlock()
				return err
			}
			v.Running = false
			observed[id] = v
		}
		err = s.saveClaudeAccounts(list)
		var target claudeAccount
		if a := list.desktopOwner(dest); a != nil {
			target = *a
		}
		m.mu.Unlock()
		if err != nil {
			return err
		}
		if due != nil {
			if err := s.importDesktopHistory(ctx, *due, v.Generation); err != nil {
				return err
			}
		}
		if restart && !observed[dest].Running {
			if err := s.startBoundDesktop(ctx, dest, target); err != nil {
				return err
			}
			observed[dest] = desktopObservation{Running: true}
		}
	}
	return nil
}

// startBoundDesktop starts the Desktop id of the account a: the default one,
// or a numbered one on its account's route.
func (s *Server) startBoundDesktop(ctx context.Context, id string, a claudeAccount) error {
	if id == "default" {
		return s.startClaudeDesktop()
	}
	return s.changeAccountDesktop(ctx, id, a, "start")
}

func (s *Server) stopDesktopInstance(ctx context.Context, id string) error {
	if id == "default" {
		_, err := s.guest(ctx, stopDefaultDesktop)
		return err
	}
	return s.changeAccountDesktop(ctx, id, claudeAccount{}, "stop")
}

// observedDesktop is an instance's entry with what the environment says of it.
func observedDesktop(list claudeAccountList, id string, seen desktopObservation) desktopEntry {
	e := list.desktopEntry(id)
	e.Running, e.Generation = seen.Running, seen.Generation
	if owner := list.desktopOwner(id); owner != nil && owner.needsHistoryReload(seen) {
		e.ImportedSessions = owner.Rebind.Imported
	}
	e.BrowserOnly, e.BrowserRunning = seen.BrowserOnly, seen.BrowserRunning
	// The default Desktop's page reads how it ended itself (claude_desktop.go).
	if validClaudeID(id) {
		e.Crash = seen.Crash
	}
	return e
}

func (s *Server) desktopCatalog(w http.ResponseWriter, r *http.Request) {
	supported := s.accountDesktopsSupported()
	observed := map[string]desktopObservation{}
	if supported && s.vmRunning() {
		// A list request during startup still returns the observed state. Only
		// the lock holder may change an instance's owner or service.
		ctx, cancel := context.WithTimeout(r.Context(), desktopCatalogCheck)
		defer cancel()
		var err error
		observed, err = s.refreshDesktopCatalog(ctx, false)
		if err != nil && !s.environmentSettled() {
			// Starting, stopping or restarting: the guest's SSH is expected
			// to be away. 409 keeps the last catalog on the page without a
			// failure (account-desktops.jsx refresh); 502 is left for a
			// running environment that cannot be read.
			http.Error(w, "环境尚未就绪", http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
	}
	for _, v := range observed {
		if v.Running {
			s.watchDesktopLogins()
			break
		}
	}
	s.claudeAccounts.mu.Lock()
	list, err := s.loadClaudeAccounts()
	s.claudeAccounts.mu.Unlock()
	if err != nil {
		requestError(w, err)
		return
	}
	accounts := make([]desktopEntry, 0, len(list.Accounts))
	instances := make([]desktopEntry, 0, len(list.Accounts)+1)
	add := func(id string) {
		e := observedDesktop(list, id, observed[id])
		if e.Running && e.BrowserOnly && validClaudeID(id) {
			s.observeAccountBrowser(id, e.Generation)
		}
		instances = append(instances, e)
	}
	if list.hasDefaultDesktop() {
		add("default")
	}
	if list.TerminalBrowser != "" {
		add(list.TerminalBrowser)
	}
	for _, a := range list.Accounts {
		e := desktopEntry{ID: a.ID, AccountID: a.ID, Number: a.Number, Label: a.Label, Dedicated: a.DesktopDedicatedNetwork || a.ProxyNodeID != "", Running: observed[a.DesktopInstanceID].Running}
		accounts = append(accounts, e)
		if a.BrowserProfile && a.BrowserInstanceID != a.DesktopInstanceID {
			add(a.BrowserInstanceID)
		}
		if a.DesktopInstanceID != "" && a.DesktopInstanceID != "default" {
			add(a.DesktopInstanceID)
		}
	}
	if list.PendingDesktop != "" {
		add(list.PendingDesktop)
	}
	jsonReply(w, map[string]any{"supported": supported, "accounts": accounts, "instances": instances, "redirects": list.DesktopRedirects, "default_removed": list.DefaultDesktopRemoved})
}

// defaultDesktopAccount is the account the default Desktop runs for, or nil.
func (list *claudeAccountList) defaultDesktopAccount() *claudeAccount {
	if list.RestoredDefault != nil {
		return list.find(list.RestoredDefault.AccountID)
	}
	return list.desktopOwner("default")
}

// The legacy window retains its original HOME, keyring and Desktop data. Add
// the assigned network to that same service when it is next launched.
func (s *Server) defaultDesktopScope(ctx context.Context) (string, error) {
	m := &s.claudeAccounts
	m.mu.Lock()
	list, err := s.loadClaudeAccounts()
	m.mu.Unlock()
	if err != nil {
		return "", err
	}
	if list.DefaultDesktopRemoved {
		return "", errors.New("默认 Desktop 已删除，请从实例列表打开其他 Desktop")
	}
	if list.DesktopRedirects["default"] != "" {
		return "", errors.New("此 Desktop 已归入已有实例，请从实例列表打开")
	}
	const directory = "/run/systemd/system/desktop-session.service.d"
	const override = directory + "/40-account.conf"
	const marker = directory + "/account-scope"
	account := list.defaultDesktopAccount()
	if account == nil {
		return "sudo rm -f -- " + override + " " + marker + "\n", nil
	}
	mode := "shared"
	check := ""
	config := "[Service]\nBindReadOnlyPaths=" + marker + ":/run/desktop-session/account-scope\n"
	if account.ProxyNodeID != "" {
		if err := s.ensureAccountNetwork(ctx, account.ID, account.ProxyNodeID, account.ProxyViaID); err != nil {
			return "", err
		}
		mode = "node"
		ns := "net-" + account.ID
		config += "NetworkNamespacePath=/run/netns/" + ns + "\nBindReadOnlyPaths=/etc/netns/" + ns + "/resolv.conf:/etc/resolv.conf /etc/netns/" + ns + "/nsswitch.conf:/etc/nsswitch.conf\nInaccessiblePaths=-/run/systemd/resolve/io.systemd.Resolve -/run/dbus/system_bus_socket -/run/nscd/socket\n"
	} else if account.DesktopDedicatedNetwork && validClaudeID(account.DesktopInstanceID) {
		// A restored default shares the account's dedicated network with its
		// own Desktop (upstream 4f1aeefd); linux-account-desktop.sh names it.
		mode = "dedicated"
		ns := "desktop-" + account.DesktopInstanceID
		// The administrator made this namespace, not Cage lite. Missing, the
		// Desktop does not open; it never falls back to the shared network
		// (review S1, as linux-account-desktop.sh checks it).
		check = "test -e /run/netns/" + ns + " && test -s /etc/netns/" + ns + "/resolv.conf || { echo '" + manualNetworkMissing + "'; exit 1; }\n"
		config += "NetworkNamespacePath=/run/netns/" + ns + "\nBindReadOnlyPaths=/etc/netns/" + ns + "/resolv.conf:/etc/resolv.conf\nInaccessiblePaths=-/run/systemd/resolve/io.systemd.Resolve -/run/dbus/system_bus_socket -/run/nscd/socket\n"
	} else if account.DesktopDedicatedNetwork && list.RestoredDefault != nil {
		return "", errManualNetworkMissing.For(account.ID)
	}
	subject := claudeIdentityHash(account.Email, account.Organization)
	return check + "sudo install -d -m 0755 " + directory + "\nprintf '%s\\n' " + shellescape.Quote(account.ID+" "+mode+" "+account.guestID()+" "+subject) + " | sudo tee " + marker + " >/dev/null\nprintf %s " + shellescape.Quote(config) + " | sudo tee " + override + " >/dev/null\n", nil
}
