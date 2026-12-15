package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/template"
	"github.com/kevintcoughlin/gdslim/internal/verify"
)

const verifyUsage = `usage: gdslim verify [flags] <build-folder>

Loads the slim export that gdslim build wrote and the export to compare it
with in headless Chrome, plays the same scenario against both, and compares
their screenshots. By default that is the baseline export, whose template
gdslim built with the same source tree, Emscripten and flags as the slim
one but no profile, so only what the profile changes can differ: a
difference is the preset's doing, not the compiler's. -against official
compares with the official template's export instead, what you ship today,
so differences from the toolchain count too. The build compared with is
played twice: pixels that differ between its two runs, such as a blinking
caret, are not compared. Two runs don't catch everything random, so seed the
game first. The preset is refused if the slim build does not start, fails a
step, logs an error the other one does not, or looks different by more than
the preset allows (safe: not one pixel). Writes verify.json and the
screenshots in the folder's verify/ and prints the report. In both, and in
the verdict's reasons, "official" is the build compared with; verify.json's
"against" says which it was.

Exit status: 0 accepted, 3 refused, 1 when verification itself failed
(including when the official build fails the scenario), 2 for bad usage.

The game runs on gdslim's clock: it starts paused after its first frame
and runs only the frames a step lets it, each 1/60 s of game time however
long it takes, so a loaded machine plays the same game. A step fails if
the game does not run its frames within -timeout.

Without -scenario, gdslim lets the game run 1.5 s and compares one
screenshot. A scenario file has one step per line:

  wait 800             # run 800 ms of game time (48 frames)
  click 420 174        # x y in CSS pixels, then one frame
  key Escape           # a key name or one character, down for one frame
  press ArrowRight     # hold a key down...
  release ArrowRight   # ...and let go, each then one frame
  type 42              # every character of the rest of the line
  sound                # sound reached the speakers since the last check
  screenshot seed42    # a screenshot to compare

Flags:
`

// exitRefused is gdslim verify's exit status for a refused preset.
const exitRefused = 3

// verifyFile is where gdslim verify writes its report in the build folder.
const verifyFile = "verify.json"

