package workbench

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Records archived by earlier versions carry no marker of their origin; the
// stored shape below is what those versions wrote.
func TestCLIKeepsDefaultConfigForPreviouslyArchivedLogin(t *testing.T) {
	s := testServer(t)
	archived := claudeAccount{ID: strings.Repeat("a", 24), ProfileID: strings.Repeat("b", 24), Source: "managed", Label: "owner@example.org", Email: "owner@example.org", Organization: "home", Status: "ready"}
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{archived}}); err != nil {
		t.Fatal(err)
	}
	current := claudeGuestSnapshot{LoggedIn: true, Email: "Owner@example.org", Organization: "home"}
	s.claudeAccounts.probe = func(_ context.Context, guest string) (claudeGuestSnapshot, error) {
		if guest != "default" {
			t.Fatalf("probed %s", guest)
		}
		return current, nil
	}
	got, err := s.cliDefaultAccount(context.Background(), "")
	if err != nil || got != (claudeSelection{ID: archived.ID, GuestID: "default", Subject: archived.subject()}) {
		t.Fatalf("upgraded archive did not return to the default configuration: %+v, %v", got, err)
	}

	// An account browser not yet signed in is not a CLI identity
	// (upstream 210559e8).
	response := request(s, "POST", "/api/claude-account-browsers", s.origin, `{}`, true)
	if response.Code != http.StatusOK {
		t.Fatalf("create account browser: %d %s", response.Code, response.Body.String())
	}
	got, err = s.hostCLIHistoryAccount(t.Context(), nil, "", "")
	if err != nil || got != (claudeSelection{ID: archived.ID, GuestID: "default", Subject: archived.subject()}) {
		t.Fatalf("adding an unbound browser interrupted the existing Code login: %+v, %v", got, err)
	}
	got, err = s.cliDefaultAccount(context.Background(), "")
	if err != nil || got != (claudeSelection{ID: archived.ID, GuestID: "default", Subject: archived.subject()}) {
		t.Fatalf("an unbound browser changed the CLI's only account: %+v, %v", got, err)
	}

	// Its numbered Desktop starting, and the Desktop reconcile seeing it
	// signed in, leave the only account without a browser of its own.
	desktop := strings.Repeat("c", 24)
	s.claudeAccounts.mu.Lock()
	list, err := s.loadClaudeAccounts()
	if err == nil {
		list.find(archived.ID).DesktopInstanceID = desktop
		err = s.saveClaudeAccounts(list)
	}
	s.claudeAccounts.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	s.desktopAction = func(_ context.Context, instance string, a claudeAccount, action string) error {
		if instance != desktop || action != "start" || a.BrowserProfile {
			t.Errorf("Desktop %s %s with %+v", instance, action, a)
		}
		return nil
	}
	if w := request(s, "POST", "/api/desktop-instances/"+desktop+"/start", s.origin, "{}", true); w.Code != http.StatusOK && w.Code != http.StatusAccepted {
		t.Fatal(w.Code, w.Body.String())
	}
	if done := awaitJobIdle(t, &s.jobs); done.Error != "" {
		t.Fatal(done.Error)
	}
	got, err = s.cliDefaultAccount(context.Background(), "")
	if err != nil || got != (claudeSelection{ID: archived.ID, GuestID: "default", Subject: archived.subject()}) {
		t.Fatalf("starting the numbered Desktop moved the CLI's only account: %+v, %v", got, err)
	}
	signedIn := claudeGuestSnapshot{LoggedIn: true, Email: archived.Email, Organization: archived.Organization}
	if err := s.reconcileDesktops(context.Background(), map[string]desktopObservation{desktop: {Running: true, Identity: &signedIn}}); err != nil {
		t.Fatal(err)
	}
	if list, err = s.loadClaudeAccounts(); err != nil || list.find(archived.ID).BrowserProfile || list.find(archived.ID).DesktopStatus != "ready" {
		t.Fatalf("the reconcile gave the only account a browser: %+v, %v", list.find(archived.ID), err)
	}
	got, err = s.cliDefaultAccount(context.Background(), "")
	if err != nil || got != (claudeSelection{ID: archived.ID, GuestID: "default", Subject: archived.subject()}) {
		t.Fatalf("the Desktop reconcile moved the CLI's only account: %+v, %v", got, err)
	}

	// Another subscription in the default directory is not this account's.
	current = claudeGuestSnapshot{LoggedIn: true, Email: "other@example.org", Organization: "home"}
	got, err = s.cliDefaultAccount(context.Background(), "")
	if err != nil || got.ID != archived.ID || got.GuestID != archived.ProfileID {
		t.Fatalf("another default identity took the archived account: %+v, %v", got, err)
	}
	got, err = s.hostCLIHistoryAccount(t.Context(), nil, "", "")
	if err != nil || got.ID != archived.ID || got.GuestID != archived.ProfileID {
		t.Fatalf("the previous launch changed the available accounts: %+v, %v", got, err)
	}

	// Its own sign-in still gives it the browser, on its Desktop's display.
	current = claudeGuestSnapshot{LoggedIn: true, Email: archived.Email, Organization: archived.Organization}
	signing, err := s.prepareAccountBrowser(archived.ID, archived.ProfileID)
	if err != nil || !signing.BrowserProfile || signing.BrowserInstanceID != desktop {
		t.Fatalf("signing in again did not give the account its browser: %+v, %v", signing, err)
	}

	// An account with its own browser keeps its independent directory
	// (upstream 88655200).
	browser := archived
	browser.BrowserProfile, browser.DesktopInstanceID, browser.ProfileID = true, archived.ID, ""
	if err = s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{browser}}); err != nil {
		t.Fatal(err)
	}
	current = claudeGuestSnapshot{LoggedIn: true, Email: archived.Email, Organization: archived.Organization}
	got, err = s.cliDefaultAccount(context.Background(), "")
	if err != nil || got.GuestID != browser.ID {
		t.Fatalf("an account with its own browser left its directory: %+v, %v", got, err)
	}
}
