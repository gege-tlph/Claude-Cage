package cage

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// The core's classified dial failures (upstream #1189) in our three lines:
// the step, the hop, and a check that fits it (probeDialFailure).
func TestExitProbeNamesTheStepTheCoreStoppedAt(t *testing.T) {
	withHostTUN(t, "")
	for _, tc := range []struct {
		record string
		cause  error
		want   []string
		route  bool
	}{
		{"bind/interface-missing", ErrProxyBindFailed, []string{"本机网卡已不存在", "重新检测"}, false},
		{"bind/address-unavailable hop=single", ErrInterfaceDialRefused, []string{"地址不可用", "10049", "TUN"}, false},
		{"bind/refused", ErrProxyBindFailed, []string{"不允许代理核心", "防火墙"}, false},
		{"resolve/not-found hop=exit server=domain", ErrProxyResolveFailed, []string{"代理链出口节点的域名没有解析到地址", "更新订阅"}, true},
		{"resolve/unavailable server=domain", ErrProxyResolveFailed, []string{"DNS 都没有应答", "VPN", "绑定物理网卡"}, false},
		{"connect/refused hop=relay", ErrProxyConnectFailed, []string{"代理链前置节点拒绝了连接", "端口没有开放"}, true},
		{"connect/timeout hop=single", ErrProxyConnectFailed, []string{"连接所选节点超时"}, true},
		{"connect/unreachable", ErrProxyConnectFailed, []string{"没有到代理节点的路由"}, true},
		{"connect/reset", ErrProxyConnectFailed, []string{"连接被重置"}, true},
		{"handshake/certificate hop=exit", ErrProxyHandshakeFailed, []string{"证书没有通过验证"}, true},
		{"handshake/ech hop=single", ErrProxyHandshakeFailed, []string{"所选节点的 ECH 配置不可用", "ech-opts"}, true},
		{"handshake/not-tls", ErrProxyHandshakeFailed, []string{"没有按 TLS 应答"}, true},
		{"handshake/rejected", ErrProxyHandshakeFailed, []string{"拒绝了认证"}, true},
		{"handshake/timeout", ErrProxyHandshakeFailed, []string{"没有等到应答", "UDP"}, true},
		{"handshake/session-closed", ErrProxyHandshakeFailed, []string{"创建代理会话时连接已关闭", "前置节点", "出口节点"}, true},
		{"handshake/closed hop=relay", ErrProxyHandshakeFailed, []string{"代理链前置节点在握手完成前关闭了连接"}, true},
		{"handshake/tls", ErrProxyHandshakeFailed, []string{"TLS 握手失败", "client-fingerprint"}, true},
		{"handshake/reality hop=exit", ErrRealityAuthFailed, []string{"代理链出口节点的 REALITY 认证没有通过"}, true},
	} {
		t.Run(tc.record, func(t *testing.T) {
			store := useDiagnosticStore(t)
			services := stallingTLSServices(t, func() {
				_ = store.Record("warn", "proxy", managedproxy.DialFailureMarker+tc.record)
			})
			// A hop is named through the applied route only; there a record
			// without a hop is another node's and does not count.
			ctx := context.Background()
			if strings.Contains(tc.record, " hop=") {
				ctx = context.WithValue(ctx, selectedRouteProbe{}, true)
			}
			ip, err := probeExitIPServices(ctx, &http.Client{Timeout: 150 * time.Millisecond}, services, time.Minute, "")
			if ip != "" || !errors.Is(err, tc.cause) || errors.Is(err, ErrTLSHandshakeFailed) {
				t.Fatalf("got ip=%q err=%v, want %v", ip, err, tc.cause)
			}
			// Only timeouts everywhere let the live monitor retry within its
			// lease (upstream 8db62ace).
			if retry := errors.Is(err, context.DeadlineExceeded); retry != strings.Contains(tc.record, "/timeout") {
				t.Fatalf("monitor timeout retry = %t", retry)
			}
			f, ok := usererror.AsFailure(err)
			if !ok || f.Route != tc.route {
				t.Fatalf("failure %+v (route %v)", f, tc.route)
			}
			// The guest diagnostic names a node's timeout apart (upstream 26dd7787).
			want := "proxy_"
			if strings.HasSuffix(strings.Fields(tc.record)[0], "/timeout") {
				want = "node." + strings.ReplaceAll(strings.Fields(tc.record)[0], "/", ".")
			}
			if reason := diagnosticProbeReason(err); !strings.HasPrefix(reason, want) && !(want == "proxy_" && (reason == "reality_auth" || reason == "interface_dial")) {
				t.Fatalf("diagnostic reason = %q, want %s…", reason, want)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("missing %q: %s", want, err)
				}
			}
		})
	}
}

