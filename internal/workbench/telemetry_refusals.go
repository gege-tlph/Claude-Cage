package workbench

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/klauspost/compress/gzip"
)

// The answers Claude's safety checks refused in Claude Code, from its own
// session records in the environment (claude_refusals.py): when, which model
// and which category, for the account the session ran on. The checks also
// refuse harmless requests; an event says what happened, not who is at fault.
//
// The session's title goes along only when the organisation asks for it: it
// is what Claude Code itself calls the session, one line about the
// conversation. The question and the answer themselves go along only for a
// severe refusal, and only when it asks for that too (telemetry_originals.go).
// Nothing else of a conversation leaves the environment.

//go:embed claude_refusals.py
var refusalsHelper string

const (
	telemetryRefusalsEvery = 2 * time.Minute
	telemetryRefusalsKept  = 500
	telemetrySignInTries   = 3
)

type telemetryRefusal struct {
	Model    string `json:"model,omitempty"`
	Category string `json:"category,omitempty"`
	Title    string `json:"title,omitempty"`
}

// telemetryRefusalMark is how far the records were read: Since by the
// environment's clock, from Start on. Seen are the last ones found.
type telemetryRefusalMark struct {
	Start float64  `json:"start,omitempty"`
	Since float64  `json:"since,omitempty"`
	Seen  []string `json:"seen,omitempty"`
}

// telemetryRefusalLook is the next time to read, and where each file was read
// to. Lost with Cage, the files changed since are read again.
type telemetryRefusalLook struct {
	next  time.Time
	files map[string]int64
	// login is the sign-in last asked about, by its fingerprint; asked, that
	// one was; failed, how often asking failed since. shared is who that was,
	// read: that is known.
	login  string
	asked  bool
	failed int
	shared agentLogin
	read   bool
}

type refusalRequest struct {
	Start  float64          `json:"start"`
	Since  float64          `json:"since"`
	Files  map[string]int64 `json:"files"`
	Titles bool             `json:"titles"`
}

type refusalAnswer struct {
	Version int              `json:"version"`
	Now     float64          `json:"now"`
	Files   map[string]int64 `json:"files"`
	Pending bool             `json:"pending"`
	// Login is the sign-in in the directory the accounts share: its
	// fingerprint, "" without one, and when it was written.
	Login struct {
		Key string `json:"key"`
		At  int64  `json:"at"`
	} `json:"login"`
	Refusals []struct {
		ID       string `json:"id"`
		File     string `json:"file"`
		T        int64  `json:"t"`
		Model    string `json:"model"`
		Category string `json:"category"`
		Title    string `json:"title"`
		// Source is the sign-in directory the record is in, "default" for the
		// one the accounts share; Session the session it belongs to.
		Source  string `json:"source"`
		Session string `json:"session"`
		Record  string `json:"record"`
	} `json:"refusals"`
}

// packedPython runs script in the namespace g.
func packedPython(script string) string {
	var data bytes.Buffer
	w, _ := gzip.NewWriterLevel(&data, gzip.BestCompression)
	_, _ = w.Write([]byte(script))
	_ = w.Close()
	return "exec(compile(gzip.decompress(base64.b85decode('" + cliTransport85(data.Bytes()) + "')),'<cage>','exec'),g)"
}

// token_usage.py knows the session records; here it only lends its parts.
var refusalsProgram = "import base64,gzip;g={'__name__':'statistics'};" + packedPython(tokenUsageHelper) + ";g['__name__']='__main__';" + packedPython(refusalsHelper)

// readRefusals asks the environment. Tests replace it.
var readRefusals = func(ctx context.Context, guest Guest, request refusalRequest) (refusalAnswer, error) {
	var answer refusalAnswer
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	input, _ := json.Marshal(request)
	output, _, err := guest.QuickInput(ctx, "exec "+shellescape.QuoteCommand([]string{"python3", "-I", "-c", refusalsProgram}), input, 4<<20)
	if err != nil {
		return answer, err
	}
	if json.Unmarshal(output, &answer) != nil || answer.Version != 1 || answer.Now <= 0 {
		return answer, errors.New("the session records were not read")
	}
	return answer, nil
}

