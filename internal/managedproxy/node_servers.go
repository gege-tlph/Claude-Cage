package managedproxy

import (
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"strconv"
	"strings"

	"golang.org/x/net/idna"
)

var (
	errNodeHost = errors.New("服务器地址无效，请填写 IP 地址或域名")
	errNodePort = errors.New("节点端口应为 1–65535")
)

// normalizeNodeHost checks the address syntax without resolving anything on
// this computer: DNS and reachability depend on the route, which may not be
// configured yet. An IPv6 address loses its brackets, and an international
// domain name becomes its ASCII form; other names are kept as written.
func normalizeNodeHost(server string) (string, error) {
	host := strings.TrimSpace(server)
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		return host, nil
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		if ip, err := netip.ParseAddr(host[1 : len(host)-1]); err == nil && ip.Is6() && ip.Zone() == "" {
			return ip.String(), nil
		}
		return "", errNodeHost
	}
	if strings.IndexFunc(host, func(r rune) bool { return r > 127 }) >= 0 {
		ascii, err := idna.Lookup.ToASCII(host)
		if err != nil {
			return "", errNodeHost
		}
		host = ascii
	}
	name := strings.TrimSuffix(strings.ToLower(host), ".")
	// Four numeric labels are an IPv4 address, and only a valid one is kept.
	if !exactDNSHost(name) || strings.Count(name, ".") == 3 && strings.Trim(name, "0123456789.") == "" && !legacyIPv4(name).IsValid() {
		return "", errNodeHost
	}
	for _, label := range strings.Split(name, ".") {
		if strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", errNodeHost
		}
	}
	return host, nil
}

// NormalizeNodeAddress checks one endpoint the same way in the node editor
// and in imports, and returns the server as it is stored. Port ranges are
// checked by their own protocol.
func NormalizeNodeAddress(server string, port int) (string, error) {
	if port < 1 || port > 65535 {
		return "", errNodePort
	}
	return normalizeNodeHost(server)
}

// normalizeImportedEndpoints checks and normalizes every endpoint a node
// dials (dialEndpoints), one node at a time, so that a bad address skips only
// its own node. A port written as text becomes a number. A Hysteria node with
// ports, or a Mieru node with port-range, may leave port out.
func normalizeImportedEndpoints(p map[string]any) error {
	for _, endpoint := range dialEndpoints(p) {
		server, _ := endpoint["server"].(string)
		var port int
		switch v := endpoint["port"].(type) {
		case int:
			port = v
		case string:
			n, err := strconv.Atoi(strings.TrimSpace(v))
			if err != nil {
				return errNodePort
			}
			port = n
		case nil:
		default:
			return errNodePort
		}
		var ranges string
		switch p["type"] {
		case "hysteria", "hysteria2":
			ranges, _ = endpointOption(p, "ports").(string)
		case "mieru":
			ranges, _ = endpointOption(p, "port-range").(string)
		}
		var err error
		if port == 0 && strings.TrimSpace(ranges) != "" {
			server, err = normalizeNodeHost(server)
		} else {
			server, err = NormalizeNodeAddress(server, port)
			endpoint["port"] = port
		}
		if err != nil {
			return err
		}
		endpoint["server"] = server
	}
	return nil
}

// endpointOption reads a field the way the core does (optionKey): older
// imports kept other spellings of peer fields, and import leaves the
// spelling of port ranges as written.
func endpointOption(p map[string]any, key string) any {
	if v, ok := p[key]; ok {
		return v
	}
	for k, v := range p {
		if optionKey(k) == optionKey(key) {
			return v
		}
	}
	return nil
}

func wireGuardPeers(p map[string]any) ([]map[string]any, error) {
	switch list := endpointOption(p, "peers").(type) {
	case nil:
		return nil, nil
	case []map[string]any:
		return list, nil
	case []any:
		items := make([]map[string]any, 0, len(list))
		for _, entry := range list {
			peer, ok := entry.(map[string]any)
			if !ok {
				return nil, errors.New("WireGuard 节点的 peers 项必须为对象")
			}
			items = append(items, peer)
		}
		return items, nil
	default:
		return nil, errors.New("WireGuard 节点的 peers 必须为列表")
	}
}

// dialEndpoints are the endpoints the core dials for a node: the node
// itself, or a WireGuard node's peers. Mihomo uses the peers instead of the
// top-level server whenever peers is not empty, and all peers of a node
// share its one dialer (dialer-proxy, interface-name). Malformed peers give
// no endpoint.
func dialEndpoints(p map[string]any) []map[string]any {
	if endpointOption(p, "type") == "wireguard" {
		if peers, err := wireGuardPeers(p); err != nil || len(peers) > 0 {
			return peers
		}
	}
	return []map[string]any{p}
}

// nodeServers are the servers of dialEndpoints, trimmed, without empty ones.
func nodeServers(p map[string]any) []string {
	endpoints := dialEndpoints(p)
	servers := make([]string, 0, len(endpoints))
	for _, endpoint := range endpoints {
		host, _ := endpointOption(endpoint, "server").(string)
		if host = strings.TrimSpace(host); host != "" {
			servers = append(servers, host)
		}
	}
	return servers
}

// SingleAddress is the one endpoint the local node editor can change without
// choosing among WireGuard peers: ok is false for a node with several peers
// or malformed ones. It never returns the configuration map itself.
func (n Node) SingleAddress() (server string, port any, ok bool) {
	endpoints := dialEndpoints(n.Config)
	if len(endpoints) != 1 || endpoints[0] == nil {
		return "", nil, false
	}
	endpoint := endpoints[0]
	server, _ = endpointOption(endpoint, "server").(string)
	return server, endpointOption(endpoint, "port"), true
}

// SetNodeAddress changes only the address of n, a node of an already loaded
// local source: its server and port, or those of its one WireGuard peer,
// checked by NormalizeNodeAddress. Credentials and other options stay. An
// address on this computer is kept only when the node then is an allowed
// relay, as import keeps one.
func (s Store) SetNodeAddress(n Node, server string, port int) error {
	endpoints := dialEndpoints(n.Config)
	switch {
	case len(endpoints) > 1:
		return fmt.Errorf("节点 %q 有 %d 个 WireGuard 对端，请用 YAML 更新此来源来修改地址；节点未改动", n.Name, len(endpoints))
	case len(endpoints) == 0 || endpoints[0] == nil:
		return fmt.Errorf("节点 %q 的 WireGuard peers 格式无效，请用 YAML 更新此来源；节点未改动", n.Name)
	}
	server, err := NormalizeNodeAddress(server, port)
	if err != nil {
		return err
	}
	endpoint := endpoints[0]
	if err := normalizeImportKeys(endpoint, "server", "port"); err != nil {
		return err
	}
	if local := newLocalServers(); local.contains(server) {
		updated := maps.Clone(endpoint)
		updated["server"], updated["port"] = server, port
		if !s.relays().relay(updated) {
			return ErrLocalProxyNode
		}
	}
	endpoint["server"], endpoint["port"] = server, port
	return nil
}
