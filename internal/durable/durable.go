// Package durable makes a completed file replacement survive a power loss.
package durable

import (
	"os"
	"time"
)

// SyncDir flushes dir's entries to disk, so a file just renamed or linked
// into it is still there under its new name after a power loss; fsyncing
// the file itself only keeps its content. Call it after the rename.
//
// File systems that cannot sync a directory are not an error. On Windows it
// does nothing: directories cannot be opened for flushing there, and NTFS
// journals the rename itself. It is a variable so tests elsewhere can see
// which directories a write flushes.
var SyncDir = syncDir

// Replace moves the complete file from over to, replacing what is there:
// the last step of every write that publishes a whole file at once.
//
// On Windows a replacement is refused ("Access is denied", or a sharing
// violation) while any other handle has to open without delete sharing,
// which is every ordinary read: a settings read, a status poll, an editor or
// a virus scanner. The write was lost then (ferry.json, review 12-12). Here
// it is tried again every 10 ms for up to 2 s, so it lands in the first
// gap between reads, which finish well within that (a writer starved by
// back-to-back reads waited out 1 s under -race). A
// refusal that lasts is returned as it is. Elsewhere it is os.Rename.
func Replace(from, to string) error {
	err := rename(from, to)
	for try := 0; err != nil && replaceBusy(err) && try < ReplaceRetries; try++ {
		sleep(ReplaceWait)
		err = rename(from, to)
	}
	return err
}

// How often and how long a busy replacement is tried again.
var (
	ReplaceRetries = 200
	ReplaceWait    = 10 * time.Millisecond
)

// Tests replace these.
var (
	rename = os.Rename
	sleep  = time.Sleep
)
