#!/bin/bash
# Runs as the workspace user. The caller supplies a validated account ID.
set -euo pipefail
umask 077
id=$1
code=$2
scope=$3
profile=${4:-legacy}
action=${5:-start}
if [[ $id == default && $scope == restore-default ]]; then
  # Bring back a deleted or merged default Desktop (upstream 5f976a4e): its
  # old Electron profile, if any, moves to an archive. Account Desktops'
  # homes, Claude Code data and the keyrings stay where they are. The unit
  # exists only once Desktop has opened (#1476); stop_default_desktop skips
  # only an explicit not-found and fails the restore otherwise (#1480).
  stop_default_desktop
  /usr/bin/python3 -I - <<'PYRESTORE'
import os
import tempfile
from pathlib import Path
home = Path.home()
profiles = [home / path for path in (".config/Claude", ".cache/Claude", ".local/share/Claude")]
present = [path for path in profiles if os.path.lexists(path)]
if present:
    if any(source.parent.resolve() != source.parent for source in present):
        raise OSError("Refusing to archive through a linked profile parent")
    archives = home / ".local/share/desktop-archives"
    archives.mkdir(mode=0o700, parents=True, exist_ok=True)
    if archives.resolve() != archives:
        raise OSError("Refusing to archive through a linked destination")
    archive = Path(tempfile.mkdtemp(prefix="default-", dir=archives))
    moved = []
    try:
        for source in present:
            dest = archive / source.relative_to(home)
            dest.parent.mkdir(parents=True, exist_ok=True)
            source.rename(dest)
            moved.append((source, dest))
    except OSError:
        for source, dest in reversed(moved):
            dest.rename(source)
        raise
PYRESTORE
  exit 0
fi
if [[ $id == default && $scope == delete ]]; then
  state=$(systemctl show --property=ActiveState --value desktop-session.service 2>/dev/null || :)
  if [[ $state != "" && $state != inactive && $state != failed ]]; then
    # A failed stop is fine only when the unit is no longer active. Written as
    # an if: set -e ignores a status inverted with `!`, so `stop || ! is-active`
    # would carry on with the session still running.
    sudo systemctl stop desktop-session.service 2>/dev/null || if systemctl is-active --quiet desktop-session.service; then echo desktop-stop-stuck >&2; exit 1; fi
  fi
  sudo systemctl reset-failed desktop-session.service 2>/dev/null || :
  if [[ -e /run/systemd/system/desktop-session.service.d/40-account.conf || -e /run/systemd/system/desktop-session.service.d/account-scope ]]; then
    sudo rm -f -- /run/systemd/system/desktop-session.service.d/40-account.conf /run/systemd/system/desktop-session.service.d/account-scope 2>/dev/null || :
  fi
  for target in "$HOME/.config/Claude" "$HOME/.cache/Claude" "$HOME/.local/share/Claude" "$HOME/.local/share/keyrings"; do
    if [[ -e $target || -L $target ]]; then
      chmod -R u+rwX -- "$target" 2>/dev/null || :
      rm -rf -- "$target"
    fi
  done
  exit 0
fi
[[ $id =~ ^[0-9a-f]{24}$ && ( $code == default || $code =~ ^[0-9a-f]{24}$ ) ]]
unit="desktop-$id"
base="$HOME/.local/share/desktop-profiles/$id"
runtime="/run/$unit"
if [[ $scope == delete ]]; then
  if [[ -d $base ]]; then
    exec 9>"$base/launch.lock"
    flock -w 55 9
  fi
  state=$(systemctl show --property=ActiveState --value "$unit.service" 2>/dev/null || :)
  if [[ $state != "" && $state != inactive && $state != failed ]]; then
    sudo systemctl stop "$unit.service" 2>/dev/null || if systemctl is-active --quiet "$unit.service"; then echo desktop-stop-stuck >&2; exit 1; fi
  fi
  sudo systemctl reset-failed "$unit.service" 2>/dev/null || :
  if [[ -d $base ]]; then
    exec 9>&-
    if [[ $profile == persistent ]]; then
      # The account's browser stays: Chromium and its keyring in home/.
      # Only Desktop's own data goes.
      rm -rf -- "$base/data" "$base/home/.config/Claude" "$base/home/.cache/Claude" "$base/home/.local/share/Claude"
    else
      chmod -R u+rwX -- "$base" 2>/dev/null || :
      rm -rf -- "$base"
    fi
  fi
  exit 0
