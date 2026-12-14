# An environment start runs a few hundred privileged commands, most of them
# writing files, modes and folders that already are as written, at about
# 10 ms of sudo (PAM session and journal) each. During a start these forms
# are skipped when they would change nothing; every other form, and every
# one that would, runs as written:
#   sudo tee PATH                    PATH holds exactly the input already
#                                    (stdout still gets the input, as from tee)
#   sudo chmod MODE PATH             PATH already has the octal MODE
#   sudo install -d -m MODE DIR...   each DIR is a folder with MODE already
# Skipping these leaves owner, mode and content as the command would have.
# Files the operation's user cannot read and symbolic links are always
# written. The input is kept, for the comparison, in the operation's own
# folder (cage_maintenance_dir), which only its user can read; without that
# folder every command runs as written.
if [ -n "${cage_maintenance_dir:-}" ] && [ -d "$cage_maintenance_dir" ]; then
  cage_sudo_mode() {
    case "$1" in
      [0-7][0-7][0-7]|[0-7][0-7][0-7][0-7]) ;;
      *) return 1 ;;
    esac
    local want=${1#0}
    [ -n "$want" ] && [ "$(stat -c %a -- "$2" 2>/dev/null)" = "$want" ]
  }
  sudo() {
    if [ "$#" -eq 2 ] && [ "$1" = tee ] && [ "${2#-}" = "$2" ]; then
      local input="$cage_maintenance_dir/sudo-tee-$BASHPID"
      if ! cat > "$input"; then
        printf 'Could not read the input for %s; nothing was written.\n' "$2" >&2
        return 1
      fi
      if [ -f "$2" ] && [ ! -L "$2" ] && [ -r "$2" ] && cmp -s -- "$input" "$2"; then
        cat "$input"
        return
      fi
      command sudo tee "$2" < "$input"
      return
    fi
    if [ "$#" -eq 3 ] && [ "$1" = chmod ] && [ "${3#-}" = "$3" ] && [ -e "$3" ] && [ ! -L "$3" ] && cage_sudo_mode "$2" "$3"; then
      return 0
    fi
    if [ "$#" -ge 5 ] && [ "$1" = install ] && [ "$2" = -d ] && [ "$3" = -m ]; then
      local mode=$4 folder ready=1
      for folder in "${@:5}"; do
        if [ "${folder#-}" != "$folder" ] || [ ! -d "$folder" ] || [ -L "$folder" ] || ! cage_sudo_mode "$mode" "$folder"; then
          ready=
          break
        fi
      done
      if [ -n "$ready" ]; then
        return 0
      fi
    fi
    command sudo "$@"
  }
fi
