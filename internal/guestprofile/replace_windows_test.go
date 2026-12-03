package guestprofile

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A virus scanner or the indexer opens the profile just written without
// delete sharing; replacing it then fails with access denied until the
// reader lets go (R1, 2026-12-03: 1 of 15 quick switches stopped there).
func TestReplaceWaitsForAReaderOfTheOldProfile(t *testing.T) {
	dir := t.TempDir()
	if _, err := Create(dir, Options{Hostname: "OLD-HOST"}); err != nil {
		t.Fatal(err)
	}
	path, err := windows.UTF16PtrFromString(filepath.Join(dir, Filename))
	if err != nil {
		t.Fatal(err)
	}
	reader, err := windows.CreateFile(path, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	released := make(chan struct{})
	go func() {
		defer close(released)
		time.Sleep(200 * time.Millisecond)
		_ = windows.CloseHandle(reader)
	}()
	t.Cleanup(func() { <-released })

	busy := 0
	previous := renameProfile
	renameProfile = func(from, to string) error {
		err := os.Rename(from, to)
		if replaceBusy(err) {
			busy++
		}
		return err
	}
	t.Cleanup(func() { renameProfile = previous })

	next, err := New(Options{Hostname: "NEW-HOST"})
	if err != nil {
		t.Fatal(err)
	}
	if err := Replace(dir, next); err != nil {
		t.Fatalf("Replace while the old profile was held: %v", err)
	}
	if busy == 0 {
		t.Fatal("the held profile was replaced at once; the test no longer holds it")
	}
	saved, err := Load(dir)
	if err != nil || saved == nil || saved.Hostname != "NEW-HOST" {
		t.Fatalf("profile after Replace: %+v, %v", saved, err)
	}
}

// A file held for longer than the retries is reported, not waited on forever.
func TestReplaceGivesUpWhenTheProfileStaysHeld(t *testing.T) {
	dir := t.TempDir()
	p, err := New(Options{})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	previous := renameProfile
	renameProfile = func(from, to string) error {
		calls++
		return &os.LinkError{Op: "rename", Old: from, New: to, Err: windows.ERROR_SHARING_VIOLATION}
	}
	t.Cleanup(func() { renameProfile = previous })
	delays := replaceDelays
	replaceDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { replaceDelays = delays })
	if err := Replace(dir, p); !replaceBusy(err) || calls != len(replaceDelays)+1 {
		t.Fatalf("Replace = %v after %d renames, want the sharing violation after %d", err, calls, len(replaceDelays)+1)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".guest-profile-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}
}
