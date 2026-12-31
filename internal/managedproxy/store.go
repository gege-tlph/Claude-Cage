// Package managedproxy owns Cage's private proxy sources and generated core configuration.
package managedproxy

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/durable"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"go.yaml.in/yaml/v3"
)

const Group = "CAGE"
const MaxImport = 8 << 20
const maxStoreSize = 32 << 20

type Node struct {
	ID     string         `json:"id"`
	Name   string         `json:"name"`
	Type   string         `json:"type"`
	Config map[string]any `json:"config"`
	// RealityMLKEM: nil follows the current source; a set value overrides
	// support-x25519mlkem768 at runtime. The imported option is never
	// overwritten.
	RealityMLKEM *bool `json:"reality_mlkem,omitempty"`
}

func (n Node) SupportsRealityMLKEM() bool {
	options, _ := n.Config["reality-opts"].(map[string]any)
	key, _ := options["public-key"].(string)
	return n.Type == "vless" && key != ""
}

// A refresh keeps the choice only while the same source still has the same
// named REALITY node. A removed node leaves no preference behind.
func retainRealityOverrides(previous, next []Node) {
	overrides := make(map[string]*bool)
	for _, n := range previous {
		if n.RealityMLKEM != nil && n.SupportsRealityMLKEM() {
			overrides[n.ID] = n.RealityMLKEM
		}
	}
	for i := range next {
		if choice := overrides[next[i].ID]; choice != nil && next[i].SupportsRealityMLKEM() {
			next[i].RealityMLKEM = choice
		}
	}
}

type Source struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	URL       string      `json:"url,omitempty"`
	Interval  int         `json:"interval_hours"`
	Updated   time.Time   `json:"updated_at"`
	Attempted time.Time   `json:"attempted_at"`
	Error     string      `json:"error,omitempty"`
	Usage     string      `json:"usage,omitempty"`
	Nodes     []Node      `json:"nodes"`
	Skipped   []NodeIssue `json:"skipped,omitempty"`
	NodeDNS   []string    `json:"node_dns,omitempty"`
	// NodeDNSPolicy are the subscription's own resolvers for single node
	// domains (NodeDNS.Policy). A version that does not know the field leaves
	// it out of what it saves, until the next update.
	NodeDNSPolicy map[string][]string `json:"node_dns_policy,omitempty"`
	// Relay marks the 前置 of the Ferry steps that has no name of theirs or no
	// link: a configuration of this computer's proxy software, or node links
	// (IsRelaySubscription). Updates keep it.
	Relay bool `json:"relay,omitempty"`
}

// AwaitsBinding says rule, the environment's exit rule, is a static one that
// still names the address of an exit Ferry replaced with the one in use.
func (s Store) AwaitsBinding(rule exitpolicy.Policy) bool {
	waiting, ok := s.ReplacedExits[s.Selected]
	return ok && rule.Mode == "static" && rule.IP == waiting.IP
}

