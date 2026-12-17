// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package cpuchoice

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestEmbeddedNamesParse(t *testing.T) {
	table, err := loadNames()
	if err != nil {
		t.Fatal(err)
	}
	if len(table) < 10 {
		t.Fatalf("only %d processor designs in names.csv", len(table))
	}
	for die, names := range table {
		for _, n := range names {
			if !validName(n.name) || n.threads < 1 {
				t.Errorf("%s: invalid row %+v", die, n)
			}
		}
	}
	zen4 := table[Processor{Vendor: "AuthenticAMD", Family: 25, Model: 97}.die()]
	if len(zen4) < 2 {
		t.Fatalf("Raphael names: %+v", zen4)
	}
}

func TestDisplayFamilyModel(t *testing.T) {
	for _, c := range []struct {
		signature     uint32
		family, model int
	}{
		{0x00A60F12, 25, 97},   // AMD Raphael
		{0x00A20F12, 25, 33},   // AMD Vermeer
		{0x00800F82, 23, 8},    // AMD Pinnacle Ridge
		{0x000906EA, 6, 0x9E},  // Intel Coffee Lake
		{0x000B0671, 6, 0xB7},  // Intel Raptor Lake
		{0x00000F29, 15, 2},    // Intel Northwood
		{0x00100F42, 0x10, 4},  // AMD K10
		{0x00B40F40, 0x1A, 68}, // AMD Granite Ridge
	} {
		if family, model := displayFamilyModel(c.signature); family != c.family || model != c.model {
			t.Errorf("%#x: family %d model %d, want %d %d", c.signature, family, model, c.family, c.model)
		}
	}
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"AMD Ryzen 9 7950X 16-Core Processor            ": true,
		"       Intel(R) Core(TM) i7 CPU 920 @ 2.67GHz":   true,
		"   ":                     false,
		"AMD Eng Sample, ZD3020":  false,
		"model=x":                 false,
		strings.Repeat("x", 49):   false,
		"Intel\x00Core":           false,
		"Intel(R) Core(TM)\u2122": false,
	} {
		if got := validName(name); got != want {
			t.Errorf("validName(%q) = %v, want %v", name, got, want)
		}
	}
}

var testHost = Processor{Vendor: "AuthenticAMD", Family: 25, Model: 97, Stepping: 2, Name: "AMD Ryzen 9 7945HX with Radeon Graphics"}

func named(threads int, name string, steppings ...int) processorName {
	return processorName{threads: threads, steppings: steppings, name: name}
}

func testTable() map[string][]processorName {
	return map[string][]processorName{
		testHost.die(): {
			named(8, "AMD EPYC 4124P 4-Core Processor                ", 2),
			named(16, "AMD Ryzen 7 7700X 8-Core Processor             ", 2),
			named(24, "AMD Ryzen 9 7900X 12-Core Processor            ", 2),
			named(32, "AMD Ryzen 9 7945HX with Radeon Graphics        ", 2),
			named(32, "AMD Ryzen 9 7950X 16-Core Processor            ", 2),
			named(32, "AMD Ryzen 9 7950X3D 16-Core Processor          ", 2),
		},
		Processor{Vendor: "GenuineIntel", Family: 6, Model: 0xB7}.die(): {
			named(20, "13th Gen Intel(R) Core(TM) i5-13600K", 1),
			named(32, "13th Gen Intel(R) Core(TM) i9-13900K", 1),
		},
	}
}

func TestGuestNamePrefersTheHostsStepping(t *testing.T) {
	kabyLake := Processor{Vendor: "GenuineIntel", Family: 6, Model: 0x8E, Stepping: 9, Name: "Intel(R) Core(TM) i7-7500U CPU @ 2.70GHz"}
	table := map[string][]processorName{kabyLake.die(): {
		named(4, "Intel(R) Core(TM) i3-7100U CPU @ 2.40GHz", 9),
		named(4, "Intel(R) Core(TM) i5-7200U CPU @ 2.50GHz", 9),
		named(4, "Intel(R) Core(TM) i7-7600U CPU @ 2.80GHz", 9),
		named(8, "Intel(R) Core(TM) i5-8250U CPU @ 1.60GHz", 10),
		named(8, "Intel(R) Core(TM) i7-8550U CPU @ 1.80GHz", 10),
		named(8, "Intel(R) Core(TM) i5-10210U CPU @ 1.60GHz", 12),
	}}
	for i := range 30 {
		name := guestName(t.TempDir(), fmt.Sprint("id-", i), 4, kabyLake, table)
		if !strings.Contains(name, "-7") {
			t.Fatalf("a stepping 9 host with three stepping 9 names got %q", name)
		}
	}
	// Fewer than three names of the host's stepping fit: the whole design is used.
	coffee := kabyLake
	coffee.Stepping, coffee.Name = 12, "Intel(R) Core(TM) i7-10510U CPU @ 1.80GHz"
	seen := map[string]bool{}
	for i := range 40 {
		seen[guestName(t.TempDir(), fmt.Sprint("id-", i), 8, coffee, table)] = true
	}
	if len(seen) < 3 {
		t.Fatalf("a stepping 12 host with one stepping 12 name drew only %v", seen)
	}
}

