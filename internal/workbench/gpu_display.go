package workbench

import (
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

// gpuDisplayHost is vm.GPUDisplayHost, probed once: the adapter and the
// files beside QEMU stay as they are while this workbench runs.
var gpuDisplayHost = sync.OnceValue(vm.GPUDisplayHost)
