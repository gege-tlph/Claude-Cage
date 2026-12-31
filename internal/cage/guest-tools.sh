# shellcheck shell=bash
# Functions are shared by first installation and an explicit in-place upgrade.
# Each invocation owns its staging files and leaves caller traps unchanged.
# Keep only version-shaped tokens; first-run notices can precede --version.
# Read all output so pipefail cannot turn an early reader exit into SIGPIPE.
cage_tool_version() {
  awk '$1 ~ /^v?[0-9]+\.[0-9]+\.[0-9]+([-+][0-9A-Za-z.-]+)?$/ && !found { print $1; found=1 }'
}

# Bytes a partial download holds: the file and any saved parallel ranges.
cage_partial_bytes() {
  { if [ -f "$1" ]; then wc -c < "$1"; fi
    if [ -d "$1.ranges" ]; then find "$1.ranges" -type f -printf '%s\n'; fi
  } | awk '{ n += $1 } END { print n + 0 }'
}

# The caller holds the checksum directory lock. Partial files survive a failed
# attempt; only a complete checksum-verified artifact is eligible for install.
cage_download_tool() (
  set -euo pipefail
  local upstream="$1" checksum="$2" artifact="$3" hash="${4:-sha256sum}" mirror="${5:-}"
  local attempts="${6:-4}" attempt status http url part host before
  # source: the next attempt's server. The mirror gets one try, and only after
  # the official source failed without progress or failed its one resume.
  local source=official mirror_tried="" official_resumed=""
  if [ -f "$artifact" ]; then
    if printf '%s  %s\n' "$checksum" "$artifact" | "$hash" --check --status; then return 0; fi
    rm -f "$artifact"
  fi
  for ((attempt=1; attempt<=attempts; attempt++)); do
    url="$upstream"
    part="$artifact.part"
    # Keep each source's partial separate so a failed mirror can return to the
    # official source's saved offset, even when it stopped after receiving data.
    if [ "$source" = mirror ]; then
      url="$mirror"
      part="$artifact.mirror.part"
      mirror_tried=1
      source=official
    fi
    before="$(cage_partial_bytes "$part")"
    host="${url#https://}"
    printf 'Downloading %s from %s (attempt %s/%s; resume from %s bytes).\n' "${artifact##*/}" "${host%%/*}" "$attempt" "$attempts" "$(if [ -f "$part" ]; then wc -c < "$part"; else echo 0; fi)"
    if http="$(cage_curl_download "$part" --proto '=https' --proto-redir '=https' --tlsv1.2 --fail --location \
      --connect-timeout 15 \
      --continue-at - --write-out '%{http_code}' "$url" -o "$part" </dev/null)"; then
      status=0
    else
      status=$?
    fi
    # A previous attempt can have received the whole body before cancellation.
    if [ "$status" = 0 ] || [ "$http" = 416 ]; then
      if printf '%s  %s\n' "$checksum" "$part" | "$hash" --check --status; then
        mv -f "$part" "$artifact" || return 1
        rm -rf "$artifact.part.ranges" "$artifact.mirror.part.ranges"
        rm -f "$artifact.part" "$artifact.mirror.part"
        return 0
      fi
      rm -f "$part"
      rm -rf "$part.ranges"
      if [ "$url" != "$upstream" ]; then
        echo 'Mirror checksum mismatch; retrying from the official source.' >&2
        continue
      fi
      echo 'Tool checksum mismatch; installation refused. Retry downloads a fresh copy.' >&2
      return 1
    fi
    if [ "$url" != "$upstream" ]; then
      if [ "$http" = 404 ]; then
        echo 'This version is missing on the mirror; trying the official source.' >&2
      else
        echo 'Mirror download interrupted; trying the official source.' >&2
      fi
      continue
    fi
    if [ -n "$mirror" ] && [ -z "$mirror_tried" ]; then
      # An official download that broke off after receiving data resumes
      # there once: switching would fetch the whole file again from zero.
      case "$status" in
        18|28|52|55|56|92)
          if [ -z "$official_resumed" ] && [ "$(cage_partial_bytes "$part")" -gt "$before" ]; then
            official_resumed=1
            echo 'Official download interrupted; resuming from the saved offset.' >&2
            continue
          fi ;;
      esac
      echo 'Official download unavailable; trying the fallback mirror.' >&2
      source=mirror
      continue
    fi
    case "$status" in
      33|36) rm -f "$artifact.part" ;; # Server cannot resume: next attempt starts at zero.
      5|6|7|18|28|35|52|55|56|92) ;; # Connection, partial body, TLS EOF or timeout.
      22) case "$http" in 408|429|500|502|503|504) ;; *) return "$status" ;; esac ;;
      *) return "$status" ;;
    esac
    if [ "$attempt" != "$attempts" ]; then sleep "$attempt"; fi
  done
  echo 'Download interrupted; partial data is saved. Retry setup to continue.' >&2
  return "$status"
)

