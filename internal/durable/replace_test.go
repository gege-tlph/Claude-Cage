package durable

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"
)

func writeTemp(t *testing.T, dir, content string) string {
	t.Helper()
	f, err := os.CreateTemp(dir, ".write-*")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(content); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	return f.Name()
}

// A file another reader holds open is replaced once the read ends; without
// the retries Windows refuses it, and the write would be lost.
func TestReplaceWaitsForAReader(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	hold := func() *os.File {
		reader, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		return reader
	}

	if runtime.GOOS == "windows" {
		retries := ReplaceRetries
		ReplaceRetries = 0
		reader := hold()
		err := Replace(writeTemp(t, dir, "lost"), path)
		reader.Close()
		ReplaceRetries = retries
		if err == nil {
			t.Fatal("Windows replaced a file held open by a reader: the test no longer shows the refusal")
		}
	}

	reader := hold()
	go func() {
		time.Sleep(150 * time.Millisecond)
		reader.Close()
	}()
	if err := Replace(writeTemp(t, dir, "new"), path); err != nil {
		t.Fatalf("replace while a read was open: %v", err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "new" {
		t.Fatalf("after the replace: %q %v", data, err)
	}
}

// Many writers and readers of one file at once: no write is refused and
// every read sees a whole file (run with -race -count=100 -timeout 60m).
func TestReplaceUnderConcurrentReads(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "state.json")
	if err := os.WriteFile(path, []byte("0"), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var readers sync.WaitGroup
	for range 4 {
		readers.Add(1)
		go func() {
			defer readers.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				// A read itself may meet the replacement on Windows; that
				// is the reader's to retry, not the writer's.
				if data, err := os.ReadFile(path); err == nil && len(data) == 0 {
					t.Error("a read saw an empty file")
				}
				// Busy, as the workbench's readers are (the card, the long
				// poll, the heartbeat), but not one read on another's heels
				// forever: that would keep the file open for good.
				time.Sleep(time.Millisecond)
			}
		}()
	}
	var mu sync.Mutex
	var writers sync.WaitGroup
	for w := range 3 {
		writers.Add(1)
		go func() {
			defer writers.Done()
			for i := range 20 {
				mu.Lock()
				temp, err := os.CreateTemp(dir, ".write-*")
				if err == nil {
					_, err = fmt.Fprintf(temp, "%d-%d", w, i)
					temp.Close()
				}
				if err == nil {
					err = Replace(temp.Name(), path)
				}
				mu.Unlock()
				if err != nil {
					t.Errorf("write %d-%d: %v", w, i, err)
					return
				}
			}
		}()
	}
	writers.Wait()
	close(stop)
	readers.Wait()
}
