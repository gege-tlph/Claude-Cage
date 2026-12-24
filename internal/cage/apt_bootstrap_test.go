package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAPTBootstrapUpgradeFailureAndRetry(t *testing.T) {
	skipGuestScriptOnWindows(t)
	for _, tc := range []struct {
		mode     string
		installs int
		fail     bool
	}{
		{"current", 0, false},
		{"upgrade", 1, false},
		{"unconfigured", 1, false},
		{"no-utils", 1, false},
		{"stale-candidate", 1, true},
		{"download-failure", 1, true},
		{"interrupted", 3, false},
		{"offline", 3, true},
		{"mixed", 1, true},
		{"http-error", 1, true},
		{"dpkg-failure", 1, true},
		{"lock-held", 1, true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			mode := tc.mode
			dir := t.TempDir()
			version := "3.0.3"
			if mode == "current" {
				version = "3.0.4"
			}
			os.WriteFile(filepath.Join(dir, "version"), []byte(version), 0600)
			os.WriteFile(filepath.Join(dir, "os-release"), []byte("ID=debian\nVERSION_ID=13\n"), 0600)
			os.WriteFile(filepath.Join(dir, "sentinel"), []byte("personal data stays"), 0600)
			commands := map[string]string{
				"sudo": "#!/bin/sh\nexec \"$@\"\n",
				"dpkg-query": `#!/bin/sh
case "$*" in
 *apt-utils*)
  case "$MODE" in no-utils) exit 1;; unconfigured) echo 'install ok unpacked';; *) echo 'install ok installed';; esac;;
 *) cat "$FIXTURE/version";;
esac
`,
				"dpkg": `#!/bin/sh
[ "$2" != 3.0.3 ]
`,
				"apt-get": `#!/bin/sh
printf '%s\n' "$*" >> "$FIXTURE/requests"
case "$*" in
 *Acquire::Retries=0*) ;; *) exit 92;;
esac
case "$*" in
 *'install '*)
  [ "$MODE" != download-failure ] || exit 100
  case "$MODE" in
   interrupted|offline|mixed|http-error)
    reason='OpenSSL error: error:0A000126:SSL routines::unexpected eof while reading'
    case "$MODE:$(grep -c 'install ' "$FIXTURE/requests")" in
     interrupted:2) reason='Connection timed out';;
     interrupted:3) echo 3.0.4 > "$FIXTURE/version"; exit 0;;
     http-error:*) reason='403  Connection timed out';;
    esac
    echo "E: Failed to fetch https://deb.debian.org/apt.deb  $reason" >&2
    if [ "$MODE" = mixed ]; then
      echo 'E: Failed to fetch https://deb.debian.org/apt-utils.deb  Hash Sum mismatch' >&2
    fi
    echo 'E: Unable to fetch some archives, maybe run apt-get update or try with --fix-missing?' >&2
    exit 100;;
   dpkg-failure)
    echo 'E: Sub-process /usr/bin/dpkg returned an error code (1)' >&2
    exit 100;;
   lock-held)
    echo 'E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812 (unattended-upgr)' >&2
    echo 'E: Unable to acquire the dpkg frontend lock (/var/lib/dpkg/lock-frontend), is another process using it?' >&2
    exit 100;;
  esac
  [ "$MODE" = stale-candidate ] || echo 3.0.4 > "$FIXTURE/version";;
esac
`,
			}
			for name, body := range commands {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.ReplaceAll(APTBootstrapScript, ". /etc/os-release", ". \"$FIXTURE/os-release\"")
			run := func() ([]byte, error) {
				cmd := exec.Command("sh", "-c", script+"\nprintf continued >> \"$FIXTURE/continued\"\n")
				cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "FIXTURE="+dir, "MODE="+mode, "TMPDIR="+dir)
				return cmd.CombinedOutput()
			}
			out, err := run()
			requests, _ := os.ReadFile(filepath.Join(dir, "requests"))
			if got := strings.Count(string(requests), "install "); got != tc.installs {
				t.Fatalf("got %d install attempts, want %d: %s", got, tc.installs, out)
			}
			if !tc.fail && strings.Contains(string(out), "APT_FAILED") {
				t.Fatalf("reported a stale error after recovery: %s", out)
			}
			if tc.fail {
				if err == nil {
					t.Fatalf("failure continued: %s", out)
				}
				if mode != "stale-candidate" && strings.Count(string(out), "APT_FAILED exit=100 command=apt-get install ") != 1 {
					t.Fatalf("failed bootstrap did not report its APT command: %s", out)
				}
				// APT waited for the lock as long as it was given; no other
				// failure claims a wait.
				if strings.Contains(string(out), "APT_LOCK_WAIT seconds=") != (mode == "lock-held") {
					t.Fatalf("lock wait evidence: %s", out)
				}
				if _, err := os.Stat(filepath.Join(dir, "continued")); !os.IsNotExist(err) {
					t.Fatal("continued after failed bootstrap")
				}
				mode = "upgrade"
				if out, err := run(); err != nil {
					t.Fatalf("retry failed: %v %s", err, out)
				}
			} else if err != nil {
				t.Fatalf("%v %s", err, out)
			}
			if mode == "current" && len(requests) != 0 {
				t.Fatal("current version used network")
			}
			if strings.Contains(string(requests), "apt-utils") && (mode == "unconfigured" || mode == "no-utils") {
				t.Fatal("upgraded uninstalled apt-utils")
			}
			if data, _ := os.ReadFile(filepath.Join(dir, "sentinel")); string(data) != "personal data stays" {
				t.Fatal("personal data changed")
			}
		})
	}
}

