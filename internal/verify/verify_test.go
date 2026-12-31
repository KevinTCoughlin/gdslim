package verify

import (
	"context"
	"image"
	"image/color"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/template"
)

func TestParseScenario(t *testing.T) {
	s, err := ParseScenario(`# magic-square
wait 800
click 420 174   # the difficulty dropdown
screenshot dropdown
key Escape
type 42 # typed, '#' and all
key a
screenshot seed42
press ArrowRight
sound
release ArrowRight
press ArrowRight
`)
	if err != nil {
		t.Fatal(err)
	}
	want := Scenario{
		{Op: "wait", Ms: 800, Line: 2},
		{Op: "click", X: 420, Y: 174, Line: 3},
		{Op: "screenshot", Arg: "dropdown", Line: 4},
		{Op: "key", Arg: "Escape", Line: 5},
		{Op: "type", Arg: "42 # typed, '#' and all", Line: 6},
		{Op: "key", Arg: "a", Line: 7},
		{Op: "screenshot", Arg: "seed42", Line: 8},
		{Op: "press", Arg: "ArrowRight", Line: 9},
		{Op: "sound", Line: 10},
		{Op: "release", Arg: "ArrowRight", Line: 11},
		{Op: "press", Arg: "ArrowRight", Line: 12},
	}
	if !slices.Equal(s, want) {
		t.Errorf("ParseScenario =\n%+v\nwant\n%+v", s, want)
	}
	if _, err := ParseScenario(DefaultScenario); err != nil {
		t.Errorf("default scenario: %v", err)
	}
}

func TestParseScenarioErrors(t *testing.T) {
	tests := map[string]string{
		"wait 1\n":                                      "takes no screenshot",
		"screenshot a\nwait -1\n":                       "line 2: wait takes",
		"screenshot a\nwait 60001\n":                    "line 2: wait takes",
		"click 1\nscreenshot a\n":                       "line 1: click takes x and y",
		"click 1 x\nscreenshot a\n":                     "line 1: click takes x and y in pixels",
		"key F13\nscreenshot a\n":                       `unknown key "F13"`,
		"key\nscreenshot a\n":                           "key takes one key name",
		"type\nscreenshot a\n":                          "type takes",
		"screenshot a\nscreenshot a\n":                  `"a" was already taken on line 1`,
		"screenshot ../x\n":                             "screenshot takes one name",
		"jump 1\nscreenshot a\n":                        `unknown step "jump"`,
		"screenshot a\nscreenshot b c\n":                "screenshot takes one name",
		"screenshot a\nkey \x01\n":                      `unknown key`,
		"screenshot a\nclick 99999 1\n":                 "from 0 to 16384",
		"press\nscreenshot a\n":                         "press takes one key name",
		"press F13\nscreenshot a\n":                     `unknown key "F13"`,
		"release a\nscreenshot a\n":                     "a is not held: press it first",
		"press a\npress a\nscreenshot a\n":              "a is held: release it first",
		"press a\nkey a\nscreenshot a\n":                "a is held: release it first",
		"press a\nrelease a\nrelease a\nscreenshot a\n": "line 3: a is not held",
		"sound 1\nscreenshot a\n":                       "sound takes nothing",
	}
	for in, want := range tests {
		if _, err := ParseScenario(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("ParseScenario(%q) = %v, want %q", in, err, want)
		}
	}
}

func FuzzParseScenario(f *testing.F) {
	f.Add(DefaultScenario)
	f.Add("click 1 2\nkey Escape\ntype hé#llo\nscreenshot a-b_c\n")
	f.Add("press ArrowLeft\nwait 100\nrelease ArrowLeft\nsound\nscreenshot a\n")
	f.Fuzz(func(t *testing.T, text string) {
		s, err := ParseScenario(text)
		if err != nil {
			return
		}
		shots := map[string]bool{}
		held := map[string]bool{}
		for _, st := range s {
			switch st.Op {
			case "wait":
				if st.Ms < 0 || st.Ms > 60000 {
					t.Fatalf("wait %d", st.Ms)
				}
			case "key", "press", "release":
				if _, ok := keyFor(st.Arg); !ok {
					t.Fatalf("key %q", st.Arg)
				}
				if held[st.Arg] == (st.Op != "release") {
					t.Fatalf("%s %q, held %v", st.Op, st.Arg, held[st.Arg])
				}
				if st.Op != "key" {
					held[st.Arg] = st.Op == "press"
				}
			case "screenshot":
				if shots[st.Arg] || !screenshotName.MatchString(st.Arg) {
					t.Fatalf("screenshot %q", st.Arg)
				}
				shots[st.Arg] = true
			case "click", "type", "sound":
			default:
				t.Fatalf("op %q", st.Op)
			}
		}
		if len(shots) == 0 {
			t.Fatal("no screenshot")
		}
	})
}

