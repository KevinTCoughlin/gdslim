package serve

import (
	"archive/zip"
	"bytes"
	"cmp"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"io/fs"
	"log"
	"mime/multipart"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/kevintcoughlin/gdslim/internal/analyze"
	"github.com/kevintcoughlin/gdslim/internal/godotdata"
	gdtemplate "github.com/kevintcoughlin/gdslim/internal/template"
	"github.com/kevintcoughlin/gdslim/internal/verify"
)

//go:embed web
var web embed.FS

// Server is gdslim serve's HTTP interface.
type Server struct {
	M *Manager
	// MaxUpload is the most bytes an uploaded archive may have.
	MaxUpload int64
	// Limits bound what an archive extracts to.
	Limits Limits
	// AllowPaths lets a job name a folder on this machine instead of
	// uploading one. Only for a server that listens on loopback: anyone
	// who can reach the server could otherwise build any project on it.
	AllowPaths bool
	// Hosts, if not empty or if HostIPs, are the only Host headers
	// served, so a web page whose name was rebound to the server's
	// address (DNS rebinding) can't reach it as its own origin. On
	// loopback: the loopback names at the server's port. A name without
	// a port matches at any port. AllowHosts sets them.
	Hosts []string
	// HostIPs also serves a Host header that is an IP literal of the
	// address the request's connection arrived on, at any port: a server
	// beyond loopback, reached by its address. A rebound name is never
	// an IP literal.
	HostIPs bool
	// Timeouts bound slow clients; see HTTPServer.
	Timeouts Timeouts
	// MaxUploads is how many submissions the server takes at once, from
	// the first byte of the upload to the job being queued; another gets
	// 503. 0: DefaultMaxUploads.
	MaxUploads int
	// Log gets one line per refused request; nil: the log package's.
	Log *log.Logger

	pages   *template.Template
	uploads chan struct{}
}

// maxField is the most bytes of a form field other than the archive.
const maxField = 64 << 10

// Handler returns the server's routes, behind its checks: the Host header,
// and for every POST, the same-origin check (no cookies, so no tokens:
// a cross-site form or fetch is refused by its Origin and Sec-Fetch-Site).
func (s *Server) Handler() http.Handler {
	s.pages = template.Must(template.New("").Funcs(template.FuncMap{
		"mb": MB, "bytes": Bytes, "seconds": Seconds, "delta": Delta,
		"when": func(t time.Time) string {
			if t.IsZero() {
				return ""
			}
			return t.Local().Format("2006-01-02 15:04:05")
		},
		"took": func(j Job) string {
			if j.Started.IsZero() {
				return ""
			}
			end := j.Finished
			if end.IsZero() {
				end = time.Now()
			}
			return end.Sub(j.Started).Round(time.Second).String()
		},
		"percent": func(f float64) string { return strconv.FormatFloat(100*f, 'f', 3, 64) + " %" },
	}).ParseFS(web, "web/*.html"))
	if s.uploads == nil {
		s.uploads = make(chan struct{}, cmp.Or(s.MaxUploads, DefaultMaxUploads))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.index)
	mux.HandleFunc("GET /static/{name}", s.static)
	mux.HandleFunc("POST /jobs", s.submit)
	mux.HandleFunc("GET /jobs/{id}", s.job)
	mux.HandleFunc("GET /jobs/{id}/events", s.events)
	mux.HandleFunc("POST /jobs/{id}/cancel", s.cancel)
	mux.HandleFunc("GET /jobs/{id}/files/{path...}", s.file)
	mux.HandleFunc("GET /jobs/{id}/slim.zip", s.slimZip)
	mux.HandleFunc("GET /api/jobs", s.apiList)
	mux.HandleFunc("GET /api/jobs/{id}", s.apiJob)
	cop := http.NewCrossOriginProtection()
	cop.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.logf("refused a cross-origin %s %s (Origin %q, Sec-Fetch-Site %q)", r.Method, r.URL.Path, r.Header.Get("Origin"), r.Header.Get("Sec-Fetch-Site"))
		http.Error(w, "cross-origin request refused", http.StatusForbidden)
	}))
	return s.checkHost(cop.Handler(mux))
}

func (s *Server) logf(format string, a ...any) {
	if s.Log != nil {
		s.Log.Printf(format, a...)
	} else {
		log.Printf(format, a...)
	}
}