func TestAPTBootstrapPrefersHTTPSAndFallsBackToHTTP(t *testing.T) {
	skipGuestScriptOnWindows(t)
	for _, tc := range []struct {
		mode, want string
		ok         bool
	}{
		{"https-only-network", "https\n", true},
		{"missing-translation", "https\n", true},
		{"http-only-network", "https\nhttp\n", true},
		{"no-ca-bundle", "http\n", true},
		{"offline", "https\nhttp\n", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "version"), []byte("3.0.3"), 0600)
			os.WriteFile(filepath.Join(dir, "os-release"), []byte("ID=debian\nVERSION_ID=13\n"), 0600)
			if tc.mode != "no-ca-bundle" {
				os.WriteFile(filepath.Join(dir, "ca.crt"), []byte("bundle"), 0600)
			}
			commands := map[string]string{
				"sudo":       "#!/bin/sh\nexec \"$@\"\n",
				"dpkg-query": "#!/bin/sh\ncat \"$FIXTURE/version\"\n",
				"dpkg":       "#!/bin/sh\n[ \"$2\" != 3.0.3 ]\n",
				"apt-get": `#!/bin/sh
for arg; do
  case "$arg" in Dir::Etc::sourcelist=*) list=${arg#Dir::Etc::sourcelist=};; esac
done
case "$(cat "$list")" in
 *' https://deb.debian.org/'*) scheme=https;;
 *' http://deb.debian.org/'*) scheme=http;;
 *) exit 91;;
esac
case "$*" in
 *' update')
  printf '%s\n' "$scheme" >> "$FIXTURE/updates"
  case "$MODE:$scheme" in
   missing-translation:*)
    case " $* " in
     *' Acquire::Languages=none '*) ;;
     *) echo "404 Translation-en" >&2; exit 100;;
    esac;;
   offline:*|https-only-network:http|http-only-network:https) echo "Connection failed" >&2; exit 100;;
  esac;;
 *'install '*) echo 3.0.4 > "$FIXTURE/version";;
esac
`,
			}
			for name, body := range commands {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.ReplaceAll(APTBootstrapScript, ". /etc/os-release", ". \"$FIXTURE/os-release\"")
			script = strings.ReplaceAll(script, "/etc/ssl/certs/ca-certificates.crt", "$FIXTURE/ca.crt")
			cmd := exec.Command("sh", "-c", script+"\nprintf continued >> \"$FIXTURE/continued\"\n")
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "FIXTURE="+dir, "MODE="+tc.mode, "TMPDIR="+dir)
			out, err := cmd.CombinedOutput()
			updates, _ := os.ReadFile(filepath.Join(dir, "updates"))
			_, continued := os.Stat(filepath.Join(dir, "continued"))
			if string(updates) != tc.want || (err == nil) != tc.ok || (continued == nil) != tc.ok {
				t.Fatalf("sources tried %q, err %v: %s", updates, err, out)
			}
			if tc.ok && strings.Contains(string(out), "APT_FAILED") {
				t.Fatalf("recovered fallback emitted stale APT_FAILED marker: %s", out)
			}
			if !tc.ok && !strings.Contains(string(out), "APT_FAILED exit=100 command=apt-get update") {
				t.Fatalf("failed bootstrap did not report its APT command: %s", out)
			}
		})
	}
}

