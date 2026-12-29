package workbench

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// companyFerry answers what replies has for "METHOD path", 404 for the rest.
type companyFerry struct {
	*httptest.Server
	mu      sync.Mutex
	replies map[string]func(body []byte) (int, string)
	asked   []string
}

func says(status int, body string) func([]byte) (int, string) {
	return func([]byte) (int, string) { return status, body }
}

func companyServer(t *testing.T) (*Server, *companyFerry) {
	t.Helper()
	f := &companyFerry{replies: map[string]func([]byte) (int, string){
		"GET /cage/v1/company": says(200, `{"user":"张三","department":"销售部","expire_at":0,"quota":100,"used":[1,2],"max_devices":3,"notice":{"text":"周五维护","at":5}}`),
		"GET /cage/v1/devices": says(200, `{"max_devices":3,"devices":[{"id":"d1","name":"PC","last_seen":9,"online":true,"this":true},{"id":"d2","name":"Mac"}]}`),
		"GET /cage/v1/help":    says(200, `{"requests":[]}`),
	}}
	f.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		key := r.Method + " " + r.URL.Path
		f.asked = append(f.asked, key)
		reply := f.replies[key]
		if r.Header.Get("Authorization") != "Bearer s" || reply == nil {
			http.NotFound(w, r)
			return
		}
		status, text := reply(body)
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)
	}))
	t.Cleanup(f.Close)
	old := ferryClientFor
	t.Cleanup(func() { ferryClientFor = old })
	ferryClientFor = func(*Server) (*http.Client, error) { return f.Client(), nil }
	s := testServer(t)
	setCompanyPlugins(t, s, func(st *ferryState) { st.Server, st.User, st.Session = f.URL, "张三", "s" })
	return s, f
}

type companyView struct {
	SignedIn bool `json:"signed_in"`
	Stale    bool `json:"stale"`
	ferryCompanyPage
}

func seeCompany(t *testing.T, s *Server) companyView {
	t.Helper()
	w := httptest.NewRecorder()
	s.ferryCompanyView(w, httptest.NewRequest(http.MethodGet, "/api/ferry/company", nil))
	var view companyView
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err, w.Body)
	}
	return view
}

func TestFerryCompanyPage(t *testing.T) {
	s, f := companyServer(t)
	view := seeCompany(t, s)
	if !view.SignedIn || view.Stale || view.At == 0 || view.Company.Department != "销售部" || view.Company.Notice.Text != "周五维护" ||
		len(view.Devices) != 2 || !view.Devices[0].This || view.Devices[1].Name != "Mac" || view.Help == nil {
		t.Fatalf("%+v", view)
	}
	// An older Ferry has only some of it; what fails now shows as it was.
	delete(f.replies, "GET /cage/v1/help")
	f.replies["GET /cage/v1/company"] = says(500, "")
	f.replies["GET /cage/v1/devices"] = says(200, "<html>")
	was := view.At
	if view = seeCompany(t, s); !view.Stale || view.At != was || view.Company == nil || len(view.Devices) != 2 || view.Help != nil {
		t.Fatalf("%+v", view)
	}
	f.Close()
	s = &Server{profile: s.profile} // Also after a start.
	if view = seeCompany(t, s); !view.Stale || view.Company.User != "张三" {
		t.Fatalf("%+v", view)
	}
	// Another employee does not see it.
	setCompanyPlugins(t, s, func(st *ferryState) { st.User = "李四" })
	if view = seeCompany(t, s); view.Company != nil || view.At != 0 {
		t.Fatalf("%+v", view)
	}
	s.ferryTelemetryForget()
	if _, err := os.Stat(filepath.Join(s.profile, ferryCompanyFile)); !os.IsNotExist(err) {
		t.Fatal("kept after signing out")
	}
	setCompanyPlugins(t, s, func(st *ferryState) { st.Session = "" })
	if view = seeCompany(t, s); view.SignedIn {
		t.Fatal("signed out")
	}
}

