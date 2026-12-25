package cage

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

func TestResourceLimitsUseExistingHostShare(t *testing.T) {
	oldMem, oldCPU := host.MemGiB, host.CPUs
	t.Cleanup(func() { host.MemGiB, host.CPUs = oldMem, oldCPU })
	for _, tc := range []struct{ memory, cpu, wantMemory, wantCPU int }{{24, 10, 12, 5}, {8, 4, 4, 2}, {4, 2, 2, 1}, {0, 0, 4, 2}} {
		host.MemGiB = func() int { return tc.memory }
		host.CPUs = func() int { return tc.cpu }
		t.Setenv("AGENT_VM_HOST_SHARE", "2")
		tc.wantMemory = max(tc.wantMemory, automaticFloorGiB(runtime.GOOS))
		memory, cpus := ResourceLimits()
		if memory != tc.wantMemory || cpus != tc.wantCPU {
			t.Fatal(tc, memory, cpus)
		}
	}
}

func TestWindowsVMCPUsStayBelowQEMUEventLimit(t *testing.T) {
	for _, tc := range []struct {
		goos       string
		share, cpu int
	}{{"windows", 96, 16}, {"windows", 32, 16}, {"windows", 16, 16}, {"windows", 4, 4}, {"linux", 96, 96}, {"darwin", 32, 32}} {
		if got := vmCPULimit(tc.goos, tc.share); got != tc.cpu {
			t.Fatalf("%s host with a %d CPU share: %d vCPUs", tc.goos, tc.share, got)
		}
	}
	oldMem, oldCPU := host.MemGiB, host.CPUs
	t.Cleanup(func() { host.MemGiB, host.CPUs = oldMem, oldCPU })
	t.Setenv("AGENT_VM_HOST_SHARE", "2")
	host.MemGiB = func() int { return 64 }
	host.CPUs = func() int { return 192 }
	want := vmCPULimit(runtime.GOOS, 96)
	for _, a := range []ResourceAllocation{{Automatic: true}, {MemoryGiB: 8, CPUs: want}} {
		if _, cpus, err := a.Limits(HostMemory{}); err != nil || cpus != want {
			t.Fatalf("%+v on a 192-thread host: %d %v", a, cpus, err)
		}
	}
	// A larger value saved earlier never reaches the VM, and still starts it.
	if _, cpus, err := (ResourceAllocation{MemoryGiB: 8, CPUs: want + 1}).Limits(HostMemory{}); err != nil || cpus != want {
		t.Fatalf("a saved %d vCPUs gave %d %v, want the host's %d", want+1, cpus, err, want)
	}
}