fi
mkdir -p "$base"
exec 9>"$base/launch.lock"
flock -w 55 9
if [[ $scope == stop ]]; then
  if systemctl is-active --quiet "$unit.service"; then
    sudo systemctl stop "$unit.service" 2>/dev/null || if systemctl is-active --quiet "$unit.service"; then echo desktop-stop-stuck >&2; exit 1; fi
  fi
  exit 0
fi
# A login waiting for this account's browser (desktop-auth-browser.py) ends
# as soon as this start fails. A failed unit takes its runtime directory, so
# the result is kept in the profile; a start that succeeds clears it.
program=
starting=
finish_launch() {
  local status=$?
  if [[ $action == browser ]]; then
    if [[ $status != 0 || -n $starting ]]; then
      touch "$base/browser-start.failed" 2>/dev/null || :
    else
      rm -f -- "$base/browser-start.failed" || :
    fi
  fi
  if [[ -n $starting ]]; then
    sudo systemctl stop "$unit.service" >/dev/null 2>&1 || :
  fi
  if [[ -n $program ]]; then
    rm -f -- "$program"
  fi
}
trap finish_launch EXIT
# The program Claude Desktop runs now (cage.ClaudeDesktopProgram); an
# environment whose components predate it has the package's own name only.
desktop_program=/usr/bin/claude-desktop
if [[ -x /usr/local/libexec/claude-desktop-program ]] && found=$(/usr/local/libexec/claude-desktop-program); then
  desktop_program=$found
fi
if [[ $action != browser ]]; then
  test -x "$desktop_program" || { echo '请先安装 Claude Desktop'; exit 1; }
else
  [[ $profile == persistent ]]
fi
if systemctl is-active --quiet "$unit.service"; then
  # A Desktop started before its account had a browser serves none; it
  # closes first (the controller names it: errAccountBrowserDesktop).
  if [[ $action == browser && ! -S "$runtime/account-browser.sock" ]]; then
    echo desktop-without-browser >&2
    exit 1
  fi
  if [[ $action != start || ! -f "$runtime/browser-only" ]]; then exit 0; fi
  # Switch from the standalone browser to Desktop. Both use the existing
  # Chromium directory and the same network scope.
  sudo systemctl stop "$unit.service"
