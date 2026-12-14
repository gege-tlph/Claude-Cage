// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"unsafe"

	"github.com/sirupsen/logrus"
	"golang.org/x/sys/windows"
)

func whpxQEMU64() string {
	// Query the processor features available to Windows Hypervisor Platform
	// guests. A nested hypervisor may expose a subset of the host's CPUID.
	query := windows.NewLazySystemDLL("WinHvPlatform.dll").NewProc("WHvGetCapability")
	if err := query.Find(); err != nil {
		logrus.WithError(err).Warn("Cannot query WHPX processor features; using qemu64 defaults")
		return "qemu64"
	}
	const (
		processorFeatures      = 0x1001 // WHvCapabilityCodeProcessorFeatures
		processorXsaveFeatures = 0x1003 // WHvCapabilityCodeProcessorXsaveFeatures
	)
	capability := func(code uintptr) (uint64, bool) {
		var bits uint64
		var written uint32
		status, _, _ := query.Call(code, uintptr(unsafe.Pointer(&bits)),
			unsafe.Sizeof(bits), uintptr(unsafe.Pointer(&written)))
		if int32(status) < 0 || uintptr(written) != unsafe.Sizeof(bits) {
			logrus.Warnf("Cannot query WHPX capability %#x (HRESULT %#x, %d bytes)", code, uint32(status), written)
			return 0, false
		}
		return bits, true
	}
	bits, ok := capability(processorFeatures)
	if !ok {
		return "qemu64"
	}
	// Without the XSAVE features the model keeps to SSE.
	xsave, _ := capability(processorXsaveFeatures)
	return whpxQEMU64Model(bits, xsave)
}

// Bit positions are from the Windows SDK's WHV_X64_PROCESSOR_FEATURES
// (bits) and WHV_X64_PROCESSOR_XSAVE_FEATURES (xsave). The AVX family needs
// XSAVE: it is offered whole (XSAVE, AVX, then AVX2, FMA and F16C on top)
// or not at all, so software rendering (llvmpipe, SwiftShader) and other
// vectorised code get their AVX2 paths. BMI1, BMI2, LZCNT and MOVBE
// complete x86-64-v3 for libraries that select it.
func whpxQEMU64Model(bits, xsave uint64) string {
	model := "qemu64"
	for _, feature := range []struct {
		mask uint64
		flag string
	}{
		{1 << 2, "+ssse3"},
		{1 << 3, "+sse4.1"},
		{1 << 4, "+sse4.2"},
		{1 << 7, "+popcnt"},
		{1 << 16, "+aes"},
		{1 << 17, "+pclmulqdq"},
	} {
		if bits&feature.mask != 0 {
			model += "," + feature.flag
		}
	}
	const xsaveSupport, avxSupport, avx2Support, fmaSupport = 1 << 0, 1 << 2, 1 << 3, 1 << 4
	if xsave&(xsaveSupport|avxSupport) == xsaveSupport|avxSupport {
		model += ",+xsave,+avx"
		for _, feature := range []struct {
			present bool
			flag    string
		}{
			{xsave&avx2Support != 0, "+avx2"},
			{xsave&fmaSupport != 0, "+fma"},
			{bits&(1<<20) != 0, "+f16c"},
		} {
			if feature.present {
				model += "," + feature.flag
			}
		}
	}
	for _, feature := range []struct {
		mask uint64
		flag string
	}{
		{1 << 25, "+bmi1"},
		{1 << 26, "+bmi2"},
		{1 << 10, "+abm"}, // LZCNT
		{1 << 29, "+movbe"},
	} {
		if bits&feature.mask != 0 {
			model += "," + feature.flag
		}
	}
	return model
}
