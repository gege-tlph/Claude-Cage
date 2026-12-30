package cage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// aptDownloadHarness runs the transfer of apt-download.py as main does, in
// one process and with the archives given instead of APT's list, and prints
// which of them reached the cache.
const aptDownloadHarness = `
import importlib.util, json, sys
spec = importlib.util.spec_from_file_location("apt_download", sys.argv[1])
module = importlib.util.module_from_spec(spec)
sys.dont_write_bytecode = True
spec.loader.exec_module(module)
given = json.load(sys.stdin)
for name, value in given["constants"].items():
    setattr(module, name, value)
if "uris" in given:
    print(json.dumps([module.addresses(uri) for uri in given["uris"]]))
    sys.exit()
if "config" in given:
    try:
        print(json.dumps(module.proxies(given["config"])))
    except module.LeaveToAPT as reason:
        print(json.dumps(str(reason)))
    sys.exit()
archives = [module.Archive(a["sources"], a["name"], a["size"], a["digest"]) for a in given["archives"]]
counts = []
transfer = module.Transfer(archives, given["staging"], given["proxies"], "agent/1", lambda *count: counts.append(count))
whole = transfer.run()
if given.get("stopped"):
    def stopped(*_):
        print("stopped")
        module.os._exit(0)
    sys.stdout.flush()
    module.os.replace = stopped
there = [a.name for a in transfer.publish(given["cache"])]
assert counts == sorted(counts) and counts[-1][0] <= counts[-1][1], counts
print(json.dumps({"whole": whole, "there": there, "received": counts[-1][0]}))
`

type aptArchive struct {
	Sources []string `json:"sources"`
	Name    string   `json:"name"`
	Size    int      `json:"size"`
	Digest  string   `json:"digest"`
}

type aptDownloadRun struct {
	python, dir, cache string
	constants          map[string]any
	proxies            map[string]string
	env                []string
}

