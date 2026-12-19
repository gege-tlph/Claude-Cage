package managedproxy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"golang.org/x/sys/windows"
)

type windowsCoreRecord struct {
	PID        uint32 `json:"pid"`
	Executable string `json:"executable"`
	Created    int64  `json:"created"`
}

func windowsCoreRecordPath(profile string) string {
	return filepath.Join(Dir(profile), "managed-process.json")
}

func coreEnvironment(dir string) []string {
	env := []string{"HOME=" + dir, "USERPROFILE=" + dir}
	for _, key := range []string{"SystemRoot", "WINDIR", "TEMP", "TMP"} {
		if value := os.Getenv(key); value != "" {
			env = append(env, key+"="+value)
		}
	}
	return env
}

func identifyCore(handle windows.Handle) (string, int64, error) {
	name := make([]uint16, 32768)
	size := uint32(len(name))
	if err := windows.QueryFullProcessImageName(handle, 0, &name[0], &size); err != nil {
		return "", 0, err
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		return "", 0, err
	}
	return windows.UTF16ToString(name[:size]), created.Nanoseconds(), nil
}

// stopWindowsCore stops the core, then its bind relay, the relay also when
// stopping the core failed or no core is recorded (review A1).
func stopWindowsCore(profile string) error {
	return errors.Join(stopWindowsCoreProcess(profile), stopBindRelay(profile))
}

// Stop opens one process handle and validates both its image and creation time
// before termination. A reused PID cannot terminate an unrelated application.
func stopWindowsCoreProcess(profile string) error {
	path := windowsCoreRecordPath(profile)
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return nil
	}
	if err := host.CheckPrivateFile(path); err != nil {
		return err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var record windowsCoreRecord
	if len(b) > 4096 || json.Unmarshal(b, &record) != nil || record.PID == 0 || record.Created == 0 {
		return errors.New("代理进程记录无效")
	}
	core, err := CorePath()
	if err != nil {
		return err
	}
	if err := stopWindowsRecorded(record, filepath.Base(core)); err != nil {
		return err
	}
	return removeStaleCore(profile, path)
}

// stopWindowsRecorded ends the process record names, when it still runs as
// that image (exeBase) and creation time; a stale record is not an error.
func stopWindowsRecorded(record windowsCoreRecord, exeBase string) error {
	// A record left by another install directory (installed elsewhere, a
	// swapped package) is still this profile's core: forget it when it no
	// longer runs and stop it when it does, or its port blocks every start.
	// Only the core's own file name is accepted, so a damaged record never
	// names another application.
	if !strings.EqualFold(filepath.Base(record.Executable), exeBase) || !filepath.IsAbs(record.Executable) {
		return errors.New("代理进程记录无效")
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, record.PID)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) && !recordedCoreRunning(record) {
		// The core runs as the current user, so a PID that cannot be
		// terminated now belongs to another account's process.
		return nil
	}
	if err != nil {
		return err
	}
	defer windows.CloseHandle(handle)
	// An exited process stays openable while another handle keeps it, and its
	// image name can no longer be queried (ERROR_GEN_FAILURE). Its PID cannot be
	// reused meanwhile, so an exited object here never names a running process.
	if exited, err := windows.WaitForSingleObject(handle, 0); err == nil && exited == windows.WAIT_OBJECT_0 {
		return nil
	}
	image, created, err := identifyCore(handle)
	if err != nil {
		return err
	}
	if !sameCore(record, image, created) {
		// The recorded core exited and its PID was reused, typically after a
		// reboot. Forget the stale record and leave the other process alone.
		return nil
	}
	var code uint32
	if err := windows.GetExitCodeProcess(handle, &code); err != nil {
		return err
	}
	if code == 259 {
		if err := windows.TerminateProcess(handle, 0); err != nil {
			return err
		}
		state, err := windows.WaitForSingleObject(handle, 5000)
		if err != nil {
			return err
		}
		if state != windows.WAIT_OBJECT_0 {
			return errors.New("代理进程未能及时停止")
		}
	}
	return nil
}

func sameCore(record windowsCoreRecord, image string, created int64) bool {
	return strings.EqualFold(filepath.Clean(image), filepath.Clean(record.Executable)) && created == record.Created
}

func recordedCoreRunning(record windowsCoreRecord) bool {
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, record.PID)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(handle)
	image, created, err := identifyCore(handle)
	return err == nil && sameCore(record, image, created)
}

