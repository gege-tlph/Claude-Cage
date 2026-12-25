package limaembed

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
)

// The copy of limactl's hostagent command differs from it only as its
// header says: after a Lima upgrade, copy it again.
func TestHostagentCopy(t *testing.T) {
	upstream, err := os.ReadFile("../../third_party/lima/cmd/limactl/hostagent.go")
	if err != nil {
		t.Fatal(err)
	}
	ours, err := os.ReadFile("hostagent.go")
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(string(upstream), "package main", "package limaembed", 1)
	want = strings.Replace(want, "WrapArgsError(cobra.ExactArgs(1))", "cobra.ExactArgs(1)", 1)
	want = strings.Replace(want, "signalCh := make(chan os.Signal, 1)", "signalCh := hostagentSignals", 1)
	want = strings.Replace(want, "signal.Notify(signalCh, os.Interrupt, syscall.SIGTERM)", "signal.Notify(signalCh, os.Interrupt, syscall.SIGTERM)\n\tstopNotification, err := watchHostagentStop(socket)\n\tif err != nil {\n\t\treturn err\n\t}\n\tdefer stopNotification()", 1)
	// Our header: the comment block after the license lines.
	got := string(ours)
	start := strings.Index(got, "// Copied from")
	end := strings.Index(got, "package limaembed")
	if start < 0 || end < start {
		t.Fatal("hostagent.go lost its header")
	}
	got = got[:start] + got[end:]
	if got != want {
		t.Error("hostagent.go differs from third_party/lima/cmd/limactl/hostagent.go beyond its header: copy it again")
	}
}

func TestHostagentMemoryFailureReachesStartupLog(t *testing.T) {
	profile := t.TempDir()
	var stderr strings.Builder
	log := hostagentDiagnostics(diagnostics.New(profile), &stderr)
	for _, line := range []string{
		`{"level":"info","msg":"starting QEMU"}`,
		`{"level":"debug","msg":"qemu[stderr]: ATTENTION: default value of option force_gl_renderer overridden by environment."}`,
		`{"level":"debug","msg":"qemu[stderr]: qemu-system-x86_64: cannot set up guest memory 'pc.ram': token=private-token"}`,
	} {
		if _, err := log.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if got := stderr.String(); !strings.Contains(got, "qemu[stderr]: cannot set up guest memory") || strings.Count(got, "\n") != 1 || strings.Contains(got, "private-token") {
		t.Fatalf("incorrect startup log: %q", got)
	}
	events, err := os.ReadFile(filepath.Join(profile, "logs", "events.jsonl"))
	if err != nil || !strings.Contains(string(events), "force_gl_renderer overridden") || strings.Contains(string(events), "private-token") {
		t.Fatalf("incorrect diagnostics: %s, %v", events, err)
	}
}

// QEMU ending under a managed hostagent, and a cause of its own that QEMU
// names, reach ha.stderr.log, where a failed start looks for them
// (vm.endOfStart); a WHPX warning and other output stay in diagnostics only.
func TestHostagentQEMUEndReachesStartupLog(t *testing.T) {
	var stderr strings.Builder
	log := hostagentDiagnostics(diagnostics.New(t.TempDir()), &stderr)
	for _, line := range []string{
		`{"level":"debug","msg":"qemu[stderr]: warning: WHPX: no XSAVE"}`,
		`{"level":"debug","msg":"qemu[stderr]: ATTENTION: default value of option force_gl_renderer overridden by environment."}`,
		`{"level":"debug","msg":"qemu[stderr]: WHPX: Unexpected VP exit code 4"}`,
		`{"level":"debug","msg":"qemu[stderr]: qcow2: Marking image as corrupt: L2 table offset 0x1 unaligned"}`,
		`{"level":"info","msg":"Driver stopped due to error: ` + "`exit status 0xffffffff`" + `"}`,
	} {
		if _, err := log.Write([]byte(line + "\n")); err != nil {
			t.Fatal(err)
		}
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	want := `{"level":"debug","msg":"qemu[stderr]: WHPX: Unexpected VP exit code 4"}` + "\n" +
		`{"level":"debug","msg":"qemu[stderr]: qcow2: Marking image as corrupt: L2 table offset 0x1 unaligned"}` + "\n" +
		`{"level":"info","msg":"Driver stopped due to error: ` + "`exit status 0xffffffff`" + `"}` + "\n"
	if got := stderr.String(); got != want {
		t.Fatalf("startup log %q, want %q", got, want)
	}
}

// A failed reservation reaches ha.stderr.log as one record, which the start
// reads (vm.vmStartError); a successful one writes nothing.
func TestReserveFailureIsRecorded(t *testing.T) {
	var stderr strings.Builder
	failure := errors.New(cage.StartupMemoryNotReserved + "（需要 9 GiB，Windows 拒绝常驻）: quota")
	reserve := recordReserveFailure(func(pid int, bytes uint64) error {
		if pid == 1 {
			return nil
		}
		return failure
	}, &stderr)
	if err := reserve(1, 8<<30); err != nil || stderr.Len() != 0 {
		t.Fatalf("success recorded: %v %q", err, stderr.String())
	}
	if err := reserve(2, 8<<30); err != failure || stderr.String() != cage.MemoryReserveRecord(failure) {
		t.Fatalf("failure not recorded: %v %q", err, stderr.String())
	}
	if !strings.Contains(stderr.String(), `"msg":"`+cage.MemoryReservePrefix+cage.StartupMemoryNotReserved) {
		t.Fatal(stderr.String())
	}
}
