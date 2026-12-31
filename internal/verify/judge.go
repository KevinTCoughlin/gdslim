package verify

import (
	"fmt"
	"image"
	"image/color"
	"regexp"
	"slices"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/template"
)

// Diff compares two screenshots of the same moment.
type Diff struct {
	Pixels int `json:"pixels"`
	// Unstable pixels differ between two loads of the official build, such
	// as a blinking caret; they are not compared. Two loads only catch
	// some of what is random: a scenario should seed the game first.
	Unstable  int `json:"unstable"`
	Differing int `json:"differing"`
	// Fraction is Differing over the stable pixels; 1 when the sizes differ.
	Fraction float64 `json:"fraction"`
	// SizeMismatch is set when the screenshots are not the same size.
	SizeMismatch bool `json:"size_mismatch,omitempty"`
	// Image shows the official screenshot faded, differing pixels red and
	// unstable ones blue.
	Image *image.RGBA `json:"-"`
}

// Compare counts the pixels of slim whose color differs from official's by
// more than tolerance in any channel (8 bits each). Pixels where again, a
// second screenshot of the official build, differs from official are
// unstable and left out; again may be nil.
func Compare(official, again, slim image.Image, tolerance uint8) Diff {
	ob, sb := official.Bounds(), slim.Bounds()
	if ob.Dx() != sb.Dx() || ob.Dy() != sb.Dy() {
		return Diff{Pixels: ob.Dx() * ob.Dy(), Differing: ob.Dx() * ob.Dy(), Fraction: 1, SizeMismatch: true}
	}
	if again != nil && (again.Bounds().Dx() != ob.Dx() || again.Bounds().Dy() != ob.Dy()) {
		again = nil
	}
	d := Diff{Pixels: ob.Dx() * ob.Dy(), Image: image.NewRGBA(image.Rect(0, 0, ob.Dx(), ob.Dy()))}
	at := func(img image.Image, x, y int) color.NRGBA {
		b := img.Bounds()
		return color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
	}
	for y := 0; y < ob.Dy(); y++ {
		for x := 0; x < ob.Dx(); x++ {
			a := at(official, x, y)
			switch {
			case again != nil && differs(a, at(again, x, y), tolerance):
				d.Unstable++
				d.Image.SetRGBA(x, y, color.RGBA{B: 255, A: 255})
			case differs(a, at(slim, x, y), tolerance):
				d.Differing++
				d.Image.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
			default:
				g := uint8((uint(a.R) + uint(a.G) + uint(a.B)) / 3 / 4)
				d.Image.SetRGBA(x, y, color.RGBA{R: 192 + g, G: 192 + g, B: 192 + g, A: 255})
			}
		}
	}
	if stable := d.Pixels - d.Unstable; stable > 0 {
		d.Fraction = float64(d.Differing) / float64(stable)
	}
	return d
}

func differs(a, b color.NRGBA, tolerance uint8) bool {
	return channelDiff(a.R, b.R) > tolerance || channelDiff(a.G, b.G) > tolerance ||
		channelDiff(a.B, b.B) > tolerance || channelDiff(a.A, b.A) > tolerance
}

func channelDiff(a, b uint8) uint8 {
	if a > b {
		return a - b
	}
	return b - a
}

// Run is what happened when one build was loaded and played.
type Run struct {
	// ReadyMs is the time from navigation until the game's first frame,
	// served locally with no throttling (see FirstFrame for that).
	ReadyMs int64 `json:"ready_ms"`
	// Frames is how many frames the game ran after its first, all at the
	// game's own 60 a second.
	Frames int `json:"frames"`
	// Errors and Warnings are what the page logged, Godot's warnings
	// (with their "at:" lines) apart from everything else.
	Errors   []string `json:"errors"`
	Warnings []string `json:"warnings"`
	// CrossOriginIsolated is the page's self.crossOriginIsolated once the
	// game started (or failed to), which a threaded build needs.
	CrossOriginIsolated bool `json:"cross_origin_isolated"`
	// Failure says why the run stopped early, if it did.
	Failure string `json:"failure,omitempty"`
	// Screenshots are the files taken, by name.
	Screenshots map[string]string `json:"screenshots"`
}

// Shot compares one screenshot of both builds.
type Shot struct {
	Name     string `json:"name"`
	Official string `json:"official"`
	Slim     string `json:"slim"`
	DiffPNG  string `json:"diff,omitempty"`
	Diff
}

// Verdict is whether a preset is accepted, and why not.
type Verdict struct {
	Accepted bool `json:"accepted"`
	// Reasons are why it was refused.
	Reasons []string `json:"reasons,omitempty"`
	// Visible are the differences a player could see that the preset allows.
	Visible []string `json:"visible_changes,omitempty"`
}

