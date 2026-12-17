package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestClaudeAccountPanelConcurrentWindowsAndLock(t *testing.T) {
	s := testServer(t)
	accountID := strings.Repeat("a", 24)
	list := claudeAccountList{Accounts: []claudeAccount{{ID: accountID, Label: "原名称", Enabled: true, Status: "ready"}}}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, mutation := range []string{`"label":"工作"`, `"enabled":false`} {
		wg.Add(1)
		go func(mutation string) {
			defer wg.Done()
			w := request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"update","id":"`+accountID+`",`+mutation+`}`, true)
			if w.Code != http.StatusOK {
				t.Errorf("update: %d %s", w.Code, w.Body)
			}
		}(mutation)
	}
	wg.Wait()
	list, err := s.loadClaudeAccounts()
	if err != nil || len(list.Accounts) != 1 || list.Accounts[0].Enabled || list.Accounts[0].Label != "工作" {
		t.Fatalf("lost concurrent edit: %+v %v", list, err)
	}
	a := list.Accounts[0]
	w := request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"update","id":"`+a.ID+`","label":"已归档","enabled":false}`, true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	reopened := &Server{profile: s.profile}
	list, err = reopened.loadClaudeAccounts()
	if err != nil || list.Accounts[0].Enabled || list.Accounts[0].Label != "已归档" {
		t.Fatalf("updated settings did not persist: %+v %v", list, err)
	}
	w = request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"update","id":"`+a.ID+`","enabled":true}`, true)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"enabled":true`) {
		t.Fatal(w.Code, w.Body)
	}
	s.account.lock()
	if w = request(s, "GET", "/api/claude-accounts", "", "", true); w.Code != http.StatusLocked {
		t.Fatal("locked Cage exposed account data", w.Code)
	}
}

