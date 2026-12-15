package verify

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMedian(t *testing.T) {
	for _, tt := range []struct {
		in   []int64
		want int64
	}{
		{nil, 0},
		{[]int64{7}, 7},
		{[]int64{9, 1, 5}, 5},
		{[]int64{4, 1, 3, 2}, 2},
	} {
		if got := median(tt.in); got != tt.want {
			t.Errorf("median(%v) = %d, want %d", tt.in, got, tt.want)
		}
	}
}

// TestEncodedFiles: every file is served compressed, with its type, and the
// bytes sent are counted; a compressed file is kept by content.
func TestEncodedFiles(t *testing.T) {
	dir := t.TempDir()
	html := []byte(strings.Repeat("<p>hello</p>", 100))
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{"index.html": html, "index.wasm": {0, 'a', 's', 'm'}, "sub/x.pck": []byte("pck")} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cache := t.TempDir()
	h, err := newEncodedFiles(context.Background(), dir, Encoder{Cache: cache})
	if err != nil {
		t.Fatal(err)
	}
	get := func(path string) *http.Response {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		return rec.Result()
	}
	r := get("/")
	if r.StatusCode != http.StatusOK || r.Header.Get("Content-Encoding") != "gzip" || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("/: %d %v", r.StatusCode, r.Header)
	}
	zr, err := gzip.NewReader(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(zr)
	if err != nil || !bytes.Equal(got, html) {
		t.Errorf("/ decodes to %q, %v", got, err)
	}
	if r := get("/index.wasm"); r.Header.Get("Content-Type") != "application/wasm" {
		t.Errorf("index.wasm: %v", r.Header)
	}
	if r := get("/sub/x.pck"); r.StatusCode != http.StatusOK {
		t.Errorf("sub/x.pck: %d", r.StatusCode)
	}
	for _, p := range []string{"/missing", "/../" + filepath.Base(dir) + "/index.html"} {
		if r := get(p); r.StatusCode != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", p, r.StatusCode)
		}
	}
	var want int64
	for _, p := range []string{"/index.html", "/index.wasm", "/sub/x.pck"} {
		want += int64(len(h.bodies[p]))
	}
	if got := h.sent.Load(); got != want {
		t.Errorf("sent %d bytes, want %d", got, want)
	}
	kept, _ := filepath.Glob(filepath.Join(cache, "served", "*.gzip"))
	if len(kept) != 3 {
		t.Errorf("kept %q, want 3 files", kept)
	}
}

// TestEncoderBrotli: the brotli tool's output is served and kept, and a
// kept file is not compressed again.
func TestEncoderBrotli(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake tool is a shell script")
	}
	tools := t.TempDir()
	calls := filepath.Join(tools, "calls")
	tool := filepath.Join(tools, "brotli")
	script := "#!/bin/sh\necho \"$@\" >> " + calls + "\nprintf 'BR:'; cat \"$4\"\n"
	if err := os.WriteFile(tool, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "index.wasm")
	if err := os.WriteFile(file, []byte("wasm"), 0o644); err != nil {
		t.Fatal(err)
	}
	e := Encoder{Brotli: tool, Cache: t.TempDir()}
	if e.Encoding() != "br" {
		t.Errorf("encoding %q", e.Encoding())
	}
	for range 2 {
		body, err := e.encode(context.Background(), file)
		if err != nil || string(body) != "BR:wasm" {
			t.Fatalf("encode = %q, %v", body, err)
		}
	}
	log, _ := os.ReadFile(calls)
	if got := strings.TrimSpace(string(log)); got != "-q 11 -c "+file {
		t.Errorf("brotli ran %q, want once with -q 11 -c", got)
	}
	if _, err := (Encoder{Brotli: filepath.Join(tools, "missing")}).encode(context.Background(), file); err == nil {
		t.Error("a missing brotli tool is not an error")
	}
}

