package appupdate

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

const diskFull = syscall.Errno(windows.ERROR_DISK_FULL)

// hold opens path without sharing until the test ends or release runs, as
// backup and security software does.
func hold(t *testing.T, path string) (release func()) {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { windows.CloseHandle(h) }
}

func TestHeldProgramFileKeepsThePatch(t *testing.T) {
	p := newPatchRelease(t)
	release := hold(t, filepath.Join(p.installed, "Cage.exe"))
	_, err := p.update(context.Background())
	release()
	if err == nil || !strings.Contains(err.Error(), "原因是安装目录中的 Cage.exe 正被其他程序占用") {
		t.Fatalf("while held: %v", err)
	}
	if skip, _ := os.ReadFile(p.job(patchSkip)); len(skip) != 0 || len(p.requests[p.Archive.Name]) != 0 {
		t.Fatalf("a held file gave up the patch: skip %q, requests %q", skip, p.requests)
	}
	state, err := p.update(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	p.patched(t, state)
}

// A write this computer refuses is not a lost connection: it is told at once,
// with its error, and what was stored continues later.
func TestRefusedWriteIsNoLostConnection(t *testing.T) {
	a, content, digest, path := resumeFixture(t)
	partial := path + "." + digest[:16] + ".part"
	if err := os.WriteFile(partial, []byte(content[:100]), 0o600); err != nil {
		t.Fatal(err)
	}
	name, _ := windows.UTF16PtrFromString(partial)
	var lock windows.Handle
	source := &rangeSource{content: content}
	client := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if len(source.requests) == 0 {
			// The first transfer finds everything after the stored bytes locked.
			var err error
			if lock, err = windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0); err != nil {
				t.Fatal(err)
			}
			if err := windows.LockFileEx(lock, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, uint32(len(content)), 0, &windows.Overlapped{Offset: 100}); err != nil {
				t.Fatal(err)
			}
		}
		return source.RoundTrip(r)
	})}
	retries := 0
	run := func() error {
		return download(context.Background(), client, a, digest, path, func(int64) {}, func() { retries++ })
	}
	if err := run(); err == nil || !strings.HasPrefix(err.Error(), "下载更新失败，原因是无法写入更新文件（错误码 33，") {
		t.Fatal(err)
	}
	if len(source.requests) != 1 || retries != 0 {
		t.Fatalf("asked %q, %d retries", source.requests, retries)
	}
	windows.CloseHandle(lock)
	if err := run(); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != content || source.requests[1] != "bytes=100-" {
		t.Fatalf("continued with %q", source.requests)
	}
}
