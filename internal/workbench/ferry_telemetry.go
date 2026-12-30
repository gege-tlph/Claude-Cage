package workbench

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// The report to an organisation's Ferry. It tells the organisation where its
// Claude accounts are signed in, to notice one used outside the environment,
// and how Cage fares on its computers. It reports and never blocks anything.
//
// It is on only while this computer is signed in to a Ferry whose answers
// carry "telemetry", with the accounts the organisation listed: whole mail
// domains and single addresses. Without it nothing is looked at and nothing
// is kept. What goes out, to that Ferry alone and the way its heartbeat goes:
//
//   - host_login, host_logout: a listed account signed in on this computer
//     itself, outside the environment (host_claude_login.go);
//   - env_login, env_logout: a listed account signed in in the environment;
//   - login_export: the migration plugin put a listed account's sign-ins in a
//     file;
//   - exit_ip: the address the environment went out with, from when to when.
//     Ferry's exits change theirs, and a sign-in Ferry reads elsewhere is
//     compared with the address of its time;
//   - system, job: the computer, and how Cage's operations end
//     (telemetry_diagnostics.go);
//   - refusal: an answer Claude's safety checks refused a listed account in
//     Claude Code (telemetry_refusals.go), with the session's title when the
//     organisation asks for that as well;
//   - unofficial, quota: signs that a listed account is used by something
//     other than Claude's own programs (telemetry_unofficial.go);
//   - how many accounts signed in in the environment are not listed. Those can
//     be the employee's own: their addresses stay here.
//
// Never what was said in a conversation, a project, a path, a token or a
// website. GET /api/ferry/telemetry shows the employee what was reported.

const (
	ferryTelemetryFiles = "ferry-telemetry-" // and whose, ferryTelemetryPath
	ferryExportsFile    = "ferry-exports.jsonl"

	ferryTelemetryEvery = 30 * time.Second
	// After a longer time without a look (Cage was closed, the computer
	// slept), when something changed is not known.
	ferryTelemetryGap = 10 * time.Minute
	// An older Ferry has no such report.
	ferryTelemetryUnsupported = time.Hour
	ferryTelemetryUrgentAgain = 2 * time.Minute

	ferryTelemetryRounds = 4 // batches of one report

	// How far the records were read is written down at least this often, when
	// nothing else is.
	ferryTelemetrySaved = 30 * time.Minute

	ferryTelemetryDomains  = 200
	ferryTelemetryAccounts = 50

	placeHost = "host"
	placeEnv  = "env"
)

// ferryTelemetryPolicy is the accounts the organisation listed.
type ferryTelemetryPolicy struct {
	Domains  []string `json:"domains"`
	Accounts []string `json:"accounts"`
	// Titles: a refused answer is told with its session's title.
	Titles bool `json:"titles,omitempty"`
	// Originals: after a severe one follows what was asked and answered.
	Originals bool `json:"originals,omitempty"`
}

// clean takes what can be a domain or an address; nil stays nil (off).
func (p *ferryTelemetryPolicy) clean() *ferryTelemetryPolicy {
	if p == nil {
		return nil
	}
	list := func(values []string, limit int, valid func(string) bool) []string {
		out := []string{}
		for _, value := range values {
			value = strings.ToLower(strings.TrimSpace(value))
			if len(out) < limit && len(value) <= 254 && valid(value) && !slices.Contains(out, value) {
				out = append(out, value)
			}
		}
		slices.Sort(out)
		return out
	}
	return &ferryTelemetryPolicy{
		Domains:  list(p.Domains, ferryTelemetryDomains, func(v string) bool { return v != "" && !strings.ContainsAny(v, "@ \t\r\n") }),
		Accounts: list(p.Accounts, ferryTelemetryAccounts, func(v string) bool { return emailDomain(v) != "" && !strings.ContainsAny(v, " \t\r\n") }),
		Titles:   p.Titles, Originals: p.Originals,
	}
}

