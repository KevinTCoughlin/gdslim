package serve

import (
	"bytes"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A job writes its log through the server: a line with no end must not
// grow the server's memory without bound.
func TestLogWritersKeepLinesBounded(t *testing.T) {
	chunk := bytes.Repeat([]byte("x"), 64<<10)
	why := &lastLine{prefix: "gdslim build: ", w: io.Discard}
	stages := &stageWriter{w: why, stage: func(Stage) {}}
	for range 256 { // 16 MiB, no newline
		if _, err := stages.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if n := cap(stages.partial); n > 1<<20 {
		t.Errorf("stageWriter holds %d bytes of one line", n)
	}
	if n := cap(why.partial); n > 1<<20 {
		t.Errorf("lastLine holds %d bytes of one line", n)
	}
	// Lines still work after a long one.
	_, _ = stages.Write([]byte("\nTemplate: building\ngdslim build: it failed\n"))
	if stages.at != StageBuild || why.line != "gdslim build: it failed" {
		t.Errorf("after a long line: stage %q, last line %q", stages.at, why.line)
	}
}

// Each event stream reads the log: a long log, or a long line still being
// written, must not be read into memory whole for each.
func TestSendLogReadsInPieces(t *testing.T) {
	dir := t.TempDir()
	logPath := filepath.Join(dir, logFile)
	if err := os.WriteFile(logPath, append([]byte("first\n"), bytes.Repeat([]byte("x"), 32<<20)...), 0o644); err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	peak := &heapPeak{}
	runtime.ReadMemStats(&peak.base)
	offset, err := sendLog(peak, logPath, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if peak.max > 8<<20 {
		t.Errorf("sendLog held %d bytes at once for a 32 MiB log", peak.max)
	}
	if offset < 6 {
		t.Errorf("offset %d: the first line was not sent", offset)
	}
	// The whole log is still sent, in order, once it is final.
	var out bytes.Buffer
	if _, err := sendLog(&out, logPath, 0, true); err != nil {
		t.Fatal(err)
	}
	var got int
	for line := range strings.SplitSeq(out.String(), "\n") {
		if data, ok := strings.CutPrefix(line, "data: "); ok {
			got += len(data)
		}
	}
	if got != 5+32<<20 {
		t.Errorf("sent %d bytes of log, want %d", got, 5+32<<20)
	}
}

// heapPeak is a writer that records how much more of the heap is live, at
// each write, than at base.
type heapPeak struct {
	base runtime.MemStats
	max  uint64
}

func (h *heapPeak) Write(p []byte) (int, error) {
	var m runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&m)
	if m.HeapAlloc > h.base.HeapAlloc {
		h.max = max(h.max, m.HeapAlloc-h.base.HeapAlloc)
	}
	return len(p), nil
}

// A finished job's page shows its log: only the end of a long one.
func TestJobPageShowsTheEndOfALongLog(t *testing.T) {
	ts := newServer(t, nil)
	j := submit(t, ts.m, "long", "")
	waitState(t, ts.m, j.ID, Done)
	f, err := os.OpenFile(filepath.Join(ts.m.JobDir(j.ID), logFile), os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.Write(bytes.Repeat([]byte("spam spam spam\n"), 2<<20)) // 30 MiB
	_, _ = f.WriteString("the last line\n")
	_ = f.Close()
	resp, page := ts.get(t, "/jobs/"+j.ID)
	if resp.StatusCode != http.StatusOK {
		t.Fatal(resp.Status)
	}
	if len(page) > 4<<20 || !strings.Contains(page, "the last line") {
		t.Errorf("the page is %d bytes; has the last line: %v", len(page), strings.Contains(page, "the last line"))
	}
}