func TestAPTBootstrapFinishesInterruptedPackageInstallation(t *testing.T) {
	skipGuestScriptOnWindows(t)
	for _, mode := range []string{"interrupted", "clean", "repair-fails"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "os-release"), []byte("ID=debian\nVERSION_ID=13\n"), 0600)
			os.MkdirAll(filepath.Join(dir, "updates"), 0700)
			if mode != "clean" {
				os.WriteFile(filepath.Join(dir, "updates", "0001"), nil, 0600)
			}
			commands := map[string]string{
				"sudo":       "#!/bin/sh\nexec \"$@\"\n",
				"dpkg-query": "#!/bin/sh\necho 3.0.4\n",
				"dpkg": `#!/bin/sh
case "$*" in
 '--configure -a')
  printf 'configure\n' >> "$FIXTURE/requests"
  [ "$MODE" != repair-fails ] || exit 1
  rm -f "$FIXTURE"/updates/*;;
esac
`,
				"apt-get": "#!/bin/sh\nprintf 'apt-get %s\\n' \"$*\" >> \"$FIXTURE/requests\"\n",
			}
			for name, body := range commands {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
					t.Fatal(err)
				}
			}
			script := strings.ReplaceAll(APTBootstrapScript, ". /etc/os-release", ". \"$FIXTURE/os-release\"")
			script = strings.ReplaceAll(script, "/var/lib/dpkg/updates", "$FIXTURE/updates")
			cmd := exec.Command("sh", "-c", script+"\nprintf continued >> \"$FIXTURE/requests\"\n")
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "FIXTURE="+dir, "MODE="+mode, "TMPDIR="+dir)
			out, err := cmd.CombinedOutput()
			requests, _ := os.ReadFile(filepath.Join(dir, "requests"))
			want := map[string]string{"interrupted": "configure\ncontinued", "clean": "continued", "repair-fails": "configure\n"}[mode]
			if string(requests) != want || (err != nil) != (mode == "repair-fails") {
				t.Fatalf("requests %q, err %v: %s", requests, err, out)
			}
		})
	}
}

