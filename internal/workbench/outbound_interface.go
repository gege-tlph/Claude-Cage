package workbench

import (
	"context"
	"net/http"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
)

// The network card the proxy core binds to (D31, #1595): automatic, or one
// card chosen by hand in the advanced network settings. A card chosen by
// hand is the only one used; when it cannot be used the network stays
// closed with its failure, and the automatic rebind (D18) waits for that
// card alone, since physicalProxyInterface keeps answering with it.

var (
	listProxyInterfaces  = managedproxy.ListPhysicalInterfaces
	reapplyAfterSettings = (*Server).reapplyNodeAfterSettings
)

// reapplyNodeAfterSettings applies the applied node again inside the
// settings job, so the core binds the card now chosen, or leaves the
// interface-binding compatibility mode just turned off. Without an applied
// node, or with the environment stopped, the next start does it.
func (s *Server) reapplyNodeAfterSettings() error {
	cfg, err := loadConfig(s.configPath)
	if err != nil {
		return err
	}
	p, err := managedproxy.Applied(s.profile, cfg.ProxyURL, cfg.ProxyRevision)
	if err != nil || !s.proxyCoreWanted() {
		return nil
	}
	return s.applyAutomatically(p, cfg)
}

// outboundInterfaceSwitched follows a saved change of the card: the
// binding check and the failed-rebind wait no longer hold. It reports
// whether the node needs to be applied again.
func (s *Server) outboundInterfaceSwitched(old, next Preferences) bool {
	if old.OutboundInterface == next.OutboundInterface {
		return false
	}
	managedproxy.SetOutboundInterface(next.OutboundInterface)
	s.invalidateProxyBindingCheck()
	s.mu.Lock()
	s.proxyNetworkFailures, s.proxyNetworkFailedOn, s.proxyNetworkRetry = 0, "", time.Time{}
	s.mu.Unlock()
	return true
}

type networkInterfacesView struct {
	Current    string                     `json:"current"`
	Interfaces []managedproxy.PhysicalNIC `json:"interfaces"`
}

// networkInterfaces lists the physical cards for the setting. It only reads
// the system's state: no probe, no change.
func (s *Server) networkInterfaces(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	cards, err := listProxyInterfaces(ctx)
	if err != nil {
		requestError(w, err)
		return
	}
	if cards == nil {
		cards = []managedproxy.PhysicalNIC{}
	}
	jsonReply(w, networkInterfacesView{Current: s.currentProxyInterface(ctx), Interfaces: cards})
}

// currentProxyInterface is the card the core is bound to, else the one it
// would bind to now, else empty.
func (s *Server) currentProxyInterface(ctx context.Context) string {
	bound, err := managedproxy.BoundInterface(filepath.Join(managedproxy.Dir(s.profile), "config.yaml"))
	if err == nil && bound != "" {
		return bound
	}
	if name, err := physicalProxyInterface(ctx); err == nil {
		return name
	}
	return ""
}
