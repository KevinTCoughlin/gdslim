package verify

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Step is one action of a scenario.
type Step struct {
	Op   string // wait, click, key, press, release, type, sound or screenshot
	X, Y int    // click
	Ms   int    // wait
	Arg  string // key name, text to type or screenshot name
	Line int
}

// Scenario is what a player does once the game has started: the same steps
// run against the official and the slim build, and their screenshots are
// compared. Time in a scenario is the game's own: it starts at the game's
// first frame, and a wait runs a number of frames (60 a second) however
// long they take, so a loaded machine plays the same game.
type Scenario []Step

// DefaultScenario lets the game settle, then takes one screenshot.
const DefaultScenario = "wait 1500\nscreenshot start\n"

const scenarioHelp = `a scenario has one step per line ('#' starts a comment):
  wait <ms>            let the game run, up to 60000 ms of its own time
                       (60 frames a second, however long they take)
  click <x> <y>        left-click at a point of the page, in CSS pixels
  key <name>           press a key for one frame: Escape, Enter, Tab, Space,
                       Backspace, Delete, Arrow{Up,Down,Left,Right}, Home,
                       End, PageUp, PageDown, Control, Shift (the left
                       ones), or one character
  press <name>         hold a key down, until release <name>
  release <name>       let go of a held key
  type <text>          type each character of the rest of the line
  sound                check that the game played sound since the start or
                       the last sound step
  screenshot <name>    take a screenshot to compare; name is [A-Za-z0-9_-]+
Each click, key and typed character also runs one frame, so the game takes
it before the next step.`

var screenshotName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ParseScenario reads a scenario. It must take at least one screenshot.
func ParseScenario(text string) (Scenario, error) {
	var s Scenario
	shots := map[string]int{}
	held := map[string]bool{}
	n := 0
	for line := range strings.Lines(text) {
		n++
		if i := strings.IndexByte(line, '#'); i >= 0 && !strings.HasPrefix(strings.TrimSpace(line), "type ") {
			line = line[:i]
		}
		line = strings.TrimRight(line, "\r\n")
		op, rest, _ := strings.Cut(strings.TrimLeft(line, " \t"), " ")
		if op == "" {
			continue
		}
		fail := func(format string, args ...any) (Scenario, error) {
			return nil, fmt.Errorf("scenario line %d: %s\n%s", n, fmt.Sprintf(format, args...), scenarioHelp)
		}
		st := Step{Op: op, Line: n}
		fields := strings.Fields(rest)
		switch op {
		case "wait":
			ms, err := strconv.Atoi(strings.Join(fields, " "))
			if err != nil || ms < 0 || ms > 60000 {
				return fail("wait takes a number of milliseconds from 0 to 60000")
			}
			st.Ms = ms
		case "click":
			if len(fields) != 2 {
				return fail("click takes x and y")
			}
			x, errX := strconv.Atoi(fields[0])
			y, errY := strconv.Atoi(fields[1])
			if errX != nil || errY != nil || x < 0 || y < 0 || x > 16384 || y > 16384 {
				return fail("click takes x and y in pixels, from 0 to 16384")
			}
			st.X, st.Y = x, y
		case "key", "press", "release":
			if len(fields) != 1 {
				return fail("%s takes one key name", op)
			}
			if _, ok := keyFor(fields[0]); !ok {
				return fail("unknown key %q", fields[0])
			}
			switch {
			case op != "release" && held[fields[0]]:
				return fail("%s is held: release it first", fields[0])
			case op == "release" && !held[fields[0]]:
				return fail("%s is not held: press it first", fields[0])
			case op != "key":
				held[fields[0]] = op == "press"
			}
			st.Arg = fields[0]
		case "sound":
			if len(fields) != 0 {
				return fail("sound takes nothing")
			}
		case "type":
			if rest == "" || !utf8.ValidString(rest) {
				return fail("type takes the text to type")
			}
			st.Arg = rest
		case "screenshot":
			if len(fields) != 1 || !screenshotName.MatchString(fields[0]) {
				return fail("screenshot takes one name of letters, digits, '-' and '_'")
			}
			if prev, ok := shots[fields[0]]; ok {
				return fail("screenshot %q was already taken on line %d", fields[0], prev)
			}
			shots[fields[0]] = n
			st.Arg = fields[0]
		default:
			return fail("unknown step %q", op)
		}
		s = append(s, st)
	}
	if len(shots) == 0 {
		return nil, fmt.Errorf("the scenario takes no screenshot, so there is nothing to compare\n%s", scenarioHelp)
	}
	return s, nil
}

// key is how the DevTools protocol presses a key.
type key struct {
	Key, Code, Text string
	KeyCode         int
	Shift           bool
}

var namedKeys = map[string]key{
	"Escape": {Key: "Escape", Code: "Escape", KeyCode: 27}, "Enter": {Key: "Enter", Code: "Enter", KeyCode: 13, Text: "\r"},
	"Tab": {Key: "Tab", Code: "Tab", KeyCode: 9}, "Space": {Key: " ", Code: "Space", KeyCode: 32, Text: " "},
	"Backspace": {Key: "Backspace", Code: "Backspace", KeyCode: 8}, "Delete": {Key: "Delete", Code: "Delete", KeyCode: 46},
	"ArrowUp": {Key: "ArrowUp", Code: "ArrowUp", KeyCode: 38}, "ArrowDown": {Key: "ArrowDown", Code: "ArrowDown", KeyCode: 40},
	"ArrowLeft": {Key: "ArrowLeft", Code: "ArrowLeft", KeyCode: 37}, "ArrowRight": {Key: "ArrowRight", Code: "ArrowRight", KeyCode: 39},
	"Home": {Key: "Home", Code: "Home", KeyCode: 36}, "End": {Key: "End", Code: "End", KeyCode: 35},
	"PageUp": {Key: "PageUp", Code: "PageUp", KeyCode: 33}, "PageDown": {Key: "PageDown", Code: "PageDown", KeyCode: 34},
	// Games bind actions such as shoot or run to a modifier key alone.
	"Control": {Key: "Control", Code: "ControlLeft", KeyCode: 17}, "Shift": {Key: "Shift", Code: "ShiftLeft", KeyCode: 16},
}

// keyFor returns the key for a name from namedKeys or a single character.
func keyFor(name string) (key, bool) {
	if k, ok := namedKeys[name]; ok {
		return k, true
	}
	r, size := utf8.DecodeRuneInString(name)
	if size != len(name) || r == utf8.RuneError || r < ' ' || r == 0x7f {
		return key{}, false
	}
	return charKey(r), true
}

// charKey is the key that types r on a US keyboard, where there is one.
func charKey(r rune) key {
	k := key{Key: string(r), Text: string(r)}
	switch {
	case r >= 'a' && r <= 'z':
		k.Code, k.KeyCode = "Key"+strings.ToUpper(string(r)), int(r-'a'+'A')
	case r >= 'A' && r <= 'Z':
		k.Code, k.KeyCode, k.Shift = "Key"+string(r), int(r), true
	case r >= '0' && r <= '9':
		k.Code, k.KeyCode = "Digit"+string(r), int(r)
	case r == ' ':
		return namedKeys["Space"]
	}
	return k
}
