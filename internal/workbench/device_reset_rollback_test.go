package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/guestprofile"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/lima-vm/lima/v2/pkg/guestidentity"
)

func readMarker(t *testing.T, dir string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, "marker.txt"))
	if err != nil {
		t.Fatalf("marker in %s: %v", dir, err)
	}
	return string(data)
}

// failedRebuild lets a rebuild's new environment start half way and fail, as
// a broken image or a canceled first boot does.
func failedRebuild(instDir string, startErr func() error) func(bool) error {
	return func(bool) error {
		_ = os.MkdirAll(instDir, 0700)
		_ = os.WriteFile(filepath.Join(instDir, "marker.txt"), []byte("half-new"), 0600)
		return startErr()
	}
}

// keptArchiveFailure checks that err is the rebuild's failure naming the
// kept archive, and returns that archive as listed: ready and restorable.
func keptArchiveFailure(t *testing.T, s *Server, err error) deviceResetArchive {
	t.Helper()
	if errors.Is(err, context.Canceled) {
		t.Fatalf("a kept archive reads as canceled, so the job hides it: %v", err)
	}
	failure, ok := usererror.AsFailure(err)
	if !ok || err.Error() != failure.Error() {
		t.Fatalf("not a three-part failure: %v", err)
	}
	archives := s.listDeviceResetArchives()
	if len(archives) != 1 || archives[0].State != archiveReady {
		t.Fatalf("kept archive not listed as ready: %+v", archives)
	}
	if !strings.Contains(failure.Reason, archives[0].ID) || failure.Lead != "彻底换新机失败" || failure.Next == "" || len(failure.Tools) == 0 {
		t.Fatalf("failure does not name archive %s: %+v", archives[0].ID, failure)
	}
	return archives[0]
}

// 审查 A1: a rollback whose stop fails used to leave the old environment in a
// staging archive nobody could list, restore or delete.
func TestRebuildRollbackKeepsReadyArchiveWhenStopFails(t *testing.T) {
	s := testServer(t)
	_, instDir, baseDir := seedFakeLimaEnvironment(t, s.profile, "KEEP-STOP1")
	stops := 0
	s.deviceReset.stopEnv = func(context.Context) error {
		stops++
		if stops == 2 {
			return errors.New("hostagent still starting")
		}
		return nil
	}
	s.deviceReset.startEnv = failedRebuild(instDir, func() error { return errors.New("image broken") })

	err := s.executeRebuildDeviceReset(guestprofile.Options{Hostname: "NEW-STOP1"}, false)
	archive := keptArchiveFailure(t, s, err)
	if !archive.HasInstance || !archive.HasBaseTemplate || !archive.HasBaseVersion || !archive.HasBaseBuiltBy || !archive.HasGuestProfile || len(archive.InPlace) != 0 {
		t.Fatalf("archive flags do not match its content: %+v", archive)
	}
	if failure, _ := usererror.AsFailure(err); !slices.Contains(failure.Tools, usererror.ToolStop) {
		t.Fatalf("a failed stop is not offered 停止环境: %+v", failure)
	}

	// The archive restores as any other: the old environment comes back and
	// the half-built one is kept as an archive of its own.
	s.deviceReset.stopEnv = func(context.Context) error { return nil }
	s.deviceReset.startEnv = func(bool) error { return nil }
	if err := s.restoreDeviceArchive(archive.ID); err != nil {
		t.Fatalf("restore of the kept archive: %v", err)
	}
	if got := readMarker(t, instDir); got != "old-disk-"+filepath.Base(instDir) {
		t.Fatalf("instance after restore: %q", got)
	}
	if got := readMarker(t, baseDir); !strings.HasPrefix(got, "old-disk-") {
		t.Fatalf("base after restore: %q", got)
	}
	if p, err := guestprofile.Load(s.profile); err != nil || p == nil || p.Hostname != "KEEP-STOP1" {
		t.Fatalf("profile after restore: %+v, %v", p, err)
	}
	left := s.listDeviceResetArchives()
	if len(left) != 1 || left[0].ID == archive.ID || left[0].PreviousHostname != "NEW-STOP1" {
		t.Fatalf("the replaced half-built environment was not kept: %+v", left)
	}
}

// A rebuild canceled while the new environment starts (停止环境, a sign-out,
// closing Cage lite) still stops it and puts the old one back: the stop runs
// under a context the cancel does not end.
func TestRebuildCanceledDuringStartStillRollsBack(t *testing.T) {
	s := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.lifeContext, s.lifeCancel = ctx, cancel
	_, instDir, _ := seedFakeLimaEnvironment(t, s.profile, "KEEP-CNCL1")
	rollbackStops := 0
	s.deviceReset.stopEnv = func(stopCtx context.Context) error {
		if ctx.Err() != nil {
			rollbackStops++
		}
		// runCage ends with the context it runs under.
		return stopCtx.Err()
	}
	s.deviceReset.startEnv = failedRebuild(instDir, func() error { cancel(); return context.Canceled })

	err := s.executeRebuildDeviceReset(guestprofile.Options{}, false)
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "已回滚到原有环境") {
		t.Fatalf("canceled rebuild: %v", err)
	}
	if rollbackStops != 1 {
		t.Fatalf("rollback stops after the cancel: %d", rollbackStops)
	}
	if got := readMarker(t, instDir); got != "old-disk-"+filepath.Base(instDir) {
		t.Fatalf("old instance not back: %q", got)
	}
	if p, err := guestprofile.Load(s.profile); err != nil || p == nil || p.Hostname != "KEEP-CNCL1" {
		t.Fatalf("old profile not back: %+v, %v", p, err)
	}
	if entries, _ := os.ReadDir(s.deviceResetArchivesRoot()); len(entries) != 0 {
		t.Fatalf("a full rollback left archives: %d", len(entries))
	}
}

