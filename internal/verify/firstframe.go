package verify

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"mime"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"sync/atomic"
	"time"
)

// Network is the connection a first-frame measurement loads each build
// over, as benchmarks/ttff.sh does: DevTools' network emulation, with every
// file compressed as a CDN would serve it.
type Network struct {
	// Mbps is the download speed in Mbit/s; the upload is 5 Mbit/s.
	Mbps float64 `json:"mbps"`
	// LatencyMs is added to every request.
	LatencyMs int `json:"latency_ms"`
	// Encoding is the Content-Encoding the files are served with: br
	// (brotli -q 11) or, with no brotli tool, gzip (-9).
	Encoding string `json:"encoding"`
	// Loads is how many times each build is loaded; the median counts.
	Loads int `json:"loads"`
}

// FirstFrame is how soon each build draws its first frame over a throttled
// connection. It is a measurement, never a reason to refuse.
type FirstFrame struct {
	Network
	// Builds are each build's times: the others MeasureFirstFrame was
	// given, in order, then the slim one.
	Builds []Load `json:"builds"`
	// SlimDeltaMs is the slim build's median less each other build's, by
	// name: negative when the slim build starts sooner. A build is left
	// out when it or the slim one had no first frame.
	SlimDeltaMs map[string]int64 `json:"slim_delta_ms"`
}

// Build is an export to time.
type Build struct {
	Name string
	Dir  string
}

// Load is one build's first-frame times.
type Load struct {
	Name string `json:"name"`
	// ReadyMs is the median time from navigation to the first frame.
	ReadyMs int64 `json:"ready_ms"`
	// RunsMs are every load's times, in order.
	RunsMs []int64 `json:"runs_ms"`
	// TransferredBytes is what the server sent for one load.
	TransferredBytes int64 `json:"transferred_bytes"`
	// Failure says why a load did not reach its first frame; the build
	// is not loaded again after one.
	Failure string `json:"failure,omitempty"`
}

// firstFrameCheck is readyCheck without gdslim's clock: Godot's default
// shell removes #status once engine.startGame() resolves, which is after
// the engine has run its first frame (godot_web_main runs the first main
// loop iteration itself). It answers "" until the page at origin is the one
// loaded, so about:blank, which has no #status either, does not count.
func firstFrameCheck(origin string) string {
	return `(() => {
	if (location.origin !== ` + strconv.Quote(origin) + ` || document.readyState === 'loading') return '';
	const n = document.getElementById('status-notice');
	if (n && n.style.display === 'block') return 'notice: ' + n.innerText.trim();
	return document.getElementById('status') ? '' : 'ready';
})()`
}

// Encoder compresses an export's files to serve them.
type Encoder struct {
	// Brotli is the brotli tool; empty serves gzip -9 instead.
	Brotli string
	// Cache is a folder that keeps compressed files by content (in
	// served/), since every export with the same template ships the same
	// index.wasm; empty keeps none.
	Cache string
}

// Encoding is the Content-Encoding the encoder serves.
func (e Encoder) Encoding() string {
	if e.Brotli != "" {
		return "br"
	}
	return "gzip"
}

func (e Encoder) encode(ctx context.Context, file string) ([]byte, error) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	kept := ""
	if e.Cache != "" {
		kept = filepath.Join(e.Cache, "served", hex.EncodeToString(sum[:])+"."+e.Encoding())
		if body, err := os.ReadFile(kept); err == nil {
			return body, nil
		}
	}
	var body []byte
	if e.Brotli != "" {
		var out, stderr bytes.Buffer
		cmd := exec.CommandContext(ctx, e.Brotli, "-q", "11", "-c", file)
		cmd.Stdout, cmd.Stderr = &out, &stderr
		if err := cmd.Run(); err != nil {
			return nil, fmt.Errorf("%s -q 11 %s: %v: %s", e.Brotli, file, err, bytes.TrimSpace(stderr.Bytes()))
		}
		body = out.Bytes()
	} else {
		var out bytes.Buffer
		w, _ := gzip.NewWriterLevel(&out, gzip.BestCompression)
		_, _ = w.Write(data)
		if err := w.Close(); err != nil {
			return nil, err
		}
		body = out.Bytes()
	}
	if kept != "" {
		// Another gdslim may keep the same file at once: write a file of
		// our own and rename it into place.
		if err := os.MkdirAll(filepath.Dir(kept), 0o755); err == nil {
			if f, err := os.CreateTemp(filepath.Dir(kept), ".partial-"); err == nil {
				_, werr := f.Write(body)
				if cerr := f.Close(); werr != nil || cerr != nil || os.Rename(f.Name(), kept) != nil {
					_ = os.Remove(f.Name())
				}
			}
		}
	}
	return body, nil
}

// encodedFiles serves every file under dir compressed, with no caching, and
// counts the bytes it sends.
type encodedFiles struct {
	encoding string
	bodies   map[string][]byte // by URL path
	sent     atomic.Int64
}

