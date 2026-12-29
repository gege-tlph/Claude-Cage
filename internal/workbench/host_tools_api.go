package workbench

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// hostPluginView is one plugin as the plugin page shows it.
type hostPluginView struct {
	Name        string                              `json:"name"`
	DisplayName string                              `json:"display_name,omitempty"`
	Version     string                              `json:"version,omitempty"`
	Description string                              `json:"description,omitempty"`
	I18n        map[string]hostbridge.LocalizedText `json:"i18n,omitempty"`
	Permissions []string                            `json:"permissions"`
	// Categories are the plugin's market sections this application knows.
	Categories []string `json:"categories,omitempty"`
	// Kind is host or guest: where the plugin's programs run.
	Kind          string               `json:"kind,omitempty"`
	Contributes   *hostContributesView `json:"contributes,omitempty"`
	BuiltIn       bool                 `json:"built_in,omitempty"`
	Default       bool                 `json:"default,omitempty"`
	DefaultUpdate string               `json:"default_update,omitempty"`
	// Icon says the plugin has a picture, served by the icon route.
	Icon      bool `json:"icon,omitempty"`
	Supported bool `json:"supported"`
	// Always says calls to the plugin's tools are allowed without asking.
	// AlwaysProjects, for the built-in plugin, are grants for one project
	// each from before host mode. They allow nothing and are listed to be
	// taken back.
	Always         bool     `json:"always"`
	AlwaysProjects []string `json:"always_projects,omitempty"`
	// Enabled is false for a plugin the user turned off, and for one the
	// organisation did (CompanyOff).
	Enabled    bool                    `json:"enabled"`
	CompanyOff bool                    `json:"company_off,omitempty"`
	Loaded     bool                    `json:"loaded"`
	Tools      []hostbridge.ToolInfo   `json:"tools,omitempty"`
	Prompts    []hostbridge.PromptInfo `json:"prompts,omitempty"`
	// Problem is why the plugin's folder cannot be used.
	Problem string `json:"problem,omitempty"`
	// NeedsFeature says the plugin uses something this application does not
	// read (hostPluginNeedsFeature).
	NeedsFeature bool `json:"needs_feature,omitempty"`
	// MissingProgram names the host program (such as uv, uvx, npx, node or
	// python3) that was not found on PATH when starting the plugin.
	MissingProgram string `json:"missing_program,omitempty"`
	// Settings are what the user enters for the plugin; NeedsSettings says
	// a required one has no value, so the plugin is not started.
	Settings      []hostSettingView `json:"settings,omitempty"`
	NeedsSettings bool              `json:"needs_settings,omitempty"`
	// Standalone: the plugin runs whether or not the tools are turned on and
	// the environment runs, from the first use of its page.
	Standalone bool `json:"standalone,omitempty"`
}

// hostContributesView is what a plugin adds, as far as the page shows it.
type hostContributesView struct {
	Views       []hostViewView   `json:"views"`
	URIHandlers []hostSchemeView `json:"uri_handlers"`
	MCPServers  []hostServerView `json:"mcp_servers"`
	DesktopApps []hostAppView    `json:"desktop_apps"`
}

// hostAppView is a desktop application the plugin installs in the
// environment.
type hostAppView struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Icon    bool     `json:"icon"`
	Source  string   `json:"source"`
	Schemes []string `json:"schemes"`
}

type hostViewView struct {
	ID           string   `json:"id"`
	Title        string   `json:"title"`
	Icon         bool     `json:"icon"`
	OpenURLs     []string `json:"open_urls"`
	Presentation string   `json:"presentation,omitempty"`
	Width        int      `json:"width,omitempty"`
	Height       int      `json:"height,omitempty"`
	// URL is where the page is loaded from. Empty when the plugin cannot be
	// used as it is.
	URL string `json:"url,omitempty"`
}

type hostSchemeView struct {
	Scheme string `json:"scheme"`
}

type hostServerView struct {
	ID string `json:"id"`
}

func hostContributes(c *hostbridge.Contributes) *hostContributesView {
	if c == nil {
		return nil
	}
	view := &hostContributesView{Views: []hostViewView{}, URIHandlers: []hostSchemeView{}, MCPServers: []hostServerView{}, DesktopApps: []hostAppView{}}
	for _, page := range c.Views {
		urls := page.OpenURLs
		if urls == nil {
			urls = []string{}
		}
		view.Views = append(view.Views, hostViewView{
			ID:           page.ID,
			Title:        page.Title,
			Icon:         page.Icon != "",
			OpenURLs:     urls,
			Presentation: page.Presentation,
			Width:        page.Width,
			Height:       page.Height,
		})
	}
	for _, handler := range c.URIHandlers {
		view.URIHandlers = append(view.URIHandlers, hostSchemeView{Scheme: handler.Scheme})
	}
	for _, server := range c.MCPServers {
		view.MCPServers = append(view.MCPServers, hostServerView{ID: server.ID})
	}
	for _, app := range c.DesktopApps {
		schemes := app.Schemes
		if schemes == nil {
			schemes = []string{}
		}
		view.DesktopApps = append(view.DesktopApps, hostAppView{ID: app.ID, Title: app.Title, Icon: app.Icon != "", Source: app.Source.Type, Schemes: schemes})
	}
	return view
}

