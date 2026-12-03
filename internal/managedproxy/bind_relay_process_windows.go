package managedproxy

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

// spawnBindRelay starts `cage proxy-bind-relay <profile>` detached, as the
// core is, and returns its process record.
func spawnBindRelay(profile string) (json.RawMessage, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "proxy-bind-relay", profile)
	cmd.Env = os.Environ() // cage.exe itself: its diagnostics follow the user's profile
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	image, created, err := identifyCore(handle)
	windows.CloseHandle(handle)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, err
	}
	go func() { _ = cmd.Wait() }()
	return json.Marshal(windowsCoreRecord{PID: uint32(cmd.Process.Pid), Executable: image, Created: created})
}

func stopBindRelayProcess(raw json.RawMessage) error {
	var record windowsCoreRecord
	if json.Unmarshal(raw, &record) != nil || record.PID == 0 || record.Created == 0 {
		return errBindRelayRecordInvalid
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return stopWindowsRecorded(record, filepath.Base(exe))
}

func bindRelayProcessRunning(raw json.RawMessage) bool {
	var record windowsCoreRecord
	return json.Unmarshal(raw, &record) == nil && record.PID != 0 && recordedCoreRunning(record)
}

