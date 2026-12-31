package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// A Ferry account may be limited to a number of computers signed in at once
// (max_devices): past the limit a sign-in asks to sign another computer out
// first. Each computer of a limited account has its own subscription and exit
// credentials, so Ferry can stop one computer's exits alone.
//
//   - A sign-in when every place is taken is refused with the computers signed
//     in (409 device_limit, ferryDeviceLimit). The page lists them; one is
//     signed out with the same user name and password (ferryRevokeDevice) and
//     the sign-in is tried again.
//   - A computer signed out — from that dialog on another computer, from the
//     Ferry console, or here with 退出 Ferry — loses its exits at once. Cage
//     hears of it within seconds (the long poll, ferry_events.go) or at the
//     next report (401 revoked), forgets the session and closes the network
//     (ferryRevoked). The route stays at the exit and the source stays, so no
//     other address takes its place, and the next sign-in goes on from there
//     with the same exit, its rule and its 前置 (ferry_use.go). An account
//     without a limit goes the same way, though its exits would still answer.
//   - A computer whose route was not at a Ferry exit at the sign-out keeps its
//     own route, and only the Ferry source is removed (ferryCleanUp).

// ferryRevokeDevice is POST /api/ferry/devices/revoke: signs another computer
// of the account out, from the dialog of a refused sign-in, with the user
// name and password of that sign-in. A computer Ferry no longer lists is gone
// already: the page signs in again either way.
func (s *Server) ferryRevokeDevice(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Server   string `json:"server"`
		Username string `json:"username"`
		Password string `json:"password"`
		DeviceID string `json:"device_id"`
		// RelayNode: as the sign-in's.
		RelayNode string `json:"relay_node"`
	}
	if !readJSON(w, r, &in, 64<<10) {
		return
	}
	endpoint, err := ferryEndpoint(in.Server, "cage/v1/devices/revoke")
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	username := strings.TrimSpace(in.Username)
	if username == "" || in.Password == "" {
		http.Error(w, "请填写 Ferry 用户名和密码", http.StatusBadRequest)
		return
	}
	if in.DeviceID == "" || len(in.DeviceID) > 64 || !utf8.ValidString(in.DeviceID) || strings.ContainsFunc(in.DeviceID, unicode.IsControl) {
		http.Error(w, "请选择要注销的电脑", http.StatusBadRequest)
		return
	}
	if err := s.ferryReachThrough(in.RelayNode); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	client, err := ferryClientFor(s)
	if err != nil {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	body, _ := json.Marshal(map[string]string{"username": username, "password": in.Password, "device_id": in.DeviceID})
	status, raw, err := ferryPost(ctx, client, endpoint, body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	if status != http.StatusOK {
		var fe *ferryError
		if err := ferryStatusError(status, raw); errors.As(err, &fe) {
			if fe.status == http.StatusNotFound {
				jsonReply(w, map[string]any{"ok": true})
				return
			}
			http.Error(w, fe.message, fe.status)
			return
		} else {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
	}
	diagnostics.Log("info", "ferry", "Signed another computer out of the Ferry account")
	jsonReply(w, map[string]any{"ok": true})
}

// ferryRevoked: Ferry signed this computer out (401 revoked), or the user did
// here (退出 Ferry, own). The answer is about the session sent: one that a
// sign-in has replaced since is not this computer's any more, and its news must
// not undo what the new sign-in brought. The user's own sign-out also applies
// when that session ended meanwhile: Ferry ends it at the sign-out and tells
// the long poll or a report at once, which may come first; the reason is the
// user's then too. notify: the page says so once (not when the user signed out
// here). Reports whether it applied.
func (s *Server) ferryRevoked(sent string, notify bool) bool {
	return s.ferryRevokedAs(sent, notify, false)
}

func (s *Server) ferryRevokedAs(sent string, notify, own bool) bool {
	applied := false
	if _, err := s.ferryUpdateState(func(st *ferryState) bool {
		if own {
			if st.Session != sent && st.Session != "" || st.Session == "" && !st.SessionEnded && !st.Cleanup {
				return false
			}
		} else if sent == "" || st.Session != sent {
			return false
		}
		st.Session, st.SessionEnded, st.AccountOff, st.ExitsRev, st.Events = "", false, "", "", ""
		st.Exits = nil
		st.Revoked, st.RevokedOwn, st.Cleanup, st.Fallback, st.SubscriptionOff = time.Now().Unix(), own, true, "", false
		applied = true
		return true
	}); err != nil {
		diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
		return false // Still signed in here: the next answer of Ferry's says it again.
	}
	if !applied {
		return false
	}
	s.mu.Lock()
	s.ferryLeft = "" // Signed in again, there is no way back either.
	s.mu.Unlock()
	s.syncFerryUse()
	if notify {
		s.ferryRevokedAt.Store(time.Now().Unix())
		diagnostics.Log("warn", "ferry", "Ferry signed this computer out")
	} else {
		s.ferryRevokedAt.Store(0)
		diagnostics.Log("info", "ferry", "Signed out of Ferry")
	}
	s.ferryEventsSync()
	s.ferryCleanupIfDue()
	return true
}

// ferryCageOnlyFailure: the Ferry source's shared subscription is no longer
// served (managedproxy.ErrSubscriptionCageOnly): an administrator limited the
// account to computers signed in to Cage while this one was signed out, and
// Ferry does not know it is there. Signing in again gives it a place and its
// own subscription; the card says 需要重新登录 Ferry. nil for any other failure.
func (s *Server) ferryCageOnlyFailure(lead string, err error, p managedproxy.Store, index int) *usererror.Failure {
	// The Ferry source's link is gone (HTTP 404): this computer's place was
	// given back or replaced (a sign-out, a new link while signed out). A
	// new link from the provider is not the way back: signing in to Ferry is
	// (audit 12-12 I1).
	if !errors.Is(err, managedproxy.ErrSubscriptionCageOnly) && index >= 0 && ferrySourceIndex(p, loadFerryState(s.profile)) == index {
		if m := subscriptionHTTPStatus.FindStringSubmatch(err.Error()); m != nil && m[1] == "404" {
			return usererror.Fail(lead, "原因是 Ferry 已不再提供这台电脑的订阅（HTTP 404）", "登录 Ferry", err, usererror.ToolFerrySignIn).WithLevel(usererror.LevelWarn)
		}
	}
	// Signed in: this computer has its own link, which the long poll brings.
	if !errors.Is(err, managedproxy.ErrSubscriptionCageOnly) || loadFerryState(s.profile).Session != "" {
		return nil
	}
	if index >= 0 {
		id := p.Sources[index].ID
		if _, err := s.ferryUpdateState(func(st *ferryState) bool {
			if st.Source != id || st.Session != "" || st.Cleanup || st.SubscriptionOff {
				return false
			}
			st.SubscriptionOff = true
			return true
		}); err != nil {
			diagnostics.Log("warn", "ferry", "Ferry 状态未能保存："+err.Error())
		}
	}
	return usererror.Fail(lead, "原因是这个 Ferry 账号改为只能登录 Cage 后使用", "登录 Ferry", err, usererror.ToolFerrySignIn)
}

// ferryCleanupState spaces out cleanups that failed.
type ferryCleanupState struct {
	mu       sync.Mutex
	next     time.Time
	failures int
}

// After a cleanup failed it is tried again after this, doubling up to
// ferryCleanupRetryMax. Tests replace them.
var (
	ferryCleanupRetry    = time.Minute
	ferryCleanupRetryMax = 15 * time.Minute
	// ferryCleanupRun runs the cleanup as a proxy job. Tests replace it.
	ferryCleanupRun = func(s *Server) error {
		_, err := s.submitJob("proxy", s.ferryCleanUp)
		return err
	}
)

// ferryCleanupIfDue starts the cleanup of a computer signed out when one is
// pending and nothing else runs: right away from ferryRevoked, else from the
// network monitor's rounds (a cleanup a running job held up, or one pending
// since Cage last ran). While the route is at one of Ferry's exits there is
// none: the accounts on them are noted, and the source waits for the sign-in.
func (s *Server) ferryCleanupIfDue() {
	state := loadFerryState(s.profile)
	if !state.Cleanup {
		return
	}
	c := &s.ferryCleanup
	c.mu.Lock()
	wait := time.Now().Before(c.next)
	c.mu.Unlock()
	if wait {
		return
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return
	}
	if ferryInRoute(p, state) {
		if err := ferryNoteStopped(s, p.Sources[ferrySourceIndex(p, state)]); err != nil {
			s.ferryCleanupNoted(err)
		}
		return
	}
	if s.busy() {
		return
	}
	if err := ferryCleanupRun(s); err != nil {
		return // Another job started meanwhile: the next round.
	}
}

// ferryCleanupNoted spaces out a failed cleanup, or resets after one that
// finished.
func (s *Server) ferryCleanupNoted(err error) {
	c := &s.ferryCleanup
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		c.failures, c.next = 0, time.Time{}
		return
	}
	wait := ferryCleanupRetry << min(c.failures, 8)
	c.failures++
	c.next = time.Now().Add(min(wait, ferryCleanupRetryMax))
}

// ferryCleanUp is the cleanup job: the Ferry source no route uses goes. A step
// that fails leaves the cleanup pending, tried again later; a sign-in meanwhile
// cancels it.
func (s *Server) ferryCleanUp() (err error) {
	defer func() { s.ferryCleanupNoted(err) }()
	state := loadFerryState(s.profile)
	if !state.Cleanup {
		return nil
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		return err
	}
	if ferryInRoute(p, state) {
		return nil
	}
	if index := ferrySourceIndex(p, state); index >= 0 {
		// Accounts on its exits keep them: their card
		// says the Ferry exit stopped, and a sign-in brings them back.
		if err := ferryNoteStopped(s, p.Sources[index]); err != nil {
			return err
		}
		// Signed in again meanwhile (the sign-in waits for no job to run, but
		// this one may have started first): the source is the new sign-in's.
		if now := loadFerryState(s.profile); !now.Cleanup || now.Revoked != state.Revoked {
			return nil
		}
		if err := s.changeProxy("delete", proxyInput{ID: p.Sources[index].ID, leavingFerry: true}, nil); err != nil {
			return err
		}
	}
	if _, err := s.ferryUpdateState(func(st *ferryState) bool {
		if !st.Cleanup || st.Revoked != state.Revoked {
			return false // Signed in again meanwhile.
		}
		st.Cleanup, st.Source = false, ""
		return true
	}); err != nil {
		return err
	}
	s.syncFerryUse()
	return nil
}
