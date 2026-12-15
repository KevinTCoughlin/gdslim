package main

import (
	"strings"
	"testing"

	"github.com/kevintcoughlin/gdslim/internal/export"
)

func exportSizes(files ...export.File) export.Sizes {
	s := export.Sizes{Files: files, Total: export.File{Name: "total"}}
	for _, f := range files {
		s.Total.Raw += f.Raw
		s.Total.Gzip += f.Gzip
		s.Total.Brotli += f.Brotli
	}
	return s
}

func TestCompareSizesAttributesTheSaving(t *testing.T) {
	html := export.File{Name: "index.html", Raw: 5, Gzip: 2, Brotli: 1}
	pck := export.File{Name: "index.pck", Raw: 1000, Gzip: 600, Brotli: 500}
	official := exportSizes(html, export.File{Name: "index.wasm", Raw: 40000, Gzip: 9000, Brotli: 8000},
		export.File{Name: "index.js", Raw: 300, Gzip: 100, Brotli: 90}, pck)
	// The same files, a template built with the toolchain's flags.
	baseline := exportSizes(html, export.File{Name: "index.wasm", Raw: 36000, Gzip: 8200, Brotli: 7300},
		export.File{Name: "index.js", Raw: 280, Gzip: 95, Brotli: 85}, pck)
	// The profile's template, and -exclude leaving files out of the pck.
	slim := exportSizes(html, export.File{Name: "index.wasm", Raw: 15000, Gzip: 3800, Brotli: 3300},
		export.File{Name: "index.js", Raw: 280, Gzip: 95, Brotli: 85}, export.File{Name: "INDEX.PCK", Raw: 700, Gzip: 400, Brotli: 350})
	r := compareSizes(official, baseline, slim)

	want := sizeReport{
		Compressed: "brotli",
		Official:   size{41305, 9702, 8591},
		Baseline:   size{37285, 8897, 7886},
		Slim:       size{15985, 4297, 3736},
		Saved:      size{25320, 5405, 4855},
		Toolchain:  size{4020, 805, 705},
		Profile:    size{21000, 4400, 4000},
		Excludes:   size{300, 200, 150},
	}
	if r != want {
		t.Errorf("compareSizes =\n%+v\nwant\n%+v", r, want)
	}
	if sum := r.Toolchain.plus(r.Profile).plus(r.Excludes); sum != r.Saved {
		t.Errorf("parts add up to %+v, saved %+v", sum, r.Saved)
	}

	got := r.Summary()
	for _, line := range []string{
		"Official 0.04 MB raw, 0.01 MB gzip, 0.01 MB brotli (the official template: what you ship today)\n",
		"Baseline 0.04 MB raw, 0.01 MB gzip, 0.01 MB brotli, 8.2 % smaller with brotli than official (gdslim's toolchain and flags, no profile)\n",
		"Slim     0.02 MB raw, 0.00 MB gzip, 0.00 MB brotli, 56.5 % smaller with brotli than official, 52.6 % smaller with brotli than baseline\n",
		"Saved 0.00 MB with brotli: toolchain and flags 0.00 MB (15 %), profile 0.00 MB (82 %), -exclude 0.00 MB (3 %)\n",
	} {
		if !strings.Contains(got, line) {
			t.Errorf("summary\n%s\nlacks\n%s", got, line)
		}
	}
}

func TestCompareSizesWithoutBrotli(t *testing.T) {
	official := exportSizes(export.File{Name: "index.wasm", Raw: 100, Gzip: 50})
	// The toolchain made it larger; the profile more than made up for it.
	baseline := exportSizes(export.File{Name: "index.wasm", Raw: 110, Gzip: 55})
	slim := exportSizes(export.File{Name: "index.wasm", Raw: 60, Gzip: 30})
	r := compareSizes(official, baseline, slim)
	if r.Compressed != "gzip" || r.Toolchain != (size{-10, -5, 0}) || r.Profile != (size{50, 25, 0}) || r.Excludes != (size{}) {
		t.Errorf("compareSizes = %+v", r)
	}
	got := r.Summary()
	for _, part := range []string{"10.0 % larger with gzip than official", "toolchain and flags -0.00 MB (-25 %), profile 0.00 MB (125 %), -exclude 0.00 MB (0 %)"} {
		if !strings.Contains(got, part) {
			t.Errorf("summary\n%s\nlacks %q", got, part)
		}
	}

	// Nothing saved: no split.
	r = compareSizes(slim, baseline, official)
	if got := r.Summary(); !strings.Contains(got, "Slim saves nothing over official with gzip") || strings.Contains(got, "Saved") {
		t.Errorf("summary\n%s", got)
	}
}

func TestVerifyReference(t *testing.T) {
	b := buildReport{Official: exportReport{Dir: "/o"}, Baseline: exportReport{Dir: "/b"}}
	for against, want := range map[string]string{"baseline": "/b", "official": "/o"} {
		if got, err := b.reference(against); err != nil || got != want {
			t.Errorf("reference(%s) = %q, %v", against, got, err)
		}
	}
	if _, err := b.reference("slim"); err == nil || !strings.Contains(err.Error(), "want baseline or official") {
		t.Errorf("reference(slim): %v", err)
	}
	old := buildReport{Official: exportReport{Dir: "/o"}}
	if _, err := old.reference("baseline"); err == nil || !strings.Contains(err.Error(), "-against official") {
		t.Errorf("an older build.json: %v", err)
	}
	if got, err := old.reference("official"); err != nil || got != "/o" {
		t.Errorf("an older build.json against official = %q, %v", got, err)
	}
}
