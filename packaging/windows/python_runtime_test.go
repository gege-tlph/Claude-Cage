package windows

import (
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
)

func packagingSource(t *testing.T, path string) string {
	t.Helper()
	source, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(source), "\r\n", "\n")
}

// The bundled Python comes from python.org at a fixed digest, is checked for
// its publisher and lands where the workbench looks for it.
func TestBundledPythonIsPinnedAndChecked(t *testing.T) {
	var dependencies struct {
		Python struct{ Version, File, URL, Algorithm, Hash, License string }
	}
	if err := json.Unmarshal([]byte(packagingSource(t, "dependencies.json")), &dependencies); err != nil {
		t.Fatal(err)
	}
	python := dependencies.Python
	if python.File != "python-"+python.Version+"-embed-amd64.zip" || python.URL != "https://www.python.org/ftp/python/"+python.Version+"/"+python.File ||
		python.Algorithm != "SHA256" || !regexp.MustCompile(`^[0-9a-f]{64}$`).MatchString(python.Hash) || python.License == "" {
		t.Errorf("%+v", python)
	}
	inOrder(t, packagingSource(t, "../../scripts/build-windows.ps1"),
		"Get-VerifiedDependency $dependencies.python $DependencyCache",
		"Join-Path $resources 'runtime/python'",
		"Assert-WindowsPythonRuntime $pythonTarget",
		"Join-Path $resources 'licenses/python'")
	inOrder(t, packagingSource(t, "../../internal/workbench/transfer_plugin.go"), `"runtime", "python", "python.exe"`)
	if !strings.Contains(packagingSource(t, "../../NOTICE"), "Python "+python.Version) {
		t.Errorf("NOTICE does not name Python %s", python.Version)
	}
}
