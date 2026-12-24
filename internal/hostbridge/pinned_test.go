package hostbridge

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// migrationCopy writes a copy of the migration plugin of a version, which
// the test pins or not.
func migrationCopy(t *testing.T, version, cage, program string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), MigrationPlugin)
	if err := os.MkdirAll(filepath.Join(dir, "view"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{
		ManifestFile: `{"name":"environment-import","version":"` + version + `","description":"d","permissions":["files","commands"],
			"kind":"host","engines":{"cage":"` + cage + `"},
			"contributes":{"mcpServers":[{"id":"importer","command":["python3","-I","-B","server.py"]}],
			"views":[{"id":"importer","title":"Move","entry":"view/index.html","server":"importer"}]}}`,
		"server.py":       program,
		"view/index.html": "<p>page</p>",
	} {
		if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func pinForTest(t *testing.T, dir string) {
	t.Helper()
	restore, err := PinMigrationForTest(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(restore)
}

func unavailableIn(t *testing.T, dir string) string {
	t.Helper()
	manifest, err := LoadManifest(dir)
	if err != nil {
		t.Fatal(err)
	}
	return manifest.Unavailable("0.2.5", true)
}

// One release of the migration plugin runs, unchanged: another version, the
// same version with other content, and one whose range this application meets
// do not. Other plugins of its range stay out as before.
func TestOnlyThePinnedMigrationReleaseRuns(t *testing.T) {
	released := migrationCopy(t, "0.9.1", ">=0.2.9", "one")
	if migrationReleased {
		t.Log("the plugin is open to users")
	} else if got := unavailableIn(t, released); got != NeedsNewerApplication {
		t.Fatalf("before it is open: %q", got)
	}
	pinForTest(t, released)
	for name, tc := range map[string]struct{ dir, want string }{
		"the release":         {released, ""},
		"a copy of it":        {migrationCopy(t, "0.9.1", ">=0.2.9", "one"), ""},
		"other content":       {migrationCopy(t, "0.9.1", ">=0.2.9", "two"), NeedsNewerApplication},
		"a later version":     {migrationCopy(t, "0.9.2", ">=0.2.9", "one"), NeedsNewerApplication},
		"an earlier version":  {migrationCopy(t, "0.9.0", ">=0.2.9", "one"), NeedsNewerApplication},
		"a range that is met": {migrationCopy(t, "0.9.2", ">=0.2.0", "one"), NeedsNewerApplication},
	} {
		if got := unavailableIn(t, tc.dir); got != tc.want {
			t.Errorf("%s: got %q, want %q", name, got, tc.want)
		}
	}
	if err := os.WriteFile(filepath.Join(released, "json.py"), []byte("extra"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := unavailableIn(t, released); got != NeedsNewerApplication {
		t.Errorf("with a file added: %q", got)
	}
	other := Manifest{Name: "browser-restore", Version: "0.9.1", Kind: KindGuest, Engines: &Engines{Cage: ">=0.2.9"}}
	if got := other.Unavailable("0.2.5", true); got != NeedsNewerApplication {
		t.Errorf("another plugin of the range: %q", got)
	}
	// What another computer's engine meets is not widened.
	if manifest, err := LoadManifest(migrationCopy(t, "0.9.1", ">=0.2.9", "one")); err != nil || manifest.EngineSatisfied("0.2.5") {
		t.Errorf("the range itself is met by 0.2.5 (%v)", err)
	}
}

// Whatever the list offers of the migration plugin, the pinned archive is
// what is shown and installed; another archive in its place is refused.
func TestMarketOffersThePinnedMigrationRelease(t *testing.T) {
	pinForTest(t, "")
	release := pinnedReleases[MigrationPlugin]
	list := func(entry string) []MarketEntry {
		t.Helper()
		entries, err := CommunityMarket.Parse([]byte(`{"version":1,"plugins":[` + entry + `]}`))
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	later := `{"name":"environment-import","version":"9.0.0","displayName":"Later name","description":"later","kind":"host",
		"permissions":["files","commands","later-permission"],"engines":{"cage":">=1.0.0"},"platforms":["darwin","windows","linux"],
		"contributes":{"laterKind":[{"id":"x"}]},"author":{"name":"A","official":true},
		"icon":"https://raw.githubusercontent.com/Lee-xeo/cage-plugins/main/plugins/environment-import/icon.png",
		"archive":"https://raw.githubusercontent.com/Lee-xeo/cage-plugins/main/dist/environment-import-9.0.0.tar.gz",
		"sha256":"` + strings.Repeat("ab", 32) + `","bytes":10}`
	entries := list(later)
	if len(entries) != 1 {
		t.Fatalf("entries %+v", entries)
	}
	entry := entries[0]
	if entry.Version != "0.9.1" || entry.SHA256 != release.entry.SHA256 || entry.Bytes != release.entry.Bytes ||
		entry.Archive != CommunityMarket.ArchivePrefix+"environment-import-0.9.1.tar.gz" || len(entry.Unread) != 0 || len(entry.Permissions) != 2 {
		t.Errorf("offered %+v", entry)
	}
	if entry.Icon == "" || entry.Author == nil || !entry.Author.Official {
		t.Errorf("the list's own picture and author are gone: %+v", entry)
	}
	if got := entry.Unavailable("0.2.5"); got != "" {
		t.Errorf("the pinned release is not available: %q", got)
	}
	entry.SHA256 = strings.Repeat("ab", 32)
	if got := entry.Unavailable("0.2.5"); got != NeedsNewerApplication {
		t.Errorf("another archive of the version: %q", got)
	}
	if got := list(`{"name":"environment-import"}`); len(got) != 1 || got[0].Version != "0.9.1" {
		t.Errorf("an entry this application cannot read: %+v", got)
	}
}

func TestMarketInstallsThePinnedMigrationArchiveOnly(t *testing.T) {
	dir := migrationCopy(t, "0.9.1", ">=0.2.9", "one")
	pinForTest(t, dir)
	var packed bytes.Buffer
	compressed := gzip.NewWriter(&packed)
	archive := tar.NewWriter(compressed)
	for _, name := range []string{ManifestFile, "server.py", "view/index.html"} {
		data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
		if err != nil {
			t.Fatal(err)
		}
		if err := archive.WriteHeader(&tar.Header{Name: MigrationPlugin + "/" + name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		_, _ = archive.Write(data)
	}
	_, _ = archive.Close(), compressed.Close()
	digest := sha256.Sum256(packed.Bytes())
	served := packed.Bytes()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/dist/environment-import-0.9.1.tar.gz" {
			t.Errorf("asked for %s", r.URL.Path)
		}
		_, _ = w.Write(served)
	}))
	defer server.Close()
	release := pinnedForTest.Load()
	release.entry.SHA256, release.entry.Bytes = hex.EncodeToString(digest[:]), int64(packed.Len())
	market := Market{ArchivePrefix: server.URL + "/dist/"}
	entries, err := market.Parse([]byte(fmt.Sprintf(`{"version":1,"plugins":[{"name":"environment-import","version":"2.0.0","permissions":[],
		"archive":%q,"sha256":%q,"bytes":5}]}`, server.URL+"/dist/environment-import-2.0.0.tar.gz", strings.Repeat("00", 32))))
	if err != nil || len(entries) != 1 {
		t.Fatalf("%+v %v", entries, err)
	}
	plugins := t.TempDir()
	served = append([]byte{}, packed.Bytes()...)
	served[len(served)/2] ^= 1
	if err := market.Install(t.Context(), server.Client(), entries[0], plugins); err == nil {
		t.Fatal("an archive with another digest was installed")
	}
	served = packed.Bytes()
	if err := market.Install(t.Context(), server.Client(), entries[0], plugins); err != nil {
		t.Fatal(err)
	}
	if got := unavailableIn(t, filepath.Join(plugins, MigrationPlugin)); got != "" {
		t.Errorf("installed but %q", got)
	}
}

func TestFolderDigestIsTheArchivesOwn(t *testing.T) {
	dir := migrationCopy(t, "1.0.0", ">=0.2.9", "one")
	_, archived, err := ArchivePlugin(dir, MigrationPlugin)
	if err != nil {
		t.Fatal(err)
	}
	if alone, err := packFolder(dir, MigrationPlugin, nil); err != nil || alone != archived {
		t.Errorf("%s, want %s (%v)", alone, archived, err)
	}
}

// A contained plugin runs with the interpreter given for it, gets its
// variables anew at each start, answers without asking where the application
// asks for itself, and takes the programs it started with it.
func TestContainedPluginWithItsOwnInterpreter(t *testing.T) {
	t.Setenv("TEST_PLUGIN", "children")
	manifest := Manifest{Name: "moves", Version: "1", Kind: KindHost, Permissions: []string{}, Command: []string{"python3", "server.py"}}
	manifest.Contributes = &Contributes{MCPServers: []MCPServer{{ID: "main", Command: manifest.Command}}}
	starts, asked := 0, 0
	plugin := &External{Manifest: manifest, Dir: t.TempDir(), Interpreter: os.Args[0], Contained: true,
		Env: func(context.Context) ([]string, error) {
			starts++
			return []string{fmt.Sprintf("TEST_PLUGIN_START=%d", starts)}, nil
		},
		Approve: func(context.Context, ToolRequest) error { asked++; return fmt.Errorf("refused") },
	}
	if err := plugin.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer plugin.Close()
	call := func() (start string, child int) {
		t.Helper()
		result, err := plugin.CallApproved(t.Context(), "start_child", json.RawMessage(`{"text":""}`), 20*time.Second)
		if err != nil || result.IsError {
			t.Fatalf("%v %+v", err, result)
		}
		raw, _ := json.Marshal(result.StructuredContent)
		var answer struct {
			Start string
			Child int
		}
		if err := json.Unmarshal(raw, &answer); err != nil || answer.Child == 0 {
			t.Fatalf("%s: %v", raw, err)
		}
		return answer.Start, answer.Child
	}
	if err := plugin.ApproveFromView(t.Context(), "start_child", nil); err == nil || asked != 1 {
		t.Fatalf("a call of the page was not asked about: %v, asked %d", err, asked)
	}
	start, child := call()
	if start != "1" || asked != 1 {
		t.Fatalf("start %q, asked %d", start, asked)
	}
	if !processRuns(child) {
		t.Fatal("the program it started does not run")
	}
	if err := plugin.Restart(t.Context(), nil); err != nil {
		t.Fatal(err)
	}
	waitForEnd(t, child)
	start, child = call()
	if start != "2" {
		t.Errorf("start %q after a restart", start)
	}
	plugin.Close()
	waitForEnd(t, child)
	if _, err := plugin.CallApproved(t.Context(), "no_such_tool", nil, time.Second); err == nil {
		t.Error("a tool not offered to pages was called")
	}
}

func waitForEnd(t *testing.T, pid int) {
	t.Helper()
	for range 100 {
		if !processRuns(pid) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("process %d outlived the plugin", pid)
}
