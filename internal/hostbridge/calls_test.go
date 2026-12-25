package hostbridge

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// beatingCommand takes longer than any test here. A child of its shell keeps
// adding to the file at beat, which grows for as long as the child lives.
func beatingCommand(beat string) string {
	if runtime.GOOS == "windows" {
		return "powershell.exe -NoProfile -Command \"1..400 | ForEach-Object { Add-Content -LiteralPath '" + beat + "' x; Start-Sleep -Milliseconds 100 }\"; exit 0"
	}
	return "sh -c 'i=0; while [ $i -lt 400 ]; do i=$((i+1)); echo x >> \"" + beat + "\"; sleep 0.1; done'; exit 0"
}

func fileSize(path string) int64 {
	info, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return info.Size()
}

func waitBeating(t *testing.T, beat string) {
	t.Helper()
	for end := time.Now().Add(30 * time.Second); fileSize(beat) == 0; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("the command did not start")
		}
	}
}

// checkBeatEnds fails unless the command's child is gone soon.
func checkBeatEnds(t *testing.T, beat string) {
	t.Helper()
	size, quiet := fileSize(beat), 0
	for range 80 {
		time.Sleep(100 * time.Millisecond)
		if now := fileSize(beat); now != size {
			size, quiet = now, 0
		} else if quiet++; quiet == 10 {
			return
		}
	}
	t.Error("the command went on")
}

// allowSlowEnds lets Close wait longer than a busy computer takes to end a
// command, so that its answer is always read.
func allowSlowEnds(t *testing.T) {
	t.Helper()
	before := callsEndWait
	callsEndWait = 20 * time.Second
	t.Cleanup(func() { callsEndWait = before })
}

func startCommands(t *testing.T, life context.Context, approve func(context.Context, CommandRequest) error) *Bridge {
	t.Helper()
	dir := t.TempDir()
	token, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := StartWithin(life, token, Command{AllowAnyDir: true, DefaultDir: func() string { return dir }, Approve: approve})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bridge.Close() })
	return bridge
}

// rawClient speaks an older protocol as clients of it do, a request at a time.
type rawClient struct {
	t       *testing.T
	bridge  *Bridge
	session string
}

func (c *rawClient) post(ctx context.Context, message string) (*http.Response, error) {
	c.t.Helper()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+c.bridge.Addr(), strings.NewReader(message))
	if err != nil {
		c.t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+c.bridge.Token())
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Accept", "application/json, text/event-stream")
	request.Header.Set("MCP-Protocol-Version", "2025-06-18")
	if c.session != "" {
		request.Header.Set("Mcp-Session-Id", c.session)
	}
	return http.DefaultClient.Do(request)
}

func newRawClient(t *testing.T, bridge *Bridge) *rawClient {
	t.Helper()
	c := &rawClient{t: t, bridge: bridge}
	response, err := c.post(t.Context(), `{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"c","version":"1"}}}`)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, response.Body)
	if c.session = response.Header.Get("Mcp-Session-Id"); response.StatusCode != http.StatusOK || c.session == "" {
		t.Fatalf("initialize: status %d session %q", response.StatusCode, c.session)
	}
	return c
}

// runCommand calls run_command as request id; the channel gives the body of
// the answer.
func (c *rawClient) runCommand(ctx context.Context, id int, command string) <-chan string {
	c.t.Helper()
	arguments, _ := json.Marshal(map[string]any{"command": command})
	answer := make(chan string, 1)
	go func() {
		response, err := c.post(ctx, fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"run_command","arguments":%s}}`, id, arguments))
		if err != nil {
			answer <- "error: " + err.Error()
			return
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		answer <- string(body)
	}()
	return answer
}

func (c *rawClient) cancel(id int) {
	c.t.Helper()
	response, err := c.post(c.t.Context(), fmt.Sprintf(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":%d,"reason":"stop"}}`, id))
	if err != nil {
		c.t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusAccepted {
		c.t.Fatalf("cancel: status %d", response.StatusCode)
	}
}

func awaitAnswer(t *testing.T, answer <-chan string) string {
	t.Helper()
	select {
	case text := <-answer:
		return text
	case <-time.After(20 * time.Second):
		t.Fatal("no answer")
		return ""
	}
}

// Closing the bridge ends a command being waited for, with what it started,
// and its caller reads why.
func TestCommandEndsWhenTheToolsClose(t *testing.T) {
	allowSlowEnds(t)
	for _, byLife := range []bool{false, true} {
		life, end := context.WithCancelCause(t.Context())
		bridge := startCommands(t, life, nil)
		beat := filepath.Join(t.TempDir(), "beat")
		answer := newRawClient(t, bridge).runCommand(t.Context(), 1, beatingCommand(beat))
		waitBeating(t, beat)
		if byLife {
			end(ErrToolsClosed)
		}
		_ = bridge.Close()
		if text := awaitAnswer(t, answer); !strings.Contains(text, "stopped before it finished") || !strings.Contains(text, "turned off or started again") {
			t.Errorf("the caller read %q", text)
		}
		checkBeatEnds(t, beat)
		end(nil)
	}
}

