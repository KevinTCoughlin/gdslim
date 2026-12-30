package serve

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	gdtemplate "github.com/kevintcoughlin/gdslim/internal/template"
)

// serveHTTP serves s through the http.Server the command uses, with its
// timeouts, and returns its address.
func serveHTTP(t *testing.T, s *Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := s.HTTPServer()
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

// closedWithin reports whether the server closes conn within d, reading
// (and dropping) whatever it sends first.
func closedWithin(t *testing.T, conn net.Conn, d time.Duration) bool {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(d))
	_, err := io.Copy(io.Discard, conn)
	var ne net.Error
	return !errors.As(err, &ne) || !ne.Timeout()
}

func hostRequest(t *testing.T, url, method, host string, header map[string]string, body io.Reader) *http.Response {
	t.Helper()
	req, _ := http.NewRequest(method, url, body)
	req.Host = host
	for k, v := range header {
		req.Header.Set(k, v)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp
}

// A server beyond loopback answers only the -host names and IP literals of
// its address, so a page whose name was rebound to it can't submit a job.
func TestHostCheckBeyondLoopback(t *testing.T) {
	lan := &net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 8370}
	ts := newServer(t, func(s *Server) { s.AllowHosts(lan, []string{"gdslim.lan", "other.lan:9000"}) })
	// The test server's connections arrive on 127.0.0.1: that is the IP
	// literal served here.
	for host, want := range map[string]int{
		"gdslim.lan:8370": 200, "GDSLIM.LAN": 200, "gdslim.lan.:1": 200,
		"other.lan:9000": 200, "other.lan.:9000": 200, "OTHER.LAN.:9000": 200,
		"other.lan:8370": 421, "other.lan.:8370": 421,
		"127.0.0.1:8370": 200, "127.0.0.1": 200, "localhost:8370": 200,
		"evil.example:8370": 421, "evil.example": 421, "gdslim.lan.evil.example": 421,
		"10.9.9.9:8370": 421, "[::1]:8370": 421, "192.0.2.10:8370": 421,
	} {
		if resp := hostRequest(t, ts.URL+"/", "GET", host, nil, nil); resp.StatusCode != want {
			t.Errorf("Host %q: %s, want %d", host, resp.Status, want)
		}
	}

	// DNS rebinding: evil.example now resolves to the server, so to the
	// browser the page and the server are one origin, and the same-origin
	// check passes. The Host check refuses it.
	archive := string(makeZip(t, project))
	ctype, body := form(t, map[string]string{"project": archive})
	resp := hostRequest(t, ts.URL+"/jobs", "POST", "evil.example:8370", map[string]string{
		"Content-Type": ctype, "Origin": "http://evil.example:8370", "Sec-Fetch-Site": "same-origin", "Accept": "application/json",
	}, body)
	if resp.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("rebound POST /jobs: %s, want 421", resp.Status)
	}
	if jobs := ts.m.List(); len(jobs) != 0 {
		t.Errorf("a rebound POST made a job: %+v", jobs)
	}
	// The same POST to the server's own address goes through.
	ctype, body = form(t, map[string]string{"project": archive})
	resp = hostRequest(t, ts.URL+"/jobs", "POST", "127.0.0.1:8370", map[string]string{
		"Content-Type": ctype, "Origin": "http://127.0.0.1:8370", "Sec-Fetch-Site": "same-origin", "Accept": "application/json",
	}, body)
	if resp.StatusCode != http.StatusCreated {
		t.Errorf("POST /jobs by IP literal: %s, want 201", resp.Status)
	}
}

