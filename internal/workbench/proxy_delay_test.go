package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

func TestProxyDelayBatchBoundsConcurrencyAndKeepsSelection(t *testing.T) {
	s := testServer(t)
	p, _ := managedproxy.Load(s.profile)
	if err := p.Import("batch", "", []byte(`proxies:
  - {name: slow, type: http, server: 203.0.113.10, port: 1081}
  - {name: fast, type: http, server: 203.0.113.10, port: 1082}
  - {name: broken, type: http, server: 203.0.113.10, port: 1083}
  - {name: mid, type: http, server: 203.0.113.10, port: 1084}
  - {name: other, type: http, server: 203.0.113.10, port: 1085}
`), "batch", 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	selected := p.Selected
	ids := map[string]string{}
	var order []string
	for _, n := range p.Sources[1].Nodes {
		ids[n.ID] = n.Name
		order = append(order, n.ID)
	}
	var active, peak atomic.Int32
	var mu sync.Mutex
	measured := map[string]int{}
	old := measureProxyDelay
	t.Cleanup(func() { measureProxyDelay = old })
	measureProxyDelay = func(_ context.Context, _ string, id string) (int, string, error) {
		now := active.Add(1)
		defer active.Add(-1)
		for {
			if was := peak.Load(); now <= was || peak.CompareAndSwap(was, now) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		mu.Lock()
		measured[id]++
		mu.Unlock()
		switch ids[id] {
		case "broken":
			return 0, "", errors.New("测速超时：节点已载入核心")
		case "fast":
			return 40, proxyDelayPrimaryURL, nil
		case "mid":
			return 90, proxyDelayFallbackURL, nil
		default:
			return 300, proxyDelayPrimaryURL, nil
		}
	}
	body, _ := json.Marshal(proxyInput{NodeIDs: order})
	w := request(s, "POST", "/api/proxy/delay", s.origin, string(body), true)
	if w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body.String())
	}
	var reply struct {
		Results []proxyDelayResult
		Best    string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
		t.Fatal(err)
	}
	if len(reply.Results) != len(order) || ids[reply.Best] != "fast" {
		t.Fatalf("unexpected batch reply: %s", w.Body.String())
	}
	for i, result := range reply.Results {
		if result.NodeID != order[i] {
			t.Fatal("results lost request order")
		}
		if ids[result.NodeID] == "broken" && (result.Error == "" || result.Delay != 0) {
			t.Fatalf("failed node lost its reason: %+v", result)
		}
		if want := map[bool]string{true: proxyDelayFallbackURL}[ids[result.NodeID] == "mid"]; result.Target != want {
			t.Fatalf("result target %q, want %q: %+v", result.Target, want, result)
		}
	}
	if peak.Load() > proxyDelayWorkers || peak.Load() < 2 {
		t.Fatalf("peak concurrency %d, want 2..%d", peak.Load(), proxyDelayWorkers)
	}
	for _, id := range order {
		if measured[id] != 1 {
			t.Fatalf("node measured %d times", measured[id])
		}
	}
	after, _ := managedproxy.Load(s.profile)
	if after.Selected != selected || len(after.Chain) != 0 {
		t.Fatal("batch measurement changed the selected node")
	}
	for _, bad := range []proxyInput{
		{NodeIDs: []string{order[0], order[0]}},
		{NodeIDs: []string{"missing"}},
		{NodeIDs: order, NodeID: order[0]},
		{NodeIDs: make([]string, proxyDelayMaxIDs+1)},
	} {
		body, _ := json.Marshal(bad)
		if w := request(s, "POST", "/api/proxy/delay", s.origin, string(body), true); w.Code == http.StatusOK {
			t.Fatalf("invalid batch accepted: %+v", bad)
		}
	}
	single, _ := json.Marshal(proxyInput{NodeID: order[1]})
	if w := request(s, "POST", "/api/proxy/delay", s.origin, string(single), true); w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != `{"delay":40}` {
		t.Fatalf("single-node reply changed: %d %s", w.Code, w.Body.String())
	}
}

