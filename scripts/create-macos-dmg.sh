#!/usr/bin/env bash
# Make a compressed disk image of a folder. With --window, the folder holds
# Cage.app and the Applications link: their window gets Cage's picture with the
# icons in their places (packaging/macos/DmgWindow.swift), a small TAG in its
# corner if there is one, and the volume the icon of an installation disk
# (desktop/Icon.swift).
set -euo pipefail

usage='Usage: create-macos-dmg.sh STAGING_DIR VOLUME_NAME OUTPUT.dmg [--window [TAG]]'
stage=${1:?$usage}; name=${2:?$usage}; output=${3:?$usage}
shift 3
[[ "$stage" == /* ]] || stage="$PWD/$stage"
[[ "$output" == /* ]] || output="$PWD/$output"
cd "$(dirname "$0")/.."
# hdiutil can underestimate the volume needed for Cage.app and its cloud kit.
# Use logical file sizes, round up to MiB, and leave room for filesystem metadata.
stage_kib=$(/usr/bin/du -Ask "$stage" | cut -f1)
size="$(( (stage_kib + 1023) / 1024 + 128 ))m"
if [[ $# -gt 0 && ( "$1" != --window || $# -gt 2 ) ]]; then echo "$usage" >&2; exit 2; fi
if [[ $# == 0 ]]; then
  exec hdiutil create -size "$size" -srcfolder "$stage" -volname "$name" -format UDZO -ov "$output"
fi
shift

source scripts/macos-build-env.sh
macos_check_toolchain
work="$(mktemp -d "${TMPDIR:-/tmp}/cage-dmg.XXXXXX")"
volume=''
detach() {
  [[ -n "$volume" ]] || return 0
  local attempt
  for attempt in 1 2 3 4 5; do
    if hdiutil detach "$volume" >/dev/null 2>&1; then volume=''; return 0; fi
    sleep 2
  done
  return 1
}
cleanup() {
  if detach; then rm -rf "${work:?}"; else echo "The volume is still mounted at $volume; eject it manually." >&2; fi
}
trap cleanup EXIT

xcrun swiftc ${swift_flags[@]+"${swift_flags[@]}"} -parse-as-library packaging/macos/DmgWindow.swift -o "$work/dmg-window"
xcrun swiftc ${swift_flags[@]+"${swift_flags[@]}"} desktop/Icon.swift -o "$work/cage-icon"
"$work/cage-icon" "$work/volume.iconset" disk
iconutil -c icns "$work/volume.iconset" -o "$work/volume.icns"
# The window's settings refer to the picture on the volume itself, so they are
# written on a volume that can still be changed, mounted where Finder leaves it alone.
hdiutil create -size "$size" -srcfolder "$stage" -volname "$name" -fs HFS+ -format UDRW "$work/volume.dmg" >/dev/null
mkdir "$work/volume"
hdiutil attach -readwrite -nobrowse -noautoopen -noverify -mountpoint "$work/volume" "$work/volume.dmg" >/dev/null
volume="$work/volume"
mkdir "$volume/.background"
"$work/dmg-window" draw "$volume/.background/window.tiff" "$@"
cp "$work/volume.icns" "$volume/.VolumeIcon.icns"
"$work/dmg-window" arrange "$volume"
detach || { echo "Could not eject $volume." >&2; exit 1; }
hdiutil convert "$work/volume.dmg" -format UDZO -ov -o "$output" >/dev/null
