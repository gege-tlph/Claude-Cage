// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package cpuchoice

import "encoding/binary"

func cpuid(leaf, subleaf uint32) (eax, ebx, ecx, edx uint32)

// HostProcessor reports the processor this process runs on, as CPUID
// gives it: the processor a guest given the host's processor sees.
func HostProcessor() (Processor, bool) {
	maxLeaf, b, c, d := cpuid(0, 0)
	if maxLeaf < 1 {
		return Processor{}, false
	}
	vendor := make([]byte, 0, 12)
	for _, r := range []uint32{b, d, c} {
		vendor = binary.LittleEndian.AppendUint32(vendor, r)
	}
	signature, _, _, _ := cpuid(1, 0)
	family, model := displayFamilyModel(signature)
	if maxExtended, _, _, _ := cpuid(0x80000000, 0); maxExtended < 0x80000004 {
		return Processor{Vendor: string(vendor), Family: family, Model: model, Stepping: int(signature & 0xf)}, true
	}
	brand := make([]byte, 0, 48)
	for leaf := uint32(0x80000002); leaf <= 0x80000004; leaf++ {
		a, b, c, d := cpuid(leaf, 0)
		for _, r := range []uint32{a, b, c, d} {
			brand = binary.LittleEndian.AppendUint32(brand, r)
		}
	}
	return Processor{Vendor: string(vendor), Family: family, Model: model, Stepping: int(signature & 0xf), Name: trimNUL(brand)}, true
}
