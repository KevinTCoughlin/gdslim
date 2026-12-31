package verify

import (
	"context"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"

	"github.com/kevintcoughlin/gdslim/internal/template"
)

// Report is what gdslim verify writes.
type Report struct {
	Preset  string  `json:"preset"`
	Verdict Verdict `json:"verdict"`
	// Official is played twice: pixels and errors that differ between its
	// two runs are not held against the slim build.
	Official      Run    `json:"official"`
	OfficialAgain Run    `json:"official_again"`
	Slim          Run    `json:"slim"`
	Shots         []Shot `json:"screenshots"`
	// FirstFrame times each build's first frame over a throttled
	// connection, in loads of their own (see MeasureFirstFrame).
	FirstFrame *FirstFrame `json:"first_frame,omitempty"`
}

// Verify plays the scenario against the reference export twice and the
// slim export once, compares their screenshots, and judges the preset.
// Screenshots and diffs go to out. The reference's runs are reported and
// filed as "official" whichever export it is; its name is for the messages.
func Verify(ctx context.Context, o Options, reference Build, slimDir, out string, s Scenario, p template.Preset, tolerance uint8) (Report, error) {
	r := Report{Preset: p.Name}
	for _, play := range []struct {
		dir, label, name string
		into             *Run
	}{
		{reference.Dir, "official", reference.Name, &r.Official},
		{reference.Dir, "official-again", reference.Name, &r.OfficialAgain},
		{slimDir, "slim", "slim", &r.Slim},
	} {
		var err error
		if *play.into, err = Play(ctx, o, play.dir, out, play.label, s); err != nil {
			return r, fmt.Errorf("loading the %s build: %w", play.name, err)
		}
	}
	for _, st := range s {
		if st.Op != "screenshot" {
			continue
		}
		shot := Shot{Name: st.Arg, Official: r.Official.Screenshots[st.Arg], Slim: r.Slim.Screenshots[st.Arg]}
		if shot.Official != "" && shot.Slim != "" {
			a, err := readPNG(shot.Official)
			if err != nil {
				return r, err
			}
			var again image.Image
			if path := r.OfficialAgain.Screenshots[st.Arg]; path != "" {
				if again, err = readPNG(path); err != nil {
					return r, err
				}
			}
			b, err := readPNG(shot.Slim)
			if err != nil {
				return r, err
			}
			shot.Diff = Compare(a, again, b, tolerance)
			if shot.Differing+shot.Unstable > 0 && shot.Image != nil {
				shot.DiffPNG = filepath.Join(out, "diff-"+st.Arg+".png")
				if err := writePNG(shot.DiffPNG, shot.Image); err != nil {
					return r, err
				}
			}
		}
		r.Shots = append(r.Shots, shot)
	}
	expected := r.Official
	expected.Errors = mostOf(r.Official.Errors, r.OfficialAgain.Errors)
	if expected.Failure == "" && r.OfficialAgain.Failure != "" {
		expected.Failure = "on the second load: " + r.OfficialAgain.Failure
	}
	var err error
	r.Verdict, err = Judge(p, reference.Name, expected, r.Slim, r.Shots)
	return r, err
}

func readPNG(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	img, err := png.Decode(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return img, nil
}

func writePNG(path string, img image.Image) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	if err := png.Encode(f, img); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}
