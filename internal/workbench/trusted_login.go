package workbench

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// Only the local launcher possesses the controller token. Its independent
// cookie jar carries this proof; the browser and SSH tickets never receive it.
func trustedViewProof(token string) string {
	digest := sha256.Sum256([]byte("trusted desktop view\x00" + token))
	return hex.EncodeToString(digest[:])
}

// A request the desktop gateway marks as not from the window
// (notWindowHeader) is not the window, though the gateway's local transport
// carries the proof for it: neither for 记住我 / 受信任的本机 account access
// nor for any other check of the window.
func (s *Server) hasTrustedView(r *http.Request) bool {
	if r.Header.Get(notWindowHeader) != "" {
		return false
	}
	c, err := r.Cookie(s.cookieName() + "-desktop")
	return err == nil && equalSecret(c.Value, trustedViewProof(s.token))
}

// remoteDesktopProof authenticates a desktop client that established its
// session via SSH server-entry. Browsers and paired phones never receive it.
func remoteDesktopProof(token string) string {
	digest := sha256.Sum256([]byte("trusted remote desktop\x00" + token))
	return hex.EncodeToString(digest[:])
}

func (s *Server) hasRemoteDesktopView(r *http.Request) bool {
	c, err := r.Cookie(s.cookieName() + "-remote-desktop")
	return err == nil && equalSecret(c.Value, remoteDesktopProof(s.token))
}

// hasPluginControlView reports whether r comes from the local desktop window or
// an SSH-authenticated desktop client gateway.
func (s *Server) hasPluginControlView(r *http.Request) bool {
	return s.hasTrustedView(r) || s.hasRemoteDesktopView(r)
}

func validTrustedID(id string) bool {
	if id == "" {
		return true
	}
	_, err := hex.DecodeString(id)
	return len(id) == 64 && err == nil
}

type trustedLoginRequest struct {
	Action       string `json:"action"`
	ConnectionID string `json:"connection_id,omitempty"`
	Token        string `json:"token,omitempty"`
	InstanceID   string `json:"instance_id,omitempty"`
	Password     string `json:"password,omitempty"`
	// SystemProof stands for the password when 记住我 is turned on: the
	// system's sign-in the native launcher verified (user 12-13). It is
	// minted and consumed by the same workload controller.
	SystemProof string `json:"system_proof,omitempty"`
}

// localWindowKey marks a trusted-login request that came from this
// computer's own window (Server.clientRequest), which alone may carry a
// system proof.
type localWindowKey struct{}

func fromLocalWindowContext(r *http.Request) bool {
	local, _ := r.Context().Value(localWindowKey{}).(bool)
	return local
}

// Domain errors travel as data through the authenticated launcher client, which
// deliberately discards HTTP error bodies. Neither credential reaches the web UI.
type trustedLoginReply struct {
	Error string `json:"error,omitempty"`
}

func (d *desktopGateway) trustedLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "需要 POST 请求", 405)
		return
	}
	var in trustedLoginRequest
	if !readJSON(w, r, &in) {
		return
	}
	if in.SystemProof != "" && !fromLocalWindowContext(r) {
		http.Error(w, errProofLocalOnly.Error(), http.StatusForbidden)
		return
	}
	d.change.Lock()
	defer d.change.Unlock()
	session, remote, err := d.acquire(in.ConnectionID)
	local, ok := d.local.(*desktopLocal)
	if err != nil || remote || !ok {
		http.Error(w, "请返回当前本机工作台", 409)
		return
	}
	c, err := openController(local.profile)
	if err != nil {
		http.Error(w, "本机后台无法连接", 503)
		return
	}
	defer c.close()
	if c.origin != session.Origin {
		http.Error(w, "本机后台已切换", 409)
		return
	}
	in.Token, in.InstanceID = c.record.Token, session.Manifest.InstanceID
	var reply trustedLoginReply
	status, err := c.callContext(r.Context(), "POST", "/api/desktop-local/trusted-login", in, &reply)
	if err != nil || status != http.StatusOK {
		http.Error(w, "本机后台未接受登录请求，请确认已更新 Cage lite", 409)
		return
	}
	if reply.Error != "" {
		// A wrong password is a 400 like every other password check, so the
		// page says it in the password field (「开启记住我」, user 12-13).
		status := http.StatusConflict
		if reply.Error == "密码不正确" {
			status = http.StatusBadRequest
		}
		http.Error(w, reply.Error, status)
		return
	}
	jsonReply(w, map[string]bool{"ok": true})
}