// An HTTP or SOCKS5 node that opens no tunnel says why, and the core logs it.
func TestExitProbeNamesWhatAProxyNodeAnswered(t *testing.T) {
	for _, tc := range []struct {
		record string
		want   []string
	}{
		{"proxy-auth hop=single", []string{"所选节点拒绝了认证", "核对节点的密码"}},
		{"proxy-auth hop=relay", []string{"代理链前置节点拒绝了认证"}},
		{"proxy-limit hop=exit", []string{"代理链出口节点限制了连接请求（HTTP 429）", "稍后重试", "连接数上限"}},
		{"proxy-denied hop=exit", []string{"代理链出口节点拒绝了连接请求（HTTP 403）", "IP 白名单（填前置节点的出口 IP）"}},
		{"proxy-denied hop=relay", []string{"代理链前置节点拒绝了连接请求（HTTP 403）", "IP 白名单（填本机的公网 IP）"}},
		{"proxy-denied hop=single", []string{"所选节点拒绝了连接请求（HTTP 403）", "IP 白名单（填本机的公网 IP）"}},
	} {
		t.Run(tc.record, func(t *testing.T) {
			store := useDiagnosticStore(t)
			addr := closingTLSListener(t, func() {
				_ = store.Record("warn", "proxy", managedproxy.DialFailureMarker+"handshake/"+tc.record)
			})
			services := []exitProbeService{{id: "a", name: "主检测服务", endpoint: "https://" + addr}, {id: "b", name: "备用检测服务", endpoint: "https://" + addr}}
			ctx := context.WithValue(t.Context(), selectedRouteProbe{}, true)
			_, err := probeExitIPServices(ctx, &http.Client{Timeout: 2 * time.Second}, services, time.Minute, "")
			f, ok := usererror.AsFailure(err)
			if !ok || !f.Route || !errors.Is(err, ErrProxyHandshakeFailed) || ExitProbeTransient(err) {
				t.Fatalf("failure %+v", f)
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Fatalf("missing %q: %s", want, err)
				}
			}
		})
	}
}

// The core's log also has the environment's own requests, and a proxy can
// refuse one website alone. When the probe's requests timed out, such an
// answer is not why: the live monitor may still try again.
func TestExitProbeTimeoutsIgnoreWhatAProxyNodeAnswered(t *testing.T) {
	withHostTUN(t, "")
	for _, answer := range []string{"proxy-auth", "proxy-limit", "proxy-denied"} {
		for _, timedOut := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, core timeout %t", answer, timedOut), func(t *testing.T) {
				store := useDiagnosticStore(t)
				services := stallingTLSServices(t, func() {
					for range 3 {
						_ = store.Record("warn", "proxy", managedproxy.DialFailureMarker+"handshake/"+answer+" hop=single")
					}
					if timedOut {
						_ = store.Record("warn", "proxy", managedproxy.DialFailureMarker+"connect/timeout hop=single")
					}
				})
				ctx := context.WithValue(t.Context(), selectedRouteProbe{}, true)
				_, err := probeExitIPServices(ctx, &http.Client{Timeout: 150 * time.Millisecond}, services, time.Minute, "")
				if !ExitProbeTransient(err) || errors.Is(err, ErrProxyHandshakeFailed) || errors.Is(err, ErrProxyConnectFailed) != timedOut {
					t.Fatalf("an answer to another request decided: %v", err)
				}
			})
		}
	}
}

