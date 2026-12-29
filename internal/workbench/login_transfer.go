package workbench

import (
	"bytes"
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// A login transfer is a `cage run` of the migration plugin: it reads one
// account's sign-ins for a package, or puts a package's into one account. The
// plugin sends its own program and a request to python3 in the environment.
// login_transfer.py goes ahead of both: it does the browser's and Claude
// Desktop's part, hands the plugin's program the rest, and tells how it ended.
// The plugin's page only hears "restored" for what was read back in place.
//
// How the last one ended is on record beside the settings, in states, codes
// and counts that this file names. What the environment prints is held to
// them, so nothing it holds gets into the record.

// LoginTransferEnv tells `cage run` and `cage agent` that the migration plugin
// started them. The workbench gives the plugin another value at each start.
const LoginTransferEnv = "WORKBENCH_TRANSFER"

const loginTransferFile = "login-transfer.json"

//go:embed login_transfer.py
var loginTransferScript string

// LoginTransferProgram is what goes ahead of the plugin's standard input.
func LoginTransferProgram() string { return loginTransferScript }

var (
	loginTransferToken = regexp.MustCompile(`^[0-9a-f]{48}$`)
	// The one form the plugin runs its program in (guest_login_data in its
	// current.py): the program's size, then the program and the request on
	// standard input.
	loginTransferLoader = regexp.MustCompile(`^import sys; exec\(compile\(sys\.stdin\.buffer\.read\(([1-9][0-9]{0,5})\), 'restore\.py', 'exec'\)\)$`)
)

// ErrLoginTransferRefused is a run with LoginTransferEnv that is not a login
// transfer this version knows.
var ErrLoginTransferRefused = errors.New("not a login transfer this version of Cage knows; nothing was run")

// LoginTransferRun is the command that runs login_transfer.py ahead of the
// plugin's program, for the `cage run` that args are.
func LoginTransferRun(token string, args []string) ([]string, error) {
	const loader = 6
	if !loginTransferToken.MatchString(token) || len(args) != loader+2 ||
		!slices.Equal(args[:loader], []string{"run", "--workdir", "/tmp", "python3", "-I", "-c"}) || args[loader+1] != "--stdin" {
		return nil, ErrLoginTransferRefused
	}
	size := loginTransferLoader.FindStringSubmatch(args[loader])
	if size == nil {
		return nil, ErrLoginTransferRefused
	}
	program := "import sys; exec(compile(sys.stdin.buffer.read(" + strconv.Itoa(len(loginTransferScript)) + "), 'login_transfer.py', 'exec'))"
	return []string{"python3", "-I", "-c", program, size[1]}, nil
}

// LoginTransferLeft is something an account, a package or a device has that
// was not carried over.
type LoginTransferLeft struct {
	Kind  string `json:"kind"`
	Count int    `json:"count,omitempty"`
}

// LoginTransfer is how the last login transfer ended.
type LoginTransfer struct {
	Version int `json:"version"`
	// ID is another at each run. A caller that found the same one before and
	// after the plugin's work knows that nothing was transferred meanwhile.
	ID string `json:"id"`
	At int64  `json:"at"`
	// Op is "inventory", "secrets" or "snapshot" (for a package) or "restore".
	Op      string `json:"op"`
	Account string `json:"account"`
	// Result is "ok" or "failed", Code why it failed: the first of Failures,
	// or the reason nothing was done at all.
	Result string `json:"result"`
	Code   string `json:"code"`
	// What became of each part: "included" or "missing" in a package;
	// "restored", "kept" (this package was there before), "missing" (the
	// package has no sign-in for it) or "failed" in an account; empty when it
	// was not asked for. The browser is "kept" also when it was not asked for
	// and has what a package brought.
	Browser    string `json:"browser"`
	ClaudeCode string `json:"claude_code"`
	Desktop    string `json:"desktop"`
	// Failures has the code of each part that failed, by the names above.
	Failures map[string]string `json:"failures,omitempty"`
	// Cookies counts the browser's cookies read back, Storage is whether its
	// Local Storage came along.
	Cookies  int                 `json:"cookies"`
	Storage  bool                `json:"storage"`
	Excluded []LoginTransferLeft `json:"excluded"`
	// ClaudeWeb: the cookies read back sign in to claude.ai.
	ClaudeWeb bool `json:"claude_web,omitempty"`
	// Line of login_transfer.py, for a failure without a cause to name.
	Line int `json:"line,omitempty"`
}

var (
	loginTransferOps    = []string{"inventory", "secrets", "snapshot", "restore"}
	loginTransferParts  = []string{"browser", "claude_code", "desktop"}
	loginTransferStates = []string{"", "included", "missing", "restored", "kept", "failed"}
	loginTransferCodes  = []string{
		"run_refused", "not_running", "interrupted", "unknown_request", "window_open", "undecryptable", "unreadable", "too_large",
		"browser_used", "code_used", "desktop_used", "disk_full", "internal",
	}
	loginTransferKinds = []string{
		"unreadable_cookies", "session_cookies", "container_cookies", "isolated_cookies", "firefox_storage", "local_storage", "indexeddb",
	}
	loginTransferAccount = regexp.MustCompile(`^([0-9a-f]{24}|default)?$`)
)

// BeginLoginTransfer records a transfer that has not ended: whatever cuts it
// short, a caller finds that it did not finish.
func BeginLoginTransfer(profile string) (*LoginTransfer, error) {
	id := make([]byte, 8)
	if _, err := rand.Read(id); err != nil {
		return nil, err
	}
	record := &LoginTransfer{ID: hex.EncodeToString(id)}
	if err := record.Fail(profile, "interrupted"); err != nil {
		return nil, err
	}
	return record, nil
}

// Fail records that nothing was done, and why.
func (t *LoginTransfer) Fail(profile, code string) error {
	*t = LoginTransfer{ID: t.ID, Result: "failed", Code: code}
	return t.save(profile)
}

func (t *LoginTransfer) save(profile string) error {
	t.Version, t.At = 1, time.Now().Unix()
	if t.Excluded == nil {
		t.Excluded = []LoginTransferLeft{}
	}
	return writePrivate(filepath.Join(profile, loginTransferFile), t)
}

// Finish records what login_transfer.py printed and returns its reply to the
// plugin, nil when there is none. exit is how the run ended.
func (t *LoginTransfer) Finish(profile string, output []byte, exit int) ([]byte, error) {
	output = bytes.TrimSpace(output)
	var printed struct {
		Reply  json.RawMessage `json:"reply"`
		Result LoginTransfer   `json:"result"`
	}
	// A login shell's own output comes before it.
	if err := json.Unmarshal(output[bytes.LastIndexByte(output, '\n')+1:], &printed); err != nil {
		return nil, t.Fail(profile, "interrupted")
	}
	result := printed.Result
	result.ID = t.ID
	known := func(values []string, value, otherwise string) string {
		if slices.Contains(values, value) {
			return value
		}
		return otherwise
	}
	result.Op = known(loginTransferOps, result.Op, "")
	if !loginTransferAccount.MatchString(result.Account) {
		result.Account = ""
	}
	result.Browser = known(loginTransferStates, result.Browser, "failed")
	result.ClaudeCode = known(loginTransferStates, result.ClaudeCode, "failed")
	result.Desktop = known(loginTransferStates, result.Desktop, "failed")
	failures := map[string]string{}
	for _, part := range loginTransferParts {
		if code, ok := result.Failures[part]; ok {
			failures[part] = known(loginTransferCodes, code, "internal")
		}
	}
	result.Failures = failures
	result.Excluded = slices.DeleteFunc(result.Excluded, func(left LoginTransferLeft) bool {
		return !slices.Contains(loginTransferKinds, left.Kind) || left.Count <= 0
	})
	hasReply := len(printed.Reply) > 0 && !bytes.Equal(printed.Reply, []byte("null"))
	switch {
	case result.Result != "ok" || result.Code != "":
		result.Result, result.Code = "failed", known(loginTransferCodes, result.Code, "internal")
	case exit != 0 || !hasReply:
		// The plugin takes it for a failure: so does the record.
		result.Result, result.Code = "failed", "interrupted"
	}
	*t = result
	if err := t.save(profile); err != nil {
		return nil, err
	}
	if err := noteFerryExport(profile, t); err != nil {
		diagnostics.Log("warn", "ferry", "登录导出未能记录："+err.Error())
	}
	if exit != 0 || !hasReply {
		return nil, nil
	}
	return printed.Reply, nil
}

// Summary names the outcome for the log.
func (t *LoginTransfer) Summary() string {
	text := "login transfer " + t.Op + ": " + t.Result
	if t.Code != "" {
		text += " (" + t.Code + ")"
	}
	for _, part := range loginTransferParts {
		if code := t.Failures[part]; code != "" {
			text += ", " + part + " " + code
		}
	}
	if t.Line > 0 {
		text += fmt.Sprintf(", line %d", t.Line)
	}
	return text
}

// forgetImports removes the notes of the packages the migration plugin put into
// this environment: its own, by which it calls a package imported whatever the
// environment holds, and the last record. Once the sign-ins are gone, or others
// took their place, a package that was kept can be imported again.
func (s *Server) forgetImports() error {
	err := os.Remove(filepath.Join(s.profile, loginTransferFile))
	if os.IsNotExist(err) {
		err = nil
	}
	if notes := host.RemoveAllWritable(filepath.Join(s.profile, "browser-imports")); notes != nil && !os.IsNotExist(notes) {
		err = errors.Join(err, notes)
	}
	return err
}

// importsGone forgets the imports after a change of the environment that is
// done whether or not the notes go.
func (s *Server) importsGone() {
	if err := s.forgetImports(); err != nil {
		diagnostics.Log("warn", "device-reset", "the notes of imported packages stay: "+diagnostics.Redact(err.Error()))
	}
}

// loadLoginTransfer is how the last login transfer ended, nil when there was
// none or the record cannot be read.
func loadLoginTransfer(profile string) *LoginTransfer {
	data, err := os.ReadFile(filepath.Join(profile, loginTransferFile))
	var record LoginTransfer
	if err != nil || json.Unmarshal(data, &record) != nil || record.Version != 1 || record.ID == "" {
		return nil
	}
	return &record
}