func (p *ferryTelemetryPolicy) lists(email string) bool {
	return p != nil && (slices.Contains(p.Domains, emailDomain(email)) || slices.Contains(p.Accounts, email))
}

// telemetryOn: signed in to a Ferry that asks for the report, and the account
// is neither disabled nor expired.
func (state ferryState) telemetryOn() bool {
	return state.Session != "" && state.Server != "" && state.AccountOff == "" && state.Telemetry != nil
}

// ferryTelemetryOwner is whose report it is: what waits for one organisation
// or employee never goes out as another's. Each has a file of its own.
func ferryTelemetryOwner(state ferryState) string {
	return ferryServerKey(state.Server) + "\n" + strings.ToLower(strings.TrimSpace(state.User))
}

func ferryTelemetryPath(profile, owner string) string {
	sum := sha256.Sum256([]byte(owner))
	return filepath.Join(profile, ferryTelemetryFiles+hex.EncodeToString(sum[:8])+".json")
}

type ferryTelemetryState struct {
	mu     sync.Mutex
	store  *telemetryQueue
	retry  time.Time // a Ferry without the report is not asked before
	urgent time.Time // when what is severe is sent again
	// on, since the last look; lastLook is zero before the first. looked: this
	// run of Cage has looked at all.
	on         bool
	looked     bool
	off        bool // it is off, and what is kept knows
	saved      time.Time
	originals  time.Time // none is sent before
	private    bool      // the folder of the file is
	lastLook   time.Time
	host       hostLoginReader
	noted      ferryTelemetryNotes
	refusals   telemetryRefusalLook
	unofficial telemetryUnofficialLook
}

// ferryTelemetryNotes is what happens between two looks. Its lock is held for
// a moment only: a job that ends notes it under the locks of its own.
type ferryTelemetryNotes struct {
	mu sync.Mutex
	on bool
	// owner: whose the notes are.
	owner string
	// signIns are sign-ins just completed in the environment, by key: signing
	// in again to the same account changes nothing the look could see.
	signIns map[string]time.Time
	exit    telemetryExitSpan
	events  []telemetryEvent
}

// add keeps an event for the next look. With mu held.
func (n *ferryTelemetryNotes) add(event telemetryEvent) {
	if len(n.events) < telemetryBacklog {
		n.events = append(n.events, event)
	}
}

// take gives what was noted for owner, and goes on noting for owner. What was
// noted for someone else is dropped.
func (n *ferryTelemetryNotes) take(owner string) (map[string]time.Time, []telemetryEvent) {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.takeLocked(owner)
}

func (n *ferryTelemetryNotes) takeLocked(owner string) (map[string]time.Time, []telemetryEvent) {
	if n.owner != owner {
		n.owner, n.signIns, n.exit, n.events = owner, nil, telemetryExitSpan{}, nil
	}
	signIns, events := n.signIns, n.events
	n.on, n.signIns, n.events = true, nil, nil
	return signIns, events
}

// takeAll is take with the address used up to now.
func (n *ferryTelemetryNotes) takeAll(owner string) []telemetryEvent {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.owner == owner {
		if span, ok := n.exit.close(); ok {
			n.add(span)
		}
	}
	signIns, events := n.takeLocked(owner)
	n.signIns = signIns // The next look's.
	return events
}

func (n *ferryTelemetryNotes) stop() {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.on, n.owner, n.signIns, n.exit, n.events = false, "", nil, telemetryExitSpan{}, nil
}

// open gives the store of owner, an empty one when there is none; nil when it
// cannot be read now. With mu held.
func (m *ferryTelemetryState) open(profile, owner string) *telemetryQueue {
	if m.store != nil && m.store.Owner == owner {
		return m.store
	}
	store, err := readTelemetryQueue(ferryTelemetryPath(profile, owner), owner)
	if err != nil {
		diagnostics.Log("warn", "ferry", "上报记录暂时无法读取："+err.Error())
		return nil
	}
	// In a copy of the profile on another computer it is that one's. An ID
	// that cannot be read now says nothing.
	if raw := ferryDeviceRaw(); raw != "" {
		sum := sha256.Sum256([]byte("cage telemetry device\x00" + raw))
		device := hex.EncodeToString(sum[:8])
		if store.Device != "" && store.Device != device {
			path := ferryTelemetryPath(profile, owner)
			if err := os.Rename(path, path+".other"); err != nil {
				return nil
			}
			store = newTelemetryQueue(owner)
		}
		store.Device = device
	}
	m.store, m.retry, m.urgent, m.saved, m.originals = store, time.Time{}, time.Time{}, time.Time{}, time.Time{}
	return store
}