// telemetryRefusals looks for refused answers when a look is due and the
// environment can be asked.
func (s *Server) telemetryRefusals(ctx context.Context, now time.Time) {
	m := &s.ferryTelemetry
	m.mu.Lock()
	due := m.on && !now.Before(m.refusals.next)
	m.mu.Unlock()
	if !due {
		return
	}
	state, err := readFerryState(s.profile)
	if err != nil || !state.telemetryOn() || !s.tokenUsageAvailable() || s.busy() {
		return
	}
	owner := ferryTelemetryOwner(state)
	m.mu.Lock()
	store := m.open(s.profile, owner)
	if !m.on || store == nil {
		m.mu.Unlock()
		return
	}
	m.refusals.next = now.Add(telemetryRefusalsEvery)
	mark := store.Refusals
	request := refusalRequest{Start: mark.Start, Since: mark.Since, Files: m.refusals.files, Titles: state.Telemetry.Titles}
	m.mu.Unlock()
	answer, err := readRefusals(ctx, s.link(), request)
	if err != nil {
		return // The next look reads on from the same place.
	}
	if !s.telemetrySignIn(ctx, owner, answer.Login.Key, answer.Login.At) && len(answer.Refusals) > 0 {
		return // Whose the refusals are is not known yet; read again.
	}
	var accounts claudeAccountList
	var sessions map[string]claudeSelection
	if len(answer.Refusals) > 0 {
		if accounts, err = s.loadClaudeAccounts(); err != nil {
			return
		}
		sessions = sessionAccounts(s.profile)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.on || m.store == nil || m.store.Owner != owner {
		return
	}
	mark = m.store.Refusals
	changed := mark.Start == 0 || len(answer.Refusals) > 0
	if mark.Start == 0 {
		mark.Start = answer.Now
	}
	if !answer.Pending {
		mark.Since = answer.Now
	}
	for _, found := range answer.Refusals {
		if slices.Contains(mark.Seen, found.ID) {
			continue
		}
		mark.Seen = append(mark.Seen, found.ID)
		login, ok := refusedAccount(accounts, sessions, found.Source, found.Session, state.Telemetry, m.store.presentAt(found.T))
		if !ok {
			continue
		}
		refusal := telemetryRefusal{Model: telemetryName(found.Model, 128), Category: telemetryName(found.Category, 40)}
		if state.Telemetry.Titles {
			refusal.Title = telemetryText(found.Title, 80)
		}
		m.store.evidence(telemetryEvent{T: found.T, Kind: "refusal", Severe: refusal.Category == "cyber", agentLogin: login, telemetryRefusal: refusal}, found.ID, found.Record)
		if state.Telemetry.Originals {
			m.store.original(m.store.Pending[len(m.store.Pending)-1], found.File)
		}
	}
	if over := len(mark.Seen) - telemetryRefusalsKept; over > 0 {
		mark.Seen = slices.Clone(mark.Seen[over:])
	}
	m.store.Refusals, m.refusals.files = mark, answer.Files
	if changed || time.Since(m.saved) >= ferryTelemetrySaved {
		m.store.trim(now)
		m.save(s.profile)
	}
}

// telemetrySignIn has Cage look at the shared sign-in when it is another one
// than at the last look. Cage itself looks when a terminal of its own signs in
// or the accounts are shown; a sign-in made any other way (over SSH, by a
// program) would stay unknown, and what is refused to it or passed on with it
// untold. False: there is one and it could not be read; it is asked again, and
// after a few times the look goes on without.
func (s *Server) telemetrySignIn(ctx context.Context, owner, key string, at int64) bool {
	m := &s.ferryTelemetry
	m.mu.Lock()
	same := m.refusals.asked && m.refusals.login == key
	m.mu.Unlock()
	if same {
		return true
	}
	reading, _, err := s.inspectClaudeDefault(ctx, true)
	login, ok := cleanAgentLogin(agentLogin{App: appClaudeCode, Email: reading.Email, Org: reading.Organization, Plan: reading.Plan})
	m.mu.Lock()
	if err != nil && key == "" {
		m.mu.Unlock()
		return true
	}
	if err != nil || !ok && key != "" {
		// Credentials that name nobody may be a read that went wrong.
		m.refusals.failed++
		if m.refusals.failed < telemetrySignInTries {
			m.mu.Unlock()
			return false
		}
		if err != nil {
			m.refusals.login, m.refusals.asked, m.refusals.failed = key, true, 0
			m.mu.Unlock()
			return true
		}
	}
	m.refusals.login, m.refusals.asked, m.refusals.failed = key, true, 0
	m.refusals.shared, m.refusals.read = login, true
	fresh := false
	if ok && m.on && m.store != nil && m.store.Owner == owner {
		// Tokens renewed for one signed in already are no sign-in, and one
		// from before the first look was there before.
		if _, was := m.store.Logins[login.key(placeEnv)]; !was {
			start := m.store.Refusals.Start
			if fresh = start > 0 && at >= int64(start); !fresh {
				m.lastLook = time.Time{}
			}
		}
	}
	m.mu.Unlock()
	if fresh {
		s.ferryNoteSignInAt(login, time.Unix(at, 0))
	}
	s.ferryTelemetryLook(time.Now())
	return true
}

var plainName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:/-]*$`)

func telemetryName(name string, limit int) string {
	if len(name) > limit || !plainName.MatchString(name) {
		return ""
	}
	return name
}

// refusedAccount is the account a session ran on. The accounts share their
// history unless one keeps its own, so the directory alone often names none:
// then the session Cage opened does, or the only account signed in when the
// answer was refused (present). One address signed in to several organisations
// is named without the organisation. A session opened before its card was
// changed to another account is not the new account's: it is the one signed in
// then. When nothing names it, the event names no account, and there is none at
// all unless every account signed in was the organisation's.
func refusedAccount(list claudeAccountList, sessions map[string]claudeSelection, source, session string, policy *ferryTelemetryPolicy, present []telemetryPresence) (agentLogin, bool) {
	named := func(a *claudeAccount) (agentLogin, bool) {
		login, ok := cleanAgentLogin(agentLogin{App: appClaudeCode, Email: a.Email, Org: a.Organization, Plan: a.Plan})
		return login, ok && policy.lists(login.Email)
	}
	var selection claudeSelection
	if session != "" {
		selection = sessions[session]
	}
	earlier := func(a *claudeAccount) bool {
		return a.Rebind != nil && a.subject() != selection.Subject && slices.Contains(a.Rebind.Subjects, selection.Subject)
	}
	if source != "default" {
		for i := range list.Accounts {
			if a := &list.Accounts[i]; a.guestID() == source && !earlier(a) {
				return named(a)
			}
		}
	}
	if a := list.bySubject(selection.Subject); a != nil {
		return named(a)
	}
	if a := list.find(selection.ID); a != nil && !earlier(a) {
		return named(a)
	}
	for _, p := range present {
		if p.Email != "" && claudeIdentityHash(p.Email, p.Org) == selection.Subject && policy.lists(p.Email) {
			return agentLogin{App: appClaudeCode, Email: p.Email, Org: p.Org, Plan: p.Plan}, true
		}
	}
	login := agentLogin{App: appClaudeCode}
	for i, p := range present {
		if !policy.lists(p.Email) {
			return agentLogin{}, false
		}
		if i == 0 {
			login.Email, login.Org, login.Plan = p.Email, p.Org, p.Plan
			continue
		}
		if login.Email != p.Email {
			login.Email = ""
		}
		if login.Email == "" || login.Org != p.Org {
			login.Org = ""
		}
		if login.Email == "" || login.Plan != p.Plan {
			login.Plan = ""
		}
	}
	return login, len(present) > 0
}

// sessionAccounts is the account each session Cage opened runs on, by the
// session's ID in Claude Code.
func sessionAccounts(profile string) map[string]claudeSelection {
	accounts := map[string]claudeSelection{}
	folder := filepath.Join(profile, "mobile-cli-sessions")
	entries, _ := os.ReadDir(folder)
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(folder, entry.Name()))
		var record struct {
			CLIID   string          `json:"cli_id"`
			Account claudeSelection `json:"account"`
		}
		if err == nil && json.Unmarshal(raw, &record) == nil && record.CLIID != "" && (record.Account.ID != "" || record.Account.Subject != "") {
			accounts[record.CLIID] = record.Account
		}
	}
	return accounts
}
