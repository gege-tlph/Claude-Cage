# Loading systemd's configuration again takes about 0.2 s, and most sections of
# a start have units of their own. They write them with guest_unit, which
# leaves a unit that already is as written, and ask with guest_units_load,
# which does nothing while no unit changed. A section that removes, links,
# enables or disables one (systemctl --no-reload) sets guest_units_changed.
#
# Where it is not known that systemd has loaded the units as they are on disk,
# the first guest_units_load loads them: in the base build, for a grown disk,
# and in a start after one that did not finish (markGuestStart).
guest_units_changed=${guest_units_changed-1}
guest_unit() {
  local text
  text=$(cat) || return 1
  if [ ! -L "$1" ] && printf '%s\n' "$text" | cmp -s - "$1"; then return 0; fi
  guest_units_changed=1
  printf '%s\n' "$text" | sudo tee "$1" >/dev/null
}
guest_units_load() {
  [ -n "$guest_units_changed" ] || return 0
  sudo systemctl daemon-reload || return 1
  guest_units_changed=
}
