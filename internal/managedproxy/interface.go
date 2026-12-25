package managedproxy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"go.yaml.in/yaml/v3"
)

var (
	runDarwinNetworksetup = func(ctx context.Context) ([]byte, error) {
		return exec.CommandContext(ctx, "/usr/sbin/networksetup", "-listallhardwareports").Output()
	}
	runDarwinRoute = func(ctx context.Context) ([]byte, error) {
		return exec.CommandContext(ctx, "/sbin/route", "-n", "get", "default").Output()
	}
	runDarwinScutilNWI = func(ctx context.Context) ([]byte, error) {
		return exec.CommandContext(ctx, "/usr/sbin/scutil", "--nwi").Output()
	}
	listNetInterfaces = net.Interfaces
	netInterfaceAddrs = func(iface net.Interface) ([]net.Addr, error) {
		return iface.Addrs()
	}
)

// netHostInterfaces lists this machine's interfaces, and addrs reads the
// addresses of one of them.
func netHostInterfaces() (interfaces []net.Interface, addrs func(net.Interface) ([]net.Addr, error), err error) {
	interfaces, err = listNetInterfaces()
	return interfaces, netInterfaceAddrs, err
}

// PhysicalInterface uses the system's preferred reachable IPv4 hardware port.
// A route through utun is not a physical uplink, even when it is the default.
//
// A card chosen by hand in the network settings (SetOutboundInterface) is
// the only one used then: when it is missing, not connected or without
// IPv4, this fails rather than falling back to another card (D31).
func PhysicalInterface(ctx context.Context) (string, error) {
	return PhysicalInterfaceFor(ctx, OutboundInterface())
}

// PhysicalInterfaceFor is PhysicalInterface for the card setting outbound
// (empty: automatic) in place of the one in use, as a settings draft that
// has not been saved names it.
func PhysicalInterfaceFor(ctx context.Context, outbound string) (string, error) {
	if name := strings.TrimSpace(outbound); name != "" {
		return manualInterface(ctx, name)
	}
	if runtime.GOOS == "windows" {
		return windowsPhysicalInterface(ctx)
	}
	if runtime.GOOS == "linux" {
		return linuxPhysicalInterface(ctx)
	}
	if runtime.GOOS != "darwin" {
		return "", errors.New("物理网卡识别当前支持 macOS")
	}
	return darwinPhysicalInterface(ctx)
}

func darwinPhysicalInterface(ctx context.Context) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	hardware, err := runDarwinNetworksetup(ctx)
	if err != nil {
		return "", errors.New("无法读取物理网卡，请检查主机网络后重试")
	}
	route, _ := runDarwinRoute(ctx)
	nwi, err := runDarwinScutilNWI(ctx)
	if err != nil {
		return "", errors.New("无法读取系统网络状态，请检查主机网络或重启 Cage lite 后重试")
	}
	usable := map[string]bool{}
	interfaces, err := listNetInterfaces()
	if err != nil {
		return "", err
	}
	for _, iface := range interfaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, _ := iface.Addrs()
		for _, address := range addresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err == nil && ip.To4() != nil && !ip.IsLinkLocalUnicast() && !ip.IsUnspecified() {
				usable[iface.Name] = true
			}
		}
	}
	return selectPhysicalInterface(string(route), string(hardware), string(nwi), usable)
}

// macOS also exposes packet tunnels, bridges, VM links, AWDL and other
// service interfaces through network tools. They can carry an IPv4 address,
// but they are not a physical uplink and must not become the proxy's binding.
var macVirtualInterface = regexp.MustCompile(`(?i)^(?:utun|bridge|vmen|vmenet|vmnet|tap|lima|awdl|llw|p2p|gif|stf|anpi|ap)[0-9]+$`)

func isVirtualMACInterface(name string) bool {
	return macVirtualInterface.MatchString(name)
}