// A connection the node closed, or a rejection the core logged among the
// timeouts, closes the gate at once: no retry (upstream 8db62ace).
func TestExitProbeDoesNotRetryAfterAClosedConnectionOrARejection(t *testing.T) {
	for _, mixedLogs := range []bool{false, true} {
		name := "one probe closed"
		if mixedLogs {
			name = "one node rejection"
		}
		t.Run(name, func(t *testing.T) {
			store := useDiagnosticStore(t)
			var once sync.Once
			services := stallingTLSServices(t, func() {
				once.Do(func() {
					timeout := managedproxy.DialFailureMarker + "handshake/timeout"
					_ = store.Record("warn", "proxy", timeout)
					if mixedLogs {
						_ = store.Record("warn", "proxy", managedproxy.DialFailureMarker+"handshake/rejected")
						_ = store.Record("warn", "proxy", timeout)
					}
				})
			})
			if !mixedLogs {
				services[1].endpoint = "https://" + closingTLSListener(t, func() {})
			}
			_, err := probeExitIPServices(context.Background(), &http.Client{Timeout: 150 * time.Millisecond}, services, time.Minute, "")
			if !errors.Is(err, ErrProxyHandshakeFailed) || errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("expected a node handshake failure without retry, got %v", err)
			}
		})
	}
}

// A node that takes the connection and drops it leaves no dial failure in
// the core's log; with the connectivity address unreachable too, the probe
// says the node did not forward (upstream f23a7900).
func TestExitProbeNamesANodeThatDoesNotForward(t *testing.T) {
	useDiagnosticStore(t)
	addr := closingTLSListener(t, func() {})
	unreachable := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hj, _ := w.(http.Hijacker)
		conn, _, _ := hj.Hijack()
		conn.Close()
	}))
	defer unreachable.Close()
	services := []exitProbeService{{id: "a", name: "主检测服务", endpoint: "https://" + addr}}
	_, err := probeExitIPServices(context.Background(), &http.Client{Timeout: 2 * time.Second}, services, time.Minute, unreachable.URL)
	if !errors.Is(err, ErrProxyConnectFailed) || !strings.Contains(err.Error(), "没有转发数据") {
		t.Fatalf("expected the node not forwarding, got %v", err)
	}
}

