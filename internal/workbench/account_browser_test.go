package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// 添加账号 → 账号浏览器 (upstream 3fef1ebc): an account without a sign-in,
// named by its number, that no launch picks until it is signed in.
func TestAccountBrowserCanBeCreatedBeforeLogin(t *testing.T) {
	s := testServer(t)
	const endpoint = "/api/claude-account-browsers"
	if response := request(s, "POST", endpoint, "https://example.org", `{}`, true); response.Code != http.StatusForbidden {
		t.Fatalf("cross-origin browser profile creation: %d", response.Code)
	}
	var profiles []desktopEntry
	for range 2 {
		response := request(s, "POST", endpoint, s.origin, `{}`, true)
		var entry desktopEntry
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &entry) != nil {
			t.Fatalf("cannot create browser profile: %d %s", response.Code, response.Body.String())
		}
		if !entry.BrowserProfile || entry.AccountBound || entry.Label != "" || entry.Number == 0 || entry.AccountID != entry.ID {
			t.Fatalf("browser profile was not saved as a numbered, unbound account: %+v", entry)
		}
		profiles = append(profiles, entry)
	}
	if profiles[0].ID == profiles[1].ID || profiles[0].Number == profiles[1].Number {
		t.Fatal("two account browsers share a profile ID or account number")
	}
	list, err := s.loadClaudeAccounts()
	if err != nil || len(list.Accounts) != 2 || list.PendingLogin != "" {
		t.Fatal("persistent browser drafts must not rely on the active login slot")
	}
	selection, err := s.selectClaudeAccount("auto", false, "")
	if err != nil || selection.ID != "" {
		t.Fatal("unbound browser drafts changed the default Code launch")
	}
	account := list.find(profiles[0].ID)
	if account == nil || account.Enabled || account.guestID() != profiles[0].ID {
		t.Fatal("an unverified account became eligible for scheduling or lost its guest profile")
	}
	// The guest reads these names; installed names carry no product name.
	command, err := s.routeAccountCommand(context.Background(), account.ID, "true")
	if err != nil || !strings.Contains(command, "ACCOUNT_BROWSER="+accountBrowserOpener) ||
		!strings.Contains(command, "LOGIN_OWNER="+profiles[0].ID) || strings.Contains(command, "CAGE_") {
		t.Fatalf("unbound Code authentication did not select the permanent browser: %q %v", command, err)
	}
	// The environment's default login and an account on a manual network
	// have one too: the default login's is 普通终端's, the manual network's
	// runs in its numbered Desktop's display, whose network it is.
	desktop, terminal := strings.Repeat("e", 24), strings.Repeat("f", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{TerminalBrowser: terminal, Accounts: []claudeAccount{
		{ID: strings.Repeat("d", 24), Source: "default", Email: "d@example.org", Enabled: true, Status: "ready"},
		{ID: strings.Repeat("c", 24), Source: "managed", ProfileID: strings.Repeat("c", 24), Email: "c@example.org", Enabled: true, Status: "ready",
			DesktopDedicatedNetwork: true, DesktopInstanceID: desktop},
	}}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []struct{ account, display string }{{strings.Repeat("d", 24), terminal}, {strings.Repeat("c", 24), desktop}} {
		response := request(s, "POST", endpoint, s.origin, `{"account_id":"`+want.account+`"}`, true)
		var entry desktopEntry
		if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &entry) != nil || entry.ID != want.display || !entry.BrowserProfile {
			t.Fatalf("%s got no browser of its own: %d %s", want.account, response.Code, response.Body.String())
		}
	}
	list, err = s.loadClaudeAccounts()
	if err != nil {
		t.Fatal("an account browser of the default login or a manual network does not load again:", err)
	}
	if a := list.find(strings.Repeat("d", 24)); a == nil || a.Source != "default" || a.BrowserProfile || list.TerminalBrowser != terminal {
		t.Fatalf("the default login's browser: %+v", a)
	}
	if a := list.find(strings.Repeat("c", 24)); a == nil || !a.DesktopDedicatedNetwork || a.BrowserInstanceID != desktop {
		t.Fatalf("the manual network's browser: %+v", a)
	}
}

// A manual network is named after the display its browser runs in: one of
// another name is not made for it.
func TestManualNetworkBrowserKeepsItsDisplay(t *testing.T) {
	s := testServer(t)
	id, other := strings.Repeat("c", 24), strings.Repeat("b", 24)
	list := claudeAccountList{Accounts: []claudeAccount{
		{ID: id, Source: "managed", ProfileID: id, Email: "c@example.org", Status: "ready", DesktopDedicatedNetwork: true},
		{ID: other, Source: "managed", ProfileID: other, Email: "b@example.org", Status: "ready", DesktopInstanceID: id},
	}}
	if _, err := s.configureAccountBrowser(&list, accountBrowserInput{AccountID: id}); !errors.Is(err, errAccountBrowserManualNetwork) {
		t.Fatalf("a manual network got a display of another name: %v %+v", err, list.find(id))
	}
	list.Accounts[1].DesktopInstanceID = ""
	if got, err := s.configureAccountBrowser(&list, accountBrowserInput{AccountID: id}); err != nil || got != id {
		t.Fatalf("a manual network's display: %q %v", got, err)
	}
}