func (s *Server) localTrustedLogin(w http.ResponseWriter, r *http.Request) {
	var in trustedLoginRequest
	if !readJSON(w, r, &in) {
		return
	}
	if s.account == nil || !equalSecret(in.Token, s.token) || in.InstanceID != s.instanceID {
		http.Error(w, "Launcher refused", http.StatusUnauthorized)
		return
	}
	_, finish, err := s.beginActivity(r.Context())
	if err != nil {
		http.Error(w, "后台正在更新", 503)
		return
	}
	defer finish()
	if in.Action == "create" {
		jsonReply(w, trustedLoginReply{Error: "请先注册 Cage lite 用户名和密码，再开始安装"})
		return
	}
	// The system's sign-in in place of the password: only to turn on
	// 记住我, once, while the proof lasts.
	proven := false
	if in.SystemProof != "" {
		if in.Action != "enable" || !s.systemProofs.consume(in.SystemProof) {
			jsonReply(w, trustedLoginReply{Error: errSystemProofInvalid.Error()})
			return
		}
		proven = true
	}
	devices, err := trustedLocalDir()
	if err == nil {
		err = s.account.trustedLoginWith(in.Action, in.Password, devices, proven)
	}
	reply := trustedLoginReply{}
	if err != nil {
		reply.Error = err.Error()
	}
	jsonReply(w, reply)
}

// trustedLocalDir holds this system user's 记住我 and 受信任的本机
// credentials, outside the Cage profile.
var trustedLocalDir = func() (string, error) {
	base, err := os.UserConfigDir()
	if runtime.GOOS == "windows" {
		base = os.Getenv("LOCALAPPDATA")
	}
	if !filepath.IsAbs(base) {
		err = errors.New("无法确定本机系统用户配置目录")
	}
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "Cage", "trusted-local"), nil
}

func (a *localAccount) trustedLogin(action, password, devices string) error {
	return a.trustedLoginWith(action, password, devices, false)
}

