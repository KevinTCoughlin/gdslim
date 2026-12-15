package verify

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakePage stands in for a page's DevTools session. It logs what a step
// sends, and answers Runtime.evaluate as clock.js would: advance runs the
// frames it is asked for unless frames says otherwise.
type fakePage struct {
	mu    sync.Mutex
	calls []string
	// frames returns what advance(n) answers: frames run, whether all n
	// ran, and how many callbacks wait. Nil runs all n.
	frames func(n int) (ran int, done bool, waiting int)
	// ready answers readyCheck, one value per poll; the last repeats.
	ready []string
	// sound answers sound().
	sound string
	// exception makes every evaluate throw.
	exception string
	// stuck makes advance never answer; stuckReady, readyCheck.
	stuck, stuckReady bool
}

var advanceCall = regexp.MustCompile(`^window\.__gdslim\.advance\((\d+), (\d+)\)$`)

func (f *fakePage) send(ctx context.Context, method string, params, result any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	var p map[string]any
	if err := json.Unmarshal(data, &p); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var value string
	switch method {
	case "Input.dispatchMouseEvent":
		f.calls = append(f.calls, fmt.Sprintf("mouse %s %v,%v", p["type"], p["x"], p["y"]))
		return nil
	case "Input.dispatchKeyEvent":
		f.calls = append(f.calls, fmt.Sprintf("%s %s", p["type"], p["key"]))
		return nil
	case "Runtime.evaluate":
		expr := p["expression"].(string)
		if f.exception != "" {
			return json.Unmarshal([]byte(`{"result":{},"exceptionDetails":{"text":"Uncaught","exception":{"description":"`+f.exception+`"}}}`), result)
		}
		switch {
		case expr == readyCheck:
			f.calls = append(f.calls, "ready?")
			if f.stuckReady {
				f.mu.Unlock()
				<-ctx.Done()
				f.mu.Lock()
				return ctx.Err()
			}
			v := f.ready[0]
			if len(f.ready) > 1 {
				f.ready = f.ready[1:]
			}
			value = strconv.Quote(v)
		case advanceCall.MatchString(expr):
			m := advanceCall.FindStringSubmatch(expr)
			n, _ := strconv.Atoi(m[1])
			f.calls = append(f.calls, "advance "+m[1]+" within "+m[2]+" ms")
			if f.stuck {
				f.mu.Unlock()
				<-ctx.Done()
				f.mu.Lock()
				return ctx.Err()
			}
			ran, done, waiting := n, true, 1
			if f.frames != nil {
				ran, done, waiting = f.frames(n)
			}
			value = fmt.Sprintf(`{"ran":%d,"done":%v,"waiting":%d}`, ran, done, waiting)
		case expr == "window.__gdslim.sound()":
			f.calls = append(f.calls, "sound?")
			value = f.sound
		default:
			return fmt.Errorf("unexpected expression %q", expr)
		}
	default:
		f.calls = append(f.calls, method)
		return nil
	}
	return json.Unmarshal([]byte(`{"result":{"type":"object","value":`+value+`}}`), result)
}

func (f *fakePage) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func TestFramesFor(t *testing.T) {
	for ms, want := range map[int]int{0: 0, 1: 1, 16: 1, 17: 2, 300: 18, 800: 48, 1000: 60, 1500: 90, 60000: 3600} {
		if got := framesFor(ms); got != want {
			t.Errorf("framesFor(%d) = %d, want %d", ms, got, want)
		}
	}
}

// TestSteps checks what each step sends: waits run the game's frames,
// and every input runs one more frame so the game takes it before the next
// step.
func TestSteps(t *testing.T) {
	tests := []struct {
		scenario string
		want     []string
	}{
		{"wait 800", []string{"advance 48 within 120000 ms"}},
		{"wait 0", nil},
		{"click 420 174", []string{"mouse mouseMoved 420,174", "mouse mousePressed 420,174", "mouse mouseReleased 420,174", "advance 1 within 120000 ms"}},
		{"key Escape", []string{"keyDown Escape", "advance 1 within 120000 ms", "keyUp Escape", "advance 1 within 120000 ms"}},
		{"press ArrowRight\nwait 50\nrelease ArrowRight", []string{"keyDown ArrowRight", "advance 1 within 120000 ms", "advance 3 within 120000 ms", "keyUp ArrowRight", "advance 1 within 120000 ms"}},
		{"type 42", []string{"keyDown 4", "keyUp 4", "advance 1 within 120000 ms", "keyDown 2", "keyUp 2", "advance 1 within 120000 ms"}},
		{"sound", []string{"sound?"}},
	}
	for _, tt := range tests {
		s, err := ParseScenario(tt.scenario + "\nscreenshot x\n")
		if err != nil {
			t.Fatal(err)
		}
		f := &fakePage{sound: `{"peak":0.5,"contexts":["running"]}`}
		p := page{s: f, timeout: 2 * time.Minute}
		for _, st := range s[:len(s)-1] {
			if err := p.step(context.Background(), st, t.TempDir(), "slim", map[string]string{}); err != nil {
				t.Fatalf("%q: %v", tt.scenario, err)
			}
		}
		if got := f.log(); !slices.Equal(got, tt.want) {
			t.Errorf("%q sent\n%q\nwant\n%q", tt.scenario, got, tt.want)
		}
	}
}

