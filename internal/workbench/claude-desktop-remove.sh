# Removes the Claude Desktop package and the official APT source it came
# from. Every Desktop instance runs that one package, so a running one stops
# this with the claude-desktop-running marker. The instances' data stays;
# the caller clears the default instance's chosen sets afterwards.
set -euo pipefail
running() {
  systemctl is-active --quiet desktop-session.service && return 0
  local folder unit
  for folder in /run/desktop-*; do
    [ -d "$folder" ] || continue
    unit=${folder#/run/}
    [[ $unit =~ ^desktop-[0-9a-f]{24}$ ]] || continue
    [ -f "$folder/browser-only" ] && continue
    # A plugin desktop application runs no Claude Desktop.
    [ -f "/usr/local/lib/desktop-apps/${unit#desktop-}/app.json" ] && continue
    systemctl is-active --quiet "$unit.service" && return 0
  done
  return 1
}
if running; then
  echo claude-desktop-running >&2
  exit 1
fi
printf '正在卸载 Claude Desktop…\n'
if dpkg-query -W -f='${Status}' claude-desktop 2>/dev/null | grep -q 'ok installed'; then
  sudo env DEBIAN_FRONTEND=noninteractive apt-get -o DPkg::Lock::Timeout=60 remove -y claude-desktop </dev/null
fi
sudo rm -f -- /etc/apt/sources.list.d/claude-desktop.list /usr/share/keyrings/claude-desktop-archive-keyring.asc
printf 'Claude Desktop 已卸载。\n'
