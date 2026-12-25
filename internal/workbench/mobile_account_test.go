package workbench

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// A phone keeps its unsent messages while this computer is locked and drops
// them for another account: it must be told a lock from a lost authorization,
// and one account from the next. Quitting the window with the environment left
// running locks as well.
func TestPhoneTellsALockFromAnotherAccount(t *testing.T) {
	s := testServer(t)
	devices := t.TempDir()
	load := func() {
		t.Helper()
		account, err := loadLocalAccount(s.profile)
		if err != nil {
			t.Fatal(err)
		}
		s.account = account
		t.Cleanup(account.lock)
	}
	load()
	proof := randomToken()
	s.phones.slots = []*phoneSlot{{record: phoneRecord{ID: "phone-1", Lookup: "lookup"}, roomProof: proof, roomCtx: context.Background()}}
	projects := func() (int, string) {
		t.Helper()
		w := phoneRequestForTest(t, s, "GET", "/api/mobile/cli/projects", "", proof)
		var body struct {
			Account string `json:"account"`
		}
		if w.Code == http.StatusOK && json.Unmarshal(w.Body.Bytes(), &body) != nil {
			t.Fatalf("projects: %s", w.Body.String())
		}
		return w.Code, body.Account
	}
	read := func(step string) string {
		t.Helper()
		code, account := projects()
		if code != http.StatusOK || len(account) != 32 {
			t.Fatalf("%s: %d %q", step, code, account)
		}
		return account
	}
	locked := func(step string) {
		t.Helper()
		if code, account := projects(); code != http.StatusLocked || account != "" {
			t.Fatalf("%s: %d %q, want 423", step, code, account)
		}
	}

	recovery, err := s.account.createAccount("phone-test", "first-password", "")
	if err != nil {
		t.Fatal(err)
	}
	if err = s.account.trustedLogin("enable", "first-password", devices); err != nil {
		t.Fatal(err)
	}
	first := read("signed in")
	if strings.Contains(s.account.view().DeviceBinding, first) {
		t.Fatal("the identity is the profile's, not the account's")
	}

	// The window quits, the environment runs on (api.js suspendBeforeQuit).
	if w := windowRequest(s, "POST", "/api/account/suspend", "{}", ""); w.Code != http.StatusOK {
		t.Fatalf("suspend: %d %s", w.Code, w.Body.String())
	}
	locked("window closed")
	if err = s.account.trustedLogin("resume", "", devices); err != nil {
		t.Fatal(err)
	}
	if got := read("window opened again"); got != first {
		t.Fatalf("the same account changed its identity: %s, then %s", first, got)
	}

	// 锁定 Cage lite, then the password; a new backend; a new password.
	if w := windowRequest(s, "POST", "/api/account/lock", "{}", ""); w.Code != http.StatusOK {
		t.Fatalf("lock: %d %s", w.Code, w.Body.String())
	}
	locked("locked")
	load()
	locked("new backend")
	if err = s.account.unlock("first-password"); err != nil {
		t.Fatal(err)
	}
	if err = s.account.changePassword("first-password", "second-password"); err != nil {
		t.Fatal(err)
	}
	if got := read("new password"); got != first {
		t.Fatalf("a new password changed the identity: %s, then %s", first, got)
	}
	if _, err = s.account.resetPassword(recovery, "third-password"); err != nil {
		t.Fatal(err)
	}
	locked("reset with the recovery key")
	if err = s.account.unlock("third-password"); err != nil {
		t.Fatal(err)
	}
	if got := read("reset with the recovery key"); got != first {
		t.Fatalf("the recovery key changed the identity: %s, then %s", first, got)
	}

	// Another account of the same name on the same computer.
	if err = s.account.deleteRecord(func(*accountRecord) error { return nil }); err != nil {
		t.Fatal(err)
	}
	locked("no account")
	if err = s.account.create("phone-test", "third-password", ""); err != nil {
		t.Fatal(err)
	}
	if got := read("another account"); got == first {
		t.Fatal("another account has the identity of the one before")
	}
}
