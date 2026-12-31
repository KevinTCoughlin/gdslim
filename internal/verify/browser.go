// Package verify loads a Godot Web export in headless Chrome, plays a
// scenario, and compares the slim build's screenshots with the official
// build's, as spike/scripts/loadtest.mjs and interact.mjs did.
package verify

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// Options say how to load a build.
type Options struct {
	// Chrome is the browser's executable.
	Chrome string
	// Width and Height are the page's size in CSS pixels.
	Width, Height int
	// Timeout bounds the wait for the game's first frame, and the real
	// time each step may take to run its frames.
	Timeout time.Duration
	// Log receives the browser's own output.
	Log io.Writer
	// CrossOriginIsolated serves every build with the headers that make
	// its page cross-origin isolated (IsolationHeaders), which a threaded
	// export needs for SharedArrayBuffer, and requires the page to be.
	CrossOriginIsolated bool
}

// IsolationHeaders are the response headers that make a page cross-origin
// isolated, as a threaded Godot Web export needs: COOP same-origin and COEP
// require-corp.
var IsolationHeaders = map[string]string{
	"Cross-Origin-Opener-Policy":   "same-origin",
	"Cross-Origin-Embedder-Policy": "require-corp",
}

// serve returns h, with IsolationHeaders added to every response if the
// builds are to be cross-origin isolated.
func (o Options) serve(h http.Handler) http.Handler {
	if !o.CrossOriginIsolated {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range IsolationHeaders {
			w.Header().Set(k, v)
		}
		h.ServeHTTP(w, r)
	})
}

// isolationCheck is whether the page is cross-origin isolated.
const isolationCheck = `self.crossOriginIsolated === true`

// FindChrome returns the first Chrome or Chromium found.
func FindChrome() (string, error) {
	names := []string{"chromium-browser", "chromium", "google-chrome-stable", "google-chrome", "chrome"}
	if runtime.GOOS == "darwin" {
		names = append(names, "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Chromium.app/Contents/MacOS/Chromium")
	}
	for _, n := range names {
		if p, err := exec.LookPath(n); err == nil {
			return p, nil
		}
	}
	return "", errors.New("no Chrome or Chromium found: pass -chrome or set CHROME")
}

// clockJS runs in the page before the game: it holds the game's frames
// until a step lets them run, and gives every frame the same time.
//
//go:embed clock.js
var clockJS string

// readyCheck is what the page says about Godot's start: its default shell
// removes #status once the engine has drawn its first frame, and shows
// #status-notice when it cannot start. #status is only missing once the page
// has been read, and the game is only running once its main loop asks for
// a frame.
const readyCheck = `(() => {
	if (!window.__gdslim) return 'noclock';
	if (document.readyState === 'loading') return '';
	const n = document.getElementById('status-notice');
	if (n && n.style.display === 'block') return 'notice: ' + n.innerText.trim();
	if (document.getElementById('status')) return '';
	return window.__gdslim.stats().waiting > 0 ? 'ready' : '';
})()`

