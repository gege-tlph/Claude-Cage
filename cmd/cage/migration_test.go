package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/lima-vm/lima/v2/pkg/guestidentity"
)

// runCommand runs a cage command on a new profile, prepared by setup, and
// returns its exit code and standard output.
func runCommand(t *testing.T, setup func(profile string), args ...string) (int, string) {
	t.Helper()
	profile := t.TempDir()
	config := filepath.Join(profile, "config.json")
	data, err := json.Marshal(cage.DefaultConfig())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, data, 0600); err != nil {
		t.Fatal(err)
	}
	if setup != nil {
		setup(profile)
	}
	for _, name := range []string{"CLAUDE_CAGE_CONFIG", "AGENT_VM_STATE_DIR", "AGENT_VM_LIMA_HOME", "CAGE_LIMA_CACHE_DIR", "CAGE_LOGICAL_LIMA_HOME", "LIMA_HOME"} {
		t.Setenv(name, "")
	}
	t.Setenv("CLAUDE_CAGE_CONFIG", config)
	previous, stdout := os.Args, os.Stdout
	t.Cleanup(func() { os.Args, os.Stdout = previous, stdout })
	output, err := os.Create(filepath.Join(t.TempDir(), "output"))
	if err != nil {
		t.Fatal(err)
	}
	defer output.Close()
	os.Args, os.Stdout = append([]string{"cage"}, args...), output
	code := run()
	written, err := os.ReadFile(output.Name())
	if err != nil {
		t.Fatal(err)
	}
	return code, string(written)
}