type Store struct {
	Version   int        `json:"version"`
	Port      int        `json:"port"`
	Auth      string     `json:"auth"`
	Revision  string     `json:"revision"`
	Selected  string     `json:"selected"`
	Chain     []string   `json:"chain,omitempty"`
	RouteHops []RouteHop `json:"route_hops,omitempty"`
	// Connecting is the selected node while it is applied only for Ferry to be
	// reached through it: it is no exit. Saved with the route, so that an apply
	// that is rolled back takes it along.
	Connecting   string                       `json:"connecting,omitempty"`
	Sources      []Source                     `json:"sources"`
	ExitPolicies map[string]exitpolicy.Policy `json:"exit_policies,omitempty"`
	// ReplacedExits holds, by node, the static exit rule that still names the
	// address of the exit Ferry replaced with that node, until the node is
	// bound. It is the environment's: an account on the node goes by
	// ExitPolicies. A version that does not know the field leaves it out of
	// what it saves; the rule then holds the network closed, as before it.
	ReplacedExits map[string]exitpolicy.Policy `json:"replaced_exits,omitempty"`
	// FollowedRule is the exit rule the next apply takes, after an update put
	// another exit in the place of the one in use. Never saved.
	FollowedRule *exitpolicy.Policy `json:"-"`
	// GuestDNS and BootstrapDNS copy the Cage DNS settings when a route is
	// applied, so a core restarted from this store keeps using them.
	GuestDNS     []string `json:"guest_dns,omitempty"`
	BootstrapDNS []string `json:"bootstrap_dns,omitempty"`
	// LocalRelays are the 127.0.0.1 ports the user allowed as the first hop
	// of a chain (see local_relay.go). Empty by default.
	LocalRelays []int `json:"local_relays,omitempty"`
	// ViaRelaySources are the sources whose nodes, as account exits, go
	// through the environment's 前置: Ferry's (account_route.go). The
	// workbench sets them when it applies the store.
	ViaRelaySources []string `json:"via_relay_sources,omitempty"`
	// AccountVias are the exits accounts use through a 前置 they chose, each
	// with its own credential (account_route.go). Also set at each apply.
	AccountVias []AccountVia `json:"account_vias,omitempty"`
	// AccountRoutes are the account routes (AccountRouteID) accounts used at
	// the last apply. Every node keeps its account route in the core; only
	// these and the environment's route get their domains resolved on the
	// host (BindInterfaceFor). The workbench sets them at each apply.
	AccountRoutes []string `json:"account_routes,omitempty"`
	// TestedNodes are the nodes a latency test is about to measure, set only
	// on the copy that rebinds the core before that test. Never saved.
	TestedNodes []string `json:"-"`
}

// NodeScope is what the core's binding resolves node domains for besides the
// environment's route.
func (s Store) NodeScope() NodeScope {
	return NodeScope{AccountRoutes: s.AccountRoutes, Tested: s.TestedNodes}
}

// NodeResolvers resolve proxy server names on the host network.
func (s Store) NodeResolvers() []string {
	if len(s.BootstrapDNS) > 0 {
		return append([]string(nil), s.BootstrapDNS...)
	}
	return BootstrapDNSURLs()
}

// CoreDNS is the DoH list the core resolves with through the selected route:
// the guest DNS endpoints copied when the route was applied.
func (s Store) CoreDNS() []string {
	if len(s.GuestDNS) == 0 {
		return []string{"https://1.1.1.1/dns-query"}
	}
	return append([]string(nil), s.GuestDNS...)
}

// coreNameservers are the core's own resolvers, queried through the selected
// route like guest DNS. They use the same endpoints as guest DNS.
func (s Store) coreNameservers() []string {
	list := s.CoreDNS()
	out := make([]string, 0, len(list))
	for _, endpoint := range list {
		out = append(out, endpoint+"#"+Group)
	}
	return out
}

func Token() string {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}
func Dir(profile string) string { return filepath.Join(profile, "proxy") }
func Socket(profile string) string {
	if runtime.GOOS == "windows" {
		if path, err := windowsSocket(profile, false); err == nil {
			return path
		}
		// No usable directory: starting the core reports WindowsSocket's cause.
		return filepath.Join(Dir(profile), "control.sock")
	}
	h := sha256.Sum256([]byte(filepath.Clean(profile)))
	return filepath.Join("/tmp", fmt.Sprintf("cage-proxy-%d-%x", os.Getuid(), h[:8]), "control.sock")
}

var windowsSockets sync.Map

// WindowsSocket is the core's control socket in a private ASCII directory
// outside AppData and Temp, where Windows AF_UNIX sockets could not be
// connected or removed (#484). The choice is stable for a profile. Starting
// the core creates the directory; other callers only look it up.
func WindowsSocket(profile string) (string, error) { return windowsSocket(profile, true) }

