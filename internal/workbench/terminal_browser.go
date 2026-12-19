package workbench

// 普通终端's browser: the environment's default login signs in on localhost,
// in the environment's own network, so its page opens in a browser there: a
// display of its own on the environment's exit (scope shared), whether or not
// any account is registered (upstream 727e28c0 opens an unbound browser for
// the first account to take; this one stays 普通终端's). It belongs to no
// managed account: signing in there registers nothing and moves no account out
// of the default directory (keepsDefaultConfig).
//
// The 普通终端账号 card (Source default) without a network of its own has this
// browser as its account browser, under its name. Which card that is is read
// each time: the display and its profile stay when the card appears, is
// archived into an account of its own, gets an exit, or is deleted.

// terminalLogin: the account is the environment's default login, and its
// terminals go out with the environment: their sign-in pages open in
// 普通终端's browser. With an exit they run in net-<id>, as any account's.
func (a claudeAccount) terminalLogin() bool {
	return a.Source == "default" && a.ProxyNodeID == ""
}

// ensureTerminalBrowser gives 普通终端 its display and reports whether list
// changed.
func (list *claudeAccountList) ensureTerminalBrowser() bool {
	if list.TerminalBrowser != "" {
		return false
	}
	id := randomToken()[:24]
	for list.find(id) != nil || list.displayOwner(id) != nil || list.DesktopRedirects[id] != "" || id == list.PendingDesktop || id == list.PendingLogin {
		id = randomToken()[:24]
	}
	list.TerminalBrowser = id
	return true
}

// terminalAccount is the 普通终端账号 card whose account browser 普通终端's is,
// the one signed in first, or an empty account: none registered, or the card
// has a browser on a network of its own.
func (list *claudeAccountList) terminalAccount() claudeAccount {
	var card claudeAccount
	for _, a := range list.Accounts {
		if a.Source == "default" && !a.ownNetwork() && (card.ID == "" || card.Status != "ready" && a.Status == "ready") {
			card = a
		}
	}
	return card
}

// inTerminalBrowser is a as 普通终端's browser runs for it: on that display,
// with the environment's exit and the default directory.
func (list *claudeAccountList) inTerminalBrowser(a claudeAccount) claudeAccount {
	a.Source, a.ProfileID = "default", ""
	a.ProxyNodeID, a.ProxyViaID, a.DesktopDedicatedNetwork = "", "", false
	a.BrowserProfile, a.BrowserInstanceID = true, list.TerminalBrowser
	return a
}

// terminalBrowserFor is inTerminalBrowser with the display made, and saved,
// when there is none yet. The caller holds the account lock.
func (s *Server) terminalBrowserFor(list *claudeAccountList, a claudeAccount) (claudeAccount, error) {
	if list.ensureTerminalBrowser() {
		if err := s.saveClaudeAccounts(*list); err != nil {
			return claudeAccount{}, err
		}
	}
	return list.inTerminalBrowser(a), nil
}

// browserAccount is the account whose browser the display runs: its owner, or
// the default login for 普通终端's; nil for any other display.
func (list *claudeAccountList) browserAccount(id string) *claudeAccount {
	if id != "" && id == list.TerminalBrowser {
		a := list.inTerminalBrowser(list.terminalAccount())
		return &a
	}
	if a := list.displayOwner(id); a != nil && a.BrowserProfile && a.BrowserInstanceID == id {
		return a
	}
	return nil
}
