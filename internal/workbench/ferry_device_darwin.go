//go:build darwin

package workbench

import (
	"context"
	"os/exec"
	"time"
)

// machineID is the Mac's IOPlatformUUID, the hardware UUID that stays the
// same across reinstalls of macOS.
func machineID() string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "/usr/sbin/ioreg", "-rd1", "-c", "IOPlatformExpertDevice").Output()
	if err != nil {
		return ""
	}
	return ioregPlatformUUID(string(out))
}
