//go:build !windows

package vm

import "errors"

// HostGPU is the Direct3D 12 hardware adapter that renders the guest's
// OpenGL on a Windows host.
type HostGPU struct {
	Name         string
	VendorID     uint32
	DedicatedMiB uint64
}

// ProbeHostGPU finds a Direct3D 12 adapter; there is none off Windows.
func ProbeHostGPU() (HostGPU, error) {
	return HostGPU{}, errors.New("the GPU display needs a Windows host")
}

func gpuFingerprint(HostGPU) string { return "" }

func hostHasVulkan() bool { return false }
