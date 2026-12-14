package workbench

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
)

// An export of an application's data is registered as a download (its id
// a UUID, like a browser download's), so the desktop shells save it with
// their 另存为 dialog and a browser fetches it as an attachment. It lasts ten
// minutes and is streamed once.
type desktopAppExport struct {
	target  desktopAppTarget
	data    bool
	records bool
	name    string
	expires time.Time
}

type desktopAppExports struct {
	mu    sync.Mutex
	items map[string]desktopAppExport
}

const desktopAppExportLife = 10 * time.Minute

func (e *desktopAppExports) add(item desktopAppExport) string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	id := fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.items == nil {
		e.items = map[string]desktopAppExport{}
	}
	now := time.Now()
	for key, old := range e.items {
		if now.After(old.expires) {
			delete(e.items, key)
		}
	}
	item.expires = now.Add(desktopAppExportLife)
	e.items[id] = item
	return id
}

// get finds a live export; take also ends it.
func (e *desktopAppExports) get(id string, take bool) (desktopAppExport, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	item, ok := e.items[id]
	if !ok || time.Now().After(item.expires) {
		delete(e.items, id)
		return desktopAppExport{}, false
	}
	if take {
		delete(e.items, id)
	}
	return item, true
}

// desktopAppExportName: Codex-数据-20261215.tar.gz, the sets named.
func desktopAppExportName(title string, data, records bool, now time.Time) string {
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`\/:*?"<>|`, r) || r < 0x20 {
			return '_'
		}
		return r
	}, title)
	part := "数据"
	switch {
	case data && records:
		part = "数据与会话记录"
	case records:
		part = "会话记录"
	}
	return name + "-" + part + "-" + now.Format("20060102") + ".tar.gz"
}

// desktopAppExportScript writes a gzip tar of the chosen sets, paths
// relative to the home, to standard output. A running application stops it
// with the desktop-app-running marker, nothing to export with
// desktop-app-empty; a file that changes as it is read is kept as read.
func desktopAppExportScript(t desktopAppTarget, data, records bool) (string, error) {
	dataPaths, recordPaths := t.dataPaths()
	var chosen []string
	if data {
		chosen = append(chosen, dataPaths...)
	}
	if records {
		chosen = append(chosen, recordPaths...)
	}
	quoted := make([]string, 0, len(chosen))
	for _, path := range chosen {
		if !desktopAppDataPathValid(path) {
			return "", fmt.Errorf("invalid data path %q", path)
		}
		quoted = append(quoted, shellescape.Quote(path))
	}
	var b strings.Builder
	b.WriteString("set -uo pipefail\ncd \"$HOME\" || exit 1\n")
	b.WriteString("if systemctl is-active --quiet desktop-" + t.id + ".service; then echo desktop-app-running >&2; exit 3; fi\n")
	b.WriteString("paths=()\nfor p in " + strings.Join(quoted, " ") + "; do [[ -e $p ]] && paths+=(\"$p\"); done\n")
	b.WriteString("(( ${#paths[@]} )) || { echo desktop-app-empty >&2; exit 4; }\n")
	b.WriteString("tar --create --gzip --file=- --warning=no-file-changed --warning=no-file-removed -- \"${paths[@]}\"\n")
	// GNU tar: 1 is some files differing as they were read.
	b.WriteString("rc=$?; (( rc <= 1 )) || exit $rc\n")
	return b.String(), nil
}

