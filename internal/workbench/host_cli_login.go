package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"time"
)

type hostCLIFocus struct {
	ID      string `json:"id"`
	Tab     string `json:"tab,omitempty"`
	Desktop string `json:"desktop_instance_id,omitempty"`
	until   time.Time
}

func (s *Server) requestCLIBrowser(focus hostCLIFocus) {
	s.mu.Lock()
	focus.ID, focus.until = randomToken()[:16], time.Now().Add(5*time.Minute)
	s.hostCLIBrowser = focus
	s.mu.Unlock()
}

func (s *Server) hostCLILogin(ctx context.Context, c *hostCLIConn) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() { _, _, _ = c.ReadMessage(); cancel() }()
	selection, selectErr := s.cliDefaultAccount(ctx, "")
	var loginID string
	// defaultLogin: the login read below is the default directory's.
	defaultLogin := false
	if errors.Is(selectErr, errClaudeNeedsLogin) {
		id, err := s.cliPinnedAccount()
		if err != nil {
			return err
		}
		list, err := s.cliAccountRoster()
		if err != nil {
			return err
		}
		a := list.find(id)
		if a == nil {
			return errors.New("CLI 所选账号已移除，请用 cage account use auto 恢复自动分配")
		}
		if a.Source == "managed" {
			loginID = a.ID
		}
	} else if selectErr != nil && !errors.Is(selectErr, errNoClaudeAllocation) {
		return selectErr
	}
	if errors.Is(selectErr, errNoClaudeAllocation) {
		// The desktop can have observed a valid default login without the
		// user enrolling it in scheduling. Explicit login may claim it.
		reading, err := s.probeClaude(ctx, "default")
		if err != nil {
			return err
		}
		if reading.subject() != "" {
			selection, selectErr = s.verifiedCodeAccount(ctx, "default", "")
			if selectErr != nil {
				return selectErr
			}
			defaultLogin = true
			if selection.ID != "" {
				if err = s.bindCLILogin(ctx, selection.Subject); err != nil {
					return err
				}
			}
		}
	}
	if selectErr == nil {
		if selection.ID != "" && selection.GuestID != "default" {
			loginID = selection.ID
		}
		guest := selection.GuestID
		if guest == "" {
			guest = "default"
		}
		defaultLogin = defaultLogin || guest == "default"
		reading, err := s.probeCodeLogin(ctx, guest, selection.ID)
		if err != nil {
			return err
		}
		if reading.subject() != "" && (selection.Subject == "" || selection.Subject == reading.subject()) {
			if selection.ID == "" {
				selection, err = s.verifiedCodeAccount(ctx, "default", "")
				if err != nil {
					return err
				}
				if selection.ID != "" {
					if err = s.bindCLILogin(ctx, selection.Subject); err != nil {
						return err
					}
				}
			}
			s.mu.Lock()
			token := s.credentials.Token
			s.mu.Unlock()
			data := map[string]string{"url": "https://claude.ai"}
			if s.accountDesktopsSupported() {
				// The default directory's login opens in 普通终端's browser and
				// registers none for the account; another one, or one whose
				// account has an exit, in the account's own, on its route
				// (upstream 67548fdf).
				if !s.op.TryLock() {
					return errTerminalBusy
				}
				defer s.op.Unlock()
				owner := selection.ID
				if defaultLogin && s.plainLaunch(owner, "default") {
					owner = ""
				}
				a, err := s.accountBrowserForLink(owner, false)
				if err == nil {
					err = s.openAccountBrowserPage(ctx, a, "https://claude.ai")
				}
				if err != nil {
					return err
				}
				s.requestCLIBrowser(hostCLIFocus{Desktop: a.BrowserInstanceID})
				return c.event(hostCLIEvent{Type: "exit", Message: "Claude 账号已登录，可使用 Claude Code。"})
			}
			if selection.ID != "" {
				// A server container has no account browsers.
				a, err := s.accountForRoute(selection.ID)
				if err != nil {
					return err
				}
				if a.ProxyNodeID != "" {
					if err = s.ensureAccountNetwork(ctx, a.ID, a.ProxyNodeID, a.ProxyViaID); err != nil {
						return err
					}
					data["route"] = a.ID
				}
				data["account"] = a.ID
			}
			body, _ := json.Marshal(data)
			reply, err := s.guestAPI(ctx, token, "POST", "/new", body)
			if err != nil {
				return err
			}
			var tab struct{ ID string }
			if json.Unmarshal(reply, &tab) != nil || tab.ID == "" {
				return errors.New("浏览器未能打开 Claude 页面")
			}
			s.requestCLIBrowser(hostCLIFocus{Tab: tab.ID})
			return c.event(hostCLIEvent{Type: "exit", Message: "Claude 账号已登录，可使用 Claude Code。"})
		}
	}
	t, err := s.createTerminal(terminalRequest{Kind: "claude-login", ClaudeAccountID: loginID, BackgroundLogin: true, requestContext: ctx})
	if err != nil {
		return err
	}
	// The account's browser the sign-in opened in (createTerminalLocked).
	t.mu.Lock()
	focus := hostCLIFocus{Desktop: t.browserInstanceID}
	t.mu.Unlock()
	s.requestCLIBrowser(focus)
	if err := c.event(hostCLIEvent{Type: "notice", Message: "请在浏览器中完成 Claude 账号授权。"}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.done:
	}
	t.mu.Lock()
	success, guest, account, notice := t.exitOK && !t.dismissed, t.loginGuestID, t.claudeAccountID, t.loginNotice
	t.mu.Unlock()
	if !success {
		// Why the login terminal ended, when it ended by itself.
		if notice != "" {
			return errors.New(notice)
		}
		return errors.New("Claude 账号授权未完成")
	}
	reading, err := s.probeCodeLogin(ctx, guest, account)
	if err != nil {
		return err
	}
	if reading.subject() == "" {
		return errors.New("Claude Code 尚未确认登录")
	}
	if err = s.confirmClaudeLogin(ctx, account); err != nil {
		return err
	}
	if err = s.bindCLILogin(ctx, reading.subject()); err != nil {
		return err
	}
	return c.event(hostCLIEvent{Type: "exit", Message: "Claude 账号已登录，可使用 Claude Code。"})
}
