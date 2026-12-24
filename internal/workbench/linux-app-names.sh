# Google's package takes the names Chromium goes by where Chrome is missing
# (agent-vm.setup.sh) and takes them along when it goes: tools that look for
# Chrome find Chromium again. For linux-app-install.sh, whose installation did
# not finish, and linux-app-remove.sh.
restore_chromium_names() {
  local alias
  [[ -x /usr/bin/chromium ]] || return 0
  sudo mkdir -p /opt/google/chrome
  for alias in /usr/bin/google-chrome /usr/bin/google-chrome-stable /opt/google/chrome/chrome; do
    [[ -e $alias ]] || sudo ln -sfn /usr/bin/chromium "$alias"
  done
}
