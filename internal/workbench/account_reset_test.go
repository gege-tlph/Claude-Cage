package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
)

// accountResetServer is a test server whose account is the real persisted
// store, unlocked, with a recovery key, a saved vault entry, a plugin secret,
// 记住我, a saved SSH host with a key file and the environment stopped.
func accountResetServer(t *testing.T) (*Server, string) {
	t.Helper()
	s := testServer(t)
	devices := t.TempDir()
	previous := trustedLocalDir
	trustedLocalDir = func() (string, error) { return devices, nil }
	t.Cleanup(func() { trustedLocalDir = previous })
	a, err := loadLocalAccount(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	code, err := a.createAccount("林间工作室", "initial-test-password", "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.lock)
	s.account = a
	if err = a.withVault(context.Background(), true, func(db *vaultData) error {
		return db.save(vaultEntry{Origin: "https://example.com", Username: "alice", Password: "site-secret"})
	}); err != nil {
		t.Fatal(err)
	}
	if err = a.withPluginSecrets(true, func(secrets map[string]map[string]string) error {
		secrets["notes"] = map[string]string{"token": "plugin-secret"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err = s.writePluginSettings(map[string]pluginSettingsRecord{"notes": {Values: map[string]string{"folder": "/work"}, Secrets: []string{"token"}, GuestSecrets: true}}); err != nil {
		t.Fatal(err)
	}
	if err = a.trustedLogin("enable", "initial-test-password", devices); err != nil {
		t.Fatal(err)
	}
	hosts := remotehost.NewStore(filepath.Dir(desktopConfigPath(s.configPath)))
	if _, err = hosts.Upsert(remotehost.HostProfile{Name: "build", Host: "build.example", User: "dev",
		Auth: remotehost.AuthConfig{Kind: "key_file", IdentityFile: filepath.Join(t.TempDir(), "id_ed25519")}}); err != nil {
		t.Fatal(err)
	}
	return s, code
}

func TestRecoveryCheckChecksTheKeyAloneAndWaitsAfterAMiss(t *testing.T) {
	s, code := accountResetServer(t)
	s.account.lock()
	if w := request(s, "POST", "/api/account/recovery-check", s.origin, `{"recovery_key":"`+strings.ToLower(code)+`"}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if s.account.view().Unlocked {
		t.Fatal("checking the key unlocked the account")
	}
	wrong := strings.Repeat("0", 64)
	w := request(s, "POST", "/api/account/recovery-check", s.origin, `{"recovery_key":"`+wrong+`"}`, true)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "恢复密钥不正确或已失效，请核对保存的最新密钥") {
		t.Fatal(w.Code, w.Body.String())
	}
	// A second try at once waits, as unlocking does, even with the right key.
	if w = request(s, "POST", "/api/account/recovery-check", s.origin, `{"recovery_key":"`+code+`"}`, true); w.Code != 400 || !strings.Contains(w.Body.String(), "请稍后再试") {
		t.Fatal("no wait after a wrong key", w.Code, w.Body.String())
	}
	s.account.nextAttempt = time.Time{}
	if w = request(s, "POST", "/api/account/recovery-check", s.origin, `{"recovery_key":"`+code+`"}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestForgotResetOnlyFromThisComputersWindowWithASystemProof(t *testing.T) {
	s, _ := accountResetServer(t)
	s.account.lock()
	body := `{"password":"new-test-password","confirm_password":"new-test-password","system_proof":"` + s.systemProofs.mint() + `"}`
	// A browser or a phone: no window proof.
	if w := request(s, "POST", "/api/account/forgot-reset", s.origin, body, true); w.Code != http.StatusForbidden {
		t.Fatal("reset from a browser", w.Code, w.Body.String())
	}
	// The Agent carries the window proof but is not the user.
	if w := requestWithHeader(s, "POST", "/api/account/forgot-reset", body, jobInitiatorHeader, jobInitiatorAgent); w.Code != http.StatusForbidden {
		t.Fatal("reset by the Agent", w.Code, w.Body.String())
	}
	// A proof the launcher never minted.
	forged := `{"password":"new-test-password","confirm_password":"new-test-password","system_proof":"` + strings.Repeat("c", 64) + `"}`
	if w := windowRequest(s, "POST", "/api/account/forgot-reset", forged, ""); w.Code != 400 || !strings.Contains(w.Body.String(), "系统账户验证已失效") {
		t.Fatal("forged proof", w.Code, w.Body.String())
	}
	// Neither proof nor name: refused.
	if w := windowRequest(s, "POST", "/api/account/forgot-reset", `{"password":"new-test-password","confirm_password":"new-test-password"}`, ""); w.Code != 400 {
		t.Fatal("reset without verification", w.Code, w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(s.profile, "password-vault.json")); err != nil {
		t.Fatal("a refused reset cleared the vault", err)
	}
}

func TestForgotResetClearsEverySignInAndKeepsTheRest(t *testing.T) {
	s, oldCode := accountResetServer(t)
	keep := filepath.Join(s.profile, "projects.json")
	if err := os.WriteFile(keep, []byte(`{"projects":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// What the migration plugin notes of a package it imported.
	imports := filepath.Join(s.profile, "browser-imports", strings.Repeat("a", 64)+".json")
	if err := writePrivate(imports, map[string]any{"complete": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := BeginLoginTransfer(s.profile); err != nil {
		t.Fatal(err)
	}
	trusted := trustedCredentialIDs(s.account.record)
	if len(trusted) != 1 {
		t.Fatal("记住我 not enabled", trusted)
	}
	s.account.lock()
	proof := s.systemProofs.mint()
	body := `{"password":"new-test-password","confirm_password":"new-test-password","system_proof":"` + proof + `"}`
	w := windowRequest(s, "POST", "/api/account/forgot-reset", body, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var reply struct {
		accountView
		RecoveryKey string `json:"recovery_key"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply.RecoveryKey) != 71 || reply.RecoveryKey == oldCode {
		t.Fatal("no new recovery key", w.Body.String())
	}
	if reply.Unlocked || reply.TrustedLogin || !reply.RecoveryReady || len(reply.Devices) != 0 {
		t.Fatalf("view after reset: %+v", reply.accountView)
	}
	// The proof was good once.
	if s.systemProofs.consume(proof) {
		t.Fatal("system proof accepted twice")
	}
	for _, name := range []string{"password-vault.json", pluginSecretsFile, "browser-imports", loginTransferFile} {
		if _, err := os.Stat(filepath.Join(s.profile, name)); !os.IsNotExist(err) {
			t.Fatal(name, "kept", err)
		}
	}
	plugins := s.readPluginSettings()
	if record := plugins["notes"]; len(record.Secrets) != 0 || record.Values["folder"] != "/work" || !record.GuestSecrets {
		t.Fatalf("plugin settings: %+v", record)
	}
	devices, _ := trustedLocalDir()
	if _, err := os.Stat(filepath.Join(devices, trusted[0]+".json")); !os.IsNotExist(err) {
		t.Fatal("记住我 credential kept", err)
	}
	hosts, _ := remotehost.NewStore(filepath.Dir(desktopConfigPath(s.configPath))).List()
	if len(hosts) != 1 || hosts[0].Auth.IdentityFile != "" {
		t.Fatalf("SSH hosts: %+v", hosts)
	}
	if data, err := os.ReadFile(keep); err != nil || string(data) != `{"projects":[]}` {
		t.Fatal("project list touched", err)
	}
	// The environment is stopped: its sign-ins wait for the next start.
	wipe := s.loadAccountWipe()
	if wipe == nil || !wipe.Guest || !wipe.HostDone || wipe.Scope != accountWipeReset {
		t.Fatalf("pending clearing: %+v", wipe)
	}
	// The old password and the old key are gone; the new password opens a
	// new, empty vault.
	if err := s.account.unlock("initial-test-password"); err == nil {
		t.Fatal("old password accepted")
	}
	s.account.nextAttempt = time.Time{}
	if err := s.account.checkRecovery(oldCode); err == nil {
		t.Fatal("old recovery key accepted")
	}
	s.account.nextAttempt = time.Time{}
	if err := s.account.unlock("new-test-password"); err != nil {
		t.Fatal(err)
	}
	if err := s.account.withVault(context.Background(), false, func(db *vaultData) error {
		if len(db.Entries) != 0 {
			t.Fatal("old vault entries readable")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// A new password before the next start does not drop what is owed.
	if err := s.account.changePassword("new-test-password", "third-test-password"); err != nil {
		t.Fatal(err)
	}
	ran := 0
	s.accountWipeGuest = func(context.Context) error { ran++; return nil }
	if err := s.runPendingGuestWipe(browserAnswers); err != nil || ran != 1 {
		t.Fatal("pending clearing at start", err, ran)
	}
	if _, err := os.Stat(s.accountWipePath()); !os.IsNotExist(err) {
		t.Fatal("clearing record kept after it ran", err)
	}
}

func TestPendingGuestWipeBlocksTheStartUntilItRuns(t *testing.T) {
	s, _ := accountResetServer(t)
	s.accountWipeGuest = func(context.Context) error { return errGuestWipeWaits }
	if err := s.deleteAccount(context.Background(), accountWipeAccount); err != nil {
		t.Fatal(err)
	}
	s.accountWipeGuest = func(context.Context) error { return errors.New("ssh: guest unreachable") }
	if err := s.runPendingGuestWipe(browserAnswers); err == nil {
		t.Fatal("start went on with the sign-ins in place")
	}
	if wipe := s.loadAccountWipe(); wipe == nil || !wipe.Guest {
		t.Fatal("clearing record lost after a failure", wipe)
	}
	// A new account meanwhile does not cancel it.
	if _, err := s.account.createAccount("新的", "another-test-password", ""); err != nil {
		t.Fatal(err)
	}
	s.accountWipeGuest = func(context.Context) error { return nil }
	if err := s.runPendingGuestWipe(browserAnswers); err != nil {
		t.Fatal(err)
	}
	if s.loadAccountWipe() != nil {
		t.Fatal("clearing record kept")
	}
}

// browserAnswers is attach for a browser that answers at once.
func browserAnswers() error { return nil }

// The clearing at a start restarts the browser. The network check after it
// met the browser still starting, failed, and nothing checked again (live
// test 12-13, B-L04-1): the start waits until the browser answers.
func TestStartWaitsForTheBrowserItsClearingRestarted(t *testing.T) {
	wait, poll := browserControlRestartWait, browserControlPoll
	t.Cleanup(func() { browserControlRestartWait, browserControlPoll = wait, poll })
	browserControlPoll = time.Millisecond
	starting := browserControlError{errors.New("执行浏览器操作失败：浏览器仍在启动。请等待启动完成后再操作。")}
	for _, tc := range []struct {
		name string
		wait time.Duration
		// after is what attach finds once the clearing restarted the
		// browser, by the attempt since then.
		after func(attempt int) error
		// ready: the network check that follows finds the browser answering.
		ready bool
		calls int
	}{
		{name: "starting for a while", wait: 5 * time.Second, ready: true, calls: 4, after: func(attempt int) error {
			if attempt < 3 {
				return starting
			}
			return nil
		}},
		// The check reports it, as before; the start does not wait longer.
		{name: "still starting after the wait", wait: 30 * time.Millisecond, after: func(int) error { return starting }},
		{name: "another failure", wait: 5 * time.Second, calls: 1, after: func(int) error { return errors.New("环境尚未启动") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			browserControlRestartWait = tc.wait
			s, _ := accountResetServer(t)
			s.accountWipeGuest = func(context.Context) error { return errGuestWipeWaits }
			if err := s.deleteAccount(context.Background(), accountWipeAccount); err != nil {
				t.Fatal(err)
			}
			restarted, calls := false, 0
			attach := func() error {
				if !restarted {
					return nil
				}
				calls++
				return tc.after(calls - 1)
			}
			s.accountWipeGuest = func(context.Context) error { restarted = true; return nil }
			if err := s.runPendingGuestWipe(attach); err != nil {
				t.Fatal(err)
			}
			if s.loadAccountWipe() != nil {
				t.Fatal("clearing record kept")
			}
			waited := calls
			// Next the start runs the network check; attaching is its first step.
			if err := attach(); tc.ready && err != nil {
				t.Fatal("the network check met the browser the clearing restarted:", err)
			}
			if tc.calls != 0 && waited != tc.calls {
				t.Fatalf("attach called %d times before the check, want %d", waited, tc.calls)
			}
			// A start with nothing to clear does not attach again.
			calls = 0
			if err := s.runPendingGuestWipe(attach); err != nil || calls != 0 {
				t.Fatal("start without a pending clearing", err, calls)
			}
		})
	}
}

func TestAccountWipeRecordedForAChangeThatNeverHappenedIsDropped(t *testing.T) {
	s, _ := accountResetServer(t)
	// A crash between recording the clearing and writing the new record.
	if err := writePrivate(s.accountWipePath(), &accountWipe{For: strings.Repeat("f", 64), Scope: accountWipeReset, Guest: true}); err != nil {
		t.Fatal(err)
	}
	s.resumeAccountWipe()
	if _, err := os.Stat(filepath.Join(s.profile, "password-vault.json")); err != nil {
		t.Fatal("vault of an unchanged account cleared", err)
	}
	if s.loadAccountWipe() != nil {
		t.Fatal("stale clearing record kept")
	}
}

func TestResumeAccountWipeFinishesThisComputersPart(t *testing.T) {
	s, _ := accountResetServer(t)
	current := recordFingerprint(s.account.record)
	if err := writePrivate(s.accountWipePath(), &accountWipe{For: current, Scope: accountWipeReset, Guest: true}); err != nil {
		t.Fatal(err)
	}
	s.resumeAccountWipe()
	if _, err := os.Stat(filepath.Join(s.profile, "password-vault.json")); !os.IsNotExist(err) {
		t.Fatal("vault kept", err)
	}
	if wipe := s.loadAccountWipe(); wipe == nil || !wipe.HostDone || !wipe.Guest || wipe.For != "" {
		t.Fatalf("record after resume: %+v", wipe)
	}
}

func TestDeleteAccountConfirmedByPasswordProofOrName(t *testing.T) {
	s, _ := accountResetServer(t)
	ran := 0
	s.accountWipeGuest = func(context.Context) error { ran++; return nil }
	if w := windowRequest(s, "POST", "/api/account/delete", `{"scope":"everything","password":"initial-test-password"}`, ""); w.Code != 400 {
		t.Fatal("unknown scope", w.Code)
	}
	if w := request(s, "POST", "/api/account/delete", s.origin, `{"scope":"account","password":"initial-test-password"}`, true); w.Code != http.StatusForbidden {
		t.Fatal("delete from a browser", w.Code)
	}
	if w := windowRequest(s, "POST", "/api/account/delete", `{"scope":"account","password":"wrong-password"}`, ""); w.Code != 400 || !s.account.exists() {
		t.Fatal("wrong password", w.Code)
	}
	s.account.nextAttempt = time.Time{}
	// The name alone stands in only where the system has no sign-in.
	previous := systemSignInMissing
	systemSignInMissing = func() bool { return false }
	t.Cleanup(func() { systemSignInMissing = previous })
	if w := windowRequest(s, "POST", "/api/account/delete", `{"scope":"account","username":"林间工作室"}`, ""); w.Code != 400 || !s.account.exists() {
		t.Fatal("name accepted where the system can verify", w.Code)
	}
	systemSignInMissing = func() bool { return true }
	if w := windowRequest(s, "POST", "/api/account/delete", `{"scope":"account","username":"别人"}`, ""); w.Code != 400 || !strings.Contains(w.Body.String(), "账户名不一致") {
		t.Fatal("wrong name", w.Code, w.Body.String())
	}
	w := windowRequest(s, "POST", "/api/account/delete", `{"scope":"account","username":" 林间工作室 "}`, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var view accountView
	if json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Exists || view.Unlocked {
		t.Fatalf("view after delete: %s", w.Body.String())
	}
	if _, err := os.Stat(filepath.Join(s.profile, "account.json")); !os.IsNotExist(err) {
		t.Fatal("account file kept", err)
	}
	if _, err := os.Stat(filepath.Join(s.profile, "password-vault.json")); !os.IsNotExist(err) {
		t.Fatal("vault kept", err)
	}
	if ran != 1 || s.loadAccountWipe() != nil {
		t.Fatal("environment sign-ins not cleared at once", ran)
	}
	// The setup chooser: a new account can be created.
	if w = request(s, "POST", "/api/account/create", s.origin, `{"username":"新的","password":"another-test-password","confirm_password":"another-test-password"}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

// Deleting everything still clears the environment's sign-ins: its disk may
// not go (a container, or a failed removal), and a fresh one has none to
// clear, which is harmless.
func TestDeleteAllAlsoClearsTheEnvironmentsSignIns(t *testing.T) {
	s, _ := accountResetServer(t)
	s.accountWipeGuest = func(context.Context) error { return errGuestWipeWaits }
	if err := s.deleteAccount(context.Background(), accountWipeAll); err != nil {
		t.Fatal(err)
	}
	if wipe := s.loadAccountWipe(); wipe == nil || !wipe.Guest || wipe.DataDone || wipe.Scope != accountWipeAll {
		t.Fatalf("record after deleting all: %+v", wipe)
	}
}

// Agent 工作时保持唤醒 is a setting of the account that goes: this backend
// goes on running for the next one, which starts without it.
func TestDeleteAllForgetsTheAgentAwakeSetting(t *testing.T) {
	s, _ := accountResetServer(t)
	if !s.supportsAgentAwake() {
		t.Skip("the setting is the Mac's")
	}
	defer s.stopAgentAwake(false)
	if reply := desktopRequestForTest(s, "POST", "/api/agent-awake", []byte(`{"enabled":true,"pairedMode":"activity"}`)); reply.Code != 200 {
		t.Fatal(reply.Code, reply.Body.String())
	}
	if err := s.deleteAccount(context.Background(), accountWipeAll); err != nil {
		t.Fatal(err)
	}
	if err := s.removeAccountData(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(s.profile, agentAwakeFile)); !os.IsNotExist(err) {
		t.Fatal("the file is still there", err)
	}
	if s.agentAwake.prefs != (awakePreferences{}) || s.agentAwake.run != nil || s.phones.activityOnly || s.phones.agentAwake {
		t.Fatalf("the running backend kept %+v", s.agentAwake.prefs)
	}
}

func TestSystemProofChangesThePasswordWithoutLosingData(t *testing.T) {
	s, _ := accountResetServer(t)
	original := append([]byte(nil), s.account.key...)
	w := windowRequest(s, "POST", "/api/account/password", `{"password":"proof-test-password","confirm_password":"proof-test-password","system_proof":"`+s.systemProofs.mint()+`"}`, "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	s.account.lock()
	if err := s.account.unlock("proof-test-password"); err != nil {
		t.Fatal(err)
	}
	if string(original) != string(s.account.key) {
		t.Fatal("data key changed")
	}
	if err := s.account.withVault(context.Background(), false, func(db *vaultData) error {
		if len(db.Entries) != 1 {
			t.Fatal("vault lost")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// A proof from a browser session is refused even when minted.
	if w = request(s, "POST", "/api/account/password", s.origin, `{"password":"other-test-password","confirm_password":"other-test-password","system_proof":"`+s.systemProofs.mint()+`"}`, true); w.Code != 400 {
		t.Fatal("proof from a browser", w.Code)
	}
	// recovery-generate confirmed by the system.
	w = windowRequest(s, "POST", "/api/account/recovery-generate", `{"system_proof":"`+s.systemProofs.mint()+`"}`, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "recovery_key") {
		t.Fatal(w.Code, w.Body.String())
	}
}

// 修改密码's first step checks the current password and changes nothing; a
// wrong one waits like 解锁.
func TestVerifyPasswordChecksOnly(t *testing.T) {
	s, _ := accountResetServer(t)
	record := *s.account.record
	w := request(s, "POST", "/api/account/verify-password", s.origin, `{"password":"wrong-test-password"}`, true)
	if w.Code != 400 || !strings.Contains(w.Body.String(), "密码不正确") {
		t.Fatal("wrong password", w.Code, w.Body.String())
	}
	// At once again: throttled, even with the right password.
	if w = request(s, "POST", "/api/account/verify-password", s.origin, `{"password":"initial-test-password"}`, true); w.Code != 400 || !strings.Contains(w.Body.String(), "请稍后再试") {
		t.Fatal("not throttled", w.Code, w.Body.String())
	}
	s.account.mu.Lock()
	s.account.nextAttempt = time.Time{}
	s.account.mu.Unlock()
	if w = request(s, "POST", "/api/account/verify-password", s.origin, `{"password":"initial-test-password"}`, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if !reflect.DeepEqual(record, *s.account.record) || !s.account.view().Unlocked {
		t.Fatal("verifying changed the account")
	}
	// A system proof is not taken here: the save consumes it.
	proof := s.systemProofs.mint()
	if w = windowRequest(s, "POST", "/api/account/verify-password", `{"system_proof":"`+proof+`"}`, ""); w.Code != 400 {
		t.Fatal("proof accepted", w.Code, w.Body.String())
	}
	if !s.systemProofs.consume(proof) {
		t.Fatal("proof used up")
	}
	// Locked: refused.
	s.account.lock()
	if w = request(s, "POST", "/api/account/verify-password", s.origin, `{"password":"initial-test-password"}`, true); w.Code != http.StatusLocked {
		t.Fatal("locked", w.Code, w.Body.String())
	}
}

func TestSystemProofsAreShortLivedAndFew(t *testing.T) {
	now := time.Now()
	proofs := systemProofs{now: func() time.Time { return now }}
	first := proofs.mint()
	now = now.Add(systemProofLifetime)
	if proofs.consume(first) {
		t.Fatal("expired proof accepted")
	}
	var minted []string
	for range systemProofLimit + 1 {
		minted = append(minted, proofs.mint())
		now = now.Add(time.Second)
	}
	if proofs.consume(minted[0]) {
		t.Fatal("oldest proof kept beyond the limit")
	}
	if !proofs.consume(minted[len(minted)-1]) || proofs.consume(minted[len(minted)-1]) {
		t.Fatal("proof not single-use")
	}
}

func TestLauncherMintsSystemProofWithTheControllerToken(t *testing.T) {
	s, _ := accountResetServer(t)
	post := func(token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", s.origin+"/api/desktop-local/system-proof", strings.NewReader(`{"token":"`+token+`"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", s.origin)
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		return w
	}
	if w := post(strings.Repeat("0", 64)); w.Code != http.StatusUnauthorized {
		t.Fatal("proof without the token", w.Code)
	}
	w := post(s.token)
	var reply struct {
		Proof string `json:"proof"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &reply) != nil || !s.systemProofs.consume(reply.Proof) {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestAgentCannotResetOrDeleteTheAccount(t *testing.T) {
	for _, path := range []string{"/api/account/forgot-reset", "/api/account/delete"} {
		_, err := AgentRequest(context.Background(), filepath.Join(t.TempDir(), "config.json"), AgentTarget{}, "POST", path, strings.NewReader("{}"), "application/json", "")
		var agentErr *AgentError
		if !errors.As(err, &agentErr) || agentErr.Code != "user_action_required" {
			t.Fatal(path, err)
		}
	}
}

func TestAccountWipePythonScript(t *testing.T) {
	py := ""
	for _, candidate := range []string{"python3", "python"} {
		resolved, err := exec.LookPath(candidate)
		if err == nil && exec.Command(resolved, "-c", "import sys; raise SystemExit(0 if sys.version_info[0] == 3 else 1)").Run() == nil {
			py = resolved
			break
		}
	}
	if py == "" {
		t.Skip("python3 not found")
	}
	if out, err := exec.Command(py, "-m", "unittest", "account_wipe_test.py").CombinedOutput(); err != nil {
		t.Fatalf("account_wipe_test.py failed: %v\n%s", err, out)
	}
}

// Whatever a reviewed application keeps its data and sign-in in, caches
// aside, the clearing of all sign-ins looks at.
func TestAccountWipeCoversTheReviewedApplications(t *testing.T) {
	for plugin, review := range reviewedDesktopApps {
		for _, path := range slices.Concat(review.data, review.records) {
			if strings.HasPrefix(path, ".cache/") {
				continue
			}
			covered := false
			for place := path; place != "."; place = filepath.ToSlash(filepath.Dir(place)) {
				covered = covered || strings.Contains(accountWipeScript, `("work", "`+place+`", `)
			}
			if !covered {
				t.Errorf("%s: account_wipe.py does not look at ~/%s", plugin, path)
			}
		}
	}
}

func TestAccountWipeCommandRunsAsRootWithTheHomes(t *testing.T) {
	command := accountWipeCommand("/home/dev", "/home/browser")
	if !strings.HasPrefix(command, "exec sudo -n /usr/bin/python3 -I -c ") || !strings.HasSuffix(command, " /home/dev /home/browser") {
		t.Fatal(command)
	}
}

// The desktop gateway carries this window's proof to whichever computer the
// window shows: a keyless reset or deletion never goes to another computer,
// nor from cage agent on this one, even with the window's cookie.
func TestGatewayKeepsAccountResetAndDeleteOnThisComputer(t *testing.T) {
	hits := 0
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits++; w.WriteHeader(200) }))
	defer upstream.Close()
	s := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.remote = newDesktopGateway(s.profile, &gatewayLocalFixture{endpoint: upstream})
	t.Cleanup(s.remote.close)
	d := s.remote.desktop
	session := &remotehost.Session{Origin: upstream.URL, Client: upstream.Client(), Transport: upstream.Client().Transport, Context: ctx,
		Manifest: remotehost.PublicManifest{Platform: "linux", InstanceID: strings.Repeat("c", 64)}}
	send := func(path, initiator string) int {
		r := httptest.NewRequest(http.MethodPost, s.origin+path, strings.NewReader(`{"scope":"account","password":"initial-test-password"}`))
		r.Header.Set("Origin", s.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(connectionHeader, "conn-1")
		if initiator != "" {
			r.Header.Set(jobInitiatorHeader, initiator)
		}
		r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
		r.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)})
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		return w.Code
	}
	for _, mode := range []string{"remote", "local"} {
		d.mu.Lock()
		d.active = &desktopTarget{id: "conn-1", mode: mode, ctx: ctx, cancel: cancel, session: session}
		d.generation = "conn-1"
		d.mu.Unlock()
		for _, path := range []string{"/api/account/forgot-reset", "/api/account/delete"} {
			if mode == "remote" {
				if code := send(path, ""); code != http.StatusForbidden {
					t.Errorf("%s to another computer from the window: %d", path, code)
				}
			}
			if code := send(path, jobInitiatorAgent); code != http.StatusForbidden {
				t.Errorf("%s by cage agent (%s): %d", path, mode, code)
			}
		}
	}
	if hits != 0 {
		t.Fatalf("%d refused requests reached a backend", hits)
	}
}

// A browser or a phone reaches this computer's controller through the
// desktop gateway, whose local transport adds the window proof to every
// request. Where the system has no sign-in (Linux) the account name stands in
// for it, so such a session changed the password and made a new recovery key
// with the name alone (live test 12-13, F2). The window keeps that way; the
// browser keeps the password's.
func TestGatewayTakesTheAccountNameOnlyFromThisComputersWindow(t *testing.T) {
	previous := systemSignInMissing
	systemSignInMissing = func() bool { return true }
	t.Cleanup(func() { systemSignInMissing = previous })
	// This computer's controller, reached as the gateway reaches it.
	c, _ := accountResetServer(t)
	c.token, c.session = strings.Repeat("c", 64), strings.Repeat("d", 64)
	upstream := httptest.NewUnstartedServer(nil)
	c.origin = fmt.Sprintf("http://localhost:%d", upstream.Listener.Addr().(*net.TCPAddr).Port)
	upstream.Config.Handler = c.handler()
	upstream.Start()
	t.Cleanup(upstream.Close)
	jar, _ := cookiejar.New(nil)
	controller, _ := url.Parse(c.origin)
	jar.SetCookies(controller, []*http.Cookie{
		{Name: c.cookieName(), Value: c.session, Path: "/"},
		{Name: c.cookieName() + "-desktop", Value: trustedViewProof(c.token), Path: "/"},
	})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	session, err := remotehost.LocalSession(ctx, c.origin, remotehost.PublicManifest{Platform: runtime.GOOS, InstanceID: strings.Repeat("c", 64)}, jar)
	if err != nil {
		t.Fatal(err)
	}
	// The desktop entry, showing this computer.
	g := testServer(t)
	g.remote = newDesktopGateway(g.profile, &gatewayLocalFixture{endpoint: upstream})
	t.Cleanup(g.remote.close)
	d := g.remote.desktop
	d.mu.Lock()
	d.active = &desktopTarget{id: "conn-1", mode: "local", ctx: ctx, cancel: cancel, session: session}
	d.generation = "conn-1"
	d.mu.Unlock()
	send := func(path, body string, window bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, g.origin+path, strings.NewReader(body))
		r.Header.Set("Origin", g.origin)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(connectionHeader, "conn-1")
		r.AddCookie(&http.Cookie{Name: g.cookieName(), Value: g.session})
		if window {
			r.AddCookie(&http.Cookie{Name: g.cookieName() + "-desktop", Value: trustedViewProof(g.token)})
		}
		w := httptest.NewRecorder()
		g.handler().ServeHTTP(w, r)
		return w
	}
	const name = `"username":"林间工作室"`
	record := *c.account.record
	// A browser session with the name alone: refused, nothing changes.
	for path, body := range map[string]string{
		"/api/account/password":          `{` + name + `,"password":"browser-test-password","confirm_password":"browser-test-password"}`,
		"/api/account/recovery-generate": `{` + name + `}`,
	} {
		if w := send(path, body, false); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), errProofLocalOnly.Error()) {
			t.Errorf("%s by name from a browser: %d %s", path, w.Code, w.Body.String())
		}
	}
	if !reflect.DeepEqual(record, *c.account.record) {
		t.Fatal("a browser changed the account by name")
	}
	if err := c.account.checkPassword("initial-test-password"); err != nil {
		t.Fatal("password changed from a browser", err)
	}
	// The password still works from a browser.
	if w := send("/api/account/recovery-generate", `{"password":"initial-test-password"}`, false); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "recovery_key") {
		t.Fatal("recovery key by password from a browser", w.Code, w.Body.String())
	}
	// The window keeps the name where the system has no sign-in.
	if w := send("/api/account/password", `{`+name+`,"password":"window-test-password","confirm_password":"window-test-password"}`, true); w.Code != http.StatusOK {
		t.Fatal("password by name from the window", w.Code, w.Body.String())
	}
	if err := c.account.checkPassword("window-test-password"); err != nil {
		t.Fatal("window's new password", err)
	}
}

// 删除账户 with all data rotates the device identity in place: the Linux
// accounts stay, as the kept base template was built with them; the
// hostname changes. A profile naming other accounts left the next
// environment's services without a user (exit status 217).
func TestDeleteAllRotatesTheGuestIdentityKeepingItsAccounts(t *testing.T) {
	s := &Server{profile: t.TempDir()}
	old, err := guestprofile.Create(s.profile, guestprofile.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.rotateGuestIdentity(); err != nil {
		t.Fatal(err)
	}
	next, err := guestprofile.Load(s.profile)
	if err != nil || next == nil {
		t.Fatalf("profile after rotation: %v, %v", next, err)
	}
	if next.Username != old.Username || next.BrowserUsername != old.BrowserUsername || next.WorkHome != old.WorkHome || next.BrowserHome != old.BrowserHome {
		t.Fatalf("accounts changed: %+v -> %+v", old.Options, next.Options)
	}
	if next.Hostname == old.Hostname {
		t.Fatalf("hostname kept: %s", next.Hostname)
	}
	// No saved profile: nothing to rotate, nothing written.
	empty := &Server{profile: t.TempDir()}
	if err := empty.rotateGuestIdentity(); err != nil {
		t.Fatal(err)
	}
	if p, _ := guestprofile.Load(empty.profile); p != nil {
		t.Fatal("a profile was written where none was saved")
	}
}
