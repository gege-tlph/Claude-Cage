package workbench

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

const vaultDomain = "Cage password vault v1"
const vaultLimit = 4 << 20

type vaultEntry struct {
	ID       string `json:"id"`
	Origin   string `json:"origin"`
	Username string `json:"username"`
	Password string `json:"password,omitempty"`
	Updated  string `json:"updated"`
}
type vaultData struct {
	Entries        []vaultEntry      `json:"entries"`
	Blocked        []string          `json:"blocked"`
	GuestPasswords map[string]string `json:"guest_passwords,omitempty"`
	// Dismissed counts, by site, the save prompts answered 暂不保存 since the
	// site's last save: from vaultQuietAfter on, its prompts no longer open
	// by themselves.
	Dismissed map[string]int `json:"dismissed,omitempty"`
}

const vaultQuietAfter = 3

type vaultEnvelope struct {
	Version int    `json:"version"`
	Nonce   []byte `json:"nonce"`
	Data    []byte `json:"data"`
}

func vaultOrigin(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(raw, "\x00\r\n") || len(raw) > 4096 {
		return "", errors.New("密码保险箱只支持 HTTPS 网站地址")
	}
	host := strings.ToLower(u.Host)
	if u.Port() == "443" {
		host = strings.TrimSuffix(host, ":443")
	}
	return "https://" + host, nil
}

// The account mutex serializes vault transactions with lock/password changes.
// No decrypted database or derived key is retained between requests.
func (a *localAccount) withVault(ctx context.Context, mutate bool, fn func(*vaultData) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.key) != 32 || ctx.Err() != nil {
		return errors.New("请先解锁 Cage lite")
	}
	mac := hmac.New(sha256.New, a.key)
	mac.Write([]byte(vaultDomain))
	key := mac.Sum(nil)
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return err
	}
	path := filepath.Join(filepath.Dir(a.path), "password-vault.json")
	db := vaultData{Entries: []vaultEntry{}, Blocked: []string{}}
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return errors.New("无法读取密码保险箱")
	}
	if err == nil {
		if host.CheckPrivateFile(path) != nil {
			return errors.New("密码保险箱文件权限不安全")
		}
		var sealed vaultEnvelope
		if len(raw) > vaultLimit*2 || json.Unmarshal(raw, &sealed) != nil || sealed.Version != 1 || len(sealed.Nonce) != aead.NonceSize() {
			return errors.New("密码保险箱损坏，请从备份恢复；现有文件未修改")
		}
		plain, err := aead.Open(nil, sealed.Nonce, sealed.Data, []byte(vaultDomain))
		if err != nil {
			return errors.New("密码保险箱无法解密；现有文件未修改")
		}
		defer clear(plain)
		if len(plain) > vaultLimit || json.Unmarshal(plain, &db) != nil {
			return errors.New("密码保险箱内容无效；现有文件未修改")
		}
	}
	if err = fn(&db); err != nil {
		return err
	}
	if !mutate {
		return nil
	}
	if ctx.Err() != nil {
		return errors.New("操作已取消")
	}
	plain, err := json.Marshal(db)
	if err != nil {
		return err
	}
	defer clear(plain)
	if len(plain) > vaultLimit {
		return errors.New("密码保险箱已满，请删除不再使用的记录")
	}
	nonce := make([]byte, aead.NonceSize())
	if _, err = rand.Read(nonce); err != nil {
		return err
	}
	if err = writePrivate(path, vaultEnvelope{1, nonce, aead.Seal(nil, nonce, plain, []byte(vaultDomain))}); err != nil {
		return errors.New("密码保险箱未能保存，请检查磁盘空间与权限")
	}
	return nil
}