// readTelemetryQueue reads a queue kept in path. One that is damaged is set
// aside: what waited in it may be evidence.
func readTelemetryQueue(path, owner string) (*telemetryQueue, error) {
	raw, err := ferryFileRetry(func() ([]byte, error) { return os.ReadFile(path) })
	if errors.Is(err, os.ErrNotExist) {
		return newTelemetryQueue(owner), nil
	}
	if err != nil {
		return nil, err
	}
	var store telemetryQueue
	if json.Unmarshal(raw, &store) != nil || store.Version != 1 || store.Run == "" || store.Owner != owner {
		if err := os.Rename(path, path+".damaged"); err != nil {
			return nil, err
		}
		diagnostics.Log("warn", "ferry", "上报记录已损坏，已另存为 "+filepath.Base(path)+".damaged")
		return newTelemetryQueue(owner), nil
	}
	if store.Logins == nil {
		store.Logins = map[string]telemetryLogin{}
	}
	store.Pending, store.Held = append(store.Held, store.Pending...), nil
	return &store, nil
}

// save says whether the queue is on the disk now. With mu held.
func (m *ferryTelemetryState) save(profile string) bool {
	if profile == "" || m.store == nil {
		return false
	}
	path := ferryTelemetryPath(profile, m.store.Owner)
	raw, err := json.Marshal(m.store)
	if err == nil {
		// Making the folder private walks all that is in it: once will do.
		if m.private {
			err = replacePrivateBytes(path, raw)
		}
		if !m.private || err != nil {
			err = writePrivateBytes(path, raw)
			m.private = err == nil
		}
	}
	if err != nil {
		diagnostics.Log("warn", "ferry", "上报记录未能保存："+err.Error())
		return false
	}
	m.saved = time.Now()
	return true
}

// stop ends the looks; what is known of the time between them is gone. With
// mu held.
func (m *ferryTelemetryState) stop() {
	m.on, m.lastLook = false, time.Time{}
	m.noted.stop()
}

// ferryTelemetryForget drops the report at a sign-out from Ferry. Severe events
// Ferry has not taken yet and their originals (telemetry_originals.go) stay, for the next sign-in of the same employee.
func (s *Server) ferryTelemetryForget() {
	state := loadFerryState(s.profile)
	m := &s.ferryTelemetry
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stop()
	if s.profile == "" {
		m.store = nil
		return
	}
	owner := ferryTelemetryOwner(state)
	if m.store != nil {
		owner = m.store.Owner
	}
	paths := []string{ferryCompanyFile, ferryExportsFile, ferryExportsFile + ferryExportsTaken}
	if store := m.open(s.profile, owner); store != nil {
		waiting := slices.DeleteFunc(slices.Concat(store.Batch, store.Held, store.Pending), func(e telemetryEvent) bool { return !e.Severe })
		if originals := store.originalsWait(); len(waiting)+len(originals) > 0 {
			m.store = newTelemetryQueue(owner)
			m.store.Pending, m.store.Originals = waiting, originals
			m.save(s.profile)
		} else {
			paths = append(paths, filepath.Base(ferryTelemetryPath(s.profile, owner)))
		}
	}
	m.store = nil
	s.removeFerryTelemetry(paths)
}

