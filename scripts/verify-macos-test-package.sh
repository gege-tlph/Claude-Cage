#!/usr/bin/env bash
# Validate an internal test DMG without installing or launching it.
# The counterpart for releases is scripts/verify-macos-release.sh.
#
# macOS runs this with bash 3.2, where a failing [[ ]] on a line of its own
# does not stop a set -e script: every check here ends in "|| fail".
set -euo pipefail
fail() { echo "$1" >&2; exit 1; }
archive="${1:?Usage: scripts/verify-macos-test-package.sh <Cage-X.Y.Z-macos-ARCH-test.dmg>}"
[[ -f "$archive" ]] || fail "No such test package: $archive"
name="${archive##*/}"
# A test package never carries the name the updater selects for a release.
name_pattern='^Cage-([0-9]+\.[0-9]+\.[0-9]+(-[A-Za-z0-9.-]+)?)-macos-(arm64|amd64)-test\.dmg$'
[[ "$name" =~ $name_pattern ]] || fail "Not a test package name: $name (expected Cage-X.Y.Z-macos-ARCH-test.dmg)"
version="${BASH_REMATCH[1]}"
arch="${BASH_REMATCH[3]}"
[[ "$version" != *-macos-* ]] || fail "Not a test package name: $name (expected Cage-X.Y.Z-macos-ARCH-test.dmg)"
case "$arch" in arm64) machine=arm64 ;; amd64) machine=x86_64 ;; *) fail 'Unknown DMG architecture.' ;; esac

# The checksum file holds exactly one line, for this package and no other.
sums="$archive.sha256"
[[ -f "$sums" ]] || fail "Missing checksum file: $name.sha256"
sum_lines=0; sum_line=''
while IFS= read -r line || [[ -n "$line" ]]; do sum_lines=$((sum_lines + 1)); sum_line="$line"; done < "$sums"
sum_pattern='^([0-9a-f]{64})  (.+)$'
[[ "$sum_lines" == 1 && "$sum_line" =~ $sum_pattern ]] || fail "Malformed checksum file: $name.sha256 (expected one line: SHA-256, two spaces, $name)"
expected_sum="${BASH_REMATCH[1]}"
[[ "${BASH_REMATCH[2]}" == "$name" ]] || fail "Checksum file $name.sha256 is for another file: ${BASH_REMATCH[2]}"
actual_sum="$(shasum -a 256 "$archive")"
actual_sum="${actual_sum%% *}"
[[ "$actual_sum" == "$expected_sum" ]] || fail "SHA-256 mismatch for $name"
hdiutil verify -quiet "$archive"

mount=''
detach() {
  [[ -n $mount ]] || return 0
  local attempt
  for attempt in 1 2 3; do
    if hdiutil detach "$mount" >/dev/null 2>&1; then rmdir "$mount" 2>/dev/null || true; mount=''; return 0; fi
    sleep 2
  done
  # The volume is read-only and private to this script; nothing is lost by forcing it.
  if hdiutil detach -force "$mount" >/dev/null 2>&1; then rmdir "$mount" 2>/dev/null || true; mount=''; return 0; fi
  return 1
}
trap 'detach || echo "The test volume is still mounted at $mount; eject it manually." >&2' EXIT
# An image that is already attached (opened in Finder, say) cannot be attached
# a second time. Only a volume this script mounted is ever ejected by it.
mountpoint="$(mktemp -d)"
if ! hdiutil attach -readonly -nobrowse -mountpoint "$mountpoint" "$archive" >/dev/null; then
  rmdir "$mountpoint" 2>/dev/null || true
  fail 'Could not mount the package. If it is already open (in Finder, for example), eject it and retry.'
fi
mount="$mountpoint"
bundle="$mount/Cage.app"
[[ -d "$bundle" ]] || fail 'The package does not contain Cage.app.'
actual_version="$(/usr/libexec/PlistBuddy -c 'Print :CageVersion' "$bundle/Contents/Info.plist")"
[[ "$actual_version" == "$version" ]] || fail "Version mismatch: the package is named $version but contains $actual_version"
bundle_id="$(/usr/libexec/PlistBuddy -c 'Print :CFBundleIdentifier' "$bundle/Contents/Info.plist")"
[[ "$bundle_id" == io.github.lee-xeo.claude-cage ]] || fail "Unexpected bundle identifier: $bundle_id"
codesign --verify --deep --strict --verbose=2 "$bundle"
# Read the whole description first: under pipefail, grep -q closing the pipe
# early makes codesign fail now and then.
signature="$(codesign -dv "$bundle" 2>&1)"
[[ $'\n'"$signature"$'\n' == *$'\nSignature=adhoc\n'* ]] || fail 'The App in a test package must be ad-hoc signed.'
for executable in Contents/MacOS/Cage Contents/Resources/cage Contents/Resources/mihomo Contents/Resources/CageUpdateInstaller; do
  [[ "$(lipo -archs "$bundle/$executable")" == "$machine" ]] || fail "Architecture mismatch in $executable"
done
if [[ $arch == amd64 ]]; then
  [[ "$(lipo -archs "$bundle/Contents/Resources/intel-macos/runtime/bin/qemu-system-x86_64")" == x86_64 ]] || fail 'Architecture mismatch in the Intel QEMU runtime'
fi
[[ "$(readlink "$mount/Applications")" == /Applications ]] || fail 'The Applications shortcut is missing.'
# Finder opens a plain list of files without these (scripts/create-macos-dmg.sh).
[[ -s "$mount/.DS_Store" && -s "$mount/.background/window.tiff" && -s "$mount/.VolumeIcon.icns" ]] || fail 'The window of the disk image has lost its picture, its layout or its icon.'
unexpected="$(ls -1 "$mount" | grep -v -x -e 'Cage.app' -e 'Applications' || true)"
[[ -z "$unexpected" ]] || fail "Unexpected files in the package: $unexpected"
detach || fail "The test volume is still mounted at $mount; eject it manually."
echo "Verified test package (SHA-256, ad-hoc signature, version, architecture; not notarized): Cage $version ($arch)"
