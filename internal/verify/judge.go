package verify

import (
	"fmt"
	"image"
	"image/color"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/template"
)

// Diff compares two screenshots of the same moment.
type Diff struct {
	Pixels    int `json:"pixels"`
	Differing int `json:"differing"`
	// Fraction is Differing / Pixels; 1 when the sizes differ.
	Fraction float64 `json:"fraction"`
	// SizeMismatch is set when the screenshots are not the same size.
	SizeMismatch bool `json:"size_mismatch,omitempty"`
	// Image shows the official screenshot faded, with differing pixels red.
	Image *image.RGBA `json:"-"`
}

// Compare counts the pixels whose color differs by more than tolerance in
// any channel (8 bits each).
func Compare(official, slim image.Image, tolerance uint8) Diff {
	ob, sb := official.Bounds(), slim.Bounds()
	if ob.Dx() != sb.Dx() || ob.Dy() != sb.Dy() {
		return Diff{Pixels: ob.Dx() * ob.Dy(), Differing: ob.Dx() * ob.Dy(), Fraction: 1, SizeMismatch: true}
	}
	d := Diff{Pixels: ob.Dx() * ob.Dy(), Image: image.NewRGBA(image.Rect(0, 0, ob.Dx(), ob.Dy()))}
	for y := 0; y < ob.Dy(); y++ {
		for x := 0; x < ob.Dx(); x++ {
			a := color.NRGBAModel.Convert(official.At(ob.Min.X+x, ob.Min.Y+y)).(color.NRGBA)
			b := color.NRGBAModel.Convert(slim.At(sb.Min.X+x, sb.Min.Y+y)).(color.NRGBA)
			if channelDiff(a.R, b.R) > tolerance || channelDiff(a.G, b.G) > tolerance ||
				channelDiff(a.B, b.B) > tolerance || channelDiff(a.A, b.A) > tolerance {
				d.Differing++
				d.Image.SetRGBA(x, y, color.RGBA{R: 255, A: 255})
				continue
			}
			g := uint8((uint(a.R) + uint(a.G) + uint(a.B)) / 3 / 4)
			d.Image.SetRGBA(x, y, color.RGBA{R: 192 + g, G: 192 + g, B: 192 + g, A: 255})
		}
	}
	if d.Pixels > 0 {
		d.Fraction = float64(d.Differing) / float64(d.Pixels)
	}
	return d
}

func channelDiff(a, b uint8) uint8 {
	if a > b {
		return a - b
	}
	return b - a
}

// Run is what happened when one build was loaded and played.
type Run struct {
	// ReadyMs is the time from navigation until the game's first frame.
	ReadyMs int64 `json:"ready_ms"`
	// Errors and Warnings are what the page logged, Godot's warnings
	// (with their "at:" lines) apart from everything else.
	Errors   []string `json:"errors"`
	Warnings []string `json:"warnings"`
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

// Judge decides whether the slim build may ship in place of the official
// one. It is an error, not a refusal, when the official build itself did not
// load or play: then the scenario, not the preset, is wrong.
func Judge(p template.Preset, official, slim Run, shots []Shot) (Verdict, error) {
	if official.Failure != "" {
		return Verdict{}, fmt.Errorf("the official build failed, so the scenario cannot judge the slim one: %s", official.Failure)
	}
	var v Verdict
	if slim.Failure != "" {
		v.Reasons = append(v.Reasons, "the slim build failed: "+slim.Failure)
	}
	for _, e := range newMessages(official.Errors, slim.Errors) {
		v.Reasons = append(v.Reasons, "the slim build logged an error the official one did not"+e)
	}
	for _, s := range shots {
		switch {
		case s.Slim == "" && slim.Failure == "":
			v.Reasons = append(v.Reasons, fmt.Sprintf("screenshot %s: the slim build has none", s.Name))
		case s.Slim == "":
		case s.SizeMismatch:
			v.Reasons = append(v.Reasons, fmt.Sprintf("screenshot %s: the builds' screenshots differ in size", s.Name))
		case s.Fraction > p.MaxDiff:
			v.Reasons = append(v.Reasons, fmt.Sprintf("screenshot %s: %s of pixels differ from the official build; the %s preset allows %s",
				s.Name, percent(s.Fraction), p.Name, percent(p.MaxDiff)))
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

// newMessages returns the messages slim logged more often than official,
// each once: ": message", or " (n times): message".
func newMessages(official, slim []string) []string {
	extra := map[string]int{}
	var order []string
	for _, m := range slim {
		if extra[m] == 0 {
			order = append(order, m)
		}
		extra[m]++
	}
	for _, m := range official {
		extra[m]--
	}
	var out []string
	for _, m := range order {
		switch n := extra[m]; {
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
