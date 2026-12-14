# Reads which release of one plugin desktop application is the vendor's
# latest, installing nothing: CAGE_INSTALLED and CAGE_LATEST lines. It runs in
# an operation of its own (desktop_app_update.go), as the workspace user,
# after the app_* variables, resolve (linux-app-resolve.sh) and apt_latest
# (linux-apt-latest.sh).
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
    latest=$(apt_latest "$source" "$app_package" | tail -n 1)
    ;;
  deb|archive)
    resolve
    latest=$release_version
    ;;
  *) exit 2 ;;
esac
printf 'CAGE_LATEST %s\n' "$latest"
