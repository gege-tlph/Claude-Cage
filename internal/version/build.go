package version

import "runtime/debug"

// Build describes this executable, independent of any checkout on the host.
type Build struct {
	Version  string `json:"version"`
	Commit   string `json:"commit,omitempty"`
	Modified bool   `json:"modified"`
}

// Commit names the source commit of a build made from a copy without git
// metadata (-X …/internal/version.Commit=<hash>, CAGE_BUILD_COMMIT in the
// Windows build scripts). The toolchain's vcs.revision wins when present.
var Commit string

func CurrentBuild() Build {
	b := Build{Version: Version, Commit: Commit}
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, setting := range info.Settings {
			switch setting.Key {
			case "vcs.revision":
				b.Commit = setting.Value
			case "vcs.modified":
				b.Modified = setting.Value == "true"
			}
		}
	}
	return b
}