func newAPTDownload(t *testing.T) *aptDownloadRun {
	t.Helper()
	python := ""
	for _, name := range []string{"python3", "python"} {
		if path, err := exec.LookPath(name); err == nil && exec.Command(path, "-I", "-c", "import ssl").Run() == nil {
			python = path
			break
		}
	}
	if python == "" {
		t.Skip("python unavailable")
	}
	dir := t.TempDir()
	r := &aptDownloadRun{python: python, dir: dir, cache: filepath.Join(dir, "archives"),
		constants: map[string]any{"PART": 256 << 10, "LEAST_SPLIT": 64 << 10}, proxies: map[string]string{}}
	for path, content := range map[string]string{"apt_download.py": aptDownload, "harness.py": aptDownloadHarness} {
		if err := os.WriteFile(filepath.Join(dir, path), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(r.cache, 0o755); err != nil {
		t.Fatal(err)
	}
	return r
}

func (r *aptDownloadRun) command(ctx context.Context, t *testing.T, input map[string]any) *exec.Cmd {
	t.Helper()
	input["constants"] = r.constants
	data, err := json.Marshal(input)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, r.python, filepath.Join(r.dir, "harness.py"), filepath.Join(r.dir, "apt_download.py"))
	cmd.Stdin = bytes.NewReader(data)
	cmd.Env = append(os.Environ(), "PYTHONDONTWRITEBYTECODE=1", "http_proxy=", "https_proxy=", "HTTP_PROXY=", "HTTPS_PROXY=", "no_proxy=", "NO_PROXY=")
	cmd.Env = append(cmd.Env, r.env...)
	return cmd
}

func (r *aptDownloadRun) ask(t *testing.T, input map[string]any, answer any) {
	t.Helper()
	out, err := r.command(t.Context(), t, input).CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	// The answer is the last line, after what the download says.
	lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
	if err := json.Unmarshal(lines[len(lines)-1], answer); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func (r *aptDownloadRun) transferInput(archives []aptArchive) map[string]any {
	return map[string]any{"archives": archives, "staging": filepath.Join(r.dir, "parts"), "cache": r.cache, "proxies": r.proxies}
}

type aptDownloadResult struct {
	Whole    bool     `json:"whole"`
	There    []string `json:"there"`
	Received int      `json:"received"`
}

// fetch runs the transfer and checks that the cache holds exactly what the
// answer names, with the right content, and nothing half done.
func (r *aptDownloadRun) fetch(t *testing.T, content map[string][]byte, archives []aptArchive) aptDownloadResult {
	t.Helper()
	var result aptDownloadResult
	r.ask(t, r.transferInput(archives), &result)
	entries, err := os.ReadDir(r.cache)
	if err != nil {
		t.Fatal(err)
	}
	found := 0
	for _, entry := range entries {
		if entry.IsDir() {
			if left, _ := os.ReadDir(filepath.Join(r.cache, entry.Name())); len(left) != 0 {
				t.Errorf("left in %s: %v", entry.Name(), left)
			}
			continue
		}
		found++
		data, err := os.ReadFile(filepath.Join(r.cache, entry.Name()))
		if err != nil || !bytes.Equal(data, content[entry.Name()]) {
			t.Errorf("%s is not the archive APT named (%d bytes, %v)", entry.Name(), len(data), err)
		}
	}
	if found != len(result.There) {
		t.Errorf("%d archives in the cache, %d named", found, len(result.There))
	}
	return result
}

func aptContent(seed, size int) []byte {
	data := make([]byte, size)
	for i := range data {
		data[i] = byte((i/8191 + i*7 + seed) % 251)
	}
	return data
}

// aptPool is what an archive server has: two large packages and many small.
func aptPool(base string) (map[string][]byte, []aptArchive) {
	content := map[string][]byte{"kernel_1%3a6.12_amd64.deb": aptContent(1, 3<<20+77), "fonts_1_all.deb": aptContent(2, 2<<20)}
	order := []string{"kernel_1%3a6.12_amd64.deb", "fonts_1_all.deb"}
	for i := range 30 {
		name := fmt.Sprintf("small%d_1_amd64.deb", i)
		content[name] = aptContent(10+i, 900+i*701)
		order = append(order, name)
	}
	var archives []aptArchive
	for _, name := range order {
		archives = append(archives, aptArchive{Sources: []string{base + "/pool/" + strings.ReplaceAll(name, "%", "%25")}, Name: name,
			Size: len(content[name]), Digest: fmt.Sprintf("%x", sha256.Sum256(content[name]))})
	}
	return content, archives
}

func servePool(content map[string][]byte, w http.ResponseWriter, r *http.Request) {
	data, ok := content[strings.TrimPrefix(r.URL.Path, "/pool/")]
	if !ok {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

func TestPackageFetchUsesFewKeptConnections(t *testing.T) {
	t.Parallel()
	r := newAPTDownload(t)
	var content map[string][]byte
	var opened, active, peak, ranged atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		now := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); now > old && !peak.CompareAndSwap(old, now); old = peak.Load() {
		}
		if q.Header.Get("User-Agent") != "agent/1" || q.Header.Get("Accept-Encoding") != "identity" {
			t.Errorf("unlike APT's request: %v", q.Header)
		}
		if q.Header.Get("Range") != "" {
			ranged.Add(1)
		}
		time.Sleep(15 * time.Millisecond)
		servePool(content, w, q)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			opened.Add(1)
		}
	}
	server.Start()
	defer server.Close()
	content, archives := aptPool(server.URL)
	result := r.fetch(t, content, archives)
	if !result.Whole || len(result.There) != len(archives) {
		t.Fatalf("not all there: %+v", result)
	}
	if p := peak.Load(); p < 3 || p > 6 {
		t.Errorf("%d requests at once", p)
	}
	// 32 archives in some 50 requests: the connections are kept.
	if n := opened.Load(); n > 14 {
		t.Errorf("%d connections opened", n)
	}
	if ranged.Load() < 15 {
		t.Errorf("%d parts of the large archives", ranged.Load())
	}
	if left, _ := os.ReadDir(filepath.Join(r.dir, "parts")); len(left) != 0 {
		t.Errorf("parts left behind: %v", left)
	}
}

// Nothing that differs from APT's signed list reaches its cache: APT itself
// compares only the size of what it finds there.
func TestPackageFetchPublishesOnlyWhatAPTNamed(t *testing.T) {
	t.Parallel()
	r := newAPTDownload(t)
	var content map[string][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		served := map[string][]byte{}
		for name, data := range content {
			served[name] = data
		}
		for _, name := range []string{"kernel_1%3a6.12_amd64.deb", "small3_1_amd64.deb"} {
			altered := bytes.Clone(content[name])
			altered[len(altered)/2] ^= 1
			served[name] = altered
		}
		served["small4_1_amd64.deb"] = content["small4_1_amd64.deb"][1:]
		servePool(served, w, q)
	}))
	defer server.Close()
	content, archives := aptPool(server.URL)
	result := r.fetch(t, content, archives)
	if len(result.There) != len(archives)-3 {
		t.Fatalf("published: %+v", result)
	}
	// The altered ones are fetched anew the next time, not kept.
	if left, _ := filepath.Glob(filepath.Join(r.dir, "parts", "kernel_*")); len(left) != 0 {
		t.Errorf("altered parts kept: %v", left)
	}
}

