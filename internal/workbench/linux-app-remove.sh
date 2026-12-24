# Removes one plugin desktop application's files: its package or release,
# the sources and keyrings recorded at installation, and its record. The
# user's sign-in, settings and projects in the home folder stay. A running
# application stops it with the desktop-app-running marker (desktop_apps.go).
set -euo pipefail
[[ $app_id =~ ^[0-9a-f]{24}$ ]]
record_dir="/usr/local/lib/desktop-apps/$app_id"
if systemctl is-active --quiet "desktop-$app_id.service"; then
  echo desktop-app-running >&2
  exit 1
fi
sudo systemctl reset-failed "desktop-$app_id.service" 2>/dev/null || :
if sudo test -s "$record_dir/app.json"; then
  mapfile -t facts < <(python3 -I -c 'import json,sys
record = json.load(open(sys.argv[1]))
print(record.get("source", ""))
print(record.get("package", ""))
for path in record.get("vendor_files", []): print(path)' "$record_dir/app.json")
  source=${facts[0]:-}
  package=${facts[1]:-}
  # Purging removes the package's system configuration as well, never the
  # user's own files in the home folder.
  if [[ $source == apt || $source == deb ]] && [[ $package =~ ^[a-z0-9][a-z0-9+.-]{1,62}$ ]] && dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -q ' installed$\| config-files$'; then
    printf '正在卸载应用文件…\n'
    cage_apt_get purge -y "$package"
  fi
  for path in "${facts[@]:2}"; do
    case "$path" in
      /etc/apt/sources.list.d/*|/usr/share/keyrings/*|/etc/apt/keyrings/*|/etc/apt/trusted.gpg.d/*)
        [[ $path != *..* ]] && sudo rm -f -- "$path" ;;
    esac
  done
  # Google's package had replaced the names Chromium goes by where Chrome is
  # missing (agent-vm.setup.sh) and took them along: tools that look for
  # Chrome find Chromium again.
  if [[ $package == google-chrome-stable && -x /usr/bin/chromium ]]; then
    sudo mkdir -p /opt/google/chrome
    for alias in /usr/bin/google-chrome /usr/bin/google-chrome-stable /opt/google/chrome/chrome; do
      [[ -e $alias ]] || sudo ln -sfn /usr/bin/chromium "$alias"
    done
  fi
fi
# A browser can have become the one this home opens web addresses with; they
# go to the workbench's browser again, as each opening of an application sets
# (guestOpenScript in internal/cage).
if [[ -e /usr/local/share/applications/workbench-web.desktop ]]; then
  xdg-mime default workbench-web.desktop x-scheme-handler/http x-scheme-handler/https || :
fi
sudo rm -f "/etc/apt/sources.list.d/desktop-app-$app_id.list" "/usr/share/keyrings/desktop-app-$app_id.gpg" "/usr/local/share/applications/desktop-app-$app_id.desktop"
# The browser no longer hands these links anywhere.
sudo -H -u cage-browser python3 -I - "desktop-app-$app_id.desktop" <<'MIMEAPPS' || :
import os, sys
from pathlib import Path
path = Path.home() / ".config/mimeapps.list"
if path.is_file():
    lines = path.read_text().splitlines(keepends=True)
    kept = [line for line in lines if line.split("=", 1)[-1].strip().rstrip(";") != sys.argv[1]]
    if kept != lines:
        temporary = path.with_name(path.name + ".new")
        temporary.write_text("".join(kept))
        os.replace(temporary, path)
MIMEAPPS
sudo rm -rf "/opt/desktop-apps/$app_id" "$record_dir"
sudo python3 -I - <<'SCHEMES'
import json, os
from pathlib import Path
root = Path("/usr/local/lib/desktop-apps")
if root.is_dir():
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
printf '已卸载，登录与设置已保留\n'
