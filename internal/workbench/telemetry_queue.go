package workbench

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"slices"
	"time"
)

// The queue of a report: events wait in it until the receiver has taken them.
// It knows nothing of who that is; ferry_telemetry.go gathers the events and
// sends them to an organisation's Ferry.
//
// Events go out in numbered batches, one after the other. A batch is sent
// again unchanged, under the same number, until it is answered, so one whose
// answer was lost counts once. A number is never used for two batches: the
// first one made after each start of Cage begins a new run, since the file
// may not hold the last ones (a full disk, a power cut).
//
// What is severe may have to stand up as evidence: it goes out first, waits
// however long it takes, and is dropped for room only after all else.

const (
	telemetryBatchMax   = 300
	telemetryBatchBytes = 200 << 10 // of events; a receiver takes 256 KB
	telemetryBacklog    = 2000
	telemetryKeep       = 30 * 24 * time.Hour
	telemetryShown      = 300            // events taken, kept for the user's view
	telemetryQuiet      = time.Hour      // the longest without a batch, though empty
	telemetrySpan       = 24 * time.Hour // the longest exit_ip event
)

type telemetryEvent struct {
	T    int64  `json:"t"`
	Kind string `json:"k"`
	// ID names the event for good, in the receiver's records and the user's
	// view alike. Severe: it goes out at once. Record is the SHA-256 of what
	// it is about, a session's record or a program, which stays where it is:
	// an original handed in later can be told from a changed one.
	ID     string `json:"id,omitempty"`
	Severe bool   `json:"severe,omitempty"`
	Record string `json:"record,omitempty"`
	agentLogin
	// Known: since when the account was signed in is not known; T is when it
	// was found.
	Known bool     `json:"known,omitempty"`
	Parts []string `json:"parts,omitempty"`
	IP    string   `json:"ip,omitempty"`
	To    int64    `json:"to,omitempty"`
	telemetrySystem
	telemetryJob
	telemetryRefusal
	telemetryUnofficial
	telemetryQuota
}

// telemetryLogin is a sign-in as last seen. One of an account that is not
// listed is known by the key's hash alone.
type telemetryLogin struct {
	Place    string `json:"place"`
	Reported bool   `json:"reported,omitempty"`
	agentLogin
}

type telemetryQueue struct {
	Version int    `json:"version"`
	Owner   string `json:"owner"`
	Device  string `json:"device,omitempty"` // the computer it was made on
	Run     string `json:"run"`
	// Seq is the last batch answered. Formed: Batch goes out as Seq+1, with
	// BatchUnlisted, though it has no events.
	Seq           int64            `json:"seq"`
	Taken         int64            `json:"taken,omitempty"` // when the receiver last answered
	Formed        bool             `json:"formed,omitempty"`
	Batch         []telemetryEvent `json:"batch,omitempty"`
	BatchUnlisted int              `json:"batch_unlisted,omitempty"`
	Pending       []telemetryEvent `json:"pending,omitempty"`
	// Limit is the events of a batch after the receiver refused a larger one.
	// Held are severe events it refused alone: Cage's next start tries again.
	Limit int              `json:"limit,omitempty"`
	Held  []telemetryEvent `json:"held,omitempty"`
	// What the last look found, to tell what changed.
	Logins       map[string]telemetryLogin `json:"logins,omitempty"`
	Unlisted     int                       `json:"unlisted"`
	UnlistedSent int                       `json:"unlisted_sent"`
	System       telemetrySystem           `json:"system"`
	Running      *telemetryRunning         `json:"running,omitempty"`
	Refusals     telemetryRefusalMark      `json:"refusals"`
	Unofficial   telemetryUnofficialMark   `json:"unofficial"`
	Quotas       map[string]telemetryRead  `json:"quotas,omitempty"`
	Present      []telemetryPresence       `json:"present,omitempty"`
	// Shared is who was signed in in the directory the accounts share, when
	// that is the organisation's: an account without a card counts too.
	Shared    *agentLogin         `json:"shared,omitempty"`
	Originals []telemetryOriginal `json:"originals,omitempty"`
	Sent      []telemetryEvent    `json:"sent,omitempty"`
	begun     bool                // the run is this start's
}

func newTelemetryQueue(owner string) *telemetryQueue {
	return &telemetryQueue{Version: 1, Owner: owner, Run: newTelemetryRun(), Logins: map[string]telemetryLogin{}, UnlistedSent: -1, begun: true}
}

func newTelemetryRun() string {
	run := make([]byte, 16)
	_, _ = rand.Read(run)
	return hex.EncodeToString(run)
}