func TestPackageFetchSurvivesDropsAndServersWithoutRanges(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"drops", "no ranges", "wrong range", "busy"} {
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			r := newAPTDownload(t)
			var content map[string][]byte
			var sent atomic.Int64
			var mu sync.Mutex
			seen := map[string]int{}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				mu.Lock()
				seen[q.URL.Path+q.Header.Get("Range")]++
				first := seen[q.URL.Path+q.Header.Get("Range")] == 1
				mu.Unlock()
				switch {
				case mode == "drops" && first && q.Header.Get("Range") != "":
					// Half of the part, then the connection breaks.
					var from, to int
					fmt.Sscanf(q.Header.Get("Range"), "bytes=%d-%d", &from, &to)
					data := content[strings.TrimPrefix(q.URL.Path, "/pool/")]
					if to-from < 4096 {
						servePool(content, w, q)
						return
					}
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", from, to, len(data)))
					w.Header().Set("Content-Length", fmt.Sprint(to+1-from))
					w.WriteHeader(http.StatusPartialContent)
					n, _ := w.Write(data[from : from+(to-from)/2])
					sent.Add(int64(n))
					w.(http.Flusher).Flush()
					panic(http.ErrAbortHandler)
				case mode == "no ranges":
					q.Header.Del("Range")
				case mode == "wrong range" && q.Header.Get("Range") != "":
					w.Header().Set("Content-Range", "bytes 0-1/2")
					w.WriteHeader(http.StatusPartialContent)
					io.WriteString(w, "xx")
					return
				case mode == "busy" && first:
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				counted := &countingWriter{ResponseWriter: w, sent: &sent}
				servePool(content, counted, q)
			}))
			server.Config.ErrorLog = nil
			defer server.Close()
			content, archives := aptPool(server.URL)
			if mode == "drops" || mode == "busy" {
				archives = archives[:6]
			}
			result := r.fetch(t, content, archives)
			total := 0
			for _, a := range archives {
				total += a.Size
			}
			switch mode {
			case "drops", "busy":
				if !result.Whole || len(result.There) != len(archives) {
					t.Fatalf("not resumed: %+v", result)
				}
				if n := sent.Load(); n > int64(total)*3/2 {
					t.Errorf("%d bytes sent for %d", n, total)
				}
			default:
				// The large ones need ranges: they are APT's.
				if result.Whole || len(result.There) != len(archives)-2 {
					t.Fatalf("%+v", result)
				}
			}
		})
	}
}