fi
sudo systemctl reset-failed "$unit.service" 2>/dev/null || :
# The controller creates node namespaces. Older administrator-managed
# namespaces keep their Desktop-only binding until the account is changed.
props=("--property=EnvironmentFile=-/etc/workbench/environment")
if [[ $scope == dedicated || $scope == node-* ]]; then
  namespace=$unit
  if [[ $scope == node-* ]]; then route=${scope#node-}; [[ $route =~ ^[0-9a-f]{24}$ ]]; namespace="net-$route"; fi
  test -e "/run/netns/$namespace" || { echo '专属网络尚未就绪'; exit 1; }
  props+=("--property=NetworkNamespacePath=/run/netns/$namespace")
  [[ -s /etc/netns/$namespace/resolv.conf ]] || { echo '专属网络尚未就绪'; exit 1; }
  bindings="/etc/netns/$namespace/resolv.conf:/etc/resolv.conf"
  if [[ $scope == node-* ]]; then
    [[ -s /etc/netns/$namespace/nsswitch.conf ]] || { echo '专属网络尚未就绪'; exit 1; }
    bindings+=" /etc/netns/$namespace/nsswitch.conf:/etc/nsswitch.conf"
  fi
  props+=("--property=BindReadOnlyPaths=$bindings"
          "--property=InaccessiblePaths=-/run/systemd/resolve/io.systemd.Resolve -/run/dbus/system_bus_socket -/run/nscd/socket")
elif [[ $scope != shared ]]; then exit 2; fi
if [[ "${CAGE_ACCOUNT_TZ:-}" =~ ^[A-Za-z0-9_/+.-]{1,64}$ && "${CAGE_ACCOUNT_TZ}" != *..* ]]; then
  props+=("--property=Environment=account_tz=${CAGE_ACCOUNT_TZ}")
fi
if [[ "${CAGE_ACCOUNT_LANGUAGE:-}" =~ ^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$ ]]; then
  props+=("--property=Environment=account_language=${CAGE_ACCOUNT_LANGUAGE}")
fi
program=$(mktemp "$base/session.XXXXXX")
printf 'desktop_program=%q\n' "$desktop_program" >"$program"
cat >>"$program" <<'SESSION'
set -euo pipefail
umask 077
# The session prepares the display, then runs this program again with --apps
# under the display's input bridge (see below).
stage=session
if [[ ${1:-} == --apps ]]; then stage=apps; shift; fi
base=$1
code=$2
profile=${3:-legacy}
action=${4:-start}
# The unit's notification socket, kept from every process before the
# application's window (see the unit's command below).
ready_socket=${5:-}
# The applications' language, found while preparing the display.
desktop_lang=${6:-}
prepare_display() {
if [[ $code == default ]]; then
  config="$base/code"
else
  # Components older than the current names keep the data under the former
  # one until the update moves it.
  data="$HOME/.local/share/workbench"
  if [[ ! -e $data && ! -L $data && -d $HOME/.local/share/cage ]]; then data="$HOME/.local/share/cage"; fi
  config="$data/claude-accounts/$code/config"
fi
mkdir -p "$config"
# Desktop's Code tab starts the CLI without Cage's launch flags. Link the
# shared skills and instructions and add shared settings first; a conflict
# keeps the original files, is logged by this unit and does not block Desktop.
if [[ $code != default ]]; then
  /usr/local/libexec/claude-account share "$code" >/dev/null || :
fi
# client_runtime creates temporary compatibility aliases. Resolve the path
# inside the service's private /tmp so it also exists for the Code tab.
export CLAUDE_CONFIG_DIR
CLAUDE_CONFIG_DIR=$(python3 -I -c 'import runpy,sys;print(runpy.run_path("/usr/local/bin/client_runtime.py")["path"](sys.argv[1]))' "$config")
work_home=$HOME
export HOME="$base/home" XDG_RUNTIME_DIR="$RUNTIME_DIRECTORY"
unset RUNTIME_DIRECTORY INVOCATION_ID JOURNAL_STREAM SYSTEMD_EXEC_PID
rm -f "$XDG_RUNTIME_DIR/stopping"
export PATH=/usr/bin:/bin XDG_CURRENT_DESKTOP=Openbox
mkdir -p "$HOME" "$base/data" "$HOME/.local/share/applications" "$HOME/.config"
# Give the login browser the same profile, network namespace and callback
# handler as its originating Desktop. gio reads these defaults in this HOME.
#
# A sign-in page of the default Desktop can open in this display too
# (guest-open.sh): claude-open hands its callback back to that Desktop, from
# the environment's own mounts and network, while the mark the controller left
# is fresh. A sign-in by email opens no page first: the link in the email goes
# back when the controller has marked this browser as the one of the account
# that Desktop runs for, and that Desktop is not signed in. It stays here while
# another Desktop waits for its first sign-in and was opened, so that it has a
# profile: that one may have asked for the email. Any other callback is for
# this display's Desktop.
opener="$base/bin"
mkdir -p "$opener"
cat > "$opener/claude-open" <<'OPEN'
#!/bin/sh
run=${XDG_RUNTIME_DIR:-/nonexistent}
mark=$run/desktop-return
page_sign_in() {
  [ -f "$mark" ] && [ -n "$(find "$mark" -mmin -15 2>/dev/null)" ]
}
email_sign_in() {
  case "$1" in
    claude://claude.ai/magic-link|claude://claude.ai/magic-link[?#]*) ;;
    claude://claude.ai/magic-link/|claude://claude.ai/magic-link/[?#]*) ;;
    *) return 1 ;;
  esac
  [ -f "$run/browser-only" ] && [ -s "$run/default-desktop" ] || return 1
  read -r account waiting < "$run/default-desktop" || return 1
  # HOME is this display's own, in its profile beside the other Desktops'.
  if [ -n "$waiting" ] && [ -e "$HOME/../../$waiting" ]; then return 1; fi
  # The account that Desktop was started for; without one there is no file.
  owner=environment
  scope=/run/systemd/system/desktop-session.service.d/account-scope
  if [ -e "$scope" ]; then read -r owner _ < "$scope" || return 1; fi
  [ "$account" = "$owner" ] || return 1
  ! grep -q '"logged_in": *true' /run/desktop-session/account.json 2>/dev/null
}
case "${3:-}" in claude://*)
  if { page_sign_in || email_sign_in "$3"; } &&
    printf '%s' "$3" | sudo -n nsenter --target 1 --mount --net setpriv --reuid="$(id -u)" --regid="$(id -g)" --init-groups /usr/local/bin/xdg-open --stdin; then
    rm -f -- "$mark"
    exit 0
  fi ;;
esac
exec "$@"
OPEN
chmod 0700 "$opener/claude-open"
python3 - "$base" "$desktop_program" <<'PY'
from pathlib import Path
import sys
from configparser import ConfigParser
base=Path(sys.argv[1])
apps=Path.home()/'.local/share/applications'
import re
def arg(path):
    # xdg-utils splits Exec on whitespace and keeps quote marks. Quote only
    # when needed, so the common path also survives that fallback parser.
    if re.fullmatch(r'[A-Za-z0-9_@+=:,./-]+', str(path)):
        return str(path)
    return '"'+str(path).replace('\\','\\\\').replace('"','\\"').replace('$','\\$').replace('`','\\`').replace('%','%%')+'"'
# Claude registers this desktop ID again at startup. A per-profile entry
# with the same ID keeps that registration pointed at the original process.
# The portal builds its chooser from the MIME cache, even when the default
# handler in mimeapps.list is already correct. Minimal guests lack the updater.
cache = ConfigParser(interpolation=None)
cache.optionxform = str
cache.read(apps/'mimeinfo.cache')
if 'MIME Cache' not in cache:
    cache.add_section('MIME Cache')
for name,mimes,line in [
 ('com.anthropic.Claude',['claude'],arg(base/'bin/claude-open')+' '+arg(sys.argv[2])+' '+arg('--user-data-dir='+str(base/'data'))+' %u'),
 ('web',['http','https'],'/usr/bin/python3 -I /usr/local/lib/desktop-auth-browser.py %u')]:
    (apps/(name+'.desktop')).write_text('[Desktop Entry]\nType=Application\nName='+name+'\nExec='+line+'\nMimeType='+''.join('x-scheme-handler/'+m+';' for m in mimes)+'\n')
    for mime in mimes:
        cache['MIME Cache']['x-scheme-handler/'+mime]=name+'.desktop;'
with (apps/'mimeinfo.cache').open('w') as output:
    cache.write(output,space_around_delimiters=False)
(Path.home()/'.config/mimeapps.list').write_text('[Default Applications]\nx-scheme-handler/claude=com.anthropic.Claude.desktop;\nx-scheme-handler/http=web.desktop;\nx-scheme-handler/https=web.desktop;\n')
PY
# Use the desktop-entry parser for quoted arguments when the browser opens a
# custom URI. Route local files and folders to this instance's file broker.
# /run is mounted noexec, so the opener lives in the private profile. A
# skipped opener made the login callback start a Desktop without this
# instance's data folder instead of returning to the one that signed in.
cat > "$opener/xdg-open" <<'OPEN'
#!/bin/sh
case "${1:-}" in
  http://*|https://*|claude://*|about:blank) exec /usr/bin/gio open "$1" ;;
  *) exec /usr/local/libexec/desktop-files --open "${1:-}" ;;
