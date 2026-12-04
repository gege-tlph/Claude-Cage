package cage

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// ResourceAllocation is separate from network configuration: changing a VM's
// capacity does not change its network authorization fingerprint.
type ResourceAllocation struct {
	Automatic bool `json:"automatic"`
	MemoryGiB int  `json:"memory_gib"`
	CPUs      int  `json:"cpus"`
	DiskGiB   int  `json:"disk_gib,omitempty"`
	// Preallocate (启动时分配全部内存) takes the whole memory from the
	// computer at start and keeps it until the environment stops, instead of
	// as it is used. Only where PreallocationSupported.
	Preallocate bool `json:"preallocate,omitempty"`
}

// PreallocationSupported reports whether 启动时分配全部内存 applies here: it
// needs QEMU and the computer's free memory, which only Windows reports.
func PreallocationSupported() bool { return runtime.GOOS == "windows" }

// PreallocatedMinGiB is the least memory Preallocate takes, also for a size
// set by hand (user, 2026-12-01). Automatic memory is never below it.
const PreallocatedMinGiB = WindowsMinAutomaticGiB

const (
	DefaultDiskGiB          = 24
	MinDiskGiB              = 16
	MaxDiskCapGiB           = 512
	DiskShrinkHeadroomBytes = 4 << 30
)

func ResourceAllocationPath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "resource-limits.json")
}

// AutomaticMemoryCapGiB bounds the memory an automatically sized VM may grow
// to. The host share (half of host memory by default) stays the ceiling for a
// manually chosen allocation, so a 64 GiB host no longer starts every VM with
// a 32 GiB budget the guest rarely needs.
const AutomaticMemoryCapGiB = 8

// WindowsMinAutomaticGiB is the least memory an automatic allocation gives
// on Windows (user, 2026-12-01), also over the host share and the available
// physical memory: an 8 GiB PC reports 7 GiB, whose half is 3. It is a
// ceiling filled as the environment uses it, unless Preallocate takes it all
// at start. The commit headroom still bounds it: QEMU on Windows commits the
// whole guest memory at start (#1395).
const WindowsMinAutomaticGiB = 4

func automaticFloorGiB(goos string) int {
	if goos == "windows" {
		return WindowsMinAutomaticGiB
	}
	return 0
}

const (
	// MinGuestMemoryGiB is the smallest guest an automatic allocation starts.
	MinGuestMemoryGiB = 2
	// HostMemoryReserveBytes is left to the host and the QEMU process itself,
	// out of both available physical memory and commit headroom.
	HostMemoryReserveBytes = 1 << 30
	// hostReserveGiB is the same reserve in GiB.
	hostReserveGiB = HostMemoryReserveBytes >> 30
	// startupMemoryFloor is the minimum guest plus that reserve.
	startupMemoryFloor = MinGuestMemoryGiB<<30 + HostMemoryReserveBytes
)

// HostMemory is one instantaneous sample of what a new QEMU process on
// Windows can take: available physical memory, and the system commit
// headroom QEMU's up-front guest RAM commit is charged against. Either may
// be plenty while the other is not, and both change from moment to moment.
// The zero value means nothing was sampled: sizing falls back to the host
// share, as it did before either sample existed.
type HostMemory struct {
	Physical    uint64 // available physical bytes; 0 when not known
	Commit      uint64 // commit limit minus commit charge, when CommitKnown
	CommitKnown bool
}

// SampleHostMemory reads both observations. Off Windows both are unknown.
func SampleHostMemory() HostMemory {
	commit, known := host.WindowsCommitAvailable()
	return HostMemory{Physical: host.WindowsAvailableMemory(), Commit: commit, CommitKnown: known}
}

// budget is the smaller of the known observations; ok is false when neither
// is known.
func (m HostMemory) budget() (bytes uint64, ok bool) {
	if m.CommitKnown {
		bytes, ok = m.Commit, true
	}
	if m.Physical > 0 && (!ok || m.Physical < bytes) {
		bytes, ok = m.Physical, true
	}
	return bytes, ok
}

