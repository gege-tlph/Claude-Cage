package cage

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// reserveOverhead is QEMU's own memory besides the guest's, kept resident
// with it so that guest pages are never the ones trimmed.
const reserveOverhead = 512 << 20

// ReserveProcessMemory keeps the memory of QEMU (pid), whose guest memory of
// bytes was all taken at start (启动时分配全部内存), in RAM, as VMware's
// "fit all virtual machine memory into reserved host RAM" does: Windows's
// working set manager neither moves it to the page file nor compresses it.
// It sets a hard minimum working set, which Windows grants only from memory
// it can keep resident. A program that empties working sets on demand
// (EmptyWorkingSet, as "memory cleaners" do) still can: only locking the
// pages inside QEMU would stop that.
//
// The errors name what failed: too little memory (StartupMemoryNotReserved,
// with the numbers), or Windows refusing the setting itself
// (StartupMemoryNotPinned). A QEMU that has already exited is not reserved
// for: its own exit explains the failed start, so nil is returned and the
// caller reports that exit.
func ReserveProcessMemory(pid int, bytes uint64) error {
	minimum := bytes + reserveOverhead
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("%s: %w", StartupMemoryNotPinned, err)
	}
	defer windows.CloseHandle(process)
	if err := enableWorkingSetPrivilege(); err != nil {
		if processExited(process) {
			return nil
		}
		return fmt.Errorf("%s: %w", StartupMemoryNotPinned, err)
	}
	// The maximum stays soft (HARDWS_MAX_DISABLE): QEMU may use more.
	err = windows.SetProcessWorkingSetSizeEx(process, uintptr(minimum), uintptr(minimum+(1<<30)),
		windows.QUOTA_LIMITS_HARDWS_MIN_ENABLE|windows.QUOTA_LIMITS_HARDWS_MAX_DISABLE)
	if err == nil || processExited(process) {
		return nil
	}
	if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) || errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("%s: %w", StartupMemoryNotPinned, err)
	}
	// The start checked that enough was free (StartLimits). Name the free
	// memory only when it has since fallen short; otherwise Windows kept back
	// what it lets programs hold resident.
	if physical := SampleHostMemory().Physical; physical > 0 && physical < minimum {
		return fmt.Errorf("%s（需要 %d GiB，可用 %.1f GiB）: %w", StartupMemoryNotReserved, ceilGiB(minimum), floorGiB(physical), err)
	}
	return fmt.Errorf("%s（需要 %d GiB，Windows 拒绝常驻）: %w", StartupMemoryNotReserved, ceilGiB(minimum), err)
}

func ceilGiB(bytes uint64) uint64 { return (bytes + 1<<30 - 1) >> 30 }

// processExited: QEMU ended on its own (missing DLL, blocked by application
// control, bad argument) before or while it was reserved for.
func processExited(process windows.Handle) bool {
	var code uint32
	return windows.GetExitCodeProcess(process, &code) == nil && code != 259 // STILL_ACTIVE
}

// enableWorkingSetPrivilege enables SeIncreaseWorkingSetPrivilege, which
// Windows gives every user but leaves disabled, in this process's token.
func enableWorkingSetPrivilege() error {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_ADJUST_PRIVILEGES|windows.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	name, err := windows.UTF16PtrFromString("SeIncreaseWorkingSetPrivilege")
	if err != nil {
		return err
	}
	var privileges windows.Tokenprivileges
	if err := windows.LookupPrivilegeValue(nil, name, &privileges.Privileges[0].Luid); err != nil {
		return err
	}
	privileges.PrivilegeCount = 1
	privileges.Privileges[0].Attributes = windows.SE_PRIVILEGE_ENABLED
	// A token without the privilege is not an error here: the working set
	// call that needs it then fails with ERROR_PRIVILEGE_NOT_HELD.
	return windows.AdjustTokenPrivileges(token, false, &privileges, uint32(unsafe.Sizeof(privileges)), nil, nil)
}
