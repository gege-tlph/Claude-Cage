package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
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
	// A default account has no browser of its own.
	if err := s.saveClaudeAccounts(claudeAccountList{Accounts: []claudeAccount{{ID: strings.Repeat("d", 24), Source: "default", Email: "d@example.org"}}}); err != nil {
		t.Fatal(err)
	}
	response := request(s, "POST", endpoint, s.origin, `{"account_id":"`+strings.Repeat("d", 24)+`"}`, true)
	if response.Code == http.StatusOK || !strings.Contains(response.Body.String(), errAccountBrowserAccount.Error()) {
		t.Fatalf("the default account got a browser: %d %s", response.Code, response.Body.String())
	}
}

// A new account's route is the pair chosen in 添加账号; a route the running
// core lacks waits for the user, as for 开始授权 (user, 2026-12-01).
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
// changes its route only after the user agreed to close it (user, 2026-12-03,
// version B; cage-7d, 2026-12-03: also for an account without a browser, and
// for the restored default Desktop signed in as the account). Every Desktop
// that runs as the account closes; one that does not keeps the route as it
// was.
func TestAccountRouteClosesTheAccountWindowsFirst(t *testing.T) {
	own := "desktop-" + routeAccountA + ".service"
	for _, tc := range []struct {
		name     string
		core     bool
		browser  bool
		instance string   // DesktopInstanceID
		restored bool     // signed in to the restored default Desktop
		units    []string // running
		stops    string
		recovery string
		failure  error // its own Desktop did not close
		all      error // none of the running ones closed
	}{
		{"browser restart", true, true, routeAccountA, false, []string{own}, "stop:" + routeAccountA, accountRouteConfirmRestartClose, errAccountBrowserClose, errAccountBrowserClose},
		{"browser no core", false, true, routeAccountA, false, []string{own}, "stop:" + routeAccountA, accountRouteConfirmClose, errAccountBrowserClose, errAccountBrowserClose},
		{"desktop restart", true, false, routeAccountA, false, []string{own}, "stop:" + routeAccountA, accountRouteConfirmRestartCloseDesktop, errAccountDesktopClose, errAccountDesktopClose},
		{"desktop no core", false, false, routeAccountA, false, []string{own}, "stop:" + routeAccountA, accountRouteConfirmCloseDesktop, errAccountDesktopClose, errAccountDesktopClose},
		{"earlier desktop", false, false, "", false, []string{own}, "stop:" + routeAccountA, accountRouteConfirmCloseDesktop, errAccountDesktopClose, errAccountDesktopClose},
		{"default desktop", true, false, "default", false, []string{"desktop-session.service"}, "stop:default", accountRouteConfirmRestartCloseDesktop, errAccountDesktopClose, errAccountDesktopClose},
		// The restored default Desktop runs as the account too: the question
		// and the failures name it (review S4).
		{"restored default", false, false, routeAccountA, true, []string{own, "desktop-session.service"}, "stop:" + routeAccountA + ",stop:default", accountRouteConfirmCloseDesktop + accountRouteConfirmDefault, errAccountDesktopClose, errAccountDesktopsClose},
		{"restored default browser", true, true, routeAccountA, true, []string{own, "desktop-session.service"}, "stop:" + routeAccountA + ",stop:default", accountRouteConfirmRestartClose + accountRouteConfirmDefault, errAccountBrowserClose, errAccountBrowserDesktopsClose},
		{"restored default only", false, false, routeAccountA, true, []string{"desktop-session.service"}, "stop:" + routeAccountA + ",stop:default", accountRouteConfirmCloseDesktop + accountRouteConfirmDefault, errRestoredDefaultClose, errRestoredDefaultClose},
	} {
		t.Run(tc.name, func(t *testing.T) {
			running := tc.core
			s, ids := routeApplyServer(t, &running)
			list := claudeAccountList{Accounts: []claudeAccount{
				{ID: routeAccountA, Source: "managed", Email: "a@example.test", Status: "ready", Enabled: true, BrowserProfile: tc.browser, DesktopInstanceID: tc.instance},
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
