package workbench

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// hostGrants remembers what the user allowed for good: a plugin's tools, or
// commands in a project. A grant lasts until the user takes it back, the
// plugin is removed, or the plugin comes to declare a permission it did not
// have when the user agreed.
type hostGrants struct {
	path string
	mu   sync.Mutex
	// loaded is false until the file has been read.
	loaded bool
	grants map[string]hostGrant
}

type hostGrant struct {
	// Permissions are those the plugin declared when the user agreed.
	Permissions []string  `json:"permissions,omitempty"`
	Granted     time.Time `json:"granted"`
}

const (
	hostGrantPlugin  = "plugin:"
	hostGrantProject = "project:"
	// A plugin shared with a remote host is agreed to separately from its use
	// by the assistant on this computer: neither answer stands for the other.
	hostGrantRemotePlugin = "remote-plugin:"
)

// load reads the file every time. More than one store can point at the same
// file, and a cached copy would write back over what the other one saved.
func (g *hostGrants) load() {
	g.loaded, g.grants = true, map[string]hostGrant{}
	data, err := os.ReadFile(g.path)
	if err != nil {
		return
	}
	var file struct {
		Grants map[string]hostGrant `json:"grants"`
	}
	// A file that cannot be read grants nothing.
	if json.Unmarshal(data, &file) == nil && file.Grants != nil {
		g.grants = file.Grants
	}
}

func (g *hostGrants) save() error {
	return writePrivate(g.path, struct {
		Version int                  `json:"version"`
		Grants  map[string]hostGrant `json:"grants"`
	}{1, g.grants})
}

// allowed reports whether key was granted and still covers permissions.
func (g *hostGrants) allowed(key string, permissions []string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	grant, found := g.grants[key]
	return found && grant.covers(permissions)
}

// covers reports whether the user agreed to every one of permissions.
func (grant hostGrant) covers(permissions []string) bool {
	for _, permission := range permissions {
		if !slices.Contains(grant.Permissions, permission) {
			return false
		}
	}
	return true
}

func (g *hostGrants) grant(key string, permissions []string) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	g.grants[key] = hostGrant{Permissions: slices.Clone(permissions), Granted: time.Now().UTC().Truncate(time.Second)}
	return g.save()
}

// revoke takes back the grant for key.
func (g *hostGrants) revoke(key string) error {
	return g.remove(func(name string) bool { return name == key })
}

// revokePlugin takes back every grant for a plugin, local and remote.
func (g *hostGrants) revokePlugin(name string) error {
	return g.remove(func(key string) bool { return key == hostGrantPlugin+name || key == hostGrantRemotePlugin+name })
}

// revokeHostMode takes back host mode's grant and every project's grant for
// commands from before host mode.
func (g *hostGrants) revokeHostMode() error {
	return g.remove(func(name string) bool {
		return name == hostGrantPlugin+hostCommandsPlugin || strings.HasPrefix(name, hostGrantProject)
	})
}

// revokeProjects takes back every project's grant for commands.
func (g *hostGrants) revokeProjects() error {
	return g.remove(func(name string) bool { return strings.HasPrefix(name, hostGrantProject) })
}

func (g *hostGrants) remove(match func(string) bool) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	changed := false
	for name := range g.grants {
		if match(name) {
			delete(g.grants, name)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	return g.save()
}

// projects are the folders in which commands are always allowed.
func (g *hostGrants) projects() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	projects := []string{}
	for name := range g.grants {
		if project, found := strings.CutPrefix(name, hostGrantProject); found {
			projects = append(projects, project)
		}
	}
	sort.Strings(projects)
	return projects
}

// hostGrantView is one "always allow" as the plugin settings page lists it.
// Kind is host-mode, plugin, remote-plugin (a remote host using a plugin of
// this computer) or project; Name is the plugin, or the project's folder.
// State is empty for a grant in force. Otherwise the grant allows nothing
// now and is listed to be taken back: "stale" when the plugin came to
// declare a permission the user did not agree to, "missing" when the plugin
// is not installed, "legacy" for a project's grant from before host mode.
type hostGrantView struct {
	Key         string    `json:"key"`
	Kind        string    `json:"kind"`
	Name        string    `json:"name"`
	Permissions []string  `json:"permissions"`
	Granted     time.Time `json:"granted"`
	State       string    `json:"state,omitempty"`
}

var hostGrantKinds = map[string]int{"host-mode": 0, "plugin": 1, "remote-plugin": 2, "project": 3}

