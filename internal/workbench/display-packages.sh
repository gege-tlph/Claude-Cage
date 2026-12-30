# The full package's display packages, in two calls before a start's script
# (display_packages.go). `missing` names the display's packages this
# environment lacks, those gpu-display-setup.sh installs, when the start has a
# virtio-gpu device to show them on. `select` has APT read the full package's
# signed indexes, copied to $root, beside the environment's own sources and
# lists, and names the archives an installation would fetch.
set -euo pipefail
umask 022
root=/var/cache/display-packages
packages='linux-image-amd64 sway swaybg seatd xwayland libgl1-mesa-dri libegl-mesa0'
[ "$(dpkg --print-architecture)" = amd64 ] || exit 0
device=
for path in /sys/bus/pci/devices/*; do
  if [ "$(cat "$path/vendor" 2>/dev/null)" = 0x1af4 ] && [ "$(cat "$path/device" 2>/dev/null)" = 0x1050 ]; then device=1; fi
done
[ -n "$device" ] || exit 0
missing=
for package in $packages; do
  dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -qx 'install ok installed' || missing="$missing $package"
done
[ -n "$missing" ] || exit 0
if [ "$step" = missing ]; then
  echo "CAGE_DISPLAY_MISSING$missing"
  exit 0
fi
# The indexes name the folder a first installation reads them from.
sudo sed -i "s|/var/cache/cage-offline/|$root/|g" "$root/apt/sources.list"
sudo install -d -m 0755 "$root/lists" "$root/lists/partial" "$root/sources.list.d" "$root/apt/archives" "$root/apt/archives/partial"
printf '%s\n' \
  "Dir::Etc::sourcelist \"$root/apt/sources.list\";" \
  "Dir::Etc::sourceparts \"$root/sources.list.d\";" \
  "Dir::State::lists \"$root/lists\";" \
  "Dir::Cache::archives \"$root/apt/archives\";" \
  'Dir::Cache::pkgcache "";' \
  'Dir::Cache::srcpkgcache "";' \
  'Acquire::Languages "none";' \
  'APT::Get::Upgrade-By-Source-Package "false";' | sudo tee "$root/apt.conf" >/dev/null
sudo env APT_CONFIG="$root/apt.conf" apt-get -qq -o APT::Update::Error-Mode=any update </dev/null >&2
# shellcheck disable=SC2086 # $missing is a list of packages
sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="$root/apt.conf" apt-get install --print-uris -qq -y --no-install-recommends --no-remove $missing xcompmgr </dev/null |
  awk '$1 ~ /^\047/ { print "CAGE_DISPLAY_DEB " $2 }'
