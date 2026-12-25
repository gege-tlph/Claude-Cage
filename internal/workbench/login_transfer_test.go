package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"testing"
)

func TestLoginTransferPythonScript(t *testing.T) {
	t.Parallel()
	py := ""
	for _, candidate := range []string{"python3", "python"} {
		// The environment has 3.11 or later.
		resolved, err := exec.LookPath(candidate)
		if err == nil && exec.Command(resolved, "-c", "import sys, sqlite3; raise SystemExit(sys.version_info < (3, 11))").Run() == nil {
			py = resolved
			break
		}
	}
	if py == "" {
		t.Skip("python 3.11 not found")
	}
	if out, err := exec.Command(py, "-B", "-m", "unittest", "login_transfer_test.py").CombinedOutput(); err != nil {
		t.Fatalf("login_transfer_test.py failed: %v\n%s", err, out)
	}
}

func TestLoginTransferRecordIsReadBack(t *testing.T) {
	t.Parallel()
	profile := t.TempDir()
	if loadLoginTransfer(profile) != nil {
		t.Fatal("a record out of nothing")
	}
	first, err := BeginLoginTransfer(profile)
	if err != nil {
		t.Fatal(err)
	}
	second, err := BeginLoginTransfer(profile)
	if err != nil || first.ID == second.ID {
		t.Fatal("two runs share a number", err)
	}
	if record := loadLoginTransfer(profile); record == nil || record.ID != second.ID || record.Result != "failed" || record.Code != "interrupted" {
		t.Fatalf("%+v", record)
	}
	if _, err := second.Finish(profile, []byte(`{"reply":{},"result":{"op":"snapshot","result":"ok","desktop":"missing"}}`), 0); err != nil {
		t.Fatal(err)
	}
	if record := loadLoginTransfer(profile); record == nil || record.Result != "ok" || record.Op != "snapshot" || record.Desktop != "missing" {
		t.Fatalf("%+v", record)
	}
	// Each code that the program ends with is one of the record's.
	for _, refused := range regexp.MustCompile(`Refused\("([a-z_]+)"\)`).FindAllStringSubmatch(loginTransferScript, -1) {
		if !slices.Contains(loginTransferCodes, refused[1]) {
			t.Errorf("%s is recorded as internal", refused[1])
		}
	}
	for _, damaged := range []string{"", "{", `{"version":2}`} {
		if err := os.WriteFile(filepath.Join(profile, loginTransferFile), []byte(damaged), 0o600); err != nil {
			t.Fatal(err)
		}
		if record := loadLoginTransfer(profile); record != nil {
			t.Fatalf("%q: %+v", damaged, record)
		}
	}
}
