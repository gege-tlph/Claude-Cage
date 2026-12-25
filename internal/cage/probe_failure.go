package cage

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// The exit probe's failures in three lines (notes/failure-text-audit-
// 2026-11-28.md, group 2, P1–P5). The probe does not know which operation ran
// it, so the lead is left to the caller (usererror.Because), and the node is
// usererror.SelectedNode until the workbench names it.

// probeTally is how many services failed, and the way most of them failed.
func probeTally(failures []probeFailure) (n int, how string) {
	count := map[string]int{}
	for _, failure := range failures {
		if failure.service == "" {
			continue
		}
		n++
		count[failure.reason]++
		if count[failure.reason] > count[how] {
			how = failure.reason
		}
	}
	return n, how
}

func probeWait() int { return int(exitProbeRequestTimeout / time.Second) }

// P1: neither the echo services nor the connectivity check answered.
func probeUnreachable(failures []probeFailure, cause error) *usererror.Failure {
	n, how := probeTally(failures)
	return usererror.Because(fmt.Sprintf("原因是经所选节点连不上任何检测地址（%d 个出口检测服务和连通性检查都失败：%s）", n, how),
		"换一个节点", cause, usererror.ToolSettingsNetwork, usererror.ToolReapply, usererror.ToolDiagnostics).OnRoute()
}

// P2: every service failed in the TLS handshake, the node being reachable.
func probeTLS(failures []probeFailure, timedOut bool, cause error) *usererror.Failure {
	n, _ := probeTally(failures)
	reason := fmt.Sprintf("原因是经所选节点与 %d 个出口检测服务的 TLS 握手都超时（每个 %d 秒）", n, probeWait())
	next := "开启「TLS ClientHello 分段传输兼容模式」后重试"
	if !timedOut {
		reason = fmt.Sprintf("原因是经所选节点与出口检测服务的 TLS 握手都中断（%d 个都在握手时断开）", n)
		// An exit that reaches only IPv6 is cut off the same way (#1146).
		next = "开启「TLS ClientHello 分段传输兼容模式」后重试，或确认节点有 IPv4 出口"
	}
	return usererror.Because(reason, next, cause,
		usererror.ToolSplitRetry, usererror.ToolSettingsNetwork, usererror.ToolDiagnostics)
}

// Windows refused the core's own connection to the node through the bound
// interface (WSAEADDRNOTAVAIL, 10049; #1106): no request left this computer,
// so neither DNS endpoints nor TLS settings are at fault.
func probeInterfaceRefused(cause error) *usererror.Failure {
	return usererror.Because("原因是 Windows 拒绝了代理核心经本机网卡连接节点（错误 10049），请求没有发出本机",
		"重新应用节点，或重新连接当前网络后重试", cause, usererror.ToolReapply, usererror.ToolDiagnostics)
}

// P3: the node reaches the internet, but no echo service answers through it.
func probeBlocked(failures []probeFailure, cause error) *usererror.Failure {
	n, _ := probeTally(failures)
	return usererror.Because(fmt.Sprintf("原因是所选节点能上网，但 %d 个出口检测服务都没有响应（每个 %d 秒）", n, probeWait()),
		"换一个节点", cause, usererror.ToolSettingsNetwork, usererror.ToolReapply).OnRoute()
}

// P4: the node answered the proxy request with a web page.
func probeSchemeMismatch(failures []probeFailure, cause error) *usererror.Failure {
	n, _ := probeTally(failures)
	return usererror.Because(fmt.Sprintf("原因是所选节点返回了网页而不是代理数据（%d 个出口检测服务都收到明文 HTTP）", n),
		"核对节点的密码、协议和端口后重新导入", cause, usererror.ToolSettingsNetwork, usererror.ToolDiagnostics)
}

// P5: the proxy step failed for every service: the local core could not be
// reached, or it refused the CONNECT because the node could not.
func probeCoreUnreachable(failures []probeFailure, cause error) *usererror.Failure {
	n, how := probeTally(failures)
	if strings.HasPrefix(how, "代理拒绝 CONNECT 请求") {
		return usererror.Because(fmt.Sprintf("原因是代理核心没能经所选节点建立连接（%d 个出口检测服务都失败：%s）", n, strings.TrimSuffix(how, "；请求不会改为直连")),
			"换一个节点", cause, usererror.ToolSettingsNetwork, usererror.ToolReapply, usererror.ToolDiagnostics).OnRoute()
	}
	return usererror.Because("原因是连不上本机代理核心", "重新应用节点", cause,
		usererror.ToolReapply, usererror.ToolLog, usererror.ToolDiagnostics)
}