esac
OPEN
chmod 0700 "$opener/xdg-open"
export PATH="$opener:$PATH" BROWSER="$opener/xdg-open"
export XAUTHORITY="$XDG_RUNTIME_DIR/Xauthority"
touch "$XAUTHORITY"
cookie=$(mcookie)
# -displayfd picks a free X display under concurrent launches.
xauth -f "$XAUTHORITY" add :0 . "$cookie"
od -An -N4 -tx1 /dev/urandom | tr -d ' \n' > "$XDG_RUNTIME_DIR/password"
tigervncpasswd -f < "$XDG_RUNTIME_DIR/password" > "$XDG_RUNTIME_DIR/vnc-password"
# The viewer sets the density of the screen showing it through the settings
# manager; until then the configured one applies. Record both for the viewer.
display_scale=2
if [[ -r /etc/workbench/display-scale && $(< /etc/workbench/display-scale) == 1.5 ]]; then
  display_scale=1.5
fi
printf '%s\n' "$display_scale" > "$XDG_RUNTIME_DIR/display-scale"
printf '%s\n' "$display_scale" > "$XDG_RUNTIME_DIR/base-display-scale"
dpi=$(awk -v scale="$display_scale" 'BEGIN {printf "%.0f", scale * 96 * 1024}')
# Start with the logical size an earlier version had at 96 DPI.
geometry=$(awk -v scale="$display_scale" 'BEGIN {printf "%dx%d", 1280 * scale, 800 * scale}')
/usr/local/libexec/display-server -displayfd 3 3>"$XDG_RUNTIME_DIR/display" -geometry "$geometry" -depth 24 -rfbport -1 -rfbunixpath "$XDG_RUNTIME_DIR/vnc.sock" -rfbunixmode 0600 -auth "$XAUTHORITY" -nolisten tcp -SecurityTypes VncAuth -PasswordFile "$XDG_RUNTIME_DIR/vnc-password" &
display_pid=$!
# On a GPU output the number comes once the outputs' service has answered,
# which gpu-display x waits up to 30 s for before it becomes Xtigervnc.
for _ in {1..900}; do
  test -s "$XDG_RUNTIME_DIR/display" && break
  kill -0 "$display_pid" 2>/dev/null || break
  sleep .05
