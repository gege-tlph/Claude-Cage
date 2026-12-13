package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Issue #1449: the environment must actually generate the configured locale
// and name the locale when it cannot. Unlike upstream, a locale still missing
// after locale-gen does not stop the start (the network check reports it and
// keeps internet access closed), and an unreadable locale -a is not a failure.
// A locale listed by locale -a that libc cannot load is generated again
// (upstream 5efcbf51).
func TestGuestEnvGeneratesConfiguredLocale(t *testing.T) {
	skipGuestScriptOnWindows(t)
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash unavailable")
	}
	start := strings.Index(guestEnv, "cage_locale_generated() {")
	end := strings.Index(guestEnv, "sudo install -d -m 0755 /etc/workbench")
	if start < 0 || end < start {
		t.Fatal("locale generation block not found in guest-env.sh")
	}
	for _, tc := range []struct {
		name, listed string
		generates    bool
		wantWarn     bool
		wantGen      bool
		// unloadable: libc cannot load the locale until locale-gen runs;
		// never: not even then.
		unloadable, never bool
	}{
		{name: "already generated", listed: "C\nC.utf8\nPOSIX\nen_US.utf8\n", generates: true},
		{name: "generated on demand", listed: "C\nC.utf8\nPOSIX\n", generates: true, wantGen: true},
		// A different territory and a case-folded name are not the locale.
		{name: "only similar names", listed: "C.utf8\nen_GB.utf8\nen_us.utf8\n", generates: true, wantGen: true},
		{name: "locale-gen produced nothing", listed: "C\nC.utf8\nPOSIX\n", wantWarn: true, wantGen: true},
		// locale -a fails (empty list in this fake): generate, carry on, no warning.
		{name: "locale -a unreadable", wantGen: true},
		// Listed but libc cannot load it: generate again.
		{name: "listed, not loadable", listed: "C\nen_US.utf8\n", generates: true, wantGen: true, unloadable: true},
		{name: "listed, never loadable", listed: "C\nen_US.utf8\n", generates: true, wantGen: true, unloadable: true, never: true, wantWarn: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			bin := filepath.Join(dir, "bin")
			list := filepath.Join(dir, "locales")
			gen := filepath.Join(dir, "locale.gen")
			marker := filepath.Join(dir, "generated")
			if err := os.MkdirAll(bin, 0o755); err != nil {
				t.Fatal(err)
			}
			write := func(name, body string) {
				if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
					t.Fatal(err)
				}
			}
			write("sudo", `exec "$@"`+"\n")
			write("locale", `[ "$1" = -a ] && [ -s "$LOCALE_LIST" ] && exec cat "$LOCALE_LIST"`+"\nexit 1\n")
			generated := ""
			if tc.generates {
				generated = `echo en_US.utf8 >> "$LOCALE_LIST"` + "\n"
			}
			write("locale-gen", `touch "$GEN_MARKER"`+"\n"+generated)
			// libc loads the locale once generated, unless the case says not.
			loadable := "exit 0\n"
			switch {
			case tc.never:
				loadable = "exit 1\n"
			case tc.unloadable:
				loadable = `[ -e "$GEN_MARKER" ] || exit 1` + "\n"
			}
			write("python3", loadable)
			if err := os.WriteFile(list, []byte(tc.listed), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(gen, []byte("# en_US.UTF-8 UTF-8\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			script := "set -euo pipefail\nCAGE_LOCALE=en_US.UTF-8\n" + strings.ReplaceAll(guestEnv[start:end], "/etc/locale.gen", gen) + "echo \"locale-ok:${cage_locale_status-unset}\"\n"
			cmd := exec.Command("bash", "-c", script)
			cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "LOCALE_LIST="+list, "GEN_MARKER="+marker)
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), "locale-ok:unset") {
				t.Fatalf("locale step stopped the script or left its helper variable: %v %s", err, output)
			}
			if warned := strings.Contains(string(output), "Warning: locale en_US.UTF-8 is not available (expected en_US.utf8 in locale -a, loadable by libc)"); warned != tc.wantWarn {
				t.Fatalf("warning=%t want %t: %s", warned, tc.wantWarn, output)
			}
			if _, err := os.Stat(marker); (err == nil) != tc.wantGen {
				t.Fatalf("locale-gen ran=%t want %t", err == nil, tc.wantGen)
			}
			if tc.wantGen {
				data, _ := os.ReadFile(gen)
				if strings.Count(string(data), "\nen_US.UTF-8 UTF-8\n") != 1 {
					t.Fatalf("locale.gen not enabled exactly once: %q", data)
				}
			}
		})
	}
}
