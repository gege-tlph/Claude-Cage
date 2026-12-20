// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package qemu

func appendQ35Machine(args []string, accel string) []string {
	machine := "q35,accel=" + accel
	if accel == "whpx" {
		// QEMU 11 can fail to enable nested virtualization on WHPX even
		// when Windows reports it as supported (HRESULT 80370302). Use
		// QEMU's interrupt controller emulation for the Cage Linux guest.
		machine += ",kernel-irqchip=off"
	}
	args = appendArgsIfNoConflict(args, "-machine", machine)
	if accel == "whpx" {
		// A guest reset ends WHPX's virtual CPUs with an unrecoverable
		// exception (exit 4) and QEMU pauses the guest for good. QEMU exits
		// in its place, and the SHUTDOWN event names the reset
		// (vmend_watch.go), so the guest's reboot can be a stop and a start.
		args = appendArgsIfNoConflict(args, "-action", "reboot=shutdown")
	}
	return args
}