type countingWriter struct {
	http.ResponseWriter
	sent *atomic.Int64
}

func (w *countingWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.sent.Add(int64(n))
	return n, err
}

// One connection that hardly moves does not hold up the end: another takes
// over what it has left.
func TestPackageFetchLeavesASlowConnection(t *testing.T) {
	t.Parallel()
	r := newAPTDownload(t)
	r.constants["SLOW"] = 1
	r.constants["LEAST_SPLIT"] = 1 << 20
	var content map[string][]byte
	var slow atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Range") == "" || slow.Add(1) > 2 {
			servePool(content, w, q)
			return
		}
		servePool(content, writerFunc{w, func(p []byte) (int, error) {
			for i := range p {
				if _, err := w.Write(p[i : i+1]); err != nil {
					return i, err
				}
				w.(http.Flusher).Flush()
				select {
				case <-q.Context().Done():
					return i + 1, q.Context().Err()
				case <-time.After(20 * time.Millisecond):
				}
			}
			return len(p), nil
		}}, q)
	}))
	defer server.Close()
	content, archives := aptPool(server.URL)
	began := time.Now()
	if result := r.fetch(t, content, archives); !result.Whole || slow.Load() < 3 {
		t.Fatalf("%+v after %d parts", result, slow.Load())
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("the slow connections held it up for %v", took)
	}
}

// A stop part way loses nothing that arrived.
func TestPackageFetchGoesOnAfterAStop(t *testing.T) {
	t.Parallel()
	r := newAPTDownload(t)
	var content map[string][]byte
	var sent atomic.Int64
	var slow atomic.Bool
	slow.Store(true)
	half := make(chan struct{})
	var once sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		servePool(content, writerFunc{w, func(p []byte) (int, error) {
			for start := 0; slow.Load() && start < len(p); start += 16 << 10 {
				n, err := w.Write(p[start:min(len(p), start+16<<10)])
				if sent.Add(int64(n)) > 2<<20 {
					once.Do(func() { close(half) })
				}
				if err != nil {
					return start + n, err
				}
				w.(http.Flusher).Flush()
				time.Sleep(4 * time.Millisecond)
				if start+16<<10 >= len(p) {
					return len(p), nil
				}
			}
			n, err := w.Write(p)
			sent.Add(int64(n))
			return n, err
		}}, q)
	}))
	defer server.Close()
	content, archives := aptPool(server.URL)
	archives = archives[:2]
	ctx, stop := context.WithCancel(t.Context())
	cmd := r.command(ctx, t, r.transferInput(archives))
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-half:
	case <-time.After(30 * time.Second):
		t.Fatal("nothing arrived")
	}
	stop()
	_ = cmd.Wait()
	server.CloseClientConnections()
	saved := 0
	_ = filepath.WalkDir(filepath.Join(r.dir, "parts"), func(path string, d os.DirEntry, err error) error {
		if info, e := d.Info(); err == nil && e == nil && !d.IsDir() {
			saved += int(info.Size())
		}
		return nil
	})
	if saved < 1<<20 {
		t.Fatalf("%d bytes kept", saved)
	}
	slow.Store(false)
	sent.Store(0)
	result := r.fetch(t, content, archives)
	total := archives[0].Size + archives[1].Size
	if !result.Whole || len(result.There) != 2 || result.Received != total {
		t.Fatalf("not gone on with: %+v", result)
	}
	// What the system's buffers took of parts given up counts as sent too.
	if n := int(sent.Load()); n > total-saved+(1<<20) || n >= total {
		t.Errorf("%d bytes sent for the %d missing", n, total-saved)
	}
}

type writerFunc struct {
	http.ResponseWriter
	write func([]byte) (int, error)
}

func (w writerFunc) Write(p []byte) (int, error) { return w.write(p) }

