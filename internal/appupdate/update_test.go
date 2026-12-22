package appupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/appupdate/catalog"
	"github.com/Lee-xeo/Claude-Cage/internal/host"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

func fixtureRelease(v string, pre bool) release {
	return release{Tag: "v" + v, Prerelease: pre, Assets: []asset{{Name: "Cage-" + v + "-macos-arm64.dmg", URL: "https://github.com/" + repository + "/releases/download/v" + v + "/Cage-" + v + "-macos-arm64.dmg", Size: 3, Digest: "sha256:" + strings.Repeat("a", 64), State: "uploaded"}}}
}
func TestReleaseSelectionPreservesChannelsAndNumericPrereleases(t *testing.T) {
	rs := []release{fixtureRelease("0.2.0-alpha.9", true), fixtureRelease("0.2.0-alpha.10", true), fixtureRelease("0.1.0", false)}
	c, err := catalog.Select(rs, "0.2.0-alpha.1", "darwin", "arm64")
	if err != nil || c == nil || c.Version != "0.2.0-alpha.10" {
		t.Fatalf("selected %#v: %v", c, err)
	}
	rs = append(rs, fixtureRelease("0.2.0", false), fixtureRelease("0.3.0-alpha.1", true))
	c, err = catalog.Select(rs, "0.1.0", "darwin", "arm64")
	if err != nil || c == nil || c.Version != "0.2.0" {
		t.Fatalf("stable channel %#v: %v", c, err)
	}
	if c, err = catalog.Select(rs, "0.3.0", "darwin", "arm64"); err != nil || c != nil {
		t.Fatalf("downgrade: %#v %v", c, err)
	}
}

// An Intel Mac takes only the amd64 package; a release that published no
// Intel package is skipped rather than offering the Apple Silicon one.
func TestIntelMacSelectsOnlyItsOwnPackage(t *testing.T) {
	intel := func(v string) release {
		r := fixtureRelease(v, false)
		name := "Cage-" + v + "-macos-amd64.dmg"
		r.Assets = append(r.Assets, asset{Name: name, URL: "https://github.com/" + repository + "/releases/download/v" + v + "/" + name, Size: 3, Digest: "sha256:" + strings.Repeat("b", 64), State: "uploaded"})
		return r
	}
	c, err := catalog.Select([]release{intel("0.2.0"), fixtureRelease("0.3.0", false)}, "0.1.0", "darwin", "amd64")
	if err != nil || c == nil || c.Version != "0.2.0" || c.Archive.Name != "Cage-0.2.0-macos-amd64.dmg" {
		t.Fatalf("Intel Mac selected %#v: %v", c, err)
	}
	if c, err = catalog.Select([]release{intel("0.2.0")}, "0.1.0", "darwin", "arm64"); err != nil || c == nil || c.Archive.Name != "Cage-0.2.0-macos-arm64.dmg" {
		t.Fatalf("Apple Silicon selected %#v: %v", c, err)
	}
}

