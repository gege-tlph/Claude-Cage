package managedproxy

import (
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

// WireGuard and AmneziaWG configuration files (wg-quick, AmneziaVPN's
// "AmneziaWG native" export) become wireguard nodes of the bundled core
// (Mihomo v1.19.35, adapter/outbound/wireguard.go). Each [Interface] starts
// one node; the [Peer] sections after it are its peers. Only the keys the core
// reads are copied: host-side keys (Table, PreUp/PostUp/PreDown/PostDown,
// SaveConfig, FwMark, ListenPort) and DNS stay out, so the node carries no
// commands, routes or resolvers of its own.

// AmneziaWG [Interface] keys and the core's amnezia-wg-option names. Numbers
// are integers in the core; H1–H4 may be ranges ("100-200") and I1–I5, J1–J3
// are tag strings, all kept as written.
var (
	amneziaIntKeys = map[string]string{
		"jc": "jc", "jmin": "jmin", "jmax": "jmax",
		"s1": "s1", "s2": "s2", "s3": "s3", "s4": "s4",
		"itime": "itime",
	}
	amneziaStringKeys = map[string]string{
		"h1": "h1", "h2": "h2", "h3": "h3", "h4": "h4",
		"i1": "i1", "i2": "i2", "i3": "i3", "i4": "i4", "i5": "i5",
		"j1": "j1", "j2": "j2", "j3": "j3",
	}
	// AmneziaWG 3 keys: the core runs its v3 device only for version 3.
	amneziaV3StringKeys = map[string]string{
		"headerprotectionkey":    "header-protection-key",
		"contentpaddingaddition": "content-padding-addition",
		"rekeyaftertime":         "rekey-after-time",
		"rekeytimeout":           "rekey-timeout",
		"rejectaftertime":        "reject-after-time",
		"keepalivetimeout":       "keepalive-timeout",
		"maxhandshakeattempts":   "max-handshake-attempts",
	}
	amneziaV3BoolKeys = map[string]string{
		"randomtrailers": "random-trailers",
		"disablecookies": "disable-cookies",
	}
)

// wireGuardConfText reports whether data is a WireGuard configuration: a line
// that is exactly [Interface], outside comments.
func wireGuardConfText(data []byte) (string, bool) {
	text := strings.TrimPrefix(strings.ReplaceAll(string(data), "\r\n", "\n"), "\ufeff")
	for _, line := range strings.Split(text, "\n") {
		if strings.EqualFold(confLine(line), "[Interface]") {
			return text, true
		}
	}
	return "", false
}

// confLine drops a comment the way wg-quick does: from the first # on.
func confLine(line string) string {
	if i := strings.IndexByte(line, '#'); i >= 0 {
		line = line[:i]
	}
	return strings.TrimSpace(line)
}

type confSection struct {
	name   string
	values map[string]string
}

// wireGuardConfNodes reads every [Interface] of a configuration as a node.
// A node that cannot be read is kept with its reason, as share links are, so
// the import report counts it.
func wireGuardConfNodes(data []byte) (nodes []map[string]any, reasons []string, ok bool) {
	text, ok := wireGuardConfText(data)
	if !ok {
		return nil, nil, false
	}
	var groups [][]confSection
	var current *confSection
	for _, raw := range strings.Split(text, "\n") {
		line := confLine(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			name := strings.ToLower(strings.TrimSpace(line[1 : len(line)-1]))
			section := confSection{name: name, values: map[string]string{}}
			switch {
			case name == "interface":
				groups = append(groups, []confSection{section})
			case len(groups) > 0:
				groups[len(groups)-1] = append(groups[len(groups)-1], section)
			default:
				// A section before the first [Interface] has no node.
				current = nil
				continue
			}
			group := groups[len(groups)-1]
			current = &group[len(group)-1]
			continue
		}
		if current == nil {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		if !found {
			continue
		}
		key = strings.ToLower(strings.TrimSpace(key))
		value = strings.TrimSpace(value)
		// wg-quick lists repeat AllowedIPs, Address and the like.
		if old, exists := current.values[key]; exists && old != "" {
			value = old + "," + value
		}
		current.values[key] = value
	}
	names := map[string]int{}
	for _, group := range groups {
		node, err := wireGuardConfNode(group)
		if err != nil {
			reasons = append(reasons, err.Error())
		} else {
			reasons = append(reasons, "")
		}
		name := node["name"].(string)
		names[name]++
		if n := names[name]; n > 1 {
			node["name"] = fmt.Sprintf("%s (%d)", name, n)
		}
		nodes = append(nodes, node)
	}
	return nodes, reasons, len(nodes) > 0
}

// wireGuardConfNode converts one [Interface] and its [Peer] sections. The
// node always has a name and type, also when a reason is returned.
func wireGuardConfNode(group []confSection) (map[string]any, error) {
	iface := group[0].values
	var peers []map[string]string
	for _, section := range group[1:] {
		if section.name == "peer" {
			peers = append(peers, section.values)
		}
	}
	p := map[string]any{"type": "wireguard"}
	option := map[string]any{}
	keys := slices.Sorted(maps.Keys(iface))
	for _, key := range keys {
		value := iface[key]
		if value == "" {
			// An empty value is the core's default (omitempty): left out.
			continue
		}
		switch {
		case amneziaIntKeys[key] != "":
			n, err := strconv.ParseInt(value, 10, 64)
			if err != nil || n < 0 || (key != "itime" && n > 1<<31-1) {
				return confNamed(p, group, peers), fmt.Errorf("AmneziaWG 参数 %s 不是非负整数", confKeyName(key))
			}
			if key == "itime" {
				option[amneziaIntKeys[key]] = n
			} else {
				option[amneziaIntKeys[key]] = int(n)
			}
		case amneziaStringKeys[key] != "":
			option[amneziaStringKeys[key]] = value
		case amneziaV3StringKeys[key] != "":
			option[amneziaV3StringKeys[key]] = value
			option["version"] = 3
		case amneziaV3BoolKeys[key] != "":
			on, err := strconv.ParseBool(value)
			if err != nil {
				return confNamed(p, group, peers), fmt.Errorf("AmneziaWG 参数 %s 不是 true 或 false", confKeyName(key))
			}
			if on {
				option[amneziaV3BoolKeys[key]] = true
			}
			option["version"] = 3
		}
	}
	if len(option) > 0 {
		p["amnezia-wg-option"] = option
	}
	confNamed(p, group, peers)
	if key := iface["privatekey"]; key != "" {
		p["private-key"] = key
	}
	for _, address := range splitConfList(iface["address"]) {
		prefix, err := netip.ParsePrefix(address)
		if err != nil {
			addr, addrErr := netip.ParseAddr(address)
			if addrErr != nil {
				return p, errors.New("WireGuard 配置的 Address 不是 IP 地址")
			}
			prefix = netip.PrefixFrom(addr, addr.BitLen())
		}
		field := "ip"
		if prefix.Addr().Unmap().Is6() {
			field = "ipv6"
		}
		if _, exists := p[field]; !exists {
			p[field] = prefix.Addr().Unmap().String()
		}
	}
	if p["ip"] == nil && p["ipv6"] == nil {
		return p, errors.New("WireGuard 配置的 [Interface] 缺少 Address")
	}
	if value := iface["mtu"]; value != "" {
		mtu, err := strconv.Atoi(value)
		if err != nil || mtu < 576 || mtu > 65535 {
			return p, errors.New("WireGuard 配置的 MTU 不在 576–65535 之间")
		}
		p["mtu"] = mtu
	}
	if len(peers) == 0 {
		return p, errors.New("WireGuard 配置缺少 [Peer]")
	}
	converted := make([]map[string]any, 0, len(peers))
	for i, peer := range peers {
		host, port, err := confEndpoint(peer["endpoint"])
		switch {
		case errors.Is(err, errConfEndpointMissing):
			return p, fmt.Errorf("WireGuard 配置第 %d 个 [Peer] 缺少 Endpoint", i+1)
		case errors.Is(err, errConfEndpointPort):
			return p, fmt.Errorf("WireGuard 配置第 %d 个 [Peer] 的 Endpoint 端口不在 1–65535 之间", i+1)
		case err != nil:
			return p, fmt.Errorf("WireGuard 配置第 %d 个 [Peer] 的 Endpoint 不是“主机:端口”", i+1)
		}
		entry := map[string]any{"server": host, "port": port}
		if key := peer["publickey"]; key != "" {
			entry["public-key"] = key
		}
		if key := peer["presharedkey"]; key != "" {
			entry["pre-shared-key"] = key
		}
		if allowed := splitConfList(peer["allowedips"]); len(allowed) > 0 {
			entry["allowed-ips"] = allowed
		}
		// The core has one keepalive for the node; the first peer's wins.
		if value := peer["persistentkeepalive"]; value != "" && p["persistent-keepalive"] == nil {
			if strings.EqualFold(value, "off") {
				value = "0"
			}
			seconds, err := strconv.Atoi(value)
			if err != nil || seconds < 0 || seconds > 65535 {
				return p, fmt.Errorf("WireGuard 配置第 %d 个 [Peer] 的 PersistentKeepalive 不在 0–65535 之间", i+1)
			}
			if seconds > 0 {
				p["persistent-keepalive"] = seconds
			}
		}
		converted = append(converted, entry)
	}
	if len(converted) == 1 {
		// One peer: the core's top-level form, as Clash configurations write it.
		for key, value := range converted[0] {
			p[key] = value
		}
		return p, nil
	}
	list := make([]any, len(converted))
	for i, entry := range converted {
		// The core requires allowed-ips on each listed peer.
		if entry["allowed-ips"] == nil {
			return p, fmt.Errorf("WireGuard 配置第 %d 个 [Peer] 缺少 AllowedIPs", i+1)
		}
		list[i] = entry
	}
	p["peers"] = list
	return p, nil
}

// confNamed names the node after its protocol and first endpoint, the only
// name a configuration file carries. The name is set on p and p returned.
func confNamed(p map[string]any, group []confSection, peers []map[string]string) map[string]any {
	protocol := "WireGuard"
	if _, ok := p["amnezia-wg-option"]; ok || confHasAmnezia(group[0].values) {
		protocol = "AmneziaWG"
	}
	name := protocol
	if len(peers) > 0 {
		if host, port, err := confEndpoint(peers[0]["endpoint"]); err == nil {
			name = protocol + " " + net.JoinHostPort(host, strconv.Itoa(port))
		}
	}
	p["name"] = name
	return p
}

func confHasAmnezia(values map[string]string) bool {
	for key := range values {
		if amneziaIntKeys[key] != "" || amneziaStringKeys[key] != "" || amneziaV3StringKeys[key] != "" || amneziaV3BoolKeys[key] != "" {
			return true
		}
	}
	return false
}

// confKeyName gives a key in the spelling AmneziaWG documents.
func confKeyName(key string) string {
	switch key {
	case "jc":
		return "Jc"
	case "jmin":
		return "Jmin"
	case "jmax":
		return "Jmax"
	case "itime":
		return "Itime"
	case "randomtrailers":
		return "RandomTrailers"
	case "disablecookies":
		return "DisableCookies"
	}
	return strings.ToUpper(key)
}

var (
	errConfEndpointMissing = errors.New("endpoint missing")
	errConfEndpointForm    = errors.New("endpoint is not host:port")
	errConfEndpointPort    = errors.New("endpoint port out of range")
)

func confEndpoint(value string) (string, int, error) {
	if value == "" {
		return "", 0, errConfEndpointMissing
	}
	host, rawPort, err := net.SplitHostPort(value)
	if err != nil || host == "" {
		return "", 0, errConfEndpointForm
	}
	port, err := strconv.Atoi(rawPort)
	if err != nil || port < 1 || port > 65535 {
		return "", 0, errConfEndpointPort
	}
	return host, port, nil
}

func splitConfList(value string) []string {
	var out []string
	for _, item := range strings.Split(value, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}