func selectPhysicalInterface(route, hardware, nwi string, usable map[string]bool) (string, error) {
	if strings.TrimSpace(nwi) == "" {
		return "", errors.New("无法读取系统网络状态，请检查主机网络或重启 Cage lite 后重试")
	}
	candidates := map[string]*uplink{}
	for _, line := range strings.Split(hardware, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "Device:" {
			candidates[fields[1]] = &uplink{Name: fields[1], Physical: !isVirtualMACInterface(fields[1]), IPv4: usable[fields[1]]}
		}
	}
	// scutil lists interfaces in network priority order. Only its reachable
	// IPv4 section is relevant to the proxy's IPv4 infrastructure transport.
	inIPv4, listed := false, ""
	position := uint64(0)
	for _, line := range strings.Split(nwi, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "IPv4 network interface information") {
			inIPv4 = true
		} else if strings.HasPrefix(line, "IPv6 network interface information") {
			break
		}
		if !inIPv4 {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 3 && fields[1] == ":" && fields[2] == "flags" {
			listed = fields[0]
		}
		if c := candidates[listed]; c != nil && !c.Routed && strings.HasPrefix(line, "reach") && strings.Contains(line, "(Reachable)") {
			position++
			c.Routed, c.Metric = true, position
		}
	}
	// The interface of the default route comes before the priority order.
	for _, line := range strings.Split(route, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == "interface:" {
			if c := candidates[fields[1]]; c != nil {
				c.Metric = 0
			}
		}
	}
	if name, ok := bestUplink(candidates); ok {
		return name, nil
	}
	return "", usererror.Because("原因是找不到可用的物理 IPv4 网卡", "连接网络后重试", nil)
}

// BindInterface is BindInterfaceFor with no account route in use.
func BindInterface(data []byte, name string) ([]byte, error) {
	return BindInterfaceFor(context.Background(), data, name, NodeScope{})
}

// BindInterfaceFor changes only the core's host transport. MATCH routing and
// proxy credentials remain intact; this does not create a guest direct route.
// Direct proxy nodes whose servers (literal IP or resolved hostname; for a
// WireGuard node every peer, upstream #1745) are all routed via the same
// Tailscale or directly attached private subnet on another host interface
// get a per-node interface-name so they follow the host's route to that node
// while DNS and public proxy nodes remain pinned to the physical uplink.
// Hostnames are resolved only for the nodes in use (nodesInUse: the route,
// and scope, Store.NodeScope), within serverDNSRoundBudget and until ctx
// ends; a node left unresolved keeps its last result, or the physical uplink
// without one.
func BindInterfaceFor(ctx context.Context, data []byte, name string, scope NodeScope) ([]byte, error) {
	if name == "" {
		return nil, errors.New("缺少物理网卡，不能启动代理")
	}
	var config map[string]any
	if err := yaml.Unmarshal(data, &config); err != nil || config == nil {
		return nil, errors.New("代理运行配置无效")
	}
	config["interface-name"] = name
	ctx, cancel := context.WithTimeout(ctx, serverDNSRoundBudget)
	defer cancel()
	// Older imports may carry a node-level binding, which overrides the global.
	// This pass writes the runtime copy of every node, so nodes imported by
	// earlier versions also get their SSH host key algorithms here.
	var resolver *nodeInterfaceResolver
	dnsConfig := extractNodeDNSConfigFromMap(config)
	inUse := runtimeNodesInUse(config, scope)
	route := func(node map[string]any, servers []string, dialerProxy string) string {
		if !resolvedNode(inUse, node, servers) {
			return ""
		}
		routed, _ := resolveNodeServersInterface(ctx, servers, dialerProxy, name, dnsConfig, &resolver, true)
		return routed
	}
	if nodes, ok := config["proxies"].([]any); ok {
		directServers := make([]string, 0, len(nodes))
		for _, item := range nodes {
			if node, ok := item.(map[string]any); ok {
				dialerProxy, _ := node["dialer-proxy"].(string)
				if strings.TrimSpace(dialerProxy) == "" {
					if servers := nodeServers(node); resolvedNode(inUse, node, servers) {
						directServers = append(directServers, servers...)
					}
				}
			}
		}
		prefetchNodeHosts(ctx, directServers, name, dnsConfig, &resolver, true)
		for _, item := range nodes {
			if node, ok := item.(map[string]any); ok {
				servers := nodeServers(node)
				dialerProxy, _ := node["dialer-proxy"].(string)
				// The runtime keeps a local address only for an allowed relay,
				// which dials the loopback interface instead of the uplink.
				if dialerProxy == "" && slices.Equal(servers, []string{localRelayHost}) {
					node["interface-name"] = loopbackInterface()
				} else if routed := route(node, servers, dialerProxy); routed != "" {
					node["interface-name"] = routed
				} else if _, bound := node["interface-name"]; bound {
					node["interface-name"] = name
				}
				pinSSHHostKeyAlgorithms(node)
			}
		}
	}
	return yaml.Marshal(config)
}

