// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

// Package vmend keeps how the QEMU of an instance last ended when nothing
// asked it to: the exit code and the reason of QEMU's last SHUTDOWN event.
// A stop through the driver leaves no record; a start removes the old one.
package vmend

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"
)

// File is the record's name in the instance directory.
const File = "cage-vm-end.json"

// Reasons of QEMU's SHUTDOWN event (qapi/run-state.json ShutdownCause).
const (
	GuestReset    = "guest-reset"
	GuestShutdown = "guest-shutdown"
	GuestPanic    = "guest-panic"
)

// Record is one end of QEMU.
type Record struct {
	Time time.Time `json:"time"`
	// Code is QEMU's exit code; on Windows an exception's NTSTATUS, as
	// an unsigned number. -1 when it was ended by a signal.
	Code int64 `json:"code"`
	// Reason is the reason of the last SHUTDOWN event, "" without one.
	Reason string `json:"reason,omitempty"`
}

// Write keeps r for the instance in dir.
func Write(dir string, r Record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, File+".tmp")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, File))
}

// Read returns the record of the instance in dir, false without a valid one.
func Read(dir string) (Record, bool) {
	var r Record
	data, err := os.ReadFile(filepath.Join(dir, File))
	if err != nil || json.Unmarshal(data, &r) != nil || r.Time.IsZero() {
		return Record{}, false
	}
	return r, true
}

// Remove forgets the record of the instance in dir.
func Remove(dir string) error {
	if err := os.Remove(filepath.Join(dir, File)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return nil
}
