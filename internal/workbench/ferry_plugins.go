package workbench

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// The organisation behind Ferry can turn plugins off for its employees. Each
// answer of Ferry names them; an answer that names none turns none off. A
// plugin turned off keeps its files, its settings and the user's own switch.
//
// This keeps honest people from an accident. It is no barrier: Cage's source
// is open.

// ferryPluginPolicy names what is turned off: plugins, and the two below.
type ferryPluginPolicy struct {
	Off []string `json:"off"`
}

const (
	// companyExportOff is the migration plugin's export; its import stays.
	companyExportOff = hostbridge.MigrationPlugin + ".export"
	// companyHostOther is every plugin that runs on this computer and is
	// neither the application's own nor on the community list.
	companyHostOther = "host.other"
	companyOffMax    = 200
)

var (
	companyPluginID  = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)
	errCompanyExport = usererror.Fail("导出账号数据", "原因是公司已停用导出", "联系公司的管理员", nil)
)

// clean keeps the names that can be one. Host mode is not the organisation's
// to turn off.
func (p *ferryPluginPolicy) clean() *ferryPluginPolicy {
	if p == nil {
		return nil
	}
	off := slices.DeleteFunc(slices.Clone(p.Off), func(id string) bool { return id == hostCommandsPlugin || !companyPluginID.MatchString(id) })
	slices.Sort(off)
	if off = slices.Compact(off); len(off) == 0 {
		return nil
	}
	return &ferryPluginPolicy{Off: off[:min(len(off), companyOffMax)]}
}

func (p *ferryPluginPolicy) equal(other *ferryPluginPolicy) bool {
	return (p == nil) == (other == nil) && (p == nil || slices.Equal(p.Off, other.Off))
}

// companyOff is what the organisation has turned off now. Signed out of Ferry
// it stays off while one of the organisation's Claude accounts is signed in
// in the environment, or signing out would be the way to export it.
func (s *Server) companyOff() []string {
	state := loadFerryState(s.profile)
	if state.Plugins == nil {
		return nil
	}
	if state.Session == "" {
		accounts, err := s.loadClaudeAccounts()
		if err == nil && !slices.ContainsFunc(environmentLogins(accounts), func(login agentLogin) bool { return state.Telemetry.lists(login.Email) }) {
			return nil
		}
	}
	return state.Plugins.Off
}

// companyPluginsOff are the plugins turned off, by name.
func (s *Server) companyPluginsOff() []string {
	off := s.companyOff()
	names := slices.DeleteFunc(slices.Clone(off), func(id string) bool { return id == companyExportOff || id == companyHostOther })
	if slices.Contains(off, companyHostOther) {
		names = append(names, s.hostPluginsOfOthers()...)
	}
	slices.Sort(names)
	return slices.Compact(names)
}

// hostPluginsOfOthers are the installed plugins companyHostOther means: none
// until the community list was read once.
func (s *Server) hostPluginsOfOthers() []string {
	cache := &s.hostMarket
	cache.mu.Lock()
	s.loadHostMarketLocked()
	entries, known := cache.entries, !cache.fetched.IsZero()
	cache.mu.Unlock()
	if !known {
		return nil
	}
	folders, _ := os.ReadDir(s.hostPluginDir())
	var names []string
	for _, folder := range folders {
		name := folder.Name()
		if !folder.IsDir() || strings.HasPrefix(name, ".") || name == hostbridge.MigrationPlugin {
			continue
		}
		manifest, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), name))
		if err != nil || manifest.Kind == hostbridge.KindGuest {
			continue
		}
		_, own := hostbridge.DefaultPluginByName(name)
		if !own && !slices.ContainsFunc(entries, func(e hostbridge.MarketEntry) bool { return e.Name == name }) {
			names = append(names, name)
		}
	}
	return names
}

// companyPluginRefused is why a plugin cannot be turned on or installed.
func (s *Server) companyPluginRefused(action, name string) *usererror.Failure {
	if name == "" || !slices.Contains(s.companyPluginsOff(), name) {
		return nil
	}
	return usererror.Fail(action, "原因是公司已停用这个插件", "联系公司的管理员", nil)
}

// companyPluginsSync brings the running plugins in line with what is turned
// off now: after an answer of Ferry, and twice a minute for what changes
// without one (an account signed out, the community list read).
func (s *Server) companyPluginsSync() {
	if s.clientOnly || s.profile == "" {
		return
	}
	if slices.Contains(s.companyOff(), companyHostOther) {
		s.readMarketOnce()
	}
	if s.companyPluginsSettled() || !s.companySyncing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer s.companySyncing.Store(false)
		if s.waitOpLock(s.lifetimeContext(), false) != nil {
			return
		}
		defer s.op.Unlock()
		s.mu.Lock()
		closing := s.closing
		s.mu.Unlock()
		if closing || s.companyPluginsSettled() {
			return
		}
		diagnostics.Log("info", "host-tools", "plugins turned off by the organisation: "+strings.Join(s.companyPluginsOff(), ","))
		if slices.Contains(s.companyPluginsOff(), hostbridge.MigrationPlugin) {
			_ = s.closeTransfer(false) // One that does work now goes on; the next look ends it.
		}
		s.mu.Lock()
		tools := s.hostTools
		s.mu.Unlock()
		if tools != nil && !slices.Equal(tools.companyOff, s.companyPluginsOff()) {
			s.closeHostTools()
			_ = s.ensureHostTools()
		}
	}()
}

// companyPluginsSettled: what runs is what may run.
func (s *Server) companyPluginsSettled() bool {
	off := s.companyPluginsOff()
	s.mu.Lock()
	tools := s.hostTools
	s.mu.Unlock()
	return (tools == nil || slices.Equal(tools.companyOff, off)) &&
		(!slices.Contains(off, hostbridge.MigrationPlugin) || s.transfer.running() == nil)
}

// readMarketOnce reads the community list in the background if it never was.
func (s *Server) readMarketOnce() {
	cache := &s.hostMarket
	cache.mu.Lock()
	defer cache.mu.Unlock()
	s.loadHostMarketLocked()
	if cache.fetched.IsZero() && cache.reading == nil && !time.Now().Before(cache.retryAt) {
		s.startHostMarketReadLocked()
	}
}
