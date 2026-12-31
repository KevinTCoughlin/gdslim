package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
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
screenshots in the folder's verify/ and prints the report. In both,
"official" keys and file names mean the build compared with; verify.json's
"against" says which it was, and the verdict's reasons name it.

Exit status: 0 accepted, 3 refused, 1 when verification itself failed
(including when the build compared with fails the scenario), 2 for bad usage.

A threaded export (build.json's variant, from the Web preset's thread
support) is served with COOP same-origin and COEP require-corp, in the
scenario and the first-frame loads alike, and a load whose page is not
cross-origin isolated (self.crossOriginIsolated) fails. A debug export
(gdslim build -debug) is verified as a release one is: every export in the
folder is debug.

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

Then verify times the first frame on a throttled connection, as a player
on a slow link would wait for it, of the official build (as
benchmarks/ttff.sh times it), the baseline one when it is the one compared
with, and the slim one: -loads loads of each build, in turn, at
-mbps down (5 Mbit/s up) and -latency per request, every file served with
brotli -q 11 as a CDN would (gzip -9 if no brotli tool is on PATH). These
loads play no scenario and run without gdslim's clock, so the time is the
browser's real time from navigation until Godot's loading screen is gone,
which is after its first frame. The median of each, and the difference, go
in verify.json's first_frame and the report; they never refuse a preset.
-mbps 0 skips them.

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
	mbps := flags.Float64("mbps", 10, "the throttled download speed, in Mbit/s, to time each build's first frame at (0: don't)")
	latency := flags.Duration("latency", 40*time.Millisecond, "the throttled connection's latency per request")
	loads := flags.Int("loads", 3, "how many throttled loads of each build to take the median of")
	cache := flags.String("cache", envOr("GDSLIM_CACHE", defaultCache()), "where compressed files are kept (env GDSLIM_CACHE)")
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
	if !(*mbps >= 0) || math.IsInf(*mbps, 0) || *loads < 1 || *latency < 0 {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: want finite -mbps >= 0, -latency >= 0 and -loads >= 1\n")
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
	// A threaded export needs a cross-origin isolated page: every build
	// of it is served so, and must be.
	o.CrossOriginIsolated = b.Variant.Threads
	if o.CrossOriginIsolated {
		_, _ = fmt.Fprintln(stderr, "Threaded export: serving every build with COOP same-origin and COEP require-corp, and checking the page is cross-origin isolated")
	}
	if o.Chrome == "" {
		if o.Chrome, err = verify.FindChrome(); err != nil {
			_, _ = fmt.Fprintf(stderr, "gdslim verify: %v\n", err)
			return 1
		}
	}

	limit := verifyTimeout(*against, *timeout, *mbps, *loads)
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	defer cancel()
	out := filepath.Join(dir, "verify")
	if err := os.RemoveAll(out); err != nil {
		_, _ = fmt.Fprintf(stderr, "gdslim verify: %v\n", err)
		return 1
	}
	var report verifyReport
	report.Against, report.AgainstDir, report.Variant = *against, reference, b.Variant
	_, _ = fmt.Fprintf(stderr, "Comparing the slim build with the %s build, %s\n", *against, reference)
	report.Report, err = verify.Verify(ctx, o, verify.Build{Name: *against, Dir: reference}, b.Slim.Dir, out, scenario, preset, uint8(*tolerance))
	if err == nil && *mbps > 0 {
		e := verify.Encoder{Cache: *cache}
		e.Brotli, _ = exec.LookPath("brotli")
		n := verify.Network{Mbps: *mbps, LatencyMs: int(latency.Milliseconds()), Loads: *loads}
		// The official export, as benchmarks/ttff.sh times it, and the one
		// compared with if that is another.
		others := []verify.Build{{Name: againstOfficial, Dir: b.Official.Dir}}
		if *against != againstOfficial {
			others = append(others, verify.Build{Name: *against, Dir: reference})
		}
		var ff verify.FirstFrame
		if ff, err = verify.MeasureFirstFrame(ctx, o, others, b.Slim.Dir, out, n, e); err == nil {
			report.FirstFrame = &ff
		}
	}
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
	if ff := report.FirstFrame; ff != nil {
		_, _ = fmt.Fprintln(stderr, firstFrameLine(*ff))
	}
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
	// Variant is build.json's: the template variant of every export.
	Variant template.Variant `json:"variant"`
	verify.Report
}

// verifyTimeout returns the overall deadline for verify: three scenario runs
// plus the throttled first-frame loads (official and slim, and baseline too
// when comparing against baseline).
func verifyTimeout(against string, timeout time.Duration, mbps float64, loads int) time.Duration {
	limit := 3*timeout + 10*time.Minute
	if mbps > 0 {
		builds := 2
		if against != againstOfficial {
			builds = 3
		}
		limit += time.Duration(builds*loads)*timeout + 5*time.Minute
	}
	return limit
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

// firstFrameLine reports the throttled first-frame times.
func firstFrameLine(ff verify.FirstFrame) string {
	var builds, deltas []string
	for _, l := range ff.Builds {
		if l.Failure != "" {
			builds = append(builds, l.Name+" no first frame ("+l.Failure+")")
			continue
		}
		builds = append(builds, fmt.Sprintf("%s %.2f s (%.2f MB)", l.Name, float64(l.ReadyMs)/1000, float64(l.TransferredBytes)/1e6))
		d, ok := ff.SlimDeltaMs[l.Name]
		switch {
		case !ok:
		case d < 0:
			deltas = append(deltas, fmt.Sprintf("%.2f s sooner than %s", -float64(d)/1000, l.Name))
		case d > 0:
			deltas = append(deltas, fmt.Sprintf("%.2f s later than %s", float64(d)/1000, l.Name))
		default:
			deltas = append(deltas, "the same as "+l.Name)
		}
	}
	s := fmt.Sprintf("First frame at %g Mbit/s, %d ms latency, %s (median of %d): %s",
		ff.Mbps, ff.LatencyMs, ff.Encoding, ff.Loads, strings.Join(builds, ", "))
	if len(deltas) > 0 {
		s += "; slim " + strings.Join(deltas, ", ")
	}
	return s
}
