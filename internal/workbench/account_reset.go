package workbench

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/containerenv"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/remotehost"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

// A password reset without the recovery key (忘记密码 → 没有恢复密钥) and
// 删除账户. The one who resets is this computer's system user,
// not necessarily whoever signed in to Claude, the sites and the phone, so
// every sign-in goes: Claude Code (all accounts), Claude Desktop, the
// browser's site logins, the password vault, plugin secrets, the Tailscale
// sign-in, saved SSH host credentials, paired phones, quick unlock and 记住我.
// The environment, projects, conversation history, bookmarks and history,
// settings and the proxies (Ferry included) stay.
//
// The clearing is recorded before the account changes (account-wipe.json),
// for the account record it follows. What this computer keeps is cleared at
// once, or at the next start of the backend if that was cut short. What the
// environment keeps needs it running: while it is stopped the clearing waits
// for its next start, before the network opens and anything there can use
// those sign-ins. Until then the network does not open (runSafetyCheck), and
// an open one closes (holdNetworkForGuestWipe, monitorSafety).
//
// An old environment a device reset kept on this computer (its archive) holds
// the sign-ins of its time and cannot be cleared where it is: its archive is
// marked (markDeviceArchives), and restoring it records the clearing for the
// environment again before that starts.

//go:embed account_wipe.py
var accountWipeScript string

var accountWipeProgram = sync.OnceValue(func() string { return inlinePython("account_wipe.py", accountWipeScript) })

const accountWipeFile = "account-wipe.json"

const (
	accountWipeReset   = "reset"
	accountWipeAccount = "account"
	accountWipeAll     = "all"
	accountWipeDeleted = "deleted"
)

type accountWipe struct {
	// For is the account record this clearing follows (recordFingerprint),
	// or "deleted". A record that is not that one means the change never
	// happened: the clearing is dropped. Empty once the change is written:
	// the clearing is then owed whatever the account does next.
	For   string `json:"for"`
	Scope string `json:"scope"`
	// Trusted are the 记住我 / 受信任的本机 credentials of the old record.
	Trusted  []string `json:"trusted,omitempty"`
	HostDone bool     `json:"host_done,omitempty"`
	Guest    bool     `json:"guest"`
	// ArchivesDone: every old environment kept then is marked. Missing in
	// records of earlier versions, which marked none.
	ArchivesDone bool `json:"archives_done,omitempty"`
	// DataDone: scope all, the environment and this computer's data are gone.
	DataDone bool `json:"data_done,omitempty"`
	// OldEnvironments are the environments kept aside when all data was
	// deleted, by path below the state folder, and the copies of the storage
	// moves and resets kept, by name (cage.KeptStorage). A deletion that did
	// not finish goes on with these alone once there is a new account: the
	// rest is that account's by then.
	OldEnvironments []string `json:"old_environments,omitempty"`
	// Before is what an earlier clearing still owed, kept while For is set:
	// it is owed again if the change this one follows never happened.
	Before  *accountWipe `json:"before,omitempty"`
	Created int64        `json:"created"`
}

func recordFingerprint(record *accountRecord) string {
	if record == nil {
		return accountWipeDeleted
	}
	digest := sha256.New()
	digest.Write(record.Salt)
	digest.Write(record.SealedKey)
	return hex.EncodeToString(digest.Sum(nil))
}

func trustedCredentialIDs(record *accountRecord) []string {
	var ids []string
	if record == nil {
		return nil
	}
	if record.TrustedDevice != "" {
		ids = append(ids, record.TrustedDevice)
	}
	if record.TrustedUnlock != nil && record.TrustedUnlock.ID != "" {
		ids = append(ids, record.TrustedUnlock.ID)
	}
	return ids
}

// forgotReset gives the account a new data key under the new password and a
// new recovery key. before records the clearing first, for the new record.
// The workspace stays locked: the new password opens it.
func (a *localAccount) forgotReset(password string, before func(old, next *accountRecord) error) (string, error) {
	if err := validAccountPassword(password); err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.record == nil {
		return "", errors.New("请先创建本地账户")
	}
	if a.record.TrustedDevice != "" {
		return "", errors.New("请先在本机的「设置 → 账户」设置密码")
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return "", err
	}
	defer clear(key)
	record := &accountRecord{Version: 1, Username: a.record.Username, Avatar: a.record.Avatar}
	if err := sealAccountKey(record, password, key); err != nil {
		return "", err
	}
	recoveryKey, err := newAccountRecovery(record, key)
	if err != nil {
		return "", err
	}
	if err = before(a.record, record); err != nil {
		return "", err
	}
	if err = writePrivate(a.path, record); err != nil {
		return "", errors.New("新密码未能保存，原密码仍然有效")
	}
	a.record = record
	a.nextAttempt = time.Time{}
	a.lockLocked()
	return recoveryKey, nil
}

