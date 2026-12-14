// SPDX-License-Identifier: Apache-2.0
package qemu

import (
	"runtime"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/gpuchoice"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

// Accelerated variants expose real VirGL rendering, not a renamed 2D device.
func graphicsDevice(arch string, windows, accelerated bool) string {
	if arch == "x86_64" || arch == "riscv64" {
		if accelerated {
			return "virtio-vga-gl"
		}
		return "virtio-vga"
	}
	if windows {
		return "ramfb"
	}
	if accelerated {
		return "virtio-gpu-gl-pci"
	}
	return "virtio-gpu"
}

// gpuRequest is the GPU display requested for a start (gpuchoice): only for
// an x86_64 Linux guest on a Windows host that has no other display.
func gpuRequest(instanceDir string, y *limatype.LimaYAML) (gpuchoice.Request, bool) {
	if runtime.GOOS != "windows" || instanceDir == "" || *y.Arch != limatype.X8664 || *y.OS != limatype.LINUX || *y.Video.Display != "none" {
		return gpuchoice.Request{}, false
	}
	return gpuchoice.Get(instanceDir)
}