// hostPluginNeedsFeature: the plugin uses what this application does not read,
// said by name or by an engines range above version.PluginEngine. That format
// does not rise with every release, so an update is not named as the way out.
func hostPluginNeedsFeature(reason string) bool {
	return reason == hostbridge.NeedsFeature || reason == hostbridge.NeedsNewerApplication
}

// hostPluginUnavailable says, for the user, why a plugin is not started.
func hostPluginUnavailable(reason string) string {
	switch reason {
	case hostbridge.GuestNotSupported:
		return "这类插件暂不支持，需要更新 Cage lite"
	case hostbridge.TooManyServers:
		return "暂只支持一个 MCP 服务"
	case hostbridge.NeedsFeature, hostbridge.NeedsNewerApplication:
		return "Cage lite 暂不支持这个插件用到的功能"
	}
	return ""
}

type hostToolsView struct {
	// Available is false where the tools cannot run at all.
	Available bool   `json:"available"`
	Enabled   bool   `json:"enabled"`
	Running   bool   `json:"running"`
	Headless  bool   `json:"headless,omitempty"`
	Platform  string `json:"platform,omitempty"`
	// Directory is where the user puts plugin folders.
	Directory    string                 `json:"directory"`
	Folders      []string               `json:"folders"`
	Plugins      []hostPluginView       `json:"plugins"`
	ClientBridge []hostClientBridgeView `json:"client_bridge,omitempty"`
	Problems     []string               `json:"problems,omitempty"`
	// Catalog is always empty; kept for windows that still read it.
	Catalog []hostCatalogView `json:"catalog"`
	// DismissedDefaults lists bundled default plugins the user uninstalled and
	// can restore with one click.
	DismissedDefaults []hostDefaultPluginView `json:"dismissed_defaults,omitempty"`
	// Grants are every "always allow", for the plugin settings page and the
	// plugin pages alike.
	Grants []hostGrantView `json:"grants"`
}

type hostCatalogView struct {
	Name        string   `json:"name"`
	Version     string   `json:"version"`
	Description string   `json:"description,omitempty"`
	Permissions []string `json:"permissions"`
	Supported   bool     `json:"supported"`
	Installed   bool     `json:"installed"`
}

func (s *Server) hostPluginDir() string { return filepath.Join(s.profile, "plugins") }

