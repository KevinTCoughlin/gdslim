package main

import (
	"strings"
	"testing"
	"time"

	"github.com/kevintcoughlin/gdslim/internal/verify"
)

func TestFirstFrameLine(t *testing.T) {
	n := verify.Network{Mbps: 10, LatencyMs: 40, Encoding: "br", Loads: 3}
	head := "First frame at 10 Mbit/s, 40 ms latency, br (median of 3): "
	for _, tt := range []struct {
		name string
		ff   verify.FirstFrame
		want string
	}{
		{"against baseline", verify.FirstFrame{Network: n, Builds: []verify.Load{
			{Name: "official", ReadyMs: 7433, TransferredBytes: 8172350},
			{Name: "baseline", ReadyMs: 4000, TransferredBytes: 3800000},
			{Name: "slim", ReadyMs: 4223, TransferredBytes: 3572104}},
			SlimDeltaMs: map[string]int64{"official": -3210, "baseline": 223}},
			head + "official 7.43 s (8.17 MB), baseline 4.00 s (3.80 MB), slim 4.22 s (3.57 MB); slim 3.21 s sooner than official, 0.22 s later than baseline"},
		{"the same", verify.FirstFrame{Network: n, Builds: []verify.Load{{Name: "official", ReadyMs: 1000}, {Name: "slim", ReadyMs: 1000}},
			SlimDeltaMs: map[string]int64{"official": 0}},
			head + "official 1.00 s (0.00 MB), slim 1.00 s (0.00 MB); slim the same as official"},
		{"failed", verify.FirstFrame{Network: n, Builds: []verify.Load{{Name: "official", ReadyMs: 1000}, {Name: "slim", Failure: "no first frame after 2m0s"}},
			SlimDeltaMs: map[string]int64{}},
			head + "official 1.00 s (0.00 MB), slim no first frame (no first frame after 2m0s)"},
	} {
		if got := firstFrameLine(tt.ff); got != tt.want {
			t.Errorf("%s:\n got %q\nwant %q", tt.name, got, tt.want)
		}
	}
}

func TestVerifyFlags(t *testing.T) {
	for _, args := range [][]string{
		{"-mbps", "-1", "x"},
		{"-mbps", "NaN", "x"},
		{"-mbps", "+Inf", "x"},
		{"-mbps", "Inf", "x"},
		{"-mbps", "-Inf", "x"},
		{"-loads", "0", "x"},
		{"-latency", "-1s", "x"},
	} {
		var out, errs strings.Builder
		if code := runVerify(args, &out, &errs); code != 2 {
			t.Errorf("%q: exit %d, want 2 (%s)", args, code, errs.String())
		}
	}
}

func TestVerifyTimeoutAccountsForAllMeasuredBuilds(t *testing.T) {
	timeout := 2 * time.Minute
	tests := []struct {
		name    string
		against string
		mbps    float64
		loads   int
		want    time.Duration
	}{
		{"baseline with throttling", againstBaseline, 10, 3, 3*timeout + 10*time.Minute + 9*timeout + 5*time.Minute},
		{"official with throttling", againstOfficial, 10, 3, 3*timeout + 10*time.Minute + 6*timeout + 5*time.Minute},
		{"baseline without throttling", againstBaseline, 0, 3, 3*timeout + 10*time.Minute},
	}
	for _, tt := range tests {
		if got := verifyTimeout(tt.against, timeout, tt.mbps, tt.loads); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
}