# npm caches verified tarballs by their integrity. Populate it as the same
# guest user that installs Claude, so a setup retry does not fetch its large
# optional native package again. npm remains responsible for dependency setup.
cage_cache_claude() (
  set -euo pipefail
  local arch="$1" wanted="$2" package metadata integrity checksum url cache
  case "$arch" in arm64) package=claude-code-linux-arm64 ;; amd64) package=claude-code-linux-x64 ;; esac
  metadata="$(npm view --registry=https://registry.npmjs.org "@anthropic-ai/$package@$wanted" dist --json </dev/null)"
  integrity="$(printf '%s' "$metadata" | jq -er '.integrity | select(startswith("sha512-"))')"
  checksum="$(printf '%s' "${integrity#sha512-}" | base64 -d | od -An -v -tx1 | tr -d ' \n')"
  [[ "$checksum" =~ ^[0-9a-f]{128}$ ]]
  url="$(printf '%s' "$metadata" | jq -er '.tarball | select(startswith("https://registry.npmjs.org/"))')"
  cache="$HOME/.cache/tool-downloads/$checksum"
  mkdir -p "$cache"
  exec 9>"$cache/lock"
  flock -w 60 9
  local mirror="https://cdn.npmmirror.com/packages/%40anthropic-ai/$package/$wanted/$package-$wanted.tgz"
  cage_download_tool "$url" "$checksum" "$cache/$package.tgz" sha512sum "$mirror"
  # Tells this archive from those of earlier versions (cage_discard_former_downloads).
  printf '%s\n' "$wanted" > "$cache/version"
  npm cache add --offline --ignore-scripts "$cache/$package.tgz" </dev/null
)

# Both archives contain the same release executable, but npm and GitHub
# package it differently. Keep their partials and checksum checks separate.
# The caller holds the original release's cache lock for the whole install.
cage_install_mise() (
  set -euo pipefail
  local wanted="$1" arch="$2" release_url="$3" release_sum="$4" cache="$5"
  local archive="$cache/mise.tar.gz" member=mise/bin/mise npm_arch=x64
  local npm_sum="$CAGE_MISE_NPM_AMD64_SHA256" npm_url npm_archive stage
  if [ "$arch" = arm64 ]; then
    npm_arch=arm64
    npm_sum="$CAGE_MISE_NPM_ARM64_SHA256"
  fi
  # The GitHub release is preferred. The independently pinned npm archive is
  # a fallback, including when the official connection cannot make progress.
  if ! cage_download_tool "$release_url" "$release_sum" "$archive" sha256sum '' 1; then
    npm_url="https://cdn.npmmirror.com/packages/%40jdxcode/mise-linux-$npm_arch/$wanted/mise-linux-$npm_arch-$wanted.tgz"
    npm_archive="$cache/$npm_sum/mise.tar.gz"
    mkdir -p "${npm_archive%/*}"
    if cage_download_tool "$npm_url" "$npm_sum" "$npm_archive" sha256sum '' 1; then
      archive="$npm_archive"
      member=package/bin/mise
    else
      echo 'mise mirror unavailable or failed verification; retrying the official release.' >&2
    fi
  fi
  if [ "$member" = mise/bin/mise ] && [ ! -f "$archive" ]; then
    cage_download_tool "$release_url" "$release_sum" "$archive" || return $?
  fi
  if [ "${CAGE_SETUP_PROGRESS:-}" = 1 ]; then echo 'Installing mise...'; fi
  mkdir -p "$HOME/.local/bin"
  stage="$(mktemp "$HOME/.local/bin/.mise-new-XXXXXX")"
  trap 'rm -f "$stage"' EXIT
  tar -xOzf "$archive" "$member" >"$stage" || return $?
  chmod 0755 "$stage" || return $?
  mv -f "$stage" "$HOME/.local/bin/mise"
)

cage_configure_claude_npm_prefix() {
  local prefix="$HOME/.local" current_prefix
  # Claude's updater starts a new npm process without the install command's --prefix.
  current_prefix="$(npm prefix --global </dev/null)" || return
  if [ "$current_prefix" != "$prefix" ]; then
    npm config set --location=user "prefix=$prefix" </dev/null
  fi
}