// deleteRecord removes the account: the next window offers to create one.
func (a *localAccount) deleteRecord(before func(old *accountRecord) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.record == nil {
		return errors.New("请先创建本地账户")
	}
	if err := before(a.record); err != nil {
		return err
	}
	if err := os.Remove(a.path); err != nil && !os.IsNotExist(err) {
		return errors.New("账户未能删除，请重试")
	}
	a.record = nil
	a.lockLocked()
	return nil
}

// checkPassword confirms the password of an unlocked account, a second
// later after a wrong one.
func (a *localAccount) checkPassword(password string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.record == nil || len(a.key) != 32 {
		return errors.New("请先解锁 Cage lite")
	}
	if time.Now().Before(a.nextAttempt) {
		return errors.New("请稍后再试")
	}
	key, err := openAccountKey(a.record, password)
	if err != nil {
		a.nextAttempt = time.Now().Add(time.Second)
		return err
	}
	clear(key)
	a.nextAttempt = time.Time{}
	return nil
}

// rewrapPassword is a password change confirmed by the system's sign-in:
// the open data key is sealed under the new password, so nothing is lost.
func (a *localAccount) rewrapPassword(newPassword string) error {
	if err := validAccountPassword(newPassword); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.record == nil || len(a.key) != 32 {
		return errors.New("请先解锁 Cage lite")
	}
	if a.record.TrustedDevice != "" {
		return errors.New("请先在本机的「设置 → 账户」设置密码")
	}
	record, err := a.passwordRecord(a.key, newPassword)
	if err != nil {
		return err
	}
	if err = writePrivate(a.path, record); err != nil {
		return errors.New("新密码未能保存，原密码仍然有效")
	}
	a.record = record
	return nil
}

// regenerateRecovery is recovery-generate confirmed by the system's sign-in.
func (a *localAccount) regenerateRecovery() (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.record == nil || len(a.key) != 32 {
		return "", errors.New("请先解锁 Cage lite")
	}
	record := *a.record
	code, err := newAccountRecovery(&record, a.key)
	if err != nil {
		return "", err
	}
	if err = writePrivate(a.path, &record); err != nil {
		return "", errors.New("恢复密钥未能保存，原有恢复方式保持有效")
	}
	a.record = &record
	return code, nil
}

func (s *Server) accountWipePath() string { return filepath.Join(s.profile, accountWipeFile) }

func (s *Server) loadAccountWipe() *accountWipe {
	wipe, _ := s.readAccountWipe()
	return wipe
}

// readAccountWipe is loadAccountWipe that tells a record that cannot be read
// from none at all.
func (s *Server) readAccountWipe() (*accountWipe, error) {
	data, err := os.ReadFile(s.accountWipePath())
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var wipe accountWipe
	if json.Unmarshal(data, &wipe) != nil {
		// Unreadable: clear everything again rather than nothing.
		return &accountWipe{Scope: accountWipeReset, Guest: true}, nil
	}
	return &wipe, nil
}

