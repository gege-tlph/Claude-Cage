package hostbridge

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/paths"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func startHostModeBridge(t *testing.T, protected ...string) (*Bridge, string) {
	t.Helper()
	defaultDir := t.TempDir()
	token, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	jobs := NewJobs()
	t.Cleanup(jobs.Close)
	bridge, err := Start(token, Command{
		Jobs:        jobs,
		AllowAnyDir: true,
		DefaultDir:  func() string { return defaultDir },
		ProtectedDirs: func() []string {
			return protected
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bridge.Close() })
	return bridge, defaultDir
}

func callToolJSON[Out any](t *testing.T, bridge *Bridge, name string, args any) (Out, *mcp.CallToolResult) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session, err := bridge.connect(ctx, bridge.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatal(err)
	}
	var out Out
	if !result.IsError && result.StructuredContent != nil {
		raw, _ := json.Marshal(result.StructuredContent)
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
	}
	return out, result
}

func TestHostModeCommandUsesCurrentProjectOrHome(t *testing.T) {
	home, other, active := t.TempDir(), t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	c := Command{
		AllowAnyDir: true,
		Dirs:        func() []string { return []string{other, active} },
	}
	for _, tc := range []struct {
		name, current, requested, dir string
		inProject                     bool
	}{
		{"active shared project", active, "", active, true},
		{"no active host project", "", "", home, false},
		{"explicit shared directory", "", other, other, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c.DefaultDir = func() string { return tc.current }
			wantDir, err := paths.Resolve(tc.dir)
			if err != nil {
				t.Fatal(err)
			}
			wantProject := ""
			if tc.inProject {
				wantProject = wantDir
			}
			dir, project, err := c.resolveDir(tc.requested)
			if err != nil || dir != wantDir || project != wantProject {
				t.Fatalf("resolveDir(%q) = %q, %q, %v; want %q, %q", tc.requested, dir, project, err, wantDir, wantProject)
			}
		})
	}
}

func TestHostModeCommandRunsWithoutAnyProjectAndSupportsStdinEnv(t *testing.T) {
	bridge, _ := startHostModeBridge(t)
	anywhere := t.TempDir()

	var cmd string
	if runtime.GOOS == "windows" {
		cmd = `$inputText = [Console]::In.ReadToEnd(); Write-Output "$env:HOST_AGENT_TAG|$inputText"`
	} else {
		cmd = `printf '%s|%s' "$HOST_AGENT_TAG" "$(cat)"`
	}

	out, res := callToolJSON[commandOutput](t, bridge, "run_command", commandInput{
		Command: cmd,
		Dir:     anywhere,
		Stdin:   "hello-from-stdin",
		Env:     map[string]string{"HOST_AGENT_TAG": "codex-collab"},
	})
	if res.IsError || out.ExitCode != 0 {
		t.Fatalf("run_command failed: err=%v out=%+v", res.IsError, out)
	}
	if !strings.Contains(out.Output, "codex-collab|hello-from-stdin") {
		t.Fatalf("unexpected output: %q", out.Output)
	}
}

