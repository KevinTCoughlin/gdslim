package serve

import (
	"archive/zip"
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

type testServer struct {
	*httptest.Server
	s *Server
	m *Manager
	f *fakePipeline
}

func newServer(t *testing.T, configure func(*Server)) *testServer {
	t.Helper()
	f := newFake()
	m := open(t, t.TempDir(), f)
	s := &Server{M: m, MaxUpload: 1 << 20, Limits: testLimits, AllowPaths: true, Log: log.New(io.Discard, "", 0)}
	if configure != nil {
		configure(s)
	}
	ts := httptest.NewServer(s.Handler())
	m.Start(1)
	t.Cleanup(func() {
		ts.Close()
		m.Close()
	})
	return &testServer{Server: ts, s: s, m: m, f: f}
}

// form builds a multipart form; a value for "project" is sent as the
// archive file project.zip.
func form(t *testing.T, fields map[string]string) (string, *bytes.Buffer) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	for k, v := range fields {
		if k == "project" {
			w, _ := mw.CreateFormFile("project", "my-game.zip")
			_, _ = w.Write([]byte(v))
			continue
		}
		_ = mw.WriteField(k, v)
	}
	_ = mw.Close()
	return mw.FormDataContentType(), &body
}

// post submits a form as a browser would, same-origin, without following
// the redirect.
func (ts *testServer) post(t *testing.T, path string, fields map[string]string, header map[string]string) *http.Response {
	t.Helper()
	ctype, body := form(t, fields)
	req, _ := http.NewRequest("POST", ts.URL+path, body)
	req.Header.Set("Content-Type", ctype)
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	for k, v := range header {
		req.Header.Set(k, v)
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return resp
}

func (ts *testServer) get(t *testing.T, path string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp, string(body)
}

var project = entry{name: "my-game/project.godot", body: "config_version=5\n"}

func TestSubmitUploadAndResults(t *testing.T) {
	ts := newServer(t, nil)
	archive := string(makeZip(t, project, entry{name: "my-game/main.gd", body: "extends Node\n"}))
	resp := ts.post(t, "/jobs", map[string]string{"project": archive, "preset": "safe", "exclude": "tests/*", "scenario": "wait 100\r\nscreenshot start\r\n"}, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("POST /jobs: %s", resp.Status)
	}
	loc := resp.Header.Get("Location")
	id := strings.TrimPrefix(loc, "/jobs/")
	j := waitState(t, ts.m, id, Done)
	if j.Name != "my-game" || j.Spec.Exclude != "tests/*" || j.Spec.Scenario != "wait 100\nscreenshot start\n" {
		t.Errorf("job = %+v", j)
	}
	dir := ts.m.JobDir(id)
	if data, err := os.ReadFile(filepath.Join(dir, scenarioFile)); err != nil || string(data) != j.Spec.Scenario {
		t.Errorf("scenario.txt = %q, %v", data, err)
	}
	if _, err := os.Stat(filepath.Join(dir, uploadFile)); !os.IsNotExist(err) {
		t.Error("the archive is kept after extracting it")
	}
	if _, err := os.Stat(filepath.Join(dir, projectDir, "my-game", "main.gd")); err != nil {
		t.Error(err)
	}

	resp, page := ts.get(t, loc)
	if resp.StatusCode != 200 {
		t.Fatalf("GET %s: %s", loc, resp.Status)
	}
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "script-src 'self'") {
		t.Errorf("CSP %q", csp)
	}
	for _, want := range []string{
		"8.18 MB", "7.83 MB", "3.58 MB", // official, baseline, slim brotli
		"-56.2 %",         // slim vs official
		"2.87 MB", "62 %", // the profile's part and share
		"accepted", "9.39 s", "3.75 s sooner", // verdict, first frame
		"/jobs/" + id + "/files/verify/slim-start.png",
		"/jobs/" + id + "/slim.zip",
		"/jobs/" + id + "/files/slim/index.wasm", "14.45 MB", "5.4 kB", // the file table
		"Analyzing ", // the log
	} {
		if !strings.Contains(page, want) {
			t.Errorf("results page lacks %q", want)
		}
	}

	// Submitting the same archive and spec again returns the same job.
	resp = ts.post(t, "/jobs", map[string]string{"project": archive, "preset": "safe", "exclude": "tests/*", "scenario": "wait 100\nscreenshot start\n"},
		map[string]string{"Accept": "application/json"})
	var got map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if resp.StatusCode != http.StatusOK || got["id"] != id {
		t.Errorf("resubmitting: %s, %v; want job %s again", resp.Status, got, id)
	}
	// Another preset is another job.
	resp = ts.post(t, "/jobs", map[string]string{"project": archive, "preset": "smallest"}, map[string]string{"Accept": "application/json"})
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if resp.StatusCode != http.StatusCreated || got["id"] == id {
		t.Errorf("another preset: %s, %v", resp.Status, got)
	}

	// The index lists them.
	_, index := ts.get(t, "/")
	if !strings.Contains(index, `href="/jobs/`+id+`"`) {
		t.Error("the index doesn't list the job")
	}
	_, api := ts.get(t, "/api/jobs/"+id)
	if !strings.Contains(api, `"state":"done"`) {
		t.Errorf("api: %s", api)
	}
}

