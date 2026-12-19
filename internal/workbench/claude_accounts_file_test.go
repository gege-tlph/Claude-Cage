package workbench

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// v033File is claude-accounts.json as v0.3.3 reads it: its fields, its check
// of each account's browser, and, on save, only the fields it knows.
type v033File struct {
	Accounts []struct {
		ID                      string `json:"id"`
		Number                  uint32 `json:"number,omitempty"`
		Label                   string `json:"label,omitempty"`
		Source                  string `json:"source"`
		Status                  string `json:"status"`
		Email                   string `json:"email,omitempty"`
		Organization            string `json:"organization,omitempty"`
		ProfileID               string `json:"profile_id,omitempty"`
		ProxyNodeID             string `json:"proxy_node_id,omitempty"`
		ProxyViaID              string `json:"proxy_via_id,omitempty"`
		BrowserProfile          bool   `json:"browser_profile,omitempty"`
		BrowserInstanceID       string `json:"browser_instance_id,omitempty"`
		DesktopInstanceID       string `json:"desktop_instance_id,omitempty"`
		DesktopDedicatedNetwork bool   `json:"desktop_dedicated_network,omitempty"`
	} `json:"accounts"`
	LastNumber uint32 `json:"last_number,omitempty"`
}

// v033Reads reads the file as v0.3.3 does, refusing what it refuses.
func v033Reads(t *testing.T, s *Server) (v033File, error) {
	t.Helper()
	var file v033File
	data, err := os.ReadFile(filepath.Join(s.profile, "claude-accounts.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	for _, a := range file.Accounts {
		if a.BrowserProfile != (a.BrowserInstanceID != "") ||
			a.BrowserProfile && (!validClaudeID(a.BrowserInstanceID) || a.Source != "managed" || a.DesktopDedicatedNetwork ||
				validClaudeID(a.DesktopInstanceID) && a.DesktopInstanceID != a.BrowserInstanceID) {
			return file, errors.New("账号浏览器配置无效，请从备份恢复")
		}
	}
	return file, nil
}

// v033Saves reads the file and saves it again as v0.3.3 does.
func v033Saves(t *testing.T, s *Server) {
	t.Helper()
	file, err := v033Reads(t, s)
	if err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(filepath.Join(s.profile, "claude-accounts.json"), file); err != nil {
		t.Fatal(err)
	}
}

// The default login, an account on a manual network and a managed one each
// have a browser: v0.3.3 reads the file, and after it saved it the browsers
// open on the displays they had, with the sign-ins there.
func TestAccountBrowsersSurviveAnOlderVersion(t *testing.T) {
	s := testServer(t)
	managed, def, manual, exit := strings.Repeat("a", 24), strings.Repeat("d", 24), strings.Repeat("c", 24), strings.Repeat("e", 24)
	desktop, network := strings.Repeat("7", 24), strings.Repeat("6", 24)
	list := claudeAccountList{Accounts: []claudeAccount{
		{ID: managed, Number: 1, Source: "managed", Status: "ready", Email: "work@example.test", Organization: "o"},
		{ID: def, Number: 2, Source: "default", Status: "ready", Email: "home@example.test", Organization: "o", ProxyNodeID: exit, DesktopInstanceID: desktop},
		{ID: manual, Number: 3, Source: "managed", Status: "ready", Email: "lab@example.test", Organization: "o", DesktopDedicatedNetwork: true, DesktopInstanceID: network},
	}}
	for _, id := range []string{managed, def, manual} {
		if _, err := s.configureAccountBrowser(&list, accountBrowserInput{AccountID: id}); err != nil {
			t.Fatal(err)
		}
	}
	// 普通终端's browser, and a browser whose Desktop was deleted: both on
	// displays no other field names.
	list.ensureTerminalBrowser()
	terminal := list.TerminalBrowser
	if !list.deleteDesktop(desktop) {
		t.Fatal("the numbered Desktop was not deleted")
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	if a := list.find(def); !a.BrowserProfile || a.BrowserInstanceID != desktop {
		t.Fatalf("saving changed the caller's list: %+v", a)
	}
	want := map[string]string{managed: managed, def: desktop, manual: network}
	check := func(step string) {
		t.Helper()
		got, err := s.loadClaudeAccounts()
		if err != nil {
			t.Fatal(step, err)
		}
		for id, display := range want {
			if a := got.find(id); a.BrowserInstanceID != display || !a.BrowserProfile || a.DefaultDirectory != (id == def) {
				t.Fatalf("%s: the browser of %.4s changed: %+v", step, id, a)
			}
		}
		if got.TerminalBrowser != terminal {
			t.Fatalf("%s: 普通终端's browser moved: %q", step, got.TerminalBrowser)
		}
	}
	check("saved")
	file, err := v033Reads(t, s)
	if err != nil {
		t.Fatal("v0.3.3 refuses every account:", err)
	}
	if a := file.Accounts[0]; !a.BrowserProfile || a.BrowserInstanceID != managed {
		t.Fatalf("a managed account's browser left the fields v0.3.3 reads: %+v", a)
	}
	v033Saves(t, s)
	check("after v0.3.3 saved")
	// Saved again before any browser opens, the record stays.
	if list, err = s.loadClaudeAccounts(); err != nil {
		t.Fatal(err)
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	if _, err := v033Reads(t, s); err != nil {
		t.Fatal("v0.3.3 refuses the file saved after it:", err)
	}
	check("saved again")
	for id, display := range want {
		if a, err := s.accountBrowserForLink(id, false); err != nil || a.BrowserInstanceID != display {
			t.Fatalf("%.4s opens another browser: %+v %v", id, a, err)
		}
	}
	if a, err := s.accountBrowserForLink("", false); err != nil || a.BrowserInstanceID != terminal {
		t.Fatalf("普通终端 opens another browser: %+v %v", a, err)
	}
	check("opened again")
	if _, err := v033Reads(t, s); err != nil {
		t.Fatal("v0.3.3 refuses the file:", err)
	}
}

// The only account's `cage claude` runs in the default directory, and a page
// of its terminal does not move it. v0.3.3 must not move it either, nor the
// return from it, with another account added there or not.
func TestOnlyAccountKeepsTheDefaultDirectoryAfterAnOlderVersion(t *testing.T) {
	for _, second := range []bool{false, true} {
		s := testServer(t)
		sole := strings.Repeat("5", 24)
		list := claudeAccountList{Accounts: []claudeAccount{{ID: sole, Number: 1, Source: "managed", Status: "ready", Email: "only@example.test", Organization: "o"}}}
		if err := s.saveClaudeAccounts(list); err != nil {
			t.Fatal(err)
		}
		first, err := s.accountBrowserForLink(sole, false)
		if err != nil || !first.BrowserProfile || !first.keepsDefaultConfig(first.subject()) {
			t.Fatalf("a page moved the only account: %+v %v", first, err)
		}
		// v0.3.3 would take a profile folder named after the account for its
		// numbered Desktop.
		if first.BrowserInstanceID == sole {
			t.Fatal("the browser's display has the account's name")
		}
		// keepsDefaultConfig of v0.3.3 is false for an account with a browser.
		if file, err := v033Reads(t, s); err != nil || file.Accounts[0].BrowserProfile {
			t.Fatalf("v0.3.3 moves the only account out of the default directory: %+v %v", file, err)
		}
		v033Saves(t, s)
		if second {
			if list, err = s.loadClaudeAccounts(); err != nil {
				t.Fatal(err)
			}
			list.Accounts = append(list.Accounts, claudeAccount{ID: strings.Repeat("6", 24), Source: "managed", Status: "ready", Email: "two@example.test", Organization: "o"})
			if err = s.saveClaudeAccounts(list); err != nil {
				t.Fatal(err)
			}
			v033Saves(t, s)
		}
		list, err = s.loadClaudeAccounts()
		if a := list.find(sole); err != nil || a.BrowserInstanceID != first.BrowserInstanceID || !a.BrowserProfile || !a.keepsDefaultConfig(a.subject()) {
			t.Fatalf("second=%v: the return from v0.3.3 moved the account: %+v %v", second, a, err)
		}
		again, err := s.accountBrowserForLink(sole, false)
		if err != nil || again.BrowserInstanceID != first.BrowserInstanceID || !again.keepsDefaultConfig(again.subject()) {
			t.Fatalf("second=%v: the next page moved the account: %+v %v", second, again, err)
		}
		// Signing in again in its browser uses its own directory, as before.
		if signed, err := s.prepareAccountBrowser(sole, sole); err != nil || signed.DefaultDirectory {
			t.Fatalf("a sign-in stayed in the default directory: %+v %v", signed, err)
		}
	}
}

// Files written before the browsers were stored apart open, and the next save
// stores them apart.
func TestAccountBrowsersInTheOldFieldsAreStoredApart(t *testing.T) {
	s := testServer(t)
	def, manual, exit, network, terminal := strings.Repeat("d", 24), strings.Repeat("c", 24), strings.Repeat("e", 24), strings.Repeat("6", 24), strings.Repeat("9", 24)
	saved := `{"terminal_browser":"` + terminal + `","accounts":[` +
		`{"id":"` + def + `","number":1,"source":"default","status":"ready","email":"home@example.test","organization":"o","proxy_node_id":"` + exit + `","browser_profile":true,"browser_instance_id":"` + def + `","default_directory":true},` +
		`{"id":"` + manual + `","number":2,"source":"managed","status":"ready","email":"lab@example.test","organization":"o","desktop_dedicated_network":true,"desktop_instance_id":"` + network + `","browser_profile":true,"browser_instance_id":"` + network + `"}]}`
	path := filepath.Join(s.profile, "claude-accounts.json")
	if err := os.WriteFile(path, []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := v033Reads(t, s); err == nil {
		t.Fatal("the check of v0.3.3 no longer refuses these fields")
	}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		t.Fatal(err)
	}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	if _, err := v033Reads(t, s); err != nil {
		t.Fatal("v0.3.3 still refuses the file:", err)
	}
	list, err = s.loadClaudeAccounts()
	if err != nil || list.TerminalBrowser != terminal || !list.find(def).BrowserProfile || list.find(def).BrowserInstanceID != def ||
		!list.find(def).DefaultDirectory || !list.find(manual).BrowserProfile || list.find(manual).BrowserInstanceID != network {
		t.Fatalf("the browsers changed: %+v %v", list, err)
	}
	// Neither form of the record reaches the interface under another name.
	view, _ := json.Marshal(list.Accounts[0])
	if !strings.Contains(string(view), `"browser_instance_id"`) || strings.Contains(string(view), "apart_browser") {
		t.Fatalf("the interface reads other fields: %s", view)
	}
}

// A display something else uses meanwhile is not taken back.
func TestRecalledDisplaysAreNotShared(t *testing.T) {
	s := testServer(t)
	def, other, exit, display := strings.Repeat("d", 24), strings.Repeat("a", 24), strings.Repeat("e", 24), strings.Repeat("7", 24)
	record := accountDisplays{Terminal: display, Accounts: map[string]accountDisplay{
		def: {storedAccountBrowser: storedAccountBrowser{Profile: true, InstanceID: display}}, strings.Repeat("f", 24): {storedAccountBrowser: storedAccountBrowser{Profile: true, InstanceID: other}}}}
	if err := writePrivate(filepath.Join(s.profile, accountDisplaysFile), record); err != nil {
		t.Fatal(err)
	}
	list := claudeAccountList{Accounts: []claudeAccount{
		{ID: def, Number: 1, Source: "default", Status: "ready", Email: "home@example.test", Organization: "o", ProxyNodeID: exit},
		{ID: other, Number: 2, Source: "managed", Status: "ready", Email: "work@example.test", Organization: "o", DesktopInstanceID: display},
	}}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	got, err := s.loadClaudeAccounts()
	if err != nil || got.TerminalBrowser != "" || got.find(def).BrowserInstanceID != "" || got.find(def).BrowserProfile {
		t.Fatalf("a display in use was taken back: %+v %v", got, err)
	}
	// An account that is gone leaves no record behind.
	if displays := s.loadAccountDisplays(); len(displays.Accounts) != 1 {
		t.Fatalf("records of deleted accounts stay: %+v", displays)
	}
	// An unreadable record costs the displays, not the accounts.
	if err := os.WriteFile(filepath.Join(s.profile, accountDisplaysFile), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := s.loadClaudeAccounts(); err != nil {
		t.Fatal(err)
	}
}

// The default login lost its exit while v0.3.3 ran: its browser is 普通终端's
// then, and the one on the exit comes back with the next exit.
func TestRecalledBrowserNeedsItsNetwork(t *testing.T) {
	s := testServer(t)
	def, exit, display := strings.Repeat("d", 24), strings.Repeat("e", 24), strings.Repeat("7", 24)
	list := claudeAccountList{Accounts: []claudeAccount{{ID: def, Number: 1, Source: "default", Status: "ready", Email: "home@example.test", Organization: "o",
		ProxyNodeID: exit, BrowserProfile: true, BrowserInstanceID: display, DefaultDirectory: true}}}
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	file, err := v033Reads(t, s)
	if err != nil {
		t.Fatal(err)
	}
	file.Accounts[0].ProxyNodeID = ""
	if err := writePrivate(filepath.Join(s.profile, "claude-accounts.json"), file); err != nil {
		t.Fatal(err)
	}
	if list, err = s.loadClaudeAccounts(); err != nil || list.Accounts[0].BrowserProfile || list.Accounts[0].BrowserInstanceID != display {
		t.Fatalf("%+v %v", list.Accounts, err)
	}
	list.Accounts[0].ProxyNodeID = exit
	if err := s.saveClaudeAccounts(list); err != nil {
		t.Fatal(err)
	}
	if a, err := s.accountBrowserForLink(def, false); err != nil || a.BrowserInstanceID != display {
		t.Fatalf("%+v %v", a, err)
	}
}
