package workbench

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// The original of a severe refusal, when the organisation asks for it: the
// question and the answers refused to it, as they are in the session's record
// in the environment. It is read when it is sent and never kept here; a record
// that is gone by then is not sent. It goes after its event, once.
//
// It goes over HTTPS alone, as all that is said to Ferry (ferryEndpoint), to a
// server whose certificate this computer trusts, and is not passed on to
// another one a redirect names. Ferry compares the event's SHA-256.

const (
	telemetryOriginalsKept = 100
	telemetryOriginalTries = 20 // for one whose event Ferry does not know
	telemetryOriginalBody  = 2 << 20
	telemetryOriginalBreak = 10 * time.Minute // after a failed one
)

// telemetryOriginal is one that waits, or was taken (Done).
type telemetryOriginal struct {
	ID     string `json:"id"`
	T      int64  `json:"t"`
	File   string `json:"file"`
	Record string `json:"record"`
	Tries  int    `json:"tries,omitempty"`
	Done   int64  `json:"done,omitempty"`
}

type originalRequest struct {
	File   string `json:"file"`
	Record string `json:"record"`
}

type originalAnswer struct {
	Version int      `json:"version"`
	Lines   []string `json:"lines"`
	Omitted int      `json:"omitted"`
}

// body is the original of event id as it goes out, nil when it is too long.
// JSON makes the lines longer than the environment counted: then the longest
// go, never the one the event's SHA-256 is of.
func (a originalAnswer) body(id, record string) []byte {
	lines, omitted := slices.Clone(a.Lines), a.Omitted
	for {
		var out bytes.Buffer
		e := json.NewEncoder(&out)
		e.SetEscapeHTML(false)
		if e.Encode(map[string]any{"id": id, "lines": lines, "omitted": omitted}) != nil {
			return nil
		}
		if out.Len() <= telemetryOriginalBody {
			return out.Bytes()
		}
		longest := -1
		for i, line := range lines {
			sum := sha256.Sum256([]byte(line))
			if hex.EncodeToString(sum[:]) != record && (longest < 0 || len(line) > len(lines[longest])) {
				longest = i
			}
		}
		if longest < 0 {
			return nil
		}
		lines, omitted = slices.Delete(lines, longest, longest+1), omitted+1
	}
}

var telemetryFileID = regexp.MustCompile(`^[0-9a-f]{32}$`)

// readOriginal asks the environment. Tests replace it.
var readOriginal = func(ctx context.Context, guest Guest, request originalRequest) (originalAnswer, error) {
	var answer originalAnswer
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	input, _ := json.Marshal(map[string]any{"original": request})
	output, _, err := guest.QuickInput(ctx, "exec "+shellescape.QuoteCommand([]string{"python3", "-I", "-c", refusalsProgram}), input, 8<<20)
	if err != nil {
		return answer, err
	}
	if json.Unmarshal(output, &answer) != nil || answer.Version != 1 {
		return answer, errors.New("the session record was not read")
	}
	return answer, nil
}

// original queues the original of a severe event of a known account.
func (q *telemetryQueue) original(event telemetryEvent, file string) {
	if !event.Severe || event.Email == "" || event.Record == "" || !telemetryFileID.MatchString(file) {
		return
	}
	q.Originals = append(q.Originals, telemetryOriginal{ID: event.ID, T: event.T, File: file, Record: event.Record})
	if over := len(q.Originals) - telemetryOriginalsKept; over > 0 {
		q.Originals = slices.Clone(q.Originals[over:])
	}
}

// nextOriginal is the first one whose event Ferry has.
func (q *telemetryQueue) nextOriginal() (telemetryOriginal, bool) {
	for _, original := range q.Originals {
		if original.Done == 0 && !slices.ContainsFunc(slices.Concat(q.Batch, q.Held, q.Pending), func(e telemetryEvent) bool { return e.ID == original.ID }) {
			return original, true
		}
	}
	return telemetryOriginal{}, false
}

// originalsWait are those not taken yet.
func (q *telemetryQueue) originalsWait() []telemetryOriginal {
	return slices.DeleteFunc(slices.Clone(q.Originals), func(o telemetryOriginal) bool { return o.Done != 0 })
}