func removeStaleCore(profile, path string) error {
	if err := removeWindowsCoreSocket(profile); err != nil {
		return err
	}
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return &coreError{stage: "record.remove", err: err}
	}
	return nil
}

func removeWindowsCoreSocket(profile string) error {
	// Earlier versions kept the socket in Temp, where removing it can fail
	// (ERROR_CANT_ACCESS_FILE). It is no longer used: clean it up when
	// possible, and never let it block stopping or starting the core.
	legacy := legacyWindowsSocket(profile)
	_ = os.Remove(legacy)
	_ = os.Remove(filepath.Dir(legacy)) // only when empty
	if err := os.Remove(Socket(profile)); err != nil && !os.IsNotExist(err) {
		return &coreError{stage: "socket.remove", err: err}
	}
	return nil
}

func stopWindowsCoreAfterFailure(profile string, cause error) error {
	if err := stopWindowsCore(profile); err != nil {
		return errors.Join(cause, &coreError{stage: "startup.cleanup", err: err})
	}
	return cause
}

func startWindowsCore(ctx context.Context, profile string, s Store) (err error) {
	name, err := PhysicalInterface(ctx)
	if err != nil {
		return err
	}
	path := filepath.Join(Dir(profile), "config.yaml")
	if BindingMatchesFor(ctx, path, name, s.NodeScope()) && Running(ctx, profile, s) {
		return nil
	}
	if err := Validate(ctx, profile, s); err != nil {
		return err
	}
	if err := stopWindowsCore(profile); err != nil {
		return err
	}
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", s.Port))
	if err != nil {
		return errors.New("代理端口已被占用，请更换独立端口")
	}
	l.Close()
	core, err := CorePath()
	if err != nil {
		return err
	}
	if _, err := WindowsSocket(profile); err != nil {
		return err
	}
	b, err := s.Runtime(profile)
	if err != nil {
		return err
	}
	b, err = BindInterfaceFor(ctx, b, name, s.NodeScope())
	if err != nil {
		return err
	}
	// Relay mode (#777): the program found that binding fails here and a
	// bound source address works.
	if bindRelayWanted(profile, name) {
		if b, err = startCoreBindRelay(ctx, profile, b, name); err != nil {
			return err
		}
		// A core that does not come up leaves no relay behind (L777-1).
		defer func() {
			if err != nil {
				_ = stopBindRelay(profile)
			}
		}()
	}
	b = s.addUDPEntry(profile, b)
	if err := Write(path, b); err != nil {
		return err
	}
	// A record that cannot be written is removed: no node is then pending.
	_ = s.RecordStart(profile)
	if err := removeWindowsCoreSocket(profile); err != nil {
		return err
	}
	log := CoreLogStream(diagnostics.New(profile), profile, "warn")

	cmd := exec.Command(core, "-d", Dir(profile), "-f", path)
	cmd.Env, cmd.Stdout, cmd.Stderr = coreEnvironment(Dir(profile)), log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_NO_WINDOW}
	if err := cmd.Start(); err != nil {
		_ = log.Close()
		return err
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	image, created, err := identifyCore(handle)
	windows.CloseHandle(handle)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	record, _ := json.Marshal(windowsCoreRecord{PID: uint32(cmd.Process.Pid), Executable: image, Created: created})
	if err := Write(windowsCoreRecordPath(profile), record); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	// A core that quits while starting is reported at once, as on Linux,
	// instead of after the whole 15-second wait (#1612).
	exited := make(chan struct{})
	go func() {
		err := cmd.Wait()
		_ = log.Close()
		if err != nil {
			_ = diagnostics.New(profile).Record("error", "proxy", "core exited: "+err.Error())
		}
		close(exited)
	}()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.NewTimer(15 * time.Second)
	defer timeout.Stop()
	var lastReadiness error
	for {
		select {
		case <-ctx.Done():
			return stopWindowsCoreAfterFailure(profile, ctx.Err())
		case <-exited:
			return stopWindowsCoreAfterFailure(profile, errors.Join(ErrCoreExited, lastReadiness))
		case <-timeout.C:
			return stopWindowsCoreAfterFailure(profile, errors.Join(ErrCoreNotReady, lastReadiness))
		case <-ticker.C:
			lastReadiness = checkRunning(ctx, profile, s)
			if lastReadiness == nil {
				if err := host.ProtectFile(Socket(profile)); err != nil {
					return stopWindowsCoreAfterFailure(profile, &coreError{stage: "socket.protect", err: err})
				}
				return nil
			}
		}
	}
}
