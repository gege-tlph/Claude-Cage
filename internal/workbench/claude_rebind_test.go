package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A card's Code login changed to another identity stays on the card, waits
// for 更换绑定账号, and takes the new identity in place only with a fresh
// preview and no run of the account (upstream 1374c0a0).
func TestRebindClaudeAccountInPlace(t *testing.T) {
	s, list := usageServer(t, 2)
	a := &list.Accounts[0]
	a.Name, a.Label, a.Organization = "work", "Work", "old-org"
	a.BrowserProfile, a.BrowserInstanceID, a.DesktopInstanceID, a.DesktopStatus = true, a.ID, "default", "ready"
	a.HandoffGroup, a.ProfileID = "team", strings.Repeat("c", 24)
	a.Enabled = false
	a.Quota = &claudeQuota{SevenDay: &claudeWindow{UsedPercentage: 100}}
	a.UsageStatus, a.UsageCheckedAt = "reported", time.Now().Unix()
	list.Scheduling.ManualUsageOnly = true
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	next := claudeGuestSnapshot{LoggedIn: true, Email: "new@example.org", Organization: "new-org", Plan: "max"}
	s.claudeAccounts.probe = func(_ context.Context, id string) (claudeGuestSnapshot, error) {
		if id == a.ProfileID {
			return next, nil
		}
		return claudeGuestSnapshot{}, nil
	}
	// Runs with the account lock held, as the guest helper does.
	s.claudeAccounts.rebindLogin = func(_ context.Context, guest, expected string) (claudeGuestSnapshot, error) {
		if expected != next.subject() || guest != a.ProfileID {
			t.Error("confirmation for wrong identity")
		}
		return next, nil
	}
	if err := s.confirmClaudeLogin(t.Context(), a.ID); err != nil {
		t.Fatal(err)
	}
	waiting, err := s.loadClaudeAccounts()
	if err != nil || len(waiting.Accounts) != 2 || waiting.find(a.ID).Status != "changed" || waiting.find(a.ID).Email != a.Email {
		t.Fatalf("the new login left the card or replaced it unasked: %+v %v", waiting, err)
	}
	post := func(action, identity string, want int) []byte {
		t.Helper()
		body, _ := json.Marshal(claudeAccountInput{ID: a.ID, Action: action, Identity: identity})
		r := request(s, "POST", "/api/claude-accounts", s.origin, string(body), true)
		if r.Code != want {
			t.Fatalf("%s: %d %s", action, r.Code, r.Body.String())
		}
		return r.Body.Bytes()
	}
	var preview struct{ Email, Organization, Identity string }
	if err := json.Unmarshal(post("preview_rebind", "", http.StatusOK), &preview); err != nil || preview.Email != next.Email || preview.Organization != next.Organization || preview.Identity == "" {
		t.Fatal("missing verified preview", err)
	}
	saved := next
	next.Organization = "different"
	if body := string(post("rebind", preview.Identity, http.StatusConflict)); !strings.Contains(body, "更换绑定账号失败") || !strings.Contains(body, "解决建议") {
		t.Fatalf("not a three-part failure: %s", body)
	}
	next.Email, next.Organization = list.Accounts[1].Email, list.Accounts[1].Organization
	post("preview_rebind", "", http.StatusConflict)
	next = saved
	post("rebind", "", http.StatusConflict)
	current, err := s.loadClaudeAccounts()
	if err != nil || current.find(a.ID).Email != a.Email || current.find(a.ID).Status != "changed" {
		t.Fatal("changed without consent", err)
	}
	use := &hostCLIUse{profile: a.ProfileID}
	s.registerCLIUse(use)
	post("rebind", preview.Identity, http.StatusConflict)
	s.releaseCLIUse(use)
	// A status check of the account that is running ends before the change.
	s.claudeAccounts.mu.Lock()
	call := s.claudeAccounts.claim(a.ID)
	s.claudeAccounts.mu.Unlock()
	go func() {
		time.Sleep(50 * time.Millisecond)
		s.claudeAccounts.finish(a.ID, call, nil)
	}()
	post("rebind", preview.Identity, http.StatusOK)
	post("rebind", preview.Identity, http.StatusConflict)
	current, err = s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	got := current.find(a.ID)
	if len(current.Accounts) != 2 || got == nil || got.Name != a.Name || got.Label != a.Label || got.Number != a.Number || got.ProfileID != a.ProfileID || got.DesktopInstanceID != "default" || got.BrowserInstanceID != a.ID || got.Enabled || got.HandoffGroup != "team" {
		t.Fatalf("lost instance settings: %+v", got)
	}
	if got.Status != "ready" || got.subject() != next.subject() || got.Plan != "max" || got.Quota != nil || got.UsageCheckedAt != 0 || got.UsageStatus != "" || got.DesktopStatus == "ready" {
		t.Fatalf("mixed identity: %+v", got)
	}
	if got.Rebind == nil || len(got.Rebind.Subjects) != 1 || got.Rebind.Subjects[0] != a.subject() || got.Rebind.GuestID != a.ProfileID {
		t.Fatalf("history not recorded: %+v", got.Rebind)
	}
	own := claudeSelection{ID: a.ID, GuestID: a.ProfileID, Subject: a.subject()}
	if resumed := current.resumeSelection(own); resumed.Subject != next.subject() || resumed.GuestID != a.ProfileID {
		t.Fatalf("the card's own conversation does not continue: %+v", resumed)
	}
	for _, foreign := range []claudeSelection{
		{ID: a.ID, GuestID: a.ID, Subject: a.subject()},
		{ID: a.ID, GuestID: a.ProfileID, Subject: list.Accounts[1].subject()},
		{ID: list.Accounts[1].ID, GuestID: a.ProfileID, Subject: a.subject()},
	} {
		if current.resumeSelection(foreign) != foreign {
			t.Fatal("approved history crossed card, profile or identity boundary")
		}
	}
	// The panel says the card was changed in place, without the history.
	view, _, err := s.claudePanelView(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, shown := range view.Accounts {
		if shown.ID == a.ID && (!shown.Rebound || shown.Rebind != nil) {
			t.Fatalf("panel: %+v", shown)
		}
	}
	current.bindDesktop("default", claudeGuestSnapshot{LoggedIn: true, Email: a.Email, Organization: a.Organization})
	if current.desktopOwner("default") != got || len(current.Accounts) != 2 || got.DesktopStatus != "identity_conflict" {
		t.Fatal("old Desktop login moved the instance")
	}
	current.bindDesktop("default", next)
	if got.DesktopStatus != "ready" {
		t.Fatal("Desktop did not recover")
	}
}

// A card's login signed in to another card's identity is not offered for
// 更换绑定账号, and the sign-in says which way to go.
func TestRebindNoticeForAnotherCardsIdentity(t *testing.T) {
	s, list := usageServer(t, 2)
	a := list.Accounts[0]
	s.claudeAccounts.probe = func(_ context.Context, id string) (claudeGuestSnapshot, error) {
		if id == a.ID {
			return claudeGuestSnapshot{LoggedIn: true, Email: list.Accounts[1].Email}, nil
		}
		return claudeGuestSnapshot{}, nil
	}
	if err := s.confirmClaudeLogin(t.Context(), a.ID); err != nil {
		t.Fatal(err)
	}
	current, err := s.loadClaudeAccounts()
	if err != nil || len(current.Accounts) != 2 || current.find(a.ID).Status != "changed" {
		t.Fatalf("%+v %v", current, err)
	}
	s.claudeAccounts.mu.Lock()
	notice := s.claudeAccounts.loginNotice
	s.claudeAccounts.mu.Unlock()
	if notice != errCodeLoginTaken.Error() {
		t.Fatalf("notice: %q", notice)
	}
	if _, err := s.rebindClaudeAccount(t.Context(), claudeAccountInput{ID: a.ID, Action: "preview_rebind"}); err != errRebindDuplicate {
		t.Fatalf("preview: %v", err)
	}
}

// The import chosen with 更换绑定账号 waits for the card's Desktop to sign in
// to the new identity; a failed one waits for its login to change, and a
// deleted Desktop takes its import along (upstream d9349f03).
func TestRebindDesktopImportBookkeeping(t *testing.T) {
	s, list := usageServer(t, 2)
	a := &list.Accounts[0]
	a.Organization = "00000000-0000-0000-0000-000000000002"
	a.DesktopInstanceID, a.DesktopStatus = strings.Repeat("d", 24), "ready"
	list.Accounts[1].DesktopInstanceID = strings.Repeat("e", 24)
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	old := a.subject()
	next := claudeGuestSnapshot{LoggedIn: true, Email: "new@example.org", Organization: "00000000-0000-0000-0000-000000000004"}
	s.claudeAccounts.probe = func(_ context.Context, id string) (claudeGuestSnapshot, error) {
		if id == a.ID {
			return next, nil
		}
		return claudeGuestSnapshot{LoggedIn: true, Email: id + "@example.org"}, nil
	}
	s.claudeAccounts.rebindLogin = func(context.Context, string, string) (claudeGuestSnapshot, error) { return next, nil }
	if err := s.confirmClaudeLogin(t.Context(), a.ID); err != nil {
		t.Fatal(err)
	}
	preview, err := s.rebindClaudeAccount(t.Context(), claudeAccountInput{Action: "preview_rebind", ID: a.ID})
	if err != nil {
		t.Fatal(err)
	}
	// The confirmation names the card's Desktop too.
	s.claudeAccounts.mu.Lock()
	moved, _ := s.loadClaudeAccounts()
	moved.find(a.ID).DesktopInstanceID = strings.Repeat("f", 24)
	if err := s.saveClaudeAccounts(moved); err != nil {
		t.Fatal(err)
	}
	s.claudeAccounts.mu.Unlock()
	if _, err := s.rebindClaudeAccount(t.Context(), claudeAccountInput{Action: "rebind", ID: a.ID, Identity: preview.Identity, ImportDesktopHistory: true}); err != errRebindChanged {
		t.Fatalf("a confirmation for another Desktop: %v", err)
	}
	s.claudeAccounts.mu.Lock()
	moved.find(a.ID).DesktopInstanceID = a.DesktopInstanceID
	if err := s.saveClaudeAccounts(moved); err != nil {
		t.Fatal(err)
	}
	s.claudeAccounts.mu.Unlock()
	if _, err := s.rebindClaudeAccount(t.Context(), claudeAccountInput{Action: "rebind", ID: a.ID, Identity: preview.Identity, ImportDesktopHistory: true}); err != nil {
		t.Fatal(err)
	}
	current, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	got := current.find(a.ID)
	task := got.Rebind.Desktop
	if task == nil || task.Instance != a.DesktopInstanceID || task.From != old || task.Organization != a.Organization || task.To != next.subject() || got.DesktopStatus != "identity_conflict" {
		t.Fatalf("import not scheduled: %+v %+v", task, got)
	}
	instance := a.DesktopInstanceID
	oldLogin := claudeGuestSnapshot{LoggedIn: true, Email: a.Email, Organization: a.Organization}
	if desktopImportDue(got, instance, desktopObservation{Running: true, Identity: &oldLogin}, true) != nil {
		t.Fatal("import while the Desktop is signed in to the earlier login")
	}
	got.DesktopStatus = "ready"
	signedIn := desktopObservation{Running: true, Generation: 3, Identity: &next}
	due := desktopImportDue(got, instance, signedIn, false)
	if due == nil || due.AccountID != a.ID || due.GuestID != got.guestID() || due.Task != *task {
		t.Fatalf("import not due: %+v", due)
	}
	if desktopImportDue(got, list.Accounts[1].DesktopInstanceID, signedIn, true) != nil || desktopImportDue(got, instance, desktopObservation{Running: true, BrowserOnly: true, Identity: &next}, true) != nil {
		t.Fatal("import on another display")
	}
	task.Failed, task.Failure = true, desktopImportOwner
	if desktopImportDue(got, instance, signedIn, false) != nil || desktopImportDue(got, instance, signedIn, true) == nil {
		t.Fatal("a failed import runs again only after the Desktop's login changed")
	}
	if err := s.saveClaudeAccounts(current); err != nil {
		t.Fatal(err)
	}
	view, _, err := s.claudePanelView(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, shown := range view.Accounts {
		if shown.ID == a.ID && (shown.DesktopImportFailure != desktopImportOwner || shown.Rebind != nil) {
			t.Fatalf("panel: %+v", shown)
		}
	}
	for stderr, want := range map[string]string{
		"ValueError: Login changed":                              desktopImportLogin,
		"ValueError: Desktop account changed":                    desktopImportLogin,
		"ValueError: Cannot identify the previous Desktop login": desktopImportOwner,
		"ValueError: Invalid previous account":                   desktopImportOwner,
		"ssh: connect refused":                                   desktopImportUnknown,
	} {
		if got := desktopImportReason(stderr); got != want {
			t.Fatalf("%q: %s", stderr, got)
		}
	}
	// After the import: only the window that listed the sessions before it.
	got.Rebind.Desktop, got.Rebind.Imported, got.Rebind.ImportedGeneration = nil, 2, 3
	if !got.needsHistoryReload(signedIn) {
		t.Fatal("no reopen offered")
	}
	for _, later := range []desktopObservation{{Running: true, Generation: 4, Identity: &next}, {Running: true, Generation: 3, Identity: &oldLogin}, {Generation: 3, Identity: &next}} {
		if got.needsHistoryReload(later) {
			t.Fatalf("reopen offered for %+v", later)
		}
	}
	got.Rebind.Desktop = &desktopHistoryImport{Instance: instance}
	if !current.deleteDesktop(instance) || got.Rebind.Desktop != nil || got.Rebind.Imported != 0 {
		t.Fatalf("deleted Desktop kept its import: %+v", got.Rebind)
	}
}
