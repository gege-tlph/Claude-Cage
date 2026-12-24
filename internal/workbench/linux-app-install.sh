# Installs or updates one plugin desktop application to the vendor's latest
# release; with app_reinstall=1 (修复) its files are put in place again even
# when that release is the one installed. Runs inside the maintenance operation as the workspace user, after
# the caller has set the app_* variables from a validated plugin manifest.
# Every privileged step is here; the plugin's resolver, when there is one,
# runs as the ordinary user and only names the release. A stop it makes itself
# prints a desktop-app-* marker the workbench reads (desktop_apps.go).
set -euo pipefail
[[ $app_id =~ ^[0-9a-f]{24}$ ]]
stop_with() { printf '%s\n' "$1" >&2; exit 1; }
case "$(dpkg --print-architecture)" in
  amd64) arch=amd64 ;;
  arm64) arch=arm64 ;;
  *) stop_with desktop-app-arch ;;
esac
record_dir="/usr/local/lib/desktop-apps/$app_id"
lock_dir="$HOME/.local/share/desktop-apps/$app_id"
mkdir -p "$lock_dir"
exec 8>"$lock_dir/install.lock"
flock -n 8 || stop_with desktop-app-busy
# The opener (linux-app-desktop.sh) holds launch.lock until its unit is
# ready or has failed: held here, no opening runs beside the install. A unit
# in any state but inactive or failed (starting before its window shows,
# running, stopping) uses the installed files.
exec 9>"$lock_dir/launch.lock"
flock -w 60 9 || stop_with desktop-app-opening
state=$(systemctl show --property=ActiveState --value "desktop-$app_id.service")
case $state in
  inactive|failed|'') ;;
  *) stop_with "desktop-app-running state=$state" ;;
esac
# Index refreshes keep APT's default timeouts. Package transfers retry a
# stalled read and wait longer, as the Claude Desktop install does, and pass
# on APT's percentages (APT::Status-Fd) for the page's bar. cage_apt_get
# (guest-apt.sh) waits for a dpkg or lists lock another package manager
# holds, and on a failure reports the downloads APT kept in its partial
# directory for the next attempt.
apt_get() {
  if [[ $1 == install ]]; then
    set -- "$@" -o Acquire::Retries=3 -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 -o APT::Status-Fd=1
  fi
  cage_apt_get "$@"
}
temporary=$(mktemp -d)
created_apt_list=
created_apt_keyring=
# first: the application has no record, so this run is its first installation
# until it has written one. Stopped or failed before that, it leaves nothing
# of the application: the page goes by the record and says 未安装. The package
# and the files it added for APT go only with undo_action (cage_undo_action),
# which is empty for a package that was installed before the run.
first=
undo_package=
undo_action=
undo_repository=
undo_first_installation() {
  sudo rm -f -- "/etc/apt/sources.list.d/desktop-app-$app_id.list" "/usr/share/keyrings/desktop-app-$app_id.gpg"
  if [[ -n $undo_action ]]; then
    if [[ -e $temporary/apt-before ]]; then cage_remove_new_source_files "$temporary/apt-before" "$undo_repository"; fi
    cage_undo_installation "$undo_package" "$undo_action" "$temporary/started"
    if [[ $undo_package == google-chrome-stable ]]; then restore_chromium_names; fi
  fi
  sudo rm -rf -- "/opt/desktop-apps/$app_id" "$record_dir"
}
cleanup_install() {
  # 停止安装 sends TERM to every process of the operation. Nothing is
  # printed: a stop leaves nobody to read it, and the last line of a failure
  # is its reason.
  trap '' TERM
  set +e
  if [[ -n $first ]]; then undo_first_installation; fi
  if [[ -n $created_apt_list ]]; then
    sudo rm -f -- "$created_apt_list" 2>/dev/null || :
  fi
  if [[ -n $created_apt_keyring ]]; then
    sudo rm -f -- "$created_apt_keyring" 2>/dev/null || :
  fi
  if [[ -n ${_curl_compat_home:-} ]]; then
    rm -rf -- "$_curl_compat_home"
  fi
  rm -rf "$temporary"
} </dev/null >/dev/null 2>&1
trap cleanup_install EXIT
# Without a handler Bash runs the EXIT trap as it dies of the signal, and no
# command in it. PIPE: the connection the output goes to ends before the stop.
trap 'exit 143' TERM PIPE
chmod 0755 "$temporary"
: > "$temporary/started"
new_package() {
  if [[ -n $first ]]; then
    undo_package=$1
    undo_action=$(cage_undo_action "$1")
  fi
}
previous_version=
if ! sudo test -s "$record_dir/app.json"; then
  first=1
  if [[ $app_source == apt ]]; then
    new_package "$app_package"
    undo_repository=$app_repository
  fi
