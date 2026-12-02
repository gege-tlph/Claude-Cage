package agentcli

import (
	"io"
	"os"
)

var utf8BOM = []byte{0xEF, 0xBB, 0xBF}

// unreadFileData reports whether a regular file has bytes past the current
// read position. A parent that already read stdin to its end hands on a
// handle positioned at EOF (#1201), so the size alone is not enough.
func unreadFileData(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Size() == 0 {
		return false
	}
	pos, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		return true
	}
	return pos < info.Size()
}
