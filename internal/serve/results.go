package serve

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// The parts of build.json and verify.json the results page shows. They are
// read as JSON, not as cmd/gdslim's types, so the page shows whatever a
// gdslim of another version wrote, as far as it can.

type sizeTriple struct {
	Raw    int64 `json:"raw"`
	Gzip   int64 `json:"gzip"`
	Brotli int64 `json:"brotli"`
}

type fileSize struct {
	Name string `json:"file"`
	sizeTriple
}

type exportView struct {
	Dir   string `json:"dir"`
	Sizes struct {
		Files []fileSize `json:"files"`
		Total fileSize   `json:"total"`
	} `json:"sizes"`
}

type buildView struct {
	Preset  string `json:"preset"`
	Godot   string `json:"godot"`
	Variant struct {
		Threads bool `json:"threads"`
		Debug   bool `json:"debug"`
	} `json:"variant"`
	ExportPreset struct {
		Name  string `json:"name"`
		Stock bool   `json:"stock"`
	} `json:"export_preset"`
	Template struct {
		Cached bool `json:"cached"`
	} `json:"template"`
	Official exportView `json:"official"`
	Baseline exportView `json:"baseline"`
	Slim     exportView `json:"slim"`
	Sizes    struct {
		Compressed string     `json:"compressed"`
		Official   sizeTriple `json:"official"`
		Baseline   sizeTriple `json:"baseline"`
		Slim       sizeTriple `json:"slim"`
		Saved      sizeTriple `json:"saved"`
		Toolchain  sizeTriple `json:"toolchain"`
		Profile    sizeTriple `json:"profile"`
		Excludes   sizeTriple `json:"excludes"`
	} `json:"sizes"`
}

type runView struct {
	ReadyMs int64    `json:"ready_ms"`
	Errors  []string `json:"errors"`
	Failure string   `json:"failure"`
}

type verifyView struct {
	Against string `json:"against"`
	Preset  string `json:"preset"`
	Verdict struct {
		Accepted bool     `json:"accepted"`
		Reasons  []string `json:"reasons"`
		Visible  []string `json:"visible_changes"`
	} `json:"verdict"`
	Official runView `json:"official"`
	Slim     runView `json:"slim"`
	Shots    []struct {
		Name      string  `json:"name"`
		Official  string  `json:"official"`
		Slim      string  `json:"slim"`
		Diff      string  `json:"diff"`
		Pixels    int     `json:"pixels"`
		Unstable  int     `json:"unstable"`
		Differing int     `json:"differing"`
		Fraction  float64 `json:"fraction"`
	} `json:"screenshots"`
	FirstFrame *struct {
		Mbps      float64 `json:"mbps"`
		LatencyMs int     `json:"latency_ms"`
		Encoding  string  `json:"encoding"`
		Loads     int     `json:"loads"`
		Builds    []struct {
			Name             string  `json:"name"`
			ReadyMs          int64   `json:"ready_ms"`
			RunsMs           []int64 `json:"runs_ms"`
			TransferredBytes int64   `json:"transferred_bytes"`
			Failure          string  `json:"failure"`
		} `json:"builds"`
		SlimDeltaMs map[string]int64 `json:"slim_delta_ms"`
	} `json:"first_frame"`
}

// Results is what a job's results page shows.
type Results struct {
	Build  *buildView
	Verify *verifyView
	// Out is the job's output folder, which links are relative to.
	Out string
	// ID is the job's.
	ID string
}

// readResults reads a job's build.json and verify.json, either of which
// may be missing.
func readResults(id, out string) (Results, error) {
	r := Results{ID: id, Out: out}
	for _, f := range []struct {
		name string
		into any
	}{{"build.json", &r.Build}, {"verify.json", &r.Verify}} {
		// A sandboxed job wrote the folder: read through an os.Root, so a
		// link there reaches nothing outside it.
		data, err := readOut(out, f.name, maxReport)
		if os.IsNotExist(err) {
			continue
		}
		if err == nil {
			err = json.Unmarshal(data, f.into)
		}
		if err != nil {
			return r, fmt.Errorf("%s: %w", f.name, err)
		}
	}
	return r, nil
}

