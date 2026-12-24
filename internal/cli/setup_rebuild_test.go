package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/offlinepack"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
	"github.com/Lee-xeo/Claude-Cage/internal/vm/vmtest"
)

// failingStarts is a Fake whose starts fail with errs in turn, then succeed.
// It keeps the folder of the base being built, as Lima does.
type failingStarts struct {
	*vmtest.Fake
	dir  string
	errs []error
	// starting, when set, is told how each start is made.
	starting func(base vm.ResumedBase, resumed bool)
}

func (f *failingStarts) Create(ctx context.Context, name, template string, s vm.Settings, log io.Writer) error {
	if err := os.MkdirAll(f.dir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(f.dir, "lima.yaml"), nil, 0o600); err != nil {
		return err
	}
	return f.Fake.Create(ctx, name, template, s, log)
}

func (f *failingStarts) Delete(ctx context.Context, name string) error {
	if name == building {
		if err := os.RemoveAll(f.dir); err != nil {
			return err
		}
	}
	return f.Fake.Delete(ctx, name)
}

func (f *failingStarts) Start(ctx context.Context, name string, log io.Writer) error {
	if f.starting != nil && name == building {
		f.starting(vm.ResumedBaseOf(ctx))
	}
	err := f.Fake.Start(ctx, name, log)
	if len(f.errs) > 0 && err == nil {
		err, f.errs = f.errs[0], f.errs[1:]
	}
	return err
}

