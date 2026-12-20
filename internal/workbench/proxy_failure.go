package workbench

import (
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// Proxy and exit failures the workbench names (notes/failure-text-audit-
// 2026-11-28.md, group 2). The exit probe and the network check build their
// own (internal/cage probe_failure.go, safety_failure.go); here are the
// node manager's: subscriptions, imports, the core, a missing node.

// proxyActionLeads name the operation of a proxy action as its button does.
// Applying a node is the job's own name, 「应用代理节点」.
var proxyActionLeads = map[string]string{
	"import":       "导入订阅",
	"import-local": "导入配置",
	"refresh":      "更新订阅",
	"edit":         "保存订阅",
	"edit-node":    "保存地址",
	"delete":       "删除订阅",
	"restart":      "重启代理核心",
	"stop":         "停止代理核心",
	// edit-node of a REALITY node: its button reads 「保存节点设置」.
	"edit-node-settings": "保存节点设置",
}

// proxyLeadAction is the action whose lead names the button a request came
// from. A REALITY node, the only kind that takes the key exchange, has
// 「保存节点设置」 whether its address changes too or not.
func (s *Server) proxyLeadAction(action string, in proxyInput) string {
	if action != "edit-node" {
		return action
	}
	if in.RealityMLKEM != "" {
		return "edit-node-settings"
	}
	if p, err := managedproxy.Load(s.profile); err == nil {
		if n, ok := p.Find(in.NodeID); ok && n.SupportsRealityMLKEM() {
			return "edit-node-settings"
		}
	}
	return action
}

// proxyActionFailure gives a failed proxy action its operation, and the
// retry tool it lacks.
func proxyActionFailure(action string, err error) error {
	if err == nil {
		return nil
	}
	retry := ""
	if action == "route" || action == "select" {
		retry = usererror.ToolReapply
	}
	if f := validationUnfinished(err, retry); f != nil {
		err = f
	}
	err = usererror.Own(knownFailure("proxy", err))
	f, ok := usererror.AsFailure(err)
	if !ok {
		return err
	}
	if lead := proxyActionLeads[action]; lead != "" && f.Lead == "" {
		f.Lead = lead + "失败"
	}
	if len(f.Tools) == 0 && (action == "route" || action == "select") {
		f.Tools = []string{usererror.ToolReapply}
	}
	return err
}

// proxyRequirementFailure: the environment needs a node that is not chosen,
// or not applied (P12). Nothing failed; the user has a step to take.
func proxyRequirementFailure(err error) *usererror.Failure {
	switch {
	case errors.Is(err, managedproxy.ErrNoNodeSelected):
		return usererror.Notice("启动环境前需要代理节点", "原因是还没有选择节点", "在网络与代理中导入订阅并选择节点", err, usererror.ToolSettingsNetwork)
	case errors.Is(err, managedproxy.ErrNodeNotApplied), err.Error() == errProxyNotApplied.Error():
		return usererror.Notice("启动环境前需要应用节点", "原因是所选节点尚未应用，或配置已变化", "重新应用节点", err, usererror.ToolReapply)
	}
	return nil
}

// subscriptionNeedsNode: a download through the selected node (via_node)
// with no node chosen or applied. Not 「启动环境前需要代理节点」: the user is
// importing or updating a source, often the one that brings the node
// (upstream 9edd7f52, #1656). The fork's default already downloads over this
// computer's network when no node is applied (subscriptionsViaNode).
func subscriptionNeedsNode(action string, err error, source string) error {
	reason := ""
	switch {
	case errors.Is(err, managedproxy.ErrNoNodeSelected):
		reason = "原因是还没有选择代理节点"
	case errors.Is(err, managedproxy.ErrNodeNotApplied), err.Error() == errProxyNotApplied.Error():
		reason = "原因是所选节点尚未应用"
	default:
		return err
	}
	lead := proxyActionLeads[action]
	if lead == "" {
		lead = "更新订阅"
	}
	var tools []string
	if source != "" {
		tools = []string{usererror.ToolRefreshHost}
	}
	return usererror.Fail(lead, reason, "通过主机网络更新", err, tools...)
}

// relayFailure: an auto 前置 (#1063) the backend refuses, or a saved one it
// can no longer use. Outside a proxy action the environment was starting.
func relayFailure(kind string, err error) *usererror.Failure {
	switch {
	case errors.Is(err, managedproxy.ErrRelaySourceReused):
		return usererror.Because("原因是两个自动前置用了同一个订阅", "给其中一个前置换订阅或改成自选节点", err, usererror.ToolSettingsNetwork)
	case errors.Is(err, managedproxy.ErrRelayPoolOverlap):
		return usererror.Because("原因是两个自动前置有相同的节点", "调整其中一个前置的范围", err, usererror.ToolSettingsNetwork)
	case errors.Is(err, managedproxy.ErrRelayTooMany):
		return usererror.Because("原因是自动前置的节点超过 300 个", "改用自选节点缩小范围", err, usererror.ToolSettingsNetwork)
	case errors.Is(err, managedproxy.ErrRelayRefreshEmptied), errors.Is(err, managedproxy.ErrRelayRefreshNoNodes):
		return usererror.Because("原因是更新后自动前置没有可用节点", "在网络与代理中调整前置后再更新", err, usererror.ToolSettingsNetwork).WithLevel(usererror.LevelWarn)
	case errors.Is(err, errSourceInUse):
		return usererror.Because("原因是当前代理链正在用这个订阅", "先换前置或出口并应用", err)
	}

	reason := ""
	switch {
	case errors.Is(err, managedproxy.ErrRelaySourceGone):
		reason = "原因是自动前置用的订阅已被删除"
	case errors.Is(err, managedproxy.ErrRelayNodeGone):
		reason = "原因是自动前置的自选节点已被移除"
	case errors.Is(err, managedproxy.ErrRelayNoNodes):
		reason = "原因是自动前置没有可用节点"
	default:
		return nil
	}
	if kind == "proxy" || kind == "proxy-update" {
		return usererror.Because(reason, "在网络与代理中重新选择前置", err, usererror.ToolSettingsNetwork)
	}
	return usererror.Notice("启动环境前需要重新选择前置", reason, "在网络与代理中重新选择前置", err, usererror.ToolSettingsNetwork)
}

// errSourceInUse: a subscription an auto 前置 or the chain uses cannot be
// deleted.
var errSourceInUse = errors.New("该来源正用于当前代理链或自动切换中转组，请先选择并应用其他路由")

// errProxyNotApplied is the start's own check that the saved node is the one
// the core runs (runtime.go).
var errProxyNotApplied = errors.New("内置代理配置未应用，请重新选择节点")

// validationUnfinished: the core's check of a configuration did not finish
// (managedproxy.ValidationUnfinishedError), returned as it is by the code
// that ran it. Every such caller (changeProxy, applyProxy, the preflight
// core) checks before it changes anything, so the configuration in use is
// kept. retry, if any, carries the operation through before 导出诊断包.
// Wrapped in text of its own, the error is left as its caller wrote it.
func validationUnfinished(err error, retry string) *usererror.Failure {
	unfinished, ok := err.(*managedproxy.ValidationUnfinishedError)
	if !ok {
		return nil
	}
	reason := "原因是代理核心 15 秒内没有完成配置校验，原配置已保留"
	if !unfinished.TimedOut {
		reason = fmt.Sprintf("原因是代理核心没有完成配置校验（退出码 %d），原配置已保留", unfinished.Code)
	}
	tools := []string{usererror.ToolDiagnostics}
	if retry != "" {
		tools = []string{retry, usererror.ToolDiagnostics}
	}
	return usererror.Because(reason, "重试", err, tools...)
}

// coreFailure: the bundled core did not come up (P6).
func coreFailure(err error) *usererror.Failure {
	switch {
	case errors.Is(err, managedproxy.ErrCoreNotReady):
		return usererror.Because("原因是代理核心 15 秒内没有就绪", "重新应用节点", err, usererror.ToolReapply, usererror.ToolLog, usererror.ToolDiagnostics)
	case errors.Is(err, managedproxy.ErrCoreExited):
		return usererror.Because("原因是代理核心启动后立即退出", "重新应用节点", err, usererror.ToolReapply, usererror.ToolLog, usererror.ToolDiagnostics)
	}
	return nil
}

var subscriptionHTTPStatus = regexp.MustCompile(`订阅服务器返回 HTTP (\d+)`)

// subscriptionFailure names why downloading a subscription failed (P11): the
// subscription went through the selected node, or the computer's own network
// (viaHost). previous is how many nodes the source still has; source is its
// ID, for the retry tools. nodeReady: a node is applied, so a download over
// this computer's network that failed on the way can be tried through it
// (a subscription the computer's network cannot reach, with the default of
// downloading over it).
func subscriptionFailure(lead string, err error, viaHost, nodeReady bool, previous int, source string) *usererror.Failure {
	return subscriptionFailureVia(lead, err, viaHost, false, nodeReady, previous, source)
}

// subscriptionFailureVia: viaRelay, the Ferry source's download through the
// relay hop (ferrySourceClient). The way there is the 前置, and this
// computer's own network is no way around it: Ferry is out of reach from
// China.
func subscriptionFailureVia(lead string, err error, viaHost, viaRelay, nodeReady bool, previous int, source string) *usererror.Failure {
	message := err.Error()
	if !strings.HasPrefix(message, "订阅下载") && !subscriptionHTTPStatus.MatchString(message) {
		// Refused redirects, private or infrastructure addresses: product
		// rules whose own message already says what to do.
		return nil
	}
	path, next, tools := "经所选节点", "通过主机网络更新", []string{usererror.ToolRefreshHost, usererror.ToolRefresh}
	if viaHost {
		path, next, tools = "经电脑本机网络", "稍后重试", []string{usererror.ToolRefresh}
	} else if viaRelay {
		path, next, tools = "经前置", "稍后重试", []string{usererror.ToolRefresh}
	}
	var reason string
	var dial *net.OpError
	var dns *net.DNSError
	var authority x509.UnknownAuthorityError
	var hostname x509.HostnameError
	var both *managedproxy.HostRouteError
	switch {
	case viaHost && errors.As(err, &both):
		// The direct download and the system proxy (often a proxy app the
		// user forgot) both failed; the direct failure says why.
		why := usererror.Reason(err)
		if why == "" {
			why = "原因未识别"
		}
		reason = fmt.Sprintf("原因是经本机系统代理 %s 和直连都下载不了订阅（直连：%s）", both.Proxy, why)
		next, tools = "检查本机代理软件后重试", []string{usererror.ToolRefresh}
	case subscriptionHTTPStatus.MatchString(message):
		code := subscriptionHTTPStatus.FindStringSubmatch(message)[1]
		reason = "原因是订阅服务器返回 HTTP " + code
		next, tools = "到服务商处重新复制订阅地址", []string{usererror.ToolSettingsNetwork, usererror.ToolRefresh}
		if code == "429" || code[0] == '5' {
			next, tools = "稍后重试", []string{usererror.ToolRefresh}
		}
	case strings.HasPrefix(message, "订阅下载中断或超过 8 MiB"):
		reason, next, tools = "原因是订阅下载中断或超过 8 MiB", "稍后重试", []string{usererror.ToolRefresh}
	case !viaHost && errors.As(err, &dial) && dial.Op == "dial":
		reason, next, tools = "原因是连不上本机代理核心", "重新应用节点", []string{usererror.ToolReapply, usererror.ToolRefreshHost}
		if viaRelay {
			tools = []string{usererror.ToolReapply} // Ferry is out of reach over this computer's network.
		}
	case errors.As(err, &dns):
		reason = "原因是" + path + "解析不了订阅服务器的域名"
	case usererror.TimedOut(err):
		reason = "原因是" + path + "连接订阅服务器超时（30 秒）"
	case errors.As(err, &authority), errors.As(err, &hostname):
		reason, next, tools = "原因是订阅服务器的证书验证未通过", "到服务商处确认订阅地址", []string{usererror.ToolSettingsNetwork}
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF), usererror.ConnReset(err):
		reason = "原因是订阅服务器中途断开了连接"
	case !viaHost && strings.Contains(causeText(err), "SOCKS5"):
		// The core answered the CONNECT with a failure: the node (the 前置,
		// for the Ferry source) could not reach the subscription server.
		// Whole sentences, as the interface translates them.
		reason = "原因是经所选节点连不上订阅服务器"
		if viaRelay {
			reason = "原因是经前置连不上订阅服务器"
		}
	default:
		why := usererror.Reason(errors.Unwrap(err))
		if why == "" {
			why = "原因未识别"
		}
		reason = fmt.Sprintf("原因是%s下载订阅失败（%s）", path, why)
	}
	if viaHost && nodeReady && slices.Equal(tools, []string{usererror.ToolRefresh}) {
		// The way there failed, not the server's answer.
		next, tools = "经所选节点更新", []string{usererror.ToolRefreshNode, usererror.ToolRefresh}
	}
	if previous > 0 {
		reason += fmt.Sprintf("，仍在用上次的 %d 个节点", previous)
	}
	f := usererror.Fail(lead, reason, next, err, tools...).WithLevel(usererror.LevelWarn)
	f.Target = source
	return f
}