func (s *Server) hostToolsView() hostToolsView {
	s.mu.Lock()
	enabled, tools, off := s.preferences.HostTools, s.hostTools, hostPluginsOff(s.preferences)
	var pluginProblems, missingPrograms map[string]string
	var problems []string
	if tools != nil {
		// Replaced, not changed, when a plugin restarts for a new project.
		pluginProblems, missingPrograms, problems = tools.pluginProblems, tools.missingPrograms, tools.problems
	}
	s.mu.Unlock()
	view := hostToolsView{
		Available:    !s.clientOnly,
		Enabled:      enabled,
		Running:      tools != nil && tools.serving,
		Headless:     s.hostIsHeadless(),
		Platform:     runtime.GOOS,
		Directory:    s.hostPluginDir(),
		Folders:      s.hostToolDirs(),
		ClientBridge: s.clientBridge.views(),
	}
	if view.Folders == nil {
		view.Folders = []string{}
	}
	loaded := map[string][]hostbridge.ToolInfo{}
	loadedPrompts := map[string][]hostbridge.PromptInfo{}
	companyOff := s.companyPluginsOff()
	s.pluginSettingsMu.Lock()
	settings := s.readPluginSettings()
	s.pluginSettingsMu.Unlock()
	if tools != nil {
		view.Problems = problems
		for _, plugin := range tools.plugins {
			// One waiting for a project folder is kept, not running.
			if plugin.Running() {
				loaded[plugin.Manifest.Name] = plugin.ToolList()
				loadedPrompts[plugin.Manifest.Name] = plugin.PromptList()
			}
		}
	}
	if run := s.transfer.running(); run != nil {
		loaded[hostbridge.MigrationPlugin] = run.plugin.ToolList()
	}
	grants := s.hostGrantStore()
	view.Plugins = []hostPluginView{{
		Name:           hostCommandsPlugin,
		BuiltIn:        true,
		Kind:           hostbridge.KindHost,
		Supported:      true,
		Enabled:        !slices.Contains(off, hostCommandsPlugin),
		Always:         grants.allowed(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions),
		AlwaysProjects: grants.projects(),
		Loaded:         tools != nil && tools.serving && !slices.Contains(off, hostCommandsPlugin),
		Permissions:    hostCommandsPermissions,
		Tools:          hostbridge.CommandToolInfos(true, true),
		Prompts:        (hostbridge.Command{AllowAnyDir: true}).PromptList(),
	}}
	entries, _ := os.ReadDir(view.Directory)
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	var installedNames []string
	declared := map[string][]string{}
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		manifest, err := hostbridge.LoadManifest(filepath.Join(view.Directory, entry.Name()))
		if os.IsNotExist(err) {
			continue
		}
		if unread := (*hostbridge.UnreadFeatureError)(nil); errors.As(err, &unread) {
			view.Plugins = append(view.Plugins, hostPluginView{Name: entry.Name(), Permissions: []string{}, Problem: hostPluginUnavailable(hostbridge.NeedsFeature), NeedsFeature: true})
			continue
		}
		if err != nil {
			view.Plugins = append(view.Plugins, hostPluginView{Name: entry.Name(), Permissions: []string{}, Problem: err.Error()})
			continue
		}
		unavailable := manifest.Unavailable(version.PluginEngine, true)
		_, isDefault := hostbridge.DefaultPluginByName(manifest.Name)
		plugin := hostPluginView{Name: manifest.Name, DisplayName: manifest.DisplayName, Version: manifest.Version, Description: manifest.Description,
			I18n:        hostbridge.LoadI18n(filepath.Join(view.Directory, entry.Name())),
			Categories:  hostbridge.ShownCategories(manifest.Categories),
			Permissions: manifest.Permissions, Kind: manifest.Kind, Contributes: hostContributes(manifest.Contributes),
			Default: isDefault, DefaultUpdate: defaultPluginUpdateVersion(manifest.Name, manifest.Version),
			Supported: manifest.Supported() && unavailable == "", NeedsFeature: hostPluginNeedsFeature(unavailable), Icon: manifest.Icon != "", CompanyOff: slices.Contains(companyOff, entry.Name()),
			Enabled:    !slices.Contains(off, entry.Name()) && !slices.Contains(companyOff, entry.Name()),
			Standalone: transferApart(manifest.Name)}
		if manifest.Name == entry.Name() {
			installedNames = append(installedNames, manifest.Name)
			declared[manifest.Name] = manifest.Permissions
			plugin.Settings = pluginSettingsView(manifest, settings[manifest.Name])
			plugin.NeedsSettings = len(pluginMissingSettings(manifest, settings[manifest.Name])) > 0
		}
		// A page of a plugin on this computer has nothing to call while the
		// tools are turned off; one inside the environment, or of a plugin that
		// runs on its own, still does.
		if plugin.Supported && plugin.Enabled && manifest.Name == entry.Name() && plugin.Contributes != nil &&
			(enabled || manifest.Kind == hostbridge.KindGuest || plugin.Standalone) {
			for index := range plugin.Contributes.Views {
				plugin.Contributes.Views[index].URL = s.hostViewURL(manifest.Name, plugin.Contributes.Views[index].ID)
			}
		}
		// A plugin inside the environment that declares nothing is never
		// asked about.
		plugin.Always = manifest.Kind == hostbridge.KindGuest && len(manifest.Permissions) == 0 ||
			s.hostGrantStore().allowed(hostGrantPlugin+manifest.Name, manifest.Permissions)
		if manifest.Name != entry.Name() {
			plugin.Problem = "文件夹名称须与插件名称 " + manifest.Name + " 一致"
			plugin.Name = entry.Name()
		} else if unavailable != "" {
			plugin.Problem = hostPluginUnavailable(unavailable)
		} else if list, ok := loaded[manifest.Name]; ok {
			plugin.Loaded, plugin.Tools, plugin.Prompts = true, list, loadedPrompts[manifest.Name]
		} else if msg := pluginProblems[manifest.Name]; msg != "" {
			plugin.Problem = msg
			plugin.MissingProgram = missingPrograms[manifest.Name]
		}
		view.Plugins = append(view.Plugins, plugin)
	}
	// The market is the one place plugins are offered: a copy shipped with
	// the application would fall behind it and be installed in its place.
	view.Catalog = []hostCatalogView{}
	view.DismissedDefaults = s.bundledPlugins().dismissedViews(installedNames)
	view.Grants = grants.views(declared, nil)
	return view
}

// removeHostPlugin sets the plugin's folder aside under plugins-removed, so
// nothing the user put there is lost.
func (s *Server) removeHostPlugin(name string) error {
	_, err := s.setAsideHostPlugin(name)
	return err
}

// setAsideHostPlugin moves the plugin's folder away and says where to.
func (s *Server) setAsideHostPlugin(name string) (string, error) {
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return "", errors.New("插件名称无效")
	}
	source := filepath.Join(s.hostPluginDir(), name)
	if info, err := os.Lstat(source); err != nil || !info.IsDir() {
		return "", errors.New("没有找到这个插件")
	}
	if name == hostbridge.MigrationPlugin {
		// Its program keeps its folder in use on Windows.
		if err := s.closeTransfer(false); err != nil {
			return "", err
		}
	}
	aside := filepath.Join(s.profile, "plugins-removed")
	if err := os.MkdirAll(aside, 0o700); err != nil {
		return "", err
	}
	target := filepath.Join(aside, name+"-"+time.Now().Format("20060102-150405"))
	return target, os.Rename(source, target)
}

// setHostPluginOn records whether the plugin is started with the others. It
// takes effect when the tools are next started.
func (s *Server) setHostPluginOn(name string, on bool) error {
	if name != hostCommandsPlugin {
		if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
			return errors.New("插件名称无效")
		}
		if info, err := os.Lstat(filepath.Join(s.hostPluginDir(), name)); err != nil || !info.IsDir() {
			return errors.New("没有找到这个插件")
		}
	}
	if name == hostbridge.MigrationPlugin && !on {
		if err := s.closeTransfer(false); err != nil {
			return err
		}
	}
	return s.recordHostPluginOn(name, on)
}