else
  previous_version=$(python3 -I -c 'import json,sys;print(json.load(open(sys.argv[1])).get("version",""))' "$record_dir/app.json" 2>/dev/null || :)
fi
# The page's bar follows the steps (desktop_install_progress.go); the
# release's download reports its bytes.
step() { printf 'CAGE_DESKTOP_STEP %s\n' "$1"; }
export CAGE_SETUP_PROGRESS=1
step deps
printf '正在准备安装依赖…\n'
list="/etc/apt/sources.list.d/desktop-app-$app_id.list"
keyring="/usr/share/keyrings/desktop-app-$app_id.gpg"
# Once the vendor's package has configured the application's repository, that
# entry is the one APT uses: two entries with different keyrings make APT
# refuse both. An installation cut off after that package was configured left
# both, and no APT command of this operation would work.
vendor_source() { sudo grep -rlsF -- "$app_repository" /etc/apt/sources.list.d 2>/dev/null | grep -vxF "$list" || :; }
if [[ $app_source == apt && -e $list && -n $(vendor_source) ]]; then
  sudo rm -f -- "$list" "$keyring"
  declare -F cage_refresh_apt_sources >/dev/null && cage_refresh_apt_sources || :
fi
apt_get update
cage_remove_cut_installations "$undo_package"
# shellcheck disable=SC2086
apt_get install -y --no-install-recommends $app_dependencies ${app_packages:-}

# The sources and keyrings a vendor's package adds for itself are recorded so
# that removing the application removes them too.
cage_apt_source_files > "$temporary/apt-before"

# resolve: linux-app-resolve.sh, before this script.

