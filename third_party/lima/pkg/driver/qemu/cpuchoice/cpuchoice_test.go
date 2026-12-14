// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package cpuchoice

import (
	"testing"
	"time"
)

func TestHostFirstThenFallbackUntilTheHostChanges(t *testing.T) {
	dir := t.TempDir()
	since := time.Now().Add(-time.Second)
	if got := Choose(dir, "a", "host", "qemu64"); got != "host" {
		t.Fatalf("first start: %q", got)
	}
	if !HostCPUAttempted(dir, since) || !Chosen(dir, since) {
		t.Fatal("the host processor's start is not recorded")
	}
	if HostCPUAttempted(dir, time.Now().Add(time.Hour)) {
		t.Fatal("an earlier start's choice counts for a later one")
	}
	if err := UseCompatibleCPU(dir); err != nil {
		t.Fatal(err)
	}
	if got := Choose(dir, "a", "host", "qemu64"); got != "qemu64" {
		t.Fatalf("after a failure on this host: %q", got)
	}
	if HostCPUAttempted(dir, since) {
		t.Fatal("a compatible start counts as the host processor's")
	}
	if UseCompatibleCPU(dir) == nil {
		t.Fatal("a fallback recorded for a start without the host processor")
	}
	// Another QEMU, Windows build or WHPX feature set tries the host again.
	if got := Choose(dir, "b", "host", "qemu64"); got != "host" {
		t.Fatalf("after the host changed: %q", got)
	}
	if got := Choose(dir, "a", "host", "qemu64"); got != "host" {
		t.Fatalf("the dropped fallback came back: %q", got)
	}
	_ = UseCompatibleCPU(dir)
	if err := ForgetCompatibleCPU(dir); err != nil {
		t.Fatal(err)
	}
	if got := Choose(dir, "a", "host", "qemu64"); got != "host" {
		t.Fatalf("after the fallback was taken back: %q", got)
	}
	// Without a fingerprint (no WHPX to ask) nothing is recorded.
	other := t.TempDir()
	if got := Choose(other, "", "host", "qemu64"); got != "host" || Chosen(other, since) {
		t.Fatalf("without a fingerprint: %q", got)
	}
}