// A caller that goes away, or cancels as either protocol does, ends its
// command.
func TestCommandEndsWithItsCaller(t *testing.T) {
	t.Run("connection ended", func(t *testing.T) {
		client := newRawClient(t, startCommands(t, t.Context(), nil))
		beat := filepath.Join(t.TempDir(), "beat")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		client.runCommand(ctx, 1, beatingCommand(beat))
		waitBeating(t, beat)
		cancel()
		checkBeatEnds(t, beat)
	})
	t.Run("cancelled on another connection", func(t *testing.T) {
		bridge := startCommands(t, t.Context(), nil)
		client, other := newRawClient(t, bridge), newRawClient(t, bridge)
		beat := filepath.Join(t.TempDir(), "beat")
		answer := client.runCommand(t.Context(), 1, beatingCommand(beat))
		waitBeating(t, beat)
		// Another client's request of the same number is another call, and
		// one without a session says nothing about whose it is.
		other.cancel(1)
		(&rawClient{t: t, bridge: bridge}).cancel(1)
		client.cancel(2)
		size := fileSize(beat)
		time.Sleep(700 * time.Millisecond)
		if fileSize(beat) == size {
			t.Fatal("somebody else's cancellation ended the command")
		}
		client.cancel(1)
		if text := awaitAnswer(t, answer); !strings.Contains(text, "the caller cancelled the request") {
			t.Errorf("the answer is %q", text)
		}
		checkBeatEnds(t, beat)
	})
	t.Run("current protocol", func(t *testing.T) {
		bridge := startCommands(t, t.Context(), nil)
		session, err := bridge.connect(t.Context(), bridge.Token())
		if err != nil {
			t.Fatal(err)
		}
		defer session.Close()
		beat := filepath.Join(t.TempDir(), "beat")
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		go func() {
			_, _ = session.CallTool(ctx, &mcp.CallToolParams{Name: "run_command", Arguments: map[string]any{"command": beatingCommand(beat)}})
		}()
		waitBeating(t, beat)
		cancel()
		checkBeatEnds(t, beat)
	})
}

// A question answered after its call ended runs nothing: neither the command
// nor a change to a file.
func TestAnswerAfterTheToolsClosedRunsNothing(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "made.txt")
	asked, answer := make(chan struct{}), make(chan struct{})
	question := func() error {
		asked <- struct{}{}
		<-answer
		return nil
	}
	token, _ := NewToken()
	bridge, err := Start(token, Command{
		AllowAnyDir: true,
		DefaultDir:  func() string { return dir },
		Approve:     func(context.Context, CommandRequest) error { return question() },
		ApproveFile: func(context.Context, FileRequest) error { return question() },
	})
	if err != nil {
		t.Fatal(err)
	}
	session, err := bridge.connect(t.Context(), token)
	if err != nil {
		t.Fatal(err)
	}
	for _, call := range []*mcp.CallToolParams{
		{Name: "run_command", Arguments: map[string]any{"command": "echo x > made.txt"}},
		{Name: "write_local_file", Arguments: map[string]any{"path": marker, "content": "x"}},
	} {
		go func() { _, _ = session.CallTool(context.Background(), call) }()
		<-asked
	}
	started := time.Now()
	// The question here does not end with its call, so neither call does:
	// closing goes on without them.
	_ = bridge.Close()
	if took := time.Since(started); took < callsEndWait || took > callsEndWait+2*time.Second {
		t.Errorf("closing took %v, want about %v", took, callsEndWait)
	}
	close(answer)
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("something ran after the tools closed")
	}
}

// A call that says nothing for long keeps its connection in use, so that no
// client or tunnel gives it up as idle, and the answer still reads as before.
func TestWaitingCallKeepsItsConnectionInUse(t *testing.T) {
	defer func(before time.Duration) { callKeepAlive = before }(callKeepAlive)
	callKeepAlive = 50 * time.Millisecond
	bridge := startCommands(t, t.Context(), nil)
	command := "sleep 1; echo done-now"
	if runtime.GOOS == "windows" {
		command = "Start-Sleep 1; echo done-now"
	}
	text := awaitAnswer(t, newRawClient(t, bridge).runCommand(t.Context(), 1, command))
	comments, events := 0, 0
	scanner := bufio.NewScanner(bytes.NewReader([]byte(text)))
	for scanner.Scan() {
		switch line := scanner.Text(); {
		case strings.HasPrefix(line, ":"):
			comments++
		case strings.HasPrefix(line, "data:"):
			events++
			if !strings.Contains(line, "done-now") {
				t.Errorf("the answer is %q", line)
			}
		}
	}
	if comments < 3 || events != 1 {
		t.Errorf("%d comments and %d events in %q", comments, events, text)
	}
	// A client library reads past the comments.
	if out, result := call(t, bridge, commandInput{Command: command}); result.IsError || !strings.Contains(out.Output, "done-now") || out.Warning != "" {
		t.Errorf("%+v", out)
	}
}