// guestRoom is the largest guest, in whole GiB, that b leaves room for
// after the host reserve.
func guestRoom(b uint64) int { return int((b - min(b, HostMemoryReserveBytes)) >> 30) }

// GuestGiB is the largest guest, in whole GiB, the sample leaves room for
// after the host reserve; ok is false when nothing was sampled.
func (m HostMemory) GuestGiB() (gib int, ok bool) {
	b, ok := m.budget()
	if !ok {
		return 0, false
	}
	return guestRoom(b), true
}

// floorGiB rounds down to a tenth: memory just short of a need must not read
// as it.
func floorGiB(b uint64) float64 { return math.Floor(float64(b)/(1<<30)*10) / 10 }

// Describe names both observations.
func (m HostMemory) Describe() string {
	physical, commit := "未知", "未知"
	if m.Physical > 0 {
		physical = fmt.Sprintf("%.1f GiB", floorGiB(m.Physical))
	}
	if m.CommitKnown {
		commit = fmt.Sprintf("%.1f GiB", floorGiB(m.Commit))
	}
	return fmt.Sprintf("可用物理内存 %s，系统提交余量 %s", physical, commit)
}

// StartupShortfall names the observation that leaves no room for the
// minimum guest plus the host reserve. An unknown observation never blocks.
func (m HostMemory) StartupShortfall() error {
	if m.Physical > 0 && m.Physical < startupMemoryFloor {
		return fmt.Errorf("%s（%s）", WindowsStartupMemoryLow, m.Describe())
	}
	if m.CommitKnown && m.Commit < startupMemoryFloor {
		return fmt.Errorf("%s（%s）", WindowsCommitLow, m.Describe())
	}
	return nil
}

// AutomaticMemoryGiB is the memory ceiling of an automatic allocation on a
// host whose share is shareGiB: min(share, 8 GiB, available physical
// memory less 1 GiB), at least the Windows minimum, and never over the
// commit headroom less 1 GiB, which QEMU takes all at start.
func AutomaticMemoryGiB(shareGiB int, m HostMemory) int {
	ceiling := min(shareGiB, AutomaticMemoryCapGiB)
	if m.Physical > 0 {
		ceiling = min(ceiling, max(MinGuestMemoryGiB, guestRoom(m.Physical)))
	}
	ceiling = max(ceiling, automaticFloorGiB(runtime.GOOS))
	if m.CommitKnown {
		ceiling = min(ceiling, max(MinGuestMemoryGiB, guestRoom(m.Commit)))
	}
	return ceiling
}

// QEMUGuestMemoryFailure identifies the QEMU error when guest RAM cannot be allocated.
const QEMUGuestMemoryFailure = "cannot set up guest memory"

// WindowsStartupMemoryLow and WindowsCommitLow are returned before starting
// QEMU when even the minimum guest allocation would consume the host
// reserve of available physical memory or of commit headroom.
const (
	WindowsStartupMemoryLow = "Windows 可用物理内存不足 3 GiB"
	WindowsCommitLow        = "Windows 系统提交余量不足 3 GiB"
)

// StartupMemoryNotReserved is returned before starting QEMU when Preallocate
// is on and the computer cannot give the whole memory and keep its reserve.
// Windows would otherwise move other programs' memory to the page file.
const StartupMemoryNotReserved = "无法为启动环境预留足够的内存"

// StartupMemoryNotPinned is returned when Windows refuses to keep the
// memory of a VM with Preallocate on resident at all (a missing privilege,
// no access to QEMU), whatever memory is free (ReserveProcessMemory).
const StartupMemoryNotPinned = "Windows 不允许固定环境内存"

// MemoryReservePrefix starts the message of the ha.stderr.log record that
// carries a failed reservation (MemoryReserveRecord) to the start's caller.
const MemoryReservePrefix = "memory-reserve: "

