package workbench

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/exitpolicy"
	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

func firstStartWithIsolatedProxy(t *testing.T) *Server {
	t.Helper()
	// The startup path validates Lima's socket length before it reaches the
	// proxy. Keep the isolated profile short, including on Windows CI where
	// TMP normally points inside a per-run directory under RUNNER_TEMP.
	switch runtime.GOOS {
	case "darwin", "linux":
		t.Setenv("TMPDIR", "/tmp")
	case "windows":
		root := os.Getenv("RUNNER_TEMP")
		if root == "" {
			var err error
			root, err = os.UserHomeDir()
			if err != nil {
				t.Fatal(err)
			}
		}
		t.Setenv("TMP", root)
		t.Setenv("TEMP", root)
	}
	s := testServer(t)
	if err := writePrivate(filepath.Join(s.profile, "environment.json"), cage.EnvironmentRecord{Directory: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	setupUnreachableManagedProxy(t, s)
	physical, validate, start := physicalProxyInterface, validateProxyCore, startProxyCore
	t.Cleanup(func() { physicalProxyInterface, validateProxyCore, startProxyCore = physical, validate, start })
	physicalProxyInterface = func(context.Context) (string, error) { return "test-uplink", nil }
	validateProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
	startProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
	// A setup that is reached fails on this missing program, after the
	// image stage began.
	s.exe = filepath.Join(s.profile, "missing-test-executable")
	return s
}

func TestFirstStartReportsUnreachableProxyBeforeImageSetup(t *testing.T) {
	s := firstStartWithIsolatedProxy(t)
	if _, err := s.submitJob("start", func() error { return s.startEnvironment(false) }); err != nil {
		t.Fatal(err)
	}
	s.jobs.workers.Wait()
	job := s.jobs.snapshot()
	if job.SetupProgress != nil || job.Error != "启动环境失败，原因是连不上本机代理核心。解决建议：重试启动。" || job.Failure == nil || job.Failure.Tools[0] != "start" {
		t.Fatalf("expected a proxy preflight failure before image preparation, got %+v", job)
	}
}

// #1662: an exit that answers does not show that encrypted DNS works through
// the node; the first creation checks it before the image stage. A base
// already started is resumed without the check.
func TestFirstStartChecksEncryptedDNSBeforeImageSetup(t *testing.T) {
	s := firstStartWithIsolatedProxy(t)
	old := probeEnvironmentLocation
	t.Cleanup(func() { probeEnvironmentLocation = old })
	probeEnvironmentLocation = func(context.Context, cage.Config, exitpolicy.LookupOptions) (Location, error) {
		return Location{IP: "8.8.8.8", CountryCode: "US"}, nil
	}
	if _, err := s.submitJob("start", func() error { return s.startEnvironment(false) }); err != nil {
		t.Fatal(err)
	}
	s.jobs.workers.Wait()
	job := s.jobs.snapshot()
	// The reason names the applied node, as the card shows it (Subject).
	if job.SetupProgress != nil || !strings.HasPrefix(job.Error, "启动环境失败，原因是经「qa」用不了加密 DNS（") ||
		!strings.Contains(job.Error, "Quad9") || job.Failure == nil || job.Failure.Subject != "qa" || !slices.Contains(job.Failure.Tools, usererror.ToolSettingsDNS) {
		t.Fatalf("unusable DNS should be reported before creating the image: %+v", job)
	}
	dir := filepath.Join(s.profile, "state", "lima", "base-building")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"lima.yaml", "disk"} {
		if err := os.WriteFile(filepath.Join(dir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.submitJob("start", func() error { return s.startEnvironment(false) }); err != nil {
		t.Fatal(err)
	}
	s.jobs.workers.Wait()
	if job := s.jobs.snapshot(); job.SetupProgress == nil || strings.Contains(job.Error, "加密 DNS") {
		t.Fatalf("a started base was held back by the DNS check: %+v", job)
	}
}

func TestRunCagePreservesOriginalVMError(t *testing.T) {
	if os.Getenv("CAGE_TEST_START_FAILURE_HELPER") == "1" {
		fmt.Fprintln(os.Stderr, "Error: QEMU 启动失败：WHPX: Failed to enable nested virtualization, hr=80370302 token=private-test-token")
		fmt.Fprintln(os.Stderr, "Error: Failed to start base VM. Full log: local diagnostic logs")
		os.Exit(7)
	}
	t.Setenv("CAGE_TEST_START_FAILURE_HELPER", "1")
	s := testServer(t)
	if err := writePrivate(s.profile+string(os.PathSeparator)+"environment.json", map[string]string{"directory": t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s.exe = exe
	if _, err := s.submitJob("setup", func() error { return s.runCage("-test.run=^TestRunCagePreservesOriginalVMError$") }); err != nil {
		t.Fatal(err)
	}
	job := awaitJobIdle(t, &s.jobs)
	if !strings.Contains(job.Error, "80370302") || strings.Contains(job.Error, "private-test-token") || !strings.Contains(job.Log, "Failed to start base VM") {
		t.Fatalf("lost or exposed the original error: %+v", job)
	}
}

func TestRunCageExplainsCommonFailure(t *testing.T) {
	if output := os.Getenv("CAGE_TEST_READABLE_FAILURE"); output != "" {
		fmt.Fprintln(os.Stderr, output)
		os.Exit(7)
	}
	for _, tc := range []struct{ output, want string }{
		{"curl: (28) Operation timed out", "超时"},
		{"E: No space left on device", "空间不足"},
		{"curl: (60) certificate verify failed", "证书验证"},
		{"Error: Base VM not found. Run 'agent-vm setup' first.", "基础模板缺失"},
		{"Error: Base VM setup did not complete. Run 'agent-vm setup' again.", "基础模板尚未安装完成"},
		{"Error: could not query Lima: agent-vm's Lima home /Users/alice/.claude-cage/state/lima is also your own Lima's home: set AGENT_VM_LIMA_HOME to a folder for agent-vm alone", "LIMA_HOME"},
		{"unrecognized failure token=private-error-secret", "退出码 7"},
	} {
		t.Run(tc.want, func(t *testing.T) {
			t.Setenv("CAGE_TEST_READABLE_FAILURE", tc.output)
			s := testServer(t)
			if err := writePrivate(s.profile+string(os.PathSeparator)+"environment.json", map[string]string{"directory": t.TempDir()}); err != nil {
				t.Fatal(err)
			}
			exe, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			s.exe = exe
			if _, err := s.submitJob("setup", func() error { return s.runCage("-test.run=^TestRunCageExplainsCommonFailure$") }); err != nil {
				t.Fatal(err)
			}
			job := awaitJobIdle(t, &s.jobs)
			if !strings.Contains(job.Error, tc.want) || strings.Contains(job.Error, "private-error-secret") || !strings.Contains(job.Message, "准备环境") {
				t.Fatalf("missing readable operation failure: %+v", job)
			}
		})
	}
}
