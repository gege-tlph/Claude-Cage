package workbench

import (
	"encoding/json"
	"net/http"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/vmend"
)

func TestVMEndKind(t *testing.T) {
	for _, c := range []struct {
		record vmend.Record
		want   string
	}{
		{vmend.Record{Reason: vmend.GuestReset}, "reboot"},
		{vmend.Record{Reason: vmend.GuestShutdown}, "poweroff"},
		{vmend.Record{Reason: vmend.GuestPanic}, "panic"},
		{vmend.Record{Code: 0xC0000409}, "crash"},
		{vmend.Record{Code: 0x80000003}, "crash"},
		{vmend.Record{Code: 0xffffffff}, "exit"},
		{vmend.Record{Code: 1}, "exit"},
		{vmend.Record{Code: 0}, "exit"},
		{vmend.Record{Code: -1, Reason: "host-signal"}, "exit"},
	} {
		if got := vmEndKind(c.record); got != c.want {
			t.Errorf("vmEndKind(%+v) = %q, want %q", c.record, got, c.want)
		}
	}
}

func writeVMEnd(t *testing.T, s *Server, record vmend.Record) {
	t.Helper()
	if err := os.MkdirAll(s.instanceDir(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := vmend.Write(s.instanceDir(), record); err != nil {
		t.Fatal(err)
	}
}

func TestStatusNamesTheEndOfAStoppedEnvironment(t *testing.T) {
	s := testServer(t)
	read := func() map[string]any {
		w := request(s, "GET", "/api/status", "", "", true)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d %s", w.Code, w.Body.String())
		}
		var status map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
			t.Fatal(err)
		}
		return status
	}
	if end := read()["vm_end"]; end != nil {
		t.Fatalf("vm_end without a record = %v", end)
	}
	writeVMEnd(t, s, vmend.Record{Time: time.Now(), Code: 0xC0000409})
	end, _ := read()["vm_end"].(map[string]any)
	if end["kind"] != "crash" || end["code"] != float64(0xC0000409) {
		t.Fatalf("vm_end = %v", end)
	}
}

func TestGuestRebootStartsTheEnvironmentAgain(t *testing.T) {
	s := testServer(t)
	var starts atomic.Int32
	s.deviceReset = deviceResetHooks{startEnv: func(bool) error { starts.Add(1); return nil }}
	waitStarts := func(want int32) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for starts.Load() < want && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		waitDeviceResetJob(t, s)
		if got := starts.Load(); got != want {
			t.Fatalf("starts = %d, want %d", got, want)
		}
	}

	// A power off, a crash and an old reboot stay stopped.
	for _, record := range []vmend.Record{
		{Time: time.Now(), Reason: vmend.GuestShutdown},
		{Time: time.Now(), Code: 0xC0000409},
		{Time: time.Now().Add(-guestRebootWindow - time.Minute), Reason: vmend.GuestReset},
	} {
		writeVMEnd(t, s, record)
		s.restartAfterGuestReboot()
		waitStarts(0)
	}

	// Not while the environment is ready.
	s.ready = true
	writeVMEnd(t, s, vmend.Record{Time: time.Now(), Reason: vmend.GuestReset})
	s.restartAfterGuestReboot()
	waitStarts(0)
	s.ready = false

	// Once for each reboot.
	s.restartAfterGuestReboot()
	waitStarts(1)
	if job := s.jobs.snapshot(); job.Kind != "start" || job.Error != "" {
		t.Fatalf("job = %+v", job)
	}
	s.restartAfterGuestReboot()
	waitStarts(1)

	// At most guestRebootsAtMost in the window: a guest that reboots again
	// and again is left stopped.
	for i := int32(2); i <= guestRebootsAtMost+1; i++ {
		writeVMEnd(t, s, vmend.Record{Time: time.Now().Add(time.Duration(i) * time.Millisecond), Reason: vmend.GuestReset})
		s.restartAfterGuestReboot()
		want := i
		if want > guestRebootsAtMost {
			want = guestRebootsAtMost
		}
		waitStarts(want)
	}
}
