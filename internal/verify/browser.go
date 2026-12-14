// Package verify loads a Godot Web export in headless Chrome, plays a
// scenario, and compares the slim build's screenshots with the official
// build's, as spike/scripts/loadtest.mjs and interact.mjs did.
package verify

import (
	"context"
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
	// Timeout bounds the wait for the game's first frame.
	Timeout time.Duration
	// Log receives the browser's own output.
	Log io.Writer
}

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

// readyCheck is what the page says about Godot's start: its default shell
// removes #status once the engine has drawn, and shows #status-notice when
// it cannot start.
const readyCheck = `(() => {
	if (!document.getElementById('status')) return 'ready';
	const n = document.getElementById('status-notice');
	return n && n.style.display === 'block' ? 'notice: ' + n.innerText.trim() : '';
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
	server := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		files.ServeHTTP(w, r)
	}), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(ln) }()
	defer func() { _ = server.Close() }()

	profile, err := os.MkdirTemp(shots, ".chrome-")
	if err != nil {
		return run, err
	}
	defer func() { _ = os.RemoveAll(profile) }()
	args := []string{
		"--headless", "--no-first-run", "--no-default-browser-check", "--user-data-dir=" + profile,
		// The same software renderer on every machine, for comparable pixels.
		"--use-angle=swiftshader", "--enable-unsafe-swiftshader",
		"--hide-scrollbars", "--mute-audio", "--autoplay-policy=no-user-gesture-required",
		fmt.Sprintf("--window-size=%d,%d", o.Width, o.Height), "about:blank",
	}
	if runtime.GOOS == "linux" && os.Geteuid() == 0 {
		args = append(args, "--no-sandbox")
	}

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

	c, cmd, err := startChrome(ctx, o.Chrome, args, o.Log, onEvent)
	if err != nil {
		return run, err
	}
	defer func() {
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
	}()

	var target struct {
		TargetID string `json:"targetId"`
	}
	if err := c.send(ctx, "", "Target.createTarget", map[string]any{"url": "about:blank"}, &target); err != nil {
		return run, err
	}
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := c.send(ctx, "", "Target.attachToTarget", map[string]any{"targetId": target.TargetID, "flatten": true}, &attached); err != nil {
		return run, err
	}
	p := page{c: c, session: attached.SessionID}
	for _, m := range []string{"Runtime.enable", "Log.enable", "Page.enable"} {
		if err := p.send(ctx, m, nil, nil); err != nil {
			return run, err
		}
	}
	if err := p.send(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width": o.Width, "height": o.Height, "deviceScaleFactor": 1, "mobile": false}, nil); err != nil {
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
	if run.Failure = p.waitReady(ctx, o.Timeout); run.Failure != "" {
		return run, ctx.Err()
	}
	run.ReadyMs = time.Since(start).Milliseconds()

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

type page struct {
	c       *cdp
	session string
}

func (p page) send(ctx context.Context, method string, params, result any) error {
	return p.c.send(ctx, p.session, method, params, result)
}

// waitReady polls until Godot has drawn its first frame and returns "", or
// returns why it did not.
func (p page) waitReady(ctx context.Context, timeout time.Duration) string {
	deadline := time.Now().Add(timeout)
	for {
		var r struct {
			Result struct {
				Value string `json:"value"`
			} `json:"result"`
		}
		err := p.send(ctx, "Runtime.evaluate", map[string]any{"expression": readyCheck, "returnByValue": true}, &r)
		switch {
		case ctx.Err() != nil:
			return "cancelled: " + ctx.Err().Error()
		case err == nil && r.Result.Value == "ready":
			return ""
		case err == nil && strings.HasPrefix(r.Result.Value, "notice: "):
			return "the engine did not start: " + strings.TrimPrefix(r.Result.Value, "notice: ")
		case time.Now().After(deadline):
			return fmt.Sprintf("no first frame after %s", timeout)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (p page) step(ctx context.Context, st Step, shots, label string, taken map[string]string) error {
	switch st.Op {
	case "wait":
		select {
		case <-time.After(time.Duration(st.Ms) * time.Millisecond):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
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
		return nil
	case "key":
		k, _ := keyFor(st.Arg)
		return p.press(ctx, k)
	case "type":
		for _, r := range st.Arg {
			if err := p.press(ctx, charKey(r)); err != nil {
				return err
			}
		}
		return nil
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

func (p page) press(ctx context.Context, k key) error {
	modifiers := 0
	if k.Shift {
		modifiers = 8
	}
	down := map[string]any{"type": "keyDown", "key": k.Key, "code": k.Code, "windowsVirtualKeyCode": k.KeyCode, "modifiers": modifiers}
	if k.Text != "" {
		down["text"] = k.Text
	}
	if err := p.send(ctx, "Input.dispatchKeyEvent", down, nil); err != nil {
		return err
	}
	return p.send(ctx, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyUp", "key": k.Key, "code": k.Code, "windowsVirtualKeyCode": k.KeyCode, "modifiers": modifiers}, nil)
}
