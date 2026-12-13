package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A VM killed while dpkg unpacked code-server left it half installed
// (iHR). The environment still started, but every later 更新环境工具 failed
// at its first apt-get: "The package code-server needs to be reinstalled, but
// I can't find an archive for it" (exit-during-update check K2 and Q3). The
// update unpacks Cage's verified .deb over it before APT runs.
func TestUpdateReinstallsAHalfInstalledToolPackageFromItsVerifiedDeb(t *testing.T) {
	skipGuestScriptOnWindows(t)
	for _, tc := range []struct {
		name               string
		codeServer, gh     string // dpkg's status abbreviation; "" not installed
		cached             bool   // the .deb the cut-off unpack came from is still there
		dpkgFails          bool
		wantReinstall      []string
		wantDownload, fail bool
	}{
		{name: "code-server cut off in its unpack", codeServer: "iHR", gh: "ii ", cached: true, wantReinstall: []string{"code-server.deb"}},
		{name: "gh half installed, its .deb gone", codeServer: "ii ", gh: "iHR", wantReinstall: []string{"gh.deb"}, wantDownload: true},
		{name: "reinstall required without the half-installed state", codeServer: "iUR", gh: "ii ", cached: true, wantReinstall: []string{"code-server.deb"}},
		{name: "nothing interrupted", codeServer: "ii ", gh: "ii ", cached: true},
		// Unpacked or half-configured packages are dpkg --configure -a's.
		{name: "only unconfigured", codeServer: "iU ", gh: "iF ", cached: true},
		{name: "not installed", cached: true},
		{name: "the reinstall fails", codeServer: "iHR", gh: "ii ", cached: true, dpkgFails: true, wantReinstall: []string{"code-server.deb"}, fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			audit := filepath.Join(dir, "audit")
			commands := map[string]string{
				"sudo":  "#!/bin/sh\nexec \"$@\"\n",
				"flock": "#!/bin/sh\nexit 0\n",
				"sleep": "#!/bin/sh\nexit 0\n",
				"dpkg": `#!/bin/sh
case "$1" in
  --print-architecture) echo amd64 ;;
  -i) shift; echo "dpkg -i $*" >> "$AUDIT"; exit "$DPKG_STATUS" ;;
  *) exit 1 ;;
esac
`,
				"dpkg-query": `#!/bin/sh
for last; do :; done
case "$last" in
  code-server) state="$CODE_SERVER_STATE" ;;
  gh) state="$GH_STATE" ;;
esac
[ -n "$state" ] || exit 1
printf '%s' "$state"
`,
				"apt-get": "#!/bin/sh\necho \"apt-get $*\" >> \"$AUDIT\"\nexit 100\n",
				"curl": `#!/bin/sh
echo "curl fetch" >> "$AUDIT"
while [ "$#" -gt 0 ]; do
  case "$1" in -o) shift; artifact="$1";; esac
  shift
done
printf verified > "$artifact"
printf 200
`,
				"sha256sum": "#!/bin/sh\nread checksum artifact\ntest \"$(cat \"$artifact\")\" = verified\n",
			}
			for name, body := range commands {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
					t.Fatal(err)
				}
			}
			script := "set -euo pipefail\n" + ToolInstallPrelude() + `
if [ -n "$CACHED" ]; then
  for f in "$CAGE_CODE_SERVER_AMD64_SHA256/code-server.deb" "$CAGE_GH_AMD64_SHA256/gh.deb"; do
    mkdir -p "$HOME/.cache/tool-downloads/${f%/*}"
    printf verified > "$HOME/.cache/tool-downloads/$f"
  done
fi
cage_repair_tool_packages
echo repaired
`
			cached, status := "", "0"
			if tc.cached {
				cached = "1"
			}
			if tc.dpkgFails {
				status = "1"
			}
			cmd := exec.Command("bash", "-c", script)
			cmd.Env = append(os.Environ(), "HOME="+dir, "PATH="+dir+":"+os.Getenv("PATH"), "AUDIT="+audit,
				"CODE_SERVER_STATE="+tc.codeServer, "GH_STATE="+tc.gh, "CACHED="+cached, "DPKG_STATUS="+status)
			out, err := cmd.CombinedOutput()
			if tc.fail != (err != nil) || tc.fail == strings.Contains(string(out), "repaired") {
				t.Fatalf("err = %v, want failure %v: %s", err, tc.fail, out)
			}
			data, _ := os.ReadFile(audit)
			log := string(data)
			if strings.Contains(log, "apt-get") {
				t.Fatalf("APT ran on a half-installed package:\n%s", log)
			}
			if got := strings.Count(log, "dpkg -i "); got != len(tc.wantReinstall) {
				t.Fatalf("%d reinstalls, want %v:\n%s", got, tc.wantReinstall, log)
			}
			for _, deb := range tc.wantReinstall {
				sum := map[string]string{"code-server.deb": "CAGE_CODE_SERVER_AMD64_SHA256", "gh.deb": "CAGE_GH_AMD64_SHA256"}[deb]
				want := "dpkg -i " + filepath.ToSlash(filepath.Join(dir, ".cache", "tool-downloads", toolVersionValue(t, sum), deb))
				if !strings.Contains(log, want) {
					t.Fatalf("missing %q in:\n%s", want, log)
				}
				if !strings.Contains(string(out), "left half installed") {
					t.Fatalf("the repair is not in the log: %s", out)
				}
			}
			if tc.wantDownload != strings.Contains(log, "curl fetch") {
				t.Fatalf("download = %v, want %v:\n%s", strings.Contains(log, "curl fetch"), tc.wantDownload, log)
			}
		})
	}
}

// The repair comes before the update's first apt-get, which is what a
// half-installed package without an archive blocks.
func TestUpdateRepairsToolPackagesBeforeAPTRuns(t *testing.T) {
	script := ToolsUpdateScript()
	call := strings.Index(script, "\ncage_repair_tool_packages\n")
	if call < 0 {
		t.Fatal("the update script does not repair half-installed tool packages")
	}
	steps := strings.Index(script, "echo 'CAGE_STEP sources'")
	for _, apt := range []string{"apt-get update </dev/null", "\ncage_install_chromium\n", "apt-get install -y --no-install-recommends python3-xlib"} {
		at := strings.LastIndex(script, apt)
		if at < 0 || at < call {
			t.Errorf("%q runs before the repair (or is missing)", apt)
		}
	}
	if steps < 0 || call < steps {
		t.Error("the repair runs before the sources step begins")
	}
}

func toolVersionValue(t *testing.T, name string) string {
	t.Helper()
	for _, line := range strings.Split(toolVersions, "\n") {
		if key, value, ok := strings.Cut(line, "="); ok && key == name {
			return strings.Trim(value, `"'`)
		}
	}
	t.Fatalf("%s is not in the tool versions", name)
	return ""
}
