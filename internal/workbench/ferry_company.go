package workbench

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Lee-xeo/Claude-Cage/internal/diagnostics"
	"github.com/Lee-xeo/Claude-Cage/internal/usererror"
	"github.com/Lee-xeo/Claude-Cage/internal/version"
)

// 设置 › 公司: what the organisation's Ferry says of the account, the
// computers it is signed in on, and asking the administrator for help. Only a
// computer signed in to Ferry has the page, and nothing is on it alone: the
// exits, the report and the diagnostics package have places of their own.
//
// What was read last is kept for when Ferry cannot be reached.

const (
	ferryCompanyFile = "ferry-company.json"
	ferryHelpPackage = 20 << 20
	ferryHelpNote    = 1000
)

type ferryCompany struct {
	User       string   `json:"user"`
	Department string   `json:"department"`
	ExpireAt   int64    `json:"expire_at"`
	Quota      int64    `json:"quota"`
	Used       [2]int64 `json:"used"`
	MaxDevices int      `json:"max_devices"`
	Notice     *struct {
		Text string `json:"text"`
		At   int64  `json:"at"`
	} `json:"notice,omitempty"`
}

type ferryCompanyDevice struct {
	ferryDevice
	This bool `json:"this,omitempty"`
}

type ferryHelpRequest struct {
	ID      string `json:"id"`
	At      int64  `json:"at"`
	Note    string `json:"note"`
	Package bool   `json:"package"`
	State   string `json:"state"`
	Reply   string `json:"reply"`
}

// ferryCompanyPage is the page's content. A part that is null is one this
// Ferry does not have.
type ferryCompanyPage struct {
	At      int64                `json:"at"` // when all of it was read; 0: never
	Company *ferryCompany        `json:"company"`
	Devices []ferryCompanyDevice `json:"devices"`
	Help    []ferryHelpRequest   `json:"help"`
}

type ferryCompanyKept struct {
	Owner string           `json:"owner"`
	Page  ferryCompanyPage `json:"page"`
}

