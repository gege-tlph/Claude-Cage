package reversesshfs

import (
	"encoding/binary"
	"errors"
	"os"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"github.com/pkg/sftp"
	"golang.org/x/sys/windows"
)

// A guest link is a regular file on Windows. FILE_ATTRIBUTE_SYSTEM is a
// cheap hint for directory scans. The named EA holds the unmodified POSIX
// target and is set atomically with FILE_CREATE, so it moves and is deleted
// along with the file. The SFTP client cannot read or write EAs as file data.
const (
	guestLinkEA        = "SSHFS.SYMLINK"
	guestLinkMaxTarget = 4095
	fullEAHeader       = 8
)

var (
	queryGuestEA    = windows.NewLazySystemDLL("ntdll.dll").NewProc("NtQueryEaFile")
	reopenGuestFile = windows.NewLazySystemDLL("kernel32.dll").NewProc("ReOpenFile")
)

func (h *rootedHandlers) symlink(r *sftp.Request) error {
	if h.cloud {
		return sftp.ErrSSHFxOpUnsupported
	}
	// pkg/sftp puts the name of the new entry in Target and the opaque
	// symlink target in Filepath. The Linux client resolves the latter.
	target := r.Filepath
	if target == "" || len(target) > guestLinkMaxTarget || strings.ContainsRune(target, 0) {
		return &os.PathError{Op: "symlink", Path: r.Target, Err: os.ErrInvalid}
	}
	rel, err := h.writableRel(r.Target, true)
	if err != nil {
		return err
	}
	parent, base, err := h.openParent(rel)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(parent)
	if err := h.guardAt(parent, base, true); err != nil {
		return err
	}
	ea := make([]byte, fullEAHeader+len(guestLinkEA)+1+len(target))
	ea[5] = byte(len(guestLinkEA))
	binary.LittleEndian.PutUint16(ea[6:8], uint16(len(target)))
	copy(ea[fullEAHeader:], guestLinkEA)
	copy(ea[fullEAHeader+len(guestLinkEA)+1:], target)
	fh, err := ntCreateWithEA(parent, base, windows.FILE_READ_ATTRIBUTES|windows.FILE_WRITE_EA,
		windows.FILE_ATTRIBUTE_SYSTEM, windows.FILE_CREATE, windows.FILE_NON_DIRECTORY_FILE,
		windows.OBJ_DONT_REPARSE, ea)
	if err != nil {
		return &os.PathError{Op: "symlink", Path: r.Target, Err: err}
	}
	return windows.CloseHandle(fh)
}

func isGuestLinkCandidate(fi os.FileInfo) bool {
	info, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	return ok && fi.Mode().IsRegular() &&
		info.FileAttributes&(windows.FILE_ATTRIBUTE_SYSTEM|windows.FILE_ATTRIBUTE_REPARSE_POINT) == windows.FILE_ATTRIBUTE_SYSTEM
}

func queryLinkTarget(fh windows.Handle) (string, bool, error) {
	// FILE_GET_EA_INFORMATION is a 4-byte next offset, a byte name
	// length, and the NUL-terminated name. Request only our EA.
	var name [5 + len(guestLinkEA) + 1]byte
	name[4] = byte(len(guestLinkEA))
	copy(name[5:], guestLinkEA)
	var result [fullEAHeader + len(guestLinkEA) + 1 + guestLinkMaxTarget]byte
	var status windows.IO_STATUS_BLOCK
	code, _, _ := queryGuestEA.Call(uintptr(fh), uintptr(unsafe.Pointer(&status)),
		uintptr(unsafe.Pointer(&result[0])), uintptr(len(result)), 1,
		uintptr(unsafe.Pointer(&name[0])), uintptr(len(name)), 0, 1)
	runtime.KeepAlive(&name)
	runtime.KeepAlive(&result)
	runtime.KeepAlive(&status)
	switch e := windows.NTStatus(code); e {
	case 0:
	case windows.STATUS_NO_EAS_ON_FILE, windows.STATUS_NONEXISTENT_EA_ENTRY, windows.STATUS_EAS_NOT_SUPPORTED:
		return "", false, nil
	default:
		return "", false, ntError(e)
	}
	start := fullEAHeader + len(guestLinkEA) + 1
	end := start + int(binary.LittleEndian.Uint16(result[6:8]))
	if int(result[5]) != len(guestLinkEA) ||
		string(result[fullEAHeader:start-1]) != guestLinkEA || result[start-1] != 0 ||
		end > len(result) || uintptr(end) > status.Information {
		return "", false, os.ErrInvalid
	}
	if end == start {
		// A named EA query can return a zero-length value for an absent
		// name when the file has other extended attributes.
		return "", false, nil
	}
	target := string(result[start:end])
	if strings.ContainsRune(target, 0) {
		return "", false, os.ErrInvalid
	}
	return target, true, nil
}

func rejectGuestLinkTarget(fh windows.Handle) error {
	_, ok, err := queryLinkTarget(fh)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		// Write-only handles need not have FILE_READ_EA. Ask for it only
		// on a candidate and keep the same file identity by using ReOpenFile.
		reopened, _, callErr := reopenGuestFile.Call(uintptr(fh), uintptr(windows.FILE_READ_EA),
			uintptr(fileShareAll), uintptr(windows.FILE_FLAG_OPEN_REPARSE_POINT))
		if windows.Handle(reopened) == windows.InvalidHandle {
			return callErr
		}
		defer windows.CloseHandle(windows.Handle(reopened))
		_, ok, err = queryLinkTarget(windows.Handle(reopened))
	}
	if ok {
		return errDenied
	}
	return err
}

func rejectGuestLinkFile(f *os.File, fi os.FileInfo) error {
	if !isGuestLinkCandidate(fi) {
		return nil
	}
	err := rejectGuestLinkTarget(windows.Handle(f.Fd()))
	runtime.KeepAlive(f)
	return err
}

func rejectGuestLinkHandle(fh windows.Handle) error {
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(fh, &info); err != nil {
		return err
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_SYSTEM|windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DIRECTORY) != windows.FILE_ATTRIBUTE_SYSTEM {
		return nil
	}
	return rejectGuestLinkTarget(fh)
}

func (h *rootedHandlers) guestLinkTarget(rel string, fi os.FileInfo) (string, bool, error) {
	if !isGuestLinkCandidate(fi) {
		return "", false, nil
	}
	f, err := h.root.Open(rel)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil {
		return "", false, err
	}
	if !os.SameFile(fi, current) {
		return "", false, os.ErrNotExist
	}
	return queryLinkTarget(windows.Handle(f.Fd()))
}

func presentGuestLinks(dir *os.File, entries []os.FileInfo) error {
	for i, fi := range entries {
		if !isGuestLinkCandidate(fi) {
			continue
		}
		fh, err := ntCreate(windows.Handle(dir.Fd()), fi.Name(), windows.FILE_READ_EA, 0,
			windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE, windows.OBJ_DONT_REPARSE)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		target, ok, err := queryLinkTarget(fh)
		windows.CloseHandle(fh)
		if err != nil {
			return err
		}
		if ok {
			entries[i] = guestLinkInfo{fi, target}
		}
	}
	runtime.KeepAlive(dir)
	return nil
}
