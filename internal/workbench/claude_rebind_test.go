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
