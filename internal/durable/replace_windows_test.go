package durable

import (
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A refusal that lasts is returned after about the wait, not forever; any
// other failure at once.
func TestReplaceGivesUp(t *testing.T) {
	oldRename, oldSleep := rename, sleep
	defer func() { rename, sleep = oldRename, oldSleep }()
	sleep = func(time.Duration) {}
	for _, c := range []struct {
		err   error
		calls int
	}{
		{windows.ERROR_ACCESS_DENIED, ReplaceRetries + 1},
		{windows.ERROR_SHARING_VIOLATION, ReplaceRetries + 1},
		{windows.ERROR_PATH_NOT_FOUND, 1},
	} {
		calls := 0
		rename = func(string, string) error {
			calls++
			return &os.LinkError{Op: "rename", Err: c.err}
		}
		if err := Replace("a", "b"); err == nil || calls != c.calls {
			t.Fatalf("%v: calls=%d err=%v", c.err, calls, err)
		}
	}
}