// Judge decides whether the slim build may ship, given how it compares with
// reference, the build called against in the reasons. It is an error, not a
// refusal, when the reference build itself did not load or play: then the
// scenario, not the preset, is wrong.
func Judge(p template.Preset, against string, reference, slim Run, shots []Shot) (Verdict, error) {
	if reference.Failure != "" {
		return Verdict{}, fmt.Errorf("the %s build failed, so the scenario cannot judge the slim one: %s", against, reference.Failure)
	}
	for _, s := range shots {
		if s.Pixels > 0 && s.Unstable*2 > s.Pixels {
			return Verdict{}, fmt.Errorf("screenshot %s: %s of pixels change between two loads of the %s build, too many to compare: make the scenario deterministic, such as with a fixed seed",
				s.Name, percent(float64(s.Unstable)/float64(s.Pixels)), against)
		}
	}
	var v Verdict
	if slim.Failure != "" {
		v.Reasons = append(v.Reasons, "the slim build failed: "+slim.Failure)
	}
	for _, e := range newMessages(reference.Errors, slim.Errors) {
		v.Reasons = append(v.Reasons, "the slim build logged an error the "+against+" one did not"+e)
	}
	for _, s := range shots {
		switch {
		case s.Slim == "" && slim.Failure == "":
			v.Reasons = append(v.Reasons, fmt.Sprintf("screenshot %s: the slim build has none", s.Name))
		case s.Slim == "":
		case s.SizeMismatch:
			v.Reasons = append(v.Reasons, fmt.Sprintf("screenshot %s: the builds' screenshots differ in size", s.Name))
		case s.Fraction > p.MaxDiff:
			v.Reasons = append(v.Reasons, fmt.Sprintf("screenshot %s: %s of pixels differ from the %s build; the %s preset allows %s",
				s.Name, percent(s.Fraction), against, p.Name, percent(p.MaxDiff)))
		case s.Differing > 0:
			v.Visible = append(v.Visible, fmt.Sprintf("screenshot %s: %s of pixels differ (%s)", s.Name, percent(s.Fraction), strings.Join(p.Changes, "; ")))
		}
	}
	v.Accepted = len(v.Reasons) == 0
	return v, nil
}

func percent(f float64) string {
	if f == 0 {
		return "0 %"
	}
	return fmt.Sprintf("%.2f %%", f*100)
}

// stackFrame is a line of a browser exception's stack, as Chrome writes it:
// it ends in a place in a script or in wasm, or names a built-in's.
var stackFrame = regexp.MustCompile(`(?m)\n    at [^\n]*(:\d+:\d+|:wasm-function\[\d+\]:0x[0-9a-f]+|<anonymous>|native)\)?$`)

// identity is what makes two logged messages the same one. A stack names
// places in the engine's wasm and JavaScript, which differ between any two
// builds, so it is left out.
func identity(message string) string {
	return stackFrame.ReplaceAllString(message, "")
}

// mostOf returns each message as many times as a or b has it, whichever
// is more: the errors either load of the official build can log.
func mostOf(a, b []string) []string {
	count := map[string]int{}
	for _, m := range a {
		count[identity(m)]++
	}
	out := slices.Clone(a)
	for _, m := range b {
		if id := identity(m); count[id] > 0 {
			count[id]--
			continue
		}
		out = append(out, m)
	}
	return out
}

// newMessages returns the messages slim logged more often than official,
// each once, as slim first logged it: ": message", or " (n times): message".
func newMessages(official, slim []string) []string {
	extra := map[string]int{}
	var order []string
	for _, m := range slim {
		id := identity(m)
		if extra[id] == 0 {
			order = append(order, m)
		}
		extra[id]++
	}
	for _, m := range official {
		extra[identity(m)]--
	}
	var out []string
	for _, m := range order {
		switch n := extra[identity(m)]; {
		case n == 1:
			out = append(out, ": "+m)
		case n > 1:
			out = append(out, fmt.Sprintf(" (%d times): %s", n, m))
		}
	}
	return out
}

// classify splits the page's console errors into errors and Godot's
// warnings. Godot logs each as two console errors, "ERROR: ..." or
// "WARNING: ..." and then "   at: function (file:line)"; the "at:" line is
// joined to the message before it.
func classify(lines []string) (errors, warnings []string) {
	warning := false
	for _, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "at:") {
			last := &errors
			if warning {
				last = &warnings
			}
			if n := len(*last); n > 0 {
				(*last)[n-1] += " " + strings.TrimSpace(l)
				continue
			}
		}
		warning = strings.HasPrefix(l, "WARNING:")
		if warning {
			warnings = append(warnings, l)
		} else {
			errors = append(errors, l)
		}
	}
	return errors, warnings
}