// A new account's route is the pair chosen in 添加账号; a route the running
// core lacks waits for the user, as for 开始授权.
func TestAccountBrowserRouteIsConfirmedBeforeItIsAdded(t *testing.T) {
	running := true
	s, ids := routeApplyServer(t, &running)
	body := `{"proxy_node_id":"` + ids["qa"] + `","proxy_via_id":"` + ids["hk"] + `"}`
	w := request(s, "POST", "/api/claude-account-browsers", s.origin, body, true)
	if w.Code != http.StatusConflict || w.Header().Get("X-Cage-Recovery") != accountRouteConfirm {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	if list, _ := s.loadClaudeAccounts(); len(list.Accounts) != 1 || s.jobs.snapshot().ID != "" {
		t.Fatalf("added before the user agreed: %+v", list.Accounts)
	}
	// A 前置 that is a Ferry node is refused; nothing goes out another way.
	bad := `{"proxy_node_id":"` + ids["qa"] + `","proxy_via_id":"` + ids["🇯🇵 JP"] + `","confirm_apply":true}`
	if w := windowRequest(s, "POST", "/api/claude-account-browsers", bad, ""); w.Code == http.StatusOK {
		t.Fatal("a Ferry 前置 was accepted")
	}
	body = `{"proxy_node_id":"` + ids["qa"] + `","proxy_via_id":"` + ids["hk"] + `","confirm_apply":true}`
	// cage agent's answer is not the user's (review L2).
	if w := windowRequest(s, "POST", "/api/claude-account-browsers", body, jobInitiatorAgent); w.Code != http.StatusConflict || w.Header().Get("X-Cage-Recovery") != accountRouteConfirm {
		t.Fatal(w.Code, w.Header(), w.Body.String())
	}
	if list, _ := s.loadClaudeAccounts(); len(list.Accounts) != 1 || s.jobs.snapshot().ID != "" {
		t.Fatalf("added on cage agent's answer: %+v", list.Accounts)
	}
	w = windowRequest(s, "POST", "/api/claude-account-browsers", body, "")
	var reply struct {
		desktopEntry
		ApplyJob string `json:"apply_job"`
	}
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.ApplyJob == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	if done := awaitJobIdle(t, &s.jobs); done.ID != reply.ApplyJob || done.Error != "" {
		t.Fatalf("%+v", done)
	}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	a := list.find(reply.AccountID)
	if a == nil || !a.BrowserProfile || a.ProxyNodeID != ids["qa"] || a.ProxyViaID != ids["hk"] || a.Enabled {
		t.Fatalf("saved: %+v", a)
	}
	if err := s.accountRouteApplied(a.route()); err != nil {
		t.Fatalf("the core lacks the new account's route: %v", err)
	}
}

// One 「应用账号线路？」 names the closing windows, and the restart when there
// is one. An account whose Desktop runs, with or without its own browser,
// changes its route only after the user agreed to close it (version
// B; cage-7d, 2026-12-03: also for an account without a browser, and
// for the restored default Desktop signed in as the account). Every Desktop
// that runs as the account closes; one that does not keeps the route as it
// was.
func TestAccountRouteClosesTheAccountWindowsFirst(t *testing.T) {
	own := "desktop-" + routeAccountA + ".service"
	for _, tc := range []struct {
		name      string
		core      bool
		browser   bool
		instance  string   // DesktopInstanceID
		browserAt string   // BrowserInstanceID, when not the Desktop's
		restored  bool     // signed in to the restored default Desktop
		units     []string // running
		stops     string
		recovery  string
		failure   error // its own Desktop did not close
		all       error // none of the running ones closed
	}{
		{"browser restart", true, true, routeAccountA, "", false, []string{own}, "stop:" + routeAccountA, accountRouteConfirmRestartClose, errAccountBrowserClose, errAccountBrowserClose},
		{"browser no core", false, true, routeAccountA, "", false, []string{own}, "stop:" + routeAccountA, accountRouteConfirmClose, errAccountBrowserClose, errAccountBrowserClose},
		{"desktop restart", true, false, routeAccountA, "", false, []string{own}, "stop:" + routeAccountA, accountRouteConfirmRestartCloseDesktop, errAccountDesktopClose, errAccountDesktopClose},
		{"desktop no core", false, false, routeAccountA, "", false, []string{own}, "stop:" + routeAccountA, accountRouteConfirmCloseDesktop, errAccountDesktopClose, errAccountDesktopClose},
		{"earlier desktop", false, false, "", "", false, []string{own}, "stop:" + routeAccountA, accountRouteConfirmCloseDesktop, errAccountDesktopClose, errAccountDesktopClose},
		// An account on the default Desktop: the question and the failures
		// name the default Desktop, and its browser in a display of its own
		// when that runs.
		{"default desktop", true, false, "default", "", false, []string{"desktop-session.service"}, "stop:default", accountRouteConfirmRestartClose + accountRouteConfirmDefaultOnly, errRestoredDefaultClose, errRestoredDefaultClose},
		{"default desktop and browser", true, true, "default", routeAccountA, false, []string{own, "desktop-session.service"}, "stop:" + routeAccountA + ",stop:default", accountRouteConfirmRestartClose + accountRouteConfirmBrowserDefault, errAccountBrowserClose, errAccountBrowserDefaultClose},
		{"default desktop, browser closed", false, true, "default", routeAccountA, false, []string{"desktop-session.service"}, "stop:" + routeAccountA + ",stop:default", accountRouteConfirmClose + accountRouteConfirmDefaultOnly, errRestoredDefaultClose, errRestoredDefaultClose},
		{"default desktop closed, browser open", false, true, "default", routeAccountA, false, []string{own}, "stop:" + routeAccountA + ",stop:default", accountRouteConfirmClose, errAccountBrowserClose, errAccountBrowserClose},
		// The restored default Desktop runs as the account too: the question
		// and the failures name it (review S4).
		{"restored default", false, false, routeAccountA, "", true, []string{own, "desktop-session.service"}, "stop:" + routeAccountA + ",stop:default", accountRouteConfirmCloseDesktop + accountRouteConfirmDefault, errAccountDesktopClose, errAccountDesktopsClose},
		{"restored default browser", true, true, routeAccountA, "", true, []string{own, "desktop-session.service"}, "stop:" + routeAccountA + ",stop:default", accountRouteConfirmRestartClose + accountRouteConfirmDefault, errAccountBrowserClose, errAccountBrowserDesktopsClose},
		{"restored default only", false, false, routeAccountA, "", true, []string{"desktop-session.service"}, "stop:" + routeAccountA + ",stop:default", accountRouteConfirmClose + accountRouteConfirmDefaultOnly, errRestoredDefaultClose, errRestoredDefaultClose},
	} {
		t.Run(tc.name, func(t *testing.T) {
			running := tc.core
			s, ids := routeApplyServer(t, &running)
			list := claudeAccountList{Accounts: []claudeAccount{
				{ID: routeAccountA, Source: "managed", Email: "a@example.test", Status: "ready", Enabled: true, BrowserProfile: tc.browser, DesktopInstanceID: tc.instance, BrowserInstanceID: tc.browserAt},
			}}
			if tc.restored {
				list.RestoredDefault = &restoredDefaultDesktop{AccountID: routeAccountA}
			}
			if err := s.saveClaudeAccounts(list); err != nil {
				t.Fatal(err)
			}
			unitOf := map[string]string{routeAccountA: own, "default": "desktop-session.service"}
			// The account's units, stopped unless the case runs them.
			states := map[string]string{own: "inactive"}
			if tc.restored || tc.instance == "default" {
				states["desktop-session.service"] = "inactive"
			}
			for _, unit := range tc.units {
				states[unit] = "active"
			}
			s.desktopUnitState = func(unit string) (string, error) {
				state, ok := states[unit]
				if !ok {
					t.Errorf("unit %s", unit)
					return "inactive", nil
				}
				return state, nil
			}
			var calls []string
			stop := func(context.Context, string) error { return nil }
			s.desktopAction = func(ctx context.Context, id string, _ claudeAccount, action string) error {
				calls = append(calls, action+":"+id)
				if exit := accountExit(t, s); exit != [2]string{} {
					t.Errorf("route changed before the windows closed: %v", exit)
				}
				return stop(ctx, unitOf[id])
			}
			closes := func(_ context.Context, unit string) error { states[unit] = "inactive"; return nil }
			change := map[string]any{"action": "update", "id": routeAccountA, "proxy_node_id": ids["qa"], "proxy_via_id": ids["hk"]}
			asks := func(want string) {
				t.Helper()
				w := changeAccounts(s, change)
				if w.Code != http.StatusConflict || w.Header().Get("X-Cage-Recovery") != want {
					t.Fatal(w.Code, w.Header(), w.Body.String())
				}
				if strings.Contains(w.Body.String(), "请先关闭该账号的 Desktop") {
					t.Fatal("old refusal")
				}
				if got := accountExit(t, s); got != [2]string{} || len(calls) != 0 || s.jobs.snapshot().ID != "" {
					t.Fatalf("changed before the user agreed: %v %v", got, calls)
				}
			}
			asks(tc.recovery)
			change["confirm_apply"] = true
			asks(tc.recovery)
			if tc.core {
				delete(change, "confirm_apply")
				change["confirm_close"] = true
				asks(tc.recovery)
				change["confirm_apply"] = true
			} else {
				change["confirm_close"] = true
			}

			// cage agent's answer is not the user's: nothing closes (review
			// L2).
			if w := agentChangeAccounts(s, change); w.Code != http.StatusConflict || w.Header().Get("X-Cage-Recovery") != tc.recovery || len(calls) != 0 {
				t.Fatal(w.Code, w.Header(), w.Body.String(), calls)
			}

			// Windows that do not close keep the route as it was.
			stop = func(context.Context, string) error { return errors.New("ssh") }
			if w := changeAccounts(s, change); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), tc.all.Error()) {
				t.Fatal(w.Code, w.Body.String())
			}
			if strings.Join(calls, ",") != tc.stops {
				t.Fatalf("not every Desktop was asked to close: %v", calls)
			}
			stop = func(context.Context, string) error { return nil } // stays active
			if w := changeAccounts(s, change); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), tc.all.Error()) {
				t.Fatal(w.Code, w.Body.String())
			}
			if len(tc.units) > 1 {
				// One of the two closes, the other does not.
				for _, last := range []bool{false, true} {
					for unit := range states {
						states[unit] = "active"
					}
					stop = func(ctx context.Context, unit string) error {
						if (unit == tc.units[len(tc.units)-1]) == last {
							return errors.New("ssh")
						}
						return closes(ctx, unit)
					}
					// The one that stayed open is named.
					want := tc.failure
					if last {
						want = errRestoredDefaultClose
					}
					if w := changeAccounts(s, change); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), want.Error()) {
						t.Fatal(w.Code, w.Body.String())
					}
				}
				for unit := range states {
					states[unit] = "active"
				}
			}
			if got := accountExit(t, s); got != [2]string{} || s.jobs.snapshot().ID != "" {
				t.Fatalf("changed with its windows open: %v", got)
			}

			calls = nil
			stop = closes
			job := applyJobOf(t, changeAccounts(s, change))
			if strings.Join(calls, ",") != tc.stops {
				t.Fatalf("calls %v", calls)
			}
			for unit, state := range states {
				if state != "inactive" {
					t.Fatalf("%s still %s", unit, state)
				}
			}
			if got := accountExit(t, s); got != [2]string{ids["qa"], ids["hk"]} {
				t.Fatalf("not saved: %v", got)
			}
			if tc.core != (job != "") {
				t.Fatalf("job %q", job)
			}
			if job != "" {
				if done := awaitJobIdle(t, &s.jobs); done.ID != job || done.Error != "" {
					t.Fatalf("%+v", done)
				}
			}
		})
	}
}

