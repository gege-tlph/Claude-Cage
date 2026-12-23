package workbench

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/durable"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// How long a start waits for workbench.json while another program (a backup,
// a scanner) holds it. The window waits 12 s for the whole start.
var (
	preferencesReadWait = 3 * time.Second
	preferencesReadStep = 50 * time.Millisecond
)

func readPreferencesFile(path string) ([]byte, error) {
	for deadline := time.Now().Add(preferencesReadWait); ; time.Sleep(preferencesReadStep) {
		data, err := os.ReadFile(path)
		if err == nil || os.IsNotExist(err) || !time.Now().Before(deadline) {
			return data, err
		}
	}
}

// decodePreferences reads a saved profile's settings over the defaults of a
// new install. With damaged content it returns an error and what the run goes
// on with.
func decodePreferences(data []byte, defaults Preferences) (Preferences, error) {
	saved := defaults
	// Existing profiles without this field used manual language settings.
	saved.AutoLanguage = false
	// 优先流畅 is on for new installs only; a saved profile keeps its value.
	saved.BalancedDisplay = false
	// A profile saved before GPUDisplayRestored has it turned on once.
	saved.GPUDisplayRestored = false
	err := json.Unmarshal(data, &saved)
	if err == nil {
		return saved, nil
	}
	// A field of another type leaves the others read; anything else, none.
	var field *json.UnmarshalTypeError
	if !errors.As(err, &field) {
		saved = defaults
	}
	saved.GPUDisplayRestored = true
	return saved, err
}

// loadPreferences reads workbench.json over the defaults of a new install,
// before any request. Without the file those defaults stay.
//
// A file that is there but cannot be read is not a new install: this run goes
// on with the defaults and never writes over it (preferencesUnread). One that
// is damaged is renamed to workbench.json.bad-<time> first, as ferry.json is,
// so the defaults saved next do not replace the only copy.
func (s *Server) loadPreferences() {
	path := filepath.Join(s.profile, "workbench.json")
	data, err := readPreferencesFile(path)
	if os.IsNotExist(err) {
		return
	}
	if err != nil {
		diagnostics.Log("error", "settings", "workbench.json could not be read; this run uses the defaults and leaves the file as it is: "+err.Error())
		s.preferencesUnread = err
		return
	}
	if s.preferences, err = decodePreferences(data, s.preferences); err == nil {
		s.restoreGPUDisplay()
		return
	}
	stamp := time.Now().Unix()
	bad := fmt.Sprintf("%s.bad-%d", path, stamp)
	for _, e := os.Lstat(bad); e == nil; _, e = os.Lstat(bad) {
		stamp++
		bad = fmt.Sprintf("%s.bad-%d", path, stamp)
	}
	if e := durable.Replace(path, bad); e != nil {
		diagnostics.Log("error", "settings", "workbench.json is damaged and could not be set aside; this run leaves it as it is: "+errors.Join(err, e).Error())
		s.preferencesUnread = errors.Join(err, e)
		return
	}
	diagnostics.Log("error", "settings", "workbench.json is damaged, kept as "+filepath.Base(bad)+": "+err.Error())
	s.preferencesBad = bad
}

// preferencesHeld refuses a change of the settings while workbench.json holds
// ones this run could not read: saving would put the defaults in their place.
// They are not read later in the run either, since a window opened before
// shows the defaults, and its next save would count them as the user's
// changes. A file deleted meanwhile (删除账户 with all data) leaves nothing to
// keep.
func (s *Server) preferencesHeld() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.preferencesUnread == nil {
		return nil
	}
	if _, err := os.Lstat(filepath.Join(s.profile, "workbench.json")); os.IsNotExist(err) {
		s.preferencesUnread = nil
		return nil
	}
	return usererror.Fail("保存设置", "原因是启动时没有读出设置文件 workbench.json，为保留其中的设置，本次运行不改动它", "关闭占用该文件的程序，完全退出并重新打开 Cage lite 后再修改", s.preferencesUnread)
}

// preferencesNotice tells the home screen that this run is not on the
// settings saved before, and where they are; nil when it is, and once the
// settings of a run that began with damaged ones were saved (applyFrom).
func (s *Server) preferencesNotice() *usererror.Failure {
	if s.preferencesHeld() != nil {
		return usererror.Notice("设置文件没有读出", "原因是 workbench.json 被其他程序占用或无法访问，本次使用默认设置，原文件没有改动", "关闭占用该文件的程序，再完全退出并重新打开 Cage lite", nil).WithLevel(usererror.LevelWarn)
	}
	s.mu.Lock()
	bad := s.preferencesBad
	s.mu.Unlock()
	if bad != "" {
		if _, err := os.Lstat(bad); err == nil {
			return usererror.Notice("设置文件已损坏", "原因是 workbench.json 的内容无法识别，原文件已保留为数据目录的 "+filepath.Base(bad)+"，读不出的设置已恢复默认", "在设置中核对并重新保存", nil).WithLevel(usererror.LevelWarn)
		}
	}
	return nil
}

// preferencesSaveError is what a request answers when its change was not
// saved: a reason that is known, or else fallback.
func preferencesSaveError(err, fallback error) error {
	if _, ok := usererror.AsFailure(err); ok {
		return err
	}
	return fallback
}
