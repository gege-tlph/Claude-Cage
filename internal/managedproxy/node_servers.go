package managedproxy

import (
	"errors"
	"fmt"
	"maps"
	"strings"
)

// Older imports kept Mihomo's case-insensitive spelling of peer fields.
func endpointOption(p map[string]any, key string) any {
	if v, ok := p[key]; ok {
		return v
	}
	for k, v := range p {
		if strings.EqualFold(k, key) {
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
	if p["type"] == "wireguard" {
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
// local source: its server and port, or those of its one WireGuard peer.
// Credentials and other options stay. An address on this computer is kept
// only when the node then is an allowed relay, as import keeps one.
func (s Store) SetNodeAddress(n Node, server string, port int) error {
	endpoints := dialEndpoints(n.Config)
	switch {
	case len(endpoints) > 1:
		return fmt.Errorf("节点 %q 有 %d 个 WireGuard 对端，请用 YAML 更新此来源来修改地址；节点未改动", n.Name, len(endpoints))
	case len(endpoints) == 0 || endpoints[0] == nil:
		return fmt.Errorf("节点 %q 的 WireGuard peers 格式无效，请用 YAML 更新此来源；节点未改动", n.Name)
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
