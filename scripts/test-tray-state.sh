#!/usr/bin/env bash
set -euo pipefail
cd "$(dirname "$0")/.."
temporary="$(mktemp -d)"
trap 'rm -rf "$temporary"' EXIT
source scripts/macos-build-env.sh
macos_check_toolchain
xcrun swiftc ${swift_flags[@]+"${swift_flags[@]}"} -O -parse-as-library desktop/TrayState.swift desktop/WaitingQuestions.swift desktop/TrayStateTests.swift -o "$temporary/tray-state-tests"
"$temporary/tray-state-tests"
xcrun swiftc ${swift_flags[@]+"${swift_flags[@]}"} -O -parse-as-library -framework Cocoa \
  desktop/TrayState.swift desktop/WaitingQuestions.swift desktop/DockMark.swift desktop/TrayMenu.swift desktop/InterfaceLanguage.swift desktop/TrayMenuTests.swift -o "$temporary/tray-menu-tests"
"$temporary/tray-menu-tests"