// Issue #1448: the journal replay waits a bounded time for another package
// manager holding dpkg's lock, never touching the lock, and stops at once on any
// other dpkg failure. Both failures leave the marker the host classifies.
func TestAPTBootstrapWaitsBoundedForHeldDpkgLock(t *testing.T) {
	skipGuestScriptOnWindows(t)
	for _, tc := range []struct {
		mode  string
		calls string
		ok    bool
	}{
		{"lock-clears", "configure\nconfigure\n", true},
		{"tools-update", "configure\nconfigure\n", true},
		{"lock-persists", "configure\nconfigure\nconfigure\n", false},
		{"broken", "configure\n", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "os-release"), []byte("ID=debian\nVERSION_ID=13\n"), 0600)
			os.MkdirAll(filepath.Join(dir, "updates"), 0700)
			os.WriteFile(filepath.Join(dir, "updates", "0001"), nil, 0600)
			os.WriteFile(filepath.Join(dir, "lock-frontend"), []byte("held"), 0600)
			commands := map[string]string{
				"sudo":       "#!/bin/sh\nexec \"$@\"\n",
				"dpkg-query": "#!/bin/sh\necho 3.0.4\n",
				"sleep":      "#!/bin/sh\nexit 0\n",
				"dpkg": `#!/bin/sh
[ "$*" = '--configure -a' ] || exit 0
printf 'configure\n' >> "$FIXTURE/requests"
n=$(wc -l < "$FIXTURE/requests")
case "$MODE" in
 lock-clears|tools-update) [ "$n" -ge 2 ] && { rm -f "$FIXTURE"/updates/*; exit 0; };;
 broken) echo 'dpkg: error processing package openbox (--configure):' >&2; exit 1;;
esac
echo 'dpkg: error: dpkg frontend lock was locked by /usr/bin/unattended-upgrade process with pid 812' >&2
exit 2
`,
			}
			for name, body := range commands {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0755); err != nil {
					t.Fatal(err)
				}
			}
			script, shell := APTBootstrapScript, "sh"
			if tc.mode == "tools-update" {
				// An explicit tools update repairs all pending packages even
				// with an empty updates journal. Stop at the end of bootstrap.
				if err := os.Remove(filepath.Join(dir, "updates", "0001")); err != nil {
					t.Fatal(err)
				}
				tools, _, ok := strings.Cut(ToolsUpdateScript(), "\nCAGE_APT_BOOTSTRAP\n")
				if !ok {
					t.Fatal("tools update missing bootstrap")
				}
				script, shell = tools+"\nCAGE_APT_BOOTSTRAP\n", "bash"
			}
			script = strings.ReplaceAll(script, ". /etc/os-release", ". \"$FIXTURE/os-release\"")
			script = strings.ReplaceAll(script, "/var/lib/dpkg/updates", "$FIXTURE/updates")
			script = strings.Replace(script, "lock_wait=300", "lock_wait=10", 1)
			cmd := exec.Command(shell, "-c", script+"\nprintf continued >> \"$FIXTURE/continued\"\n")
			cmd.Env = append(os.Environ(), "HOME="+dir, "PATH="+dir+":"+os.Getenv("PATH"), "FIXTURE="+dir, "MODE="+tc.mode, "TMPDIR="+dir)
			out, err := cmd.CombinedOutput()
			requests, _ := os.ReadFile(filepath.Join(dir, "requests"))
			_, continued := os.Stat(filepath.Join(dir, "continued"))
			if string(requests) != tc.calls || (err == nil) != tc.ok || (continued == nil) != tc.ok {
				t.Fatalf("calls %q, err %v: %s", requests, err, out)
			}
			if !tc.ok && !strings.Contains(string(out), "APT_FAILED exit=") || !tc.ok && !strings.Contains(string(out), "command=dpkg --configure -a") {
				t.Fatalf("failed replay did not report its command: %s", out)
			}
			// Only a wait that ran out says how long it waited, and the
			// holder is shown once, not at every poll.
			if strings.Contains(string(out), "APT_LOCK_WAIT seconds=10\nAPT_FAILED") != (tc.mode == "lock-persists") ||
				tc.mode == "lock-persists" && strings.Count(string(out), "locked by /usr/bin/unattended-upgrade") != 2 {
				t.Fatalf("lock wait evidence: %s", out)
			}
			if data, _ := os.ReadFile(filepath.Join(dir, "lock-frontend")); string(data) != "held" {
				t.Fatal("lock file touched")
			}
		})
	}
}

