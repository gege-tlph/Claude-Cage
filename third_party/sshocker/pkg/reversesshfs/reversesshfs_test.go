package reversesshfs

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestHelperProcess is a child that waits to be killed, for TestCloseReaps.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("REVERSESSHFS_TEST_SLEEP") == "" {
		return
	}
	time.Sleep(time.Minute)
}

// Close kills the processes and reaps them: a killed child left unwaited stays a zombie, with its pipes.
func TestCloseReaps(t *testing.T) {
	start := func() *exec.Cmd {
		cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
		cmd.Env = append(os.Environ(), "REVERSESSHFS_TEST_SLEEP=1")
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		return cmd
	}
	rsf := &ReverseSSHFS{sshCmd: start(), opensshSftpServerCmd: start()}
	if err := rsf.Close(); err != nil {
		t.Fatal(err)
	}
	for _, cmd := range []*exec.Cmd{rsf.sshCmd, rsf.opensshSftpServerCmd} {
		if cmd.ProcessState == nil {
			t.Error("a killed process was not waited for")
		}
	}
}

// The wait for a mount sees it within 0.1 seconds at first, and gives up after
// 31 seconds without one. mount and sleep are stand-ins: the mount is there
// from the given look on, and the pauses are only added up.
func TestRemoteReadyScriptWait(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script, err := remoteReadyScript("/c/a project")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		mounted int    // the look that finds it, counted from 0
		pause   string // what sleep does first
		waited  float64
		found   bool
	}{
		{"mounted at once", 0, ":", 0, true},
		{"mounted after 0.3 seconds", 3, ":", 0.3, true},
		{"mounted after 4 seconds", 31, ":", 4, true},
		{"never mounted", 1000, ":", 31, false},
		{"sleep takes whole seconds only", 2, `case "$1" in *.*) return 1 ;; esac`, 2, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// The script is read from stdin, as over ssh; i is its count of looks.
			stubs := fmt.Sprintf(`mount() { [ "$i" -lt %d ] || echo ':/c on /c/a\040project type fuse.sshfs (rw)'; }
sleep() { %s; echo "pause $1"; }
`, tc.mounted, tc.pause)
			cmd := exec.Command(sh)
			cmd.Stdin = strings.NewReader(stubs + script)
			out, err := cmd.Output()
			if (err == nil) != tc.found {
				t.Fatalf("found: %v, want %v: %s", err == nil, tc.found, out)
			}
			waited := 0.0
			for _, line := range strings.Split(string(out), "\n") {
				if s, ok := strings.CutPrefix(line, "pause "); ok {
					d, err := strconv.ParseFloat(s, 64)
					if err != nil {
						t.Fatal(err)
					}
					waited += d
				}
			}
			if waited < tc.waited-0.01 || waited > tc.waited+0.01 {
				t.Fatalf("waited %.1f seconds, want %.1f", waited, tc.waited)
			}
		})
	}
}

func TestAddQuotes(t *testing.T) {
	type testCase struct {
		input    string
		expected string
	}
	var testCases []testCase
	if runtime.GOOS != "windows" {
		testCases = []testCase{
			{
				input:    "/user/test/path",
				expected: "\"/user/test/path\"",
			},
		}
	} else {
		testCases = []testCase{
			{
				input:    "/user/test/path",
				expected: "'/user/test/path'",
			},
		}
	}
	for i, tc := range testCases {
		got := addQuotes(tc.input)
		if got != tc.expected {
			t.Errorf("#%d: expected %q, got %q", i, tc.expected, got)
		}
	}
}

func TestConvertMSYS2Path(t *testing.T) {
	inputPath := "/c/Users/lts"
	expectedPath := "C:\\Users\\lts"

	actualPath := convertMSYS2Path(inputPath)

	if actualPath != expectedPath {
		t.Errorf("Conversion failed: expected %q, got %q", expectedPath, actualPath)
	} else {
		t.Logf("Success! Converted path for native Windows OpenSSH: %q", actualPath)
	}
}