func (s *Server) saveAccountWipe(wipe *accountWipe) error {
	if wipe.HostDone && !wipe.Guest && wipe.ArchivesDone && len(wipe.OldEnvironments) == 0 && (wipe.Scope != accountWipeAll || wipe.DataDone) {
		if err := os.Remove(s.accountWipePath()); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	return writePrivate(s.accountWipePath(), wipe)
}

// accountWipeCurrent reports whether a recorded clearing follows the account
// as it is now; one that does not was recorded for a change that never
// happened.
func (s *Server) accountWipeCurrent(wipe *accountWipe) bool {
	if wipe == nil {
		return false
	}
	if wipe.For == "" {
		return true
	}
	s.account.mu.Lock()
	current := recordFingerprint(s.account.record)
	s.account.mu.Unlock()
	return current == wipe.For
}

// resumeAccountWipe runs at the backend's start: the part on this computer
// that a reset or a deletion did not finish.
func (s *Server) resumeAccountWipe() {
	wipe := s.loadAccountWipe()
	if wipe != nil && !s.accountWipeCurrent(wipe) {
		s.dropAccountWipe(wipe)
		wipe = wipe.Before
	}
	if wipe == nil {
		return
	}
	// The change happened: what is left is owed whatever the account does next.
	wipe.For = ""
	if !wipe.HostDone {
		if err := s.clearAccountHost(wipe); err != nil {
			diagnostics.Log("error", "account", "clearing sign-ins on this computer: "+err.Error())
		} else {
			wipe.HostDone = true
		}
	}
	s.markArchivesFor(wipe)
	_ = s.saveAccountWipe(wipe)
}

// beginAccountWipe records wipe before the change to the account it follows.
// before is what an earlier clearing still owes (owedAccountWipe): it is taken
// along, and stays owed by itself if the change does not happen
// (dropAccountWipe).
func (s *Server) beginAccountWipe(wipe, before *accountWipe) error {
	if before != nil {
		wipe.Before = before
		for _, id := range before.Trusted {
			if !slices.Contains(wipe.Trusted, id) {
				wipe.Trusted = append(wipe.Trusted, id)
			}
		}
		for _, name := range before.OldEnvironments {
			if !slices.Contains(wipe.OldEnvironments, name) {
				wipe.OldEnvironments = append(wipe.OldEnvironments, name)
			}
		}
	}
	return writePrivate(s.accountWipePath(), wipe)
}

// owedAccountWipe is the clearing on record that follows the account as it is
// now, or nil.
func (s *Server) owedAccountWipe() *accountWipe {
	wipe, err := s.readAccountWipe()
	if err != nil {
		// Something is on record: owe all of it.
		return &accountWipe{Scope: accountWipeReset, Guest: true, Created: time.Now().Unix()}
	}
	if wipe != nil && !s.accountWipeCurrent(wipe) {
		wipe = wipe.Before
	}
	return wipe
}

// dropAccountWipe takes back a clearing recorded for a change that did not
// happen. What an earlier one owed is on record again.
func (s *Server) dropAccountWipe(wipe *accountWipe) {
	var err error
	if wipe.Before != nil {
		err = writePrivate(s.accountWipePath(), wipe.Before)
	} else if err = os.Remove(s.accountWipePath()); os.IsNotExist(err) {
		err = nil
	}
	if err != nil {
		diagnostics.Log("error", "account", "taking back a recorded clearing: "+diagnostics.Redact(err.Error()))
	}
}

// resumeAccountDataRemoval runs at the backend's start, once the archives of
// old environments are sorted out: 删除账户 with all data that did not finish
// goes on as a job. With a new account by now, only the old environments of
// then still go.
func (s *Server) resumeAccountDataRemoval() {
	wipe := s.loadAccountWipe()
	if !s.accountWipeCurrent(wipe) {
		return
	}
	var remove func() error
	switch owed := wipe.Scope == accountWipeAll && !wipe.DataDone; {
	case owed && !s.account.exists():
		remove = s.removeAccountData
	case owed || len(wipe.OldEnvironments) > 0:
		remove = s.removeOldEnvironments
	default:
		return
	}
	go func() {
		if _, err := s.submitJob("account-delete", remove); err != nil {
			diagnostics.Log("error", "account", "removing all data again: "+err.Error())
		}
	}()
}

// markArchivesFor marks the old environments a recorded clearing has not
// marked yet. One it cannot mark keeps the record, which tries again at the
// next start of the backend and at the next restore; until then every restore
// clears the sign-ins (archivesUnmarked). An environment archived meanwhile
// is marked too, which clears its sign-ins if it is restored.
func (s *Server) markArchivesFor(wipe *accountWipe) {
	if wipe.ArchivesDone {
		return
	}
	if err := s.markDeviceArchives(); err != nil {
		diagnostics.Log("error", "account", "marking old environments to clear their sign-ins: "+diagnostics.Redact(err.Error()))
		return
	}
	wipe.ArchivesDone = true
}

// archivesUnmarked reports whether a reset or a deletion still has old
// environments to mark, after trying once more: an archive without the mark
// then says nothing about its sign-ins.
func (s *Server) archivesUnmarked() bool {
	wipe, err := s.readAccountWipe()
	if err != nil {
		return true
	}
	if !s.accountWipeCurrent(wipe) || wipe.ArchivesDone {
		return false
	}
	s.markArchivesFor(wipe)
	if !wipe.ArchivesDone {
		return true
	}
	if err := s.saveAccountWipe(wipe); err != nil {
		diagnostics.Log("warn", "account", "recording that old environments are marked: "+diagnostics.Redact(err.Error()))
	}
	return false
}

// guestWipeOwed: the environment in place still has sign-ins to clear, or
// that cannot be told.
func (s *Server) guestWipeOwed() bool {
	wipe, err := s.pendingGuestWipe()
	return wipe != nil || err != nil
}

// setGuestWipe records whether the environment being put in place has
// sign-ins to clear. The caller holds s.op with the environment stopped.
func (s *Server) setGuestWipe(owed bool) error {
	wipe, err := s.readAccountWipe()
	if err != nil {
		return err
	}
	if !s.accountWipeCurrent(wipe) {
		if !owed {
			return nil
		}
		wipe = &accountWipe{Scope: accountWipeReset, HostDone: true, ArchivesDone: true, Created: time.Now().Unix()}
	}
	// With archives left unmarked, one without the mark may still owe it.
	if wipe.Guest == owed || !owed && !wipe.ArchivesDone {
		return nil
	}
	wipe.Guest = owed
	return s.saveAccountWipe(wipe)
}

// clearAccountHost clears the sign-ins this computer keeps.
func (s *Server) clearAccountHost(wipe *accountWipe) error {
	var failures []error
	removeFile := func(name string) {
		if err := os.Remove(filepath.Join(s.profile, name)); err != nil && !os.IsNotExist(err) {
			failures = append(failures, err)
		}
	}
	removeFile("password-vault.json")
	removeFile(pluginSecretsFile)
	if err := s.forgetImports(); err != nil {
		failures = append(failures, err)
	}
	// Which plugin secrets have a value: none now, so they are asked again.
	plugins := s.readPluginSettings()
	changed := false
	for name, record := range plugins {
		if len(record.Secrets) > 0 {
			record.Secrets = nil
			plugins[name] = record
			changed = true
		}
	}
	if changed {
		if err := s.writePluginSettings(plugins); err != nil {
			failures = append(failures, err)
		}
	}
	if len(wipe.Trusted) > 0 {
		if dir, err := trustedLocalDir(); err == nil {
			for _, id := range wipe.Trusted {
				if validTrustedID(id) {
					if err := os.Remove(filepath.Join(dir, id+".json")); err != nil && !os.IsNotExist(err) {
						failures = append(failures, err)
					}
				}
			}
		}
	}
	if err := s.unpairAllPhones(); err != nil {
		failures = append(failures, err)
	}
	hosts := remotehost.NewStore(filepath.Dir(desktopConfigPath(s.configPath)))
	if wipe.Scope == accountWipeAll {
		failures = append(failures, hosts.Clear())
	} else {
		failures = append(failures, hosts.ClearCredentials())
	}
	return errors.Join(failures...)
}

var errGuestWipeWaits = errors.New("环境未运行，环境内的登录将在下次启动时清除")

// wipeGuestSignIns clears the sign-ins the running environment keeps.
func (s *Server) wipeGuestSignIns(ctx context.Context) error {
	if s.accountWipeGuest != nil {
		return s.accountWipeGuest(ctx)
	}
	s.mu.Lock()
	ready := s.ready
	s.mu.Unlock()
	if !ready {
		return errGuestWipeWaits
	}
	p, err := guestprofile.Load(s.profile)
	if err != nil {
		return err
	}
	// The Tailscale node signs out itself where it runs; its state file goes
	// below either way.
	if s.tailnetPluginInstalled() {
		signOut, cancel := context.WithTimeout(ctx, 15*time.Second)
		_, _ = s.callTailnet(signOut, tailnetTools["logout"], json.RawMessage(`{}`))
		cancel()
	}
	// Plugins inside the environment hold sign-ins and secrets of the old key.
	s.closeHostTools()
	defer func() { _ = s.ensureHostTools() }()
	wipeCtx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	_, err = s.guest(wipeCtx, accountWipeCommand(p.WorkHomePath(), p.BrowserHomePath()))
	// The browser was stopped to clear its sign-ins and starts again. Also
	// when the clearing failed or the window that asked is gone: without the
	// browser the environment never counts as ready, and no recheck would
	// come to try again.
	_ = s.restartGuestBrowser(s.operationContext())
	return err
}

func accountWipeCommand(workHome, browserHome string) string {
	return "exec " + shellescape.QuoteCommand([]string{"sudo", "-n", "/usr/bin/python3", "-I", "-c", accountWipeProgram(), workHome, browserHome})
}

// finishAccountWipe clears what it can now and records what is left. With
// sign-ins left in a running environment its network closes.
func (s *Server) finishAccountWipe(ctx context.Context, wipe *accountWipe) error {
	s.accountWiping.Store(true)
	defer s.accountWiping.Store(false)
	// It may hold a package with an account's sign-ins.
	_ = s.closeTransfer(true)
	var failure error
	if !wipe.HostDone {
		if failure = s.clearAccountHost(wipe); failure == nil {
			wipe.HostDone = true
		}
	}
	s.markArchivesFor(wipe)
	if wipe.Guest {
		if err := s.wipeGuestSignIns(ctx); err == nil {
			wipe.Guest = false
		} else if !errors.Is(err, errGuestWipeWaits) {
			diagnostics.Log("error", "account", "clearing sign-ins in the environment: "+diagnostics.Redact(err.Error()))
		}
	}
	failure = errors.Join(failure, s.saveAccountWipe(wipe))
	if wipe.Guest {
		// Scope all: the environment stops and goes next.
		failure = errors.Join(failure, s.holdNetworkForGuestWipe(wipe.Scope != accountWipeAll))
	}
	return failure
}

// guestWipePendingReason is why the network is closed while sign-ins in the
// environment are still to be cleared.
const guestWipePendingReason = "重置密码或删除账户后，环境内的登录尚未清除，外网保持关闭"

// pendingGuestWipe is the recorded clearing the environment still owes, or nil.
func (s *Server) pendingGuestWipe() (*accountWipe, error) {
	wipe, err := s.readAccountWipe()
	if wipe == nil || !wipe.Guest {
		return nil, err
	}
	if !s.accountWipeCurrent(wipe) {
		return nil, nil
	}
	return wipe, nil
}

// closeForGuestWipe closes an open network and reports whether it did. A
// closed one is left as it is: closing it again would end the recheck
// scheduled for that closure.
func (s *Server) closeForGuestWipe() (bool, error) {
	if !s.vmRunning() {
		return false, nil
	}
	client, err := s.gateClient()
	if err == nil {
		ctx, cancel := s.controlContext()
		state, e := client.Status(ctx)
		cancel()
		if e == nil && state.Mode == cage.GateClosed {
			return false, nil
		}
	}
	if err := s.closeProxyGate(guestWipePendingReason); err != nil {
		return false, err
	}
	return true, nil
}

// holdNetworkForGuestWipe closes the network after a reset or a deletion that
// left sign-ins in the running environment. With recheck, the full check runs
// again by itself and clears them first. The caller holds s.op. When closing
// fails, the monitor closes the network instead of renewing its lease.
func (s *Server) holdNetworkForGuestWipe(recheck bool) error {
	closed, err := s.closeForGuestWipe()
	if err != nil || !closed {
		return err
	}
	s.mu.Lock()
	s.safety.monitorError = guestWipePendingReason
	gate := s.safety.Gate
	s.mu.Unlock()
	if recheck && gate != nil {
		s.scheduleRecheck(*gate)
	}
	return nil
}

// guestWipeError is a pending clearing that did not finish; the caller names
// the operation it stopped.
type guestWipeError struct {
	reason string
	// record: the clearing's record could not be read or written, which
	// clearing again does not mend.
	record bool
	err    error
}

func (e *guestWipeError) Error() string { return e.reason }
func (e *guestWipeError) Unwrap() error { return e.err }

// clearPendingGuestWipe clears the sign-ins a reset or a deletion left in the
// environment, once the guest answers and with the network closed. The
// clearing restarts the browser, so it then waits until attach finds it
// answering. It returns a *guestWipeError when the sign-ins or their record
// remain, or else what attach last returned.
func (s *Server) clearPendingGuestWipe(attach func() error) error {
	wipe, err := s.pendingGuestWipe()
	if wipe == nil && err == nil {
		return nil
	}
	if _, e := s.closeForGuestWipe(); e != nil {
		diagnostics.Log("warn", "account", "closing the network before clearing sign-ins: "+diagnostics.Redact(e.Error()))
	}
	if err != nil {
		return &guestWipeError{reason: "原因是无法读取待清除登录的记录（" + diagnostics.Redact(err.Error()) + "），外网保持关闭", record: true, err: err}
	}
	s.setMessage("正在清除环境内的登录…")
	ctx := s.operationContext()
	if err := s.wipeGuestSignIns(ctx); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return &guestWipeError{reason: "原因是重置密码或删除账户后，环境内的登录尚未清除（" + diagnostics.Redact(err.Error()) + "），外网保持关闭", err: err}
	}
	wipe.Guest = false
	s.markArchivesFor(wipe)
	if err := s.saveAccountWipe(wipe); err != nil {
		return &guestWipeError{reason: "原因是环境内的登录已清除，但记录未能更新（" + diagnostics.Redact(err.Error()) + "），外网保持关闭", record: true, err: err}
	}
	s.mu.Lock()
	for _, message := range []*string{&s.safety.Error, &s.safety.monitorError} {
		if *message == guestWipePendingReason {
			*message = ""
		}
	}
	s.mu.Unlock()
	return waitBrowserControl(ctx, attach, browserControlRestartWait)
}

