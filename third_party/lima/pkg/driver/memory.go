// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package driver

import "context"

// PreallocateMemory has QEMU take all guest memory from the host at start
// instead of as the guest first uses it. The embedding application sets it
// before the VM starts.
var PreallocateMemory bool

// ReserveMemory, when set, keeps the memory of a VM started with
// PreallocateMemory in the host's RAM: pid is QEMU, bytes its guest memory.
// An error stops the VM.
var ReserveMemory func(pid int, bytes uint64) error

// SpillDiskSize, when set, gives a Linux VM a swap disk for each start, of
// the size it returns for the instance and its guest memory (0 for none).
// The guest swaps to it only once its compressed memory is full, like the
// Windows page file; the file is made empty at each start and removed when
// QEMU exits, so it never keeps the computer's disk space.
var SpillDiskSize func(instanceDir string, guestMemory uint64) uint64

// MemoryBalloon adjusts guest memory within the configured boot capacity.
// Acceptance is asynchronous; callers must observe the guest before reclaiming more.
type MemoryBalloon interface {
	SetMemoryTarget(context.Context, uint64) error
}
