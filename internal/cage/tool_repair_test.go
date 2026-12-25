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
	for _, apt := range []string{"\ncage_apt_get update\n", "\ncage_install_chromium\n", "cage_apt_get install -y --no-install-recommends python3-xlib"} {
		at := strings.LastIndex(script, apt)
		if at < 0 || at < call {
			t.Errorf("%q runs before the repair (or is missing)", apt)
		}
	}
	if steps < 0 || call < steps {
		t.Error("the repair runs before the sources step begins")
	}
	// Completing repository packages needs the indexes apt-get update fetched.
	complete := strings.Index(script, "\ncage_complete_interrupted_packages\n")
	if complete < 0 || complete < strings.LastIndex(script, "\ncage_apt_get update\n") || complete > strings.LastIndex(script, "\ncage_install_chromium\n") {
		t.Error("interrupted repository packages are not completed between apt-get update and the Chromium step")
	}
	// A package without a source, whose first installation was cut off, would
	// stop the completion: it goes before.
	if cut := strings.Index(script, "\ncage_remove_cut_installations\n"); cut < strings.LastIndex(script, "\ncage_apt_get update\n") || cut > complete {
		t.Error("cut-off first installations are not removed between apt-get update and the completion")
	}
	// What the update wrote outside dpkg is on disk before the update reports done.
	if claude, sync := strings.LastIndex(script, "\ncage_install_tool claude\n"), strings.LastIndex(script, "\nsync\n"); claude < 0 || sync < claude {
		t.Error("the update does not sync after installing Claude Code")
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

// A VM killed while dpkg unpacked chromium left it half installed with
// chromium-common still old; every apt-get install naming chromium then
// stopped at "Unmet dependencies" (exit-during-update check K4). The update
// lets APT complete such a state first, only when dpkg or APT reports it,
// and refuses before changing anything when the completion would remove a
// package.
func TestUpdateCompletesInterruptedPackagesWithoutRemovingAny(t *testing.T) {
	skipGuestScriptOnWindows(t)
	const plan = "NOTE: This is only a simulation!\nInst chromium-common [156~old] (156 Debian-Security:13/stable-security [amd64])\nInst chromium [156~old] (156 Debian-Security:13/stable-security [amd64])\nConf chromium-common (156)\nConf chromium (156)\n"
	for _, tc := range []struct {
		name          string
		audit         string // dpkg --audit
		check         string // apt-get check's exit status
		plan          string
		wantSimulate  bool
		wantComplete  bool
		fail          bool
		wantRemovesIn string
	}{
		{name: "nothing unfinished", check: "0"},
		{name: "chromium half installed", audit: "chromium web browser\n", check: "100", plan: plan, wantSimulate: true, wantComplete: true},
		{name: "only APT sees it", check: "100", plan: plan, wantSimulate: true, wantComplete: true},
		{name: "the completion would remove packages", audit: "chromium web browser\n", check: "100", wantSimulate: true, fail: true,
			plan: plan + "Remv chromium-l10n [156~old]\nRemv xsettingsd [1.0.2-1]\n", wantRemovesIn: "APT_FIX_REMOVES chromium-l10n xsettingsd"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			audit := filepath.Join(dir, "audit")
			commands := map[string]string{
				"sudo": "#!/bin/sh\nexec \"$@\"\n",
				"dpkg": "#!/bin/sh\n[ \"$1\" = --audit ] || exit 1\nprintf '%s' \"$DPKG_AUDIT\"\n",
				"apt-get": `#!/bin/sh
case " $* " in
  *" check "*) echo check >> "$AUDIT"; exit "$APT_CHECK" ;;
  *" --simulate "*) echo "simulate $*" >> "$AUDIT"; printf '%s' "$APT_PLAN" ;;
  *) echo "apt-get $*" >> "$AUDIT" ;;
esac
`,
			}
			for name, body := range commands {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
					t.Fatal(err)
				}
			}
			cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+ToolInstallPrelude()+"\ncage_complete_interrupted_packages\necho completed\n")
			cmd.Env = append(os.Environ(), "HOME="+dir, "PATH="+dir+":"+os.Getenv("PATH"), "AUDIT="+audit,
				"DPKG_AUDIT="+tc.audit, "APT_CHECK="+tc.check, "APT_PLAN="+tc.plan)
			out, err := cmd.CombinedOutput()
			if tc.fail != (err != nil) || tc.fail == strings.Contains(string(out), "completed") {
				t.Fatalf("err = %v, want failure %v: %s", err, tc.fail, out)
			}
			data, _ := os.ReadFile(audit)
			log := string(data)
			if strings.Contains(log, "simulate ") != tc.wantSimulate {
				t.Fatalf("simulated = %v, want %v:\n%s", !tc.wantSimulate, tc.wantSimulate, log)
			}
			completed := strings.Contains(log, "apt-get ")
			if completed != tc.wantComplete {
				t.Fatalf("completed = %v, want %v:\n%s", completed, tc.wantComplete, log)
			}
			if completed {
				for _, flag := range []string{"install --fix-broken", "--no-remove", "--no-install-recommends", "-y"} {
					if !strings.Contains(log, flag) {
						t.Fatalf("the completion lacks %s:\n%s", flag, log)
					}
				}
			}
			if tc.wantRemovesIn != "" && !strings.Contains(string(out), tc.wantRemovesIn) {
				t.Fatalf("missing %q: %s", tc.wantRemovesIn, out)
			}
		})
	}
}
