# Compressed memory: a zram swap device holds pages the guest does not use,
# compressed. It takes RAM only as used; its size (half the memory, at most
# 8 GiB) bounds what it holds before compression. Settings follow how the VM
# was started, which the balloon shows at each boot (free-page reporting):
#   automatic memory: the host takes back what the guest frees. zstd packs
#     most; memory-trim moves cold memory out while nothing waits for memory,
#     so the computer gets it back.
#   a Mac (Virtualization.framework): macOS keeps what the guest frees, with
#     its old contents, and compresses it or writes it to disk like memory in
#     use. memory-trim has the kernel fill freed memory with zeros instead,
#     which compress to almost nothing. The rest is as for the next one.
#   all memory taken at start (启动时分配全部内存): the memory is the VM's
#     anyway. zram only keeps a burst from running out; lz4 brings pages back
#     fastest, and nothing is moved out early.
# Beyond zram, like the Windows page file, the host gives each start a swap
# disk (serial memory-spill, driver.SpillDiskSize): a burst larger than both
# slows down instead of a program being ended. The host makes it empty at
# each start and removes it when the VM stops: what it grew to while running
# stays taken on the host's disk until then, and its freed blocks are reused.
# Takes effect at the next start of the VM.
# Containers share the host kernel. Their memory and swap limits belong to
# the container cgroup; never load host modules or create swap devices here.
if ! systemd-detect-virt --container --quiet; then
sudo tee /usr/local/libexec/memory-mode >/dev/null <<'SCRIPT'
#!/bin/sh
# Prints "returned" when the host takes freed guest memory back (virtio
# balloon feature 5, free-page reporting), "compressed" on a Mac that does
# not, else "kept". udev may not have loaded the balloon driver yet this early
# in the boot: loading it binds the device before modprobe returns.
modprobe -q virtio_balloon 2>/dev/null || true
for features in /sys/bus/virtio/drivers/virtio_balloon/virtio*/features; do
  [ -r "$features" ] || continue
  read -r bits < "$features"
  case "$bits" in ?????1*) echo returned; exit 0 ;; esac
