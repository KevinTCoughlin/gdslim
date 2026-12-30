package serve

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Timeouts bound how long the server waits on a client. A zero field takes
// its default (DefaultTimeouts).
type Timeouts struct {
	// ReadHeader is the most time to read a request's headers.
	ReadHeader time.Duration
	// Read is the most time to read a whole request but an upload, which
	// is paced instead (UploadMinRate, Upload).
	Read time.Duration
	// Write is the most time to write a response; a stream (the event
	// stream, a download) gets it again for each write, so it bounds a
	// stall, not the stream.
	Write time.Duration
	// Idle is the most time a kept-alive connection waits for its next
	// request.
	Idle time.Duration
	// Upload is the most time an upload may take, whatever its rate.
	Upload time.Duration
	// UploadGrace is how long an upload may take to get going before
	// UploadMinRate applies.
	UploadGrace time.Duration
	// UploadMinRate is the slowest an upload may arrive, in bytes a second
	// on average after UploadGrace: a body trickled slower is cut off.
	UploadMinRate int64
}

// DefaultTimeouts are the server's unless set otherwise.
var DefaultTimeouts = Timeouts{
	ReadHeader: 10 * time.Second, Read: time.Minute, Write: time.Minute, Idle: 2 * time.Minute,
	Upload: 30 * time.Minute, UploadGrace: 30 * time.Second, UploadMinRate: 32 << 10,
}

// DefaultMaxUploads is how many uploads the server takes at once unless set
// otherwise.
const DefaultMaxUploads = 4

func (s *Server) timeouts() Timeouts {
	t, d := s.Timeouts, DefaultTimeouts
	if t.ReadHeader <= 0 {
		t.ReadHeader = d.ReadHeader
	}
	if t.Read <= 0 {
		t.Read = d.Read
	}
	if t.Write <= 0 {
		t.Write = d.Write
	}
	if t.Idle <= 0 {
		t.Idle = d.Idle
	}
	if t.Upload <= 0 {
		t.Upload = d.Upload
	}
	if t.UploadGrace <= 0 {
		t.UploadGrace = d.UploadGrace
	}
	if t.UploadMinRate <= 0 {
		t.UploadMinRate = d.UploadMinRate
	}
	return t
}

// HTTPServer returns an http.Server for s's Handler, with its timeouts:
// a client that sends its request slowly, or not at all, or keeps an idle
// connection, is cut off. The handlers that stream (the event stream,
// downloads) and the upload set their own deadlines as they go.
func (s *Server) HTTPServer() *http.Server {
	t := s.timeouts()
	return &http.Server{
		Handler:           s.Handler(),
		ReadHeaderTimeout: t.ReadHeader,
		ReadTimeout:       t.Read,
		WriteTimeout:      t.Write,
		IdleTimeout:       t.Idle,
		ErrorLog:          s.Log,
	}
}

// streaming readies w for a response that takes as long as it needs: the
// request is read, so no read deadline applies (one that passed would
// cancel the request's context), and each write gets the write timeout
// afresh. Write through the returned writer.
func (s *Server) streaming(w http.ResponseWriter) (http.ResponseWriter, *http.ResponseController) {
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	d := s.timeouts().Write
	_ = rc.SetWriteDeadline(time.Now().Add(d))
	return deadlineWriter{ResponseWriter: w, rc: rc, d: d}, rc
}

// deadlineWriter gives each write to a response the write timeout afresh.
type deadlineWriter struct {
	http.ResponseWriter
	rc *http.ResponseController
	d  time.Duration
}

func (w deadlineWriter) Write(p []byte) (int, error) {
	_ = w.rc.SetWriteDeadline(time.Now().Add(w.d))
	return w.ResponseWriter.Write(p)
}

