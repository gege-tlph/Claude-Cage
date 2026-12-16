package managedproxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
)

// bindRelayRuntime turns a runtime config that BindInterfaceFor bound to
// physical into relay mode (design: 核心配置里要改的地方):
//   - no global interface-name: the core binds nothing itself;
//   - the relay node, socks5 on 127.0.0.1:port with the credentials;
//   - every node the core dials over the physical uplink dials through the
//     relay instead (dialer-proxy); nodes routed to another interface
//     (Tailscale, a private subnet), later hops of a chain and the local
//     relay keep what they have. A WireGuard node with peers dials them,
//     not its top-level server, so the relay allows each peer;
//   - every node DNS server in default-nameserver, proxy-server-nameserver
//     and proxy-server-nameserver-policy goes through the relay too (review
//     B2, B3: an entry without #proxy is dialed directly).
//
// It also returns the relay's config: the targets, derived from this same
// final config so there is one source (review C2), and the DNS it resolves
// node names with. Port 0 only plans: the port is the relay's, once started.
func bindRelayRuntime(data []byte, physical string, port int, user, pass string) ([]byte, BindRelayConfig, error) {
	var config map[string]any
	if err := yaml.Unmarshal(data, &config); err != nil || config == nil {
		return nil, BindRelayConfig{}, errors.New("代理运行配置无效")
	}
	cfg := BindRelayConfig{Protocol: bindRelayProtocol, Username: user, Password: pass, Interface: physical}
	allow := map[string]bool{}
	delete(config, "interface-name")
	nodes, _ := config["proxies"].([]any)
	for _, item := range nodes {
		node, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if name, _ := node["name"].(string); name == BindRelayName {
			return nil, BindRelayConfig{}, ErrLocalProxyNode
		}
		if dialer, _ := node["dialer-proxy"].(string); strings.TrimSpace(dialer) != "" || len(nodeServers(node)) == 0 {
			continue
		}
		bound, hasBinding := node["interface-name"].(string)
		if hasBinding && bound != physical {
			continue // routed elsewhere, or the local relay on loopback
		}
		delete(node, "interface-name")
		node["dialer-proxy"] = BindRelayName
		for _, target := range relayTargets(node) {
			allow[target] = true
		}
	}
	relay := map[string]any{"name": BindRelayName, "type": "socks5", "server": localRelayHost,
		"port": port, "username": user, "password": pass, "udp": true}
	config["proxies"] = append([]any{relay}, nodes...)

	if dnsSection, ok := config["dns"].(map[string]any); ok {
		viaRelay := func(raw string) string {
			raw = strings.TrimSpace(raw)
			if raw == "" || strings.Contains(raw, "#") {
				return raw
			}
			if target, ok := dnsTarget(raw); ok {
				allow[target] = true
			}
			return raw + "#" + BindRelayName
		}
		for _, key := range []string{"default-nameserver", "proxy-server-nameserver"} {
			list := anyToStringSlice(dnsSection[key])
			for i, raw := range list {
				if strings.HasPrefix(strings.TrimSpace(raw), "https://") && !strings.Contains(raw, "#") {
					cfg.DNS = append(cfg.DNS, strings.TrimSpace(raw))
				}
				list[i] = viaRelay(raw)
			}
			if list != nil {
				dnsSection[key] = list
			}
		}
		if policy, ok := dnsSection["proxy-server-nameserver-policy"].(map[string]any); ok {
			for host, value := range policy {
				list := anyToStringSlice(value)
				var https []string
				for i, raw := range list {
					if strings.HasPrefix(strings.TrimSpace(raw), "https://") && !strings.Contains(raw, "#") {
						https = append(https, strings.TrimSpace(raw))
					}
					list[i] = viaRelay(raw)
				}
				policy[host] = list
				if len(https) > 0 {
					if cfg.DNSPolicy == nil {
						cfg.DNSPolicy = map[string][]string{}
					}
					cfg.DNSPolicy[strings.ToLower(host)] = https
				}
			}
		}
	}
	for _, raw := range cfg.DNS {
		if u, err := url.Parse(raw); err == nil {
			if _, err := netip.ParseAddr(u.Hostname()); err == nil {
				cfg.Bootstrap = append(cfg.Bootstrap, raw)
			}
		}
	}
	for target := range allow {
		cfg.Allow = append(cfg.Allow, target)
	}
	sort.Strings(cfg.Allow)
	out, err := yaml.Marshal(config)
	return out, cfg, err
}

// relayTargets are the host:port targets a node dials (dialEndpoints): its
// server on each of its ports, or every WireGuard peer on its own.
func relayTargets(node map[string]any) []string {
	var targets []string
	for _, endpoint := range dialEndpoints(node) {
		host, _ := endpointOption(endpoint, "server").(string)
		host = strings.ToLower(strings.Trim(strings.TrimSpace(host), "[]"))
		if host == "" {
			continue
		}
		for _, p := range nodePorts(endpoint) {
			targets = append(targets, net.JoinHostPort(host, strconv.Itoa(p)))
		}
	}
	return targets
}

// nodePorts are the ports an endpoint is dialed on: port, and any
// port-hopping ranges ("ports": "443,8000-8010"), bounded. Older imports
// may spell them in another case.
func nodePorts(node map[string]any) []int {
	var ports []int
	if p, err := strconv.Atoi(portString(endpointOption(node, "port"))); err == nil && p > 0 && p < 65536 {
		ports = append(ports, p)
	}
	if spec, ok := endpointOption(node, "ports").(string); ok {
		for _, part := range strings.Split(spec, ",") {
			lo, hi, found := strings.Cut(strings.TrimSpace(part), "-")
			a, errA := strconv.Atoi(strings.TrimSpace(lo))
			b := a
			var errB error
			if found {
				b, errB = strconv.Atoi(strings.TrimSpace(hi))
			}
			if errA != nil || errB != nil || a <= 0 || b < a || b > 65535 || b-a > 1024 {
				continue
			}
			for p := a; p <= b; p++ {
				ports = append(ports, p)
			}
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}

// dnsTarget is the host:port a core DNS entry connects to.
func dnsTarget(raw string) (string, bool) {
	if !strings.Contains(raw, "://") {
		raw = "udp://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return "", false
	}
	port := u.Port()
	if port == "" {
		switch u.Scheme {
		case "https":
			port = "443"
		case "tls", "quic":
			port = "853"
		default:
			port = "53"
		}
	}
	return net.JoinHostPort(strings.ToLower(u.Hostname()), port), true
}

// startCoreBindRelay starts the relay for the runtime config data and returns
// the config the core then runs with.
func startCoreBindRelay(ctx context.Context, profile string, data []byte, physical string) ([]byte, error) {
	user, pass := "cage-"+randomRelaySecret()[:12], randomRelaySecret()
	_, cfg, err := bindRelayRuntime(data, physical, 0, user, pass)
	if err != nil {
		return nil, err
	}
	record, err := startBindRelay(ctx, profile, cfg)
	if err != nil {
		return nil, err
	}
	out, _, err := bindRelayRuntime(data, physical, record.Port, user, pass)
	if err != nil {
		_ = stopBindRelay(profile)
		return nil, err
	}
	return out, nil
}
