package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Claude Code's sign-in on this computer itself, outside the environment, for
// the report to Ferry (ferry_telemetry.go). Claude Code (its VS Code extension
// too) names the account in oauthAccount of ~/.claude.json, beside its
// credentials file, of which only the existence is looked at. Nothing else is
// read: no browser, no conversation, no keyring.

const (
	appClaudeCode    = "claude_code"
	appClaudeDesktop = "claude_desktop"

	// ~/.claude.json grows with every project it remembers.
	hostLoginMaxFile = 64 << 20
)

// agentLogin is an account an agent program is signed in to.
type agentLogin struct {
	App   string `json:"app,omitempty"`
	Email string `json:"email,omitempty"`
	Org   string `json:"org,omitempty"`
	Plan  string `json:"plan,omitempty"`
	// OwnExit: in the environment, the account goes out through an exit of
	// its own.
	OwnExit bool `json:"own_exit,omitempty"`
}

// cleanAgentLogin takes a sign-in only with an address, and nothing longer
// than such a field can be.
func cleanAgentLogin(l agentLogin) (agentLogin, bool) {
	field := func(value string, limit int) string {
		value = strings.TrimSpace(value)
		if !utf8.ValidString(value) || strings.ContainsFunc(value, unicode.IsControl) || len(value) > limit {
			return ""
		}
		return value
	}
	l.Email = strings.ToLower(field(l.Email, 254))
	l.Org, l.Plan = field(l.Org, 128), strings.ToLower(field(l.Plan, 32))
	return l, emailDomain(l.Email) != ""
}

func emailDomain(email string) string {
	at := strings.LastIndexByte(email, '@')
	if at <= 0 {
		return ""
	}
	return email[at+1:]
}

// hostLoginDirs says where Claude Code keeps its sign-in. Tests replace it.
var hostLoginDirs = func() (home, claude string, err error) {
	home, err = os.UserHomeDir()
	return home, os.Getenv("CLAUDE_CONFIG_DIR"), err
}

// hostLoginReader reads a file again only when it changed: ~/.claude.json can
// be megabytes, and the look comes round twice a minute.
type hostLoginReader struct {
	files map[string]hostLoginFile
}

type hostLoginFile struct {
	size  int64
	mod   time.Time
	login *agentLogin
}

// read lists the sign-ins of this computer. An error says they are not known
// now (a file is being written): no sign-in may be taken as gone then.
func (r *hostLoginReader) read() ([]agentLogin, error) {
	home, claude, err := hostLoginDirs()
	if err != nil {
		return nil, err
	}
	// With CLAUDE_CONFIG_DIR set, both files are in that directory; without,
	// the settings are beside ~/.claude.
	settings, credentials := filepath.Join(home, ".claude.json"), filepath.Join(home, ".claude", ".credentials.json")
	if claude != "" {
		settings, credentials = filepath.Join(claude, ".claude.json"), filepath.Join(claude, ".credentials.json")
	}
	var logins []agentLogin
	login, err := r.file(settings, claudeHostLogin)
	if err != nil {
		return nil, err
	}
	if login != nil {
		// macOS keeps the credentials in the keychain, not in the file.
		_, err := os.Stat(credentials)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err == nil || runtime.GOOS == "darwin" {
			logins = append(logins, *login)
		}
	}
	return logins, nil
}

func (r *hostLoginReader) file(path string, parse func([]byte) (*agentLogin, error)) (*agentLogin, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		delete(r.files, path)
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if known, ok := r.files[path]; ok && known.size == info.Size() && known.mod.Equal(info.ModTime()) {
		return known.login, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, hostLoginMaxFile+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > hostLoginMaxFile {
		return nil, fmt.Errorf("%s is too large", filepath.Base(path))
	}
	login, err := parse(raw)
	if err != nil {
		// The parser's own message can quote the file.
		return nil, fmt.Errorf("%s cannot be read", filepath.Base(path))
	}
	if r.files == nil {
		r.files = map[string]hostLoginFile{}
	}
	r.files[path] = hostLoginFile{size: info.Size(), mod: info.ModTime(), login: login}
	return login, nil
}

func claudeHostLogin(raw []byte) (*agentLogin, error) {
	var file struct {
		Account *struct {
			Email string `json:"emailAddress"`
			Org   string `json:"organizationUuid"`
			Type  string `json:"organizationType"`
		} `json:"oauthAccount"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		return nil, err
	}
	if file.Account == nil {
		return nil, nil
	}
	login, ok := cleanAgentLogin(agentLogin{App: appClaudeCode, Email: file.Account.Email, Org: file.Account.Org,
		Plan: strings.TrimPrefix(file.Account.Type, "claude_")})
	if !ok {
		return nil, nil
	}
	return &login, nil
}