# Turns off Claude Code's own background updater for the npm install Cage
# made: ~/.local/bin/claude then points to a launcher inside the package that
# sets DISABLE_AUTOUPDATER=1, so terminals, account launches, the phone bridge
# and plain shells all start it that way. npm replaces the package, launcher
# included, on the next update. Only "更新环境工具" updates it (#1490).
cage_claude_manual_updates() {
  [ -L "$HOME/.local/bin/claude" ] || return 0
  python3 -I - <<'PY_CLI'
import hashlib, json, os, sys, tempfile
from pathlib import Path

home = Path.home().resolve()
link = home / ".local/bin/claude"
package = home / ".local/lib/node_modules/@anthropic-ai/claude-code"
if link.parent.resolve() != link.parent or package.resolve() != package:
    sys.exit()
# Never redirect a native install, a user shim, or an npm link to another tree.
original = os.readlink(link)
target = Path(os.path.normpath(link.parent / original))
if target not in (package / "bin/claude.exe", package / "cli.js") or not target.is_file():
    sys.exit()
if target.resolve() != target or not os.access(target, os.X_OK):
    sys.exit()
try:
    metadata = json.loads((package / "package.json").read_text())
except (OSError, ValueError):
    sys.exit()
if not isinstance(metadata, dict) or metadata.get("name") != "@anthropic-ai/claude-code":
    sys.exit()
launcher = target.with_name("claude.sh")
body = b'''#!/bin/sh
entry=$(/usr/bin/readlink -f -- "$0") || exit 1
export DISABLE_AUTOUPDATER=1
exec "${entry%/*}/''' + target.name.encode() + b'''" "$@"
'''
with tempfile.TemporaryDirectory(dir=package) as stage:
    script = Path(stage) / "cli"
    script.write_bytes(body)
    script.chmod(0o755)
    try:
        os.link(script, launcher)
    except FileExistsError:
        if launcher.is_symlink() or not launcher.is_file() or not os.access(launcher, os.X_OK) or launcher.read_bytes() != body:
            sys.exit()
    # If installation stopped after publishing the script, resume here.
    redirect = Path(stage) / "link"
    redirect.symlink_to(os.path.relpath(launcher, link.parent))
    if link.is_symlink() and os.readlink(link) == original:
        # The digest tells this launcher from a later file of the user's at
        # the same path, also once the program behind it is gone.
        state = home / ".cache/tool-install/claude"
        with tempfile.TemporaryDirectory(dir=state) as tmp:
            digest = Path(tmp) / "sha256"
            digest.write_bytes(hashlib.sha256(body).digest())
            digest.replace(state / "launcher.sha256")
        redirect.replace(link)
PY_CLI
}