done
if ! test -s "$XDG_RUNTIME_DIR/display"; then
  if kill -0 "$display_pid" 2>/dev/null; then
    echo "display server gave no display number within 45 s" >&2
  else
    wait "$display_pid" && status=0 || status=$?
    echo "display server exited with status $status before giving a display number" >&2
  fi
  exit 1
fi
export DISPLAY=":$(cat "$XDG_RUNTIME_DIR/display")"
xauth -f "$XAUTHORITY" add "$DISPLAY" . "$cookie"
# The environment file's values win over the unit's own Environment=, so the
# account's region arrives under other names and is applied here.
if [[ -n "${account_tz:-}" ]]; then export TZ=$account_tz; fi
# The interface language is the browser's; it is not in the session environment.
language=${account_language:-$(sed -n 's/^BROWSER_LANG=//p' /etc/workbench/browser.env 2>/dev/null || true)}
unset account_tz account_language
desktop_lang=""
if [[ "${language:-}" =~ ^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$ ]]; then
  desktop_lang="${language}"
  printf '%s\n' "$desktop_lang" > "$XDG_RUNTIME_DIR/browser-language"
fi
unset language
dbus-update-activation-environment DISPLAY XAUTHORITY HOME XDG_RUNTIME_DIR TZ LANG LC_ALL
if [ -n "${DBUS_SESSION_BUS_ADDRESS:-}" ]; then
  printf '%s' "$DBUS_SESSION_BUS_ADDRESS" > "$XDG_RUNTIME_DIR/bus-address"
fi
cat > "$XDG_RUNTIME_DIR/windows.xml" <<'XML'
<openbox_config xmlns="http://openbox.org/3.4/rc"><desktops><number>1</number></desktops><applications><application type="normal"><decor>no</decor><maximized>yes</maximized></application></applications></openbox_config>
XML
openbox --config-file "$XDG_RUNTIME_DIR/windows.xml" >/dev/null 2>&1 &
# Pace this instance's display independently of the other Desktop sessions.
if [ -x /usr/local/libexec/display-governor ]; then
  /usr/local/libexec/display-governor &
fi
# Settings that stay as they are when the density changes: the theme (#689)
# and decorations. Electron draws its own GTK controls; Openbox decorations
# alone do not hide them.
printf 'Gtk/DecorationLayout ":"\n' > "$XDG_RUNTIME_DIR/xsettings.fixed"
if [ "$display_scale" = 1.5 ]; then
  printf 'Gtk/EnableAnimations 0\n' >> "$XDG_RUNTIME_DIR/xsettings.fixed"
fi
guest_theme=
if [ -r "$work_home/.config/workbench/theme-variant" ]; then
  read -r guest_theme < "$work_home/.config/workbench/theme-variant" || true
  if [ "$guest_theme" = dark ]; then
    printf 'Net/ThemeName "Adwaita-dark"\nGtk/ApplicationPreferDarkTheme 1\n' >> "$XDG_RUNTIME_DIR/xsettings.fixed"
  elif [ "$guest_theme" = light ]; then
    printf 'Net/ThemeName "Adwaita"\nGtk/ApplicationPreferDarkTheme 0\n' >> "$XDG_RUNTIME_DIR/xsettings.fixed"
  fi
