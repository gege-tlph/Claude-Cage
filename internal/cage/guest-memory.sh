# Compressed memory: a zram swap device holds pages the guest does not use,
# compressed. It takes RAM only as used; its size (half the memory, at most
# 8 GiB) bounds what it holds before compression. Settings follow how the VM
# was started, which the balloon shows at each boot (free-page reporting):
#   automatic memory: the host takes back what the guest frees. zstd packs
#     most; memory-trim moves cold memory out while nothing waits for memory,
#     so the computer gets it back.
#   all memory taken at start (启动时分配全部内存): the memory is the VM's
#     anyway. zram only keeps a burst from running out; lz4 brings pages back
#     fastest, and nothing is moved out early.
# Takes effect at the next start of the VM.
# Containers share the host kernel. Their memory and swap limits belong to
# the container cgroup; never load host modules or create swap devices here.
if ! systemd-detect-virt --container --quiet; then
sudo tee /usr/local/libexec/memory-mode >/dev/null <<'SCRIPT'
#!/bin/sh
# Prints "returned" when the host takes freed guest memory back (virtio
# balloon feature 5, free-page reporting), else "kept".
for features in /sys/bus/virtio/drivers/virtio_balloon/virtio*/features; do
  [ -r "$features" ] || continue
  read -r bits < "$features"
  case "$bits" in ?????1*) echo returned; exit 0 ;; esac
done
echo kept
SCRIPT
sudo chmod 0755 /usr/local/libexec/memory-mode
sudo tee /usr/local/libexec/memory-reserve >/dev/null <<'SCRIPT'
#!/bin/sh
set -eu
mode=$(/usr/local/libexec/memory-mode)
# Swapping to RAM costs far less than to disk. Where the host takes memory
# back, prefer it to dropping file cache (kernels before 5.8 accept at most
# 100); where the memory is kept anyway, weigh both alike. Read one page at
# a time either way.
if [ "$mode" = returned ]; then
  echo 180 > /proc/sys/vm/swappiness 2>/dev/null || echo 100 > /proc/sys/vm/swappiness || true
else
  echo 100 > /proc/sys/vm/swappiness || true
fi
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
# zstd packs browser and editor memory tighter; lz4 unpacks it faster.
# The algorithm must be set before the size.
algorithm=lz4
if [ "$mode" = returned ]; then algorithm=zstd; fi
if grep -qw "$algorithm" "/sys/block/zram$number/comp_algorithm"; then
  echo "$algorithm" > "/sys/block/zram$number/comp_algorithm"
fi
size=$(awk '/^MemTotal:/ { n=int($2*1024/2); if(n>8589934592)n=8589934592; printf "%.0f",n }' /proc/meminfo)
echo "$size" > "/sys/block/zram$number/disksize"
mkswap "$device" >/dev/null
swapon -p 100 "$device"
printf '%s\n' "$device" > /run/memory-reserve-device
trap - EXIT
# Like the Windows page file: a swap file on the disk, used only once zram is
# full (lower priority), so a large burst slows down instead of a program
# being ended for want of memory. Half the memory, at most 8 GiB (Windows
# sizes its page file near the memory), and only while the disk keeps twice
# that and 4 GiB more free.
file=/var/swap/memory
want=$(awk '/^MemTotal:/ { n=int($2*1024/2); if(n>8589934592)n=8589934592; printf "%.0f",n }' /proc/meminfo)
have=0
if [ -f "$file" ]; then have=$(stat -c %s "$file"); fi
avail=$(df -B1 --output=avail / | tail -n 1)
if [ "$have" -ne "$want" ] && [ "$avail" -gt $((have + want * 2 + 4294967296)) ]; then
  rm -f "$file"
  mkdir -p /var/swap
  chmod 0700 /var/swap
  if fallocate -l "$want" "$file" 2>/dev/null || dd if=/dev/zero of="$file" bs=1M count=$((want >> 20)) status=none; then
    chmod 0600 "$file"
    mkswap "$file" >/dev/null
    have=$want
  else
    rm -f "$file"
    have=0
  fi
fi
if [ "$have" -gt 0 ] && ! grep -q "^$file " /proc/swaps; then
  swapon -p 10 "$file" || true
fi
SCRIPT
sudo chmod 0755 /usr/local/libexec/memory-reserve
sudo tee /usr/local/libexec/memory-trim >/dev/null <<'SCRIPT'
#!/bin/sh
# Where the host takes freed memory back, move cold memory out a little at a
# time (0.5% of the memory, at most 128 MiB, every 30 s): anonymous pages to
# zram, file cache dropped. It stops for 2 minutes whenever anything waited
# for memory in the last 10 s (PSI over 0.10%), as a returning page would
# make it; it leaves the guest at least 1.5 GiB, and stops while zram is
# three quarters full. Only shell builtins run in the loop.
[ "$(/usr/local/libexec/memory-mode)" = returned ] || exit 0
[ -w /sys/fs/cgroup/memory.reclaim ] && [ -r /proc/pressure/memory ] || exit 0
pause=0
while sleep 30; do
  if [ "$pause" -gt 0 ]; then pause=$((pause - 1)); continue; fi
  read -r kind avg10 rest < /proc/pressure/memory
  avg10=${avg10#avg10=}
  whole=${avg10%.*}
  hundredths=${avg10#*.}
  hundredths=${hundredths#0}
  if [ $((whole * 100 + ${hundredths:-0})) -gt 10 ]; then pause=4; continue; fi
  total=0 free=0
  while read -r key value unit; do
    case "$key" in
      MemTotal:) total=$value ;;
      MemFree:) free=$value ;;
    esac
  done < /proc/meminfo
  [ $((total - free)) -gt 1572864 ] || continue
  # Never toward the disk swap file: only while zram is under 3/4 full.
  read -r device < /run/memory-reserve-device || continue
  device=${device#/dev/}
  read -r size < "/sys/block/$device/disksize" || continue
  read -r stored rest < "/sys/block/$device/mm_stat" || continue
  [ $((stored * 4)) -lt $((size * 3)) ] || continue
  step=$((total / 200))
  [ "$step" -le 131072 ] || step=131072
  echo "${step}K" > /sys/fs/cgroup/memory.reclaim 2>/dev/null || true
done
SCRIPT
sudo chmod 0755 /usr/local/libexec/memory-trim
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
sudo tee /etc/systemd/system/memory-trim.service >/dev/null <<'UNIT'
[Unit]
Description=Return cold memory
After=memory-reserve.service
Requires=memory-reserve.service
[Service]
ExecStart=/usr/local/libexec/memory-trim
Restart=on-failure
RestartSec=60
Nice=19
[Install]
WantedBy=multi-user.target
UNIT
sudo systemctl daemon-reload
sudo systemctl enable memory-reserve.service memory-trim.service >/dev/null
if ! sudo systemctl start memory-reserve.service; then
  printf 'Compressed memory reserve unavailable; automatic host memory management remains enabled.\n' >&2
fi
sudo systemctl start memory-trim.service || true
fi
