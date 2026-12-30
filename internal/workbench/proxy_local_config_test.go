package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Lee-xeo/Claude-Cage/internal/managedproxy"
	"github.com/Lee-xeo/Claude-Cage/internal/proxyimport"
)

func configImportRequest(s *Server, method, path, body string, trusted bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, s.origin+path, strings.NewReader(body))
	r.Header.Set("Origin", s.origin)
	r.Header.Set("Content-Type", "application/json")
	r.AddCookie(&http.Cookie{Name: s.cookieName(), Value: s.session})
	if trusted {
		r.AddCookie(&http.Cookie{Name: s.cookieName() + "-desktop", Value: trustedViewProof(s.token)})
	}
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, r)
	return w
}

func TestImportLocalConfigTrustStalenessValidationAndIdempotency(t *testing.T) {
	s := testServer(t)
	cfg, _ := loadConfig(s.configPath)
	cfg.ProxyRevision = ""
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	file := filepath.Join(root, "config.yaml")
	data := []byte("proxies:\n  - {name: Independent, type: ss, server: independent.example, port: 443, cipher: aes-128-gcm, password: private-node-secret}\n")
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	oldDiscover, oldValidate := discoverProxyConfigs, validateProxyCore
	t.Cleanup(func() { discoverProxyConfigs, validateProxyCore = oldDiscover, oldValidate })
	discoveryCalls, validationCalls := 0, 0
	discoverProxyConfigs = func(key []byte) ([]proxyimport.Config, error) {
		discoveryCalls++
		return proxyimport.Scan([]proxyimport.Location{{Client: "Clash", Directory: root}}, key), nil
	}
	failValidation := false
	validateProxyCore = func(_ context.Context, profile string, p managedproxy.Store) error {
		validationCalls++
		if failValidation {
			return errors.New("节点校验失败")
		}
		_, err := p.Runtime(profile)
		return err
	}
	for _, endpoint := range []struct{ method, path, body string }{{"GET", "/api/proxy/local-configs", ""}, {"POST", "/api/proxy/import-local", `{"id":"anything"}`}} {
		if w := configImportRequest(s, endpoint.method, endpoint.path, endpoint.body, false); w.Code != 403 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if discoveryCalls != 0 {
		t.Fatal("untrusted request read local configurations")
	}
	w := configImportRequest(s, "GET", "/api/proxy/local-configs", "", true)
	if w.Code != 200 || strings.Contains(w.Body.String(), "private-node-secret") || strings.Contains(w.Body.String(), root) {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct {
		Configs []proxyimport.Config `json:"configs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Configs) != 1 {
		t.Fatal(err, w.Body.String())
	}
	body := `{"id":"` + result.Configs[0].ID + `","url":"https://unwanted.example","content":"ignored","name":"ignored"}`
	before, _ := managedproxy.Load(s.profile)
	// The content changed after the preview; never import a different snapshot.
	if err := os.WriteFile(file, append(data, []byte("# comment\n")...), 0600); err != nil {
		t.Fatal(err)
	}
	// Normalization ignores comments; change a node field to invalidate the handle.
	if err := os.WriteFile(file, []byte(strings.ReplaceAll(string(data), "private-node-secret", "changed")), 0600); err != nil {
		t.Fatal(err)
	}
	configImportRequest(s, "POST", "/api/proxy/import-local", body, true)
	if job := awaitJobIdle(t, &s.jobs); !strings.Contains(job.Error, "重新检测") {
		t.Fatal(job)
	}
	after, _ := managedproxy.Load(s.profile)
	if !reflect.DeepEqual(before, after) || validationCalls != 0 {
		t.Fatal("stale import modified store")
	}
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	failValidation = true
	configImportRequest(s, "POST", "/api/proxy/import-local", body, true)
	if job := awaitJobIdle(t, &s.jobs); job.Error == "" {
		t.Fatal("failed core validation accepted")
	}
	after, _ = managedproxy.Load(s.profile)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("failed import modified store")
	}
	failValidation = false
	for i := 0; i < 2; i++ {
		if w := configImportRequest(s, "POST", "/api/proxy/import-local", body, true); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
			t.Fatal(job)
		}
	}
	after, _ = managedproxy.Load(s.profile)
	if len(after.Sources) != len(before.Sources)+1 || after.Selected != before.Selected {
		t.Fatal("duplicate import or unexpected selection")
	}
	source := after.Sources[len(after.Sources)-1]
	if source.URL != "" || source.Name != "Clash · config.yaml" || source.Nodes[0].Config["server"] != "independent.example" || source.Nodes[0].Config["password"] != "private-node-secret" {
		t.Fatal("did not import independent node credentials")
	}
	original, _ := os.ReadFile(file)
	if string(original) != string(data) {
		t.Fatal("modified original client configuration")
	}
}

func TestImportLocalConfigSurfacesAndRejectsEncryptedClient(t *testing.T) {
	s := testServer(t)
	oixRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(oixRoot, "profiles"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oixRoot, "config.yaml"), []byte("mixed-port: 7890\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(oixRoot, "profiles", "enc.yaml"), []byte("age-encryption.org/v1\n-> X25519 secret-ciphertext\n"), 0600); err != nil {
		t.Fatal(err)
	}
	oldDiscover := discoverProxyConfigs
	t.Cleanup(func() { discoverProxyConfigs = oldDiscover })
	discoverProxyConfigs = func(key []byte) ([]proxyimport.Config, error) {
		return proxyimport.Scan([]proxyimport.Location{{Client: "FlClash for oixCloud", Directory: oixRoot, Layout: proxyimport.OixCloud}}, key), nil
	}
	w := configImportRequest(s, "GET", "/api/proxy/local-configs", "", true)
	if w.Code != 200 || strings.Contains(w.Body.String(), oixRoot) || strings.Contains(w.Body.String(), "secret-ciphertext") {
		t.Fatal(w.Code, w.Body.String())
	}
	var result struct {
		Configs []proxyimport.Config `json:"configs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Configs) != 1 {
		t.Fatal(err, w.Body.String())
	}
	entry := result.Configs[0]
	if entry.Client != "FlClash for oixCloud" || entry.Nodes != 0 || !strings.Contains(entry.Error, "age") {
		t.Fatalf("unexpected local config entry: %+v", entry)
	}
	before, _ := managedproxy.Load(s.profile)
	configImportRequest(s, "POST", "/api/proxy/import-local", `{"id":"`+entry.ID+`"}`, true)
	if job := awaitJobIdle(t, &s.jobs); !strings.Contains(job.Error, "age") {
		t.Fatalf("expected encrypted rejection error, got %+v", job)
	}
	after, _ := managedproxy.Load(s.profile)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("encrypted local config import modified store")
	}
}

func TestImportLocalRenamedExitIsVisibleAndConfirmable(t *testing.T) {
	s := testServer(t)
	root := t.TempDir()
	file := filepath.Join(root, "config.yaml")
	write := func(name, server string) {
		t.Helper()
		data := "proxies:\n  - {name: " + name + ", type: ss, server: " + server + ", port: 443, cipher: aes-128-gcm, password: same-secret}\n"
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("HK-Old", "203.0.113.10")
	oldDiscover, oldValidate, oldStart := discoverProxyConfigs, validateProxyCore, startProxyCore
	t.Cleanup(func() { discoverProxyConfigs, validateProxyCore, startProxyCore = oldDiscover, oldValidate, oldStart })
	discoverProxyConfigs = func(key []byte) ([]proxyimport.Config, error) {
		return proxyimport.Scan([]proxyimport.Location{{Client: "Clash", Directory: root}}, key), nil
	}
	validateProxyCore = func(_ context.Context, profile string, p managedproxy.Store) error {
		_, err := p.Runtime(profile)
		return err
	}
	startProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
	localID := func() string {
		t.Helper()
		w := configImportRequest(s, "GET", "/api/proxy/local-configs", "", true)
		var result struct {
			Configs []proxyimport.Config `json:"configs"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Configs) != 1 {
			t.Fatal(err, w.Body.String())
		}
		return result.Configs[0].ID
	}
	importLocal := func(body string) Job {
		t.Helper()
		if w := configImportRequest(s, "POST", "/api/proxy/import-local", body, true); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return awaitJobIdle(t, &s.jobs)
	}
	if job := importLocal(`{"id":"` + localID() + `"}`); job.Error != "" {
		t.Fatal(job.Error)
	}
	p, _ := managedproxy.Load(s.profile)
	source := p.Sources[len(p.Sources)-1]
	old := source.Nodes[0].ID
	if err := s.changeProxy("select", proxyInput{NodeID: old}, nil); err != nil {
		t.Fatal(err)
	}
	write("HK-New", "203.0.113.20")
	id := localID()
	rejected := importLocal(`{"id":"` + id + `"}`)
	if rejected.Recovery != "proxy-route-removed" || !strings.Contains(rejected.Error, "新配置里没有「HK-Old」") ||
		rejected.Failure == nil || slices.Contains(rejected.Failure.Tools, "refresh") {
		t.Fatalf("renamed exit was accepted: %+v", rejected)
	}
	var status struct {
		Selected string `json:"selected"`
		Sources  []struct {
			ID    string `json:"id"`
			Error string `json:"error"`
			Nodes []struct {
				Name string `json:"name"`
			} `json:"nodes"`
		} `json:"sources"`
	}
	readStatus := func() {
		t.Helper()
		status.Sources = nil
		w := request(s, "GET", "/api/proxy", s.origin, "", true)
		if err := json.Unmarshal(w.Body.Bytes(), &status); err != nil {
			t.Fatal(err, w.Body.String())
		}
	}
	readStatus()
	last := status.Sources[len(status.Sources)-1]
	if status.Selected != old || last.ID != source.ID || !strings.Contains(last.Error, "新配置里没有「HK-Old」") {
		t.Fatalf("proxy.status does not report the rejected update on its source: %+v", status)
	}
	// The page shows the source's reason with the route unless it is the
	// failure already on screen.
	if last.Error != rejected.Error {
		t.Fatalf("source error %q differs from the job error %q", last.Error, rejected.Error)
	}
	// A normal refresh has no trusted-window proof or content-bound handle.
	if job := refreshProxyJob(t, s, proxyInput{ID: source.ID, ConfirmRefresh: rejected.ID}); job.Error == "" {
		t.Fatal("ordinary refresh confirmed a local import")
	}
	expired := func(job Job) {
		t.Helper()
		f := job.Failure
		if f == nil || f.Lead != "导入配置失败" || f.Reason != "原因是这次导入的确认已过期，网络和原配置都没有改动" || f.Next != "重新点「导入此配置」" {
			t.Fatalf("stale confirmation: %q %+v", job.Error, f)
		}
		if p, _ := managedproxy.Load(s.profile); p.Selected != old || p.Sources[len(p.Sources)-1].Nodes[0].ID != old {
			t.Fatal("a stale confirmation changed the source or the route")
		}
	}
	write("HK-Later", "203.0.113.21")
	expired(importLocal(`{"id":"` + localID() + `","confirm_refresh":"` + rejected.ID + `"}`))
	// The node applied again since (another revision): the confirmation is stale.
	write("HK-New", "203.0.113.20")
	if err := s.changeProxy("select", proxyInput{NodeID: old}, nil); err != nil {
		t.Fatal(err)
	}
	expired(importLocal(`{"id":"` + id + `","confirm_refresh":"` + rejected.ID + `"}`))
	rejected = importLocal(`{"id":"` + id + `"}`)
	confirmed := importLocal(`{"id":"` + id + `","confirm_refresh":"` + rejected.ID + `"}`)
	if confirmed.Error != "" {
		t.Fatalf("confirmed local update was rejected: %s", confirmed.Error)
	}
	readStatus()
	last = status.Sources[len(status.Sources)-1]
	if status.Selected != "" || last.ID != source.ID || last.Error != "" || len(last.Nodes) != 1 || last.Nodes[0].Name != "HK-New" {
		t.Fatalf("confirmed update did not replace the source: %+v", status)
	}
}

// A local 前置 in front of a Ferry exit: the refused re-import keeps the
// working chain, and the confirmed one clears the route but leaves the Ferry
// source and its state for pairing again.
func TestImportLocalRelayInFrontOfFerryKeepsTheChainUntilConfirmed(t *testing.T) {
	s := testServer(t)
	root := t.TempDir()
	file := filepath.Join(root, "config.yaml")
	write := func(name string) {
		t.Helper()
		data := "proxies:\n  - {name: " + name + ", type: ss, server: 203.0.113.10, port: 443, cipher: aes-128-gcm, password: same-secret}\n"
		if err := os.WriteFile(file, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("Relay-Old")
	oldDiscover, oldValidate, oldStart := discoverProxyConfigs, validateProxyCore, startProxyCore
	t.Cleanup(func() { discoverProxyConfigs, validateProxyCore, startProxyCore = oldDiscover, oldValidate, oldStart })
	discoverProxyConfigs = func(key []byte) ([]proxyimport.Config, error) {
		return proxyimport.Scan([]proxyimport.Location{{Client: "Clash", Directory: root}}, key), nil
	}
	validateProxyCore = func(_ context.Context, profile string, p managedproxy.Store) error {
		_, err := p.Runtime(profile)
		return err
	}
	startProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
	localID := func() string {
		t.Helper()
		w := configImportRequest(s, "GET", "/api/proxy/local-configs", "", true)
		var result struct {
			Configs []proxyimport.Config `json:"configs"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Configs) != 1 {
			t.Fatal(err, w.Body.String())
		}
		return result.Configs[0].ID
	}
	importLocal := func(body string) Job {
		t.Helper()
		if w := configImportRequest(s, "POST", "/api/proxy/import-local", body, true); w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return awaitJobIdle(t, &s.jobs)
	}
	p, err := managedproxy.Load(s.profile)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Import("Ferry", "https://ferry.example.com/sub/x", []byte(`proxies: [{name: "US Exit", type: socks5, server: 198.51.100.7, port: 1080}]`), "ferry", 24, ""); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	if job := importLocal(`{"id":"` + localID() + `"}`); job.Error != "" {
		t.Fatal(job.Error)
	}
	ferrySource := func(p managedproxy.Store) managedproxy.Source {
		t.Helper()
		for _, src := range p.Sources {
			if src.ID == "ferry" {
				return src
			}
		}
		t.Fatal("the Ferry source is gone")
		return managedproxy.Source{}
	}
	p, _ = managedproxy.Load(s.profile)
	local := p.Sources[len(p.Sources)-1]
	exit := ferrySource(p).Nodes[0].ID
	if err := saveFerryState(s.profile, ferryState{Source: "ferry", RelaySource: local.ID}); err != nil {
		t.Fatal(err)
	}
	chain := []string{local.Nodes[0].ID, exit}
	if err := s.changeProxy("route", proxyInput{NodeIDs: chain}, nil); err != nil {
		t.Fatal(err)
	}
	write("Relay-New")
	id := localID()
	rejected := importLocal(`{"id":"` + id + `"}`)
	if rejected.Recovery != "proxy-route-removed" {
		t.Fatalf("renamed relay was accepted: %+v", rejected)
	}
	p, _ = managedproxy.Load(s.profile)
	if p.Selected != exit || !slices.Equal(p.Chain, chain) {
		t.Fatalf("refused re-import changed the Ferry chain: selected %q chain %v", p.Selected, p.Chain)
	}
	confirmed := importLocal(`{"id":"` + id + `","confirm_refresh":"` + rejected.ID + `"}`)
	if confirmed.Error != "" {
		t.Fatalf("confirmed re-import was rejected: %s", confirmed.Error)
	}
	p, _ = managedproxy.Load(s.profile)
	if p.Selected != "" || len(p.Chain) != 0 || len(p.RouteHops) != 0 {
		t.Fatalf("confirmed re-import kept a route through the dropped relay: selected %q chain %v hops %v", p.Selected, p.Chain, p.RouteHops)
	}
	if ferry := ferrySource(p); len(ferry.Nodes) != 1 || ferry.Nodes[0].ID != exit {
		t.Fatalf("the Ferry source changed: %+v", ferry)
	}
	if state := loadFerryState(s.profile); state.Source != "ferry" || state.RelaySource != local.ID {
		t.Fatalf("Ferry state changed: %+v", state)
	}
	if last := p.Sources[len(p.Sources)-1]; last.ID != local.ID || len(last.Nodes) != 1 || last.Nodes[0].Name != "Relay-New" {
		t.Fatalf("the local source was not replaced: %+v", last)
	}
}

// The Ferry steps' 前置 from this computer's proxy software, or from node
// links: a source of its own that counts as the relay subscription although
// it has another name or no link, stays that over an update, and is updated
// daily when its link has its nodes.
func TestImportedFerryRelayIsTheRelaySubscription(t *testing.T) {
	s := testServer(t)
	cfg, _ := loadConfig(s.configPath)
	cfg.ProxyRevision = ""
	if err := writePrivate(s.configPath, cfg); err != nil {
		t.Fatal(err)
	}
	oldDiscover, oldValidate := discoverProxyConfigs, validateProxyCore
	t.Cleanup(func() { discoverProxyConfigs, validateProxyCore = oldDiscover, oldValidate })
	validateProxyCore = func(context.Context, string, managedproxy.Store) error { return nil }
	nodes := func(name string) []byte {
		return []byte("proxies: [{name: " + name + ", type: ss, server: hk.example.test, port: 443, cipher: aes-128-gcm, password: p}]")
	}
	link := "https://airport.example.test/sub"
	configs := []proxyimport.Config{
		{ID: "file", SourceID: "s-file", RelaySource: "relay-1", Client: "FlClash", Name: "机场", Data: nodes("HK")},
		{ID: "link", SourceID: "s-link", RelaySource: "relay-2", Client: "Clash Verge Rev", Name: "机场", Data: nodes("HK"), URL: link},
		{ID: "lists", SourceID: "s-lists", RelaySource: "relay-3", Client: "Clash Verge Rev", Name: "转换", Data: nodes("HK"), URL: link, Providers: true},
	}
	discoverProxyConfigs = func([]byte) ([]proxyimport.Config, error) { return configs, nil }
	send := func(action, body string) (managedproxy.Store, managedproxy.Source) {
		t.Helper()
		if w := configImportRequest(s, "POST", "/api/proxy/"+action, body, true); w.Code != 200 {
			t.Fatal(action, body, w.Code, w.Body.String())
		}
		if job := awaitJobIdle(t, &s.jobs); job.Error != "" {
			t.Fatal(action, body, job.Error)
		}
		p, err := managedproxy.Load(s.profile)
		if err != nil {
			t.Fatal(err)
		}
		return p, p.Sources[len(p.Sources)-1]
	}
	source := func(p managedproxy.Store, id string) managedproxy.Source {
		t.Helper()
		i := slices.IndexFunc(p.Sources, func(src managedproxy.Source) bool { return src.ID == id })
		if i < 0 {
			t.Fatal("no source", id)
		}
		return p.Sources[i]
	}

	// The user's own import of it, and then the 前置: two sources.
	_, own := send("import-local", `{"id":"link"}`)
	p, first := send("import-local", `{"id":"link","relay":true}`)
	if own.ID != "s-link" || first.ID == own.ID || !reflect.DeepEqual(source(p, own.ID), own) || own.IsRelaySubscription() {
		t.Errorf("the user's own import became the 前置: %+v, then %+v", own, source(p, own.ID))
	}
	if !first.IsRelaySubscription() || first.Interval != 24 || first.Name != "Clash Verge Rev · 机场" {
		t.Errorf("with a link: %+v", first)
	}
	if _, src := send("import-local", `{"id":"lists","relay":true}`); !src.IsRelaySubscription() || src.Interval != 0 {
		t.Errorf("nodes its link does not have: relay %v, updated every %d h", src.IsRelaySubscription(), src.Interval)
	}
	p, file := send("import-local", `{"id":"file","relay":true}`)
	if !file.IsRelaySubscription() || file.Interval != 0 {
		t.Errorf("without a link: %+v", file)
	}
	if got := ferryRelaySourceID(p, "", func(string) string { return "" }); got != file.ID {
		t.Error("the last one imported is the relay without a route:", got)
	}

	// Its software lists other nodes now, while the route uses an old one.
	p.Selected = file.Nodes[0].ID
	if err := p.Save(s.profile); err != nil {
		t.Fatal(err)
	}
	configs[0].Data, configs[0].RelaySource = nodes("JP"), "relay-4"
	p, again := send("import-local", `{"id":"file","relay":true}`)
	if again.ID == file.ID || again.Nodes[0].Name != "JP" || source(p, file.ID).Nodes[0].Name != "HK" {
		t.Errorf("imported again: %+v", again)
	}

	count := len(p.Sources)
	if p, _ = send("import-local", `{"id":"file","relay":true}`); len(p.Sources) != count {
		t.Error("the same nodes became a second source")
	}

	// An update keeps the mark.
	p, _ = send("refresh", `{"id":"`+again.ID+`","content":`+strconv.Quote(string(nodes("SG")))+`}`)
	if src := source(p, again.ID); !src.IsRelaySubscription() || src.Nodes[0].Name != "SG" {
		t.Errorf("updated: %+v", src)
	}

	// Node links, and what the interface is told.
	count = len(p.Sources)
	p, typed := send("import", `{"name":"前置订阅","relay":true,"content":"ss://YWVzLTEyOC1nY206cA@one.example.test:443#A\nss://YWVzLTEyOC1nY206cA@two.example.test:443#B"}`)
	if len(p.Sources) != count+1 || len(typed.Nodes) != 2 || !typed.IsRelaySubscription() {
		t.Errorf("node links: %+v", typed)
	}
	var view struct {
		Sources []struct {
			ID    string `json:"id"`
			Relay bool   `json:"relay"`
		} `json:"sources"`
	}
	w := configImportRequest(s, "GET", "/api/proxy", "", true)
	if err := json.Unmarshal(w.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	for _, src := range view.Sources {
		if src.Relay != source(p, src.ID).Relay {
			t.Errorf("%s: relay %v in the reply", src.ID, src.Relay)
		}
	}
	for action, body := range map[string]string{"refresh": `{"id":"s-link","relay":true}`, "import-local": `{"id":"link","relay":true,"confirm_refresh":"x"}`} {
		if w := configImportRequest(s, "POST", "/api/proxy/"+action, body, true); w.Code != 400 {
			t.Error("relay taken by", action, body, w.Code)
		}
	}
}