func TestDownloads(t *testing.T) {
	ts := newServer(t, nil)
	resp := ts.post(t, "/jobs", map[string]string{"project": string(makeZip(t, project))}, nil)
	id := strings.TrimPrefix(resp.Header.Get("Location"), "/jobs/")
	waitState(t, ts.m, id, Done)
	out := filepath.Join(ts.m.JobDir(id), outDir)
	// What an export plugin could leave in the export: links out of it.
	if runtime.GOOS != "windows" {
		_ = os.Symlink("/etc/passwd", filepath.Join(out, "slim", "passwd"))
		_ = os.Symlink(filepath.Join(ts.m.JobDir(id), jobFile), filepath.Join(out, "slim", "job.json"))
		_ = os.Symlink("..", filepath.Join(out, "slim", "up"))
	}

	files := map[string]struct {
		status      int
		ctype, body string
		attachment  bool
	}{
		"slim/index.wasm":           {200, "application/octet-stream", "\x00asm slim", true},
		"slim/index.html":           {200, "application/octet-stream", "<script>alert(1)</script>", true},
		"verify/slim-start.png":     {200, "image/png", "png slim", false},
		"build.json":                {200, "application/json", "", false},
		"logs/scons.log":            {200, "text/plain; charset=utf-8", "scons", false},
		"project/project.godot":     {404, "", "", false}, // the project copy is not served
		"slim":                      {404, "", "", false}, // nor folders
		"slim/":                     {404, "", "", false},
		"slim/passwd":               {404, "", "", false},
		"slim/job.json":             {404, "", "", false},
		"slim/up/project/x":         {404, "", "", false},
		"slim/up/build.json":        {404, "", "", false},
		"slim/..%2f..%2fjob.json":   {404, "", "", false},
		"slim%2f..%2f..%2fjob.json": {404, "", "", false},
		"..%2fjob.json":             {404, "", "", false},
		"%2e%2e/job.json":           {404, "", "", false},
		"slim%5c..%5c..%5cjob.json": {404, "", "", false},
		"%2fetc%2fpasswd":           {404, "", "", false},
		"job.json":                  {404, "", "", false},
		"log.txt":                   {404, "", "", false},
	}
	for path, want := range files {
		resp, body := ts.get(t, "/jobs/"+id+"/files/"+path)
		if resp.StatusCode != want.status {
			t.Errorf("%s: %s, want %d", path, resp.Status, want.status)
			continue
		}
		if want.status != 200 {
			if strings.Contains(body, "secret") || strings.Contains(body, "root:") || strings.Contains(body, `"id"`) {
				t.Errorf("%s leaked %q", path, body)
			}
			continue
		}
		if ct := resp.Header.Get("Content-Type"); ct != want.ctype {
			t.Errorf("%s: Content-Type %q, want %q", path, ct, want.ctype)
		}
		if want.body != "" && body != want.body {
			t.Errorf("%s: %q", path, body)
		}
		if got := strings.HasPrefix(resp.Header.Get("Content-Disposition"), "attachment"); got != want.attachment {
			t.Errorf("%s: Content-Disposition %q", path, resp.Header.Get("Content-Disposition"))
		}
		if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "sandbox") || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: not sandboxed: %v", path, resp.Header)
		}
	}
	// Another job's id, or none.
	for _, path := range []string{"/jobs/0000000000000000/files/build.json", "/jobs/../files/build.json", "/jobs/x/files/build.json"} {
		if resp, _ := ts.get(t, path); resp.StatusCode != 404 {
			t.Errorf("%s: %s", path, resp.Status)
		}
	}

	resp, body := ts.get(t, "/jobs/"+id+"/slim.zip")
	if resp.StatusCode != 200 {
		t.Fatalf("slim.zip: %s", resp.Status)
	}
	zr, err := zip.NewReader(strings.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range zr.File {
		names = append(names, f.Name)
	}
	// The links are left out.
	if got := strings.Join(names, " "); got != "index.html index.pck index.wasm" {
		t.Errorf("slim.zip holds %s", got)
	}
	if cd := resp.Header.Get("Content-Disposition"); cd != `attachment; filename="my-game-slim.zip"` {
		t.Errorf("slim.zip Content-Disposition %q", cd)
	}
}