// A canceled rebuild whose rollback stop fails for another reason names the
// kept archive: the job does not show it as 「已取消」 alone.
func TestCanceledRebuildNamesTheKeptArchive(t *testing.T) {
	s := testServer(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s.lifeContext, s.lifeCancel = ctx, cancel
	_, instDir, _ := seedFakeLimaEnvironment(t, s.profile, "KEEP-CNCL2")
	s.deviceReset.stopEnv = func(stopCtx context.Context) error {
		if ctx.Err() != nil {
			return errors.New("qemu did not exit")
		}
		return nil
	}
	s.deviceReset.startEnv = failedRebuild(instDir, func() error { cancel(); return context.Canceled })

	err := s.executeRebuildDeviceReset(guestprofile.Options{}, false)
	archive := keptArchiveFailure(t, s, err)
	if _, submitErr := s.jobs.submit(&sync.Mutex{}, "device-reset", 0, nil, nil, func() error { return err }); submitErr != nil {
		t.Fatal(submitErr)
	}
	job := waitDeviceResetJob(t, s)
	if job.Canceled || job.Failure == nil || !strings.Contains(job.Error, archive.ID) {
		t.Fatalf("job hides the kept archive: %+v", job)
	}
}

// When a piece cannot be put back, the others are already in their places:
// the archive keeps the piece, InPlace names the rest, and restoring it
// leaves them where they are.
func TestRebuildRollbackKeepsPiecesItCouldNotPutBack(t *testing.T) {
	s := testServer(t)
	_, instDir, baseDir := seedFakeLimaEnvironment(t, s.profile, "KEEP-PART1")
	s.deviceReset.stopEnv = func(context.Context) error { return nil }
	s.deviceReset.startEnv = failedRebuild(instDir, func() error { return errors.New("image broken") })
	previous := renameForDeviceReset
	locked := true
	renameForDeviceReset = func(src, dst string) error {
		if locked && filepath.Base(src) == "lima-instance" && dst == instDir {
			return &os.LinkError{Op: "rename", Old: src, New: dst, Err: os.ErrPermission}
		}
		return previous(src, dst)
	}
	t.Cleanup(func() { renameForDeviceReset = previous })

	err := s.executeRebuildDeviceReset(guestprofile.Options{Hostname: "NEW-PART1"}, false)
	archive := keptArchiveFailure(t, s, err)
	if !archive.HasInstance || archive.HasBaseTemplate || archive.HasGuestProfile ||
		!slices.Equal(archive.InPlace, []string{"lima-base", "base-version", "base-built-by", "guest-profile.json"}) {
		t.Fatalf("archive does not say what it still holds: %+v", archive)
	}
	if got := readMarker(t, baseDir); !strings.HasPrefix(got, "old-disk-") {
		t.Fatalf("base not back in place: %q", got)
	}
	if _, err := os.Stat(instDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the half-built instance was left in place: %v", err)
	}

	locked = false
	s.deviceReset.startEnv = func(bool) error { return nil }
	if err := s.restoreDeviceArchive(archive.ID); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := readMarker(t, instDir); got != "old-disk-"+filepath.Base(instDir) {
		t.Fatalf("instance after restore: %q", got)
	}
	if got := readMarker(t, baseDir); !strings.HasPrefix(got, "old-disk-") {
		t.Fatalf("restore moved the base that was already in place: %q", got)
	}
	if p, err := guestprofile.Load(s.profile); err != nil || p == nil || p.Hostname != "KEEP-PART1" {
		t.Fatalf("restore moved the profile that was already in place: %+v, %v", p, err)
	}
	if left := s.listDeviceResetArchives(); len(left) != 0 {
		t.Fatalf("restore archived pieces that were not swapped: %+v", left)
	}
}

func TestContainerRollbackKeepsReadyArchiveWhenStopFails(t *testing.T) {
	s := testServer(t)
	if _, err := guestprofile.Create(s.profile, guestprofile.Options{Hostname: "KEEP-CTR1"}); err != nil {
		t.Fatal(err)
	}
	env := &maintenanceTestContainer{active: "old data"}
	manifest := deviceResetArchive{ID: "bb22cc33dd44ee55", State: archiveStaging, RuntimeKind: "container"}
	dir := filepath.Join(s.deviceResetArchivesRoot(), manifest.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s.deviceReset.stopEnv = func(context.Context) error { return errors.New("engine busy") }
	s.deviceReset.startEnv = func(bool) error { return errors.New("start failed") }

	err := s.executeContainerRebuild(context.Background(), env, &guestprofile.Profile{}, deviceResetSummary{}, dir, manifest, false)
	archive := keptArchiveFailure(t, s, err)
	if archive.ContainerArchiveID != manifest.ID || !archive.HasGuestProfile || env.archived != "old data" {
		t.Fatalf("kept container archive: %+v, %+v", archive, env)
	}
}

// Before any container was archived nothing new was made: a failed stop
// does not keep the profile from going back.
func TestContainerRollbackBeforeArchivingPutsProfileBack(t *testing.T) {
	s := testServer(t)
	if _, err := guestprofile.Create(s.profile, guestprofile.Options{Hostname: "KEEP-CTR2"}); err != nil {
		t.Fatal(err)
	}
	env := &failingArchiveContainer{maintenanceTestContainer{active: "old data"}}
	manifest := deviceResetArchive{ID: "cc33dd44ee55ff66", State: archiveStaging, RuntimeKind: "container"}
	dir := filepath.Join(s.deviceResetArchivesRoot(), manifest.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s.deviceReset.stopEnv = func(context.Context) error { return errors.New("engine busy") }

	err := s.executeContainerRebuild(context.Background(), env, &guestprofile.Profile{}, deviceResetSummary{}, dir, manifest, false)
	if err == nil || !strings.Contains(err.Error(), "已回滚到原有环境") {
		t.Fatalf("rollback before archiving: %v", err)
	}
	if p, err := guestprofile.Load(s.profile); err != nil || p == nil || p.Hostname != "KEEP-CTR2" {
		t.Fatalf("profile not back: %+v, %v", p, err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) || env.active != "old data" {
		t.Fatalf("archive left or container changed: %v, %+v", err, env)
	}
}

type failingArchiveContainer struct{ maintenanceTestContainer }

func (c *failingArchiveContainer) ArchiveCurrent(context.Context, string) (string, error) {
	return "", errors.New("rename refused")
}

func writeStagingArchive(t *testing.T, s *Server, manifest deviceResetArchive, pieces ...string) string {
	t.Helper()
	dir := filepath.Join(s.deviceResetArchivesRoot(), manifest.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, piece := range pieces {
		path := filepath.Join(dir, piece)
		if piece == "lima-instance" || piece == "lima-base" {
			if err := os.MkdirAll(path, 0700); err != nil {
				t.Fatal(err)
			}
			path = filepath.Join(path, "marker.txt")
		}
		if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if manifest.State != "" {
		if err := writePrivate(filepath.Join(dir, "manifest.json"), manifest); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Archives a rollback (before this fix), a crash or a closed Cage lite left
// in staging are listed again at startup.
func TestStartupRecoversStagingArchives(t *testing.T) {
	s := testServer(t)
	writeStagingArchive(t, s, deviceResetArchive{ID: "a1a1a1a1a1a1a1a1", State: archiveStaging, CreatedAt: 3, RuntimeKind: "qemu",
		HasInstance: true, HasGuestProfile: true}, "lima-instance", "guest-profile.json")
	writeStagingArchive(t, s, deviceResetArchive{ID: "b2b2b2b2b2b2b2b2", State: archiveStaging, CreatedAt: 2, RuntimeKind: "qemu",
		HasInstance: true, HasBaseTemplate: true}, "lima-base")
	writeStagingArchive(t, s, deviceResetArchive{ID: "c3c3c3c3c3c3c3c3", State: archiveStaging, CreatedAt: 1, RuntimeKind: "qemu"}, "lima-instance")
	emptyStaging := writeStagingArchive(t, s, deviceResetArchive{ID: "d4d4d4d4d4d4d4d4", State: archiveStaging, RuntimeKind: "qemu"})
	writeStagingArchive(t, s, deviceResetArchive{ID: "e5e5e5e5e5e5e5e5"}, "lima-instance")
	emptyFolder := writeStagingArchive(t, s, deviceResetArchive{ID: "f6f6f6f6f6f6f6f6"})
	writeStagingArchive(t, s, deviceResetArchive{ID: "0707070707070707", State: archiveReady, CreatedAt: 4, HasInstance: true}, "lima-instance")
	writeStagingArchive(t, s, deviceResetArchive{ID: "1818181818181818", State: archiveStaging, CreatedAt: 5, RuntimeKind: "container",
		HasGuestProfile: true, ContainerArchiveID: "1818181818181818"}, "guest-profile.json")
	writeStagingArchive(t, s, deviceResetArchive{ID: "2929292929292929", State: archiveStaging, CreatedAt: 6, RuntimeKind: "container",
		HasGuestProfile: true}, "guest-profile.json")
	if len(s.listDeviceResetArchives()) != 1 {
		t.Fatal("staging archives were listed before recovery")
	}

	s.recoverDeviceResetArchives()

	states := map[string]deviceResetArchive{}
	for _, archive := range s.listDeviceResetArchives() {
		states[archive.ID] = archive
	}
	for id, want := range map[string]string{
		"a1a1a1a1a1a1a1a1": archiveReady,      // holds what it names: A1
		"b2b2b2b2b2b2b2b2": archiveIncomplete, // a rollback put the instance back
		"c3c3c3c3c3c3c3c3": archiveIncomplete, // a restore's swap, stopped half way
		"e5e5e5e5e5e5e5e5": archiveIncomplete, // stopped before its manifest
		"0707070707070707": archiveReady,
		"1818181818181818": archiveReady,      // archived container named
		"2929292929292929": archiveIncomplete, // stopped around archiving the container
	} {
		if states[id].State != want {
			t.Errorf("archive %s: %+v, want %s", id, states[id], want)
		}
	}
	if len(states) != 7 {
		t.Errorf("listed archives: %+v", states)
	}
	if b := states["b2b2b2b2b2b2b2b2"]; b.HasInstance || !b.HasBaseTemplate {
		t.Errorf("incomplete archive flags not recomputed: %+v", b)
	}
	for _, dir := range []string{emptyStaging, emptyFolder} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("empty leftover %s not removed: %v", dir, err)
		}
	}

	// Incomplete archives are never restored, but can be deleted.
	if err := s.restoreDeviceArchive("b2b2b2b2b2b2b2b2"); err == nil {
		t.Fatal("an incomplete archive was restored")
	}
	w := desktopRequestForTest(s, "POST", "/api/environment/device-reset/delete-archive", []byte(`{"kind":"archive","id":"b2b2b2b2b2b2b2b2"}`))
	if w.Code != 200 {
		t.Fatalf("delete incomplete archive: %d %s", w.Code, w.Body.String())
	}
	data, _ := json.Marshal(s.listDeviceResetArchives())
	if strings.Contains(string(data), "b2b2b2b2b2b2b2b2") {
		t.Fatal("deleted incomplete archive still listed")
	}
}

// fakeArchivedContainers: archived containers by archive ID, and whether a
// current container exists.
type fakeArchivedContainers struct {
	present map[string]bool
	err     error
	deleted []string
	current bool
	// afterRestore runs once a restore has renamed a container back.
	afterRestore func()
}

func (f *fakeArchivedContainers) CurrentIdentity(context.Context) (*guestidentity.Identity, error) {
	if !f.current {
		return nil, f.err
	}
	return &guestidentity.Identity{Hostname: "current-host"}, f.err
}

func (f *fakeArchivedContainers) ArchiveCurrent(_ context.Context, id string) (string, error) {
	if f.err != nil || !f.current {
		return "", errors.Join(f.err, errors.New("no current container"))
	}
	f.current = false
	f.present[id] = true
	return id, nil
}

func (f *fakeArchivedContainers) RestoreArchive(_ context.Context, id string) error {
	if f.err != nil {
		return f.err
	}
	if !f.present[id] {
		return errors.New("未找到对应的旧容器归档")
	}
	delete(f.present, id)
	f.current = true
	if f.afterRestore != nil {
		f.afterRestore()
	}
	return nil
}

func (f *fakeArchivedContainers) HasArchive(_ context.Context, id string) (bool, error) {
	return f.present[id], f.err
}

func (f *fakeArchivedContainers) DeleteArchive(_ context.Context, id string) error {
	if f.err != nil {
		return f.err
	}
	f.deleted = append(f.deleted, id)
	delete(f.present, id)
	return nil
}

func containerProfileForTest(t *testing.T, s *Server, engine *fakeArchivedContainers) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(s.profile, "container.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	s.deviceReset.archivedContainers = func() (archivedContainers, error) { return engine, nil }
}

// A container rebuild stopped between archiving the old container and
// writing its name leaves the container under the archive's ID: recovery
// finds it there, and a delete removes it (审查 N3). A manifest that names a
// container the engine does not have holds the profile alone (审查 N3a).
func TestStartupRecoversArchivedContainerByID(t *testing.T) {
	s := testServer(t)
	engine := &fakeArchivedContainers{present: map[string]bool{
		"3a3a3a3a3a3a3a3a": true, "4b4b4b4b4b4b4b4b": true, "5c5c5c5c5c5c5c5c": true, "7e7e7e7e7e7e7e7e": true, "1a1a1a1a1a1a1a1a": true,
	}}
	containerProfileForTest(t, s, engine)
	writeStagingArchive(t, s, deviceResetArchive{ID: "3a3a3a3a3a3a3a3a"}, "guest-profile.json")
	containerOnly := writeStagingArchive(t, s, deviceResetArchive{ID: "4b4b4b4b4b4b4b4b"})
	writeStagingArchive(t, s, deviceResetArchive{ID: "5c5c5c5c5c5c5c5c", State: archiveStaging, RuntimeKind: "container"}, "guest-profile.json")
	writeStagingArchive(t, s, deviceResetArchive{ID: "6d6d6d6d6d6d6d6d", State: archiveStaging, RuntimeKind: "container",
		HasGuestProfile: true}, "guest-profile.json")
	writeStagingArchive(t, s, deviceResetArchive{ID: "1a1a1a1a1a1a1a1a", State: archiveStaging, RuntimeKind: "container",
		HasGuestProfile: true, ContainerArchiveID: "1a1a1a1a1a1a1a1a"}, "guest-profile.json")
	writeStagingArchive(t, s, deviceResetArchive{ID: "2b2b2b2b2b2b2b2b", State: archiveStaging, RuntimeKind: "container",
		HasGuestProfile: true, ContainerArchiveID: "2b2b2b2b2b2b2b2b"}, "guest-profile.json")
	namedEmpty := writeStagingArchive(t, s, deviceResetArchive{ID: "c0c0c0c0c0c0c0c0", State: archiveStaging, RuntimeKind: "container",
		ContainerArchiveID: "c0c0c0c0c0c0c0c0"})
	writeStagingArchive(t, s, deviceResetArchive{ID: "d1d1d1d1d1d1d1d1"}, "guest-profile.json")
	writeStagingArchive(t, s, deviceResetArchive{ID: "7e7e7e7e7e7e7e7e"}, "lima-instance")
	emptyFolder := writeStagingArchive(t, s, deviceResetArchive{ID: "8f8f8f8f8f8f8f8f"})

	s.recoverDeviceResetArchives()

	states := map[string]deviceResetArchive{}
	for _, archive := range s.listDeviceResetArchives() {
		states[archive.ID] = archive
	}
	for id, want := range map[string]string{
		"3a3a3a3a3a3a3a3a": archiveReady,      // container and profile, no manifest yet
		"4b4b4b4b4b4b4b4b": archiveReady,      // container alone
		"5c5c5c5c5c5c5c5c": archiveReady,      // staging manifest without the name
		"1a1a1a1a1a1a1a1a": archiveReady,      // named and there
		"6d6d6d6d6d6d6d6d": archiveReady,      // no container under its ID: the profile alone
		"2b2b2b2b2b2b2b2b": archiveReady,      // named, renamed back by a rollback: the profile alone (N3a)
		"d1d1d1d1d1d1d1d1": archiveReady,      // the profile alone, no manifest yet
		"7e7e7e7e7e7e7e7e": archiveIncomplete, // a VM piece in a container archive
	} {
		got := states[id]
		if got.State != want || got.RuntimeKind != "container" {
			t.Errorf("archive %s: %+v, want %s", id, got, want)
		}
		if wantName := map[bool]string{true: id}[engine.present[id]]; got.ContainerArchiveID != wantName {
			t.Errorf("archive %s names container %q, want %q", id, got.ContainerArchiveID, wantName)
		}
		if wantProfile := id != "4b4b4b4b4b4b4b4b" && id != "7e7e7e7e7e7e7e7e"; got.HasGuestProfile != wantProfile {
			t.Errorf("archive %s profile = %v, want %v", id, got.HasGuestProfile, wantProfile)
		}
	}
	if len(states) != 8 {
		t.Errorf("listed archives: %+v", states)
	}
	if _, err := os.Stat(containerOnly); err != nil {
		t.Errorf("container-only archive folder removed: %v", err)
	}
	for _, dir := range []string{emptyFolder, namedEmpty} {
		if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("leftover holding nothing not removed: %s %v", dir, err)
		}
	}

	// An incomplete archive takes its container along; one holding the
	// profile alone leaves containers alone.
	for _, id := range []string{"7e7e7e7e7e7e7e7e", "2b2b2b2b2b2b2b2b"} {
		w := desktopRequestForTest(s, "POST", "/api/environment/device-reset/delete-archive", []byte(`{"kind":"archive","id":"`+id+`"}`))
		if w.Code != 200 {
			t.Fatalf("delete %s: %d %s", id, w.Code, w.Body.String())
		}
	}
	if strings.Join(engine.deleted, ",") != "7e7e7e7e7e7e7e7e" {
		t.Errorf("containers deleted: %v", engine.deleted)
	}
}

// An engine that cannot answer leaves an archive without a container name
// incomplete and kept, stops its delete until it answers, and leaves a named
// one as its manifest says.
func TestStartupKeepsArchiveWhenEngineDoesNotAnswer(t *testing.T) {
	s := testServer(t)
	engine := &fakeArchivedContainers{err: errors.New("engine down")}
	containerProfileForTest(t, s, engine)
	empty := writeStagingArchive(t, s, deviceResetArchive{ID: "a0a0a0a0a0a0a0a0"})
	writeStagingArchive(t, s, deviceResetArchive{ID: "b1b1b1b1b1b1b1b1"}, "guest-profile.json")
	writeStagingArchive(t, s, deviceResetArchive{ID: "e2e2e2e2e2e2e2e2", State: archiveStaging, RuntimeKind: "container",
		HasGuestProfile: true, ContainerArchiveID: "e2e2e2e2e2e2e2e2"}, "guest-profile.json")

	s.recoverDeviceResetArchives()

	states := map[string]deviceResetArchive{}
	for _, archive := range s.listDeviceResetArchives() {
		states[archive.ID] = archive
	}
	for id, want := range map[string]string{
		"a0a0a0a0a0a0a0a0": archiveIncomplete,
		"b1b1b1b1b1b1b1b1": archiveIncomplete,
		"e2e2e2e2e2e2e2e2": archiveReady,
	} {
		if states[id].State != want {
			t.Errorf("archive %s: %+v, want %s", id, states[id], want)
		}
	}
	if e := states["e2e2e2e2e2e2e2e2"]; e.ContainerArchiveID != "e2e2e2e2e2e2e2e2" {
		t.Errorf("named archive lost its container name: %+v", e)
	}
	if _, err := os.Stat(empty); err != nil {
		t.Errorf("unchecked empty archive removed: %v", err)
	}
	body := []byte(`{"kind":"archive","id":"a0a0a0a0a0a0a0a0"}`)
	if w := desktopRequestForTest(s, "POST", "/api/environment/device-reset/delete-archive", body); w.Code == 200 {
		t.Fatal("deleted while the engine could not remove the container")
	}
	if _, err := os.Stat(empty); err != nil {
		t.Errorf("archive folder gone after a failed container delete: %v", err)
	}
	engine.err = nil
	if w := desktopRequestForTest(s, "POST", "/api/environment/device-reset/delete-archive", body); w.Code != 200 {
		t.Fatalf("delete after the engine answers: %d %s", w.Code, w.Body.String())
	}
	if len(engine.deleted) != 1 || engine.deleted[0] != "a0a0a0a0a0a0a0a0" {
		t.Errorf("containers deleted: %v", engine.deleted)
	}
}

func writeCurrentProfileForTest(t *testing.T, s *Server, content string) string {
	t.Helper()
	path := filepath.Join(s.profile, guestprofile.Filename)
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func readFileForTest(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// An archive holding a container's profile alone (a rollback renamed the
// container back first) restores: the profile goes back, the current one is
// kept as an archive, and no container moves.
func TestRestoreProfileOnlyContainerArchive(t *testing.T) {
	s := testServer(t)
	engine := &fakeArchivedContainers{present: map[string]bool{}, current: true}
	containerProfileForTest(t, s, engine)
	s.deviceReset.stopEnv = func(context.Context) error { return nil }
	s.deviceReset.startEnv = func(bool) error { return nil }
	profile := writeCurrentProfileForTest(t, s, "new")
	archiveDir := writeStagingArchive(t, s, deviceResetArchive{ID: "ab12ab12ab12ab12", State: archiveReady, CreatedAt: 1, RuntimeKind: "container",
		HasGuestProfile: true}, "guest-profile.json")

	noted := keepImportNote(t, s)
	if err := s.restoreDeviceArchive("ab12ab12ab12ab12"); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if !noted() {
		t.Error("the container stayed, the notes of its packages did not")
	}
	if got := readFileForTest(t, profile); got != "old" {
		t.Fatalf("profile after restore: %q", got)
	}
	if _, err := os.Stat(archiveDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("restored archive still there: %v", err)
	}
	left := s.listDeviceResetArchives()
	if len(left) != 1 || left[0].State != archiveReady || !left[0].HasGuestProfile || left[0].ContainerArchiveID != "" {
		t.Fatalf("the replaced profile was not kept alone: %+v", left)
	}
	if got := readFileForTest(t, filepath.Join(s.deviceResetArchivesRoot(), left[0].ID, "guest-profile.json")); got != "new" {
		t.Fatalf("kept profile: %q", got)
	}
	if !engine.current || len(engine.present) != 0 {
		t.Fatalf("a container moved: %+v", engine)
	}
}

// A restore stopped after the container went back but before its profile
// did leaves the archive holding the profile alone, restorable; the swap
// holds the replaced container and profile (审查 N3b).
func TestRestoreStoppedAfterContainerKeepsProfile(t *testing.T) {
	s := testServer(t)
	engine := &fakeArchivedContainers{present: map[string]bool{"cd34cd34cd34cd34": true}, current: true}
	containerProfileForTest(t, s, engine)
	s.deviceReset.stopEnv = func(context.Context) error { return nil }
	s.deviceReset.startEnv = func(bool) error { return nil }
	profile := writeCurrentProfileForTest(t, s, "new")
	writeStagingArchive(t, s, deviceResetArchive{ID: "cd34cd34cd34cd34", State: archiveReady, CreatedAt: 1, RuntimeKind: "container",
		HasGuestProfile: true, ContainerArchiveID: "cd34cd34cd34cd34"}, "guest-profile.json")

	// Cage lite stops right after the rename back.
	engine.afterRestore = runtime.Goexit
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.restoreDeviceArchive("cd34cd34cd34cd34")
	}()
	<-done
	engine.afterRestore = nil
	if len(s.listDeviceResetArchives()) != 0 {
		t.Fatalf("archives listed while the restore was half done: %+v", s.listDeviceResetArchives())
	}

	s.recoverDeviceResetArchives()

	archives := map[string]deviceResetArchive{}
	for _, archive := range s.listDeviceResetArchives() {
		archives[archive.ID] = archive
	}
	original := archives["cd34cd34cd34cd34"]
	if original.State != archiveReady || original.ContainerArchiveID != "" || !original.HasGuestProfile {
		t.Fatalf("original archive after the stop: %+v", original)
	}
	delete(archives, "cd34cd34cd34cd34")
	if len(archives) != 1 {
		t.Fatalf("swap archive not recovered: %+v", archives)
	}
	for id, swap := range archives {
		if swap.State != archiveReady || swap.ContainerArchiveID != id || !swap.HasGuestProfile {
			t.Fatalf("swap archive: %+v", swap)
		}
	}

	// Restoring it again finishes the job: the old profile goes back.
	if err := s.restoreDeviceArchive("cd34cd34cd34cd34"); err != nil {
		t.Fatalf("restore of the recovered archive: %v", err)
	}
	if got := readFileForTest(t, profile); got != "old" {
		t.Fatalf("profile after the second restore: %q", got)
	}
}

// A restore that fails before anything moved leaves the archive ready, not
// staging.
func TestRestoreFailureLeavesArchiveReady(t *testing.T) {
	s := testServer(t)
	engine := &fakeArchivedContainers{present: map[string]bool{"ef56ef56ef56ef56": true}, current: true}
	containerProfileForTest(t, s, engine)
	s.deviceReset.stopEnv = func(context.Context) error { return nil }
	s.deviceReset.startEnv = func(bool) error { return nil }
	profile := writeCurrentProfileForTest(t, s, "new")
	writeStagingArchive(t, s, deviceResetArchive{ID: "ef56ef56ef56ef56", State: archiveReady, CreatedAt: 1, RuntimeKind: "container",
		HasGuestProfile: true, ContainerArchiveID: "ef56ef56ef56ef56"}, "guest-profile.json")
	// No current container, and the archived one cannot be renamed back.
	engine.current = false
	failing := &failingRestoreContainers{fakeArchivedContainers: engine}
	s.deviceReset.archivedContainers = func() (archivedContainers, error) { return failing, nil }

	if err := s.restoreDeviceArchive("ef56ef56ef56ef56"); err == nil {
		t.Fatal("restore succeeded with a failing engine")
	}
	left := s.listDeviceResetArchives()
	if len(left) != 1 || left[0].ID != "ef56ef56ef56ef56" || left[0].State != archiveReady || left[0].ContainerArchiveID != "ef56ef56ef56ef56" || !left[0].HasGuestProfile {
		t.Fatalf("archives after a failed restore: %+v", left)
	}
	if got := readFileForTest(t, profile); got != "new" {
		t.Fatalf("current profile after a failed restore: %q", got)
	}
}

// failingRestoreContainers fails every restore of an archived container.
type failingRestoreContainers struct {
	*fakeArchivedContainers
}

func (f *failingRestoreContainers) RestoreArchive(context.Context, string) error {
	return errors.New("engine refused the rename")
}

// limaRestoreForTest sets up a current Lima environment ("new" in every
// piece) and a ready archive of an old one ("old"): the places and the
// archive's ID.
func limaRestoreForTest(t *testing.T, s *Server) (map[string]string, string) {
	t.Helper()
	s.deviceReset.stopEnv = func(context.Context) error { return nil }
	s.deviceReset.startEnv = func(bool) error { return nil }
	instName := s.archiveInstanceName(&deviceResetArchive{})
	places := s.limaPiecePlaces(instName)
	for name, place := range places {
		path := place
		if name == "lima-instance" || name == "lima-base" {
			path = filepath.Join(place, "marker.txt")
		}
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("new"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	id := "ab12ab12ab12ab12"
	writeStagingArchive(t, s, deviceResetArchive{ID: id, State: archiveReady, CreatedAt: 1, RuntimeKind: "qemu", InstanceName: instName,
		HasInstance: true, HasBaseTemplate: true, HasBaseVersion: true, HasBaseBuiltBy: true, HasGuestProfile: true},
		"lima-instance", "lima-base", "base-version", "base-built-by", "guest-profile.json")
	return places, id
}

// limaPieceContent reads a piece at path: "" when it is not there.
func limaPieceContent(name, path string) string {
	if name == "lima-instance" || name == "lima-base" {
		path = filepath.Join(path, "marker.txt")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// stopRestoreAfter runs a restore of id and stops it, as a closed or killed
// Cage lite would, right after the move named at.
func stopRestoreAfter(t *testing.T, s *Server, id, at string) {
	t.Helper()
	reached := false
	s.deviceReset.afterRestoreMove = func(name string) {
		if name == at {
			reached = true
			runtime.Goexit()
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = s.restoreDeviceArchive(id)
	}()
	<-done
	s.deviceReset.afterRestoreMove = nil
	if !reached {
		t.Fatalf("the restore never moved %s", at)
	}
}

func archivesByID(s *Server) map[string]deviceResetArchive {
	out := map[string]deviceResetArchive{}
	for _, archive := range s.listDeviceResetArchives() {
		out[archive.ID] = archive
	}
	return out
}

// A Lima restore stopped while it was still moving the current environment
// aside (审查 N3c): startup puts that environment back and the archive is
// whole and ready again, so nothing is split across two archives.
func TestLimaRestoreStoppedBeforeTheArchiveMovedPutsTheEnvironmentBack(t *testing.T) {
	s := testServer(t)
	places, id := limaRestoreForTest(t, s)
	stopRestoreAfter(t, s, id, "current:lima-base")
	if len(s.listDeviceResetArchives()) != 0 {
		t.Fatalf("archives listed while the restore was half done: %+v", s.listDeviceResetArchives())
	}

	s.recoverDeviceResetArchives()

	for name, place := range places {
		if got := limaPieceContent(name, place); got != "new" {
			t.Fatalf("%s after startup: %q", name, got)
		}
	}
	archives := archivesByID(s)
	original := archives[id]
	if len(archives) != 1 || original.State != archiveReady || len(original.InPlace) != 0 || original.RestoreSwap != "" ||
		!original.HasInstance || !original.HasBaseTemplate || !original.HasBaseVersion || !original.HasBaseBuiltBy || !original.HasGuestProfile {
		t.Fatalf("archives after startup: %+v", archives)
	}
	if err := s.restoreDeviceArchive(id); err != nil {
		t.Fatalf("restore after startup: %v", err)
	}
	for name, place := range places {
		if got := limaPieceContent(name, place); got != "old" {
			t.Fatalf("%s after the restore: %q", name, got)
		}
	}
}

// Stopped after some of the archive's pieces went back: the archive names
// them in InPlace and stays ready, the swap folder is a ready archive of the
// replaced environment, and restoring the archive again finishes the job.
func TestLimaRestoreStoppedHalfwayFinishesOnTheNextRestore(t *testing.T) {
	s := testServer(t)
	places, id := limaRestoreForTest(t, s)
	stopRestoreAfter(t, s, id, "archive:lima-base")

	s.recoverDeviceResetArchives()

	archives := archivesByID(s)
	original := archives[id]
	if original.State != archiveReady || !slices.Equal(original.InPlace, []string{"lima-instance", "lima-base"}) ||
		original.HasInstance || original.HasBaseTemplate || !original.HasBaseVersion || !original.HasBaseBuiltBy || !original.HasGuestProfile {
		t.Fatalf("original archive after startup: %+v", original)
	}
	delete(archives, id)
	if len(archives) != 1 {
		t.Fatalf("swap archive not recovered: %+v", archives)
	}
	var swapID string
	for sid, swap := range archives {
		swapID = sid
		if swap.State != archiveReady || !swap.HasInstance || !swap.HasBaseTemplate || !swap.HasBaseVersion || !swap.HasBaseBuiltBy || !swap.HasGuestProfile {
			t.Fatalf("swap archive after startup: %+v", swap)
		}
	}

	if err := s.restoreDeviceArchive(id); err != nil {
		t.Fatalf("restore after startup: %v", err)
	}
	for name, place := range places {
		if got := limaPieceContent(name, place); got != "old" {
			t.Fatalf("%s after the second restore: %q", name, got)
		}
	}
	archives = archivesByID(s)
	if _, ok := archives[swapID]; len(archives) != 1 || !ok {
		t.Fatalf("archives after the second restore: %+v", archives)
	}
	swapDir := filepath.Join(s.deviceResetArchivesRoot(), swapID)
	for _, piece := range (&deviceResetArchive{}).archivePieces() {
		if got := limaPieceContent(piece.name, filepath.Join(swapDir, piece.name)); got != "new" {
			t.Fatalf("replaced environment's %s: %q", piece.name, got)
		}
	}
}

// Stopped after the last piece went back: the restore was done but for its
// bookkeeping. The emptied archive goes away and the swap folder is ready.
func TestLimaRestoreStoppedAfterTheLastPieceKeepsTheSwap(t *testing.T) {
	s := testServer(t)
	places, id := limaRestoreForTest(t, s)
	stopRestoreAfter(t, s, id, "archive:guest-profile.json")

	s.recoverDeviceResetArchives()

	for name, place := range places {
		if got := limaPieceContent(name, place); got != "old" {
			t.Fatalf("%s after startup: %q", name, got)
		}
	}
	archives := archivesByID(s)
	if _, ok := archives[id]; ok || len(archives) != 1 {
		t.Fatalf("archives after startup: %+v", archives)
	}
	for _, swap := range archives {
		if swap.State != archiveReady || !swap.HasInstance || !swap.HasGuestProfile {
			t.Fatalf("swap archive after startup: %+v", swap)
		}
	}
}

// A restore that fails part way puts everything back at once and leaves the
// archive ready, not staging; an archive missing a piece it names is refused
// before anything moves.
func TestLimaRestoreFailureLeavesArchiveReady(t *testing.T) {
	s := testServer(t)
	places, id := limaRestoreForTest(t, s)
	archiveDir := filepath.Join(s.deviceResetArchivesRoot(), id)
	// Moving the base template back is refused, after the instance went back.
	previous := renameForDeviceReset
	renameForDeviceReset = func(src, dst string) error {
		if src == filepath.Join(archiveDir, "lima-base") {
			return errors.New("rename refused")
		}
		return previous(src, dst)
	}
	err := s.restoreDeviceArchive(id)
	renameForDeviceReset = previous
	if err == nil {
		t.Fatal("restore with a refused move succeeded")
	}
	archives := archivesByID(s)
	original := archives[id]
	if len(archives) != 1 || original.State != archiveReady || original.RestoreSwap != "" || len(original.InPlace) != 0 ||
		!original.HasInstance || !original.HasBaseTemplate {
		t.Fatalf("archives after the failed restore: %+v", archives)
	}
	for name, place := range places {
		if got := limaPieceContent(name, place); got != "new" {
			t.Fatalf("%s after the failed restore: %q", name, got)
		}
	}

	// An archive missing a piece it names is refused before anything moves.
	if err := os.Remove(filepath.Join(archiveDir, "base-version")); err != nil {
		t.Fatal(err)
	}
	stopped := false
	s.deviceReset.stopEnv = func(context.Context) error { stopped = true; return nil }
	want := "恢复旧环境失败，原因是归档里缺少模板标记。解决建议：删除归档。"
	if err := s.restoreDeviceArchive(id); err == nil || err.Error() != want || stopped {
		t.Fatalf("restore of an archive missing a piece: %v, stopped=%v", err, stopped)
	}
	if err := os.Remove(filepath.Join(archiveDir, "guest-profile.json")); err != nil {
		t.Fatal(err)
	}
	want = "恢复旧环境失败，原因是归档里缺少模板标记等 2 项。解决建议：删除归档。"
	if err := s.restoreDeviceArchive(id); err == nil || err.Error() != want || stopped {
		t.Fatalf("restore of an archive missing two pieces: %v, stopped=%v", err, stopped)
	}
}
