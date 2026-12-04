package cage

import (
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// reserveOverhead is QEMU's own memory besides the guest's, kept resident
// with it so that guest pages are never the ones trimmed.
const reserveOverhead = 512 << 20

// ReserveProcessMemory keeps the memory of QEMU (pid), whose guest memory of
// bytes was all taken at start (启动时分配全部内存), in RAM, as VMware's
// "fit all virtual machine memory into reserved host RAM" does: Windows
// neither moves it to the page file nor compresses it. It sets a hard minimum
// working set, which Windows grants only from memory it can keep resident:
// with too little, the start stops with StartupMemoryNotReserved.
func ReserveProcessMemory(pid int, bytes uint64) error {
	minimum := bytes + reserveOverhead
	if err := enableWorkingSetPrivilege(); err != nil {
		return fmt.Errorf("%s（需要 %d GiB，可用 %.1f GiB）: %w", StartupMemoryNotReserved, ceilGiB(minimum), floorGiB(SampleHostMemory().Physical), err)
	}
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("%s: %w", StartupMemoryNotReserved, err)
	}
	defer windows.CloseHandle(process)
	// The maximum stays soft (HARDWS_MAX_DISABLE): QEMU may use more.
	err = windows.SetProcessWorkingSetSizeEx(process, uintptr(minimum), uintptr(minimum+(1<<30)),
		windows.QUOTA_LIMITS_HARDWS_MIN_ENABLE|windows.QUOTA_LIMITS_HARDWS_MAX_DISABLE)
	if err != nil {
		return fmt.Errorf("%s（需要 %d GiB，可用 %.1f GiB）: %w", StartupMemoryNotReserved, ceilGiB(minimum), floorGiB(SampleHostMemory().Physical), err)
	}
	return nil
}

func ceilGiB(bytes uint64) uint64 { return (bytes + 1<<30 - 1) >> 30 }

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
	// call that needs it then fails, and that failure is reported.
	return windows.AdjustTokenPrivileges(token, false, &privileges, uint32(unsafe.Sizeof(privileges)), nil, nil)
}
