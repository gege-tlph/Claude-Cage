package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestVaultEncryptionLockReopenPasswordChangeAndCorruption(t *testing.T) {
	a := newTestAccount(t)
	ctx := context.Background()
	err := a.withVault(ctx, true, func(db *vaultData) error {
		return db.save(vaultEntry{Origin: "https://mail.example.com/login", Username: "private@example.com", Password: "secret-mail-password"})
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(filepath.Dir(a.path), "password-vault.json")
	original, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, plain := range []string{"private@example.com", "secret-mail-password", "mail.example.com"} {
		if bytes.Contains(original, []byte(plain)) {
			t.Fatal("plaintext persisted")
		}
	}
	if err = a.changePassword("initial-test-password", "changed-account-password"); err != nil {
		t.Fatal(err)
	}
	oldLease := a.vaultLease
	a.lock()
	if err = a.withVault(ctx, false, func(*vaultData) error { t.Fatal("locked callback executed"); return nil }); err == nil {
		t.Fatal("locked read accepted")
	}
	reopened, err := loadLocalAccount(filepath.Dir(a.path))
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.lock()
	if err = reopened.unlock("changed-account-password"); err != nil {
		t.Fatal(err)
	}
	if reopened.vaultLease == oldLease {
		t.Fatal("unlock reused browser lease")
	}
	err = reopened.withVault(ctx, false, func(db *vaultData) error {
		if len(db.Entries) != 1 || db.Entries[0].Password != "secret-mail-password" || db.Entries[0].Origin != "https://mail.example.com" {
			t.Fatalf("data lost after password change/reopen: count %d", len(db.Entries))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	var envelope vaultEnvelope
	if json.Unmarshal(original, &envelope) != nil {
		t.Fatal("invalid envelope")
	}
	envelope.Data[0] ^= 1
	corrupted, _ := json.Marshal(envelope)
	if err = os.WriteFile(path, corrupted, 0600); err != nil {
		t.Fatal(err)
	}
	if err = reopened.withVault(ctx, true, func(db *vaultData) error { return db.save(vaultEntry{Origin: "https://new.example", Password: "new"}) }); err == nil {
		t.Fatal("corrupt vault overwritten")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(corrupted, after) {
		t.Fatal("corrupt vault changed")
	}
}

func TestVaultAPIReauthenticationAndIsolation(t *testing.T) {
	s := testServer(t)
	s.account = newTestAccount(t)
	save := `{"action":"save","entry":{"origin":"https://mail.example.com","username":"alice@example.com","password":"mail-secret"}}`
	w := request(s, "POST", "/api/vault", "https://evil.example", save, true)
	if w.Code != 403 {
		t.Fatalf("cross origin accepted: %d", w.Code)
	}
	w = request(s, "POST", "/api/vault", s.origin, save, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(s, "GET", "/api/vault", s.origin, "", true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "mail-secret") {
		t.Fatal("list leaks password", w.Code)
	}
	var db vaultData
	if json.Unmarshal(w.Body.Bytes(), &db) != nil || len(db.Entries) != 1 {
		t.Fatal("missing saved entry")
	}
	reveal := func(password string) *httptest.ResponseRecorder {
		b, _ := json.Marshal(map[string]string{"action": "reveal", "id": db.Entries[0].ID, "account_password": password})
		return request(s, "POST", "/api/vault", s.origin, string(b), true)
	}
	if w = reveal("wrong"); w.Code == 200 || strings.Contains(w.Body.String(), "mail-secret") {
		t.Fatal("wrong password revealed")
	}
	s.account.nextAttempt = time.Time{}
	// testServer uses its own account password; match the fixture definition.
	if w = reveal("initial-test-password"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "mail-secret") {
		t.Fatal("verified reveal missing")
	}
	s.account.lock()
	for _, path := range []string{"/api/vault", "/api/vault/browser"} {
		if w = request(s, "POST", path, s.origin, save, true); w.Code != http.StatusLocked {
			t.Fatal("locked endpoint accepted", path, w.Code)
		}
	}
}

func TestVaultBrowserNeverExposesCandidatePasswordAndUsesStoredOrigin(t *testing.T) {
	s := testServer(t)
	s.ready, s.credentials.Token = true, "vault-guest-test"
	var sent vaultBrowserInput
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/vault" || r.Header.Get("Authorization") != "Bearer vault-guest-test" {
			t.Error("wrong guest transport")
		}
		if json.NewDecoder(r.Body).Decode(&sent) != nil {
			t.Error("invalid body")
		}
		switch sent.Action {
		case "status":
			jsonReply(w, vaultBrowserState{Available: true, Origin: "https://mail.example.com", Document: "doc", Candidates: []vaultCandidate{{ID: "candidate", Origin: "https://mail.example.com", Username: "alice", Password: "site-secret"}}})
		case "candidate":
			jsonReply(w, vaultCandidate{ID: "candidate", Origin: "https://mail.example.com", Username: "alice", Password: "site-secret"})
		default:
			jsonReply(w, map[string]bool{"ok": true})
		}
	}))
	defer guest.Close()
	s.browserControl = localBrowserClient(t, s.lifetimeContext(), guest)
	w := request(s, "POST", "/api/vault/browser", s.origin, `{"action":"status","tab":"tab"}`, true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "site-secret") {
		t.Fatal("candidate leaked", w.Code)
	}
	w = request(s, "POST", "/api/vault/browser", s.origin, `{"action":"save","candidate":"candidate"}`, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request(s, "GET", "/api/vault", s.origin, "", true)
	var db vaultData
	if json.Unmarshal(w.Body.Bytes(), &db) != nil || len(db.Entries) != 1 {
		t.Fatal("candidate not saved")
	}
	b, _ := json.Marshal(map[string]string{"action": "fill", "id": db.Entries[0].ID, "tab": "tab", "document": "doc", "origin": "https://evil.example", "password": "injected", "lease": "forged"})
	w = request(s, "POST", "/api/vault/browser", s.origin, string(b), true)
	if w.Code != 200 || sent.Origin != "https://mail.example.com" || sent.Password != "site-secret" || sent.Lease != s.account.vaultLease {
		t.Fatal("fill did not use stored credential")
	}
	w = request(s, "POST", "/api/vault/browser", s.origin, `{"action":"status","tab":"tab"}`, true)
	var state vaultBrowserState
	if json.Unmarshal(w.Body.Bytes(), &state) != nil || len(state.Candidates) != 0 {
		t.Fatal("identical credential prompted again")
	}
}

func TestVaultOriginAndDuplicateUpdate(t *testing.T) {
	db := vaultData{}
	for _, raw := range []string{"http://mail.example.com", "https://user:pass@mail.example.com", "file:///test", "https://"} {
		if db.save(vaultEntry{Origin: raw, Password: "secret"}) == nil {
			t.Fatal("invalid origin accepted", raw)
		}
	}
	if err := db.save(vaultEntry{Origin: "https://MAIL.example.com:443/login", Username: "alice", Password: "old"}); err != nil {
		t.Fatal(err)
	}
	if db.save(vaultEntry{Origin: "https://mail.example.com", Username: "alice", Password: "duplicate"}) == nil {
		t.Fatal("duplicate accepted")
	}
	if err := db.save(vaultEntry{ID: db.Entries[0].ID, Origin: "https://mail.example.com", Username: "alice"}); err != nil {
		t.Fatal(err)
	}
	if len(db.Entries) != 1 || db.Entries[0].Password != "old" {
		t.Fatal("blank edit lost existing password")
	}
	if err := db.save(vaultEntry{Origin: "https://mail.example.com", Username: "bob", Password: "other"}); err != nil {
		t.Fatal(err)
	}
}

// 查看密码 / 复制密码: the system's sign-in stands for the
// password in this computer's own window only; after a verification the same
// window shows again without asking for a minute (D1), until it forgets the
// grace, the account locks, or the minute ends.
func TestVaultRevealSystemProofAndGrace(t *testing.T) {
	s := testServer(t)
	s.account = newTestAccount(t)
	now := time.Now()
	vaultNow = func() time.Time { return now }
	t.Cleanup(func() { vaultNow = time.Now })
	save := `{"action":"save","entry":{"origin":"https://mail.example.com","username":"alice@example.com","password":"mail-secret"}}`
	if w := windowRequest(s, "POST", "/api/vault", save, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var db vaultData
	if json.Unmarshal(windowRequest(s, "GET", "/api/vault", "", "").Body.Bytes(), &db) != nil || len(db.Entries) != 1 {
		t.Fatal("missing saved entry")
	}
	reveal := func(window bool, fields map[string]string) (*httptest.ResponseRecorder, map[string]any) {
		input := map[string]string{"action": "reveal", "id": db.Entries[0].ID}
		for k, v := range fields {
			input[k] = v
		}
		b, _ := json.Marshal(input)
		var w *httptest.ResponseRecorder
		if window {
			w = windowRequest(s, "POST", "/api/vault", string(b), "")
		} else {
			w = request(s, "POST", "/api/vault", s.origin, string(b), true)
		}
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w, out
	}
	// A proof from a browser session is refused even when minted.
	if w, _ := reveal(false, map[string]string{"system_proof": s.systemProofs.mint()}); w.Code == 200 || strings.Contains(w.Body.String(), "mail-secret") {
		t.Fatal("proof from a browser revealed", w.Code)
	}
	proof := s.systemProofs.mint()
	w, out := reveal(true, map[string]string{"system_proof": proof})
	if w.Code != 200 || out["password"] != "mail-secret" {
		t.Fatal(w.Code, w.Body.String())
	}
	grace, _ := out["grace"].(string)
	if len(grace) != 64 || out["grace_seconds"] != float64(60) {
		t.Fatal("no grace after verifying", w.Body.String())
	}
	// A proof is good once.
	if w, _ = reveal(true, map[string]string{"system_proof": proof}); w.Code == 200 {
		t.Fatal("proof accepted twice")
	}
	// The grace: the same window, without asking again.
	if w, out = reveal(true, map[string]string{"grace": grace}); w.Code != 200 || out["password"] != "mail-secret" || out["grace"] != nil {
		t.Fatal("grace refused or renewed", w.Code, w.Body.String())
	}
	// Not from another window; a grace shown elsewhere ends.
	if w, _ = reveal(false, map[string]string{"grace": grace}); w.Code == 200 {
		t.Fatal("grace accepted from a browser")
	}
	if w, _ = reveal(true, map[string]string{"grace": grace}); w.Code == 200 {
		t.Fatal("grace survived its use from another window")
	}
	// The window forgets it (focus lost, page left): ended at once.
	_, out = reveal(true, map[string]string{"account_password": "initial-test-password"})
	grace, _ = out["grace"].(string)
	if w = windowRequest(s, "POST", "/api/vault", `{"action":"forget","grace":"`+grace+`"}`, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w, _ = reveal(true, map[string]string{"grace": grace}); w.Code == 200 {
		t.Fatal("forgotten grace accepted")
	}
	// A minute, then it ends.
	_, out = reveal(true, map[string]string{"account_password": "initial-test-password"})
	grace, _ = out["grace"].(string)
	now = now.Add(59 * time.Second)
	if w, _ = reveal(true, map[string]string{"grace": grace}); w.Code != 200 {
		t.Fatal("grace ended early", w.Code)
	}
	now = now.Add(2 * time.Second)
	if w, _ = reveal(true, map[string]string{"grace": grace}); w.Code == 200 || !strings.Contains(w.Body.String(), errVaultGraceEnded.Error()) {
		t.Fatal("grace outlived its minute", w.Code, w.Body.String())
	}
	// Locking ends it, and unlocking does not bring it back.
	_, out = reveal(true, map[string]string{"account_password": "initial-test-password"})
	grace, _ = out["grace"].(string)
	s.account.lock()
	if err := s.account.unlock("initial-test-password"); err != nil {
		t.Fatal(err)
	}
	if w, _ = reveal(true, map[string]string{"grace": grace}); w.Code == 200 {
		t.Fatal("grace survived locking")
	}
	// A forged grace is refused.
	if w, _ = reveal(true, map[string]string{"grace": strings.Repeat("a", 64)}); w.Code == 200 {
		t.Fatal("forged grace accepted")
	}
}

// An account without a password (受信任的本机) shows and copies with the
// system's sign-in, in this computer's own window only (D3).
func TestVaultRevealTrustedLocalNeedsSystemSignIn(t *testing.T) {
	s := testServer(t)
	a, err := loadLocalAccount(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	s.account = a
	t.Cleanup(a.lock)
	if err = a.trustedLogin("create", "", t.TempDir()); err != nil {
		t.Fatal(err)
	}
	save := `{"action":"save","entry":{"origin":"https://mail.example.com","username":"alice","password":"mail-secret"}}`
	if w := windowRequest(s, "POST", "/api/vault", save, ""); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var db vaultData
	if json.Unmarshal(windowRequest(s, "GET", "/api/vault", "", "").Body.Bytes(), &db) != nil || len(db.Entries) != 1 {
		t.Fatal("missing saved entry")
	}
	body := func(fields string) string { return `{"action":"reveal","id":"` + db.Entries[0].ID + `"` + fields + `}` }
	if w := windowRequest(s, "POST", "/api/vault", body(`,"account_password":"anything"`), ""); w.Code == 200 {
		t.Fatal("trusted-local account revealed without the system's sign-in")
	}
	w := windowRequest(s, "POST", "/api/vault", body(`,"system_proof":"`+s.systemProofs.mint()+`"`), "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "mail-secret") {
		t.Fatal(w.Code, w.Body.String())
	}
	// The agent is no window.
	if w = windowRequest(s, "POST", "/api/vault", body(`,"system_proof":"`+s.systemProofs.mint()+`"`), jobInitiatorAgent); w.Code == 200 {
		t.Fatal("agent revealed with a proof")
	}
}

func TestVaultBrowserDeclinedSiteStopsOpeningPrompts(t *testing.T) {
	s := testServer(t)
	s.ready, s.credentials.Token = true, "vault-guest-test"
	password, provisional := "site-secret", true
	guest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var sent vaultBrowserInput
		if json.NewDecoder(r.Body).Decode(&sent) != nil {
			t.Error("invalid body")
		}
		candidate := vaultCandidate{ID: "candidate", Origin: "https://mail.example.com", Username: "alice", Password: password, Provisional: provisional}
		switch sent.Action {
		case "status":
			jsonReply(w, vaultBrowserState{Available: true, Origin: "https://mail.example.com", Candidates: []vaultCandidate{candidate}})
		case "candidate":
			jsonReply(w, candidate)
		default:
			jsonReply(w, map[string]bool{"ok": true})
		}
	}))
	defer guest.Close()
	s.browserControl = localBrowserClient(t, s.lifetimeContext(), guest)
	status := func() vaultCandidate {
		t.Helper()
		w := request(s, "POST", "/api/vault/browser", s.origin, `{"action":"status","tab":"tab"}`, true)
		var state vaultBrowserState
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &state) != nil || len(state.Candidates) != 1 {
			t.Fatal("status", w.Code, w.Body.String())
		}
		return state.Candidates[0]
	}
	if c := status(); !c.Provisional || c.Quiet {
		t.Fatalf("a provisional candidate passes through as it is: %+v", c)
	}
	provisional = false
	for i := 1; i <= vaultQuietAfter; i++ {
		if c := status(); c.Provisional || c.Quiet {
			t.Fatalf("declined %d times, quiet too early: %+v", i-1, c)
		}
		if w := request(s, "POST", "/api/vault/browser", s.origin, `{"action":"dismiss","candidate":"candidate"}`, true); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if c := status(); !c.Quiet {
		t.Fatalf("declined %d times, still opens: %+v", vaultQuietAfter, c)
	}
	w := request(s, "GET", "/api/vault", s.origin, "", true)
	if strings.Contains(w.Body.String(), "dismissed") {
		t.Fatal("the vault list carries the declined sites", w.Body.String())
	}
	// Saved from the key after all: the count starts over.
	if w := request(s, "POST", "/api/vault/browser", s.origin, `{"action":"save","candidate":"candidate"}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	password = "new-secret"
	if c := status(); c.Quiet || !c.Update {
		t.Fatalf("a save did not reset the count: %+v", c)
	}
}
