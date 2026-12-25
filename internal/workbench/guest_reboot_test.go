package workbench

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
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
		{vmend.Record{Code: -1}, "exit"},
		// Windows ends the processes of a session that signs out or shuts
		// down: QEMU hears its console close, or is ended with one of these
		// codes. None of them is a fault of the virtual machine.
		{vmend.Record{Code: -1, Reason: "host-signal"}, "host"},
		{vmend.Record{Code: 0, Reason: "host-signal"}, "host"},
		{vmend.Record{Code: 0, Reason: "host-ui"}, "host"},
		{vmend.Record{Code: 0x40010004}, "host"},
		{vmend.Record{Code: 0xC000013A}, "host"},
		{vmend.Record{Code: 0xC000026B}, "host"},
		// What the guest did first still counts.
		{vmend.Record{Code: 0x40010004, Reason: vmend.GuestShutdown}, "poweroff"},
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
	at := time.Now()
	writeVMEnd(t, s, vmend.Record{Time: at, Code: 0xC0000409})
	end, _ := read()["vm_end"].(map[string]any)
	if end["kind"] != "crash" || end["code"] != float64(0xC0000409) {
		t.Fatalf("vm_end = %v", end)
	}
	// The time tells one end from the next of the same kind.
	if named, err := time.Parse(time.RFC3339Nano, fmt.Sprint(end["time"])); err != nil || !named.Equal(at) {
		t.Fatalf("vm_end at %v, want %v (%v)", end["time"], at, err)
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
		// Only the one that is not started again says how many there were.
		end := s.vmEnd(false)
		if left := i > guestRebootsAtMost; end == nil || end.Kind != "reboot" || left != (end.Reboots == guestRebootsAtMost+1) || !left && end.Reboots != 0 {
			t.Fatalf("reboot %d: vm_end = %+v", i, end)
		}
	}
	// Another end is not that one.
	writeVMEnd(t, s, vmend.Record{Time: time.Now().Add(time.Second), Code: 0xC0000409})
	if end := s.vmEnd(false); end == nil || end.Kind != "crash" || end.Reboots != 0 {
		t.Fatalf("the next end: %+v", end)
	}
}

// The start after a reboot inside the environment leaves the network as the
// user set it, in memory and in the saved record; a start the user asks for
// ends a pause.
func TestGuestRebootKeepsTheNetworkPause(t *testing.T) {
	for _, c := range []struct {
		name   string
		paused bool
	}{{"paused", true}, {"open", false}} {
		t.Run(c.name, func(t *testing.T) {
			s := testServer(t)
			var paused atomic.Bool
			s.deviceReset = deviceResetHooks{startEnv: func(bool) error {
				s.mu.Lock()
				paused.Store(s.networkPaused)
				s.mu.Unlock()
				return nil
			}}
			s.mu.Lock()
			s.safety.pauseVersion = 7
			err := s.saveNetworkIntentLocked(c.paused)
			s.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
			check := func(when string, want bool) {
				t.Helper()
				s.mu.Lock()
				now, version := s.networkPaused, s.safety.pauseVersion
				s.mu.Unlock()
				if now != want || version != 7 {
					t.Fatalf("%s: paused = %v (version %d), want %v (version 7)", when, now, version, want)
				}
				var saved networkIntent
				data, err := os.ReadFile(filepath.Join(s.profile, "network-intent.json"))
				if err != nil || json.Unmarshal(data, &saved) != nil {
					t.Fatalf("%s: saved intent: %v %s", when, err, data)
				}
				if saved.Paused != want || saved.PauseVersion != 7 {
					t.Fatalf("%s: saved intent = %+v, want paused %v", when, saved, want)
				}
			}

			writeVMEnd(t, s, vmend.Record{Time: time.Now(), Reason: vmend.GuestReset})
			s.restartAfterGuestReboot()
			waitDeviceResetJob(t, s)
			if job := s.jobs.snapshot(); job.Kind != "start" || job.Error != "" {
				t.Fatalf("job = %+v", job)
			}
			if paused.Load() != c.paused {
				t.Fatalf("paused during the start = %v, want %v", paused.Load(), c.paused)
			}
			check("after the reboot", c.paused)

			if _, err := s.submitJob("start", func() error { return nil }); err != nil {
				t.Fatal(err)
			}
			waitDeviceResetJob(t, s)
			check("after a start the user asked for", false)
		})
	}
}