// A line that is away for a while, with an error at once each time, costs
// nothing that arrived: the archives are not left to APT for it.
func TestPackageFetchOutlastsAnOutage(t *testing.T) {
	t.Parallel()
	r := newAPTDownload(t)
	r.constants["TRIES"] = 2
	var content map[string][]byte
	var sent atomic.Int64
	var mu sync.Mutex
	var away time.Time
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		mu.Lock()
		if away.IsZero() && sent.Load() > 1<<20 {
			away = time.Now()
		}
		out := !away.IsZero() && time.Since(away) < 4*time.Second
		mu.Unlock()
		if out {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		servePool(content, &countingWriter{ResponseWriter: w, sent: &sent}, q)
	}))
	defer server.Close()
	content, archives := aptPool(server.URL)
	if result := r.fetch(t, content, archives); !result.Whole || len(result.There) != len(archives) {
		t.Fatalf("left to APT after an outage: %+v", result)
	}
}

// An archive that alone is refused is left to APT; the others arrive.
func TestPackageFetchLeavesOneRefusedArchive(t *testing.T) {
	t.Parallel()
	r := newAPTDownload(t)
	// Its parts keep every connection at first, for longer than STALL in all.
	r.constants["PART"] = 64 << 10
	r.constants["LEAST_SPLIT"] = 32 << 10
	r.constants["TRIES"] = 2
	r.constants["STALL"] = 4
	var content map[string][]byte
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if strings.HasSuffix(q.URL.Path, "/fonts_1_all.deb") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		servePool(content, w, q)
	}))
	defer server.Close()
	content, archives := aptPool(server.URL)
	result := r.fetch(t, content, archives)
	if result.Whole || len(result.There) != len(archives)-1 || strings.Contains(strings.Join(result.There, " "), "fonts_1") {
		t.Fatalf("%+v", result)
	}
}

// Answers that take longer to begin than a slow connection is given are not
// asked for again and again.
func TestPackageFetchWaitsForLateAnswers(t *testing.T) {
	t.Parallel()
	r := newAPTDownload(t)
	r.constants["SLOW"] = 1
	// Fewer parts than connections, and too small to split: some are idle.
	r.constants["PART"] = 1 << 20
	r.constants["LEAST_SPLIT"] = 1 << 20
	r.constants["STALL"] = 8
	r.constants["SILENCE"] = 8
	var content map[string][]byte
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		asked.Add(1)
		time.Sleep(1600 * time.Millisecond)
		servePool(content, w, q)
	}))
	defer server.Close()
	content, archives := aptPool(server.URL)
	if result := r.fetch(t, content, archives[:1]); !result.Whole {
		t.Fatalf("%+v after %d requests", result, asked.Load())
	}
	if n := asked.Load(); n > 20 {
		t.Errorf("%d requests", n)
	}
}

// A stop once everything has arrived, before it has its place in the cache,
// loses nothing either.
func TestPackageFetchKeepsWhatWasNotPublished(t *testing.T) {
	t.Parallel()
	r := newAPTDownload(t)
	var content map[string][]byte
	var asked atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		asked.Add(1)
		servePool(content, w, q)
	}))
	defer server.Close()
	content, archives := aptPool(server.URL)
	input := r.transferInput(archives)
	input["stopped"] = true
	if out, err := r.command(t.Context(), t, input).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	if left, _ := filepath.Glob(filepath.Join(r.cache, "*.deb")); len(left) != 0 || asked.Load() == 0 {
		t.Fatalf("not stopped before the cache: %v", left)
	}
	asked.Store(0)
	if result := r.fetch(t, content, archives); !result.Whole || len(result.There) != len(archives) || asked.Load() != 0 {
		t.Fatalf("fetched again with %d requests: %+v", asked.Load(), result)
	}
}