// probeTimedOut: every service timed out, and whether the node reaches the
// internet could not be told.
func probeTimedOut(failures []probeFailure, cause error) *usererror.Failure {
	n, _ := probeTally(failures)
	return usererror.Because(fmt.Sprintf("原因是经所选节点访问 %d 个出口检测服务都超时（每个 %d 秒）", n, probeWait()),
		"换一个节点", cause, usererror.ToolSettingsNetwork, usererror.ToolReapply, usererror.ToolDiagnostics).OnRoute()
}

// probeMixed: no service returned an exit; one way of failing is named in
// the parentheses, several are listed.
func probeMixed(failures []probeFailure, cause error) *usererror.Failure {
	n, how := probeTally(failures)
	detail := summarizeProbeFailures(failures)
	if count := map[string]bool{}; true {
		for _, failure := range failures {
			if failure.service != "" {
				count[failure.reason] = true
			}
		}
		if len(count) == 1 {
			detail = how
		}
	}
	return usererror.Because(fmt.Sprintf("原因是 %d 个出口检测服务都没有返回出口（%s）", n, detail),
		"换一个节点", cause, usererror.ToolSettingsNetwork, usererror.ToolReapply, usererror.ToolDiagnostics).OnRoute()
}

// probeNode names the node a failure belongs to: the hop of the applied
// route when the core's records agree on one, else any node.
func probeNode(hop string) string {
	switch hop {
	case managedproxy.RouteHopSingle:
		return "所选节点"
	case managedproxy.RouteHopRelay:
		return "代理链前置节点"
	case managedproxy.RouteHopExit:
		return "代理链出口节点"
	}
	return "代理节点"
}

// P6: the core logged a failed REALITY handshake with a node while the probe
// ran (#809). The tunnel never came up, so the services' timeouts follow from
// it and ClientHello splitting would not help. The hop is named only when the
// probe went through the applied route and the core's records agree.
func probeReality(hop string, cause error) *usererror.Failure {
	// A provider may change REALITY parameters (fingerprint, hybrid
	// key exchange) while an earlier import keeps the old ones: updating the
	// subscription fixed exactly that (upstream issue #1594). The hybrid key
	// exchange (support-x25519mlkem768) must match what the server requires.
	next := "更新订阅，或核对节点的 public-key、short-id、servername 和服务端要求的 support-x25519mlkem768 后重新导入"
	if hop == managedproxy.RouteHopExit {
		// A 前置 that sniffs SNI forwards the exit's REALITY handshake to the
		// real site its servername names (upstream d9a84111).
		next = "更新订阅，或核对节点的 public-key、short-id、servername 和服务端要求的 support-x25519mlkem768 后重新导入，或换一个不做 SNI 嗅探的前置"
	}
	return usererror.Because(fmt.Sprintf("原因是%s的 REALITY 认证没有通过（代理核心日志：REALITY authentication failed）", probeNode(hop)),
		next, cause,
		usererror.ToolSettingsNetwork, usererror.ToolDiagnostics).OnRoute()
}

// ProxyDialFailureSince is why the managed proxy core could not reach the
// node since a check began, as the network check words it, or nil when the
// core logged no failed dial: a check that goes only through the proxy (the
// Debian mirror measurement) tells the node apart from its targets this way.
func ProxyDialFailureSince(since time.Time) *usererror.Failure {
	failure, logged, _ := coreDialFailure(since, false, true)
	if !logged || failure.Stage == "" {
		return nil
	}
	return probeDialFailure(failure)
}

// probeDialFailure: the core logged at which step it could not reach a node
// (upstream #1189): leaving through the bound interface, resolving the node,
// reaching its port, or being accepted by it. Each step has its own check;
// none is helped by what a failed handshake with the target site suggests.
// hostTUNAdapter is a variable for tests.
var hostTUNAdapter = managedproxy.HostTUNAdapter

// macTUNAdapter is hostTUNAdapter on a Mac and "" elsewhere. There it names
// only a tunnel that stops what leaves through the card, and such a one stops
// the lookup of the node, or leaves no route to it, before a connection can
// time out.
func macTUNAdapter() string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	return hostTUNAdapter()
}

func tunnelFailure(reason string, step error) *usererror.Failure {
	return usererror.Because(reason, "关闭其他代理软件的 TUN 模式或全局 VPN 后重试", step,
		usererror.ToolSettingsNetwork, usererror.ToolReapply, usererror.ToolDiagnostics)
}