// next is the batch to send, nil when nothing waits. Once an hour an empty one
// goes out, or the receiver could not tell a quiet computer from one that
// stopped reporting. The caller saves the queue before it sends.
func (q *telemetryQueue) next(now time.Time) []byte {
	q.trim(now)
	if !q.Formed {
		quiet := now.Unix() - q.Taken
		if len(q.Pending) == 0 && q.Unlisted == q.UnlistedSent && quiet >= 0 && quiet < int64(telemetryQuiet/time.Second) {
			return nil
		}
		q.form(now)
	}
	events := q.Batch
	if events == nil {
		events = []telemetryEvent{}
	}
	body, err := json.Marshal(map[string]any{"run": q.Run, "seq": q.Seq + 1, "now": now.Unix(), "unlisted": q.BatchUnlisted, "events": events})
	if err != nil {
		return nil
	}
	return body
}

// form takes the next batch from what waits.
func (q *telemetryQueue) form(now time.Time) {
	if !q.begun {
		q.Run, q.Seq, q.begun = newTelemetryRun(), 0, true
	}
	most := telemetryBatchMax
	if q.Limit > 0 {
		most = min(most, q.Limit)
	}
	severe := slices.DeleteFunc(slices.Clone(q.Pending), func(e telemetryEvent) bool { return !e.Severe })
	waiting := append(severe, slices.DeleteFunc(slices.Clone(q.Pending), func(e telemetryEvent) bool { return e.Severe })...)
	n, size := 0, 0
	for ; n < len(waiting) && n < most; n++ {
		// A clock that was ahead: nothing is told of the future.
		waiting[n].T, waiting[n].To = min(waiting[n].T, now.Unix()), min(waiting[n].To, now.Unix())
		raw, _ := json.Marshal(waiting[n])
		if size += len(raw) + 1; n > 0 && size > telemetryBatchBytes {
			break
		}
	}
	q.Formed, q.Batch, q.Pending, q.BatchUnlisted = true, slices.Clone(waiting[:n]), slices.Clone(waiting[n:]), q.Unlisted
}

// done ends the batch that went out: the receiver took it.
func (q *telemetryQueue) done(now time.Time) {
	for _, event := range q.Batch {
		if event.Kind == "quota" { // The last reading of an account is enough to look at.
			q.Sent = slices.DeleteFunc(q.Sent, func(e telemetryEvent) bool {
				return e.Kind == "quota" && e.Email == event.Email && e.Org == event.Org
			})
		}
		q.Sent = appendEvent(q.Sent, event)
	}
	if over := len(q.Sent) - telemetryShown; over > 0 {
		q.Sent = slices.Clone(q.Sent[over:])
	}
	if q.Limit *= 2; q.Limit >= telemetryBatchMax {
		q.Limit = 0
	}
	q.end(now)
}

func (q *telemetryQueue) end(now time.Time) {
	q.Seq, q.Formed, q.Batch, q.UnlistedSent, q.Taken = q.Seq+1, false, nil, q.BatchUnlisted, now.Unix()
}

// refused ends a batch the receiver will not take. Its events go out again in
// smaller ones, so that one of them alone cannot take the others with it; the
// one refused alone is given up, a severe one held. It says how many were.
func (q *telemetryQueue) refused(now time.Time) int {
	given := 0
	if n := len(q.Batch); n > 1 {
		q.Pending, q.Limit = append(slices.Clone(q.Batch), q.Pending...), n/2
	} else if n == 1 {
		if q.Batch[0].Severe && len(q.Held) < telemetryShown {
			q.Held = append(q.Held, q.Batch[0])
		}
		given = 1
	}
	q.end(now)
	return given
}

// evidence queues an event that may have to stand up later.
// id is given when what it is about has one of its own: told twice, after a
// crash, it is the same event.
func (q *telemetryQueue) evidence(event telemetryEvent, id, record string) {
	if !eventID.MatchString(id) {
		random := make([]byte, 8)
		_, _ = rand.Read(random)
		id = hex.EncodeToString(random)
	}
	event.ID = id
	if sha256Text.MatchString(record) {
		event.Record = record
	}
	q.Pending = append(q.Pending, event)
}

// severe: something waits that must not wait.
func (q *telemetryQueue) severe() bool {
	return slices.ContainsFunc(slices.Concat(q.Batch, q.Pending), func(e telemetryEvent) bool { return e.Severe })
}

