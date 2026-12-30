# shellcheck shell=bash
# One lock wait of cage_apt_lock_wait seconds per provisioning script,
# including optional packages, spent only by actual waiting: a call may wait
# for what is left, and the seconds it waited come off. A call late in a long
# script still waits as long when no call before it had to. The budget is a
# shell variable: a call in a subshell spends from its own copy.
#
# APT's own wait for dpkg's lock (DPkg::Lock::Timeout) does not say how long it
# waited, and update takes a separate, non-waiting lists lock. So each call
# asks for the locks without waiting, and retries every second while another
# process holds the dpkg or the lists lock. Retry only an actual holder, never
# a permission or download failure. The lock is never removed and the holder
# is never stopped. A call that gives up on a held lock reports how long the
# script waited in all (APT_LOCK_WAIT) before its failure marker.
#
# An update keeps APT's default error mode: one source that cannot be reached
# does not fail it, and a package that is really missing still fails at the
# install. A caller that wants every index fetched passes
# -o APT::Update::Error-Mode=any after the command.
#
# Where the script defines cage_apt_fetch (guest.go), an installation's
# archives come through it first, over several connections, and APT finds them
# in its cache. Not for a caller that reads APT's own progress
# (APT::Status-Fd): it would see none meanwhile.
cage_apt_get() {
  local status errors archives='' options lock waited=0 since=-1 report=0 held=''
  : "${cage_apt_lock_left:=$cage_apt_lock_wait}" "${cage_apt_lock_waited:=0}"
  if [[ $1 == install && "$*" != *APT::Status-Fd* ]] && declare -F cage_apt_fetch >/dev/null; then
    cage_apt_fetch "$@" || return
  fi
  while :; do
    if (( since >= 0 )); then waited=$((SECONDS - since)); fi
    options=(-o DPkg::Lock::Timeout=0)
    if [[ $1 == update ]]; then
      # Run under the lists lock. Leave lock files and nonempty indexes alone.
      options+=(-o 'APT::Update::Pre-Invoke::=find /var/lib/apt/lists -maxdepth 1 -type f -name "*_Packages*" -empty -delete')
    fi
    # The configuration goes to apt-get alone, and in no variable: a package's
    # own scripts run below it, and Google Chrome's has a variable named
    # APT_CONFIG that it does not expect to be exported.
    if errors=$(sudo env -u APT_CONFIG LC_ALL=C DEBIAN_FRONTEND=noninteractive \
        apt-get -c "${CAGE_APT_CONFIG:-/dev/null}" "${options[@]}" "$@" </dev/null 2>&1 >&3); then
      status=0
    else
      status=$?
    fi
    held=''
    if (( status == 100 )); then
      for lock in /var/lib/dpkg/lock-frontend /var/lib/dpkg/lock /var/lib/apt/lists/lock; do
        if [[ $errors == *"E: Could not get lock $lock. It is held by process "* ||
              $errors == *"E: Could not get lock $lock - open (11: Resource temporarily unavailable)"* ]]; then
          held=1
          break
        fi
      done
    fi
    if [[ -n $held ]]; then
      if (( since < 0 )); then since=$SECONDS; fi
      if (( waited < cage_apt_lock_left )); then
        # At the first refusal, then every half minute. APT's own output
        # follows once the lock is free.
        if (( waited >= report )); then
          printf 'Waiting for another package manager to release the APT lock (%ss of %ss)...\n' "$waited" "$cage_apt_lock_left"
          report=$((waited + 30))
        fi
        sleep 1
        continue
      fi
    fi
    if [[ -n $errors ]]; then printf '%s\n' "$errors" >&2; fi
    break
  done
  cage_apt_lock_waited=$((cage_apt_lock_waited + waited))
  cage_apt_lock_left=$((waited < cage_apt_lock_left ? cage_apt_lock_left - waited : 0))
  if (( status == 0 )); then
    if [[ $1 == install ]] && declare -F cage_apt_fetch_tidy >/dev/null; then cage_apt_fetch_tidy; fi
    return 0
  fi
  if [[ -n $held ]]; then
    printf 'APT_LOCK_WAIT seconds=%s\n' "$cage_apt_lock_waited" >&2
  fi
  if [[ $1 == install ]]; then
    eval "$(APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-config shell archives Dir::Cache::archives/d 2>/dev/null || :)"
    if [[ -n $archives ]]; then
      # APT's own partial files, and those of cage_apt_fetch.
      sudo find "${archives%/}/partial" "${archives%/}-parts" -type f \( -name '*.deb' -o -path '*-parts/*' \) -exec wc -c {} \; 2>/dev/null |
        awk '{ total += $1 } END { if (total > 0) printf "APT_PARTIAL bytes=%.0f\n", total }' >&2 || :
    fi
  fi
  printf 'APT_FAILED exit=%s command=apt-get %s\n' "$status" "$*" >&2
  return "$status"
} 3>&1