func windowsSocket(profile string, create bool) (string, error) {
	key := filepath.Clean(profile)
	if path, ok := windowsSockets.Load(key); ok && !create {
		return path.(string), nil
	}
	dir, err := host.PrivateSocketDir(key, len(`\proxy.sock`), create)
	if err != nil {
		return "", err
	}
	path := dir + `\proxy.sock`
	windowsSockets.Store(key, path)
	return path, nil
}

// legacyWindowsSocket is where versions before #484 placed the socket.
func legacyWindowsSocket(profile string) string {
	h := sha256.Sum256([]byte(filepath.Clean(profile)))
	return filepath.Join(os.TempDir(), fmt.Sprintf("cage-proxy-%x", h[:8]), "control.sock")
}
func Load(profile string) (Store, error) {
	b, missing, err := readStore(profile)
	if err != nil {
		return Store{}, err
	}
	return parseStore(b, missing)
}

// readStore returns the stored bytes; missing reports a store not yet created.
func readStore(profile string) (b []byte, missing bool, err error) {
	f, err := os.Open(filepath.Join(Dir(profile), "sources.json"))
	if os.IsNotExist(err) {
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	b, err = io.ReadAll(io.LimitReader(f, maxStoreSize+1))
	return b, false, err
}

func parseStore(b []byte, missing bool) (Store, error) {
	var s Store
	if missing {
		return Store{Version: 1, Port: 17896, Auth: Token(), Sources: []Source{}}, nil
	}
	if len(b) > maxStoreSize || json.Unmarshal(b, &s) != nil || s.Version != 1 || s.Port < 1024 || s.Port > 65535 || len(s.Auth) != 48 {
		return s, errors.New("代理配置无效，请恢复私有配置备份")
	}
	return s, nil
}
func Write(path string, data []byte) error {
	if err := host.EnsurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".proxy-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = host.ProtectFile(f.Name()); err == nil {
		_, err = f.Write(data)
	}
	if err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return durable.Replace(f.Name(), path)
}
func (s Store) Save(profile string) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	if len(b) > maxStoreSize {
		return errors.New("代理来源配置总大小超过 32 MiB，请减少来源或节点；原配置已保留")
	}
	return Write(filepath.Join(Dir(profile), "sources.json"), b)
}
func (s Store) Endpoint() string { return fmt.Sprintf("socks5://cage:%s@127.0.0.1:%d", s.Auth, s.Port) }
func (s Store) Find(id string) (Node, bool) {
	for _, src := range s.Sources {
		for _, n := range src.Nodes {
			if n.ID == id {
				return n, true
			}
		}
	}
	return Node{}, false
}
func (s Store) Count() int {
	n := 0
	for _, src := range s.Sources {
		n += len(src.Nodes)
	}
	return n
}
func (s *Store) Import(name, rawURL string, data []byte, id string, interval int, usage string) error {
	_, err := s.ImportWithPruned(name, rawURL, data, id, interval, usage)
	return err
}

// RouteRemovedError reports a refresh that leaves the applied route without
// one of its hops. The store is unchanged when it is returned. Err is the
// sentinel of an auto 前置 left without nodes (ErrRelayRefreshEmptied,
// ErrRelayRefreshNoNodes), for relayFailure's text.
type RouteRemovedError struct {
	Message string
	Node    string // the exit or 前置 node the update dropped
	Skipped string // why the update skipped it; "" when it is not listed
	Err     error
}

// skippedReason is the import's reason for skipping a node, "" for a node
// the update no longer lists.
func skippedReason(reason string) string {
	if reason == "节点未包含在更新中" {
		return ""
	}
	return reason
}

func (e *RouteRemovedError) Error() string { return e.Message }
func (e *RouteRemovedError) Unwrap() error { return e.Err }

// ImportWithPruned imports or refreshes a source. When refreshing a source that
// supplies nodes for a custom auto-switch relay pool, removed candidates are
// pruned automatically as long as at least one usable candidate remains; the
// pruned count is returned so the caller can inform the user.
func (s *Store) ImportWithPruned(name, rawURL string, data []byte, id string, interval int, usage string) (int, error) {
	return s.importSource(name, rawURL, data, id, interval, usage, false)
}