func TestClaudeAccountOnlyEmptyRegistryFallsBack(t *testing.T) {
	s := testServer(t)
	if id, err := s.selectClaudeAccount("", false, ""); err != nil || id.ID != "" {
		t.Fatalf("existing user compatibility: %q %v", id, err)
	}
	list := claudeAccountList{Accounts: []claudeAccount{{ID: strings.Repeat("a", 24), Label: "A", Enabled: true, Status: "pending"}}}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	if _, err := s.selectClaudeAccount("", false, ""); err == nil {
		t.Fatal("unsigned managed account silently switched to legacy")
	}
	list.Accounts[0].Enabled = false
	list.Accounts[0].Status = "ready"
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	// The only account able to run is used although it doesn't take part
	// in allocation; it is never replaced by the legacy default login.
	if id, err := s.selectClaudeAccount("", false, ""); err != nil || id.ID != list.Accounts[0].ID {
		t.Fatalf("only usable account: %+v %v", id, err)
	}
	two := list
	two.Accounts = append(two.Accounts, claudeAccount{ID: strings.Repeat("b", 24), Label: "B", Status: "ready", Email: "b@example.org"})
	if err := s.saveClaudeAccounts(two); err != nil {
		t.Fatal(err)
	}
	if _, err := s.selectClaudeAccount("", false, ""); !errors.Is(err, errNoClaudeAllocation) || !strings.Contains(err.Error(), "未参与分配") {
		t.Fatalf("two accounts outside allocation must ask the user: %v", err)
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	if id, err := s.selectClaudeAccount(list.Accounts[0].ID, true, ""); err != nil || id.ID != list.Accounts[0].ID {
		t.Fatalf("cannot reauthenticate paused profile: %q %v", id, err)
	}
	if err := os.WriteFile(filepath.Join(s.profile, "claude-accounts.json"), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.selectClaudeAccount("", false, ""); err == nil {
		t.Fatal("corrupt registry silently switched to legacy")
	}
}

func TestClaudeGuestIdentityAndPartialQuota(t *testing.T) {
	now := time.Unix(1700000000, 0)
	list := claudeAccountList{Accounts: []claudeAccount{{ID: "one"}, {ID: "two"}}}
	first := claudeGuestSnapshot{LoggedIn: true, Email: "Work@example.org", Organization: "work", Quota: &claudeQuota{
		FiveHour: &claudeWindow{UsedPercentage: 80, ResetsAt: now.Add(time.Hour).Unix()}, SevenDay: &claudeWindow{UsedPercentage: 100, ResetsAt: now.Add(48 * time.Hour).Unix()}, ObservedAt: now.Unix(),
	}}
	_ = list.observe("one", first, now)
	_ = list.observe("two", first, now)
	if list.Accounts[0].Status != "ready" || list.Accounts[1].Status != "duplicate" || list.Accounts[1].Quota != nil {
		t.Fatalf("same signed-in subscription counted twice: %+v", list)
	}
	first.Quota = &claudeQuota{FiveHour: &claudeWindow{UsedPercentage: 32, ResetsAt: now.Add(3 * time.Hour).Unix()}, ObservedAt: now.Add(time.Hour).Unix()}
	_ = list.observe("one", first, now.Add(time.Hour))
	// A batched response can also carry an older weekly window together
	// with the new short-window timestamp.
	first.Quota.SevenDay = &claudeWindow{UsedPercentage: 100, ResetsAt: now.Add(48 * time.Hour).Unix(), ObservedAt: now.Unix()}
	_ = list.observe("one", first, now.Add(time.Hour))
	if list.Accounts[0].Quota.SevenDay.ObservedAt != now.Unix() {
		t.Fatal("missing weekly window updated its timestamp")
	}
	if _, eligible := list.Accounts[0].headroom(now.Add(time.Hour)); eligible {
		t.Fatal("stale exhausted weekly window became available")
	}
	if score, eligible := list.Accounts[0].headroom(now.Add(49 * time.Hour)); !eligible || score != -1 {
		t.Fatal("reset became a fabricated live reading", score, eligible)
	}
	first.Email = "new@example.org"
	_ = list.observe("one", first, now.Add(time.Hour))
	if list.Accounts[0].Status != "changed" || list.Accounts[0].Quota == nil || list.Accounts[0].Email != "work@example.org" {
		t.Fatal("silent replacement of a bound identity", list.Accounts[0])
	}
}

func TestClaudeAllocationReadsGuestWithoutOpeningPanel(t *testing.T) {
	s := testServer(t)
	list := claudeAccountList{Accounts: []claudeAccount{
		{ID: strings.Repeat("a", 24), Label: "A", Enabled: true, Status: "ready", Email: "a@example.org"},
		{ID: strings.Repeat("b", 24), Label: "B", Enabled: true, Status: "ready", Email: "b@example.org"},
		{ID: strings.Repeat("c", 24), Label: "C", Enabled: false, Status: "ready"},
	}}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var calls int
	read := func(ctx context.Context, ids []string) (map[string]claudeGuestQuota, error) {
		calls++
		if !sort.StringsAreSorted(ids) || len(ids) != 2 {
			t.Fatalf("expected one batch of participating profiles: %v", ids)
		}
		q := claudeQuota{FiveHour: &claudeWindow{UsedPercentage: 100, ResetsAt: now.Add(time.Hour).Unix()}, ObservedAt: now.Unix()}
		return map[string]claudeGuestQuota{
			ids[0]: {claudeQuota: q, Identity: claudeIdentityHash("a@example.org", "")},
			ids[1]: {claudeQuota: q, Identity: claudeIdentityHash("someoneelse@example.org", "")},
		}, nil
	}
	want := list.Accounts[1].ID
	id, err := s.allocateClaudeAccount(list, "", read)
	if err != nil || id.ID != want || calls != 1 {
		t.Fatalf("did not react to A's new quota or accepted another identity's reading: %q %v", id, err)
	}
	id, err = s.allocateClaudeAccount(list, "", func(context.Context, []string) (map[string]claudeGuestQuota, error) {
		return nil, errors.New("VM temporarily unavailable")
	})
	if err != nil || id.ID != want {
		t.Fatalf("guest failure erased confirmed exhaustion: %q %v", id, err)
	}
	saved, _ := s.loadClaudeAccounts()
	if saved.Accounts[1].Quota != nil || saved.Accounts[0].Quota.FiveHour.UsedPercentage != 100 {
		t.Fatal("new observations did not persist with their source identity")
	}
}

func TestClaudeAccountRotationReservesActiveSessions(t *testing.T) {
	list := claudeAccountList{Accounts: []claudeAccount{{ID: "one", Enabled: true, Status: "ready"}, {ID: "two", Enabled: true, Status: "ready"}}}
	now := time.Now()
	if id := pickClaudeAccount(list, map[string]int{"one": 1}, nil, "two", "", now); id != "two" {
		t.Fatal("did not account for occupied terminal", id)
	}
	if id := pickClaudeAccount(list, nil, nil, "one", "", now); id != "two" {
		t.Fatal("equal profiles did not rotate", id)
	}
	if id := pickClaudeAccount(list, nil, map[string]bool{"two": true}, "one", "", now); id != "one" {
		t.Fatal("assigned profile currently signing in", id)
	}
}

func TestClaudeQuotaWireFormat(t *testing.T) {
	var q claudeGuestQuota
	if err := json.Unmarshal([]byte(`{"identity":"digest","five_hour":{"used_percentage":39,"resets_at":150},"observed_at":100}`), &q); err != nil || q.FiveHour == nil || q.FiveHour.UsedPercentage != 39 || q.Identity != "digest" {
		t.Fatalf("guest/host envelope mismatch: %+v %v", q, err)
	}
}

func TestClaudeProjectAffinityYieldsToAvailabilityAndLoad(t *testing.T) {
	s := testServer(t)
	list := claudeAccountList{Accounts: []claudeAccount{
		{ID: strings.Repeat("a", 24), Enabled: true, Status: "ready"},
		{ID: strings.Repeat("b", 24), Enabled: true, Status: "ready"},
	}}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	noReadings := func(context.Context, []string) (map[string]claudeGuestQuota, error) { return nil, nil }
	a, b := list.Accounts[0].ID, list.Accounts[1].ID
	s.noteClaudeSelection(a, "/project")
	check := func(project, want string) {
		t.Helper()
		if id, err := s.allocateClaudeAccount(list, project, noReadings); err != nil || id.ID != want {
			t.Fatalf("project %q selected %q, want %q (%v)", project, id, want, err)
		}
	}
	check("/project", a)
	check("/other", b)
	if id := pickClaudeAccount(list, map[string]int{a: 1}, nil, a, a, time.Now()); id != b {
		t.Fatal("affinity overrode a busier terminal", id)
	}
	list.Accounts[0].Enabled = false
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	check("/project", b)
	list.Accounts[0].Enabled = true
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	s.claudeAccounts.recent["/project"] = claudeProjectPick{id: a, at: time.Now().Add(-2 * claudeProjectAffinity)}
	check("/project", b)
}

func TestClaudeDraftCancellationRespectsAdmissionsAndBoundIdentities(t *testing.T) {
	s := testServer(t)
	draft, guest := strings.Repeat("a", 24), strings.Repeat("b", 24)
	list := claudeAccountList{Accounts: []claudeAccount{{ID: draft, ProfileID: guest, Label: "新账号", Status: "pending", Enabled: true}}}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	var discarded []string
	s.claudeAccounts.discardProfile = func(_ context.Context, id string) error {
		for _, lock := range []interface {
			TryLock() bool
			Unlock()
		}{&s.op, &s.claudeAccounts.mu} {
			if !lock.TryLock() {
				t.Error("the guest call ran while cancellation still held its locks")
				continue
			}
			lock.Unlock()
		}
		discarded = append(discarded, id)
		return errors.New("guest unavailable")
	}
	cancel := func(want int) {
		t.Helper()
		w := request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"cancel","id":"`+draft+`"}`, true)
		if w.Code != want {
			t.Fatalf("cancel got %d, want %d: %s", w.Code, want, w.Body)
		}
	}
	// A login has selected its profile but not yet published its terminal.
	s.op.Lock()
	cancel(409)
	s.op.Unlock()
	s.terminals.sessions = map[string]*terminalSession{"login": {claudeAccountID: draft, kind: "claude-login"}}
	cancel(409)
	delete(s.terminals.sessions, "login")
	s.claudeAccounts.mu.Lock()
	poll := s.claudeAccounts.claim(draft)
	s.claudeAccounts.mu.Unlock()
	cancel(409)
	s.claudeAccounts.finish(draft, poll, nil)
	cancel(200)
	cancel(200)
	if len(discarded) != 1 || discarded[0] != guest {
		t.Fatal("cancelled draft did not discard its login directory once", discarded)
	}
	if id, err := s.selectClaudeAccount("", false, ""); err != nil || id.ID != "" {
		t.Fatalf("cancelling the last draft did not restore existing behavior: %q %v", id, err)
	}
	list.Accounts[0].Email = "original@example.org"
	list.Accounts[0].Status = "signed_out"
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	cancel(409)
	kept, _ := s.loadClaudeAccounts()
	if kept.find(draft) == nil || len(discarded) != 1 {
		t.Fatal("cancellation removed a previously bound identity")
	}
}

func TestClaudeAccountNumbersSurviveLegacyReorderAndRemoval(t *testing.T) {
	s := testServer(t)
	a, b, c := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("c", 24)
	original := claudeAccountList{Accounts: []claudeAccount{{ID: a}, {ID: b}}}
	if err := writePrivate(filepath.Join(s.profile, "claude-accounts.json"), original); err != nil {
		t.Fatal(err)
	}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if list.find(a).Number != 1 || list.find(b).Number != 2 {
		t.Fatal("legacy numbers did not follow the saved order")
	}
	list.Accounts[0], list.Accounts[1] = list.Accounts[1], list.Accounts[0]
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	list, err = s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if list.Accounts[0].Number != 2 || list.Accounts[1].Number != 1 {
		t.Fatal("reorder changed an account number")
	}
	list.Accounts = list.Accounts[1:]
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	list, err = s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	list.Accounts = append(list.Accounts, claudeAccount{ID: c})
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	list, err = s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if list.find(c).Number != 3 || list.find(a).Number != 1 {
		t.Fatal("new account reused a retired number")
	}
}

func TestClaudeAccountDeletionGuardsCleanupAndNoResurrection(t *testing.T) {
	s := testServer(t)
	bound := strings.Repeat("a", 24)
	desktop := strings.Repeat("d", 24)
	redirectOld := strings.Repeat("e", 24)
	defaultID := strings.Repeat("b", 24)
	emailA, orgA := "alice@example.org", "org-a"
	emailB, orgB := "bob@example.org", "org-b"
	list := claudeAccountList{
		Accounts: []claudeAccount{
			{ID: bound, Source: "managed", Label: "工作", Status: "ready", Enabled: true, Email: emailA, Organization: orgA, DesktopInstanceID: desktop, DesktopStatus: "ready"},
			{ID: defaultID, Source: "default", Label: emailB, Status: "ready", Enabled: true, Email: emailB, Organization: orgB},
		},
		DesktopLabels:    map[string]string{desktop: "工作桌面", "default": "主桌面"},
		DesktopRedirects: map[string]string{redirectOld: desktop},
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	deleteReq := func(id string, want int) {
		t.Helper()
		w := request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"delete","id":"`+id+`"}`, true)
		if w.Code != want {
			t.Fatalf("delete %s got %d, want %d: %s", id, w.Code, want, w.Body)
		}
	}
	if w := request(s, "POST", "/api/claude-accounts", "https://claude.ai", `{"action":"delete","id":"`+bound+`"}`, true); w.Code != http.StatusForbidden {
		t.Fatalf("cross-origin delete: %d", w.Code)
	}
	if w := request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"delete","id":"`+bound+`"}`, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated delete: %d", w.Code)
	}
	deleteReq("not-valid", http.StatusConflict)
	// Active operation blocks deletion.
	s.op.Lock()
	deleteReq(bound, http.StatusConflict)
	s.op.Unlock()
	// Active terminal blocks deletion.
	s.terminals.sessions = map[string]*terminalSession{"work": {claudeAccountID: bound, kind: "claude"}}
	deleteReq(bound, http.StatusConflict)
	delete(s.terminals.sessions, "work")
	// In-flight refresh blocks deletion.
	s.claudeAccounts.mu.Lock()
	poll := s.claudeAccounts.claim(bound)
	s.claudeAccounts.mu.Unlock()
	deleteReq(bound, http.StatusConflict)
	s.claudeAccounts.finish(bound, poll, nil)
	// Active mobile CLI turn blocks deletion.
	s.mobileCLI.mu.Lock()
	s.mobileCLI.active = map[string]*mobileRun{"turn-1": {cancel: func() {}, record: &mobileRecord{Account: claudeSelection{ID: bound}}}}
	s.mobileCLI.mu.Unlock()
	deleteReq(bound, http.StatusConflict)
	s.mobileCLI.mu.Lock()
	delete(s.mobileCLI.active, "turn-1")
	s.mobileCLI.mu.Unlock()

	// Deleting bound account cleans desktop label/redirect, preserves default label & LastNumber, and bumps catalog revision.
	beforeRev := s.desktopCatalogRevision.Load()
	deleteReq(bound, http.StatusOK)
	// Idempotent second delete succeeds.
	deleteReq(bound, http.StatusOK)
	if s.desktopCatalogRevision.Load() <= beforeRev {
		t.Fatal("delete did not advance desktopCatalogRevision")
	}
	stored, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if stored.find(bound) != nil || len(stored.Accounts) != 1 || stored.LastNumber != 2 {
		t.Fatalf("unexpected accounts after bound delete: %+v", stored)
	}
	if stored.DesktopLabels[desktop] != "" || stored.DesktopLabels["default"] != "主桌面" || len(stored.DesktopRedirects) != 0 {
		t.Fatalf("unexpected desktop metadata after account delete: %+v", stored)
	}

	// Deleting a default-sourced account dismisses passive rediscovery from ~/.claude.
	deleteReq(defaultID, http.StatusOK)
	stored, err = s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.Accounts) != 0 {
		t.Fatalf("expected empty account list: %+v", stored)
	}
	reading := claudeGuestSnapshot{LoggedIn: true, Email: emailB, Organization: orgB}
	if err := stored.observeDefault(reading, time.Now()); err != nil {
		t.Fatal(err)
	}
	if len(stored.Accounts) != 0 {
		t.Fatalf("deleted default account must not resurrect on passive discovery: %+v", stored.Accounts)
	}
	// Explicit re-login (e.g. Desktop bind or adding account) clears dismissal and adds cleanly.
	pendingDesktop, err := stored.createDesktop("")
	if err != nil {
		t.Fatal(err)
	}
	changed, _, _ := stored.bindDesktop(pendingDesktop.ID, reading)
	if !changed || len(stored.Accounts) != 1 || stored.Accounts[0].Email != emailB {
		t.Fatalf("explicit login must re-add previously deleted account: %+v", stored)
	}
	if len(stored.DismissedDefaults) != 1 || stored.DismissedDefaults[0] != claudeIdentityHash(emailA, orgA) {
		t.Fatalf("explicit login must undismiss only its own subject: %+v", stored.DismissedDefaults)
	}
}

// A draft's Desktop may run under an instance ID that is not its account ID
// (createDesktop on an ID conflict): undoing it checks the unit it runs as,
// and a running one keeps its record (review L1). The refusals have three
// parts (L3).
func TestClaudeDraftCancelChecksTheDesktopItRunsAs(t *testing.T) {
	s := testServer(t)
	draft, instance := strings.Repeat("a", 24), strings.Repeat("c", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: draft, Label: "新账号", Status: "pending", Enabled: true, BrowserProfile: true, DesktopInstanceID: instance}}}); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	s.claudeAccounts.discardProfile = func(context.Context, string) error { return nil }
	states := map[string]string{"desktop-" + instance + ".service": "active", "desktop-" + draft + ".service": "inactive"}
	s.desktopUnitState = func(unit string) (string, error) {
		state, ok := states[unit]
		if !ok {
			t.Errorf("unit %s", unit)
		}
		return state, nil
	}
	cancel := func(want string) {
		t.Helper()
		w := request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"cancel","id":"`+draft+`"}`, true)
		if want == "" && w.Code != http.StatusOK || want != "" && (w.Code == http.StatusOK || !strings.Contains(w.Body.String(), want)) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	cancel("撤销添加失败，原因是该账号的浏览器或 Desktop 仍在运行。解决建议：关闭账号浏览器后重试。")
	list, _ := s.loadClaudeAccounts()
	if list.find(draft) == nil {
		t.Fatal("the record of a running browser draft was deleted")
	}
	list.Accounts[0].BrowserProfile, list.Accounts[0].BrowserInstanceID = false, ""
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	cancel("撤销添加失败，原因是该账号的 Desktop 仍在运行。解决建议：关闭该账号的 Desktop 后重试。")
	states["desktop-"+instance+".service"] = "inactive"
	cancel("")
	if list, _ := s.loadClaudeAccounts(); list.find(draft) != nil {
		t.Fatal("the stopped draft stayed")
	}
}