// clearGuestWipeBeforeCheck is clearPendingGuestWipe for the full network
// check, whoever asked for it: until it succeeds the check does not begin.
func (s *Server) clearGuestWipeBeforeCheck() error {
	err := s.clearPendingGuestWipe(s.attach)
	pending, ok := errors.AsType[*guestWipeError](err)
	if !ok {
		return err
	}
	f := usererror.Because(pending.reason, "重新检测，仍失败时重启环境", err, usererror.ToolRecheck, usererror.ToolRestart)
	if pending.record {
		f.Next, f.Tools = "确认 Cage lite 配置目录可以读写，再重新检测", []string{usererror.ToolRecheck}
	}
	f.Lead = "联网检查未通过"
	s.mu.Lock()
	s.safety.Error = f.Error()
	s.mu.Unlock()
	return f
}

// runPendingGuestWipe runs at an environment start once the guest answers,
// before the network check opens the gate: sign-ins a reset or a deletion
// cleared do not reach the network again. A start clears them also while the
// network is paused and no check follows.
//
// The clearing restarts the browser. The network check that follows used to
// meet it still starting: the start ended 「联网检查未通过」 and nothing
// checked again by itself (live test 12-13, B-L04-1). Like a manual recheck
// after its own restart, the start now waits until attach finds the browser
// answering; one still starting after that wait, or attach failing for
// another reason, is the network check's to report.
func (s *Server) runPendingGuestWipe(attach func() error) error {
	err := s.clearPendingGuestWipe(attach)
	if pending, ok := errors.AsType[*guestWipeError](err); ok {
		f := usererror.Fail("启动环境", pending.reason, "重新启动环境", err, usererror.ToolRestart)
		if pending.record {
			f.Next = "确认 Cage lite 配置目录可以读写，再重新启动环境"
		}
		return f
	}
	return s.operationContext().Err()
}