// ImportDroppingRoute refreshes a source the user accepted to disconnect for.
// A route that loses a hop is cleared as a whole rather than shortened, so
// traffic never moves to another exit until the user applies one.
func (s *Store) ImportDroppingRoute(name, rawURL string, data []byte, id string, interval int, usage string) (int, error) {
	return s.importSource(name, rawURL, data, id, interval, usage, true)
}

func (s *Store) clearRoute() {
	s.Selected, s.Chain, s.RouteHops = "", nil, nil
}

func (s *Store) importSource(name, rawURL string, data []byte, id string, interval int, usage string, dropRoute bool) (int, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 100 {
		return 0, errors.New("请填写 1–100 字节的来源名称")
	}
	if interval < 0 || interval > 168 {
		return 0, errors.New("更新间隔应为 0–168 小时，0 表示手动更新")
	}
	if id == "" {
		id = Token()[:16]
	}
	nodes, skipped, err := parseNodesWith(data, id, s.relays())
	if err != nil {
		return 0, err
	}
	configs := make([]map[string]any, len(nodes))
	for i, n := range nodes {
		configs[i] = n.Config
	}
	nodeDNS := subscriptionNodeDNS(data)
	src := Source{ID: id, Name: name, URL: rawURL, Interval: interval, Updated: time.Now(), Attempted: time.Now(), Nodes: nodes, Usage: usage, Skipped: skipped, NodeDNS: nodeDNS.Servers, NodeDNSPolicy: nodeDNS.Policy(configs, nil)}
	for i := range s.Sources {
		if s.Sources[i].ID == id {
			retainRealityOverrides(s.Sources[i].Nodes, src.Nodes)
			src.Relay = s.Sources[i].Relay
			if len(s.RouteHops) > 0 {
				nextHops, pruned, err := s.refreshRouteHopsForSource(i, src)
				var removed *RouteRemovedError
				if dropRoute && errors.As(err, &removed) {
					s.Sources[i] = src
					s.clearRoute()
					return 0, nil
				}
				if err != nil {
					return 0, err
				}
				s.Sources[i] = src
				s.RouteHops = nextHops
				return pruned, nil
			}
			// Refresh must retain every hop of the saved route, including legacy
			// node-level dialers. A partial import cannot shorten a working chain.
			route, routeErr := s.Route()
			if s.Selected != "" && routeErr != nil && !errors.Is(routeErr, ErrLocalProxyNode) {
				return 0, routeErr
			}
			available := make(map[string]bool, len(nodes))
			for _, n := range nodes {
				available[n.ID] = true
			}
			required := make(map[string]bool, len(route))
			for _, hop := range route {
				required[hop] = true
			}
			for _, old := range s.Sources[i].Nodes {
				if required[old.ID] && !available[old.ID] {
					if dropRoute {
						s.Sources[i] = src
						s.clearRoute()
						return 0, nil
					}
					reason := "节点未包含在更新中"
					for _, issue := range skipped {
						if issue.Name == old.Name {
							reason = issue.Reason
							break
						}
					}
					return 0, &RouteRemovedError{Message: fmt.Sprintf("订阅更新移除或跳过了当前出口或中转节点 %q：%s；原配置已保留，请先应用其他节点再更新", old.Name, reason), Node: old.Name, Skipped: skippedReason(reason)}
				}
			}
			s.Sources[i] = src
			return 0, nil
		}
	}
	s.Sources = append(s.Sources, src)
	return 0, nil
}

func unsafeOption(v any) bool {
	switch x := v.(type) {
	case map[string]any:
		for k, v := range x {
			if unsafeField(k, v) {
				return true
			}
		}
	case map[any]any:
		// YAML maps with a non-string key can still contain core option keys.
		for k, v := range x {
			key, _ := k.(string)
			if unsafeField(key, v) {
				return true
			}
		}
	case []any:
		for _, v := range x {
			if unsafeOption(v) {
				return true
			}
		}
	}
	return false
}

