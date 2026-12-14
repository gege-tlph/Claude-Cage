package workbench

import (
	"strconv"
	"strings"
)

// Claude Desktop's install names its steps (claude-desktop-install.sh prints
// CAGE_DESKTOP_STEP) and, inside its two APT installs, passes on APT's own
// percentages (APT::Status-Fd): dlstatus while it downloads, pmstatus while it
// unpacks and sets up. The Desktop page shows one bar for the whole install,
// counted in thousandths; each step owns a fixed stretch of it.
//
// A plugin desktop application's install and update (linux-app-install.sh)
// name their steps the same way under a phase of their own; their download
// of a vendor's release reports its bytes (CAGE_TOOL_BYTES, with the size
// once known), which fill the same share of the step as APT's download.
const (
	desktopInstallPhase    = "desktop"
	desktopAppInstallPhase = "desktop-app"
)

type desktopInstallStep struct {
	from, to int64
	label    string
}

var desktopInstallSteps = map[string]desktopInstallStep{
	"deps":   {0, 350, "正在安装依赖"},
	"source": {350, 400, "正在验证安装源"},
	"app":    {400, 900, "正在下载并安装 Claude Desktop"},
	"setup":  {900, 1000, "正在配置 Claude Desktop"},
}

// The application's own title is the veil's; the steps leave it out.
var desktopAppInstallSteps = map[string]desktopInstallStep{
	"deps":    {0, 250, "正在安装依赖"},
	"source":  {250, 300, "正在验证安装源"},
	"release": {250, 300, "正在查询最新版本"},
	"app":     {300, 950, "正在下载并安装最新版本"},
	// An archive's unpacking reports no progress of its own.
	"unpack": {700, 950, "正在解压"},
	"setup":  {950, 1000, "正在完成安装"},
}

func installSteps(phase string) map[string]desktopInstallStep {
	switch phase {
	case desktopInstallPhase:
		return desktopInstallSteps
	case desktopAppInstallPhase:
		return desktopAppInstallSteps
	}
	return nil
}

// newDesktopInstallProgress starts the bar at the first step.
func newDesktopInstallProgress() *SetupProgress {
	return newInstallProgress(desktopInstallPhase)
}

func newDesktopAppInstallProgress() *SetupProgress {
	return newInstallProgress(desktopAppInstallPhase)
}

func newInstallProgress(phase string) *SetupProgress {
	zero := int64(0)
	return &SetupProgress{Phase: phase, Operation: "deps", Label: installSteps(phase)["deps"].label, Received: &zero, Total: 1000}
}

// parseDesktopInstallProgress reads one output line of the install. It
// returns nil for a line that says nothing about progress. The bar never
// moves back: a later APT run in the same step starts again from zero.
func parseDesktopInstallProgress(line string, previous *SetupProgress) *SetupProgress {
	if previous == nil {
		return nil
	}
	phase := previous.Phase
	steps := installSteps(phase)
	if steps == nil {
		return nil
	}
	line = strings.TrimSpace(line)
	if name, ok := strings.CutPrefix(line, "CAGE_DESKTOP_STEP "); ok {
		step, known := steps[strings.TrimSpace(name)]
		if !known {
			return nil
		}
		at := step.from
		if previous.Received != nil && *previous.Received > at {
			at = *previous.Received
		}
		return &SetupProgress{Phase: phase, Operation: strings.TrimSpace(name), Label: step.label, Received: &at, Total: 1000}
	}
	step, known := steps[previous.Operation]
	if !known {
		return nil
	}
	var share float64
	if fields := strings.Fields(line); phase == desktopAppInstallPhase && len(fields) == 4 && fields[0] == "CAGE_TOOL_BYTES" {
		// CAGE_TOOL_BYTES <file> <received> <size>: the release's download,
		// in the application's own step only.
		received, err := strconv.ParseInt(fields[2], 10, 64)
		total, te := strconv.ParseInt(fields[3], 10, 64)
		if previous.Operation != "app" || err != nil || te != nil || received < 0 || total <= 0 || received > total {
			return nil
		}
		share = 0.6 * float64(received) / float64(total)
	} else {
		kind, rest, ok := strings.Cut(line, ":")
		if !ok || (kind != "dlstatus" && kind != "pmstatus") {
			return nil
		}
		// dlstatus:<item>:<percent>:<text> and pmstatus:<package>:<percent>:<text>
		parts := strings.SplitN(rest, ":", 3)
		if len(parts) < 2 {
			return nil
		}
		percent, err := strconv.ParseFloat(parts[1], 64)
		if err != nil || percent < 0 || percent > 100 {
			return nil
		}
		// Downloading takes the first three fifths of the step, setting up the rest.
		share = 0.6 * percent / 100
		if kind == "pmstatus" {
			share = 0.6 + 0.4*percent/100
		}
	}
	at := step.from + int64(share*float64(step.to-step.from))
	if previous.Received != nil && *previous.Received > at {
		at = *previous.Received
	}
	if at > step.to {
		at = step.to
	}
	return &SetupProgress{Phase: phase, Operation: previous.Operation, Label: step.label, Received: &at, Total: 1000}
}

// desktopInstallStatusLine is a line the install prints only for the bar; it
// stays out of the operation log.
func desktopInstallStatusLine(line string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "CAGE_DESKTOP_STEP ") || strings.HasPrefix(line, "CAGE_TOOL_BYTES ") || strings.HasPrefix(line, "dlstatus:") || strings.HasPrefix(line, "pmstatus:")
}