// unfinishedBase is a Cage profile whose earlier setup left a base unfinished.
func unfinishedBase(t *testing.T, errs ...error) (*testEnv, *failingStarts) {
	t.Helper()
	t.Setenv("CLAUDE_CAGE_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	t.Setenv(offlinepack.DataEnv, t.TempDir())
	te := newTestEnv(t, vmtest.New())
	b := &failingStarts{Fake: te.fake, dir: filepath.Join(LimaHome(te.state), building)}
	te.newBack = func() (vm.Backend, error) { return b, nil }
	if err := b.Create(t.Context(), building, "", vm.Settings{}, io.Discard); err != nil {
		t.Fatal(err)
	}
	te.fake.VMs[building].Status = vm.Stopped
	b.errs = errs
	return te, b
}

const (
	builtOnce = "start base-building\nstop base-building\ndelete base-building\ncreate base-building"
	resumed   = "start base-building\nshell base-building"
)

// A base whose disk does not start must not be resumed for ever: it is built
// again, once, by the setup that finds out.
func TestCageSetupRebuildsABaseThatDoesNotBoot(t *testing.T) {
	dead := fmt.Errorf("%w: no kernel", vm.ErrGuestNotBooted)
	te, b := unfinishedBase(t, dead)
	if code := te.setupBase([]string{"setup", "--preinstall=none"}); code != 0 {
		t.Fatalf("setup failed: %s", te.out())
	}
	log := te.fake.CallLog()
	if !strings.HasPrefix(log, builtOnce) || !strings.Contains(log, "rename base-building base") {
		t.Fatalf("calls:\n%s", log)
	}
	if !strings.Contains(te.out(), rebuildNotice) || strings.Contains(te.out(), "Error:") {
		t.Fatalf("output: %s", te.out())
	}

	// The new one does not start either: said, and not built a third time.
	te, b = unfinishedBase(t, dead, dead, dead)
	if code := te.setupBase([]string{"setup", "--preinstall=none"}); code != 1 {
		t.Fatalf("exit status %d: %s", code, te.out())
	}
	if log = te.fake.CallLog(); strings.Count(log, "create base-building") != 1 || strings.Count(log, "start base-building") != 2 {
		t.Fatalf("calls:\n%s", log)
	}
	if !strings.Contains(te.out(), "Error: Failed to start base VM.") {
		t.Fatalf("output: %s", te.out())
	}
	// The next setup knows, and does not wait for that disk again.
	b.errs = nil
	if code := te.setupBase([]string{"setup", "--preinstall=none"}); code != 0 {
		t.Fatalf("setup failed: %s", te.out())
	}
	if log = te.fake.CallLog(); !strings.HasPrefix(log, "delete base-building\ncreate base-building") || !strings.Contains(te.out(), rebuildNotice) {
		t.Fatalf("calls:\n%s\n%s", log, te.out())
	}
}

// One start of a system that comes up and stays unusable proves little; the
// second one in a row does. A start that succeeds begins the count again.
func TestCageSetupRebuildsABaseUnusableTwice(t *testing.T) {
	unusable := fmt.Errorf("%w: no SSH", vm.ErrGuestNotUsable)
	setup := func(te *testEnv, want int) string {
		t.Helper()
		if code := te.setupBase([]string{"setup", "--preinstall=none"}); code != want {
			t.Fatalf("exit status %d, want %d: %s", code, want, te.out())
		}
		return te.fake.CallLog()
	}
	te, b := unfinishedBase(t, unusable, unusable)
	if log := setup(te, 1); strings.Contains(log, "create ") {
		t.Fatalf("given up after one start:\n%s", log)
	}
	if log := setup(te, 0); !strings.HasPrefix(log, builtOnce) {
		t.Fatalf("calls:\n%s", log)
	}

	te, b = unfinishedBase(t, unusable, nil, unusable)
	setup(te, 1)
	te.fake.FailOn = map[string]error{"shell": errors.New("the network went away")}
	if log := setup(te, 1); !strings.HasPrefix(log, resumed) {
		t.Fatalf("calls:\n%s", log)
	}
	te.fake.FailOn = nil
	if log := setup(te, 1); strings.Contains(log, "create ") {
		t.Fatalf("a start that succeeded did not begin the count again:\n%s", log)
	}
	if len(b.errs) != 0 {
		t.Fatalf("%d starts left", len(b.errs))
	}
}

// A setup ended while it still waits for the disk leaves what it saw: the next
// one goes straight to the start that decides. Seeing the firmware only is no
// verdict, and does not count as a start that ended.
func TestCageSetupRemembersAStartCutShort(t *testing.T) {
	stopped := errors.New("hostagent process exited")
	te, b := unfinishedBase(t, stopped, vm.ErrGuestNotUsable, vm.ErrGuestNotUsable)
	var plain []bool
	b.starting = func(base vm.ResumedBase, resumed bool) {
		if !resumed {
			t.Error("the start does not know that it goes on with an unfinished base")
			return
		}
		plain = append(plain, base.Plain)
		if !base.Plain {
			base.FirmwareOnly()
			if got := buildStartRecord(b.dir); got != buildFirmwareOnly {
				t.Errorf("kept while the start goes on: %q", got)
			}
		}
	}
	for range 2 {
		if code := te.setupBase([]string{"setup", "--preinstall=none"}); code != 1 {
			t.Fatalf("exit status %d: %s", code, te.out())
		}
		if log := te.fake.CallLog(); strings.Contains(log, "delete ") || strings.Contains(log, "create ") {
			t.Fatalf("given up without a verdict:\n%s", log)
		}
	}
	if len(plain) != 2 || plain[0] || !plain[1] {
		t.Fatalf("starts without a direct display: %v", plain)
	}

	// A later sight of the firmware does not take back a start that counted.
	b.starting = func(base vm.ResumedBase, _ bool) {
		b.starting = nil
		base.FirmwareOnly()
	}
	if code := te.setupBase([]string{"setup", "--preinstall=none"}); code != 0 || !strings.Contains(te.fake.CallLog(), "create base-building") {
		t.Fatalf("exit status %d: %s\n%s", code, te.out(), te.fake.CallLog())
	}
}

// A base being built for the first time, and the one built in place of a dead
// one, start as before.
func TestCageSetupMarksOnlyResumedStarts(t *testing.T) {
	te, b := unfinishedBase(t, vm.ErrGuestNotBooted)
	var seen []bool
	b.starting = func(_ vm.ResumedBase, resumed bool) { seen = append(seen, resumed) }
	if code := te.setupBase([]string{"setup", "--preinstall=none"}); code != 0 {
		t.Fatalf("setup failed: %s", te.out())
	}
	if len(seen) != 2 || !seen[0] || seen[1] {
		t.Fatalf("starts marked as resumed: %v", seen)
	}
}

// What the host, the network or a stop ended says nothing about the disk: the
// base keeps what it installed, however often that happens.
func TestCageSetupKeepsTheBaseOtherFailuresEnd(t *testing.T) {
	for _, cause := range []error{
		errors.New("hostagent process exited"),
		errors.New("failed to download `https://cloud.debian.org/images/cloud/x.qcow2`: EOF"),
		fmt.Errorf("%w: base-building (PID 1)", vm.ErrStartPending),
		context.Canceled,
	} {
		te, _ := unfinishedBase(t, cause, cause, cause)
		for range 3 {
			if code := te.setupBase([]string{"setup", "--preinstall=none"}); code != 1 {
				t.Fatalf("%v: exit status %d: %s", cause, code, te.out())
			}
			if log := te.fake.CallLog(); strings.Contains(log, "delete ") || strings.Contains(log, "create ") {
				t.Fatalf("%v: calls:\n%s", cause, log)
			}
		}
	}

	// The host's disk is full: neither this setup nor the next gives it up.
	full, _ := unfinishedBase(t, vm.ErrGuestNotBooted, vm.ErrGuestNotUsable, vm.ErrGuestNotBooted)
	freeGiB = func(string) (int, bool) { return 0, true }
	defer func() { freeGiB = host.FreeGiB }()
	for range 3 {
		if code := full.setupBase([]string{"setup", "--preinstall=none"}); code != 1 || strings.Contains(full.fake.CallLog(), "delete ") {
			t.Fatalf("exit status %d, calls:\n%s", code, full.fake.CallLog())
		}
	}
	freeGiB = host.FreeGiB

	// A canceled setup, whatever its start showed.
	te, _ := unfinishedBase(t, vm.ErrGuestNotBooted)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	te.fake.Calls = nil
	saved := skipPrereqs
	skipPrereqs = true
	defer func() { skipPrereqs = saved }()
	te.main(ctx, []string{"setup", "--preinstall=none"})
	if log := te.fake.CallLog(); strings.Contains(log, "delete base-building") {
		t.Fatalf("canceled setup gave the base up:\n%s", log)
	}
}

// The finished base is a copy of the folder it was built in.
func TestCageSetupLeavesNoStartRecordInTheBase(t *testing.T) {
	te, b := unfinishedBase(t)
	if err := os.WriteFile(filepath.Join(b.dir, buildStartFile), []byte(buildNotUsable), 0o600); err != nil {
		t.Fatal(err)
	}
	te.fake.ShellFunc = func(string, vm.ShellOpts) int {
		if _, err := os.Stat(filepath.Join(b.dir, buildStartFile)); err == nil {
			t.Error("the record outlives a start that succeeded")
		}
		return 0
	}
	if code := te.setupBase([]string{"setup", "--preinstall=none"}); code != 0 {
		t.Fatalf("setup failed: %s", te.out())
	}
}
