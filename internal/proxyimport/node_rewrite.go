package proxyimport

import (
	"fmt"
	"strings"
)

// builtinPolicy names the core's own policies, which are not transit nodes.
func builtinPolicy(name string) bool {
	switch strings.ToUpper(strings.TrimSpace(name)) {
	case "DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL":
		return true
	}
	return false
}

// resolveDialerGroups rewrites a dialer-proxy that names a proxy group to one
// node of that group, because Cage dials a fixed transit hop: the member the
// client saved as the group's choice (selected), else the group's first listed
// member. It returns what it chose for groups with more than one member.
// Groups whose members come only from providers or filters, built-in policies
// and cycles stay unresolved, and the importer then skips the node.
func resolveDialerGroups(proxies []map[string]any, groups []map[string]any, selected map[string]string) []string {
	if len(groups) == 0 {
		return nil
	}
	nodes := map[string]bool{}
	for _, p := range proxies {
		if name, _ := p["name"].(string); name != "" {
			nodes[name] = true
		}
	}
	members := map[string][]string{}
	for _, g := range groups {
		name, _ := g["name"].(string)
		raw, _ := g["proxies"].([]any)
		if name == "" || nodes[name] {
			continue
		}
		var list []string
		for _, m := range raw {
			if s, ok := m.(string); ok && s != "" {
				list = append(list, s)
			}
		}
		members[name] = list
	}
	choose := func(group string) string {
		if pick := selected[group]; pick != "" && !builtinPolicy(pick) && (nodes[pick] || members[pick] != nil) {
			return pick
		}
		for _, m := range members[group] {
			if !builtinPolicy(m) {
				return m
			}
		}
		return ""
	}
	var notes []string
	noted := map[string]bool{}
	for _, p := range proxies {
		dialer, _ := p["dialer-proxy"].(string)
		if dialer == "" || nodes[dialer] {
			continue
		}
		if _, ok := members[dialer]; !ok {
			continue
		}
		target, several, seen := dialer, false, map[string]bool{}
		for range 8 {
			if nodes[target] || seen[target] {
				break
			}
			seen[target] = true
			several = several || len(members[target]) > 1
			target = choose(target)
			if target == "" {
				break
			}
		}
		if !nodes[target] {
			continue
		}
		p["dialer-proxy"] = target
		if several && !noted[dialer] {
			noted[dialer] = true
			notes = append(notes, fmt.Sprintf("中转分组「%s」导入为「%s」", dialer, target))
		}
	}
	return notes
}
