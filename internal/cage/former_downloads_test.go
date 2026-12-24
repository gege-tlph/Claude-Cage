package cage

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// The commands of the guest that a cleanup of former downloads asks, as
// functions: the versions the installed programs answer with come from the
// environment, and a package archive's text is its name, version and
// architecture.
const formerDownloadStubs = `dpkg() {
  case "$1" in
    --print-architecture) echo amd64 ;;
    --compare-versions)
      if [ "$2" = "$4" ]; then [ "$3" = ge ]; return; fi
      local first
      first=$(printf '%s\n' "$2" "$4" | sort -V | head -n 1)
      if [ "$3" = ge ]; then [ "$first" = "$4" ]; else [ "$first" = "$2" ]; fi ;;
  esac
}
flock() { [ -z "$HELD" ]; }
answer() { if [ -n "$1" ]; then printf "$2\n" "$1"; else return 1; fi; }
gh() { answer "$GH" 'gh version %s (2026-10-01)'; }
code-server() { answer "$CODE" '%s 0123abc with Code 1.110.0'; }
claude() { answer "$CLAUDE" '%s (Claude Code)'; }
npm() { [ "$*" = 'config get cache' ] && echo "$HOME/.npm"; }
jq() { sed -nE 's/.*"version":"([^"]+)".*/\1/p'; }
apt-config() { printf "cache='%s/archives/'\n" "$HOME"; }
dpkg-deb() { cat "$3"; }
dpkg-query() { grep "^$3 " "$HOME/installed" | { IFS=' ' read -r _ state version arch && printf '%s\t%s\t%s\n' "$state" "$version" "$arch"; }; }
sudo() { "$@"; }
`

