#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
temporary="$(mktemp -d)"
trap 'rm -rf "$temporary"' EXIT
source scripts/macos-build-env.sh
macos_check_toolchain
xcrun swiftc ${swift_flags[@]+"${swift_flags[@]}"} -O -parse-as-library -framework Cocoa -framework Security desktop/InterfaceLanguage.swift desktop/Updates.swift desktop/UpdateWindow.swift desktop/UpdatesTests.swift -o "$temporary/updates-tests"
# The helper is a program of its own. The tests also run it, up to the point
# where it needs signed Apps.
xcrun swiftc ${swift_flags[@]+"${swift_flags[@]}"} -parse-as-library -framework Cocoa -framework Security desktop/DockMark.swift desktop/InterfaceLanguage.swift desktop/Updates.swift desktop/UpdateWindow.swift desktop/UpdateInstaller.swift -o "$temporary/CageUpdateInstaller"
CAGE_TEST_UPDATE_HELPER="$temporary/CageUpdateInstaller" "$temporary/updates-tests" "$@"
go test ./internal/appupdate
