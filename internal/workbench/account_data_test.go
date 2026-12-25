package workbench

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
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

	// The settings before the last save hold the proxies too.
	previous := []string{filepath.Join(s.profile, "previous-profile.json"), filepath.Join(s.profile, previousDNSFile)}
	// A damaged settings file set aside at a start.
	previous = append(previous, filepath.Join(s.profile, "workbench.json.bad-1"))
	for _, path := range previous {
		writeFileForTest(t, path, "{}")
	}

	if err := deleteAllForTest(t, s); err != nil {
		t.Fatal(err)
	}
	if s.loadAccountWipe() != nil {
		t.Fatal("the deletion does not count as finished")
	}
	for _, path := range previous {
		if pathExists(path) {
			t.Errorf("%s still offered for restore", filepath.Base(path))
		}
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

// An installation that did not finish goes too, its virtual machine stopped
// first; the finished base template and the downloads stay. Kept, a broken
// one would be resumed by every later installation.
func TestDeleteAllRemovesTheUnfinishedBase(t *testing.T) {
	setup := func(t *testing.T) (*Server, string) {
		s, _ := accountResetServer(t)
		building := filepath.Join(s.deviceResetLimaHome(), baseBuildInstance)
		writeFileForTest(t, filepath.Join(building, "lima.yaml"), "vmType: qemu\n")
		writeFileForTest(t, filepath.Join(building, "disk"), "half a system")
		writeFileForTest(t, filepath.Join(s.deviceResetLimaHome(), "base", "disk"), "a system")
		return s, building
	}
	t.Run("stopped", func(t *testing.T) {
		s, building := setup(t)
		calls := fakeStopCage(t, s, false)
		if err := deleteAllForTest(t, s); err != nil {
			t.Fatal(err)
		}
		if pathExists(building) || readFileForTest(t, filepath.Join(filepath.Dir(building), "base", "disk")) != "a system" {
			t.Fatal("the unfinished base stayed, or the finished one went")
		}
		if got := readStopCalls(t, calls); len(got) != 0 {
			t.Fatalf("stopped what does not run: %q", got)
		}
	})
	t.Run("running", func(t *testing.T) {
		s, building := setup(t)
		calls := fakeStopCage(t, s, false)
		writeBaseBuildRecord(t, s, liveUntrackedRecord())
		if err := deleteAllForTest(t, s); err != nil {
			t.Fatal(err)
		}
		if got := readStopCalls(t, calls); len(got) != 1 || got[0] != "stop --keep-proxy base-building" || pathExists(building) {
			t.Fatalf("stops %q, folder still there: %v", got, pathExists(building))
		}
	})
	t.Run("does not stop", func(t *testing.T) {
		s, building := setup(t)
		fakeStopCage(t, s, true)
		writeBaseBuildRecord(t, s, liveUntrackedRecord())
		if err := deleteAllForTest(t, s); err == nil {
			t.Fatal("deleted beside a running virtual machine")
		}
		if wipe := s.loadAccountWipe(); wipe == nil || wipe.DataDone || !pathExists(filepath.Join(building, "disk")) {
			t.Fatalf("record %+v, or the disk of a running machine went", wipe)
		}
	})
	t.Run("unreadable record", func(t *testing.T) {
		s, building := setup(t)
		calls := fakeStopCage(t, s, false)
		writeBaseBuildRecord(t, s, map[string]any{"pid": 0})
		if err := deleteAllForTest(t, s); err != nil {
			t.Fatal(err)
		}
		if got := readStopCalls(t, calls); len(got) != 1 || pathExists(building) {
			t.Fatalf("stops %q, folder still there: %v", got, pathExists(building))
		}
	})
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

// markedArchiveForTest is a server whose account was reset without the
// recovery key while the old environment limaRestoreForTest archives was kept
// on this computer, and whose current environment has been cleared since.
func markedArchiveForTest(t *testing.T) (*Server, map[string]string, string) {
	t.Helper()
	s, _ := accountResetServer(t)
	places, id := limaRestoreForTest(t, s)
	s.accountWipeGuest = func(context.Context) error { return nil }
	if key, err := s.resetWithoutKey(context.Background(), "another-test-password"); err != nil || key == "" {
		t.Fatal("reset:", err)
	}
	if s.loadAccountWipe() != nil {
		t.Fatalf("clearing still on record: %+v", s.loadAccountWipe())
	}
	return s, places, id
}

func guestWipeOwedForTest(t *testing.T, s *Server) bool {
	t.Helper()
	wipe, err := s.pendingGuestWipe()
	if err != nil {
		t.Fatal(err)
	}
	return wipe != nil
}

// Both a reset without the key and a deletion of the account mark the old
// environments kept then, manifests of earlier versions included; one
// archived afterwards is not marked.
func TestResetAndDeletionMarkTheOldEnvironments(t *testing.T) {
	for name, change := range map[string]func(*Server) error{
		"reset": func(s *Server) error {
			_, err := s.resetWithoutKey(context.Background(), "another-test-password")
			return err
		},
		"deletion": func(s *Server) error { return s.deleteAccount(context.Background(), accountWipeAccount) },
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := accountResetServer(t)
			s.accountWipeGuest = func(context.Context) error { return nil }
			writeStagingArchive(t, s, deviceResetArchive{ID: keptArchiveForTest, State: archiveReady, CreatedAt: 1, HasInstance: true}, "lima-instance")
			// A rebuild stopped between archiving its container and naming it:
			// startup makes this one ready later.
			engine := &fakeArchivedContainers{present: map[string]bool{containerArchiveForTest: true}}
			writeStagingArchive(t, s, deviceResetArchive{ID: containerArchiveForTest})
			if err := change(s); err != nil {
				t.Fatal(err)
			}
			if s.loadAccountWipe() != nil {
				t.Fatalf("clearing still on record: %+v", s.loadAccountWipe())
			}
			containerProfileForTest(t, s, engine)
			s.recoverDeviceResetArchives()
			writeStagingArchive(t, s, deviceResetArchive{ID: "aaaabbbbccccdddd", State: archiveReady, CreatedAt: 2, HasInstance: true}, "lima-instance")
			archives := archivesByID(s)
			if len(archives) != 3 || !archives[keptArchiveForTest].ClearSignIns || !archives[containerArchiveForTest].ClearSignIns || archives["aaaabbbbccccdddd"].ClearSignIns {
				t.Fatalf("archives: %+v", archives)
			}
			if kept := archives[keptArchiveForTest]; kept.State != archiveReady || !kept.HasInstance || kept.CreatedAt != 1 {
				t.Fatalf("marking changed the archive: %+v", kept)
			}
		})
	}
}

