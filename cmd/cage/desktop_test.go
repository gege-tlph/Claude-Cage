package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/workbench"
)

// captureStderr runs f with os.Stderr redirected and returns what it wrote.
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	previous := os.Stderr
	os.Stderr = writer
	done := make(chan []byte)
	go func() { data, _ := io.ReadAll(reader); done <- data }()
	func() {
		defer func() { os.Stderr = previous }()
		f()
	}()
	writer.Close()
	data := <-done
	reader.Close()
	return string(data)
}

// `cage desktop` without --json no longer opens the workbench in a web
// browser (user 12-14): it says to use the app and starts nothing.
func TestDesktopWithoutJSONPointsToTheApp(t *testing.T) {
	calls := 0
	previous := desktopEntry
	desktopEntry = func(string, workbench.DesktopOptions) (workbench.DesktopResult, error) {
		calls++
		return workbench.DesktopResult{Status: "ready", URL: "http://localhost:17777/?launch=x#ticket"}, nil
	}
	t.Cleanup(func() { desktopEntry = previous })
	profile := filepath.Join(t.TempDir(), "profile")
	config := filepath.Join(profile, "config.json")
	for _, args := range [][]string{nil, {"--existing"}, {"--complete-update"}} {
		var stdout bytes.Buffer
		code := 0
		stderr := captureStderr(t, func() { code = desktopCommand(config, args, &stdout) })
		if code != 1 || strings.TrimSpace(stderr) != errDesktopNeedsApp.Error() || stdout.Len() != 0 {
			t.Fatalf("desktop %v: %d %q %q", args, code, stderr, stdout.String())
		}
	}
	code := 0
	if stderr := captureStderr(t, func() { code = desktopCommand(config, []string{"--browser"}, io.Discard) }); code != 1 || !strings.Contains(stderr, "unknown desktop option") {
		t.Fatalf("unknown option: %d %q", code, stderr)
	}
	if calls != 0 {
		t.Fatalf("the entry was started %d times without --json", calls)
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Fatalf("desktop without --json touched the profile: %v", err)
	}
	if !strings.Contains(errDesktopNeedsApp.Error(), "Cage lite 应用") || !strings.Contains(errDesktopNeedsApp.Error(), "cage up") {
		t.Fatal(errDesktopNeedsApp)
	}
}

// The native launchers' --json call is unchanged.
func TestDesktopJSONStillAnswersTheLaunchers(t *testing.T) {
	var got workbench.DesktopOptions
	previous := desktopEntry
	desktopEntry = func(_ string, options workbench.DesktopOptions) (workbench.DesktopResult, error) {
		got = options
		return workbench.DesktopResult{Status: "ready", URL: "http://localhost:17777/?launch=x#ticket"}, nil
	}
	t.Cleanup(func() { desktopEntry = previous })
	var stdout bytes.Buffer
	if code := desktopCommand(filepath.Join(t.TempDir(), "config.json"), []string{"--json", "--existing"}, &stdout); code != 0 {
		t.Fatalf("desktop --json: %d", code)
	}
	var result workbench.DesktopResult
	if err := json.Unmarshal(stdout.Bytes(), &result); err != nil || result.Status != "ready" || result.URL == "" || !got.UseExisting {
		t.Fatalf("desktop --json output %q %v %+v", stdout.String(), err, got)
	}
	desktopEntry = func(string, workbench.DesktopOptions) (workbench.DesktopResult, error) {
		return workbench.DesktopResult{}, errors.New("工作台未能启动")
	}
	stdout.Reset()
	if code := desktopCommand(filepath.Join(t.TempDir(), "config.json"), []string{"--json"}, &stdout); code != 1 || !strings.Contains(stdout.String(), `"status":"error"`) {
		t.Fatalf("desktop --json failure: %d %q", code, stdout.String())
	}
}

func TestDesktopHelpNamesTheAppOnly(t *testing.T) {
	text, ok := subcommandHelp([]string{"desktop", "--help"})
	if !ok || !strings.HasPrefix(text, "cage desktop --json") || !strings.Contains(text, "only in the app") || strings.Contains(text, "browser") {
		t.Fatalf("desktop help: %q", text)
	}
}