// Play loads the export in dir, runs the scenario and writes its screenshots
// to shots/<label>-<name>.png. A failure of the build (it never starts, or a
// step fails) is reported in the Run; the error is for failures of gdslim's
// own machinery.
func Play(ctx context.Context, o Options, dir, shots, label string, s Scenario) (run Run, err error) {
	run = Run{Screenshots: map[string]string{}, Errors: []string{}, Warnings: []string{}}
	if err := os.MkdirAll(shots, 0o755); err != nil {
		return run, err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return run, err
	}
	files := http.FileServer(http.Dir(dir))
	server := &http.Server{Handler: o.serve(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	})), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(ln) }()
	defer func() { _ = server.Close() }()

	var mu sync.Mutex
	var console []string
	// Each build is served from its own port; messages name the page's
	// origin, so drop it to compare them.
	origin := "http://" + ln.Addr().String()
	note := func(m string) {
		m = strings.ReplaceAll(m, origin, "")
		mu.Lock()
		console = append(console, m)
		mu.Unlock()
	}
	var warnings []string
	onEvent := func(method, _ string, params json.RawMessage) {
		switch method {
		case "Runtime.consoleAPICalled":
			var e struct {
				Type string `json:"type"`
				Args []struct {
					Value       any    `json:"value"`
					Description string `json:"description"`
				} `json:"args"`
			}
			if json.Unmarshal(params, &e) != nil {
				return
			}
			var parts []string
			for _, a := range e.Args {
				if s, ok := a.Value.(string); ok {
					parts = append(parts, s)
				} else if a.Description != "" {
					parts = append(parts, a.Description)
				} else {
					parts = append(parts, fmt.Sprint(a.Value))
				}
			}
			switch e.Type {
			case "error", "assert":
				note(strings.Join(parts, " "))
			case "warning":
				mu.Lock()
				warnings = append(warnings, strings.Join(parts, " "))
				mu.Unlock()
			}
		case "Runtime.exceptionThrown":
			var e struct {
				Details struct {
					Text      string `json:"text"`
					Exception struct {
						Description string `json:"description"`
					} `json:"exception"`
				} `json:"exceptionDetails"`
			}
			if json.Unmarshal(params, &e) == nil {
				note(strings.TrimSpace(e.Details.Text + " " + e.Details.Exception.Description))
			}
		case "Log.entryAdded":
			var e struct {
				Entry struct {
					Level string `json:"level"`
					Text  string `json:"text"`
					URL   string `json:"url"`
				} `json:"entry"`
			}
			if json.Unmarshal(params, &e) == nil && e.Entry.Level == "error" {
				note(strings.TrimSpace(e.Entry.Text + " " + e.Entry.URL))
			}
		}
	}

	p, closeBrowser, err := openPage(ctx, o, shots, onEvent)
	if err != nil {
		return run, err
	}
	defer closeBrowser()
	if err := p.send(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": clockJS}, nil); err != nil {
		return run, err
	}

	finish := func() {
		mu.Lock()
		defer mu.Unlock()
		run.Errors, run.Warnings = classify(console)
		run.Warnings = append(run.Warnings, warnings...)
		if run.Errors == nil {
			run.Errors = []string{}
		}
		if run.Warnings == nil {
			run.Warnings = []string{}
		}
	}
	defer finish()

	start := time.Now()
	var nav struct {
		ErrorText string `json:"errorText"`
	}
	url := origin + "/index.html"
	if err := p.send(ctx, "Page.navigate", map[string]any{"url": url}, &nav); err != nil {
		return run, err
	}
	if nav.ErrorText != "" {
		run.Failure = "navigation failed: " + nav.ErrorText
		return run, nil
	}
	run.Failure = p.waitReady(ctx, o.Timeout)
	if ctx.Err() != nil {
		return run, ctx.Err()
	}
	// A threaded build cannot start without isolation: say so rather than
	// only what Godot's page says. (A page that failed otherwise may not
	// answer, so it is asked only when it matters.)
	var isoErr error
	if run.Failure == "" || o.CrossOriginIsolated {
		isoCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		isoErr = p.evaluate(isoCtx, isolationCheck, &run.CrossOriginIsolated)
		cancel()
	}
	if o.CrossOriginIsolated && !run.CrossOriginIsolated {
		why := "the page is not cross-origin isolated (self.crossOriginIsolated is false), though it was served with COOP same-origin and COEP require-corp, so a threaded build cannot use SharedArrayBuffer"
		if isoErr != nil {
			why = "cannot tell whether the page is cross-origin isolated: " + isoErr.Error()
		}
		if run.Failure != "" {
			why += "; " + run.Failure
		}
		run.Failure = why
	}
	if run.Failure != "" {
		return run, ctx.Err()
	}
	run.ReadyMs = time.Since(start).Milliseconds()

	defer func() {
		var stats struct {
			Frames int `json:"frames"`
		}
		statsCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		if ctx.Err() == nil && p.evaluate(statsCtx, "window.__gdslim.stats()", &stats) == nil {
			run.Frames = stats.Frames
		}
	}()
	for _, st := range s {
		if err := p.step(ctx, st, shots, label, run.Screenshots); err != nil {
			if ctx.Err() != nil {
				return run, ctx.Err()
			}
			run.Failure = fmt.Sprintf("scenario line %d (%s): %v", st.Line, st.Op, err)
			return run, nil
		}
	}
	return run, nil
}

// sender calls DevTools methods on one page.
type sender interface {
	send(ctx context.Context, method string, params, result any) error
}

// session is a page's DevTools session.
type session struct {
	c  *cdp
	id string
}

func (s session) send(ctx context.Context, method string, params, result any) error {
	return s.c.send(ctx, s.id, method, params, result)
}

// page plays a scenario. Its game runs only the frames that steps grant
// (see clock.js): wait runs its frames, and each input step runs one more
// so the game takes the input before the next step. timeout bounds the
// real time a step may take.
type page struct {
	s       sender
	timeout time.Duration
}

func (p page) send(ctx context.Context, method string, params, result any) error {
	return p.s.send(ctx, method, params, result)
}

// framesFor is how many frames of the game's clock (60 a second) a wait of
// ms milliseconds lasts, rounded up.
func framesFor(ms int) int {
	return (ms*60 + 999) / 1000
}