// TestMeasureFirstFrame loads a fake game whose first frame waits for a
// 125 KB file: at 1 Mbit/s that takes a second, unthrottled a moment.
func TestMeasureFirstFrame(t *testing.T) {
	if os.Getenv("GDSLIM_E2E") == "" {
		t.Skip("set GDSLIM_E2E=1 to run headless Chrome")
	}
	chrome := os.Getenv("CHROME")
	if chrome == "" {
		var err error
		if chrome, err = FindChrome(); err != nil {
			t.Skip(err)
		}
	}
	game := func(kind string) string {
		dir := t.TempDir()
		script := `fetch('data.bin').then((r) => r.arrayBuffer()).then(() => document.getElementById('status').remove());`
		if kind == "broken" {
			script = `const n = document.getElementById('status-notice'); n.style.display = 'block'; n.innerText = 'WebGL not available';`
		}
		html := `<!DOCTYPE html><html><body><div id="status"><div id="status-notice" style="display:none"></div></div><script>` + script + `</script></body></html>`
		// Random bytes, so compression does not shrink them.
		data := make([]byte, 125_000)
		_, _ = rand.Read(data)
		if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(html), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "data.bin"), data, 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	o := Options{Chrome: chrome, Width: 320, Height: 200, Timeout: 20 * time.Second, Log: os.Stderr}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	// Three builds, as verify times the official, baseline and slim ones.
	others := []Build{{"official", game("")}, {"baseline", game("")}}
	ff, err := MeasureFirstFrame(ctx, o, others, game(""), t.TempDir(), Network{Mbps: 1, LatencyMs: 40, Loads: 2}, Encoder{})
	if err != nil {
		t.Fatal(err)
	}
	if ff.Encoding != "gzip" || len(ff.Builds) != 3 || len(ff.SlimDeltaMs) != 2 {
		t.Fatalf("%+v", ff)
	}
	for i, l := range ff.Builds {
		if want := []string{"official", "baseline", "slim"}[i]; l.Name != want || len(l.RunsMs) != 2 ||
			l.ReadyMs < 900 || l.TransferredBytes < 100_000 || l.Failure != "" {
			t.Errorf("1 Mbit/s, build %d (want %s): %+v", i, want, l)
		}
	}
	if d := ff.SlimDeltaMs["official"]; d != ff.Builds[2].ReadyMs-ff.Builds[0].ReadyMs {
		t.Errorf("slim less official: %d", d)
	}

	fast, err := MeasureFirstFrame(ctx, o, others[:1], game("broken"), t.TempDir(), Network{Mbps: 1000, Loads: 2}, Encoder{})
	if err != nil {
		t.Fatal(err)
	}
	if official := fast.Builds[0]; official.ReadyMs >= ff.Builds[0].ReadyMs || official.Failure != "" {
		t.Errorf("1000 Mbit/s: %+v, not sooner than at 1 Mbit/s (%d ms)", official, ff.Builds[0].ReadyMs)
	}
	// A build that does not start is loaded once and has no time.
	if slim := fast.Builds[1]; !strings.Contains(slim.Failure, "WebGL not available") || len(slim.RunsMs) != 0 || len(fast.SlimDeltaMs) != 0 {
		t.Errorf("broken slim build: %+v", fast)
	}
}

// TestServeIsolated: builds are served with COOP and COEP only when they
// are to be cross-origin isolated, by both servers verify runs.
func TestServeIsolated(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("<p>x</p>"), 0o644); err != nil {
		t.Fatal(err)
	}
	files, err := newEncodedFiles(context.Background(), dir, Encoder{})
	if err != nil {
		t.Fatal(err)
	}
	for _, isolated := range []bool{false, true} {
		o := Options{CrossOriginIsolated: isolated}
		for name, h := range map[string]http.Handler{"files": http.FileServer(http.Dir(dir)), "encoded": files} {
			w := httptest.NewRecorder()
			o.serve(h).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
			coop, coep := w.Header().Get("Cross-Origin-Opener-Policy"), w.Header().Get("Cross-Origin-Embedder-Policy")
			if w.Code != http.StatusOK || isolated != (coop == "same-origin") || isolated != (coep == "require-corp") || !isolated && coop+coep != "" {
				t.Errorf("%s, isolated %v: %d, COOP %q, COEP %q", name, isolated, w.Code, coop, coep)
			}
		}
	}
}
