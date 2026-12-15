package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestListenFor(t *testing.T) {
	var stderr bytes.Buffer
	ln, loopback, err := listenFor("127.0.0.1:0", false, false, &stderr)
	if err != nil || !loopback {
		t.Fatalf("loopback: %v, %v", loopback, err)
	}
	_ = ln.Close()
	if stderr.Len() != 0 {
		t.Errorf("warned on loopback: %s", stderr.String())
	}

	// Beyond loopback: refused unless -listen named it, and then warned.
	if ln, _, err := listenFor("0.0.0.0:0", false, false, &stderr); err == nil {
		_ = ln.Close()
		t.Error("listened beyond loopback without -listen")
	} else if !strings.Contains(err.Error(), "not a loopback address") {
		t.Errorf("err = %v", err)
	}
	ln, loopback, err = listenFor("0.0.0.0:0", true, false, &stderr)
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	if loopback || !strings.Contains(stderr.String(), "WARNING: listening on") || !strings.Contains(stderr.String(), "run code on this machine") {
		t.Errorf("loopback %v, stderr %q", loopback, stderr.String())
	}
}

func TestServeUsage(t *testing.T) {
	for _, args := range [][]string{{"extra"}, {"-workers", "0"}, {"-max-upload", "0"}} {
		var stdout, stderr bytes.Buffer
		if code := run(append([]string{"serve"}, args...), &stdout, &stderr); code != 2 {
			t.Errorf("serve %v: exit %d, want 2 (%s)", args, code, stderr.String())
		}
	}
	if got := loopbackHosts(8370); strings.Join(got, " ") != "localhost:8370 127.0.0.1:8370 [::1]:8370" {
		t.Errorf("loopbackHosts = %v", got)
	}
}