func TestGuestNameKeepsTheEnvironmentsName(t *testing.T) {
	dir := t.TempDir()
	first := guestName(dir, "id-1", 16, testHost, testTable())
	if first == "" {
		t.Fatal("no name for a host with siblings")
	}
	if strings.TrimSpace(first) == testHost.Name {
		t.Fatal("the guest was given the host's own name")
	}
	for range 5 {
		if again := guestName(dir, "id-1", 16, testHost, testTable()); again != first {
			t.Fatalf("name changed between starts: %q then %q", first, again)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, cpuNameFile)); err != nil {
		t.Fatal(err)
	}
}

func TestGuestNameFitsTheProcessorCount(t *testing.T) {
	for _, cpus := range []int{1, 9, 17, 25, 32} {
		name := guestName(t.TempDir(), "id", cpus, testHost, testTable())
		for _, n := range testTable()[testHost.die()] {
			if n.name == name && n.threads < cpus {
				t.Errorf("%d processors got %q with %d threads", cpus, name, n.threads)
			}
		}
	}
	if name := guestName(t.TempDir(), "id", 33, testHost, testTable()); name != "" {
		t.Errorf("33 processors got %q; no name of the design has that many threads", name)
	}
	// A larger count than the recorded name's threads picks again.
	dir := t.TempDir()
	small := "AMD Ryzen 7 7700X 8-Core Processor             "
	if err := writeNameRecord(filepath.Join(dir, cpuNameFile), nameRecord{Name: small, Die: testHost.die(), Identity: "id"}); err != nil {
		t.Fatal(err)
	}
	if kept := guestName(dir, "id", 16, testHost, testTable()); kept != small {
		t.Fatalf("16 processors replaced the recorded 16-thread name with %q", kept)
	}
	if larger := guestName(dir, "id", 24, testHost, testTable()); larger == small || larger == "" {
		t.Fatalf("24 processors got %q", larger)
	}
}

func TestGuestNameChangesWithTheIdentity(t *testing.T) {
	dir := t.TempDir()
	name := guestName(dir, "id-0", 16, testHost, testTable())
	for i := 1; i < 20; i++ {
		next := guestName(dir, "id-"+string(rune('0'+i)), 16, testHost, testTable())
		if next == name {
			t.Fatalf("identity %d kept the name %q of the identity it replaced", i, name)
		}
		name = next
	}
}

func TestGuestNameFollowsTheHostsDesign(t *testing.T) {
	dir := t.TempDir()
	amd := guestName(dir, "id", 16, testHost, testTable())
	intel := guestName(dir, "id", 16, Processor{Vendor: "GenuineIntel", Family: 6, Model: 0xB7, Stepping: 1, Name: "Intel(R) Core(TM) i7-14700K"}, testTable())
	if !strings.Contains(intel, "Intel") {
		t.Fatalf("moved to an Intel host, got %q (was %q)", intel, amd)
	}
	if name := guestName(dir, "id", 4, Processor{Vendor: "GenuineIntel", Family: 6, Model: 0x8E, Name: "x"}, testTable()); name != "" {
		t.Fatalf("a design missing from the table got %q", name)
	}
}

func TestGuestNameWithoutAWritableRecordStaysTheSame(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	first := guestName(dir, "id", 16, testHost, testTable())
	if first == "" || guestName(dir, "id", 16, testHost, testTable()) != first {
		t.Fatalf("names differ without a record: %q", first)
	}
	if guestName("", "id", 16, testHost, testTable()) != "" {
		t.Fatal("a name without an instance directory")
	}
}

func TestGuestNameIdentitylessInstancesDiffer(t *testing.T) {
	root := t.TempDir()
	seen := map[string]bool{}
	for _, instance := range []string{"default", "work", "profile-a0e290ab", "lab", "x1", "x2", "x3", "x4"} {
		dir := filepath.Join(root, instance)
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		seen[guestName(dir, "", 16, testHost, testTable())] = true
	}
	if len(seen) < 2 {
		t.Fatalf("every instance without an identity got the same name: %v", seen)
	}
}

func TestHostProcessor(t *testing.T) {
	host, ok := HostProcessor()
	if runtime.GOARCH != "amd64" {
		if ok {
			t.Fatal("a processor reported on a host other than amd64")
		}
		return
	}
	if !ok || host.Vendor == "" || host.Family == 0 {
		t.Fatalf("host processor %+v, %v", host, ok)
	}
	t.Logf("host: %q %d/%d %q", host.Vendor, host.Family, host.Model, host.Name)
}