// registerDesktopAppExport answers POST export with the download that
// streams it, after checking what can be told before the stream starts.
func (s *Server) registerDesktopAppExport(w http.ResponseWriter, r *http.Request, t desktopAppTarget, data, records bool) {
	lead := "导出 " + t.app.Title + " 的数据"
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	script, err := desktopAppDataScript(t, false, false)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	// The sizes, then whether the application runs.
	output, err := s.guestQuick(ctx, script+"systemctl is-active --quiet desktop-"+t.id+".service && echo running || echo stopped\n")
	fields := strings.Fields(string(output))
	var sizes desktopAppData
	ok := err == nil && len(fields) >= 3
	if ok {
		sizes, ok = parseDesktopAppData([]byte(strings.Join(fields[len(fields)-3:len(fields)-1], "\n")))
	}
	if !ok {
		http.Error(w, usererror.Wrap(lead, errors.Join(err, errors.New("invalid reply")), "确认环境仍在运行后重试").Error(), http.StatusBadGateway)
		return
	}
	if fields[len(fields)-1] == "running" {
		http.Error(w, usererror.Wrap(lead, errors.New("原因是 "+t.app.Title+" 正在运行"), "关闭 "+t.app.Title+" 后重试").Error(), http.StatusConflict)
		return
	}
	if (!data || sizes.DataBytes == 0) && (!records || sizes.RecordsBytes == 0) {
		http.Error(w, usererror.Wrap(lead, errors.New("原因是所选数据为空"), "").Error(), http.StatusConflict)
		return
	}
	name := desktopAppExportName(t.app.Title, data, records, time.Now())
	id := s.desktopAppExports.add(desktopAppExport{target: t, data: data, records: records, name: name})
	var bytes int64
	if data {
		bytes += sizes.DataBytes
	}
	if records {
		bytes += sizes.RecordsBytes
	}
	jsonReply(w, map[string]any{"id": id, "name": name, "bytes": bytes})
}

// desktopAppExportInfo: an export as the download list shows an item.
func (s *Server) desktopAppExportInfo(id string) (browserDownloadInfo, bool) {
	item, ok := s.desktopAppExports.get(id, false)
	if !ok {
		return browserDownloadInfo{}, false
	}
	return browserDownloadInfo{ID: id, Name: item.name, State: "export"}, true
}

// streamDesktopAppExport sends the archive. Failing before the first byte
// it answers with the cause; failing later it breaks the response, so a
// save reads an unfinished file and keeps none.
func (s *Server) streamDesktopAppExport(w http.ResponseWriter, r *http.Request, id string) bool {
	item, ok := s.desktopAppExports.get(id, true)
	if !ok {
		return false
	}
	lead := "导出 " + item.target.app.Title + " 的数据"
	script, err := desktopAppExportScript(item.target, item.data, item.records)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return true
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	cmd := s.link().Command(ctx, "exec /bin/bash --noprofile --norc -c "+shellescape.Quote(script))
	var stderr strings.Builder
	cmd.Stderr = &limitedWriter{builder: &stderr, limit: 4096}
	pipe, err := cmd.StdoutPipe()
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		http.Error(w, usererror.Wrap(lead, err, "确认环境仍在运行后重试").Error(), http.StatusBadGateway)
		return true
	}
	reader := bufio.NewReaderSize(pipe, 64<<10)
	if _, peekErr := reader.Peek(2); peekErr != nil {
		waitErr := cmd.Wait()
		cause := errors.Join(waitErr, peekErr)
		switch text := stderr.String(); {
		case strings.Contains(text, "desktop-app-running"):
			cause = errors.New("原因是 " + item.target.app.Title + " 正在运行")
		case strings.Contains(text, "desktop-app-empty"):
			cause = errors.New("原因是所选数据为空")
		case strings.TrimSpace(text) != "":
			cause = errors.New(strings.TrimSpace(text))
		}
		http.Error(w, usererror.Wrap(lead, cause, "").Error(), http.StatusConflict)
		return true
	}
	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": item.name}))
	w.WriteHeader(http.StatusOK)
	_, copyErr := reader.WriteTo(w)
	waitErr := cmd.Wait()
	if copyErr != nil || waitErr != nil {
		_ = diagnostics.New(s.profile).Record("warn", "desktop-app", fmt.Sprintf("export %s: copy %v, tar %v: %s", item.target.key(), copyErr, waitErr, strings.TrimSpace(stderr.String())))
		panic(http.ErrAbortHandler)
	}
	return true
}

type limitedWriter struct {
	builder *strings.Builder
	limit   int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if room := l.limit - l.builder.Len(); room > 0 {
		if len(p) > room {
			l.builder.Write(p[:room])
		} else {
			l.builder.Write(p)
		}
	}
	return len(p), nil
}
