# apt_latest SOURCE PACKAGE prints the candidate version of PACKAGE in the
# APT source file SOURCE, read into lists under $temporary, so the system's
# package lists and their lock are left alone. Shared by the update checks
# (linux-app-check.sh, claude-desktop-check.sh); they set $temporary and stop
# with their own marker on a failure (stop_with).
apt_latest() {
  local source=$1 package=$2 latest
  mkdir -p "$temporary/lists/partial" "$temporary/cache/archives/partial"
  local options=(-o "Dir::Etc::sourcelist=$source" -o "Dir::Etc::sourceparts=$temporary/none" -o "Dir::State::Lists=$temporary/lists"
    -o "Dir::Cache=$temporary/cache" -o APT::Sandbox::User=root)
  printf '正在查询最新版本…\n'
  if ! sudo env APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get -q "${options[@]}" update </dev/null; then
    stop_with desktop-app-check-apt
  fi
  latest=$(env APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-cache "${options[@]}" policy "$package" | awk '$1 == "Candidate:" { print $2 }')
  [[ -n $latest && $latest != "(none)" ]] || stop_with desktop-app-check-missing
  printf '%s\n' "$latest"
}
