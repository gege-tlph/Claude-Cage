package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/hostbridge"
)

// The market's two browser plugins, as published.
const (
	chromeAppManifest = `{"name":"chrome-app","displayName":"Google Chrome","version":"0.1.0","description":"Open Google Chrome in the environment from the sidebar.",
		"engines":{"cage":">=0.2.8"},"kind":"guest","permissions":[],"categories":["network"],"contributes":{"desktopApps":[{"id":"chrome","title":"Google Chrome",
		"source":{"type":"apt","repository":"https://dl.google.com/linux/chrome-stable/deb/","suite":"stable","components":["main"],
		"key":"https://dl.google.com/linux/linux_signing_key.pub","fingerprint":"EB4C1BFD4F042F6DDDCCEC917721F63BD38B4796","package":"google-chrome-stable"},
		"command":["/usr/bin/google-chrome-stable","--no-default-browser-check"]}]}}`
	firefoxAppManifest = `{"name":"firefox-app","displayName":"Firefox","version":"0.1.0","description":"Open Firefox in the environment from the sidebar.",
		"engines":{"cage":">=0.2.8"},"kind":"guest","permissions":[],"categories":["network"],"contributes":{"desktopApps":[{"id":"firefox","title":"Firefox",
		"source":{"type":"apt","repository":"https://packages.mozilla.org/apt","suite":"mozilla","components":["main"],
		"key":"https://packages.mozilla.org/apt/repo-signing-key.gpg","fingerprint":"35BAA0B33E9EB396F59CA838C0BA5CE6DC6315A3","package":"firefox"},
		"command":["/usr/lib/firefox/firefox","--new-instance"]}]}}`
)

var browserPlugins = []struct{ name, app, manifest string }{
	{"chrome-app", "chrome", chromeAppManifest},
	{"firefox-app", "firefox", firefoxAppManifest},
}

func writeBrowserPlugin(t *testing.T, plugins, name, manifest string) desktopAppTarget {
	t.Helper()
	dir := filepath.Join(plugins, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, hostbridge.ManifestFile), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := hostbridge.LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	app := loaded.Contributes.DesktopApps[0]
	return desktopAppTarget{plugin: name, dir: dir, app: app, id: desktopAppInstance(name, app.ID)}
}