// setHostPluginAlways records that the plugin's tools need no asking, or
// takes that back. A grant taken back holds for calls already allowed in
// this start too, so the tools are started again.
func (s *Server) setHostPluginAlways(name, project string, always bool) error {
	grants := s.hostGrantStore()
	if name == hostCommandsPlugin {
		if always {
			// A host-mode command reaches the whole computer from any
			// folder: a grant for one project would not keep it there.
			// Those from before host mode can only be taken back.
			if project != "" {
				return usererror.Fail("设置始终允许", "原因是主机模式不按项目授权", "在插件页把授权改为「始终允许」", nil)
			}
			return grants.grant(hostGrantPlugin+hostCommandsPlugin, hostCommandsPermissions)
		}
		// Stop first: calls already allowed in this start must end even
		// when taking the grant back fails (upstream 7b2b44dd).
		s.closeHostTools()
		if project == "" {
			return errors.Join(grants.revokePlugin(hostCommandsPlugin), grants.revokeProjects())
		}
		return grants.revoke(hostGrantProject + project)
	}
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		return errors.New("插件名称无效")
	}
	if !always {
		s.closeHostTools()
		return grants.revokePlugin(name)
	}
	manifest, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), name))
	if err != nil || manifest.Name != name {
		return errors.New("没有找到这个插件")
	}
	return grants.grant(hostGrantPlugin+name, manifest.Permissions)
}

func (s *Server) recordHostPluginOn(name string, on bool) error {
	_, err := s.updatePreferences(func(next *Preferences) (bool, error) {
		var off []string
		if next.HostPluginsOff != "" {
			off = strings.Split(next.HostPluginsOff, ",")
		}
		// Host mode is kept apart from the list; an older "commands" entry
		// there goes once anything is recorded.
		off = slices.DeleteFunc(off, func(other string) bool { return other == hostCommandsPlugin })
		if name == hostCommandsPlugin {
			if next.HostModeOn == on {
				return false, nil
			}
			next.HostModeOn = on
			// Host mode starts from asking each time it is turned on: an
			// "always allow" given while it was on does not outlast turning
			// it off. Taken back on both turns, it must be gone before host
			// mode is on.
			if err := s.hostGrantStore().revokeHostMode(); err != nil && on {
				return false, err
			}
		} else {
			if on != slices.Contains(off, name) {
				return false, nil
			}
			off = slices.DeleteFunc(off, func(other string) bool { return other == name })
			if !on {
				off = append(off, name)
				sort.Strings(off)
			}
		}
		next.HostPluginsOff = strings.Join(off, ",")
		return true, nil
	})
	return err
}

func (s *Server) getHostTools(w http.ResponseWriter, r *http.Request) {
	jsonReply(w, s.hostToolsView())
}

// refuseAgent answers the agent channel's request to widen what runs on the
// computer: 403, with the failure in three parts as the other refusals.
func refuseAgent(w http.ResponseWriter, failure *usererror.Failure) {
	diagnostics.Log("warn", "host-tools", "agent widening refused: "+failure.Error())
	failureHeader(w, failure)
	http.Error(w, failure.Error(), http.StatusForbidden)
}