func (w deadlineWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// errSlowUpload is an upload cut off for arriving too slowly or too late.
var errSlowUpload = errors.New("upload too slow")

// pacedBody is an upload's request body that must keep up: on average at
// least rate bytes a second once grace has passed, and all of it within
// limit. It sets the connection's read deadline before each read to the
// time the next byte is due, so a client that stops sending is cut off
// then, not only when it sends again.
type pacedBody struct {
	io.ReadCloser
	rc    *http.ResponseController
	start time.Time
	n     int64
	t     Timeouts
}

func (s *Server) paced(w http.ResponseWriter, body io.ReadCloser) *pacedBody {
	return &pacedBody{ReadCloser: body, rc: http.NewResponseController(w), start: time.Now(), t: s.timeouts()}
}

// due is when the body's byte n+1 must have arrived.
func (p *pacedBody) due() time.Time {
	perByte := float64(time.Second) / float64(p.t.UploadMinRate)
	d := p.t.UploadGrace + time.Duration(float64(p.n+1)*perByte)
	return p.start.Add(min(d, p.t.Upload))
}

func (p *pacedBody) Read(b []byte) (int, error) {
	due := p.due()
	if time.Now().After(due) {
		return 0, p.slow()
	}
	_ = p.rc.SetReadDeadline(due)
	k, err := p.ReadCloser.Read(b)
	p.n += int64(k)
	if errors.Is(err, os.ErrDeadlineExceeded) {
		err = p.slow()
	}
	return k, err
}

func (p *pacedBody) slow() error {
	return fmt.Errorf("%w: %d bytes in %s, slower than the %s/s the server needs after %s, or longer than %s in all",
		errSlowUpload, p.n, time.Since(p.start).Round(time.Second), Bytes(p.t.UploadMinRate), p.t.UploadGrace, p.t.Upload)
}

// done ends the upload's pacing. Once it is read whole (ok), the
// connection may wait for the response without a deadline (the server's
// timeouts apply again from the next request). If it was cut short, the
// rest of the body is not waited for either: the connection closes once
// the response is written.
func (p *pacedBody) done(ok bool) {
	if ok {
		_ = p.rc.SetReadDeadline(time.Time{})
	} else {
		_ = p.rc.SetReadDeadline(time.Now())
	}
	_ = p.rc.SetWriteDeadline(time.Now().Add(p.t.Write))
}

// LoopbackHosts are the Host headers a loopback server answers: its
// loopback names at its port.
func LoopbackHosts(port int) []string {
	p := strconv.Itoa(port)
	return []string{"localhost:" + p, "127.0.0.1:" + p, "[::1]:" + p}
}

var hostName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]*[a-z0-9])?)(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*\.?(:[0-9]{1,5})?$`)

// ParseHost checks a -host value: a host name, or an IP address, with or
// without a port. It returns it lower-cased.
func ParseHost(v string) (string, error) {
	v = strings.ToLower(strings.TrimSpace(v))
	if host, port, err := net.SplitHostPort(v); err == nil {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return "", fmt.Errorf("-host %q: bad port", v)
		}
		if hostName.MatchString(v) {
			return strings.TrimSuffix(strings.Replace(v, ".:", ":", 1), "."), nil
		}
		if addr, err := netip.ParseAddr(host); err == nil && (!strings.HasPrefix(v, "[") || addr.Is6()) {
			return v, nil
		}
		return "", fmt.Errorf("-host %q: want a host name or an IP address, with or without a port", v)
	}
	if hostName.MatchString(v) {
		return strings.TrimSuffix(v, "."), nil
	}
	if strings.HasPrefix(v, "[") && strings.HasSuffix(v, "]") {
		if addr, err := netip.ParseAddr(v[1 : len(v)-1]); err == nil && addr.Is6() {
			return v[1 : len(v)-1], nil
		}
		return "", fmt.Errorf("-host %q: want a host name or an IP address, with or without a port", v)
	}
	if _, err := netip.ParseAddr(v); err == nil {
		return v, nil
	}
	return "", fmt.Errorf("-host %q: want a host name or an IP address, with or without a port", v)
}

// AllowHosts sets which Host headers s answers, for a server listening on
// addr, and returns a line saying so. On loopback: its loopback names at
// its port, as before. Beyond loopback: the names given (-host; one with
// no port matches at any port), and IP literals of the address each
// connection arrived on. A web page whose name was rebound to this
// server's address (DNS rebinding) sends its own name as the Host, so it
// is refused, with 421; the same-origin check alone would let it through,
// since to the browser the page and the server are one origin.
func (s *Server) AllowHosts(addr *net.TCPAddr, names []string) string {
	if addr.IP.IsLoopback() {
		s.Hosts, s.HostIPs = LoopbackHosts(addr.Port), false
		return "answering Host " + strings.Join(s.Hosts, ", ")
	}
	s.Hosts, s.HostIPs = slices.Clone(names), true
	ips := addr.IP.String()
	if addr.IP.IsUnspecified() {
		ips = "this machine's addresses"
		if local := localIPs(); len(local) > 0 {
			ips += " (" + strings.Join(local, ", ") + ")"
		}
	}
	if len(names) == 0 {
		return fmt.Sprintf("answering only Host headers that are IP literals of %s at any port; name others with -host", ips)
	}
	return fmt.Sprintf("answering Host %s, and IP literals of %s at any port", strings.Join(names, ", "), ips)
}

// localIPs lists this machine's addresses, for the startup line.
func localIPs() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []string
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLinkLocalUnicast() {
			out = append(out, n.IP.String())
		}
	}
	return out
}

// hostAllowed reports whether r's Host header is one s answers.
func (s *Server) hostAllowed(r *http.Request) bool {
	host := strings.ToLower(r.Host)
	if slices.Contains(s.Hosts, host) {
		return true
	}
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name = host
		if strings.HasPrefix(name, "[") && strings.HasSuffix(name, "]") {
			name = name[1 : len(name)-1]
		}
	}
	name = strings.TrimSuffix(name, ".")
	if name == "" {
		return false
	}
	// A name given without a port matches at any port.
	if slices.Contains(s.Hosts, name) {
		return true
	}
	if err == nil && slices.Contains(s.Hosts, net.JoinHostPort(name, port)) {
		return true
	}
	if !s.HostIPs {
		return false
	}
	local, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr)
	if !ok {
		return false
	}
	at, err := netip.ParseAddrPort(local.String())
	if err != nil {
		return false
	}
	ip := at.Addr().Unmap().WithZone("")
	if ip.IsLoopback() && name == "localhost" {
		return true
	}
	got, err := netip.ParseAddr(strings.Trim(name, "[]"))
	return err == nil && got.Unmap().WithZone("") == ip
}

// takeUpload takes one of the server's upload slots, if one is free, and
// returns the func that gives it back.
func (s *Server) takeUpload() (func(), bool) {
	select {
	case s.uploads <- struct{}{}:
		return func() { <-s.uploads }, true
	default:
		return nil, false
	}
}

// unavailable refuses a request for now, with 503 and how soon to retry.
func (s *Server) unavailable(w http.ResponseWriter, r *http.Request, retry time.Duration, msg string) {
	w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())))
	// The request's body, if any, is not read: don't wait for it.
	_ = http.NewResponseController(w).SetReadDeadline(time.Now())
	if wantsJSON(r) {
		writeJSONResponse(w, http.StatusServiceUnavailable, map[string]string{"error": msg})
		return
	}
	s.render(w, http.StatusServiceUnavailable, "error.html", msg)
}