// A browser added without a name takes its identity's, like any other
// sign-in; a conflict names the card the identity belongs to.
func TestAccountBrowserDraftIsNamedWhenItSignsIn(t *testing.T) {
	id, otherID := strings.Repeat("a", 24), strings.Repeat("c", 24)
	list := claudeAccountList{Accounts: []claudeAccount{
		{ID: id, Source: "managed", BrowserProfile: true, DesktopInstanceID: id},
		{ID: otherID, Source: "managed", Label: "工作", Email: "other@example.org", Organization: "example"},
	}}
	if changed, _, _ := list.bindDesktop(id, claudeGuestSnapshot{LoggedIn: true, Email: "Other@example.org", Organization: "example"}); !changed ||
		list.Accounts[0].Label != "" || list.Accounts[0].DesktopConflict != otherID {
		t.Fatalf("another card's identity: %+v", list.Accounts[0])
	}
	if changed, _, _ := list.bindDesktop(id, claudeGuestSnapshot{LoggedIn: true, Email: "new@example.org", Organization: "example"}); !changed ||
		list.Accounts[0].Label != "new@example.org" || list.Accounts[0].DesktopConflict != "" || list.Accounts[0].DesktopStatus != "ready" {
		t.Fatalf("not named by its identity: %+v", list.Accounts[0])
	}
	// A name the user gave stays.
	list.Accounts[0] = claudeAccount{ID: id, Source: "managed", Label: "备用", BrowserProfile: true, DesktopInstanceID: id}
	if list.bindDesktop(id, claudeGuestSnapshot{LoggedIn: true, Email: "new@example.org", Organization: "example"}); list.Accounts[0].Label != "备用" {
		t.Fatalf("renamed: %+v", list.Accounts[0])
	}
}