func TestAllowHosts(t *testing.T) {
	var s Server
	line := s.AllowHosts(&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8370}, []string{"ignored.lan"})
	if strings.Join(s.Hosts, " ") != "localhost:8370 127.0.0.1:8370 [::1]:8370" || s.HostIPs || !strings.Contains(line, "localhost:8370") {
		t.Errorf("loopback: %v %v %q", s.Hosts, s.HostIPs, line)
	}
	line = s.AllowHosts(&net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 8370}, nil)
	if len(s.Hosts) != 0 || !s.HostIPs || !strings.Contains(line, "only Host headers that are IP literals of 192.0.2.10") {
		t.Errorf("no names: %v %v %q", s.Hosts, s.HostIPs, line)
	}
	line = s.AllowHosts(&net.TCPAddr{IP: net.IPv4zero, Port: 8370}, []string{"gdslim.lan"})
	if !s.HostIPs || !strings.Contains(line, "gdslim.lan") || !strings.Contains(line, "this machine's addresses") {
		t.Errorf("unspecified: %v %v %q", s.Hosts, s.HostIPs, line)
	}

	// With no -host, a name is refused even on the server's own address.
	ts := newServer(t, func(s *Server) { s.AllowHosts(&net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 8370}, nil) })
	if resp := hostRequest(t, ts.URL+"/", "GET", "gdslim.lan:8370", nil, nil); resp.StatusCode != 421 {
		t.Errorf("unnamed host: %s", resp.Status)
	}

	// On loopback, trailing dots on FQDNs with the server's port are accepted.
	loop := newServer(t, func(s *Server) { s.AllowHosts(&net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8370}, nil) })
	for host, want := range map[string]int{
		"localhost:8370":  200,
		"localhost.:8370": 200,
		"LOCALHOST.:8370": 200,
		"localhost.:9999": 421,
	} {
		if resp := hostRequest(t, loop.URL+"/", "GET", host, nil, nil); resp.StatusCode != want {
			t.Errorf("loopback Host %q: %s, want %d", host, resp.Status, want)
		}
	}
}

func TestParseHost(t *testing.T) {
	for in, want := range map[string]string{
		"gdslim.lan": "gdslim.lan", "GDSLIM.lan:8370": "gdslim.lan:8370", "example.com.": "example.com",
		"192.0.2.1": "192.0.2.1", "192.0.2.1:80": "192.0.2.1:80", "[2001:db8::1]:8370": "[2001:db8::1]:8370", "2001:db8::1": "2001:db8::1",
		"[2001:db8::1]": "2001:db8::1",
		"":              "", "*": "", "a b": "", "a/b": "", "-a.lan": "", "a.lan:99999": "", "[2001:db8::1]:0": "", "evil.example/": "",
		"[192.0.2.1]": "", "[[2001:db8::1]]": "",
	} {
		got, err := ParseHost(in)
		if (err != nil) != (want == "") || got != want {
			t.Errorf("ParseHost(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
}

func TestHostCheckIPv6Allowlist(t *testing.T) {
	lan := &net.TCPAddr{IP: net.ParseIP("192.0.2.10"), Port: 8370}
	for _, flagVal := range []string{"2001:db8::1", "[2001:db8::1]"} {
		t.Run("portless_"+flagVal, func(t *testing.T) {
			parsed, err := ParseHost(flagVal)
			if err != nil {
				t.Fatalf("ParseHost(%q): %v", flagVal, err)
			}
			ts := newServer(t, func(s *Server) { s.AllowHosts(lan, []string{parsed}) })
			for host, want := range map[string]int{
				"[2001:db8::1]":      200,
				"[2001:db8::1]:8370": 200,
				"[2001:db8::2]":      421,
				"[2001:db8::2]:8370": 421,
			} {
				if resp := hostRequest(t, ts.URL+"/", "GET", host, nil, nil); resp.StatusCode != want {
					t.Errorf("flag %q, Host %q: %s, want %d", flagVal, host, resp.Status, want)
				}
			}
		})
	}
	t.Run("with_port", func(t *testing.T) {
		parsed, err := ParseHost("[2001:db8::1]:8370")
		if err != nil {
			t.Fatalf("ParseHost: %v", err)
		}
		ts := newServer(t, func(s *Server) { s.AllowHosts(lan, []string{parsed}) })
		for host, want := range map[string]int{
			"[2001:db8::1]:8370": 200,
			"[2001:db8::1]":      421,
			"[2001:db8::1]:9999": 421,
		} {
			if resp := hostRequest(t, ts.URL+"/", "GET", host, nil, nil); resp.StatusCode != want {
				t.Errorf("Host %q: %s, want %d", host, resp.Status, want)
			}
		}
	})
}

// An idle kept-alive connection, and one that never sends its request,
// are closed.
func TestIdleConnectionsClosed(t *testing.T) {
	ts := newServer(t, func(s *Server) {
		s.Timeouts = Timeouts{Idle: 200 * time.Millisecond, ReadHeader: 200 * time.Millisecond}
	})
	addr := serveHTTP(t, ts.s)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_, _ = io.WriteString(conn, "GET /api/jobs HTTP/1.1\r\nHost: x\r\n\r\n")
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("GET: %s", resp.Status)
	}
	start := time.Now()
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if _, err := br.ReadByte(); err != io.EOF {
		t.Errorf("idle connection: %v after %s, want it closed", err, time.Since(start))
	}

	silent, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = silent.Close() }()
	_, _ = io.WriteString(silent, "GET / HTTP/1.1\r\n")
	if !closedWithin(t, silent, 3*time.Second) {
		t.Error("a connection that never finished its headers is still open")
	}
}

// startUpload sends POST /jobs's headers and the first bytes of its body,
// and returns the connection.
func startUpload(t *testing.T, addr string, length int) net.Conn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	_, err = fmt.Fprintf(conn, "POST /jobs HTTP/1.1\r\nHost: x\r\nAccept: application/json\r\nContent-Type: multipart/form-data; boundary=b\r\nContent-Length: %d\r\n\r\n--b\r\nContent-Disposition: form-data; name=\"project\"; filename=\"p.zip\"\r\n\r\n", length)
	if err != nil {
		t.Fatal(err)
	}
	return conn
}

