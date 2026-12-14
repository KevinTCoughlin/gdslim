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
	Preset   string  `json:"preset"`
	Verdict  Verdict `json:"verdict"`
	Official Run     `json:"official"`
	Slim     Run     `json:"slim"`
	Shots    []Shot  `json:"screenshots"`
}

// Verify plays the scenario against the official and the slim export,
// compares their screenshots, and judges the preset. Screenshots and diffs
// go to out.
func Verify(ctx context.Context, o Options, officialDir, slimDir, out string, s Scenario, p template.Preset, tolerance uint8) (Report, error) {
	r := Report{Preset: p.Name}
	var err error
	if r.Official, err = Play(ctx, o, officialDir, out, "official", s); err != nil {
		return r, fmt.Errorf("loading the official build: %w", err)
	}
	if r.Slim, err = Play(ctx, o, slimDir, out, "slim", s); err != nil {
		return r, fmt.Errorf("loading the slim build: %w", err)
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
			b, err := readPNG(shot.Slim)
			if err != nil {
				return r, err
			}
			shot.Diff = Compare(a, b, tolerance)
			if shot.Differing > 0 && shot.Image != nil {
				shot.DiffPNG = filepath.Join(out, "diff-"+st.Arg+".png")
				if err := writePNG(shot.DiffPNG, shot.Image); err != nil {
					return r, err
				}
			}
		}
		r.Shots = append(r.Shots, shot)
	}
	r.Verdict, err = Judge(p, r.Official, r.Slim, r.Shots)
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