# A killed npm update can leave its old package in the exact directory npm
# needs to retire the partial install (#1490). Never glob or execute leftovers.
cage_install_claude_npm() (
  wanted="$1"
  scope="$HOME/.local/lib/node_modules/@anthropic-ai"
  install=(npm install --registry=https://registry.npmjs.org --prefix "$HOME/.local" --global "@anthropic-ai/claude-code@$wanted")
  log=$(mktemp)
  backup=''
  cleanup() {
    rm -f "$log"
    if [ -n "$backup" ] && [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
      mv "$backup/package" "$dest" && rmdir "$backup"
    fi
  }
  trap cleanup EXIT
  # npm can publish the new version and then fail. The version alone would
  # then pass the next update's check without the launcher: retry instead.
  mkdir -p "$HOME/.cache/tool-install/claude/pending"
  "${install[@]}" </dev/null 2>&1 | tee "$log" || {
    status=$?
    # Accept both npm 9 (ERR!) and newer npm (error) diagnostics.
    fields=$(sed -nE 's/^npm (ERR!|error) //p' "$log")
    dest=$(sed -n 's/^dest //p' <<< "$fields")
    if ! grep -Fxq 'code ENOTEMPTY' <<< "$fields" || ! grep -Fxq 'syscall rename' <<< "$fields" ||
       ! grep -Fxq "path $scope/claude-code" <<< "$fields" ||
       [[ "${dest%/*}" != "$scope" || ! ${dest##*/} =~ ^\.claude-code-[a-zA-Z0-9]{8}$ || -L "$dest" || ! -d "$dest" ]] ||
       ! jq -e '.name == "@anthropic-ai/claude-code"' "$dest/package.json" >/dev/null; then
      exit "$status"
    fi
    backup=$(mktemp -d "$scope/.reinstall-XXXXXXXX")
    mv "$dest" "$backup/package"
    "${install[@]}" </dev/null
  }
  # npm can install the package without running its own install step (when
  # it does not allow package scripts): bin/claude.exe is then the package's
  # placeholder, which only prints how to finish and exits 126. That step puts
  # the native program in its place; it runs here when the program does not
  # answer. A step that fails leaves the check below to report it.
  package="$scope/claude-code"
  if [ -f "$package/install.cjs" ] && [ -e "$package/bin/claude.exe" ] &&
     ! DISABLE_AUTOUPDATER=1 "$package/bin/claude.exe" --version >/dev/null 2>&1; then
    (cd "$package" && node install.cjs) </dev/null || true
  fi
  cage_configure_claude_npm_prefix
  cage_claude_manual_updates
  current="$(DISABLE_AUTOUPDATER=1 "$HOME/.local/bin/claude" --version | cage_tool_version)" || current=''
  if [ "${current#v}" != "$wanted" ]; then
    printf 'Claude Code 安装验证失败（预期 %s，实际 %s）。请重新运行 cage update-tools。\n' "$wanted" "${current:-未能读取版本}" >&2
    exit 1
  fi
  rmdir "$HOME/.cache/tool-install/claude/pending"
  if [ -n "$backup" ]; then rm -rf "$backup"; backup=''; fi
)

cage_install_tool() (
  set -euo pipefail
  if [ "$1" = claude ]; then
    mkdir -p -m 700 "$HOME/.cache/tool-install/claude"
    exec 8<"$HOME/.cache/tool-install/claude"
    flock 8
    # Keep the lock in this supervisor. Neither npm nor its descendants may
    # retain it after the synchronous install step finishes.
    (exec 8<&-; cage_install_tool_package "$@")
  else
    cage_install_tool_package "$@"
  fi
)

cage_install_tool_package() {
  local tool="$1" reinstall="${2:-}" arch current='' wanted url checksum artifact mirror=''
  arch="$(dpkg --print-architecture)"
  case "$arch" in arm64|amd64) ;; *) echo 'Cage tool packages support arm64 and amd64.' >&2; exit 1 ;; esac
  case "$tool" in
    gh)
      wanted="$CAGE_GH_VERSION"
      if command -v gh >/dev/null; then current="$(gh --version | awk '$1 == "gh" && $2 == "version" { print $3 }' | cage_tool_version)" || current=''; fi
      url="https://github.com/cli/cli/releases/download/v$wanted/gh_${wanted}_linux_${arch}.deb"
      if [ "$arch" = arm64 ]; then checksum="$CAGE_GH_ARM64_SHA256"; else checksum="$CAGE_GH_AMD64_SHA256"; fi
      artifact=gh.deb
      ;;
    code-server)
      wanted="$CAGE_CODE_SERVER_VERSION"
      if command -v code-server >/dev/null; then current="$(code-server --version | cage_tool_version)" || current=''; fi
      url="https://github.com/coder/code-server/releases/download/v$wanted/code-server_${wanted}_${arch}.deb"
      if [ "$arch" = arm64 ]; then checksum="$CAGE_CODE_SERVER_ARM64_SHA256"; else checksum="$CAGE_CODE_SERVER_AMD64_SHA256"; fi
      mirror="https://mirrors.ustc.edu.cn/github-release/coder/code-server/v$wanted/code-server_${wanted}_${arch}.deb"
      artifact=code-server.deb
      ;;
    mise)
      wanted="$CAGE_MISE_VERSION"
      if [ -x "$HOME/.local/bin/mise" ]; then current="$(MISE_DISABLE_UPDATE_WARNING=1 "$HOME/.local/bin/mise" --version | cage_tool_version)" || current=''; fi
      if [ "$arch" = arm64 ]; then checksum="$CAGE_MISE_ARM64_SHA256"; else checksum="$CAGE_MISE_AMD64_SHA256"; fi
      url="https://github.com/jdx/mise/releases/download/v$wanted/mise-v$wanted-linux-$(if [ "$arch" = arm64 ]; then echo arm64; else echo x64; fi).tar.gz"
      artifact=mise.tar.gz
      ;;
    claude)
      # A complete first-install bundle contains the two unmodified npm archives.
      # The installer removes this directory before the completed guest is cloned.
      local bundled=/var/cache/cage-offline/claude
      if [[ -d "$bundled" ]]; then
        npm install --offline --no-audit --no-fund --no-update-notifier --prefix "$HOME/.local" --global \
          "$bundled/platform.tgz" "$bundled/cli.tgz" </dev/null
        cage_configure_claude_npm_prefix
        "$HOME/.local/bin/claude" --version
        exit 0
      fi
      if [ "$arch" = amd64 ] && [ -r /proc/cpuinfo ] && ! grep -Eq '^flags[[:space:]]*:.*[[:space:]]sse4_2([[:space:]]|$)' /proc/cpuinfo; then
        echo 'Claude Code 需要 SSE4.2 指令。当前 x86_64 环境未提供该指令，请检查宿主 CPU、虚拟化平台和虚拟 CPU 配置后重启环境。' >&2
        exit 1
      fi
      # Resolve at installation/update time, then keep that exact version for
      # both the integrity-checked native cache and the npm installation.
      export npm_config_fetch_retries=3 npm_config_fetch_timeout=120000
      wanted="$(npm view --registry=https://registry.npmjs.org @anthropic-ai/claude-code@latest version --json </dev/null | jq -er 'select(type == "string") | select(test("^[0-9]+\\.[0-9]+\\.[0-9]+$"))')"
      if command -v claude >/dev/null; then current="$(DISABLE_AUTOUPDATER=1 claude --version | cage_tool_version)" || current=''; fi
      ;;
    *) echo 'Unknown Cage tool.' >&2; exit 2 ;;
  esac
  if [ -z "$reinstall" ] && [ -n "$current" ] && dpkg --compare-versions "${current#v}" ge "$wanted"; then
    # Repair existing Cage npm installs even when no package upgrade is needed.
    local claude_package="$HOME/.local/lib/node_modules/@anthropic-ai/claude-code"
    if [ "$tool" = claude ] && [ -d "$claude_package" ] &&
      [[ "$(readlink -f -- "$(command -v claude)")" == "$(cd "$claude_package" && pwd -P)/"* ]]; then
      if [ "${current#v}" = "$wanted" ] && [ -d "$HOME/.cache/tool-install/claude/pending" ]; then
        cage_install_claude_npm "$wanted"
        exit 0
      fi
      # A matching version does not show who installed this copy. Only an
      # actual npm install above sets up the launcher.
      cage_configure_claude_npm_prefix
    fi
    printf '%s already meets required version %s.\n' "$tool" "$wanted"
    exit 0
  fi
  if [ "$tool" = claude ]; then
    export npm_config_fetch_retries=3 npm_config_fetch_timeout=120000
    cage_cache_claude "$arch" "$wanted"
    if [ "${CAGE_SETUP_PROGRESS:-}" = 1 ]; then echo "Installing Claude Code..."; fi
    cage_install_claude_npm "$wanted"
    exit 0
  fi
  local cache="$HOME/.cache/tool-downloads/$checksum"
  mkdir -p "$cache"
  # First setup and maintenance can both reach this helper in a Linux guest.
  exec 9>"$cache/lock"
  flock -w 60 9
  if [ "$tool" = mise ]; then
    cage_install_mise "$wanted" "$arch" "$url" "$checksum" "$cache"
    exit $?
  fi
  cage_download_tool "$url" "$checksum" "$cache/$artifact" sha256sum "$mirror"
  if [ "${CAGE_SETUP_PROGRESS:-}" = 1 ]; then printf 'Installing %s...\n' "$tool"; fi
  if [ -n "$reinstall" ]; then
    # APT refuses to touch a half-installed package it has no archive for;
    # dpkg unpacks the verified file over it (cage_repair_tool_packages).
    sudo env DEBIAN_FRONTEND=noninteractive dpkg -i "$cache/$artifact" </dev/null
  else
    if command -v cage_prepare_debian_sources >/dev/null 2>&1; then cage_prepare_debian_sources; fi
    cage_apt_get install -y --no-install-recommends "$cache/$artifact" -o Acquire::Retries=3
  fi
}

