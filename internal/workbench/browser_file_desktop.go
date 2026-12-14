package workbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/host"
)

// SavedDownload is a download's host copy. Target names the service that
// produced it, "browser" or "desktop", so each download list shows only its
// own; a record written before the field existed has none and counts as the
// browser's. Desktop names the Desktop a "desktop" record came from
// ("default" or an instance's id); one without it counts as the default
// Desktop's.
type SavedDownload struct {
	InstanceID string    `json:"instance_id,omitempty"`
	Target     string    `json:"target,omitempty"`
	Desktop    string    `json:"desktop,omitempty"`
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	Path       string    `json:"path"`
	SavedAt    time.Time `json:"saved_at"`
}

// downloadTarget is the Target a new record gets: the producing service's,
// the browser's when none is known.
func downloadTarget(target string) string {
	if target == "desktop" {
		return "desktop"
	}
	return "browser"
}

// downloadDesktop is the Desktop a new record names: only a Desktop's
// download has one, and only a valid Desktop id is kept.
func downloadDesktop(target, desktop string) string {
	if target != "desktop" || !validDesktopInstance(desktop) {
		return ""
	}
	return desktop
}

func savedDownloadPath(profile, id string) string {
	return filepath.Join(profile, "browser-downloads", id+".json")
}
func readSavedDownload(profile, id string) (SavedDownload, error) {
	var saved SavedDownload
	if !browserFileID.MatchString(id) {
		return saved, errors.New("下载标识无效")
	}
	path := savedDownloadPath(profile, id)
	if err := host.CheckPrivateFile(path); err != nil {
		return saved, err
	}
	f, err := os.Open(path)
	if err != nil {
		return saved, err
	}
	defer f.Close()
	if err = json.NewDecoder(io.LimitReader(f, 16384)).Decode(&saved); err != nil {
		return saved, err
	}
	if saved.ID != id || !filepath.IsAbs(saved.Path) || !browserDownloadName(saved.Name) {
		return saved, errors.New("下载位置记录无效")
	}
	return saved, nil
}

// lockSavedDownloads holds the records' directory for one change, across
// the controller and the native helpers.
func lockSavedDownloads(profile string) (func(), error) {
	directory := filepath.Join(profile, "browser-downloads")
	if err := host.EnsurePrivateDir(directory); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(directory, ".lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	for attempts := 0; ; attempts++ {
		if err = lockController(lock); err == nil {
			break
		}
		if attempts >= 40 {
			lock.Close()
			return nil, errors.New("下载位置正在更新，请重试")
		}
		time.Sleep(25 * time.Millisecond)
	}
	return func() { unlockController(lock); lock.Close() }, nil
}

func rememberDownload(profile string, saved SavedDownload, firstOnly bool) error {
	if !browserFileID.MatchString(saved.ID) {
		return errors.New("下载标识无效")
	}
	unlock, err := lockSavedDownloads(profile)
	if err != nil {
		return err
	}
	defer unlock()
	if previous, readErr := readSavedDownload(profile, saved.ID); readErr == nil {
		if firstOnly {
			return nil
		}
		// A Save As rewrites the record: it stays in its own list even when
		// the caller did not learn the producing service or Desktop.
		if saved.Target == "" {
			saved.Target = previous.Target
		}
		if saved.Desktop == "" && saved.Target == previous.Target {
			saved.Desktop = previous.Desktop
		}
	}
	// A download taken off its list gets no record again from the
	// environment's next report of it.
	if firstOnly && readRemovedDownloads(profile).has(downloadTarget(saved.Target), saved.ID) {
		return nil
	}
	saved.SavedAt = time.Now().UTC()
	return writePrivate(savedDownloadPath(profile, saved.ID), saved)
}

// removedDownloads are the downloads taken off the 下载 lists (从列表移除,
// 清空列表), by the list they were on. The environment keeps its own
// records; the lists leave these out, and a record on this computer goes
// with its download. The newest removedDownloadsLimit of each are kept:
// more than any environment lists.
type removedDownloads struct {
	Browser []string `json:"browser"`
	Desktop []string `json:"desktop"`
}

const removedDownloadsLimit = 1000

func removedDownloadsPath(profile string) string {
	return filepath.Join(profile, "browser-downloads", "removed.json")
}