// resetWithoutKey is forgot-reset, confirmed already.
func (s *Server) resetWithoutKey(ctx context.Context, password string) (string, error) {
	var wipe accountWipe
	before := s.owedAccountWipe()
	recoveryKey, err := s.account.forgotReset(password, func(old, next *accountRecord) error {
		wipe = accountWipe{For: recordFingerprint(next), Scope: accountWipeReset, Trusted: trustedCredentialIDs(old), Guest: true, Created: time.Now().Unix()}
		if err := s.beginAccountWipe(&wipe, before); err != nil {
			return errors.New("新密码未能保存，原密码仍然有效")
		}
		return nil
	})
	if err != nil {
		if wipe.For != "" {
			s.dropAccountWipe(&wipe)
		}
		return "", err
	}
	// The password is reset; what is left of the clearing is owed whatever
	// the account does next (a new password changes the record), and runs
	// again at the next start.
	wipe.For, wipe.Before = "", nil
	if err = s.finishAccountWipe(ctx, &wipe); err != nil {
		diagnostics.Log("error", "account", "keyless reset left sign-ins to clear: "+diagnostics.Redact(err.Error()))
	}
	return recoveryKey, nil
}

// deleteAccount is 删除账户, confirmed already. scope all goes on as a job
// that stops the environment and removes it with this computer's data.
func (s *Server) deleteAccount(ctx context.Context, scope string) error {
	var wipe accountWipe
	var old []string
	if scope == accountWipeAll {
		// Before the account goes: with their disk away the old environments
		// would stay, and be reported as deleted.
		var err error
		if _, err = s.accountDataStorage(); err != nil {
			return usererror.Fail("删除全部数据", "原因是环境存储现在无法访问（"+diagnostics.Redact(err.Error())+"），账户和数据都没有改动", "连接环境存储所在的磁盘，再删除一次", err)
		}
		if old, err = s.oldEnvironments(); err != nil {
			return usererror.Fail("删除全部数据", "原因是无法读取保留的旧环境（"+diagnostics.Redact(err.Error())+"），账户和数据都没有改动", "确认 Cage lite 配置目录可以读写，再删除一次", err)
		}
	}
	before := s.owedAccountWipe()
	err := s.account.deleteRecord(func(record *accountRecord) error {
		wipe = accountWipe{For: accountWipeDeleted, Scope: scope, Trusted: trustedCredentialIDs(record), Guest: true, OldEnvironments: old, Created: time.Now().Unix()}
		if err := s.beginAccountWipe(&wipe, before); err != nil {
			return errors.New("账户未能删除，请重试")
		}
		return nil
	})
	if err != nil {
		if wipe.For != "" {
			s.dropAccountWipe(&wipe)
		}
		return err
	}
	// Owed even after a new account is created.
	wipe.For, wipe.Before = "", nil
	if err = s.finishAccountWipe(ctx, &wipe); err != nil {
		diagnostics.Log("error", "account", "account deletion left sign-ins to clear: "+diagnostics.Redact(err.Error()))
	}
	return nil
}