download() {
  local destination="$1"
  local cache_dir="$HOME/.cache/desktop-apps/$app_id"
  local key part stale attempt status http attempts=3
  key=$(python3 -I -c 'import hashlib,sys;print(hashlib.sha256((sys.argv[1]+"\n"+sys.argv[2]).encode()).hexdigest()[:16])' "$release_version" "$release_url")
  mkdir -p -m 0700 "$cache_dir"
  for stale in "$cache_dir"/*; do
    [ -e "$stale" ] || continue
    case "$(basename "$stale")" in
      "$key.part"|"$key.part.ranges") ;;
      *) rm -rf -- "$stale" ;;
    esac
  done
  part="$cache_dir/$key.part"
  printf '正在下载 %s…\n' "$release_version"
  for ((attempt=1; attempt<=attempts; attempt++)); do
    if (( attempt > 1 )); then
      printf '下载中断，正在续传（%s/%s）…\n' "$attempt" "$attempts"
    fi
    if http="$(cage_curl_download "$part" --proto '=https' --proto-redir '=https' --max-redirs 5 -fSL --connect-timeout 15 --continue-at - --write-out '%{http_code}' "$release_url" -o "$part" </dev/null)"; then
      status=0
    else
      status=$?
    fi
    if [[ $status == 0 ]]; then
      if [[ -n $release_digest ]]; then
        if ! printf '%s  %s\n' "$release_digest" "$part" | sha256sum -c --quiet -; then
          rm -rf -- "$part" "$part.ranges"
          stop_with desktop-app-checksum
        fi
      fi
      rm -rf -- "$part.ranges"
      mv -f "$part" "$destination"
      return 0
    fi
    if [[ $http == 416 ]]; then
      rm -rf -- "$part" "$part.ranges"
      if (( attempt < attempts )); then
        continue
      fi
    fi
    case "$status" in
      33|36) rm -rf -- "$part" "$part.ranges" ;;
      5|6|7|18|28|35|52|55|56|92) ;;
      22) case "$http" in 408|429|500|502|503|504) ;; *) exit "$status" ;; esac ;;
      *) exit "$status" ;;
    esac
    if (( attempt < attempts )); then
      sleep $((attempt * 2))
    fi
  done
  exit "${status:-1}"
}

package=
declared=$(python3 -I -c 'import json,sys;print(json.loads(sys.argv[1])[0])' "$app_command")
# program: the program the record names (app_program, app-program.sh in internal/cage).
program=
case "$app_source" in
  apt)
    package=$app_package
    # The vendor's package came from the repository verified below, so the
    # keyring of its entry (vendor_source) is the vendor's own.
    step source
    if [[ -z $(vendor_source) ]]; then
      printf '正在验证官方安装源…\n'
      cage_curl_download "$temporary/key" --proto '=https' --proto-redir '=https' -fSL --connect-timeout 15 "$app_key" -o "$temporary/key"
      mkdir -m 0700 "$temporary/gnupg"
      gpg --batch --quiet --homedir "$temporary/gnupg" --import "$temporary/key" 2>/dev/null
      fingerprints=$(gpg --batch --homedir "$temporary/gnupg" --with-colons --list-keys | awk -F: '$1 == "fpr" {print $10}')
      grep -qxF "$app_fingerprint" <<<"$fingerprints" || stop_with desktop-app-key-mismatch
      gpg --batch --homedir "$temporary/gnupg" --export "$app_fingerprint" > "$temporary/keyring.gpg"
      if ! sudo test -e "$keyring"; then created_apt_keyring=$keyring; fi
      sudo install -m 0644 "$temporary/keyring.gpg" "$keyring"
      if ! sudo test -e "$list"; then created_apt_list=$list; fi
      printf 'deb [arch=%s signed-by=%s] %s %s %s\n' "$arch" "$keyring" "$app_repository" "$app_suite" "$app_components" | sudo tee "$list" >/dev/null
    else
      sudo rm -f "$list" "$keyring"
    fi
    # The maintenance operation reads only the sources it may reach; this
    # application's own is among them now.
    declare -F cage_refresh_apt_sources >/dev/null && cage_refresh_apt_sources || :
    apt_get update
    step app
    printf '正在下载并安装最新版本…\n'
    apt_get install -y --no-install-recommends ${app_reinstall:+--reinstall} "$package"
    created_apt_list=
    created_apt_keyring=
    if [[ -n $(vendor_source) ]]; then
      if sudo test -e "$list"; then
        sudo rm -f "$list" "$keyring"
        declare -F cage_refresh_apt_sources >/dev/null && cage_refresh_apt_sources || :
        apt_get update
      fi
    fi
    version=$(dpkg-query -W -f='${Version}' "$package")
    program=$(app_program package "$package" "$declared") || stop_with "desktop-app-program-missing programs=$program kept=0"
    cage_discard_former_packages "$package" || :
    ;;
  deb)
    step release
    resolve
    step app
    download "$temporary/app.deb"
    package=$(dpkg-deb -f "$temporary/app.deb" Package)
    [[ $package =~ ^[a-z0-9][a-z0-9+.-]{1,62}$ ]] || stop_with desktop-app-package-invalid
    new_package "$package"
    # Its own scripts add the source: what appeared during the download did not
    # come from it.
    cage_apt_source_files > "$temporary/apt-before"
    printf '正在安装 %s…\n' "$release_version"
    apt_get install -y --no-install-recommends ${app_reinstall:+--reinstall} "$temporary/app.deb"
    version=$(dpkg-query -W -f='${Version}' "$package")
    program=$(app_program package "$package" "$declared") || stop_with "desktop-app-program-missing programs=$program kept=0"
    ;;
  archive)
    step release
    resolve
    step app
    root="/opt/desktop-apps/$app_id"
    current=$(sudo readlink "$root/current" 2>/dev/null || :)
    # The release in use is already the latest (in either of its folders,
    # place_release) and has its program: nothing to download, unless it is
    # put in place again. The program may be one other than the plugin's.
    release_in_use=
    if [[ $current == "releases/$release_version" || $current == "releases/$release_version@r" ]] && sudo test -d "$root/$current" &&
      program=$(app_program release "$root/$current" "$declared"); then
      release_in_use=1
    fi
    if [[ -z ${app_reinstall:-} && -n $release_in_use ]]; then
      :
    else
      download "$temporary/app.archive"
      step unpack
      printf '正在解压 %s…\n' "$release_version"
      sudo install -d -m 0755 /opt/desktop-apps
      # place_release: linux-app-place.sh, before this script.
      place_release "$root" "$temporary/app.archive" "$release_version" "$declared"
      program=$placed_program
    fi
    version=$release_version
    ;;
  *) exit 2 ;;
esac
if [[ $program != "$declared" ]]; then
  printf '启动程序：%s（插件声明 %s）\n' "$program" "$declared"
fi
if [[ $app_source == archive ]]; then
  program="$root/current/$program"
fi
command_json=$(python3 -I -c 'import json,sys
command = json.loads(sys.argv[1])
command[0] = sys.argv[2]
print(json.dumps(command))' "$app_command" "$program")
step setup
cage_apt_source_files > "$temporary/apt-after"
added=$(comm -13 "$temporary/apt-before" "$temporary/apt-after" | grep -vxF "/etc/apt/sources.list.d/desktop-app-$app_id.list" | grep -vxF "/usr/share/keyrings/desktop-app-$app_id.gpg" || :)

# With the record the application is installed: a stop from here on lets the
# few steps left finish.
trap '' TERM
# The record is root's: what the session runs comes only from here.
sudo install -d -m 0755 "$record_dir"
# release is the vendor's name of the version (the resolver's or APT's), which
# the update check compares (linux-app-check.sh).
sudo python3 -I - "$record_dir/app.json" "$app_source" "$version" "$package" "$command_json" "$app_schemes" "$added" "${release_version:-$version}" <<'RECORD'
import json, os, sys
path, source, version, package, command, schemes, added, release = sys.argv[1:]
previous = {}
try:
    previous = json.load(open(path))
except (OSError, ValueError):
    pass
vendor = sorted(set(previous.get("vendor_files", [])) | {line for line in added.splitlines() if line})
record = {"source": source, "version": version, "release": release, "command": json.loads(command), "schemes": schemes.split(), "vendor_files": vendor}
if package:
    record["package"] = package
if previous.get("version") and previous.get("version") != version:
    record["previous_version"] = previous["version"]
temporary = path + ".new"
with open(temporary, "w") as output:
    json.dump(record, output)
os.chmod(temporary, 0o644)
os.replace(temporary, path)
RECORD
first=
# Rebuild the table of schemes from every installed application's record.
sudo python3 -I - <<'SCHEMES'
import json, os
from pathlib import Path
root = Path("/usr/local/lib/desktop-apps")
lines = []
for record in sorted(root.glob("*/app.json")):
    try:
        schemes = json.loads(record.read_text()).get("schemes", [])
    except ValueError:
        continue
    lines += [f"{scheme} {record.parent.name}\n" for scheme in schemes]
temporary = root / "schemes.new"
temporary.write_text("".join(lines))
os.chmod(temporary, 0o644)
os.replace(temporary, root / "schemes")
SCHEMES
# The browser hands the application's sign-in links to the opener.
if [[ -n $app_schemes ]]; then
  mimes=""
  for scheme in $app_schemes; do mimes+="x-scheme-handler/$scheme;"; done
  sudo install -d -m 0755 /usr/local/share/applications
  printf '%s\n' '[Desktop Entry]' 'Type=Application' 'Name=Sign-in' 'NoDisplay=true' 'Exec=/usr/local/bin/xdg-open %u' "MimeType=$mimes" | sudo tee "/usr/local/share/applications/desktop-app-$app_id.desktop" >/dev/null
  # The browser's account reads it whatever the caller's umask.
  sudo chmod 0644 "/usr/local/share/applications/desktop-app-$app_id.desktop"
  for scheme in $app_schemes; do
    sudo -H -u cage-browser xdg-mime default "desktop-app-$app_id.desktop" "x-scheme-handler/$scheme"
  done
fi
if [[ -n ${app_reinstall:-} ]]; then
  printf '已重新安装 %s\n' "$version"
elif [[ -n $previous_version && $previous_version == "$version" ]]; then
  printf '已是最新版本 %s\n' "$version"
else
  printf '已安装 %s\n' "$version"
fi
