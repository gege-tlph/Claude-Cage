//go:build windows

package vm

import (
	"fmt"

	"golang.org/x/sys/windows"

	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

func gpuFingerprint(gpu HostGPU) string {
	return fmt.Sprintf("%s|%04x|windows %d|cage %s", gpu.Name, gpu.VendorID, windows.RtlGetVersion().BuildNumber, version.Version)
}
