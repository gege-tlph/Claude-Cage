package cli

import (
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
const (
	buildStartFile = "cage-start-failed"
	buildNotBooted = "not-booted"
	buildNotUsable = "not-usable"
	minBootFreeGiB = 1
)

// buildDidNotBoot: the last start of the unfinished base in dir found no
// system on its disk that comes up. Another start would only wait it out.
func buildDidNotBoot(dir string) bool {
	b, _ := os.ReadFile(filepath.Join(dir, buildStartFile))
	return strings.TrimSpace(string(b)) == buildNotBooted
}

// noteBuildStart keeps how a start of the unfinished base in dir ended, and
// reports whether its disk is to be given up: nothing came up from it, or the
// system came up unusable for the second time. With the host's disk full a
// guest also stops without a word, and a new base would fare no better: that
// start says nothing.
func noteBuildStart(dir string, err error) bool {
	path := filepath.Join(dir, buildStartFile)
	switch {
	case err == nil:
		// The finished base is a copy of this folder.
		_ = os.Remove(path)
	case !roomToBoot(dir):
	case errors.Is(err, vm.ErrGuestNotBooted):
		_ = os.WriteFile(path, []byte(buildNotBooted+"\n"), 0o600)
		return true
	case errors.Is(err, vm.ErrGuestNotUsable):
		_, statErr := os.Stat(path)
		_ = os.WriteFile(path, []byte(buildNotUsable+"\n"), 0o600)
		return statErr == nil
	}
	return false
}

// freeGiB is a variable for tests.
var freeGiB = host.FreeGiB

func roomToBoot(dir string) bool {
	free, ok := freeGiB(dir)
	return !ok || free >= minBootFreeGiB
}