// telemetryOriginals sends the originals that wait, one after the other.
func (s *Server) telemetryOriginals(ctx context.Context, now time.Time) {
	m := &s.ferryTelemetry
	for range telemetryOriginalsKept {
		m.mu.Lock()
		waits := m.on && !now.Before(m.originals) && m.store != nil && len(m.store.originalsWait()) > 0
		m.mu.Unlock()
		if !waits {
			return
		}
		state, err := readFerryState(s.profile)
		if err != nil || !state.telemetryOn() {
			return
		}
		m.mu.Lock()
		if m.store == nil || m.store.Owner != ferryTelemetryOwner(state) {
			m.mu.Unlock()
			return
		}
		if !state.Telemetry.Originals { // Turned off since: those that wait are not wanted.
			m.store.Originals = slices.DeleteFunc(m.store.Originals, func(o telemetryOriginal) bool { return o.Done == 0 })
			m.save(s.profile)
			m.mu.Unlock()
			return
		}
		original, ready := m.store.nextOriginal()
		m.mu.Unlock()
		if !ready || !s.tokenUsageAvailable() || s.busy() || !s.sendOriginal(ctx, state, original, now) {
			return
		}
	}
}

type originalEnd int

const (
	originalBroken originalEnd = iota // the way is: all wait
	originalTaken
	originalLeft // it is not to be sent any more
	originalAgain
)

// sendOriginal reads one and sends it; false to go on later.
func (s *Server) sendOriginal(ctx context.Context, state ferryState, original telemetryOriginal, now time.Time) bool {
	m := &s.ferryTelemetry
	end := func(what originalEnd, wait time.Duration) bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		if wait > 0 {
			m.originals = now.Add(wait)
		}
		if m.store == nil || m.store.Owner != ferryTelemetryOwner(state) {
			return false
		}
		i := slices.IndexFunc(m.store.Originals, func(o telemetryOriginal) bool { return o.ID == original.ID })
		switch {
		case i < 0:
			return false
		case what == originalTaken:
			m.store.Originals[i].Done = now.Unix()
		case what == originalLeft || what == originalAgain && original.Tries+1 >= telemetryOriginalTries:
			m.store.Originals = slices.Delete(m.store.Originals, i, i+1)
		case what == originalAgain: // The others are not held up by it.
			original.Tries++
			m.store.Originals = append(slices.Delete(m.store.Originals, i, i+1), original)
		default:
			return false
		}
		m.save(s.profile)
		return what != originalAgain
	}
	answer, err := readOriginal(ctx, s.link(), originalRequest{File: original.File, Record: original.Record})
	if err != nil {
		return end(originalBroken, telemetryOriginalBreak)
	}
	if len(answer.Lines) == 0 {
		diagnostics.Log("info", "ferry", "上报的会话原文已不在记录里")
		return end(originalLeft, 0)
	}
	body := answer.body(original.ID, original.Record)
	if body == nil {
		return end(originalLeft, 0)
	}
	endpoint, err := ferryEndpoint(state.Server, "cage/v1/telemetry/original")
	if err != nil {
		return false
	}
	base, err := ferryClientFor(s)
	if err != nil {
		return end(originalBroken, telemetryOriginalBreak)
	}
	client := *base
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	status, raw, err := ferryRequest(ctx, &client, endpoint, state.Session, body)
	if err != nil {
		return end(originalBroken, telemetryOriginalBreak)
	}
	var reply struct {
		Kept  *bool  `json:"kept"`
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &reply)
	switch {
	case status == http.StatusOK && reply.Kept != nil && *reply.Kept:
		return end(originalTaken, 0)
	case status == http.StatusOK && reply.Kept != nil:
		return end(originalLeft, 0)
	case status == http.StatusNotFound && reply.Error == "unknown_event":
		return end(originalAgain, telemetryOriginalBreak)
	case status == http.StatusBadRequest || status == http.StatusRequestEntityTooLarge:
		diagnostics.Log("warn", "ferry", fmt.Sprintf("Ferry 未接受会话原文（HTTP %d）", status))
		return end(originalLeft, 0)
	case status == http.StatusMethodNotAllowed || status == http.StatusNotFound:
		return end(originalBroken, ferryTelemetryUnsupported) // An older Ferry.
	}
	return end(originalBroken, telemetryOriginalBreak)
}