func TestSubmitRefused(t *testing.T) {
	ts := newServer(t, nil)
	projectDirPath := t.TempDir()
	tests := []struct {
		name   string
		fields map[string]string
		status int
		says   string
	}{
		{"nothing", map[string]string{"preset": "safe"}, 400, "upload a zip archive"},
		{"preset", map[string]string{"project": string(makeZip(t, project)), "preset": "tiny"}, 400, "want one of"},
		{"godot", map[string]string{"project": string(makeZip(t, project)), "godot": "3.x"}, 400, "Godot version"},
		{"scenario", map[string]string{"project": string(makeZip(t, project)), "scenario": "jump 3"}, 400, "scenario"},
		{"not a zip", map[string]string{"project": "hello"}, 400, "not a zip archive"},
		{"zip slip", map[string]string{"project": string(makeZip(t, project, entry{name: "../../evil", body: "x"}))}, 400, "leaves the archive"},
		{"symlink", map[string]string{"project": string(makeZip(t, project, entry{name: "my-game/l", body: "/etc", link: true}))}, 400, "symbolic link"},
		{"no project", map[string]string{"project": string(makeZip(t, entry{name: "readme.md", body: "x"}))}, 400, "not a Godot project"},
		{"extracts too big", map[string]string{"project": string(makeZip(t, project, entry{name: "my-game/big", body: strings.Repeat("x", int(testLimits.File)+1)}))}, 400, "more than"},
		{"upload too big", map[string]string{"project": strings.Repeat("x", 2<<20)}, 413, "larger than"},
		{"both", map[string]string{"project": string(makeZip(t, project)), "path": projectDirPath}, 400, "not both"},
		{"relative path", map[string]string{"path": "games/x"}, 400, "absolute"},
		{"path without project", map[string]string{"path": projectDirPath}, 400, "no project.godot"},
		{"long field", map[string]string{"project": string(makeZip(t, project)), "exclude": strings.Repeat("a", maxField+1)}, 400, "longer than"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp := ts.post(t, "/jobs", tc.fields, nil)
			body, _ := io.ReadAll(resp.Body)
			if resp.StatusCode != tc.status || !strings.Contains(string(body), tc.says) {
				t.Errorf("%s: %s", resp.Status, body)
			}
		})
	}
	if jobs := ts.m.List(); len(jobs) != 0 {
		t.Errorf("refused submissions made jobs: %v", jobs)
	}
	entries, _ := os.ReadDir(ts.m.jobsDir())
	tmp, _ := os.ReadDir(ts.m.tmpDir())
	if len(entries)+len(tmp) != 0 {
		t.Errorf("refused submissions left files: %v %v", entries, tmp)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(ts.m.dir), "evil")); err == nil {
		t.Error("zip slip wrote outside")
	}
}

func TestSubmitPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "project.godot"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	ts := newServer(t, nil)
	resp := ts.post(t, "/jobs", map[string]string{"path": dir}, map[string]string{"Accept": "application/json"})
	var got map[string]string
	_ = json.NewDecoder(resp.Body).Decode(&got)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("%s %v", resp.Status, got)
	}
	j := waitState(t, ts.m, got["id"], Done)
	if j.Path != dir || j.Name != filepath.Base(dir) {
		t.Errorf("job = %+v", j)
	}

	// Not on a server beyond loopback.
	ts2 := newServer(t, func(s *Server) { s.AllowPaths = false })
	resp = ts2.post(t, "/jobs", map[string]string{"path": dir}, nil)
	if body, _ := io.ReadAll(resp.Body); resp.StatusCode != 400 || !strings.Contains(string(body), "uploads only") {
		t.Errorf("path on a non-loopback server: %s %s", resp.Status, body)
	}
}

func TestCrossOrigin(t *testing.T) {
	ts := newServer(t, nil)
	archive := string(makeZip(t, project))
	for _, h := range []map[string]string{
		{"Origin": "https://evil.example", "Sec-Fetch-Site": ""},
		{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"},
		{"Origin": "", "Sec-Fetch-Site": "cross-site"},
		{"Origin": "", "Sec-Fetch-Site": "same-site"},
		{"Origin": "null", "Sec-Fetch-Site": ""},
	} {
		resp := ts.post(t, "/jobs", map[string]string{"project": archive}, h)
		if resp.StatusCode != http.StatusForbidden {
			t.Errorf("POST /jobs with %v: %s, want 403", h, resp.Status)
		}
	}
	if jobs := ts.m.List(); len(jobs) != 0 {
		t.Fatalf("a cross-origin POST made a job")
	}
	// A client that is no browser sends neither header, and is no CSRF.
	resp := ts.post(t, "/jobs", map[string]string{"project": archive}, map[string]string{"Origin": "", "Sec-Fetch-Site": ""})
	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("POST without Origin: %s", resp.Status)
	}
	id := strings.TrimPrefix(resp.Header.Get("Location"), "/jobs/")
	resp = ts.post(t, "/jobs/"+id+"/cancel", nil, map[string]string{"Origin": "https://evil.example", "Sec-Fetch-Site": "cross-site"})
	if resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site cancel: %s", resp.Status)
	}
}

func TestHostCheck(t *testing.T) {
	ts := newServer(t, func(s *Server) { s.Hosts = []string{"localhost:1", "127.0.0.1:1"} })
	for host, want := range map[string]int{"localhost:1": 200, "127.0.0.1:1": 200, "LOCALHOST:1": 200, "evil.example:1": 421, "evil.example": 421} {
		req, _ := http.NewRequest("GET", ts.URL+"/", nil)
		req.Host = host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != want {
			t.Errorf("Host %s: %s, want %d", host, resp.Status, want)
		}
	}
}

func TestCancelEndpoint(t *testing.T) {
	ts := newServer(t, nil)
	resp := ts.post(t, "/jobs", map[string]string{"project": string(makeZip(t, project)), "godot": ""}, nil)
	id := strings.TrimPrefix(resp.Header.Get("Location"), "/jobs/")
	waitState(t, ts.m, id, Done)
	// A blocking job, through the manager (the form can't say "block").
	j := submit(t, ts.m, "slow", "block")
	waitState(t, ts.m, j.ID, Running)
	resp = ts.post(t, "/jobs/"+j.ID+"/cancel", nil, nil)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("cancel: %s", resp.Status)
	}
	waitState(t, ts.m, j.ID, Cancelled)
	if resp := ts.post(t, "/jobs/0123456789abcdef/cancel", nil, nil); resp.StatusCode != 404 {
		t.Errorf("cancel unknown: %s", resp.Status)
	}
}

// sseEvent is one server-sent event.
type sseEvent struct{ event, id, data string }

func readEvents(t *testing.T, r io.Reader, until string) []sseEvent {
	t.Helper()
	var events []sseEvent
	var e sseEvent
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			if e.event != "" {
				events = append(events, e)
				if e.event == until {
					return events
				}
			}
			e = sseEvent{}
		case strings.HasPrefix(line, "event: "):
			e.event = line[len("event: "):]
		case strings.HasPrefix(line, "id: "):
			e.id = line[len("id: "):]
		case strings.HasPrefix(line, "data: "):
			if e.data != "" {
				e.data += "\n"
			}
			e.data += line[len("data: "):]
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	return events
}

