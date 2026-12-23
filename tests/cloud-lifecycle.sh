#!/usr/bin/env bash
#
# Checks of deploy/cloud/lifecycle.sh, the script SSH deployment runs on the
# server: its install action over a deployment that did not finish. Everything
# it calls on the host (systemctl, curl, Docker, the cage server) is a stub;
# the host requirements (preflight) are left out. Run by TestCloudLifecycle
# (setup_script_test.go), or alone:
#
#   tests/cloud-lifecycle.sh

set -uo pipefail

SELF_DIR="$(CDPATH= cd -- "$(dirname "${BASH_SOURCE[0]:-$0}")/.." >/dev/null && pwd)"
LIFECYCLE="${LIFECYCLE:-$SELF_DIR/deploy/cloud/lifecycle.sh}"

FAIL=0
PASSED=0
pass() { PASSED=$((PASSED + 1)); printf '  ok   %s\n' "$1"; }
fail() { FAIL=$((FAIL + 1)); printf '  FAIL %s\n' "$1"; }
check() {
  if [ "$2" = "$3" ]; then pass "$1"
  else fail "$1"; printf '         expected: %s\n         actual:   %s\n' "$3" "$2"; fi
}
section() { printf '\n%s\n' "$1"; }

SB="$(mktemp -d)"
SB="$(CDPATH= cd -P -- "$SB" >/dev/null && pwd)"
trap 'rm -rf "$SB"' EXIT

SCRIPT="$(sed 's/^  preflight; vacant$/  vacant/' "$LIFECYCLE")"
[ "$SCRIPT" != "$(cat "$LIFECYCLE")" ] || { echo 'preflight was not left out'; exit 1; }

STUBS="$SB/stubs"
mkdir "$STUBS"
stub() { { echo '#!/usr/bin/env bash'; cat; } > "$STUBS/$1"; chmod +x "$STUBS/$1"; }
stub flock <<<'exit 0'
stub df <<<'printf "head\nx 1 1 99999999 1%% /\n"'
stub systemctl <<'E'
echo "$*" >> "$SYSTEMCTL_LOG"
if [ "${FAIL_AT:-}" = start ] && [ "$2" = start ]; then exit 1; fi
if [ "${FAIL_AT:-}" = enable ] && [ "$2" = enable ]; then exit 1; fi
exit 0
E
# Serves the engine's archives; image speed probes get nothing.
stub curl <<'E'
[ "${FAIL_AT:-}" != download ] || exit 7
out='' headers='' url=''
while [ $# -gt 0 ]; do
  case "$1" in -o) out=$2; shift ;; -D) headers=$2; shift ;; http*) url=$1 ;; esac
  shift
done
[ -f "$ARCHIVES/${url##*/}" ] || exit 22
[ -z "$headers" ] || : > "$headers"
cp "$ARCHIVES/${url##*/}" "$out"
E

ENGINE="$SB/engine"
mkdir "$ENGINE" "$SB/archives"
ARCHIVES="$SB/archives"

# make_kit VERSION: a deployment kit whose files all name their version.
make_kit() {
  local v=$1 kit="$SB/kit-$1" file sum
  mkdir -p "$kit/deploy/cloud" "$ENGINE/docker-$v"
  cat > "$ENGINE/docker-$v/docker" <<E
#!/usr/bin/env bash
# engine $v
case "\$1 \$2" in
  'info ') ;;
  'info --format') echo '["name=rootless"] systemd 2' ;;
  'image inspect') echo sha256:base ;;
esac
exit 0
E
  chmod +x "$ENGINE/docker-$v/docker"
  file="docker-$v.tgz"
  (cd "$ENGINE" && tar -czf "$ARCHIVES/$file" "docker-$v")
  sum=$(sha256sum "$ARCHIVES/$file" | cut -d' ' -f1)
  printf '%s %s https://example.invalid/%s\n' "$sum" "$file" "$file" > "$kit/engine-downloads"
  cat > "$kit/cage" <<E
#!/usr/bin/env bash
# server $v
case "\$1" in
  init) echo '{}' > "\$CLAUDE_CAGE_CONFIG" ;;
  container-configure)
    new=\$(cat) file=\$(dirname "\$CLAUDE_CAGE_CONFIG")/container.json
    # The server keeps the configuration a container was created with.
    if [ -e "\$file" ]; then [ "\$(cat "\$file")" = "\$new" ]; else printf '%s' "\$new" > "\$file"; fi ;;
  setup) echo "container by $v" >> "\$SETUP_LOG" ;;
esac
E
  echo "core $v" > "$kit/mihomo"
  gzip "$kit/cage" "$kit/mihomo"
  echo 'ARG BASE_IMAGE=debian@sha256:'"$(printf 'a%.0s' {1..64})" > "$kit/deploy/cloud/Dockerfile.guest"
  # Every build makes another image.
  cat > "$kit/deploy/cloud/build-guest.sh" <<'E'
