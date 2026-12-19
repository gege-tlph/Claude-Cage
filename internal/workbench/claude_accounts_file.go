package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// claude-accounts.json is also read by v0.3.3, which refuses the whole file,
// and with it every account, when the environment's default login or an
// account on a manual network has a browser. An account goes to the file in a
// shape that version accepts, and the rest of the code sees one set of fields
// (claudeAccount.BrowserProfile, BrowserInstanceID).

// storedClaudeAccounts is claudeAccountList as the file holds it.
type storedClaudeAccounts struct {
	claudeAccountList
	Accounts []storedClaudeAccount `json:"accounts"`
}

// storedClaudeAccount is claudeAccount as the file holds it. ApartBrowser is
// the browser of an account v0.3.3 accepts none for; that version ignores the
// field, and drops it when it saves.
type storedClaudeAccount struct {
	claudeAccount
	ApartBrowser *storedAccountBrowser `json:"apart_browser,omitempty"`
}

type storedAccountBrowser struct {
	Profile    bool   `json:"profile,omitempty"`
	InstanceID string `json:"instance_id"`
}

// browserApart: the account's browser is stored apart from the fields v0.3.3
// reads: the default login's, a manual network's, and the display a browser
// had before. So is one a terminal's page made for the only account
// (DefaultDirectory): v0.3.3 would move its `cage claude` out of the default
// directory for it, and not move it back.
func (a claudeAccount) browserApart() bool {
	return a.BrowserInstanceID != "" && (a.Source != "managed" || a.DesktopDedicatedNetwork || !a.BrowserProfile || a.DefaultDirectory)
}

func (list claudeAccountList) stored() storedClaudeAccounts {
	out := storedClaudeAccounts{claudeAccountList: list}
	if list.Accounts != nil {
		out.Accounts = make([]storedClaudeAccount, len(list.Accounts))
	}
	for i, a := range list.Accounts {
		out.Accounts[i].claudeAccount = a
		if a.browserApart() {
			out.Accounts[i].ApartBrowser = &storedAccountBrowser{Profile: a.BrowserProfile, InstanceID: a.BrowserInstanceID}
			out.Accounts[i].BrowserProfile, out.Accounts[i].BrowserInstanceID = false, ""
		}
	}
	return out
}

// decodeClaudeAccounts reads the file into list, whose fields are the
// defaults of what the file leaves out.
func decodeClaudeAccounts(data []byte, list *claudeAccountList) error {
	in := storedClaudeAccounts{claudeAccountList: *list, Accounts: []storedClaudeAccount{}}
	if err := json.Unmarshal(data, &in); err != nil {
		return err
	}
	*list = in.claudeAccountList
	list.Accounts = nil
	if in.Accounts != nil {
		list.Accounts = make([]claudeAccount, len(in.Accounts))
	}
	for i, stored := range in.Accounts {
		a := stored.claudeAccount
		// An account with a browser of its own in the fields v0.3.3 reads
		// keeps that one.
		if b := stored.ApartBrowser; b != nil && !a.BrowserProfile && a.BrowserInstanceID == "" {
			a.BrowserProfile, a.BrowserInstanceID = b.Profile, b.InstanceID
		}
		list.Accounts[i] = a
	}
	return nil
}

// accountDisplays are the displays only fields v0.3.3 drops name: of 普通终端's
// browser and of the browsers stored apart, by account. A display's ID is the
// name of its profile folder in the environment, so the sign-ins there stay
// as long as the ID does. The record is a file of its own, which v0.3.3 does
// not touch.
type accountDisplays struct {
	Terminal string                    `json:"terminal,omitempty"`
	Accounts map[string]accountDisplay `json:"accounts,omitempty"`
}

// accountDisplay also keeps claudeAccount.DefaultDirectory, which that version
// drops too.
type accountDisplay struct {
	storedAccountBrowser
	DefaultDirectory bool `json:"default_directory,omitempty"`
}

const accountDisplaysFile = "account-displays.json"

func (s *Server) loadAccountDisplays() accountDisplays {
	var displays accountDisplays
	data, err := os.ReadFile(filepath.Join(s.profile, accountDisplaysFile))
	if err != nil || json.Unmarshal(data, &displays) != nil {
		return accountDisplays{}
	}
	return displays
}

// saveAccountDisplays updates the record for list. An account whose display
// list does not name keeps the recorded one (recallDisplays found it taken).
func (s *Server) saveAccountDisplays(list claudeAccountList) error {
	old := s.loadAccountDisplays()
	next := accountDisplays{Terminal: list.TerminalBrowser, Accounts: map[string]accountDisplay{}}
	if next.Terminal == "" {
		next.Terminal = old.Terminal
	}
	changed := next.Terminal != old.Terminal
	for _, a := range list.Accounts {
		display := old.Accounts[a.ID]
		if a.browserApart() {
			display = accountDisplay{storedAccountBrowser{Profile: a.BrowserProfile, InstanceID: a.BrowserInstanceID}, a.DefaultDirectory}
		} else if a.BrowserInstanceID != "" {
			display = accountDisplay{}
		}
		if display.InstanceID != "" {
			next.Accounts[a.ID] = display
		}
		changed = changed || display != old.Accounts[a.ID]
	}
	if !changed && len(next.Accounts) == len(old.Accounts) {
		return nil
	}
	return writePrivate(filepath.Join(s.profile, accountDisplaysFile), next)
}

// recallDisplays gives 普通终端 and the accounts whose browser a save by
// v0.3.3 dropped their browser back, on the display it had. A display
// something else uses meanwhile, and one other than the account's numbered
// Desktop's, stays away.
func (list *claudeAccountList) recallDisplays(displays accountDisplays) {
	if id := displays.Terminal; list.TerminalBrowser == "" && validClaudeID(id) && !list.displayTaken(id) {
		list.TerminalBrowser = id
	}
	for i := range list.Accounts {
		a := &list.Accounts[i]
		display := displays.Accounts[a.ID]
		id := display.InstanceID
		if a.BrowserInstanceID != "" || !validClaudeID(id) || validClaudeID(a.DesktopInstanceID) && a.DesktopInstanceID != id {
			continue
		}
		if owner := list.displayOwner(id); owner != nil && owner != a {
			continue
		}
		if other := list.find(id); other != nil && other != a || list.DesktopRedirects[id] != "" ||
			id == list.PendingDesktop || id == list.PendingLogin || id == list.TerminalBrowser {
			continue
		}
		a.BrowserProfile, a.BrowserInstanceID = display.Profile && a.accountBrowserEligible(), id
		a.DefaultDirectory = a.DefaultDirectory || display.DefaultDirectory
	}
}

// newDisplay is an ID for a display that nothing uses.
func (list *claudeAccountList) newDisplay() string {
	id := randomToken()[:24]
	for list.displayTaken(id) {
		id = randomToken()[:24]
	}
	return id
}

// displayTaken: id names an account, a display, or a sign-in in progress.
func (list *claudeAccountList) displayTaken(id string) bool {
	return list.find(id) != nil || list.displayOwner(id) != nil || list.DesktopRedirects[id] != "" ||
		id == list.PendingDesktop || id == list.PendingLogin || id == list.TerminalBrowser
}
