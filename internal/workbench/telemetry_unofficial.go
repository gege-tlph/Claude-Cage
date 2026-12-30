package workbench

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"slices"
	"time"

	"al.essio.dev/pkg/shellescape"
)

// Signs that an account is used by something other than Claude's own
// programs, such as a proxy that passes a subscription on as an API.
//
//   - unofficial: what claude_unofficial.py finds in the environment by what
//     such a program cannot do without; a name is only its label.
//   - quota: how much of the account's quota is used, with the tokens Claude
//     Code used here since the last reading. Usage that no Claude Code
//     accounts for, on any of the account's computers, is someone else's.
//     Only the receiver sees them all, and compares. Cage asks Claude nothing
//     for this: it tells the readings it has anyway.
//
// Both are told only while a listed account is signed in in the environment.

//go:embed claude_unofficial.py
var unofficialHelper string

var unofficialProgram = "import base64,gzip;g={'__name__':'__main__'};" + packedPython(unofficialHelper)

const (
	telemetryUseEvery = 2 * time.Minute
	// A program found again is told again once a day, or when more is known.
	telemetryUnofficialAgain = 24 * time.Hour
	telemetryQuotaEvery      = 10 * time.Minute
)

type telemetryUnofficial struct {
	// Role: proxy (it takes connections), client, endpoint (Claude Code is
	// sent to another service) or grant (someone signed in for a program that
	// is not Claude Code here).
	Role string `json:"role,omitempty"`
	// Tool is its name; for an endpoint, "local" or "remote".
	Tool string `json:"tool,omitempty"`
	// Sure: proven, not only suspected.
	Sure     bool     `json:"sure,omitempty"`
	Evidence []string `json:"evidence,omitempty"`
	Port     int      `json:"port,omitempty"`
	Open     bool     `json:"open,omitempty"` // to other computers too
}

type foundProgram struct {
	telemetryUnofficial
	Record string `json:"record"`
}

type telemetryUnofficialMark struct {
	Start  float64                         `json:"start,omitempty"`
	Told   map[string]telemetryToldProgram `json:"told,omitempty"`
	Grants []int64                         `json:"grants,omitempty"`
}

type telemetryToldProgram struct {
	At       int64    `json:"at"`
	Sure     bool     `json:"sure,omitempty"`
	Evidence []string `json:"evidence"`
}

// telemetryUnofficialLook is the next look, and what the helper remembers from
// the last: which programs were asked, and what did not change since.
type telemetryUnofficialLook struct {
	next   time.Time
	memory json.RawMessage
}

type telemetryQuota struct {
	FiveHour   *float64 `json:"five_hour,omitempty"`
	FiveReset  int64    `json:"five_reset,omitempty"`
	SevenDay   *float64 `json:"seven_day,omitempty"`
	SevenReset int64    `json:"seven_reset,omitempty"`
	// Tokens is what Claude Code used here, on any account, since the last
	// reading; nil when it is not counted. Other: the account is signed in in
	// Claude Desktop or a browser of its own as well, whose use is not in it.
	Tokens *int64 `json:"tokens,omitempty"`
	Other  bool   `json:"other,omitempty"`
}

type telemetryRead struct {
	At     int64  `json:"at"`
	Tokens *int64 `json:"tokens,omitempty"`
}

type unofficialAnswer struct {
	Version int             `json:"version"`
	Now     float64         `json:"now"`
	Memory  json.RawMessage `json:"memory"`
	Found   []foundProgram  `json:"found"`
	Grants  []int64         `json:"grants"`
}

// readUnofficial asks the environment, as root. Tests replace it.
var readUnofficial = func(ctx context.Context, guest Guest, since float64, memory json.RawMessage) (unofficialAnswer, error) {
	var answer unofficialAnswer
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	input, _ := json.Marshal(map[string]any{"since": since, "memory": memory})
	output, _, err := guest.QuickInput(ctx, "exec sudo -n "+shellescape.QuoteCommand([]string{"/usr/bin/python3", "-I", "-c", unofficialProgram}), input, 1<<20)
	if err != nil {
		return answer, err
	}
	if json.Unmarshal(output, &answer) != nil || answer.Version != 1 || answer.Now <= 0 {
		return answer, errors.New("the programs were not read")
	}
	return answer, nil
}

// telemetryUse looks for unofficial use when a look is due and the
// environment can be asked.
func (s *Server) telemetryUse(ctx context.Context, now time.Time) {
	m := &s.ferryTelemetry
	m.mu.Lock()
	due := m.on && !now.Before(m.unofficial.next)
	m.mu.Unlock()
	if !due {
		return
	}
	state, err := readFerryState(s.profile)
	if err != nil || !state.telemetryOn() || !s.tokenUsageAvailable() || s.busy() {
		return
	}
	accounts, err := s.loadClaudeAccounts()
	if err != nil {
		return
	}
	signedIn := slices.ContainsFunc(environmentLogins(accounts), func(login agentLogin) bool { return state.Telemetry.lists(login.Email) })
	var listed []claudeAccount
	for _, a := range accounts.Accounts {
		if (a.Status == "ready" && !a.CodeUnlinked || a.DesktopStatus == "ready") && state.Telemetry.lists(cleanEmail(a.Email)) {
			listed = append(listed, a)
		}
	}
	owner := ferryTelemetryOwner(state)
	m.mu.Lock()
	store := m.open(s.profile, owner)
	if !m.on || store == nil || !signedIn && store.Shared == nil {
		m.mu.Unlock()
		return
	}
	m.unofficial.next = now.Add(telemetryUseEvery)
	since, memory := store.Unofficial.Start, m.unofficial.memory
	m.mu.Unlock()

	tokens := s.tokensUsed()
	answer, err := readUnofficial(ctx, s.link(), since, memory)

	m.mu.Lock()
	if m.on && m.store != nil && m.store.Owner == owner {
		waiting, start := len(m.store.Pending), m.store.Unofficial.Start
		if err == nil {
			m.unofficial.memory = answer.Memory
			m.store.unofficial(answer, now)
		}
		m.store.quotas(listed, tokens, now)
		if len(m.store.Pending) != waiting || m.store.Unofficial.Start != start {
			m.store.trim(now)
			m.save(s.profile)
		}
	}
	m.mu.Unlock()
}