# An update keeps the archive of the version now installed, which a repair needs,
# and removes those of the versions before it: nothing installs them again, and
# each stayed on the environment's disk for good. It follows the update of
# TOOL, removes nothing unless the installed program answers with its version,
# and never fails the update. Only what the downloads above left is removed:
# the archives in folders named by their checksum, and the copy of a Claude
# Code archive that npm cache add stored under the same checksum. A partial
# download stays, and so does everything else in npm's cache.
cage_discard_former_downloads() (
  set +e
  shopt -s nullglob
  tool="$1" downloads="$HOME/.cache/tool-downloads" removed=0 npm_cache=''
  hex='^([0-9a-f]{64}|[0-9a-f]{128})$'
  arch="$(dpkg --print-architecture)" || exit 0
  case "$tool" in
    gh) name=GH wanted="$CAGE_GH_VERSION"; files=("$downloads"/*/gh.deb) ;;
    code-server) name=CODE_SERVER wanted="$CAGE_CODE_SERVER_VERSION"; files=("$downloads"/*/code-server.deb) ;;
    mise) name=MISE wanted="$CAGE_MISE_VERSION"; files=("$downloads"/*/mise.tar.gz "$downloads"/*/*/mise.tar.gz) ;;
    claude) files=("$downloads"/*/claude-code-linux-*.tgz) ;;
    *) exit 0 ;;
  esac
  if [ "${#files[@]}" -lt 2 ]; then exit 0; fi
  case "$tool" in
    gh) current="$(gh --version | awk '$1 == "gh" && $2 == "version" { print $3 }' | cage_tool_version)" ;;
    code-server) current="$(code-server --version | cage_tool_version)" ;;
    mise) current="$(MISE_DISABLE_UPDATE_WARNING=1 "$HOME/.local/bin/mise" --version | cage_tool_version)" ;;
    claude) current="$(DISABLE_AUTOUPDATER=1 claude --version | cage_tool_version)" ;;
  esac
  current="${current#v}"
  if [ -z "$current" ]; then exit 0; fi
  # keep: the folder of the version in use.
  if [ "$tool" = claude ]; then
    keep="$(grep -lxF -- "$current" /dev/null "$downloads"/*/version | head -n 1)"
    if [ -z "$keep" ]; then
      # An archive of an earlier Cage version carries no note of its version.
      # The one in use is the newest, or close to it.
      while IFS= read -r file; do
        if [ "$(tar -xzOf "$file" package/package.json 2>/dev/null | jq -r .version)" = "$current" ]; then
          keep="${file%/*}/version"
          printf '%s\n' "$current" > "$keep"
          break
        fi
      done < <(ls -t -- "${files[@]}")
    fi
    keep="${keep%/version}"
    keep="${keep##*/}"
    npm_cache="$(npm config get cache)"
  else
    if ! dpkg --compare-versions "$current" ge "$wanted"; then exit 0; fi
    keep="CAGE_${name}_${arch^^}_SHA256"
    keep="${!keep:-}"
  fi
  if [ -z "$keep" ]; then exit 0; fi
  for file in "${files[@]}"; do
    folder="${file%/*}"
    sum="${file#"$downloads/"}"
    sum="${sum%%/*}"
    directory="$downloads/$sum"
    if [ "$sum" = "$keep" ] || ! [[ "$sum" =~ $hex && "${folder##*/}" =~ $hex ]]; then continue; fi
    if [ -L "$directory" ] || [ -L "$folder" ] || [ -L "$file" ] || [ ! -f "$file" ]; then continue; fi
    # Not while another installation holds the folder.
    exec 9>>"$directory/lock" || continue
    flock -n 9 || continue
    if [ -n "$npm_cache" ]; then
      rm -f -- "$npm_cache/_cacache/content-v2/sha512/${sum:0:2}/${sum:2:2}/${sum:4}" || continue
    fi
    rm -f -- "$file" "$directory/version" || continue
    removed=$((removed + 1))
    # The folder goes with its archive unless it holds more, such as a
    # partial download.
    if [ "$folder" != "$directory" ]; then rmdir -- "$folder" 2>/dev/null; fi
    rest=("$directory"/*)
    if [ "${rest[*]}" = "$directory/lock" ]; then rm -f -- "$directory/lock" && rmdir -- "$directory"; fi
  done
  if (( removed > 0 )); then printf 'Removed %s archives of earlier %s versions.\n' "$removed" "$tool"; fi
) </dev/null

# The same for repository packages: APT keeps every archive it downloaded. For
# each PACKAGE that is installed the archives of its earlier versions go. One
# of a later version, not installed yet, stays, and so does any file that is
# not named as APT names it.
cage_discard_former_packages() (
  set +e
  shopt -s nullglob
  removed=0
  eval "$(APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-config shell cache Dir::Cache::archives/d)"
  cache="${cache:-}"
  if [ -z "$cache" ]; then exit 0; fi
  for package in "$@"; do
    while IFS=$'\t' read -r state installed installed_arch; do
      if [ "$state" != installed ]; then continue; fi
      for file in "${cache%/}/$package"_*.deb; do
        if [ -L "$file" ] || [ ! -f "$file" ]; then continue; fi
        IFS=$'\t' read -r name version arch < <(dpkg-deb -W --showformat='${Package}\t${Version}\t${Architecture}\n' "$file" 2>/dev/null) || continue
        if [ "$name" != "$package" ] || [ "$arch" != "$installed_arch" ] || [ "${file##*/}" != "${name}_${version//:/%3a}_$arch.deb" ]; then continue; fi
        if dpkg --compare-versions "$version" lt "$installed" && sudo rm -f -- "$file"; then removed=$((removed + 1)); fi
      done
    done < <(dpkg-query -W -f='${db:Status-Status}\t${Version}\t${Architecture}\n' "$package" 2>/dev/null)
  done
  if (( removed > 0 )); then printf 'Removed %s archives of earlier package versions.\n' "$removed"; fi
) </dev/null