func runVerify(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet("verify", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprint(stderr, verifyUsage)
		flags.PrintDefaults()
	}
	scenarioFile := flags.String("scenario", "", "the scenario file to play (default: one screenshot after 1.5 s)")
	presetName := flags.String("preset", "", "judge as this preset (default: the one gdslim build used)")
	chrome := flags.String("chrome", os.Getenv("CHROME"), "Chrome or Chromium (env CHROME; default: the first found on PATH)")
	size := flags.String("size", "960x640", "the page size in CSS pixels")
	timeout := flags.Duration("timeout", 2*time.Minute, "the longest wait for each build's first frame, and for each step's frames")
	tolerance := flags.Uint("tolerance", 0, "how much a pixel's color channel may differ (0-255) and still count as the same")
	against := flags.String("against", againstBaseline, "the export to compare the slim one with: baseline (the same toolchain, no profile)\nor official (the official template)")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	if flags.NArg() != 1 {
		flags.Usage()
		return 2
	}
	o := verify.Options{Chrome: *chrome, Timeout: *timeout, Log: io.Discard}
	if _, err := fmt.Sscanf(*size, "%dx%d", &o.Width, &o.Height); err != nil || o.Width <= 0 || o.Height <= 0 ||
		*size != fmt.Sprintf("%dx%d", o.Width, o.Height) {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: -size %q: want WIDTHxHEIGHT, such as 960x640\n", *size)
		return 2
	}
	if *tolerance > 255 {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: -tolerance %d: want 0 to 255\n", *tolerance)
		return 2
	}
	text := verify.DefaultScenario
	if *scenarioFile != "" {
		data, err := os.ReadFile(*scenarioFile)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "gdslim verify: %v\n", err)
			return 2
		}
		text = string(data)
	}
	scenario, err := verify.ParseScenario(text)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: %s: %v\n", *scenarioFile, err)
		return 2
	}

	dir := flags.Arg(0)
	// An earlier verdict must not outlive a run that fails.
	if err := os.Remove(filepath.Join(dir, verifyFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: %v\n", err)
		return 1
	}
	var b buildReport
	data, err := os.ReadFile(filepath.Join(dir, buildFile))
	if err == nil {
		err = json.Unmarshal(data, &b)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: %v: run gdslim build first\n", err)
		return 1
	}
	if *presetName == "" {
		*presetName = b.Preset
	}
	reference, err := b.reference(*against)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: %v\n", err)
		return 2
	}
	preset, ok := template.Presets[*presetName]
	if !ok {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: preset %q: want one of %s\n", *presetName, strings.Join(template.PresetNames(), ", "))
		return 2
	}
	if o.Chrome == "" {
		if o.Chrome, err = verify.FindChrome(); err != nil {
			_, _ = fmt.Fprintf(stderr, "gdslim verify: %v\n", err)
			return 1
		}
	}

	// Two loads, each bounded by -timeout, plus the scenario twice.
	ctx, cancel := context.WithTimeout(context.Background(), 2*(*timeout)+10*time.Minute)
	defer cancel()
	out := filepath.Join(dir, "verify")
	if err := os.RemoveAll(out); err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: %v\n", err)
		return 1
	}
	var report verifyReport
	report.Against, report.AgainstDir = *against, reference
	_, _ = fmt.Fprintf(stderr, "Comparing the slim build with the %s build, %s\n", *against, reference)
	report.Report, err = verify.Verify(ctx, o, reference, b.Slim.Dir, out, scenario, preset, uint8(*tolerance))
	if err == nil {
		err = writeJSON(filepath.Join(dir, verifyFile), report)
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: %v\n", err)
		return 1
	}
	data, err = json.MarshalIndent(report, "", "  ")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: %v\n", err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "%s\n", data)
	_, _ = fmt.Fprintf(stderr, "First frame: %s %d ms, slim %d ms (served locally, unthrottled)\n", *against, report.Official.ReadyMs, report.Slim.ReadyMs)
	for _, s := range report.Shots {
		_, _ = fmt.Fprintf(stderr, "Screenshot %s: %d of %d pixels differ (%d unstable, not compared)\n", s.Name, s.Differing, s.Pixels, s.Unstable)
	}
	for _, v := range report.Verdict.Visible {
		_, _ = fmt.Fprintf(stderr, "Visible: %s\n", v)
	}
	if !report.Verdict.Accepted {
		_, _ = fmt.Fprintf(stderr, "Refused: the %s preset fails verification against the %s build:\n  %s\n", preset.Name, *against, strings.Join(report.Verdict.Reasons, "\n  "))
		return exitRefused
	}
	_, _ = fmt.Fprintf(stderr, "Accepted: the %s preset passes verification against the %s build\n", preset.Name, *against)
	return 0
}

// The exports gdslim verify can compare the slim one with.
const (
	againstBaseline = "baseline"
	againstOfficial = "official"
)

// verifyReport is verify.json: verify's report, whose "official" runs are
// those of the build compared with, and which build that was.
type verifyReport struct {
	// Against is baseline or official.
	Against    string `json:"against"`
	AgainstDir string `json:"against_dir"`
	verify.Report
}

// reference returns the folder of the export -against names.
func (b buildReport) reference(against string) (string, error) {
	switch against {
	case againstBaseline:
		if b.Baseline.Dir == "" {
			return "", errors.New("-against baseline: build.json has no baseline export, so an older gdslim wrote it: build again, or pass -against official")
		}
		return b.Baseline.Dir, nil
	case againstOfficial:
		return b.Official.Dir, nil
	}
	return "", fmt.Errorf("-against %q: want baseline or official", against)
}
