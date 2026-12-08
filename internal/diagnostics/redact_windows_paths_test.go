package diagnostics

import (
	"encoding/json"
	"os/exec"
	"strings"
	"testing"
)

// Issue #1519: several Windows paths on one line, as in QEMU's arguments.
// Each must go, and none may leave the user name behind.
var windowsPathLines = []struct {
	In   string `json:"in"`
	Want string `json:"want"`
}{
	{`qemu -L C:\Program Files\Cage lite\share -drive file=D:\Users\alice\cage\disk.img,if=virtio`,
		"qemu -L [home path]"},
	{`copy C:\Users\alice\a.txt D:\Users\alice\b.txt`, "copy [home path]"},
	{`from C:/Users/alice/x to E:/data/alice/y`, "from [home path]"},
	// A log written before the fix already lost the second drive letter.
	{`-L [home path]:\Users\alice\cage\disk.img,if=virtio`, "-L [home path]"},
	// A quote still ends the path, and a time after it stays.
	{`open "C:\Users\alice\x.txt" at 10:20:30`, `open "[home path]" at 10:20:30`},
}

func TestRedactSeveralWindowsPathsOnOneLine(t *testing.T) {
	for _, tc := range windowsPathLines {
		got := Redact(tc.In)
		if got != tc.Want || strings.Contains(got, "alice") {
			t.Errorf("Redact(%q) = %q, want %q", tc.In, got, tc.Want)
		}
		if Redact(got) != got {
			t.Errorf("not stable: %q", got)
		}
	}
}

// The guest's runner compiles the same expressions with Python's re
// (GuestRunner). Run them there too when a Python is at hand.
func TestRedactWindowsPathsInPython(t *testing.T) {
	python, err := exec.LookPath("python3")
	if err != nil {
		if python, err = exec.LookPath("python"); err != nil {
			t.Skip("python unavailable")
		}
	}
	// Windows may answer "python" with a store stub that runs nothing.
	if out, err := exec.Command(python, "-I", "-c", "import json,re").CombinedOutput(); err != nil {
		t.Skipf("python unusable: %v %s", err, out)
	}
	lines, _ := json.Marshal(windowsPathLines)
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
	if len(got) != len(windowsPathLines) {
		t.Fatalf("python output: %s", out)
	}
	for i, line := range got {
		var text string
		if err := json.Unmarshal([]byte(strings.TrimSpace(line)), &text); err != nil {
			t.Fatalf("line %d: %v %q", i, err, line)
		}
		if text != windowsPathLines[i].Want {
			t.Errorf("python: %q -> %q, want %q", windowsPathLines[i].In, text, windowsPathLines[i].Want)
		}
	}
}