// A body trickled in slower than the minimum rate is cut off, with 408,
// and the connection closed; an ordinary upload under the same pacing
// goes through.
func TestTrickledUploadCutOff(t *testing.T) {
	ts := newServer(t, func(s *Server) {
		s.Timeouts = Timeouts{UploadGrace: 300 * time.Millisecond, UploadMinRate: 1000}
	})
	addr := serveHTTP(t, ts.s)

	conn := startUpload(t, addr, 100_000)
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			if _, err := conn.Write([]byte("x")); err != nil {
				return
			}
		}
	}()
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("no response to a trickled upload: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusRequestTimeout || !strings.Contains(string(body), "too slow") {
		t.Errorf("trickled upload: %s %s", resp.Status, body)
	}
	if _, err := br.ReadByte(); err != io.EOF {
		t.Errorf("after a trickled upload: %v, want the connection closed", err)
	}
	if jobs := ts.m.List(); len(jobs) != 0 {
		t.Errorf("a trickled upload made a job")
	}

	resp2 := ts.post(t, "/jobs", map[string]string{"project": string(makeZip(t, project))}, nil)
	if resp2.StatusCode != http.StatusSeeOther {
		t.Errorf("ordinary upload: %s", resp2.Status)
	}
}

// An upload that stops sending is cut off when its next byte is due, not
// only when it sends again.
func TestStalledUploadCutOff(t *testing.T) {
	ts := newServer(t, func(s *Server) {
		s.Timeouts = Timeouts{UploadGrace: 200 * time.Millisecond, UploadMinRate: 1000, Upload: time.Second}
	})
	addr := serveHTTP(t, ts.s)
	conn := startUpload(t, addr, 100_000)
	if !closedWithin(t, conn, 4*time.Second) {
		t.Error("a stalled upload is still open")
	}
}

// Past -max-uploads at once, another upload is refused with 503 before its
// body is read; once one ends, the next goes through.
func TestUploadSlots(t *testing.T) {
	ts := newServer(t, func(s *Server) { s.MaxUploads = 1 })
	addr := serveHTTP(t, ts.s)
	first := startUpload(t, addr, 100_000)
	deadline := time.Now().Add(5 * time.Second)
	for len(ts.s.uploads) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the first upload never took its slot")
		}
		time.Sleep(10 * time.Millisecond)
	}
	resp := ts.post(t, "/jobs", map[string]string{"project": string(makeZip(t, project))}, map[string]string{"Accept": "application/json"})
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "-max-uploads") || resp.Header.Get("Retry-After") == "" {
		t.Errorf("second upload: %s %s", resp.Status, body)
	}
	_ = first.Close()
	for len(ts.s.uploads) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the first upload never gave its slot back")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if resp := ts.post(t, "/jobs", map[string]string{"project": string(makeZip(t, project))}, nil); resp.StatusCode != http.StatusSeeOther {
		t.Errorf("upload after the slot freed: %s", resp.Status)
	}
}