func TestKeyFor(t *testing.T) {
	tests := map[string]key{
		"Escape":  {Key: "Escape", Code: "Escape", KeyCode: 27},
		"Control": {Key: "Control", Code: "ControlLeft", KeyCode: 17},
		"a":       {Key: "a", Code: "KeyA", KeyCode: 65, Text: "a"},
		"A":       {Key: "A", Code: "KeyA", KeyCode: 65, Text: "A", Shift: true},
		"4":       {Key: "4", Code: "Digit4", KeyCode: 52, Text: "4"},
		" ":       {Key: " ", Code: "Space", KeyCode: 32, Text: " "},
		"é":       {Key: "é", Text: "é"},
	}
	for name, want := range tests {
		if got, ok := keyFor(name); !ok || got != want {
			t.Errorf("keyFor(%q) = %+v, %v; want %+v", name, got, ok, want)
		}
	}
	for _, bad := range []string{"", "ab", "\x7f", "\n", "\xff"} {
		if _, ok := keyFor(bad); ok {
			t.Errorf("keyFor(%q) succeeded", bad)
		}
	}
}

func solid(w, h int, c color.Color) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, c)
		}
	}
	return img
}

func TestCompare(t *testing.T) {
	a := solid(10, 10, color.RGBA{100, 100, 100, 255})
	b := solid(10, 10, color.RGBA{100, 100, 100, 255})
	if d := Compare(a, nil, b, 0); d.Differing != 0 || d.Fraction != 0 || d.Pixels != 100 {
		t.Errorf("same images: %+v", d)
	}
	b.Set(3, 4, color.RGBA{100, 102, 100, 255})
	b.Set(5, 5, color.RGBA{0, 0, 0, 255})
	if d := Compare(a, nil, b, 0); d.Differing != 2 || d.Fraction != 0.02 || d.Image.RGBAAt(5, 5) != (color.RGBA{R: 255, A: 255}) {
		t.Errorf("two pixels: %+v", d)
	}
	if d := Compare(a, nil, b, 2); d.Differing != 1 {
		t.Errorf("tolerance 2: %+v", d)
	}
	// A pixel that differs between two official screenshots is not compared.
	again := solid(10, 10, color.RGBA{100, 100, 100, 255})
	again.Set(5, 5, color.RGBA{1, 2, 3, 255})
	if d := Compare(a, again, b, 0); d.Differing != 1 || d.Unstable != 1 || d.Fraction != 1.0/99 || d.Image.RGBAAt(5, 5) != (color.RGBA{B: 255, A: 255}) {
		t.Errorf("one unstable pixel: %+v", d)
	}
	if d := Compare(a, nil, solid(10, 11, color.Black), 0); !d.SizeMismatch || d.Fraction != 1 {
		t.Errorf("sizes differ: %+v", d)
	}
}

func TestClassify(t *testing.T) {
	errs, warns := classify([]string{
		"   at: an orphan line",
		"WARNING: 2D MSAA is not yet supported for GLES3.",
		"   at: render_target_set_msaa (drivers/gles3/storage/texture_storage.cpp:3949)",
		"ERROR: Cannot get class 'Tree'.",
		"   at: instantiate (core/object/class_db.cpp:1)",
		"SCRIPT ERROR: Invalid call.",
	})
	wantErrs := []string{"   at: an orphan line", "ERROR: Cannot get class 'Tree'. at: instantiate (core/object/class_db.cpp:1)", "SCRIPT ERROR: Invalid call."}
	wantWarns := []string{"WARNING: 2D MSAA is not yet supported for GLES3. at: render_target_set_msaa (drivers/gles3/storage/texture_storage.cpp:3949)"}
	if !slices.Equal(errs, wantErrs) || !slices.Equal(warns, wantWarns) {
		t.Errorf("errors %q, warnings %q", errs, warns)
	}
}