# A power cut or a killed environment while dpkg unpacks code-server or gh
# leaves the package half installed (dpkg status H, reinstall required).
# dpkg --configure -a cannot finish an unpack, and from then on every apt-get
# install refuses to run: APT may only reinstall the package from an archive,
# and no repository holds these .deb files. Unpack the required version's
# checksum-verified .deb over it, as the update would have. Nothing is removed
# first, so a start in between still finds what the cut-off unpack left.
# Repository packages: cage_complete_interrupted_packages.
cage_repair_tool_packages() {
  local tool state
  for tool in code-server gh; do
    state="$(dpkg-query -W -f='${db:Status-Abbrev}' "$tool" 2>/dev/null)" || continue
    case "$state" in
      ?H*|??R*) ;;
      *) continue ;;
    esac
    printf 'Reinstalling %s, which an interrupted installation left half installed.\n' "$tool"
    (set -euo pipefail; cage_install_tool_package "$tool" reinstall)
  done
}

# The same cut through a repository package's unpack leaves it half installed
# too: dpkg unpacks chromium before chromium-common, so chromium is half
# installed while chromium-common is still the old version. APT would put the
# repository's current chromium in its place, but that needs the current
# chromium-common, and an apt-get install naming chromium alone stops at
# "Unmet dependencies. Try 'apt --fix-broken install'" (exit-during-update
# check K4). Only when dpkg or APT reports such a state, let APT complete it
# the supported way, from the indexes the sources step fetched. A completion
# that would remove a package is refused before anything changes.
#
# The unfinished package may come from any source the system has, NodeSource
# among them, also where this operation reads only debian.sources
# (cage_refresh_apt_sources): the completion reads every source's indexes
# already on disk, and refreshes none.
cage_complete_interrupted_packages() {
  local plan removed config="${CAGE_APT_CONFIG:-}"
  if [ -z "$(dpkg --audit 2>/dev/null)" ] &&
    sudo env APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get check -q >/dev/null 2>&1; then
    return 0
  fi
  echo 'Completing packages an interrupted installation left unfinished.'
  if [ -n "$config" ] && grep -q '^Dir::Etc::source' "$config"; then
    config="$CAGE_APT_CONFIG.every-source"
    sed '/^Dir::Etc::sourceparts /d; /^Dir::Etc::sourcelist /d' "$CAGE_APT_CONFIG" > "$config"
  fi
  plan="$(sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${config:-/dev/null}" apt-get --simulate install --fix-broken -y --no-install-recommends </dev/null)"
  removed="$(printf '%s\n' "$plan" | awk '$1 == "Remv" { print $2 }' | paste -sd' ' -)"
  if [ -n "$removed" ]; then
    printf 'APT_FIX_REMOVES %s\n' "$removed" >&2
    return 1
  fi
  if command -v cage_prepare_debian_sources >/dev/null 2>&1; then cage_prepare_debian_sources; fi
  CAGE_APT_CONFIG="$config" cage_apt_get install --fix-broken -y --no-install-recommends --no-remove -o Acquire::Retries=3
}

