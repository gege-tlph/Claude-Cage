package workbench

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// Claude Desktop's 管理 (claudeDesktopAction): its update check, its data
// and its removal.

//go:embed claude-desktop-check.sh
var claudeDesktopCheck string

//go:embed claude-desktop-remove.sh
var claudeDesktopRemove string

// claudeDesktopUpdateKey keeps Claude Desktop's answer among the plugin
// applications' (desktopAppUpdates).
const claudeDesktopUpdateKey = "claude-desktop"

// claudeDesktopDataTarget is the default instance's data, the one the Claude
// Desktop page shows (desktop-session.service, the workspace home; the other
// accounts' instances keep theirs under desktop-profiles and are deleted from
// 账号管理). The keyring holds the key of the sign-in Electron keeps under
// .config, so the two go together.
func claudeDesktopDataTarget() appDataTarget {
	return appDataTarget{title: "Claude Desktop", unit: "desktop-session", key: claudeDesktopUpdateKey,
		data:    []string{".cache/Claude", ".local/share/Claude"},
		records: []string{".config/Claude", ".local/share/keyrings"}}
}

// claudeDesktopData is what the default instance keeps, by set.
func (s *Server) claudeDesktopData(w http.ResponseWriter, r *http.Request) {
	if !s.vmRunning() {
		http.Error(w, "请先启动环境", 409)
		return
	}
	script, err := desktopAppDataScript(claudeDesktopDataTarget(), false, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	b, err := s.guestQuick(ctx, script)
	reply, ok := parseDesktopAppData(b)
	if err != nil || !ok {
		http.Error(w, usererror.Wrap("读取 Claude Desktop 的数据占用", errors.Join(err, errors.New("invalid reply")), "确认环境仍在运行后重新打开这个页面").Error(), http.StatusBadGateway)
		return
	}
	jsonReply(w, reply)
}

// claudeDesktopUpdate is the update check's last answer, read lazily
// (desktopAppUpdates.read).
func (s *Server) claudeDesktopUpdate(w http.ResponseWriter, r *http.Request) {
	if !s.vmRunning() {
		http.Error(w, "请先启动环境", 409)
		return
	}
	jsonReply(w, s.desktopAppUpdates.read(s, claudeDesktopUpdateKey, s.checkClaudeDesktop))
}

// checkClaudeDesktop reads the official source's candidate in an update
// check's own operation (claude-desktop-check.sh).
func (s *Server) checkClaudeDesktop() (installed, latest string, err error) {
	cfg, err := cage.Load(s.configPath)
	if err != nil {
		return "", "", err
	}
	ctx, cancel := context.WithTimeout(s.operationContext(), desktopAppCheckLimit)
	defer cancel()
	var output bytes.Buffer
	script := cfg.GuestProfile.Linux(linuxAptLatest + claudeDesktopCheck)
	runErr := runMaintenanceScriptWith(ctx, s.configPath, cfg, script, maintenanceOptions{desktopApp: true, check: true}, &output, &output)
	text := output.String()
	scanner := bufio.NewScanner(strings.NewReader(text))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if value, ok := strings.CutPrefix(line, "CAGE_INSTALLED "); ok {
			installed = value
		} else if value, ok := strings.CutPrefix(line, "CAGE_LATEST "); ok {
			latest = value
		}
	}
	if runErr == nil && latest != "" {
		return installed, latest, nil
	}
	return "", "", desktopAppCheckFailure("Claude Desktop", runErr, text, errors.Is(ctx.Err(), context.DeadlineExceeded))
}

// removeClaudeDesktop is 卸载: the package and its source go while no
// instance runs; the default instance's chosen sets of data after.
func (s *Server) removeClaudeDesktop(data, records bool) error {
	s.setMessage("正在卸载 Claude Desktop…")
	if err := s.runDesktopAppScript(cage.APTFunctions+claudeDesktopRemove, 5*time.Minute); err != nil {
		if errors.Is(err, context.Canceled) {
			return err
		}
		output := s.jobs.snapshot().Log
		if strings.Contains(output, "claude-desktop-running") {
			return usererror.Fail("卸载 Claude Desktop", "原因是 Claude Desktop 正在运行（含账号管理里的实例）", "关闭所有 Claude Desktop 后重试", err)
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return usererror.Fail("卸载 Claude Desktop", "原因是卸载超时（5 分钟）", "重试", err, usererror.ToolLog)
		}
		return usererror.Unrecognized("卸载 Claude Desktop", lastErrorLine(output), "重试", err, usererror.ToolLog, usererror.ToolDiagnostics)
	}
	if data || records {
		return s.clearDesktopAppData(claudeDesktopDataTarget(), data, records, true)
	}
	return nil
}
