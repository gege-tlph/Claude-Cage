package workbench

import (
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// desktopAppReview is one market plugin whose desktop application has been
// reviewed: the application, the ArchivePlugin content digests (paths and
// uncompressed file bytes) of the reviewed releases, and the exact HTTPS hosts
// its installer may reach beyond the environment's own package sources.
// Review the market package before adding a digest or a host.
// fullscreen: the application draws window controls of its own in its window
// (Electron's titleBarOverlay) that leave only in its own full screen, which
// it enters on F11; its session keeps its windows there
// (linux-app-desktop.sh) and the workbench withholds F11 from its screen.
type desktopAppReview struct {
	appID      string
	digests    []string
	httpsHosts []string
	fullscreen bool
	// flags: the application's own local flag overrides, set before each
	// start (linux-app-desktop.sh), or nil.
	flags *desktopAppFlags
	// data and records: where in the home the application keeps its data
	// (settings, caches, its own browser) and its conversations and sign-in,
	// relative to the home; 清除数据 removes them (desktopAppDataPaths).
	// Records may be shared with the vendor's command-line tool.
	// Their sign-ins are cleared with the account's (account_wipe.py PLACES).
	data, records []string
}

// desktopAppFlags: boolean flags written into a JSON object kept as a
// string under key, in the JSON file at file (relative to the home) where
// the application reads its local overrides at start.
type desktopAppFlags struct {
	File  string          `json:"file"`
	Key   string          `json:"key"`
	Flags map[string]bool `json:"flags"`
	// Marks: further keys of the file set to "true" with the overrides.
	Marks []string `json:"marks,omitempty"`
}

var reviewedDesktopApps = map[string]desktopAppReview{
	"adspower-app": {
		appID: "adspower",
		digests: []string{
			"6ce44e87fbb3741a53af6d4b2b8a6844ea2f293bd694fd0a5eac7771a684864b", // 0.1.0 linux-x64
		},
		httpsHosts: []string{"api.adspower.com", "version-v2.adspower.net"},
	},
	// Neither browser is kept in full screen, where a browser hides its tabs
	// and address bar.
	"chrome-app": {
		appID: "chrome",
		digests: []string{
			"09c69732bb0191c4662666b74108a3c1b3160f515dbdaf1539523516263edafd", // 0.1.0
		},
		httpsHosts: []string{"dl.google.com"},
		data:       []string{".cache/google-chrome"},
		// The profile: settings, bookmarks, history and every sign-in.
		records: []string{".config/google-chrome"},
	},
	"firefox-app": {
		appID: "firefox",
		digests: []string{
			"adf83265de95ae7b0d0f23ed98c10de3fe6d75ca9b16abe686a8edd56428bddc", // 0.1.0
		},
		httpsHosts: []string{"packages.mozilla.org"},
		data:       []string{".cache/mozilla/firefox"},
		// The profile; in the second folder where the home has not got the
		// first.
		records: []string{".mozilla/firefox", ".config/mozilla/firefox"},
	},
	"codex-app": {
		appID: "codex",
		digests: []string{
			"47d6c55653f1108aebe49ee675e18ee5f41256dada662323395664cf3ef932b9", // 0.1.0
			"3904bea2b5496794389fc337290997f17b49e48a8dc56eb8dda6421a760e7f32", // 0.1.1
		},
		httpsHosts: []string{"persistent.oaistatic.com"},
		fullscreen: true,
		data:       []string{".config/Codex", ".cache/Codex", ".cache/codex-runtimes"},
		// Shared with the Codex command line: its sign-in and sessions.
		records: []string{".codex"},
	},
	"antigravity-app": {
		appID: "antigravity",
		digests: []string{
			"6bb9f74d083e7cf6051491f5f4c16d7004d1b2af85759197d1cb32047a4a2d1e", // 0.1.0
			"bb98aab794de583f07cf55eaaa4dafbbc3c11652e78e15e4830202fdcae502d3", // 0.1.1
			"ef97c92feeed39e70b9ae3319aafa1ac0c36b6e4efe599df204288ebd4a10a6c", // 0.1.2
		},
		httpsHosts: []string{"antigravity-hub-auto-updater-974169037036.us-central1.run.app", "storage.googleapis.com"},
		// Its window buttons, drawn by its page under a server-side flag,
		// stay in full screen; with the flag off locally they are Electron's
		// overlay, which full screen removes.
		fullscreen: true,
		flags: &desktopAppFlags{
			File:  ".config/Antigravity/app_storage.json",
			Key:   "jetski.developer.customFlagOverrides",
			Flags: map[string]bool{"enable-custom-window-controls": false},
			// ide-install-wizard-shown: from 2.42.0, a start in a home with
			// .gemini/antigravity and no .gemini/antigravity-ide waits on a
			// fixed-size window offering the separate editor, its download
			// preselected (to .local/share/antigravity-ide, outside what the
			// plugin installs), and copies .gemini/antigravity twice while
			// it shows. Marked shown, the application starts at once.
			Marks: []string{"jetski.developer.customFlagOverrides.migrated", "ide-install-wizard-shown"},
		},
		data: []string{".config/Antigravity", ".config/antigravity", ".gemini/config"},
		// Its conversations; the rest of .gemini is the Gemini command line's.
		records: []string{".gemini/antigravity", ".gemini/antigravity-unified-session"},
	},
}

type desktopAppInstallPlan struct {
	variables        string
	httpsHosts       []string
	allowedAPTAppID  string
	unreviewedPlugin string
}

// prepareDesktopAppInstall takes the installer's inputs. A reviewed plugin
// whose files are a reviewed release gets its download hosts; one whose files
// differ is named so that a refused download says why.
func prepareDesktopAppInstall(t desktopAppTarget, review desktopAppReview) (desktopAppInstallPlan, error) {
	var plan desktopAppInstallPlan
	if review.appID == t.app.ID && review.appID != "" {
		archive, digest, err := hostbridge.ArchivePlugin(t.dir, t.plugin)
		if err == nil && slices.Contains(review.digests, digest) {
			// The installed files may change while the job waits. Every
			// installer input, the resolver included, comes from the verified
			// bytes.
			root, err := os.MkdirTemp("", "desktop-install-*")
			if err != nil {
				return plan, err
			}
			defer os.RemoveAll(root)
			manifest, err := hostbridge.InstallArchive(archive, t.plugin, root, version.Version)
			if err != nil {
				return plan, err
			}
			idx := -1
			if manifest.Kind == hostbridge.KindGuest && manifest.Contributes != nil {
				idx = slices.IndexFunc(manifest.Contributes.DesktopApps, func(app hostbridge.DesktopApp) bool { return app.ID == review.appID })
			}
			if idx < 0 {
				return plan, errors.New("desktop application missing from the reviewed plugin")
			}
			t.app = manifest.Contributes.DesktopApps[idx]
			t.dir = filepath.Join(root, t.plugin)
			plan.httpsHosts = review.httpsHosts
		} else {
			plan.unreviewedPlugin = t.plugin
		}
	}
	if t.app.Source.Type == hostbridge.SourceApt {
		plan.allowedAPTAppID = t.id
	}
	variables, err := desktopAppVariables(t)
	if err != nil {
		return plan, err
	}
	plan.variables = variables
	return plan, nil
}