// evaluate runs a JavaScript expression in the page, waits for it if it is
// a promise, and decodes its value into v.
func (p page) evaluate(ctx context.Context, expr string, v any) error {
	var r struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	if err := p.send(ctx, "Runtime.evaluate", map[string]any{"expression": expr, "awaitPromise": true, "returnByValue": true}, &r); err != nil {
		return err
	}
	if e := r.ExceptionDetails; e != nil {
		return fmt.Errorf("%s: %s", expr, strings.TrimSpace(e.Text+" "+e.Exception.Description))
	}
	if len(r.Result.Value) == 0 {
		return fmt.Errorf("%s: no value", expr)
	}
	return json.Unmarshal(r.Result.Value, v)
}

// answerGrace is how much longer than its own timeout gdslim waits for the
// page to answer.
var answerGrace = 10 * time.Second

// advance lets the game run n frames and waits until it has.
func (p page) advance(ctx context.Context, n int) error {
	if n <= 0 {
		return nil
	}
	var r struct {
		Ran     int  `json:"ran"`
		Done    bool `json:"done"`
		Waiting int  `json:"waiting"`
	}
	// The page answers by itself after timeout; past that, it is stuck.
	stepCtx, cancel := context.WithTimeout(ctx, p.timeout+answerGrace)
	defer cancel()
	if err := p.evaluate(stepCtx, fmt.Sprintf("window.__gdslim.advance(%d, %d)", n, p.timeout.Milliseconds()), &r); err != nil {
		if ctx.Err() == nil && stepCtx.Err() != nil {
			return fmt.Errorf("the page did not answer for %s: the game may be stuck in a loop", p.timeout+answerGrace)
		}
		return err
	}
	if r.Done {
		return nil
	}
	if r.Waiting == 0 {
		return fmt.Errorf("the game ran %d of %d frames and stopped asking for more", r.Ran, n)
	}
	return fmt.Errorf("the game ran %d of %d frames in %s", r.Ran, n, p.timeout)
}

// soundPeak is the quietest peak (of 1) that counts as sound: -60 dB.
const soundPeak = 0.001

// sound checks that sound reached the speakers since the last check.
func (p page) sound(ctx context.Context) error {
	var r struct {
		Peak     float64  `json:"peak"`
		Contexts []string `json:"contexts"`
	}
	if err := p.evaluate(ctx, "window.__gdslim.sound()", &r); err != nil {
		return err
	}
	if r.Peak >= soundPeak {
		return nil
	}
	if len(r.Contexts) == 0 {
		return errors.New("no sound: the game played nothing through an audio context")
	}
	return fmt.Errorf("no sound: the loudest sample was %.4f (audio context %s)", r.Peak, strings.Join(r.Contexts, ", "))
}

// waitReady polls until Godot has drawn its first frame and returns "", or
// returns why it did not.
func (p page) waitReady(ctx context.Context, timeout time.Duration) string {
	return p.waitFor(ctx, timeout, readyCheck)
}

// waitFor polls check, a readyCheck, until it says the game is ready.
func (p page) waitFor(ctx context.Context, timeout time.Duration, check string) string {
	deadline := time.Now().Add(timeout)
	noClock := false
	for {
		var r struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		// A page stuck in a loop never answers: past the deadline, it is
		// the build that failed, not gdslim.
		pollCtx, cancel := context.WithDeadline(ctx, deadline.Add(answerGrace))
		err := p.send(pollCtx, "Runtime.evaluate", map[string]any{"expression": check, "returnByValue": true}, &r)
		stuck := pollCtx.Err() != nil
		cancel()
		switch {
		case ctx.Err() != nil:
			return "cancelled: " + ctx.Err().Error()
		case stuck:
			return fmt.Sprintf("the page did not answer for %s before its first frame: the game may be stuck in a loop", timeout+answerGrace)
		case err == nil && r.Result.Value == "ready":
			return ""
		case err == nil && strings.HasPrefix(r.Result.Value, "notice: "):
			return "the engine did not start: " + strings.TrimPrefix(r.Result.Value, "notice: ")
		case time.Now().After(deadline) && noClock:
			return fmt.Sprintf("gdslim's clock was not in the page after %s", timeout)
		case time.Now().After(deadline):
			return fmt.Sprintf("no first frame after %s", timeout)
		}
		// Right after navigating, the old page may still answer.
		noClock = err == nil && r.Result.Value == "noclock"
		time.Sleep(50 * time.Millisecond)
	}
}

