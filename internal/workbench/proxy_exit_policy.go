package workbench

import (
	"cmp"
	"context"
	"maps"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// config.json owns the active policy; the node manager stores inactive policies
// for restoration on selection. Always snapshot the latest active settings.
// sameExit: both nodes are one exit of Ferry's, over two protocols
// (ferrySameExit). It keeps its rule: a search that goes from one to the other
// by itself would take the exit wherever it is.
func selectProxyExitPolicy(next *managedproxy.Store, previous managedproxy.Store, active cage.ExitPolicy, explicit, sameExit bool) cage.ExitPolicy {
	policies := make(map[string]cage.ExitPolicy, len(next.ExitPolicies)+1)
	for id, policy := range next.ExitPolicies {
		policies[id] = policy
	}
	next.ExitPolicies = policies
	_, owned := previous.ExitPolicies[previous.Selected]
	if owned {
		policies[previous.Selected] = active
	}
	left := managedproxy.Store{Selected: previous.Selected, ReplacedExits: next.ReplacedExits}
	if _, waits := left.ReplacedExits[left.Selected]; waits && !left.AwaitsBinding(active.Normalized()) {
		// That exit has gone by another rule since: the one to restore.
		next.ReplacedExits = maps.Clone(next.ReplacedExits)
		delete(next.ReplacedExits, left.Selected)
		policies[left.Selected] = active
	}
	if !explicit {
		if rule := next.FollowedRule; rule != nil {
			policies[next.Selected] = *rule
			return *rule
		}
		return active
	}
	if sameExit {
		next.ReplacedExits = maps.Clone(next.ReplacedExits)
		if rule, waits := next.ReplacedExits[previous.Selected]; waits {
			next.ReplacedExits[next.Selected] = rule
			return active
		}
		delete(next.ReplacedExits, next.Selected)
		policies[next.Selected] = active
		return active
	}
	waiting, waits := next.ReplacedExits[next.Selected]
	if previous.Selected == next.Selected && (owned || waits) {
		return active
	}
	if waits {
		return waiting
	}
	policy, exists := policies[next.Selected]
	if !exists {
		// Legacy global anchors cannot be assigned to a node whose identity was
		// never recorded. Keep the selected mode and scope for its first binding.
		policy = cage.ExitPolicy{Mode: active.Mode, Scope: active.Scope}.Normalized()
	}
	policies[next.Selected] = policy
	return policy
}

// followExitPolicy keeps active, the exit rule in use, with the exit after an
// update of the Ferry source turned the node old into now. A renamed exit keeps
// its rule. A static rule stays with an exit that was replaced, too: it goes on
// naming the old address, which holds the network closed, and next says so
// (ReplacedExits) until the exit is bound (rebindReplacedExit). Applying the
// route again by hand finds it there: a retry must not bind the exit as one
// chosen for the first time, in any country.
// Where Ferry decides the exit (managed), a dynamic rule stays with a replaced
// one as a rule for its country: the organisation may move the exit within it.
// country is where the old one was, for a rule that names none.
func followExitPolicy(next *managedproxy.Store, old, now managedproxy.Node, active cage.ExitPolicy, managed bool, country string) {
	set := func(rules *map[string]cage.ExitPolicy, rule cage.ExitPolicy) {
		changed := maps.Clone(*rules)
		if changed == nil {
			changed = map[string]cage.ExitPolicy{}
		}
		delete(changed, old.ID)
		changed[now.ID] = rule
		*rules = changed
	}
	if ferryExitReplaced(old, now) {
		rule := active.Normalized()
		if rule.Scope != "any" {
			country = cmp.Or(rule.CountryCode, country)
		}
		switch {
		case rule.Mode == "static" && rule.IP != "":
			set(&next.ReplacedExits, rule)
		case managed && rule.Mode == "dynamic" && country != "":
			rule = cage.ExitPolicy{Mode: "dynamic", Scope: "country", CountryCode: country}
			set(&next.ExitPolicies, rule)
			next.FollowedRule = &rule
		}
		return
	}
	if now.ID == old.ID {
		return
	}
	if _, owned := next.ExitPolicies[old.ID]; owned {
		set(&next.ExitPolicies, active)
	}
	if rule, waits := next.ReplacedExits[old.ID]; waits {
		set(&next.ReplacedExits, rule)
	}
}

// exitCountry is where the exit in use was last seen, "" when not known: Ferry's
// where it last passed a check (noteFerryExit), also before a restart.
func (s *Server) exitCountry(node string) string {
	if seen := loadFerryState(s.profile).ExitSeen; seen != nil && seen.Node == node {
		return seen.Country
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.location == nil {
		return ""
	}
	return s.location.CountryCode
}

// exitAwaitsBinding says cfg's static rule still names the address of an exit
// Ferry replaced with the one in use.
func (s *Server) exitAwaitsBinding(cfg cage.Config) bool {
	p, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	return err == nil && p.AwaitsBinding(cfg.ExitPolicy.Normalized())
}

// locateReplacedExit looks up where the exit Ferry replaced was, through the
// new one. Tests replace it.
var locateReplacedExit = probeLocationForIP

// rebindReplacedExit binds a static rule to loc, the exit measured now, when
// Ferry put that in the place of the exit the rule names and both are in the
// same country. It returns the configuration in force, and whether that is a
// new one: with a new revision, as an apply gives, or the running environment
// would not take another address. An error says why the exit is not bound; the
// rule then stays as it is.
func (s *Server) rebindReplacedExit(ctx context.Context, cfg cage.Config, loc Location) (cage.Config, bool, error) {
	p, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	if err != nil {
		return cfg, false, err
	}
	rule := cfg.ExitPolicy.Normalized()
	observed := loc.exitLocation()
	if state, _ := exitpolicy.CheckExitCountry(loc.IP, &observed); !p.AwaitsBinding(rule) || state != cage.CheckPassed {
		return cfg, false, nil
	}
	if loc.IP != rule.IP {
		if err := s.replacedExitElsewhere(ctx, cfg, rule.IP, loc); err != nil {
			return cfg, false, err
		}
	}
	if p.ExitPolicies == nil {
		p.ExitPolicies = map[string]cage.ExitPolicy{}
	}
	delete(p.ReplacedExits, p.Selected)
	old, same := cfg, loc.IP == rule.IP
	rule.IP = loc.IP
	p.ExitPolicies[p.Selected] = rule
	if same {
		return cfg, false, p.Save(s.profile) // The same address behind another node.
	}
	p.Revision = managedproxy.Token()
	cfg.ExitPolicy, cfg.ProxyRevision = rule, p.Revision
	if err := writePrivate(s.configPath, cfg); err != nil {
		return old, false, err
	}
	if err := p.Save(s.profile); err != nil {
		_ = writePrivate(s.configPath, old)
		return old, false, err
	}
	return cfg, true, nil
}

// replacedExitElsewhere is why loc, the new exit, is not known to be in the
// country of ip, the address of the exit it replaced; nil when it is. The old
// one is where it was when it last passed, else where a location provider puts
// it now, the one that placed the new exit first. The answer is final only when
// one provider places both: two can disagree about the same address.
func (s *Server) replacedExitElsewhere(ctx context.Context, cfg cage.Config, ip string, loc Location) error {
	here := func(country string) bool { return strings.EqualFold(country, loc.CountryCode) }
	old, remembered := s.exitPlacements.Get(ip)
	if remembered && here(old.CountryCode) {
		return nil
	}
	unknown := func(reason string, cause error) error {
		next := "重新检测；仍失败时在「IP 变化规则」里重新绑定"
		if s.askFerryExit(cfg, "", loc.CountryCode) {
			next = "重新检测；仍失败时在「网络与代理」确认新出口"
		}
		return usererror.Because(reason, next, cause, usererror.ToolRecheck, usererror.ToolSettingsNetwork)
	}
	if !remembered || old.Source != loc.Source {
		s.mu.Lock()
		options := s.preferences.locationOptions()
		s.mu.Unlock()
		options.First = func(string) string { return loc.Source }
		found, err := locateReplacedExit(ctx, cfg, ip, options)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || found.CountryCode == "" {
			return unknown("原因是 Ferry 换了出口，查不到原来绑定的静态 IP 在哪个国家或地区", err)
		}
		if !remembered && here(found.CountryCode) {
			return nil
		}
		old = found.exitLocation()
	}
	if here(old.CountryCode) || old.Source != loc.Source {
		return unknown("原因是 Ferry 换了出口，定位服务对新旧出口所在国家或地区的回答不一致", nil)
	}
	if !s.askFerryExit(cfg, old.CountryCode, loc.CountryCode) {
		return exitRefused{usererror.Because("原因是"+cage.MovedExit(old.CountryCode, loc.CountryCode), "换一个出口，或在「IP 变化规则」里重新绑定", nil, usererror.ToolSettingsNetwork)}
	}
	return ferryMovedFailure(old.CountryCode, loc.CountryCode)
}

// Save a user-confirmed or first-use binding with the applied final exit. If the
// node store cannot be saved, restore the active configuration as well.
func (s *Server) saveExitPolicyConfig(cfg cage.Config) error {
	old, err := loadConfig(s.configPath)
	if err != nil {
		return err
	}
	p, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	if err != nil {
		return err
	}
	if p.ExitPolicies == nil {
		p.ExitPolicies = map[string]cage.ExitPolicy{}
	}
	if rule := cfg.ExitPolicy.Normalized(); p.AwaitsBinding(rule) {
		p.ReplacedExits[p.Selected] = rule
	} else {
		// The exit's own rule: the user bound it, or took another kind.
		p.ExitPolicies[p.Selected] = cfg.ExitPolicy
		delete(p.ReplacedExits, p.Selected)
	}
	if err := writePrivate(s.configPath, cfg); err != nil {
		return err
	}
	if err := p.Save(s.profile); err != nil {
		_ = writePrivate(s.configPath, old)
		return err
	}
	return nil
}
