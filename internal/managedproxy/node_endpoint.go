package managedproxy

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
)

func nodeUser(id string) string { return "node-" + id }

func (s Store) nodePassword(id string) string {
	mac := hmac.New(sha256.New, []byte(s.Auth))
	mac.Write([]byte(nodeUser(id)))
	return hex.EncodeToString(mac.Sum(nil))
}

// NodeEndpoint uses the same private core as the environment. Each credential
// matches one outbound node, and cannot select the global proxy group.
// An account route through a chosen 前置 (AccountRouteID) has one too.
func (s Store) NodeEndpoint(id string) (string, error) {
	if v, ok := s.accountVia(id); ok {
		if err := s.CheckAccountRoute(v.Exit, v.Via); err != nil {
			return "", err
		}
		return fmt.Sprintf("socks5://%s@127.0.0.1:%d", url.UserPassword(nodeUser(id), s.nodePassword(id)), s.Port), nil
	}
	if _, ok := s.Find(id); !ok {
		return "", ErrAccountExitGone
	}
	// An account always exits through a remote node, never a local relay.
	if s.BlockedNodes()[id] != "" || s.LocalRelay(id) {
		return "", ErrLocalProxyNode
	}
	return fmt.Sprintf("socks5://%s@127.0.0.1:%d", url.UserPassword(nodeUser(id), s.nodePassword(id)), s.Port), nil
}

// RelayEndpoint is the core endpoint of the route without its exit: the
// credentials of the hop before the exit (its 前置). For an auto 前置 there
// that is the node it uses now (active names it from the core's group), or
// its first candidate while the core does not say. ok is false for a route
// of one node, which has no 前置. A local relay as the 前置 (a proxy port
// on this computer the user allowed) is its own address: the core keeps no
// user for it, since it is never an exit, and it is the whole hop (it dials
// through nothing). NodeEndpoint refused it, so Ferry was unreachable with
// 「本机代理端口不能用作节点」 (Ferry audit 12-12 L6).
func (s Store) RelayEndpoint(active func(group string) string) (endpoint string, ok bool, err error) {
	id, ok, err := s.RelayNode(active)
	if err != nil || !ok {
		return "", false, err
	}
	if endpoint, local := s.localRelayEndpoint(id); local {
		return endpoint, true, nil
	}
	endpoint, err = s.NodeEndpoint(id)
	return endpoint, err == nil, err
}

// NodeSite tells which nodes of Ferry's are one exit over two protocols, without
// naming the server: the same machine, and the same name but for the protocol
// Ferry adds to it (「<name> · SS」). Two exits may stand behind one address.
func (s Store) NodeSite(n Node) string {
	mac := hmac.New(sha256.New, []byte(s.Auth))
	mac.Write([]byte("site\x00" + strings.ToLower(fmt.Sprint(n.Config["server"])) + "\x00" + strings.TrimSuffix(n.Name, " · SS")))
	return hex.EncodeToString(mac.Sum(nil)[:6])
}

// HopEndpoint is the core endpoint of one node as a 前置, whether the route goes
// through it or not: the core has a user for every node it can dial.
func (s Store) HopEndpoint(id string) (string, error) {
	if endpoint, local := s.localRelayEndpoint(id); local {
		return endpoint, nil
	}
	return s.NodeEndpoint(id)
}

// RelayNode is the node RelayEndpoint goes through: the hop before the
// exit, an auto 前置's live member. ok is false for a route of one node.
func (s Store) RelayNode(active func(group string) string) (id string, ok bool, err error) {
	if len(s.RouteHops) >= 2 {
		hops, err := s.ResolveRoute()
		if err != nil {
			return "", false, err
		}
		hop := hops[len(hops)-2]
		id := hop.NodeID
		if hop.Relay != nil {
			id = hop.Candidates[0] // ResolveRoute leaves a group one at least
			if now := active(hop.GroupName); slices.Contains(hop.Candidates, now) {
				id = now
			}
		}
		return id, true, nil
	}
	if len(s.Chain) < 2 {
		return "", false, nil
	}
	return s.Chain[len(s.Chain)-2], true, nil
}

// IntermediateEndpoints are the core endpoints of the hops before the exit,
// entry first: what a request through one leaves from is that hop's own exit.
// For an auto 前置 it is the node the group uses now. It fails when a hop has
// none to ask, and is empty for a route of one node.
func (s Store) IntermediateEndpoints(active func(group string) string) ([]string, error) {
	hops, err := s.ResolveRoute()
	if err != nil {
		return nil, err
	}
	var endpoints []string
	for _, hop := range hops[:max(0, len(hops)-1)] {
		id := hop.NodeID
		if hop.Relay != nil {
			if id = active(hop.GroupName); !slices.Contains(hop.Candidates, id) {
				return nil, ErrRelayMemberUnknown
			}
		}
		endpoint, local := s.localRelayEndpoint(id)
		if !local {
			if endpoint, err = s.NodeEndpoint(id); err != nil {
				return nil, err
			}
		}
		endpoints = append(endpoints, endpoint)
	}
	return endpoints, nil
}

// ErrRelayMemberUnknown: the core does not say which node an auto 前置 uses.
var ErrRelayMemberUnknown = errors.New("自动前置当前使用的节点未知")

// ActiveMember names the node a group of the running core uses now, or ""
// when the core does not answer.
func ActiveMember(ctx context.Context, profile, group string) string {
	var pg struct {
		Now string `json:"now"`
	}
	if err := API(ctx, profile, "GET", "/proxies/"+url.PathEscape(group), nil, &pg); err != nil {
		return ""
	}
	return pg.Now
}