# The dpkg action that takes PACKAGE off the system again should the
# installation about to start not finish: --purge for a package the system
# does not have, --remove where only the settings of a removed one are left,
# and nothing for one that is installed. One half installed counts as installed
# when dpkg has a list of its files: an update of it was cut off. A first
# installation cut off in its unpack has none.
cage_undo_action() {
  local state name="${1%%:*}" info="${DPKG_ADMINDIR:-${DPKG_ROOT:-}/var/lib/dpkg}/info"
  state="$(dpkg-query -W -f='${db:Status-Abbrev}' "$1" 2>/dev/null)" || state=""
  case "$state" in
    ''|?n*) echo --purge ;;
    ?c*) echo --remove ;;
    ?H*) if [ ! -e "$info/$name.list" ] && ! compgen -G "$info/$name:*.list" >/dev/null; then echo --purge; fi ;;
  esac
}

# Takes PACKAGE off the system with ACTION (cage_undo_action), in whatever
# state an installation that did not finish left it. dpkg has no list of the
# files it was still unpacking: they are beside their places, named .dpkg-new,
# and .dpkg-tmp is what a place held before. Folders under /opt that are empty
# then and were touched after the file SINCE go too. A dpkg that was told to
# stop keeps its lock until it has ended. Without SINCE the package is not this
# operation's own: a dpkg that held the lock may have been installing it, and
# one that is done with it leaves nothing to undo.
cage_undo_installation() {
  local package="$1" action="$2" since="${3:-}" state output attempt root="${DPKG_ROOT:-}"
  state="$(dpkg-query -W -f='${db:Status-Abbrev}' "$package" 2>/dev/null)" || return 0
  case "$state" in ''|?n*) return 0 ;; esac
  for attempt in 1 2 3 4; do
    if [ -z "$since" ] && [ -z "$(cage_undo_action "$package")" ]; then return 0; fi
    if output="$(sudo env LC_ALL=C DEBIAN_FRONTEND=noninteractive dpkg "$action" --force-remove-reinstreq "$package" </dev/null 2>&1)"; then break; fi
    if [ "$attempt" = 4 ] || [[ "$output" != *' lock was locked by '* ]]; then
      printf '%s\n' "$output" >&2
      return 1
    fi
    sleep 1
  done
  case "$state" in ?H*) ;; *) return 0 ;; esac
  # shellcheck disable=SC2016 # sh expands it
  sudo timeout -s KILL 5 find "$root/opt" "$root/usr" -xdev ! -type d \( \
    -name '*.dpkg-tmp' -exec sh -c 'for old; do mv -Tf -- "$old" "${old%.dpkg-tmp}"; done' sh {} + -o \
    -name '*.dpkg-new' -delete \) 2>/dev/null || :
  if [ -n "$since" ]; then
    sudo timeout -s KILL 5 find "$root/opt" -xdev -mindepth 1 -type d -empty -cnewer "$since" -delete 2>/dev/null || :
  fi
}