// MemoryReserveRecord is the ha.stderr.log line for a failed reservation:
// a managed hostagent logs to the profile's diagnostics, and its caller reads
// only ha.stderr.log (vm.vmStartError).
func MemoryReserveRecord(err error) string {
	b, _ := json.Marshal(struct {
		Level   string `json:"level"`
		Message string `json:"msg"`
	}{"error", MemoryReservePrefix + err.Error()})
	return string(b) + "\n"
}

// StartLimits sizes the VM about to start from a fresh sample. Only an
// automatic allocation follows the sample, or is refused by it for too
// little of either; a manual one starts as set, and warn gets a note when
// the sample looks too small for it, since QEMU may then fail to allocate
// guest memory. With Preallocate on, any start needs its whole memory and
// the reserve, of both.
func (a ResourceAllocation) StartLimits(warn io.Writer) (int, int, error) {
	m := SampleHostMemory()
	sizing := HostMemory{}
	if a.Automatic {
		if err := m.StartupShortfall(); err != nil {
			return 0, 0, err
		}
		sizing = m
	}
	memory, cpus, err := a.Limits(sizing)
	if err != nil {
		return 0, 0, err
	}
	need := uint64(memory+hostReserveGiB) << 30
	switch {
	case a.Preallocate && m.Physical > 0 && m.Physical < need:
		return 0, 0, fmt.Errorf("无法为启动环境预留足够的内存（需要 %d GiB，可用 %.1f GiB）", memory+hostReserveGiB, floorGiB(m.Physical))
	case a.Preallocate && m.CommitKnown && m.Commit < need:
		return 0, 0, fmt.Errorf("无法为启动环境预留足够的内存（需要 %d GiB，系统提交余量 %.1f GiB）", memory+hostReserveGiB, floorGiB(m.Commit))
	case !a.Automatic && !a.Preallocate && warn != nil:
		if gib, ok := m.GuestGiB(); ok && gib < memory {
			fmt.Fprintf(warn, "Note: 内存上限 %d GiB 高于当前可分配的约 %d GiB（%s）；仍按设置启动，失败时请释放内存或调低上限。\n", memory, gib, m.Describe())
		}
	}
	return memory, cpus, nil
}

func (a ResourceAllocation) Limits(m HostMemory) (memory, cpus int, err error) {
	memory, cpus = ResourceLimits()
	if a.Automatic {
		memory = AutomaticMemoryGiB(memory, m)
		if a.Preallocate && PreallocationSupported() {
			// Low commit headroom does not lower what Preallocate takes:
			// StartLimits refuses the start instead.
			memory = max(memory, PreallocatedMinGiB)
		}
		return memory, cpus, nil
	}
	if a.MemoryGiB < 2 || a.MemoryGiB > memory || a.CPUs < 1 {
		return 0, 0, fmt.Errorf("内存上限须为 2–%d GiB，CPU 须为 1–%d 个逻辑核心", memory, cpus)
	}
	if a.Preallocate && PreallocationSupported() && a.MemoryGiB < PreallocatedMinGiB {
		return 0, 0, fmt.Errorf("打开「启动时分配全部内存」时，内存上限须为 %d–%d GiB", PreallocatedMinGiB, memory)
	}
	// A value saved before this host's ceiling was lowered still starts the
	// environment, at the ceiling.
	return a.MemoryGiB, min(a.CPUs, cpus), nil
}

func LoadResourceAllocation(configPath string) (ResourceAllocation, error) {
	a := ResourceAllocation{Automatic: true}
	b, err := os.ReadFile(ResourceAllocationPath(configPath))
	if errors.Is(err, os.ErrNotExist) {
		return a, nil
	}
	if err != nil {
		return a, err
	}
	if err = json.Unmarshal(b, &a); err != nil {
		return a, err
	}
	return a, nil
}

func ConfiguredResourceLimits(configPath string) (int, int, error) {
	a, err := LoadResourceAllocation(configPath)
	if err != nil {
		return 0, 0, err
	}
	return a.Limits(SampleHostMemory())
}