// views lists the grants whose keys match, host mode first, then by kind and
// name. declared are the permissions each installed plugin declares now.
func (g *hostGrants) views(declared map[string][]string, match func(string) bool) []hostGrantView {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	state := func(grant hostGrant, name string) string {
		permissions, installed := declared[name]
		switch {
		case !installed:
			return "missing"
		case !grant.covers(permissions):
			return "stale"
		}
		return ""
	}
	views := []hostGrantView{}
	for key, grant := range g.grants {
		if match != nil && !match(key) {
			continue
		}
		view := hostGrantView{Key: key, Permissions: slices.Clone(grant.Permissions), Granted: grant.Granted}
		if view.Permissions == nil {
			view.Permissions = []string{}
		}
		if key == hostGrantPlugin+hostCommandsPlugin {
			view.Kind, view.Name = "host-mode", hostCommandsPlugin
			if !grant.covers(hostCommandsPermissions) {
				view.State = "stale"
			}
		} else if name, found := strings.CutPrefix(key, hostGrantPlugin); found {
			view.Kind, view.Name, view.State = "plugin", name, state(grant, name)
		} else if name, found := strings.CutPrefix(key, hostGrantRemotePlugin); found {
			view.Kind, view.Name, view.State = "remote-plugin", name, state(grant, name)
		} else if project, found := strings.CutPrefix(key, hostGrantProject); found {
			view.Kind, view.Name, view.State = "project", project, "legacy"
		} else {
			continue
		}
		views = append(views, view)
	}
	sort.Slice(views, func(i, j int) bool {
		if a, b := hostGrantKinds[views[i].Kind], hostGrantKinds[views[j].Kind]; a != b {
			return a < b
		}
		return views[i].Name < views[j].Name
	})
	return views
}

// has reports whether key is written down.
func (g *hostGrants) has(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.load()
	_, found := g.grants[key]
	return found
}

// installedPluginPermissions are the permissions each plugin in dir
// declares, by name.
func installedPluginPermissions(dir string) map[string][]string {
	declared := map[string][]string{}
	entries, _ := os.ReadDir(dir)
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		manifest, err := hostbridge.LoadManifest(filepath.Join(dir, entry.Name()))
		if err == nil && manifest.Name == entry.Name() {
			declared[manifest.Name] = manifest.Permissions
		}
	}
	return declared
}

// revokeHostGrant takes back one "always allow" from the plugin settings page.
// A plugin's tools are started again, as when it is taken back on the plugin
// page; a remote host's use of a plugin here is asked about again at once.
func (s *Server) revokeHostGrant(key string) error {
	grants := s.hostGrantStore()
	if !grants.has(key) {
		return errors.New("没有找到这项授权")
	}
	// Stop first, as setHostPluginAlways: allowed calls end even when the
	// grant cannot be taken back.
	if !strings.HasPrefix(key, hostGrantRemotePlugin) {
		s.closeHostTools()
	}
	return grants.revoke(key)
}

// clientPluginGrants lists, and takes back, the remote hosts' use of this
// computer's plugins while a remote host is selected: the workload's own
// list is the remote host's.
func (s *Server) clientPluginGrants(w http.ResponseWriter, r *http.Request) {
	grants := &hostGrants{path: filepath.Join(s.hostViewProfile(), "host-grants.json")}
	remoteOnly := func(key string) bool { return strings.HasPrefix(key, hostGrantRemotePlugin) }
	reply := func() {
		jsonReply(w, map[string]any{"grants": grants.views(installedPluginPermissions(filepath.Join(s.hostViewProfile(), "plugins")), remoteOnly)})
	}
	switch r.Method {
	case http.MethodGet:
		reply()
	case http.MethodPost:
		if !s.hasTrustedView(r) {
			http.Error(w, "请在本机 Cage lite 窗口撤销授权", http.StatusForbidden)
			return
		}
		var in struct {
			Revoke string `json:"revoke"`
		}
		if !readJSON(w, r, &in, 8<<10) {
			return
		}
		if !remoteOnly(in.Revoke) || !grants.has(in.Revoke) {
			http.Error(w, "没有找到这项授权", http.StatusNotFound)
			return
		}
		if err := grants.revoke(in.Revoke); err != nil {
			requestError(w, err)
			return
		}
		reply()
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) hostGrantStore() *hostGrants {
	s.hostGrantsOnce.Do(func() { s.hostGrants = &hostGrants{path: filepath.Join(s.profile, "host-grants.json")} })
	return s.hostGrants
}
