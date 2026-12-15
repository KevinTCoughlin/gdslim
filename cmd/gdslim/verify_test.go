package main

import (
	"strings"
	"testing"

	"github.com/kevintcoughlin/gdslim/internal/verify"
)

func TestFirstFrameLine(t *testing.T) {
	n := verify.Network{Mbps: 10, LatencyMs: 40, Encoding: "br", Loads: 3}
	for _, tt := range []struct {
		name string
		ff   verify.FirstFrame
		want string
	}{
		{"sooner", verify.FirstFrame{Network: n, Official: verify.Load{ReadyMs: 7433, TransferredBytes: 8172350},
			Slim: verify.Load{ReadyMs: 4223, TransferredBytes: 3572104}, DeltaMs: -3210},
			"First frame at 10 Mbit/s, 40 ms latency, br (median of 3): official 7.43 s (8.17 MB), slim 4.22 s (3.57 MB), 3.21 s sooner"},
		{"later", verify.FirstFrame{Network: n, Official: verify.Load{ReadyMs: 1000}, Slim: verify.Load{ReadyMs: 1500}, DeltaMs: 500},
			"First frame at 10 Mbit/s, 40 ms latency, br (median of 3): official 1.00 s (0.00 MB), slim 1.50 s (0.00 MB), 0.50 s later"},
		{"failed", verify.FirstFrame{Network: n, Official: verify.Load{ReadyMs: 1000}, Slim: verify.Load{Failure: "no first frame after 2m0s"}},
			"First frame at 10 Mbit/s, 40 ms latency, br (median of 3): official 1.00 s (0.00 MB), slim no first frame (no first frame after 2m0s)"},
	} {
		if got := firstFrameLine(tt.ff); got != tt.want {
			t.Errorf("%s:\n got %q\nwant %q", tt.name, got, tt.want)
		}
	}
}

func TestVerifyFlags(t *testing.T) {
	for _, args := range [][]string{{"-mbps", "-1", "x"}, {"-loads", "0", "x"}, {"-latency", "-1s", "x"}} {
		var out, errs strings.Builder
		if code := runVerify(args, &out, &errs); code != 2 {
			t.Errorf("%q: exit %d, want 2 (%s)", args, code, errs.String())
		}
	}
}
