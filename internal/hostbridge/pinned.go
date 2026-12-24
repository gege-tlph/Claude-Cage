package hostbridge

import (
	"encoding/json"
	"flag"
	"strings"
	"sync/atomic"
)

// MigrationPlugin is the market's plugin that moves an account, or the
// identity of the environment, between computers.
const MigrationPlugin = "environment-import"

// migrationReleased opens MigrationPlugin to users. While it is false the
// plugin is judged by its engines range alone, as every other one, and so
// is not available.
const migrationReleased = false

// pinnedRelease is the one release of a market plugin this application runs.
type pinnedRelease struct {
	// entry is the release as the plugin list gave it. Its archive is a file
	// name under Market.ArchivePrefix, where earlier releases stay.
	entry MarketEntry
	// content is the PluginDigest of the archive's folder.
	content string
	// engine is the plugin format the release is read as.
	engine string
}

// pinnedReleases are the plugins this application works closely with: it
// takes over a part of what they do and reads the data they pass on, so it
// must know that data's format. Another release, or another content of the
// same release, could change the format unnoticed, and a page would report as
// moved what is not there. Whatever the plugin list offers, the pinned release
// is installed; any other copy is not available.
var pinnedReleases = map[string]pinnedRelease{
	MigrationPlugin: {
		entry: listedRelease(`{
			"name": "environment-import",
			"version": "0.9.1",
			"displayName": "Container Migration",
			"description": "Move device settings or account data, export encrypted packages, and back up or restore an offline disk.",
			"permissions": ["files", "commands"],
			"platforms": ["darwin", "windows", "linux"],
			"categories": ["system", "files"],
			"kind": "host",
			"engines": {"cage": ">=0.2.9"},
			"runtime": "python3",
			"contributes": {
				"mcpServers": [{"id": "importer", "command": ["python3", "-I", "-B", "server.py"]}],
				"views": [{"id": "importer", "title": "\u5bb9\u5668\u8fc1\u79fb", "icon": "icon.png", "entry": "view/index.html", "server": "importer"}]
			},
			"archive": "environment-import-0.9.1.tar.gz",
			"sha256": "438fcbecf40f63d01e99efa5c5d043ed68936cef3a18bad65c976bc29249d21c",
			"bytes": 87317
		}`),
		content: "fbc73d7dc58a1f3b95f472cb9072ed73da7f721dbfdbeda8e0201f03696368d6",
		engine:  "0.2.9",
	},
}

func listedRelease(raw string) MarketEntry {
	var entry MarketEntry
	if err := json.Unmarshal([]byte(raw), &entry); err != nil {
		panic(err)
	}
	return entry
}

// pinnedForTest stands in for migrationReleased and the release in tests.
var pinnedForTest atomic.Pointer[pinnedRelease]

// PinMigrationForTest opens MigrationPlugin with the plugin in dir as its
// release, or with the real one when dir is empty, until the returned function
// is called. Outside a test it panics.
func PinMigrationForTest(dir string) (func(), error) {
	if flag.Lookup("test.v") == nil {
		panic("only a test opens a plugin that is not released")
	}
	release := pinnedReleases[MigrationPlugin]
	if dir != "" {
		manifest, err := LoadManifest(dir)
		if err != nil {
			return nil, err
		}
		if release.content, err = PluginDigest(dir, MigrationPlugin); err != nil {
			return nil, err
		}
		release.entry.Version = manifest.Version
	}
	previous := pinnedForTest.Swap(&release)
	return func() { pinnedForTest.Store(previous) }, nil
}

// pinnedTo is the release name is pinned to, once the plugin is open.
func pinnedTo(name string) (pinnedRelease, bool) {
	release, pinned := pinnedReleases[name]
	if !pinned {
		return pinnedRelease{}, false
	}
	if replaced := pinnedForTest.Load(); replaced != nil {
		return *replaced, true
	}
	return release, migrationReleased
}

// MigrationOpen reports whether MigrationPlugin can be used at all.
func MigrationOpen() bool {
	_, open := pinnedTo(MigrationPlugin)
	return open
}

// runs reports whether m is this release, unchanged.
func (r pinnedRelease) runs(m Manifest) bool {
	return m.content != "" && m.content == r.content && m.Version == r.entry.Version && m.EngineSatisfied(r.engine)
}

// pinned is entry as this application installs it: for a pinned plugin its
// release, under the list's own names and picture, whatever the list offers.
func (m Market) pinned(entry MarketEntry) MarketEntry {
	release, pinned := pinnedTo(entry.Name)
	if !pinned {
		return entry
	}
	listed := entry
	entry = release.entry
	entry.Archive = m.ArchivePrefix + strings.TrimPrefix(entry.Archive, m.ArchivePrefix)
	entry.Author, entry.I18n, entry.Icon, entry.Source = listed.Author, listed.I18n, listed.Icon, listed.Source
	return entry
}
