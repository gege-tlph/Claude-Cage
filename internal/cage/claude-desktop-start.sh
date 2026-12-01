#!/usr/bin/env bash
set -euo pipefail
if systemctl is-active --quiet desktop-session.service; then
  test -f /run/desktop-session/keyring-ready || { echo '请先保存并关闭现有 Claude Desktop，再使用 Cage 账户重新打开。' >&2; exit 1; }
  exit 0
fi
if systemctl is-failed --quiet desktop-session.service; then
  sudo systemctl reset-failed desktop-session.service
fi
# Only this script delivers the key. If it ends before the app is running,
# stop the start it requested so no session is left waiting for a key; the
# next open then begins from a clean unit. A killed script is covered by the
# unit's own TimeoutStartSec.
started=
trap 'if [ -z "$started" ]; then sudo systemctl stop desktop-session.service >/dev/null 2>&1 || :; fi' EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
sudo systemctl start --no-block desktop-session.service
# The display alone may take 10 s on a slow guest. Wait for the channel as long
# as the unit itself may start (TimeoutStartSec in the unit), not a shorter limit.
deadline=$((SECONDS + 45))
until [ -p /run/desktop-session/unlock ]; do
  if systemctl is-failed --quiet desktop-session.service; then
    echo '图形会话未能启动。' >&2; exit 1
  fi
  if [ "$SECONDS" -ge "$deadline" ]; then
    echo '等待凭据解锁通道超时。' >&2; exit 1
  fi
  sleep .1
done
# The internal random key comes exclusively from SSH stdin, never argv or disk.
timeout 10 sh -c 'cat > /run/desktop-session/unlock'
for i in $(seq 1 300); do
  if systemctl is-active --quiet desktop-session.service; then started=1; exit 0; fi
  if systemctl is-failed --quiet desktop-session.service; then
    echo 'Claude Desktop 未能启动或密钥环未能解锁；已有登录数据保持不变。' >&2; exit 1
  fi
  sleep .1
done
echo 'Claude Desktop 启动超时。' >&2
exit 1