func unsafeField(key string, value any) bool {
	key = optionKey(key)
	if strings.Contains(key, "path") && key != "path" {
		return true
	}
	switch key {
	case "ca", "certificate", "private-key", "interface-name", "routing-mark":
		return true
	}
	return unsafeOption(value)
}

// inlineWireGuardPrivateKey: exactly 32 bytes of canonical standard Base64,
// which the bundled core decodes and never reads as a file (upstream
// 4e70fa12). unsafeField still treats every private-key as a file reference;
// import removes a checked top-level WireGuard key before that walk.
func inlineWireGuardPrivateKey(value any) bool {
	key, ok := value.(string)
	if !ok {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(key)
	return err == nil && len(raw) == 32 && base64.StdEncoding.EncodeToString(raw) == key
}

// Route returns the actual hops from entry to exit. Explicit UI chains override
// dialers at runtime without modifying subscription nodes or their credentials.
func (s Store) Route() ([]string, error) {
	return s.route(s.BlockedNodes())
}

func (s Store) route(blocked map[string]string) ([]string, error) {
	if len(s.RouteHops) > 0 {
		hops, err := s.resolveRoute(blocked, 1)
		if err != nil {
			return nil, err
		}
		out := make([]string, len(hops))
		for i, hop := range hops {
			out[i] = hop.targetName()
		}
		return out, nil
	}
	return s.routeLegacy(blocked)
}

func (s Store) routeLegacy(blocked map[string]string) ([]string, error) {
	if _, ok := s.Find(s.Selected); !ok {
		return nil, errors.New("请先选择有效的最终出口")
	}
	if len(s.Chain) > 0 {
		if s.Chain[len(s.Chain)-1] != s.Selected {
			return nil, errors.New("代理链与最终出口不一致，请重新配置代理")
		}
		seen := map[string]bool{}
		for _, id := range s.Chain {
			if _, ok := s.Find(id); !ok {
				return nil, errors.New("代理链中的节点已被移除，请重新选择；原配置已保留")
			}
			if seen[id] {
				return nil, errors.New("代理链不能重复使用同一个节点")
			}
			seen[id] = true
		}
		return s.checkRouteNodes(append([]string(nil), s.Chain...), blocked)
	}
	var reversed []string
	seen := map[string]bool{}
	for id := s.Selected; id != ""; {
		n, ok := s.Find(id)
		if !ok || seen[id] {
			return nil, errors.New("导入的代理链存在循环或缺失节点，请检查来源配置")
		}
		seen[id] = true
		reversed = append(reversed, id)
		id, _ = n.Config["dialer-proxy"].(string)
	}
	for i, j := 0, len(reversed)-1; i < j; i, j = i+1, j-1 {
		reversed[i], reversed[j] = reversed[j], reversed[i]
	}
	return s.checkRouteNodes(reversed, blocked)
}

func (s Store) Runtime(profile string) ([]byte, error) {
	return s.runtimeWithSocket(Socket(profile))
}

func (s Store) runtimeWithSocket(socketPath string) ([]byte, error) {
	blocked := s.BlockedNodes()
	hops, err := s.resolveRoute(blocked, 1)
	if err != nil {
		return nil, err
	}
	dialers := hopDialers(hops, len(s.RouteHops) > 0 || len(s.Chain) > 0)
	proxies := []map[string]any{}
	originals := map[string]map[string]any{}
	for _, src := range s.Sources {
		for _, n := range src.Nodes {
			if blocked[n.ID] != "" {
				continue
			}
			config := make(map[string]any, len(n.Config))
			maps.Copy(config, n.Config)
			if n.RealityMLKEM != nil && n.SupportsRealityMLKEM() {
				options := maps.Clone(config["reality-opts"].(map[string]any))
				options[RealityMLKEMOption] = *n.RealityMLKEM
				config["reality-opts"] = options
			}
			// Older stores may contain legacy headers accepted before normalization.
			if err := normalizeWebSocket(config); err != nil {
				return nil, fmt.Errorf("节点 %q：%w", n.Name, err)
			}
			originals[n.ID] = config
			if via, overridden := dialers[n.ID]; overridden {
				config = maps.Clone(config)
				delete(config, "dialer-proxy")
				if via != "" {
					config["dialer-proxy"] = via
				}
			}
			proxies = append(proxies, config)
		}
	}
	// Infrastructure DNS bootstraps only the core's server domains. Guest DNS
	// remains behind Cage Egress, and there is no host-system resolver fallback.
	// Top-level ipv6 (mihomo v1.19.33: resolver.DisableIPv6 = !ipv6, global to
	// the core) also makes every proxy server domain resolve AAAA and dial over
	// IPv6. It is enabled only when a node on the selected route uses a
	// literal IPv6 server address, so the core can dial that hop; other loaded
	// nodes never turn it on. dns.ipv6 only controls AAAA answers of the core's
	// own DNS listener (none is configured) and stays false. Cage Egress keeps
	// blocking all guest IPv6 and enforcing IPv4 exits.
	dns := map[string]any{"enable": true, "ipv6": false, "use-hosts": false, "use-system-hosts": false, "default-nameserver": s.NodeResolvers(), "proxy-server-nameserver": s.NodeResolvers(), "nameserver": s.coreNameservers()}
	policies, err := s.sourceDNSPolicies(blocked)
	if err != nil {
		return nil, err
	}
	if len(policies) > 0 {
		dns["proxy-server-nameserver-policy"] = policies
	}
	config := map[string]any{"mixed-port": s.Port, "bind-address": "127.0.0.1", "allow-lan": false, "skip-auth-prefixes": []string{}, "mode": "rule", "ipv6": resolvedRouteHasIPv6Server(hops, originals), "log-level": "warning", "find-process-mode": "off", "external-controller-unix": socketPath, "tun": map[string]any{"enable": false}, "dns": dns, "geo-auto-update": false, "profile": map[string]any{"store-selected": false}, "proxy-groups": s.relayProxyGroups(hops)}
	// An explicit environment chain can override imported dialers. Named
	// account routes retain the node's imported chain, including dependent
	// hops, except a Ferry exit and a chosen 前置 (account_route.go).
	targets := map[string]string{}
	var accountTarget func(string) string
	accountTarget = func(id string) string {
		if target, ok := targets[id]; ok {
			return target
		}
		targets[id] = id
		original := originals[id]
		parent, _ := original["dialer-proxy"].(string)
		via := parent
		if parent != "" {
			via = accountTarget(parent)
		}
		applied, overridden := dialers[id]
		if via != parent || overridden && applied != parent {
			clone := maps.Clone(original)
			name := "route-" + id
			clone["name"] = name
			if via != "" {
				clone["dialer-proxy"] = via
			}
			proxies = append(proxies, clone)
			targets[id] = name
		}
		return targets[id]
	}
	// through is the exit's own config dialing through via instead of the
	// dialer it was imported with.
	through := func(id, via string) string {
		if applied, overridden := dialers[id]; overridden && applied == via {
			return id // the environment already dials it that way
		}
		name := "acct-" + id + "@" + via
		if _, done := targets[name]; !done {
			clone := maps.Clone(originals[id])
			clone["name"] = name
			clone["dialer-proxy"] = via
			proxies = append(proxies, clone)
			targets[name] = name
		}
		return name
	}
	envVia, inVia := environmentVia(hops)
	auth := []string{"cage:" + s.Auth}
	rules := []string{"IN-USER,cage," + Group}
	relays := s.relays()
	for _, src := range s.Sources {
		relayed := slices.Contains(s.ViaRelaySources, src.ID)
		for _, n := range src.Nodes {
			// A local relay is never an exit, so it gets no account route.
			if blocked[n.ID] != "" || relays.relay(n.Config) {
				continue
			}
			user := nodeUser(n.ID)
			target := accountTarget(n.ID)
			if relayed && envVia != "" {
				if !inVia[n.ID] {
					target = through(n.ID, envVia)
				} else if dialers[n.ID] != "" {
					target = n.ID // the environment dials it through the hop before it
				}
			}
			auth = append(auth, user+":"+s.nodePassword(n.ID))
			rules = append(rules, "IN-USER,"+user+","+target)
		}
	}
	for _, v := range s.AccountVias {
		// A pair whose nodes went away gets no route; its account is told so
		// by NodeEndpoint.
		if s.CheckAccountRoute(v.Exit, v.Via) != nil {
			continue
		}
		id := AccountRouteID(v.Exit, v.Via)
		user := nodeUser(id)
		auth = append(auth, user+":"+s.nodePassword(id))
		rules = append(rules, "IN-USER,"+user+","+through(v.Exit, accountTarget(v.Via)))
	}
	config["proxies"] = proxies
	config["authentication"] = auth
	config["rules"] = append(rules, "MATCH,REJECT")
	// Measure a request on the established connection rather than folding
	// protocol and TLS setup into the node's displayed HTTP latency.
	config["unified-delay"] = true
	return yaml.Marshal(config)
}

// ChangesNodesInUse says next, s with nodes edited, renders the core
// differently where something dials now: a proxy nodesInUse names for scope
// (the environment's route with every 前置 candidate, the account routes in
// use, each with the hops it dials through), or any part of the config
// beside the proxies. A node nothing dials can change, or go, without
// restarting the core; that takes effect at the core's next start.
func (s Store) ChangesNodesInUse(next Store, scope NodeScope) (bool, error) {
	render := func(p Store) (map[string]any, map[string]any, error) {
		data, err := p.runtimeWithSocket("")
		if err != nil {
			return nil, nil, err
		}
		var config map[string]any
		if err := yaml.Unmarshal(data, &config); err != nil {
			return nil, nil, err
		}
		proxies := map[string]any{}
		list, _ := config["proxies"].([]any)
		for _, item := range list {
			if proxy, ok := item.(map[string]any); ok {
				name, _ := proxy["name"].(string)
				proxies[name] = proxy
			}
		}
		return config, proxies, nil
	}
	before, beforeProxies, err := render(s)
	if err != nil {
		return true, err
	}
	after, afterProxies, err := render(next)
	if err != nil {
		return true, err
	}
	used := runtimeNodesInUse(before, scope)
	maps.Copy(used, runtimeNodesInUse(after, scope))
	for name := range used {
		if !reflect.DeepEqual(beforeProxies[name], afterProxies[name]) {
			return true, nil
		}
	}
	delete(before, "proxies")
	delete(after, "proxies")
	if !leaveRemovedNodes(before, after, used) {
		return true, nil
	}
	return !reflect.DeepEqual(before, after), nil
}

// leaveRemovedNodes takes out of before, a rendered core config, what after no
// longer has because nodes were removed: their access (a rule and its
// password) and the resolvers of their servers. The core may keep these until
// its next start. False when something in use dials through one.
func leaveRemovedNodes(before, after map[string]any, used map[string]bool) bool {
	rules, users := anyToStringSlice(after["rules"]), map[string]bool{}
	kept := []any{}
	for _, rule := range anyToStringSlice(before["rules"]) {
		if parts := strings.Split(rule, ","); len(parts) == 3 && parts[0] == "IN-USER" && !slices.Contains(rules, rule) {
			if used[parts[2]] {
				return false
			}
			users[parts[1]] = true
			continue
		}
		kept = append(kept, rule)
	}
	before["rules"] = kept
	kept = []any{}
	for _, access := range anyToStringSlice(before["authentication"]) {
		if user, _, _ := strings.Cut(access, ":"); !users[user] {
			kept = append(kept, access)
		}
	}
	before["authentication"] = kept
	const policy = "proxy-server-nameserver-policy"
	dns, _ := before["dns"].(map[string]any)
	next, _ := after["dns"].(map[string]any)
	servers, _ := dns[policy].(map[string]any)
	nextServers, _ := next[policy].(map[string]any)
	maps.DeleteFunc(servers, func(name string, _ any) bool { _, ok := nextServers[name]; return !ok })
	if len(servers) == 0 {
		delete(dns, policy)
	}
	return true
}

// StartedProxiesFile, in Dir, records each proxy of the config the core was
// last started with, by name, as a digest of its settings.
const StartedProxiesFile = "started-proxies.json"

// proxyDigests are the proxies of s's core config, by name, and the config.
func (s Store) proxyDigests() (map[string]string, map[string]any, error) {
	data, err := s.runtimeWithSocket("")
	if err != nil {
		return nil, nil, err
	}
	var config map[string]any
	if err := yaml.Unmarshal(data, &config); err != nil {
		return nil, nil, err
	}
	digests := map[string]string{}
	list, _ := config["proxies"].([]any)
	for _, item := range list {
		proxy, _ := item.(map[string]any)
		name, _ := proxy["name"].(string)
		if name == "" {
			continue
		}
		b, err := json.Marshal(proxy)
		if err != nil {
			return nil, nil, err
		}
		sum := sha256.Sum256(b)
		digests[name] = hex.EncodeToString(sum[:])
	}
	return digests, config, nil
}

// RecordStart records s as the config a start of the core writes. Start
// does it with the config; without a record, no node is pending.
func (s Store) RecordStart(profile string) error {
	path := filepath.Join(Dir(profile), StartedProxiesFile)
	digests, _, err := s.proxyDigests()
	var b []byte
	if err == nil {
		b, err = json.Marshal(digests)
	}
	if err == nil {
		err = Write(path, b)
	}
	if err != nil {
		_ = os.Remove(path)
	}
	return err
}

// Pending is what of a store the running core does not have: the proxies,
// by name, that render differently than at the core's last start, or were
// not in it. A node saved without a restart of the core (an edit of one
// nothing dialed) is pending until the core starts again.
type Pending struct {
	proxies map[string]bool
	config  map[string]any
}

// Pending compares s with the record of the core's last start (RecordStart).
// The caller asks only while the core runs.
func (s Store) Pending(profile string) (Pending, error) {
	b, err := os.ReadFile(filepath.Join(Dir(profile), StartedProxiesFile))
	if errors.Is(err, os.ErrNotExist) {
		return Pending{}, nil
	}
	if err != nil {
		return Pending{}, err
	}
	var started map[string]string
	if err := json.Unmarshal(b, &started); err != nil {
		return Pending{}, err
	}
	now, config, err := s.proxyDigests()
	if err != nil {
		return Pending{}, err
	}
	pending := Pending{proxies: map[string]bool{}, config: config}
	for name, digest := range now {
		if started[name] != digest {
			pending.proxies[name] = true
		}
	}
	return pending, nil
}

// Node says the node's own settings are pending.
func (p Pending) Node(id string) bool { return p.proxies[id] }

// Dialed says the account routes of scope, or the environment's route, dial
// a pending proxy (nodesInUse).
func (p Pending) Dialed(scope NodeScope) bool {
	if len(p.proxies) == 0 {
		return false
	}
	for name := range runtimeNodesInUse(p.config, scope) {
		if p.proxies[name] {
			return true
		}
	}
	return false
}

func routeHasIPv6Server(route []string, nodes map[string]map[string]any) bool {
	for _, id := range route {
		// A WireGuard node dials its peers, not its top-level server.
		for _, server := range nodeServers(nodes[id]) {
			if strings.HasPrefix(server, "[") && strings.HasSuffix(server, "]") {
				server = server[1 : len(server)-1]
			}
			if addr, err := netip.ParseAddr(server); err == nil && addr.Is6() && !addr.Is4In6() {
				return true
			}
		}
	}
	return false
}
