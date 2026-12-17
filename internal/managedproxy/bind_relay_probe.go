package managedproxy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

// The A/B dial (design: 判定). On one interface and to one target:
//   - A binds the interface only, as the core does;
//   - B binds the interface and its IPv4 source address, as the relay does.
//
// The relay is needed only when A fails the way #777/#1163 describe, B
// connects, both twice, and the interface and its address stayed the same
// throughout. Anything else, both failing, both working, A failing some
// other way, the network changing midway, says no: the mode must never
// start by mistake.

// BindRelayProbe is one A/B decision.
type BindRelayProbe struct {
	Needed bool
	// Why names the outcome for the diagnostics log, never shown as is.
	Why string
}

// bindRelayDial dials target with the interface bound, and the source
// address as well when withSource. Tests replace it.
var bindRelayDial = func(ctx context.Context, iface *net.Interface, source netip.Addr, withSource bool, target netip.AddrPort) error {
	d := net.Dialer{Timeout: 5 * time.Second, Control: bindControl(iface)}
	if withSource {
		d.LocalAddr = &net.TCPAddr{IP: source.AsSlice()}
	}
	c, err := d.DialContext(ctx, "tcp4", target.String())
	if err == nil {
		_ = c.Close()
	}
	return err
}

// bindRelayInterface reads the interface and its IPv4; tests replace it.
var bindRelayInterface = interfaceIPv4

// ProbeBindRelay decides on iface against targets (public addresses the
// core dials: its node DNS servers, its first hops), the first that gives a
// clear answer deciding.
func ProbeBindRelay(ctx context.Context, name string, targets []netip.AddrPort) BindRelayProbe {
	if !bindRelaySupported {
		return BindRelayProbe{Why: "unsupported"}
	}
	before, source, err := bindRelayInterface(name)
	if err != nil {
		return BindRelayProbe{Why: "no-address"}
	}
	for _, target := range targets {
		if !target.Addr().Is4() || !publicNodeAddr(target.Addr()) {
			continue
		}
		plainFailed, boundWorked := 0, 0
		for range 2 {
			a := bindRelayDial(ctx, before, source, false, target)
			b := bindRelayDial(ctx, before, source, true, target)
			if a != nil && bindRelayFailureQualifies(a) {
				plainFailed++
			}
			if b == nil {
				boundWorked++
			}
			if a == nil && b == nil {
				return BindRelayProbe{Why: "both-work"}
			}
		}
		after, sourceAfter, err := bindRelayInterface(name)
		if err != nil || after.Index != before.Index || sourceAfter != source {
			return BindRelayProbe{Why: "interface-changed"}
		}
		if plainFailed == 2 && boundWorked == 2 {
			return BindRelayProbe{Needed: true, Why: "plain-refused-bound-works"}
		}
		if boundWorked == 0 {
			continue // this target is down for both: ask the next one
		}
		return BindRelayProbe{Why: "inconsistent"}
	}
	return BindRelayProbe{Why: "no-answer"}
}

func dialTimedOut(err error) bool {
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout() || errors.Is(err, context.DeadlineExceeded)
}

// BindRelayProbeTargets are the public IPv4 endpoints the runtime config at
// configPath dials directly: numeric node DNS servers first (TCP 443 for
// DoH, 53 otherwise), then numeric nodes.
func BindRelayProbeTargets(configPath string) []netip.AddrPort {
	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil
	}
	var config struct {
		DNS struct {
			Default []string `yaml:"default-nameserver"`
			Proxy   []string `yaml:"proxy-server-nameserver"`
		} `yaml:"dns"`
		Proxies []map[string]any `yaml:"proxies"`
	}
	if yaml.Unmarshal(data, &config) != nil {
		return nil
	}
	var targets []netip.AddrPort
	add := func(host, port string) {
		addr, err := netip.ParseAddr(host)
		p, perr := strconv.Atoi(port)
		if err == nil && perr == nil && addr.Is4() && publicNodeAddr(addr) {
			if t := netip.AddrPortFrom(addr, uint16(p)); !slices.Contains(targets, t) {
				targets = append(targets, t)
			}
		}
	}
	for _, raw := range append(config.DNS.Proxy, config.DNS.Default...) {
		raw, _, _ = strings.Cut(strings.TrimSpace(raw), "#")
		if target, ok := dnsTarget(raw); ok {
			host, port, _ := net.SplitHostPort(target)
			add(host, port)
		}
	}
	for _, node := range config.Proxies {
		if dialer, _ := node["dialer-proxy"].(string); dialer != "" && dialer != BindRelayName {
			continue
		}
		// A WireGuard node dials its peers, not its top-level server.
		for _, endpoint := range dialEndpoints(node) {
			server, _ := endpointOption(endpoint, "server").(string)
			add(strings.TrimSpace(server), portString(endpointOption(endpoint, "port")))
		}
	}
	return targets
}
