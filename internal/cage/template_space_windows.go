package cage

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/Lee-xeo/Claude-Cage/internal/vmname"
)

// TemplateCompression: whether this system can keep the template compressed.
const TemplateCompression = true

// winioctl.h; answers how Windows keeps a file compressed, or that it does not.
const fsctlGetExternalBacking = 0x90310

// Tests replace these.
var (
	templateOnBattery = onBattery
	templateFree      = freeBytes
)

// CompressTemplate has Windows keep the disk of the base template in state
// compressed, as compact.exe does for programs: every reader still gets the
// same bytes, its size and dates stay, and a copy of it is an ordinary file.
// The template is only read, which is what this suits: opening the file for
// writing would expand it again. It returns the space the disk took before
// and takes now, or 0 when there is nothing to do: no finished template, one
// already compressed, or a volume that is not NTFS.
//
// XPRESS16K, not LZX: Windows compresses in system threads that no process
// priority holds back. On a 6 GB template LZX took about 15 times the
// processor time to save another 6% of the file.
//
// It cannot be stopped half way: Windows finishes the file even when
// compact.exe is ended. Until then the disk can be read and deleted, but the
// folders above it cannot be renamed.
func CompressTemplate(state string) (before, after int64, err error) {
	disk := filepath.Join(state, "lima", vmname.Template, "disk")
	info, err := os.Lstat(disk)
	if err != nil || !info.Mode().IsRegular() {
		return 0, 0, nil
	}
	lock, err := lockTemplate(state)
	if err != nil {
		return 0, 0, err
	}
	if lock == nil {
		return 0, 0, ErrTemplateLater
	}
	defer lock.Close()
	// Written last by a setup: without it the template is not finished.
	if _, err := os.Stat(filepath.Join(state, ".agent-vm-base-version")); err != nil {
		return 0, 0, nil
	}
	if todo, err := compressible(disk); err != nil || !todo {
		return 0, 0, err
	}
	if templateOnBattery() {
		return 0, 0, ErrTemplateLater
	}
	// The compressed copy is written next to the data it then replaces.
	if free, err := templateFree(filepath.Dir(disk)); err != nil {
		return 0, 0, err
	} else if free < uint64(info.Size()) {
		return 0, 0, fmt.Errorf("%d MiB are free, %d MiB are needed", free>>20, info.Size()>>20)
	}
	if before, err = compressedFileSize(disk); err != nil {
		return 0, 0, err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return 0, 0, err
	}
	compact := exec.Command(filepath.Join(system, "compact.exe"), "/c", "/q", "/exe:xpress16k", disk)
	// Not this program's folder: it may outlive the program, and an update
	// could not replace a folder it is in.
	compact.Dir = system
	compact.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.IDLE_PRIORITY_CLASS}
	if err := compact.Run(); err != nil {
		return 0, 0, fmt.Errorf("compact.exe: %w", err)
	}
	// It reports success for a file that would not get smaller.
	if todo, err := compressible(disk); err != nil {
		return 0, 0, err
	} else if todo {
		return 0, 0, errors.New("compact.exe left the disk as it was")
	}
	after, err = compressedFileSize(disk)
	return before, after, err
}

// lockTemplate takes the lock the CLI holds while it clones or replaces the
// base template (lockVM in internal/cli). nil: another process has it.
func lockTemplate(state string) (*os.File, error) {
	dir := filepath.Join(state, "locks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(filepath.Join(dir, vmname.Template), os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if ok, err := lockStorageFile(f, true); err != nil || !ok {
		f.Close()
		return nil, err
	}
	return f, nil
}

// compressible: the file is on NTFS and not compressed this way yet.
func compressible(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	h := windows.Handle(f.Fd())
	var fs [windows.MAX_PATH + 1]uint16
	if err := windows.GetVolumeInformationByHandle(h, nil, 0, nil, nil, nil, &fs[0], uint32(len(fs))); err != nil {
		return false, err
	}
	if windows.UTF16ToString(fs[:]) != "NTFS" {
		return false, nil
	}
	var backing [64]byte
	var n uint32
	err = windows.DeviceIoControl(h, fsctlGetExternalBacking, nil, 0, &backing[0], uint32(len(backing)), &n, nil)
	if errors.Is(err, windows.ERROR_OBJECT_NOT_EXTERNALLY_BACKED) {
		return true, nil
	}
	return false, err
}

func freeBytes(dir string) (uint64, error) {
	name, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, err
	}
	var free uint64
	err = windows.GetDiskFreeSpaceEx(name, &free, nil, nil)
	return free, err
}

var procGetSystemPowerStatus = kernel32DiskStats.NewProc("GetSystemPowerStatus")

// onBattery: a battery is the only power. A computer that cannot tell, as
// one without a battery may not, is not on battery.
func onBattery() bool {
	var status struct {
		ACLine, BatteryFlag, BatteryPercent, SystemFlag byte
		BatteryLife, BatteryFullLife                    uint32
	}
	ok, _, _ := procGetSystemPowerStatus.Call(uintptr(unsafe.Pointer(&status)))
	return ok != 0 && status.ACLine == 0
}

// HostBytes is the space the file at path takes, less than its size for a
// compressed or sparse one.
func HostBytes(path string, info os.FileInfo) int64 {
	if n, err := compressedFileSize(path); err == nil {
		return n
	}
	return info.Size()
}