var (
	errFerrySignedOut = usererror.Fail("连接 Ferry", "原因是这台电脑没有登录 Ferry", "登录 Ferry", nil, usererror.ToolSettingsNetwork)
	ferryDeviceID     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

// ferryAsk is a request of the page's to Ferry, with this computer's session.
func (s *Server) ferryAsk(ctx context.Context, state ferryState, method, path, contentType string, body []byte) (int, []byte, error) {
	endpoint, err := ferryEndpoint(state.Server, path)
	if err != nil {
		return 0, nil, err
	}
	client, err := ferryClientFor(s)
	if err != nil {
		return 0, nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Authorization", "Bearer "+state.Session)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	res, err := client.Do(req)
	if err != nil {
		return 0, nil, ferryReachFailure(err, ctx.Err() != nil, "")
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, ferryMaxReply+1))
	if err != nil || len(raw) > ferryMaxReply {
		return 0, nil, errors.New("Ferry 的回答中断或过大")
	}
	return res.StatusCode, raw, nil
}

// ferryCompanyView is GET /api/ferry/company.
func (s *Server) ferryCompanyView(w http.ResponseWriter, r *http.Request) {
	state := loadFerryState(s.profile)
	if state.Session == "" || state.Server == "" {
		jsonReply(w, map[string]any{"signed_in": false})
		return
	}
	owner, kept := ferryTelemetryOwner(state), ferryCompanyKept{}
	if raw, err := os.ReadFile(filepath.Join(s.profile, ferryCompanyFile)); err != nil || json.Unmarshal(raw, &kept) != nil || kept.Owner != owner {
		kept = ferryCompanyKept{Owner: owner}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	page := kept.Page
	var devices struct {
		Devices []ferryCompanyDevice `json:"devices"`
	}
	var help struct {
		Requests []ferryHelpRequest `json:"requests"`
	}
	var company *ferryCompany
	parts := []struct {
		path string
		into any
		take func(has bool)
	}{
		{"cage/v1/company", &company, func(bool) { page.Company = company }},
		{"cage/v1/devices", &devices, func(has bool) {
			if page.Devices = devices.Devices; has && page.Devices == nil {
				page.Devices = []ferryCompanyDevice{}
			}
		}},
		{"cage/v1/help", &help, func(has bool) {
			if page.Help = help.Requests; has && page.Help == nil {
				page.Help = []ferryHelpRequest{}
			}
		}},
	}
	read := make([]int, len(parts))
	var wait sync.WaitGroup
	for i, part := range parts {
		wait.Go(func() {
			status, raw, err := s.ferryAsk(ctx, state, http.MethodGet, part.path, "", nil)
			if err == nil && (status != http.StatusOK || json.Unmarshal(raw, part.into) == nil) {
				read[i] = status
			}
		})
	}
	wait.Wait()
	stale := false
	for i, part := range parts {
		switch read[i] {
		case http.StatusOK, http.StatusNotFound, http.StatusMethodNotAllowed:
			part.take(read[i] == http.StatusOK)
		default:
			stale = true
		}
	}
	if !stale {
		page.At = time.Now().Unix()
	}
	if current := loadFerryState(s.profile); current.Session == state.Session {
		if err := writePrivate(filepath.Join(s.profile, ferryCompanyFile), ferryCompanyKept{Owner: owner, Page: page}); err != nil {
			diagnostics.Log("warn", "ferry", "公司页面的内容未能保存："+err.Error())
		}
	}
	jsonReply(w, struct {
		SignedIn bool `json:"signed_in"`
		Stale    bool `json:"stale"`
		ferryCompanyPage
	}{true, stale, page})
}

// ferryCompanyRevoke is POST /api/ferry/company/revoke: another computer of
// the account is signed out.
func (s *Server) ferryCompanyRevoke(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID string `json:"id"`
	}
	if !readJSON(w, r, &in, 4<<10) {
		return
	}
	const action = "注销电脑"
	state, ok := s.ferryPageAllowed(w, r, action)
	if !ok {
		return
	}
	if !ferryDeviceID.MatchString(in.ID) {
		http.Error(w, "请选择要注销的电脑", http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	status, raw, err := s.ferryAsk(ctx, state, http.MethodPost, "cage/v1/devices/"+url.PathEscape(in.ID)+"/revoke", "application/json", []byte("{}"))
	switch answer := ferryAnswerError(raw); {
	case err != nil:
		httpFailure(w, usererror.Fail(action, "原因是 Ferry 无法连接", "检查网络后重试", err, usererror.ToolSettingsNetwork), http.StatusBadGateway)
	case status == http.StatusOK || status == http.StatusNotFound && answer == "unknown_device": // Gone already.
		jsonReply(w, map[string]bool{"ok": true})
	case answer == "this_device":
		httpFailure(w, usererror.Fail(action, "原因是这是本机", "使用「退出 Ferry」", nil), http.StatusConflict)
	default:
		httpFailure(w, ferryPageFailure(action, status, answer), http.StatusBadGateway)
	}
}

// ferryHelpSend is POST /api/ferry/company/help: a note to the administrator,
// with the diagnostics package when the user leaves it in.
func (s *Server) ferryHelpSend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Note    string `json:"note"`
		Package bool   `json:"package"`
	}
	if !readJSON(w, r, &in, 16<<10) {
		return
	}
	const action = "提交求助"
	state, ok := s.ferryPageAllowed(w, r, action)
	if !ok {
		return
	}
	note := strings.TrimSpace(in.Note)
	if len([]rune(note)) > ferryHelpNote {
		httpFailure(w, usererror.Fail(action, fmt.Sprintf("原因是说明超过 %d 字", ferryHelpNote), "缩短说明", nil), http.StatusBadRequest)
		return
	}
	request := map[string]any{"note": note, "version": version.CurrentBuild().Version, "size": 0}
	var bundle []byte
	if in.Package {
		if !s.diagnosticMu.TryLock() {
			httpFailure(w, usererror.Fail(action, "原因是正在导出另一份诊断包", "稍后重试", nil), http.StatusConflict)
			return
		}
		data, err := s.diagnosticBundle(r.Context())
		s.diagnosticMu.Unlock()
		if err == nil {
			if desktop := filepath.Join(s.profile, "desktop-entry"); dirExists(filepath.Join(desktop, "logs")) {
				data, err = diagnosticBundleWithDesktop(data, desktop)
			}
		}
		if err != nil {
			httpFailure(w, usererror.Fail(action, "原因是诊断包未能生成", "去掉诊断包后提交", err), http.StatusInternalServerError)
			return
		}
		if len(data) > ferryHelpPackage {
			httpFailure(w, usererror.Fail(action, fmt.Sprintf("原因是诊断包有 %d MB，超过 20 MB", len(data)>>20), "去掉诊断包后提交，再导出诊断包发给管理员", nil), http.StatusRequestEntityTooLarge)
			return
		}
		sum := sha256.Sum256(data)
		bundle, request["size"], request["sha256"] = data, len(data), hex.EncodeToString(sum[:])
	}
	ctx, cancel := context.WithTimeout(r.Context(), 9*time.Minute)
	defer cancel()
	body, _ := json.Marshal(request)
	status, raw, err := s.ferryAsk(ctx, state, http.MethodPost, "cage/v1/help", "application/json", body)
	var made struct {
		ID string `json:"id"`
	}
	switch {
	case err != nil:
		httpFailure(w, usererror.Fail(action, "原因是 Ferry 无法连接", "检查网络后重试", err, usererror.ToolSettingsNetwork), http.StatusBadGateway)
		return
	case status != http.StatusOK || json.Unmarshal(raw, &made) != nil || !ferryDeviceID.MatchString(made.ID):
		httpFailure(w, ferryPageFailure(action, status, ferryAnswerError(raw)), http.StatusBadGateway)
		return
	}
	for try := 0; bundle != nil; try++ {
		status, raw, err = s.ferryAsk(ctx, state, http.MethodPut, "cage/v1/help/"+made.ID+"/package", "application/zip", bundle)
		if err == nil && status == http.StatusOK {
			break
		}
		if try == 2 || ctx.Err() != nil {
			if err == nil {
				err = fmt.Errorf("HTTP %d %s", status, ferryAnswerError(raw))
			}
			httpFailure(w, usererror.Fail("上传诊断包", "原因是诊断包没有传完，说明已提交", "导出诊断包后发给管理员", err), http.StatusBadGateway)
			return
		}
	}
	diagnostics.Log("info", "ferry", fmt.Sprintf("help asked for, package %d bytes", len(bundle)))
	jsonReply(w, map[string]string{"id": made.ID})
}

// ferryPageAllowed: signed in, and asked from the window. What the page sends
// is the user's to send, not the agent channel's.
func (s *Server) ferryPageAllowed(w http.ResponseWriter, r *http.Request, action string) (ferryState, bool) {
	if !s.consentFromWindow(r) {
		httpFailure(w, usererror.Fail(action, "原因是请求不是来自 Cage lite 窗口", "在 Cage lite 窗口的「公司」页操作", nil), http.StatusForbidden)
		return ferryState{}, false
	}
	state := loadFerryState(s.profile)
	if state.Session == "" || state.Server == "" {
		httpFailure(w, errFerrySignedOut, http.StatusConflict)
		return ferryState{}, false
	}
	return state, true
}

func ferryAnswerError(raw []byte) string {
	var answer struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &answer)
	return answer.Error
}

func ferryPageFailure(action string, status int, answer string) *usererror.Failure {
	reason, next := fmt.Sprintf("原因是 Ferry 返回 HTTP %d", status), "稍后重试"
	switch {
	case answer == "too_many":
		reason, next = "原因是今天的次数已用完", "明天再提交，或直接联系公司的管理员"
	case answer == "too_large":
		reason, next = "原因是诊断包太大", "去掉诊断包后提交"
	case answer == "disk_full":
		reason, next = "原因是 Ferry 的磁盘已满", "直接联系公司的管理员"
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		reason, next = "原因是 Ferry 登录已失效或账号已停用", "重新登录 Ferry"
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed:
		reason, next = "原因是公司的 Ferry 版本没有这个功能", "直接联系公司的管理员"
	}
	return usererror.Fail(action, reason, next, nil)
}

func dirExists(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}