func TestRejectReleaseAssetOutsideRepositoryOrOversize(t *testing.T) {
	for _, mutate := range []func(*release){
		func(r *release) { r.Assets[0].URL = "https://evil.example/Cage.dmg" },
		func(r *release) { r.Assets[0].URL = "https://github.com/Other/App/releases/download/v0.2.0/Cage.dmg" },
		func(r *release) { r.Assets[0].Size = maxArchive + 1 },
		func(r *release) { r.Tag = "v../../malicious" },
		func(r *release) { r.Draft = true },
		func(r *release) { r.Assets[0].Digest = "" },
	} {
		r := fixtureRelease("0.2.0", false)
		mutate(&r)
		if c, err := catalog.Select([]release{r}, "0.1.0", "darwin", "arm64"); err != nil || c != nil {
			t.Fatalf("accepted %#v: %v", c, err)
		}
	}
}
func TestRedirectPolicyRejectsCredentialsAndHostLookalikes(t *testing.T) {
	for _, raw := range []string{"http://github.com/" + repository + "/releases/download/v1/a", "https://github.com.evil.example/a", "https://github.com@evil.example/a", "https://github.com:8443/" + repository + "/releases/download/v1/a", "https://evil.githubusercontent.com/a", "https://release-assets.githubusercontent.com.evil.example/a", "file:///tmp/Cage.app"} {
		u, _ := url.Parse(raw)
		if allowedURL(u, true) {
			t.Fatal("accepted", raw)
		}
	}
	u, _ := url.Parse("https://release-assets.githubusercontent.com/github-production-release-asset/a?signature=private")
	if !allowedURL(u, true) || allowedURL(u, false) {
		t.Fatal("CDN must be accepted only after a trusted asset redirect")
	}
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func responseClient(body string, status int) *http.Client {
	return &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1, Request: r}, nil
	})}
}
func TestDownloadVerifiesSizeDigestAndPrivateFile(t *testing.T) {
	content := "Cage archive"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(content)))
	a := fixtureRelease("0.2.0", false).Assets[0]
	a.Size = int64(len(content))
	downloadBackoff = 0
	for _, tc := range []struct {
		name, body, hash string
		ok               bool
	}{{"valid", content, digest, true}, {"hash", content, strings.Repeat("a", 64), false}, {"oversize", content + "x", digest, false}, {"short", content[:3], digest, false}} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "Cage.dmg")
			var received int64
			err := download(context.Background(), responseClient(tc.body, 200), a, tc.hash, path, func(n int64) { received = n }, func() {})
			if tc.ok {
				b, e := os.ReadFile(path)
				if err != nil || e != nil || string(b) != content || received != a.Size {
					t.Fatalf("download %q %v %v %d", b, err, e, received)
				}
				if host.CheckPrivateFile(path) != nil {
					t.Fatal("public file")
				}
			} else {
				if err == nil {
					t.Fatal("invalid download passed")
				}
				if _, e := os.Stat(path); !os.IsNotExist(e) {
					t.Fatal("invalid archive retained")
				}
			}
		})
	}
}
func TestChecksumListMustAgreeAndBelongToSameRelease(t *testing.T) {
	r := fixtureRelease("0.2.0", false)
	a := r.Assets[0]
	c := candidate{Version: "0.2.0", Archive: a, Checksums: asset{Name: "SHA256SUMS", URL: "https://github.com/" + repository + "/releases/download/v0.2.0/SHA256SUMS"}}
	valid := strings.Repeat("a", 64) + "  " + a.Name + "\n"
	if _, err := releaseDigest(context.Background(), responseClient(valid, 200), c); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{strings.Repeat("b", 64) + "  " + a.Name, valid + valid, "invalid"} {
		if _, err := releaseDigest(context.Background(), responseClient(body, 200), c); err == nil {
			t.Fatal("invalid list passed")
		}
	}
	c.Checksums.URL = "https://github.com/" + repository + "/releases/download/v0.1.0/SHA256SUMS"
	if _, err := releaseDigest(context.Background(), responseClient(valid, 200), c); err == nil {
		t.Fatal("cross-version list passed")
	}
}
func TestPrivateReleaseAndMissingProxyDoNotReportCurrent(t *testing.T) {
	// Keep this failure test independent of the host's actual network settings.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	t.Setenv("NO_PROXY", "")
	t.Setenv("no_proxy", "")
	if _, _, err := findRelease(context.Background(), responseClient(`{"message":"Not Found"}`, 404), "0.1.0"); err == nil || !strings.Contains(err.Error(), "HTTP 404") {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if code := Run(filepath.Join(t.TempDir(), "config.json"), []string{"check"}, &output); code == 0 || strings.Contains(output.String(), `"phase":"current"`) {
		t.Fatal(code, output.String())
	}
}

// 0.3.4 was published for Windows only, and 0.3.3 on a Mac called itself the
// latest version. The desktop shells read this line.
func TestCheckNamesANewerReleaseWithoutAnInstaller(t *testing.T) {
	platform := map[string]string{"darwin": "Mac", "windows": "Windows", "linux": "Linux"}[runtime.GOOS]
	if _, err := catalog.Select(nil, "0.3.3", runtime.GOOS, runtime.GOARCH); err != nil {
		t.Skip(err)
	}
	saved := version.Version
	t.Cleanup(func() { version.Version = saved })
	version.Version = "0.3.3"
	for _, tc := range []struct{ tag, want string }{
		{"v0.3.4", `{"phase":"manual","currentVersion":"0.3.3","latestVersion":"0.3.4","message":"这个版本没有 ` + platform + ` 安装包。","retryAt":""}`},
		{"v0.3.3", `{"phase":"current","currentVersion":"0.3.3","message":"已是当前更新通道的最新版本","retryAt":""}`},
		{"v0.3.2", `{"phase":"current","currentVersion":"0.3.3","message":"已是当前更新通道的最新版本","retryAt":""}`},
	} {
		state, selected, err := checkRelease(context.Background(), responseClient(`{"tag_name":"`+tc.tag+`","assets":[]}`, 200))
		line, _ := json.Marshal(state)
		if err != nil || selected != nil || string(line) != tc.want {
			t.Errorf("%s: %s %+v %v", tc.tag, line, selected, err)
		}
	}
	// An earlier release may have an installer for this computer: the list is
	// asked then, and only then. Without its answer the newest is still news.
	name := "Cage-0.3.5-" + map[string]string{"darwin/arm64": "macos-arm64.dmg", "darwin/amd64": "macos-amd64.dmg", "windows/amd64": "windows-amd64-setup.exe", "linux/amd64": "linux-amd64.deb"}[runtime.GOOS+"/"+runtime.GOARCH]
	installable := release{Tag: "v0.3.5", Assets: []asset{{Name: name, URL: "https://github.com/" + repository + "/releases/download/v0.3.5/" + name, Size: 3, Digest: "sha256:" + strings.Repeat("a", 64), State: "uploaded"}}}
	for _, tc := range []struct {
		latest       release
		list         int
		phase, found string
		asked        string
	}{
		{release{Tag: "v0.3.6"}, 200, "available", "0.3.5", "github.com,api.github.com"},
		{release{Tag: "v0.3.5"}, 200, "available", "0.3.5", "github.com,api.github.com"},
		{release{Tag: "v0.3.6"}, 503, "manual", "0.3.6", "github.com,api.github.com"},
		{installable, 200, "available", "0.3.5", "github.com"},
		{release{Tag: "v0.3.3"}, 200, "current", "", "github.com"},
	} {
		var asked []string
		client := aboutClient(t, func(r *http.Request) (int, any) {
			asked = append(asked, r.URL.Host)
			if r.URL.Host == "github.com" {
				return 200, tc.latest
			}
			return tc.list, []release{{Tag: "v0.3.6"}, installable}
		})
		state, _, err := checkRelease(context.Background(), client)
		if err != nil || state.Phase != tc.phase || state.LatestVersion != tc.found || strings.Join(asked, ",") != tc.asked {
			t.Errorf("latest %s, list %d: %+v asked %v %v", tc.latest.Tag, tc.list, state, asked, err)
		}
	}
	// The release has an installer, only not one that can be checked.
	if got := skippedMessage(catalog.Skipped{Version: "0.3.4"}); strings.Contains(got, "没有") || !strings.Contains(got, "安装包信息不完整或有误") {
		t.Error(got)
	}
}
