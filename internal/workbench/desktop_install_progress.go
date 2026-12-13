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
const desktopInstallPhase = "desktop"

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

// newDesktopInstallProgress starts the bar at the first step.
func newDesktopInstallProgress() *SetupProgress {
	zero := int64(0)
	return &SetupProgress{Phase: desktopInstallPhase, Operation: "deps", Label: desktopInstallSteps["deps"].label, Received: &zero, Total: 1000}
}

// parseDesktopInstallProgress reads one output line of the install. It
// returns nil for a line that says nothing about progress. The bar never
// moves back: a later APT run in the same step starts again from zero.
func parseDesktopInstallProgress(line string, previous *SetupProgress) *SetupProgress {
	line = strings.TrimSpace(line)
	if name, ok := strings.CutPrefix(line, "CAGE_DESKTOP_STEP "); ok {
		step, known := desktopInstallSteps[strings.TrimSpace(name)]
		if !known {
			return nil
		}
		at := step.from
		if previous != nil && previous.Received != nil && *previous.Received > at {
			at = *previous.Received
		}
		return &SetupProgress{Phase: desktopInstallPhase, Operation: strings.TrimSpace(name), Label: step.label, Received: &at, Total: 1000}
	}
	if previous == nil {
		return nil
	}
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
	step, known := desktopInstallSteps[previous.Operation]
	if !known {
		return nil
	}
	// Downloading takes the first three fifths of the step, setting up the rest.
	share := 0.6 * percent / 100
	if kind == "pmstatus" {
		share = 0.6 + 0.4*percent/100
	}
	at := step.from + int64(share*float64(step.to-step.from))
	if previous.Received != nil && *previous.Received > at {
		at = *previous.Received
	}
	if at > step.to {
		at = step.to
	}
	return &SetupProgress{Phase: desktopInstallPhase, Operation: previous.Operation, Label: step.label, Received: &at, Total: 1000}
}

// desktopInstallStatusLine is a line the install prints only for the bar; it
// stays out of the operation log.
func desktopInstallStatusLine(line string) bool {
	line = strings.TrimSpace(line)
	return strings.HasPrefix(line, "CAGE_DESKTOP_STEP ") || strings.HasPrefix(line, "dlstatus:") || strings.HasPrefix(line, "pmstatus:")
}