func probeDialFailure(failure managedproxy.DialFailure) *usererror.Failure {
	node := probeNode(failure.Hop)
	switch failure.Stage {
	case managedproxy.DialStageBind:
		// This computer's side: another node or DNS endpoint would not help.
		switch failure.Cause {
		case "interface-missing":
			return usererror.Because("原因是代理核心绑定的本机网卡已不存在，连接没有发出本机", "确认本机网络已连接后重新检测",
				ErrProxyBindFailed, usererror.ToolRecheck, usererror.ToolDiagnostics)
		case "address-unavailable":
			return usererror.Because("原因是系统拒绝从代理核心绑定的本机网卡发出连接（地址不可用，Windows 错误 10049），请求没有发出本机",
				"关闭其他代理软件的 TUN 模式，或重新连接当前网络后重试", errors.Join(ErrProxyBindFailed, ErrInterfaceDialRefused),
				usererror.ToolReapply, usererror.ToolDiagnostics)
		}
		return usererror.Because("原因是系统不允许代理核心经本机网卡发出连接", "检查安全软件或防火墙是否拦截了代理核心",
			ErrProxyBindFailed, usererror.ToolDiagnostics)
	case managedproxy.DialStageResolve:
		if failure.Cause == "not-found" {
			return usererror.Because(fmt.Sprintf("原因是%s的域名没有解析到地址", node), "更新订阅，或核对节点的服务器域名",
				ErrProxyResolveFailed, usererror.ToolSettingsNetwork, usererror.ToolDiagnostics).OnRoute()
		}
		if adapter := macTUNAdapter(); adapter != "" {
			return tunnelFailure(fmt.Sprintf("原因是解析%s域名的 DNS 都没有应答，本机网卡「%s」接管了默认路由", node, adapter), ErrProxyResolveFailed)
		}
		return usererror.Because(fmt.Sprintf("原因是解析%s域名的 DNS 都没有应答", node), "确认本机网络已连接并核对节点 DNS；本机能访问这些 DNS 时，检查 VPN 或内容过滤器是否拦截了绑定物理网卡的连接",
			ErrProxyResolveFailed, usererror.ToolSettingsNetwork, usererror.ToolDiagnostics)
	case managedproxy.DialStageConnect:
		reason, next := fmt.Sprintf("原因是连接%s超时（端口没有应答）", node), "检查本机网络，或换一个节点"
		switch failure.Cause {
		case "refused":
			reason, next = fmt.Sprintf("原因是%s拒绝了连接（端口没有开放）", node), "更新订阅，或换一个节点"
		case "unreachable":
			reason, next = fmt.Sprintf("原因是本机网络没有到%s的路由", node), "确认本机网络已连接，或换一个节点"
			if adapter := macTUNAdapter(); adapter != "" {
				return tunnelFailure(fmt.Sprintf("原因是本机网络没有到%s的路由，本机网卡「%s」接管了默认路由", node, adapter), ErrProxyConnectFailed).OnRoute()
			}
		case "reset":
			reason, next = fmt.Sprintf("原因是到%s的连接被重置", node), "稍后重试，或换一个节点"
			// Only a single node's reset is known to follow the lookup: on a
			// chain the core may not say which hop it read from.
			if failure.DomainServer && failure.Hop == managedproxy.RouteHopSingle {
				reason = fmt.Sprintf("原因是%s的域名已解析，随后连接被重置", node)
				next = "稍后重试；其他客户端能用同一节点时，核对两边节点 DNS 解析到的地址是否一致，或向服务商确认节点地址"
			}
		case "timeout":
			// Another app's TUN mode or a full-tunnel VPN takes the default
			// route, and TCP nodes time out through the physical adapter the
			// core binds (#614). Naming the adapter tells which app it is.
			// This computer's routing comes before the node's address below:
			// another DoH would not help.
			if adapter := hostTUNAdapter(); adapter != "" {
				return tunnelFailure(fmt.Sprintf("原因是连接%s超时（端口没有应答），本机网卡「%s」接管了默认路由", node, adapter), ErrProxyConnectFailed).OnRoute()
			}
		}
		// The core dials an address only after the name resolved: the address
		// it was given is what this computer cannot reach (upstream 5f5442ed, #1220).
		if failure.DomainServer && failure.Cause == "timeout" {
			reason = fmt.Sprintf("原因是%s的域名已解析，但连接解析到的地址超时", node)
		} else if failure.DomainServer && failure.Cause == "unreachable" {
			reason = fmt.Sprintf("原因是%s的域名已解析，但本机网络没有到解析地址的路由", node)
		}
		if failure.DomainServer && (failure.Cause == "timeout" || failure.Cause == "unreachable") {
			next = "在网络与代理的「节点域名解析」里换一个 DoH，或向服务商确认节点地址"
		}
		return usererror.Because(reason, next, ErrProxyConnectFailed,
			usererror.ToolSettingsNetwork, usererror.ToolReapply, usererror.ToolDiagnostics).OnRoute()
	}
	reason, next := fmt.Sprintf("原因是与%s的 TLS 握手失败", node), "核对节点的 servername、alpn 和 client-fingerprint 后重新导入"
	switch failure.Cause {
	case "reality":
		return probeReality(failure.Hop, errors.Join(ErrProxyHandshakeFailed, ErrRealityAuthFailed))
	case "ech":
		reason, next = fmt.Sprintf("原因是%s的 ECH 配置不可用或被服务端拒绝", node), "向服务商要有效的 ECH 配置后重新导入，或关闭节点的 ech-opts"
	case "http-302":
		reason, next = fmt.Sprintf("原因是与%s握手时收到 HTTP 302 重定向", node), "核对节点的协议和端口；代理链向服务商确认出口节点是否允许从前置节点连入"
	case "host-key":
		reason, next = fmt.Sprintf("原因是%s的 SSH 主机密钥校验没有通过，或主机密钥算法不匹配", node), "经可信渠道向服务商核对公钥，再检查节点的 host-key 和 host-key-algorithms"
	case "certificate":
		reason, next = fmt.Sprintf("原因是%s的证书没有通过验证", node), "核对节点的 servername 和证书设置后重新导入"
	case "not-tls":
		reason, next = fmt.Sprintf("原因是%s的端口没有按 TLS 应答", node), "核对节点的端口、协议和 tls 设置后重新导入"
	case "rejected", managedproxy.DialCauseProxyAuth:
		reason, next = fmt.Sprintf("原因是%s拒绝了认证（密码、UUID 或用户名不对）", node), "更新订阅，或核对节点的密码后重新导入"
	case managedproxy.DialCauseProxyLimit:
		reason, next = fmt.Sprintf("原因是%s限制了连接请求（HTTP 429）", node), "稍后重试，或向服务商核对连接数上限"
	case managedproxy.DialCauseProxyDenied:
		reason, next = fmt.Sprintf("原因是%s拒绝了连接请求（HTTP 403）", node), "向服务商核对 IP 白名单（填本机的公网 IP）和套餐，或换一个节点"
		if failure.Hop == managedproxy.RouteHopExit {
			// The exit sees the front node's address, not this computer's.
			next = "向服务商核对 IP 白名单（填前置节点的出口 IP）和套餐，或换一个节点"
		}
	case "timeout":
		reason, next = fmt.Sprintf("原因是已向%s发出握手，但没有等到应答", node), "UDP 节点确认端口放行 UDP，或换一个节点"
	case "session-closed":
		// The core names no hop here: a rejected password and a relay that
		// cannot reach the next hop read the same.
		reason, next = "原因是创建代理会话时连接已关闭", "检查节点是否可用；代理链分别测试前置节点和出口节点，并确认前置节点能连到出口节点的地址和端口"
	case "closed":
		reason, next = fmt.Sprintf("原因是%s在握手完成前关闭了连接", node), "核对节点的协议、传输方式和密码后重新导入"
	}
	return usererror.Because(reason, next, ErrProxyHandshakeFailed,
		usererror.ToolSettingsNetwork, usererror.ToolDiagnostics).OnRoute()
}

