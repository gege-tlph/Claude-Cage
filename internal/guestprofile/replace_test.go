package guestprofile

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// Only a reader holding the old file is waited for: any other rename error
// returns at once and leaves no temporary file behind.
func TestReplaceDoesNotRetryOtherErrors(t *testing.T) {
	dir := t.TempDir()
	p, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	failure := &os.LinkError{Op: "rename", Old: "a", New: "b", Err: os.ErrInvalid}
	calls := 0
	previous := renameProfile
	renameProfile = func(string, string) error { calls++; return failure }
	t.Cleanup(func() { renameProfile = previous })

	if err := Replace(dir, p); !errors.Is(err, os.ErrInvalid) || calls != 1 {
		t.Fatalf("Replace = %v after %d renames, want the error after one", err, calls)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".guest-profile-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}