// The next source of a mirror list takes over from one that lacks an
// archive, and a server out of reach ends the attempt soon.
func TestPackageFetchFallsBackToTheNextSource(t *testing.T) {
	t.Parallel()
	r := newAPTDownload(t)
	var content map[string][]byte
	empty := httptest.NewServer(http.NotFoundHandler())
	defer empty.Close()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { servePool(content, w, q) }))
	defer server.Close()
	content, archives := aptPool(server.URL)
	for i := range archives {
		archives[i].Sources = append([]string{strings.Replace(archives[i].Sources[0], server.URL, empty.URL, 1)}, archives[i].Sources...)
	}
	if result := r.fetch(t, content, archives); !result.Whole {
		t.Fatalf("%+v", result)
	}

	gone := newAPTDownload(t)
	gone.constants["SILENCE"] = 2
	closed := httptest.NewServer(http.NotFoundHandler())
	address := closed.URL
	closed.Close()
	content, archives = aptPool(address)
	began := time.Now()
	if result := gone.fetch(t, content, archives); result.Whole || len(result.There) != 0 {
		t.Fatalf("%+v", result)
	}
	if took := time.Since(began); took > 20*time.Second {
		t.Errorf("gave up after %v", took)
	}
}

// The maintenance proxy of a tools update asks for a name and a password,
// and passes HTTPS on as a tunnel.
func TestPackageFetchThroughTheInstallProxy(t *testing.T) {
	t.Parallel()
	var content map[string][]byte
	handler := http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		if q.Header.Get("Proxy-Authorization") != "" {
			t.Error("the proxy's password reached the source")
		}
		servePool(content, w, q)
	})
	for _, scheme := range []string{"http", "https"} {
		t.Run(scheme, func(t *testing.T) {
			r := newAPTDownload(t)
			server := httptest.NewServer(handler)
			if scheme == "https" {
				server.Close()
				server = httptest.NewTLSServer(handler)
				ca := filepath.Join(r.dir, "ca.pem")
				if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0o600); err != nil {
					t.Fatal(err)
				}
				r.env = append(r.env, "SSL_CERT_FILE="+ca)
			}
			defer server.Close()
			var used atomic.Int32
			proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
				if q.Header.Get("Proxy-Authorization") != "Basic "+base64.StdEncoding.EncodeToString([]byte("install:to/ken")) {
					w.WriteHeader(http.StatusProxyAuthRequired)
					return
				}
				used.Add(1)
				if q.Method != http.MethodConnect {
					q.Header.Del("Proxy-Authorization")
					q.RequestURI = ""
					answer, err := http.DefaultTransport.RoundTrip(q)
					if err != nil {
						w.WriteHeader(http.StatusBadGateway)
						return
					}
					defer answer.Body.Close()
					for name, values := range answer.Header {
						w.Header()[name] = values
					}
					w.WriteHeader(answer.StatusCode)
					_, _ = io.Copy(w, answer.Body)
					return
				}
				remote, err := net.Dial("tcp", q.Host)
				if err != nil {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				defer remote.Close()
				local, _, _ := w.(http.Hijacker).Hijack()
				defer local.Close()
				_, _ = io.WriteString(local, "HTTP/1.1 200 Connection Established\r\n\r\n")
				go func() { _, _ = io.Copy(remote, local); remote.Close() }()
				_, _ = io.Copy(local, remote)
			}))
			defer proxy.Close()
			r.proxies[scheme] = strings.Replace(proxy.URL, "http://", "http://install:to%2Fken@", 1)
			var archives []aptArchive
			content, archives = aptPool(server.URL)
			if result := r.fetch(t, content, archives); !result.Whole || used.Load() == 0 {
				t.Fatalf("%+v, proxy used %d times", result, used.Load())
			}
		})
	}
}

