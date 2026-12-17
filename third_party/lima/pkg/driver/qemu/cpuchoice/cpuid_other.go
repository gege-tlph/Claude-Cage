// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !amd64

package cpuchoice

// HostProcessor reports false: processor names are only picked for x86-64 hosts.
func HostProcessor() (Processor, bool) { return Processor{}, false }
