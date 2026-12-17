package cage

import "strings"

// HostAgentDriverEnd is what the hostagent logs when QEMU ends under it
// (hostagent.go startRoutinesAndWait); a stop that was asked for logs no
// such line.
const HostAgentDriverEnd = "Driver stopped due to error"

// QEMUNamesCause: a line of QEMU's error output, as the hostagent logs it,
// that names a cause of its own for ending: the hypervisor platform (an
// error, not a warning, from WHPX) or the guest's memory.
func QEMUNamesCause(line string) bool {
	if !strings.Contains(line, "qemu[stderr]") && !strings.Contains(line, "qemu[loader]") {
		return false
	}
	lower := strings.ToLower(line)
	return strings.Contains(line, QEMUGuestMemoryFailure) || strings.Contains(lower, "whpx") && !strings.Contains(lower, "warning:")
}