// The addresses and the proxy are those APT would use; what only APT
// understands is left to it.
func TestPackageFetchReadsAPTsSettings(t *testing.T) {
	t.Parallel()
	r := newAPTDownload(t)
	var got [][]string
	r.ask(t, map[string]any{"uris": []string{"https://deb.nodesource.com/node_24.x/pool/a.deb", "file:/var/cache/x/a.deb", "mirror+file:/etc/apt/no-such.list/pool/a.deb"}}, &got)
	if len(got) != 3 || len(got[0]) != 1 || len(got[1]) != 0 || len(got[2]) != 0 {
		t.Fatalf("addresses: %v", got)
	}
	for _, c := range []struct {
		config map[string]string
		env    []string
		want   string
	}{
		{nil, nil, `{"http":"","https":""}`},
		{map[string]string{"acquire::http::proxy": "http://u:p@127.0.0.1:1", "acquire::http::timeout": "30"}, nil, `{"http":"http://u:p@127.0.0.1:1","https":"http://u:p@127.0.0.1:1"}`},
		{map[string]string{"acquire::http::proxy": "DIRECT"}, []string{"http_proxy=http://127.0.0.1:2", "https_proxy=http://127.0.0.1:3"}, `{"http":"","https":""}`},
		{nil, []string{"https_proxy=http://127.0.0.1:3"}, `{"http":"","https":"http://127.0.0.1:3"}`},
		{map[string]string{"acquire::https::proxy": "socks5h://127.0.0.1:1"}, nil, `"the proxy is not an HTTP proxy"`},
		{map[string]string{"acquire::https::proxy::deb.debian.org": "DIRECT"}, nil, `"APT has download settings of its own"`},
		{map[string]string{"acquire::http::proxy-auto-detect": "/usr/bin/x"}, nil, `"APT has download settings of its own"`},
		{map[string]string{"acquire::https::cainfo": "/etc/ca.pem"}, nil, `"APT has download settings of its own"`},
	} {
		r.env = c.env
		config := c.config
		if config == nil {
			config = map[string]string{}
		}
		var answer any
		r.ask(t, map[string]any{"config": config}, &answer)
		data, _ := json.Marshal(answer)
		if string(data) != c.want {
			t.Errorf("%v %v: %s, want %s", c.config, c.env, data, c.want)
		}
	}
}

// Once an installation is through, what the download had kept of its archives
// goes, those APT fetched itself; what it kept of others stays for them.
func TestPackageFetchTidiesAfterTheInstallation(t *testing.T) {
	t.Parallel()
	shell, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash unavailable")
	}
	root := filepath.ToSlash(t.TempDir())
	run := func(kept ...string) string {
		for _, name := range kept {
			if err := os.MkdirAll(filepath.Join(root, "archives-parts", name), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command(shell, "-s")
		cmd.Stdin = strings.NewReader("set -euo pipefail\nsudo() { \"$@\"; }\napt-config() { echo \"archives='" + root + "/archives/'\"; }\n" + aptFetch + "\ncage_apt_fetch_tidy\n")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		entries, err := os.ReadDir(filepath.Join(root, "archives-parts"))
		if err != nil {
			return "no folder"
		}
		names := []string{}
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return strings.Join(names, " ")
	}
	if err := os.Mkdir(filepath.Join(root, "archives"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "archives", "sway_1.10.1-2+b1_amd64.deb"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := run("sway_1.10.1-2+b1_amd64.deb-0123456789abcdef", "kernel_1_amd64.deb-0123456789abcdef"); got != "kernel_1_amd64.deb-0123456789abcdef" {
		t.Errorf("kept %q", got)
	}
	if err := os.RemoveAll(filepath.Join(root, "archives-parts")); err != nil {
		t.Fatal(err)
	}
	for range 2 { // The second time without the folder.
		if got := run(); got != "no folder" {
			t.Errorf("kept %q", got)
		}
	}
	if got := run("sway_1.10.1-2+b1_amd64.deb-0123456789abcdef"); got != "no folder" {
		t.Errorf("kept %q", got)
	}
}