func runFormerDownloads(t *testing.T, home, call string, env ...string) string {
	t.Helper()
	shell := guestBash(t)
	file := filepath.Join(t.TempDir(), "update.sh")
	script := ToolInstallPrelude() + "\n" + formerDownloadStubs + `cd "$1"; HOME=$PWD; HELD=${HELD:-}
set -euo pipefail
` + call + "\necho update-goes-on\n"
	if err := os.WriteFile(file, []byte(script), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(shell, filepath.ToSlash(file), filepath.ToSlash(home))
	cmd.Env = append(os.Environ(), append([]string{"GH=", "CODE=", "CLAUDE="}, env...)...)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.HasSuffix(string(out), "update-goes-on\n") {
		t.Fatalf("the update stopped: %v\n%s", err, out)
	}
	return string(out)
}

func treeOf(t *testing.T, root string) string {
	t.Helper()
	var paths []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			relative, _ := filepath.Rel(root, path)
			paths = append(paths, filepath.ToSlash(relative))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(paths)
	return strings.Join(paths, "\n")
}

func plant(t *testing.T, root string, paths ...string) {
	t.Helper()
	for _, path := range paths {
		path, body, _ := strings.Cut(path, "=")
		path = filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// After an update only the download of the version now installed stays. What
// Cage did not download, a partial download, a folder in use and every file of
// a program that does not run stay as well.
func TestUpdateKeepsOneDownloadOfEachTool(t *testing.T) {
	old, older, partial := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	ghNow, codeNow, miseNow := toolVersionValue(t, "CAGE_GH_AMD64_SHA256"), toolVersionValue(t, "CAGE_CODE_SERVER_AMD64_SHA256"), toolVersionValue(t, "CAGE_MISE_AMD64_SHA256")
	npmNow := toolVersionValue(t, "CAGE_MISE_NPM_AMD64_SHA256")
	files := []string{
		old + "/gh.deb", old + "/lock", older + "/gh.deb", older + "/lock", ghNow + "/gh.deb", ghNow + "/lock",
		// A partial download has no archive yet; one beside an archive keeps
		// its folder.
		partial + "/gh.deb.part", older + "/gh.deb.mirror.part",
		// The user's own.
		"notes/gh.deb", old + "/readme.txt",
		old[:63] + "d/code-server.deb", codeNow + "/code-server.deb",
		old[:63] + "e/mise.tar.gz", old[:63] + "e/lock", old[:63] + "f/" + older + "/mise.tar.gz", miseNow + "/mise.tar.gz", miseNow + "/" + npmNow + "/mise.tar.gz",
	}
	home := t.TempDir()
	downloads := filepath.Join(home, ".cache/tool-downloads")
	plant(t, downloads, files...)
	all := treeOf(t, downloads)
	gh, code, mise := toolVersionValue(t, "CAGE_GH_VERSION"), toolVersionValue(t, "CAGE_CODE_SERVER_VERSION"), toolVersionValue(t, "CAGE_MISE_VERSION")
	plant(t, home, ".local/bin/mise=#!/bin/sh\necho "+mise+" linux-x64\n")
	if err := os.Chmod(filepath.Join(home, ".local/bin/mise"), 0o755); err != nil {
		t.Fatal(err)
	}

	// A program that does not answer, or still answers with an earlier version.
	runFormerDownloads(t, home, "cage_discard_former_downloads gh || :")
	runFormerDownloads(t, home, "cage_discard_former_downloads gh || :", "GH=2.1.0")
	// Another installation holds the folders.
	runFormerDownloads(t, home, "cage_discard_former_downloads gh || :", "GH="+gh, "HELD=1")
	if got := treeOf(t, downloads); got != all {
		t.Fatalf("removed too early:\n%s", got)
	}

	// Without `|| :` a failure would show as a stopped update.
	out := runFormerDownloads(t, home, "cage_discard_former_downloads mise\ncage_discard_former_downloads gh\ncage_discard_former_downloads code-server", "GH="+gh, "CODE="+code)
	want := []string{
		ghNow + "/gh.deb", ghNow + "/lock", partial + "/gh.deb.part", older + "/gh.deb.mirror.part", older + "/lock",
		"notes/gh.deb", old + "/readme.txt", old + "/lock",
		codeNow + "/code-server.deb", miseNow + "/mise.tar.gz", miseNow + "/" + npmNow + "/mise.tar.gz",
	}
	sort.Strings(want)
	if got := treeOf(t, downloads); got != strings.Join(want, "\n") {
		t.Fatalf("left:\n%s\nwant:\n%s\n%s", got, strings.Join(want, "\n"), out)
	}
	for _, folder := range []string{old[:63] + "d", old[:63] + "e", old[:63] + "f"} {
		if _, err := os.Stat(filepath.Join(downloads, folder)); !os.IsNotExist(err) {
			t.Fatalf("an empty folder stayed: %s, %v", folder, err)
		}
	}
	if !strings.Contains(out, "Removed 2 archives of earlier gh versions.") {
		t.Fatalf("the log does not name the removal:\n%s", out)
	}
	// A second update finds nothing to remove.
	if out := runFormerDownloads(t, home, "cage_discard_former_downloads gh\ncage_discard_former_downloads code-server", "GH="+gh, "CODE="+code); strings.Contains(out, "Removed") {
		t.Fatalf("removed again:\n%s", out)
	}
}

// Claude Code's archive has a second copy in npm's cache, under the same
// checksum. Only the copies of earlier versions go; the rest of npm's cache
// is the user's.
func TestUpdateKeepsOneClaudeDownload(t *testing.T) {
	old, now := strings.Repeat("a", 128), strings.Repeat("b", 128)
	copyOf := func(sum string) string {
		return ".npm/_cacache/content-v2/sha512/" + sum[:2] + "/" + sum[2:4] + "/" + sum[4:]
	}
	const archive = "/claude-code-linux-x64.tgz"
	setup := func(t *testing.T, notes ...string) string {
		home := t.TempDir()
		plant(t, home, copyOf(old), copyOf(now), copyOf(strings.Repeat("c", 128)), ".npm/_cacache/index-v5/aa/bb/cc")
		plant(t, filepath.Join(home, ".cache/tool-downloads"), append([]string{old + archive, old + "/lock", now + archive, now + "/lock"}, notes...)...)
		return home
	}
	kept := strings.Join([]string{".cache/tool-downloads/" + now + archive, ".cache/tool-downloads/" + now + "/lock", ".cache/tool-downloads/" + now + "/version", copyOf(now), copyOf(strings.Repeat("c", 128)), ".npm/_cacache/index-v5/aa/bb/cc"}, "\n")

	home := setup(t, old+"/version=2.1.9\n", now+"/version=2.1.10\n")
	runFormerDownloads(t, home, "cage_discard_former_downloads claude", "CLAUDE=2.1.10")
	if got := treeOf(t, home); got != kept {
		t.Fatalf("left:\n%s\nwant:\n%s", got, kept)
	}

	// Archives without a note of their version: the one in use is found by
	// what it holds, and noted.
	home = setup(t)
	pack := `for v in a:2.1.9 b:2.1.10; do
  sum=$(printf "%0128d" 0 | tr 0 "${v%%:*}")
  mkdir -p pack/package; printf '{"name":"@anthropic-ai/claude-code-linux-x64","version":"%s"}' "${v#*:}" > pack/package/package.json
  tar -czf "$HOME/.cache/tool-downloads/$sum/claude-code-linux-x64.tgz" -C pack package; rm -r pack
done
`
	runFormerDownloads(t, home, pack+"cage_discard_former_downloads claude", "CLAUDE=2.1.10")
	if got := treeOf(t, home); got != kept {
		t.Fatalf("without notes, left:\n%s\nwant:\n%s", got, kept)
	}

	// The installed version is none of them, or does not run.
	for _, version := range []string{"2.1.11", ""} {
		home = setup(t, old+"/version=2.1.9\n", now+"/version=2.1.10\n")
		before := treeOf(t, home)
		runFormerDownloads(t, home, "cage_discard_former_downloads claude || :", "CLAUDE="+version)
		if got := treeOf(t, home); got != before {
			t.Fatalf("version %q: removed without knowing the one in use:\n%s", version, got)
		}
	}
}

// The download of Claude Code notes its version for the next update.
func TestClaudeDownloadNotesItsVersion(t *testing.T) {
	home := t.TempDir()
	runFormerDownloads(t, home, `npm() { if [ "$1" = view ]; then echo '{}'; fi; }
jq() { cat >/dev/null; case "$2" in .integrity*) printf 'sha512-%s\n' "$(printf '%064d' 0 | base64 | tr -d '\n')" ;; *) echo https://registry.npmjs.org/x.tgz ;; esac; }
cage_download_tool() { : > "$3"; }
cage_cache_claude amd64 2.1.10`)
	sum := strings.Repeat("30", 64)
	if b, err := os.ReadFile(filepath.Join(home, ".cache/tool-downloads", sum, "version")); err != nil || string(b) != "2.1.10\n" {
		t.Fatalf("version note: %q, %v\n%s", b, err, treeOf(t, home))
	}
}

// APT keeps the archive of every version it installed. Only those before the
// installed one go, of the packages named, and only under APT's own name.
func TestUpdateKeepsOnePackageArchive(t *testing.T) {
	home := t.TempDir()
	deb := func(name, version, arch string) string {
		return name + "_" + strings.ReplaceAll(version, ":", "%3a") + "_" + arch + ".deb=" + name + "\t" + version + "\t" + arch + "\n"
	}
	stay := []string{
		deb("chromium", "143.0.2-1~deb13u1", "amd64"),
		// Downloaded for an update that did not get to install it.
		deb("chromium", "144.0.1-1~deb13u1", "amd64"),
		deb("chromium", "142.0.1-1~deb13u1", "arm64"),
		"chromium_mine.deb=chromium\t1.0\tamd64\n",
		"chromium_142.0.9-1_amd64.deb=broken",
		deb("chromium-driver", "142.0.1-1~deb13u1", "amd64"),
		deb("libfoo", "1:1.0-1", "amd64"),
		deb("removed-app", "1.0", "amd64"),
		deb("epoch-app", "1:2.0", "amd64"),
		"partial/chromium_145.0.1-1_amd64.deb",
	}
	plant(t, filepath.Join(home, "archives"), append([]string{
		deb("chromium", "142.0.1-1~deb13u1", "amd64"),
		deb("chromium", "141.0.7-1~deb13u1", "amd64"),
		deb("chromium-common", "142.0.1-1~deb13u1", "amd64"),
		deb("epoch-app", "1:1.9", "amd64"),
	}, stay...)...)
	plant(t, home, "installed=chromium installed 143.0.2-1~deb13u1 amd64\nchromium-common installed 143.0.2-1~deb13u1 amd64\nchromium-driver installed 143.0.2-1~deb13u1 amd64\nremoved-app config-files 2.0 amd64\nepoch-app installed 1:2.0 amd64\nlibfoo installed 1:2.0-1 amd64\n")
	out := runFormerDownloads(t, home, "cage_discard_former_packages chromium chromium-common chromium-l10n removed-app epoch-app")
	var want []string
	for _, file := range stay {
		name, _, _ := strings.Cut(file, "=")
		want = append(want, name)
	}
	sort.Strings(want)
	if got := treeOf(t, filepath.Join(home, "archives")); got != strings.Join(want, "\n") {
		t.Fatalf("left:\n%s\nwant:\n%s\n%s", got, strings.Join(want, "\n"), out)
	}
}

// Former downloads go right after the update of each program, and never in a
// first installation: what that one downloads stays, for repairs and for the
// full package's data.
func TestOnlyUpdatesDiscardFormerDownloads(t *testing.T) {
	update := ToolsUpdateScript()
	for _, want := range []string{
		"\ncage_install_tool mise\ncage_discard_former_downloads mise || :\n",
		"\ncage_install_tool gh\ncage_discard_former_downloads gh || :\n",
		"\ncage_install_tool code-server\ncage_discard_former_downloads code-server || :\n",
		"\ncage_install_tool claude\ncage_discard_former_downloads claude || :\n",
		"\ncage_install_chromium\nif timeout 60 chromium --version </dev/null >/dev/null 2>&1; then cage_discard_former_packages chromium ",
	} {
		if !strings.Contains(update, want) {
			t.Errorf("the update lacks %q", want)
		}
	}
	installed := strings.Index(claudeDesktopInstall, "= 'install ok installed'\n")
	if removed := strings.Index(claudeDesktopInstall, "\ncage_discard_former_packages claude-desktop || :\n"); installed < 0 || removed < installed {
		t.Error("the Claude Desktop update does not remove the earlier packages once the new one is installed")
	}
	setup, err := os.ReadFile("../../agent-vm.setup.sh")
	if err != nil {
		t.Fatal(err)
	}
	call := regexp.MustCompile(`(?m)^[^#\n]*cage_discard_former_\w+ [a-z"$]`)
	for name, script := range map[string]string{"setup": GuestSetup, "start": DefaultConfig().StartScript(), "tool setup": string(setup)} {
		if found := call.FindString(script); found != "" {
			t.Errorf("%s removes downloads: %s", name, found)
		}
	}
}