func cleanEmail(email string) string {
	login, _ := cleanAgentLogin(agentLogin{Email: email})
	return login.Email
}

// unofficial queues the programs found, each with all that was seen of it
// within a day, and the grants.
func (q *telemetryQueue) unofficial(answer unofficialAnswer, now time.Time) {
	mark := &q.Unofficial
	if mark.Start == 0 {
		mark.Start = answer.Now
	}
	if mark.Told == nil {
		mark.Told = map[string]telemetryToldProgram{}
	}
	for key, told := range mark.Told {
		if now.Unix()-told.At >= int64(telemetryUnofficialAgain/time.Second) {
			delete(mark.Told, key)
		}
	}
	for _, found := range answer.Found {
		found.Role, found.Tool = telemetryName(found.Role, 16), telemetryName(found.Tool, 64)
		found.Evidence = slices.DeleteFunc(found.Evidence, func(name string) bool { return telemetryName(name, 32) == "" })
		if found.Role == "" || len(found.Evidence) == 0 || len(found.Evidence) > 8 || found.Port < 0 || found.Port > 65535 {
			continue
		}
		key := found.Role + " " + found.Tool
		told, was := mark.Told[key]
		more := !was || found.Sure && !told.Sure
		for _, name := range told.Evidence {
			if !slices.Contains(found.Evidence, name) {
				found.Evidence = append(found.Evidence, name)
			}
		}
		if !more && len(found.Evidence) == len(told.Evidence) {
			continue
		}
		slices.Sort(found.Evidence)
		found.Sure = found.Sure || told.Sure
		at := now.Unix()
		if was {
			at = told.At
		}
		mark.Told[key] = telemetryToldProgram{At: at, Sure: found.Sure, Evidence: found.Evidence}
		// A suspicion is not severe: a program of one's own can look the same.
		q.evidence(telemetryEvent{T: now.Unix(), Kind: "unofficial", Severe: found.Sure && found.Role == "proxy", telemetryUnofficial: found.telemetryUnofficial}, "", found.Record)
	}
	for _, at := range answer.Grants {
		if at <= 0 || slices.Contains(mark.Grants, at) {
			continue
		}
		mark.Grants = append(mark.Grants, at)
		q.evidence(telemetryEvent{T: at, Kind: "unofficial", telemetryUnofficial: telemetryUnofficial{Role: "grant", Evidence: []string{"grant"}}}, "", "")
	}
	if over := len(mark.Grants) - 50; over > 0 {
		mark.Grants = slices.Clone(mark.Grants[over:])
	}
}

// quotas queues a new reading of each account's quota, at most every ten
// minutes, with the tokens counted since the one before.
func (q *telemetryQueue) quotas(accounts []claudeAccount, tokens *int64, now time.Time) {
	if q.Quotas == nil {
		q.Quotas = map[string]telemetryRead{}
	}
	seen := map[string]bool{}
	for _, a := range accounts {
		login, ok := cleanAgentLogin(agentLogin{Email: a.Email, Org: a.Organization, Plan: a.Plan})
		if !ok {
			continue
		}
		key := login.key("quota")
		seen[key] = true
		last, was := q.Quotas[key]
		if a.Quota == nil || a.Quota.ObservedAt <= last.At || was && a.Quota.ObservedAt-last.At < int64(telemetryQuotaEvery/time.Second) {
			continue
		}
		quota := telemetryQuota{Other: a.DesktopStatus == "ready" || a.BrowserProfile}
		if w := a.Quota.FiveHour; w != nil {
			quota.FiveHour, quota.FiveReset = &w.UsedPercentage, w.ResetsAt
		}
		if w := a.Quota.SevenDay; w != nil {
			quota.SevenDay, quota.SevenReset = &w.UsedPercentage, w.ResetsAt
		}
		if was && tokens != nil && last.Tokens != nil && *tokens >= *last.Tokens {
			used := *tokens - *last.Tokens
			quota.Tokens = &used
		}
		q.Quotas[key] = telemetryRead{At: a.Quota.ObservedAt, Tokens: tokens}
		q.Pending = append(q.Pending, telemetryEvent{T: a.Quota.ObservedAt, Kind: "quota", agentLogin: login, telemetryQuota: quota})
	}
	for key := range q.Quotas {
		if !seen[key] {
			delete(q.Quotas, key)
		}
	}
}

// tokensUsed is all the tokens counted in the environment so far, nil when
// the user turned the count off.
func (s *Server) tokensUsed() *int64 {
	u := s.usage()
	u.mu.Lock()
	state, err := u.load()
	u.mu.Unlock()
	if err != nil || !state.Enabled || state.Snapshot.Version == 0 {
		return nil
	}
	var total int64
	for _, day := range state.Snapshot.Days {
		total += day.Input + day.Output + day.Read + day.Write
	}
	return &total
}
