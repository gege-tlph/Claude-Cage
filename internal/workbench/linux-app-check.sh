# Reads which release of one plugin desktop application is the vendor's
# latest, installing nothing: CAGE_INSTALLED and CAGE_LATEST lines. It runs in
# an operation of its own (desktop_app_update.go), as the workspace user,
# after the app_* variables and resolve (linux-app-resolve.sh). An APT source
# is read into a directory of this run's own, so the system's package lists
# and their lock are left alone.
set -euo pipefail
[[ $app_id =~ ^[0-9a-f]{24}$ ]]
stop_with() { printf '%s\n' "$1" >&2; exit 1; }
case "$(dpkg --print-architecture)" in
  amd64) arch=amd64 ;;
  arm64) arch=arm64 ;;
  *) stop_with desktop-app-arch ;;
esac
record="/usr/local/lib/desktop-apps/$app_id/app.json"
test -s "$record" || stop_with desktop-app-not-installed
# The vendor's name of the installed version, as the check reads the latest;
# records from before it was kept give the package's version.
installed=$(python3 -I -c 'import json,sys
record = json.load(open(sys.argv[1]))
print(record.get("release") or record.get("version", ""))' "$record")
printf 'CAGE_INSTALLED %s\n' "$installed"
temporary=$(mktemp -d)
trap 'sudo rm -rf -- "$temporary"' EXIT
chmod 0755 "$temporary"
case "$app_source" in
  apt)
    # The vendor's own entry once its package added one, else ours.
    source=$(sudo grep -rlsF -- "$app_repository" /etc/apt/sources.list.d 2>/dev/null | sort | head -n 1 || :)
    [[ -n $source ]] || stop_with desktop-app-source-missing
    mkdir -p "$temporary/lists/partial" "$temporary/cache/archives/partial"
    options=(-o "Dir::Etc::sourcelist=$source" -o "Dir::Etc::sourceparts=$temporary/none" -o "Dir::State::Lists=$temporary/lists"
      -o "Dir::Cache=$temporary/cache" -o APT::Sandbox::User=root)
    printf '正在查询最新版本…\n'
    if ! sudo env APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get -q "${options[@]}" update </dev/null; then
      stop_with desktop-app-check-apt
    fi
    latest=$(env APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-cache "${options[@]}" policy "$app_package" | awk '$1 == "Candidate:" { print $2 }')
    [[ -n $latest && $latest != "(none)" ]] || stop_with desktop-app-check-missing
    ;;
  deb|archive)
    resolve
    latest=$release_version
    ;;
  *) exit 2 ;;
esac
printf 'CAGE_LATEST %s\n' "$latest"
