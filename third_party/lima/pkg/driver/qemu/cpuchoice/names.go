// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package cpuchoice

import (
	_ "embed"
	"encoding/csv"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
)

// names.csv lists names real processors reported (CPUID brand strings,
// lscpu and SMBIOS copies of them), by vendor, display family and display
// model, with the steppings each name was seen with and its logical
// processor count (scripts/gen-cpu-names.py).
//
//go:embed names.csv
var namesCSV string

// Processor is a processor as CPUID reports it.
type Processor struct {
	Vendor                  string
	Family, Model, Stepping int
	// Name is the brand string, padding kept.
	Name string
}

// die names a processor design: the processors sharing it report the same
// vendor, family and model and differ in name, core count and clocks.
func (p Processor) die() string { return fmt.Sprintf("%s %d %d", p.Vendor, p.Family, p.Model) }

type processorName struct {
	threads   int
	steppings []int
	name      string
}

var (
	namesOnce  sync.Once
	namesByDie map[string][]processorName
	namesErr   error
)

func loadNames() (map[string][]processorName, error) {
	namesOnce.Do(func() { namesByDie, namesErr = parseNames(namesCSV) })
	return namesByDie, namesErr
}

func parseNames(text string) (map[string][]processorName, error) {
	reader := csv.NewReader(strings.NewReader(text))
	reader.Comment = '#'
	records, err := reader.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(records) == 0 || strings.Join(records[0], ",") != "vendor,family,model,steppings,threads,name,source" {
		return nil, errors.New("processor name table: unexpected header")
	}
	table := map[string][]processorName{}
	for _, record := range records[1:] {
		family, err1 := strconv.Atoi(record[1])
		model, err2 := strconv.Atoi(record[2])
		threads, err3 := strconv.Atoi(record[4])
		name := record[5]
		var steppings []int
		var err4 error
		for _, text := range strings.Split(record[3], ";") {
			if text == "" {
				continue
			}
			stepping, err := strconv.Atoi(text)
			steppings = append(steppings, stepping)
			err4 = errors.Join(err4, err)
		}
		if err := errors.Join(err1, err2, err3, err4); err != nil {
			return nil, fmt.Errorf("processor name table: %w", err)
		}
		if threads < 1 || !validName(name) {
			return nil, fmt.Errorf("processor name table: invalid row %q", record)
		}
		die := Processor{Vendor: record[0], Family: family, Model: model}.die()
		table[die] = append(table[die], processorName{threads: threads, steppings: steppings, name: name})
	}
	return table, nil
}

// validName accepts what QEMU's model-id takes as one option value: at most
// 48 printable ASCII bytes, no comma or "=".
func validName(name string) bool {
	if strings.TrimSpace(name) == "" || len(name) > 48 || strings.ContainsAny(name, ",=") {
		return false
	}
	for i := range len(name) {
		if name[i] < 0x20 || name[i] > 0x7e {
			return false
		}
	}
	return true
}

// displayFamilyModel decodes the family and model of a CPUID leaf 1
// signature; the stepping is its low four bits.
func displayFamilyModel(signature uint32) (family, model int) {
	base := int(signature >> 8 & 0xf)
	family = base
	if base == 0xf {
		family += int(signature >> 20 & 0xff)
	}
	model = int(signature >> 4 & 0xf)
	if base == 6 || base == 0xf {
		model |= int(signature>>16&0xf) << 4
	}
	return family, model
}

func trimNUL(b []byte) string { return strings.TrimRight(string(b), "\x00") }
