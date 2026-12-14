# Reads which Claude Desktop the official APT source offers now, installing
# nothing: CAGE_INSTALLED and CAGE_LATEST lines (desktop_app_update.go). Runs
# after apt_latest (linux-apt-latest.sh) in an update check's own operation.
set -euo pipefail
stop_with() { printf '%s\n' "$1" >&2; exit 1; }
installed=$(dpkg-query -W -f='${Status} ${Version}' claude-desktop 2>/dev/null | awk '$1 == "install" && $3 == "installed" { print $4 }' || :)
[[ -n $installed ]] || stop_with desktop-app-not-installed
printf 'CAGE_INSTALLED %s\n' "$installed"
source=/etc/apt/sources.list.d/claude-desktop.list
test -s "$source" || stop_with desktop-app-source-missing
temporary=$(mktemp -d)
trap 'sudo rm -rf -- "$temporary"' EXIT
latest=$(apt_latest "$source" claude-desktop | tail -n 1)
printf 'CAGE_LATEST %s\n' "$latest"