func (db *vaultData) save(entry vaultEntry) error {
	origin, err := vaultOrigin(entry.Origin)
	if err != nil {
		return err
	}
	entry.Origin = origin
	if len(entry.Username) > 1024 || len(entry.Password) > 8192 || strings.ContainsAny(entry.Username, "\x00\r\n") {
		return errors.New("账号或密码过长或无效")
	}
	index := -1
	for i, old := range db.Entries {
		if old.ID == entry.ID && entry.ID != "" {
			index = i
		}
		if old.Origin == origin && old.Username == entry.Username && old.ID != entry.ID {
			return errors.New("此网站已有同名账号")
		}
	}
	if entry.ID != "" && index < 0 {
		return errors.New("密码记录不存在，请刷新后重试")
	}
	if index >= 0 && entry.Password == "" {
		entry.Password = db.Entries[index].Password
	}
	if entry.Password == "" {
		return errors.New("请输入密码")
	}
	entry.Updated = time.Now().UTC().Format(time.RFC3339)
	if index >= 0 {
		db.Entries[index] = entry
	} else {
		entry.ID = randomToken()
		db.Entries = append(db.Entries, entry)
	}
	db.Blocked = slices.DeleteFunc(db.Blocked, func(s string) bool { return s == origin })
	return nil
}

// After 查看密码 or 复制密码 is verified, the same window shows or copies
// again without asking for a minute (D1). A grace is a token the
// page keeps in memory only: it forgets it when the window loses focus or is
// left, and sends "forget" so it ends here too. Locking ends every grace (the
// key goes; unlocking again rotates the lease it was bound to), and so does
// asking from another window or connection.
const (
	vaultGraceLifetime = time.Minute
	vaultGraceLimit    = 4
)

var errVaultGraceEnded = errors.New("免验证时间已结束，请重新验证")

// vaultNow is the clock of the graces; tests move it.
var vaultNow = time.Now

type vaultGrace struct {
	expires    time.Time
	lease      string
	local      bool
	connection string
}

// grantVaultGrace starts a grace for the window that just verified.
func (a *localAccount) grantVaultGrace(local bool, connection string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := vaultNow()
	if a.vaultGraces == nil {
		a.vaultGraces = map[string]vaultGrace{}
	}
	for token, grace := range a.vaultGraces {
		if !now.Before(grace.expires) || grace.lease != a.vaultLease {
			delete(a.vaultGraces, token)
		}
	}
	// A few windows at most: the oldest gives way.
	for len(a.vaultGraces) >= vaultGraceLimit {
		oldest, at := "", time.Time{}
		for token, grace := range a.vaultGraces {
			if oldest == "" || grace.expires.Before(at) {
				oldest, at = token, grace.expires
			}
		}
		delete(a.vaultGraces, oldest)
	}
	token := randomToken()
	a.vaultGraces[token] = vaultGrace{expires: now.Add(vaultGraceLifetime), lease: a.vaultLease, local: local, connection: connection}
	return token
}

// checkVaultGrace accepts a grace from the window it was given to, before it
// ends, while the account stays unlocked.
func (a *localAccount) checkVaultGrace(token string, local bool, connection string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.key) != 32 {
		return errors.New("请先解锁 Cage lite")
	}
	for issued, grace := range a.vaultGraces {
		if !equalSecret(issued, token) {
			continue
		}
		if vaultNow().Before(grace.expires) && grace.lease == a.vaultLease && grace.local == local && grace.connection == connection {
			return nil
		}
		delete(a.vaultGraces, issued)
		break
	}
	return errVaultGraceEnded
}

// endVaultGrace ends a grace at once: its window lost focus or was left.
func (a *localAccount) endVaultGrace(token string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for issued := range a.vaultGraces {
		if equalSecret(issued, token) {
			delete(a.vaultGraces, issued)
		}
	}
}

// endVaultGraces ends every grace (locking).
func (a *localAccount) endVaultGraces() {
	a.vaultGraces = nil
}

// Reauthentication does not rotate the access epoch or enable automatic login.
func (a *localAccount) verifyVaultPassword(password string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.record != nil && a.record.TrustedDevice != "" {
		return errors.New("查看或复制密码前，请在本机的「设置 → 账户」设置密码")
	}
	if len(a.key) != 32 {
		return errors.New("请先解锁 Cage lite")
	}
	if time.Now().Before(a.nextAttempt) {
		return errors.New("请稍后再试")
	}
	key, err := openAccountKey(a.record, password)
	defer clear(key)
	if err != nil {
		a.nextAttempt = time.Now().Add(time.Second)
		return err
	}
	a.nextAttempt = time.Time{}
	return nil
}
