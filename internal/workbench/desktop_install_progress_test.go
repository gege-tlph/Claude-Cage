package workbench

import (
	"strings"
	"sync"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// The install's own lines move one bar across the steps, never back, and
// stay out of the operation log the failure card reads.
func TestDesktopInstallProgressFollowsStepsAndAPT(t *testing.T) {
	var m jobManager
	var op sync.Mutex
	var seen []int64
	_, err := m.submit(&op, "claude-desktop-install", 0, nil, nil, func() error {
		// The install's own execution: a shared job's is not execution()'s.
		e := m.ownExecution()
		e.setSetupProgress(newDesktopInstallProgress())
		read := func(text string) {
			_, _ = e.Write([]byte(text))
			p := m.snapshot().SetupProgress
			if p == nil || p.Phase != desktopInstallPhase || p.Received == nil || p.Total != 1000 {
				t.Fatalf("progress lost after %q: %+v", text, p)
			}
			seen = append(seen, *p.Received)
		}
		read("CAGE_DESKTOP_STEP deps\n")
		read("Hit:1 http://deb.debian.org/debian trixie InRelease\n")
		read("dlstatus:1:50.0:Retrieving file 1 of 20\n")
		read("pmstatus:openbox:100.0:Installed openbox\n")
		read("CAGE_DESKTOP_STEP source\n")
		read("CAGE_DESKTOP_STEP app\n")
		read("dlstatus:1:10:Retrieving file 1 of 1\n")
		read("dlstatus:1:5:Retrieving file 1 of 1\n")
		read("pmstatus:claude-desktop:50:Unpacking claude-desktop\n")
		read("CAGE_DESKTOP_STEP setup\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	awaitJobIdle(t, &m)
	want := []int64{0, 0, 105, 350, 350, 400, 430, 430, 800, 900}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("bar = %v, want %v", seen, want)
		}
	}
	log := m.snapshot().Log
	if strings.Contains(log, "dlstatus") || strings.Contains(log, "pmstatus") || strings.Contains(log, "CAGE_DESKTOP_STEP") || !strings.Contains(log, "Hit:1") {
		t.Fatalf("status lines in the log, or APT's own lines lost: %q", log)
	}
}

func TestDesktopInstallProgressRejectsOtherLines(t *testing.T) {
	start := newDesktopInstallProgress()
	for _, line := range []string{"CAGE_DESKTOP_STEP nope", "dlstatus:1:abc:x", "dlstatus:1:120:x", "pmstatus", "Get:1 http://x y z", "CAGE_TOOL_BYTES gh.deb 1 2"} {
		if p := parseDesktopInstallProgress(line, start); p != nil {
			t.Fatalf("%q moved the bar: %+v", line, p)
		}
	}
	// Other jobs keep their own progress: a desktop step line is not theirs.
	if parseSetupProgress("CAGE_DESKTOP_STEP app") != nil {
		t.Fatal("setup progress took a desktop step")
	}
}

// Every step the bar knows is printed by the script, and the APT installs
// pass their percentages on.
func TestDesktopInstallScriptNamesItsSteps(t *testing.T) {
	script := cage.ClaudeDesktopInstallScript()
	for step := range desktopInstallSteps {
		if !strings.Contains(script, "printf 'CAGE_DESKTOP_STEP "+step+"\\n'") {
			t.Errorf("script never reaches step %s", step)
		}
	}
	if !strings.Contains(script, "-o APT::Status-Fd=1") {
		t.Error("APT installs report no percentages")
	}
}

// A plugin application's install moves its own bar: its steps, APT's
// percentages and the bytes of the vendor's release (with its size) in the
// application's step, never back; the release's bytes elsewhere, or without
// a size, move nothing and stay out of the log.
func TestDesktopAppInstallProgressFollowsStepsAndBytes(t *testing.T) {
	var m jobManager
	var op sync.Mutex
	var seen []int64
	_, err := m.submit(&op, "desktop-app-install", 0, nil, nil, func() error {
		e := m.ownExecution()
		e.setSetupProgress(newDesktopAppInstallProgress())
		read := func(text string) {
			_, _ = e.Write([]byte(text))
			p := m.snapshot().SetupProgress
			if p == nil || p.Phase != desktopAppInstallPhase || p.Received == nil || p.Total != 1000 {
				t.Fatalf("progress lost after %q: %+v", text, p)
			}
			seen = append(seen, *p.Received)
		}
		read("CAGE_DESKTOP_STEP deps\n")
		read("pmstatus:xauth:100:Installed xauth\n")
		read("CAGE_DESKTOP_STEP release\n")
		read("CAGE_TOOL_BYTES key 10 20\n")
		read("CAGE_DESKTOP_STEP app\n")
		read("CAGE_TOOL_BYTES 0123456789abcdef 500\n")
		read("CAGE_TOOL_BYTES 0123456789abcdef 500 1000\n")
		read("CAGE_TOOL_BYTES 0123456789abcdef 400 1000\n")
		read("CAGE_TOOL_BYTES 0123456789abcdef 1000 1000\n")
		read("pmstatus:antigravity:50:Unpacking\n")
		read("CAGE_DESKTOP_STEP setup\n")
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	awaitJobIdle(t, &m)
	want := []int64{0, 250, 250, 250, 300, 300, 495, 495, 690, 820, 950}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("bar = %v, want %v", seen, want)
		}
	}
	if got := m.snapshot().SetupProgress.Label; got != "正在完成安装" {
		t.Fatalf("last step %q", got)
	}
	if log := m.snapshot().Log; strings.Contains(log, "CAGE_TOOL_BYTES") || strings.Contains(log, "CAGE_DESKTOP_STEP") || strings.Contains(log, "pmstatus") {
		t.Fatalf("status lines in the log: %q", log)
	}
}

// Every step of the application's bar is reached by its install script, and
// its APT installs and download report what the bar follows.
func TestDesktopAppInstallScriptNamesItsSteps(t *testing.T) {
	for step := range desktopAppInstallSteps {
		if !strings.Contains(linuxAppInstall, "step "+step+"\n") {
			t.Errorf("script never reaches step %s", step)
		}
	}
	for _, want := range []string{"-o APT::Status-Fd=1", "export CAGE_SETUP_PROGRESS=1", `printf 'CAGE_DESKTOP_STEP %s\n' "$1"`} {
		if !strings.Contains(linuxAppInstall, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	// The Desktop's bar takes no download bytes.
	if p := parseDesktopInstallProgress("CAGE_TOOL_BYTES x 1 2", &SetupProgress{Phase: desktopInstallPhase, Operation: "app"}); p != nil {
		t.Fatalf("Desktop bar moved by download bytes: %+v", p)
	}
}