// runningPlugin is a plugin whose program is a server in this process. Its
// tool "wait" answers only once its caller gives it up.
func runningPlugin(t *testing.T, started chan struct{}, approve func(context.Context, ToolRequest) error) *External {
	t.Helper()
	server := mcp.NewServer(&mcp.Implementation{Name: "p", Version: "1"}, nil)
	tool := &mcp.Tool{Name: "wait", Description: "Wait.", InputSchema: map[string]any{"type": "object"}}
	server.AddTool(tool, func(ctx context.Context, _ *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	here, there := mcp.NewInMemoryTransports()
	if _, err := server.Connect(t.Context(), there, nil); err != nil {
		t.Fatal(err)
	}
	session, err := mcp.NewClient(&mcp.Implementation{Name: "c", Version: "1"}, nil).Connect(t.Context(), here, nil)
	if err != nil {
		t.Fatal(err)
	}
	return &External{Manifest: Manifest{Name: "waiter"}, Approve: approve, session: session, tools: []*mcp.Tool{tool}}
}

// A plugin's tool ends with the tools as a command does, and is not called
// for an answer that came too late.
func TestPluginCallEndsWhenTheToolsClose(t *testing.T) {
	allowSlowEnds(t)
	started := make(chan struct{})
	plugin := runningPlugin(t, started, nil)
	token, _ := NewToken()
	bridge, err := Start(token, plugin)
	if err != nil {
		t.Fatal(err)
	}
	client := newRawClient(t, bridge)
	answer := make(chan string, 1)
	go func() {
		response, err := client.post(t.Context(), `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wait","arguments":{}}}`)
		if err != nil {
			answer <- err.Error()
			return
		}
		defer response.Body.Close()
		body, _ := io.ReadAll(response.Body)
		answer <- string(body)
	}()
	<-started
	_ = bridge.Close()
	if text := awaitAnswer(t, answer); !strings.Contains(text, "stopped before it finished") || !strings.Contains(text, "turned off or started again") {
		t.Errorf("the caller read %q", text)
	}

	life, end := context.WithCancelCause(t.Context())
	late := runningPlugin(t, make(chan struct{}), func(context.Context, ToolRequest) error { end(ErrToolsClosed); return nil })
	if _, err := late.CallForModel(life, "wait", nil); err == nil || !strings.Contains(err.Error(), "nothing was done") {
		t.Errorf("a call allowed after the end: %v", err)
	}
}

// napTools is a tool that takes the milliseconds it is given.
type napTools struct{}

func (napTools) Register(server *mcp.Server) {
	server.AddTool(&mcp.Tool{Name: "nap", Description: "Waits.", InputSchema: map[string]any{"type": "object"}}, func(_ context.Context, r *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var in struct {
			MS int `json:"ms"`
		}
		if err := json.Unmarshal(r.Params.Arguments, &in); err != nil {
			return nil, err
		}
		time.Sleep(time.Duration(in.MS) * time.Millisecond)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: strings.Repeat("x", 300)}}}, nil
	})
}

// One request with several calls answers them on one stream, some while others
// still wait: every answer arrives whole.
func TestAnswersOfOneRequestStayWhole(t *testing.T) {
	defer func(before time.Duration) { callKeepAlive = before }(callKeepAlive)
	callKeepAlive = time.Millisecond
	token, _ := NewToken()
	bridge, err := Start(token, napTools{})
	if err != nil {
		t.Fatal(err)
	}
	defer bridge.Close()
	const count = 40
	calls := make([]string, count)
	for i := range calls {
		calls[i] = fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"nap","arguments":{"ms":%d}}}`, i+1, i*7%50)
	}
	for range 30 {
		// The last protocol with several messages in one request.
		request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+bridge.Addr(), strings.NewReader("["+strings.Join(calls, ",")+"]"))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("status %d: %v", response.StatusCode, err)
		}
		answers := 0
		for line := range strings.SplitSeq(string(body), "\n") {
			if data, ok := strings.CutPrefix(line, "data: "); ok {
				if !json.Valid([]byte(data)) {
					t.Fatalf("a broken answer: %.200q", line)
				}
				answers++
			}
		}
		if answers != count {
			t.Fatalf("%d of %d answers", answers, count)
		}
	}
}
