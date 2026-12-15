package main

import (
	"fmt"
	"strings"

	"github.com/kevintcoughlin/gdslim/internal/export"
)

// size is a total or a difference, raw and compressed.
type size struct {
	Raw  int64 `json:"raw"`
	Gzip int64 `json:"gzip"`
	// Brotli is 0 when no brotli tool was found.
	Brotli int64 `json:"brotli"`
}

func (s size) minus(o size) size {
	return size{Raw: s.Raw - o.Raw, Gzip: s.Gzip - o.Gzip, Brotli: s.Brotli - o.Brotli}
}

func (s size) plus(o size) size {
	return size{Raw: s.Raw + o.Raw, Gzip: s.Gzip + o.Gzip, Brotli: s.Brotli + o.Brotli}
}

// sizeReport compares the totals of the three exports gdslim build writes,
// and splits what the slim export saves over the official one by cause:
// Saved = Toolchain + Profile + Excludes, exactly.
type sizeReport struct {
	// Compressed is how the summary compares: brotli, or gzip if a total
	// has no brotli size.
	Compressed string `json:"compressed"`
	Official   size   `json:"official"`
	Baseline   size   `json:"baseline"`
	Slim       size   `json:"slim"`
	// Saved is official minus slim.
	Saved size `json:"saved"`
	// Toolchain is official minus baseline: the same files, with the
	// template gdslim's toolchain and flags build with everything in.
	Toolchain size `json:"toolchain"`
	// Profile is baseline minus slim in the engine files (all but the
	// .pck): what the build profile leaves out of the engine.
	Profile size `json:"profile"`
	// Excludes is baseline minus slim in the .pck: the files -exclude
	// leaves out.
	Excludes size `json:"excludes"`
}

// split returns an export's total and the part of it that is the .pck.
func split(s export.Sizes) (total, pck size) {
	for _, f := range s.Files {
		z := size{Raw: f.Raw, Gzip: f.Gzip, Brotli: f.Brotli}
		total = total.plus(z)
		if strings.HasSuffix(strings.ToLower(f.Name), ".pck") {
			pck = pck.plus(z)
		}
	}
	return total, pck
}

// compareSizes compares the official, baseline and slim exports.
func compareSizes(official, baseline, slim export.Sizes) sizeReport {
	o, _ := split(official)
	b, bPck := split(baseline)
	s, sPck := split(slim)
	r := sizeReport{Compressed: "brotli", Official: o, Baseline: b, Slim: s,
		Saved:     o.minus(s),
		Toolchain: o.minus(b),
		Profile:   b.minus(bPck).minus(s.minus(sPck)),
		Excludes:  bPck.minus(sPck),
	}
	if o.Brotli == 0 || b.Brotli == 0 || s.Brotli == 0 {
		r.Compressed = "gzip"
	}
	return r
}

// pick returns the size the summary compares.
func (r sizeReport) pick(s size) int64 {
	if r.Compressed == "brotli" {
		return s.Brotli
	}
	return s.Gzip
}

// Summary says, a line each, the three exports' sizes, how much smaller
// each is than the ones before it, and what the saving comes from.
func (r sizeReport) Summary() string {
	var b strings.Builder
	o, base, s := r.pick(r.Official), r.pick(r.Baseline), r.pick(r.Slim)
	fmt.Fprintf(&b, "Official %s (the official template: what you ship today)\n", mb(r.Official))
	fmt.Fprintf(&b, "Baseline %s, %s than official (gdslim's toolchain and flags, no profile)\n", mb(r.Baseline), change(o, base, r.Compressed))
	fmt.Fprintf(&b, "Slim     %s, %s than official, %s than baseline\n", mb(r.Slim), change(o, s, r.Compressed), change(base, s, r.Compressed))
	saved := r.pick(r.Saved)
	if saved <= 0 {
		fmt.Fprintf(&b, "Slim saves nothing over official with %s\n", r.Compressed)
		return b.String()
	}
	part := func(name string, z size) string {
		v := r.pick(z)
		return fmt.Sprintf("%s %s (%.0f %%)", name, megabytes(v), 100*float64(v)/float64(saved))
	}
	fmt.Fprintf(&b, "Saved %s with %s: %s, %s, %s\n", megabytes(saved), r.Compressed,
		part("toolchain and flags", r.Toolchain), part("profile", r.Profile), part("-exclude", r.Excludes))
	return b.String()
}

func mb(s size) string {
	out := fmt.Sprintf("%.2f MB raw, %.2f MB gzip", float64(s.Raw)/1e6, float64(s.Gzip)/1e6)
	if s.Brotli > 0 {
		out += fmt.Sprintf(", %.2f MB brotli", float64(s.Brotli)/1e6)
	}
	return out
}

func megabytes(n int64) string { return fmt.Sprintf("%.2f MB", float64(n)/1e6) }

// change says how much smaller (or larger) after is than before.
func change(before, after int64, how string) string {
	if before == 0 {
		return "nothing to compare"
	}
	p := 100 * (1 - float64(after)/float64(before))
	switch {
	case p < 0:
		return fmt.Sprintf("%.1f %% larger with %s", -p, how)
	default:
		return fmt.Sprintf("%.1f %% smaller with %s", p, how)
	}
}
