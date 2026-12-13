package workbench

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

// Every settings file goes through writePrivate (config, projects,
// accounts, session metadata, ferry.json): a read that holds the file open
// on Windows delays the write instead of losing it (durable.Replace).
func TestWritePrivateWaitsForAReadThatHoldsTheFile(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("only Windows refuses to replace an open file")
	}
	path := filepath.Join(t.TempDir(), "config.json")
	if err := writePrivate(path, map[string]int{"revision": 1}); err != nil {
		t.Fatal(err)
	}
	held, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		_ = held.Close()
	}()
	if err := writePrivate(path, map[string]int{"revision": 2}); err != nil {
		t.Fatal("the write was lost while a read held the file:", err)
	}
	var got map[string]int
	if data, err := os.ReadFile(path); err != nil || json.Unmarshal(data, &got) != nil || got["revision"] != 2 {
		t.Fatalf("after the write: %s %v", data, err)
	}
}
