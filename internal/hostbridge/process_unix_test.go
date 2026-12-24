//go:build !windows

package hostbridge

import (
	"fmt"
	"os"
	"strings"
	"syscall"
)

// processRuns: a program that ended but is not collected yet does not run.
func processRuns(pid int) bool {
	if stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); err == nil {
		_, rest, _ := strings.Cut(string(stat), ") ")
		return !strings.HasPrefix(rest, "Z")
	}
	return syscall.Kill(pid, 0) == nil
}
