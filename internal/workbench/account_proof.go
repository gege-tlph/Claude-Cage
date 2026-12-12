package workbench

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// A system proof stands for the system's own sign-in (Windows Hello or the
// Windows password, Touch ID or the Mac's password) in place of the Cage
// password (user 12-11). Only the native launcher mints one, after the
// system has checked its user: it holds the controller token, which the page
// never sees. The page receives the proof once and sends it with the one
// action it was asked for. Each proof is accepted once, for a short while,
// and only from this computer's own window.
const (
	systemProofLifetime = 2 * time.Minute
	systemProofLimit    = 4
)

type systemProofs struct {
	mu     sync.Mutex
	issued map[string]time.Time
	now    func() time.Time
}

func (p *systemProofs) clock() time.Time {
	if p.now != nil {
		return p.now()
	}
	return time.Now()
}

func (p *systemProofs) mint() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.clock()
	if p.issued == nil {
		p.issued = map[string]time.Time{}
	}
	for proof, expires := range p.issued {
		if !now.Before(expires) {
			delete(p.issued, proof)
		}
	}
	// A few outstanding at most: the oldest gives way.
	for len(p.issued) >= systemProofLimit {
		oldest, at := "", time.Time{}
		for proof, expires := range p.issued {
			if oldest == "" || expires.Before(at) {
				oldest, at = proof, expires
			}
		}
		delete(p.issued, oldest)
	}
	proof := randomToken()
	p.issued[proof] = now.Add(systemProofLifetime)
	return proof
}

// consume accepts a proof once, before it expires.
func (p *systemProofs) consume(proof string) bool {
	if len(proof) != 64 {
		return false
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for issued, expires := range p.issued {
		if equalSecret(issued, proof) {
			delete(p.issued, issued)
			return p.clock().Before(expires)
		}
	}
	return false
}

// localSystemProof is POST /api/desktop-local/system-proof: the native
// launcher, after the system verified its user, asks for a proof with the
// controller token (AccountSystemProof).
func (s *Server) localSystemProof(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if s.clientOnly || s.desktopEntry || s.account == nil || !equalSecret(in.Token, s.token) {
		http.Error(w, "Launcher refused", http.StatusUnauthorized)
		return
	}
	jsonReply(w, map[string]string{"proof": s.systemProofs.mint()})
}

// AccountSystemProof is `cage account-proof --json`, run by the native
// launcher once the system has verified its user: a proof from this
// computer's own workload controller.
func AccountSystemProof(configPath string) (string, error) {
	c, err := openController(filepath.Dir(configPath))
	if err != nil {
		return "", errors.New("本机后台无法连接")
	}
	defer c.close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var reply struct {
		Proof string `json:"proof"`
	}
	status, err := c.callContext(ctx, "POST", "/api/desktop-local/system-proof", map[string]string{"token": c.record.Token}, &reply)
	if err != nil || status != http.StatusOK || len(reply.Proof) != 64 {
		return "", errors.New("本机后台未接受系统账户验证，请确认已更新 Cage lite")
	}
	return reply.Proof, nil
}

// fromLocalWindow reports whether r comes from this computer's own Cage lite
// window: never a browser, a paired phone, another computer or the Agent.
// The desktop gateway forwards a browser's or a phone's request with the
// window proof and marks it (notWindowHeader).
func (s *Server) fromLocalWindow(r *http.Request) bool {
	if !s.hasTrustedView(r) || requestInitiator(r) == jobInitiatorAgent || r.Header.Get(notWindowHeader) != "" {
		return false
	}
	connection := requestConnection(r)
	return connection == "" || connection == "local"
}

// accountProof is what confirms an account action: the password, the
// system's sign-in (system_proof), or, where the system has no sign-in to
// ask for, the account name.
type accountProof struct {
	Password    string
	SystemProof string
	Username    string
}

var (
	errSystemProofInvalid = errors.New("系统账户验证已失效，请重新验证")
	errAccountNameWrong   = errors.New("账户名不一致")
	errProofLocalOnly     = errors.New("仅限在本机的 Cage lite 窗口操作")
)

// systemSignInMissing: Linux desktops have no system sign-in the launcher
// can ask for (verifySystemAccount answers available:false there), so the
// account name stands in. Windows and macOS always ask the system: an
// account without a password is verified there by having none.
var systemSignInMissing = func() bool { return runtime.GOOS == "linux" }

// checkProofWithoutPassword accepts a system proof or, where allowed, the
// account name. byName also allows the name: the account has no password of
// its own (受信任的本机). It does not check a password.
func (s *Server) checkProofWithoutPassword(r *http.Request, proof accountProof, byName bool) error {
	if !s.fromLocalWindow(r) {
		return errProofLocalOnly
	}
	switch {
	case proof.SystemProof != "":
		if !s.systemProofs.consume(proof.SystemProof) {
			return errSystemProofInvalid
		}
		return nil
	case proof.Username != "" && (byName || systemSignInMissing()):
		if strings.TrimSpace(proof.Username) != s.account.view().Username {
			return errAccountNameWrong
		}
		return nil
	}
	return errSystemProofInvalid
}
