package workbench

import (
	"context"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// The interface-binding compatibility mode (#777, #1106, #1163). An exit
// probe that saw the core's bound dials fail starts an A/B dial here; only
// its clear answer turns the mode on, and the core is applied again with it.
// The switch in the advanced network settings (BindRelayOff) keeps it off.

type bindRelayCheck struct {
	running bool
	// last: when each interface and network was last checked.
	last map[string]time.Time
}

// bindRelayRecheck: one network is checked again only after this long.
const bindRelayRecheck = 10 * time.Minute

// Tests replace these.
var (
	probeBindRelay        = managedproxy.ProbeBindRelay
	bindRelayProbeTargets = managedproxy.BindRelayProbeTargets
	bindRelayNetwork      = managedproxy.BindRelayNetwork
	reapplyForBindRelay   = (*Server).restartProxyCoreForBindRelay
)

// bindRelaySuspected runs on an exit probe's report, off its goroutine.
func (s *Server) bindRelaySuspected() {
	s.mu.Lock()
	off := s.preferences.BindRelayOff || s.closing
	s.mu.Unlock()
	if off {
		return
	}
	configPath := filepath.Join(managedproxy.Dir(s.profile), "config.yaml")
	bound, err := managedproxy.BoundInterface(configPath)
	if err != nil || bound == "" {
		return
	}
	network := bindRelayNetwork(bound)
	if v, ok := managedproxy.LoadBindRelayVerdict(s.profile); ok && v.Interface == bound && v.Network == network {
		return // already in relay mode here: its failures have other causes
	}
	key := bound + "|" + network
	now := time.Now()
	s.mu.Lock()
	r := &s.bindRelay
	if r.running || now.Sub(r.last[key]) < bindRelayRecheck {
		s.mu.Unlock()
		return
	}
	if r.last == nil {
		r.last = map[string]time.Time{}
	}
	r.running, r.last[key] = true, now
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.bindRelay.running = false
		s.mu.Unlock()
	}()

	ctx, cancel := context.WithTimeout(s.operationContext(), 90*time.Second)
	result := probeBindRelay(ctx, bound, bindRelayProbeTargets(configPath))
	cancel()
	diagnostics.Log("info", "proxy", "网卡绑定对照拨号：result="+result.Why)
	if !result.Needed {
		return
	}
	s.mu.Lock()
	off = s.preferences.BindRelayOff || s.closing
	s.mu.Unlock()
	if off {
		return
	}
	if err := managedproxy.SaveBindRelayVerdict(s.profile, managedproxy.BindRelayVerdict{Interface: bound, Network: network, Decided: now}); err != nil {
		diagnostics.Log("warn", "proxy", "网卡绑定兼容模式未能保存判定结果")
		return
	}
	diagnostics.Log("info", "proxy", "网卡绑定兼容模式已启用，正在重新应用当前节点")
	_, _ = s.submitJob("proxy-network", func() error { return reapplyForBindRelay(s) })
}

// bindRelayActive: the core runs with the relay now.
func (s *Server) bindRelayActive() bool {
	v, ok := managedproxy.LoadBindRelayVerdict(s.profile)
	if !ok {
		return false
	}
	bound, err := managedproxy.BoundInterface(filepath.Join(managedproxy.Dir(s.profile), "config.yaml"))
	return err == nil && bound == v.Interface && bindRelayNetwork(bound) == v.Network
}

// bindRelaySwitched follows the switch: turning it off forgets the verdict,
// and a core in relay mode is applied again without it.
func (s *Server) bindRelaySwitched(old, next Preferences) {
	if old.BindRelayOff == next.BindRelayOff || !next.BindRelayOff {
		return
	}
	if _, ok := managedproxy.LoadBindRelayVerdict(s.profile); !ok {
		return
	}
	active := s.bindRelayActive()
	if err := managedproxy.ClearBindRelayVerdict(s.profile); err != nil {
		diagnostics.Log("warn", "proxy", "网卡绑定兼容模式未能清除判定结果")
		return
	}
	if active {
		_, _ = s.submitJob("proxy-network", func() error { return reapplyForBindRelay(s) })
	}
}

// restartProxyCoreForBindRelay applies the applied node again, the core
// running or not, so it starts in the mode the verdict now asks for.
func (s *Server) restartProxyCoreForBindRelay() error {
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return err
	}
	p, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	if err != nil {
		return err
	}
	if !s.proxyCoreWanted() {
		return nil
	}
	return s.applyAutomatically(p, cfg)
}