func (p page) step(ctx context.Context, st Step, shots, label string, taken map[string]string) error {
	switch st.Op {
	case "wait":
		return p.advance(ctx, framesFor(st.Ms))
	case "click":
		for _, t := range []string{"mouseMoved", "mousePressed", "mouseReleased"} {
			ev := map[string]any{"type": t, "x": st.X, "y": st.Y, "button": "left", "clickCount": 1}
			if t == "mousePressed" {
				ev["buttons"] = 1
			}
			if t == "mouseMoved" {
				ev["button"] = "none"
				delete(ev, "clickCount")
			}
			if err := p.send(ctx, "Input.dispatchMouseEvent", ev, nil); err != nil {
				return err
			}
		}
		return p.advance(ctx, 1)
	case "key":
		// Down for one frame, so a game that polls the key sees it.
		k, _ := keyFor(st.Arg)
		if err := p.key(ctx, k, true); err != nil {
			return err
		}
		if err := p.advance(ctx, 1); err != nil {
			return err
		}
		if err := p.key(ctx, k, false); err != nil {
			return err
		}
		return p.advance(ctx, 1)
	case "press", "release":
		k, _ := keyFor(st.Arg)
		if err := p.key(ctx, k, st.Op == "press"); err != nil {
			return err
		}
		return p.advance(ctx, 1)
	case "type":
		for _, r := range st.Arg {
			k := charKey(r)
			if err := p.key(ctx, k, true); err != nil {
				return err
			}
			if err := p.key(ctx, k, false); err != nil {
				return err
			}
			if err := p.advance(ctx, 1); err != nil {
				return err
			}
		}
		return nil
	case "sound":
		return p.sound(ctx)
	case "screenshot":
		var shot struct {
			Data string `json:"data"`
		}
		if err := p.send(ctx, "Page.captureScreenshot", map[string]any{"format": "png"}, &shot); err != nil {
			return err
		}
		data, err := base64.StdEncoding.DecodeString(shot.Data)
		if err != nil {
			return err
		}
		path := filepath.Join(shots, label+"-"+st.Arg+".png")
		if err := os.WriteFile(path, data, 0o644); err != nil {
			return err
		}
		taken[st.Arg] = path
		return nil
	}
	return fmt.Errorf("unknown step %q", st.Op)
}

// key presses (down) or releases k.
func (p page) key(ctx context.Context, k key, down bool) error {
	modifiers := 0
	if k.Shift {
		modifiers = 8
	}
	ev := map[string]any{"type": "keyUp", "key": k.Key, "code": k.Code, "windowsVirtualKeyCode": k.KeyCode, "modifiers": modifiers}
	if down {
		ev["type"] = "keyDown"
		if k.Text != "" {
			ev["text"] = k.Text
		}
	}
	return p.send(ctx, "Input.dispatchKeyEvent", ev, nil)
}

// openPage starts Chrome, with its profile in a new folder in tmp, and
// opens a blank page at o's size. onEvent receives the browser's events. The
// returned func closes the browser and removes its profile.
func openPage(ctx context.Context, o Options, tmp string, onEvent func(method, session string, params json.RawMessage)) (_ page, closeBrowser func(), err error) {
	profile, err := os.MkdirTemp(tmp, ".chrome-")
	if err != nil {
		return page{}, nil, err
	}
	args := []string{
		"--headless", "--no-first-run", "--no-default-browser-check", "--user-data-dir=" + profile,
		// The same software renderer on every machine, for comparable pixels.
		"--use-angle=swiftshader", "--enable-unsafe-swiftshader",
		"--hide-scrollbars", "--mute-audio", "--autoplay-policy=no-user-gesture-required",
		// WebRTC peers in the page connect by address, not by a .local name
		// that headless Chrome can't resolve.
		"--disable-features=WebRtcHideLocalIpsWithMdns",
		fmt.Sprintf("--window-size=%d,%d", o.Width, o.Height), "about:blank",
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		args = append(args, "--no-sandbox")
	}
	c, cmd, err := startChrome(ctx, o.Chrome, args, o.Log, onEvent)
	if err != nil {
		_ = os.RemoveAll(profile)
		return page{}, nil, err
	}
	// Kept apart from the result, which an error return sets to nil.
	stop := func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_ = c.send(closeCtx, "", "Browser.close", nil, nil)
		cancel()
		_ = c.w.Close()
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
		_ = os.RemoveAll(profile)
	}
	defer func() {
		if err != nil {
			stop()
		}
	}()

	var target struct {
		TargetID string `json:"targetId"`
	}
	if err := c.send(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &target); err != nil {
		return page{}, nil, err
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.send(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &attached); err != nil {
		return page{}, nil, err
	}
	p := page{s: session{c: c, id: attached.SessionID}, timeout: o.Timeout}
	for _, m := range []string{"Runtime.enable", "Log.enable", "Page.enable"} {
		if err := p.send(ctx, m, nil, nil); err != nil {
			return page{}, nil, err
		}
	}
	if err := p.send(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width": o.Width, "height": o.Height, "deviceScaleFactor": 1, "mobile": false}, nil); err != nil {
		return page{}, nil, err
	}
	return p, stop, nil
}
