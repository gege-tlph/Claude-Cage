package catalog

import (
	"encoding/json"
	"strings"
	"testing"
)

// The assets of a Cage lite release, as GitHub's releases API lists them.
// An installed 0.2.0 must find 0.2.1 there; drafts and prereleases stay
// invisible to it.
func TestSelectCageLiteWindowsRelease(t *testing.T) {
	base := "https://github.com/" + Repository + "/releases/download/"
	asset := func(tag, name string, size int64) map[string]any {
		return map[string]any{"name": name, "browser_download_url": base + tag + "/" + name, "size": size, "state": "uploaded", "digest": "sha256:" + "ab"}
	}
	raw, err := json.Marshal([]map[string]any{
		{"tag_name": "v0.2.2", "draft": true, "prerelease": false, "assets": []any{asset("v0.2.2", "Cage-0.2.2-windows-amd64-setup.exe", 400<<20)}},
		{"tag_name": "v0.2.2-rc.1", "draft": false, "prerelease": true, "assets": []any{asset("v0.2.2-rc.1", "Cage-0.2.2-rc.1-windows-amd64-setup.exe", 400<<20)}},
		{"tag_name": "v0.2.1", "draft": false, "prerelease": false, "assets": []any{
			asset("v0.2.1", "Cage-0.2.1-windows-amd64-setup.exe", 424<<20),
			asset("v0.2.1", "SHA256SUMS", 900),
			asset("v0.2.1", "cage-lite-signing.cer", 1086),
			asset("v0.2.1", "mihomo-v1.19.33-source.tar.gz", 1<<20),
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var releases []Release
	if err := json.Unmarshal(raw, &releases); err != nil {
		t.Fatal(err)
	}
	got, err := Select(releases, "0.2.0", "windows", "amd64")
	if err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Version != "0.2.1" || got.Archive.Name != "Cage-0.2.1-windows-amd64-setup.exe" || got.Checksums.Name != "SHA256SUMS" {
		t.Fatalf("installed 0.2.0 does not select the 0.2.1 installer: %+v", got)
	}
	if again, err := Select(releases, "0.2.1", "windows", "amd64"); err != nil || again != nil {
		t.Fatalf("0.2.1 is offered to itself or to a draft/prerelease: %+v %v", again, err)
	}
}

// The manifest scripts/release-manifest.mjs writes (this one is its output for
// two small files) is one release as the API lists it: an installed 0.2.2
// selects it and checks the archive against its SHA256SUMS.
func TestSelectFromReleaseManifest(t *testing.T) {
	const manifest = `{
  "tag_name": "v0.2.3",
  "draft": false,
  "prerelease": false,
  "assets": [
    {
      "name": "Cage-0.2.3-windows-amd64-setup.exe",
      "browser_download_url": "https://github.com/gege-tlph/Claude-Cage/releases/download/v0.2.3/Cage-0.2.3-windows-amd64-setup.exe",
      "size": 15,
      "digest": "sha256:e34210a6de4f653edf588301431c3d69a633638cbf587345cc50a7fed9f38f4c",
      "state": "uploaded"
    },
    {
      "name": "SHA256SUMS",
      "browser_download_url": "https://github.com/gege-tlph/Claude-Cage/releases/download/v0.2.3/SHA256SUMS",
      "size": 189,
      "digest": "sha256:6bfb9f7e0c0e76c719bd5308ca9e23b1d440751ff485430da29ee3bc86ae2807",
      "state": "uploaded"
    },
    {
      "name": "cage-lite-signing.cer",
      "browser_download_url": "https://github.com/gege-tlph/Claude-Cage/releases/download/v0.2.3/cage-lite-signing.cer",
      "size": 4,
      "digest": "sha256:06298432e8066b29e2223bcc23aa9504b56ae508fabf3435508869b9c3190e22",
      "state": "uploaded"
    }
  ]
}`
	const sums = "e34210a6de4f653edf588301431c3d69a633638cbf587345cc50a7fed9f38f4c *Cage-0.2.3-windows-amd64-setup.exe\n" +
		"06298432e8066b29e2223bcc23aa9504b56ae508fabf3435508869b9c3190e22 *cage-lite-signing.cer\n"
	var release Release
	if err := json.Unmarshal([]byte(manifest), &release); err != nil {
		t.Fatal(err)
	}
	c, err := Select([]Release{release}, "0.2.2", "windows", "amd64")
	if err != nil || c == nil || c.Version != "0.2.3" || c.Archive.Name != "Cage-0.2.3-windows-amd64-setup.exe" || c.Checksums.Name != "SHA256SUMS" {
		t.Fatalf("%+v %v", c, err)
	}
	if digest, err := c.SHA256([]byte(sums)); err != nil || digest != "e34210a6de4f653edf588301431c3d69a633638cbf587345cc50a7fed9f38f4c" {
		t.Fatalf("%s %v", digest, err)
	}
	if c, err := Select([]Release{release}, "0.2.3", "windows", "amd64"); err != nil || c != nil {
		t.Fatalf("the installed version was offered: %+v %v", c, err)
	}
}

// published is release version with the named files, as the manifest lists it.
func published(version string, names ...string) Release {
	r := Release{Tag: "v" + version}
	for _, name := range append(names, "SHA256SUMS") {
		r.Assets = append(r.Assets, Asset{
			Name: name, URL: "https://github.com/" + Repository + "/releases/download/v" + version + "/" + name,
			Size: 900, Digest: "sha256:" + strings.Repeat("a", 64), State: "uploaded",
		})
	}
	return r
}

// 0.3.4 was published for Windows only: 0.3.3 on another computer is not the
// latest version, and there is nothing to install.
func TestNewestSkippedNamesThePlatformWithoutAnInstaller(t *testing.T) {
	windows := published("0.3.4", "Cage-0.3.4-windows-amd64-setup.exe", "Cage-0.3.4-windows-amd64-update.exe")
	silicon := published("0.3.4", "Cage-0.3.4-windows-amd64-setup.exe", "Cage-0.3.4-macos-arm64.dmg")
	intel := published("0.3.4", "Cage-0.3.4-macos-amd64.dmg")
	for _, tc := range []struct {
		name, os, arch string
		release        Release
		missing        string
	}{
		{"Intel Mac", "darwin", "amd64", windows, "Mac"},
		{"Apple Silicon Mac", "darwin", "arm64", windows, "Mac"},
		{"Linux", "linux", "amd64", windows, "Linux"},
		{"Android", "android", "arm64", windows, "Android"},
		{"Windows", "windows", "amd64", intel, "Windows"},
		{"no files at all", "darwin", "amd64", Release{Tag: "v0.3.4"}, "Mac"},
		// Only the other kind of Mac has an installer.
		{"Intel Mac beside Apple Silicon", "darwin", "amd64", silicon, "Intel Mac"},
		{"Apple Silicon Mac beside Intel", "darwin", "arm64", intel, "Apple Silicon Mac"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releases := []Release{tc.release}
			if c, err := Select(releases, "0.3.3", tc.os, tc.arch); err != nil || c != nil {
				t.Fatalf("selected %+v: %v", c, err)
			}
			if got := NewestSkipped(releases, "0.3.3", tc.os, tc.arch); got == nil || *got != (Skipped{Version: "0.3.4", Missing: tc.missing}) {
				t.Fatalf("skipped %+v, want one without an installer for %s", got, tc.missing)
			}
			if got := NewestSkipped(releases, "0.3.4", tc.os, tc.arch); got != nil {
				t.Fatalf("the running version was named as a newer one: %+v", got)
			}
		})
	}
}

// A release whose installer Select refuses does have one.
func TestNewestSkippedTellsARefusedInstallerFromNone(t *testing.T) {
	for name, damage := range map[string]func(*Release){
		"address":           func(r *Release) { r.Assets[0].URL = "https://example.com/" + r.Assets[0].Name },
		"checksums address": func(r *Release) { r.Assets[1].URL = "https://example.com/SHA256SUMS" },
		"no digest":         func(r *Release) { r.Assets = r.Assets[:1]; r.Assets[0].Digest = "" },
		"empty":             func(r *Release) { r.Assets[0].Size = 0 },
		"too large":         func(r *Release) { r.Assets[0].Size = MaxArchive + 1 },
		"still uploading":   func(r *Release) { r.Assets[0].State = "starter" },
	} {
		t.Run(name, func(t *testing.T) {
			releases := []Release{published("0.3.4", "Cage-0.3.4-macos-amd64.dmg")}
			if c, err := Select(releases, "0.3.3", "darwin", "amd64"); err != nil || c == nil {
				t.Fatalf("the undamaged release is not offered: %+v %v", c, err)
			}
			damage(&releases[0])
			if c, err := Select(releases, "0.3.3", "darwin", "amd64"); err != nil || c != nil {
				t.Fatalf("selected %+v: %v", c, err)
			}
			if got := NewestSkipped(releases, "0.3.3", "darwin", "amd64"); got == nil || *got != (Skipped{Version: "0.3.4"}) {
				t.Fatalf("skipped %+v", got)
			}
		})
	}
}

func TestNewestSkippedFollowsTheChannel(t *testing.T) {
	draft, prerelease := published("0.5.0"), published("0.4.0-rc.1")
	draft.Draft, prerelease.Prerelease = true, true
	releases := []Release{published("0.3.4"), draft, prerelease, published("0.3.5"), published("0.4.0-rc.2"), {Tag: "0.6.0"}, {Tag: "v1"}, published("0.3.3")}
	for current, want := range map[string]string{
		"0.3.3": "0.3.5", "0.3.4": "0.3.5", "0.3.5": "", "0.9.0": "",
		"0.3.5-rc.1": "0.4.0-rc.2", "0.4.0-rc.1": "0.4.0-rc.2", "0.4.0-rc.2": "",
	} {
		got := NewestSkipped(releases, current, "darwin", "arm64")
		if want == "" && got != nil || want != "" && (got == nil || got.Version != want) {
			t.Errorf("%s: skipped %+v, want %q", current, got, want)
		}
	}
}

func TestSelectOffersAnOlderReleaseWithAnInstaller(t *testing.T) {
	releases := []Release{published("0.3.5", "Cage-0.3.5-windows-amd64-setup.exe"), published("0.3.4", "Cage-0.3.4-macos-arm64.dmg")}
	for range 2 {
		if c, err := Select(releases, "0.3.3", "darwin", "arm64"); err != nil || c == nil || c.Version != "0.3.4" {
			t.Fatalf("selected %+v: %v", c, err)
		}
		releases[0], releases[1] = releases[1], releases[0]
	}
}
