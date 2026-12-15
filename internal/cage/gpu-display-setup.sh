# GPU display. While it is on, the host gives a start a virtio-gpu device
# (PCI 1af4:1050), and asks for the parts below ahead of that start with
# GPU_DISPLAY_INSTALL=1. The software display gives a start the device's 2D
# variant, which has the same PCI ID and needs the same parts. The guest
# then gets what its desktops need to show on the device's outputs: the generic kernel (the cloud kernel has no
# driver for it) as the default boot entry, sway, seatd and Xwayland, the
# account that owns the outputs and the service that hands them out
# (gpu-display). A missing part never stops the start: the desktops keep
# Xtigervnc. Without the device and the request nothing is installed, and
# what is there stays. A run that has something to install names its steps
# for the job that started it (CAGE_STEP lines: packages, boot kernel,
# service) and says when it is through; a run that finds everything in place
# names none.
gpu_display_wanted=${GPU_DISPLAY_INSTALL:-}
for gpu_display_path in /sys/bus/pci/devices/*; do
  if [ "$(cat "$gpu_display_path/vendor" 2>/dev/null)" = 0x1af4 ] && [ "$(cat "$gpu_display_path/device" 2>/dev/null)" = 0x1050 ]; then
    gpu_display_wanted=1
  fi
done
gpu_display_steps=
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
    echo 'CAGE_STEP gpu-packages'
    echo "Installing the GPU display packages:$missing"
    # The full package's archives are in APT's cache: try without fetching
    # the indexes first.
    if ! sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get install -y --no-install-recommends --no-remove $packages </dev/null; then
      if command -v cage_prepare_debian_sources >/dev/null 2>&1; then cage_prepare_debian_sources || return 1; fi
      sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get \
        -o 'APT::Update::Pre-Invoke::=find /var/lib/apt/lists -maxdepth 1 -type f -name "*_Packages*" -empty -delete' \
        -o APT::Update::Error-Mode=any update </dev/null || return 1
      sudo env DEBIAN_FRONTEND=noninteractive APT_CONFIG="${CAGE_APT_CONFIG:-/dev/null}" apt-get install -y --no-install-recommends --no-remove $packages </dev/null || return 1
    fi
    grub_changed=1
  fi
  if [ "$grub_changed" = 1 ]; then
    gpu_display_steps=1
    echo 'CAGE_STEP gpu-kernel'
    sudo update-grub || return 1
  fi
  if [ "$gpu_display_steps" = 1 ]; then echo 'CAGE_STEP gpu-service'; fi
  getent group gpu-desktops >/dev/null || sudo groupadd --system gpu-desktops || return 1
  if ! id -u gpu-display >/dev/null 2>&1; then
    sudo useradd --system --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin --groups video,render gpu-display || return 1
  fi
  sudo usermod -a -G gpu-desktops cage || return 1
  sudo usermod -a -G gpu-desktops cage-browser || return 1
  # The service runs its own seatd for the outputs' account.
  if systemctl list-unit-files seatd.service >/dev/null 2>&1; then sudo systemctl disable --now seatd.service >/dev/null 2>&1 || true; fi
  sudo tee /etc/systemd/system/gpu-display.service.new >/dev/null <<'UNIT' || return 1
[Unit]
Description=GPU display outputs
Wants=systemd-udev-settle.service
After=systemd-udev-settle.service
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
    sudo systemctl daemon-reload || return 1
  else
    sudo rm -f /etc/systemd/system/gpu-display.service.new
  fi
  systemctl is-enabled --quiet gpu-display.service 2>/dev/null || sudo systemctl enable gpu-display.service >/dev/null 2>&1 || return 1
  if ls /sys/class/drm/card*-Virtual-* >/dev/null 2>&1; then
    sudo systemctl start gpu-display.service || return 1
  else
    echo 'GPU display installed; it starts with the generic kernel after the environment restarts.'
  fi
}
if [ "$gpu_display_wanted" = 1 ]; then
  gpu_display_setup || echo 'GPU display setup failed; the desktops keep their VNC display.' >&2
  if [ "$gpu_display_steps" = 1 ]; then echo 'CAGE_STEP gpu-done'; fi
fi
unset gpu_display_wanted gpu_display_path gpu_display_steps
unset -f gpu_display_setup
