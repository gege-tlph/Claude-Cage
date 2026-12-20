package cage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// The reason of a failed check reaches the host over the control channel; the
// account's own socket says only that it is closed.
func TestAccountNodeCheckSaysWhyItFailed(t *testing.T) {
	profile := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	// Nothing listens where the proxy core should.
	listener.Close()
	p, err := managedproxy.Load(profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Import("qa", "", []byte(`proxies: [{name: one, type: socks5, server: 192.0.2.1, port: 1}, {name: two, type: socks5, server: 192.0.2.2, port: 1}]`), "qa", 0, ""); err != nil {
		t.Fatal(err)
	}
	node := p.Sources[0].Nodes[1].ID
	p.Selected, p.Revision, p.Port = p.Sources[0].Nodes[0].ID, "applied", port
	if err := p.Save(profile); err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.ProxyURL, cfg.ProxyRevision = p.Endpoint(), p.Revision
	path := filepath.Join(profile, "config.json")
	data, _ := json.Marshal(cfg)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err = Load(path); err != nil {
		t.Fatal(err)
	}
	g, err := NewEgressGate(cfg)
	if err != nil {
		t.Fatal(err)
	}
	instance := filepath.Join(profile, "state", "lima", "qa")
	if err := os.MkdirAll(instance, 0o700); err != nil {
		t.Fatal(err)
	}
	stop, err := StartGateControl(path, instance, g)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	client, err := OpenGateClient(instance)
	if err != nil {
		t.Fatal(err)
	}
	check := func() *AccountNodeError {
		t.Helper()
		err := client.CheckAccountNode(t.Context(), node)
		var refused *AccountNodeError
		if !errors.As(err, &refused) || !errors.Is(err, ErrGateClosed) {
			t.Fatalf("the check returned %v", err)
		}
		return refused
	}
	if got := check(); !got.GateClosed || got.Failure != nil {
		t.Fatalf("an exit nobody checked is blamed: %+v %+v", got, got.Failure)
	}
	fixtureGrant(t, g)
	got := check()
	if got.GateClosed || got.Failure == nil || got.Failure.Reason != "连不上本机代理核心" || got.Failure.Next == "" {
		t.Fatalf("%+v %+v", got, got.Failure)
	}
	// Asked again before the next check, the reason is the same.
	if again := check(); again.Failure == nil || *again.Failure != *got.Failure {
		t.Fatalf("%+v", again.Failure)
	}
	g.Close("offline")
	if got := check(); !got.GateClosed || got.Failure != nil {
		t.Fatalf("a closed network is blamed on the exit: %+v %+v", got, got.Failure)
	}
}

// A controller started by an older version does not know the question.
func TestAccountNodeCheckWithAnOlderController(t *testing.T) {
	dir, err := gateSocketBase(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, err = os.MkdirTemp(dir, "old-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	id := strings.Repeat("a", 24)
	serve := func(name string, handler http.HandlerFunc) {
		listener, err := net.Listen("unix", filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		server := &http.Server{Handler: handler}
		go server.Serve(listener)
		t.Cleanup(func() { server.Close() })
	}
	serve("c", func(w http.ResponseWriter, r *http.Request) {
		var command gateCommand
		if json.NewDecoder(r.Body).Decode(&command) != nil || command.Action != "account-node" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(GateStatus{RunID: "run", Policy: SafetyPolicyVersion, Mode: GateOpen})
	})
	serve("n-"+id, func(w http.ResponseWriter, r *http.Request) { http.Error(w, "closed", http.StatusForbidden) })
	client := &GateClient{record: gateRecord{Socket: filepath.Join(dir, "c"), Token: "t", RunID: "run"}}
	var refused *AccountNodeError
	if err := client.CheckAccountNode(t.Context(), id); !errors.As(err, &refused) || refused.GateClosed || refused.Failure != nil {
		t.Fatalf("%v %+v", err, refused)
	}
}

// What the host is told names the cause in the interface's words, and no
// address or path of this computer.
func TestNodeFailureNamesTheCause(t *testing.T) {
	route := usererror.Because("原因是经所选节点连不上任何检测地址（3 个出口检测服务和连通性检查都失败：连接超时）", "换一个节点", nil).OnRoute()
	for _, tc := range []struct {
		err          error
		reason, next string
	}{
		{route, "经所选节点连不上任何检测地址（3 个出口检测服务和连通性检查都失败：连接超时）", ""},
		{fmt.Errorf("check: %w", usererror.Because("原因是 3 个出口检测服务都没有返回出口（HTTP 502）", "重新应用节点", nil)), "3 个出口检测服务都没有返回出口（HTTP 502）", "重新应用节点"},
		{exitRefusal("出口位于中国大陆"), "出口位于中国大陆", ""},
		{&exitpolicy.LocationLookupError{Code: exitpolicy.LocationUnavailable}, "无法确认出口国家或地区", ""},
		{context.DeadlineExceeded, "检查在 20 秒内没有完成", ""},
	} {
		if got := nodeFailureOf(tc.err); got == nil || got.Reason != tc.reason || got.Next != tc.next {
			t.Errorf("%T: %+v", tc.err, got)
		}
	}
	if got := nodeFailureOf(&os.PathError{Op: "open", Path: `C:\private\file`, Err: os.ErrPermission}); got != nil {
		t.Errorf("a path reached the interface: %+v", got)
	}
}

// A check that passes, and a network that closes, forget the failure.
func TestNodeFailureEndsWithTheCheck(t *testing.T) {
	g := fixtureGate(t)
	fixtureGrant(t, g)
	var fail error = exitRefusal("出口位于中国大陆")
	h := nodeHandler{parent: g, life: t.Context(), fingerprint: g.Status().Configuration, verify: func(context.Context) error { return fail }}
	m := nodeListeners{routes: map[string]*nodeListener{"n": {route: &h}}}
	ready := func(expected int) {
		t.Helper()
		h.mu.Lock()
		h.retryAt = h.checked
		h.mu.Unlock()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodHead, "/ready", nil))
		if w.Code != expected || strings.Contains(w.Body.String(), "大陆") {
			t.Fatalf("%d %s", w.Code, w.Body.String())
		}
	}
	ready(http.StatusForbidden)
	if got := m.failure("n"); got == nil || got.Reason != "出口位于中国大陆" {
		t.Fatalf("%+v", got)
	}
	fail = nil
	ready(http.StatusNoContent)
	if got := m.failure("n"); got != nil {
		t.Fatalf("%+v", got)
	}
	if m.failure("other") != nil {
		t.Fatal("a node nobody asked for has a failure")
	}
}
