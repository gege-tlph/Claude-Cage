// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

// Package cpuchoice records which processor a QEMU start under WHPX gave
// its guest, and the hosts where the host's processor failed.
package cpuchoice

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// Under WHPX the guest gets the host's processor ("host": AVX, AVX2 and
// AVX-512 included) unless a start with it failed on this host as it is
// now. That host is named by a fingerprint (QEMU's version, the processor
// features WHPX offers and the Windows build): a fallback recorded under
// another fingerprint is dropped, so a newer QEMU, a Windows update or
// another machine tries the host's processor again.
//
// Each start leaves the processor it chose in cpuAttemptFile. A caller
// whose start failed with "host" calls UseCompatibleCPU and starts again;
// when that start fails as well the processor was not the cause, and
// ForgetCompatibleCPU takes the fallback back.
const (
	cpuAttemptFile  = "cage-cpu-attempt.json"
	cpuFallbackFile = "cage-cpu-fallback.json"
)

type cpuRecord struct {
	CPU         string `json:"cpu"`
	Fingerprint string `json:"fingerprint"`
}

func readCPURecord(path string) (cpuRecord, bool) {
	var record cpuRecord
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &record) != nil || record.Fingerprint == "" {
		return cpuRecord{}, false
	}
	return record, true
}

func writeCPURecord(path string, record cpuRecord) error {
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

// Choose picks the processor of a start under fingerprint: preferred
// ("host") unless the fallback recorded for this fingerprint says
// compatible. The choice is recorded for HostCPUAttempted.
func Choose(instanceDir, fingerprint, preferred, compatible string) string {
	if instanceDir == "" || fingerprint == "" {
		return preferred
	}
	choice := preferred
	if fallback, ok := readCPURecord(filepath.Join(instanceDir, cpuFallbackFile)); ok {
		if fallback.Fingerprint == fingerprint {
			choice = compatible
		} else {
			_ = os.Remove(filepath.Join(instanceDir, cpuFallbackFile))
		}
	}
	_ = writeCPURecord(filepath.Join(instanceDir, cpuAttemptFile), cpuRecord{CPU: choice, Fingerprint: fingerprint})
	return choice
}

// HostCPUAttempted reports whether a start of the instance in instanceDir
// since the given time gave the guest the host's processor.
func HostCPUAttempted(instanceDir string, since time.Time) bool {
	path := filepath.Join(instanceDir, cpuAttemptFile)
	info, err := os.Stat(path)
	if err != nil || info.ModTime().Before(since) {
		return false
	}
	attempt, ok := readCPURecord(path)
	return ok && attempt.CPU == "host"
}

// Chosen reports whether a start since the given time has chosen its
// processor yet.
func Chosen(instanceDir string, since time.Time) bool {
	info, err := os.Stat(filepath.Join(instanceDir, cpuAttemptFile))
	return err == nil && !info.ModTime().Before(since)
}

// UseCompatibleCPU records that the host's processor failed here: starts
// under the same fingerprint use the compatible model.
func UseCompatibleCPU(instanceDir string) error {
	attempt, ok := readCPURecord(filepath.Join(instanceDir, cpuAttemptFile))
	if !ok || attempt.CPU != "host" {
		return errors.New("the last start did not use the host processor")
	}
	return writeCPURecord(filepath.Join(instanceDir, cpuFallbackFile), cpuRecord{CPU: "compatible", Fingerprint: attempt.Fingerprint})
}

// ForgetCompatibleCPU drops the fallback: the next start tries the host's
// processor again.
func ForgetCompatibleCPU(instanceDir string) error {
	if err := os.Remove(filepath.Join(instanceDir, cpuFallbackFile)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