// A test of several nodes replies in time for the connection it came over,
// with the nodes it has measured: one that does not answer holds up neither
// the others nor the reply, and is in no result when it is given up.
func TestProxyDelayBatchRepliesWithinItsBounds(t *testing.T) {
	s := testServer(t)
	p, _ := managedproxy.Load(s.profile)
	content := "proxies:\n"
	for i := range 12 {
		content += fmt.Sprintf("  - {name: n%d, type: http, server: 203.0.113.10, port: %d}\n", i, 1081+i)
	}
	if err := p.Import("batch", "", []byte(content), "batch", 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	names := map[string]string{}
	var order []string
	for _, n := range p.Sources[1].Nodes {
		names[n.ID] = n.Name
		order = append(order, n.ID)
	}
	old := measureProxyDelay
	t.Cleanup(func() { measureProxyDelay = old })
	for _, tc := range []struct {
		name, bounds string
		takes        func(name string) time.Duration // 0: never answers
		want         func(results []string) bool
		atMost       time.Duration
	}{
		// Three nodes that never answer leave the fourth worker for the others.
		{"settle_ms", `"settle_ms":300`, func(name string) time.Duration {
			if name == "n0" || name == "n1" || name == "n2" {
				return 0
			}
			return 10 * time.Millisecond
		}, func(results []string) bool { return len(results) == 9 && results[0] == "n3" }, 2 * time.Second},
		{"by_ms", `"by_ms":200`, func(string) time.Duration { return 0 }, func(results []string) bool { return len(results) == 0 }, 2 * time.Second},
		// Started in time, a node is measured to its end; no other follows.
		{"within_ms", `"within_ms":100`, func(string) time.Duration { return 400 * time.Millisecond }, func(results []string) bool { return len(results) == 4 }, 3 * time.Second},
		{"none", `"within_ms":0`, func(string) time.Duration { return 10 * time.Millisecond }, func(results []string) bool { return len(results) == 12 }, 5 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			measureProxyDelay = func(ctx context.Context, _ string, id string) (int, string, error) {
				var answered <-chan time.Time
				if takes := tc.takes(names[id]); takes > 0 {
					answered = time.After(takes)
				}
				select {
				case <-answered:
					return 80, proxyDelayPrimaryURL, nil
				case <-ctx.Done():
					return 0, "", ctx.Err()
				}
			}
			list, _ := json.Marshal(order)
			start := time.Now()
			w := request(s, "POST", "/api/proxy/delay", s.origin, `{"node_ids":`+string(list)+`,`+tc.bounds+`}`, true)
			var reply struct{ Results []proxyDelayResult }
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil {
				t.Fatal(err, w.Code, w.Body)
			}
			var got []string
			for _, result := range reply.Results {
				if result.Delay != 80 || result.Error != "" {
					t.Fatalf("a node that was given up is told as one that fails: %+v", result)
				}
				got = append(got, names[result.NodeID])
			}
			if took := time.Since(start); !tc.want(got) || took > tc.atMost {
				t.Fatalf("after %v: %v", took, got)
			}
		})
	}
}

// 400 means the node does not work, and a test of several goes on after it.
// Anything else, such as the computer's network or a core that does not
// answer, says nothing about the nodes: it must not look like dead ones
// (review R12).
func TestProxyDelayTellsNodeFailuresFromOthers(t *testing.T) {
	s := testServer(t)
	p, _ := managedproxy.Load(s.profile)
	ask := func() *httptest.ResponseRecorder {
		single, _ := json.Marshal(proxyInput{NodeID: p.Selected})
		return request(s, "POST", "/api/proxy/delay", s.origin, string(single), true)
	}
	if w := ask(); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "代理核心未运行或无法连接") {
		t.Fatalf("no core: %d %s", w.Code, w.Body)
	}
	measure := measureProxyDelay
	t.Cleanup(func() { measureProxyDelay = measure })
	for _, err := range []error{
		errors.New("测速超时：5 秒内没有响应"),
		errors.New("测速失败：连接节点或前置失败"),
		errors.New("节点未载入核心；请先应用节点以载入当前列表"),
	} {
		measureProxyDelay = func(context.Context, string, string) (int, string, error) { return 0, "", err }
		if w := ask(); w.Code != http.StatusBadRequest {
			t.Fatalf("%v: %d", err, w.Code)
		}
	}
}