// The desktop-services installs wait for dpkg's lock with a bound and report
// a failure with the marker; they never run without a lock timeout.
func TestDesktopServicesAPTWaitsForLockAndReports(t *testing.T) {
	skipGuestScriptOnWindows(t)
	if strings.Contains(guestServices, "apt-get install") {
		t.Fatal("desktop services call apt-get without the bounded lock wait")
	}
	for _, tc := range []struct {
		name, want string
		fail       bool
	}{
		{"default", "DPkg::Lock::Timeout=0 install -y xdg-utils", false},
		{"busy", "DPkg::Lock::Timeout=0 install -y xdg-utils", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			os.WriteFile(filepath.Join(dir, "sudo"), []byte("#!/bin/sh\nexec \"$@\"\n"), 0755)
			os.WriteFile(filepath.Join(dir, "apt-get"), []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" > \"$FIXTURE/args\"\n[ \"$FAIL\" != 1 ] || { echo 'E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812 (apt-get)' >&2; exit 100; }\n"), 0755)
			// A short budget and a clock that sleeping advances.
			cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+APTFunctions+"cage_apt_lock_wait=2\nunset SECONDS\nSECONDS=0\nsleep() { SECONDS=$((SECONDS + $1)); }\ncage_apt_get install -y xdg-utils\necho continued")
			fail := "0"
			if tc.fail {
				fail = "1"
			}
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "FIXTURE="+dir, "FAIL="+fail)
			out, err := cmd.CombinedOutput()
			args, _ := os.ReadFile(filepath.Join(dir, "args"))
			if !strings.Contains(string(args), tc.want) || (err != nil) != tc.fail || strings.Contains(string(out), "continued") == tc.fail {
				t.Fatalf("args %q err %v: %s", args, err, out)
			}
			if tc.fail && !strings.Contains(string(out), "APT_LOCK_WAIT seconds=2\nAPT_FAILED exit=100 command=apt-get install -y xdg-utils") {
				t.Fatalf("missing marker: %s", out)
			}
		})
	}
}

// A vendor's package can use APT_CONFIG as a variable of its own and ask
// apt-config where APT keeps its sources, as Google Chrome's does: inherited
// from the installation it would reach apt-config as the name of a
// configuration file. APT itself still reads the operation's configuration,
// after the system's and before the call's own options.
func TestGuestAPTKeepsItsConfigurationFromPackageScripts(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	if out, err := exec.Command(bash, "-c", "((BASH_VERSINFO[0] >= 4))").CombinedOutput(); err != nil {
		t.Skipf("the environment's bash is not available: %v %s", err, out)
	}
	dir := filepath.ToSlash(t.TempDir())
	for name, body := range map[string]string{
		"sudo": `exec "$@"`,
		"apt-get": `printf '%s\n' "$*" >> "$FIXTURE/requests"
APT_CONFIG=$(command -v apt-config)
"$APT_CONFIG" shell APT_SOURCESDIR Dir::Etc::sourceparts/d`,
		"apt-config": `if [ -n "${APT_CONFIG:-}" ]; then echo "apt-config read $APT_CONFIG" >&2; exit 1; fi
echo "$2='/etc/apt/sources.list.d/'"`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct{ name, assign, want string }{
		{"maintenance operation", "CAGE_APT_CONFIG=/run/operation/apt.conf\n", "-c /run/operation/apt.conf -o DPkg::Lock::Timeout=0 install -y vendor-app\n"},
		{"no operation", "", "-c /dev/null -o DPkg::Lock::Timeout=0 install -y vendor-app\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := "set -euo pipefail\nbin=$FIXTURE\nif command -v cygpath >/dev/null; then bin=$(cygpath -u \"$bin\"); fi\nexport PATH=$bin:$PATH\n" +
				APTFunctions + "\n" + tc.assign + "cage_apt_get install -y vendor-app\n"
			cmd := exec.Command(bash, "-c", script)
			cmd.Env = append(os.Environ(), "FIXTURE="+dir, "APT_CONFIG=/etc/callers.conf")
			out, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(out), "APT_SOURCESDIR='/etc/apt/sources.list.d/'") {
				t.Fatalf("the package's script does not find APT's sources: %v\n%s", err, out)
			}
			requests, _ := os.ReadFile(filepath.Join(dir, "requests"))
			if !strings.HasSuffix(string(requests), tc.want) {
				t.Fatalf("APT was called with\n%swant\n%s", requests, tc.want)
			}
		})
	}
}