// resolvedNode: the node's route is looked up. A literal address needs no
// DNS; a hostname is resolved only for a node in use. A node not in use with
// a hostname among its servers (nodeServers) is not looked up at all.
func resolvedNode(inUse map[string]bool, node map[string]any, servers []string) bool {
	name, _ := node["name"].(string)
	return inUse[name] || !slices.ContainsFunc(servers, domainServer)
}

// resolveNodeServersInterface is resolveNodeInterface for every server a node
// dials: the peers of a WireGuard node share its one interface-name. The
// physical uplink is overridden only when all of them route to the same
// interface: one private peer must never move a public peer onto a virtual
// interface. inconclusive is true when the others agree and some lookup did
// not answer.
func resolveNodeServersInterface(ctx context.Context, servers []string, dialerProxy, physical string, dnsConfig nodeDNSConfig, resolver **nodeInterfaceResolver, retryFailed bool) (routed string, inconclusive bool) {
	chosen := ""
	for _, server := range servers {
		iface, unknown := resolveNodeInterface(ctx, server, dialerProxy, physical, dnsConfig, resolver, retryFailed)
		if unknown {
			inconclusive = true
			continue
		}
		if iface == "" || (chosen != "" && chosen != iface) {
			return "", false
		}
		chosen = iface
	}
	if inconclusive {
		return "", true
	}
	return chosen, false
}

func BoundInterface(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	var config struct {
		Interface string           `yaml:"interface-name"`
		Proxies   []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return "", err
	}
	// In relay mode (#777) the core binds no interface itself: the relay
	// does, and its record names the interface.
	bindRelay, err := runtimeBindRelay(path, config.Proxies)
	if err != nil {
		return "", err
	}
	local := newLocalServers()
	relays := relaysBeside(path)
	for _, proxy := range config.Proxies {
		if name, _ := proxy["name"].(string); bindRelay != nil && name == BindRelayName {
			continue
		}
		top, _ := proxy["server"].(string)
		if local.containsNode(top, nodeServers(proxy)) && !relays.relay(proxy, "interface-name") {
			return "", ErrLocalProxyNode
		}
	}
	if bindRelay != nil {
		if config.Interface != "" {
			return "", &coreError{stage: "readiness.bind-relay"}
		}
		return bindRelay.Interface, nil
	}
	return config.Interface, nil
}

// BindingMatches is BindingMatchesFor with the account routes the last apply
// saved beside path (Store.AccountRoutes).
func BindingMatches(path, physical string) bool {
	return BindingMatchesFor(context.Background(), path, physical, NodeScope{AccountRoutes: accountRoutesBeside(path)})
}