func postCompany(s *Server, handler http.HandlerFunc, by func(*http.Request), body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, "/api/ferry/company", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	by(r)
	w := httptest.NewRecorder()
	handler(w, r)
	return w
}

func TestFerryCompanySignsAnotherComputerOut(t *testing.T) {
	s, f := companyServer(t)
	window, _, _ := pluginCallers(s)
	f.replies["POST /cage/v1/devices/d2/revoke"] = says(200, `{"ok":true}`)
	f.replies["POST /cage/v1/devices/d1/revoke"] = says(400, `{"error":"this_device"}`)
	f.replies["POST /cage/v1/devices/gone/revoke"] = says(404, `{"error":"unknown_device"}`)
	for id, want := range map[string]int{"d2": 200, "gone": 200, "d1": 409, "../x": 400, "": 400, "old": 502} {
		if w := postCompany(s, s.ferryCompanyRevoke, window, `{"id":"`+id+`"}`); w.Code != want {
			t.Errorf("%q: %d %s", id, w.Code, w.Body)
		}
	}
	f.asked = nil
	for body, handler := range map[string]http.HandlerFunc{`{"id":"d2"}`: s.ferryCompanyRevoke, `{"note":"x"}`: s.ferryHelpSend} {
		if w := postCompany(s, handler, func(*http.Request) {}, body); w.Code != http.StatusForbidden || len(f.asked) != 0 {
			t.Fatal("not from the window", w.Code, f.asked)
		}
	}
}

func TestFerryHelp(t *testing.T) {
	s, f := companyServer(t)
	window, _, _ := pluginCallers(s)
	var asked struct {
		Note, Version, SHA256 string
		Size                  int
	}
	f.replies["POST /cage/v1/help"] = func(body []byte) (int, string) {
		asked.SHA256 = ""
		_ = json.Unmarshal(body, &asked)
		return 200, `{"id":"h1"}`
	}
	tries := 0
	f.replies["PUT /cage/v1/help/h1/package"] = func(body []byte) (int, string) {
		tries++
		if sum := sha256.Sum256(body); hex.EncodeToString(sum[:]) != asked.SHA256 || len(body) != asked.Size || !strings.HasPrefix(string(body), "PK") {
			return 400, `{"error":"bad_package"}`
		}
		if tries == 1 {
			return 500, ""
		}
		return 200, `{"ok":true}`
	}
	if w := postCompany(s, s.ferryHelpSend, window, `{"note":" 打不开 ","package":true}`); w.Code != 200 || tries != 2 || asked.Note != "打不开" || asked.Version == "" {
		t.Fatal(w.Code, w.Body, tries, asked)
	}
	f.asked = nil
	if w := postCompany(s, s.ferryHelpSend, window, `{"note":"x"}`); w.Code != 200 || asked.Size != 0 || asked.SHA256 != "" || !slices.Equal(f.asked, []string{"POST /cage/v1/help"}) {
		t.Fatal(w.Code, asked, f.asked)
	}
	f.replies["PUT /cage/v1/help/h1/package"] = says(500, "")
	if w := postCompany(s, s.ferryHelpSend, window, `{"package":true}`); w.Code != 502 || !strings.Contains(w.Body.String(), "说明已提交") {
		t.Fatal(w.Code, w.Body)
	}
	for reply, want := range map[string]string{`{"error":"too_many"}`: "今天的次数已用完", `{"error":"disk_full"}`: "磁盘已满", ``: "HTTP 429"} {
		f.replies["POST /cage/v1/help"] = says(429, reply)
		if w := postCompany(s, s.ferryHelpSend, window, `{"note":"x"}`); w.Code != 502 || !strings.Contains(w.Body.String(), want) {
			t.Fatal(w.Code, w.Body)
		}
	}
	if w := postCompany(s, s.ferryHelpSend, window, `{"note":"`+strings.Repeat("长", ferryHelpNote+1)+`"}`); w.Code != 400 {
		t.Fatal(w.Code)
	}
}
