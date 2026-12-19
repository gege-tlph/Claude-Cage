package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"time"
)

// Read identity from the official CLI in the directory that actually logged in.
// All three entry points match by subscription identity, never by display label.
func (s *Server) verifiedCodeAccount(ctx context.Context, guest, routeID string) (claudeSelection, error) {
	var empty claudeSelection
	if !validClaudeGuestID(guest) {
		return empty, errors.New("账号登录目录无效")
	}
	epoch, ok := s.account.access()
	if !ok {
		return empty, errClaudeAccessLost
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	stop := context.AfterFunc(epoch, cancel)
	defer func() { stop(); cancel() }()
	reading, err := s.probeCodeLogin(ctx, guest, routeID)
	if err != nil {
		return empty, err
	}
	if reading.subject() == "" {
		return empty, errors.New("Claude 尚未确认订阅身份")
	}
	m := &s.claudeAccounts
	m.mu.Lock()
	defer m.mu.Unlock()
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	list, err := s.loadClaudeAccounts()
	if err != nil {
		return empty, err
	}
	// A terminal's new sign-in (在此终端登录) may be an identity the list
	// already has, ready for Code: the terminal goes on as that account, in
	// its own directory. The new account's browser and web data stay where
	// they are; its card says the identity is already listed (upstream
	// b1b9c671).
	if routeID == "" {
		if draft := list.find(guest); draft != nil && draft.browserDraft() {
			if existing := list.bySubject(reading.subject()); existing != nil && existing.Status == "ready" && !existing.CodeUnlinked {
				draft.Status = "duplicate"
				if err := s.saveClaudeAccounts(list); err != nil {
					return empty, err
				}
				return list.explicitCodeAccount(existing.ID)
			}
		}
	}
	return s.archiveCodeReading(ctx, &list, guest, reading)
}

func (s *Server) probeCodeLogin(ctx context.Context, guest, routeID string) (claudeGuestSnapshot, error) {
	if routeID == "" || s.claudeAccounts.probe != nil {
		return s.probeClaude(ctx, guest)
	}
	var reading claudeGuestSnapshot
	a, err := s.accountForRoute(routeID)
	if err != nil {
		return reading, err
	}
	if a.ProxyNodeID == "" {
		return s.probeClaude(ctx, guest)
	}
	// Reading who signed in needs no network (see routeClaudeReport).
	cmd, err := s.routeClaudeReport(ctx, guest, "", claudeSnapshotCommand(guest), false)
	if err != nil {
		return reading, err
	}
	data, err := s.guest(ctx, cmd)
	if err != nil {
		return reading, err
	}
	err = json.Unmarshal(data, &reading)
	return reading, err
}

// Caller holds the account lock. Use the canonical registry ID for labels
// and the login directory that the official CLI verified for future launches.
func (s *Server) archiveCodeReading(ctx context.Context, list *claudeAccountList, guest string, reading claudeGuestSnapshot) (claudeSelection, error) {
	var empty claudeSelection
	now := time.Now()
	subject := reading.subject()
	if subject == "" {
		return empty, errors.New("尚未确认 Claude 账号身份")
	}
	dest := list.bySubject(subject)
	// An account with its own browser signs in to Code there, keeping its
	// directory and route (upstream 67548fdf).
	if dest != nil && dest.BrowserProfile && dest.CodeUnlinked && guest != dest.guestID() {
		return empty, errAccountBrowserElsewhere
	}
	if guest == "default" {
		if err := s.archiveDefaultIfAvailable(ctx, list, reading, now, true); err != nil {
			return empty, err
		}
		dest = list.bySubject(subject)
		if dest == nil {
			// The user deleted this account and keeps using the environment's
			// own login. It runs as the default client without a record.
			return claudeSelection{GuestID: "default", Subject: subject}, nil
		}
		// Verified here only after a login the user ran (cage login, /login
		// in a Cage terminal); a login merely detected waits for 「加入调度」.
		dest.Enabled = true
	} else {
		for i := range list.Accounts {
			owner := &list.Accounts[i]
			if owner.Source != "managed" || owner.guestID() != guest {
				continue
			}
			if owner == dest {
				continue
			}
			// An account browser's directory belongs to one identity: its
			// web data and route are not handed to another (upstream 3fef1ebc).
			if owner.BrowserProfile && owner.Email != "" {
				return empty, errAccountBrowserIdentity
			}
			if owner.BrowserProfile && dest != nil {
				return empty, errAccountBrowserTaken
			}
			if owner.Email == "" && dest == nil {
				dest = owner
				break
			}
			// The caller explicitly switched identities inside an existing
			// client. Its old history must stay with its original profile.
			owner.Status = "changed"
			if dest == nil || dest.CodeUnlinked || dest.Source == "default" {
				target := randomToken()[:24]
				snap, err := s.archiveGuestLogin(ctx, guest, target, subject)
				if err != nil || snap.subject() != subject {
					return empty, errors.New("已识别账号变更，无法验证独立登录资料，请在账号管理中重新授权")
				}
				guest = target
			}
			break
		}
		if dest == nil {
			id := guest
			if list.find(id) != nil {
				id = randomToken()[:24]
			}
			list.Accounts = append(list.Accounts, claudeAccount{ID: id, Source: "managed", Label: reading.email(), ProfileID: guest, Enabled: true})
			dest = &list.Accounts[len(list.Accounts)-1]
		}
		if dest.Email == "" || dest.CodeUnlinked || dest.Source == "default" {
			dest.Source, dest.ProfileID, dest.CodeUnlinked = "managed", guest, false
		}
		if dest.guestID() != guest && dest.Status != "ready" {
			recovered, err := s.recoverClaudeLogin(ctx, dest.ID, dest.guestID(), guest, subject)
			if err != nil || recovered.subject() != subject {
				return empty, errors.New("请从原账号卡片重新授权 Code，以保留会话目录")
			}
		}
		if err := list.observe(dest.ID, reading, now); err != nil {
			return empty, err
		}
		// A verified login for this identity takes part in allocation again.
		dest.Enabled = true
		list.undismissDefault(subject)
	}
	if list.PendingLogin == guest {
		if dest.ProxyNodeID == "" {
			dest.ProxyNodeID, dest.ProxyViaID = list.PendingProxyNode, list.PendingProxyVia
		}
		list.PendingLogin, list.PendingProxyNode, list.PendingProxyVia = "", "", ""
	}
	if ctx.Err() != nil {
		return empty, ctx.Err()
	}
	if err := s.saveClaudeAccounts(*list); err != nil {
		return empty, err
	}
	return claudeSelection{ID: dest.ID, GuestID: dest.guestID(), Subject: subject}, nil
}

func (list *claudeAccountList) observeDefault(reading claudeGuestSnapshot, now time.Time) error {
	if subject := reading.subject(); subject != "" && !slices.Contains(list.DismissedDefaults, subject) {
		a := list.bySubject(subject)
		if a == nil {
			list.Accounts = append(list.Accounts, claudeAccount{ID: randomToken()[:24], Label: reading.email(), Source: "default"})
		} else if a.CodeUnlinked && !a.BrowserProfile {
			a.Source, a.ProfileID, a.CodeUnlinked = "default", "", false
		}
	}
	for i := range list.Accounts {
		a := &list.Accounts[i]
		if a.Source == "default" {
			if err := list.observe(a.ID, reading, now); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a claudeAccount) subject() string {
	return (claudeGuestSnapshot{LoggedIn: true, Email: a.Email, Organization: a.Organization}).subject()
}

// signedInByDefault reports whether a verified reading of the environment's
// default directory belongs to this account's subscription.
func (a claudeAccount) signedInByDefault(defaultSubject string) bool {
	return defaultSubject != "" && a.subject() == defaultSubject
}

// keepsDefaultConfig reports whether launches without an explicit account
// should stay in the environment's default directory. Archiving below copies
// only the default login's credentials into a private directory and marks the
// record managed; the user's settings, plugins and local state remain in the
// default directory for as long as it is signed in to the same subscription.
// Records written before this rule carry nothing else, so the identity alone
// decides. Accounts with their own browser keep their independent directory,
// unless a page of their terminal made that browser (DefaultDirectory).
func (a claudeAccount) keepsDefaultConfig(defaultSubject string) bool {
	return a.Source == "managed" && (!a.BrowserProfile || a.DefaultDirectory) && a.signedInByDefault(defaultSubject)
}

// soleCodeAccount reports whether id names the only registered account and
// that account's Code launches can stay in the default directory (see
// cliDefaultAccount and keepsDefaultConfig) whenever the default login is its
// subscription. Such an account gets its own browser only from its own
// sign-in: a browser registered when its numbered Desktop starts or is
// reconciled would move `cage claude` out of the default directory for good.
// Neither participation nor status is checked: both change without a sign-in.
func (list *claudeAccountList) soleCodeAccount(id string) bool {
	a := list.find(id)
	if a == nil || a.Source != "managed" || a.BrowserProfile || a.CodeUnlinked {
		return false
	}
	for _, other := range list.Accounts {
		if other.ID != id && !other.browserDraft() {
			return false
		}
	}
	return true
}

// Preserve a file-backed default login in its own directory when first seen.
// Platform keychains still belong to the official client; those identities keep
// using the default slot, with a fresh subject check at terminal admission.
func (s *Server) archiveDefaultIfAvailable(ctx context.Context, list *claudeAccountList, reading claudeGuestSnapshot, now time.Time, retry bool) error {
	subject := reading.subject()
	dismissed := subject != "" && slices.Contains(list.DismissedDefaults, subject)
	previous := list.bySubject(subject)
	archive := subject != "" && !dismissed && (previous == nil || previous.CodeUnlinked && !previous.BrowserProfile || retry && previous.Source == "default")
	if err := list.observeDefault(reading, now); err != nil {
		return err
	}
	if !archive || !s.accountDesktopsSupported() || !s.vmRunning() {
		return nil
	}
	a := list.bySubject(subject)
	target := randomToken()[:24]
	recovered, err := s.archiveGuestLogin(ctx, "default", target, subject)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err == nil && recovered.subject() == subject {
		a.Source, a.ProfileID = "managed", target
	}
	return nil
}

func (s *Server) archiveGuestLogin(ctx context.Context, source, target, subject string) (claudeGuestSnapshot, error) {
	return s.readClaudeReportForSubject(ctx, source, subject, "exec /usr/local/libexec/claude-account archive-login "+target+" "+source+" "+subject, false)
}