func containerProfile(t *testing.T) func(string) {
	return func(profile string) {
		if err := os.WriteFile(filepath.Join(profile, "container.json"), []byte("{}"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

// The plugin offers what this names, and nothing else: no whole-disk backup
// or restore.
func TestMigrationCapabilities(t *testing.T) {
	if code, out := runCommand(t, nil, "info", "--migration-capabilities"); code != 0 || out != "{\"migration\":1}\n" {
		t.Fatalf("exit %d: %q", code, out)
	}
	if code, out := runCommand(t, containerProfile(t), "info", "--migration-capabilities"); code == 0 || out != "" {
		t.Fatalf("a container answered %d: %q", code, out)
	}
}

func TestMigrationNeedsARunningEnvironment(t *testing.T) {
	for name, setup := range map[string]func(string){"no environment": nil, "container": containerProfile(t)} {
		if code, out := runCommand(t, setup, "info", "--migration"); code == 0 || out != "" {
			t.Fatalf("%s: exit %d: %q", name, code, out)
		}
	}
	broken := func(profile string) {
		if err := os.WriteFile(filepath.Join(profile, "config.json"), []byte("not json"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if code, out := runCommand(t, broken, "info", "--migration"); code == 0 || out != "" {
		t.Fatalf("unreadable configuration: exit %d: %q", code, out)
	}
}

type deviceForTest struct {
	info      vm.IdentityInfo
	infoErr   error
	machineID string
	code      int
	shellErr  error
	commands  [][]string
}

func (d *deviceForTest) CurrentIdentity(context.Context, string) (vm.IdentityInfo, error) {
	return d.info, d.infoErr
}

func (d *deviceForTest) Shell(_ context.Context, _ string, options vm.ShellOpts) (int, error) {
	d.commands = append(d.commands, options.Args)
	_, _ = io.WriteString(options.Stdout, d.machineID)
	return d.code, d.shellErr
}

func TestDeviceSnapshot(t *testing.T) {
	id, err := guestidentity.New()
	if err != nil {
		t.Fatal(err)
	}
	profile, err := guestprofile.New(guestprofile.Options{Hostname: id.Hostname, DisplayWidth: 1600, DisplayHeight: 900, BrowserWidth: 1200, BrowserHeight: 800, Canvas: "blocked"})
	if err != nil {
		t.Fatal(err)
	}
	cfg := cage.DefaultConfig()
	cfg.ProxyURL, cfg.ProxyRevision = "socks5://192.0.2.7:1080", "private-revision"
	cfg.Timezone, cfg.ExitPolicy.CountryCode = "America/New_York", "US"
	cfg.GuestProfile = profile
	const machineID = "0a1b2c3d4e5f60718293a4b5c6d7e8f9"
	running := func() *deviceForTest {
		return &deviceForTest{info: vm.IdentityInfo{VMType: "qemu", Identity: id}, machineID: machineID + "\n"}
	}

	var out bytes.Buffer
	source := running()
	if err := writeDeviceSnapshot(t.Context(), source, "current", cfg, &out); err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	var migration, hardware map[string]any
	if json.Unmarshal(out.Bytes(), &fields) != nil || json.Unmarshal(fields["migration"], &migration) != nil {
		t.Fatalf("not one JSON object: %s", out.String())
	}
	hardware, _ = migration["hardware"].(map[string]any)
	if got, want := slices.Sorted(maps.Keys(hardware)), []string{"boardSerial", "chassisSerial", "gatewayMacAddress", "hostname", "macAddress", "systemSerial", "uuid"}; !slices.Equal(got, want) {
		t.Fatalf("hardware fields %v, want %v", got, want)
	}
	if hardware["uuid"] != id.UUID || hardware["systemSerial"] != id.SystemSerial || migration["machineId"] != machineID || len(migration) != 2 {
		t.Fatalf("device: %v", migration)
	}
	if got, want := slices.Sorted(maps.Keys(fields)), []string{"browserHeight", "browserWidth", "canvas", "country", "height", "migration", "timezone", "webgl", "width"}; !slices.Equal(got, want) {
		t.Fatalf("fields %v, want %v", got, want)
	}
	for name, want := range map[string]string{"width": "1600", "height": "900", "browserWidth": "1200", "browserHeight": "800", "webgl": `"native"`, "canvas": `"blocked"`, "country": `"US"`, "timezone": `"America/New_York"`} {
		if string(fields[name]) != want {
			t.Errorf("%s is %s, want %s", name, fields[name], want)
		}
	}
	for _, private := range []string{"192.0.2.7", "private-revision", profile.Username, profile.BrowserUsername, profile.AudioName, profile.ExtensionSuffix} {
		if strings.Contains(out.String(), private) {
			t.Errorf("the snapshot carries %q", private)
		}
	}
	if len(source.commands) != 1 || !slices.Equal(source.commands[0], []string{"cat", "/etc/machine-id"}) {
		t.Fatalf("commands in the environment: %v", source.commands)
	}

	legacy := cfg
	legacy.GuestProfile = nil
	for name, tc := range map[string]struct {
		cfg    cage.Config
		change func(*deviceForTest)
	}{
		"early environment":     {legacy, func(*deviceForTest) {}},
		"no virtual machine":    {cfg, func(d *deviceForTest) { d.infoErr = vm.ErrNotFound }},
		"no saved identity":     {cfg, func(d *deviceForTest) { d.info.Identity = nil }},
		"not running":           {cfg, func(d *deviceForTest) { d.machineID, d.shellErr = "", errors.New("not running") }},
		"command failed":        {cfg, func(d *deviceForTest) { d.code = 1 }},
		"no machine-id":         {cfg, func(d *deviceForTest) { d.machineID = "uninitialized\n" }},
		"more than one line":    {cfg, func(d *deviceForTest) { d.machineID = "welcome\n" + machineID + "\n" }},
		"identity out of range": {cfg, func(d *deviceForTest) { bad := *id; bad.UUID = "x"; d.info.Identity = &bad }},
	} {
		out.Reset()
		source := running()
		tc.change(source)
		if err := writeDeviceSnapshot(t.Context(), source, "current", tc.cfg, &out); err == nil || out.Len() != 0 {
			t.Errorf("%s: %v, wrote %q", name, err, out.String())
		} else if strings.Contains(err.Error(), id.UUID) || strings.Contains(err.Error(), machineID) {
			t.Errorf("%s: the failure repeats an identifier: %v", name, err)
		}
	}
}