// Finishing an interrupted installation runs the packages' own scripts, and
// Google Chrome's has a variable named APT_CONFIG that must not be exported
// (TestGuestAPTKeepsItsConfigurationFromPackageScripts): dpkg gets none,
// while APT's own steps keep the operation's configuration.
func TestAPTBootstrapKeepsItsConfigurationFromPackageScripts(t *testing.T) {
	bash := guestBash(t)
	dir := filepath.ToSlash(t.TempDir())
	for name, body := range map[string]string{
		"bin/sudo":       `exec "$@"`,
		"bin/dpkg-query": "echo 3.0.4",
		"bin/dpkg":       `if [ "$1" = --configure ]; then echo "configured with APT_CONFIG=${APT_CONFIG:-}"; fi`,
		"updates/0001":   "",
		"os-release":     "ID=debian\nVERSION_ID=13",
	} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(name, "bin/") {
			body = "#!/bin/sh\n" + body
		}
		if err := os.WriteFile(path, []byte(body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := strings.NewReplacer(". /etc/os-release", `. "$FIXTURE/os-release"`, "/var/lib/dpkg/updates", "$FIXTURE/updates").Replace(APTBootstrapScript)
	cmd := exec.Command(bash, "-c", "bin=$FIXTURE/bin\nif command -v cygpath >/dev/null; then bin=$(cygpath -u \"$bin\"); fi\nexport PATH=$bin:$PATH\nCAGE_APT_CONFIG=/run/operation/apt.conf\n"+script)
	cmd.Env = append(os.Environ(), "FIXTURE="+dir)
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "configured with APT_CONFIG=\n") {
		t.Fatalf("%v: %s", err, out)
	}
}

// One budget per script, spent only by waiting: a call long after the script
// started still waits, a call after the budget is spent does not, and only a
// held dpkg or lists lock is retried. A call that gives up on a lock says how
// long the script waited in all.
func TestGuestAPTLockWaitSpendsOneBudget(t *testing.T) {
	skipGuestScriptOnWindows(t)
	for _, tc := range []struct {
		name, start, lists, dpkg, denied, calls, waited string
		waits                                           int
		ok                                              bool
	}{
		{"lists-released", "0", "1", "", "", "update 0\nupdate 0\ninstall 0\n", "", 1, true},
		{"lists-held", "0", "never", "", "", "update 0\nupdate 0\nupdate 0\n", "APT_LOCK_WAIT seconds=2\nAPT_FAILED exit=100 command=apt-get update", 1, false},
		{"late-in-script", "400", "401", "", "", "update 0\nupdate 0\ninstall 0\n", "", 1, true},
		{"dpkg-released", "0", "", "1", "", "update 0\ninstall 0\ninstall 0\n", "", 1, true},
		{"budget-spent", "0", "2", "never", "", "update 0\nupdate 0\nupdate 0\ninstall 0\n", "APT_LOCK_WAIT seconds=2\nAPT_FAILED exit=100 command=apt-get install -y xdg-utils", 1, false},
		{"denied", "0", "", "", "1", "update 0\n", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			// A deterministic clock that only sleeping advances, and no real sudo.
			cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+APTFunctions+`
unset SECONDS
SECONDS=$START
cage_apt_lock_wait=2
sleep() { SECONDS=$((SECONDS + $1)); }
held() { [[ -n $1 ]] && { [[ $1 == never ]] || (( SECONDS < $1 )); }; }
sudo() {
  local arg command='' timeout=''
  [[ $1 == env ]] || return 0
  for arg in "$@"; do
    case "$arg" in
      DPkg::Lock::Timeout=*) timeout=${arg#*=};;
      update|install) command=$arg; break;;
    esac
  done
  printf '%s %s\n' "$command" "$timeout" >> "$FIXTURE/calls"
  if [[ $command == update && -n $DENIED ]]; then
    echo 'E: Could not open lock file /var/lib/apt/lists/lock - open (13: Permission denied)' >&2
    echo 'E: Unable to lock directory /var/lib/apt/lists/' >&2
    return 100
  fi
  if [[ $command == update ]] && held "$LISTS"; then
    echo 'E: Could not get lock /var/lib/apt/lists/lock. It is held by process 812 (apt-get)' >&2
    echo 'E: Unable to lock directory /var/lib/apt/lists/' >&2
    return 100
  fi
  if [[ $command == install ]] && held "$DPKG"; then
    echo 'E: Could not get lock /var/lib/dpkg/lock-frontend. It is held by process 812 (unattended-upgr)' >&2
    echo 'E: Unable to acquire the dpkg frontend lock (/var/lib/dpkg/lock-frontend), is another process using it?' >&2
    return 100
  fi
}
cage_apt_get update
cage_apt_get install -y xdg-utils
`)
			cmd.Env = append(os.Environ(), "FIXTURE="+dir, "START="+tc.start, "LISTS="+tc.lists, "DPKG="+tc.dpkg, "DENIED="+tc.denied)
			out, err := cmd.CombinedOutput()
			calls, _ := os.ReadFile(filepath.Join(dir, "calls"))
			if (err == nil) != tc.ok || string(calls) != tc.calls {
				t.Fatalf("calls %q, err %v: %s", calls, err, out)
			}
			if tc.waited != "" && !strings.Contains(string(out), tc.waited) || tc.waited == "" && strings.Contains(string(out), "APT_LOCK_WAIT") {
				t.Fatalf("lock wait evidence: %s", out)
			}
			// Once when a wait starts, then every half minute.
			if waits := strings.Count(string(out), "Waiting for another package manager to release the APT lock"); waits != tc.waits {
				t.Fatalf("%d wait lines: %s", waits, out)
			}
			if tc.denied != "" && !strings.Contains(string(out), "APT_FAILED exit=100 command=apt-get update") {
				t.Fatalf("permission failure not reported: %s", out)
			}
		})
	}
}