// accountDataFiles are this computer's records that 删除账户 with all data
// removes: the project list, the Claude account roster and usage, settings
// and the proxies (Ferry included). The environment goes separately and its
// device identity is rotated (rotateGuestIdentity), and so do the session
// records (removeSessionRecords), the old environments kept aside
// (removeDeviceArchives, removeSetAsideGuests) and the copies of the storage
// moves and resets kept (cage.RemoveKeptStorage); the user's own project
// folders, the downloaded setup files (the image cache and the finished base
// template) and the logs stay. An unfinished base template goes: it is no
// download, and only the next installation would use it, broken or not.
var accountDataFiles = []string{
	"projects.json", "claude-accounts.json", "token-usage.json", "favorites.json",
	"host-cli-account.json", accountDisplaysFile, "codex-desktop-projects.json", "network-intent.json",
	"last-safety-report.json", "ferry.json", "workbench.json", "appearance.json",
	"guest-theme.json", "dns.json", pluginSettingsFile, "host-grants.json", agentAwakeFile,
	// The settings before the last save, which the window offers to restore.
	"previous-profile.json", previousDNSFile,
}

// accountDataDirs go with them: the browser's download records (file names
// and source addresses) and the markers of stopped jobs.
var accountDataDirs = []string{"browser-downloads", "stopped-jobs"}

// rotateGuestIdentity gives the next environment a new device identity:
// hostname, audio device, display and browser sizes, control extension. The
// Linux accounts stay: the next environment is cloned from the kept base
// template, which was built with them, and a profile naming other accounts
// leaves its services without a user (systemd status 217/USER). Without a
// saved profile there is nothing to rotate.
func (s *Server) rotateGuestIdentity() error {
	saved, err := guestprofile.Load(s.profile)
	if err != nil || saved == nil {
		return err
	}
	next, err := guestprofile.RotateInPlace(saved, guestprofile.Options{})
	if err != nil || next == nil {
		return err
	}
	return guestprofile.Replace(s.profile, next)
}