// The event stream outlives the read and write timeouts: each event gets
// the write timeout afresh, and no read deadline cancels it.
func TestEventStreamOutlivesTimeouts(t *testing.T) {
	ts := newServer(t, func(s *Server) {
		s.Timeouts = Timeouts{Read: 200 * time.Millisecond, Write: 200 * time.Millisecond}
	})
	addr := serveHTTP(t, ts.s)
	j := submit(t, ts.m, "live", "block")
	waitState(t, ts.m, j.ID, Running)
	resp, err := http.Get("http://" + addr + "/jobs/" + j.ID + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	go func() {
		time.Sleep(700 * time.Millisecond)
		close(ts.f.release)
	}()
	events := readEvents(t, resp.Body, "end")
	if len(events) == 0 || events[len(events)-1].event != "end" || events[len(events)-1].data != "done" {
		t.Errorf("the stream ended before the job: %+v", events)
	}
}

// Past -max-queued waiting jobs, a submission is refused with 503 and says
// why; the manager refuses one too, leaving no folder behind.
func TestQueueCap(t *testing.T) {
	ts := newServer(t, func(s *Server) { s.M.MaxQueued = 2 })
	running := submit(t, ts.m, "running", "block")
	waitState(t, ts.m, running.ID, Running)
	submit(t, ts.m, "one", "")
	submit(t, ts.m, "two", "")

	resp := ts.post(t, "/jobs", map[string]string{"project": string(makeZip(t, project))}, map[string]string{"Accept": "application/json"})
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "the queue is full: 2 jobs are waiting") || !strings.Contains(string(body), "-max-queued") || resp.Header.Get("Retry-After") == "" {
		t.Errorf("POST to a full queue: %s %s", resp.Status, body)
	}
	_, err := ts.m.Create(Job{Name: "three", Spec: Spec{Preset: "safe"}}, func(string) error {
		t.Error("prepared a job for a full queue")
		return nil
	})
	if !errors.Is(err, ErrQueueFull) {
		t.Errorf("Create on a full queue: %v", err)
	}
	if entries, _ := os.ReadDir(filepath.Join(ts.m.dir, "jobs")); len(entries) != 3 {
		t.Errorf("%d job folders, want 3", len(entries))
	}
	if n := len(ts.m.List()); n != 3 {
		t.Errorf("%d jobs, want 3", n)
	}
	close(ts.f.release)
}

func TestTemplateBudget(t *testing.T) {
	now := time.Date(2026, 12, 15, 12, 0, 0, 0, time.UTC)
	b := &TemplateBudget{Max: 2, now: func() time.Time { return now }}
	for _, k := range []string{"a", "b", "a"} {
		if err := b.Take(k); err != nil {
			t.Fatalf("Take(%s): %v", k, err)
		}
	}
	now = now.Add(10 * time.Minute)
	err := b.Take("c")
	if err == nil || !strings.Contains(err.Error(), "built 2 new templates in the past hour") || !strings.Contains(err.Error(), "-template-builds") || !strings.Contains(err.Error(), "13:00 UTC") {
		t.Errorf("Take(c) over the budget: %v", err)
	}
	// One built within the hour is built again for free.
	if err := b.Take("b"); err != nil {
		t.Errorf("Take(b) again: %v", err)
	}
	now = now.Add(51 * time.Minute)
	if err := b.Take("c"); err != nil {
		t.Errorf("Take(c) an hour on: %v", err)
	}

	none := &TemplateBudget{}
	if err := none.Take("a"); err == nil || !strings.Contains(err.Error(), "-template-builds 0") {
		t.Errorf("Take with no budget: %v", err)
	}
}

// A job whose template would go past -template-builds fails saying so,
// before anything is built.
func TestPipelineRefusesTemplatesPastTheBudget(t *testing.T) {
	dir := t.TempDir()
	r := RunSpec{ID: "0123456789abcdef", Spec: Spec{Preset: "safe"}, Dir: dir, Out: filepath.Join(dir, outDir)}
	if err := os.MkdirAll(r.Out, 0o755); err != nil {
		t.Fatal(err)
	}
	req, _ := json.Marshal(gdtemplate.Request{Godot: "4.8.stable", Preset: "safe", Missing: []string{"baseline"}})
	id, _ := json.Marshal(gdtemplate.Identity{Godot: "4.8.stable"})
	if err := os.WriteFile(filepath.Join(r.Out, gdtemplate.RequestName), req, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, toolchainFile), id, 0o644); err != nil {
		t.Fatal(err)
	}
	// No gdslim to run: past the budget, nothing is run.
	p := ExecPipeline{Exe: filepath.Join(dir, "no-gdslim"), Templates: &TemplateBudget{Max: 1}}
	if err := p.Templates.Take("another"); err != nil {
		t.Fatal(err)
	}
	var log strings.Builder
	err := p.buildTemplates(t.Context(), &log, r)
	if err == nil || !strings.Contains(err.Error(), "-template-builds") {
		t.Errorf("buildTemplates past the budget: %v", err)
	}
	if strings.Contains(log.String(), "Template: building") {
		t.Errorf("started a template build past the budget: %s", log.String())
	}
}
