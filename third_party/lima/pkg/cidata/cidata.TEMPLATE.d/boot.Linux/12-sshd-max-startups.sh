#!/bin/sh

# SPDX-FileCopyrightText: Copyright The Lima Authors
# SPDX-License-Identifier: Apache-2.0

# The host opens many short SSH sessions at once when an instance starts
# (port forwards, file sharing, plugins and readiness checks). With the
# default MaxStartups 10:30:100, sshd randomly drops new connections once ten
# are unauthenticated, and the host sees "exit status 255".
#
# Health checks and reconnects can also reach sshd and be cancelled before
# userauth when the guest is slow to answer. OpenSSH 9.8 and later then add
# their noauth penalty and can refuse that source, the host, for minutes.
# Only that penalty is turned off. Crash, authentication-failure,
# invalid-user, grace and refuse penalties stay at sshd's defaults;
# "PerSourcePenalties no" is not used, because it would disable those too.
# An sshd without the keyword keeps MaxStartups alone.

set -eux

# With VZ the host connects over VSOCK, where systemd accepts the connections
# and starts an sshd for each. It takes 50 within 30 seconds and lets the
# others wait, and refuses more than 64 at a time, which the host sees as
# "exit status 255". Every shared project folder keeps one open. Both limits
# are raised for this boot, unless an administrator changed them. A guest that
# is reached over TCP does not have the unit.
unit=/run/systemd/generator/sshd-vsock.socket
dir=/run/systemd/system/sshd-vsock.socket.d
if [ -f "$unit" ] && [ ! -e "$dir/00-connection-limits.conf" ] && command -v systemctl >/dev/null 2>&1 &&
	status=$(systemctl show sshd-vsock.socket -p FragmentPath,PollLimitBurst,MaxConnections) &&
	echo "$status" | grep -Fxq "FragmentPath=$unit"; then
	limits=$(
		if echo "$status" | grep -Fxq PollLimitBurst=50; then echo PollLimitBurst=256; fi
		if echo "$status" | grep -Fxq MaxConnections=64; then echo MaxConnections=128; fi
	)
	if [ -n "$limits" ]; then
		mkdir -p "$dir"
		printf '[Socket]\n%s\n' "$limits" >"$dir/00-connection-limits.conf"
		systemctl daemon-reload
	fi
fi

[ -d /etc/ssh/sshd_config.d ] || exit 0

conf=/etc/ssh/sshd_config.d/10-max-startups.conf
base="MaxStartups 64:30:128"
want="$base"
sshd_bin=""
if command -v sshd >/dev/null 2>&1; then
	sshd_bin=$(command -v sshd)
elif [ -x /usr/sbin/sshd ]; then
	sshd_bin=/usr/sbin/sshd
fi
if [ -n "$sshd_bin" ] && "$sshd_bin" -T 2>/dev/null | grep -q '^persourcepenalties '; then
	want="$base
PerSourcePenalties noauth:0"
fi
if [ "$(cat "$conf" 2>/dev/null)" = "$want" ]; then
	exit 0
fi
echo "$want" >"$conf"

if [ -f /sbin/openrc-run ]; then
	if [ -f /etc/init.d/ssh ]; then
		rc-service --ifstarted ssh reload
	elif [ -f /etc/init.d/sshd ]; then
		rc-service --ifstarted sshd reload
	fi
elif command -v systemctl >/dev/null 2>&1; then
	if systemctl -q is-active ssh; then
		systemctl reload ssh
	elif systemctl -q is-active sshd; then
		systemctl reload sshd
	fi
fi