// An account without its own browser keeps the earlier rule: its Desktop is
// closed by hand first.
func TestAccountBrowserBindingPreservesExitAndProfile(t *testing.T) {
	s := testServer(t)
	id, node, otherID := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("c", 24)
	browser := claudeAccount{ID: id, Source: "managed", BrowserProfile: true, DesktopInstanceID: id, ProxyNodeID: node, Label: "工作"}
	other := claudeAccount{ID: otherID, Source: "managed", Email: "other@example.org", Organization: "example"}
	list := claudeAccountList{Accounts: []claudeAccount{browser, other}}
	duplicate := claudeGuestSnapshot{LoggedIn: true, Email: other.Email, Organization: other.Organization}
	if _, err := s.archiveCodeReading(context.Background(), &list, id, duplicate); !errors.Is(err, errAccountBrowserTaken) {
		t.Fatal("Code accepted another account's identity in this browser")
	}
	if changed, dest, restart := list.bindDesktop(id, duplicate); !changed || dest != id || restart ||
		list.Accounts[0].DesktopStatus != "identity_conflict" || list.Accounts[0].DesktopConflict != otherID {
		t.Fatal("Desktop login conflict moved or restarted the account browser, or did not name the other card")
	}
	snapshot := claudeGuestSnapshot{LoggedIn: true, Email: "work@example.org", Organization: "example"}
	if changed, dest, restart := list.bindDesktop(id, snapshot); !changed || dest != id || restart || list.Accounts[0].DesktopConflict != "" {
		t.Fatal("Desktop login did not bind the existing profile in place")
	}
	// Once bound, another identity is a conflict with no card to name.
	stranger := claudeGuestSnapshot{LoggedIn: true, Email: "stranger@example.org", Organization: "example"}
	if changed, _, _ := list.bindDesktop(id, stranger); !changed || list.Accounts[0].DesktopStatus != "identity_conflict" || list.Accounts[0].DesktopConflict != "" {
		t.Fatalf("conflict: %+v", list.Accounts[0])
	}
	if _, err := s.archiveCodeReading(context.Background(), &list, id, stranger); !errors.Is(err, errAccountBrowserIdentity) {
		t.Fatal("Code accepted a stranger's identity in a bound browser")
	}
	if changed, _, _ := list.bindDesktop(id, snapshot); !changed || list.Accounts[0].DesktopStatus != "ready" {
		t.Fatal("the own identity did not clear the conflict")
	}
	if err := s.archiveDefaultIfAvailable(t.Context(), &list, snapshot, time.Now(), true); err != nil {
		t.Fatal(err)
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	list, err := s.loadClaudeAccounts()
	if err != nil || list.find(id) == nil || !list.find(id).CodeUnlinked || list.find(id).guestID() != id {
		t.Fatalf("default login discovery displaced the independent Code profile: %v", err)
	}
	if _, err := s.archiveCodeReading(t.Context(), &list, otherID, snapshot); err == nil {
		t.Fatal("another guest's Code login took over the independent profile")
	}
	selected, err := s.archiveCodeReading(context.Background(), &list, id, snapshot)
	if err != nil || selected.ID != id || selected.GuestID != id {
		t.Fatal("Code login did not use the account already bound by Desktop")
	}
	saved, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	got := saved.find(id)
	if got == nil || got.Email != snapshot.Email || got.CodeUnlinked || !got.BrowserProfile ||
		got.ProxyNodeID != node || got.DesktopInstanceID != id || got.Label != browser.Label {
		t.Fatal("binding changed the saved Chromium directory, name or exit")
	}
}

// 浏览器运行中 on a card: only a window of the account's own browser, not its
// Desktop alone (cage-7d, 2026-12-03). The inspection script reports the
// marker desktop-auth-browser.py keeps while a window of it is open.
func TestAccountBrowserWindowIsReportedApartFromDesktop(t *testing.T) {
	for _, script := range []string{desktopInspection, cage.AccountBrowserSupportScript()} {
		if !strings.Contains(script, `"browser-window"`) {
			t.Fatal("the browser window marker is not shared by the browser and the inspection")
		}
	}
	if !strings.Contains(desktopWatch, `"browser-window"`) {
		t.Fatal("the watcher does not wake the catalog when the browser window opens or closes")
	}
	var seen map[string]desktopObservation
	if err := json.Unmarshal([]byte(`{"a":{"running":true,"browser_running":true},"b":{"running":true}}`), &seen); err != nil {
		t.Fatal(err)
	}
	if !seen["a"].BrowserRunning || seen["b"].BrowserRunning {
		t.Fatalf("%+v", seen)
	}
}

// Accounts saved before the browser had its own record keep working after an
// upgrade: the browser of a numbered Desktop's account is that display's, and
// the next save records it. Accounts without a browser stay as they were.
func TestAccountBrowserRecordsFromBeforeTheirOwnInstanceMigrate(t *testing.T) {
	s := testServer(t)
	browser, plain, instance := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("c", 24)
	saved := `{"accounts":[` +
		`{"id":"` + browser + `","source":"managed","status":"ready","email":"work@example.org","organization":"example","browser_profile":true,"desktop_instance_id":"` + instance + `"},` +
		`{"id":"` + plain + `","source":"managed","status":"ready","email":"home@example.org","organization":"example","desktop_instance_id":"` + plain + `"}]}`
	if err := os.WriteFile(filepath.Join(s.profile, "claude-accounts.json"), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if a := list.find(browser); a.BrowserInstanceID != instance || !a.BrowserProfile || a.DesktopInstanceID != instance {
		t.Fatalf("the browser lost its display: %+v", a)
	}
	if a := list.find(plain); a.BrowserProfile || a.BrowserInstanceID != "" {
		t.Fatalf("an account without a browser got one on load: %+v", a)
	}
	if entry := list.desktopEntry(instance); !entry.BrowserProfile || entry.BrowserStandalone || entry.AccountID != browser {
		t.Fatalf("the shared display is no longer the account's Desktop and browser: %+v", entry)
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(s.profile, "claude-accounts.json"))
	var written struct {
		Accounts []map[string]any `json:"accounts"`
	}
	if err != nil || json.Unmarshal(data, &written) != nil || written.Accounts[0]["browser_instance_id"] != instance || written.Accounts[1]["browser_instance_id"] != nil {
		t.Fatalf("the browser's display was not saved: %s %v", data, err)
	}
	command, err := s.routeAccountCommand(t.Context(), browser, "true")
	if err != nil || !strings.Contains(command, "LOGIN_OWNER="+instance) {
		t.Fatalf("Code no longer signs in in the account's browser: %q %v", command, err)
	}
	command, err = s.routeAccountCommand(t.Context(), plain, "true")
	if err != nil || !strings.Contains(command, "LOGIN_OWNER="+plain) || strings.Contains(command, "ACCOUNT_BROWSER=") {
		t.Fatalf("an account without a browser changed its launch: %q %v", command, err)
	}
	// Records that no account can hold are refused, not repaired.
	for _, bad := range []string{
		`{"id":"` + plain + `","source":"managed","status":"signed_out","browser_instance_id":"default"}`,
		`{"id":"` + plain + `","source":"managed","status":"signed_out","browser_profile":true,"browser_instance_id":"` + instance + `","desktop_instance_id":"` + plain + `"}`,
		`{"id":"` + plain + `","source":"managed","status":"signed_out","browser_profile":true,"browser_instance_id":"default"}`,
	} {
		if err := os.WriteFile(filepath.Join(s.profile, "claude-accounts.json"), []byte(`{"accounts":[`+bad+`]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := s.loadClaudeAccounts(); err == nil {
			t.Fatalf("accepted %s", bad)
		}
	}
}

// Deleting the numbered Desktop keeps the account's browser on its display,
// with its sign-ins and site data; a new Desktop opens on it again.
func TestBrowserSurvivesDesktopRemovalAndRecreation(t *testing.T) {
	s := testServer(t)
	id, instance := strings.Repeat("a", 24), strings.Repeat("b", 24)
	list := claudeAccountList{Accounts: []claudeAccount{{ID: id, Source: "managed", BrowserProfile: true, DesktopInstanceID: instance}}}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	list, err := s.loadClaudeAccounts()
	if err != nil || !list.deleteDesktop(instance) {
		t.Fatal("the numbered Desktop was not deleted", err)
	}
	if err = s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	list, err = s.loadClaudeAccounts()
	if err != nil || list.hasDesktop(instance) || !list.find(id).BrowserProfile || list.find(id).BrowserInstanceID != instance {
		t.Fatal("deleting Desktop removed the account's browser", err)
	}
	if entry := list.desktopEntry(instance); !entry.BrowserStandalone || !entry.BrowserProfile || entry.AccountID != id {
		t.Fatalf("the browser's display is not listed as a browser of its own: %+v", entry)
	}
	command, err := s.routeAccountCommand(t.Context(), id, "true")
	if err != nil || !strings.Contains(command, "LOGIN_OWNER="+instance) {
		t.Fatal("Code lost its original browser after deleting Desktop", err)
	}
	entry, err := list.createDesktop(id)
	if err != nil || entry.ID != instance || !entry.BrowserProfile || entry.BrowserStandalone {
		t.Fatal("recreated Desktop lost the original browser", err)
	}
}

// The delete of a numbered Desktop whose account's browser shares the display
// asks the environment to keep the browser's data (persistent profile). While
// the account signs in in that browser, the Desktop is not deleted.
func TestDesktopDeleteKeepsTheAccountBrowser(t *testing.T) {
	s := testServer(t)
	id, instance := strings.Repeat("a", 24), strings.Repeat("b", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: id, Source: "managed", BrowserProfile: true, DesktopInstanceID: instance}}}); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	var deleted claudeAccount
	s.desktopAction = func(_ context.Context, target string, a claudeAccount, action string) error {
		if action != "delete" || target != instance {
			t.Errorf("unexpected %s of %s", action, target)
		}
		deleted = a
		return nil
	}
	login := newTerminalSession(nil)
	login.id, login.kind, login.claudeAccountID = "1234567890abcdef", "claude-login", id
	s.terminals.sessions = map[string]*terminalSession{login.id: login}
	if w := request(s, "DELETE", "/api/desktop-instances/"+instance, s.origin, "", true); w.Code != http.StatusConflict ||
		!strings.Contains(w.Body.String(), errAccountBrowserDeleteLogin.Error()) || deleted.ID != "" {
		t.Fatal("deleted during the sign-in", w.Code, w.Body.String())
	}
	if list, err := s.loadClaudeAccounts(); err != nil || list.find(id).DesktopInstanceID != instance {
		t.Fatal("the Desktop left the registry during the sign-in", err)
	}
	s.terminals.sessions = map[string]*terminalSession{}
	if w := request(s, "DELETE", "/api/desktop-instances/"+instance, s.origin, "", true); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	if !deleted.BrowserProfile || deleted.BrowserInstanceID != instance {
		t.Fatalf("the delete would have cleared the browser's data: %+v", deleted)
	}
	list, err := s.loadClaudeAccounts()
	if err != nil || list.find(id).DesktopInstanceID != "" || list.find(id).BrowserInstanceID != instance {
		t.Fatal("the registry did not keep the browser apart from the deleted Desktop", err)
	}
}

// The default login keeps its browser's display when its exit is removed
// (BrowserProfile false). A Desktop of it on that display, made after the
// exit went or there before, is deleted as persistent: the browser's Chromium
// data and keyring stay, and the record still names the display. A sign-in
// of the default login runs in 普通终端's browser then, so it does not hold
// the delete off.
func TestDesktopDeleteKeepsTheBrowserOfTheDefaultLoginWithoutExit(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(fmt.Sprint("desktop_before=", shared), func(t *testing.T) {
			s := testServer(t)
			id, display, node := strings.Repeat("a", 24), strings.Repeat("b", 24), strings.Repeat("e", 24)
			a := claudeAccount{ID: id, Source: "default", Email: "default@example.test", Status: "ready", ProxyNodeID: node, BrowserProfile: true, BrowserInstanceID: display}
			if shared {
				a.DesktopInstanceID = display
			}
			if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{a}}); err != nil {
				t.Fatal(err)
			}
			// The exit is removed.
			list, err := s.loadClaudeAccounts()
			if err != nil {
				t.Fatal(err)
			}
			list.find(id).ProxyNodeID = ""
			if err := s.saveClaudeAccounts(list); err != nil {
				t.Fatal(err)
			}
			list, err = s.loadClaudeAccounts()
			if got := list.find(id); err != nil || got.BrowserProfile || got.BrowserInstanceID != display {
				t.Fatalf("precondition: the default login without exit keeps its display with the browser off: %+v %v", got, err)
			}
			if !shared {
				w := request(s, "POST", "/api/desktop-instances", s.origin, `{"account_id":"`+id+`"}`, true)
				var entry desktopEntry
				if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &entry) != nil || entry.ID != display {
					t.Fatalf("precondition: the new Desktop is on the browser's display: %d %s", w.Code, w.Body.String())
				}
			}
			if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
				t.Fatal(err)
			}
			login := newTerminalSession(nil)
			login.id, login.kind, login.claudeAccountID = "1234567890abcdef", "claude-login", id
			s.terminals.sessions = map[string]*terminalSession{login.id: login}
			var deleted claudeAccount
			calls := 0
			s.desktopAction = func(_ context.Context, target string, a claudeAccount, action string) error {
				if action != "delete" || target != display {
					t.Errorf("unexpected %s of %s", action, target)
				}
				deleted, calls = a, calls+1
				return nil
			}
			if w := request(s, "DELETE", "/api/desktop-instances/"+display, s.origin, "", true); w.Code != http.StatusOK || calls != 1 {
				t.Fatal("delete", w.Code, w.Body.String(), calls)
			}
			if profile := desktopProfile(display, deleted, "delete"); profile != "persistent" {
				t.Fatalf("the delete runs %s and would clear the browser's Chromium data and keyring: %+v", profile, deleted)
			}
			list, err = s.loadClaudeAccounts()
			if got := list.find(id); err != nil || got.DesktopInstanceID != "" || got.BrowserInstanceID != display {
				t.Fatalf("the record lost the browser's display: %+v %v", got, err)
			}
		})
	}
}

// Only a display no browser is named on is deleted whole (legacy).
func TestDesktopProfileKeepsEveryBrowserDisplay(t *testing.T) {
	display, other := strings.Repeat("b", 24), strings.Repeat("c", 24)
	for _, c := range []struct {
		instance string
		account  claudeAccount
		action   string
		want     string
	}{
		{display, claudeAccount{}, "delete", "legacy"},
		{display, claudeAccount{BrowserInstanceID: other}, "delete", "legacy"},
		{display, claudeAccount{BrowserInstanceID: display}, "delete", "persistent"},
		{display, claudeAccount{BrowserProfile: true, BrowserInstanceID: display}, "delete", "persistent"},
		{display, claudeAccount{}, "start", "persistent"},
		{display, claudeAccount{BrowserProfile: true, BrowserInstanceID: display}, "browser", "persistent"},
		{"default", claudeAccount{}, "restore-default", "legacy"},
	} {
		if got := desktopProfile(c.instance, c.account, c.action); got != c.want {
			t.Errorf("%s of %s for %+v: %s, want %s", c.action, c.instance, c.account, got, c.want)
		}
	}
}

// A first Code sign-in reserves an account and its browser, never a numbered
// Desktop; two sign-ins never share one. A sign-in that finished while the
// workbench was away is read once after it starts, also with manual quota
// checks only.
func TestCodeLoginReservesIndependentBrowsersAndRecoversAfterRestart(t *testing.T) {
	for _, manual := range []bool{false, true} {
		t.Run(fmt.Sprint("manual=", manual), func(t *testing.T) {
			s := testServer(t)
			node, via := strings.Repeat("e", 24), strings.Repeat("f", 24)
			if manual {
				list, _ := s.loadClaudeAccounts()
				list.Scheduling.ManualUsageOnly = true
				if err := s.saveClaudeAccounts(list); err != nil {
					t.Fatal(err)
				}
			}
			var ids []string
			for i := range 2 {
				selection, err := s.selectClaudeAccount("", true, "")
				if err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					list, _ := s.loadClaudeAccounts()
					list.PendingProxyNode, list.PendingProxyVia = node, via
					if err := s.saveClaudeAccounts(list); err != nil {
						t.Fatal(err)
					}
				}
				a, err := s.prepareAccountBrowser(selection.ID, selection.GuestID)
				if err != nil || !a.browserDraft() || a.ID != selection.ID || a.BrowserInstanceID != selection.ID || a.DesktopInstanceID != "" {
					t.Fatal("new Code login did not reserve its own browser", err, a)
				}
				if i == 0 && (a.ProxyNodeID != node || a.ProxyViaID != via) {
					t.Fatalf("the sign-in left its chosen route: %+v", a)
				}
				ids = append(ids, a.ID)
			}
			list, err := s.loadClaudeAccounts()
			if err != nil || ids[0] == ids[1] || list.PendingLogin != "" || list.PendingProxyNode != "" || list.desktopCount() != 1 {
				t.Fatal("independent logins shared a pending slot or created numbered Desktops", err)
			}
			if again, err := s.prepareAccountBrowser(ids[0], ids[0]); err != nil || again.BrowserInstanceID != ids[0] {
				t.Fatal("signing in again did not reuse the account's browser", err)
			}
			s.ready = true
			s.claudeAccounts.probe = func(_ context.Context, id string) (claudeGuestSnapshot, error) {
				if id != ids[0] {
					t.Error("probed another profile")
				}
				return claudeGuestSnapshot{LoggedIn: true, Email: "team@example.org", Organization: "team"}, nil
			}
			s.pollClaudeAccounts(list)
			s.activities.Wait()
			list, err = s.loadClaudeAccounts()
			if err != nil || list.find(ids[0]).Status != "ready" || !list.find(ids[1]).browserDraft() {
				t.Fatal("restart failed to recover the verified identity in its own browser", err)
			}
			list.find(ids[1]).BrowserInstanceID = ids[0]
			if list.validateDesktopBindings() == nil {
				t.Fatal("two accounts could claim the same browser")
			}
		})
	}
}

// An account on a manual network signs in in a browser of its own too, on
// the display its network is named after.
func TestPrepareAccountBrowserGivesManualNetworkItsBrowser(t *testing.T) {
	s := testServer(t)
	manual := strings.Repeat("a", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: manual, Source: "managed", Status: "signed_out", DesktopDedicatedNetwork: true}}}); err != nil {
		t.Fatal(err)
	}
	a, err := s.prepareAccountBrowser(manual, manual)
	if err != nil || !a.BrowserProfile || a.BrowserInstanceID != manual || !a.DesktopDedicatedNetwork {
		t.Fatalf("a manual-network account got no browser of its own: %+v %v", a, err)
	}
	if _, err := s.prepareAccountBrowser(strings.Repeat("b", 24), strings.Repeat("b", 24)); !errors.Is(err, errAccountBrowserRecord) {
		t.Fatal("a sign-in that is no longer pending got an account", err)
	}
}

// An account on the default Desktop gets a browser display of its own; its
// windows close together before its route changes.
func TestDefaultDesktopAccountBrowserHasItsOwnDisplay(t *testing.T) {
	s := testServer(t)
	id := strings.Repeat("a", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: id, Source: "managed", Status: "ready", Email: "a@example.org", DesktopInstanceID: "default"}}}); err != nil {
		t.Fatal(err)
	}
	a, err := s.prepareAccountBrowser(id, id)
	if err != nil || !a.BrowserProfile || a.BrowserInstanceID != id || a.DesktopInstanceID != "default" {
		t.Fatalf("%+v %v", a, err)
	}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	units := accountDesktopUnits(&list, *list.find(id))
	if len(units) != 2 || units[0].unit != "desktop-"+id+".service" || units[1].unit != "desktop-session.service" {
		t.Fatalf("%+v", units)
	}
	if entry := list.desktopEntry("default"); entry.BrowserProfile {
		t.Fatal("the default Desktop's display was said to run the account's browser")
	}
	if entry := list.desktopEntry(id); !entry.BrowserProfile || !entry.BrowserStandalone {
		t.Fatalf("%+v", entry)
	}
}

// 返回授权页 reopens only an active sign-in's page, in the account's browser.
func TestAccountBrowserResumeNeedsAnActiveLogin(t *testing.T) {
	s := testServer(t)
	id := strings.Repeat("a", 24)
	a := claudeAccount{ID: id, Source: "managed", BrowserProfile: true, BrowserInstanceID: id}
	var resumed []string
	s.accountBrowserResume = func(_ context.Context, a claudeAccount) error {
		resumed = append(resumed, a.BrowserInstanceID)
		return nil
	}
	if err := s.resumeAccountBrowserLogin(t.Context(), a); !errors.Is(err, errAccountBrowserResume) || len(resumed) != 0 {
		t.Fatal("resumed without a sign-in", err)
	}
	login := newTerminalSession(nil)
	login.id, login.kind, login.claudeAccountID, login.loginGuestID = "1234567890abcdef", "claude-login", id, id
	s.terminals.sessions = map[string]*terminalSession{login.id: login}
	if err := s.resumeAccountBrowserLogin(t.Context(), a); err != nil || len(resumed) != 1 || resumed[0] != id {
		t.Fatal("the active sign-in was not resumed", err)
	}
}

// An account from before account browsers gets its browser on the display of
// its numbered Desktop when that Desktop next starts; the Desktop then serves
// it (persistent), on a manual network too. With two registered accounts
// neither is the CLI's only account (soleCodeAccount; the single-account case
// is in TestCLIKeepsDefaultConfigForPreviouslyArchivedLogin).
func TestDesktopStartGivesItsAccountTheBrowser(t *testing.T) {
	s := testServer(t)
	plain, manual := strings.Repeat("a", 24), strings.Repeat("b", 24)
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{
		{ID: plain, Source: "managed", Status: "ready", Email: "a@example.org", DesktopInstanceID: plain},
		{ID: manual, Source: "managed", Status: "ready", Email: "b@example.org", DesktopInstanceID: manual, DesktopDedicatedNetwork: true},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.instanceDir(), "cage-running.json"), map[string]int{"pid": os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	started := map[string]claudeAccount{}
	s.desktopAction = func(_ context.Context, instance string, a claudeAccount, action string) error {
		if action != "start" {
			t.Errorf("unexpected %s", action)
		}
		started[instance] = a
		return nil
	}
	for _, id := range []string{plain, manual} {
		if w := request(s, "POST", "/api/desktop-instances/"+id+"/start", s.origin, "{}", true); w.Code != http.StatusOK && w.Code != http.StatusAccepted {
			t.Fatal(w.Code, w.Body.String())
		}
		if done := awaitJobIdle(t, &s.jobs); done.Error != "" {
			t.Fatal(done.Error)
		}
	}
	if a := started[plain]; !a.BrowserProfile || a.BrowserInstanceID != plain {
		t.Fatalf("the Desktop started without its account's browser: %+v", a)
	}
	if a := started[manual]; !a.BrowserProfile || a.BrowserInstanceID != manual || !a.DesktopDedicatedNetwork {
		t.Fatalf("a manual network's Desktop started without its browser: %+v", a)
	}
	list, err := s.loadClaudeAccounts()
	if err != nil || !list.find(plain).BrowserProfile || !list.find(manual).BrowserProfile {
		t.Fatal("the registry did not record the browser", err)
	}
}
