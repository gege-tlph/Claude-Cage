package managedproxy

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCorePathFollowsSymlinkedExecutable(t *testing.T) {
	if runtime.GOOS == "windows" {
		// Review R4 of #1364 (54828425): Windows keeps the path it was
		// started from. Runners that may create symbolic links reach this.
		t.Skip("symbolic links are followed on macOS and Linux only")
	}
	dir := t.TempDir()
	app := filepath.Join(dir, "app")
	bin := filepath.Join(dir, "bin")
	for _, d := range []string{app, bin} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	name := "mihomo"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	exe := filepath.Join(app, "cage")
	for _, f := range []string{exe, filepath.Join(app, name)} {
		if err := os.WriteFile(f, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(bin, "cage")
	if err := os.Symlink(exe, link); err != nil {
		t.Skipf("symbolic links unavailable: %v", err)
	}
	got, err := corePathBeside(link)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := filepath.EvalSymlinks(filepath.Join(app, name))
	if got != want {
		t.Fatalf("core = %q, want %q", got, want)
	}
}

func TestMissingCoreErrorNamesLocationAndBuildStep(t *testing.T) {
	for _, c := range []struct{ name, goos, build string }{
		{"mihomo", "darwin", "make cage-core"},
		{"mihomo", "linux", "make cage-core"},
		{"mihomo.exe", "windows", "scripts/build-windows.ps1"},
	} {
		message := missingCoreError(c.name, c.goos).Error()
		for _, want := range []string{c.name + " 应与 cage 可执行文件位于同一目录", "proxy-core", c.build} {
			if !strings.Contains(message, want) {
				t.Errorf("%s: %q lacks %q", c.goos, message, want)
			}
		}
	}
}