fi
if [ -n "$guest_theme" ]; then
  if [ -x /usr/local/libexec/apply-theme ]; then
    HOME="$work_home" /usr/local/libexec/apply-theme "$guest_theme" >/dev/null 2>&1 || true
  fi
  if command -v gsettings >/dev/null 2>&1; then
    if [ "$guest_theme" = dark ]; then
      gsettings set org.gnome.desktop.interface color-scheme prefer-dark 2>/dev/null || true
      gsettings set org.gnome.desktop.interface gtk-theme Adwaita-dark 2>/dev/null || true
    elif [ "$guest_theme" = light ]; then
      gsettings set org.gnome.desktop.interface color-scheme prefer-light 2>/dev/null || true
      gsettings set org.gnome.desktop.interface gtk-theme Adwaita 2>/dev/null || true
    fi
  fi
fi
{ printf 'Xft/DPI %s\nGdk/WindowScalingFactor 1\nGdk/UnscaledDPI %s\nXft/Antialias 1\nXft/Hinting 1\nXft/HintStyle "hintslight"\nXft/RGBA "none"\n' "$dpi" "$dpi"; cat "$XDG_RUNTIME_DIR/xsettings.fixed"; } > "$XDG_RUNTIME_DIR/xsettings.conf"
xsettingsd --config="$XDG_RUNTIME_DIR/xsettings.conf" &
printf '%s\n' "$!" > "$XDG_RUNTIME_DIR/xsettings.pid"
python3 - <<'PYSETTINGS'
from Xlib import display
import time
d = display.Display()
selection = d.intern_atom('_XSETTINGS_S0')
for _ in range(60):
    if d.get_selection_owner(selection):
        break
    time.sleep(.05)
else:
    raise SystemExit('Desktop display settings unavailable')
d.close()
PYSETTINGS
mkfifo "$XDG_RUNTIME_DIR/unlock"
gnome-keyring-daemon --unlock --components=secrets < "$XDG_RUNTIME_DIR/unlock" >/dev/null
rm "$XDG_RUNTIME_DIR/unlock"
for _ in {1..60}; do
  gdbus call --session --dest org.freedesktop.secrets --object-path /org/freedesktop/secrets/aliases/default --method org.freedesktop.DBus.Properties.Get org.freedesktop.Secret.Collection Locked 2>/dev/null | grep -q false && break
  sleep .1
done
gdbus call --session --dest org.freedesktop.secrets --object-path /org/freedesktop/secrets/aliases/default --method org.freedesktop.DBus.Properties.Get org.freedesktop.Secret.Collection Locked | grep -q false
if [[ -x /usr/local/libexec/desktop-files ]]; then
  /usr/local/libexec/desktop-files &
  files_pid=$!
  for _ in {1..100}; do
    kill -0 "$files_pid"
    if [[ -S "$XDG_RUNTIME_DIR/files.sock" ]]; then break; fi
    sleep .1
  done
  test -S "$XDG_RUNTIME_DIR/files.sock"
  export GTK_USE_PORTAL=1
fi
cd "$HOME"
}
# One input bridge per display, started once X is ready and before either
# application: the account browser and Desktop both type through it. The
# applications inherit the prepared environment and this account's bus.
if [[ $stage == session ]]; then
  prepare_display
  if [[ -x /usr/local/libexec/input-session ]]; then
    exec /usr/local/libexec/input-session /bin/bash "$0" --apps "$base" "$code" "$profile" "$action" "$ready_socket" "$desktop_lang"
  fi
fi
notify=$ready_socket
app=
# shellcheck disable=SC2329
on_term() {
  if [[ -n "$app" ]]; then
    kill -TERM "$app" 2>/dev/null || :
  fi
  if [[ -f "$XDG_RUNTIME_DIR/stopping" ]]; then
    rm -f "$XDG_RUNTIME_DIR/stopping"
    exit 0
  fi
  trap - TERM
  kill -TERM "$$"
}
trap on_term TERM
if [[ $profile == persistent ]]; then
  touch "$XDG_RUNTIME_DIR/account-browser"
  if [[ $action == browser ]]; then touch "$XDG_RUNTIME_DIR/browser-only"; fi
  /usr/bin/python3 -I /usr/local/lib/desktop-auth-browser.py --serve "$action" &
  browser_pid=$!
  if [[ $action == start ]]; then
    # Keep this display and its session bus alive until Chromium has flushed
    # the profile, including when the user closes Desktop's own window.
    finish_browser() {
      # One that has ended is not waited for (native-ime-session.sh).
      if kill -TERM "$browser_pid" 2>/dev/null; then wait "$browser_pid" || :; fi
    }
    trap finish_browser EXIT
  fi
  printf '%s\n' "$browser_pid" > "$XDG_RUNTIME_DIR/account-browser-pid"
  for _ in {1..100}; do
    kill -0 "$browser_pid"
    if [[ -S "$XDG_RUNTIME_DIR/account-browser.sock" ]]; then break; fi
    sleep .05
  done
  test -S "$XDG_RUNTIME_DIR/account-browser.sock"