// causeText is the text behind a download error's fixed message.
func causeText(err error) string {
	if cause := errors.Unwrap(err); cause != nil {
		return cause.Error()
	}
	return ""
}

var noImportableNodes = regexp.MustCompile(`^没有可导入的节点，已跳过 (\d+) 个；`)

// importFailure: no node of the content could be imported (P13).
// routeRemovedFailure: an update without a node of the applied route
// (#1136). The old configuration stays; the update tool asks to disconnect
// (proxy-route-removed). An auto 前置 left without nodes is relayFailure's.
func routeRemovedFailure(action string, err error, source string) *usererror.Failure {
	var removed *managedproxy.RouteRemovedError
	if !errors.As(err, &removed) || removed.Err != nil {
		return nil
	}
	lead := proxyActionLeads[action]
	if lead == "" {
		lead = "更新订阅"
	}
	reason := "原因是更新后的订阅里没有所选节点"
	if removed.Skipped != "" {
		reason = fmt.Sprintf("原因是更新后的订阅跳过了所选节点（%s）", removed.Skipped)
	}
	next, tools := "更新订阅并确认断网，或先换节点", []string{usererror.ToolRefresh, usererror.ToolSettingsNetwork}
	if action == "import-local" {
		// A configuration read from this computer: it is confirmed from the
		// same import, never by downloading (a refresh has no new content).
		reason = "原因是新配置里没有所选节点"
		if removed.Skipped != "" {
			reason = fmt.Sprintf("原因是新配置跳过了所选节点（%s）", removed.Skipped)
		}
		next, tools = "重新导入并确认断网，或先换节点", []string{usererror.ToolSettingsNetwork}
	}
	f := usererror.Fail(lead, reason, next, err, tools...).WithLevel(usererror.LevelWarn)
	f.Subject = removed.Node
	f.Target = source
	return f
}

