# Compressed memory: pages the guest has not touched for a while move to a
# zram swap device, compressed, so they take a third or less of their RAM and
# free-page reporting returns the rest to the host. The device takes RAM only
# as used; its size (half the memory, at most 8 GiB) bounds what it holds
# before compression. Takes effect at the next start of the VM.
# Containers share the host kernel. Their memory and swap limits belong to
# the container cgroup; never load host modules or create swap devices here.
if ! systemd-detect-virt --container --quiet; then
sudo tee /usr/local/libexec/memory-reserve >/dev/null <<'SCRIPT'
#!/bin/sh
set -eu
# Swapping to RAM costs far less than to disk: prefer it to dropping file
# cache (kernels before 5.8 accept at most 100), and read one page at a time.
echo 180 > /proc/sys/vm/swappiness 2>/dev/null || echo 100 > /proc/sys/vm/swappiness || true
echo 0 > /proc/sys/vm/page-cluster || true
# Multi-generational LRU picks the pages to swap out by age more accurately.
if [ -w /sys/kernel/mm/lru_gen/enabled ]; then echo y > /sys/kernel/mm/lru_gen/enabled || true; fi
if [ -f /run/memory-reserve-device ]; then
  device=$(cat /run/memory-reserve-device)
  if grep -q "^$device " /proc/swaps; then exit 0; fi
fi
modprobe zram
number=$(cat /sys/class/zram-control/hot_add)
device=/dev/zram$number
cleanup() { echo "$number" > /sys/class/zram-control/hot_remove; }
trap cleanup EXIT
# zstd compresses about 3:1 on browser and editor memory, lzo-rle about 2:1.
# The algorithm must be set before the size.
if grep -qw zstd "/sys/block/zram$number/comp_algorithm"; then
  echo zstd > "/sys/block/zram$number/comp_algorithm"
fi
size=$(awk '/^MemTotal:/ { n=int($2*1024/2); if(n>8589934592)n=8589934592; printf "%.0f",n }' /proc/meminfo)
echo "$size" > "/sys/block/zram$number/disksize"
mkswap "$device" >/dev/null
swapon -p 100 "$device"
printf '%s\n' "$device" > /run/memory-reserve-device
trap - EXIT
SCRIPT
sudo chmod 0755 /usr/local/libexec/memory-reserve
sudo tee /etc/systemd/system/memory-reserve.service >/dev/null <<'UNIT'
[Unit]
Description=Compressed memory
After=systemd-modules-load.service
Before=browser-session.service code-editor.service
[Service]
Type=oneshot
RemainAfterExit=yes
ExecStart=/usr/local/libexec/memory-reserve
[Install]
WantedBy=multi-user.target
UNIT
sudo systemctl daemon-reload
sudo systemctl enable memory-reserve.service >/dev/null
if ! sudo systemctl start memory-reserve.service; then
  printf 'Compressed memory reserve unavailable; automatic host memory management remains enabled.\n' >&2
fi
fi