// A lookup the core made for a website through the node is no failure of the
// node: the stream does not record it, and a record without node-domain
// evidence from an older core does not count.
func TestTargetDNSDoesNotOutvoteHandshakeTimeout(t *testing.T) {
	store := useDiagnosticStore(t)
	stream := managedproxy.CoreLogStream(store, t.TempDir(), "warn")
	const dial = "[TCP] dial CAGE (match InUser/cage) 127.0.0.1:5000 --> site.example:443 error: "
	for _, reason := range []string{
		"dns resolve failed: context deadline exceeded",
		"context deadline exceeded",
		"dns resolve failed: context deadline exceeded",
	} {
		if _, err := stream.Write([]byte(dial + reason + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	if err := store.Record("warn", "proxy", managedproxy.DialFailureMarker+"resolve/unavailable"); err != nil {
		t.Fatal(err)
	}
	failure, _, onlyTimeouts := coreDialFailure(time.Now().Add(-time.Minute), false, true)
	if !onlyTimeouts || failure.Stage != managedproxy.DialStageHandshake || failure.Cause != "timeout" {
		t.Fatalf("expected only a handshake timeout, got %+v, timeouts=%v", failure, onlyTimeouts)
	}
	if f := probeDialFailure(failure); f == nil || !strings.Contains(f.Error(), "UDP") {
		t.Fatalf("unexpected diagnosis: %v", f)
	}
}

// The DNS check names the node failure above its endpoints only when none
// answered (upstream df0b8f11).
func TestDNSNodeFailureOnlyWhenNoEndpointAnswered(t *testing.T) {
	store := useDiagnosticStore(t)
	started := time.Now().Add(-time.Second)
	_ = store.Record("warn", "proxy", managedproxy.DialFailureMarker+"connect/refused hop=relay")
	failed := []DNSEndpointCheck{{Endpoint: "https://a/dns-query", Result: "connection"}, {Endpoint: "https://b/dns-query", Result: "connection"}}
	f := DNSNodeFailure(started, failed)
	if f == nil || !strings.Contains(f.Error(), "检查加密 DNS 失败") || !strings.Contains(f.Error(), "代理链前置节点拒绝了连接") || len(f.Tools) != 0 {
		t.Fatalf("node failure: %+v", f)
	}
	if DNSNodeFailure(started, append(failed, DNSEndpointCheck{Result: "ok"})) != nil {
		t.Fatal("an endpoint answered, yet the node was blamed")
	}
}

// What a proxy node answered explains endpoints that were all cut off, not
// ones that timed out.
func TestDNSNodeFailureTakesAProxyAnswerOnlyForInterruptedHandshakes(t *testing.T) {
	store := useDiagnosticStore(t)
	started := time.Now().Add(-time.Second)
	_ = store.Record("warn", "proxy", managedproxy.DialFailureMarker+"handshake/proxy-auth hop=exit")
	cut := DNSEndpointCheck{Endpoint: "https://a/dns-query", Result: "connection", TLS: "interrupted"}
	if f := DNSNodeFailure(started, []DNSEndpointCheck{cut, cut}); f == nil || !strings.Contains(f.Error(), "代理链出口节点拒绝了认证") {
		t.Fatalf("node failure: %+v", f)
	}
	if f := DNSNodeFailure(started, []DNSEndpointCheck{cut, {Endpoint: "https://b/dns-query", Result: "connection", TLS: "timeout"}}); f != nil {
		t.Fatalf("a timed-out endpoint was explained by an answer: %+v", f)
	}
}

// A node the core dialed meanwhile off the applied route (a speed test of a
// dead node) is not why the endpoints failed.
func TestDNSNodeFailureIgnoresOtherNodes(t *testing.T) {
	store := useDiagnosticStore(t)
	started := time.Now().Add(-time.Second)
	_ = store.Record("warn", "proxy", managedproxy.DialFailureMarker+"connect/timeout")
	if f := DNSNodeFailure(started, []DNSEndpointCheck{{Endpoint: "https://a/dns-query", Result: "connection"}}); f != nil {
		t.Fatalf("an off-route dial was blamed: %+v", f)
	}
}

// A service that got past the proxy to its target answered for itself: a
// dial failure in the shared core log (a reset elsewhere on the route) does
// not replace what it said (cage-4d, batch 2).
func TestExitProbeKeepsTargetAnswerOverDialRecord(t *testing.T) {
	store := useDiagnosticStore(t)
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = store.Record("warn", "proxy", managedproxy.DialFailureMarker+"connect/reset hop=exit")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer service.Close()
	services := []exitProbeService{{id: "limited", name: "主检测服务", endpoint: service.URL}}
	_, err := probeExitIPServices(context.WithValue(t.Context(), selectedRouteProbe{}, true), service.Client(), services, time.Minute, "")
	if err == nil || errors.Is(err, ErrProxyConnectFailed) || !strings.Contains(err.Error(), "429") {
		t.Fatalf("expected the service's own answer, got %v", err)
	}
}

// The core connects to an address only after the node's name resolved, so a
// domain server that times out or has no route was resolved to an address
// this machine cannot reach (#1220).
func TestExitProbeSaysAResolvedNodeAddressIsUnreachable(t *testing.T) {
	// Our wording (probeDialFailure) for upstream 5f5442ed.
	const resolved = "的域名已解析"
	for _, tc := range []struct {
		name    string
		records []string
		want    bool
	}{
		{"domain timed out", []string{dialFailureRecord(managedproxy.DialStageConnect, "timeout", managedproxy.RouteHopSingle) + " server=domain"}, true},
		{"domain unreachable", []string{dialFailureRecord(managedproxy.DialStageConnect, "unreachable", managedproxy.RouteHopSingle) + " server=domain"}, true},
		{"domain refused", []string{dialFailureRecord(managedproxy.DialStageConnect, "refused", managedproxy.RouteHopSingle) + " server=domain"}, false},
		{"address timed out", []string{dialFailureRecord(managedproxy.DialStageConnect, "timeout", managedproxy.RouteHopSingle)}, false},
		{"domain and address timed out", []string{
			dialFailureRecord(managedproxy.DialStageConnect, "timeout", managedproxy.RouteHopSingle) + " server=domain",
			dialFailureRecord(managedproxy.DialStageConnect, "timeout", managedproxy.RouteHopSingle),
		}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			withHostTUN(t, "") // this computer's TUN would take precedence
			store := useDiagnosticStore(t)
			var once sync.Once
			services := stallingTLSServices(t, func() {
				once.Do(func() {
					for _, record := range tc.records {
						_ = store.Record("warn", "proxy", record)
					}
				})
			})
			_, err := probeExitIPServices(context.WithValue(context.Background(), selectedRouteProbe{}, true), &http.Client{Timeout: 150 * time.Millisecond}, services, time.Minute, "")
			if !errors.Is(err, ErrProxyConnectFailed) {
				t.Fatalf("got %v", err)
			}
			if got := strings.Contains(err.Error(), resolved) && strings.Contains(err.Error(), "节点域名解析"); got != tc.want {
				t.Fatalf("resolved-address advice = %t, want %t: %v", got, tc.want, err)
			}
		})
	}
}

func withHostTUN(t *testing.T, adapter string) {
	t.Helper()
	saved := hostTUNAdapter
	hostTUNAdapter = func() string { return adapter }
	t.Cleanup(func() { hostTUNAdapter = saved })
}

// Another app's TUN mode: a TCP node times out through the bound physical
// adapter, and the fix is on this computer, not the node (#614). Only a
// timeout says so; a refused port is still the node's.
func TestConnectTimeoutNamesHostTUN(t *testing.T) {
	timeout := managedproxy.DialFailure{Stage: managedproxy.DialStageConnect, Cause: "timeout"}
	withHostTUN(t, "Meta")
	if f := probeDialFailure(timeout); !strings.Contains(f.Reason, "本机网卡「Meta」接管了默认路由") || f.Next != "关闭其他代理软件的 TUN 模式或全局 VPN 后重试" {
		t.Fatalf("with TUN: %q / %q", f.Reason, f.Next)
	}
	// A domain node's resolved address timing out is this computer's routing
	// too: TUN comes first, another DoH would not help.
	domain := managedproxy.DialFailure{Stage: managedproxy.DialStageConnect, Cause: "timeout", DomainServer: true}
	if f := probeDialFailure(domain); !strings.Contains(f.Reason, "接管了默认路由") || strings.Contains(f.Next, "DoH") {
		t.Fatalf("domain node with TUN: %q / %q", f.Reason, f.Next)
	}
	refused := managedproxy.DialFailure{Stage: managedproxy.DialStageConnect, Cause: "refused"}
	if f := probeDialFailure(refused); strings.Contains(f.Next, "TUN") {
		t.Fatalf("refused with TUN: %q", f.Next)
	}
	withHostTUN(t, "")
	if f := probeDialFailure(timeout); strings.Contains(f.Reason+f.Next, "TUN") {
		t.Fatalf("without TUN: %q / %q", f.Reason, f.Next)
	}
}

// On a Mac a tunnel is named only when it stops what leaves through the card
// (managedproxy.HostTUNAdapter). The lookup of the node meets that first.
func TestMacTunnelIsNamedBeforeAnyConnection(t *testing.T) {
	for _, failure := range []managedproxy.DialFailure{
		{Stage: managedproxy.DialStageResolve, Cause: "unavailable"},
		{Stage: managedproxy.DialStageConnect, Cause: "unreachable"},
		{Stage: managedproxy.DialStageConnect, Cause: "unreachable", DomainServer: true},
	} {
		withHostTUN(t, "")
		plain := probeDialFailure(failure)
		withHostTUN(t, "Work VPN")
		f := probeDialFailure(failure)
		named := strings.Contains(f.Reason, "，本机网卡「Work VPN」接管了默认路由") && f.Next == "关闭其他代理软件的 TUN 模式或全局 VPN 后重试"
		if named != (runtime.GOOS == "darwin") || f.Route != plain.Route || strings.Contains(plain.Reason, "接管") {
			t.Errorf("%+v: %q / %q, without a tunnel %q", failure, f.Reason, f.Next, plain.Reason)
		}
	}
	withHostTUN(t, "Work VPN")
	if f := probeDialFailure(managedproxy.DialFailure{Stage: managedproxy.DialStageResolve, Cause: "not-found"}); strings.Contains(f.Reason, "Work VPN") {
		t.Errorf("a name that does not exist was blamed on the tunnel: %q", f.Reason)
	}
}

// An SSH node that answers with another host key is named as such, ahead of
// a refused fallback address, and the key it sent stays out of the log.
func TestSSHHostKeyMismatchSurvivesFallbackAndRedaction(t *testing.T) {
	store := useDiagnosticStore(t)
	stream := managedproxy.CoreLogStream(store, t.TempDir(), "warn")
	const dial = "[TCP] dial CAGE --> site.example:443 error: ssh.example:22 connect error: "
	const key = "AAAAbcd/ECH+XXX/EOF+1234"
	for _, cause := range []string{"connection refused", "ssh: handshake failed: host key mismatch, server send: ssh-ed25519 " + key} {
		if _, err := stream.Write([]byte(dial + cause + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	since := time.Now().Add(-time.Minute)
	failure, _, onlyTimeouts := coreDialFailure(since, false, true)
	if failure.Stage != managedproxy.DialStageHandshake || failure.Cause != "host-key" || onlyTimeouts {
		t.Fatalf("missing SSH diagnosis: %+v", failure)
	}
	f := probeDialFailure(failure)
	if !errors.Is(f, ErrProxyHandshakeFailed) || ExitProbeTransient(f) || !strings.Contains(f.Error(), "host-key-algorithms") {
		t.Fatalf("unexpected SSH diagnosis: %v", f)
	}
	events, err := store.EventsSince(since, "proxy")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range events {
		if strings.Contains(e.Message, key) {
			t.Fatal("server key appeared in diagnostics")
		}
	}
	if got := diagnostics.Redact("ssh: handshake failed: host key mismatch, server send: ssh-ed25519 " + key); strings.Contains(got, key) {
		t.Fatalf("server key survived redaction: %q", got)
	}
}

// Only a single node's reset after its name resolved says so (#1573); a
// chain or an address does not.
func TestResetAfterResolvingSingleNodeDoesNotBlameDNS(t *testing.T) {
	withHostTUN(t, "")
	for _, tc := range []struct {
		domain   bool
		hop      string
		resolved bool
	}{
		{true, managedproxy.RouteHopSingle, true},
		{false, managedproxy.RouteHopSingle, false},
		{true, "", false},
		{true, managedproxy.RouteHopExit, false},
	} {
		f := probeDialFailure(managedproxy.DialFailure{Stage: managedproxy.DialStageConnect, Cause: "reset", DomainServer: tc.domain, Hop: tc.hop})
		if !errors.Is(f, ErrProxyConnectFailed) || strings.Contains(f.Reason, "域名已解析") != tc.resolved ||
			!strings.Contains(f.Reason, "连接被重置") || strings.Contains(f.Reason, "路由") {
			t.Errorf("%+v: %q / %q", tc, f.Reason, f.Next)
		}
	}
}

// #1576: a second attempt reached the exit and received a redirect.
func TestExitRedirectExplainsSameHopTimeout(t *testing.T) {
	store := useDiagnosticStore(t)
	profile := t.TempDir()
	const chain = `proxies:
  - {name: relay, server: relay.example, port: 1080}
  - {name: exit, server: exit.example, port: 443, dialer-proxy: relay}
proxy-groups: [{name: CAGE, proxies: [exit]}]`
	if err := managedproxy.Write(filepath.Join(managedproxy.Dir(profile), "config.yaml"), []byte(chain)); err != nil {
		t.Fatal(err)
	}
	stream := managedproxy.CoreLogStream(store, profile, "warn")
	const dial = "[TCP] dial CAGE --> site.example:443 error: exit.example:443 connect error: "
	for _, cause := range []string{"context deadline exceeded", "unexpected status: 302 Moved temporarily"} {
		if _, err := stream.Write([]byte(dial + cause + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	failure, _, onlyTimeouts := coreDialFailure(time.Now().Add(-time.Minute), true, true)
	if failure.Cause != "http-302" || failure.Hop != managedproxy.RouteHopExit || onlyTimeouts {
		t.Fatalf("redirect mistaken for a timeout: %+v", failure)
	}
	f := probeDialFailure(failure)
	message := diagnostics.Redact(f.Error())
	if !strings.Contains(message, "代理链出口节点") || !strings.Contains(message, "HTTP 302") ||
		strings.Contains(message, "exit.example") || ExitProbeTransient(f) {
		t.Fatal(message)
	}
}
