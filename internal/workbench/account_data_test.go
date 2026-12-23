package workbench

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"testing"
	"time"
)

const (
	keptArchiveForTest      = "0123456789abcdef"
	containerArchiveForTest = "fedcba9876543210"
)

// linkFolderForTest makes link a folder link to target: a junction on
// Windows, where symbolic links need a privilege.
func linkFolderForTest(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd.exe", "/d", "/v:off", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v\n%s", err, out)
		}
		return
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func writeFileForTest(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// sessionRecordForTest records a session as a terminal does, with its text.
func sessionRecordForTest(t *testing.T, s *Server, workspace, id string) *mobileRecord {
	t.Helper()
	if _, err := s.mobileCLI.create(s.profile, workspace, id); err != nil {
		t.Fatal(err)
	}
	s.mobileCLI.mu.Lock()
	defer s.mobileCLI.mu.Unlock()
	record, err := s.mobileCLI.record(s.profile, id)
	if err != nil {
		t.Fatal(err)
	}
	record.Terminal = true
	record.Turns = []mobileTurn{{ID: "t", Prompt: "prompt", Text: "reply", Status: "completed"}}
	if err = writePrivate(mobileRecordPath(s.profile, id), record); err != nil {
		t.Fatal(err)
	}
	return record
}

func deleteAllForTest(t *testing.T, s *Server) error {
	t.Helper()
	s.accountWipeGuest = func(context.Context) error { return nil }
	if err := s.deleteAccount(context.Background(), accountWipeAll); err != nil {
		t.Fatal(err)
	}
	return s.removeAccountData()
}

// Deleting the account with all data takes the session records and the old
// environments a device reset or a move off Ubuntu kept, on disk and in
// memory. Downloaded system images stay, and a link is not followed.
func TestDeleteAllRemovesSessionsAndOldEnvironments(t *testing.T) {
	s, _ := accountResetServer(t)
	engine := &fakeArchivedContainers{present: map[string]bool{containerArchiveForTest: true}}
	s.deviceReset.archivedContainers = func() (archivedContainers, error) { return engine, nil }
	workspace := t.TempDir()
	granted := map[string]bool{workspace: true}
	saved, unsaved := "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	sessionRecordForTest(t, s, workspace, saved)
	record := sessionRecordForTest(t, s, workspace, unsaved)
	if list, err := s.mobileCLI.summaries(s.profile, granted, false); err != nil || len(list) != 2 {
		t.Fatalf("sessions before: %+v %v", list, err)
	}
	// A finished turn whose result could not be saved is kept in memory and
	// written at the next read.
	s.mobileCLI.active = map[string]*mobileRun{unsaved: {record: record}}
	s.conversationViews = map[string]conversationView{saved: {}}

	writeStagingArchive(t, s, deviceResetArchive{ID: keptArchiveForTest, State: archiveReady, CreatedAt: 1, RuntimeKind: "qemu", HasInstance: true}, "lima-instance")
	writeStagingArchive(t, s, deviceResetArchive{ID: containerArchiveForTest, State: archiveReady, CreatedAt: 1, RuntimeKind: "container", ContainerArchiveID: containerArchiveForTest})
	// Without a manifest, as a crash leaves it: never listed, still a disk.
	writeStagingArchive(t, s, deviceResetArchive{ID: "aaaabbbbccccdddd"}, "lima-instance")
	outside := t.TempDir()
	writeFileForTest(t, filepath.Join(outside, "project.txt"), "mine")
	linkFolderForTest(t, outside, filepath.Join(s.deviceResetArchivesRoot(), "eeeeffff00001111"))

	guest := filepath.Join(s.profile, "state", removedGuestsDir, "ubuntu-22.04-20260101-000000")
	image := filepath.Join(guest, "guest-media", "ubuntu-22.04", "image.qcow2")
	writeFileForTest(t, image, "download")
	for _, rel := range []string{filepath.Join("lima", "base", "diffdisk"), filepath.Join("profile", "guest-environment.json"), filepath.Join("guest-media", "host-system.yaml"), "manifest.json"} {
		writeFileForTest(t, filepath.Join(guest, rel), "old environment")
	}
	linkFolderForTest(t, outside, filepath.Join(guest, "lima", "linked"))
	bare := filepath.Join(s.profile, "state", removedGuestsDir, "ubuntu-24.04-20260101-000000")
	writeFileForTest(t, filepath.Join(bare, "lima", "base", "diffdisk"), "old environment")

	if err := deleteAllForTest(t, s); err != nil {
		t.Fatal(err)
	}
	if s.loadAccountWipe() != nil {
		t.Fatal("the deletion does not count as finished")
	}
	if list, err := s.mobileCLI.summaries(s.profile, granted, false); err != nil || len(list) != 0 {
		t.Fatalf("sessions still listed: %+v %v", list, err)
	}
	s.mobileCLI.mu.Lock()
	_, err := s.mobileCLI.record(s.profile, unsaved)
	s.mobileCLI.mu.Unlock()
	if !errors.Is(err, os.ErrNotExist) || len(s.conversationViews) != 0 {
		t.Fatalf("session still in memory: %v, %d views", err, len(s.conversationViews))
	}
	for _, path := range []string{filepath.Join(s.profile, "mobile-cli-sessions"), s.deviceResetArchivesRoot(), bare,
		filepath.Join(guest, "lima"), filepath.Join(guest, "profile"), filepath.Join(guest, "manifest.json"), filepath.Join(guest, "guest-media", "host-system.yaml")} {
		if pathExists(path) {
			t.Errorf("%s kept", path)
		}
	}
	if !slices.Equal(engine.deleted, []string{containerArchiveForTest}) {
		t.Errorf("archived containers deleted: %v", engine.deleted)
	}
	if got := readFileForTest(t, image); got != "download" {
		t.Errorf("downloaded image: %q", got)
	}
	if got := readFileForTest(t, filepath.Join(outside, "project.txt")); got != "mine" {
		t.Errorf("file behind a link: %q", got)
	}
}

// An old environment that cannot be deleted fails the job and stays owed; the
// rest goes, and deleting again finishes.
func TestDeleteAllGoesOnWithWhatIsLeft(t *testing.T) {
	s, _ := accountResetServer(t)
	engine := &fakeArchivedContainers{present: map[string]bool{containerArchiveForTest: true}, err: errors.New("engine not running")}
	s.deviceReset.archivedContainers = func() (archivedContainers, error) { return engine, nil }
	sessionRecordForTest(t, s, t.TempDir(), "11111111-1111-4111-8111-111111111111")
	container := writeStagingArchive(t, s, deviceResetArchive{ID: containerArchiveForTest, State: archiveReady, CreatedAt: 1, RuntimeKind: "container",
		ContainerArchiveID: containerArchiveForTest, HasGuestProfile: true}, "guest-profile.json")
	disk := writeStagingArchive(t, s, deviceResetArchive{ID: keptArchiveForTest, State: archiveReady, CreatedAt: 1, RuntimeKind: "qemu", HasInstance: true}, "lima-instance")

	if err := deleteAllForTest(t, s); err == nil {
		t.Fatal("reported success with an old environment left")
	}
	if wipe := s.loadAccountWipe(); wipe == nil || wipe.DataDone {
		t.Fatalf("record after a failure: %+v", wipe)
	}
	if !pathExists(container) || pathExists(disk) || pathExists(filepath.Join(s.profile, "mobile-cli-sessions")) {
		t.Fatal("one failure stopped the rest, or its archive was lost")
	}
	if archives := s.listDeviceResetArchives(); len(archives) != 1 || archives[0].State != archiveDeleting {
		t.Fatalf("archives after a failure: %+v", archives)
	}

	engine.err = nil
	s.resumeAccountDataRemoval()
	deadline := time.Now().Add(10 * time.Second)
	for s.loadAccountWipe() != nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if job := waitDeviceResetJob(t, s); job.Kind != "account-delete" || job.Error != "" {
		t.Fatalf("job after a restart: %+v", job)
	}
	if s.loadAccountWipe() != nil || pathExists(container) || len(engine.present) != 0 {
		t.Fatalf("left after the second try: %+v, containers %v", s.loadAccountWipe(), engine.present)
	}
}

// A reading of the sessions still under way ends before the records go, so it
// cannot record them again.
func TestSessionRecordsGoAfterAReadingUnderWay(t *testing.T) {
	s := testServer(t)
	workspace := t.TempDir()
	s.conversationMu.Lock()
	removed := make(chan error, 1)
	go func() { removed <- s.removeSessionRecords() }()
	select {
	case err := <-removed:
		s.conversationMu.Unlock()
		t.Fatalf("records removed beside a reading: %v", err)
	case <-time.After(50 * time.Millisecond):
	}
	sessionRecordForTest(t, s, workspace, "11111111-1111-4111-8111-111111111111")
	s.conversationMu.Unlock()
	if err := <-removed; err != nil {
		t.Fatal(err)
	}
	if list, err := s.mobileCLI.summaries(s.profile, map[string]bool{workspace: true}, false); err != nil || len(list) != 0 {
		t.Fatalf("sessions after the removal: %+v %v", list, err)
	}
}