// A marked old environment starts with the clearing on record, which the
// start then runs. Going back to the environment it replaced clears nothing
// there: its sign-ins are the new owner's.
func TestRestoredOldEnvironmentClearsItsSignInsFirst(t *testing.T) {
	s, places, id := markedArchiveForTest(t)
	owed := []bool{}
	s.deviceReset.startEnv = func(bool) error {
		if got := limaPieceContent("lima-instance", places["lima-instance"]); got == "" {
			t.Error("started without a disk")
		}
		owed = append(owed, guestWipeOwedForTest(t, s))
		return errors.New("start failed before the clearing")
	}
	if err := s.restoreDeviceArchive(id); err == nil {
		t.Fatal("start failure lost")
	}
	replaced := s.listDeviceResetArchives()
	if len(replaced) != 1 || replaced[0].ClearSignIns {
		t.Fatalf("replaced environment: %+v", replaced)
	}
	// Back to the new owner's environment, then to the old one again, which
	// has not been cleared yet.
	if err := s.restoreDeviceArchive(replaced[0].ID); err == nil {
		t.Fatal("start failure lost")
	}
	old := s.listDeviceResetArchives()
	if len(old) != 1 || !old[0].ClearSignIns {
		t.Fatalf("old environment archived before its clearing: %+v", old)
	}
	if err := s.restoreDeviceArchive(old[0].ID); err == nil {
		t.Fatal("start failure lost")
	}
	if !slices.Equal(owed, []bool{true, false, true}) {
		t.Fatalf("clearing owed at the starts: %v", owed)
	}
	cleared := 0
	s.accountWipeGuest = func(context.Context) error { cleared++; return nil }
	if err := s.runPendingGuestWipe(browserAnswers); err != nil || cleared != 1 {
		t.Fatal("clearing at the start:", err, cleared)
	}
	if s.loadAccountWipe() != nil {
		t.Fatal("clearing record kept")
	}
	// Cleared now: archived again, it owes nothing.
	replaced = s.listDeviceResetArchives()
	s.deviceReset.startEnv = func(bool) error { return nil }
	if err := s.restoreDeviceArchive(replaced[0].ID); err != nil {
		t.Fatal(err)
	}
	if old = s.listDeviceResetArchives(); len(old) != 1 || old[0].ClearSignIns || guestWipeOwedForTest(t, s) {
		t.Fatalf("a cleared environment still owes a clearing: %+v", old)
	}
}

// A restore cut short leaves the clearing with the environment that has the
// old sign-ins, and not with the one that came back.
func TestInterruptedRestoreKeepsTheClearingWithItsEnvironment(t *testing.T) {
	for at, want := range map[string]struct {
		disk string
		owed bool
	}{
		"current:lima-base":          {"new", false},
		"current:guest-profile.json": {"new", false},
		"archive:lima-instance":      {"old", true},
		"archive:guest-profile.json": {"old", true},
	} {
		t.Run(at, func(t *testing.T) {
			s, places, id := markedArchiveForTest(t)
			stopRestoreAfter(t, s, id, at)
			s.recoverDeviceResetArchives()
			if got := limaPieceContent("lima-instance", places["lima-instance"]); got != want.disk {
				t.Fatalf("disk in place: %q", got)
			}
			if got := guestWipeOwedForTest(t, s); got != want.owed {
				t.Fatalf("clearing owed: %v", got)
			}
			archive, kept := archivesByID(s)[id]
			if want.disk == "new" && !archive.ClearSignIns || kept && want.disk == "old" && archive.HasInstance {
				t.Fatalf("archive after startup: %+v", archive)
			}
		})
	}
}

