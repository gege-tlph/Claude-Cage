#!/usr/bin/env bash
# Package an already built, ad-hoc signed App as an internal test DMG.
# This is not a release: no Developer ID, no notarization, and the name ends in
# -test.dmg so neither the updater (which selects Cage-X.Y.Z-macos-ARCH.dmg)
# nor the release scripts pick it up. Releases come from scripts/package-macos.sh.
set -euo pipefail
cd "$(dirname "$0")/.."
case "$(uname -s)-$(uname -m)" in
  Darwin-arm64) arch=arm64; chip_zh='Apple Silicon Mac'; chip='Apple Silicon' ;;
  Darwin-x86_64) arch=amd64; chip_zh='Intel 处理器的 Mac（需支持 VT-x 硬件虚拟化）'; chip='an Intel Mac with VT-x' ;;
  *) echo 'Test packages are built on Apple Silicon or Intel macOS.' >&2; exit 1 ;;
esac
if [[ $# != 0 ]]; then echo 'Usage: scripts/package-macos-test.sh' >&2; exit 2; fi
version="$(tr -d '\n\r' < VERSION)"
bundle="${CAGE_BUILD_OUTPUT:-$PWD/_output/Cage.app}"
if [[ ! -d "$bundle" ]]; then echo 'No App to package. Run scripts/build-app.sh first.' >&2; exit 1; fi
actual_version="$(/usr/libexec/PlistBuddy -c 'Print :CageVersion' "$bundle/Contents/Info.plist")"
if [[ "$actual_version" != "$version" ]]; then echo 'App version differs from VERSION; rebuild before packaging.' >&2; exit 1; fi
codesign --verify --deep --strict --verbose=2 "$bundle"
# A Developer ID build belongs in a notarized release package, not in this one.
# Read the whole description first: under pipefail, grep -q closing the pipe
# early makes codesign fail now and then.
signature="$(codesign -dv "$bundle" 2>&1)"
if [[ $'\n'"$signature"$'\n' != *$'\nSignature=adhoc\n'* ]]; then
  echo 'This App is not ad-hoc signed. Package a Developer ID build with scripts/package-macos.sh.' >&2; exit 1
fi

release="${CAGE_TEST_PACKAGE_OUTPUT:-$PWD/_output/test-packages/$version}"
mkdir -p "$release" "$PWD/_output"
# The staged copy, the image and its verification all need room; stop before
# writing rather than when the disk is full.
bundle_kib="$(/usr/bin/du -sk "$bundle" | cut -f1)"
needed_kib=$(( bundle_kib * 3 + 524288 ))
for volume in "$release" "$PWD/_output"; do
  free_kib="$(df -k "$volume" | awk 'NR == 2 { print $4 }')"
  if (( free_kib < needed_kib )); then
    printf 'Not enough free space on the volume of %s: %s MiB free, %s MiB needed.\n' \
      "$volume" "$(( free_kib / 1024 ))" "$(( needed_kib / 1024 ))" >&2
    exit 1
  fi
done

stage="$(mktemp -d "$PWD/_output/dmg-stage.XXXXXX")"
# Build and verify under a private name; only a verified package reaches
# $release, and a failed run leaves the previous package there untouched.
pending="$(mktemp -d "$release/.pending.XXXXXX")"
trap 'rm -rf "$stage" "$pending"' EXIT
ditto "$bundle" "$stage/Cage.app"
ln -s /Applications "$stage/Applications"
cat > "$stage/测试版说明 - Read Me.txt" <<EOF
Cage lite $version 内部测试版（临时签名，未公证）

仅供内部测试，请勿转发或公开发布。
- 首次打开会被 macOS 拦下：打开系统设置中的「隐私与安全性」，点「仍要打开」。
- 这个版本不能应用内更新。升级前请退出 Cage lite 并停止环境，再用新的测试包替换应用程序。
- 它和正式版同名，拖入「应用程序」会替换已安装的 Cage lite，并沿用原有的配置。

1. 将 Cage.app 拖入 Applications（应用程序）。
2. 从应用程序打开 Cage lite，按首次引导完成设置。
3. 添加自己的 Clash/Mihomo YAML 订阅或配置并选择节点，创建和启动环境。首次需下载系统镜像和工具，请保持网络连接。
4. 打开项目或新建终端，输入 claude，并在环境的浏览器内登录自己的 Claude 账户。

需要 ${chip_zh}、macOS 14 或更新版本。代理服务与 Claude 账户需自行准备。
共享项目中的文件修改会直接写回 Mac；请备份重要项目。

Cage lite $version internal test build (ad-hoc signed, not notarized)

For internal testing only. Do not redistribute.
- macOS blocks the first launch: open Privacy & Security in System Settings
  and choose Open Anyway.
- This build cannot update itself. Before upgrading, quit Cage lite and stop
  the environment, then replace the App with the new test package.
- It has the same name as the release: dragging it into Applications replaces
  an installed Cage lite and keeps using its configuration.

Drag Cage.app into Applications, open it from there and complete the first-run
setup. Add your own Clash/Mihomo YAML subscription or configuration, select a
node, and start the environment. Initial setup downloads the system image and
developer tools.
Requires $chip and macOS 14+. Your own proxy and Claude account are required.
Changes to files in shared projects are written straight back to the Mac; back
up important projects.

问题反馈 / Issues:
https://github.com/gege-tlph/Claude-Cage/issues
EOF
artifact="Cage-$version-macos-$arch-test.dmg"
bash scripts/create-macos-dmg.sh "$stage" -volname 'Cage lite test' -ov "$pending/$artifact"
(cd "$pending" && shasum -a 256 "$artifact" > "$artifact.sha256")
bash scripts/verify-macos-test-package.sh "$pending/$artifact"
mv -f "$pending/$artifact" "$release/$artifact"
mv -f "$pending/$artifact.sha256" "$release/$artifact.sha256"
printf 'Verified test package (not a release):\n%s/%s\n%s/%s.sha256\n' "$release" "$artifact" "$release" "$artifact"