done
if [ "$(systemd-detect-virt --vm 2>/dev/null)" = apple ]; then echo compressed; exit 0; fi
echo kept
SCRIPT
sudo chmod 0755 /usr/local/libexec/memory-mode
sudo tee /usr/local/libexec/memory-reserve >/dev/null <<'SCRIPT'
#!/bin/sh
set -eu
# Decided once per boot; memory-trim reads the same answer.
mode=$(/usr/local/libexec/memory-mode)
printf '%s\n' "$mode" > /run/memory-mode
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
# The host's swap disk, after zram (lower priority). Pages read back are
# discarded, so the disk reuses their blocks instead of growing.
for serial in /sys/block/*/serial; do
  [ -r "$serial" ] || continue
  # The file has no newline at its end: read then fails, having read it.
  name=
  read -r name < "$serial" || true
  [ "$name" = memory-spill ] || continue
  spill=/dev/${serial#/sys/block/}
  spill=${spill%/serial}
  if ! grep -q "^$spill " /proc/swaps; then
    mkswap "$spill" >/dev/null && swapon -p 10 --discard "$spill" || true
  fi
done
SCRIPT
sudo chmod 0755 /usr/local/libexec/memory-reserve
sudo tee /usr/local/libexec/memory-clear >/dev/null <<'SCRIPT'
#!/usr/bin/python3 -I
# memory-clear <MiB>: takes that much free memory, which the kernel hands out
# filled with zeros, and gives it straight back. Pages of 4 KiB come from what
# was freed last; huge ones would come from memory the guest never used, which
# the host has not had to provide yet. If memory runs out meanwhile, this is
# the program the kernel ends, and its memory is free again at once.
import mmap
import sys

MADV_POPULATE_WRITE = 23  # Linux 5.14; not in Python's mmap module

with open('/proc/self/oom_score_adj', 'w') as f:
    f.write('1000')
size = int(sys.argv[1]) << 20
with mmap.mmap(-1, size, mmap.MAP_PRIVATE | mmap.MAP_ANONYMOUS) as memory:
    memory.madvise(mmap.MADV_NOHUGEPAGE)
    try:
        memory.madvise(MADV_POPULATE_WRITE)
    except OSError:
        memory[::4096] = bytes(size // 4096)
SCRIPT
sudo chmod 0755 /usr/local/libexec/memory-clear
sudo tee /usr/local/libexec/memory-trim >/dev/null <<'SCRIPT'
#!/bin/sh
# Where the host takes freed memory back, move cold memory out a little at a
# time (0.5% of the memory, at most 128 MiB, every 30 s): anonymous pages to
# zram, file cache dropped. It does not ask whether the host is short of
# memory: idle memory goes back either way, at the cost of reading it back
# later. It stops for 2 minutes whenever anything waited for memory in the
# last 10 s (PSI over 0.10%), as a returning page would make it; it leaves
# the guest at least 1.5 GiB, and stops while zram is three quarters full, so
# it never pushes pages to the swap disk. Besides sleep, the loop runs only
# shell builtins.
#
# On a Mac, clear freed memory instead. What was used at most since the last
# time, less what is used now, is free memory with old contents. Memory use is
# read every 2 s, or the peak of a program that runs for a few seconds would
# be missed. Once at least 256 MiB stayed free for 30 s, and nothing waits for
# memory, memory-clear fills what stayed free with zeros in one go. Memory the
# guest never used is left alone, and an eighth of the memory (at least
# 512 MiB) stays free. So is what the host takes with the balloon when it is
# short of memory: that counts as used until it is back, but the host has it
# already, and clearing it would take it from the host again.
read -r mode < /run/memory-mode || exit 0
if [ "$mode" = compressed ]; then
  [ -r /proc/pressure/memory ] || exit 0
  page=$(($(getconf PAGESIZE) / 1024))
  # Pages the balloon took and gave back, since boot.
  read_balloon() {
    taken=0 back=0
    while read -r key value; do
      case "$key" in
        balloon_inflate) taken=$value ;;
        balloon_deflate) back=$value; break ;;
      esac
    done < /proc/vmstat
  }
  read_balloon
  peak=0 low=0 reads=0 seen=$back
  while sleep 2; do
    total=0 free=0
    while read -r key value unit; do
      case "$key" in
        MemTotal:) total=$value ;;
        MemFree:) free=$value; break ;;
      esac
    done < /proc/meminfo
    used=$((total - free))
    [ "$used" -le "$peak" ] || peak=$used
    idle=$((peak - used))
    if [ "$idle" -lt 262144 ]; then reads=0; continue; fi
    # The least that stayed free since the first of these reads.
    if [ "$reads" -eq 0 ] || [ "$idle" -lt "$low" ]; then low=$idle; fi
    reads=$((reads + 1))
    [ "$reads" -gt 15 ] || continue
    read_balloon
    [ "$taken" -le "$back" ] || continue
    if [ "$back" -gt "$seen" ]; then
      size=$(((back - seen) * page))
      [ "$size" -le "$idle" ] || size=$idle
      peak=$((peak - size)) reads=0 seen=$back
      continue
    fi
    spare=$((total / 8))
    [ "$spare" -ge 524288 ] || spare=524288
    spare=$((free - spare))
    size=$low
    [ "$size" -le "$spare" ] || size=$spare
    [ "$size" -ge 262144 ] || continue
    read -r kind avg10 rest < /proc/pressure/memory
    case "$avg10" in avg10=0.0[0-9]|avg10=0.10) ;; *) continue ;; esac
    reads=0
    /usr/local/libexec/memory-clear $((size / 1024)) || continue
    peak=$((peak - size))
  done
  exit 0
fi
[ "$mode" = returned ] || exit 0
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
guest_unit /etc/systemd/system/memory-reserve.service <<'UNIT'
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
guest_unit /etc/systemd/system/memory-trim.service <<'UNIT'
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
if [ -n "$guest_units_changed" ] || ! systemctl is-enabled --quiet memory-reserve.service 2>/dev/null || ! systemctl is-enabled --quiet memory-trim.service 2>/dev/null; then
  sudo systemctl enable --no-reload memory-reserve.service memory-trim.service >/dev/null
  guest_units_changed=1
fi
guest_units_load
if ! sudo systemctl start memory-reserve.service; then
  printf 'Compressed memory reserve unavailable; automatic host memory management remains enabled.\n' >&2
fi
sudo systemctl start memory-trim.service || true
# Both swap devices are made anew at each boot, so a resume device that
# update-initramfs picked from one of them (RESUME=auto) never appears again,
# and the initramfs waits about 30 s for it at every boot. The guest is never
# hibernated: stopping the environment shuts it down and the host removes
# the swap disk, so there is no image to resume. The initramfs is told to
# look for none, once; a resume setting already in place is left as it is.
if [ -d /etc/initramfs-tools ] && [ ! -e /etc/initramfs-tools/conf.d/resume ]; then
  sudo install -d -m 0755 /etc/initramfs-tools/conf.d
  printf 'RESUME=none\n' | sudo tee /etc/initramfs-tools/conf.d/resume >/dev/null
  printf 'Rebuilding the boot image without a resume device...\n'
  if ! sudo update-initramfs -u -k all >/dev/null; then
    # Tried again at the next start; this start goes on.
    sudo rm -f /etc/initramfs-tools/conf.d/resume
    printf 'The boot image could not be rebuilt; the next start tries again.\n' >&2
  fi
fi
fi