// 撤销添加 with the draft's browser open (live test 12-13: the refusal came
// only after the question): the window is asked first; once the user agreed,
// the browser closes, then the draft goes. cage agent's consent does not
// count, and a browser that does not close keeps the draft.
func TestClaudeDraftCancelClosesItsBrowserOnceAgreed(t *testing.T) {
	s := testServer(t)
	draft, instance := strings.Repeat("a", 24), strings.Repeat("c", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: draft, Source: "managed", Status: "signed_out", BrowserProfile: true, DesktopInstanceID: instance}}}); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	s.claudeAccounts.discardProfile = func(context.Context, string) error { return nil }
	unit := "desktop-" + instance + ".service"
	states := map[string]string{unit: "active"}
	s.desktopUnitState = func(unit string) (string, error) {
		state, ok := states[unit]
		if !ok {
			t.Errorf("unit %s", unit)
		}
		return state, nil
	}
	var calls []string
	stop := func() error { return nil }
	s.desktopAction = func(_ context.Context, id string, _ claudeAccount, action string) error {
		calls = append(calls, action+":"+id)
		return stop()
	}
	refusal := "撤销添加失败，原因是该账号的浏览器或 Desktop 仍在运行。解决建议：关闭账号浏览器后重试。"
	kept := func(w *httptest.ResponseRecorder) {
		t.Helper()
		if w.Code != http.StatusConflict || w.Header().Get("X-Cage-Recovery") != draftCloseRecovery || !strings.Contains(w.Body.String(), refusal) {
			t.Fatal(w.Code, w.Header(), w.Body.String())
		}
		if list, _ := s.loadClaudeAccounts(); list.find(draft) == nil {
			t.Fatal("the draft was removed with its browser open")
		}
	}
	ask := map[string]any{"action": "cancel", "id": draft}
	agreed := map[string]any{"action": "cancel", "id": draft, "confirm_close": true}

	// Not agreed yet: nothing closes.
	kept(changeAccounts(s, ask))
	kept(agentChangeAccounts(s, agreed))
	if len(calls) != 0 {
		t.Fatalf("closed before the user agreed: %v", calls)
	}
	// Agreed, but the browser does not close, or stays open.
	stop = func() error { return errors.New("ssh") }
	kept(changeAccounts(s, agreed))
	stop = func() error { return nil }
	kept(changeAccounts(s, agreed))
	if strings.Join(calls, ",") != "stop:"+instance+",stop:"+instance {
		t.Fatalf("calls %v", calls)
	}
	// Agreed, and it closes: the draft goes.
	calls = nil
	stop = func() error { states[unit] = "inactive"; return nil }
	if w := changeAccounts(s, agreed); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	if list, _ := s.loadClaudeAccounts(); list.find(draft) != nil || strings.Join(calls, ",") != "stop:"+instance {
		t.Fatalf("draft kept or not closed: %v %v", list.Accounts, calls)
	}
}