// The market offers both, and once installed each application opens. It offers
// the migration plugin as well; another plugin for a later format stays marked
// as not for this version.
func TestBrowserPluginsAreOfferedAndOpen(t *testing.T) {
	s := testServer(t)
	s.hostMarket.fetched = time.Now()
	for _, plugin := range browserPlugins {
		var entry hostbridge.MarketEntry
		if err := json.Unmarshal([]byte(plugin.manifest), &entry); err != nil {
			t.Fatal(err)
		}
		s.hostMarket.entries = append(s.hostMarket.entries, entry)
	}
	listed, err := hostbridge.CommunityMarket.Parse([]byte(`{"version":1,"plugins":[{"name":"environment-import","version":"0.9.1"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	s.hostMarket.entries = append(append(s.hostMarket.entries, listed...),
		hostbridge.MarketEntry{Name: "browser-restore", Kind: hostbridge.KindGuest, Engines: &hostbridge.Engines{Cage: ">=0.2.9"}})
	recorder := httptest.NewRecorder()
	s.getHostMarket(recorder, httptest.NewRequest(http.MethodGet, "/api/host-tools/market", nil))
	var market struct {
		Entries []struct {
			Name      string `json:"name"`
			Supported bool   `json:"supported"`
			Problem   string `json:"problem"`
		} `json:"entries"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &market); err != nil || len(market.Entries) != 4 {
		t.Fatalf("market: %v %s", err, recorder.Body)
	}
	for _, entry := range market.Entries {
		if want := entry.Name != "browser-restore"; entry.Supported != want || (entry.Problem == "") != want {
			t.Errorf("market entry %+v, want supported %v", entry, want)
		}
	}
	for _, plugin := range browserPlugins {
		writeBrowserPlugin(t, s.hostPluginDir(), plugin.name, plugin.manifest)
		if target, ok := s.desktopAppTarget(plugin.name, plugin.app); !ok || target.id != desktopAppInstance(plugin.name, plugin.app) {
			t.Errorf("%s: the installed plugin's application is not found", plugin.name)
		}
	}
	installed := 0
	for _, plugin := range s.hostToolsView().Plugins {
		if plugin.Name != "chrome-app" && plugin.Name != "firefox-app" {
			continue
		}
		installed++
		if !plugin.Supported || plugin.Problem != "" {
			t.Errorf("installed %s: supported %v, problem %q", plugin.Name, plugin.Supported, plugin.Problem)
		}
	}
	if installed != 2 {
		t.Fatalf("%d of the two installed plugins are listed", installed)
	}
}

// The install proxy opens the hosts each vendor's source and key are on, and
// no other; 数据管理 knows where each browser keeps its cache and profile.
func TestBrowserPluginReviews(t *testing.T) {
	for _, plugin := range browserPlugins {
		target := writeBrowserPlugin(t, t.TempDir(), plugin.name, plugin.manifest)
		review := reviewedDesktopApps[plugin.name]
		if review.appID != plugin.app || len(review.digests) == 0 {
			t.Fatalf("%s has no review: %+v", plugin.name, review)
		}
		var hosts []string
		for _, address := range []string{target.app.Source.Repository, target.app.Source.Key} {
			u, err := url.Parse(address)
			if err != nil {
				t.Fatal(err)
			}
			hosts = append(hosts, u.Hostname())
		}
		if hosts = slices.Compact(hosts); !slices.Equal(review.httpsHosts, hosts) {
			t.Errorf("%s opens %v, its source is on %v", plugin.name, review.httpsHosts, hosts)
		}
		if target.fullscreen() {
			t.Errorf("%s is kept in full screen, without its tabs", plugin.name)
		}
		// With a review of these files the install may use the source it adds.
		digest, err := hostbridge.PluginDigest(target.dir, target.plugin)
		if err != nil {
			t.Fatal(err)
		}
		review.digests = []string{digest}
		plan, err := prepareDesktopAppInstall(target, review)
		if err != nil || plan.allowedAPTAppID != target.id || plan.unreviewedPlugin != "" || !slices.Equal(plan.httpsHosts, hosts) {
			t.Errorf("%s install plan: %+v (%v)", plugin.name, plan, err)
		}
	}
	for name, want := range map[string]struct{ data, records []string }{
		"chrome-app":  {[]string{".cache/google-chrome"}, []string{".config/google-chrome"}},
		"firefox-app": {[]string{".cache/mozilla/firefox"}, []string{".mozilla/firefox", ".config/mozilla/firefox"}},
	} {
		if review := reviewedDesktopApps[name]; !slices.Equal(review.data, want.data) || !slices.Equal(review.records, want.records) {
			t.Errorf("%s keeps data in %v and records in %v, want %+v", name, review.data, review.records, want)
		}
	}
}

// browserAppEnvironment runs the installer's scripts on a folder standing in
// for the environment's file system, with commands in place of the package
// manager's: what a vendor's package does to the system is what theirs do.
type browserAppEnvironment struct {
	t        *testing.T
	bash     string
	python   string
	stubs    string
	root     string
	emulated bool
}

func newBrowserAppEnvironment(t *testing.T) *browserAppEnvironment {
	t.Helper()
	e := &browserAppEnvironment{t: t, stubs: t.TempDir(), root: filepath.ToSlash(t.TempDir()), emulated: runtime.GOOS == "windows"}
	var err error
	if e.bash, err = exec.LookPath("bash"); err != nil {
		t.Skip("bash not available")
	}
	if out, err := exec.Command(e.bash, "-c", "((BASH_VERSINFO[0] >= 4)) && env --version && find . -maxdepth 0 -printf ''").CombinedOutput(); err != nil {
		t.Skipf("the environment's bash and GNU tools are not available: %v %s", err, out)
	}
	if e.python, err = exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	commands := map[string]string{
		"sudo":      "#!/bin/bash\nwhile [[ $1 == -* ]]; do if [[ $1 == -u ]]; then shift; fi; shift; done\nexec \"$@\"\n",
		"flock":     "#!/bin/sh\nexit 0\n",
		"systemctl": "#!/bin/sh\ncase $1 in show) echo inactive;; is-active) exit 3;; esac\n",
		"dpkg":      "#!/bin/sh\necho amd64\n",
		"dpkg-query": `#!/bin/bash
[[ -e $ROOT/installed-${!#} ]] || exit 1
case "$*" in *Status-Abbrev*) printf 'ii ';; *Status*) printf 'install ok installed';; *) printf '1.0-1';; esac
`,
		"gpg":      "#!/bin/sh\ncase \"$*\" in *--list-keys*) echo \"fpr:::::::::$FINGERPRINT:\";; *--export*) echo keyring;; esac\n",
		"xdg-mime": "#!/bin/sh\nmkdir -p \"$HOME/.config\"\nprintf '[Default Applications]\\nx-scheme-handler/http=%s\\n' \"$2\" > \"$HOME/.config/mimeapps.list\"\n",
		// Read without a configuration of the caller's, the system's folder.
		"apt-config": "#!/bin/sh\n[ -z \"${APT_CONFIG:-}\" ] || exit 1\nprintf \"%s='%s'\\n\" \"$2\" \"$ROOT/etc/apt/sources.list.d/\"\n",
		"apt-cache":  "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$ROOT/apt-cache-requests\"\nprintf '%s:\\n  Installed: 1.0-1\\n  Candidate: 1.1-1\\n' chosen\n",
		"apt-get": `#!/bin/bash
printf '%s\n' "$*" >> "$ROOT/apt-requests"
program() { mkdir -p "$(dirname "$1")"; rm -f "$1"; printf '#!/bin/sh\n' > "$1"; chmod 0755 "$1"; }
case " $* " in
  *" install "*" google-chrome-stable "*)
    program "$ROOT/opt/google/chrome/chrome"
    program "$ROOT/usr/bin/google-chrome-stable"
    # Its alternatives, and its repository where apt-config says sources are.
    program "$ROOT/usr/bin/google-chrome"
    APT_CONFIG=$(command -v apt-config)
    eval "$("$APT_CONFIG" shell APT_SOURCESDIR Dir::Etc::sourceparts/d)"
    printf 'Types: deb\nURIs: https://dl.google.com/linux/chrome-stable/deb/\n' > "${APT_SOURCESDIR:-$ROOT/}google-chrome.sources"
    echo keyring > "$ROOT/usr/share/keyrings/google-chrome.gpg"
    : > "$ROOT/installed-google-chrome-stable" ;;
  *" install "*" firefox "*)
    program "$ROOT/usr/lib/firefox/firefox"
    : > "$ROOT/installed-firefox" ;;
  *" purge "*" google-chrome-stable "*)
    rm -rf "$ROOT/opt/google" "$ROOT/usr/bin/google-chrome" "$ROOT/usr/bin/google-chrome-stable" "$ROOT/installed-google-chrome-stable" ;;
  *" purge "*" firefox "*)
    rm -rf "$ROOT/usr/lib/firefox" "$ROOT/installed-firefox" ;;
esac
`,
	}
	if e.emulated {
		// Git Bash copies where ln -s would link: the link's text, as in
		// placeDriver. Windows' Python ends its lines with CR LF, and would
		// be given Git Bash's own folder for a path of the environment's.
		commands["ln"] = "#!/bin/bash\nprintf '%s' \"${@: -2:1}\" > \"${!#}\"\n"
		commands["python3"] = "#!/bin/bash\nset -o pipefail\nMSYS2_ARG_CONV_EXCL='*' \"$TEST_PYTHON\" \"$@\" | tr -d '\\r'\n"
		// Folder modes are Linux's.
		commands["mkdir"] = "#!/bin/bash\nif [[ $1 == -m ]]; then shift 2; elif [[ $2 == -m ]]; then set -- \"$1\" \"${@:4}\"; fi\nexec /usr/bin/mkdir \"$@\"\n"
	}
	for name, body := range commands {
		if err := os.WriteFile(filepath.Join(e.stubs, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, dir := range []string{"usr/bin", "usr/share/keyrings", "usr/local/share/applications", "usr/local/lib", "etc/apt/sources.list.d", "opt/google/chrome", "home/.config"} {
		if err := os.MkdirAll(filepath.Join(e.root, dir), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	e.write("usr/bin/chromium", "#!/bin/sh\n")
	e.write("usr/local/share/applications/workbench-web.desktop", "[Desktop Entry]\n")
	return e
}

func (e *browserAppEnvironment) write(name, body string) {
	e.t.Helper()
	if err := os.WriteFile(filepath.Join(e.root, name), []byte(body), 0o755); err != nil {
		e.t.Fatal(err)
	}
}

func (e *browserAppEnvironment) exists(name string) bool {
	_, err := os.Lstat(filepath.Join(e.root, name))
	return err == nil
}

// rooted leads the paths a script names into the folder.
func (e *browserAppEnvironment) rooted(script string) string {
	return strings.NewReplacer("/usr/local/", e.root+"/usr/local/", "/usr/share/keyrings", e.root+"/usr/share/keyrings", "/etc/apt/", e.root+"/etc/apt/",
		"/usr/bin/", e.root+"/usr/bin/", "/opt/", e.root+"/opt/").Replace(script)
}

// run runs prelude, the plugin's values and the script, whose own paths lead
// into the folder.
func (e *browserAppEnvironment) run(target desktopAppTarget, variables, script string) (string, error) {
	e.t.Helper()
	file := filepath.Join(e.t.TempDir(), "script.sh")
	body := "stubs=$1\nif command -v cygpath >/dev/null; then stubs=$(cygpath -u \"$stubs\"); fi\nexport PATH=$stubs:$PATH\n" +
		e.rooted(cage.ToolInstallPrelude()) + "\ncage_curl_download() { echo key > \"$1\"; }\n" + variables + cage.AppProgramScript() + e.rooted(linuxAppNames+script)
	if err := os.WriteFile(file, []byte(body), 0o644); err != nil {
		e.t.Fatal(err)
	}
	cmd := exec.Command(e.bash, file, e.stubs)
	cmd.Env = append(os.Environ(), "HOME="+e.root+"/home", "ROOT="+e.root, "DPKG_ROOT="+e.root, "TEST_PYTHON="+e.python, "FINGERPRINT="+target.app.Source.Fingerprint, "CAGE_APT_CONFIG="+e.root+"/apt.conf")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// The three names Chromium has where Chrome is missing are Chrome's while it
// is installed and Chromium's again once it is removed; web addresses go back
// to the workbench's browser, and nothing of the vendor's source stays.
func TestBrowserAppInstallCheckAndRemove(t *testing.T) {
	aliases := []string{"usr/bin/google-chrome", "usr/bin/google-chrome-stable", "opt/google/chrome/chrome"}
	for _, plugin := range browserPlugins {
		t.Run(plugin.name, func(t *testing.T) {
			e := newBrowserAppEnvironment(t)
			chromium := func() (left []string) {
				for _, alias := range aliases {
					if e.exists(alias) && readAlias(t, filepath.Join(e.root, alias), e.emulated) == e.root+"/usr/bin/chromium" {
						left = append(left, alias)
					}
				}
				return left
			}
			for _, alias := range aliases {
				if e.emulated {
					e.write(alias, e.root+"/usr/bin/chromium")
				} else if err := os.Symlink(e.root+"/usr/bin/chromium", filepath.Join(e.root, alias)); err != nil {
					t.Fatal(err)
				}
			}
			target := writeBrowserPlugin(t, t.TempDir(), plugin.name, plugin.manifest)
			variables, err := desktopAppVariables(target)
			if err != nil {
				t.Fatal(err)
			}
			if out, err := e.run(target, variables, linuxAppInstall); err != nil {
				t.Fatalf("install: %v\n%s", err, out)
			}
			chrome := plugin.name == "chrome-app"
			own, vendor := "etc/apt/sources.list.d/desktop-app-"+target.id+".list", "etc/apt/sources.list.d/google-chrome.sources"
			// Google's package brings its own source, which replaces ours;
			// Mozilla's does not.
			if e.exists(own) == chrome || e.exists(vendor) != chrome || e.exists("google-chrome.sources") {
				t.Fatalf("sources after the install: own %v, vendor's %v, at the root %v", e.exists(own), e.exists(vendor), e.exists("google-chrome.sources"))
			}
			if left := chromium(); chrome && len(left) != 0 || !chrome && len(left) != len(aliases) {
				t.Fatalf("names still Chromium's after the install: %v", left)
			}
			record, err := os.ReadFile(filepath.Join(e.root, "usr/local/lib/desktop-apps", target.id, "app.json"))
			if err != nil || !strings.Contains(string(record), target.app.Command[0]) || strings.Contains(string(record), "google-chrome.sources") != chrome {
				t.Fatalf("record %s (%v)", record, err)
			}

			// The update check reads the one source there is.
			out, err := e.run(target, variables, linuxAptLatest+linuxAppCheck)
			if err != nil || !strings.Contains(out, "CAGE_INSTALLED 1.0-1") || !strings.Contains(out, "CAGE_LATEST 1.1-1") {
				t.Fatalf("check: %v\n%s", err, out)
			}
			source := own
			if chrome {
				source = vendor
			}
			if asked, _ := os.ReadFile(filepath.Join(e.root, "apt-cache-requests")); !strings.Contains(string(asked), "Dir::Etc::sourcelist="+e.root+"/"+source) {
				t.Fatalf("the check read another source than %s: %s", source, asked)
			}

			// The browser was made the default one, as its first window offers.
			e.write("home/.config/mimeapps.list", "[Default Applications]\nx-scheme-handler/http="+plugin.app+".desktop\n")
			for range 2 { // A second removal finds nothing left to take.
				if out, err := e.run(target, "app_id="+target.id+"\n", linuxAppRemove); err != nil {
					t.Fatalf("remove: %v\n%s", err, out)
				}
				if left := chromium(); len(left) != len(aliases) {
					t.Fatalf("names Chromium has again: %v of %v", left, aliases)
				}
			}
			for _, name := range []string{own, vendor, "usr/share/keyrings/google-chrome.gpg", "usr/share/keyrings/desktop-app-" + target.id + ".gpg", "usr/local/lib/desktop-apps/" + target.id} {
				if e.exists(name) {
					t.Errorf("%s stays after the removal", name)
				}
			}
			if defaults, _ := os.ReadFile(filepath.Join(e.root, "home/.config/mimeapps.list")); !strings.Contains(string(defaults), "x-scheme-handler/http=workbench-web.desktop") {
				t.Errorf("web addresses open with:\n%s", defaults)
			}
		})
	}
}

// readAlias is where the link at path points, or a program's own first line.
func readAlias(t *testing.T, path string, emulated bool) string {
	t.Helper()
	if info, err := os.Lstat(path); err == nil && !emulated && info.Mode()&os.ModeSymlink == 0 {
		return ""
	}
	return readCurrent(t, path, emulated)
}