fi
# Desktop emits the active identity from its native account provider after
# the renderer confirms the login. Keep the filtered stream in the unit's
# private, ephemeral runtime directory; no callback or cookie is inspected.
lang_args=()
if [[ -n "${desktop_lang:-}" ]]; then lang_args=("--lang=${desktop_lang}"); fi
# The neutral launcher renames the audio and input socket paths the client
# would otherwise see. It is installed with the environment.
client_runtime=()
if [[ -r /usr/local/bin/client_runtime.py ]]; then client_runtime=(/usr/bin/python3 -I /usr/local/bin/client_runtime.py); fi
# The OpenGL version Claude Desktop reports, as for Chromium: Mesa's variables
# that gpu-names settled at this start of the environment, if any
# (/etc/chromium.d/gl-version).
mapfile -t gl_version < <(grep -sxE 'MESA_(GL|GLSL)_VERSION_OVERRIDE=[0-9.]+' /run/gpu-display/browser-gl.env)
if [[ $action == browser ]]; then
  app=$browser_pid
else
  # Desktop searches every log message for this. A leading * makes that search
  # quadratic, and a browser screenshot then stops the window for seconds.
  DESKTOP_LOG_LEVEL=debug CLAUDE_ENABLE_LOGGING=1 DEBUG='current-account' ${gl_version[@]+env "${gl_version[@]}"} ${client_runtime[@]+"${client_runtime[@]}"} "$desktop_program" "--user-data-dir=$base/data" ${lang_args[@]+"${lang_args[@]}"} --password-store=gnome-libsecret --xdg-portal-required-version=3 > >(/usr/bin/python3 -I /usr/local/lib/desktop-identity.py "$XDG_RUNTIME_DIR/account.json") &
  app=$!
fi
printf '%s\n' "$app" > "$XDG_RUNTIME_DIR/app-pid"
. /usr/local/lib/desktop-start.sh
desktop_follow "$app" "$notify"
SESSION
# The unit gets its own mount namespace (PrivateTmp): a bind mount made inside
# it would not reach the host, and the host could not undo it. Mount the shared
# conversation history here; it propagates into the unit.
if [[ $code != default ]]; then
  /usr/local/libexec/claude-account history-share "$code" >/dev/null 2>&1 || :
fi
user=$(id -un)
# Until the unit is ready (and its browser listens), leaving stops it.
starting=1
# No limit of its own: waits while the unit starts or runs (see desktop_start
# in /usr/local/lib/desktop-start.sh). TimeoutStartSec is the default
# Desktop's (cage.ClaudeDesktopStartTimeout): a slow computer starts both
# alike.
# A unit that failed stays loaded, so the workbench can read how it ended;
# the next start clears it (reset-failed above).
. /usr/local/lib/desktop-start.sh
desktop_start "$runtime" "$unit.service" sudo systemd-run --quiet --unit="$unit" --service-type=notify \
  --property="User=$user" --property="RuntimeDirectory=$unit" --property=RuntimeDirectoryMode=0700 \
  --property=NotifyAccess=all --property=TimeoutStartSec=180 --property=TimeoutStopSec=8 \
  --property="ExecStop=/bin/bash /usr/local/lib/desktop-finish.sh $runtime $unit.service" \
  --property=KillMode=control-group --property=PrivateTmp=yes ${props[@]+"${props[@]}"} \
  /bin/bash -c 'ready=$NOTIFY_SOCKET; unset NOTIFY_SOCKET; exec /usr/bin/dbus-run-session -- /bin/bash "$@" "$ready"' session \
  "$program" "$base" "$code" "$profile" "$action"
# Only the session reports the unit ready, once a window shows: the session
# bus, left the notification socket, would report it as it starts, before the
# display's density manager exists and before its account browser takes
# pages. The browser's socket is still awaited for as long as the unit runs;
# a session whose browser does not start ends, and so does the unit.
if [[ $profile == persistent ]]; then
  until [[ -S $runtime/account-browser.sock ]]; do
    systemctl is-active --quiet "$unit.service" || exit 1
    sleep .1
  done
fi
starting=