func TestEvents(t *testing.T) {
	ts := newServer(t, nil)
	j := submit(t, ts.m, "live", "block")
	waitState(t, ts.m, j.ID, Running)
	resp, err := http.Get(ts.URL + "/jobs/" + j.ID + "/events")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type %q", ct)
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		close(ts.f.release)
	}()
	events := readEvents(t, resp.Body, "end")
	var logs []string
	var states []string
	lastID := ""
	for _, e := range events {
		switch e.event {
		case "log":
			logs = append(logs, e.data)
			lastID = e.id
		case "state":
			var j Job
			if err := json.Unmarshal([]byte(e.data), &j); err != nil {
				t.Fatal(err)
			}
			states = append(states, string(j.State)+"/"+string(j.Stage))
		}
	}
	if got := strings.Join(logs, "|"); !strings.Contains(got, "Analyzing ") || !strings.HasSuffix(got, "Template: from the cache|Accepted") {
		t.Errorf("log events: %q", got)
	}
	if len(states) < 2 || states[0] != "running/analyze" || states[len(states)-1] != "done/verify" {
		t.Errorf("state events: %v", states)
	}
	if last := events[len(events)-1]; last.event != "end" || last.data != "done" {
		t.Errorf("last event %+v", last)
	}

	// Reconnecting with Last-Event-ID resumes after that line.
	full, _ := os.ReadFile(filepath.Join(ts.m.JobDir(j.ID), logFile))
	req, _ := http.NewRequest("GET", ts.URL+"/jobs/"+j.ID+"/events", nil)
	req.Header.Set("Last-Event-ID", "0")
	resp2, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	all := readEvents(t, resp2.Body, "end")
	_ = resp2.Body.Close()
	if lastID != strconv.Itoa(len(full)) {
		t.Errorf("last log id %q, want the log's length %d", lastID, len(full))
	}
	req.Header.Set("Last-Event-ID", all[1].id) // after the first line
	resp3, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rest := readEvents(t, resp3.Body, "end")
	_ = resp3.Body.Close()
	var resumed []string
	for _, e := range rest {
		if e.event == "log" {
			resumed = append(resumed, e.data)
		}
	}
	if len(resumed) != len(logs)-2 {
		t.Errorf("resumed %d lines, want %d: %v", len(resumed), len(logs)-2, resumed)
	}
}

// A form cut short or malformed is the client's fault: 400, not 500.
func TestSubmitMalformedForm(t *testing.T) {
	ts := newServer(t, nil)
	ctype, full := form(t, map[string]string{"project": string(makeZip(t, project)), "preset": "safe"})
	for name, body := range map[string]string{
		"cut short":           full.String()[:full.Len()/2],
		"no closing boundary": "--B\r\nContent-Disposition: form-data; name=\"preset\"\r\n\r\nsafe\r\n--C",
		"bad part header":     "--B\r\nContent-Disposition form-data\r\n\r\nsafe\r\n--B--\r\n",
	} {
		ct := ctype
		if name != "cut short" {
			ct = "multipart/form-data; boundary=B"
		}
		req, _ := http.NewRequest("POST", ts.URL+"/jobs", strings.NewReader(body))
		req.Header.Set("Content-Type", ct)
		req.Header.Set("Origin", ts.URL)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		msg, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Errorf("%s: %s %s", name, resp.Status, msg)
		}
	}
	if jobs := ts.m.List(); len(jobs) != 0 {
		t.Errorf("malformed forms made jobs: %v", jobs)
	}
}

