package workbench

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sshExecutable finds ssh.exe beside the running program. Under that name this
// binary stands in for the connection to the environment, and keeps the
// scripts it was given.
func init() {
	if strings.EqualFold(filepath.Base(os.Args[0]), "ssh.exe") {
		os.Exit(standInSSH(os.Args[0]+".scripts", os.Args[len(os.Args)-1]))
	}
}

func standInSSH(record, script string) int {
	f, err := os.OpenFile(record, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return 1
	}
	_, _ = f.WriteString(script + "\x00")
	_ = f.Close()
	switch {
	case strings.Contains(script, "python3"):
		return 1 // no control session: each script comes on a connection of its own
	case strings.Contains(script, "exec sshfs "):
		_, _ = io.Copy(io.Discard, os.Stdin)
	case strings.Contains(script, "id -u && id -g"):
		fmt.Println("1000\n1000")
	}
	return 0
}

// Explorer renames, moves and deletes a project folder while it is shared. The
// share then ends on its own, and the other projects stay connected.
func TestSharedProjectFolderCanBeMovedOrDeleted(t *testing.T) {
	const helper = "CAGE_TEST_PROJECT_FOLDER_CHILD"
	if os.Getenv(helper) == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		return
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	start := func(t *testing.T, dir string) *projectShare {
		t.Helper()
		cmd := exec.Command(executable, "-test.run=^TestSharedProjectFolderCanBeMovedOrDeleted$", "-test.timeout=60s")
		cmd.Env = append(os.Environ(), helper+"=1")
		share, err := startProjectTransport(cmd, dir, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(share.close)
		return share
	}
	for name, change := range map[string]func(dir string) error{
		"rename": func(dir string) error { return os.Rename(dir, dir+"-renamed") },
		"move": func(dir string) error {
			return os.Rename(dir, filepath.Join(filepath.Dir(filepath.Dir(dir)), "elsewhere"))
		},
		"delete": os.RemoveAll,
	} {
		t.Run(name, func(t *testing.T) {
			// One project inside another, as both are often shared.
			outer := filepath.Join(t.TempDir(), "outer")
			project := filepath.Join(outer, "project")
			if err := os.MkdirAll(filepath.Join(project, "src"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(project, "src", "main.go"), []byte("original"), 0600); err != nil {
				t.Fatal(err)
			}
			around, share := start(t, outer), start(t, project)
			// The server opens the folder on a goroutine of its own.
			time.Sleep(500 * time.Millisecond)
			if err := change(project); err != nil {
				t.Fatalf("the shared folder is in use: %v", err)
			}
			select {
			case <-share.done:
			case <-time.After(5 * time.Second):
				t.Fatal("the share of the old folder does not end")
			}
			if share.cmd.ProcessState == nil {
				t.Error("the connection of the old folder was left running")
			}
			if !share.folderGone {
				t.Error("the share does not say that its folder went away")
			}
			// The name is free for a new project at once.
			if err := os.Mkdir(project, 0700); err != nil {
				t.Fatal(err)
			}
			time.Sleep(1200 * time.Millisecond)
			select {
			case <-around.done:
				t.Error("another project was disconnected")
			default:
			}
		})
	}
}

// A session may be at work in the folder when it is renamed. The project then
// says so, and what the environment still writes to the old path fails: the
// directory there was given to root while the share was up.
func TestRenamedProjectFolderIsReportedUntilReconnected(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(filepath.Dir(executable), "runtime")
	program := filepath.Join(runtimeDir, "openssh", "ssh.exe")
	if err := os.Mkdir(runtimeDir, 0700); err != nil {
		t.Skip("the program already has its own runtime: ", err)
	}
	t.Cleanup(func() {
		// Left there while its last processes end, it would be the SSH program
		// of every test after this one.
		for range 200 {
			if os.RemoveAll(runtimeDir) == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Error("the stand-in for ssh.exe is still in use")
	})
	if err := os.Mkdir(filepath.Dir(program), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(executable, program); err != nil {
		t.Skip("cannot link the test binary: ", err)
	}
	s := testServer(t)
	parent, err := filepath.EvalSymlinks(settledTempDir(t))
	if err != nil {
		t.Fatal(err)
	}
	project, other, moved := filepath.Join(parent, "demo"), filepath.Join(parent, "other"), filepath.Join(parent, "renamed")
	for _, dir := range []string{project, other} {
		if err := os.Mkdir(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := s.rememberSharedProject(dir); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(s.closeProjectShares)
	failures := func() []projectShareError {
		t.Helper()
		w := request(s, "GET", "/api/status", "", "", true)
		var status struct {
			ProjectError  string              `json:"project_error"`
			ProjectErrors []projectShareError `json:"project_errors"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &status) != nil {
			t.Fatalf("cannot read project status: %s", w.Body.String())
		}
		if (status.ProjectError == "") != (len(status.ProjectErrors) == 0) {
			t.Errorf("project_error %q beside %+v", status.ProjectError, status.ProjectErrors)
		}
		return status.ProjectErrors
	}
	rename := func() {
		t.Helper()
		if err := os.Rename(project, moved); err != nil {
			t.Fatal(err)
		}
		s.mu.Lock()
		share := s.projectShares[project]
		s.mu.Unlock()
		select {
		case <-share.done:
		case <-time.After(5 * time.Second):
			t.Fatal("the share of the renamed folder does not end")
		}
		got := failures()
		if len(got) != 1 || got[0].Path != project || !strings.Contains(got[0].Message, "已改名、移动或删除") || !strings.Contains(got[0].Message, "解决建议：") {
			t.Fatalf("after the rename: %+v", got)
		}
	}
	for _, dir := range []string{project, other} {
		if err := s.ensureProjectShare(dir); err != nil {
			t.Fatal(err)
		}
	}
	if got := failures(); len(got) != 0 {
		t.Fatalf("connected projects: %+v", got)
	}
	record, err := os.ReadFile(program + ".scripts")
	if err != nil {
		t.Fatal(err)
	}
	sealed := 0
	for _, script := range strings.Split(string(record), "\x00") {
		check, seal := strings.Index(script, "mountpoint -q /"), strings.Index(script, "unshare -m ")
		if seal >= 0 && check >= 0 && check < seal {
			sealed++
		}
	}
	if sealed != 2 {
		t.Errorf("%d of 2 directories were sealed under their mount", sealed)
	}

	rename()
	// Opened while it is away, it stays an error.
	if err := s.ensureProjectShare(project); err == nil {
		t.Fatal("connected a folder that is not there")
	}
	if got := failures(); len(got) != 1 || got[0].Path != project {
		t.Fatalf("after a failed reconnect: %+v", got)
	}
	if err := os.Rename(moved, project); err != nil {
		t.Fatal(err)
	}
	if err := s.ensureProjectShare(project); err != nil {
		t.Fatal(err)
	}
	if got := failures(); len(got) != 0 {
		t.Fatalf("after the reconnect: %+v", got)
	}

	// Shares that Cage closes are not failures, whether the folder is there or not.
	rename()
	s.detachProjectFolders([]string{project})
	if got := failures(); len(got) != 0 {
		t.Fatalf("after the project was removed: %+v", got)
	}
	s.closeProjectShares()
	if got := failures(); len(got) != 0 {
		t.Fatalf("after the environment stopped: %+v", got)
	}
}

// Windows 11 throttles ssh.exe, a background process without a window, and
// with it every read of a shared file, unless the process is opted out.
func TestWindowsProjectShareProcessIsNotThrottled(t *testing.T) {
	// Stands in for ssh.exe: it waits for input and prints nothing until that ends.
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "sort.exe"))
	share, err := startProjectTransport(cmd, t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer share.close()
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	// PROCESS_POWER_THROTTLING_STATE, queried as ProcessPowerThrottling (4).
	state := struct{ Version, ControlMask, StateMask uint32 }{Version: 1}
	query := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetProcessInformation")
	if ok, _, err := query.Call(uintptr(h), 4, uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state)); ok == 0 {
		if err == windows.ERROR_NOT_SUPPORTED || err == windows.ERROR_INVALID_PARAMETER {
			t.Skipf("this Windows cannot report power throttling: %v", err)
		}
		t.Fatalf("GetProcessInformation: %v", err)
	}
	const executionSpeed = 0x1
	if state.ControlMask&executionSpeed == 0 || state.StateMask&executionSpeed != 0 {
		t.Fatalf("the share's ssh process can be throttled: control %#x, state %#x", state.ControlMask, state.StateMask)
	}
}
