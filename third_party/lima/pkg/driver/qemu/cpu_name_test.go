// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"strings"
	"testing"

	"github.com/lima-vm/lima/v2/pkg/driver/qemu/cpuchoice"
	"github.com/lima-vm/lima/v2/pkg/guestidentity"
	"github.com/lima-vm/lima/v2/pkg/limatype"
)

func TestGuestCPUNameOption(t *testing.T) {
	cpus := 4
	y := &limatype.LimaYAML{CPUs: &cpus, GuestIdentity: &guestidentity.Identity{UUID: "6d0b8f3e-2f4a-4c1b-9e7d-0a1b2c3d4e5f"}}
	dir := t.TempDir()
	option := guestCPUName(dir, y)
	host, ok := cpuchoice.HostProcessor()
	t.Logf("host %+v: option %q", host, option)
	if option == "" {
		return // no other name of this host's processor design fits
	}
	if !ok || !strings.HasPrefix(option, ",model-id=") {
		t.Fatalf("option %q", option)
	}
	name := strings.TrimPrefix(option, ",model-id=")
	if strings.TrimSpace(name) == strings.TrimSpace(host.Name) {
		t.Fatalf("option %q for host %q", option, host.Name)
	}
	if again := guestCPUName(dir, y); again != option {
		t.Fatalf("second start got %q, first %q", again, option)
	}
	y.GuestIdentity = nil
	if bare := guestCPUName(t.TempDir(), y); bare == "" {
		t.Fatal("an instance without a guest identity kept the host's name")
	}
}
