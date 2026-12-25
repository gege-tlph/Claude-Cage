package hostbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// A call lasts as long as someone waits for it: it ends when the bridge
// closes, when the caller cancels it and when the caller's connection goes
// away. The MCP server cannot tell by itself, because without sessions each
// request is served alone and nothing joins a cancellation to the call it is
// about, so the requests are followed here.

// ErrToolsClosed is why a call ended or was refused when the tools were turned
// off or started again, or a permission was taken back.
var ErrToolsClosed = errors.New("the tools on the user's computer were turned off or started again")

var (
	errCallCancelled = errors.New("the caller cancelled the request")
	errCallerGone    = errors.New("the caller's connection ended")
)

const sessionHeader = "Mcp-Session-Id"

// callsEndWait bounds how long Close waits for ended calls to be answered.
// What does not end in time is left to end by itself, and its caller reads
// that the connection ended. A variable, for tests.
var callsEndWait = 3 * time.Second

// callKeepAlive is how often a waiting call's connection carries something.
// Clients and what lies between give up on a silent connection after a
// minute or more, which would end a command still at work. A variable, for
// tests.
var callKeepAlive = 15 * time.Second

// callID names a call: the caller, by the session it was given, and its own
// number for the request. Numbers start again in every session.
type callID struct{ session, request string }

type callKey struct{}

// toolUseMeta is where Claude Code puts the ID the model gave a tool call,
// the one its hooks get as tool_use_id.
const toolUseMeta = "claudecode/toolUseId"

type toolUseKey struct{}

// ToolUseID is the ID the model gave the tool call ctx belongs to, "" when
// the caller did not send one.
func ToolUseID(ctx context.Context) string {
	id, _ := ctx.Value(toolUseKey{}).(string)
	return id
}

// toolCall is one HTTP request being served.
type toolCall struct {
	ctx    context.Context
	cancel context.CancelCauseFunc

	// mu guards the response, which is not to be written to once done.
	mu   sync.Mutex
	w    http.ResponseWriter
	done bool
}

// callResponse is the response as the server writes to it. It shares it with
// keepAlive: one request can carry several calls, and one of them can be
// answered while another still waits.
type callResponse struct{ call *toolCall }

func (r callResponse) Header() http.Header { return r.call.w.Header() }

func (r callResponse) WriteHeader(status int) {
	r.call.mu.Lock()
	defer r.call.mu.Unlock()
	r.call.w.WriteHeader(status)
}

func (r callResponse) Write(data []byte) (int, error) {
	r.call.mu.Lock()
	defer r.call.mu.Unlock()
	return r.call.w.Write(data)
}

func (r callResponse) FlushError() error {
	r.call.mu.Lock()
	defer r.call.mu.Unlock()
	return http.NewResponseController(r.call.w).Flush()
}

// Unwrap gives http.ResponseController the rest.
func (r callResponse) Unwrap() http.ResponseWriter { return r.call.w }

// follow serves next with each request's call kept, so that what runs for it
// can be ended.
func (b *Bridge) follow(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			next.ServeHTTP(w, r)
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, mcp.DefaultMaxRequestBodyBytes))
		if err != nil {
			status := http.StatusBadRequest
			if _, large := errors.AsType[*http.MaxBytesError](err); large {
				status = http.StatusRequestEntityTooLarge
			}
			http.Error(w, "request body: "+err.Error(), status)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		// What this cannot read, as a batch, is for the server to answer:
		// its calls end with the connection and the bridge.
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params struct {
				RequestID json.RawMessage `json:"requestId"`
			} `json:"params"`
		}
		_ = json.Unmarshal(body, &message)
		session := r.Header.Get(sessionHeader)
		switch message.Method {
		case "initialize":
			// Only names the caller: a session is never looked up, so one
			// from before the bridge was started again still serves.
			if session, err := NewToken(); err == nil {
				w.Header().Set(sessionHeader, session)
			}
		case "notifications/cancelled":
			b.cancelCall(callID{session, string(message.Params.RequestID)})
		}
		call := &toolCall{w: w}
		call.ctx, call.cancel = context.WithCancelCause(b.ctx)
		defer call.cancel(nil)
		defer context.AfterFunc(r.Context(), func() { call.cancel(errCallerGone) })()
		if message.Method == "tools/call" {
			defer b.addCall(callID{session, string(message.ID)}, call)()
		}
		defer call.finish()
		next.ServeHTTP(callResponse{call}, r.WithContext(context.WithValue(r.Context(), callKey{}, call)))
	})
}