// A test of several nodes tells the core's failure from the nodes' as well: it
// is no result of a node, and answered as such when no node could be measured.
func TestProxyDelayBatchTellsTheCoreFromTheNodes(t *testing.T) {
	s := testServer(t)
	p, _ := managedproxy.Load(s.profile)
	if err := p.Import("batch", "", []byte(`proxies:
  - {name: works, type: http, server: 203.0.113.10, port: 1081}
  - {name: dead, type: http, server: 203.0.113.10, port: 1082}
  - {name: later, type: http, server: 203.0.113.10, port: 1083}
`), "batch", 0, ""); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for _, node := range p.Sources[1].Nodes {
		ids[node.Name] = node.ID
	}
	// No core listens on the profile's socket: the error of a real test.
	_, _, gone := measureProxyDelay(t.Context(), s.profile, ids["later"])
	measure := measureProxyDelay
	t.Cleanup(func() { measureProxyDelay = measure })
	measureProxyDelay = func(_ context.Context, _, id string) (int, string, error) {
		switch id {
		case ids["works"]:
			return 40, proxyDelayPrimaryURL, nil
		case ids["dead"]:
			return 0, "", errors.New("测速超时：5 秒内没有响应")
		}
		return 0, "", gone
	}
	ask := func(names ...string) *httptest.ResponseRecorder {
		in := proxyInput{}
		for _, name := range names {
			in.NodeIDs = append(in.NodeIDs, ids[name])
		}
		body, _ := json.Marshal(in)
		return request(s, "POST", "/api/proxy/delay", s.origin, string(body), true)
	}
	if w := ask("dead", "later"); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "代理核心未运行或无法连接") {
		t.Fatalf("no node measured, the core gone: %d %s", w.Code, w.Body)
	}
	w := ask("works", "dead", "later")
	var reply struct {
		Results []proxyDelayResult
		Best    string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || w.Code != http.StatusOK || reply.Best != ids["works"] || len(reply.Results) != 3 {
		t.Fatalf("a node measured before the core went: %d %s %v", w.Code, w.Body, err)
	}
	if reply.Results[1].Failure != "" || reply.Results[2].Failure != proxyDelayCoreGone {
		t.Fatalf("the core's failure is not told from a node's: %+v", reply.Results)
	}
}

// fakeDelayCore serves the core's delay API on the profile's control socket.
// reply maps each requested target to an HTTP status (200 replies delay 171);
// the targets each request asked for are recorded in order.
func fakeDelayCore(t *testing.T, profile string, reply map[string]int) func() []string {
	t.Helper()
	var mu sync.Mutex
	var asked []string
	serveDelayCore(t, profile, func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/proxies/") || !strings.HasSuffix(r.URL.Path, "/delay") {
			// Readiness checks find no usable core; only delay calls are faked.
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("timeout") != "5000" {
			t.Errorf("delay request lost its timeout: %s", r.URL)
		}
		target := r.URL.Query().Get("url")
		mu.Lock()
		asked = append(asked, target)
		mu.Unlock()
		status := reply[target]
		if status == http.StatusOK {
			_, _ = io.WriteString(w, `{"delay":171}`)
			return
		}
		w.WriteHeader(status)
	})
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), asked...)
	}
}

func serveDelayCore(t *testing.T, profile string, handler http.HandlerFunc) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if _, err := managedproxy.WindowsSocket(profile); err != nil {
			t.Fatal(err)
		}
	}
	socket := managedproxy.Socket(profile)
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(filepath.Dir(socket)) })
	_ = os.Remove(socket)
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal("listen on test control socket:", err)
	}
	server := &http.Server{Handler: handler}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
}