func TestMostOf(t *testing.T) {
	got := mostOf([]string{"a", "b", "b"}, []string{"c", "b", "a", "a"})
	want := []string{"a", "b", "b", "c", "a"}
	if !slices.Equal(got, want) {
		t.Errorf("mostOf = %q, want %q", got, want)
	}
}

func TestNewMessages(t *testing.T) {
	got := newMessages([]string{"a", "b", "b"}, []string{"b", "c", "a", "c", "b", "b", "d"})
	want := []string{": b", " (2 times): c", ": d"}
	if !slices.Equal(got, want) {
		t.Errorf("newMessages = %q, want %q", got, want)
	}
}

func TestJudge(t *testing.T) {
	safe, smallest := template.Presets["safe"], template.Presets["smallest"]
	ok := Run{Errors: []string{"Failed to load resource favicon.ico"}, Screenshots: map[string]string{"start": "o.png"}}
	same := Shot{Name: "start", Official: "o.png", Slim: "s.png", Pixels: 100}
	text := Shot{Name: "start", Official: "o.png", Slim: "s.png", Pixels: 10000, Differing: 136, Fraction: 0.0136}
	tests := []struct {
		name     string
		preset   template.Preset
		slim     Run
		shots    []Shot
		accepted bool
		reason   string
	}{
		{"identical", safe, ok, []Shot{same}, true, ""},
		{"text differs, safe", safe, ok, []Shot{text}, false, "1.36 % of pixels differ from the baseline build; the safe preset allows 0 %"},
		{"text differs, smallest", smallest, ok, []Shot{text}, true, ""},
		{"too different for smallest", smallest, ok, []Shot{{Name: "start", Official: "o", Slim: "s", Pixels: 100, Differing: 3, Fraction: 0.03}}, false, "allows 2.00 %"},
		{"slim never starts", safe, Run{Failure: "no first frame after 1m0s"}, []Shot{{Name: "start", Official: "o"}}, false, "the slim build failed: no first frame"},
		{"new error", safe, Run{Errors: []string{"Failed to load resource favicon.ico", "ERROR: Cannot get class 'Tree'."}}, []Shot{same}, false, "error the baseline one did not: ERROR: Cannot get class 'Tree'."},
		{"missing shot", safe, ok, []Shot{{Name: "start", Official: "o"}}, false, "screenshot start: the slim build has none"},
		{"size differs", safe, ok, []Shot{{Name: "start", Official: "o", Slim: "s", SizeMismatch: true, Fraction: 1}}, false, "differ in size"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := Judge(tt.preset, "baseline", ok, tt.slim, tt.shots)
			if err != nil {
				t.Fatal(err)
			}
			if v.Accepted != tt.accepted || (tt.reason != "" && !strings.Contains(strings.Join(v.Reasons, "\n"), tt.reason)) {
				t.Errorf("verdict = %+v, want accepted %v with %q", v, tt.accepted, tt.reason)
			}
		})
	}
	v, _ := Judge(smallest, "baseline", ok, ok, []Shot{text})
	if len(v.Visible) != 1 || !strings.Contains(v.Visible[0], "fallback text server") {
		t.Errorf("visible changes = %q", v.Visible)
	}
	unstable := Shot{Name: "start", Official: "o", Slim: "s", Pixels: 100, Unstable: 51}
	// Whatever the slim build is compared with is what the messages name.
	for _, against := range []string{"baseline", "official"} {
		v, err := Judge(safe, against, ok, Run{Errors: []string{"boom"}}, []Shot{text})
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"the slim build logged an error the " + against + " one did not: boom",
			"screenshot start: 1.36 % of pixels differ from the " + against + " build; the safe preset allows 0 %",
		}
		if !slices.Equal(v.Reasons, want) {
			t.Errorf("reasons against %s = %q, want %q", against, v.Reasons, want)
		}
		if _, err := Judge(safe, against, ok, ok, []Shot{unstable}); err == nil ||
			!strings.Contains(err.Error(), "two loads of the "+against+" build") || !strings.Contains(err.Error(), "fixed seed") {
			t.Errorf("unstable screenshot against %s: %v", against, err)
		}
		if _, err := Judge(safe, against, Run{Failure: "boom"}, ok, nil); err == nil ||
			!strings.Contains(err.Error(), "the "+against+" build failed") {
			t.Errorf("a failing %s build: %v", against, err)
		}
	}
}

