package workbench

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// Component maintenance reads debian.sources alone; the sources the user
// added stay installed and out of it (upstream 4cac63e7).
func TestComponentMaintenanceIgnoresUnrelatedRepositories(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the maintenance script runs in Debian")
	}
	dir := t.TempDir()
	for name, entry := range map[string]string{
		"debian.sources":      "Types: deb\nURIs: https://deb.debian.org/debian\nSuites: trixie trixie-updates\nComponents: main\n",
		"unrelated.sources":   "Types: deb\nURIs: https://blocked.example/repo\nSuites: stable\nComponents: main\n",
		"nodesource.list":     "deb https://deb.nodesource.com/node_24.x nodistro main\n",
		"claude-desktop.list": "deb https://downloads.claude.ai/claude-desktop/apt/stable stable main\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(entry), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	script := fmt.Sprintf(`cage_apt_sources_dir=%q
cage_refresh_apt_sources
parts=$(sed -n 's/^Dir::Etc::sourceparts "\(.*\)";$/\1/p' "$CAGE_APT_CONFIG")
ls -1 "${parts:-$cage_apt_sources_dir}"
`, dir)
	cmd := exec.Command("bash", "-se")
	cmd.Stdin = strings.NewReader(maintenanceScript(script, "fixture", false))
	if out, err := cmd.CombinedOutput(); err != nil || string(out) != "debian.sources\n" {
		t.Fatalf("component maintenance would reach unrelated sources: %v\n%s", err, out)
	}
	if _, err := exec.LookPath("apt-get"); err == nil {
		// APT's own parser, without fetching or touching the index cache.
		cmd = exec.Command("bash", "-se")
		cmd.Stdin = strings.NewReader(maintenanceScript(script+`
mkdir -p "$cage_maintenance_dir/lists/partial"
APT_CONFIG="$CAGE_APT_CONFIG" apt-get --print-uris -o Dir::State::lists="$cage_maintenance_dir/lists" update
`, "fixture", false))
		out, err := cmd.CombinedOutput()
		uris := string(out)
		if err != nil || !strings.Contains(uris, "deb.debian.org/debian/dists/trixie/InRelease") ||
			strings.Contains(uris, "blocked.example") || strings.Contains(uris, "deb.nodesource.com") || strings.Contains(uris, "downloads.claude.ai") {
			t.Fatalf("unexpected APT index targets: %v\n%s", err, uris)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 4 {
		t.Fatalf("maintenance changed installed repositories: %v %v", entries, err)
	}
}

// 更新环境工具 reads debian.sources alone, but a package an interrupted
// installation left unfinished may come from NodeSource: the completion reads
// every source's indexes on disk (no refresh), with the operation's proxy and
// download settings, and the steps after it read debian.sources alone again.
func TestToolsUpdateCompletesInterruptedPackagesFromEverySource(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the maintenance script runs in Debian")
	}
	dir := t.TempDir()
	sources := filepath.Join(dir, "sources.list.d")
	if err := os.Mkdir(sources, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, entry := range map[string]string{
		"debian.sources":  "Types: deb\nURIs: https://deb.debian.org/debian\nSuites: trixie\nComponents: main\n",
		"nodesource.list": "deb https://deb.nodesource.com/node_24.x nodistro main\n",
	} {
		if err := os.WriteFile(filepath.Join(sources, name), []byte(entry), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	commands := map[string]string{
		"sudo": "#!/bin/sh\nexec \"$@\"\n",
		"dpkg": "#!/bin/sh\n[ \"$1\" = --audit ] && echo 'nodejs  JavaScript runtime'\nexit 0\n",
		// Each call's command and the sources its configuration selects; the
		// download's look at the list (cage_apt_fetch) changes nothing.
		"apt-get": `#!/bin/sh
case " $* " in *" check "*) exit 100;; *" --print-uris "*) exit 0;; esac
case " $* " in *" --simulate "*) step=simulate;; *" --fix-broken "*) step=complete;; *) step=other;; esac
config=${APT_CONFIG:-}
if [ "$1" = -c ]; then config=$2; fi
printf '%s %s\n' "$step" "$(grep '^Dir::Etc::source' "$config" | tr '\n' ' ')" >> "$FIXTURE/calls"
grep -q '^Acquire::http::Proxy ' "$config" || echo "$step without the proxy" >> "$FIXTURE/calls"
`,
	}
	for name, body := range commands {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := fmt.Sprintf("cage_apt_sources_dir=%q\ncage_refresh_apt_sources\n", sources) + cage.ToolInstallPrelude() +
		"\ncage_complete_interrupted_packages\nsudo env APT_CONFIG=\"$CAGE_APT_CONFIG\" apt-get install -y xsettingsd\n"
	cmd := exec.Command("bash", "-se")
	cmd.Stdin = strings.NewReader(maintenanceScript(script, "fixture", false))
	cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "FIXTURE="+dir, "HOME="+dir)
	out, err := cmd.CombinedOutput()
	calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
	lines := strings.Split(strings.TrimSpace(string(calls)), "\n")
	for i := range lines {
		lines[i] = strings.TrimSpace(lines[i])
	}
	if err != nil || len(lines) != 3 || lines[0] != "simulate" || lines[1] != "complete" || !strings.HasPrefix(lines[2], "other Dir::Etc::sourceparts ") || !strings.Contains(lines[2], `Dir::Etc::sourcelist "-";`) {
		t.Fatalf("calls:\n%s\nerr %v: %s", calls, err, out)
	}
}

// Other applications' sources stay out of an operation that is not theirs;
// the Claude Desktop installer adds its own source back.
func TestMaintenanceScriptScopesThirdPartyDesktopAppAPTSources(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the installer Bash script runs in the Linux guest, not the Windows host")
	}
	shell, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	root := t.TempDir()
	sourcesDir := root + "/sources.list.d"
	appsDir := root + "/desktop-apps"
	codexID := desktopAppInstance("codex-app", "codex")
	otherID := desktopAppInstance("other-app", "other")
	if err := os.MkdirAll(sourcesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(appsDir+"/"+codexID, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"debian.sources":                   "Types: deb\n",
		"desktop-app-" + codexID + ".list": "deb https://persistent.oaistatic.com/codex-app-prod/linux/deb stable main\n",
		"openai-vendor.list":               "deb https://persistent.oaistatic.com/codex-app-prod/linux/deb stable main\n",
		"desktop-app-" + otherID + ".list": "deb https://other.example.test/deb stable main\n",
	} {
		if err := os.WriteFile(sourcesDir+"/"+name, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	record := fmt.Sprintf(`{"vendor_files":[%q]}`, sourcesDir+"/openai-vendor.list")
	if err := os.WriteFile(appsDir+"/"+codexID+"/app.json", []byte(record), 0o644); err != nil {
		t.Fatal(err)
	}
	script := fmt.Sprintf(`cage_apt_sources_dir=%q