// readRemovedDownloads: none when the file is missing or unreadable.
func readRemovedDownloads(profile string) removedDownloads {
	removed := removedDownloads{Browser: []string{}, Desktop: []string{}}
	path := removedDownloadsPath(profile)
	if host.CheckPrivateFile(path) != nil {
		return removed
	}
	f, err := os.Open(path)
	if err != nil {
		return removed
	}
	defer f.Close()
	var stored removedDownloads
	if json.NewDecoder(io.LimitReader(f, 256<<10)).Decode(&stored) != nil {
		return removed
	}
	valid := func(ids []string) []string {
		kept := []string{}
		for _, id := range ids {
			if browserFileID.MatchString(id) {
				kept = append(kept, id)
			}
		}
		return kept
	}
	removed.Browser, removed.Desktop = valid(stored.Browser), valid(stored.Desktop)
	return removed
}

// has: whether id was taken off the target's list ("browser" or "desktop").
func (r removedDownloads) has(target, id string) bool {
	if target == "desktop" {
		return slices.Contains(r.Desktop, id)
	}
	return slices.Contains(r.Browser, id)
}

// removeDownloads takes ids off the target's list and drops the records of
// that list's files saved on this computer. The files stay.
func removeDownloads(profile, target string, ids []string) (removedDownloads, error) {
	if target != "browser" && target != "desktop" {
		return removedDownloads{}, errors.New("下载列表无效")
	}
	if len(ids) == 0 || len(ids) > 500 {
		return removedDownloads{}, errors.New("下载标识无效")
	}
	for _, id := range ids {
		if !browserFileID.MatchString(id) {
			return removedDownloads{}, errors.New("下载标识无效")
		}
	}
	unlock, err := lockSavedDownloads(profile)
	if err != nil {
		return removedDownloads{}, err
	}
	defer unlock()
	removed := readRemovedDownloads(profile)
	list := &removed.Browser
	if target == "desktop" {
		list = &removed.Desktop
	}
	for _, id := range ids {
		if !slices.Contains(*list, id) {
			*list = append(*list, id)
		}
	}
	if len(*list) > removedDownloadsLimit {
		*list = (*list)[len(*list)-removedDownloadsLimit:]
	}
	// The list first: a record left by a failure below is still left out.
	if err = writePrivate(removedDownloadsPath(profile), removed); err != nil {
		return removedDownloads{}, err
	}
	for _, id := range ids {
		if record, readErr := readSavedDownload(profile, id); readErr == nil && downloadTarget(record.Target) == target {
			if err = os.Remove(savedDownloadPath(profile, id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return removed, err
			}
		}
	}
	return removed, nil
}

func (s *Server) removedBrowserDownloads(w http.ResponseWriter, r *http.Request) {
	jsonReply(w, readRemovedDownloads(s.profile))
}

func (s *Server) removeBrowserDownloads(w http.ResponseWriter, r *http.Request) {
	serveRemoveDownloads(w, r, s.profile)
}

func serveRemoveDownloads(w http.ResponseWriter, r *http.Request, profile string) {
	var body struct {
		Target string   `json:"target"`
		IDs    []string `json:"ids"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	removed, err := removeDownloads(profile, body.Target, body.IDs)
	if err != nil {
		httpFailure(w, err, 400)
		return
	}
	jsonReply(w, removed)
}
func (s *Server) savedBrowserDownloads(w http.ResponseWriter, r *http.Request) {
	serveSavedDownloads(w, s.profile)
}

func serveSavedDownloads(w http.ResponseWriter, profile string) {
	entries, err := os.ReadDir(filepath.Join(profile, "browser-downloads"))
	if err != nil && !os.IsNotExist(err) {
		http.Error(w, "无法读取已保存的位置", 500)
		return
	}
	// missing: the file is no longer where it was saved (已删除); only the
	// recorded paths are looked at.
	type savedEntry struct {
		SavedDownload
		Missing bool `json:"missing,omitempty"`
	}
	removed := readRemovedDownloads(profile)
	records := []savedEntry{}
	for _, entry := range entries {
		name := entry.Name()
		if len(name) != 41 {
			continue
		}
		if saved, err := readSavedDownload(profile, name[:36]); err == nil && !removed.has(downloadTarget(saved.Target), saved.ID) {
			records = append(records, savedEntry{SavedDownload: saved})
		}
	}
	sort.Slice(records, func(i, j int) bool { return records[i].SavedAt.After(records[j].SavedAt) })
	if len(records) > 100 {
		records = records[:100]
	}
	for i := range records {
		if _, err := os.Stat(records[i].Path); errors.Is(err, fs.ErrNotExist) {
			records[i].Missing = true
		}
	}
	jsonReply(w, records)
}

// BrowserFile is called by native dialogs, which supply the chosen path. HTTP
// clients can stream known downloads but cannot supply an arbitrary host path.
func BrowserFile(configPath, action, id, destination string) (SavedDownload, error) {
	return BrowserFileForConnection(configPath, "", action, id, destination)
}

func BrowserFileForConnection(configPath, connectionID, action, id, destination string) (SavedDownload, error) {
	var result SavedDownload
	if !browserFileID.MatchString(id) || (action != "save" && action != "open" && action != "reveal") {
		return result, errors.New("下载操作无效")
	}
	client, err := connectController(filepath.Dir(configPath))
	if err != nil {
		return result, err
	}
	defer client.close()
	client.client.Timeout = 30 * time.Minute
	status, err := client.openSession()
	if err != nil || status != 200 {
		return result, errors.New("无法连接下载会话")
	}
	connection, err := client.bindConnection(connectionID)
	if err != nil {
		return result, err
	}
	profile := filepath.Dir(configPath)
	if connection.DesktopGateway && connection.Mode == "local" {
		profile = filepath.Dir(profile)
	}
	saveProfile, err := clientDownloadProfile(profile, connection)
	if err != nil {
		return result, err
	}
	var item browserDownloadInfo
	if connection.Mode == "remote" && action != "save" {
		saved, readErr := readSavedDownload(saveProfile, id)
		if readErr != nil || saved.InstanceID != connection.InstanceID {
			return result, errors.New("请先将文件另存为到本机，再打开或显示所在位置")
		}
		result = saved
	} else {
		status, err = client.call("GET", "/api/browser/files/downloads/"+id, nil, &item)
		if err != nil || status != 200 {
			return result, errors.New("下载文件不可用，请确认 Cage lite 已解锁且下载已完成")
		}
		result = SavedDownload{ID: id, Target: item.Target, Desktop: downloadDesktop(item.Target, item.Desktop), Name: item.Name, Path: item.Path}
		if connection.Mode == "remote" {
			result.Path = ""
			result.InstanceID = connection.InstanceID
		}
	}
	if action == "save" {
		if !filepath.IsAbs(destination) || filepath.Base(destination) == "." {
			return result, errors.New("保存位置无效")
		}
		parent, resolveErr := filepath.EvalSymlinks(filepath.Dir(destination))
		if resolveErr != nil {
			return result, errors.New("所选保存文件夹已不可用")
		}
		destination = filepath.Join(parent, filepath.Base(destination))
		request, _ := http.NewRequest("GET", client.origin+"/api/browser/files/downloads/"+id+"/content", nil)
		request.Header.Set("Origin", client.origin)
		client.client.Timeout = 30 * time.Minute
		response, err := client.client.Do(request)
		if err != nil {
			return result, errors.New("无法读取下载文件，请重试")
		}
		defer response.Body.Close()
		if response.StatusCode != 200 {
			// An export's refusal names its cause (desktop_app_export.go).
			if message, _ := io.ReadAll(io.LimitReader(response.Body, 4096)); item.State == "export" && len(bytes.TrimSpace(message)) > 0 {
				return result, errors.New(string(bytes.TrimSpace(message)))
			}
			return result, errors.New("下载源文件已不可用，请从原网页重新下载")
		}
		if err = saveDownloadedStream(destination, response.Body, response.ContentLength); err != nil {
			return result, err
		}
		result.Path = destination
		result.Name = filepath.Base(destination)
		// An application's data export is no browser download: it is not
		// listed with them.
		if item.State == "export" {
			return result, nil
		}
		if err = rememberDownload(saveProfile, result, false); err != nil {
			return result, err
		}
	} else {
		file, err := openDownloadedFile(result.Path)
		if err != nil {
			return result, errors.New("文件已移动、删除或无法访问")
		}
		file.Close()
		if err = openHostFile(result.Path, action); err != nil {
			return result, err
		}
	}
	return result, nil
}

func saveDownloadedStream(destination string, source io.Reader, size int64) error {
	if existing, err := os.Lstat(destination); err == nil && !existing.Mode().IsRegular() {
		return errors.New("请选择普通文件保存位置")
	}
	temporary, err := os.CreateTemp(filepath.Dir(destination), ".cage-download-*.part")
	if err != nil {
		return errors.New("无法写入所选文件夹")
	}
	defer os.Remove(temporary.Name())
	count, err := io.Copy(temporary, source)
	if err == nil && size >= 0 && count != size {
		err = io.ErrUnexpectedEOF
	}
	if err == nil {
		err = temporary.Sync()
	}
	closeErr := temporary.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return errors.New("保存未完成，原文件未覆盖；请检查空间或连接后重试")
	}
	if err = os.Rename(temporary.Name(), destination); err != nil {
		return errors.New("无法保存到所选位置，原文件未覆盖")
	}
	return nil
}