// Whatever a client posts to /jobs, the answer is never 500: every
// failure is its request's, and the server's folder is fine.
func FuzzSubmit(f *testing.F) {
	zipped := string(makeZip(f, project))
	add := func(fields map[string]string) {
		var body bytes.Buffer
		mw := multipart.NewWriter(&body)
		_ = mw.SetBoundary("B")
		for k, v := range fields {
			if k == "project" {
				w, _ := mw.CreateFormFile("project", "my-game.zip")
				_, _ = w.Write([]byte(v))
				continue
			}
			_ = mw.WriteField(k, v)
		}
		_ = mw.Close()
		f.Add(body.Bytes())
	}
	add(map[string]string{"project": zipped})
	add(map[string]string{"project": zipped, "preset": "safe", "godot": "4.8", "exclude": "addons/*"})
	add(map[string]string{"project": zipped, "scenario": "wait 1"})
	add(map[string]string{"preset": "safe"})
	add(map[string]string{"project": string(makeZip(f, entry{name: "a", body: "x"}, entry{name: "a/b", body: "y"}))})
	f.Add([]byte("--B\r\nContent-Disposition: form-data; name=\"preset\"\r\n\r\nsafe\r\n--C"))
	f.Fuzz(func(t *testing.T, body []byte) {
		m, err := Open(t.TempDir(), newFake())
		if err != nil {
			t.Fatal(err)
		}
		defer m.Close()
		s := &Server{M: m, MaxUpload: 1 << 16, Limits: Limits{Files: 64, Bytes: 1 << 16, File: 1 << 14}, Log: log.New(io.Discard, "", 0)}
		h := s.Handler()
		req := httptest.NewRequest("POST", "/jobs", bytes.NewReader(body))
		req.Header.Set("Content-Type", "multipart/form-data; boundary=B")
		req.Header.Set("Accept", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		switch rec.Code {
		case http.StatusCreated, http.StatusOK:
			if len(m.List()) != 1 {
				t.Fatalf("%d, with %d jobs", rec.Code, len(m.List()))
			}
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
			if len(m.List()) != 0 {
				t.Fatalf("%d, but a job was made", rec.Code)
			}
		default:
			t.Fatalf("%d: %s", rec.Code, rec.Body)
		}
	})
}

// A job's name comes from the archive's file name, which the client
// chooses: kept to a file name's length, since every job, and the list of
// them on each page, holds it for good.
func TestSubmitLongFileName(t *testing.T) {
	ts := newServer(t, func(s *Server) { s.MaxUpload = 4 << 20 })
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	name := strings.Repeat("é", 1<<20) + ".zip"
	w, _ := mw.CreateFormFile("project", name)
	_, _ = w.Write(makeZip(t, project))
	_ = mw.Close()
	req, _ := http.NewRequest("POST", ts.URL+"/jobs", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.Header.Set("Origin", ts.URL)
	req.Header.Set("Accept", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	msg, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("%s: %s", resp.Status, msg)
	}
	jobs := ts.m.List()
	if len(jobs) != 1 || len(jobs[0].Name) > maxJobName || !utf8.ValidString(jobs[0].Name) || !strings.HasPrefix(jobs[0].Name, "éé") {
		t.Errorf("job name of %d bytes", len(jobs[0].Name))
	}
}

func TestDownloadableSingleFileSubpaths(t *testing.T) {
	ts := newServer(t, nil)
	resp := ts.post(t, "/jobs", map[string]string{"project": string(makeZip(t, project))}, nil)
	id := strings.TrimPrefix(resp.Header.Get("Location"), "/jobs/")
	waitState(t, ts.m, id, Done)
	out := filepath.Join(ts.m.JobDir(id), outDir)

	for _, name := range []string{"build.json", "verify.json", "analyze.json", "gdslim.gdbuild"} {
		if !downloadable(name) {
			t.Errorf("downloadable(%q) = false, want true", name)
		}
		sub := name + "/secret"
		if downloadable(sub) {
			t.Errorf("downloadable(%q) = true, want false", sub)
		}
		r := Results{ID: id, Out: out}
		if got := r.Link(filepath.Join(out, name, "secret")); got != "" {
			t.Errorf("Link(%s) = %q, want empty", sub, got)
		}
	}

	// Even if a job replaces a single-file report name with a directory,
	// serving files under it must be refused.
	dir := filepath.Join(out, "verify.json")
	if err := os.Remove(dir); err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileResp, body := ts.get(t, "/jobs/"+id+"/files/verify.json/secret.txt")
	if fileResp.StatusCode != http.StatusNotFound {
		t.Errorf("GET verify.json/secret.txt: %s (%q), want 404", fileResp.Status, body)
	}
}
