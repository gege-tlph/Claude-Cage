package diagnostics

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// Paths the environment spells its own way, UNC paths and addresses whose
// local part has an apostrophe; and text that only looks like them.
var morePathLines = []struct {
	In   string `json:"in"`
	Want string `json:"want"`
}{
	// A host drive inside the environment (paths.Guest).
	{`cd /d/Clients/AcmeCorp/repo/.claude/worktrees/task-x`, `cd [home path]`},
	{`/c/Users/alice/project failed`, `[home path]`},
	{`cwd=/d/Clients/AcmeCorp/repo`, `cwd=[home path]`},
	{`open "/d/Clients/AcmeCorp/a.txt" at 10:20:30`, `open "[home path]" at 10:20:30`},
	// UNC paths, also escaped once more.
	{`open \\wsl.localhost\Ubuntu\home\alice\x.txt`, `open [home path]`},
	{`copy \\nas\Clients\AcmeCorp\a.txt`, `copy [home path]`},
	{`path="\\nas\share\alice\x" kept`, `path="[home path]" kept`},
	{`path="\\\\nas\\share\\alice\\x"`, `path="[home path]"`},
	// The apostrophe belongs to the address; quotes around it stay.
	{`contact o'brien@example.com now`, `contact [email] now`},
	{`owner 'alice@example.com' set`, `owner '[email]' set`},
	// Not paths: a letter between slashes in a longer path, fractions,
	// an escaped line break inside a word, a URL, an apostrophe in a word.
	{`GET /api/v1/d/items 200`, `GET /api/v1/d/items 200`},
	{`ratio a/b/c and w/o 1/2/3`, `ratio a/b/c and w/o 1/2/3`},
	{`line one\\nline two`, `line one\\nline two`},
	{`fetch https://example.com/d/Clients/x`, `fetch [url]`},
	{`it's fine at /d/`, `it's fine at /d/`},
}

func TestRedactMorePaths(t *testing.T) {
	for _, tc := range morePathLines {
		got := Redact(tc.In)
		if got != tc.Want {
			t.Errorf("Redact(%q) = %q, want %q", tc.In, got, tc.Want)
		}
		if strings.Contains(got, "alice") || strings.Contains(got, "AcmeCorp") || strings.Contains(got, "brien") {
			t.Errorf("Redact(%q) left a name: %q", tc.In, got)
		}
		if Redact(got) != got {
			t.Errorf("not stable: %q", got)
		}
	}
}

// The guest's runner compiles the same expressions with Python's re.
func TestRedactMorePathsInPython(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		if python, err = exec.LookPath("python"); err != nil {
			t.Skip("python unavailable")
		}
	}
	if out, err := exec.Command(python, "-I", "-c", "import json,re").CombinedOutput(); err != nil {
		t.Skipf("python unusable: %v %s", err, out)
	}
	lines, _ := json.Marshal(morePathLines)
	script := "import json,re,sys\n" +
		"rules=[(re.compile(p),r) for p,r in json.loads(sys.argv[1])]\n" +
		"for case in json.loads(sys.argv[2]):\n" +
		" s=case['in']\n" +
		" for rx,r in rules: s=rx.sub(lambda m: m.expand(r), s)\n" +
		" print(json.dumps(s))\n"
	out, err := exec.Command(python, "-I", "-c", script, guestRules(), string(lines)).CombinedOutput()
	if err != nil {
		t.Fatalf("the guest's Python rejected the rules: %v %s", err, out)
	}
	got := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(got) != len(morePathLines) {
		t.Fatalf("python output: %s", out)
	}
	for i, line := range got {
		var text string
		if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &text); err != nil {
			t.Fatalf("line %d: %v %q", i, err, line)
		}
		// The host step (hostInMessage) runs after the rules in both; these
		// lines leave it nothing to do.
		if text != morePathLines[i].Want {
			t.Errorf("python: %q -> %q, want %q", morePathLines[i].In, text, morePathLines[i].Want)
		}
	}
}
