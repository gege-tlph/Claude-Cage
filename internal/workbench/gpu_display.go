package workbench

import (
	"context"
	"sync"

	"github.com/Lee-xeo/Claude-Cage/internal/cage"

	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

// gpuDisplayHost is vm.GPUDisplayHost, probed once: the adapter and the
// files beside QEMU stay as they are while this workbench runs.
var gpuDisplayHost = sync.OnceValue(vm.GPUDisplayHost)

// installGPUDisplay installs the GPU display's parts in the running
// environment: packages, the kernel with its driver and the boot entry
// (cage.GPUDisplayInstallScript).
func (s *Server) installGPUDisplay(ctx context.Context) error {
	s.mu.Lock()
	tls12Compat := s.preferences.InstallTLS12Compat
	s.mu.Unlock()
	script := cage.InstallTLS12Prelude(tls12Compat) + cage.GPUDisplayInstallScript()
	if s.gpuDisplayInstall != nil {
		return s.gpuDisplayInstall(ctx, script)
	}
	stopMonitor := s.keepNetworkAliveDuringInstall(ctx)
	defer stopMonitor()
	e := s.jobs.execution()
	return RunMaintenanceScript(ctx, s.configPath, script, e, e)
}
