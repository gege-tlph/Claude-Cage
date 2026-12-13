package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testBrowserFileID = "34e399c1-78fe-4cf1-93b0-d7fef431b211"

func TestBrowserUploadExplicitOriginal(t *testing.T) {
	s := testServer(t)
	s.ready = true
	var uploaded []byte
	s.browserControl = browserClientForTest(t, s, browserTransport(func(r *http.Request) (*http.Response, error) {
		body := `{"uploads":[{"id":"` + testBrowserFileID + `"}]}`
		if r.Method == "POST" {
			uploaded, _ = io.ReadAll(r.Body)
			body = `{"ok":true}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}))
	data := []byte("opaque media with GPS=31.23;country=CN")
	path := "/api/browser/files/uploads/" + testBrowserFileID + "?name=clip.mkv&allow_unclean=true"
	call := func(name string, payload []byte) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", s.origin+name, bytes.NewReader(payload))
		r.Host = "localhost:17777"
		r.Header.Set("Origin", s.origin)
		r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		return w
	}
	if w := call(path, data); w.Code != 422 || uploaded != nil {
		t.Fatal("query parameter bypassed stored consent")
	}
	s.preferences.TransferAllowUnclean = true
	w := call(path, data)
	if w.Code != 200 || w.Header().Get("X-Cage-Metadata-Warning") == "" || !bytes.Equal(uploaded, data) {
		t.Fatal("explicit original bytes or warning missing")
	}
	w = call("/api/browser/files/uploads/"+testBrowserFileID+"?name=photo.jpg", browserJPEGWithMetadata(t))
	if w.Code != 200 || bytes.Contains(uploaded, []byte("GPSLatitude")) {
		t.Fatal("consent skipped supported format cleaning")
	}
}

func TestBrowserUploadStreamsOnlyToLiveChooser(t *testing.T) {
	s := testServer(t)
	s.ready = true
	s.credentials.Token = "guest-token"
	data := bytes.Repeat([]byte{0, 1, 255, 0, 127}, 1<<18)
	posts := 0
	s.browserControl = browserClientForTest(t, s, browserTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer guest-token" {
			t.Fatal("missing guest authentication")
		}
		body := `{"uploads":[{"id":"` + testBrowserFileID + `"}]}`
		if r.Method == "POST" {
			posts++
			if r.URL.Path != "/upload-file" || r.URL.Query().Get("id") != testBrowserFileID || r.URL.Query().Get("name") != "参考附件.bin" {
				t.Fatal("wrong upload target", r.URL)
			}
			got, err := io.ReadAll(r.Body)
			if err != nil || !bytes.Equal(got, data) {
				t.Fatal("binary bytes changed", err)
			}
			body = `{"ok":true}`
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}))
	call := func(origin string, auth bool, name string, size int64) int {
		r := httptest.NewRequest("POST", s.origin+"/api/browser/files/uploads/"+testBrowserFileID+"?name="+name, bytes.NewReader(data))
		r.Host = "localhost:17777"
		r.Header.Set("Origin", origin)
		r.ContentLength = size
		if auth {
			r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
		}
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		return w.Code
	}
	if code := call(s.origin, false, "video.mp4", int64(len(data))); code != 401 {
		t.Fatal(code)
	}
	if code := call("https://example.com", true, "video.mp4", int64(len(data))); code != 403 {
		t.Fatal(code)
	}
	if code := call(s.origin, true, "../private", 1); code != 400 {
		t.Fatal(code)
	}
	if code := call(s.origin, true, "video.mp4", browserFileLimit+1); code != 413 {
		t.Fatal(code)
	}
	if code := call(s.origin, true, "video.mp4", int64(len(data))); code != 422 {
		t.Fatal("unsupported video was accepted", code)
	}
	if posts != 0 {
		t.Fatal("rejected stream reached guest")
	}
	if code := call(s.origin, true, "%E5%8F%82%E8%80%83%E9%99%84%E4%BB%B6.bin", int64(len(data))); code != 200 || posts != 1 {
		t.Fatal(code, posts)
	}
}

func browserJPEGWithMetadata(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 2, 2))
	img.Set(0, 0, color.RGBA{255, 0, 0, 255})
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, img, nil); err != nil {
		t.Fatal(err)
	}
	data := encoded.Bytes()
	payload := []byte("Exif\x00\x00GPSLatitude=31.23;OffsetTimeOriginal=+08:00;Language=zh-CN")
	segment := []byte{0xFF, 0xE1, byte((len(payload) + 2) >> 8), byte((len(payload) + 2) & 0xFF)}
	segment = append(segment, payload...)
	out := append([]byte{}, data[:2]...)
	out = append(out, segment...)
	out = append(out, data[2:]...)
	return out
}

func TestBrowserUploadRemovesMetadata(t *testing.T) {
	s := testServer(t)
	s.ready = true
	s.credentials.Token = "guest-token"
	original := browserJPEGWithMetadata(t)
	var uploaded []byte
	s.browserControl = browserClientForTest(t, s, browserTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer guest-token" {
			t.Fatal("missing guest authentication")
		}
		if r.Method == "GET" {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"uploads":[{"id":"` + testBrowserFileID + `"}]}`))}, nil
		}
		if r.URL.Path != "/upload-file" || r.URL.Query().Get("name") != "photo.jpg" {
			t.Fatal("wrong upload target", r.URL)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if r.ContentLength != int64(len(body)) {
			t.Fatal("upload length does not match cleaned body")
		}
		uploaded = body
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"ok":true}`))}, nil
	}))
	r := httptest.NewRequest("POST", s.origin+"/api/browser/files/uploads/"+testBrowserFileID+"?name=photo.jpg", bytes.NewReader(original))
	r.Host = "localhost:17777"
	r.Header.Set("Origin", s.origin)
	r.ContentLength = int64(len(original))
	r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if bytes.Equal(uploaded, original) || bytes.Contains(uploaded, []byte("GPSLatitude")) || bytes.Contains(uploaded, []byte("zh-CN")) {
		t.Fatal("metadata survived browser upload")
	}
	if _, err := jpeg.Decode(bytes.NewReader(uploaded)); err != nil {
		t.Fatal("cleaned JPEG is invalid", err)
	}
}

type failedDownloadReader struct{}

func (failedDownloadReader) Read([]byte) (int, error) { return 0, errors.New("interrupted") }

func TestSaveDownloadNeverPublishesPartialOrClobbersOnFailure(t *testing.T) {
	directory := t.TempDir()
	path := filepath.Join(directory, "video.mp4")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, reader := range []io.Reader{failedDownloadReader{}, strings.NewReader("short")} {
		if err := saveDownloadedStream(path, reader, 100); err == nil {
			t.Fatal("partial save accepted")
		}
		got, _ := os.ReadFile(path)
		if string(got) != "original" {
			t.Fatal("original overwritten")
		}
	}
	data := bytes.Repeat([]byte{0, 255, 77}, 1<<19)
	if err := saveDownloadedStream(path, bytes.NewReader(data), int64(len(data))); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, data) {
		t.Fatal("saved content changed")
	}
	files, _ := filepath.Glob(filepath.Join(directory, ".cage-download-*.part"))
	if len(files) != 0 {
		t.Fatal("partial files retained")
	}
}

func TestSavedDownloadLocationSurvivesDefaultSnapshot(t *testing.T) {
	profile := t.TempDir()
	chosen := SavedDownload{ID: testBrowserFileID, Name: "movie.mp4", Path: filepath.Join(t.TempDir(), "movie.mp4")}
	if err := rememberDownload(profile, chosen, false); err != nil {
		t.Fatal(err)
	}
	fallback := chosen
	fallback.Path = filepath.Join(t.TempDir(), "fallback.mp4")
	if err := rememberDownload(profile, fallback, true); err != nil {
		t.Fatal(err)
	}
	got, err := readSavedDownload(profile, testBrowserFileID)
	if err != nil || got.Path != chosen.Path {
		t.Fatal("chosen destination lost", err)
	}
	if _, err := readSavedDownload(profile, "../outside"); err == nil {
		t.Fatal("path escape accepted")
	}
}

func TestSavedDownloadTargetSurvivesSaveAsAndIsListed(t *testing.T) {
	s := testServer(t)
	const desktopID = "769fca45-8026-44bc-8952-79a4501f6998"
	const legacyID = "61c716bb-5e8f-4a32-b872-cfa099a695ef"
	directory := t.TempDir()
	if err := rememberDownload(s.profile, SavedDownload{Target: "browser", ID: testBrowserFileID, Name: "page.pdf", Path: filepath.Join(directory, "page.pdf")}, true); err != nil {
		t.Fatal(err)
	}
	const instance = "bbbbbbbbbbbbbbbbbbbbbbbb"
	if err := rememberDownload(s.profile, SavedDownload{Target: "desktop", Desktop: instance, ID: desktopID, Name: "report.docx", Path: filepath.Join(directory, "report.docx")}, true); err != nil {
		t.Fatal(err)
	}
	// A rewrite that does not name the producing service or Desktop keeps
	// the record's.
	chosen := filepath.Join(directory, "另存报告.docx")
	if err := rememberDownload(s.profile, SavedDownload{ID: desktopID, Name: "另存报告.docx", Path: chosen}, false); err != nil {
		t.Fatal(err)
	}
	got, err := readSavedDownload(s.profile, desktopID)
	if err != nil || got.Target != "desktop" || got.Desktop != instance || got.Path != chosen {
		t.Fatal("Save As lost the record's target or Desktop", got, err)
	}
	// A default save after it changes nothing.
	if err := rememberDownload(s.profile, SavedDownload{Target: "browser", ID: desktopID, Name: "report.docx", Path: filepath.Join(directory, "report.docx")}, true); err != nil {
		t.Fatal(err)
	}
	if got, _ = readSavedDownload(s.profile, desktopID); got.Target != "desktop" || got.Desktop != instance || got.Path != chosen {
		t.Fatal("a first-only write replaced the record", got)
	}
	// A record written before the field existed is read unchanged.
	legacy := map[string]any{"id": legacyID, "name": "old.zip", "path": filepath.Join(directory, "old.zip"), "saved_at": time.Now().UTC()}
	if err := writePrivate(savedDownloadPath(s.profile, legacyID), legacy); err != nil {
		t.Fatal(err)
	}
	if got, err = readSavedDownload(s.profile, legacyID); err != nil || got.Target != "" {
		t.Fatal("legacy record", got, err)
	}

	// With the environment stopped the list still names each record's
	// service and Desktop.
	s.ready = false
	w := request(s, "GET", "/api/browser/files/saved", "", "", true)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var listed []map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	targets, desktops := map[string]any{}, map[string]any{}
	for _, item := range listed {
		targets[item["id"].(string)] = item["target"]
		desktops[item["id"].(string)] = item["desktop"]
	}
	if len(listed) != 3 || targets[testBrowserFileID] != "browser" || targets[desktopID] != "desktop" || desktops[desktopID] != instance {
		t.Fatal("saved list targets", w.Body.String())
	}
	if desktops[testBrowserFileID] != nil {
		t.Fatal("a browser record named a Desktop", w.Body.String())
	}
	if value, ok := targets[legacyID]; !ok || value != nil || desktops[legacyID] != nil {
		t.Fatal("legacy record listed with a target", w.Body.String())
	}
	// The download's own record names its service and Desktop too.
	w = request(s, "GET", "/api/browser/files/downloads/"+desktopID, "", "", true)
	var info browserDownloadInfo
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &info) != nil || info.Target != "desktop" || info.Desktop != instance || info.State != "saved" {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestDownloadListRemovalSticksAndKeepsFiles(t *testing.T) {
	s := testServer(t)
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = writePrivate(filepath.Join(s.profile, "environment.json"), map[string]string{"directory": directory}); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(directory, "Downloads"), 0700); err != nil {
		t.Fatal(err)
	}
	const (
		taken = testBrowserFileID
		kept  = "34e399c1-78fe-4cf1-93b0-d7fef431b221"
		gone  = "34e399c1-78fe-4cf1-93b0-d7fef431b222"
		desk  = "34e399c1-78fe-4cf1-93b0-d7fef431b223"
	)
	downloaded := func(name string, write bool) string {
		path := filepath.Join(directory, "Downloads", name)
		if write {
			if err := os.WriteFile(path, []byte(name), 0600); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	for _, record := range []SavedDownload{
		{Target: "browser", ID: taken, Name: "video.mp4", Path: downloaded("video.mp4", true)},
		{Target: "browser", ID: kept, Name: "kept.pdf", Path: downloaded("kept.pdf", true)},
		{Target: "browser", ID: gone, Name: "gone.zip", Path: downloaded("gone.zip", false)},
		{Target: "desktop", Desktop: "default", ID: desk, Name: "desk.docx", Path: downloaded("desk.docx", true)},
	} {
		if err = rememberDownload(s.profile, record, true); err != nil {
			t.Fatal(err)
		}
	}
	saved := func() map[string]map[string]any {
		w := request(s, "GET", "/api/browser/files/saved", "", "", true)
		var list []map[string]any
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		byID := map[string]map[string]any{}
		for _, item := range list {
			byID[item["id"].(string)] = item
		}
		return byID
	}
	// A file no longer where it was saved is listed as missing (已删除).
	listed := saved()
	if len(listed) != 4 || listed[gone]["missing"] != true || listed[kept]["missing"] != nil {
		t.Fatal("missing files", listed)
	}
	remove := func(body string) *httptest.ResponseRecorder {
		return request(s, "POST", "/api/browser/files/remove", s.origin, body, true)
	}
	for _, body := range []string{`{"target":"other","ids":["` + taken + `"]}`, `{"target":"browser","ids":["../x"]}`, `{"target":"browser","ids":[]}`} {
		if w := remove(body); w.Code != 400 {
			t.Fatal(body, w.Code, w.Body.String())
		}
	}
	// Off the browser's list: the records go, the files stay.
	w := remove(`{"target":"browser","ids":["` + taken + `","` + gone + `"]}`)
	var removed removedDownloads
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &removed) != nil || len(removed.Browser) != 2 || len(removed.Desktop) != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err = os.Stat(savedDownloadPath(s.profile, taken)); !os.IsNotExist(err) {
		t.Fatal("the record stayed", err)
	}
	if _, err = os.Stat(downloaded("video.mp4", false)); err != nil {
		t.Fatal("removing from the list deleted the file", err)
	}
	if listed = saved(); listed[taken] != nil || listed[gone] != nil || listed[kept] == nil || listed[desk] == nil {
		t.Fatal("saved list after removal", listed)
	}
	// The environment's next report of it records nothing again.
	snapshot, _ := json.Marshal(map[string]any{"tabs": []any{}, "downloads": []browserDownloadInfo{{ID: taken, Name: "video.mp4", State: "saved", Path: guestPath(downloaded("video.mp4", false))}}})
	if _, err = s.browserStateForHost(snapshot); err != nil {
		t.Fatal(err)
	}
	if _, err = readSavedDownload(s.profile, taken); err == nil {
		t.Fatal("a removed download was recorded again")
	}
	// Another list's removal leaves this list's record.
	if w = remove(`{"target":"desktop","ids":["` + kept + `"]}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, err = readSavedDownload(s.profile, kept); err != nil || saved()[kept] == nil {
		t.Fatal("the Desktop's list took a browser record", err)
	}
	// A Desktop's download: off its list, recorded nothing again.
	if w = remove(`{"target":"desktop","ids":["` + desk + `"]}`); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	item := map[string]any{"id": desk, "name": "desk.docx", "state": "saved", "desktop": "default",
		"path": strings.TrimRight(guestPath(s.environmentDir()), "/") + "/Downloads/desk.docx"}
	s.rememberDesktopDownloads(map[string]any{"downloads": []any{item}})
	if _, err = readSavedDownload(s.profile, desk); err == nil {
		t.Fatal("a removed Desktop download was recorded again")
	}
	if item["path"] != downloaded("desk.docx", false) || item["state"] != "saved" {
		t.Fatal("the Desktop's download lost its place", item)
	}
	w = request(s, "GET", "/api/browser/files/removed", "", "", true)
	removed = removedDownloads{}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &removed) != nil ||
		strings.Join(removed.Browser, ",") != taken+","+gone || strings.Join(removed.Desktop, ",") != kept+","+desk {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestDownloadListRemovalKeepsTheNewest(t *testing.T) {
	profile := t.TempDir()
	id := func(n int) string { return fmt.Sprintf("%08x-0000-4000-8000-000000000000", n) }
	for start := 0; start < 1200; start += 400 {
		ids := []string{}
		for n := start; n < start+400; n++ {
			ids = append(ids, id(n))
		}
		if _, err := removeDownloads(profile, "desktop", ids); err != nil {
			t.Fatal(err)
		}
	}
	removed := readRemovedDownloads(profile)
	if len(removed.Desktop) != removedDownloadsLimit || removed.Desktop[0] != id(200) || !removed.has("desktop", id(1199)) || removed.has("browser", id(1199)) {
		t.Fatal(len(removed.Desktop), removed.Desktop[0])
	}
	if _, err := removeDownloads(profile, "browser", make([]string, 501)); err == nil {
		t.Fatal("an oversized removal accepted")
	}
}

func TestSavedDownloadDesktopOnlyForValidDesktops(t *testing.T) {
	for _, c := range []struct{ target, desktop, want string }{
		{"desktop", "default", "default"},
		{"desktop", "bbbbbbbbbbbbbbbbbbbbbbbb", "bbbbbbbbbbbbbbbbbbbbbbbb"},
		{"desktop", "../default", ""},
		{"desktop", "BBBBBBBBBBBBBBBBBBBBBBBB", ""},
		{"desktop", "", ""},
		{"browser", "default", ""},
		{"", "default", ""},
	} {
		if got := downloadDesktop(c.target, c.desktop); got != c.want {
			t.Errorf("downloadDesktop(%q, %q) = %q, want %q", c.target, c.desktop, got, c.want)
		}
	}
}

func TestCompletedDownloadsRemainAvailableAfterVMStops(t *testing.T) {
	s := testServer(t)
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = writePrivate(filepath.Join(s.profile, "environment.json"), map[string]string{"directory": directory}); err != nil {
		t.Fatal(err)
	}
	if err = os.Mkdir(filepath.Join(directory, "Downloads"), 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "Downloads", "video.mp4")
	data := []byte{0, 1, 255, 0, 127}
	if err = os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	snapshot, _ := json.Marshal(map[string]any{"tabs": []any{}, "downloads": []browserDownloadInfo{{ID: testBrowserFileID, Name: "video.mp4", State: "saved", Path: guestPath(path)}}})
	if _, err = s.browserStateForHost(snapshot); err != nil {
		t.Fatal(err)
	}
	if record, err := readSavedDownload(s.profile, testBrowserFileID); err != nil || record.Target != "browser" {
		t.Fatal("browser download recorded without its target", record, err)
	}
	s.ready = false
	route := "/api/browser/files/downloads/" + testBrowserFileID + "/content"
	w := request(s, "GET", route, "", "", true)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatal(w.Code, w.Body.String())
	}
	s.account.lock()
	if w = request(s, "GET", route, "", "", true); w.Code != 423 {
		t.Fatal("locked file read accepted")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	reader := cancelableDownload{ReadSeeker: bytes.NewReader(data), ctx: ctx}
	if _, err = reader.Read(make([]byte, 16)); !errors.Is(err, context.Canceled) {
		t.Fatal("canceled file read continued", err)
	}
}

func TestNativeSaveUsesAuthenticatedControllerAndPersistsChosenPath(t *testing.T) {
	s := testServer(t)
	lock, err := openControllerLock(s.profile, os.O_CREATE|os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := lockController(lock); err != nil {
		t.Fatal(err)
	}
	defer unlockController(lock)
	server := httptest.NewServer(s.handler())
	defer server.Close()
	endpoint, _ := url.Parse(server.URL)
	port, _ := strconv.Atoi(endpoint.Port())
	s.origin = "http://localhost:" + endpoint.Port()
	if err := writePrivate(filepath.Join(s.profile, "control.json"), controlFile{Port: port, Token: s.token, PID: os.Getpid()}); err != nil {
		t.Fatal(err)
	}
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(directory, "source.mp4")
	destination := filepath.Join(directory, "另存视频.mp4")
	data := bytes.Repeat([]byte{0, 255, 42, 77}, 1<<18)
	if err = os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err = rememberDownload(s.profile, SavedDownload{Target: "desktop", Desktop: "default", ID: testBrowserFileID, Name: "source.mp4", Path: source}, false); err != nil {
		t.Fatal(err)
	}
	result, err := BrowserFile(s.configPath, "save", testBrowserFileID, destination)
	if err != nil || result.Path != destination || result.Target != "desktop" || result.Desktop != "default" {
		t.Fatal(result, err)
	}
	saved, _ := os.ReadFile(destination)
	original, _ := os.ReadFile(source)
	if !bytes.Equal(saved, data) || !bytes.Equal(original, data) {
		t.Fatal("save changed source or bytes")
	}
	record, err := readSavedDownload(s.profile, testBrowserFileID)
	if err != nil || record.Path != destination || record.Target != "desktop" || record.Desktop != "default" {
		t.Fatal("chosen path, target or Desktop not persisted", record, err)
	}
	s.account.lock()
	refused := filepath.Join(directory, "locked.mp4")
	if _, err = BrowserFile(s.configPath, "save", testBrowserFileID, refused); err == nil {
		t.Fatal("locked native export accepted")
	}
	if _, err = os.Stat(refused); !os.IsNotExist(err) {
		t.Fatal("locked export wrote a file")
	}
}
