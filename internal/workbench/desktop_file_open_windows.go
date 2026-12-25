//go:build windows

package workbench

import (
	"context"
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var shellExecuteExW = fileShell.NewProc("ShellExecuteExW")

var errHostFileNotOpened = errors.New("无法打开本机文件或文件管理器，请检查默认应用和文件权限")

// launchHostFile opens a file or folder through the Windows shell directly.
// Unlike explorer.exe/rundll32.exe with HideWindow (SW_HIDE), ShellExecuteEx
// preserves SW_SHOWNORMAL, handles #, %, ? and commas in paths, and never
// fails on explorer.exe's non-zero handoff exit status.
func launchHostFile(ctx context.Context, path string, directory bool) error {
	done := make(chan error, 1)
	go func() { done <- shellOpenItem(ctx, path, directory) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return errors.New("本机文件管理器响应超时，请稍后重试")
	}
}

// shellOpenItem opens exactly the item path names. ShellExecute takes a path
// as a command: one without an extension names a program beside it first, so
// opening the folder "report" would run report.cmd. The path is therefore
// resolved to a shell item, and the item is what opens.
func shellOpenItem(ctx context.Context, path string, directory bool) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != windows.Errno(windows.S_FALSE) {
		return errHostFileNotOpened
	}
	defer windows.CoUninitialize()
	item, err := parseShellItem(path, directory)
	if err != nil {
		return err
	}
	defer windows.CoTaskMemFree(item)
	if err := ctx.Err(); err != nil {
		return err
	}
	return shellExecuteItem(item)
}

// parseShellItem resolves path to a shell item, to be freed by the caller.
// The item must be what the caller checked, a folder or a file: the path can
// have been replaced since. COM must be initialized on this thread.
func parseShellItem(path string, directory bool) (unsafe.Pointer, error) {
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// An archive the shell browses is a folder and a stream; a real folder
	// is no stream.
	const folder, stream = 0x20000000, 0x00400000 // SFGAO_FOLDER, SFGAO_STREAM
	var item unsafe.Pointer
	var attributes uint32
	hr, _, _ := parseDisplayName.Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&item)), folder|stream, uintptr(unsafe.Pointer(&attributes)))
	if int32(hr) < 0 || item == nil {
		return nil, errors.New("文件已移动、删除或无法访问")
	}
	if (attributes&(folder|stream) == folder) != directory {
		windows.CoTaskMemFree(item)
		return nil, errors.New("文件已移动、删除或无法访问")
	}
	return item, nil
}

// shellExecuteInfo is SHELLEXECUTEINFOW.
type shellExecuteInfo struct {
	size       uint32
	mask       uint32
	window     windows.Handle
	verb       *uint16
	file       *uint16
	parameters *uint16
	directory  *uint16
	show       int32
	instance   windows.Handle
	item       unsafe.Pointer
	class      *uint16
	classKey   windows.Handle
	hotKey     uint32
	icon       windows.Handle
	process    windows.Handle
}

func shellExecuteItem(item unsafe.Pointer) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	// The item instead of a path; the call returns only once the open was
	// handed over, as this thread ends right after.
	const itemList, noAsync, showNormal = 0x4, 0x100, 1 // SEE_MASK_IDLIST, SEE_MASK_NOASYNC, SW_SHOWNORMAL
	info := shellExecuteInfo{mask: itemList | noAsync, verb: verb, show: showNormal, item: item}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, _ := shellExecuteExW.Call(uintptr(unsafe.Pointer(&info))); ok == 0 {
		return errHostFileNotOpened
	}
	return nil
}
