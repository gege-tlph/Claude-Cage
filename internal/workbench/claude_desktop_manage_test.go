package workbench

import (
	"net/http"
	"os/exec"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// The scripts of Claude Desktop's 管理 parse, and each does what its name
// says and no more.
func TestClaudeDesktopManageScripts(t *testing.T) {
	for name, script := range map[string]string{"check": linuxAptLatest + claudeDesktopCheck, "remove": claudeDesktopRemove, "app-check": linuxAptLatest + linuxAppResolve + linuxAppCheck} {
		if bash, err := exec.LookPath("bash"); err == nil {
			cmd := exec.Command(bash, "-n")
			cmd.Stdin = strings.NewReader(script)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v %s", name, err, out)
			}
		}
	}
	if !strings.Contains(claudeDesktopCheck, "/etc/apt/sources.list.d/claude-desktop.list") || strings.Contains(claudeDesktopCheck, "apt-get install") {
		t.Fatal("the check reads the official source and installs nothing")
	}
	for _, want := range []string{"claude-desktop-running", "browser-only", "desktop-apps/", "remove -y claude-desktop", "claude-desktop.list"} {
		if !strings.Contains(claudeDesktopRemove, want) {
			t.Fatalf("remove misses %q", want)
		}
	}
	if !strings.Contains(cage.ClaudeDesktopInstallScript(), "${CAGE_DESKTOP_REINSTALL:+--reinstall} claude-desktop") {
		t.Fatal("修复 does not reinstall the package")
	}
}

// 数据管理 of the default instance: its two sets under the home, the
// keyring with the sign-in, refused while desktop-session runs.
func TestClaudeDesktopDataTarget(t *testing.T) {
	target := claudeDesktopDataTarget()
	script, err := desktopAppDataScript(target, true, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"desktop-session.service", ".config/Claude", ".cache/Claude", ".local/share/Claude", ".local/share/keyrings"} {
		if !strings.Contains(script, want) {
			t.Fatalf("data script misses %q:\n%s", want, script)
		}
	}
	if strings.Contains(script, "desktop-profiles") {
		t.Fatal("another account's instance is touched")
	}
	exportScript, err := desktopAppExportScript(target, true, false)
	if err != nil || !strings.Contains(exportScript, "desktop-session.service") {
		t.Fatalf("export: %v\n%s", err, exportScript)
	}
}

// The new actions answer before reaching the environment: no choice is
// 400, a stopped environment 409; an unknown action stays 404.
func TestClaudeDesktopManageHTTP(t *testing.T) {
	s := testServer(t)
	for _, c := range []struct {
		method, path, body string
		code               int
	}{
		{"POST", "/api/claude-desktop/clear", `{}`, http.StatusBadRequest},
		{"POST", "/api/claude-desktop/export", `{"data":false}`, http.StatusBadRequest},
		{"POST", "/api/claude-desktop/remove", `{}`, http.StatusConflict},
		{"POST", "/api/claude-desktop/repair", `{}`, http.StatusConflict},
		{"POST", "/api/claude-desktop/check", `{}`, http.StatusConflict},
		{"POST", "/api/claude-desktop/purge", `{}`, http.StatusNotFound},
		{"GET", "/api/claude-desktop/data", "", http.StatusConflict},
		{"GET", "/api/claude-desktop/update", "", http.StatusConflict},
	} {
		if w := request(s, c.method, c.path, s.origin, c.body, true); w.Code != c.code {
			t.Errorf("%s %s: %d %s", c.method, c.path, w.Code, w.Body.String())
		}
	}
}
