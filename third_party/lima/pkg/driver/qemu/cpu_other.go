// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

//go:build !windows || !amd64

package qemu

import "github.com/coreos/go-semver/semver"

// Only the Windows amd64 driver defaults to qemu64.
func whpxQEMU64() string { return "qemu64" }

// Only the Windows amd64 driver records a CPU fallback.
func whpxFingerprint(*semver.Version) string { return "" }