cage_desktop_apps_dir=%q
cage_refresh_apt_sources
dir=$(sed -n 's/^Dir::Etc::sourceparts "\(.*\)";$/\1/p' "$CAGE_APT_CONFIG")
ls -1 "$dir" | sort | tr '\n' ','
printf '\n'
printf 'deb https://downloads.claude.ai/claude-desktop/apt/stable stable main\n' > "$cage_apt_sources_dir/claude-desktop.list"
cage_refresh_apt_sources claude-desktop.list
ls -1 "$dir" | sort | tr '\n' ','
printf '\n'
`, sourcesDir, appsDir)
	cmd := exec.Command(shell, "-se")
	cmd.Stdin = strings.NewReader(maintenanceScriptWithAPTScope(script, "fixture-token", false, ""))
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("general maintenance failed: %v\n%s", err, out)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) != 2 || lines[0] != "debian.sources," || lines[1] != "claude-desktop.list,debian.sources," {
		t.Fatalf("unexpected filtered sources for general maintenance: %q", out)
	}
	codexScript := fmt.Sprintf(`cage_apt_sources_dir=%q
cage_desktop_apps_dir=%q
cage_refresh_apt_sources
dir=$(sed -n 's/^Dir::Etc::sourceparts "\(.*\)";$/\1/p' "$CAGE_APT_CONFIG")
ls -1 "$dir" | sort | tr '\n' ','
`, sourcesDir, appsDir)
	cmd = exec.Command(shell, "-se")
	cmd.Stdin = strings.NewReader(maintenanceScriptWithAPTScope(codexScript, "fixture-token", false, codexID))
	out, err = cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("codex maintenance failed: %v\n%s", err, out)
	}
	want := "claude-desktop.list,debian.sources,desktop-app-" + codexID + ".list,openai-vendor.list,"
	if got := strings.TrimSpace(string(out)); got != want {
		t.Fatalf("codex filtered sources = %q, want %q", got, want)
	}
}

// The install proxy's refusal stays the reason when the APT command that
// stopped was answered 403; an earlier refusal does not replace another
// failure's reason.
func TestMaintenanceKeepsInstallProxyRefusal(t *testing.T) {
	cause := errors.New("exit status 1")
	refused := "E: Failed to fetch https://blocked.example/x  403  Not a Cage software source\n" +
		"APT_FAILED exit=100 command=apt-get update\n"
	f := maintenanceSourceRefused(cause, []string{"blocked.example:443"}, refused)
	if f == nil || f.Error() != "安装或更新环境软件失败，原因是安装代理没有放行 blocked.example:443。解决建议：检查软件源或插件的下载地址是否变更后重试。" {
		t.Fatalf("refusal not kept: %v", f)
	}
	other := "E: Failed to fetch https://blocked.example/x  403  Not a Cage software source\n" +
		"APT_FAILED exit=100 command=apt-get update\n" +
		"E: Failed to fetch https://deb.debian.org/x  Connection timed out\n" +
		"APT_FAILED exit=100 command=apt-get install -y git\n"
	if f := maintenanceSourceRefused(cause, []string{"blocked.example:443"}, other); f != nil {
		t.Fatalf("an earlier refusal replaced the later failure: %v", f)
	}
	if f := maintenanceSourceRefused(cause, nil, refused); f != nil {
		t.Fatalf("a 403 without a refusal by the proxy: %v", f)
	}
}
