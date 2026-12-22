package managedproxy

import (
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func launchdJobValue(job, key string) (string, error) {
	cmd := exec.Command("/usr/bin/plutil", "-extract", key, "raw", "-expect", "string", "-")
	cmd.Stdin = strings.NewReader(job)
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func TestLaunchdProxyBundleAttribution(t *testing.T) {
	profile := t.TempDir()
	contents := filepath.Join(profile, "Test & Proxy.app", "Contents")
	if err := os.MkdirAll(filepath.Join(contents, "Resources"), 0700); err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(contents, "Resources", "cage")
	info := filepath.Join(contents, "Info.plist")
	check := func(binary, want string) {
		t.Helper()
		job := launchdServicePlist(profile, binary, filepath.Join(profile, "config.json"))
		if want == "" && strings.Contains(job, "AssociatedBundleIdentifiers") {
			t.Fatalf("unexpected bundle association for %s", binary)
		}
		keys := map[string]string{"ProgramArguments.0": binary}
		if want != "" {
			keys["AssociatedBundleIdentifiers.0"] = want
		}
		for key, expected := range keys {
			if got, err := launchdJobValue(job, key); err != nil || got != expected {
				t.Fatalf("%s: got %q (%v), want %q", key, got, err, expected)
			}
		}
	}
	check(exe, "")
	for _, id := range []string{"org.example.cage", "org.example.cage.intel-macos-test"} {
		data := `<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>` + id + `</string></dict></plist>`
		if err := os.WriteFile(info, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		check(exe, id)
		check(filepath.Join(contents, "Tools", "cage"), "")
		check(filepath.Join(profile, "bin", "cage"), "")
	}
	for _, data := range []string{"broken", `<plist version="1.0"><dict><key>CFBundleIdentifier</key><integer>1</integer></dict></plist>`} {
		if err := os.WriteFile(info, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		check(exe, "")
	}
}

// A job an earlier version wrote names no App. The next start replaces it,
// for a cage in an App and for one outside. launchctl is a stand-in that
// refuses the job, so nothing reaches the user's launchd.
func TestStartReplacesAnEarlierJob(t *testing.T) {
	const refused = "无法启动自带代理核心"
	if profile := os.Getenv("CAGE_TEST_LAUNCHD_PROFILE"); profile != "" {
		if _, err := PhysicalInterface(t.Context()); err != nil {
			t.Skip("no interface to bind the core to:", err)
		}
		s, err := Load(profile)
		if err != nil {
			t.Fatal(err)
		}
		mockHostNetwork(t, nil, func(netip.Addr) (netip.Addr, bool) { return netip.Addr{}, false })
		if err := Start(t.Context(), profile, s); err == nil || err.Error() != refused {
			t.Fatal("start with a refused job:", err)
		}
		return
	}

	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	const id = "org.example.cage"
	for _, tc := range []struct{ name, dir, want string }{
		{"in an App", "Cage.app/Contents/Resources", id},
		{"outside an App", "bin", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			dir, tools, profile := filepath.Join(root, tc.dir), filepath.Join(root, "tools"), filepath.Join(root, "profile")
			for _, d := range []string{dir, tools, profile} {
				if err := os.MkdirAll(d, 0700); err != nil {
					t.Fatal(err)
				}
			}
			exe, log := filepath.Join(dir, "cage"), filepath.Join(root, "launchctl.log")
			for path, data := range map[string]string{
				exe: string(binary),
				filepath.Join(filepath.Dir(dir), "Info.plist"): `<plist version="1.0"><dict><key>CFBundleIdentifier</key><string>` + id + `</string></dict></plist>`,
				filepath.Join(dir, "mihomo"):                   "#!/bin/sh\nexit 0\n",
				filepath.Join(tools, "launchctl"):              "#!/bin/sh\necho \"$@\" >> \"$CAGE_TEST_LAUNCHD_LOG\"\nexit 1\n",
			} {
				if err := os.WriteFile(path, []byte(data), 0700); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(Socket(profile))) })
			s, err := Load(profile)
			if err != nil {
				t.Fatal(err)
			}
			if err := s.Import("src", "", []byte(`proxies: [{name: a, type: socks5, server: 192.0.2.1, port: 1080}]`), "src", 0, ""); err != nil {
				t.Fatal(err)
			}
			free, err := net.Listen("tcp4", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			s.Selected, s.Port = s.Sources[0].Nodes[0].ID, free.Addr().(*net.TCPAddr).Port
			free.Close()
			if err := s.Save(profile); err != nil {
				t.Fatal(err)
			}
			earlier := launchdServicePlist(profile, "/Applications/Old/cage", filepath.Join(profile, "config.json"))
			if err := Write(servicePath(profile), []byte(earlier)); err != nil {
				t.Fatal(err)
			}

			cmd := exec.Command(exe, "-test.run=^TestStartReplacesAnEarlierJob$", "-test.v")
			cmd.Env = append(os.Environ(), "CAGE_TEST_LAUNCHD_PROFILE="+profile, "CAGE_TEST_LAUNCHD_LOG="+log, "PATH="+tools+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			if strings.Contains(string(out), "--- SKIP") {
				t.Skipf("%s", out)
			}
			calls, _ := os.ReadFile(log)
			if !strings.Contains(string(calls), "bootstrap gui/") {
				t.Fatalf("the job was not handed to the stand-in: %q", calls)
			}
			job, err := os.ReadFile(servicePath(profile))
			if err != nil {
				t.Fatal(err)
			}
			program, err := filepath.EvalSymlinks(exe)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := launchdJobValue(string(job), "ProgramArguments.0"); err != nil || got != program {
				t.Fatalf("program %q (%v), want %q", got, err, program)
			}
			got, err := launchdJobValue(string(job), "AssociatedBundleIdentifiers.0")
			if tc.want == "" && err == nil || tc.want != "" && (err != nil || got != tc.want) {
				t.Fatalf("associated with %q (%v), want %q", got, err, tc.want)
			}
		})
	}
}