func TestGuestInstallEntrypointsCheckAPTFirst(t *testing.T) {
	for name, script := range map[string]string{"lima": DebianPrepareScript, "services": GuestSetup, "start": DefaultConfig().StartScript(), "tools": ToolsUpdateScript()} {
		gate := strings.Index(script, "CAGE_APT_BOOTSTRAP")
		install := strings.Index(script, "cage_apt_get install")
		if name != "lima" {
			// The helper comes once, before the first refresh and install.
			helper := strings.Index(script, "cage_apt_get() {")
			refresh := strings.Index(script, "cage_apt_get update")
			if helper < 0 || refresh < helper || install < helper || strings.Count(script, "cage_apt_get() {") != 1 {
				t.Fatalf("%s must load the APT helper once before the first refresh and installation", name)
			}
		}
		if gate < 0 || (install >= 0 && gate > install) {
			t.Fatalf("%s installs before APT check", name)
		}
	}
}

// The full package's scheme stays: with its copy of the security repository
// the bootstrap reads only that source, and the lock wait does not change it.
func TestAPTBootstrapKeepsOfflineScheme(t *testing.T) {
	for _, want := range []string{"/var/cache/cage-offline/apt/security.list", "schemes=offline", `DPkg::Lock::Timeout="$remaining"`, "configure-all"} {
		if !strings.Contains(aptBootstrap, want) {
			t.Fatalf("apt-bootstrap.sh lacks %q", want)
		}
	}
	if !strings.Contains(aptLock, "\ncage_apt_lock_wait=300\n") {
		t.Fatal("apt-lock.sh no longer gives a script 300 seconds of lock wait")
	}
}