func TestHostModeToolsAreCompletelyNeutral(t *testing.T) {
	bridge, _ := startHostModeBridge(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	session, err := bridge.connect(ctx, bridge.Token())
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()

	tools, err := session.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{}
	for _, name := range CommandTools(true, true) {
		want[name] = false
	}
	for _, tool := range tools.Tools {
		if word, found := CheckWording(tool); found {
			t.Errorf("tool %s leaked reserved word %q", tool.Name, word)
		}
		if _, ok := want[tool.Name]; ok {
			want[tool.Name] = true
		}
	}
	for name, seen := range want {
		if !seen {
			t.Errorf("expected tool %q was not registered", name)
		}
	}

	prompts, err := session.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(prompts.Prompts) != 1 || prompts.Prompts[0].Name != "commands" {
		t.Fatalf("prompts = %+v", prompts.Prompts)
	}
	if word, found := CheckPromptWording(prompts.Prompts[0]); found {
		t.Fatalf("prompt leaked reserved word %q", word)
	}
	got, err := session.GetPrompt(ctx, &mcp.GetPromptParams{
		Name:      "commands",
		Arguments: map[string]string{"request": "inspect desktop"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if word, found := CheckPromptResultWording(got); found {
		t.Fatalf("prompt result leaked reserved word %q", word)
	}
}

func TestHostModeFileToolsReadWriteEditListSearch(t *testing.T) {
	bridge, _ := startHostModeBridge(t)
	root := t.TempDir()
	target := filepath.Join(root, "nested", "notes.txt")

	// 1. Write (creates parent directories)
	wOut, wRes := callToolJSON[writeLocalFileOutput](t, bridge, "write_local_file", writeLocalFileInput{
		Path:    target,
		Content: "alpha\nbeta\ngamma\nbeta\n",
	})
	if wRes.IsError || !wOut.Created || wOut.BytesWritten != len("alpha\nbeta\ngamma\nbeta\n") {
		t.Fatalf("write failed: res=%v out=%+v", wRes, wOut)
	}

	// 2. Append
	aOut, aRes := callToolJSON[writeLocalFileOutput](t, bridge, "write_local_file", writeLocalFileInput{
		Path:    target,
		Content: "delta\n",
		Append:  true,
	})
	if aRes.IsError || aOut.Created {
		t.Fatalf("append failed: res=%v out=%+v", aRes, aOut)
	}

	// 3. Read with line range
	rOut, rRes := callToolJSON[readLocalFileOutput](t, bridge, "read_local_file", readLocalFileInput{
		Path:      target,
		StartLine: 2,
		EndLine:   4,
	})
	if rRes.IsError || rOut.Content != "beta\ngamma\nbeta" || rOut.TotalLines != 5 {
		t.Fatalf("read failed: res=%v out=%+v", rRes, rOut)
	}

	// 4. Edit: ambiguous without replace_all fails, succeeds with replace_all
	if _, eRes := callToolJSON[editLocalFileOutput](t, bridge, "edit_local_file", editLocalFileInput{
		Path:    target,
		OldText: "beta",
		NewText: "BETA",
	}); !eRes.IsError {
		t.Fatal("ambiguous edit unexpectedly succeeded")
	}
	eOut, eRes := callToolJSON[editLocalFileOutput](t, bridge, "edit_local_file", editLocalFileInput{
		Path:       target,
		OldText:    "beta",
		NewText:    "BETA",
		ReplaceAll: true,
	})
	if eRes.IsError || eOut.Replacements != 2 {
		t.Fatalf("edit replace_all failed: res=%v out=%+v", eRes, eOut)
	}

	// 5. Binary file is rejected by read_local_file
	binFile := filepath.Join(root, "blob.bin")
	if err := os.WriteFile(binFile, []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, bRes := callToolJSON[readLocalFileOutput](t, bridge, "read_local_file", readLocalFileInput{Path: binFile}); !bRes.IsError {
		t.Fatal("binary file read was not rejected")
	}

	// 6. List directory recursively with pattern
	lOut, lRes := callToolJSON[listLocalDirOutput](t, bridge, "list_local_dir", listLocalDirInput{
		Path:     root,
		MaxDepth: 3,
		Pattern:  "*.txt",
	})
	if lRes.IsError || len(lOut.Entries) != 1 || lOut.Entries[0].Name != "notes.txt" {
		t.Fatalf("list failed: res=%v out=%+v", lRes, lOut)
	}

	// 7. Search files by text and regex
	sOut, sRes := callToolJSON[searchLocalFilesOutput](t, bridge, "search_local_files", searchLocalFilesInput{
		Dir:   root,
		Query: "BETA",
		Glob:  "*.txt",
	})
	if sRes.IsError || len(sOut.Matches) != 2 || sOut.Matches[0].Line != 2 || sOut.Matches[1].Line != 4 {
		t.Fatalf("search failed: res=%v out=%+v", sRes, sOut)
	}
}

// What comes back is always one unbroken run of lines, StartLine to EndLine:
// Claude reads on from EndLine + 1 and would never learn of a gap.
func TestReadLocalFileStopsAtTheFirstLineThatDoesNotFit(t *testing.T) {
	bridge, _ := startHostModeBridge(t)
	target := filepath.Join(t.TempDir(), "source.txt")
	long := strings.Repeat("x", 40)
	for _, tc := range []struct {
		name      string
		text      string
		in        readLocalFileInput
		content   string
		start     int
		end       int
		total     int
		truncated bool
	}{
		{
			name:    "short lines after the long one",
			text:    "one\ntwo\n" + long + "\n\n}\nend\n",
			in:      readLocalFileInput{MaxBytes: 20},
			content: "one\ntwo", start: 1, end: 2, total: 6, truncated: true,
		},
		{
			name:    "continued from the line that did not fit",
			text:    "one\ntwo\n" + long + "\n\n}\nend\n",
			in:      readLocalFileInput{StartLine: 3, MaxBytes: 60},
			content: long + "\n\n}\nend", start: 3, end: 6, total: 6,
		},
		{
			name:    "blank lines at the start",
			text:    "\n\ntext\n",
			content: "\n\ntext", start: 1, end: 3, total: 3,
		},
		{
			name:    "the first line does not fit",
			text:    long + "\n\nend\n",
			in:      readLocalFileInput{MaxBytes: 20},
			content: "", start: 1, end: 0, total: 3, truncated: true,
		},
		{
			name:    "a range with nothing left out",
			text:    "one\n\nthree\n" + long + "\n",
			in:      readLocalFileInput{StartLine: 2, EndLine: 3, MaxBytes: 20},
			content: "\nthree", start: 2, end: 3, total: 4,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(target, []byte(tc.text), 0o600); err != nil {
				t.Fatal(err)
			}
			tc.in.Path = target
			out, res := callToolJSON[readLocalFileOutput](t, bridge, "read_local_file", tc.in)
			if res.IsError || out.Content != tc.content || out.StartLine != tc.start || out.EndLine != tc.end ||
				out.TotalLines != tc.total || out.Truncated != tc.truncated {
				t.Fatalf("res=%v out=%+v", res, out)
			}
		})
	}
}

// The approval sees what a write puts in the file and what an edit replaces;
// a refused change leaves the file as it was.
func TestHostModeFileApprovalSeesTheChange(t *testing.T) {
	var asked []FileRequest
	refuse := false
	token, err := NewToken()
	if err != nil {
		t.Fatal(err)
	}
	bridge, err := Start(token, Command{
		AllowAnyDir: true,
		DefaultDir:  t.TempDir,
		ApproveFile: func(_ context.Context, request FileRequest) error {
			asked = append(asked, request)
			if refuse {
				return errors.New("refused")
			}
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = bridge.Close() })
	target := filepath.Join(t.TempDir(), "notes.txt")
	if _, res := callToolJSON[writeLocalFileOutput](t, bridge, "write_local_file", writeLocalFileInput{Path: target, Content: "alpha\n"}); res.IsError {
		t.Fatalf("write: %v", res)
	}
	if _, res := callToolJSON[editLocalFileOutput](t, bridge, "edit_local_file", editLocalFileInput{Path: target, OldText: "alpha", NewText: "beta"}); res.IsError {
		t.Fatalf("edit: %v", res)
	}
	if len(asked) != 2 || asked[0].Content != "alpha\n" || asked[1].OldText != "alpha" || asked[1].NewText != "beta" {
		t.Fatalf("asked about %+v", asked)
	}
	refuse = true
	if _, res := callToolJSON[writeLocalFileOutput](t, bridge, "write_local_file", writeLocalFileInput{Path: target, Content: strings.Repeat("x", 3<<20)}); !res.IsError {
		t.Fatal("a refused write returned a result")
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "beta\n" {
		t.Fatalf("a refused write changed the file: %q %v", data, err)
	}
}

func TestHostModeProtectsProfileDirectoriesAndSymlinks(t *testing.T) {
	protected := t.TempDir()
	secret := filepath.Join(protected, "secrets.json")
	if err := os.WriteFile(secret, []byte(`{"token":"top-secret"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	bridge, _ := startHostModeBridge(t, protected)

	if _, res := callToolJSON[readLocalFileOutput](t, bridge, "read_local_file", readLocalFileInput{Path: secret}); !res.IsError {
		t.Fatal("protected file was readable")
	}
	if _, res := callToolJSON[writeLocalFileOutput](t, bridge, "write_local_file", writeLocalFileInput{
		Path:    filepath.Join(protected, "sub", "pwn.txt"),
		Content: "bad",
	}); !res.IsError {
		t.Fatal("protected directory was writable")
	}
	if _, res := callToolJSON[listLocalDirOutput](t, bridge, "list_local_dir", listLocalDirInput{Path: protected}); !res.IsError {
		t.Fatal("protected directory was listable")
	}
	if _, res := callToolJSON[commandOutput](t, bridge, "run_command", commandInput{Command: "echo hi", Dir: protected}); !res.IsError {
		t.Fatal("run_command accepted protected directory as dir")
	}

	// Symlink escape into protected dir must also be blocked on write and read.
	outside := t.TempDir()
	link := filepath.Join(outside, "escape")
	if err := os.Symlink(protected, link); err != nil {
		t.Skip("symlinks unavailable:", err)
	}
	if _, res := callToolJSON[readLocalFileOutput](t, bridge, "read_local_file", readLocalFileInput{
		Path: filepath.Join(link, "secrets.json"),
	}); !res.IsError {
		t.Fatal("symlink escape read into protected dir succeeded")
	}
	if _, res := callToolJSON[writeLocalFileOutput](t, bridge, "write_local_file", writeLocalFileInput{
		Path:    filepath.Join(link, "newfile.txt"),
		Content: "bad",
	}); !res.IsError {
		t.Fatal("symlink escape write into protected dir succeeded")
	}
}