// An account whose Desktop is the default Desktop, with its browser in a
// display of its own: deleting it or undoing its adding names what runs, the
// default Desktop when that is what runs.
func TestAccountOnTheDefaultDesktopNamesWhatRuns(t *testing.T) {
	id := strings.Repeat("a", 24)
	browserUnit, defaultUnit := "desktop-"+id+".service", "desktop-session.service"
	for _, tc := range []struct {
		browser, desktop bool
		remove, cancel   string
	}{
		{false, true, "删除账号失败，原因是默认 Desktop 正以此账号运行。解决建议：关闭默认 Desktop 后重试。",
			"撤销添加失败，原因是默认 Desktop 正以此账号运行。解决建议：关闭默认 Desktop 后重试。"},
		{true, true, "删除账号失败，原因是该账号的浏览器和默认 Desktop 仍在运行。解决建议：关闭账号浏览器和默认 Desktop 后重试。",
			"撤销添加失败，原因是该账号的浏览器和默认 Desktop 仍在运行。解决建议：关闭账号浏览器和默认 Desktop 后重试。"},
		{true, false, "删除账号失败，原因是该账号的浏览器或 Desktop 仍在运行。解决建议：关闭账号浏览器后重试。",
			"撤销添加失败，原因是该账号的浏览器或 Desktop 仍在运行。解决建议：关闭账号浏览器后重试。"},
	} {
		for _, draft := range []bool{false, true} {
			s := testServer(t)
			a := claudeAccount{ID: id, Number: 1, Source: "managed", Status: "ready", Email: "work@example.org", Organization: "work", Enabled: true,
				BrowserProfile: true, BrowserInstanceID: id, DesktopInstanceID: "default"}
			action, want := "delete", tc.remove
			if draft {
				a.Status, a.Email, a.Organization, a.Enabled = "signed_out", "", "", false
				action, want = "cancel", tc.cancel
			}
			if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{a}}); err != nil {
				t.Fatal(err)
			}
			if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
				t.Fatal(err)
			}
			s.claudeAccounts.discardProfile = func(context.Context, string) error { return nil }
			state := func(running bool) string {
				if running {
					return "active"
				}
				return "inactive"
			}
			states := map[string]string{browserUnit: state(tc.browser), defaultUnit: state(tc.desktop)}
			s.desktopUnitState = func(unit string) (string, error) {
				state, ok := states[unit]
				if !ok {
					t.Errorf("unit %s", unit)
				}
				return state, nil
			}
			w := request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"`+action+`","id":"`+id+`"}`, true)
			if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), want) {
				t.Errorf("%+v %s: %d %s", tc, action, w.Code, w.Body.String())
			}
			if list, _ := s.loadClaudeAccounts(); list.find(id) == nil {
				t.Errorf("%+v %s: removed while its windows run", tc, action)
			}
		}
	}
}

// Deleting an account names the Desktops that still run as it: its own, the
// restored default Desktop it is signed in to, or both (review S4, L3).
func TestDeleteAccountNamesTheDesktopsThatRun(t *testing.T) {
	id := strings.Repeat("a", 24)
	for _, tc := range []struct {
		own, restored, browser bool
		want                   string
	}{
		{true, false, false, "删除账号失败，原因是该账号的 Desktop 仍在运行。解决建议：关闭该账号的 Desktop 后重试。"},
		{true, false, true, "删除账号失败，原因是该账号的浏览器或 Desktop 仍在运行。解决建议：关闭账号浏览器后重试。"},
		{false, true, false, "删除账号失败，原因是默认 Desktop 正以此账号运行。解决建议：关闭默认 Desktop 后重试。"},
		{false, true, true, "删除账号失败，原因是默认 Desktop 正以此账号运行。解决建议：关闭默认 Desktop 后重试。"},
		{true, true, false, "删除账号失败，原因是该账号的 Desktop 和默认 Desktop 仍在运行。解决建议：关闭这两个 Desktop 后重试。"},
		{true, true, true, "删除账号失败，原因是该账号的浏览器、Desktop 和默认 Desktop 仍在运行。解决建议：关闭账号浏览器和默认 Desktop 后重试。"},
	} {
		s := testServer(t)
		if err := s.saveClaudeAccounts(claudeAccountList{
			Accounts:        []claudeAccount{{ID: id, Number: 1, Label: "工作", Email: "work@example.org", Organization: "work", Status: "ready", Enabled: true, BrowserProfile: tc.browser, DesktopInstanceID: id}},
			RestoredDefault: &restoredDefaultDesktop{AccountID: id},
		}); err != nil {
			t.Fatal(err)
		}
		if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
			t.Fatal(err)
		}
		state := func(running bool) string {
			if running {
				return "active"
			}
			return "inactive"
		}
		states := map[string]string{"desktop-" + id + ".service": state(tc.own), "desktop-session.service": state(tc.restored)}
		s.desktopUnitState = func(unit string) (string, error) { return states[unit], nil }
		w := request(s, "POST", "/api/claude-accounts", s.origin, `{"action":"delete","id":"`+id+`"}`, true)
		if w.Code == http.StatusOK || !strings.Contains(w.Body.String(), tc.want) {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
		if list, _ := s.loadClaudeAccounts(); list.find(id) == nil {
			t.Errorf("%+v: deleted while its Desktop runs", tc)
		}
	}
}