// BindingMatchesFor reports whether the runtime config at path matches both
// the expected physical uplink and any per-node host route interfaces (such
// as Tailscale or directly attached private subnets) for direct proxy nodes.
// Like BindInterfaceFor, it resolves hostnames only for the nodes in use
// (the route, and scope), within serverDNSRoundBudget and until ctx ends; a
// node of a domain not in use keeps any binding.
func BindingMatchesFor(ctx context.Context, path, physical string, scope NodeScope) bool {
	if physical == "" {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var config struct {
		Interface string `yaml:"interface-name"`
		IPv6      bool   `yaml:"ipv6"`
		DNS       struct {
			DefaultNameserver           []string            `yaml:"default-nameserver"`
			ProxyServerNameserver       []string            `yaml:"proxy-server-nameserver"`
			ProxyServerNameserverPolicy map[string][]string `yaml:"proxy-server-nameserver-policy"`
		} `yaml:"dns"`
		Proxies []map[string]any `yaml:"proxies"`
		Groups  []map[string]any `yaml:"proxy-groups"`
		Rules   []any            `yaml:"rules"`
	}
	if err := yaml.Unmarshal(data, &config); err != nil {
		return false
	}
	// Relay mode (#777): the relay binds physical for the core. The mode
	// itself must be the one the verdict asks for, so a change restarts.
	bindRelay, err := runtimeBindRelay(path, config.Proxies)
	if err != nil || (bindRelay != nil) != bindRelayWanted(filepath.Dir(filepath.Dir(path)), physical) {
		return false
	}
	if bindRelay != nil {
		if config.Interface != "" || bindRelay.Interface != physical {
			return false
		}
		config.Interface = physical
	}
	if config.Interface != physical {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, serverDNSRoundBudget)
	defer cancel()
	inUse := nodesInUse(config.Proxies, config.Groups, anyToStringSlice(config.Rules), scope)
	local := newLocalServers()
	relays := relaysBeside(path)
	directServers := make([]string, 0, len(config.Proxies))
	if bindRelay != nil {
		// Read relay-mode nodes as the default mode writes them: dialed
		// directly on the physical uplink.
		kept := config.Proxies[:0]
		for _, proxy := range config.Proxies {
			if name, _ := proxy["name"].(string); name == BindRelayName {
				continue
			}
			if dialer, _ := proxy["dialer-proxy"].(string); dialer == BindRelayName {
				delete(proxy, "dialer-proxy")
				proxy["interface-name"] = physical
			}
			kept = append(kept, proxy)
		}
		config.Proxies = kept
	}
	for _, proxy := range config.Proxies {
		top, _ := proxy["server"].(string)
		servers := nodeServers(proxy)
		if dialerProxy, ok := routeString(proxy, "dialer-proxy"); ok && strings.TrimSpace(dialerProxy) == "" && !local.containsNode(top, servers) && resolvedNode(inUse, proxy, servers) {
			directServers = append(directServers, servers...)
		}
	}
	var resolver *nodeInterfaceResolver
	dnsConfig := newNodeDNSConfig(
		config.IPv6,
		config.DNS.ProxyServerNameserver,
		config.DNS.DefaultNameserver,
		config.DNS.ProxyServerNameserverPolicy,
	)
	prefetchNodeHosts(ctx, directServers, physical, dnsConfig, &resolver, false)
	for _, proxy := range config.Proxies {
		top, _ := proxy["server"].(string)
		servers := nodeServers(proxy)
		dialerProxy, dialerOK := routeString(proxy, "dialer-proxy")
		have, haveOK := routeString(proxy, "interface-name")
		// A malformed route field never matches (upstream #1090).
		if !dialerOK || !haveOK {
			return false
		}
		if local.containsNode(top, servers) {
			if !relays.relay(proxy, "interface-name") || have != loopbackInterface() {
				return false
			}
			continue
		}
		if !resolvedNode(inUse, proxy, servers) {
			// Not dialed now: whatever it is bound to does not matter until
			// it is in use, when it is resolved and compared again.
			continue
		}
		want, inconclusive := resolveNodeServersInterface(ctx, servers, dialerProxy, physical, dnsConfig, &resolver, false)
		if have == physical {
			have = ""
		}
		if inconclusive {
			// Preserve an existing binding across transient DNS failures as long
			// as any non-physical bound interface is still an active candidate.
			if have != "" && (resolver == nil || !resolver.hasActiveCandidateInterface(have, physical)) {
				return false
			}
			continue
		}
		if have != want {
			return false
		}
	}
	return true
}

// InterfaceAvailable reports whether the named host interface currently exists,
// is up and running (carrier active), is not loopback, and holds at least one
// routable IPv4 address. It uses in-process OS calls only (no subprocesses).
func InterfaceAvailable(name string) bool {
	if name == "" {
		return false
	}
	interfaces, addrsOf, err := hostInterfaces()
	if err != nil {
		return false
	}
	for _, iface := range interfaces {
		if iface.Name != name || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagRunning == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addresses, err := addrsOf(iface)
		if err != nil {
			return false
		}
		for _, address := range addresses {
			ip, _, err := net.ParseCIDR(address.String())
			if err == nil && ip.To4() != nil && !ip.IsLinkLocalUnicast() && !ip.IsLoopback() && !ip.IsUnspecified() {
				return true
			}
		}
		return false
	}
	return false
}

// StaleInterfaceError reports that the proxy core's runtime config is bound to
// an interface or per-node host route that no longer matches the host's current
// network uplink.
type StaleInterfaceError struct {
	Bound   string
	Current string
}

func (e *StaleInterfaceError) Error() string {
	if e.Bound != "" && e.Current != "" && e.Bound != e.Current {
		return fmt.Sprintf("代理核心当前绑定的出口网卡（%s）已失效或不再是默认物理网卡（当前为 %s）；请重启代理核心以重新绑定", e.Bound, e.Current)
	}
	return "代理核心当前绑定的出口网卡或节点路由接口已变化；请重启代理核心以重新绑定"
}

// CheckInterfaceBinding verifies that the runtime config at configPath still
// matches the host's current physical uplink and per-node host routes.
func CheckInterfaceBinding(ctx context.Context, configPath string) error {
	return checkInterfaceBindingWith(ctx, configPath, PhysicalInterface, BindingMatches)
}

func checkInterfaceBindingWith(
	ctx context.Context,
	configPath string,
	physical func(context.Context) (string, error),
	matches func(string, string) bool,
) error {
	bound, err := BoundInterface(configPath)
	if err != nil {
		return err
	}
	current, err := physical(ctx)
	if err != nil {
		return err
	}
	if !matches(configPath, current) {
		return &StaleInterfaceError{Bound: bound, Current: current}
	}
	return nil
}

// routeString reads a node's routing field: absent is "", and anything but a
// string is malformed.
func routeString(proxy map[string]any, key string) (string, bool) {
	value, present := proxy[key]
	if !present || value == nil {
		return "", true
	}
	text, ok := value.(string)
	return text, ok
}

// listDarwinInterfaces is the card list of the network settings (D31): the
// hardware ports networksetup lists that are not service interfaces,
// connected or not; the default route is read as the automatic choice
// reads it.
func listDarwinInterfaces(ctx context.Context) ([]PhysicalNIC, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	hardware, err := runDarwinNetworksetup(ctx)
	if err != nil {
		return nil, errors.New("无法读取物理网卡，请检查主机网络后重试")
	}
	route, _ := runDarwinRoute(ctx)
	interfaces, err := listNetInterfaces()
	if err != nil {
		return nil, err
	}
	return darwinListedInterfaces(string(hardware), string(route), interfaces, netInterfaceAddrs), nil
}

func darwinListedInterfaces(hardware, route string, interfaces []net.Interface, addrs func(net.Interface) ([]net.Addr, error)) []PhysicalNIC {
	byName := map[string]net.Interface{}
	for _, iface := range interfaces {
		byName[iface.Name] = iface
	}
	defaultName := ""
	for _, line := range strings.Split(route, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 && fields[0] == "interface:" {
			defaultName = fields[1]
		}
	}
	var cards []PhysicalNIC
	seen := map[string]bool{}
	for _, line := range strings.Split(hardware, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 || fields[0] != "Device:" || isVirtualMACInterface(fields[1]) || seen[fields[1]] {
			continue
		}
		name := fields[1]
		seen[name] = true
		card := PhysicalNIC{Name: name, DefaultRoute: name == defaultName}
		if iface, ok := byName[name]; ok {
			// Up alone is the administrative state (O-2).
			card.Up = iface.Flags&net.FlagUp != 0 && iface.Flags&net.FlagRunning != 0
			if addresses, err := addrs(iface); err == nil {
				card.IPv4 = firstIPv4(addresses)
			}
		}
		cards = append(cards, card)
	}
	return cards
}