// SizeRow is one row of the size table.
type SizeRow struct {
	Name, Note string
	Size       sizeTriple
	// Change is how much smaller than official, as a percentage of the
	// compressed size.
	Change string
}

// SizeRows are the three exports' totals.
func (r Results) SizeRows() []SizeRow {
	b := r.Build
	pick := r.pick
	rows := []SizeRow{
		{Name: "Official", Note: "the official template: what you ship today", Size: b.Sizes.Official},
		{Name: "Baseline", Note: "gdslim's toolchain and flags, no profile", Size: b.Sizes.Baseline},
		{Name: "Slim", Note: "the " + b.Preset + " preset's profile and -exclude", Size: b.Sizes.Slim},
	}
	o := pick(b.Sizes.Official)
	for i := range rows {
		if i > 0 && o > 0 {
			rows[i].Change = fmt.Sprintf("%.1f %%", -100*(1-float64(pick(rows[i].Size))/float64(o)))
		}
	}
	return rows
}

// Part is one cause of what slim saves.
type Part struct {
	Name  string
	Size  sizeTriple
	Share string
}

// Parts split what slim saves over official by cause; they add up to it.
func (r Results) Parts() []Part {
	s := r.Build.Sizes
	saved := r.pick(s.Saved)
	parts := []Part{
		{Name: "toolchain and flags (official − baseline)", Size: s.Toolchain},
		{Name: "profile: engine files (baseline − slim)", Size: s.Profile},
		{Name: "-exclude: the .pck (baseline − slim)", Size: s.Excludes},
		{Name: "saved in all (official − slim)", Size: s.Saved},
	}
	for i := range parts {
		if saved > 0 {
			parts[i].Share = fmt.Sprintf("%.0f %%", 100*float64(r.pick(parts[i].Size))/float64(saved))
		}
	}
	return parts
}

// Compressed is the compression the percentages compare.
func (r Results) Compressed() string {
	if r.Build.Sizes.Compressed == "" {
		return "brotli"
	}
	return r.Build.Sizes.Compressed
}

func (r Results) pick(s sizeTriple) int64 {
	if r.Compressed() == "gzip" {
		return s.Gzip
	}
	return s.Brotli
}

// Link returns the download URL path of p, a file
// that build.json or verify.json names; "" if it is not in the output
// folder.
func (r Results) Link(p string) string {
	if p == "" {
		return ""
	}
	rel, err := filepath.Rel(r.Out, p)
	if err != nil || !filepath.IsLocal(rel) || !downloadable(filepath.ToSlash(rel)) {
		return ""
	}
	return "/jobs/" + r.ID + "/files/" + filepath.ToSlash(rel)
}

// downloadable reports whether a path in a job's output folder may be
// downloaded: the exports, verify's screenshots, the logs and the reports,
// but not the project copy.
func downloadable(rel string) bool {
	top, _, _ := strings.Cut(rel, "/")
	switch top {
	case "slim", "official", "baseline", "verify", "logs":
		return rel != top // a file in it, not the folder
	case "build.json", "verify.json", "analyze.json", "gdslim.gdbuild":
		return rel == top
	}
	return false
}

// MB formats bytes as megabytes.
func MB(n int64) string { return fmt.Sprintf("%.2f MB", float64(n)/1e6) }

// Bytes formats a file's size: kB below a megabyte, so small files don't
// read 0.00 MB.
func Bytes(n int64) string {
	if n < 1e6 {
		return fmt.Sprintf("%.1f kB", float64(n)/1e3)
	}
	return MB(n)
}

// Seconds formats milliseconds as seconds.
func Seconds(ms int64) string { return fmt.Sprintf("%.2f s", float64(ms)/1000) }

// Delta formats a slim-minus-other difference in milliseconds.
func Delta(ms int64) string {
	switch {
	case ms < 0:
		return fmt.Sprintf("%.2f s sooner", -float64(ms)/1000)
	case ms > 0:
		return fmt.Sprintf("%.2f s later", float64(ms)/1000)
	}
	return "the same"
}
