//go:build !windows && !darwin

package workbench

import (
	"os"
	"strings"
)

// machineID is the systemd/D-Bus machine ID where there is one; without it
// the caller falls back to an ID kept in the profile.
func machineID() string {
	for _, path := range []string{"/etc/machine-id", "/var/lib/dbus/machine-id"} {
		if raw, err := os.ReadFile(path); err == nil {
			if id := strings.TrimSpace(string(raw)); id != "" {
				return id
			}
		}
	}
	return ""
}
