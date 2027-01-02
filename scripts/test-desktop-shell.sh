#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
temporary="$(mktemp -d)"
trap 'rm -rf "$temporary"' EXIT
source scripts/macos-build-env.sh
macos_check_toolchain
xcrun swiftc ${swift_flags[@]+"${swift_flags[@]}"} -O -parse-as-library -framework Cocoa -framework Security desktop/Backend.swift desktop/HostRefresh.swift desktop/InterfaceLanguage.swift desktop/PermissionGuide.swift desktop/StartupSplash.swift desktop/Updates.swift desktop/ShellTests.swift -o "$temporary/shell-tests"
"$temporary/shell-tests" "$@"
