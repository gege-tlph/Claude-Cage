//go:build !windows

package vm

import "errors"

// ProbeHostGPU finds a Direct3D 12 adapter; there is none off Windows.
func ProbeHostGPU() (HostGPU, error) {
	return HostGPU{}, errors.New("the GPU display needs a Windows host")
}

func gpuFingerprint(HostGPU) string { return "" }