// removeAccountData is the job of 删除账户 with all data: the environment
// stops, its disk goes, and the records above; the next start is a first
// run.
func (s *Server) removeAccountData() error {
	wipe := s.loadAccountWipe()
	if wipe == nil || wipe.Scope != accountWipeAll || wipe.DataDone {
		return nil
	}
	gone, err := s.accountDataStorage()
	if err != nil {
		return accountDataAway(err)
	}
	// Signed in to Ferry: signed out first, through the relay while the core
	// still runs, so a limited account's place is free again (audit 12-12
	// I4). Best effort: the data goes either way.
	s.ferrySignOutQuietly(s.operationContext())
	if err := s.stopUnfinishedBase(); err != nil {
		return err
	}
	if err := s.stopEnvironment(); err != nil {
		return err
	}
	if err := managedproxy.Stop(s.profile); err != nil {
		return err
	}
	s.setMessage("正在删除环境…")
	var failures []error
	container := containerenv.Configured(s.profile)
	if !container {
		limaHome := s.deviceResetLimaHome()
		name := cage.InstanceName(s.profile, s.environmentDir())
		if name != "" && name != vmname.Template && !strings.ContainsAny(name, `/\`) {
			failures = append(failures, host.RemoveAllWritable(filepath.Join(limaHome, name)))
			state := filepath.Join(s.profile, "state")
			for _, marker := range []string{".agent-vm-built-by-", ".agent-vm-policy-", ".agent-vm-term-", ".agent-vm-version-"} {
				if err := os.Remove(filepath.Join(state, marker+name)); err != nil && !os.IsNotExist(err) {
					failures = append(failures, err)
				}
			}
		}
		// An installation that did not finish: the next one would resume it.
		failures = append(failures, host.RemoveAllWritable(filepath.Join(limaHome, baseBuildInstance)))
	}
	failures = append(failures,
		s.removeDeviceArchives(s.operationContext(), every),
		removeSetAsideGuests(filepath.Join(s.profile, "state"), every),
		s.removeSessionRecords())
	copies, err := cage.KeptStorage(s.profile)
	left, e := cage.RemoveKeptStorage(s.profile, copies, s.removeKeptState)
	failures = append(failures, err, e)
	// Copies of a damaged ferry.json may hold a session, the user and the
	// device seed too (review 12-12 #4).
	paths := make([]string, 0, len(accountDataFiles))
	for _, name := range accountDataFiles {
		paths = append(paths, filepath.Join(s.profile, name))
	}
	kept, _ := filepath.Glob(filepath.Join(s.profile, "ferry.json.bad-*"))
	// A damaged workbench.json set aside names projects.
	settings, _ := filepath.Glob(filepath.Join(s.profile, "workbench.json.bad-*"))
	kept = append(kept, settings...)
	for _, path := range append(paths, kept...) {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			failures = append(failures, err)
		}
	}
	// After ferry.json, or the next look would begin another.
	failures = append(failures, s.ferryTelemetryErase())
	// agent-awake.json is one of them, and this backend goes on running.
	s.agentAwake.mu.Lock()
	s.applyAgentAwakeLocked(awakePreferences{})
	s.agentAwake.mu.Unlock()
	for _, name := range accountDataDirs {
		if err := host.RemoveAllWritable(filepath.Join(s.profile, name)); err != nil && !os.IsNotExist(err) {
			failures = append(failures, err)
		}
	}
	if err := s.rotateGuestIdentity(); err != nil {
		failures = append(failures, err)
	}
	proxyDir := managedproxy.Dir(s.profile)
	for _, name := range []string{"sources.json", "config.yaml", managedproxy.StartedProxiesFile, managedproxy.UDPEntryFile, "account-policy"} {
		if err := host.RemoveAllWritable(filepath.Join(proxyDir, name)); err != nil && !os.IsNotExist(err) {
			failures = append(failures, err)
		}
	}
	if err := writePrivate(s.configPath, cage.DefaultConfig()); err != nil {
		failures = append(failures, err)
	}
	if err := writePrivate(filepath.Join(s.profile, "initialization.json"), initializationRecord{Version: 1}); err != nil {
		failures = append(failures, err)
	}
	if err := errors.Join(failures...); err != nil {
		return usererror.Fail("删除全部数据", "原因是部分数据未能删除（"+diagnostics.Redact(err.Error())+"）", "重新打开 Cage lite，会接着删除", err)
	}
	// The old environments went with the rest: none is left to mark, unless
	// their folder was only moved away.
	wipe.DataDone, wipe.OldEnvironments = true, nil
	wipe.ArchivesDone = wipe.ArchivesDone || !gone
	if err := s.saveAccountWipe(wipe); err != nil {
		return err
	}
	if container {
		// Not this application's to delete, so nothing is left to go on with.
		if len(left) > 0 {
			return usererror.Fail("删除全部数据", "原因是容器环境需在容器工具中删除，旧存储 "+strings.Join(left, "、")+" 也没有删除，其余数据已经删除", "在容器工具中删除该容器；确认旧存储是这个环境留下的旧数据，再手动删除", nil)
		}
		return usererror.Fail("删除全部数据", "原因是容器环境需在容器工具中删除，其余数据已经删除", "在容器工具中删除该容器", nil)
	}
	return storageLeft(left, true)
}

// stopUnfinishedBase stops the virtual machine of an installation that did not
// finish, before its folder goes. A running record that cannot be read does
// not say whether it runs, and must not keep the data from being deleted for
// good: the stop asks Lima instead.
func (s *Server) stopUnfinishedBase() error {
	if containerenv.Configured(s.profile) {
		return nil
	}
	err := s.stopBaseBuild(s.operationContext())
	if !errors.Is(err, cage.ErrInstanceRecordInvalid) {
		return err
	}
	if !pathExists(filepath.Join(s.deviceResetLimaHome(), baseBuildInstance, "lima.yaml")) {
		return nil
	}
	return s.runCageContext(s.operationContext(), "stop", "--keep-proxy", baseBuildInstance)
}

// storageLeft names the folders with an old copy of the storage that a
// finished deletion could not take along: no later start could either. all:
// the deletion took all data, not the old environments alone.
func storageLeft(left []string, all bool) error {
	if len(left) == 0 {
		return nil
	}
	const next = "需要清理时，先确认文件夹里是这个环境留下的旧数据，再手动删除"
	names := strings.Join(left, "、")
	if all {
		return usererror.Fail("删除全部数据", "原因是旧存储 "+names+" 的磁盘没有连接、不允许删除，或那里不是这个环境的数据，其余数据已经删除", next, nil)
	}
	return usererror.Fail("删除旧环境", "原因是旧存储 "+names+" 的磁盘没有连接、不允许删除，或那里不是这个环境的数据，其余旧环境已经删除", next, nil)
}

// accountDataStorage is why the environment's storage cannot be reached now,
// as with its disk away: nothing in it would be deleted. gone says that the
// storage folder itself was deleted, which leaves nothing to delete.
func (s *Server) accountDataStorage() (gone bool, err error) {
	location, err := cage.GetStorageLocation(s.profile)
	if location.Missing {
		return true, nil
	}
	return false, err
}

func accountDataAway(err error) error {
	return usererror.Fail("删除全部数据", "原因是环境存储现在无法访问（"+diagnostics.Redact(err.Error())+"），环境和旧环境都没有删除", "连接环境存储所在的磁盘，再重新打开 Cage lite", err)
}

// oldEnvironments are the environments and copies of the storage kept aside
// now, as accountWipe.OldEnvironments names them.
func (s *Server) oldEnvironments() ([]string, error) {
	state := filepath.Join(s.profile, "state")
	var names []string
	for _, folder := range []string{filepath.Base(s.deviceResetArchivesRoot()), removedGuestsDir} {
		entries, err := os.ReadDir(filepath.Join(state, folder))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		for _, entry := range entries {
			names = append(names, folder+"/"+entry.Name())
		}
	}
	kept, err := cage.KeptStorage(s.profile)
	return append(names, kept...), err
}

// removeOldEnvironments is the job that goes on with a deletion of all data
// after a new account was created: the environments kept aside at the time go,
// and nothing else.
func (s *Server) removeOldEnvironments() error {
	wipe := s.loadAccountWipe()
	if wipe == nil {
		return nil
	}
	var left []string
	if len(wipe.OldEnvironments) > 0 {
		if _, err := s.accountDataStorage(); err != nil {
			return accountDataAway(err)
		}
		s.setMessage("正在删除旧环境…")
		then := func(folder string) func(string) bool {
			return func(name string) bool { return slices.Contains(wipe.OldEnvironments, folder+"/"+name) }
		}
		archives := s.deviceResetArchivesRoot()
		var err error
		left, err = cage.RemoveKeptStorage(s.profile, wipe.OldEnvironments, s.removeKeptState)
		if err = errors.Join(err,
			s.removeDeviceArchives(s.operationContext(), then(filepath.Base(archives))),
			removeSetAsideGuests(filepath.Join(s.profile, "state"), then(removedGuestsDir))); err != nil {
			return usererror.Fail("删除旧环境", "原因是部分旧环境未能删除（"+diagnostics.Redact(err.Error())+"）", "关闭占用这些文件的程序，再重新打开 Cage lite", err)
		}
	}
	// Read again: deleting takes a while, and a network check can have cleared
	// the environment's sign-ins meanwhile.
	if wipe = s.loadAccountWipe(); wipe == nil {
		return nil
	}
	wipe.DataDone, wipe.OldEnvironments = true, nil
	if err := s.saveAccountWipe(wipe); err != nil {
		return err
	}
	return storageLeft(left, false)
}

// every chooses all old environments.
func every(string) bool { return true }