var (
	sha256Text = regexp.MustCompile(`^[0-9a-f]{64}$`)
	eventID    = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// trim keeps the queue to its time and size: the oldest addresses and
// readings go first, what is severe last, and not for its age: a clock that is
// wrong for a moment would take it.
func (q *telemetryQueue) trim(now time.Time) {
	cut := now.Add(-telemetryKeep).Unix()
	q.Pending = slices.DeleteFunc(q.Pending, func(e telemetryEvent) bool { return !e.Severe && max(e.T, e.To) < cut })
	q.Originals = slices.DeleteFunc(q.Originals, func(o telemetryOriginal) bool { return max(o.T, o.Done) < cut })
	over := len(q.Pending) - telemetryBacklog
	for _, spare := range []func(telemetryEvent) bool{
		func(e telemetryEvent) bool { return e.Kind == "exit_ip" || e.Kind == "quota" },
		func(e telemetryEvent) bool { return !e.Severe },
		func(telemetryEvent) bool { return true },
	} {
		q.Pending = slices.DeleteFunc(q.Pending, func(e telemetryEvent) bool {
			if over <= 0 || !spare(e) {
				return false
			}
			over--
			return true
		})
	}
}

// appendEvent adds an event, an exit_ip that goes on from the last one to
// that one.
func appendEvent(events []telemetryEvent, event telemetryEvent) []telemetryEvent {
	if event.Kind == "exit_ip" {
		for i := len(events) - 1; i >= 0; i-- {
			last := &events[i]
			if last.Kind != "exit_ip" {
				continue
			}
			if last.IP == event.IP && last.To == event.T && event.To-last.T <= int64(telemetrySpan/time.Second) {
				last.To = event.To
				return events
			}
			break
		}
	}
	return append(events, event)
}

func (l agentLogin) key(place string) string {
	sum := sha256.Sum256([]byte(place + "\x00" + l.App + "\x00" + l.Email + "\x00" + l.Org))
	return hex.EncodeToString(sum[:16])
}

// telemetryExitSpan is the address in use, since from or since it was last
// told.
type telemetryExitSpan struct {
	ip       string
	from, to time.Time
	told     bool
}

// close is the span so far, false when there is nothing new; the same address
// goes on from its end.
func (e *telemetryExitSpan) close() (telemetryEvent, bool) {
	if e.ip == "" || e.told && !e.to.After(e.from) {
		return telemetryEvent{}, false
	}
	event := telemetryEvent{T: e.from.Unix(), Kind: "exit_ip", IP: e.ip, To: e.to.Unix()}
	e.from, e.told = e.to, true
	return event, true
}

// telemetryPresence is an account signed in in Claude Code of the environment,
// from when to when: an answer refused then was refused to it, whoever is
// signed in when that is found. To is 0 while it is signed in, From when since
// when is not known. One that is not listed is known by its key alone.
type telemetryPresence struct {
	Key  string `json:"key"`
	From int64  `json:"from,omitempty"`
	To   int64  `json:"to,omitempty"`
	agentLogin
}

const (
	telemetryPresenceKeep = 24 * time.Hour
	// Someone who signs in is seen at the next look only.
	telemetryPresenceLate = 40
)

// present keeps who is signed in, and says whether that changed.
func (q *telemetryQueue) present(logins []agentLogin, notes map[string]time.Time, policy *ferryTelemetryPolicy, known bool, now time.Time) bool {
	changed, here := false, map[string]bool{}
	for _, login := range logins {
		if login.App != appClaudeCode {
			continue
		}
		key := login.key(placeEnv)
		here[key] = true
		if !policy.lists(login.Email) {
			login = agentLogin{}
		}
		i := slices.IndexFunc(q.Present, func(p telemetryPresence) bool { return p.Key == key && p.To == 0 })
		if i < 0 {
			from := now.Unix()
			if at, ok := notes[key]; ok {
				from = at.Unix()
			} else if known {
				from = 0
			}
			q.Present, changed = append(q.Present, telemetryPresence{Key: key, From: from, agentLogin: login}), true
		} else if q.Present[i].agentLogin != login {
			q.Present[i].agentLogin, changed = login, true
		}
	}
	for i := range q.Present {
		if p := &q.Present[i]; p.To == 0 && !here[p.Key] {
			p.To, changed = now.Unix(), true
		}
	}
	old := now.Add(-telemetryPresenceKeep).Unix()
	q.Present = slices.DeleteFunc(q.Present, func(p telemetryPresence) bool { return p.To != 0 && p.To < old })
	return changed
}

// presentAt are the accounts signed in at t, each once.
func (q *telemetryQueue) presentAt(t int64) []telemetryPresence {
	var found []telemetryPresence
	for _, p := range q.Present {
		if p.From-telemetryPresenceLate <= t && (p.To == 0 || t <= p.To) && !slices.ContainsFunc(found, func(f telemetryPresence) bool { return f.Key == p.Key }) {
			found = append(found, p)
		}
	}
	return found
}
