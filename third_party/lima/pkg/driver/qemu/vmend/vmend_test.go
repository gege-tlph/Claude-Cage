// SPDX-FileCopyrightText: Copyright The Lima Authors
// SPDX-License-Identifier: Apache-2.0

package vmend

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRecordRoundTrip(t *testing.T) {
	dir := t.TempDir()
	if _, ok := Read(dir); ok {
		t.Fatal("a record without a file")
	}
	want := Record{Time: time.Date(2026, 12, 21, 4, 8, 32, 0, time.UTC), Code: 0xC0000409, Reason: GuestReset}
	if err := Write(dir, want); err != nil {
		t.Fatal(err)
	}
	got, ok := Read(dir)
	if !ok || !got.Time.Equal(want.Time) || got.Code != want.Code || got.Reason != want.Reason {
		t.Fatalf("Read = %+v, %t; want %+v", got, ok, want)
	}
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := Remove(dir); err != nil {
		t.Fatalf("second Remove: %v", err)
	}
	if _, ok := Read(dir); ok {
		t.Fatal("a record after Remove")
	}
}

func TestReadRejectsBrokenRecords(t *testing.T) {
	dir := t.TempDir()
	for _, content := range []string{"", "{", `{"code":1}`, `{"time":"0001-01-01T00:00:00Z"}`} {
		if err := os.WriteFile(filepath.Join(dir, File), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if r, ok := Read(dir); ok {
			t.Fatalf("Read(%q) = %+v", content, r)
		}
	}
}