// The clearing on record but nothing moved yet, as Cage lite closed right
// there would leave it: the environment that comes back owes nothing.
func TestRestoreStoppedAfterRecordingTheClearingDropsIt(t *testing.T) {
	s, places, id := markedArchiveForTest(t)
	stopRestoreAfter(t, s, id, "current:guest-profile.json")
	if err := s.setGuestWipe(true); err != nil {
		t.Fatal(err)
	}
	s.recoverDeviceResetArchives()
	if got := limaPieceContent("lima-instance", places["lima-instance"]); got != "new" || guestWipeOwedForTest(t, s) {
		t.Fatalf("disk %q, clearing owed %v", got, guestWipeOwedForTest(t, s))
	}
}

// A failed restore puts the current environment back without a clearing, and
// one that cannot record the clearing does not bring the old one back.
func TestFailedRestoreOfAMarkedArchive(t *testing.T) {
	s, places, id := markedArchiveForTest(t)
	archiveDir := filepath.Join(s.deviceResetArchivesRoot(), id)
	started := false
	s.deviceReset.startEnv = func(bool) error { started = true; return nil }
	check := func(when string, err error) {
		t.Helper()
		if err == nil || started {
			t.Fatalf("%s: restored (%v)", when, err)
		}
		for name, place := range places {
			if got := limaPieceContent(name, place); got != "new" {
				t.Fatalf("%s: %s is %q", when, name, got)
			}
		}
		archives := archivesByID(s)
		if len(archives) != 1 || archives[id].State != archiveReady || !archives[id].ClearSignIns {
			t.Fatalf("%s: archives %+v", when, archives)
		}
	}
	previous := renameForDeviceReset
	t.Cleanup(func() { renameForDeviceReset = previous })
	renameForDeviceReset = func(src, dst string) error {
		if src == filepath.Join(archiveDir, "lima-base") {
			return errors.New("rename refused")
		}
		return previous(src, dst)
	}
	err := s.restoreDeviceArchive(id)
	renameForDeviceReset = previous
	check("move refused", err)
	if guestWipeOwedForTest(t, s) {
		t.Fatal("the environment put back is to be cleared")
	}

	// A folder in the record's place: it can be neither read nor written.
	if err := os.MkdirAll(filepath.Join(s.accountWipePath(), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	err = s.restoreDeviceArchive(id)
	failure, ok := usererror.AsFailure(err)
	if !ok || !strings.Contains(failure.Reason, "无法记录待清除的登录") {
		t.Fatalf("failure: %v", err)
	}
	check("record refused", err)
}

// blockManifestForTest makes the archive's manifest unwritable by putting it
// out of reach, and returns what undoes that.
func blockManifestForTest(t *testing.T, s *Server, id string) func() {
	t.Helper()
	path := filepath.Join(s.deviceResetArchivesRoot(), id, "manifest.json")
	aside := path + ".aside"
	if err := os.Rename(path, aside); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(path, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	return func() {
		if err := errors.Join(os.RemoveAll(path), os.Rename(aside, path)); err != nil {
			t.Fatal(err)
		}
	}
}

// An archive that cannot be marked neither fails the reset nor is forgotten:
// the record stays and marks it at the next start, and a restore meanwhile
// clears the sign-ins without the mark.
func TestArchiveThatCannotBeMarkedStaysOnRecord(t *testing.T) {
	for _, restart := range []bool{true, false} {
		s, _ := accountResetServer(t)
		_, id := limaRestoreForTest(t, s)
		other := "bbbbccccddddeeee"
		writeStagingArchive(t, s, deviceResetArchive{ID: other, State: archiveReady, CreatedAt: 1, HasInstance: true}, "lima-instance")
		s.accountWipeGuest = func(context.Context) error { return nil }
		unblock := blockManifestForTest(t, s, other)
		key, err := s.resetWithoutKey(context.Background(), "another-test-password")
		if err != nil || len(key) != 71 {
			t.Fatalf("the reset did not answer with its recovery key: %q %v", key, err)
		}
		wipe := s.loadAccountWipe()
		if wipe == nil || wipe.ArchivesDone || wipe.Guest || !wipe.HostDone {
			t.Fatalf("record: %+v", wipe)
		}
		if guestWipeOwedForTest(t, s) {
			t.Fatal("the cleared environment stays closed for the archive's sake")
		}
		if restart {
			unblock()
			s.resumeAccountWipe()
			if s.loadAccountWipe() != nil || !archivesByID(s)[other].ClearSignIns {
				t.Fatalf("after a restart: %+v, %+v", s.loadAccountWipe(), archivesByID(s))
			}
			continue
		}
		// The archive to restore is the one that has no mark.
		path := filepath.Join(s.deviceResetArchivesRoot(), id, "manifest.json")
		manifest := archivesByID(s)[id]
		if !manifest.ClearSignIns {
			t.Fatal("one unwritable archive kept the others from being marked")
		}
		manifest.ClearSignIns = false
		if err := writePrivate(path, manifest); err != nil {
			t.Fatal(err)
		}
		if err := s.restoreDeviceArchive(id); err != nil {
			t.Fatal(err)
		}
		if !guestWipeOwedForTest(t, s) {
			t.Fatal("an unmarked archive was restored without the clearing")
		}
	}
}

// A clearing from an earlier version marks the archives too.
func TestClearingRecordedByAnEarlierVersionMarksArchives(t *testing.T) {
	s, _ := accountResetServer(t)
	writeStagingArchive(t, s, deviceResetArchive{ID: keptArchiveForTest, State: archiveReady, CreatedAt: 1, HasInstance: true}, "lima-instance")
	writeFileForTest(t, s.accountWipePath(), `{"for":"","scope":"reset","host_done":true,"guest":true,"created":1}`)
	s.resumeAccountWipe()
	if wipe := s.loadAccountWipe(); wipe == nil || !wipe.Guest || !wipe.ArchivesDone || !archivesByID(s)[keptArchiveForTest].ClearSignIns {
		t.Fatalf("record %+v, archives %+v", wipe, archivesByID(s))
	}
}

// A device reset while the current environment still has sign-ins to clear
// archives it with the mark; a rollback puts the clearing back on record even
// though the new environment's start had closed it.
func TestRebuildCarriesAnOutstandingClearing(t *testing.T) {
	for _, tc := range []struct {
		name    string
		fail    bool
		blocked bool
	}{{name: "done"}, {name: "rolled back", fail: true}, {name: "rolled back without the record", fail: true, blocked: true}} {
		t.Run(tc.name, func(t *testing.T) {
			s := testServer(t)
			_, instDir, _ := seedFakeLimaEnvironment(t, s.profile, "OLD-BOX1")
			oweGuestWipe(t, s)
			s.accountWipeGuest = func(context.Context) error { return nil }
			s.deviceReset.stopEnv = func(context.Context) error { return nil }
			s.deviceReset.startEnv = func(bool) error {
				if err := errors.Join(os.MkdirAll(instDir, 0o700), os.WriteFile(filepath.Join(instDir, "marker.txt"), []byte("new-disk"), 0o600)); err != nil {
					return err
				}
				if err := s.runPendingGuestWipe(browserAnswers); err != nil || s.loadAccountWipe() != nil {
					t.Errorf("clearing in the new environment: %v", err)
				}
				if tc.blocked {
					if err := os.MkdirAll(filepath.Join(s.accountWipePath(), "x"), 0o700); err != nil {
						t.Error(err)
					}
				}
				if tc.fail {
					return errors.New("validation failed")
				}
				return nil
			}
			err := s.executeRebuildDeviceReset(guestprofile.Options{}, false)
			if (err != nil) != tc.fail {
				t.Fatal(err)
			}
			disk, _ := os.ReadFile(filepath.Join(instDir, "marker.txt"))
			archives := s.listDeviceResetArchives()
			switch {
			case tc.blocked:
				// The old disk does not come back without the record.
				if string(disk) != "new-disk" || len(archives) != 1 || !archives[0].ClearSignIns || !archives[0].HasInstance || !strings.Contains(err.Error(), archives[0].ID) {
					t.Fatalf("disk %q, archives %+v, %v", disk, archives, err)
				}
			case tc.fail:
				if string(disk) == "new-disk" || len(archives) != 0 || !guestWipeOwedForTest(t, s) {
					t.Fatalf("disk %q, archives %+v, clearing owed %v", disk, archives, guestWipeOwedForTest(t, s))
				}
			default:
				if len(archives) != 1 || !archives[0].ClearSignIns || guestWipeOwedForTest(t, s) {
					t.Fatalf("archives %+v, clearing owed %v", archives, guestWipeOwedForTest(t, s))
				}
			}
		})
	}
}

// Containers: the clearing goes with the container that has the sign-ins,
// through a restore, a failed one and one cut short.
func TestContainerRestoreCarriesTheClearing(t *testing.T) {
	setup := func(t *testing.T) (*Server, *fakeArchivedContainers) {
		s := testServer(t)
		engine := &fakeArchivedContainers{present: map[string]bool{containerArchiveForTest: true}, current: true}
		containerProfileForTest(t, s, engine)
		s.deviceReset.stopEnv = func(context.Context) error { return nil }
		s.deviceReset.startEnv = func(bool) error { return nil }
		writeCurrentProfileForTest(t, s, "new")
		writeStagingArchive(t, s, deviceResetArchive{ID: containerArchiveForTest, State: archiveReady, CreatedAt: 1, RuntimeKind: "container",
			HasGuestProfile: true, ContainerArchiveID: containerArchiveForTest, ClearSignIns: true}, "guest-profile.json")
		return s, engine
	}
	t.Run("restored and back", func(t *testing.T) {
		s, _ := setup(t)
		if err := s.restoreDeviceArchive(containerArchiveForTest); err != nil || !guestWipeOwedForTest(t, s) {
			t.Fatalf("restore: %v, clearing owed %v", err, guestWipeOwedForTest(t, s))
		}
		replaced := s.listDeviceResetArchives()
		if len(replaced) != 1 || replaced[0].ClearSignIns {
			t.Fatalf("replaced container: %+v", replaced)
		}
		if err := s.restoreDeviceArchive(replaced[0].ID); err != nil || guestWipeOwedForTest(t, s) {
			t.Fatalf("back: %v, clearing owed %v", err, guestWipeOwedForTest(t, s))
		}
		if old := s.listDeviceResetArchives(); len(old) != 1 || !old[0].ClearSignIns || old[0].ContainerArchiveID != old[0].ID {
			t.Fatalf("old container: %+v", old)
		}
	})
	t.Run("restore refused", func(t *testing.T) {
		s, engine := setup(t)
		s.deviceReset.archivedContainers = func() (archivedContainers, error) {
			return &refusedRestoreContainers{fakeArchivedContainers: engine, id: containerArchiveForTest}, nil
		}
		if err := s.restoreDeviceArchive(containerArchiveForTest); err == nil {
			t.Fatal("restore succeeded")
		}
		archives := s.listDeviceResetArchives()
		if !engine.current || guestWipeOwedForTest(t, s) || len(archives) != 1 || !archives[0].ClearSignIns {
			t.Fatalf("engine %+v, clearing owed %v, archives %+v", engine, guestWipeOwedForTest(t, s), archives)
		}
	})
	t.Run("stopped after the current one was archived", func(t *testing.T) {
		s, engine := setup(t)
		oweGuestWipe(t, s)
		engine.afterRestore = runtime.Goexit
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = s.restoreDeviceArchive(containerArchiveForTest)
		}()
		<-done
		engine.afterRestore = nil
		s.recoverDeviceResetArchives()
		if !guestWipeOwedForTest(t, s) {
			t.Fatal("the restored container's clearing is not on record")
		}
		for id, archive := range archivesByID(s) {
			if !archive.ClearSignIns {
				t.Fatalf("archive %s lost the mark: %+v", id, archive)
			}
		}
	})
	t.Run("rolled back rebuild", func(t *testing.T) {
		s := testServer(t)
		env := &maintenanceTestContainer{active: "old data"}
		oweGuestWipe(t, s)
		s.accountWipeGuest = func(context.Context) error { return nil }
		manifest := deviceResetArchive{ID: containerArchiveForTest, State: archiveStaging, RuntimeKind: "container", ClearSignIns: true}
		dir := writeStagingArchive(t, s, manifest)
		s.deviceReset.stopEnv = func(context.Context) error { return nil }
		s.deviceReset.startEnv = func(bool) error {
			return errors.Join(s.runPendingGuestWipe(browserAnswers), errors.New("validation failed"))
		}
		if err := s.executeContainerRebuild(context.Background(), env, &guestprofile.Profile{}, deviceResetSummary{}, dir, manifest, false); err == nil {
			t.Fatal("reported success")
		}
		if env.active != "old data" || !guestWipeOwedForTest(t, s) || pathExists(dir) {
			t.Fatalf("containers %+v, clearing owed %v", env, guestWipeOwedForTest(t, s))
		}
	})
}

// refusedRestoreContainers refuses to rename one archived container back.
type refusedRestoreContainers struct {
	*fakeArchivedContainers
	id string
}

func (f *refusedRestoreContainers) RestoreArchive(ctx context.Context, id string) error {
	if id == f.id {
		return errors.New("engine refused the rename")
	}
	return f.fakeArchivedContainers.RestoreArchive(ctx, id)
}

// Old environments on a disk that is not connected are not taken for none.
func TestArchivesOnAMissingDiskStayOnRecord(t *testing.T) {
	s, _ := accountResetServer(t)
	s.accountWipeGuest = func(context.Context) error { return nil }
	target := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(s.profile, "state")); err != nil {
		t.Fatal(err)
	}
	linkFolderForTest(t, target, filepath.Join(s.profile, "state"))
	if err := os.RemoveAll(target); err != nil {
		t.Fatal(err)
	}
	if _, err := s.resetWithoutKey(context.Background(), "another-test-password"); err != nil {
		t.Fatal(err)
	}
	if wipe := s.loadAccountWipe(); wipe == nil || wipe.ArchivesDone {
		t.Fatalf("record: %+v", wipe)
	}
}

// newOwnerForTest is an account created after the deletion, with a session, an
// old environment, an environment and projects of its own.
func newOwnerForTest(t *testing.T, s *Server) (kept func(when string)) {
	t.Helper()
	if _, err := s.account.createAccount("new owner", "another-test-password", ""); err != nil {
		t.Fatal(err)
	}
	session := "33333333-3333-4333-8333-333333333333"
	sessionRecordForTest(t, s, t.TempDir(), session)
	projects := filepath.Join(s.profile, "projects.json")
	writeFileForTest(t, projects, `{"projects":[]}`)
	archive := writeStagingArchive(t, s, deviceResetArchive{ID: "1212121212121212", State: archiveReady, CreatedAt: 9, RuntimeKind: "qemu", HasInstance: true}, "lima-instance")
	guest := filepath.Join(s.profile, "state", removedGuestsDir, "ubuntu-24.04-20260601-000000", "lima", "base", "diffdisk")
	writeFileForTest(t, guest, "set aside later")
	disk := filepath.Join(s.deviceResetLimaHome(), s.archiveInstanceName(&deviceResetArchive{}), "diffdisk")
	writeFileForTest(t, disk, "new environment")
	return func(when string) {
		t.Helper()
		for name, path := range map[string]string{"session": mobileRecordPath(s.profile, session), "projects": projects,
			"old environment": filepath.Join(archive, "lima-instance"), "set-aside environment": guest, "environment": disk} {
			if !pathExists(path) {
				t.Errorf("%s: the new account's %s is gone", when, name)
			}
		}
	}
}

// restartedForTest runs what the backend's start does with a deletion that did
// not finish, and returns the job it left, if any.
func restartedForTest(t *testing.T, s *Server, wantJob bool) Job {
	t.Helper()
	before := s.jobs.snapshot().ID
	s.resumeAccountWipe()
	s.resumeAccountDataRemoval()
	for end := time.Now().Add(10 * time.Second); s.jobs.snapshot().ID == before; time.Sleep(5 * time.Millisecond) {
		if !wantJob && time.Until(end) < 9700*time.Millisecond {
			return Job{}
		}
		if time.Now().After(end) {
			t.Fatal("the deletion does not go on")
		}
	}
	job := waitDeviceResetJob(t, s)
	if !wantJob {
		t.Fatalf("a job ran: %+v", job)
	}
	return job
}

// A deletion of all data that did not finish goes on at the next start. With a
// new account by then, only the old environments of the time still go.
func TestUnfinishedDeletionLeavesANewAccountsData(t *testing.T) {
	s, _ := accountResetServer(t)
	engine := &fakeArchivedContainers{present: map[string]bool{containerArchiveForTest: true}, err: errors.New("engine not running")}
	s.deviceReset.archivedContainers = func() (archivedContainers, error) { return engine, nil }
	old := writeStagingArchive(t, s, deviceResetArchive{ID: containerArchiveForTest, State: archiveReady, CreatedAt: 1, RuntimeKind: "container", ContainerArchiveID: containerArchiveForTest})
	if err := deleteAllForTest(t, s); err == nil {
		t.Fatal("reported success with an old environment left")
	}
	kept := newOwnerForTest(t, s)
	if job := restartedForTest(t, s, true); job.Error == "" || !pathExists(old) {
		t.Errorf("with the engine still away: %q, old environment there %v", job.Error, pathExists(old))
	}
	kept("still failing")
	engine.err = nil
	if job := restartedForTest(t, s, true); job.Error != "" || pathExists(old) {
		t.Errorf("with the engine back: %q, old environment there %v", job.Error, pathExists(old))
	}
	kept("finished")
	restartedForTest(t, s, false)
	kept("afterwards")
}

// A record of an earlier version does not say which environments were kept
// then: with a new account nothing more is deleted.
func TestUnfinishedDeletionOfAnEarlierVersionLeavesANewAccountsData(t *testing.T) {
	s, _ := accountResetServer(t)
	if err := s.deleteAccount(context.Background(), accountWipeAccount); err != nil {
		t.Fatal(err)
	}
	kept := newOwnerForTest(t, s)
	if err := writePrivate(s.accountWipePath(), map[string]any{"for": "", "scope": accountWipeAll, "host_done": true, "guest": false, "created": 1}); err != nil {
		t.Fatal(err)
	}
	if job := restartedForTest(t, s, true); job.Error != "" {
		t.Error(job.Error)
	}
	kept("after the start")
	restartedForTest(t, s, false)
}

// The container itself is deleted in its container tool. The rest counts as
// deleted, so no later start deletes anything again.
func TestDeleteAllFinishesInAContainerEnvironment(t *testing.T) {
	s, _ := accountResetServer(t)
	containerProfileForTest(t, s, &fakeArchivedContainers{present: map[string]bool{}, current: true})
	s.exe = os.Args[0]
	t.Setenv("CAGE_TEST_STOP_CALLS", filepath.Join(t.TempDir(), "calls"))
	if err := deleteAllForTest(t, s); err == nil || !strings.Contains(err.Error(), "容器工具") {
		t.Fatalf("the container that stays is not mentioned: %v", err)
	}
	kept := newOwnerForTest(t, s)
	restartedForTest(t, s, false)
	kept("after the start")
}

// storageOnAnotherDiskForTest moves the state folder behind a link, as a moved
// storage is, and returns what disconnects and connects its disk.
func storageOnAnotherDiskForTest(t *testing.T, s *Server) (away, back func()) {
	t.Helper()
	drive := filepath.Join(t.TempDir(), "drive")
	target := filepath.Join(drive, "environment", "state")
	if err := os.MkdirAll(target, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(s.profile, "state")); err != nil {
		t.Fatal(err)
	}
	linkFolderForTest(t, target, filepath.Join(s.profile, "state"))
	rename := func(from, to string) func() {
		return func() {
			t.Helper()
			if err := os.Rename(from, to); err != nil {
				t.Fatal(err)
			}
		}
	}
	return rename(drive, drive+"-away"), rename(drive+"-away", drive)
}

// With the storage's disk away nothing would be deleted. That is refused
// before the account goes, and a deletion already under way waits for it.
func TestDeleteAllNeedsTheStorageDisk(t *testing.T) {
	s, _ := accountResetServer(t)
	away, back := storageOnAnotherDiskForTest(t, s)
	old := writeStagingArchive(t, s, deviceResetArchive{ID: keptArchiveForTest, State: archiveReady, CreatedAt: 1, RuntimeKind: "qemu", HasInstance: true}, "lima-instance")
	s.accountWipeGuest = func(context.Context) error { return nil }
	away()
	if err := s.deleteAccount(context.Background(), accountWipeAll); err == nil || !s.account.exists() || s.loadAccountWipe() != nil {
		t.Fatalf("with the disk away: %v, account there %v, on record %+v", err, s.account.exists(), s.loadAccountWipe())
	}
	back()
	if err := s.deleteAccount(context.Background(), accountWipeAll); err != nil {
		t.Fatal(err)
	}
	away()
	if err := s.removeAccountData(); err == nil {
		t.Error("reported as deleted with the disk away")
	}
	if wipe := s.loadAccountWipe(); wipe == nil || wipe.DataDone {
		t.Fatalf("counts as deleted: %+v", wipe)
	}
	back()
	if err := s.removeAccountData(); err != nil || pathExists(old) || s.loadAccountWipe() != nil {
		t.Errorf("with the disk back: %v, old environment there %v, on record %+v", err, pathExists(old), s.loadAccountWipe())
	}
}

// A reset that fails, or stops before the account changed, leaves on record
// what an earlier one still owes.
func TestResetThatDoesNotHappenKeepsAnEarlierClearing(t *testing.T) {
	s, _, id := markedArchiveForTest(t)
	if err := s.restoreDeviceArchive(id); err != nil {
		t.Fatal(err)
	}
	earlier := s.loadAccountWipe()
	if earlier == nil || !earlier.Guest {
		t.Fatalf("nothing owed after the restore: %+v", earlier)
	}
	stopped := &accountWipe{For: strings.Repeat("f", 64), Scope: accountWipeReset, Guest: true}
	if err := s.beginAccountWipe(stopped, s.owedAccountWipe()); err != nil {
		t.Fatal(err)
	}
	s.resumeAccountWipe()
	if !guestWipeOwedForTest(t, s) {
		t.Error("a reset that stopped halfway dropped the earlier clearing")
	}
	// The new record cannot replace a folder.
	if err := os.Remove(s.account.path); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(s.account.path, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.resetWithoutKey(context.Background(), "third-test-password"); err == nil {
		t.Fatal("the reset went through")
	}
	if wipe := s.loadAccountWipe(); !guestWipeOwedForTest(t, s) || wipe.Before != nil {
		t.Errorf("a failed reset left on record: %+v", wipe)
	}
}

// A network check that clears the environment while the old ones are deleted
// stays done: clearing again would take the new account's sign-ins.
func TestDeletingOldEnvironmentsKeepsAFinishedClearing(t *testing.T) {
	s, _ := accountResetServer(t)
	engine := &fakeArchivedContainers{present: map[string]bool{containerArchiveForTest: true}}
	s.deviceReset.archivedContainers = func() (archivedContainers, error) {
		wipe := s.loadAccountWipe()
		wipe.Guest = false
		if err := s.saveAccountWipe(wipe); err != nil {
			t.Error(err)
		}
		return engine, nil
	}
	writeStagingArchive(t, s, deviceResetArchive{ID: containerArchiveForTest, State: archiveReady, CreatedAt: 1, RuntimeKind: "container", ContainerArchiveID: containerArchiveForTest})
	if err := writePrivate(s.accountWipePath(), &accountWipe{Scope: accountWipeAll, HostDone: true, ArchivesDone: true, Guest: true,
		OldEnvironments: []string{"device-reset-archives/" + containerArchiveForTest}, Created: 1}); err != nil {
		t.Fatal(err)
	}
	if err := s.removeOldEnvironments(); err != nil {
		t.Fatal(err)
	}
	if wipe := s.loadAccountWipe(); wipe != nil {
		t.Errorf("still on record: %+v", wipe)
	}
}

// keptStorageForTest puts copies of the storage in the profile, as a move and
// a reset leave them, each with images downloaded for an old environment.
func keptStorageForTest(t *testing.T, s *Server, id string) (disks, images []string) {
	t.Helper()
	inUse := filepath.Join(s.profile, "state", limaDownloads)
	writeFileForTest(t, filepath.Join(inUse, "again", "data"), "old environment")
	writeFileForTest(t, filepath.Join(inUse, "partly", "data"), "old")
	for _, state := range []string{filepath.Join(s.profile, "state-backup-"+strings.Repeat(id, 32)), filepath.Join(s.profile, "state-reset-20260101-00000"+id, "state")} {
		downloads := filepath.Join(state, limaDownloads)
		disks = append(disks, filepath.Join(downloads, "again", "data"), filepath.Join(downloads, "unfinished", ".data-1"), filepath.Join(state, "cache", "other", "file"))
		images = append(images, filepath.Join(downloads, "only", "data"), filepath.Join(downloads, "partly", "data"))
		disks = append(disks, filepath.Join(state, "lima", "old", "diffdisk"), filepath.Join(state, removedGuestsDir, "ubuntu-22.04-1", "lima", "base", "diffdisk"))
		images = append(images, filepath.Join(state, "guest-media", "ubuntu-24.04", "image.qcow2"), filepath.Join(state, removedGuestsDir, "ubuntu-22.04-1", "guest-media", "ubuntu-22.04", "image.qcow2"))
	}
	for _, path := range slices.Concat(disks, images) {
		writeFileForTest(t, path, "old environment")
	}
	return disks, images
}

func wantPathsForTest(t *testing.T, when string, there bool, paths []string) {
	t.Helper()
	for _, path := range paths {
		if pathExists(path) != there {
			t.Errorf("%s: %s there %v", when, path, !there)
		}
	}
}

// Deleting all data takes the copies of the storage that moves and resets
// kept, but not the system images downloaded for an environment in them.
func TestDeleteAllRemovesKeptCopiesOfTheStorage(t *testing.T) {
	s, _ := accountResetServer(t)
	disks, images := keptStorageForTest(t, s, "1")
	outside := t.TempDir()
	writeFileForTest(t, filepath.Join(outside, "project.txt"), "mine")
	link := filepath.Join(s.profile, "state-backup-"+strings.Repeat("2", 32))
	linkFolderForTest(t, outside, link)
	if err := deleteAllForTest(t, s); err != nil {
		t.Fatal(err)
	}
	wantPathsForTest(t, "after the deletion", false, append(disks, link))
	wantPathsForTest(t, "after the deletion", true, append(images, filepath.Join(outside, "project.txt")))
	if s.loadAccountWipe() != nil {
		t.Errorf("still on record: %+v", s.loadAccountWipe())
	}
}

// A deletion that did not finish takes the copies of the time once there is a
// new account, and leaves those made since.
func TestUnfinishedDeletionTakesOnlyTheCopiesOfTheTime(t *testing.T) {
	s, _ := accountResetServer(t)
	old, _ := keptStorageForTest(t, s, "1")
	s.accountWipeGuest = func(context.Context) error { return nil }
	if err := s.deleteAccount(context.Background(), accountWipeAll); err != nil {
		t.Fatal(err)
	}
	kept := newOwnerForTest(t, s)
	later, _ := keptStorageForTest(t, s, "2")
	// One more copy on record that nothing tells.
	wipe := s.loadAccountWipe()
	custom := filepath.Join(t.TempDir(), "CageData")
	writeFileForTest(t, filepath.Join(custom, "state", "lima", "old", "diffdisk"), "whose")
	wipe.OldEnvironments = append(wipe.OldEnvironments, "@"+custom)
	if err := s.saveAccountWipe(wipe); err != nil {
		t.Fatal(err)
	}
	// Not "the rest of the data": the environment is the new account's now.
	if job := restartedForTest(t, s, true); !strings.Contains(job.Error, custom) || !strings.Contains(job.Error, "其余旧环境已经删除") {
		t.Error(job.Error)
	}
	kept("after the start")
	wantPathsForTest(t, "after the start", false, old)
	wantPathsForTest(t, "after the start", true, later)
	restartedForTest(t, s, false)
}

// A former storage folder that cannot be told to be this environment's is
// named; the rest is deleted and no later start tries again. The container
// that also stays is named with it.
func TestDeleteAllNamesTheStorageItLeaves(t *testing.T) {
	for _, container := range []bool{false, true} {
		s, _ := accountResetServer(t)
		if container {
			containerProfileForTest(t, s, &fakeArchivedContainers{present: map[string]bool{}, current: true})
			s.exe = os.Args[0]
			t.Setenv("CAGE_TEST_STOP_CALLS", filepath.Join(t.TempDir(), "calls"))
		}
		custom := filepath.Join(t.TempDir(), "CageData")
		disk := filepath.Join(custom, "state", "lima", "old", "diffdisk")
		writeFileForTest(t, disk, "whose")
		archive := filepath.Join(s.profile, "state-reset-20260101-000000")
		writeFileForTest(t, filepath.Join(archive, "state", "lima", "old", "diffdisk"), "old environment")
		if err := writePrivate(filepath.Join(archive, "environment-storage.json"), map[string]string{"directory": custom, "id": strings.Repeat("b", 32)}); err != nil {
			t.Fatal(err)
		}
		if err := deleteAllForTest(t, s); err == nil || !strings.Contains(err.Error(), custom) || strings.Contains(err.Error(), "容器工具") != container {
			t.Fatalf("container %v: what stays is not named: %v", container, err)
		}
		wantPathsForTest(t, "after the deletion", true, []string{disk})
		wantPathsForTest(t, "after the deletion", false, []string{filepath.Join(archive, "state")})
		if s.loadAccountWipe() != nil {
			t.Errorf("still on record: %+v", s.loadAccountWipe())
		}
		restartedForTest(t, s, false)
	}
}

// A copy that a link made by hand put into use again is the new account's
// environment by the time the deletion goes on.
func TestUnfinishedDeletionLeavesACopyInUse(t *testing.T) {
	s, _ := accountResetServer(t)
	kept := filepath.Join(s.profile, "state-reset-20260101-000001", "state")
	writeFileForTest(t, filepath.Join(kept, "lima", "vm", "diffdisk"), "environment")
	if err := os.RemoveAll(filepath.Join(s.profile, "state")); err != nil {
		t.Fatal(err)
	}
	linkFolderForTest(t, kept, filepath.Join(s.profile, "state"))
	s.accountWipeGuest = func(context.Context) error { return nil }
	if err := s.deleteAccount(context.Background(), accountWipeAll); err != nil {
		t.Fatal(err)
	}
	owner := newOwnerForTest(t, s)
	if job := restartedForTest(t, s, true); job.Error != "" {
		t.Error(job.Error)
	}
	owner("after the start")
}
