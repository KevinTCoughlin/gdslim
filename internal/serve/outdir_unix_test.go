//go:build unix

package serve

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// doneJob runs an upload through the fake pipeline and returns its id and
// output folder.
func doneJob(t *testing.T, ts *testServer) (string, string) {
	t.Helper()
	resp := ts.post(t, "/jobs", map[string]string{"project": string(makeZip(t, project))}, nil)
	id := strings.TrimPrefix(resp.Header.Get("Location"), "/jobs/")
	waitState(t, ts.m, id, Done)
	return id, filepath.Join(ts.m.JobDir(id), outDir)
}

// A sandboxed job can write its output folder, so it can replace a served
// folder (slim, logs) with a link out of it: downloads must not follow it.
func TestDownloadsRefuseALinkedFolder(t *testing.T) {
	ts := newServer(t, nil)
	id, out := doneJob(t, ts)
	secret := t.TempDir()
	if err := os.WriteFile(filepath.Join(secret, "secret.txt"), []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"slim", "logs"} {
		if err := os.RemoveAll(filepath.Join(out, d)); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(secret, filepath.Join(out, d)); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"/files/slim/secret.txt", "/files/logs/secret.txt", "/slim.zip"} {
		resp, body := ts.get(t, "/jobs/"+id+p)
		if resp.StatusCode != http.StatusNotFound || strings.Contains(body, "secret") {
			t.Errorf("%s: %s, %q: served through a link out of the output folder", p, resp.Status, body)
		}
	}
}

// A sandboxed job can leave a FIFO where the server reads a report or
// serves a file: opening it must not block the page, a download or the
// worker forever.
func TestReportsRefuseAFIFO(t *testing.T) {
	ts := newServer(t, nil)
	id, out := doneJob(t, ts)
	for _, name := range []string{"build.json", "verify.json", "slim/index.wasm"} {
		p := filepath.Join(out, filepath.FromSlash(name))
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(p, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	client := &http.Client{Timeout: 5 * time.Second}
	for _, p := range []string{"/jobs/" + id, "/jobs/" + id + "/files/slim/index.wasm", "/jobs/" + id + "/files/build.json"} {
		resp, err := client.Get(ts.URL + p)
		if err != nil {
			t.Errorf("GET %s: %v", p, err)
			continue
		}
		_ = resp.Body.Close()
	}
	done := make(chan string)
	go func() { done <- readVerdict(out) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Error("readVerdict blocks on a FIFO")
	}
	// Unblock what is still waiting, so the test server can close.
	for _, name := range []string{"build.json", "verify.json", "slim/index.wasm"} {
		for range 4 {
			if f, err := os.OpenFile(filepath.Join(out, filepath.FromSlash(name)), os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				_ = f.Close()
			}
		}
	}
}
