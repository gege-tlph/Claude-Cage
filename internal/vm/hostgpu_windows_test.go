//go:build windows

package vm

import "testing"

// Hosts without a Direct3D 12 hardware adapter (CI runners) report an error
// that names the adapters they skipped; both outcomes are valid here.
func TestProbeHostGPU(t *testing.T) {
	gpu, err := ProbeHostGPU()
	if err != nil {
		t.Logf("no GPU: %v", err)
		return
	}
	if gpu.Name == "" {
		t.Fatal("adapter without a name")
	}
	t.Logf("GPU %q vendor 0x%04x %d MiB", gpu.Name, gpu.VendorID, gpu.DedicatedMiB)
}
