package agentcli

import (
	"bytes"
	"os"
	"unsafe"

	"golang.org/x/sys/windows"
)

var peekNamedPipe = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekNamedPipe")

// pendingInput reports, without blocking, whether f already holds data a
// caller wrote for this process. Consoles never count, and neither does a
// lone UTF-8 byte order mark: .NET writes one when it closes a redirected
// stdin it never wrote to (#1365).
func pendingInput(f *os.File) bool {
	handle := windows.Handle(f.Fd())
	kind, err := windows.GetFileType(handle)
	if err != nil {
		return false
	}
	switch kind {
	case windows.FILE_TYPE_DISK:
		return unreadFileData(f)
	case windows.FILE_TYPE_PIPE:
		var head [3]byte
		var read, available uint32
		ok, _, _ := peekNamedPipe.Call(uintptr(handle), uintptr(unsafe.Pointer(&head[0])), uintptr(len(head)),
			uintptr(unsafe.Pointer(&read)), uintptr(unsafe.Pointer(&available)), 0)
		if ok == 0 || available == 0 {
			return false
		}
		return !(available == read && bytes.HasPrefix(utf8BOM, head[:read]))
	}
	return false
}
