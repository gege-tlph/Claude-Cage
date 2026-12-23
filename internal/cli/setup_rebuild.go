package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/vm"
)

// An unfinished base holds nothing of the user's, so it can always be built
// again, but what it installed so far took long to download. A resumed setup
// therefore gives it up only for what its own start shows of the system on
// its disk (vm.ErrGuestNotBooted, vm.ErrGuestNotUsable), at most once in a
// setup. A stop, a lost process, a power loss, and a start that the host or
// the network failed leave it as it is.

// rebuildNotice is said when an unfinished base is given up; the workbench
// reads it (setup_progress.go there).
const rebuildNotice = "The unfinished base VM does not start: building it again..."

// buildStartFile, in the unfinished base's folder, is what its last failed
// start showed, gone once a start succeeds. Bases that earlier versions
// began have none.
//
// buildFirmwareOnly is kept while a start still goes on, in case the setup is
// ended before it knows more: a try showed the guest's firmware and no
// kernel. It gives nothing up. The next start goes straight to the try that
// decides.
const (
	buildStartFile    = "cage-start-failed"
	buildNotBooted    = "not-booted"
	buildNotUsable    = "not-usable"
	buildFirmwareOnly = "firmware-only"
	minBootFreeGiB    = 1
)

func buildStartRecord(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, buildStartFile))
	return strings.TrimSpace(string(b))
}

func recordBuildStart(dir, record string) {
	_ = os.WriteFile(filepath.Join(dir, buildStartFile), []byte(record+"\n"), 0o600)
}

// resumedStart makes the start under ctx one of the unfinished base in dir.
// After a start that failed or was cut short, the next one goes without a
// direct display: one that hangs would else count against the disk again, and
// the base can go on being installed without it.
func resumedStart(ctx context.Context, dir string) context.Context {
	return vm.WithResumedBase(ctx, vm.ResumedBase{
		Plain: buildStartRecord(dir) != "",
		FirmwareOnly: func() {
			// An earlier start's record counts for more.
			if buildStartRecord(dir) == "" && roomToBoot(dir) {
				recordBuildStart(dir, buildFirmwareOnly)
			}
		},
	})
}

// buildDidNotBoot: the last start of the unfinished base in dir found no
// system on its disk that comes up. Another start would only wait it out.
func buildDidNotBoot(dir string) bool {
	return buildStartRecord(dir) == buildNotBooted
}

// noteBuildStart keeps how a start of the unfinished base in dir ended, and
// reports whether its disk is to be given up: it holds no system, or the
// machine ran and stayed unusable for the second time in a row, the second
// one without a direct display. With the host's disk full a guest also stops
// without a word, and a new base would fare no better: that start says
// nothing.
func noteBuildStart(dir string, err error) bool {
	switch {
	case err == nil:
		// The finished base is a copy of this folder.
		_ = os.Remove(filepath.Join(dir, buildStartFile))
	case !roomToBoot(dir):
	case errors.Is(err, vm.ErrGuestNotBooted):
		recordBuildStart(dir, buildNotBooted)
		return true
	case errors.Is(err, vm.ErrGuestNotUsable):
		again := buildStartRecord(dir) == buildNotUsable
		recordBuildStart(dir, buildNotUsable)
		return again
	}
	return false
}

// freeGiB is a variable for tests.
var freeGiB = host.FreeGiB

func roomToBoot(dir string) bool {
	free, ok := freeGiB(dir)
	return !ok || free >= minBootFreeGiB
}