[ "${FAIL_AT:-}" != build ] || exit 1
date +%s%N$$ | sha256sum | sed 's/^\([0-9a-f]*\).*/sha256:\1/' > "$CAGE_IMAGE_ID_OUTPUT"
E
  for file in cage-container-engine.service cage-server.service; do
    { cat "$SELF_DIR/deploy/cloud/$file"; echo "# template $v"; } > "$kit/$file"
  done
  tar -cf "$SB/$v.tar" -C "$kit" .
  sha256sum "$SB/$v.tar" | cut -d' ' -f1 > "$SB/$v.sha256"
}

# deploy HOME VERSION [CONFIG]: the desktop's 部署并连接. Prints the exit status.
deploy() {
  local home=$1 v=$2 config=${3:-$1/.claude-cage/config.json} status=0
  mkdir -p "$home"
  env HOME="$home" XDG_CONFIG_HOME="$home/.config" PATH="$STUBS:$PATH" ARCHIVES="$ARCHIVES" \
    SYSTEMCTL_LOG="$home/systemctl.log" SETUP_LOG="$home/setup.log" FAIL_AT="${FAIL_AT:-}" \
    bash -c "$SCRIPT" cage-cloud install cage "$config" "$(cat "$SB/$v.sha256")" \
    < "$SB/$v.tar" > "$home/out.log" 2>&1 || status=$?
  echo "$status"
}

# versions HOME: whose files the deployment consists of.
versions() {
  local cloud="$1/.claude-cage/cloud-host" units="$1/.config/systemd/user" file
  for file in "$cloud/bin/cage" "$cloud/bin/mihomo" "$cloud/engine/tools/docker" "$units"/cage-cloud-*.service; do
    grep -Eo '(server|core|engine|template) [ab]$' "$file" | tr '\n' ' '
  done
  [ "$(cat "$cloud/kit-id")" = "$(cat "$SB/a.sha256")" ] && printf 'kit a' || printf 'kit b'
}

make_kit a
make_kit b

section 'a first deployment'
check 'finishes' "$(deploy "$SB/first" a)" 0
check 'with its own files' "$(versions "$SB/first")" 'server a core a engine a template a template a kit a'
check 'and is ready' "$(ls "$SB/first/.claude-cage/cloud-host/ready" 2>/dev/null | wc -l | tr -d ' ')" 1

section 'another version over a deployment that did not finish'
for stop in download:74 start:70 build:76 enable:73; do
  home="$SB/${stop%:*}"
  check "stopped at ${stop%:*}" "$(FAIL_AT=${stop%:*} deploy "$home" a)" "${stop#*:}"
  image=$(cat "$home/.claude-cage/cloud-host/image-id" 2>/dev/null)
  : > "$home/systemctl.log"
  check '  the same version goes on, stopped again' "$(FAIL_AT=${stop%:*} deploy "$home" a)" "${stop#*:}"
  if grep -q ' stop ' "$home/systemctl.log"; then fail '  without stopping its services'; else pass '  without stopping its services'; fi
  check '  the next version finishes it' "$(deploy "$home" b)" 0
  check '  with its own files alone' "$(versions "$home")" 'server b core b engine b template b template b kit b'
  if [ -n "$image" ]; then check '  on the image built before' "$(cat "$home/.claude-cage/cloud-host/image-id")" "$image"; fi
done
unit=$(basename "$(ls "$SB/enable/.config/systemd/user"/cage-cloud-????????????????.service)")
check 'its services stopped first' "$(grep -c "^--user stop ${unit%.service}" "$SB/enable/systemctl.log")" 2

section 'interrupted while it takes over'
home="$SB/twice"
FAIL_AT=enable deploy "$home" a > /dev/null
check 'stopped before the units are written' "$(FAIL_AT=download deploy "$home" b)" 74
check 'the old units are still there' "$(cat "$home/.config/systemd/user"/cage-cloud-*.service | grep -c 'template a')" 2
check 'a retry finishes' "$(deploy "$home" b)" 0
check 'with its own files alone' "$(versions "$home")" 'server b core b engine b template b template b kit b'

section 'what is not this unfinished deployment stays'
check 'a finished one is left as it is' "$(deploy "$SB/first" b)" 0
check '  with its files' "$(versions "$SB/first")" 'server a core a engine a template a template a kit a'
home="$SB/other"
FAIL_AT=build deploy "$home" a > /dev/null
echo "$home/elsewhere/config.json" > "$home/.claude-cage/cloud-host/owner"
check 'another configuration is refused' "$(deploy "$home" b)" 65
check '  with its files' "$(versions "$home")" 'server a core a engine a template a template a kit a'
home="$SB/unit"
FAIL_AT=enable deploy "$home" a > /dev/null
unit=$(ls "$home/.config/systemd/user"/cage-cloud-????????????????.service)
printf '[Service]\nExecStart=/usr/bin/other\n' > "$unit"
: > "$home/systemctl.log"
check "someone else's service of that name is refused" "$(deploy "$home" b)" 65
check '  and stays' "$(tail -n 1 "$unit")" 'ExecStart=/usr/bin/other'
if grep -q ' stop ' "$home/systemctl.log"; then fail '  and keeps running'; else pass '  and keeps running'; fi

printf '\n%d passed, %d failed\n' "$PASSED" "$FAIL"
[ "$FAIL" -eq 0 ]
