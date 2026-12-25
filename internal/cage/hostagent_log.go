package cage

import "strings"

// HostAgentDriverEnd is what the hostagent logs when QEMU ends under it
// (hostagent.go startRoutinesAndWait); a stop that was asked for logs no
// such line.
const HostAgentDriverEnd = "Driver stopped due to error"

// QEMUNamesCause: a line of QEMU's error output, as the hostagent logs it,
// that names a cause of its own for ending: the hypervisor platform (an
// error, not a warning, from WHPX), the guest's memory or a damaged disk.
func QEMUNamesCause(line string) bool {
	if !strings.Contains(line, "qemu[stderr]") && !strings.Contains(line, "qemu[loader]") {
		return false
	}
	lower := strings.ToLower(line)
	return strings.Contains(line, QEMUGuestMemoryFailure) || QEMUDiskDamage(line) || strings.Contains(lower, "whpx") && !strings.Contains(lower, "warning:")
}

// QEMUDiskDamage: QEMU or qemu-img says that the content of a qcow2 disk is
// damaged. An image it could not open for another reason (another program
// holds it, no access) is not meant.
func QEMUDiskDamage(text string) bool {
	for _, words := range []string{
		"Marking image as corrupt", "Image is corrupt", "Image is not in qcow2 format",
		"Could not read qcow2 header", "Could not read L1 table",
	} {
		if strings.Contains(text, words) {
			return true
		}
	}
	return false
}
