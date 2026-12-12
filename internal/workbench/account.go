package workbench

import (
	"net/http"
	"slices"
)

func (s *Server) accountStatus(w http.ResponseWriter, r *http.Request) {
	jsonReply(w, s.accountView(r))
}

func (s *Server) accountView(r *http.Request) accountView {
	v := s.account.viewFor(s.hasTrustedView(r))
	v.BackgroundRunning = s.vmRunning()
	return v
}

// accountActions are the routes under /api/account/. There is no sign-out:
// one account per computer, and 锁定 keeps it (user 12-11).
var accountActions = []string{"create", "unlock", "profile", "password", "verify-password", "lock", "suspend", "device-enroll", "device-revoke", "device-unlock",
	"recovery-generate", "recovery-check", "recovery-reset", "forgot-reset", "delete"}

// accountLockedActions are answered while the workspace is locked: they
// open it, or reset a password nobody remembers.
var accountLockedActions = []string{"create", "unlock", "device-unlock", "recovery-check", "recovery-reset", "forgot-reset"}

// accountLocalActions are refused anywhere but this computer's own window:
// whoever reaches the screen from a browser, a phone or another computer
// could otherwise wipe the account and take the environment.
var accountLocalActions = []string{"forgot-reset", "delete"}

func (s *Server) accountAction(w http.ResponseWriter, r *http.Request) {
	if s.account == nil {
		http.Error(w, "本地账户尚未初始化", 503)
		return
	}
	action := r.PathValue("action")
	if !slices.Contains(accountActions, action) {
		http.NotFound(w, r)
		return
	}
	if slices.Contains(accountLocalActions, action) && !s.fromLocalWindow(r) {
		http.Error(w, errProofLocalOnly.Error(), http.StatusForbidden)
		return
	}
	if !slices.Contains(accountLockedActions, action) {
		if _, ok := s.account.accessFor(s.hasTrustedView(r), false); !ok {
			s.account.markMissingAccount(w)
			http.Error(w, "请先解锁 Cage lite", http.StatusLocked)
			return
		}
	}
	if (action == "lock" || action == "device-enroll") && s.account.view().TrustedLocal {
		http.Error(w, "请先在本机的「设置 → 账户」设置密码", http.StatusConflict)
		return
	}
	var input struct {
		Username        string           `json:"username"`
		Password        string           `json:"password"`
		ConfirmPassword string           `json:"confirm_password"`
		OldPassword     string           `json:"old_password"`
		RecoveryKey     string           `json:"recovery_key"`
		SystemProof     string           `json:"system_proof"`
		Scope           string           `json:"scope"`
		Avatar          string           `json:"avatar"`
		Kind            string           `json:"kind"`
		Credential      deviceCredential `json:"credential"`
	}
	if !readJSON(w, r, &input, 3<<20) {
		return
	}
	s.account.mu.Lock()
	vaultLease := s.account.vaultLease
	s.account.mu.Unlock()
	var err error
	var recoveryKey string
	if busy, ok := accountBusyText[action]; ok {
		if !s.op.TryLock() {
			http.Error(w, busy, http.StatusConflict)
			return
		}
		defer s.op.Unlock()
		if s.busy() {
			http.Error(w, busy, http.StatusConflict)
			return
		}
	}
	switch action {
	case "create":
		if input.Password != input.ConfirmPassword {
			http.Error(w, "两次密码不一致", 400)
			return
		}
		recoveryKey, err = s.account.createAccount(input.Username, input.Password, input.Avatar)
	case "recovery-generate":
		if input.Password != "" {
			recoveryKey, err = s.account.generateRecovery(input.Password)
		} else if err = s.checkProofWithoutPassword(r, accountProof{SystemProof: input.SystemProof, Username: input.Username}, false); err == nil {
			recoveryKey, err = s.account.regenerateRecovery()
		}
	case "recovery-check":
		err = s.account.checkRecovery(input.RecoveryKey)
	case "recovery-reset":
		if input.Password != input.ConfirmPassword {
			http.Error(w, "两次密码不一致", http.StatusBadRequest)
			return
		}
		recoveryKey, err = s.account.resetPassword(input.RecoveryKey, input.Password)
	case "forgot-reset":
		if input.Password != input.ConfirmPassword {
			http.Error(w, "两次密码不一致", http.StatusBadRequest)
			return
		}
		if err = validAccountPassword(input.Password); err != nil {
			break
		}
		if err = s.checkProofWithoutPassword(r, accountProof{SystemProof: input.SystemProof, Username: input.Username}, false); err != nil {
			break
		}
		recoveryKey, err = s.resetWithoutKey(r.Context(), input.Password)
	case "delete":
		if input.Scope != accountWipeAccount && input.Scope != accountWipeAll {
			http.Error(w, "删除范围无效", http.StatusBadRequest)
			return
		}
		if input.Scope == accountWipeAll {
			if err = s.requireStorageReady(); err != nil {
				break
			}
		}
		trustedLocal := s.account.view().TrustedLocal
		if input.Password != "" && !trustedLocal {
			err = s.account.checkPassword(input.Password)
		} else {
			err = s.checkProofWithoutPassword(r, accountProof{SystemProof: input.SystemProof, Username: input.Username}, trustedLocal)
		}
		if err != nil {
			break
		}
		if err = s.deleteAccount(r.Context(), input.Scope); err != nil {
			break
		}
		if input.Scope == accountWipeAll {
			// The environment stops and goes with this computer's data; the
			// window meanwhile offers to create an account.
			if _, jobErr := s.submitJobWithInitiator(requestInitiator(r), "account-delete", s.removeAccountData); jobErr != nil {
				requestError(w, jobErr)
				return
			}
		}
	case "unlock":
		err = s.account.unlock(input.Password)
	case "profile":
		err = s.account.updateProfile(input.Username, input.Avatar)
	case "password":
		if input.Password != input.ConfirmPassword {
			http.Error(w, "两次密码不一致", 400)
			return
		}
		// The Cage password is this computer's own; Ferry's is separate
		// (2026-11-30) and is not changed here. Signed in, the data key is
		// open: the system's sign-in may stand for a forgotten password, and
		// nothing is lost (user 12-11).
		if input.OldPassword != "" {
			err = s.account.changePassword(input.OldPassword, input.Password)
		} else if err = validAccountPassword(input.Password); err == nil {
			if err = s.checkProofWithoutPassword(r, accountProof{SystemProof: input.SystemProof, Username: input.Username}, false); err == nil {
				err = s.account.rewrapPassword(input.Password)
			}
		}
	case "verify-password":
		// 修改密码's first step (user 12-13): the current password, checked
		// and throttled as 解锁 checks it; nothing changes. The system's
		// sign-in is checked at the save, which consumes it.
		if err = s.account.checkPassword(input.Password); err == nil {
			jsonReply(w, map[string]bool{"ok": true})
			return
		}
	case "lock":
		err = s.account.lockAccess(false)
	case "suspend":
		s.account.lock()
	case "device-enroll":
		var credential deviceCredential
		credential, err = s.account.enrollDevice(input.Kind)
		if err == nil {
			jsonReply(w, credential)
			return
		}
	case "device-revoke":
		err = s.account.revokeDevice(input.Kind)
	case "device-unlock":
		err = s.account.unlockDevice(input.Kind, input.Credential)
	}
	if err != nil {
		requestError(w, err)
		return
	}
	if action == "unlock" || action == "device-unlock" || action == "recovery-reset" {
		s.refreshShellLoginWatch()
		s.restartPluginsAfterUnlock()
	}
	if action == "lock" || action == "suspend" || action == "recovery-reset" || action == "forgot-reset" || action == "delete" {
		s.clearBrowserVault(vaultLease)
	}
	if recoveryKey != "" {
		jsonReply(w, struct {
			accountView
			RecoveryKey string `json:"recovery_key"`
		}{s.accountView(r), recoveryKey})
		return
	}
	s.accountStatus(w, r)
}

// accountBusyText: the account actions that take the operation lock alone,
// and what each says while another operation holds it (any job, the Claude
// Desktop install too). Each names its own action: 「…请等待完成后设置密码」
// was said for deleting and resetting too (button audit A8).
var accountBusyText = map[string]string{
	"password":       "保存密码失败，原因是另一个操作仍在进行。解决建议：等它结束后重试。",
	"recovery-reset": "重置密码失败，原因是另一个操作仍在进行。解决建议：等它结束后重试。",
	"forgot-reset":   "清除并重置密码失败，原因是另一个操作仍在进行。解决建议：等它结束后重试。",
	"delete":         "删除账户失败，原因是另一个操作仍在进行。解决建议：等它结束后重试。",
}