// setHostTools turns the tools on or off, installs or removes a plugin, or
// loads the plugin folders again.
// Only this computer's own window may: the tools act on this computer.
func (s *Server) setHostTools(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Enabled        *bool  `json:"enabled"`
		Reload         bool   `json:"reload"`
		Install        string `json:"install"`
		RestoreDefault string `json:"restore_default"`
		Remove         string `json:"remove"`
		// Install names a plugin on the community list; Replace sets an
		// installed version aside first. Source is accepted and ignored.
		Source  string `json:"source"`
		Replace bool   `json:"replace"`
		// Plugin and On turn one plugin on or off; the built-in one is
		// named "commands".
		Plugin string `json:"plugin"`
		On     *bool  `json:"on"`
		// Always, with Plugin, allows that plugin's tools without asking, or
		// takes that back. For "commands", Project names a grant for one
		// project from before host mode, which can only be taken back.
		Always  *bool  `json:"always"`
		Project string `json:"project"`
		// RevokeGrant takes back one "always allow" by its key, from the
		// plugin settings page.
		RevokeGrant string `json:"revoke_grant"`
		// Settings, with Plugin, are values to keep for the plugin, by
		// setting id; null clears one. ConfirmGuestSecrets is the user's
		// agreement that a plugin inside the environment gets its secrets.
		Settings            map[string]*string `json:"settings"`
		ConfirmGuestSecrets bool               `json:"confirm_guest_secrets"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if !s.hasPluginControlView(r) {
		http.Error(w, "请在受信任的 Cage lite 窗口更改主机工具", http.StatusForbidden)
		return
	}
	if s.clientOnly {
		http.Error(w, "此环境不支持主机工具", http.StatusConflict)
		return
	}
	if !s.op.TryLock() {
		http.Error(w, "环境正在执行其他操作，请稍后再试", http.StatusConflict)
		return
	}
	defer s.op.Unlock()
	s.mu.Lock()
	previous, ready, closing := s.preferences, s.ready, s.closing
	s.mu.Unlock()
	if closing {
		http.Error(w, "服务正在关闭", http.StatusServiceUnavailable)
		return
	}
	// Widening what runs on the computer takes the person at the window, or
	// the desktop client of a remote host: not the agent channel, which
	// carries the window's cookie. A plugin turned on or installed starts
	// its own program before anything is asked. Turning things off,
	// removing and taking grants back stay open to every caller allowed
	// here; what is already on is not widened by saying so again.
	if requestInitiator(r) == jobInitiatorAgent {
		var refused *usererror.Failure
		switch {
		case body.Enabled != nil && *body.Enabled && !previous.HostTools:
			refused = usererror.Fail("打开主机工具", "原因是 Agent 通道不能打开主机工具", "在 Cage lite 窗口的插件页打开", nil)
		case body.Plugin == hostCommandsPlugin && body.On != nil && *body.On && !previous.HostModeOn:
			refused = usererror.Fail("打开主机模式", "原因是 Agent 通道不能打开主机模式", "在 Cage lite 窗口打开", nil)
		case body.Plugin != "" && body.Plugin != hostCommandsPlugin && body.On != nil && *body.On && slices.Contains(hostPluginsOff(previous), body.Plugin):
			refused = usererror.Fail("打开插件", "原因是 Agent 通道不能打开插件", "在 Cage lite 窗口打开", nil)
		case body.Plugin != "" && body.Always != nil && *body.Always:
			refused = usererror.Fail("设置始终允许", "原因是 Agent 通道不能设置始终允许", "在 Cage lite 窗口设置", nil)
		case body.Plugin != "" && body.Settings != nil:
			refused = usererror.Fail("保存插件设置", "原因是 Agent 通道不能更改插件设置", "在 Cage lite 窗口的插件设置里保存", nil)
		case body.Install != "":
			refused = usererror.Fail("安装插件", "原因是 Agent 通道不能安装插件", "在 Cage lite 窗口的插件市场里安装", nil)
		case body.RestoreDefault != "":
			refused = usererror.Fail("恢复默认插件", "原因是 Agent 通道不能安装插件", "在 Cage lite 窗口恢复", nil)
		}
		if refused != nil {
			refuseAgent(w, refused)
			return
		}
	}
	refused := s.companyPluginRefused("安装插件", body.Install)
	if refused == nil {
		refused = s.companyPluginRefused("恢复默认插件", body.RestoreDefault)
	}
	if refused == nil && body.On != nil && *body.On {
		refused = s.companyPluginRefused("打开插件", body.Plugin)
	}
	if refused != nil {
		httpFailure(w, refused, http.StatusForbidden)
		return
	}
	// Before anything changes: work of the migration plugin is not cut short.
	if work := s.transfer.busy(); work != "" {
		action := ""
		switch {
		case body.Remove == hostbridge.MigrationPlugin:
			action = "删除插件"
		case body.Install == hostbridge.MigrationPlugin:
			action = "更新插件"
		case body.Plugin == hostbridge.MigrationPlugin && body.On != nil && !*body.On:
			action = "关闭插件"
		}
		if action != "" {
			httpFailure(w, transferBusyError{work}.failure(action), http.StatusConflict)
			return
		}
	}
	if body.Enabled != nil && !*body.Enabled && previous.HostTools {
		// Turning the tools off also takes back host mode's "always allow":
		// turned on again, host mode asks first (upstream 7b2b44dd, half of
		// it: host mode itself keeps its switch).
		s.closeHostTools()
		if err := s.hostGrantStore().revokeHostMode(); err != nil {
			requestError(w, err)
			return
		}
	}
	if body.Enabled != nil && *body.Enabled != previous.HostTools {
		if _, err := s.updatePreferences(func(p *Preferences) (bool, error) {
			p.HostTools = *body.Enabled
			return true, nil
		}); err != nil {
			requestError(w, err)
			return
		}
	}
	if body.RevokeGrant != "" {
		if err := s.revokeHostGrant(body.RevokeGrant); err != nil {
			requestError(w, err)
			return
		}
	}
	if body.Plugin != "" && body.Always != nil {
		if err := s.setHostPluginAlways(body.Plugin, body.Project, *body.Always); err != nil {
			requestError(w, err)
			return
		}
	}
	if body.Plugin != "" && body.On != nil {
		if err := s.setHostPluginOn(body.Plugin, *body.On); err != nil {
			requestError(w, err)
			return
		}
	}
	if body.Plugin != "" && body.Settings != nil {
		if err := s.savePluginSettings(body.Plugin, body.Settings, body.ConfirmGuestSecrets); err != nil {
			requestError(w, err)
			return
		}
	}
	if body.Install != "" {
		if err := s.installFromMarket(r.Context(), body.Install, body.Replace); err != nil {
			if ready || !s.hostToolsView().Enabled {
				s.ensureHostTools()
			}
			requestError(w, errors.New("插件安装失败："+err.Error()))
			return
		}
	}
	if body.RestoreDefault != "" {
		if err := s.bundledPlugins().restore(body.RestoreDefault, body.Replace); err != nil {
			if ready || !s.hostToolsView().Enabled {
				s.ensureHostTools()
			}
			requestError(w, errors.New("默认插件安装失败："+err.Error()))
			return
		}
	}
	if body.Remove != "" {
		// Stop the plugin's program before its folder moves.
		s.closeHostTools()
		if err := s.removeHostPlugin(body.Remove); err != nil {
			if ready || !s.hostToolsView().Enabled {
				s.ensureHostTools()
			}
			requestError(w, err)
			return
		}
		// A plugin installed again later starts turned on, and asks again.
		_ = s.recordHostPluginOn(body.Remove, true)
		_ = s.hostGrantStore().revokePlugin(body.Remove)
		s.forgetPluginSettings(body.Remove)
		s.bundledPlugins().markDismissed(body.Remove, true)
	}
	// New settings reach a program only when it starts again.
	if body.Reload || body.Install != "" || body.RestoreDefault != "" || body.Plugin != "" && (body.On != nil || body.Settings != nil) {
		s.closeHostTools()
	}
	if body.Reload {
		// One that does work now goes on; the others are loaded again.
		_ = s.closeTransfer(false)
	}
	if ready || !s.hostToolsView().Enabled {
		if err := s.ensureHostTools(); err != nil {
			hostModeOpened := body.Plugin == hostCommandsPlugin && body.On != nil && *body.On && !previous.HostModeOn
			if hostModeOpened {
				// Host mode the environment's clients do not know of must
				// not read as on (upstream 3d54e640, for our switch).
				s.closeHostTools()
				if e := s.recordHostPluginOn(hostCommandsPlugin, false); e != nil {
					err = errors.Join(err, e)
				}
			}
			failure := hostToolsApplyFailure(body.Enabled, body.Plugin, body.On, err)
			failureHeader(w, failure)
			http.Error(w, failure.Error(), http.StatusInternalServerError)
			return
		}
	}
	jsonReply(w, s.hostToolsView())
}

// hostToolsApplyFailure names what failed to reach the environment after a
// change on the tools page: writing the clients' entry and rules, or
// starting the tools.
func hostToolsApplyFailure(enabled *bool, plugin string, on *bool, err error) *usererror.Failure {
	action := "应用插件设置"
	switch {
	case plugin == hostCommandsPlugin && on != nil && *on:
		action = "打开主机模式"
	case plugin == hostCommandsPlugin && on != nil:
		action = "关闭主机模式"
	case enabled != nil && *enabled:
		action = "打开主机工具"
	case enabled != nil:
		action = "关闭主机工具"
	}
	var config hostToolsConfigError
	if errors.As(err, &config) {
		return usererror.Fail(action, "原因是没能写入环境里的 Claude Code 配置", "稍后重试", err, usererror.ToolDiagnostics)
	}
	return usererror.Fail(action, "原因是主机工具没能启动", "重启环境后重试", err, usererror.ToolRestart)
}

// hostMarketCache keeps the community list between requests.
type hostMarketCache struct {
	mu      sync.Mutex
	entries []hostbridge.MarketEntry
	fetched time.Time
	err     error
	// diskRead: the kept list (host_market_cache.go) was looked for.
	diskRead bool
	// reading is the read started last, while it runs.
	reading *hostMarketRead
	// started numbers the reads as they start; shown is the number of the
	// read whose result entries and err hold.
	started, shown uint64
	// failures counts the reads that failed since the last good one; a
	// stale list is read again for the page only from retryAt.
	failures int
	retryAt  time.Time
}

// hostMarketRead is one read of the list; done is closed once its result
// is in the cache, or was left out as older than the one there.
type hostMarketRead struct {
	n    uint64
	done chan struct{}
}

type marketStatsCall struct {
	done    chan struct{}
	counts  map[string]int64
	fetched time.Time
	err     error
}

// hostMarketStatsCache holds optional download counts independently from
// hostMarketCache and never holds mu across network I/O.
type hostMarketStatsCache struct {
	mu       sync.Mutex
	counts   map[string]int64
	fetched  time.Time
	err      error
	inFlight *marketStatsCall
}

func (c *hostMarketStatsCache) snapshot() map[string]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return maps.Clone(c.counts)
}

func (s *Server) hostMarketStatsEntries(ctx context.Context, refresh bool) (map[string]int64, time.Time, error) {
	cache := &s.hostMarketStats
	cache.mu.Lock()
	if !refresh && !cache.fetched.IsZero() && time.Since(cache.fetched) < hostMarketMaxAge {
		counts, fetched, err := maps.Clone(cache.counts), cache.fetched, cache.err
		cache.mu.Unlock()
		return counts, fetched, err
	}
	if !refresh && cache.inFlight != nil {
		call, counts, fetched := cache.inFlight, maps.Clone(cache.counts), cache.fetched
		cache.mu.Unlock()
		select {
		case <-call.done:
			return maps.Clone(call.counts), call.fetched, call.err
		case <-ctx.Done():
			return counts, fetched, ctx.Err()
		}
	}
	call := &marketStatsCall{done: make(chan struct{})}
	cache.inFlight = call
	cache.mu.Unlock()

	// Every caller shares this read and its cached result: the request that
	// happened to start it going away must not end it. FetchStats has its
	// own timeout.
	counts, err := hostbridge.CommunityMarket.FetchStats(context.WithoutCancel(ctx), s.hostMarketClient())

	cache.mu.Lock()
	if err == nil {
		cache.counts = counts
	}
	cache.err = err
	cache.fetched = time.Now()
	call.counts = maps.Clone(cache.counts)
	call.fetched = cache.fetched
	call.err = err
	if cache.inFlight == call {
		cache.inFlight = nil
	}
	close(call.done)
	cache.mu.Unlock()
	return maps.Clone(call.counts), call.fetched, call.err
}

const hostMarketMaxAge = 5 * time.Minute

// hostMarketClient reads the community plugin market the way application
// updates go: the environment's 前置, this computer's network, then the
// whole route.
func (s *Server) hostMarketClient() *http.Client {
	path := s.appUpdateConfigPath
	if path == "" {
		path = s.configPath
	}
	return appupdate.PluginMarketClient(path)
}

// hostMarketEntries reads the community list, at most once per max age
// unless refresh is set. A failed read keeps the last good list.
// An install and the environment's catalog wait for a list within the max
// age; the market page takes the kept one at once (hostMarketList).
func (s *Server) hostMarketEntries(ctx context.Context, refresh bool) ([]hostbridge.MarketEntry, time.Time, error) {
	cache := &s.hostMarket
	cache.mu.Lock()
	defer cache.mu.Unlock()
	s.loadHostMarketLocked()
	if !refresh && !cache.fetched.IsZero() && time.Since(cache.fetched) < hostMarketMaxAge {
		return cache.entries, cache.fetched, cache.err
	}
	read := cache.reading
	if refresh || read == nil {
		read = s.startHostMarketReadLocked()
	}
	return s.awaitHostMarketLocked(ctx, read, nil)
}

type hostMarketEntryView struct {
	Name        string                              `json:"name"`
	DisplayName string                              `json:"display_name,omitempty"`
	Version     string                              `json:"version"`
	Description string                              `json:"description,omitempty"`
	Author      *hostbridge.MarketAuthor            `json:"author,omitempty"`
	I18n        map[string]hostbridge.LocalizedText `json:"i18n,omitempty"`
	Permissions []string                            `json:"permissions"`
	Categories  []string                            `json:"categories,omitempty"`
	Kind        string                              `json:"kind,omitempty"`
	Contributes *hostContributesView                `json:"contributes,omitempty"`
	// Problem is why the plugin cannot be used with this application.
	Problem   string `json:"problem,omitempty"`
	Supported bool   `json:"supported"`
	// NeedsFeature says the plugin uses something this application does not
	// read (hostPluginNeedsFeature).
	NeedsFeature bool  `json:"needs_feature,omitempty"`
	Bytes        int64 `json:"bytes"`
	// InstalledVersion is empty when the plugin is not installed.
	InstalledVersion string `json:"installed_version"`
	Update           bool   `json:"update"`
	// CompanyOff: the organisation turned it off (ferry_plugins.go).
	CompanyOff bool `json:"company_off,omitempty"`
	// Icon says the list has a picture for the plugin.
	Icon bool `json:"icon,omitempty"`
	// Runtime names the runtime program the plugin uses, if the list says.
	Runtime string `json:"runtime,omitempty"`
	// Platforms lists the host operating systems the plugin supports.
	Platforms []string `json:"platforms,omitempty"`
	// Source is the open-source project the plugin is built on.
	Source *hostbridge.Source `json:"source,omitempty"`
	// Downloads is the cumulative download count from the market stats table.
	Downloads int64 `json:"downloads,omitempty"`
}

const (
	hostPluginIconPath = "/api/host-tools/icon"
	hostPluginIconCSP  = "default-src 'none'; style-src 'unsafe-inline'; sandbox"
)

// hostPluginIcon serves a plugin's picture: of the installed plugin, or with
// market=1 the one the community list names. Pictures come from plugin
// authors, so they are served as pictures only, with nothing able to run.
func (s *Server) hostPluginIcon(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	if name == "" || name != filepath.Base(name) || strings.HasPrefix(name, ".") {
		http.NotFound(w, r)
		return
	}
	var data []byte
	var kind string
	var err error
	if r.URL.Query().Get("market") == "1" {
		entries, _, _, _ := s.hostMarketList(r.Context(), hostMarketOpen)
		index := slices.IndexFunc(entries, func(entry hostbridge.MarketEntry) bool { return entry.Name == name })
		if index < 0 {
			http.NotFound(w, r)
			return
		}
		data, kind, err = s.hostMarketIcon(r.Context(), entries[index])
	} else {
		data, kind, err = hostbridge.ReadIcon(filepath.Join(s.hostPluginDir(), name))
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", hostPluginIconCSP)
	w.Header().Set("Cache-Control", "private, max-age=300")
	_, _ = w.Write(data)
}

func (s *Server) getHostMarket(w http.ResponseWriter, r *http.Request) {
	ask := hostMarketOpen
	switch {
	case r.URL.Query().Get("refresh") == "1":
		ask = hostMarketRefresh
	case r.URL.Query().Get("poll") == "1":
		ask = hostMarketPoll
	}
	entries, fetched, err, refreshing := s.hostMarketList(r.Context(), ask)
	downloads := s.hostMarketStats.snapshot()
	view := struct {
		Source  string `json:"source"`
		Fetched string `json:"fetched"`
		Error   string `json:"error,omitempty"`
		// Failure is the failed read Error tells of; the list, if any, is
		// the one read at Fetched.
		Failure *usererror.Failure `json:"failure,omitempty"`
		// Refreshing: the list shown is the kept one and a newer one is
		// being read.
		Refreshing bool `json:"refreshing,omitempty"`
		// Categories are the market's sections, in the order to show them.
		Categories []string              `json:"categories"`
		Entries    []hostMarketEntryView `json:"entries"`
	}{Source: "https://github.com/Lee-xeo/cage-plugins", Categories: hostbridge.KnownCategories, Entries: []hostMarketEntryView{}, Refreshing: refreshing}
	if !fetched.IsZero() {
		view.Fetched = fetched.UTC().Format(time.RFC3339)
	}
	if err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("market error=%v", err))
		view.Failure = hostMarketFailure(err)
		view.Error = view.Failure.Error()
	}
	companyOff := s.companyPluginsOff()
	for _, entry := range entries {
		unavailable := entry.Unavailable(version.PluginEngine)
		platforms := entry.AllPlatforms
		if len(platforms) == 0 {
			platforms = []string{"darwin", "windows", "linux"}
		}
		item := hostMarketEntryView{Name: entry.Name, DisplayName: entry.DisplayName, Version: entry.Version, Description: entry.Description, Author: entry.Author, I18n: entry.I18n,
			CompanyOff: slices.Contains(companyOff, entry.Name), Permissions: entry.Permissions, Categories: hostbridge.ShownCategories(entry.Categories), Kind: entry.Kind, Contributes: hostContributes(entry.Contributes), Problem: hostPluginUnavailable(unavailable),
			Supported: entry.Supported() && unavailable == "", Bytes: entry.Bytes, Icon: entry.Icon != "",
			Runtime: entry.Runtime, Platforms: platforms, Source: entry.Source, Downloads: downloads[entry.Name]}
		if manifest, err := hostbridge.LoadManifest(filepath.Join(s.hostPluginDir(), entry.Name)); err == nil {
			item.InstalledVersion = manifest.Version
			// A copy that cannot run is replaced by the one offered, also of
			// the same version.
			item.Update = manifest.Version != entry.Version || unavailable == "" && manifest.Unavailable(version.PluginEngine, true) != ""
		} else if _, statErr := os.Lstat(filepath.Join(s.hostPluginDir(), entry.Name)); statErr == nil {
			// A folder of that name that is not a usable plugin.
			item.InstalledVersion, item.Update = "?", true
		}
		// A plugin not built for this system is left out of the market
		// unless a copy is already installed.
		if !entry.Supported() && item.InstalledVersion == "" {
			continue
		}
		item.NeedsFeature = hostPluginNeedsFeature(unavailable)
		view.Entries = append(view.Entries, item)
	}
	if err == nil && len(entries) > 0 {
		s.refreshGuestMarketCatalogAsync()
	}
	jsonReply(w, view)
}

func (s *Server) getHostMarketStats(w http.ResponseWriter, r *http.Request) {
	counts, fetched, err := s.hostMarketStatsEntries(r.Context(), r.URL.Query().Get("refresh") == "1")
	if err != nil {
		diagnostics.Log("warn", "host-tools", fmt.Sprintf("market stats error=%v", err))
	}
	if counts == nil {
		counts = map[string]int64{}
	}
	reply := struct {
		Fetched   string           `json:"fetched,omitempty"`
		Downloads map[string]int64 `json:"downloads"`
	}{Downloads: counts}
	if !fetched.IsZero() {
		reply.Fetched = fetched.UTC().Format(time.RFC3339)
	}
	jsonReply(w, reply)
}

// installFromMarket installs the named plugin from the community list. With
// replace, a version already installed is set aside first and put back if the
// new one cannot be installed.
func (s *Server) installFromMarket(ctx context.Context, name string, replace bool) error {
	entries, _, err := s.hostMarketEntries(ctx, false)
	if err != nil && len(entries) == 0 {
		return err
	}
	index := slices.IndexFunc(entries, func(entry hostbridge.MarketEntry) bool { return entry.Name == name })
	if index < 0 {
		return errors.New("插件市场里没有这个插件")
	}
	if !entries[index].Supported() {
		return errors.New("这个插件不支持此系统")
	}
	if reason := entries[index].Unavailable(version.PluginEngine); hostPluginNeedsFeature(reason) {
		return errors.New(hostPluginUnavailable(reason))
	}
	aside := ""
	if _, statErr := os.Lstat(filepath.Join(s.hostPluginDir(), name)); statErr == nil {
		if !replace {
			return errors.New("这个插件已经安装")
		}
		// Stop the plugin's program before its folder moves.
		s.closeHostTools()
		if aside, err = s.setAsideHostPlugin(name); err != nil {
			return err
		}
	}
	if err = hostbridge.CommunityMarket.Install(ctx, s.hostMarketClient(), entries[index], s.hostPluginDir()); err != nil && aside != "" {
		if restore := os.Rename(aside, filepath.Join(s.hostPluginDir(), name)); restore != nil {
			return errors.Join(err, restore)
		}
	}
	return err
}
