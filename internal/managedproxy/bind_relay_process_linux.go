package managedproxy

import (
	"encoding/json"
	"os"
	"os/exec"
	"syscall"
)

// spawnBindRelay starts `cage proxy-bind-relay <profile>` in its own
// session, as the core is, and returns its process record.
func spawnBindRelay(profile string) (json.RawMessage, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "proxy-bind-relay", profile)
	cmd.Env = os.Environ() // cage.exe itself: its diagnostics follow the user's profile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	record, err := identifyStartedLinuxCore(cmd.Process.Pid, exe)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	return json.Marshal(record)
}

func stopBindRelayProcess(raw json.RawMessage) error {
	var record linuxCoreRecord
	if json.Unmarshal(raw, &record) != nil || record.PID <= 1 || record.Started == 0 || record.BootID == "" {
		return errBindRelayRecordInvalid
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return stopLinuxProcess(record, exe)
}

func bindRelayProcessRunning(raw json.RawMessage) bool {
	var record linuxCoreRecord
	if json.Unmarshal(raw, &record) != nil || record.PID <= 1 {
		return false
	}
	current, err := identifyLinuxCore(record.PID)
	return err == nil && current == record
}