func (s *Server) checkHost(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if (len(s.Hosts) > 0 || s.HostIPs) && !s.hostAllowed(r) {
			s.logf("refused Host %q", r.Host)
			http.Error(w, "unknown host", http.StatusMisdirectedRequest)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// pageHeaders are the headers of every page: no script but the server's
// own, no framing, no referrer to the server's paths.
func pageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
}

func (s *Server) render(w http.ResponseWriter, status int, name string, data any) {
	pageHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := s.pages.ExecuteTemplate(w, name, data); err != nil {
		s.logf("rendering %s: %v", name, err)
	}
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	data, err := web.ReadFile("web/" + name)
	if err != nil || (!strings.HasSuffix(name, ".css") && !strings.HasSuffix(name, ".js")) {
		http.NotFound(w, r)
		return
	}
	pageHeaders(w)
	if strings.HasSuffix(name, ".css") {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
	} else {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	}
	_, _ = w.Write(data)
}

type indexPage struct {
	Jobs       []Job
	Presets    []string
	AllowPaths bool
	MaxUpload  string
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	s.render(w, http.StatusOK, "index.html", indexPage{
		Jobs: s.M.List(), Presets: gdtemplate.PresetNames(), AllowPaths: s.AllowPaths, MaxUpload: MB(s.MaxUpload),
	})
}

// submission is a parsed POST /jobs.
type submission struct {
	spec Spec
	path string
	// upload is the archive, saved in the server's tmp folder; name its
	// file name and sum its SHA-256.
	upload, name, sum string
}

// badRequest is an error in what was submitted.
type badRequest struct{ msg string }

func (b badRequest) Error() string { return b.msg }

func (s *Server) submit(w http.ResponseWriter, r *http.Request) {
	// Refused before the upload is read: a full queue, or as many uploads
	// as the server takes at once.
	if n, full := s.M.queueFull(); full {
		s.unavailable(w, r, time.Minute, queueFullMessage(n))
		return
	}
	release, ok := s.takeUpload()
	if !ok {
		s.unavailable(w, r, 10*time.Second, fmt.Sprintf("the server is already taking %d uploads, its limit (-max-uploads): try again shortly", cap(s.uploads)))
		return
	}
	defer release()
	body := s.paced(w, r.Body)
	r.Body = body
	sub, err := s.parseSubmission(w, r)
	body.done(err == nil)
	if sub.upload != "" {
		defer func() { _ = os.Remove(sub.upload) }()
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	j := Job{Spec: sub.spec}
	var prepare func(string) error
	if sub.path != "" {
		j.Name, j.Path = jobName(filepath.Base(sub.path)), sub.path
	} else {
		j.Name = jobName(strings.TrimSuffix(sub.name, path.Ext(sub.name)))
		spec, _ := json.Marshal(sub.spec)
		key := sha256.Sum256(append([]byte(sub.sum+"\x00"), spec...))
		j.Key = hex.EncodeToString(key[:])
		if old, ok := s.M.FindKey(j.Key); ok {
			s.created(w, r, old, http.StatusOK)
			return
		}
		prepare = func(dir string) error {
			if err := os.Rename(sub.upload, filepath.Join(dir, uploadFile)); err != nil {
				return err
			}
			// The archive is extracted now, so a bad one is refused at once,
			// then deleted: the extracted project is what the job runs.
			if err := ExtractZip(filepath.Join(dir, uploadFile), filepath.Join(dir, projectDir), s.Limits); err != nil {
				return err
			}
			if _, err := projectRoot(filepath.Join(dir, projectDir)); err != nil {
				return err
			}
			return os.Remove(filepath.Join(dir, uploadFile))
		}
	}
	extract := prepare
	prepare = func(dir string) error {
		if extract != nil {
			if err := extract(dir); err != nil {
				return err
			}
		}
		if sub.spec.Scenario == "" {
			return nil
		}
		return os.WriteFile(filepath.Join(dir, scenarioFile), []byte(sub.spec.Scenario), 0o644)
	}
	j, err = s.M.Create(j, prepare)
	// Extracting may have taken a while: the response gets its own time.
	_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(s.timeouts().Write))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.created(w, r, j, http.StatusCreated)
}

// maxJobName is the most bytes of a job's name: a file name's most.
const maxJobName = 255

// jobName cuts a name the client chose to maxJobName bytes, at a whole
// character: every job keeps it, and every page lists it.
func jobName(s string) string {
	if len(s) <= maxJobName {
		return s
	}
	// Back to the start of the character the cut falls in, if any.
	for i := maxJobName; i > maxJobName-utf8.UTFMax; i-- {
		if utf8.RuneStart(s[i]) {
			return s[:i]
		}
	}
	return s[:maxJobName]
}

// created answers a submission: JSON for a client that asks for it, else
// a redirect to the job's page.
func (s *Server) created(w http.ResponseWriter, r *http.Request, j Job, status int) {
	if wantsJSON(r) {
		writeJSONResponse(w, status, map[string]string{"id": j.ID, "url": "/jobs/" + j.ID, "state": string(j.State)})
		return
	}
	http.Redirect(w, r, "/jobs/"+j.ID, http.StatusSeeOther)
}

func wantsJSON(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Accept"), "application/json")
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status := http.StatusInternalServerError
	var bad badRequest
	var tooBig *http.MaxBytesError
	switch {
	case errors.Is(err, ErrQueueFull):
		w.Header().Set("Retry-After", "60")
		status = http.StatusServiceUnavailable
	case errors.Is(err, errSlowUpload):
		status = http.StatusRequestTimeout
	case errors.As(err, &tooBig):
		status = http.StatusRequestEntityTooLarge
		err = fmt.Errorf("the upload is larger than the %s allowed", MB(s.MaxUpload))
	case errors.As(err, &bad), errors.Is(err, errUnsafe):
		status = http.StatusBadRequest
	default:
		s.logf("%s %s: %v", r.Method, r.URL.Path, err)
	}
	if wantsJSON(r) {
		writeJSONResponse(w, status, map[string]string{"error": err.Error()})
		return
	}
	s.render(w, status, "error.html", err.Error())
}

var godotVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)

