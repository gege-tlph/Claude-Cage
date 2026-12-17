// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package cpuchoice

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// A guest given the host's processor is shown another name of the same
// processor design (names.csv): the instruction set, family, model and
// stepping stay the host's, only the brand string differs. Names seen with
// the host's stepping come first when there are at least
// preferredSteppingNames of them. Each
// environment keeps its name across starts; it gets a new one when its
// guest identity changes (device reset, clone), when it moves to a host with
// another processor design, or when its processor count outgrows the
// name's. With no other name of the design that fits, the host's own name
// stays.
const (
	cpuNameFile            = "cage-cpu-name.json"
	preferredSteppingNames = 3
)

type nameRecord struct {
	Name string `json:"name"`
	// Die is the host processor design the name was picked for.
	Die string `json:"die"`
	// Identity is the guest identity UUID the name belongs to.
	Identity string `json:"identity"`
}

// GuestName returns the processor name for the guest of the instance in
// instanceDir with the given guest identity UUID ("" for an instance
// without one) and processor count, or "" to keep the host's name.
func GuestName(instanceDir, identity string, cpus int) string {
	host, ok := HostProcessor()
	if !ok {
		return ""
	}
	table, err := loadNames()
	if err != nil {
		return ""
	}
	return guestName(instanceDir, identity, cpus, host, table)
}

func guestName(instanceDir, identity string, cpus int, host Processor, table map[string][]processorName) string {
	if instanceDir == "" {
		return ""
	}
	die := host.die()
	var fitting, sameStepping []string
	for _, candidate := range table[die] {
		if candidate.threads >= cpus && strings.TrimSpace(candidate.name) != strings.TrimSpace(host.Name) {
			fitting = append(fitting, candidate.name)
			if slices.Contains(candidate.steppings, host.Stepping) {
				sameStepping = append(sameStepping, candidate.name)
			}
		}
	}
	if len(fitting) == 0 {
		return ""
	}
	path := filepath.Join(instanceDir, cpuNameFile)
	previous, recorded := readNameRecord(path)
	if recorded && previous.Die == die && previous.Identity == identity && slices.Contains(fitting, previous.Name) {
		return previous.Name
	}
	candidates := fitting
	if len(sameStepping) >= preferredSteppingNames {
		candidates = sameStepping
	}
	if recorded && len(candidates) > 1 {
		// A new identity gets a name other than the one it replaces.
		candidates = slices.DeleteFunc(slices.Clone(candidates), func(name string) bool { return name == previous.Name })
	}
	// Derived rather than drawn, so a record that cannot be written still
	// gives the same name at every start.
	sum := sha256.Sum256([]byte(identity + "\x00" + filepath.Base(instanceDir) + "\x00" + die))
	name := candidates[binary.BigEndian.Uint64(sum[:8])%uint64(len(candidates))]
	_ = writeNameRecord(path, nameRecord{Name: name, Die: die, Identity: identity})
	return name
}

func readNameRecord(path string) (nameRecord, bool) {
	var record nameRecord
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &record) != nil || record.Name == "" {
		return nameRecord{}, false
	}
	return record, true
}

func writeNameRecord(path string, record nameRecord) error {
	data, err := json.Marshal(record)
	if err != nil {
		return err
	}
	temporary := path + ".tmp"
	if err := os.WriteFile(temporary, data, 0o600); err != nil {
		return err
	}
	return os.Rename(temporary, path)
}
