package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A package whose first installation was cut off while dpkg unpacked it
// blocks APT once no source has it. It is removed, with the files dpkg was
// still unpacking; one that was installed before, one APT can put back, and
// the tools the update repairs itself stay.
func TestCutOffFirstInstallationsAreRemoved(t *testing.T) {
	bash := guestBash(t)
	// Bash's own find: on Windows another one comes first in the PATH.
	if out, err := exec.Command(bash, "-c", "find . -maxdepth 0 -printf ''").CombinedOutput(); err != nil {
		t.Skipf("the script runs with GNU find in the Linux guest: %v %s", err, out)
	}
	const fetched = "        500 https://packages.example.net stable/main amd64 Packages\n"
	table := func(version, source string) string {
		return "vendor-app:\n  Installed: 2.0\n  Candidate: 2.0\n  Version table:\n" + version + source
	}
	here := " *** 2.0 100\n"
	record := "        100 /var/lib/dpkg/status\n"
	for _, tc := range []struct {
		name, pkg, state, list, policy, named string
		locked, then                          string
		removed                               bool
	}{
		{name: "its source is gone", state: "iHR", policy: table(here, record), removed: true},
		{name: "a source has it", state: "iHR", policy: table(here, fetched+record)},
		{name: "a source has it and the caller installs it afresh", state: "iHR", policy: table(here, fetched+record), named: "vendor-app", removed: true},
		{name: "a source has only an older one", state: "iHR", policy: table(here, record+"     1.0 500\n"+fetched), removed: true},
		{name: "a source has a newer one", state: "iHR", policy: strings.Replace(table("     3.0 500\n"+fetched+here, record), "Candidate: 2.0", "Candidate: 3.0", 1)},
		{name: "APT does not answer", state: "iHR"},
		{name: "an update of it was cut off", state: "iHR", list: "vendor-app.list", policy: table(here, record), named: "vendor-app"},
		{name: "an update of it was cut off, by processor", state: "iHR", list: "vendor-app:amd64.list", policy: table(here, record)},
		{name: "not configured yet", state: "iU", policy: table(here, record), named: "vendor-app"},
		{name: "installed", state: "ii", policy: table(here, record), named: "vendor-app"},
		{name: "removed, its settings left", state: "rc", policy: table(here, record), named: "vendor-app"},
		{name: "code-server", pkg: "code-server", state: "iHR", policy: table(here, record)},
		{name: "gh", pkg: "gh", state: "iHR", policy: table(here, record)},
		{name: "the dpkg that was cut off has not ended yet", state: "iHR", policy: table(here, record), locked: "2", removed: true},
		{name: "another package manager finished installing it", state: "iHR", policy: table(here, record), locked: "2", then: "ii"},
		{name: "another package manager runs", state: "iHR", policy: table(here, record), locked: "9"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if runtime.GOOS == "windows" && strings.Contains(tc.list, ":") {
				t.Skip("a colon cannot be in a file name on Windows")
			}
			root := filepath.ToSlash(t.TempDir())
			pkg := tc.pkg
			if pkg == "" {
				pkg = "vendor-app"
			}
			for name, body := range map[string]string{
				"opt/vendor/data.pak.dpkg-new": "half", "opt/vendor/run.dpkg-new": "half", "opt/vendor/run.dpkg-tmp": "before", "opt/vendor/run": "after",
				"var/lib/dpkg/info/other.list": "", "usr/bin/keep": "x",
			} {
				path := filepath.Join(root, name)
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if tc.list != "" {
				if err := os.WriteFile(filepath.Join(root, "var/lib/dpkg/info", tc.list), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			script := "set -euo pipefail\n" + ToolInstallPrelude() + `
sudo() { "$@"; }
env() { while [[ $1 == *=* ]]; do shift; done; "$@"; }
timeout() { shift 3; "$@"; }
sleep() { :; }
dpkg-query() {
  if [[ $2 == *binary:Package* ]]; then printf 'apt ii \n%s %s \nzlib1g ii \n' "$PACKAGE" "$STATE"; return; fi
  if [[ $3 != "$PACKAGE" ]]; then return 1; fi
  if [[ -n $THEN && -e $DPKG_ROOT/requests && $(wc -l < "$DPKG_ROOT/requests") -ge $LOCKED ]]; then STATE=$THEN; fi
  printf '%-3s' "$STATE"
}
dpkg() {
  printf 'dpkg %s\n' "$*" >> "$DPKG_ROOT/requests"
  if (( $(wc -l < "$DPKG_ROOT/requests") <= ${LOCKED:-0} )); then
    echo 'dpkg: error: dpkg frontend lock was locked by another process with pid 812' >&2
    return 2
  fi
}
apt-cache() { if [[ -z $POLICY ]]; then return 100; fi; printf '%s' "$POLICY"; }
cage_remove_cut_installations "$NAMED"
echo went-on
`
			cmd := exec.Command(bash, "-s")
			cmd.Stdin = strings.NewReader(script)
			cmd.Env = append(os.Environ(), "HOME="+root, "DPKG_ROOT="+root, "PACKAGE="+pkg, "STATE="+tc.state, "POLICY="+tc.policy, "NAMED="+tc.named, "LOCKED="+tc.locked, "THEN="+tc.then)
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.HasSuffix(string(out), "went-on\n") {
				t.Fatalf("%v: %s", err, out)
			}
			requests, _ := os.ReadFile(filepath.Join(root, "requests"))
			want := "dpkg --purge --force-remove-reinstreq " + pkg + "\n"
			if tc.then != "" {
				if got := strings.Count(string(requests), "\n"); got != 2 {
					t.Fatalf("dpkg was asked %d times, the last one for a package that is installed\n%s", got, out)
				}
			} else if tried := tc.removed || tc.locked != ""; strings.HasSuffix(string(requests), want) != tried || !tried && len(requests) > 0 {
				t.Fatalf("dpkg was asked for %q, want a removal: %v\n%s", requests, tried, out)
			}
			read := func(name string) string {
				data, _ := os.ReadFile(filepath.Join(root, name))
				return string(data)
			}
			if tc.removed && (read("opt/vendor/data.pak.dpkg-new") != "" || read("opt/vendor/run") != "before" || read("opt/vendor/run.dpkg-tmp") != "") ||
				!tc.removed && (read("opt/vendor/data.pak.dpkg-new") != "half" || read("opt/vendor/run") != "after") || read("usr/bin/keep") != "x" {
				t.Fatalf("the files dpkg was unpacking: new %q, run %q", read("opt/vendor/data.pak.dpkg-new"), read("opt/vendor/run"))
			}
		})
	}
}
