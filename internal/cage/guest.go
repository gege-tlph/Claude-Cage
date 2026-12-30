package cage

import (
	"al.essio.dev/pkg/shellescape"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/offlinepack"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

//go:embed guest-setup.sh
var guestDependencies string

//go:embed guest-services.sh
var guestServices string

//go:embed guest-wait-services.py
var guestWaitServices string

//go:embed claude-account.py
var claudeAccountHelper string

//go:embed client_runtime.py
var ClientRuntimeHelper string

func clientRuntimeScript() string {
	return "sudo install -d -m 0755 /usr/local/libexec\nsudo tee /usr/local/bin/client_runtime.py >/dev/null <<'CLIENT_RUNTIME'\n" + ClientRuntimeHelper + "\nCLIENT_RUNTIME\nsudo chmod 0644 /usr/local/bin/client_runtime.py\n"
}

func claudeAccountScript() string {
	return clientRuntimeScript() +
		"sudo tee /usr/local/libexec/claude-account >/dev/null <<'CAGE_CLAUDE_ACCOUNT'\n" + claudeAccountHelper + "\nCAGE_CLAUDE_ACCOUNT\nsudo chmod 0755 /usr/local/libexec/claude-account\n" +
		`sudo install -d -m 0755 /usr/local/libexec/claude-wrapper
sudo tee /usr/local/libexec/claude-wrapper/claude >/dev/null <<'CAGE_CLAUDE_SHIM'
#!/bin/sh
exec /usr/local/libexec/claude-account run "$ACCOUNT_PROFILE_ID" "$@"
CAGE_CLAUDE_SHIM
sudo chmod 0755 /usr/local/libexec/claude-wrapper/claude
`
}

// guestUnits writes and loads the systemd units of the sections after it.
//
//go:embed guest-units.sh
var guestUnits string

//go:embed guest-audio.sh
var guestAudio string

//go:embed guest-audio-input.py
var guestAudioInput string

func guestAudioInputScript() string {
	return "sudo install -d -m 0755 /usr/local/libexec\nsudo tee /usr/local/libexec/audio-input >/dev/null <<'CAGE_AUDIO_INPUT'\n" + guestAudioInput + "\nCAGE_AUDIO_INPUT\nsudo chmod 0755 /usr/local/libexec/audio-input\n"
}

//go:embed guest-memory.sh
var guestMemory string

//go:embed novnc-patch.py
var novncPatch string

//go:embed clipboard.js
var clipboardJS string

//go:embed browser-vault.mjs
var browserVault string

//go:embed browser-agent.mjs
var browserAgent string

//go:embed browser-homepage.mjs
var browserHomepage string

//go:embed browser-visibility.mjs
var browserVisibility string

//go:embed browser-wheel.mjs
var browserWheel string

//go:embed browser-loading.mjs
var browserLoading string

//go:embed display-density.mjs
var displayDensity string

//go:embed display-governor.py
var displayGovernor string

// The desktops' display server (display-server.sh): a GPU output through
// gpu-display.py and display-input.py when the guest offers them
// (GPUDisplayScript), Xtigervnc otherwise.
var (
	//go:embed gpu-display-setup.sh
	gpuDisplaySetup string
	//go:embed display-server.sh
	displayServer string
	//go:embed gpu-display.py
	gpuDisplay string
	//go:embed display-input.py
	displayInput string
	//go:embed gpu-names.py
	gpuNames string
	//go:embed chromium-gl.sh
	chromiumGL string
)

// gpuNamesScript has the guest's programs read the name of the card that
// draws for the virtual GPU (gpu-names.py), asked at every start: the disk
// may have moved to a computer with another card. Without the virtual GPU
// the file goes; when the card cannot be asked, the one in place stays.
func gpuNamesScript() string {
	return "sudo install -d -m 0755 /usr/local/libexec\n" +
		"sudo tee /usr/local/libexec/gpu-names >/dev/null <<'CAGE_GPU_NAMES'\n" + strings.TrimRight(gpuNames, "\n") + "\nCAGE_GPU_NAMES\nsudo chmod 0755 /usr/local/libexec/gpu-names\n" + `if [ -d /usr/share/drirc.d ]; then
  if gpu_names=$(sudo /usr/local/libexec/gpu-names); then
    if [ -n "$gpu_names" ]; then
      printf '%s\n' "$gpu_names" | sudo tee /usr/share/drirc.d/99-gpu-names.conf.new >/dev/null && sudo mv -f /usr/share/drirc.d/99-gpu-names.conf.new /usr/share/drirc.d/99-gpu-names.conf || echo 'The graphics card keeps the names it had: its configuration file could not be written.' >&2
    else
      sudo rm -f /usr/share/drirc.d/99-gpu-names.conf
    fi
  else
    echo 'The graphics card keeps the names it had: the card could not be asked.' >&2
  fi
fi
unset gpu_names
` + browserGLScript()
}

// browserGLScript settles the OpenGL version the guest's Chromium-based
// programs report (gpu-names.py browser-gl, the only place that decides) and
// leaves it in /run for this boot. Chromium's own launcher reads it through
// /etc/chromium.d, for the workbench's browser, the account browsers and any
// other start of Chromium; Claude Desktop's sessions read it where they start
// the program (claude-desktop-session.sh, linux-account-desktop.sh). When the
// card cannot be asked there is no file, and the programs report the version
// they have.
func browserGLScript() string {
	return "sudo install -d -m 0755 /etc/chromium.d\n" +
		"sudo tee /etc/chromium.d/gl-version >/dev/null <<'CAGE_CHROMIUM_GL'\n" + strings.TrimRight(chromiumGL, "\n") + "\nCAGE_CHROMIUM_GL\n" + `if browser_gl=$(sudo /usr/local/libexec/gpu-names browser-gl) && [ -n "$browser_gl" ]; then
  if ! { sudo install -d -m 0755 /run/gpu-display && printf '%s\n' "$browser_gl" | sudo tee /run/gpu-display/browser-gl.env.new >/dev/null && sudo mv -f /run/gpu-display/browser-gl.env.new /run/gpu-display/browser-gl.env; }; then
    sudo rm -f /run/gpu-display/browser-gl.env /run/gpu-display/browser-gl.env.new
    echo 'Chromium-based programs report the OpenGL version they have: /run/gpu-display/browser-gl.env could not be written.' >&2
  fi
else
  sudo rm -f /run/gpu-display/browser-gl.env
fi
unset browser_gl
`
}

func displayGovernorScript() string {
	// A first install can reach this before anything else created libexec.
	script := "sudo install -d -m 0755 /usr/local/libexec\n" +
		"sudo tee /usr/local/libexec/display-governor >/dev/null <<'CAGE_DISPLAY_GOVERNOR'\n" + displayGovernor + "\nCAGE_DISPLAY_GOVERNOR\nsudo chmod 0755 /usr/local/libexec/display-governor\n"
	// The display programs are written by every guest start and by each
	// opening of Claude Desktop or a plugin application, which can run at
	// once: they take turns on libexec itself, and each program takes its
	// place by a rename, so a display starting meanwhile reads either the
	// earlier or the new program whole.
	script += "{\nflock -w 30 9 || echo 'The display programs are written without waiting for another writer (30 s).' >&2\ndisplay_outputs_program=\n"
	for _, file := range []struct{ name, body string }{{"display-server", displayServer}, {"gpu-display", gpuDisplay}, {"display-input", displayInput}} {
		path := "/usr/local/libexec/" + file.name
		script += "sudo tee " + path + ".new.$$ >/dev/null <<'CAGE_DISPLAY_FILE'\n" + strings.TrimRight(file.body, "\n") + "\nCAGE_DISPLAY_FILE\nsudo chmod 0755 " + path + ".new.$$\n" +
			"if sudo cmp -s " + path + ".new.$$ " + path + "; then sudo rm -f " + path + ".new.$$; else sudo mv -f " + path + ".new.$$ " + path
		if file.name == "gpu-display" {
			script += "; display_outputs_program=changed"
		}
		script += "; fi\n"
	}
	// The service that hands out the GPU outputs runs the program it started
	// with. Starting it again ends the displays on every output, and only
	// the browser's display starts again by itself: while a desktop has an
	// output, a new program waits (program-changed, gone at the next boot)
	// for a run of this when none has, or for the next start of the guest.
	script += `if systemctl is-active --quiet gpu-display.service; then
  if [ -n "$display_outputs_program" ]; then sudo touch /run/gpu-display/program-changed; fi
  if [ -e /run/gpu-display/program-changed ] && ! python3 -I -c 'import json, sys; heads = json.load(open("/run/gpu-display/heads.json")).get("heads", []); sys.exit(0 if any(h.get("user") != "cage-browser" for h in heads) else 1)' 2>/dev/null; then
    sudo rm -f /run/gpu-display/program-changed
    sudo systemctl restart gpu-display.service || echo 'The GPU display service did not start again; the desktops keep their VNC display.' >&2
  fi
else
  sudo rm -f /run/gpu-display/program-changed
fi
unset display_outputs_program
} 9</usr/local/libexec
`
	return script
}

//go:embed browser-phone.mjs
var phoneBrowser string

//go:embed browser-phone-network.mjs
var phoneBrowserNetwork string

//go:embed browser-private.mjs
var browserPrivate string

//go:embed browser-cookies.mjs
var browserCookies string

//go:embed browser-extensions.mjs
var browserExtensions string

//go:embed browser-history.mjs
var browserHistory string

//go:embed browser-extension-archive.py
var browserExtensionArchive string

//go:embed browser-clipboard.mjs
var browserClipboard string

//go:embed split-extension/manifest.json
var splitManifest string

//go:embed split-extension/control.html
var splitPage string

//go:embed split-extension/settings.html
var browserSettingsPage string

//go:embed split-extension/control.js
var splitControl string

func splitExtensionScript() string {
	return "split_directory=/usr/local/lib/cage-split\nsudo install -d -m 0755 \"$split_directory\"\n" +
		"sudo tee \"$split_directory\"/manifest.json >/dev/null <<'CAGE_MANIFEST'\n" + splitManifest + "\nCAGE_MANIFEST\n" +
		"sudo tee \"$split_directory\"/control.html >/dev/null <<'CAGE_HTML'\n" + splitPage + "\nCAGE_HTML\n" +
		"sudo tee \"$split_directory\"/settings.html >/dev/null <<'CAGE_SETTINGS_HTML'\n" + browserSettingsPage + "\nCAGE_SETTINGS_HTML\n" +
		"sudo tee \"$split_directory\"/control.js >/dev/null <<'CAGE_CONTROL'\n" + splitControl + "\nCAGE_CONTROL\n"
}

func browserClipboardScript() string {
	return sharedClipboardScript() + "sudo tee /usr/local/lib/browser-clipboard.mjs >/dev/null <<'CAGE_BROWSER_CLIPBOARD'\n" + browserClipboard + "\nCAGE_BROWSER_CLIPBOARD\n"
}

//go:embed browser-audit.mjs
var browserAudit string

//go:embed device-observation.mjs
var deviceObservation string

func deviceObservationScript() string {
	return "sudo tee /usr/local/lib/device-observation.mjs >/dev/null <<'CAGE_DEVICE_OBSERVATION'\n" + deviceObservation + "\nCAGE_DEVICE_OBSERVATION\n"
}

//go:embed browser-downloads.mjs
var browserDownloads string

//go:embed browser-uploads.mjs
var browserUploads string

//go:embed editor-migrate.py
var editorMigrate string

//go:embed save-download.py
var saveDownload string

//go:embed image-input.py
var imageInput string

//go:embed desktop-files.py
var desktopFiles string

//go:embed desktop-downloads.py
var desktopDownloads string

//go:embed native-ime.py
var nativeIME string

//go:embed native-ime-session.sh
var nativeIMESession string

//go:embed native-input.mjs
var nativeInputClient string

func nativeInputScript() string {
	return "\nsudo tee /usr/local/libexec/native-input >/dev/null <<'CAGE_NATIVE_INPUT'\n" + nativeIME + "\nCAGE_NATIVE_INPUT\nsudo chmod 0755 /usr/local/libexec/native-input\n" +
		"sudo tee /usr/local/libexec/input-session >/dev/null <<'CAGE_INPUT_SESSION'\n" + nativeIMESession + "\nCAGE_INPUT_SESSION\nsudo chmod 0755 /usr/local/libexec/input-session\n" +
		"sudo tee /usr/local/lib/native-input.mjs >/dev/null <<'CAGE_INPUT_CLIENT'\n" + nativeInputClient + "\nCAGE_INPUT_CLIENT\n" +
		"printf 'cage-browser ALL=(cage) NOPASSWD: /usr/local/libexec/native-input --request, /usr/local/libexec/native-input --relay\\n' | sudo tee /etc/sudoers.d/native-input >/dev/null\nsudo chmod 0440 /etc/sudoers.d/native-input\n"
}

func fileInputScript() string {
	return "\nsudo tee /usr/local/libexec/desktop-files >/dev/null <<'CAGE_DESKTOP_FILES'\n" + desktopFiles + "\nCAGE_DESKTOP_FILES\nsudo chmod 0755 /usr/local/libexec/desktop-files\n" +
		"sudo tee /usr/local/lib/desktop-downloads.py >/dev/null <<'CAGE_DESKTOP_DOWNLOADS'\n" + desktopDownloads + "\nCAGE_DESKTOP_DOWNLOADS\n" +
		"sudo tee /usr/local/libexec/save-download >/dev/null <<'CAGE_DESKTOP_DOWNLOAD_COPY'\n" + saveDownload + "\nCAGE_DESKTOP_DOWNLOAD_COPY\nsudo chmod 0755 /usr/local/libexec/save-download\n"
}

func imageInputScript() string {
	return nativeInputScript() + fileInputScript() + "\nsudo tee /usr/local/libexec/image-input >/dev/null <<'CAGE_IMAGE_INPUT'\n" + imageInput + "\nCAGE_IMAGE_INPUT\nsudo chmod 0755 /usr/local/libexec/image-input\n"
}

func phoneBrowserScript() string {
	return "\nsudo tee /usr/local/lib/browser-phone.mjs >/dev/null <<'PHONE_BROWSER_MODULE'\n" + phoneBrowser + "\nPHONE_BROWSER_MODULE\n" +
		"sudo tee /usr/local/lib/browser-phone-network.mjs >/dev/null <<'PHONE_NETWORK_MODULE'\n" + phoneBrowserNetwork + "\nPHONE_NETWORK_MODULE\n"
}

func browserServices() string {
	// Earlier versions installed an unused Tailscale stdio client here.
	return "sudo rm -f /usr/local/lib/tailnet-client.mjs\n" + deviceObservationScript() + "sudo tee /usr/local/lib/wait-services.py >/dev/null <<'CAGE_WAIT_SERVICES'\n" + guestWaitServices + "\nCAGE_WAIT_SERVICES\n" + "sudo tee /usr/local/lib/browser-homepage.mjs >/dev/null <<'CAGE_BROWSER_HOMEPAGE'\n" + browserHomepage + "\nCAGE_BROWSER_HOMEPAGE\n" + "sudo tee /usr/local/lib/browser-visibility.mjs >/dev/null <<'CAGE_BROWSER_VISIBILITY'\n" + browserVisibility + "\nCAGE_BROWSER_VISIBILITY\nsudo tee /usr/local/lib/browser-wheel.mjs >/dev/null <<'CAGE_BROWSER_WHEEL'\n" + browserWheel + "\nCAGE_BROWSER_WHEEL\nsudo tee /usr/local/lib/browser-loading.mjs >/dev/null <<'CAGE_BROWSER_LOADING'\n" + browserLoading + "\nCAGE_BROWSER_LOADING\nsudo tee /usr/local/lib/display-density.mjs >/dev/null <<'CAGE_DISPLAY_DENSITY'\n" + displayDensity + "\nCAGE_DISPLAY_DENSITY\n" + displayGovernorScript() + PhoneDesktopProvisionScript() + phoneBrowserScript() + "\nsudo tee /usr/local/lib/browser-extensions.mjs >/dev/null <<'CAGE_BROWSER_EXTENSIONS'\n" + browserExtensions + "\nCAGE_BROWSER_EXTENSIONS\n" + "\nsudo tee /usr/local/lib/browser-history.mjs >/dev/null <<'CAGE_BROWSER_HISTORY'\n" + browserHistory + "\nCAGE_BROWSER_HISTORY\n" + "\nsudo tee /usr/local/lib/browser-extension-archive.py >/dev/null <<'CAGE_EXTENSION_ARCHIVE'\n" + browserExtensionArchive + "\nCAGE_EXTENSION_ARCHIVE\n" + "\nsudo tee /usr/local/lib/browser-private.mjs >/dev/null <<'CAGE_BROWSER_PRIVATE'\n" + browserPrivate + "\nCAGE_BROWSER_PRIVATE\n" + "\nsudo tee /usr/local/lib/browser-cookies.mjs >/dev/null <<'CAGE_BROWSER_COOKIES'\n" + browserCookies + "\nCAGE_BROWSER_COOKIES\n" + "\nsudo tee /usr/local/lib/browser-vault.mjs >/dev/null <<'CAGE_BROWSER_VAULT'\n" + browserVault + "\nCAGE_BROWSER_VAULT\n" + guestMemory + "\n" + guestDiskGrow + "\n" + guestDiagnostics() + guestAudioInputScript() + guestAudio + "\n" + guestOpenScript() + splitExtensionScript() + browserClipboardScript() + imageInputScript() + "\nsudo tee /usr/local/lib/browser-uploads.mjs >/dev/null <<'CAGE_BROWSER_UPLOADS'\n" + browserUploads + "\nCAGE_BROWSER_UPLOADS\n" + guestServices + "\nsudo tee /usr/local/lib/browser-downloads.mjs >/dev/null <<'CAGE_BROWSER_DOWNLOADS'\n" + browserDownloads + "\nCAGE_BROWSER_DOWNLOADS\n" + "\nsudo tee /usr/local/libexec/editor-migrate >/dev/null <<'CAGE_EDITOR_MIGRATE'\n" + editorMigrate + "\nCAGE_EDITOR_MIGRATE\nsudo chmod 0755 /usr/local/libexec/editor-migrate\n" + "\nsudo tee /usr/local/libexec/apply-theme >/dev/null <<'CAGE_APPLY_THEME'\n" + GuestThemeScript + "\nCAGE_APPLY_THEME\nsudo chmod 0755 /usr/local/libexec/apply-theme\n" + "\nif [ -f /usr/local/libexec/claude-desktop-session ]; then sudo tee /usr/local/libexec/claude-desktop-session >/dev/null <<'CAGE_CLAUDE_SESSION'\n" + claudeDesktopSession + "\nCAGE_CLAUDE_SESSION\nsudo chmod 0755 /usr/local/libexec/claude-desktop-session\nfi\n" + "if [ -f /usr/local/libexec/claude-desktop-open ]; then sudo tee /usr/local/libexec/claude-desktop-open >/dev/null <<'CAGE_CLAUDE_OPEN'\n" + claudeDesktopOpen + "\nCAGE_CLAUDE_OPEN\nsudo chmod 0755 /usr/local/libexec/claude-desktop-open\nfi\n" + "\nsudo tee /usr/local/lib/browser-audit.mjs >/dev/null <<'CAGE_BROWSER_AUDIT'\n" + browserAudit + "\nCAGE_BROWSER_AUDIT\n" + "\nsudo tee /usr/local/lib/browser-agent.mjs >/dev/null <<'CAGE_BROWSER_AGENT'\n" + browserAgent + "\nCAGE_BROWSER_AGENT\n" + "sudo tee /usr/local/libexec/save-download >/dev/null <<'CAGE_DOWNLOAD_HELPER'\n" + saveDownload + "\nCAGE_DOWNLOAD_HELPER\nsudo chmod 0755 /usr/local/libexec/save-download\nprintf 'cage-browser ALL=(root) NOPASSWD: /usr/local/libexec/save-download *\\n' | sudo tee /etc/sudoers.d/save-download >/dev/null\nsudo chmod 0440 /etc/sudoers.d/save-download\n" + "\nsudo python3 - \"$cage_novnc_root\" <<'CAGE_NOVNC_PATCH'\n" + novncPatch + "\nCAGE_NOVNC_PATCH\n" + "\nsudo tee \"$cage_novnc_root/cage-clipboard.js\" >/dev/null <<'CAGE_CLIPBOARD_JS'\n" + clipboardJS + "\nCAGE_CLIPBOARD_JS\n" + `sudo python3 - <<'PYCODE'
from pathlib import Path
import re
p = Path("/usr/share/novnc/vnc.html")
s = p.read_text()
tag = '<script type="module" src="cage-clipboard.js?cage=8"></script>'
pattern = r'<script type="module" src="cage-clipboard\.js(?:\?cage=\d+)?"></script>'
if re.search(pattern, s):
    s = re.sub(pattern, lambda _: tag, s)
else:
    s = s.replace("</body>", tag + "\n</body>")
p.write_text(s)
PYCODE
`
}

// GuestSetup defines the tool and APT functions before the first package
// install, so every install of the script shares one lock deadline.
var GuestSetup = APTBootstrapScript + "\n" + toolInstallFunctions() + "\n" + guestUnits + "\n" + guestDependencies + "\n" + browserServices()

//go:embed editor-theme.json
var editorTheme string

//go:embed guest-theme.py
var GuestThemeScript string

// guestMigrationScript moves environments installed by earlier versions to
// the current names. It is the only place those names remain.
//
//go:embed guest-migrate.sh
var guestMigrate string

// dataRelocation gives the user's data directory its current name. It runs
// as the work account, first, so that a failure stops the update before
// anything else changes.
//
//go:embed data-relocate.py
var dataRelocation string

var guestMigrationScript = "python3 -I - \"$HOME\" \"$(date -u +%Y%m%dT%H%M%SZ)\" <<'DATA_RELOCATE'\n" + dataRelocation + "\nDATA_RELOCATE\n" + guestMigrate

// guestLegacyCleanup removes what earlier versions installed under former
// names once no process started before the update can still use it.
//
//go:embed guest-legacy-cleanup.sh
var guestLegacyCleanup string

//go:embed guest-start.sh
var guestStart string

//go:embed guest-env.sh
var guestEnv string

//go:embed tool-versions.env
var toolVersions string

//go:embed tool-download.py
var toolDownload string

//go:embed guest-tools.sh
var guestToolBody string

//go:embed apt-lock.sh
var aptLock string

//go:embed guest-apt.sh
var guestAPT string

// APTFunctions provides the shared APT entry point (cage_apt_get) to
// standalone guest scripts.
var APTFunctions = aptLock + "\n" + guestAPT + "\n"

var guestTools = APTFunctions + guestToolBody

//go:embed debian-mirrors.sh
var DebianMirrorsScript string

//go:embed apt-bootstrap.sh
var aptBootstrap string

// APTBootstrapScript preserves the temporary maintenance proxy through sudo.
// It sets the script's one APT lock wait budget (cage_apt_get, guest-apt.sh)
// before any subshell can copy it. The bootstrap's own wait for an
// interrupted installation or its APT upgrade is a stage of its own, with a
// budget of the same length.
var APTBootstrapScript = aptBootstrapScript(false)

// aptBootstrapScript with configureAll replays dpkg's pending configuration
// even when its journal is empty, waiting for a lock holder as for a journal.
func aptBootstrapScript(configureAll bool) string {
	arg := ""
	if configureAll {
		arg = " -- configure-all"
	}
	return "set -e\n" + aptLock + `: "${cage_apt_lock_left:=$cage_apt_lock_wait}" "${cage_apt_lock_waited:=0}"
` + "sudo env CAGE_APT_LOCK_WAIT=\"$cage_apt_lock_wait\" APT_CONFIG=\"${CAGE_APT_CONFIG:-/dev/null}\" sh -se" + arg + " <<'CAGE_APT_BOOTSTRAP'\n" + aptBootstrap + "\nCAGE_APT_BOOTSTRAP\n"
}

// DebianPrepareScript runs before Lima's own dependency installation as well
// as Cage setup. Its version check also covers previously created guests.
var DebianPrepareScript = DebianPrepareScriptFor("")

// DebianSourcesOnDemand takes DebianPrepareScript's place for an environment
// start. The start script runs the APT bootstrap itself; the Debian source
// probe (debian-mirrors.sh), which reaches the network, waits for the first
// package install of the start (DebianSourcesBeforeInstall), once. A start
// that installs nothing leaves the lists as the last probe wrote them, the
// official source last among them.
var DebianSourcesOnDemand = "cage_prepare_debian_sources() {\n  [ -z \"${cage_debian_sources_ready:-}\" ] || return 0\n  cage_debian_sources_ready=1\n" + debianMirrorChoice("") + DebianMirrorsScript + "\n}\n"

// DebianSourcesBeforeInstall precedes a package install that may run in a
// start: it probes the sources there (DebianSourcesOnDemand), and does
// nothing where the operation probed them before (DebianPrepareScript).
const DebianSourcesBeforeInstall = "if command -v cage_prepare_debian_sources >/dev/null 2>&1; then cage_prepare_debian_sources; fi\n"

// DebianMirrorEnv carries the workbench's Debian source choice to the host
// cage CLI. It stays on the host: the guest receives the validated value as
// a non-exported shell variable of the preparation script. The cloud image
// build's CAGE_DEBIAN_MIRROR names a mirror URL instead, hence the distinct
// name.
const DebianMirrorEnv = "CAGE_DEBIAN_MIRROR_ORDER"

// GuestThemeEnv carries the workbench's resolved light/dark variant into guest startup scripts.
const GuestThemeEnv = "CAGE_GUEST_THEME"

// DisplayScaleEnv carries the workbench's display density for this start to
// the host cage CLI. It is the one in force there, which a workbench.json
// that could not be read, or has been released since, does not tell.
const DisplayScaleEnv = "CAGE_START_DISPLAY_SCALE"

// GuestThemeVar is the name the variant goes by inside the environment.
const GuestThemeVar = "GUEST_THEME"

// InstallTLS12Env carries the user's explicit opt-in TLS 1.2 compatibility
// switch to the host cage CLI. It stays on the host; when set to "1", setup
// and tool-update subshells create a temporary CURL_HOME capped at TLS 1.2 so
// curl avoids proxy egresses that drop TLS 1.3 ClientHello packets. It defaults
// to off and never alters runtime browsing or API traffic.
const InstallTLS12Env = "CAGE_INSTALL_TLS12_COMPAT"

// InstallTLS12Prelude configures a temporary curl config capped at TLS 1.2 for
// the current install or tool-update shell when enabled is true. When false
// (the default), it emits nothing so TLS 1.3 stays active.
func InstallTLS12Prelude(enabled bool) string {
	if !enabled {
		return ""
	}
	return `_curl_compat_home="$(mktemp -d)"
printf 'tls-max = "1.2"\n' > "$_curl_compat_home/.curlrc"
export CURL_HOME="$_curl_compat_home"
trap 'rm -rf "$_curl_compat_home"' EXIT
`
}

// ValidDebianMirror reports whether preference names a Debian source policy:
// "auto" (official first), "official" (pinned), or "nju" / "ustc" (that
// domestic mirror first, the other next, the official source last).
func ValidDebianMirror(preference string) bool {
	switch preference {
	case "auto", "official", "nju", "ustc":
		return true
	}
	return false
}

func debianMirrorChoice(preference string) string {
	if !ValidDebianMirror(preference) {
		return ""
	}
	return "debian_mirror_choice=" + preference + "\n"
}

// DebianPrepareScriptFor pins the source policy for this run. An empty or
// unknown preference keeps the guest's saved choice or its default probe.
func DebianPrepareScriptFor(preference string) string {
	return "#!/bin/sh\n" + APTBootstrapScript + "\n" + debianMirrorChoice(preference) + DebianMirrorsScript
}

//go:embed apt-download.py
var aptDownload string

// aptFetch defines cage_apt_fetch, which cage_apt_get calls before an
// installation where it is defined (guest-apt.sh): the archives APT is about
// to fetch come over a few connections into its cache (apt-download.py).
// Without Python, or with the full package's repositories, which hold the
// archives, it does nothing. Whatever it does not fetch APT does.
var aptFetch = `
cage_apt_fetch() {
  local status=0
  if [ ! -x /usr/bin/python3 ] || [ -s /var/cache/cage-offline/apt/sources.list ]; then return 0; fi
  sudo env APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" CAGE_SETUP_PROGRESS="${CAGE_SETUP_PROGRESS:-}" /usr/bin/python3 -I - "$@" <<'CAGE_APT_DOWNLOAD' || status=$?
` + aptDownload + `
CAGE_APT_DOWNLOAD
  if (( status >= 128 )); then return "$status"; fi
}
# After an installation: what the download had kept of archives that APT then
# fetched itself. What it kept of others is for the attempt that needs them.
cage_apt_fetch_tidy() {
  local archives=''
  eval "$(APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-config shell archives Dir::Cache::archives/d 2>/dev/null || :)"
  archives=${archives%/}
  if [ -z "$archives" ] || [ ! -d "$archives-parts" ]; then return 0; fi
  sudo sh -c 'cd "$1-parts" || exit 0
for kept in *.deb-*; do if [ -e "$1/${kept%-*}" ]; then rm -rf -- "./$kept" "$1/partial/${kept%-*}.joining"; fi; done
cd /; rmdir "$1-parts" 2>/dev/null || :' sh "$archives" </dev/null || :
}
`

func toolInstallFunctions() string {
	return toolVersions + offlinepack.FetchFunction + aptFetch + `
cage_curl_download() {
  if cage_offline_fetch "$@"; then return 0; fi
  CAGE_SETUP_PROGRESS="${CAGE_SETUP_PROGRESS:-}" python3 - "$@" <<'CAGE_DOWNLOAD_IDLE'
` + toolDownload + `
CAGE_DOWNLOAD_IDLE
}
` + guestTools + `
cage_install_chromium() {
  cage_apt_get install -y --no-install-recommends chromium chromium-l10n
}
`
}

func ToolInstallPrelude() string { return toolInstallFunctions() }

func RequiredToolVersions() map[string]string {
	result := map[string]string{"chromium": "Debian security repository"}
	for _, line := range strings.Split(toolVersions, "\n") {
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch key {
		case "CAGE_CODE_SERVER_VERSION":
			result["code_server"] = value
		case "CAGE_MISE_VERSION":
			result["mise"] = value
		case "CAGE_GH_VERSION":
			result["gh"] = value
		}
	}
	result["claude"] = "官方最新版（下载时解析）"
	return result
}

func ToolsUpdateScript() string { return ToolsUpdateScriptFor(false) }

func ToolsUpdateScriptFor(tls12Compat bool) string {
	return "set -euo pipefail\nexport PATH=\"$HOME/.local/bin:$PATH\"\n" + InstallTLS12Prelude(tls12Compat) + aptBootstrapScript(true) + ToolInstallPrelude() + `
echo 'CAGE_STEP sources'
cage_repair_tool_packages
cage_apt_get update
cage_remove_cut_installations
cage_complete_interrupted_packages
echo 'CAGE_STEP chromium'
cage_install_chromium
if timeout 60 chromium --version </dev/null >/dev/null 2>&1; then cage_discard_former_packages chromium chromium-common chromium-l10n chromium-sandbox || :; fi
echo 'CAGE_STEP display'
cage_apt_get install -y --no-install-recommends python3-xlib || echo 'python3-xlib is unavailable; displays keep their full refresh rate.' >&2
cage_apt_get install -y --no-install-recommends xsettingsd || echo 'xsettingsd is unavailable; displays keep their configured density.' >&2
echo 'CAGE_STEP devtools'
cage_install_tool mise
cage_discard_former_downloads mise || :
cage_install_tool gh
cage_discard_former_downloads gh || :
echo 'CAGE_STEP editor'
cage_install_tool code-server
cage_discard_former_downloads code-server || :
echo 'CAGE_STEP claude'
cage_install_tool claude
cage_discard_former_downloads claude || :
# dpkg syncs what it installs; npm and the mise and Claude Code downloads do
# not. A VM killed within half a minute of an update left a Claude Code that
# crashed on start (exit-during-update check K4: claude --version, rc 139).
sync
printf 'Cage tool packages are ready; applying browser and editor components.\n'
`
}

func (c Config) EnvironmentScript() string {
	env := fmt.Sprintf("CAGE_TZ=%s\nCAGE_LOCALE=%s\nexport BROWSER_LANG=%s\n", shellescape.Quote(c.Timezone), shellescape.Quote(c.Locale), shellescape.Quote(c.BrowserLanguage))
	if theme := os.Getenv(GuestThemeEnv); theme == "light" || theme == "dark" {
		// A session variable: steps that need it pass it on themselves.
		env += fmt.Sprintf("%s=%s\n", GuestThemeVar, shellescape.Quote(theme))
	}
	return env + guestEnv
}

// guestStartSudo skips, during a start, the privileged writes that would
// change nothing (guest-start-sudo.sh).
//
//go:embed guest-start-sudo.sh
var guestStartSudo string

func (c Config) StartScript() string {
	body := guestStartSudo + "\n" + c.EnvironmentScript() + "\n" + componentStartScript()
	return c.GuestProfile.Linux(markGuestStart(body))
}

// DisplayPartsEnv set to 1 builds the base environment with the direct
// display's parts (gpu-display-setup.sh) on any host. Windows hosts, which
// offer the direct display, always build it with them; the full package's
// data is collected on Linux with it set, so that its archives hold them.
const DisplayPartsEnv = "CAGE_DISPLAY_PARTS"

func (c Config) SetupScript() string {
	script := GuestSetup
	if runtime.GOOS == "windows" || os.Getenv(DisplayPartsEnv) == "1" {
		script += "\nGPU_DISPLAY_INSTALL=1\n" + gpuDisplaySetup
	}
	return c.GuestProfile.Linux(script)
}

// clearAccountComment empties the work account's comment field. Environments
// created by earlier versions copied the host account's full name into it.
// Only the comment changes; the account, its groups and home stay as they are.
const clearAccountComment = `account_name=$(id -un)
if [ -n "$(getent passwd "$account_name" | cut -d: -f5)" ]; then sudo usermod -c '' "$account_name" || echo 'The account comment could not be cleared.' >&2; fi
unset account_name
`

func componentStartScript() string {
	return clearAccountComment + APTBootstrapScript + "\n" + guestUnits + "\n" + guestMigrationScript + "\n" + claudeAccountScript() + toolInstallFunctions() + "\n" + gpuDisplaySetup + "\n" + gpuNamesScript() + browserServices() + "\nsudo tee /etc/workbench/editor-theme.json >/dev/null <<'CAGE_EDITOR_THEME'\n" + editorTheme + "\nCAGE_EDITOR_THEME\nif systemctl is-active --quiet code-editor.service; then sudo systemctl stop code-editor.service; fi\n" + guestStart + "\n" + guestLegacyCleanup
}

func markGuestStart(body string) string {
	manifest, _ := json.Marshal(RequiredGuestManifest())
	// Keep the last successful manifest, but invalidate it durably before any
	// component changes. An interrupted start must be replayed, never accepted:
	// it may also have written units that systemd has not loaded.
	return `set -euo pipefail
guest_units_changed=
if [ -e /etc/workbench/components.updating ]; then guest_units_changed=1; fi
sudo python3 - <<'CAGE_COMPONENT_UPDATE'
from pathlib import Path
import os
p=Path('/etc/workbench/components.updating')
p.parent.mkdir(parents=True,exist_ok=True)
with p.open('w') as f:
 f.flush();os.fsync(f.fileno())
fd=os.open(p.parent,os.O_RDONLY)
try: os.fsync(fd)
finally: os.close(fd)
CAGE_COMPONENT_UPDATE
(
` + body + `
)
sudo python3 - <<'CAGE_COMPONENT_MANIFEST'
from pathlib import Path
import os,tempfile
p=Path('/etc/workbench/components.json')
directory=os.open(p.parent,os.O_RDONLY)
name=None
try:
 fd,name=tempfile.mkstemp(prefix='.components-',dir=p.parent)
 with os.fdopen(fd,'w') as f:
  f.write(` + fmt.Sprintf("%q", string(manifest)) + `)
  os.chmod(name,0o644)
  f.flush();os.fsync(f.fileno())
 os.replace(name,p)
 os.fsync(directory)
 legacy=p.parent.with_name('claude-cage')/'components.updating'
 try: legacy.unlink()
 except FileNotFoundError: pass
 else:
  legacy_directory=os.open(legacy.parent,os.O_RDONLY)
  try: os.fsync(legacy_directory)
  finally: os.close(legacy_directory)
 p.with_suffix('.updating').unlink(missing_ok=True)
 os.fsync(directory)
finally:
 if name is not None and os.path.exists(name): os.unlink(name)
 os.close(directory)
CAGE_COMPONENT_MANIFEST
`
}

type GuestManifest struct {
	Protocol   int    `json:"protocol"`
	Revision   string `json:"revision"`
	AppVersion string `json:"app_version"`
	Updating   bool   `json:"updating,omitempty"`
}

var guestRevision = sync.OnceValue(func() string {
	payload := strings.Join([]string{"cage-guest-protocol-1", guestDependencies, guestEnv, componentStartScript(), ToolInstallPrelude()}, "\x00")
	return fmt.Sprintf("%x", sha256.Sum256([]byte(payload)))
})

func RequiredGuestManifest() GuestManifest {
	return GuestManifest{Protocol: 1, Revision: guestRevision(), AppVersion: version.Version}
}

func (m GuestManifest) Current() bool {
	required := RequiredGuestManifest()
	return !m.Updating && m.Protocol == required.Protocol && m.Revision == required.Revision
}

func guestDiagnostics() string {
	return "sudo tee /usr/local/libexec/service-log >/dev/null <<'CAGE_LOG_RUN'\n" + diagnostics.GuestRunner() + "\nCAGE_LOG_RUN\nsudo chmod 0755 /usr/local/libexec/service-log\n" + `sudo install -d -m 0755 /etc/systemd/journald@services.conf.d
sudo tee /etc/systemd/journald@services.conf.d/limits.conf >/dev/null <<'CAGE_JOURNAL'
[Journal]
Storage=persistent
SystemMaxUse=10M
SystemMaxFileSize=1M
RuntimeMaxUse=10M
RuntimeMaxFileSize=1M
MaxRetentionSec=14day
MaxFileSec=1day
RateLimitIntervalSec=30s
RateLimitBurst=200
CAGE_JOURNAL
sudo systemctl try-restart systemd-journald@services.service
`
}