func TestResourceFailuresKeepDiagnosticCausePrivate(t *testing.T) {
	profile := t.TempDir()
	previous := diagnostics.Default()
	diagnostics.SetDefault(diagnostics.New(profile))
	t.Cleanup(func() { diagnostics.SetDefault(previous) })
	dir := t.TempDir()
	var attempts int
	stop := StartResourceManager(context.Background(), dir, 4<<30, 2, false, func(context.Context, string) ([]byte, error) {
		attempts++
		if attempts <= 2 {
			return nil, errors.New("resource probe execution failed: exit status 255; stderr=getsockname failed: Not a socket; token=private-probe-token")
		}
		return []byte("invalid metrics"), nil
	}, func(context.Context, uint64) error { t.Error("failed sample changed memory target"); return nil })
	defer stop()
	deadline := time.Now().Add(9 * time.Second)
	var log []byte
	for time.Now().Before(deadline) {
		log, _ = os.ReadFile(filepath.Join(profile, "logs", "events.jsonl"))
		if strings.Contains(string(log), "incomplete guest resource observation") {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !strings.Contains(string(log), "Not a socket") || !strings.Contains(string(log), "incomplete guest resource observation") {
		t.Fatalf("failure causes missing from diagnostics: %s", log)
	}
	if strings.Contains(string(log), "private-probe-token") || strings.Count(string(log), "Not a socket") != 1 {
		t.Fatalf("secret leaked or repeated failure flooded log: %s", log)
	}
	status, err := ReadResourceStatus(dir)
	if err != nil || !strings.Contains(status.Error, "自动回收内存已暂停") || strings.Contains(status.Error, "Not a socket") || strings.Contains(status.Error, "private-probe-token") {
		t.Fatalf("technical detail escaped to resource status: %+v %v", status, err)
	}
}

func TestMemoryPolicyKeepsMaximumWhenHostIsCalmAndReclaimsUnderHostPressure(t *testing.T) {
	now := time.Now()
	gib := uint64(1 << 30)
	p := memoryPolicy{maximum: 12 * gib, target: 12 * gib}
	idle := ResourceSample{Total: 12*gib - 128<<20, Available: 10 * gib}

	// Regression: an idle guest must never be shrunk when the host is not under
	// memory pressure, so sudden bursts (e.g. launching multiple Chrome windows)
	// immediately use the full VM budget instead of hitting a balloon wall.
	for _, elapsed := range []time.Duration{0, 30 * time.Second, 5 * time.Minute, time.Hour} {
		if got := p.next(now.Add(elapsed), idle, false); got != p.maximum {
			t.Fatalf("idle guest shrunk to %d after %v without host pressure", got, elapsed)
		}
	}

	// Sustained host memory pressure reclaims excess guest headroom after the
	// grace window, gated on guest balloon acknowledgement.
	pressureStart := now.Add(time.Hour)
	if got := p.next(pressureStart, idle, true); got != p.maximum {
		t.Fatalf("immediate shrink under host pressure: %d", got)
	}
	if got := p.next(pressureStart.Add(hostPressureReclaimDelay-time.Second), idle, true); got != p.maximum {
		t.Fatalf("premature shrink under host pressure: %d", got)
	}
	next := p.next(pressureStart.Add(hostPressureReclaimDelay), idle, true)
	if next >= p.maximum-256<<20 || next < 2*gib {
		t.Fatalf("unexpected reclamation step under host pressure: %d", next)
	}
	p.target = next
	if got := p.next(pressureStart.Add(hostPressureReclaimDelay+2*time.Second), idle, true); got != next {
		t.Fatalf("repeated shrink before guest acknowledgement: %d", got)
	}
	idle.Total -= p.maximum - next
	idle.Available -= p.maximum - next
	idle.Balloon = p.maximum - next
	further := p.next(pressureStart.Add(hostPressureReclaimDelay+4*time.Second), idle, true)
	if further >= next {
		t.Fatalf("no further reclamation after acknowledgement: %d >= %d", further, next)
	}
	p.target = further

	// While the host remains under pressure, a guest short of memory gets one
	// step back, and guest pressure resets the host-pressure shrink timer.
	busy := ResourceSample{Total: p.target - 128<<20, Available: 128 << 20, Balloon: p.maximum - p.target}
	if got, want := p.next(pressureStart.Add(hostPressureReclaimDelay+6*time.Second), busy, true), p.target+512<<20; got != want {
		t.Fatalf("busy guest under host pressure: got %d want %d", got, want)
	}
	p.target += 512 << 20
	idle.Total = p.target - 128<<20
	idle.Available = p.target - 2*gib
	idle.Balloon = p.maximum - p.target
	if got := p.next(pressureStart.Add(hostPressureReclaimDelay+8*time.Second), idle, true); got != p.target {
		t.Fatalf("shrunk immediately after guest burst subsided: got %d want %d", got, p.target)
	}
}

// The host stays short of memory the whole time: an idle guest is shrunk, gets
// back what it needs when it works again, no more, and is shrunk once more
// when it is done.
func TestMemoryPolicyGivesAShortGuestBackWhatItNeedsUnderHostPressure(t *testing.T) {
	const gib, mib = uint64(1 << 30), uint64(1 << 20)
	p := memoryPolicy{maximum: 8 * gib, target: 8 * gib}
	now := time.Now()
	// run has the guest hold need bytes for a while; what does not fit is on
	// its swap disk. It follows each target before the next sample.
	run := func(need uint64) (largestStep uint64) {
		t.Helper()
		for range 600 {
			s := ResourceSample{Total: p.target - 128*mib, Balloon: p.maximum - p.target, SwapTotal: 8 * gib, SwapFree: 8 * gib}
			inRAM := min(need, s.Total)
			s.Available = s.Total - inRAM
			s.SwapFree -= need - inRAM
			next := p.next(now, s, true)
			if next > p.target {
				largestStep = max(largestStep, next-p.target)
			}
			p.target = next
			now = now.Add(2 * time.Second)
		}
		return largestStep
	}
	run(gib + 512*mib)
	idle := p.target
	if idle > 3*gib+256*mib {
		t.Fatalf("idle guest kept %d MiB", idle>>20)
	}
	const need = 4*gib + 512*mib
	step := run(need)
	budget := ResourceSample{Total: 8*gib - 128*mib, Available: 8*gib - 128*mib - need}.memoryBudget(p.maximum)
	if p.target < need+512*mib || p.target > budget || step == 0 || step > 512*mib {
		t.Fatalf("working guest has %d MiB, needs %d, budget %d, largest step %d", p.target>>20, need>>20, budget>>20, step>>20)
	}
	if run(gib + 512*mib); p.target != idle {
		t.Fatalf("idle again, the guest kept %d MiB, before %d", p.target>>20, idle>>20)
	}
}

// A guest short of memory keeps its target under host pressure while a figure
// is missing, while it has not taken the last step yet, and when the target
// already covers its use.
func TestMemoryPolicyGivesBackOnlyOnFullEvidence(t *testing.T) {
	const gib = uint64(1 << 30)
	short := ResourceSample{Total: 4 * gib, Available: 128 << 20, Balloon: 4 * gib}
	for _, tc := range []struct {
		name   string
		change func(*ResourceSample)
		want   uint64
	}{
		{"short", func(*ResourceSample) {}, 4*gib + 512<<20},
		{"figure missing", func(s *ResourceSample) { s.reclaimIncomplete = true }, 4 * gib},
		{"last step not taken", func(s *ResourceSample) { s.Balloon += 256 << 20; s.Total -= 256 << 20 }, 4 * gib},
		{"stalls with room", func(s *ResourceSample) { s.Available, s.Stall = 3*gib, 5 }, 4 * gib},
	} {
		s := short
		tc.change(&s)
		p := memoryPolicy{maximum: 8 * gib, target: 4 * gib}
		if got := p.next(time.Now(), s, true); got != tc.want {
			t.Errorf("%s: target %d MiB, want %d", tc.name, got>>20, tc.want>>20)
		}
	}
}

func TestResourcesRejectIncompleteOrImpossibleObservation(t *testing.T) {
	valid := "MemTotal: 4000000\nMemAvailable: 2000000\nSwapTotal: 1000\nSwapFree: 500\noom_kill 3\nsome avg10=0.50 avg60=0.0 total=2\ncpu 10 0 5 20 2 0 0 0 0 0\nboot 12345678-1234-1234-1234-123456789012\n"
	s, err := parseResources([]byte(valid))
	if err != nil || s.Available != 2000000<<10 || s.OOMKills != 3 || s.Stall != .5 {
		t.Fatal(s, err)
	}
	// Five-minute memory stall and I/O stall, for the log; a value that cannot
	// be a percentage is dropped (#1605).
	psi, err := parseResources([]byte(strings.Replace(valid, "avg60=0.0 total=2", "avg60=0.0 avg300=0.25 total=2", 1) + "full avg10=9.00 avg60=9.00 avg300=9.00 total=1\nio_psi some avg10=4.00 avg60=2.00 avg300=1.50 total=9\n"))
	if err != nil || psi.Stall != .5 || psi.MemoryStall300 != .25 || psi.IOStall != 4 || psi.IOStall300 != 1.5 {
		t.Fatal("pressure averages", psi, err)
	}
	bad, err := parseResources([]byte(valid + "io_psi some avg10=NaN avg300=250 total=9\n"))
	if err != nil || bad.IOStall != 0 || bad.IOStall300 != 0 {
		t.Fatal("impossible I/O stall kept", bad, err)
	}
	balloon, err := parseResources([]byte(valid + "balloon_inflate 131072\nballoon_deflate 65536\npage_size 4096\n"))
	if err != nil || balloon.Balloon != 256<<20 {
		t.Fatal("balloon acknowledgement lost", balloon, err)
	}
	for _, invalid := range []string{strings.Replace(valid, "MemAvailable: 2000000", "MemAvailable: 5000000", 1), strings.Replace(valid, "MemAvailable: 2000000\n", "", 1), strings.Replace(valid, "oom_kill 3\n", "", 1), strings.Replace(valid, "SwapFree: 500", "SwapFree: 1001", 1)} {
		if _, err := parseResources([]byte(invalid)); err == nil {
			t.Fatal("accepted invalid sample")
		}
	}
}

// Swapped out to zram, 3 GiB takes 1 GiB of RAM: used grows by that 1 GiB
// (already in Total - Available), not by the 3 GiB swapped. Swap on a disk
// still counts in full.
func TestCompressedSwapCountsAtItsCompressedSize(t *testing.T) {
	const gib = 1 << 30
	base := "MemTotal: 8388608\nMemAvailable: 4194304\nSwapTotal: 4194304\nSwapFree: 1048576\noom_kill 0\ncpu 10 0 5 20 2 0 0 0 0 0\nboot 12345678-1234-1234-1234-123456789012\n"
	s, err := parseResources([]byte(base + "zram 3221225472 1000000000 1073741824\n"))
	if err != nil || s.ZramOriginal != 3*gib || s.ZramUsed != gib {
		t.Fatal(s, err)
	}
	if got := s.used(); got != 4*gib {
		t.Fatalf("used %d MiB, want 4096", got>>20)
	}
	disk, err := parseResources([]byte(base))
	if err != nil || disk.used() != 7*gib {
		t.Fatal("swap outside zram not counted", disk.used()>>20, err)
	}
	// Two devices add up; a stale reading larger than the swap uses no more.
	two, _ := parseResources([]byte(base + "zram 2147483648 1 536870912\nzram 2147483648 1 536870912\n"))
	if two.ZramOriginal != 4*gib || two.ZramUsed != gib || two.used() != 4*gib {
		t.Fatal(two.ZramOriginal>>20, two.ZramUsed>>20, two.used()>>20)
	}
	for _, bad := range []string{"zram x 1 2\n", "zram 1 2\n"} {
		if s, err := parseResources([]byte(base + bad)); err != nil || s.ZramOriginal != 0 || s.ZramUsed != 0 {
			t.Fatal("bad zram line was used", bad, s, err)
		}
	}
	var l memoryUseLog
	start := time.Now()
	l.line(start, s)
	if line := l.line(start.Add(memoryUseSettled), s); !strings.Contains(line, "used=4096 swap=3072 compressed=3072->1024") {
		t.Fatal(line)
	}
}

// With the host short of memory, a guest whose idle pages sit compressed in
// zram gives back what it no longer holds in RAM.
func TestMemoryPolicyReclaimsWhatZramSaved(t *testing.T) {
	const gib = uint64(1 << 30)
	now := time.Now()
	sample := ResourceSample{Total: 8 * gib, Available: 5 * gib, SwapTotal: 4 * gib, SwapFree: gib, ZramOriginal: 3 * gib, ZramUsed: gib, Balloon: 0}
	p := memoryPolicy{maximum: 8 * gib, target: 8 * gib}
	p.next(now, sample, true)
	target := p.next(now.Add(hostPressureReclaimDelay), sample, true)
	if target >= 8*gib {
		t.Fatalf("nothing reclaimed: target %d MiB", target>>20)
	}
	sample.ZramOriginal = 0 // the same swap on a disk would hold everything
	q := memoryPolicy{maximum: 8 * gib, target: 8 * gib}
	q.next(now, sample, true)
	if got := q.next(now.Add(hostPressureReclaimDelay), sample, true); got < 8*gib {
		t.Fatalf("reclaimed %d MiB from a guest using 6 GiB of 8", (8*gib-got)>>20)
	}
}

// A 12 GiB VM whose kernel sees 11 GiB: the missing 1 GiB stays in the
// target. With 8 GiB used the safe target is 11.5 GiB, exactly 512 MiB under
// the maximum, so the host may take it; one more page rounds the target up to
// the next 256 MiB and leaves too little to take.
func TestMemoryPolicyKeepsBootReservationAndRoundsUpToTheByte(t *testing.T) {
	const gib = uint64(1 << 30)
	for _, extra := range []uint64{0, 4096} {
		s := ResourceSample{Total: 11 * gib, Available: 3*gib - extra}
		if got, want := s.memoryBudget(12*gib), 11*gib+512<<20+extra/4096*256<<20; got != want {
			t.Fatalf("extra=%d: budget %d MiB, want %d", extra, got>>20, want>>20)
		}
		p := memoryPolicy{maximum: 12 * gib, target: 12 * gib}
		now := time.Now()
		p.next(now, s, true)
		got := p.next(now.Add(hostPressureReclaimDelay), s, true)
		if (got < p.maximum) != (extra == 0) {
			t.Errorf("extra=%d bytes: target %d MiB", extra, got>>20)
		}
	}
	// After a reclamation the balloon is no boot reservation.
	s := ResourceSample{Total: 8 * gib, Available: 6 * gib, Balloon: 3 * gib}
	if got := s.memoryBudget(12 * gib); got != 4*gib+256<<20 {
		t.Fatalf("balloon counted as reserved: budget %d MiB", got>>20)
	}
}

// Missing stall, swap or balloon figures still show and can restore memory,
// but never shrink it: they could be zero or unknown.
func TestMemoryPolicyNeedsACompleteReadingToShrink(t *testing.T) {
	const gib = uint64(1 << 30)
	const probe = "MemTotal: 8192000\nMemAvailable: 5242880\nSwapTotal: 0\nSwapFree: 0\noom_kill 0\n" +
		"some avg10=0.00 avg60=0.00 avg300=0.00 total=0\nfull avg10=0.00 avg60=0.00 avg300=0.00 total=0\n" +
		"balloon_inflate 0\nballoon_deflate 0\npage_size 4096\n" +
		"cpu 10 0 5 20 2 0 0 0 0 0\nboot 12345678-1234-1234-1234-123456789012\n"
	for _, tc := range []struct{ from, to string }{
		{"", ""},
		{"some avg10=0.00 avg60=0.00 avg300=0.00 total=0\n", ""},
		{"some avg10=0.00", "some avg10=x"},
		{"balloon_inflate 0\n", ""},
		{"balloon_deflate 0\n", ""},
		{"SwapTotal: 0\n", ""},
		{"SwapFree: 0\n", ""},
		{"page_size 4096\n", ""},
		{"page_size 4096", "page_size 4097"},
	} {
		complete := tc.from == ""
		s, err := parseResources([]byte(strings.Replace(probe, tc.from, tc.to, 1)))
		if err != nil || s.Available != 5<<30 || s.reclaimIncomplete == complete {
			t.Fatalf("%q -> %q: %+v, %v", tc.from, tc.to, s, err)
		}
		now := time.Now()
		p := memoryPolicy{maximum: 8 * gib, target: 8 * gib}
		p.next(now, s, true)
		if got := p.next(now.Add(hostPressureReclaimDelay), s, true); (got < p.maximum) != complete {
			t.Errorf("%q -> %q: target %d MiB", tc.from, tc.to, got>>20)
		}
		// A smaller target still comes back when the guest needs it.
		s.Available = 256 << 20
		p = memoryPolicy{maximum: 8 * gib, target: 4 * gib}
		if got := p.next(now, s, false); got != p.maximum {
			t.Errorf("%q -> %q: not restored, target %d MiB", tc.from, tc.to, got>>20)
		}
	}
}

func TestResourcesNameTheProgramsUsingMemory(t *testing.T) {
	valid := "MemTotal: 4000000\nMemAvailable: 2000000\nSwapTotal: 1000\nSwapFree: 500\noom_kill 3\nAnonPages: 1048576\nShmem: 2048\n" +
		"some avg10=0.50 avg60=0.0 total=2\ncpu 10 0 5 20 2 0 0 0 0 0\n" +
		"program 2202009 chromium 14 102400 921600\nprogram 307200 node 3 0 204800\n" +
		"program 1 two words 1 0 1\nprogram 1 --flag=/home/user 1 0 1\nprogram x sh 1 0 1\nprogram 1 sh 1 0\n" +
		"boot 12345678-1234-1234-1234-123456789012\n"
	s, err := parseResources([]byte(valid))
	if err != nil {
		t.Fatal(err)
	}
	want := []memoryProgram{{"chromium", 14, 2202009 << 10, 102400 << 10, 921600 << 10}, {"node", 3, 307200 << 10, 0, 204800 << 10}}
	if !slices.Equal(s.programs, want) || s.parts["AnonPages"] != 1<<30 || s.parts["Shmem"] != 2<<20 {
		t.Fatalf("%+v %+v", s.programs, s.parts)
	}
	// Only the log has them, not the status file or the API.
	if data, err := json.Marshal(s); err != nil || strings.Contains(string(data), "chromium") {
		t.Fatalf("%s %v", data, err)
	}
	line := (&memoryUseLog{boot: s.Boot, first: time.Now().Add(-time.Hour)}).line(time.Now(), s)
	if line != "memory use (MiB) used=1953 swap=0 AnonPages=1024 Shmem=2; programs, with swap: chromium x14=2150 (swap 100, largest 900) node x3=300 (swap 0, largest 200)" {
		t.Fatal(line)
	}
	s.programs = nil
	line = (&memoryUseLog{boot: s.Boot, first: time.Now().Add(-time.Hour)}).line(time.Now(), s)
	if line != "memory use (MiB) used=1953 swap=0 AnonPages=1024 Shmem=2; programs unknown" {
		t.Fatal(line)
	}
}

// Steady growth is logged each time it adds up to 256 MiB; a busy environment
// that goes up and down writes at most one line in ten minutes.
func TestMemoryUseIsLoggedWhenItGrows(t *testing.T) {
	start := time.Now()
	sample := func(usedMiB uint64) ResourceSample {
		return ResourceSample{Total: 8 << 30, Available: 8<<30 - usedMiB<<20, Boot: "a"}
	}
	var l memoryUseLog
	at := func(minutes float64, usedMiB uint64) bool {
		return l.line(start.Add(time.Duration(minutes*float64(time.Minute))), sample(usedMiB)) != ""
	}
	for _, tc := range []struct {
		minutes float64
		used    uint64
		want    bool
	}{
		{0, 900, false}, {4.9, 1500, false}, {5, 1500, true}, // settled after the start
		{6, 1755, false}, {14.9, 1800, false}, {15, 1800, true}, // not within ten minutes
		{45, 2055, false}, {46, 2056, true}, // the next 256 MiB
		{50, 1400, false}, {56, 1655, false}, {57, 1656, true}, // from the low since
	} {
		if got := at(tc.minutes, tc.used); got != tc.want {
			t.Fatalf("at %v min, %d MiB used: logged=%t", tc.minutes, tc.used, got)
		}
	}
	// A restarted environment settles again.
	restarted := sample(3000)
	restarted.Boot = "b"
	if l.line(start.Add(2*time.Hour), restarted) != "" || l.line(start.Add(2*time.Hour+5*time.Minute), restarted) == "" {
		t.Fatal("a new boot did not start over")
	}
}

// shellPath is path as a POSIX shell names it, also Git's on Windows.
func shellPath(path string) string {
	if runtime.GOOS != "windows" {
		return path
	}
	path = filepath.ToSlash(path)
	return "/" + strings.ToLower(path[:1]) + path[2:]
}

// probeShell runs script after setup as the hostagent does, quoted the same
// way (resourceProbeLoop): in one shell, once for each request line, each
// answer ended by a marker. It returns a function that asks and waits for an
// answer. dash is the guest's sh.
func probeShell(t *testing.T, setup, script string) func(limit time.Duration) (string, error) {
	t.Helper()
	shell := "dash"
	sh, err := exec.LookPath(shell)
	if err != nil {
		shell = "sh"
		if sh, err = exec.LookPath(shell); err != nil {
			t.Skip("no POSIX shell")
		}
	}
	file := filepath.Join(t.TempDir(), "probe.sh")
	inner := "while IFS= read -r _; do\n" + script + "\nprintf '\\036\\n'\ndone"
	loop := "exec " + shell + " -c '" + strings.ReplaceAll(inner, "'", `'\''`) + "'"
	if err := os.WriteFile(file, []byte(setup+"\n"+loop+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(sh, shellPath(file))
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	answers := make(chan string, 1)
	go func() {
		defer close(answers)
		var answer strings.Builder
		for output := bufio.NewReader(stdout); ; {
			line, err := output.ReadString('\n')
			if err != nil {
				return
			}
			if line != "\x1e\n" {
				answer.WriteString(line)
				continue
			}
			answers <- answer.String()
			answer.Reset()
		}
	}()
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	})
	return func(limit time.Duration) (string, error) {
		if _, err := io.WriteString(stdin, "\n"); err != nil {
			return "", err
		}
		select {
		case answer, ok := <-answers:
			if !ok {
				return "", errors.New("the shell ended")
			}
			return answer, nil
		case <-time.After(limit):
			return "", fmt.Errorf("no answer in %s", limit)
		}
	}
}

// standInGuest is a guest in a folder of its own: a /proc, and stand-ins for
// programs, by name. It returns that folder, what a probe shell does first to
// be in that guest, and script as it reads that /proc.
func standInGuest(t *testing.T, script string, programs map[string]string) (dir, setup, standIn string) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		t.Skip("needs the programs of a Linux guest")
	}
	dir = t.TempDir()
	write := func(name, text string, mode os.FileMode) {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	write("proc/meminfo", "MemTotal: 8000000 kB\nMemAvailable: 3000000 kB\nSwapTotal: 4000000 kB\nSwapFree: 3500000 kB\nAnonPages: 2000000 kB\n", 0o600)
	write("proc/vmstat", "oom_kill 2\nballoon_inflate 0\nballoon_deflate 0\n", 0o600)
	write("proc/pressure/memory", "some avg10=1.25 avg60=0.50 avg300=0.10 total=1000\nfull avg10=0.50 avg60=0.20 avg300=0.05 total=400\n", 0o600)
	write("proc/pressure/io", "some avg10=3.50 avg60=2.00 avg300=1.25 total=5000\nfull avg10=2.00 avg60=1.00 avg300=0.75 total=3000\n", 0o600)
	write("proc/stat", "cpu  100 5 50 800 20 0 3 0 0 0\n", 0o600)
	write("proc/sys/kernel/random/boot_id", "12345678-1234-1234-1234-123456789012\n", 0o600)
	for pid, process := range map[string]struct {
		name       string
		anon, swap int
	}{
		"1": {"systemd", 5000, 100}, "20": {"chromium", 900000, 2000}, "21": {"chromium", 300000, 3000},
		"30": {"node", 200000, 0}, "50": {"my prog;$(id)/etc", 70000, 0},
	} {
		write("proc/"+pid+"/status", fmt.Sprintf("Name:\t%s\nUmask:\t0022\nRssAnon:\t %d kB\nVmSwap:\t %d kB\n", process.name, process.anon, process.swap), 0o600)
		write("proc/"+pid+"/cmdline", "/home/private/"+process.name+"\x00--token=private\x00", 0o600)
	}
	for name, body := range map[string]string{
		"getconf": "echo 4096",
		"df":      "printf 'Size Used Avail\\n100000 40000 55000\\n'",
	} {
		if _, ok := programs[name]; !ok {
			write("bin/"+name, "#!/bin/sh\n"+body+"\n", 0o700)
		}
	}
	for name, body := range programs {
		write("bin/"+name, "#!/bin/sh\n"+body+"\n", 0o700)
	}
	setup = "cd '" + shellPath(dir) + "' || exit; PATH=\"$PWD/bin:/usr/bin:/bin\"; export PATH"
	return dir, setup, strings.ReplaceAll(script, "/proc/", "proc/")
}

// replaceOnce changes the one place in script that reads from.
func replaceOnce(t *testing.T, script, from, to string) string {
	t.Helper()
	if strings.Count(script, from) != 1 {
		t.Fatalf("%q is not once in the probe", from)
	}
	return strings.Replace(script, from, to, 1)
}

// The probe repeats in one shell. What the scan finds comes with a later run.
func TestResourceProbeRunsInOneShell(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("reads Linux /proc")
	}
	probe := probeShell(t, "", resourceProbe)
	disk, programs := false, false
	for run := 1; !disk || !programs; run++ {
		data, err := probe(3 * time.Second)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		s, err := parseResources([]byte(data))
		if err != nil || s.parts["AnonPages"] == 0 || s.cpuTotal == 0 {
			t.Fatalf("run %d: %v %+v\n%s", run, err, s, data)
		}
		disk, programs = disk || s.DiskTotal > 0, programs || len(s.programs) > 0
		if run == 200 {
			t.Fatalf("after %d runs: disk %t, programs %t", run, disk, programs)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A scan slower than the manager waits (3 s) delays no answer, and is not
// started again and again: its programs still come, without their arguments
// and paths. The disk does not wait for them.
func TestSlowResourceScanDelaysNoAnswer(t *testing.T) {
	_, setup, script := standInGuest(t, resourceProbe, map[string]string{"sort": "sleep 4\nexec /usr/bin/sort \"$@\""})
	probe := probeShell(t, setup, script)
	started, diskRun := time.Now(), 0
	for run := 1; ; run++ {
		data, err := probe(3 * time.Second)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		s, err := parseResources([]byte(data))
		if err != nil || s.Available != 3000000<<10 || s.OOMKills != 2 || s.Stall != 1.25 || s.MemoryStall300 != .1 || s.IOStall != 3.5 || s.IOStall300 != 1.25 || s.cpuTotal == 0 || s.reclaimIncomplete {
			t.Fatalf("run %d: %v %+v\n%s", run, err, s, data)
		}
		if strings.Contains(data, "private") || strings.Contains(data, "/etc") {
			t.Fatalf("run %d holds arguments or a path:\n%s", run, data)
		}
		if diskRun == 0 && s.DiskTotal == 100000 && s.DiskUsed == 40000 && s.DiskAvail == 55000 {
			diskRun = run
		}
		if len(s.programs) > 0 {
			want := []memoryProgram{
				{"chromium", 2, 1205000 << 10, 5000 << 10, 900000 << 10}, {"node", 1, 200000 << 10, 0, 200000 << 10},
				{"my_prog___id__etc", 1, 70000 << 10, 0, 70000 << 10}, {"systemd", 1, 5100 << 10, 100 << 10, 5000 << 10},
			}
			if !slices.Equal(s.programs, want) {
				t.Fatalf("%+v", s.programs)
			}
			if took := time.Since(started); took < 4*time.Second || diskRun == 0 || diskRun >= run {
				t.Fatalf("programs after %s in run %d, the disk in run %d", took, run, diskRun)
			}
			return
		}
		if time.Since(started) > 15*time.Second {
			t.Fatal("the programs never came")
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// A scan that never ends is ended with the programs it started. No other
// runs beside it, and the next one comes after it.
func TestHungResourceScanIsEndedAndStaysAlone(t *testing.T) {
	// The minute and the limit are shorter here.
	script := replaceOnce(t, resourceProbe, "probes % 30", "probes % 5")
	script = replaceOnce(t, script, "timeout -k 2 20 ", "timeout -k 2 2 ")
	dir, setup, script := standInGuest(t, script, map[string]string{
		"sort": "trap 'echo ended >> scans; exit 1' TERM\necho started >> scans\nsleep 30 &\nwait",
	})
	probe := probeShell(t, setup, script)
	first := 0
	for begun, run := time.Now(), 1; ; run++ {
		data, err := probe(3 * time.Second)
		if err != nil {
			t.Fatalf("run %d: %v", run, err)
		}
		if s, err := parseResources([]byte(data)); err != nil || len(s.programs) != 0 {
			t.Fatalf("run %d: %v %+v", run, err, s.programs)
		}
		log, _ := os.ReadFile(filepath.Join(dir, "scans"))
		started, ended := strings.Count(string(log), "started"), strings.Count(string(log), "ended")
		if started > ended+1 {
			t.Fatalf("run %d: a scan began beside another:\n%s", run, log)
		}
		if first == 0 && started == 1 {
			first = run
		}
		if started == 2 && first > 0 && run < first+10 {
			t.Fatalf("no scan was due while the first ran: runs %d to %d", first, run)
		}
		// Nothing is left running for the cleanup.
		if ended >= 2 {
			return
		}
		if time.Since(begun) > 30*time.Second {
			t.Fatalf("after %d runs:\n%s", run, log)
		}
	}
}

// The samples between two scans keep what the last one found, for this boot
// and for a while.
func TestResourceScansFillTheSamplesBetween(t *testing.T) {
	start := time.Now()
	program := []memoryProgram{{name: "chromium", count: 1, total: 1 << 30}}
	other := []memoryProgram{{name: "node", count: 2, total: 2 << 30}}
	var l resourceScans
	for _, tc := range []struct {
		name            string
		after           time.Duration
		boot            string
		disk, wantDisk  uint64
		found, programs []memoryProgram
	}{
		{"before any", 0, "a", 0, 0, nil, nil},
		{"the disk first", 6 * time.Second, "a", 100, 100, nil, nil},
		{"then the programs", 8 * time.Second, "a", 0, 100, program, program},
		{"between scans", time.Minute, "a", 0, 100, nil, program},
		{"the next scan", 2 * time.Minute, "a", 200, 200, other, other},
		{"a scan that ended early", 4 * time.Minute, "a", 300, 300, nil, other},
		{"no programs for too long", 5 * time.Minute, "a", 0, 300, nil, nil},
		{"nothing for too long", 7 * time.Minute, "a", 0, 0, nil, nil},
		{"again", 8 * time.Minute, "a", 400, 400, program, program},
		{"another boot", 8*time.Minute + 2*time.Second, "b", 0, 0, nil, nil},
	} {
		s := ResourceSample{Boot: tc.boot, DiskTotal: tc.disk, DiskUsed: tc.disk / 2, DiskAvail: tc.disk / 4, programs: tc.found}
		l.fill(start.Add(tc.after), &s)
		if s.DiskTotal != tc.wantDisk || s.DiskUsed != tc.wantDisk/2 || s.DiskAvail != tc.wantDisk/4 || !slices.Equal(s.programs, tc.programs) {
			t.Fatalf("%s: %+v", tc.name, s)
		}
	}
}

func TestResourceManagerKeepsTheLastScan(t *testing.T) {
	dir, reads := t.TempDir(), 0
	sample := "MemTotal: 4000000\nMemAvailable: 2000000\nSwapTotal: 0\nSwapFree: 0\noom_kill 0\ncpu 10 0 5 20 2 0 0 0 0 0\nboot 12345678-1234-1234-1234-123456789012\n"
	stop := StartResourceManager(context.Background(), dir, 8<<30, 2, true, func(context.Context, string) ([]byte, error) {
		if reads++; reads == 1 {
			return []byte("disk_root 1000 400 500\n" + sample), nil
		}
		return []byte(sample), nil
	}, func(context.Context, uint64) error { t.Error("memory target changed"); return nil })
	defer stop()
	var first time.Time
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(25 * time.Millisecond) {
		status, err := ReadResourceStatus(dir)
		if err != nil || status.Guest == nil {
			continue
		}
		if status.Guest.DiskTotal != 1000 || status.Guest.DiskUsed != 400 || status.Guest.DiskAvail != 500 {
			t.Fatalf("%+v", status.Guest)
		}
		if first.IsZero() {
			first = status.ObservedAt
		} else if status.ObservedAt.After(first) {
			return
		}
	}
	t.Fatal("no second sample")
}

func TestResourceManagerCancellationAndFreshness(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	stop := StartResourceManager(ctx, t.TempDir(), 4<<30, 2, false, func(context.Context, string) ([]byte, error) {
		t.Error("read after cancellation")
		return nil, fmt.Errorf("unused")
	}, func(context.Context, uint64) error { t.Error("change after cancellation"); return nil })
	done := make(chan struct{})
	go func() { stop(); stop(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("stop did not join")
	}
	dir := t.TempDir()
	for _, age := range []time.Duration{0, 11 * time.Second} {
		if err := writeResourceStatus(dir, ResourceStatus{Version: 1, UpdatedAt: time.Now().Add(-age)}); err != nil {
			t.Fatal(err)
		}
		_, err := ReadResourceStatus(dir)
		if (err != nil) != (age > 0) {
			t.Fatal(age, err)
		}
	}
}

func TestAutomaticAllocationIsCappedButManualKeepsHostShare(t *testing.T) {
	oldMem, oldCPU := host.MemGiB, host.CPUs
	t.Cleanup(func() { host.MemGiB, host.CPUs = oldMem, oldCPU })
	t.Setenv("AGENT_VM_HOST_SHARE", "2")
	host.CPUs = func() int { return 10 }
	for _, tc := range []struct{ host, automatic, share int }{{64, 8, 32}, {24, 8, 12}, {16, 8, 8}, {8, 4, 4}, {7, 3, 3}, {4, 2, 2}} {
		host.MemGiB = func() int { return tc.host }
		// On Windows the automatic minimum is 4 GiB, and it can be set by hand.
		tc.automatic = max(tc.automatic, automaticFloorGiB(runtime.GOOS))
		tc.share = max(tc.share, automaticFloorGiB(runtime.GOOS))
		memory, _, err := ResourceAllocation{Automatic: true}.Limits(HostMemory{})
		if err != nil || memory != tc.automatic {
			t.Fatalf("automatic on %d GiB host: %d %v", tc.host, memory, err)
		}
		if share, _ := ResourceLimits(); share != tc.share {
			t.Fatalf("share on %d GiB host: %d", tc.host, share)
		}
		memory, _, err = ResourceAllocation{MemoryGiB: tc.share, CPUs: 2}.Limits(HostMemory{})
		if err != nil || memory != tc.share {
			t.Fatalf("manual allocation up to the host share rejected: %d %v", memory, err)
		}
	}
}

// fakeHostMemory stands in for both Windows samples until the test ends.
type fakeHostMemory struct {
	physical, commit uint64
	commitKnown      bool
}

func setHostMemory(t *testing.T) *fakeHostMemory {
	t.Helper()
	oldAvailable, oldCommit := host.WindowsAvailableMemory, host.WindowsCommitAvailable
	t.Cleanup(func() { host.WindowsAvailableMemory, host.WindowsCommitAvailable = oldAvailable, oldCommit })
	f := &fakeHostMemory{}
	host.WindowsAvailableMemory = func() uint64 { return f.physical }
	host.WindowsCommitAvailable = func() (uint64, bool) { return f.commit, f.commitKnown }
	return f
}

func TestWindowsStartMemoryAt16VCPUs(t *testing.T) {
	oldMem, oldCPU := host.MemGiB, host.CPUs
	t.Cleanup(func() { host.MemGiB, host.CPUs = oldMem, oldCPU })
	t.Setenv("AGENT_VM_HOST_SHARE", "2")
	host.MemGiB = func() int { return 15 }
	host.CPUs = func() int { return 32 }
	sample := setHostMemory(t)
	auto := ResourceAllocation{Automatic: true}
	for _, tc := range []struct {
		available uint64
		want      int
	}{
		{10 << 30, 7}, {6042 << 20, 4}, {3 << 30, 2}, {0, 7},
	} {
		sample.physical = tc.available
		tc.want = max(tc.want, automaticFloorGiB(runtime.GOOS))
		if mem, cpu, err := auto.StartLimits(io.Discard); err != nil || mem != tc.want || cpu != 16 {
			t.Fatalf("available %d: got %d GiB / %d vCPU, %v", tc.available, mem, cpu, err)
		}
	}
	// Little available physical memory does not refuse an automatic start:
	// the guest takes it as used, as a manual one does (#1737).
	sample.physical = 2560 << 20
	var note strings.Builder
	if mem, _, err := auto.StartLimits(&note); err != nil || mem != max(MinGuestMemoryGiB, automaticFloorGiB(runtime.GOOS)) || !strings.Contains(note.String(), "Note: ") {
		t.Fatalf("automatic start with 2.5 GiB available: %d GiB, %v, note %q", mem, err, note.String())
	}
	if mem, cpu, err := (ResourceAllocation{MemoryGiB: 7, CPUs: 16}).StartLimits(io.Discard); err != nil || mem != 7 || cpu != 16 {
		t.Fatalf("manual allocation changed: %d GiB / %d vCPU, %v", mem, cpu, err)
	}
}

func TestWindowsAutomaticMemoryIsAtLeast4GiB(t *testing.T) {
	if automaticFloorGiB("windows") != 4 || automaticFloorGiB("darwin") != 0 || automaticFloorGiB("linux") != 0 {
		t.Fatal("automatic memory floor")
	}
	if runtime.GOOS != "windows" {
		return
	}
	// min(half the computer, 8 GiB, free - 1 GiB), at least 4 GiB.
	for _, tc := range []struct {
		share     int
		available uint64
		want      int
	}{{15, 16 << 30, 8}, {15, 8<<30 + 1, 7}, {15, 5 << 30, 4}, {15, 3 << 30, 4}, {3, 0, 4}} {
		if got := AutomaticMemoryGiB(tc.share, HostMemory{Physical: tc.available}); got != tc.want {
			t.Errorf("share %d, available %d: %d GiB, want %d", tc.share, tc.available, got, tc.want)
		}
	}
	// QEMU commits the whole memory at start: the commit headroom - 1 GiB
	// bounds the minimum too (#1395), down to 2 GiB.
	for _, tc := range []struct {
		available, commit uint64
		want              int
	}{{16 << 30, 12 << 30, 8}, {16 << 30, 5632 << 20, 4}, {3 << 30, 4 << 30, 3}, {16 << 30, 3 << 30, 2}, {0, 1 << 30, 2}} {
		if got := AutomaticMemoryGiB(15, HostMemory{Physical: tc.available, Commit: tc.commit, CommitKnown: true}); got != tc.want {
			t.Errorf("available %d, commit %d: %d GiB, want %d", tc.available, tc.commit, got, tc.want)
		}
	}
}

// 启动时分配全部内存: a start that cannot take all of its
// memory and leave the host its reserve does not happen.
func TestPreallocatedStartNeedsAllItsMemoryFree(t *testing.T) {
	oldMem, oldCPU := host.MemGiB, host.CPUs
	t.Cleanup(func() { host.MemGiB, host.CPUs = oldMem, oldCPU })
	t.Setenv("AGENT_VM_HOST_SHARE", "2")
	host.MemGiB = func() int { return 31 }
	host.CPUs = func() int { return 8 }
	sample := setHostMemory(t)
	for _, tc := range []struct {
		name       string
		allocation ResourceAllocation
		available  uint64
		want       int
		err        string
	}{
		{"fits", ResourceAllocation{MemoryGiB: 8, CPUs: 2, Preallocate: true}, 9 << 30, 8, ""},
		{"short", ResourceAllocation{MemoryGiB: 8, CPUs: 2, Preallocate: true}, 9<<30 - 1, 0, "无法为启动环境预留足够的内存（需要 9 GiB，可用 8.9 GiB）"},
		{"short, but taken as used", ResourceAllocation{MemoryGiB: 8, CPUs: 2}, 2 << 30, 8, ""},
		{"automatic leaves the reserve", ResourceAllocation{Automatic: true, Preallocate: true}, 7 << 30, 6, ""},
		{"too low for any start", ResourceAllocation{Automatic: true, Preallocate: true}, 3<<30 - 1, 0, StartupMemoryNotReserved},
		{"unknown free memory", ResourceAllocation{MemoryGiB: 8, CPUs: 2, Preallocate: true}, 0, 8, ""},
	} {
		sample.physical = tc.available
		memory, _, err := tc.allocation.StartLimits(io.Discard)
		if memory != tc.want || (tc.err == "") != (err == nil) || err != nil && !strings.HasPrefix(err.Error(), tc.err) {
			t.Errorf("%s: %d GiB, %v", tc.name, memory, err)
		}
	}
	// The commit headroom must hold it all too, with the same reserve.
	sample.physical, sample.commit, sample.commitKnown = 16<<30, 9<<30-1, true
	if _, _, err := (ResourceAllocation{MemoryGiB: 8, CPUs: 2, Preallocate: true}).StartLimits(io.Discard); err == nil || err.Error() != "无法为启动环境预留足够的内存（需要 9 GiB，系统提交余量 8.9 GiB）" {
		t.Errorf("commit short: %v", err)
	}
	sample.commit = 9 << 30
	if memory, _, err := (ResourceAllocation{MemoryGiB: 8, CPUs: 2, Preallocate: true}).StartLimits(io.Discard); err != nil || memory != 8 {
		t.Errorf("commit enough: %d %v", memory, err)
	}
	sample.commitKnown = false
	if runtime.GOOS == "windows" {
		// Between 3 and 5 GiB free, the 4 GiB minimum cannot be taken at once.
		sample.physical = 4 << 30
		if _, _, err := (ResourceAllocation{Automatic: true, Preallocate: true}).StartLimits(io.Discard); err == nil || err.Error() != "无法为启动环境预留足够的内存（需要 5 GiB，可用 4.0 GiB）" {
			t.Errorf("automatic minimum: %v", err)
		}
		if memory, _, err := (ResourceAllocation{Automatic: true}).StartLimits(io.Discard); err != nil || memory != 4 {
			t.Errorf("automatic minimum taken as used: %d %v", memory, err)
		}
		// Low commit headroom lowers automatic memory, but not below what
		// Preallocate takes: that start is refused.
		sample.physical, sample.commit, sample.commitKnown = 16<<30, 4<<30, true
		if memory, _, err := (ResourceAllocation{Automatic: true}).StartLimits(io.Discard); err != nil || memory != 3 {
			t.Errorf("automatic under low commit: %d %v", memory, err)
		}
		if _, _, err := (ResourceAllocation{Automatic: true, Preallocate: true}).StartLimits(io.Discard); err == nil || err.Error() != "无法为启动环境预留足够的内存（需要 5 GiB，系统提交余量 4.0 GiB）" {
			t.Errorf("automatic minimum under low commit: %v", err)
		}
	}
}

func TestPreallocatedMemoryIsNeverReclaimed(t *testing.T) {
	now := time.Now()
	gib := uint64(1 << 30)
	p := memoryPolicy{maximum: 8 * gib, target: 8 * gib, keep: true}
	idle := ResourceSample{Total: 8*gib - 128<<20, Available: 7 * gib}
	for _, after := range []time.Duration{0, time.Minute, time.Hour} {
		for _, pressure := range []bool{false, true} {
			if got := p.next(now.Add(after), idle, pressure); got != p.maximum {
				t.Fatalf("after %s: %d", after, got)
			}
		}
	}
}

// Issue #1395: 31.78 GiB host, 17.83 GiB physical available but only about
// 2.1 GiB commit headroom; the automatic 8 GiB guest failed in QEMU.
func TestWindowsStartMemoryFollowsCommitHeadroom(t *testing.T) {
	oldMem, oldCPU := host.MemGiB, host.CPUs
	t.Cleanup(func() { host.MemGiB, host.CPUs = oldMem, oldCPU })
	t.Setenv("AGENT_VM_HOST_SHARE", "2")
	host.MemGiB = func() int { return 31 }
	host.CPUs = func() int { return 16 }
	sample := setHostMemory(t)
	auto := ResourceAllocation{Automatic: true}
	const physical = 18257 << 20 // 17.83 GiB

	sample.physical, sample.commit, sample.commitKnown = physical, 2150<<20, true
	_, _, err := auto.StartLimits(io.Discard)
	if err == nil || !strings.HasPrefix(err.Error(), WindowsCommitLow) {
		t.Fatalf("reported host must stop before QEMU on commit headroom, got %v", err)
	}
	// Rounded down, as every memory figure at a start: 2150 MiB is 2.09 GiB.
	for _, part := range []string{"可用物理内存 17.8 GiB", "系统提交余量 2.0 GiB"} {
		if !strings.Contains(err.Error(), part) {
			t.Fatalf("error does not name %q: %v", part, err)
		}
	}

	for _, tc := range []struct {
		name     string
		physical uint64
		commit   uint64
		known    bool
		want     int
	}{
		{"after the page file grew", physical, 12 << 30, true, 8},
		{"commit is the smaller sample", physical, 6656 << 20, true, 5},
		{"physical is the smaller sample", 6042 << 20, 20 << 30, true, 4},
		{"exactly the minimum plus reserve", physical, 3 << 30, true, 2},
		{"commit not readable falls back to physical", physical, 0, false, 8},
		{"commit not readable, physical small", 6042 << 20, 0, false, 4},
		{"physical not readable falls back to commit", 0, 6656 << 20, true, 5},
		{"nothing readable keeps the old ceiling", 0, 0, false, 8},
	} {
		sample.physical, sample.commit, sample.commitKnown = tc.physical, tc.commit, tc.known
		if mem, _, err := auto.StartLimits(io.Discard); err != nil || mem != tc.want {
			t.Errorf("%s: got %d GiB, %v; want %d GiB", tc.name, mem, err, tc.want)
		}
	}

	for _, tc := range []struct {
		name             string
		physical, commit uint64
		known            bool
		want             string
	}{
		{"commit below minimum plus reserve", physical, 3<<30 - 1, true, WindowsCommitLow},
		{"commit really zero", physical, 0, true, WindowsCommitLow},
		{"commit zero, physical not readable", 0, 0, true, WindowsCommitLow},
		{"commit low while physical is low too", 2 << 30, 1 << 30, true, WindowsCommitLow},
	} {
		sample.physical, sample.commit, sample.commitKnown = tc.physical, tc.commit, tc.known
		if _, _, err := auto.StartLimits(io.Discard); err == nil || !strings.HasPrefix(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %s", tc.name, err, tc.want)
		}
	}

	// A manual limit is the user's: never lowered or refused by the sample,
	// only noted when the sample looks too small for it.
	manual := ResourceAllocation{MemoryGiB: 8, CPUs: 4}
	for _, tc := range []struct {
		name             string
		physical, commit uint64
		known            bool
		note             bool
	}{
		{"reported host", physical, 2150 << 20, true, true},
		{"commit really zero", physical, 0, true, true},
		{"enough of both", physical, 12 << 30, true, false},
		{"nothing readable", 0, 0, false, false},
	} {
		sample.physical, sample.commit, sample.commitKnown = tc.physical, tc.commit, tc.known
		var warn strings.Builder
		mem, cpus, err := manual.StartLimits(&warn)
		if err != nil || mem != 8 || cpus != 4 {
			t.Errorf("%s: manual allocation changed to %d GiB / %d vCPU, %v", tc.name, mem, cpus, err)
		}
		if got := strings.Contains(warn.String(), "Note:"); got != tc.note {
			t.Errorf("%s: note %v, want %v: %q", tc.name, got, tc.note, warn.String())
		}
	}

	// The settings page recommends from the same comparison.
	share, _ := ResourceLimits()
	if got := AutomaticMemoryGiB(share, HostMemory{Physical: physical, Commit: 0, CommitKnown: true}); got != MinGuestMemoryGiB {
		t.Fatalf("exhausted commit recommended %d GiB", got)
	}
	if got := AutomaticMemoryGiB(share, HostMemory{Physical: physical}); got != AutomaticMemoryCapGiB {
		t.Fatalf("unknown commit recommended %d GiB", got)
	}
}

func TestMemoryPolicyRestoresMaximumInOneStepAfterHostPressureClears(t *testing.T) {
	now := time.Now()
	gib := uint64(1 << 30)
	maximum := 16 * gib

	// Once host pressure clears, any guest pressure or growing usage restores the
	// full maximum immediately in one step instead of ramping across multiple probes.
	for _, tc := range []struct {
		name   string
		sample ResourceSample
	}{
		{"mild stall", ResourceSample{Total: 4*gib - 128<<20, Available: 600 << 20, Stall: 1.5, Balloon: 12 * gib}},
		{"low available", ResourceSample{Total: 4*gib - 128<<20, Available: 400 << 20, Balloon: 12 * gib}},
		{"growing demand", ResourceSample{Total: 4*gib - 128<<20, Available: 900 << 20, Balloon: 12 * gib}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := memoryPolicy{maximum: maximum, target: 4 * gib}
			if got := p.next(now, tc.sample, false); got != maximum {
				t.Fatalf("got %d, want full maximum %d in one step", got, maximum)
			}
		})
	}

	// Even when the guest stays idle after host pressure clears, the policy waits
	// out the calm hysteresis window and then restores the full maximum automatically.
	p := memoryPolicy{maximum: maximum, target: 4 * gib}
	idle := ResourceSample{Total: 4*gib - 128<<20, Available: 2500 << 20, Balloon: 12 * gib}
	if got := p.next(now, idle, false); got != 4*gib {
		t.Fatalf("restored before calm hysteresis: %d", got)
	}
	if got := p.next(now.Add(hostCalmRestoreDelay-time.Second), idle, false); got != 4*gib {
		t.Fatalf("restored prematurely during calm hysteresis: %d", got)
	}
	// A transient return of host pressure resets the calm hysteresis timer.
	if got := p.next(now.Add(hostCalmRestoreDelay-time.Second), idle, true); got != 4*gib {
		t.Fatalf("changed target on brief host pressure return: %d", got)
	}
	calmAgain := now.Add(hostCalmRestoreDelay)
	if got := p.next(calmAgain, idle, false); got != 4*gib {
		t.Fatalf("restored immediately after host pressure flickered: %d", got)
	}
	if got := p.next(calmAgain.Add(hostCalmRestoreDelay), idle, false); got != maximum {
		t.Fatalf("did not restore maximum after sustained calm: got %d want %d", got, maximum)
	}

	// Sustained host pressure still reclaims idle memory steadily toward desired.
	p = memoryPolicy{maximum: maximum, target: maximum}
	balloon, elapsed := uint64(0), 0
	for ; elapsed <= 60 && p.target > 3*gib; elapsed += 2 {
		total := maximum - balloon
		target := p.next(now.Add(time.Duration(elapsed)*time.Second), ResourceSample{Total: total, Available: total - gib, Balloon: balloon}, true)
		p.target, balloon = target, maximum-target
	}
	if p.target > 3*gib || elapsed > 60 {
		t.Fatalf("host pressure reclamation left %d after %d seconds", p.target, elapsed)
	}
}

// The swap disk is half the memory, at most 8 GiB, and only with that and
// 4 GiB more free on the environment's disk.
func TestSpillDiskSize(t *testing.T) {
	dir := t.TempDir()
	free, ok := host.FreeGiB(dir)
	if !ok {
		t.Skip("free disk space unknown")
	}
	for _, tc := range []struct{ memory, want uint64 }{{8 << 30, 4 << 30}, {32 << 30, 8 << 30}, {3<<30 + 5, 1536 << 20}, {0, 0}} {
		want := tc.want
		if uint64(free)<<30 < want+4<<30 {
			want = 0
		}
		if got := SpillDiskSize(dir, tc.memory); got != want {
			t.Fatalf("%d MiB memory: %d MiB, want %d", tc.memory>>20, got>>20, want>>20)
		}
	}
	if free > 8 && SpillDiskSize(dir, uint64(free)<<31) != 8<<30 {
		t.Fatal("not capped at 8 GiB")
	}
}