// addCall keeps call until the function it returns is called. Without a
// session the request's number does not say whose it is, so such a call ends
// only with its connection or the bridge.
func (b *Bridge) addCall(id callID, call *toolCall) (remove func()) {
	b.callsMu.Lock()
	defer b.callsMu.Unlock()
	if b.running == 0 {
		b.idle = make(chan struct{})
	}
	b.running++
	if id.session != "" {
		b.calls[id] = call
	}
	return func() {
		b.callsMu.Lock()
		defer b.callsMu.Unlock()
		if b.calls[id] == call {
			delete(b.calls, id)
		}
		if b.running--; b.running == 0 {
			close(b.idle)
		}
	}
}

func (b *Bridge) cancelCall(id callID) {
	b.callsMu.Lock()
	call := b.calls[id]
	b.callsMu.Unlock()
	if call != nil {
		call.cancel(errCallCancelled)
	}
}

// waitCalls waits until no tool call is being served, up to limit.
func (b *Bridge) waitCalls(limit time.Duration) {
	b.callsMu.Lock()
	idle, running := b.idle, b.running
	b.callsMu.Unlock()
	if running == 0 {
		return
	}
	timer := time.NewTimer(limit)
	defer timer.Stop()
	select {
	case <-idle:
	case <-timer.C:
	}
}

// serve is middleware running what the server receives for call as long
// as call lasts.
func (call *toolCall) serve(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
		ctx = callContext{call.ctx, ctx}
		if method != "tools/call" {
			return next(ctx, method, request)
		}
		if err := stopped(ctx); err != nil {
			refused := &mcp.CallToolResult{}
			refused.SetError(err)
			return refused, nil
		}
		if id, ok := request.GetParams().GetMeta()[toolUseMeta].(string); ok {
			ctx = context.WithValue(ctx, toolUseKey{}, id)
		}
		defer call.keepAlive()()
		return next(ctx, method, request)
	}
}

// callContext ends as its Context does and has the values of both.
type callContext struct {
	context.Context
	values context.Context
}

func (c callContext) Value(key any) any {
	if value := c.Context.Value(key); value != nil {
		return value
	}
	return c.values.Value(key)
}

// keepAlive writes a comment, which clients ignore, into the event stream that
// will carry the answer, over and over until the function it returns is
// called. The server has set the stream's headers before the call starts, and
// writes each event at once, so a comment never lands inside one.
func (call *toolCall) keepAlive() (stop func()) {
	quit, ended := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(ended)
		ticker := time.NewTicker(callKeepAlive)
		defer ticker.Stop()
		for {
			select {
			case <-quit:
				return
			case <-call.ctx.Done():
				return
			case <-ticker.C:
				call.mu.Lock()
				if !call.done {
					if _, err := io.WriteString(call.w, ": waiting\n\n"); err == nil {
						_ = http.NewResponseController(call.w).Flush()
					}
				}
				call.mu.Unlock()
			}
		}
	}()
	return func() { close(quit); <-ended }
}

// finish marks the response as no longer to be written to.
func (call *toolCall) finish() {
	call.mu.Lock()
	call.done = true
	call.mu.Unlock()
}

// endReason is why ctx was ended early, or nil when it was not or nobody said
// why: a time limit and a plain cancellation have no reason of their own.
func endReason(ctx context.Context) error {
	switch cause := context.Cause(ctx); cause {
	case nil, context.Canceled, context.DeadlineExceeded:
		return nil
	default:
		return cause
	}
}

// stopped refuses to start anything for a call that has ended: the answer to
// a question can come after that.
func stopped(ctx context.Context) error {
	if ctx.Err() == nil {
		return nil
	}
	reason := endReason(ctx)
	if reason == nil {
		reason = ctx.Err()
	}
	return fmt.Errorf("nothing was done: %w", reason)
}

// cutShort says why a call that had started ended early, in place of err, or
// is err when it ended for another reason.
func cutShort(ctx context.Context, err error) error {
	if reason := endReason(ctx); err != nil && reason != nil {
		return fmt.Errorf("stopped before it finished: %w", reason)
	}
	return err
}
