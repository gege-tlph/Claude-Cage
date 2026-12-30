# The direct display's parts. GPU 加速 and the software display both give a
# start a virtio-gpu device (PCI 1af4:1050; the software display its 2D
# variant), and the desktops show on its outputs with: the generic kernel
# (the cloud kernel has no driver for the device) as the default boot entry,
# sway, seatd and Xwayland, the account that owns the outputs and the service
# that hands them out (gpu-display). The base environment is built with them
# where the host offers the direct display (GPU_DISPLAY_INSTALL=1,
# Config.SetupScript), so an environment made from it has them from its
# first start. A start with the device installs what is missing: an
# environment made by an earlier version gets them there once, under the
# cloud kernel, and asks its start for one more boot, with the generic kernel
# (CAGE_GPU_DISPLAY restart; not in the base build). A missing part never
# stops the start: the desktops keep Xtigervnc. Without the device and the
# request nothing is installed, and what is there stays. At a start, a run
# that has something to install names its steps for the start's job
# (CAGE_STEP lines: packages, boot kernel, service) and says when it is
# through; a run that finds everything in place names none, also when it
# only tries the browser's optional compositor (gpu_display_compositor), which
# is not one of the display's parts and never fails the setup. The base build
# names no steps: its install has its own progress, read from the
# "Installing the GPU display packages" line (setup_progress.go). Once the
# generic kernel runs, the cloud kernel it replaced goes (gpu_display_cleanup).
gpu_display_wanted=${GPU_DISPLAY_INSTALL:-}
for gpu_display_path in /sys/bus/pci/devices/*; do
  if [ "$(cat "$gpu_display_path/vendor" 2>/dev/null)" = 0x1af4 ] && [ "$(cat "$gpu_display_path/device" 2>/dev/null)" = 0x1050 ]; then
    gpu_display_wanted=1
  fi
done
gpu_display_steps=
gpu_display_restart=
gpu_display_step() { [ -n "${GPU_DISPLAY_INSTALL:-}" ] || echo "CAGE_STEP $1"; }
# xcompmgr, the compositor of the browser's Xwayland (display-density.mjs
# starts it when the file is there). Optional: every run that finds it
# missing tries it once, from APT's cache first, then from the Debian sources
# with short network timeouts. A failure says which step failed with its exit
# code and changes nothing else: the display goes on, the browser runs
# without a compositor, and the next start tries again.
gpu_display_compositor() {
  local status=0 step=
  local fetch='-o Acquire::Retries=0 -o Acquire::http::Timeout=15 -o Acquire::https::Timeout=15'
  echo 'Installing the browser compositor: xcompmgr'
  # shellcheck disable=SC2086 # $fetch is a list of options
  sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get $fetch install -y --no-install-recommends --no-remove xcompmgr </dev/null && return 0
  if command -v cage_prepare_debian_sources >/dev/null 2>&1; then
    cage_prepare_debian_sources || { status=$?; step='choosing the Debian sources'; }
  fi
  if [ "$status" = 0 ]; then
    # shellcheck disable=SC2086
    sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get $fetch \
      -o 'APT::Update::Pre-Invoke::=find /var/lib/apt/lists -maxdepth 1 -type f -name "*_Packages*" -empty -delete' \
      -o APT::Update::Error-Mode=any update </dev/null || { status=$?; step='apt-get update'; }
  fi
  if [ "$status" = 0 ]; then
    # shellcheck disable=SC2086
    sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get $fetch install -y --no-install-recommends --no-remove xcompmgr </dev/null && return 0
    status=$?
    step='apt-get install'
  fi
  echo "xcompmgr not installed: $step failed (exit $status); the GPU display stays as it is, the browser runs without a compositor, the next start tries again." >&2
  return 0
}
gpu_display_install() {
  set -- install -y --no-install-recommends --no-remove -o APT::Get::Upgrade-By-Source-Package=false "$@"
  if command -v cage_apt_fetch >/dev/null 2>&1; then cage_apt_fetch "$@" || return; fi
  sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get "$@" </dev/null || return
  if command -v cage_apt_fetch_tidy >/dev/null 2>&1; then cage_apt_fetch_tidy; fi
}
# The full package's archives of what is missing, copied before the start by the
# host (internal/workbench/display_packages.go) with the signed indexes they
# come from: installed from there without a download. When that fails, the
# archives go to APT's cache, where the online installation below takes those
# its own indexes still name. The copy goes either way.
gpu_display_local() {
  local root=/var/cache/display-packages status=0
  [ -e "$root/ready" ] || return 1
  echo 'Installing them from the full package.'
  sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="$root/apt.conf" apt-get install -y --no-install-recommends --no-remove "$@" xcompmgr </dev/null || status=$?
  if [ "$status" != 0 ]; then
    echo "The full package's display packages were not installed (exit $status); they are downloaded instead." >&2
    sudo find "$root/apt/archives" -maxdepth 1 -type f -name '*.deb' -exec mv -f -t /var/cache/apt/archives/ {} + || true
  fi
  sudo rm -rf "$root"
  return "$status"
}
# Both display installations keep APT from upgrading other packages of the
# same sources along (APT::Get::Upgrade-By-Source-Package): with
# linux-image-amd64 it would fetch the newest cloud kernel too, 35 MB that no
# start boots and gpu_display_cleanup removes. The full package leaves it out
# in the same way (display-packages.sh, cage-offline-data's collect.sh).
gpu_display_setup() {
  local packages='linux-image-amd64 sway swaybg seatd xwayland libgl1-mesa-dri libegl-mesa0' missing='' package
  [ "$(dpkg --print-architecture)" = amd64 ] || return 0
  # Boot the newest generic kernel while one is installed. Sourced by
  # update-grub after /etc/default/grub, also when a kernel update runs it,
  # under set -e: nothing here may fail.
  sudo install -d -m 0755 /etc/default/grub.d || return 1
  sudo tee /etc/default/grub.d/90-gpu-display.cfg.new >/dev/null <<'GRUB_DEFAULTS' || return 1
gpu_display_kernel=$(ls /boot/vmlinuz-*-amd64 2>/dev/null | grep -v -e '-cloud-amd64$' | sed 's|^/boot/vmlinuz-||' | sort -V | tail -n 1) || true
gpu_display_root=$(grub-probe --target=fs_uuid / 2>/dev/null) || true
if [ -n "$gpu_display_kernel" ] && [ -n "$gpu_display_root" ]; then
  if [ "${GRUB_DISABLE_SUBMENU:-}" = y ] || [ "${GRUB_DISABLE_SUBMENU:-}" = true ]; then
    GRUB_DEFAULT="gnulinux-$gpu_display_kernel-advanced-$gpu_display_root"
  else
    GRUB_DEFAULT="gnulinux-advanced-$gpu_display_root>gnulinux-$gpu_display_kernel-advanced-$gpu_display_root"
  fi
fi
unset gpu_display_kernel gpu_display_root
GRUB_DEFAULTS
  local grub_changed=0
  if ! cmp -s /etc/default/grub.d/90-gpu-display.cfg.new /etc/default/grub.d/90-gpu-display.cfg; then
    sudo mv -f /etc/default/grub.d/90-gpu-display.cfg.new /etc/default/grub.d/90-gpu-display.cfg || return 1
    grub_changed=1
  else
    sudo rm -f /etc/default/grub.d/90-gpu-display.cfg.new
  fi
  for package in $packages; do
    dpkg-query -W -f='${Status}' "$package" 2>/dev/null | grep -qx 'install ok installed' || missing="$missing $package"
  done
  if [ -n "$missing" ]; then
    gpu_display_steps=1
    gpu_display_step gpu-packages
    echo "Installing the GPU display packages:$missing"
    # The base build of a full package has its archives in APT's cache: try
    # without fetching the indexes first.
    # shellcheck disable=SC2086 # $missing is a list of packages
    if ! gpu_display_local $missing && ! gpu_display_install $missing; then
      if command -v cage_prepare_debian_sources >/dev/null 2>&1; then cage_prepare_debian_sources || return 1; fi
      sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get \
        -o 'APT::Update::Pre-Invoke::=find /var/lib/apt/lists -maxdepth 1 -type f -name "*_Packages*" -empty -delete' \
        -o APT::Update::Error-Mode=any update </dev/null || return 1
      # shellcheck disable=SC2086
      gpu_display_install $missing || return 1
    fi
    grub_changed=1
  fi
  dpkg-query -W -f='${Status}' xcompmgr 2>/dev/null | grep -qx 'install ok installed' || gpu_display_compositor
  if [ "$grub_changed" = 1 ]; then
    gpu_display_steps=1
    gpu_display_step gpu-kernel
    sudo update-grub || return 1
  fi
  if [ "$gpu_display_steps" = 1 ]; then gpu_display_step gpu-service; fi
  getent group gpu-desktops >/dev/null || sudo groupadd --system gpu-desktops || return 1
  if ! id -u gpu-display >/dev/null 2>&1; then
    sudo useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin --groups video,render gpu-display || return 1
  fi
  sudo usermod -a -G gpu-desktops cage || return 1
  sudo usermod -a -G gpu-desktops cage-browser || return 1
  # The service runs its own seatd for the outputs' account.
  if systemctl is-enabled --quiet seatd.service 2>/dev/null || systemctl is-active --quiet seatd.service; then
    sudo systemctl disable --no-reload --now seatd.service >/dev/null 2>&1 || true
    guest_units_changed=1
  fi
  sudo tee /etc/systemd/system/gpu-display.service.new >/dev/null <<'UNIT' || return 1
[Unit]
Description=GPU display outputs
Wants=systemd-udev-settle.service
After=systemd-udev-settle.service
# Started at boot, but the boot does not wait for the outputs (2 to 3 s): a
# target waits for what it wants unless that is ordered after it, and the last
# boot stage, after which the host may connect, waits for this target. What
# uses the outputs is ordered after this service instead.
After=multi-user.target
ConditionPathExistsGlob=/dev/dri/card*
[Service]
Type=notify
NotifyAccess=main
ExecStart=/usr/local/libexec/gpu-display serve
# No virtio-gpu outputs: nothing to restart for.
RestartPreventExitStatus=3
Restart=on-failure
RestartSec=2
# The outputs' programs end with it at once; a stop that hangs must not
# hold a shutdown for systemd's 90 s.
TimeoutStopSec=10
LogNamespace=services
[Install]
WantedBy=multi-user.target
UNIT
  if ! cmp -s /etc/systemd/system/gpu-display.service.new /etc/systemd/system/gpu-display.service; then
    sudo mv -f /etc/systemd/system/gpu-display.service.new /etc/systemd/system/gpu-display.service || return 1
    guest_units_changed=1
  else
    sudo rm -f /etc/systemd/system/gpu-display.service.new
  fi
  if ! systemctl is-enabled --quiet gpu-display.service 2>/dev/null; then
    sudo systemctl enable --no-reload gpu-display.service >/dev/null 2>&1 || return 1
    guest_units_changed=1
  fi
  guest_units_load || return 1
  if ls /sys/class/drm/card*-Virtual-* >/dev/null 2>&1; then
    sudo systemctl start gpu-display.service || return 1
  else
    echo 'GPU display installed; it starts with the generic kernel after the environment restarts.'
    if [ "$gpu_display_steps" = 1 ] && [ -z "${GPU_DISPLAY_INSTALL:-}" ]; then gpu_display_restart=1; fi
  fi
}
# The cloud kernel the generic one replaced: removed once the generic kernel
# runs (never the running kernel), and only when APT would remove nothing
# else with it. A removal that does not happen leaves it as a second boot
# entry; the start goes on.
gpu_display_cleanup() {
  local cloud others
  [ "$(dpkg --print-architecture)" = amd64 ] || return 0
  case "$(uname -r)" in *-cloud-amd64) return 0 ;; esac
  dpkg-query -W -f='${Status}' linux-image-amd64 2>/dev/null | grep -qx 'install ok installed' || return 0
  cloud=$(dpkg-query -W -f='${Package}\t${Status}\n' 'linux-image-*cloud-amd64' 2>/dev/null | awk -F '\t' '$2 == "install ok installed" { printf "%s ", $1 }') || true
  [ -n "$cloud" ] || return 0
  others=$(sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get -s purge $cloud </dev/null |
    awk -v keep=" $cloud" '/^(Purg|Remv) / && index(keep, " " $2 " ") == 0 { printf " %s", $2 }') || {
    echo 'The former cloud kernel stays: APT could not say what removing it would take.' >&2
    return 0
  }
  if [ -n "$others" ]; then
    echo "The former cloud kernel stays: removing it would also remove$others." >&2
    return 0
  fi
  echo "Removing the former cloud kernel: $cloud"
  sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get purge -y $cloud </dev/null ||
    echo "The former cloud kernel stays: removing $cloud failed." >&2
}
if [ "$gpu_display_wanted" = 1 ]; then
  gpu_display_setup || echo 'GPU display setup failed; the desktops keep their VNC display.' >&2
  if [ "$gpu_display_steps" = 1 ]; then gpu_display_step gpu-done; fi
  if [ "$gpu_display_restart" = 1 ]; then echo 'CAGE_GPU_DISPLAY restart'; fi
  # The outputs' service as this boot has it, for the status bar: without it
  # every desktop has the VNC display.
  if [ -z "${GPU_DISPLAY_INSTALL:-}" ]; then
    case $(systemctl is-active gpu-display.service 2>/dev/null) in
      active|activating|reloading) echo 'CAGE_GPU_DISPLAY on' ;;
      *) echo 'CAGE_GPU_DISPLAY off' ;;
    esac
  fi
  gpu_display_cleanup
fi
unset gpu_display_wanted gpu_display_path gpu_display_steps gpu_display_restart
unset -f gpu_display_setup gpu_display_install gpu_display_compositor gpu_display_cleanup gpu_display_step