// TestPlayFakeGame loads a page that behaves like Godot's shell (it removes
// #status once "started", and draws every frame from the clock) in a real
// browser. Opt in with GDSLIM_E2E=1; CHROME names the browser.
func TestPlayFakeGame(t *testing.T) {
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
	page := func(color, kind string) string {
		dir := t.TempDir()
		// The page's color follows the game's clock and frame count, as a
		// game's animations do; x turns it blue. The 'stops' game stops
		// asking for frames once started.
		script := `let frames = 0, blue = false;
function frame(now) {
	frames++;
	document.getElementById('clock').style.background = 'hsl(' + Math.floor(performance.now() / 10 + Date.now() % 7 + frames) % 360 + ', 80%, 50%)';
	if (blue) document.body.style.background = 'blue';
	if ('` + kind + `' !== 'stops') requestAnimationFrame(frame);
}
setTimeout(() => { document.getElementById('status').remove(); requestAnimationFrame(frame); }, 200);
document.addEventListener('keydown', (e) => { if (e.key === 'x') blue = true; });
document.addEventListener('mousedown', (e) => { if (e.clientX > 100) console.error('ERROR: clicked'); });
console.error('WARNING: 2D MSAA is not yet supported for GLES3.');`
		switch kind {
		case "broken":
			script = `const n = document.getElementById('status-notice'); n.style.display = 'block'; n.innerText = 'WebGL not available';`
		case "hangs":
			// Stuck in a loop before its first frame, as a game stuck in
			// its main scene's _ready would be.
			script = `setTimeout(() => { for (;;) {} }, 200);`
		}
		html := `<!DOCTYPE html><html><body style="margin:0;background:` + color + `">` +
			`<div id="clock" style="width:50px;height:50px"></div>` +
			`<div id="status"><div id="status-notice" style="display:none"></div></div><script>` + script + `</script></body></html>`
		if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte(html), 0o644); err != nil {
			t.Fatal(err)
		}
		return dir
	}
	s, err := ParseScenario("wait 100\nscreenshot start\nkey x\nclick 200 10\nwait 100\nscreenshot after\n")
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Chrome: chrome, Width: 320, Height: 200, Timeout: 20 * time.Second, Log: os.Stderr}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	out := t.TempDir()
	r, err := Verify(ctx, o, Build{Name: "baseline", Dir: page("red", "")}, page("red", ""), out, s, template.Presets["safe"], 0)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Verdict.Accepted || len(r.Shots) != 2 || r.Shots[1].Pixels != 320*200 || r.Official.ReadyMs < 200 {
		t.Errorf("same page: %+v", r)
	}
	// wait 100 (6 frames), key (2), click (1), wait 100 (6): the clock-driven
	// square is the same in every load.
	for _, run := range []Run{r.Official, r.OfficialAgain, r.Slim} {
		if run.Frames != 15 {
			t.Errorf("frames = %d, want 15", run.Frames)
		}
	}
	for _, shot := range r.Shots {
		if shot.Unstable != 0 || shot.Differing != 0 {
			t.Errorf("screenshot %s: %+v", shot.Name, shot.Diff)
		}
	}
	if !slices.Contains(r.Official.Errors, "ERROR: clicked") || !slices.Contains(r.Official.Warnings, "WARNING: 2D MSAA is not yet supported for GLES3.") {
		t.Errorf("console: errors %q, warnings %q", r.Official.Errors, r.Official.Warnings)
	}

	if r.Official.CrossOriginIsolated || r.Slim.CrossOriginIsolated {
		t.Error("a page served without COOP and COEP is cross-origin isolated")
	}
	// A threaded export's builds are served cross-origin isolated.
	isolated := o
	isolated.CrossOriginIsolated = true
	r, err = Verify(ctx, isolated, Build{Name: "baseline", Dir: page("red", "")}, page("red", ""), out, s, template.Presets["safe"], 0)
	if err != nil || !r.Verdict.Accepted || !r.Official.CrossOriginIsolated || !r.OfficialAgain.CrossOriginIsolated || !r.Slim.CrossOriginIsolated {
		t.Errorf("isolated: %+v, %v", r, err)
	}

	r, err = Verify(ctx, o, Build{Name: "baseline", Dir: page("red", "")}, page("green", ""), out, s, template.Presets["safe"], 0)
	// All but the clock square, which follows the same clock in both.
	if err != nil || r.Verdict.Accepted || r.Shots[0].Differing != 320*200-50*50 || r.Shots[0].DiffPNG == "" {
		t.Errorf("different page: %+v, %v", r, err)
	}
	// Pressing x turned both pages blue.
	if r.Shots[1].Differing != 0 {
		t.Errorf("after key x: %+v", r.Shots[1].Diff)
	}

	r, err = Verify(ctx, o, Build{Name: "baseline", Dir: page("red", "")}, page("red", "broken"), out, s, template.Presets["safe"], 0)
	if err != nil || r.Verdict.Accepted || !strings.Contains(r.Slim.Failure, "WebGL not available") {
		t.Errorf("broken page: %+v, %v", r, err)
	}

	r, err = Verify(ctx, o, Build{Name: "baseline", Dir: page("red", "")}, page("red", "stops"), out, s, template.Presets["safe"], 0)
	if err != nil || r.Verdict.Accepted || !strings.Contains(r.Slim.Failure, "scenario line 1 (wait): the game ran 1 of 6 frames and stopped asking for more") {
		t.Errorf("page that stops drawing: %+v, %v", r, err)
	}

	// A slim build stuck before its first frame is refused once -timeout
	// passes, not blamed on gdslim when the whole run's time is up.
	defer func(g time.Duration) { answerGrace = g }(answerGrace)
	answerGrace = time.Second
	hung := o
	hung.Timeout = 3 * time.Second
	start := time.Now()
	r, err = Verify(ctx, hung, Build{Name: "baseline", Dir: page("red", "")}, page("red", "hangs"), out, s, template.Presets["safe"], 0)
	if err != nil || r.Verdict.Accepted || !strings.Contains(r.Slim.Failure, "did not answer") || time.Since(start) > time.Minute {
		t.Errorf("page stuck before its first frame: %+v, %v after %s", r, err, time.Since(start))
	}
}