// parseSubmission reads the form, streaming the archive to a file of its
// own, and checks every field.
func (s *Server) parseSubmission(w http.ResponseWriter, r *http.Request) (submission, error) {
	var sub submission
	// The form's other fields are small; the archive is MaxUpload at most.
	r.Body = http.MaxBytesReader(w, r.Body, s.MaxUpload+1<<20)
	mr, err := r.MultipartReader()
	if err != nil {
		return sub, badRequest{"want a multipart/form-data form: " + err.Error()}
	}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return sub, malformed(err)
		}
		name := part.FormName()
		if name == "project" && part.FileName() != "" {
			if sub.upload != "" {
				return sub, badRequest{"one archive at a time"}
			}
			if sub.upload, sub.sum, err = s.saveUpload(part); err != nil {
				return sub, err
			}
			sub.name = path.Base(strings.ReplaceAll(part.FileName(), `\`, "/"))
			continue
		}
		value, err := io.ReadAll(io.LimitReader(part, maxField+1))
		if err != nil {
			return sub, malformed(err)
		}
		if len(value) > maxField {
			return sub, badRequest{fmt.Sprintf("field %q is longer than %d bytes", name, maxField)}
		}
		v := strings.TrimSpace(string(value))
		switch name {
		case "preset":
			sub.spec.Preset = v
		case "exclude":
			sub.spec.Exclude = v
		case "godot":
			sub.spec.Godot = v
		case "scenario":
			sub.spec.Scenario = strings.ReplaceAll(string(value), "\r\n", "\n")
			if strings.TrimSpace(sub.spec.Scenario) == "" {
				sub.spec.Scenario = ""
			}
		case "path":
			sub.path = v
		}
	}
	return sub, s.check(&sub)
}

// malformed is an error reading the form: the client's, a body cut short
// or not the multipart form it says it is (400), unless it was too large
// or too slow, which fail says so.
func malformed(err error) error {
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) || errors.Is(err, errSlowUpload) {
		return err
	}
	return badRequest{"reading the form: " + err.Error()}
}

// readErr remembers the error its reader returned, so a copy's read error
// can be told from its write error.
type readErr struct {
	r   io.Reader
	err error
}

func (r *readErr) Read(b []byte) (int, error) {
	n, err := r.r.Read(b)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}

// saveUpload streams an archive into the tmp folder, hashing it.
func (s *Server) saveUpload(part *multipart.Part) (string, string, error) {
	f, err := os.CreateTemp(s.M.tmpDir(), "upload-*.zip")
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	src := &readErr{r: part}
	n, err := io.Copy(io.MultiWriter(f, h), src)
	if err != nil && err == src.err {
		err = malformed(err)
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > s.MaxUpload {
		err = &http.MaxBytesError{Limit: s.MaxUpload}
	}
	if err != nil {
		_ = os.Remove(f.Name())
		return "", "", err
	}
	return f.Name(), hex.EncodeToString(h.Sum(nil)), nil
}

// check checks a submission's fields as gdslim build and verify would, so
// a mistake is refused now rather than after the queue.
func (s *Server) check(sub *submission) error {
	if sub.spec.Preset == "" {
		sub.spec.Preset = "safe"
	}
	if _, ok := gdtemplate.Presets[sub.spec.Preset]; !ok {
		return badRequest{fmt.Sprintf("preset %q: want one of %s", sub.spec.Preset, strings.Join(gdtemplate.PresetNames(), ", "))}
	}
	if _, err := analyze.ParseExcludes(sub.spec.Exclude); err != nil {
		return badRequest{"exclude: " + err.Error()}
	}
	if v := sub.spec.Godot; v != "" && (!godotVersion.MatchString(v) || !slices.Contains(godotdata.Versions(), v)) {
		return badRequest{fmt.Sprintf("Godot version %q: want one of %s", v, strings.Join(godotdata.Versions(), ", "))}
	}
	if sub.spec.Scenario != "" {
		if _, err := verify.ParseScenario(sub.spec.Scenario); err != nil {
			return badRequest{"scenario: " + err.Error()}
		}
	}
	switch {
	case sub.upload != "" && sub.path != "":
		return badRequest{"upload an archive or name a folder, not both"}
	case sub.upload == "" && sub.path == "":
		return badRequest{"upload a zip archive of the project, or name its folder"}
	case sub.path != "":
		if !s.AllowPaths {
			return badRequest{"this server takes uploads only: naming a folder on it is allowed only when it listens on loopback"}
		}
		if !filepath.IsAbs(sub.path) {
			return badRequest{fmt.Sprintf("folder %q: give an absolute path", sub.path)}
		}
		sub.path = filepath.Clean(sub.path)
		if !isFile(filepath.Join(sub.path, "project.godot")) {
			return badRequest{fmt.Sprintf("folder %s: no project.godot, so not a Godot project", sub.path)}
		}
	}
	return nil
}

func (s *Server) lookup(w http.ResponseWriter, r *http.Request) (Job, bool) {
	id := r.PathValue("id")
	j, ok := s.M.Get(id)
	if !validID(id) || !ok {
		http.NotFound(w, r)
		return Job{}, false
	}
	return j, true
}

type jobPage struct {
	Job     Job
	Stages  []Stage
	Log     string
	Results Results
	// ResultsErr says why the reports could not be read.
	ResultsErr string
	SlimFiles  bool
}

func (s *Server) job(w http.ResponseWriter, r *http.Request) {
	j, ok := s.lookup(w, r)
	if !ok {
		return
	}
	p := jobPage{Job: j, Stages: Stages}
	if j.State.Finished() {
		// A live job's log comes over the event stream.
		p.Log = logTail(filepath.Join(s.M.JobDir(j.ID), logFile), maxPageLog)
	}
	var err error
	if p.Results, err = readResults(j.ID, filepath.Join(s.M.JobDir(j.ID), outDir)); err != nil {
		p.ResultsErr = err.Error()
	}
	p.SlimFiles = p.Results.Build != nil && len(p.Results.Build.Slim.Sizes.Files) > 0
	s.render(w, http.StatusOK, "job.html", p)
}

// maxPageLog is the most of a log a job's page shows: its end.
const maxPageLog = 1 << 20

// logTail returns the log's last limit bytes at most, from the start of a
// line, saying how much is left out.
func logTail(logPath string, limit int64) string {
	f, err := os.Open(logPath)
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	skip := max(fi.Size()-limit, 0)
	data, _ := io.ReadAll(io.NewSectionReader(f, skip, limit))
	if skip == 0 {
		return string(data)
	}
	if i := bytes.IndexByte(data, '\n'); i >= 0 {
		data, skip = data[i+1:], skip+int64(i+1)
	}
	return fmt.Sprintf("[the log's first %s are left out]\n%s", Bytes(skip), data)
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	j, ok := s.lookup(w, r)
	if !ok {
		return
	}
	if err := s.M.Cancel(j.ID); err != nil {
		s.fail(w, r, err)
		return
	}
	if wantsJSON(r) {
		j, _ = s.M.Get(j.ID)
		writeJSONResponse(w, http.StatusOK, j)
		return
	}
	http.Redirect(w, r, "/jobs/"+j.ID, http.StatusSeeOther)
}

func (s *Server) apiList(w http.ResponseWriter, r *http.Request) {
	writeJSONResponse(w, http.StatusOK, s.M.List())
}

func (s *Server) apiJob(w http.ResponseWriter, r *http.Request) {
	if j, ok := s.lookup(w, r); ok {
		writeJSONResponse(w, http.StatusOK, j)
	}
}

func writeJSONResponse(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// keepAlive is how often an idle event stream sends a comment, so proxies
// and the browser keep it open.
var keepAlive = 15 * time.Second

// events streams a job's progress as server-sent events: "log" events,
// one per log line, whose id is the log's length after it, so a browser
// that reconnects (sending Last-Event-ID) resumes where it was; "state"
// events with the job's JSON when its state or stage changes; and "end"
// once it is finished.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	j, ok := s.lookup(w, r)
	if !ok {
		return
	}
	// A stream: each event gets the write timeout afresh, and a client
	// that stops reading is cut off once a write stalls that long.
	w, rc := s.streaming(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	offset, _ := strconv.ParseInt(r.Header.Get("Last-Event-ID"), 10, 64)
	offset = max(offset, 0)
	logPath := filepath.Join(s.M.JobDir(j.ID), logFile)
	var last Job
	for {
		changed := s.M.Changed(j.ID)
		j, _ = s.M.Get(j.ID)
		var err error
		if offset, err = sendLog(w, logPath, offset, j.State.Finished()); err != nil {
			return
		}
		if j.State != last.State || j.Stage != last.Stage || j.Verdict != last.Verdict {
			data, _ := json.Marshal(j)
			if _, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", data); err != nil {
				return
			}
			last = j
		}
		if j.State.Finished() {
			_, _ = fmt.Fprintf(w, "event: end\ndata: %s\n\n", j.State)
			_ = rc.Flush()
			return
		}
		if rc.Flush() != nil {
			return
		}
		select {
		case <-changed:
		case <-r.Context().Done():
			return
		case <-time.After(keepAlive):
			if _, err := io.WriteString(w, ": keep-alive\n\n"); err != nil {
				return
			}
		}
	}
}

// sendLog sends the log's whole lines from offset on (and the last partial
// one too, if final) and returns the offset after them. It reads the log
// maxLogRead bytes at a time, so a long log, or a line still being
// written, is never in memory whole: a line longer than that is sent in
// pieces of that size.
func sendLog(w io.Writer, logPath string, offset int64, final bool) (int64, error) {
	f, err := os.Open(logPath)
	if err != nil {
		return offset, nil // no log yet
	}
	defer func() { _ = f.Close() }()
	buf := make([]byte, maxLogRead)
	for {
		n, err := f.ReadAt(buf, offset)
		if err != nil && err != io.EOF {
			return offset, err
		}
		// eof: what was read is all there is for now.
		data, eof := buf[:n], n < len(buf)
		if n == 0 {
			return offset, nil
		}
		for len(data) > 0 {
			i := bytes.IndexByte(data, '\n')
			var line []byte
			switch {
			case i >= 0:
				line, data = data[:i], data[i+1:]
				offset += int64(i + 1)
			case final && eof, len(data) == len(buf):
				// The last line, or a piece of one that fills the buffer.
				line, data = data, nil
				offset += int64(len(line))
			case eof:
				return offset, nil // a partial line: the rest comes later
			default:
				data = nil // the line goes on past the buffer: read it again
				continue
			}
			if err := writeLogEvent(w, line, offset); err != nil {
				return offset, err
			}
		}
		if eof {
			return offset, nil
		}
	}
}

// maxLogRead is the most of the log sendLog reads at once.
const maxLogRead = 1 << 20

// writeLogEvent sends one log line as a "log" event whose id is offset.
func writeLogEvent(w io.Writer, line []byte, offset int64) error {
	// A line's carriage returns redraw it in a terminal; here each
	// piece is a line. Data lines can't hold either.
	text := strings.ReplaceAll(string(line), "\r", "\n")
	var b strings.Builder
	b.WriteString("event: log\nid: " + strconv.FormatInt(offset, 10) + "\n")
	for l := range strings.SplitSeq(text, "\n") {
		b.WriteString("data: " + l + "\n")
	}
	b.WriteString("\n")
	_, err := io.WriteString(w, b.String())
	return err
}

// file serves one file from a job's output folder: the exports, the
// screenshots, the logs and the reports. Paths are opened through an
// os.Root at the served folder, so neither ".." nor a symbolic link, such
// as one an export plugin left in the export, reaches outside it. Only images and
// JSON are shown inline; every file is sandboxed (CSP sandbox), so an
// export's own HTML, which the project wrote, never runs as this server's
// origin.
func (s *Server) file(w http.ResponseWriter, r *http.Request) {
	j, ok := s.lookup(w, r)
	if !ok {
		return
	}
	rel := r.PathValue("path")
	if !fs.ValidPath(rel) || strings.Contains(rel, `\`) || !downloadable(rel) {
		http.NotFound(w, r)
		return
	}
	// The root is the folder the file is in at the top (the export, the
	// screenshots), so a link in it, such as slim/up -> .., can't reach a
	// folder that is not served, such as the project copy. That folder is
	// opened through the output folder's root too: the job could have
	// made it a link out of the output folder.
	top, name, ok := strings.Cut(rel, "/")
	if !ok {
		top, name = ".", rel
	}
	root, err := openOutRoot(filepath.Join(s.M.JobDir(j.ID), outDir), top)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = root.Close() }()
	f, err := openRegular(root, filepath.FromSlash(name))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w, _ = s.streaming(w)
	h := w.Header()
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'")
	switch strings.ToLower(path.Ext(rel)) {
	case ".png":
		h.Set("Content-Type", "image/png")
	case ".json":
		h.Set("Content-Type", "application/json")
	case ".log", ".gdbuild":
		h.Set("Content-Type", "text/plain; charset=utf-8")
	default:
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", path.Base(rel)))
	}
	http.ServeContent(w, r, "", fi.ModTime(), f)
}

// slimZip serves the slim export, its regular files, as one zip archive.
func (s *Server) slimZip(w http.ResponseWriter, r *http.Request) {
	j, ok := s.lookup(w, r)
	if !ok {
		return
	}
	root, err := openOutRoot(filepath.Join(s.M.JobDir(j.ID), outDir), "slim")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer func() { _ = root.Close() }()
	fsys := root.FS()
	var files []string
	err = fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil || len(files) == 0 {
		http.NotFound(w, r)
		return
	}
	w, _ = s.streaming(w)
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", safeName(j.Name)+"-slim.zip"))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	zw := zip.NewWriter(w)
	for _, p := range files {
		if err := addToZip(zw, root, p); err != nil {
			s.logf("%s: %v", r.URL.Path, err)
			return
		}
	}
	_ = zw.Close()
}

func addToZip(zw *zip.Writer, root *os.Root, p string) error {
	f, err := openRegular(root, filepath.FromSlash(p))
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(fi)
	if err != nil {
		return err
	}
	hdr.Name, hdr.Method = p, zip.Deflate
	out, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, f)
	return err
}

// openOutRoot opens the folder dir in a job's output folder out (or out
// itself, for ".") as a root, through out's root: the job wrote out, and a
// link there, the folder itself included, reaches nothing outside it.
func openOutRoot(out, dir string) (*os.Root, error) {
	root, err := os.OpenRoot(out)
	if err != nil || dir == "." {
		return root, err
	}
	defer func() { _ = root.Close() }()
	return root.OpenRoot(dir)
}

// openRegular opens the file name in root for reading, refusing anything
// but a regular file. It never waits: a FIFO the job left there opens at
// once, and is refused.
func openRegular(root *os.Root, name string) (*os.File, error) {
	f, err := root.OpenFile(name, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, err
	}
	if fi, err := f.Stat(); err != nil {
		_ = f.Close()
		return nil, err
	} else if !fi.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%s is not a file", name)
	}
	return f, nil
}

var unsafeName = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// safeName makes a project name fit a download's file name.
func safeName(s string) string {
	s = strings.Trim(unsafeName.ReplaceAllString(s, "-"), "-.")
	if s == "" {
		return "project"
	}
	return s
}
