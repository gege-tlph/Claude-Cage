#!/usr/bin/env bash
set -euo pipefail
mkdir -p "$HOME/.config/workbench"
exec 9>"$HOME/.config/workbench/desktop-install.lock"
flock -n 9 || { echo 'Claude Desktop installation is already running.' >&2; exit 1; }
if systemctl is-active --quiet desktop-session.service; then
  echo '请先保存工作并关闭 Claude Desktop，再更新或修复安装。' >&2
  exit 1
fi
for desktop_dir in /run/desktop-*; do
  [ -d "$desktop_dir" ] || continue
  desktop_unit=${desktop_dir#/run/}
  [[ $desktop_unit =~ ^desktop-[0-9a-f]{24}$ ]] || continue
  [ -f "$desktop_dir/browser-only" ] && continue
  # A plugin desktop application runs no Claude Desktop.
  [ -f "/usr/local/lib/desktop-apps/${desktop_unit#desktop-}/app.json" ] && continue
  if systemctl is-active --quiet "${desktop_unit}.service"; then
    echo '请先保存工作并关闭 Claude Desktop，再更新或修复安装。' >&2
    exit 1
  fi
done
case "$(dpkg --print-architecture)" in arm64|amd64) ;; *) echo 'Unsupported desktop architecture.' >&2; exit 1;; esac
# Index refreshes keep APT's default timeouts. Package transfers retry a
# stalled read and wait longer (upstream cage_desktop_apt, #962), and
# APT::Status-Fd adds dlstatus/pmstatus percentages for the install's bar.
# cage_apt_get (guest-apt.sh) waits for a dpkg or lists lock another package
# manager holds, and on a failure reports the downloads APT kept in its
# partial directory for the next attempt.
apt_get() {
  if [[ $1 == install ]]; then
    set -- "$@" -o Acquire::Retries=3 -o Acquire::http::Timeout=30 -o Acquire::https::Timeout=30 -o APT::Status-Fd=1
  fi
  cage_apt_get "$@"
}
source_file=/etc/apt/sources.list.d/claude-desktop.list
source_key=/usr/share/keyrings/claude-desktop-archive-keyring.asc
temporary=$(mktemp -d)
# A first installation that is stopped or fails leaves neither the package nor
# the source and key it brought: undo_action (cage_undo_action) takes the
# package off again. It is empty where the package was installed before, for an
# update or a repair, and once the installation is done
# (ClaudeDesktopInstallScript).
undo_action=
created=()
cleanup_install() {
  # 停止安装 sends TERM to every process of the operation. Nothing is
  # printed: a stop leaves nobody to read it, and the last line of a failure
  # is its reason.
  trap '' TERM
  set +e
  if [[ -n $undo_action ]]; then
    if (( ${#created[@]} )); then sudo rm -f -- "${created[@]}"; fi
    cage_undo_installation claude-desktop "$undo_action" "$temporary/started"
  fi
  rm -rf -- "$temporary" ${_curl_compat_home:+"$_curl_compat_home"}
} </dev/null >/dev/null 2>&1
trap cleanup_install EXIT
# Without a handler Bash runs the EXIT trap as it dies of the signal, and no
# command in it. PIPE: the connection the output goes to ends before the stop.
trap 'exit 143' TERM PIPE
: > "$temporary/started"
undo_action=$(cage_undo_action claude-desktop)
for file in "$source_file" "$source_key"; do
  if [[ ! -e $file ]]; then created+=("$file"); fi
done
printf 'CAGE_DESKTOP_STEP deps\n'
printf '正在准备安装依赖…\n'
# An update cut off in the unpack leaves the package half installed, and APT
# installs nothing until it can read the source that has it. A source whose
# key no longer fits, which the steps below put right, stays out.
if [[ -s $source_file && -s $source_key ]] && declare -F cage_refresh_apt_sources >/dev/null; then
  cage_refresh_apt_sources claude-desktop.list
  apt_get update 2>/dev/null || { cage_refresh_apt_sources; apt_get update; }
else
  apt_get update
fi
cage_remove_cut_installations claude-desktop
# Satisfy the vendor's kde-cli-tools | ... | libglib2.0-bin dependency before
# resolving Claude, so apt does not pull in a KDE/Qt desktop toolchain.
apt_get install -y --no-install-recommends ca-certificates curl gnupg dbus-x11 xauth x11-utils x11-xserver-utils tigervnc-standalone-server tigervnc-tools openbox gnome-keyring gcr bubblewrap socat openssh-client libglib2.0-bin ibus ibus-gtk3 gir1.2-ibus-1.0 gir1.2-gtk-3.0 python3-gi python3-pil python3-xlib xsettingsd
printf 'CAGE_DESKTOP_STEP source\n'
printf '正在验证 Anthropic 安装源…\n'
cage_curl_download "$temporary/key.asc" --proto '=https' --proto-redir '=https' -fSL --connect-timeout 15 https://downloads.claude.ai/claude-desktop/key.asc -o "$temporary/key.asc"
fingerprint=$(gpg --batch --show-keys --with-colons "$temporary/key.asc" | awk -F: '$1 == "fpr" {print $10; exit}')
test "$fingerprint" = 31DDDE24DDFAB679F42D7BD2BAA929FF1A7ECACE || { echo 'Anthropic signing key did not match; installation stopped.' >&2; exit 1; }
sudo install -m 0644 "$temporary/key.asc" "$source_key"
printf '%s\n' "deb [arch=amd64,arm64 signed-by=$source_key] https://downloads.claude.ai/claude-desktop/apt/stable stable main" | sudo tee "$source_file" >/dev/null
if declare -F cage_refresh_apt_sources >/dev/null; then cage_refresh_apt_sources claude-desktop.list; fi
apt_get update
printf 'CAGE_DESKTOP_STEP app\n'
printf '正在下载并安装 Claude Desktop…\n'
# Cowork's nested VM packages are intentionally optional; Chat and Code share
# the official, unmodified desktop binary. Apt verifies repository signatures.
# 修复 (CAGE_DESKTOP_REINSTALL) puts the package's files in place again.
apt_get install -y --no-install-recommends ${CAGE_DESKTOP_REINSTALL:+--reinstall} claude-desktop
test "$(dpkg-query -W -f='${Status}' claude-desktop)" = 'install ok installed'
cage_discard_former_packages claude-desktop || :
printf 'Claude Desktop 已安装。\n'
printf 'CAGE_DESKTOP_STEP setup\n'