// An exception's stack names places in the engine's binary and glue, which
// differ between any two builds, so it is no part of which error it is.
func TestJudgeExceptionStacks(t *testing.T) {
	const thrown = "OperationError: RTCDataChannel creation failed"
	baseline := thrown + "\n    at _godot_js_rtc_pc_datachannel_create (/index.js:1:200911)" +
		"\n    at wasm://wasm/06831a12:wasm-function[64646]:0x14613e2" +
		"\n    at Array.forEach (<anonymous>)"
	slim := thrown + "\n    at _godot_js_rtc_pc_datachannel_create (/index.js:1:199000)" +
		"\n    at wasm://wasm/036f50fe:wasm-function[16168]:0x7967e6"
	run := func(errors ...string) Run { return Run{Errors: errors} }
	tests := []struct {
		name      string
		reference Run
		slim      Run
		reason    string // empty when accepted
	}{
		{"same error, other build", run(baseline), run(slim), ""},
		{"logged once more", run(baseline), run(slim, slim), "did not: " + slim},
		{"another message, same stack", run(baseline), run(strings.Replace(baseline, "creation failed", "closed", 1)), "RTCDataChannel closed"},
		{"an indented line that is no frame", run("oops\n    at level 1"), run("oops\n    at level 2"), "at level 2"},
		{"a time that is no frame", run("oops\n    at 10:20:30 in level 1"), run("oops\n    at 10:20:30 in level 2"), "level 2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			v, err := Judge(template.Presets["safe"], "baseline", tt.reference, tt.slim, nil)
			if err != nil {
				t.Fatal(err)
			}
			if v.Accepted != (tt.reason == "") || !strings.Contains(strings.Join(v.Reasons, "\n"), tt.reason) {
				t.Errorf("verdict = %+v, want reason %q", v, tt.reason)
			}
		})
	}
	// The official build's two loads are one build, matched the same way.
	if got := mostOf([]string{baseline}, []string{slim}); len(got) != 1 {
		t.Errorf("mostOf = %q, want one error", got)
	}
}