// DiskBounds returns the safe [minGiB, maxGiB] range for manual disk sizing.
// minGiB accounts for observed guest usage plus headroom so a shrink never
// starves the guest filesystem; maxGiB is bounded by the host volume capacity.
func DiskBounds(storageDir string, currentDiskBytes, guestUsedBytes uint64) (minGiB, maxGiB int) {
	minGiB = MinDiskGiB
	if guestUsedBytes > 0 {
		need := int((guestUsedBytes + DiskShrinkHeadroomBytes + (1 << 30) - 1) >> 30)
		if need > minGiB {
			minGiB = need
		}
	}
	maxGiB = 256
	if total, err := DiskVolumeTotalBytes(storageDir); err == nil && total > 0 {
		volGiB := int(total >> 30)
		maxGiB = min(MaxDiskCapGiB, max(64, volGiB))
	}
	currentGiB := int((currentDiskBytes + (1 << 30) - 1) >> 30)
	if currentGiB > maxGiB {
		maxGiB = currentGiB
	}
	if minGiB > maxGiB {
		maxGiB = minGiB
	}
	return minGiB, maxGiB
}

// DiskLimit resolves the effective disk ceiling in GiB for this allocation.
func (a ResourceAllocation) DiskLimit(storageDir string, currentDiskBytes, guestUsedBytes uint64) (int, error) {
	minGiB, maxGiB := DiskBounds(storageDir, currentDiskBytes, guestUsedBytes)
	currentGiB := int((currentDiskBytes + (1 << 30) - 1) >> 30)
	if a.Automatic || a.DiskGiB == 0 {
		if currentGiB > 0 {
			return currentGiB, nil
		}
		return DefaultDiskGiB, nil
	}
	// Shrinking is not offered: see DiskShrinkUnavailable. A smaller saved
	// value keeps the disk as it is, so the environment still starts and the
	// other limits can still be changed however full the disk is.
	if currentGiB > 0 && a.DiskGiB <= currentGiB {
		return currentGiB, nil
	}
	if a.DiskGiB < minGiB || a.DiskGiB > maxGiB {
		return 0, fmt.Errorf("硬盘上限须为 %d–%d GiB", minGiB, maxGiB)
	}
	return a.DiskGiB, nil
}

// DiskShrinkUnavailable is the answer to a request for a smaller disk. The
// offline shrink cannot complete on the supported guest (its early-boot
// mount needs a filesystem type, and each boot grows the root partition
// back), and its rollback could replace the disk of a running machine.
var DiskShrinkUnavailable = errors.New("暂不支持缩小硬盘：当前版本只能扩大硬盘上限，已有数据和硬盘大小保持不变")

// ConfiguredDiskLimit returns the configured disk ceiling for new environment
// setup (defaulting to DefaultDiskGiB when automatic or unset).
func ConfiguredDiskLimit(configPath string) (int, error) {
	a, err := LoadResourceAllocation(configPath)
	if err != nil {
		return 0, err
	}
	return a.DiskLimit(filepath.Dir(configPath), 0, 0)
}

// SpillDiskName is the file of an instance's swap disk (Lima's
// spillDiskName): a storage move leaves it behind.
const SpillDiskName = "memory-spill.qcow2"

// SpillDiskSize is the swap disk a VM with guestMemory gets for one start
// (driver.SpillDiskSize): half its memory, at most 8 GiB, while the disk of
// instanceDir keeps that and 4 GiB more free; otherwise none (0). The guest
// uses it only once zram is full; it is gone when the VM stops.
func SpillDiskSize(instanceDir string, guestMemory uint64) uint64 {
	size := min(guestMemory/2, 8<<30) &^ (1<<20 - 1)
	free, ok := host.FreeGiB(instanceDir)
	if !ok || size == 0 || uint64(free)<<30 < size+4<<30 {
		return 0
	}
	return size
}