func TestAdvanceFails(t *testing.T) {
	defer func(g time.Duration) { answerGrace = g }(answerGrace)
	answerGrace = 10 * time.Millisecond
	tests := []struct {
		name string
		page *fakePage
		want string
	}{
		{"slow", &fakePage{frames: func(int) (int, bool, int) { return 3, false, 1 }}, "the game ran 3 of 48 frames in 50ms"},
		{"stopped", &fakePage{frames: func(int) (int, bool, int) { return 7, false, 0 }}, "the game ran 7 of 48 frames and stopped asking for more"},
		{"exception", &fakePage{exception: "TypeError: window.__gdslim is undefined"}, "window.__gdslim is undefined"},
		{"stuck", &fakePage{stuck: true}, "the page did not answer for 60ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := page{s: tt.page, timeout: 50 * time.Millisecond}
			err := p.step(context.Background(), Step{Op: "wait", Ms: 800}, t.TempDir(), "slim", nil)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("wait 800: %v, want %q", err, tt.want)
			}
		})
	}
	// A cancelled run is not blamed on the game.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := page{s: &fakePage{stuck: true}, timeout: 50 * time.Millisecond}
	if err := p.advance(ctx, 1); err == nil || strings.Contains(err.Error(), "did not answer") {
		t.Errorf("cancelled: %v", err)
	}
}

func TestSound(t *testing.T) {
	tests := []struct {
		answer, want string
	}{
		{`{"peak":0.25,"contexts":["running"]}`, ""},
		{`{"peak":0.001,"contexts":["running"]}`, ""},
		{`{"peak":0.0002,"contexts":["running"]}`, "no sound: the loudest sample was 0.0002 (audio context running)"},
		{`{"peak":0,"contexts":["suspended","running"]}`, "(audio context suspended, running)"},
		{`{"peak":0,"contexts":[]}`, "the game played nothing through an audio context"},
	}
	for _, tt := range tests {
		p := page{s: &fakePage{sound: tt.answer}, timeout: time.Second}
		err := p.sound(context.Background())
		if (tt.want == "") != (err == nil) || (err != nil && !strings.Contains(err.Error(), tt.want)) {
			t.Errorf("sound %s: %v, want %q", tt.answer, err, tt.want)
		}
	}
}

func TestWaitReady(t *testing.T) {
	tests := []struct {
		name  string
		ready []string
		want  string
	}{
		{"loads", []string{"noclock", "", "", "ready"}, ""},
		{"notice", []string{"", "notice: WebGL not available"}, "the engine did not start: WebGL not available"},
		{"never", []string{""}, "no first frame after 300ms"},
		{"no clock", []string{"noclock"}, "gdslim's clock was not in the page after 300ms"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := &fakePage{ready: tt.ready}
			p := page{s: f, timeout: time.Second}
			if got := p.waitReady(context.Background(), 300*time.Millisecond); got != tt.want {
				t.Errorf("waitReady = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestWaitReadyStuck: a page stuck in a loop before its first frame never
// answers; that fails the build after the timeout, rather than waiting for
// the whole run's context.
func TestWaitReadyStuck(t *testing.T) {
	defer func(g time.Duration) { answerGrace = g }(answerGrace)
	answerGrace = 10 * time.Millisecond
	p := page{s: &fakePage{stuckReady: true}, timeout: time.Second}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	got := p.waitReady(ctx, 50*time.Millisecond)
	if want := "the page did not answer for 60ms before its first frame"; !strings.Contains(got, want) || ctx.Err() != nil {
		t.Errorf("waitReady = %q (ctx %v), want %q", got, ctx.Err(), want)
	}
}
