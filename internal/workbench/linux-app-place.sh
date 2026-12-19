# place_release ROOT ARCHIVE VERSION PROGRAM, for linux-app-install.sh: puts
# an archive release of one plugin desktop application in ROOT
# (/opt/desktop-apps/<id>) and turns ROOT/current to it. PROGRAM is the
# command's program, relative to the release; the one the release has
# (app_program release, app-program.sh in internal/cage) is left in placed_program.
#
# A release lives in releases/<version>. One put in place again while that
# folder is in use goes beside it, in releases/<version>@r (@ is never in a
# version, linux-app-resolve.sh), and back the next time. It is unpacked and
# checked under names of its own first: until current turns, in one rename,
# the release in use and current stay as they are, also when this stops
# halfway. A release without a program stops with desktop-app-program-missing
# (programs: how many its folder has; kept: 1 when a release stays in use)
# and changes nothing.
place_release() {
  local root=$1 archive=$2 version=$3 program=$4
  local current slot staging incoming source old same= found kept=0
  local -a entries
  current=$(sudo readlink "$root/current" 2>/dev/null || :)
  if [[ $current == "releases/$version" || $current == "releases/$version@r" ]]; then
    same=1
  fi
  slot=$version
  if [[ $current == "releases/$slot" ]]; then
    slot="$version@r"
  fi
  sudo install -d -m 0755 "$root" "$root/releases"
  # What an interrupted run left goes first.
  staging="$root/releases/.staging"
  incoming="$root/releases/.incoming"
  sudo rm -rf -- "$staging" "$incoming"
  sudo install -d -m 0755 "$staging"
  sudo tar -xf "$archive" -C "$staging" --no-same-owner
  # A release whose files sit in one folder is used from inside it, so the
  # command does not depend on the folder's name for each processor.
  source=$staging
  mapfile -t entries < <(sudo find "$staging" -mindepth 1 -maxdepth 1 -printf '%f\n')
  if (( ${#entries[@]} == 1 )) && sudo test -d "$staging/${entries[0]}" && ! sudo test -L "$staging/${entries[0]}"; then
    source="$staging/${entries[0]}"
  fi
  sudo mv -T -- "$source" "$incoming"
  sudo rm -rf -- "$staging"
  sudo chown -R root:root "$incoming"
  sudo chmod -R u+rwX,go+rX,go-w "$incoming"
  # Chromium-based applications need their sandbox helper set up as root.
  sudo find "$incoming" -maxdepth 3 -type f -name chrome-sandbox -exec chmod 4755 {} +
  if ! found=$(app_program release "$incoming" "$program"); then
    sudo rm -rf -- "$incoming"
    if [[ -n $current ]] && sudo test -d "$root/$current"; then
      kept=1
    fi
    stop_with "desktop-app-program-missing programs=${found:-0} kept=$kept"
  fi
  # shellcheck disable=SC2034 # read by linux-app-install.sh
  placed_program=$found
  # Checked: the release takes its folder, never the one in use, and
  # current turns to it in one rename.
  sudo rm -rf -- "${root:?}/releases/$slot"
  sudo mv -T -- "$incoming" "$root/releases/$slot"
  sudo ln -sfn "releases/$slot" "$root/current.new"
  sudo mv -Tf -- "$root/current.new" "$root/current"
  # Keep the release before this one, of another version, to return to;
  # remove the rest, the copy just put in place again among them.
  for old in $(sudo find "$root/releases" -mindepth 1 -maxdepth 1 -printf '%f\n'); do
    [[ $old == "$slot" ]] && continue
    [[ -z $same && "releases/$old" == "$current" ]] && continue
    sudo rm -rf -- "${root:?}/releases/$old"
  done
}
