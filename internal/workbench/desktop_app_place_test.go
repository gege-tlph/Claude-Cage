package workbench

import (
	"archive/tar"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
)

// writeReleaseArchive writes a release as a vendor ships it: its files in
// one folder, the program executable.
func writeReleaseArchive(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	w := tar.NewWriter(f)
	if err := w.WriteHeader(&tar.Header{Name: "App-linux/", Typeflag: tar.TypeDir, Mode: 0o755}); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		if err := w.WriteHeader(&tar.Header{Name: "App-linux/" + name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

// placeDriver runs place_release (linux-app-place.sh) for the program
// bin/run on a release made of files, into root, as root's steps would run
// in the environment; it prints placed=<the program it took> after a
// release is put in place. emulated: current is a file holding the link's
// text (Git Bash on Windows copies where ln -s would link).
func placeDriver(t *testing.T) (place func(root, version string, files map[string]string, env ...string) (string, error), emulated bool) {
	t.Helper()
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	// GNU find and tar, as in the environment.
	if out, err := exec.Command(bash, "-c", "find . -maxdepth 0 -printf '' && tar --version").CombinedOutput(); err != nil || !strings.Contains(string(out), "GNU tar") {
		t.Skipf("GNU find and tar not available: %v %s", err, out)
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	stubs := t.TempDir()
	commands := map[string]string{
		// Root's steps as the test's user; ownership stays the user's.
		"sudo": "#!/bin/sh\ncase \"$1\" in chown) exit 0;; esac\nexec \"$@\"\n",
		// A run stopped just before current turns.
		"ln": "#!/bin/sh\n[ -z \"$TEST_LN_FAIL\" ] || exit 1\nexec /bin/ln \"$@\"\n",
	}
	emulated = runtime.GOOS == "windows"
	if emulated {
		commands["ln"] = "#!/bin/bash\n[ -z \"$TEST_LN_FAIL\" ] || exit 1\n[ \"$1\" = -sfn ] || exit 2\nprintf '%s' \"$2\" > \"$3\"\n"
		commands["readlink"] = "#!/bin/bash\n[ -f \"$1\" ] || exit 1\ncat \"$1\"\n"
		// Windows' Python ends its lines with CR LF.
		commands["python3"] = "#!/bin/bash\nset -o pipefail\n\"$TEST_PYTHON\" \"$@\" | tr -d '\\r'\n"
	}
	for name, body := range commands {
		if err := os.WriteFile(filepath.Join(stubs, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	work := t.TempDir()
	// The stubs go first inside bash too: Git for Windows' bin\bash.exe
	// launcher puts /usr/bin ahead of the PATH it was given, where the real
	// ln would copy the release instead of the stub's link text.
	driver := "set -euo pipefail\nstop_with() { printf '%s\\n' \"$1\" >&2; exit 1; }\n" + cage.AppProgramScript() + linuxAppPlace +
		"root=$1 archive=$2 stubs=$4\nif command -v cygpath >/dev/null; then root=$(cygpath -u \"$root\"); archive=$(cygpath -u \"$archive\"); stubs=$(cygpath -u \"$stubs\"); fi\n" +
		"PATH=$stubs:$PATH\nplace_release \"$root\" \"$archive\" \"$3\" bin/run\nprintf 'placed=%s\\n' \"$placed_program\"\n"
	place = func(root, version string, files map[string]string, env ...string) (string, error) {
		t.Helper()
		archive := filepath.Join(work, "app.tar")
		writeReleaseArchive(t, archive, files)
		cmd := exec.Command(bash, "-c", driver, "place", root, archive, version, stubs)
		cmd.Env = append(append(os.Environ(), "PATH="+stubs+string(os.PathListSeparator)+os.Getenv("PATH"), "TEST_PYTHON="+python), env...)
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	return place, emulated
}

// readCurrent is where the link at path points (placeDriver).
func readCurrent(t *testing.T, path string, emulated bool) string {
	t.Helper()
	if emulated {
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	link, err := os.Readlink(path)
	if err != nil {
		t.Fatal(err)
	}
	return link
}

// 修复 of an archive application whose release is the one in use: the copy
// is unpacked and checked beside it, and current turns to it only then. A
// copy without the program, or a run stopped before current turns, leaves
// the release in use and current as they were.
func TestDesktopAppArchiveRepairKeepsTheReleaseInUse(t *testing.T) {
	placeIn, emulated := placeDriver(t)
	root := filepath.Join(t.TempDir(), "opt", "app")
	place := func(version string, files map[string]string, env ...string) (string, error) {
		t.Helper()
		return placeIn(root, version, files, env...)
	}
	release := func(marker string) map[string]string {
		return map[string]string{"bin/run": "#!/bin/sh\necho " + marker + "\n"}
	}
	current := func() string {
		t.Helper()
		path := filepath.Join(root, "current")
		return readCurrent(t, path, emulated)
	}
	program := func(folder string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(folder), "bin", "run"))
		if err != nil {
			t.Fatalf("%s: %v", folder, err)
		}
		return strings.TrimSpace(strings.TrimPrefix(string(b), "#!/bin/sh\necho "))
	}
	releases := func() string {
		t.Helper()
		entries, err := os.ReadDir(filepath.Join(root, "releases"))
		if err != nil {
			t.Fatal(err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return strings.Join(names, ",")
	}
	step := func(name, version string, files map[string]string, wantCurrent, wantProgram, wantReleases string, env ...string) string {
		t.Helper()
		out, err := place(version, files, env...)
		if wantCurrent == "" {
			if err == nil {
				t.Fatalf("%s: placed\n%s", name, out)
			}
		} else if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
		if got := current(); wantCurrent != "" && got != wantCurrent {
			t.Fatalf("%s: current %s, want %s", name, got, wantCurrent)
		}
		if got := program(current()); got != wantProgram {
			t.Fatalf("%s: current runs %s, want %s", name, got, wantProgram)
		}
		if got := releases(); got != wantReleases {
			t.Fatalf("%s: releases %s, want %s", name, got, wantReleases)
		}
		return out
	}

	step("install", "1.0", release("first"), "releases/1.0", "first", "1.0")
	// The same version again goes beside the one in use, which goes once
	// current has turned.
	step("repair", "1.0", release("second"), "releases/1.0@r", "second", "1.0@r")
	out := step("repair without the program", "1.0", map[string]string{"bin/other": "x"}, "", "second", "1.0@r")
	if !strings.Contains(out, "desktop-app-program-missing programs=0 kept=1") {
		t.Fatalf("no marker:\n%s", out)
	}
	if current() != "releases/1.0@r" {
		t.Fatal("current moved off the release kept")
	}
	step("repair again", "1.0", release("third"), "releases/1.0", "third", "1.0")
	// Another version keeps the one before it to return to.
	step("update", "2.0", release("fourth"), "releases/2.0", "fourth", "1.0,2.0")
	// Stopped before current turns: the release in use and current are as
	// they were, beside the checked copy; the next run puts it right.
	if _, err := place("2.0", release("fifth"), "TEST_LN_FAIL=1"); err == nil {
		t.Fatal("the stopped run went through")
	}
	if current() != "releases/2.0" || program("releases/2.0") != "fourth" {
		t.Fatalf("a stopped repair changed the release in use: %s runs %s", current(), program(current()))
	}
	if err := os.MkdirAll(filepath.Join(root, "releases", ".incoming", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	step("repair after the stop", "2.0", release("sixth"), "releases/2.0@r", "sixth", "2.0@r")
}

// elfProgram is the start of an ELF file of the given type (2: executable,
// 3: position-independent executable or shared library) whose one program
// header has the given type (3: the interpreter).
func elfProgram(kind, header uint16) string {
	b := make([]byte, 64+56)
	copy(b, "\x7fELF\x02\x01\x01")
	binary.LittleEndian.PutUint16(b[16:], kind)
	binary.LittleEndian.PutUint64(b[32:], 64)
	binary.LittleEndian.PutUint16(b[54:], 56)
	binary.LittleEndian.PutUint16(b[56:], 1)
	binary.LittleEndian.PutUint32(b[64:], uint32(header))
	return string(b)
}

// A release whose vendor renamed the program runs the one program beside
// where the plugin's was, or among several the one named after it; without a
// single one nothing changes and the marker says how many there were and
// whether a release stays in use.
func TestDesktopAppArchiveFindsARenamedProgram(t *testing.T) {
	place, emulated := placeDriver(t)
	script := "#!/bin/sh\necho run\n"
	for _, tc := range []struct {
		name   string
		files  map[string]string
		placed string
	}{
		{"declared", map[string]string{"bin/run": script, "bin/run-app": script}, "bin/run"},
		{"renamed", map[string]string{"bin/run-app": script, "bin/notes.txt": "x"}, "bin/run-app"},
		{"named after it", map[string]string{"bin/run-app": script, "bin/other": script}, "bin/run-app"},
		{"helpers and libraries", map[string]string{"bin/app": elfProgram(3, 3), "bin/chrome-sandbox": elfProgram(3, 3), "bin/chrome_crashpad_handler": elfProgram(2, 1), "bin/libEGL.so": elfProgram(3, 3), "bin/libplain": elfProgram(3, 1), "bin/data": "\x7fELF"}, "bin/app"},
		{"static executable", map[string]string{"bin/app": elfProgram(2, 1)}, "bin/app"},
	} {
		root := filepath.Join(t.TempDir(), "app")
		out, err := place(root, "1.0", tc.files)
		if err != nil || !strings.Contains(out, "placed="+tc.placed+"\n") {
			t.Fatalf("%s: %v\n%s", tc.name, err, out)
		}
	}
	for _, tc := range []struct {
		name   string
		files  map[string]string
		marker string
	}{
		{"none", map[string]string{"bin/notes.txt": "x", "bin/libfoo.so.1": elfProgram(3, 1)}, "programs=0 kept=0"},
		{"several", map[string]string{"bin/one": script, "bin/two": script}, "programs=2 kept=0"},
		{"several named after it", map[string]string{"bin/run-app": script, "bin/run-cli": script}, "programs=2 kept=0"},
		{"no folder", map[string]string{"app": script}, "programs=0 kept=0"},
	} {
		root := filepath.Join(t.TempDir(), "app")
		out, err := place(root, "1.0", tc.files)
		if err == nil || !strings.Contains(out, "desktop-app-program-missing "+tc.marker) {
			t.Fatalf("%s: %v\n%s", tc.name, err, out)
		}
		if _, err := os.Lstat(filepath.Join(root, "current")); !os.IsNotExist(err) {
			t.Fatalf("%s: current set: %v", tc.name, err)
		}
	}
	// An update whose release has no single program keeps the one in use.
	root := filepath.Join(t.TempDir(), "app")
	if out, err := place(root, "1.0", map[string]string{"bin/run": script}); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	out, err := place(root, "2.0", map[string]string{"bin/one": script, "bin/two": script})
	if err == nil || !strings.Contains(out, "desktop-app-program-missing programs=2 kept=1") {
		t.Fatalf("update: %v\n%s", err, out)
	}
	if got := readCurrent(t, filepath.Join(root, "current"), emulated); got != "releases/1.0" {
		t.Fatalf("update moved current to %s", got)
	}
}

// A package whose program moved runs the one its menu entry starts, or the
// one program it puts in /usr/bin; the record's program is kept while it is
// there. dpkg's records are read where DPKG_ROOT and DPKG_ADMINDIR put them.
func TestDesktopAppProgramFromPackage(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available")
	}
	stubs := t.TempDir()
	if runtime.GOOS == "windows" {
		// Windows' Python ends its lines with CR LF.
		if err := os.WriteFile(filepath.Join(stubs, "python3"), []byte("#!/bin/bash\nset -o pipefail\n\"$TEST_PYTHON\" \"$@\" | tr -d '\\r'\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	script := "#!/bin/sh\necho run\n"
	// dpkg's record of a package of one processor; a colon cannot be in a
	// file name on Windows.
	archList := "chatgpt:amd64.list"
	if runtime.GOOS == "windows" {
		archList = "chatgpt.list"
	}
	for _, tc := range []struct {
		name, list string
		files      map[string]string
		want       string
	}{
		{"declared", "chatgpt.list", map[string]string{"/usr/bin/chatgpt": script, "/opt/ChatGPT/chatgpt-app": script}, "/usr/bin/chatgpt"},
		{"menu entry", "chatgpt.list", map[string]string{
			"/opt/ChatGPT/chatgpt-app":                    script,
			"/opt/ChatGPT/chrome-sandbox":                 script,
			"/usr/share/applications/chatgpt.desktop":     "[Desktop Entry]\nType=Application\nExec=/opt/ChatGPT/chatgpt-app %U\n[Desktop Action New]\nExec=/opt/ChatGPT/other\n",
			"/usr/share/applications/chatgpt-url.desktop": "[Desktop Entry]\nNoDisplay=true\nExec=\"/opt/ChatGPT/chatgpt-app\" --url %u\n",
		}, "/opt/ChatGPT/chatgpt-app"},
		{"menu entry by name", archList, map[string]string{
			"/usr/bin/chatgpt-app":                    script,
			"/usr/share/applications/chatgpt.desktop": "[Desktop Entry]\nExec=env ELECTRON_OZONE=x11 chatgpt-app %U\n",
		}, "/usr/bin/chatgpt-app"},
		{"one in /usr/bin", "chatgpt.list", map[string]string{"/usr/bin/chatgpt-app": script, "/usr/bin/helper": script, "/usr/share/doc/chatgpt/README": "x"}, "/usr/bin/chatgpt-app"},
	} {
		root := t.TempDir()
		var list strings.Builder
		for name, body := range tc.files {
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
			list.WriteString(name + "\n")
		}
		admin := filepath.Join(root, "var", "lib", "dpkg")
		if err := os.MkdirAll(filepath.Join(admin, "info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(admin, "info", tc.list), []byte(list.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		run := func(env ...string) (string, error) {
			cmd := exec.Command(bash, "-c", "set -euo pipefail\n"+cage.AppProgramScript()+"stubs=$1\nif command -v cygpath >/dev/null; then stubs=$(cygpath -u \"$stubs\"); fi\nPATH=$stubs:$PATH\napp_program package chatgpt /usr/bin/chatgpt\n", "program", stubs)
			cmd.Env = append(append(os.Environ(), "TEST_PYTHON="+python, "DPKG_ROOT="+root), env...)
			out, err := cmd.CombinedOutput()
			return string(out), err
		}
		if out, err := run(); err != nil || out != tc.want+"\n" {
			t.Fatalf("%s: %v %q, want %s", tc.name, err, out, tc.want)
		}
		if out, err := run("DPKG_ADMINDIR=" + admin); err != nil || out != tc.want+"\n" {
			t.Fatalf("%s with DPKG_ADMINDIR: %v %q", tc.name, err, out)
		}
	}
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string
	}{
		{"nothing", map[string]string{"/usr/share/doc/chatgpt/README": "x", "/usr/lib/chatgpt/libx.so": script}, "0\n"},
		{"outside /usr and /opt", map[string]string{"/usr/share/applications/chatgpt.desktop": "[Desktop Entry]\nExec=/srv/chatgpt\n", "/srv/chatgpt": script}, "0\n"},
		{"several", map[string]string{"/usr/bin/one": script, "/usr/bin/two": script}, "2\n"},
	} {
		root := t.TempDir()
		var list strings.Builder
		for name, body := range tc.files {
			path := filepath.Join(root, filepath.FromSlash(name))
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
			list.WriteString(name + "\n")
		}
		if err := os.MkdirAll(filepath.Join(root, "var", "lib", "dpkg", "info"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, "var", "lib", "dpkg", "info", "chatgpt.list"), []byte(list.String()), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(bash, "-c", "set -euo pipefail\n"+cage.AppProgramScript()+"stubs=$1\nif command -v cygpath >/dev/null; then stubs=$(cygpath -u \"$stubs\"); fi\nPATH=$stubs:$PATH\napp_program package chatgpt /usr/bin/chatgpt\n", "program", stubs)
		cmd.Env = append(os.Environ(), "TEST_PYTHON="+python, "DPKG_ROOT="+root)
		out, err := cmd.CombinedOutput()
		if err == nil || string(out) != tc.want {
			t.Fatalf("%s: %v %q", tc.name, err, out)
		}
	}
}

// The reason says how many programs stood in the way and whether a release
// stays in use; the marker of an older script reads as before without the
// count.
func TestDesktopAppProgramMissingReason(t *testing.T) {
	for _, tc := range []struct{ output, reason string }{
		{"desktop-app-program-missing programs=0 kept=0\n", "原因是新版本里没有插件声明的启动程序，也没有可以替代的程序"},
		{"desktop-app-program-missing programs=0 kept=1\n", "原因是新版本里没有插件声明的启动程序，也没有可以替代的程序（已保留原版本）"},
		{"x\ndesktop-app-program-missing programs=3 kept=1\n", "原因是新版本里没有插件声明的启动程序，可以替代的程序有 3 个，无法确定用哪个（已保留原版本）"},
		{"desktop-app-program-missing programs=2 kept=0\n", "原因是新版本里没有插件声明的启动程序，可以替代的程序有 2 个，无法确定用哪个"},
		{"desktop-app-program-missing programs=1 kept=1\n", "原因是新版本里没有插件声明的启动程序（已保留原版本）"},
		{"desktop-app-program-missing\n", "原因是新版本里没有插件声明的启动程序"},
	} {
		f := desktopAppScriptFailure("下载并安装 A", errors.New("exit status 1"), tc.output)
		if f == nil || f.Reason != tc.reason || f.Next != "在插件市场更新这个插件后重试" {
			t.Fatalf("%q: %+v", tc.output, f)
		}
	}
}

// The install refuses an application that is opening, running or closing,
// and one whose opening the guest is still running, each by name.
func TestDesktopAppInstallNamesTheUnitState(t *testing.T) {
	for _, tc := range []struct{ output, reason, next string }{
		{"desktop-app-opening\n", "原因是应用仍在打开（等待 60 秒未结束）", "关闭应用后重试"},
		{"desktop-app-running state=activating\n", "原因是应用正在打开", "关闭应用后重试"},
		{"desktop-app-running state=deactivating\n", "原因是应用正在关闭", "等关闭结束后重试"},
		{"desktop-app-running state=active\n", "原因是应用正在运行", "关闭应用后重试"},
	} {
		f := desktopAppScriptFailure("重新安装 A", errors.New("exit status 1"), tc.output)
		if f == nil || f.Reason != tc.reason || f.Next != tc.next {
			t.Fatalf("%q: %+v", tc.output, f)
		}
	}
	for _, want := range []string{`exec 9>"$lock_dir/launch.lock"`, "flock -w 60 9 || stop_with desktop-app-opening", `stop_with "desktop-app-running state=$state"`} {
		if !strings.Contains(linuxAppInstall, want) {
			t.Fatalf("the install lacks %q", want)
		}
	}
}