// probeNotForwarded: nothing reached the services nor the plain connectivity
// address, and the core, which logs every node it cannot reach, logged none:
// the node took the connection and closed it, as servers do for a wrong
// password or UUID (upstream #1189), or the exit reaches no IPv4 (#1146).
func probeNotForwarded(cause error) *usererror.Failure {
	return usererror.Because("原因是节点接受了连接，却没有转发数据",
		"更新订阅，或核对节点的密码、UUID 和 REALITY 参数（client-fingerprint、public-key、short-id），或向服务商确认节点有 IPv4 出口", cause,
		usererror.ToolSettingsNetwork, usererror.ToolReapply, usererror.ToolDiagnostics).OnRoute()
}

// splitAlreadyOn: with ClientHello splitting on already, a TLS failure is
// the node's, so the suggestion is another node.
func splitAlreadyOn(err error) error {
	f, ok := usererror.AsFailure(err)
	if !ok || len(f.Tools) == 0 || f.Tools[0] != usererror.ToolSplitRetry {
		return err
	}
	f.Next, f.Tools, f.Route = "换一个节点", []string{usererror.ToolSettingsNetwork, usererror.ToolReapply}, true
	return err
}

// shortProbeReason keeps a service's failure to its cause: the operation and
// the advice an inner usererror added go.
func shortProbeReason(text string) string {
	text = strings.TrimRight(text, "。；;")
	if _, rest, ok := strings.Cut(text, "失败："); ok && !strings.Contains(rest, "失败：") {
		text = rest
	}
	if before, _, ok := strings.Cut(text, "。"); ok {
		text = before
	}
	return text
}