func TestProxyDelayNamesWhyALoadedNodeFailed(t *testing.T) {
	for _, tc := range []struct {
		status int
		code   string
		text   string
	}{
		{404, "unloaded", "节点未载入核心"},
		{503, "upstream", "连接节点或前置失败"},
		{504, "timeout", "测速超时"},
		{500, "", "代理核心返回 HTTP 500"},
	} {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			s := testServer(t)
			p, _ := managedproxy.Load(s.profile)
			fakeDelayCore(t, s.profile, map[string]int{proxyDelayPrimaryURL: tc.status, proxyDelayFallbackURL: tc.status})
			single, _ := json.Marshal(proxyInput{NodeID: p.Selected})
			w := request(s, "POST", "/api/proxy/delay", s.origin, string(single), true)
			if got := w.Header().Get("X-Cage-Proxy-Delay"); w.Code != http.StatusBadRequest || got != tc.code || !strings.Contains(w.Body.String(), tc.text) {
				t.Fatalf("single delay status=%d code=%q message=%s", w.Code, got, w.Body.String())
			}
			batch, _ := json.Marshal(proxyInput{NodeIDs: []string{p.Selected}})
			w = request(s, "POST", "/api/proxy/delay", s.origin, string(batch), true)
			var reply struct{ Results []proxyDelayResult }
			if err := json.Unmarshal(w.Body.Bytes(), &reply); err != nil || len(reply.Results) != 1 || reply.Results[0].Failure != tc.code {
				t.Fatalf("batch delay %d %s: %v", w.Code, w.Body.String(), err)
			}
		})
	}
}

func TestProxyDelayFallsBackOnlyWhenTargetTimesOut(t *testing.T) {
	primary, fallback := proxyDelayPrimaryURL, proxyDelayFallbackURL
	for _, tc := range []struct {
		name       string
		reply      map[string]int
		wantAsked  []string
		wantDelay  int
		wantTarget string
		wantErr    string
	}{
		{"primary answers", map[string]int{primary: 200, fallback: 200}, []string{primary}, 171, primary, ""},
		{"primary timeout, fallback answers", map[string]int{primary: 504, fallback: 200}, []string{primary, fallback}, 171, fallback, ""},
		{"both time out", map[string]int{primary: 504, fallback: 504}, []string{primary, fallback}, 0, "", "测速超时"},
		{"fallback upstream error", map[string]int{primary: 504, fallback: 503}, []string{primary, fallback}, 0, "", "连接节点或前置失败"},
		{"upstream error is not retried", map[string]int{primary: 503, fallback: 200}, []string{primary}, 0, "", "连接节点或前置失败"},
		{"unloaded node is not retried", map[string]int{primary: 404, fallback: 200}, []string{primary}, 0, "", "节点未载入核心"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// Keep the socket path within the Windows AF_UNIX length limit.
			profile, err := os.MkdirTemp("", "cage-delay-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Remove(profile) })
			requested := fakeDelayCore(t, profile, tc.reply)
			delay, target, err := measureProxyDelay(context.Background(), profile, "node-id")
			if tc.wantErr == "" && err != nil || tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("err = %v, want %q", err, tc.wantErr)
			}
			asked := requested()
			if delay != tc.wantDelay || target != tc.wantTarget || strings.Join(asked, " ") != strings.Join(tc.wantAsked, " ") {
				t.Fatalf("delay=%d target=%q asked=%v; want %d %q %v", delay, target, asked, tc.wantDelay, tc.wantTarget, tc.wantAsked)
			}
		})
	}
}

func TestProxyDelayReplyNamesFallbackTarget(t *testing.T) {
	s := testServer(t)
	p, _ := managedproxy.Load(s.profile)
	fakeDelayCore(t, s.profile, map[string]int{proxyDelayPrimaryURL: 504, proxyDelayFallbackURL: 200})
	single, _ := json.Marshal(proxyInput{NodeID: p.Selected})
	w := request(s, "POST", "/api/proxy/delay", s.origin, string(single), true)
	if want := `{"delay":171,"target":"` + proxyDelayFallbackURL + `"}`; w.Code != http.StatusOK || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("single reply %d %s, want %s", w.Code, w.Body.String(), want)
	}
}