// localImportConfirmExpired: 「断开并导入」 confirmed an import of this
// computer's configuration that no longer holds: the source it replaces,
// or the applied route, changed since, or another change came first.
// Nothing was imported and the network was not closed.
func localImportConfirmExpired() error {
	return usererror.Fail("导入配置", "原因是这次导入的确认已过期，网络和原配置都没有改动", "重新点「导入此配置」", nil)
}

func importFailure(action string, err error) *usererror.Failure {
	lead := proxyActionLeads[action]
	if lead == "" {
		lead = "导入订阅"
	}
	// A failure the parser already named (native outbounds JSON) gets its
	// step before the source records it.
	if f, ok := usererror.AsFailure(err); ok {
		if f.Lead == "" {
			f.Lead = usererror.LeadOf(lead)
		}
		return f
	}
	m := noImportableNodes.FindStringSubmatch(err.Error())
	if m == nil {
		return nil
	}
	reason := "原因是 " + m[1] + " 个节点都没能导入"
	next := "核对节点配置后重新导入"
	n, _ := strconv.Atoi(m[1])
	switch text := err.Error(); {
	case n > 0 && strings.Count(text, "分享链接的协议暂不支持") >= n:
		reason += "（分享链接的协议不支持）"
		next = "改用 Clash/Mihomo YAML 导入"
	case n > 0 && strings.Count(text, "MASQUE 分享链接缺少 ECDSA 密钥")+strings.Count(text, "MASQUE 协议，无法导入") >= n:
		// The bundled core cannot run MASQUE from a share link or YAML
		// without its keys: another file of the same nodes will not help.
		reason += "（MASQUE 协议不支持）"
		next = "改用其他协议的节点"
	}
	return usererror.Fail(lead, reason, next, err).WithLevel(usererror.LevelWarn)
}
