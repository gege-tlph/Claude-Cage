package cage

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestMain(m *testing.M) {
	if os.Getenv("CAGE_TEST_SLEEP") == "1" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// A small reservation is granted and shows as the process's hard minimum
// working set; one larger than the computer's memory is refused with the
// message the start's failure is classified by.
func TestReserveProcessMemory(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), "CAGE_TEST_SLEEP=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	if err := ReserveProcessMemory(cmd.Process.Pid, 64<<20); err != nil {
		t.Fatal(err)
	}
	process, err := windows.OpenProcess(windows.PROCESS_QUERY_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(process)
	var minimum, maximum uintptr
	var flags uint32
	windows.GetProcessWorkingSetSizeEx(process, &minimum, &maximum, &flags)
	if minimum != 64<<20+reserveOverhead || flags&windows.QUOTA_LIMITS_HARDWS_MIN_ENABLE == 0 {
		t.Fatalf("minimum %d MiB, flags %#x", minimum>>20, flags)
	}
	err = ReserveProcessMemory(cmd.Process.Pid, 1<<40)
	if err == nil || !strings.HasPrefix(err.Error(), StartupMemoryNotReserved+"（需要 1025 GiB，可用 ") {
		t.Fatalf("1 TiB reserved: %v", err)
	}
}