# Whether APT can put PACKAGE back from a source this operation reads: its
# version on the system or the candidate. dpkg's own record is no source.
cage_apt_has_archive() {
  local policy
  policy="$(env LC_ALL=C APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-cache policy "$1" 2>/dev/null)" || return 0
  awk '
    $1 == "Installed:" || $1 == "Candidate:" { known = 1; wanted[$2] = 1; next }
    $2 ~ /\// { if (version in wanted && $2 != "/var/lib/dpkg/status") found = 1; next }
    $1 == "***" { version = $2; next }
    { version = $1 }
    END { exit known && !found }
  ' <<<"$policy"
}

# A first installation cut off in its unpack (停止安装, a stopped environment,
# a power loss) stops every later apt-get install as well: APT insists on
# unpacking that package again and finds no archive of it where this operation
# does not read the package's own source. Nothing of the package was in use
# yet, so it goes. PACKAGE, which the caller installs from the start, goes
# wherever it can come from. One that an update left half installed stays for
# APT to complete, and code-server and gh are cage_repair_tool_packages'.
cage_remove_cut_installations() {
  local name state states
  states="$(dpkg-query -W -f='${binary:Package} ${db:Status-Abbrev}\n' 2>/dev/null)" || states=""
  while read -r name state <&3; do
    [[ "$state" == ?H* ]] || continue
    case "${name%%:*}" in code-server|gh) continue ;; esac
    if [ -z "$(cage_undo_action "$name")" ]; then continue; fi
    if [ "${name%%:*}" != "${1:-}" ] && cage_apt_has_archive "$name"; then continue; fi
    printf 'Removing %s, whose first installation was cut off.\n' "$name"
    cage_undo_installation "$name" --purge || :
  done 3<<<"$states"
}

# The source and key files APT reads: those that appear during an
# installation are the vendor's.
cage_apt_source_files() {
  sudo find /etc/apt/sources.list.d /usr/share/keyrings /etc/apt/keyrings /etc/apt/trusted.gpg.d -maxdepth 1 -type f 2>/dev/null | sort || :
}

# Removes those that are not in the list BEFORE (cage_apt_source_files). With
# REPOSITORY, where the package came from, only the sources that name it go and
# the keys these name: any other was added in a terminal meanwhile.
cage_remove_new_source_files() {
  local file added repository="${2:-}"
  added="$(comm -13 "$1" <(cage_apt_source_files))"
  if [ -n "$added" ] && [ -n "$repository" ]; then
    added="$(while IFS= read -r file; do
      if sudo grep -qsF -- "$repository" "$file" </dev/null; then
        printf '%s\n' "$file"
        sudo grep -hoF -- "$added" "$file" </dev/null || :
      fi
    done <<<"$added")"
  fi
  while IFS= read -r file; do
    if [ -n "$file" ]; then sudo rm -f -- "$file" </dev/null; fi
  done <<<"$added"
}
