package workbench

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hpke"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// The original of a severe refusal, when the organisation asks for it: the
// question and the answers refused to it, as they are in the session's record
// in the environment. It is read when it is sent and never kept here; a record
// that is gone by then is not sent. It goes after its event, once.
//
// It is sealed here for the organisation's auditors: Ferry has their public
// keys and stores what neither it nor who runs its server can read. The line
// the event's SHA-256 is of is for the auditor to compare.

const (
	telemetryOriginalsKept = 100
	telemetryOriginalTries = 20 // for one whose event Ferry does not know
	telemetryOriginalBody  = 2 << 20
	telemetryOriginalKeys  = 8
	telemetryOriginalBreak = 10 * time.Minute // after a failed one
)

// originalReaders are who can open an original.
type originalReaders struct {
	Keys []originalReader `json:"keys"`
}

// originalReader is an X25519 public key; ID is the start of its SHA-256.
type originalReader struct {
	ID  string `json:"id"`
	Key []byte `json:"key"`
}

// clean keeps the keys that are what their ID says; none left is not asked.
func (r *originalReaders) clean() *originalReaders {
	if r == nil {
		return nil
	}
	var keys []originalReader
	for _, key := range r.Keys {
		sum := sha256.Sum256(key.Key)
		if _, err := ecdh.X25519().NewPublicKey(key.Key); err == nil && key.ID == hex.EncodeToString(sum[:8]) && len(keys) < telemetryOriginalKeys &&
			!slices.ContainsFunc(keys, func(k originalReader) bool { return k.ID == key.ID }) {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	return &originalReaders{Keys: keys}
}

// sealedOriginal is an original as it goes out.
type sealedOriginal struct {
	ID      string           `json:"id"`
	Keys    []originalReader `json:"keys"` // the content's key, sealed for each reader
	Nonce   []byte           `json:"nonce"`
	Data    []byte           `json:"data"`
	Lines   int              `json:"lines"`
	Omitted int              `json:"omitted"`
}

func (r *originalReaders) seal(id string, answer originalAnswer) (*sealedOriginal, error) {
	info := []byte("ferry-original/1/" + id)
	secret := make([]byte, 32)
	_, _ = rand.Read(secret)
	block, err := aes.NewCipher(secret)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	sealed := &sealedOriginal{ID: id, Nonce: make([]byte, aead.NonceSize()), Lines: len(answer.Lines), Omitted: answer.Omitted}
	_, _ = rand.Read(sealed.Nonce)
	sealed.Data = aead.Seal(nil, sealed.Nonce, []byte(strings.Join(answer.Lines, "\n")+"\n"), info)
	for _, reader := range r.Keys {
		public, err := hpke.DHKEM(ecdh.X25519()).NewPublicKey(reader.Key)
		if err != nil {
			return nil, err
		}
		key, err := hpke.Seal(public, hpke.HKDFSHA256(), hpke.AES256GCM(), info, secret)
		if err != nil {
			return nil, err
		}
		sealed.Keys = append(sealed.Keys, originalReader{ID: reader.ID, Key: key})
	}
	return sealed, nil
}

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
		if state.Telemetry.Originals == nil { // Turned off since: those that wait are not wanted.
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
	sealed, err := state.Telemetry.Originals.seal(original.ID, answer)
	if err != nil {
		diagnostics.Log("warn", "ferry", "会话原文未能加密："+err.Error())
		return end(originalBroken, telemetryOriginalBreak)
	}
	body, err := json.Marshal(sealed)
	if err != nil || len(body) > telemetryOriginalBody {
		return end(originalLeft, 0)
	}
	endpoint, err := ferryEndpoint(state.Server, "cage/v1/telemetry/original")
	if err != nil {
		return false
	}
	client, err := ferryClientFor(s)
	if err != nil {
		return end(originalBroken, telemetryOriginalBreak)
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	status, raw, err := ferryRequest(ctx, client, endpoint, state.Session, body)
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
	// Also 409 unknown_key: the next heartbeat brings the keys of now.
	return end(originalBroken, telemetryOriginalBreak)
}