func newEncodedFiles(ctx context.Context, dir string, e Encoder) (*encodedFiles, error) {
	h := &encodedFiles{encoding: e.Encoding(), bodies: map[string][]byte{}}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		body, err := e.encode(ctx, p)
		if err != nil {
			return err
		}
		h.bodies["/"+filepath.ToSlash(rel)] = body
		return nil
	})
	return h, err
}

func (h *encodedFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := path.Clean(r.URL.Path)
	if name == "/" {
		name = "/index.html"
	}
	body, ok := h.bodies[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	typ := mime.TypeByExtension(path.Ext(name))
	if typ == "" {
		typ = "application/octet-stream"
	}
	w.Header().Set("Content-Type", typ)
	w.Header().Set("Content-Encoding", h.encoding)
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("Cache-Control", "no-store")
	if r.Method == http.MethodHead {
		return
	}
	n, _ := w.Write(body)
	h.sent.Add(int64(n))
}

// MeasureFirstFrame loads each of the other builds and the slim one
// n.Loads times over the throttled connection n, rotating which goes first,
// and times their first frames. These loads play no scenario and run
// without gdslim's clock: the game keeps the browser's own time, and gdslim
// times the load in real time, from navigation to the first frame. tmp
// holds the browser profiles.
func MeasureFirstFrame(ctx context.Context, o Options, others []Build, slimDir, tmp string, n Network, e Encoder) (FirstFrame, error) {
	n.Encoding = e.Encoding()
	if n.Loads < 1 {
		n.Loads = 1
	}
	builds := append(slices.Clone(others), Build{Name: "slim", Dir: slimDir})
	ff := FirstFrame{Network: n, Builds: make([]Load, len(builds)), SlimDeltaMs: map[string]int64{}}
	files := make([]*encodedFiles, len(builds))
	for i, b := range builds {
		ff.Builds[i] = Load{Name: b.Name, RunsMs: []int64{}}
		var err error
		if files[i], err = newEncodedFiles(ctx, b.Dir, e); err != nil {
			return ff, fmt.Errorf("compressing %s: %w", b.Dir, err)
		}
	}
	for round := range n.Loads {
		for k := range builds {
			i := (round + k) % len(builds)
			l := &ff.Builds[i]
			if l.Failure != "" {
				continue
			}
			ms, failure, err := loadOnce(ctx, o, files[i], tmp, n)
			if err != nil {
				return ff, err
			}
			if failure != "" {
				l.Failure = failure
				continue
			}
			l.RunsMs = append(l.RunsMs, ms)
		}
	}
	for i := range ff.Builds {
		l := &ff.Builds[i]
		// A failed load sent bytes too: say nothing rather than something
		// wrong.
		if l.Failure == "" {
			l.TransferredBytes = files[i].sent.Load() / int64(len(l.RunsMs))
		}
		l.ReadyMs = median(l.RunsMs)
	}
	slim := ff.Builds[len(ff.Builds)-1]
	for _, l := range ff.Builds[:len(ff.Builds)-1] {
		if l.Failure == "" && slim.Failure == "" {
			ff.SlimDeltaMs[l.Name] = slim.ReadyMs - l.ReadyMs
		}
	}
	return ff, nil
}

// median is the middle value, the lower of the two middle ones for an even
// count (as ttff.sh takes it), or 0 for none.
func median(ms []int64) int64 {
	if len(ms) == 0 {
		return 0
	}
	s := slices.Sorted(slices.Values(ms))
	return s[(len(s)-1)/2]
}

// loadOnce loads the files in a new browser over n and returns the time to
// the first frame, or why there was none.
func loadOnce(ctx context.Context, o Options, files *encodedFiles, tmp string, n Network) (ms int64, failure string, err error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, "", err
	}
	server := &http.Server{Handler: o.serve(files), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(ln) }()
	defer func() { _ = server.Close() }()

	p, closeBrowser, err := openPage(ctx, o, tmp, nil)
	if err != nil {
		return 0, "", err
	}
	defer closeBrowser()
	if err := p.send(ctx, "Network.enable", nil, nil); err != nil {
		return 0, "", err
	}
	if err := p.send(ctx, "Network.setCacheDisabled", map[string]any{"cacheDisabled": true}, nil); err != nil {
		return 0, "", err
	}
	if err := p.send(ctx, "Network.emulateNetworkConditions", map[string]any{
		"offline": false, "latency": n.LatencyMs,
		"downloadThroughput": n.Mbps * 1e6 / 8, "uploadThroughput": 5e6 / 8}, nil); err != nil {
		return 0, "", err
	}
	origin := "http://" + ln.Addr().String()
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	start := time.Now()
	if err := p.send(ctx, "Page.navigate", map[string]any{"url": origin + "/index.html"}, &nav); err != nil {
		return 0, "", err
	}
	if nav.ErrorText != "" {
		return 0, "navigation failed: " + nav.ErrorText, nil
	}
	if failure := p.waitFor(ctx, o.Timeout, firstFrameCheck(origin)); failure != "" {
		return 0, failure, ctx.Err()
	}
	return time.Since(start).Milliseconds(), "", nil
}