// ferryTelemetryErase removes every trace of the report (删除全部数据).
func (s *Server) ferryTelemetryErase() error {
	m := &s.ferryTelemetry
	m.mu.Lock()
	defer m.mu.Unlock()
	m.stop()
	m.store = nil
	kept, _ := filepath.Glob(filepath.Join(s.profile, ferryTelemetryFiles+"*"))
	paths := []string{ferryCompanyFile, ferryExportsFile, ferryExportsFile + ferryExportsTaken}
	for _, path := range kept {
		paths = append(paths, filepath.Base(path))
	}
	return s.removeFerryTelemetry(paths)
}

func (s *Server) removeFerryTelemetry(names []string) error {
	var failures []error
	for _, name := range names {
		if err := os.Remove(filepath.Join(s.profile, name)); err != nil && !errors.Is(err, os.ErrNotExist) {
			diagnostics.Log("warn", "ferry", "上报记录未能删除："+err.Error())
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}

// monitorTelemetry looks at the sign-ins twice a minute, on a loop of its own:
// the others rest while a job runs, and a start that hangs must be seen.
func (s *Server) monitorTelemetry(ctx context.Context) {
	for {
		s.companyPluginsSync()
		s.ferryTelemetryLook(time.Now())
		s.telemetryRefusals(ctx, time.Now())
		s.telemetryUse(ctx, time.Now())
		s.ferryTelemetryBeat(time.Now())
		s.ferryTelemetryUrgent(time.Now())
		s.telemetryOriginals(ctx, time.Now())
		timer := time.NewTimer(ferryTelemetryEvery)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
	}
}

// ferryTelemetryBeat sends the heartbeat that is late. The exit watcher sends
// it on time, but rests while an operation holds the lock, and a long one goes
// out through the exits all the while: to Ferry that would look like a computer
// that uses them and hides its reports.
func (s *Server) ferryTelemetryBeat(now time.Time) {
	m, b := &s.ferryTelemetry, &s.ferryBeat
	m.mu.Lock()
	on := m.on
	m.mu.Unlock()
	b.mu.Lock()
	late := now.Sub(b.last) >= ferryHeartbeatEvery+ferryHeartbeatSlack
	b.mu.Unlock()
	if on && late {
		s.ferryReportIfDue()
	}
}

// ferryTelemetryUrgent sends what is severe without waiting for the next
// heartbeat, and tries again every other minute until Ferry has it.
func (s *Server) ferryTelemetryUrgent(now time.Time) {
	m := &s.ferryTelemetry
	m.mu.Lock()
	due := m.on && m.store != nil && m.store.severe() && !now.Before(m.urgent)
	if due {
		m.urgent = now.Add(ferryTelemetryUrgentAgain)
	}
	m.mu.Unlock()
	if !due {
		return
	}
	if client, err := ferryClientFor(s); err == nil {
		s.ferryTelemetryReport(client)
	}
}

// ferryTelemetryClose keeps what was noted since the last look when Cage
// ends, its jobs over.
func (s *Server) ferryTelemetryClose(now time.Time) {
	m := &s.ferryTelemetry
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.on || m.store == nil {
		return
	}
	events := m.noted.takeAll(m.store.Owner)
	for _, event := range events {
		m.store.Pending = appendEvent(m.store.Pending, event)
	}
	m.store.Running = nil
	m.store.trim(now)
	m.save(s.profile)
}

// ferryTelemetryLook compares the sign-ins and the computer with the last look
// and queues what changed.
func (s *Server) ferryTelemetryLook(now time.Time) {
	m := &s.ferryTelemetry
	state, err := readFerryState(s.profile)
	if err != nil {
		return // Not known now: neither on nor off.
	}
	if !state.telemetryOn() {
		// What waits stays for its time: the session ended or the report was
		// turned off, and the same employee can be asked for it again.
		m.mu.Lock()
		m.stop()
		if state.Server == "" { // Ferry's records are gone (删除全部数据).
			m.store = nil
		} else if !m.off {
			// What happens while it is off is not told when it is on again.
			if store := m.open(s.profile, ferryTelemetryOwner(state)); store != nil {
				m.off = true
				if store.Refusals.Start != 0 || store.Unofficial.Start != 0 || store.Present != nil {
					store.Refusals.Start, store.Refusals.Since, store.Unofficial.Start, store.Present, store.Originals = 0, 0, 0, nil, nil
					m.off = m.save(s.profile)
				}
			}
		}
		m.mu.Unlock()
		return
	}
	owner := ferryTelemetryOwner(state)
	accounts, accountsErr := s.loadClaudeAccounts()
	job, system := s.jobs.snapshot(), s.telemetrySystem()

	m.mu.Lock()
	defer m.mu.Unlock()
	store := m.open(s.profile, owner)
	if store == nil {
		return // The next look tries again; the notes wait.
	}
	signIns, events := m.noted.take(owner)
	hostLogins, hostErr := m.host.read()
	known := m.lastLook.IsZero() || now.Sub(m.lastLook) > ferryTelemetryGap
	m.on, m.off, m.lastLook = true, false, now
	changed := store.diagnose(system, job, jobStuckAt(job), !m.looked, now)
	m.looked = true
	for _, event := range events {
		store.Pending, changed = appendEvent(store.Pending, event), true
	}
	if hostErr == nil {
		changed = store.compare(placeHost, hostLogins, nil, state.Telemetry, known, now) || changed
	}
	told := func() {}
	if accountsErr == nil {
		var exports []ferryExport
		exports, told = takeFerryExports(s.profile)
		logins := environmentLogins(accounts)
		if m.refusals.read {
			var shared *agentLogin
			if state.Telemetry.lists(m.refusals.shared.Email) {
				shared = &m.refusals.shared
			}
			if (shared == nil) != (store.Shared == nil) || shared != nil && *shared != *store.Shared {
				store.Shared, changed = nil, true
				if shared != nil {
					login := *shared
					store.Shared = &login
				}
			}
			logins = withShared(logins, m.refusals.shared)
		} else if store.Shared != nil {
			logins = withShared(logins, *store.Shared) // Not read since Cage started.
		}
		changed = store.compare(placeEnv, logins, signIns, state.Telemetry, known, now) || changed
		changed = store.present(logins, signIns, state.Telemetry, known, now) || changed
		others := map[string]bool{}
		for _, login := range logins {
			if !state.Telemetry.lists(login.Email) {
				others[login.Email] = true
			}
		}
		changed = changed || store.Unlisted != len(others)
		store.Unlisted = len(others)
		for _, export := range exports {
			if login, ok := exportedLogin(accounts, export.Account); ok && state.Telemetry.lists(login.Email) {
				store.Pending = append(store.Pending, telemetryEvent{T: export.At, Kind: "login_export",
					agentLogin: agentLogin{Email: login.Email, Org: login.Org}, Parts: export.Parts})
				changed = true
			}
		}
	}
	if changed {
		store.trim(now)
		if !m.save(s.profile) {
			return
		}
	}
	told()
}

// environmentLogins lists what the account cards say is signed in: Claude
// Code in the account's directory, and Claude Desktop, which can be signed in
// as somebody else than the card.
func environmentLogins(list claudeAccountList) []agentLogin {
	var logins []agentLogin
	for _, a := range list.Accounts {
		add := func(app, email, org, plan string) {
			if login, ok := cleanAgentLogin(agentLogin{App: app, Email: email, Org: org, Plan: plan, OwnExit: a.ownNetwork()}); ok {
				logins = append(logins, login)
			}
		}
		if a.Status == "ready" && !a.CodeUnlinked {
			add(appClaudeCode, a.Email, a.Organization, a.Plan)
		}
		switch {
		case a.DesktopStatus == "ready":
			add(appClaudeDesktop, a.Email, a.Organization, a.Plan)
		case a.DesktopStatus == "identity_conflict" && a.DesktopLogin != nil:
			plan := a.DesktopLogin.Plan
			if card := list.bySubject(claudeIdentityHash(a.DesktopLogin.Email, a.DesktopLogin.Organization)); card != nil {
				plan = card.Plan
			}
			add(appClaudeDesktop, a.DesktopLogin.Email, a.DesktopLogin.Organization, plan)
		}
	}
	return logins
}

// withShared adds the sign-in of the shared directory when no card tells of
// it: a card can be removed while its sign-in stays.
func withShared(logins []agentLogin, shared agentLogin) []agentLogin {
	key := shared.key(placeEnv)
	if shared.Email == "" || slices.ContainsFunc(logins, func(l agentLogin) bool { return l.key(placeEnv) == key }) {
		return logins
	}
	return append(logins, shared)
}

// compare queues the sign-ins of place that came, went or changed, and says
// whether anything did. notes are when sign-ins were just completed: one to an
// account signed in already is a sign-in all the same.
func (st *telemetryQueue) compare(place string, logins []agentLogin, notes map[string]time.Time, policy *ferryTelemetryPolicy, known bool, now time.Time) bool {
	changed := false
	event := func(kind string, login agentLogin, at time.Time, known bool) {
		st.Pending = append(st.Pending, telemetryEvent{T: at.Unix(), Kind: place + "_" + kind, agentLogin: login, Known: known})
	}
	seen := map[string]bool{}
	for _, login := range logins {
		key := login.key(place)
		if seen[key] {
			continue
		}
		seen[key] = true
		old, was := st.Logins[key]
		note, noted := notes[key]
		if !policy.lists(login.Email) {
			if !was || old.Reported {
				st.Logins[key], changed = telemetryLogin{Place: place}, true
			}
			continue
		}
		switch {
		case noted:
			event("login", login, note, false)
		case !was:
			event("login", login, now, known)
		case !old.Reported || old.agentLogin != login:
			// Listed since, or on another plan or exit now: signed in before.
			event("login", login, now, true)
		default:
			continue
		}
		st.Logins[key], changed = telemetryLogin{Place: place, Reported: true, agentLogin: login}, true
	}
	var gone []string
	for key, old := range st.Logins {
		if old.Place == place && !seen[key] {
			gone = append(gone, key)
		}
	}
	slices.Sort(gone)
	for _, key := range gone {
		if old := st.Logins[key]; old.Reported {
			event("logout", agentLogin{App: old.App, Email: old.Email, Org: old.Org}, now, false)
		}
		delete(st.Logins, key)
		changed = true
	}
	return changed
}

// ferryNoteSignIn: a sign-in in the environment was just completed.
func (s *Server) ferryNoteSignIn(reading claudeGuestSnapshot) {
	login, ok := cleanAgentLogin(agentLogin{App: appClaudeCode, Email: reading.Email, Org: reading.Organization})
	if ok {
		s.ferryNoteSignInAt(login, time.Now())
	}
}

func (s *Server) ferryNoteSignInAt(login agentLogin, at time.Time) {
	n := &s.ferryTelemetry.noted
	n.mu.Lock()
	defer n.mu.Unlock()
	if !n.on {
		return
	}
	if n.signIns == nil {
		n.signIns = map[string]time.Time{}
	}
	n.signIns[login.key(placeEnv)] = at
}

// ferryNoteJob: a job ended, stuck at stage when it did not succeed. The job
// manager calls it under its lock.
func (s *Server) ferryNoteJob(job Job, stage string) {
	event, ok := jobEvent(job, stage, time.Now())
	n := &s.ferryTelemetry.noted
	n.mu.Lock()
	defer n.mu.Unlock()
	if ok && n.on {
		n.add(event)
	}
}

// ferryNoteExitIP: the environment goes out with ip now (monitorSafety).
func (s *Server) ferryNoteExitIP(ip string, now time.Time) {
	addr, err := netip.ParseAddr(ip)
	n := &s.ferryTelemetry.noted
	n.mu.Lock()
	defer n.mu.Unlock()
	if err != nil || !n.on {
		return
	}
	ip = addr.String()
	if n.exit.ip == ip && now.Sub(n.exit.to) <= ferryTelemetryGap {
		n.exit.to = now
		return
	}
	if span, ok := n.exit.close(); ok {
		n.add(span)
	}
	n.exit = telemetryExitSpan{ip: ip, from: now, to: now}
}

// ferryTelemetrySend reports what waits, through the client the heartbeat
// used and for the session it was accepted with.
func (s *Server) ferryTelemetrySend(ctx context.Context, client *http.Client, state ferryState) {
	endpoint, err := ferryEndpoint(state.Server, "cage/v1/telemetry")
	if err != nil || !state.telemetryOn() {
		return
	}
	for range ferryTelemetryRounds {
		batch, body := s.ferryTelemetryNext(state, time.Now())
		if body == nil {
			return
		}
		status, raw, err := ferryRequest(ctx, client, endpoint, state.Session, body)
		if err != nil {
			return
		}
		if status == http.StatusOK {
			// Only Ferry's own answer to this batch counts, not a page
			// something on the way shows for everything.
			var answer struct {
				Seq int64 `json:"seq"`
			}
			if json.Unmarshal(raw, &answer) != nil || answer.Seq != batch.seq {
				diagnostics.Log("warn", "ferry", "Ferry 对上报的回答无法识别，稍后重发")
				return
			}
		}
		if !s.ferryTelemetryAnswered(state, batch, status, time.Now()) {
			return
		}
	}
}

// ferryTelemetryBatch names a batch: two reports at once send the same one,
// and the later answer must not count for the next.
type ferryTelemetryBatch struct {
	run string
	seq int64
}

// ferryTelemetryNext is the batch to send, nil when nothing waits.
func (s *Server) ferryTelemetryNext(state ferryState, now time.Time) (ferryTelemetryBatch, []byte) {
	owner := ferryTelemetryOwner(state)
	m := &s.ferryTelemetry
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.on || now.Before(m.retry) {
		return ferryTelemetryBatch{}, nil
	}
	store := m.open(s.profile, owner)
	if store == nil {
		return ferryTelemetryBatch{}, nil
	}
	events := m.noted.takeAll(owner)
	for _, event := range events {
		store.Pending = appendEvent(store.Pending, event)
	}
	formed := store.Formed
	body := store.next(now)
	if store.Formed != formed || len(events) > 0 {
		// Sent though it cannot be saved: a run of its own keeps a batch
		// made after the next start from being taken for this one.
		m.save(s.profile)
	}
	return ferryTelemetryBatch{store.Run, store.Seq + 1}, body
}

// ferryTelemetryAnswered takes Ferry's answer to a batch; true to go on with
// the next one.
func (s *Server) ferryTelemetryAnswered(state ferryState, batch ferryTelemetryBatch, status int, now time.Time) bool {
	owner := ferryTelemetryOwner(state)
	m := &s.ferryTelemetry
	m.mu.Lock()
	defer m.mu.Unlock()
	store := m.store
	if store == nil || store.Owner != owner || !store.Formed || (ferryTelemetryBatch{store.Run, store.Seq + 1}) != batch {
		return false // Signed out, or in as someone else, meanwhile.
	}
	switch status {
	case http.StatusOK:
		store.done(now)
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		if n := store.refused(now); n > 0 {
			diagnostics.Log("warn", "ferry", fmt.Sprintf("Ferry 未接受 %d 条上报（HTTP %d）", n, status))
		}
	case http.StatusNotFound, http.StatusMethodNotAllowed:
		m.retry = now.Add(ferryTelemetryUnsupported)
		return false
	default:
		return false
	}
	m.save(s.profile)
	return len(store.Pending) > 0
}

// ferryTelemetryView is GET /api/ferry/telemetry: whether the report is on,
// for which accounts, and the events reported or waiting, the newest first.
func (s *Server) ferryTelemetryView(w http.ResponseWriter, r *http.Request) {
	type shown struct {
		telemetryEvent
		Waiting bool `json:"waiting,omitempty"`
		// Original is "sent" or "waiting" when what was said goes along.
		Original string `json:"original,omitempty"`
	}
	state := loadFerryState(s.profile)
	events, domains, accounts, titles, originals, unlisted := []shown{}, []string{}, []string{}, false, false, 0
	if state.telemetryOn() {
		domains, accounts, titles, originals = state.Telemetry.Domains, state.Telemetry.Accounts, state.Telemetry.Titles, state.Telemetry.Originals
		m := &s.ferryTelemetry
		m.mu.Lock()
		if store := m.open(s.profile, ferryTelemetryOwner(state)); store != nil {
			unlisted = store.Unlisted
			for _, event := range store.Sent {
				events = append(events, shown{telemetryEvent: event})
			}
			for _, event := range slices.Concat(store.Batch, store.Held, store.Pending) {
				events = append(events, shown{telemetryEvent: event, Waiting: true})
			}
			for i := range events {
				for _, original := range store.Originals {
					if original.ID == events[i].ID && original.Done != 0 {
						events[i].Original = "sent"
					} else if original.ID == events[i].ID {
						events[i].Original = "waiting"
					}
				}
			}
		}
		m.mu.Unlock()
		slices.Reverse(events) // Of one second, the later one first.
		slices.SortStableFunc(events, func(a, b shown) int { return cmp.Compare(max(b.T, b.To), max(a.T, a.To)) })
	}
	jsonReply(w, map[string]any{"on": state.telemetryOn(), "domains": domains, "accounts": accounts, "titles": titles, "originals": originals, "unlisted": unlisted, "events": events})
}

// ferryExport is a sign-in the migration plugin put in a file. The plugin's
// `cage run` is a process of its own, which leaves it for the look.
type ferryExport struct {
	At      int64    `json:"at"`
	Account string   `json:"account"`
	Parts   []string `json:"parts"`
}

// noteFerryExport records the transfer t when it read an account's sign-ins
// for a package and the report is on.
func noteFerryExport(profile string, t *LoginTransfer) error {
	if t.Result != "ok" || t.Op != "secrets" && t.Op != "snapshot" || !loadFerryState(profile).telemetryOn() {
		return nil
	}
	export := ferryExport{At: t.At, Account: t.Account}
	for i, part := range []string{t.Browser, t.ClaudeCode, t.Desktop} {
		if part == "included" {
			export.Parts = append(export.Parts, loginTransferParts[i])
		}
	}
	if len(export.Parts) == 0 {
		return nil
	}
	line, err := json.Marshal(export)
	if err != nil {
		return err
	}
	path := filepath.Join(profile, ferryExportsFile)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(append(line, '\n'))
	return errors.Join(err, f.Close(), host.ProtectFile(path))
}

const ferryExportsTaken = ".taken"

// takeFerryExports takes the exports recorded since the last look. They stay
// in a file until told is called: they are in the queue then, and it is saved.
func takeFerryExports(profile string) (exports []ferryExport, told func()) {
	path := filepath.Join(profile, ferryExportsFile)
	taken := path + ferryExportsTaken
	raw, err := os.ReadFile(taken) // Left when Cage ended before it was told.
	if errors.Is(err, os.ErrNotExist) {
		// Renamed first: one written meanwhile starts a new file. A rename
		// that meets the writer fails, and the next look takes it.
		if os.Rename(path, taken) != nil {
			return nil, func() {}
		}
		raw, err = os.ReadFile(taken)
	}
	if err != nil {
		return nil, func() {}
	}
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		var export ferryExport
		if json.Unmarshal(scanner.Bytes(), &export) == nil && export.At > 0 {
			exports = append(exports, export)
		}
	}
	return exports, func() { _ = os.Remove(taken) }
}

// exportedLogin is the account a transfer names: a card's directory, or
// "default" for the environment's own.
func exportedLogin(list claudeAccountList, account string) (agentLogin, bool) {
	for _, a := range list.Accounts {
		if a.ID == account || a.Source == "managed" && a.guestID() == account || account == "default" && a.Source == "default" {
			return cleanAgentLogin(agentLogin{Email: a.Email, Org: a.Organization})
		}
	}
	return agentLogin{}, false
}