// trustedLoginWith: proven, the system's sign-in stood for the password, so
// "enable" wraps the data key already open instead of opening it again.
func (a *localAccount) trustedLoginWith(action, password, devices string, proven bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	switch action {
	case "create":
		if a.record != nil {
			return errors.New("已有账户，请使用原登录方式")
		}
		record := &accountRecord{Version: 1, Username: "本机用户", TrustedDevice: randomToken()}
		secret := randomToken()
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return err
		}
		defer clear(key)
		if err := sealAccountKey(record, secret, key); err != nil {
			return err
		}
		path := filepath.Join(devices, record.TrustedDevice+".json")
		// Store the wrapping credential first. A crash cannot publish a record
		// whose credential has not been persisted.
		if err := writePrivate(path, secret); err != nil {
			return errors.New("无法保存当前系统用户的信任凭据")
		}
		if err := writePrivate(a.path, record); err != nil {
			_ = os.Remove(path)
			return errors.New("无法保存本机工作区")
		}
		a.record = record
		a.setKey(append([]byte(nil), key...))
		a.trustedSession = true
	case "enable":
		if a.record == nil || a.record.TrustedDevice != "" || len(a.key) != 32 {
			return errors.New("请先用本机账户登录")
		}
		var key []byte
		if proven {
			key = append([]byte(nil), a.key...)
		} else {
			if time.Now().Before(a.nextAttempt) {
				return errors.New("请稍后再试")
			}
			opened, err := openAccountKey(a.record, password)
			if err != nil {
				a.nextAttempt = time.Now().Add(time.Second)
				return err
			}
			key = opened
			a.nextAttempt = time.Time{}
		}
		defer clear(key)
		secret := randomToken()
		raw, err := hex.DecodeString(secret)
		if err != nil {
			return err
		}
		defer clear(raw)
		aead, err := deviceAEAD(raw)
		if err != nil {
			return err
		}
		device := accountDevice{ID: randomToken(), Nonce: make([]byte, aead.NonceSize())}
		if _, err = rand.Read(device.Nonce); err != nil {
			return err
		}
		device.SealedKey = aead.Seal(nil, device.Nonce, key, []byte("trusted:"+device.ID))
		record := *a.record
		record.TrustedUnlock = &device
		// The shared desktop grant replaces the older macOS automatic grant.
		// Keep biometric unlock independent, and revoke both automatic paths
		// when the user turns off Remember me.
		record.Devices = maps.Clone(record.Devices)
		delete(record.Devices, "automatic")
		path := filepath.Join(devices, device.ID+".json")
		if err = writePrivate(path, secret); err != nil {
			return errors.New("无法保存本机信任凭据")
		}
		if err = writePrivate(a.path, &record); err != nil {
			_ = os.Remove(path)
			return errors.New("本机信任未能保存")
		}
		previous := a.record.TrustedUnlock
		a.record = &record
		if previous != nil {
			_ = os.Remove(filepath.Join(devices, previous.ID+".json"))
		}
	case "disable":
		if a.record == nil || len(a.key) != 32 {
			return errors.New("请先解锁 Cage lite")
		}
		if a.record.TrustedUnlock == nil && a.record.Devices["automatic"].ID == "" {
			return nil
		}
		record := *a.record
		record.TrustedUnlock = nil
		record.Devices = maps.Clone(record.Devices)
		delete(record.Devices, "automatic")
		if err := writePrivate(a.path, &record); err != nil {
			return errors.New("本机信任未能关闭")
		}
		a.record = &record
	case "resume":
		if a.record == nil || (a.record.TrustedDevice == "" && a.record.TrustedUnlock == nil) || a.record.RequireAuthentication {
			return errors.New("请使用原有账户验证方式")
		}
		if len(a.key) == 32 {
			return nil
		}
		id := a.record.TrustedDevice
		if a.record.TrustedUnlock != nil {
			id = a.record.TrustedUnlock.ID
		}
		path := filepath.Join(devices, id+".json")
		if err := host.CheckPrivateFile(path); err != nil {
			return errors.New("找不到当前系统用户的私有信任凭据，请恢复备份")
		}
		data, err := os.ReadFile(path)
		var secret string
		if err != nil || len(data) > 128 || json.Unmarshal(data, &secret) != nil || len(secret) != 64 {
			return errors.New("本机信任凭据无法读取，请恢复备份")
		}
		var key []byte
		if device := a.record.TrustedUnlock; device != nil {
			raw, decodeErr := hex.DecodeString(secret)
			if decodeErr != nil {
				return errors.New("本机信任凭据无效")
			}
			defer clear(raw)
			aead, cipherErr := deviceAEAD(raw)
			if cipherErr != nil {
				return cipherErr
			}
			key, err = aead.Open(nil, device.Nonce, device.SealedKey, []byte("trusted:"+device.ID))
		} else {
			key, err = openAccountKey(a.record, secret)
		}
		if err != nil {
			return errors.New("信任凭据与工作区不匹配，请恢复备份")
		}
		a.setKey(key)
		a.trustedSession = true
	case "protect":
		if a.record == nil || a.record.TrustedDevice == "" || len(a.key) != 32 {
			return errors.New("请先在受信任的本机进入工作区")
		}
		if err := validAccountPassword(password); err != nil {
			return err
		}
		record := *a.record
		record.TrustedDevice = ""
		if err := sealAccountKey(&record, password, a.key); err != nil {
			return err
		}
		if err := writePrivate(a.path, &record); err != nil {
			return errors.New("密码未能保存，仍可使用本机登录")
		}
		a.record = &record
	default:
		return errors.New("未知的信任登录操作")
	}
	return nil
}
