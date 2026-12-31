package verify

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"slices"
	"testing"
	"time"
)

// A game may connect two WebRTC peers in one page. Chrome names local
// addresses with .local names by default, which a headless one can't
// resolve, so the peers would never connect in any build, and verify could
// not tell a build whose WebRTC is broken from one whose works. Chrome
// offers no loopback candidates, so this needs a network interface; the job
// sandbox of serve has none.
func TestPageConnectsWebRTCPeers(t *testing.T) {
	chrome := testChrome(t)
	if !hasNetwork(t) {
		t.Skip("WebRTC peers need a network interface besides loopback")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	p, done, err := openPage(ctx, Options{Chrome: chrome, Width: 100, Height: 100}, t.TempDir(),
		func(string, string, json.RawMessage) {})
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	var got string
	err = p.evaluate(ctx, `new Promise(async (done) => {
		const a = new RTCPeerConnection(), b = new RTCPeerConnection();
		const x = a.createDataChannel('c', {negotiated: true, id: 1});
		const y = b.createDataChannel('c', {negotiated: true, id: 1});
		a.onicecandidate = (e) => e.candidate && b.addIceCandidate(e.candidate);
		b.onicecandidate = (e) => e.candidate && a.addIceCandidate(e.candidate);
		x.onopen = () => x.send('hi');
		y.onmessage = (e) => done(e.data);
		setTimeout(() => done('no message: ' + a.connectionState), 10000);
		await a.setLocalDescription(await a.createOffer());
		await b.setRemoteDescription(a.localDescription);
		await b.setLocalDescription(await b.createAnswer());
		await a.setRemoteDescription(b.localDescription);
	})`, &got)
	if err != nil {
		t.Fatal(err)
	}
	if got != "hi" {
		t.Errorf("the peers: %q, want hi", got)
	}
}

func hasNetwork(t *testing.T) bool {
	interfaces, err := net.Interfaces()
	if err != nil {
		t.Fatal(err)
	}
	return slices.ContainsFunc(interfaces, func(i net.Interface) bool {
		return i.Flags&net.FlagUp != 0 && i.Flags&net.FlagLoopback == 0
	})
}

// A browser that starts and then fails to set up its page is closed, and the
// failure returned.
func TestOpenPageFailsAfterStart(t *testing.T) {
	chrome := testChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, _, err := openPage(ctx, Options{Chrome: chrome, Width: -1, Height: 100}, t.TempDir(),
		func(string, string, json.RawMessage) {})
	if err == nil {
		t.Error("no error for a page of width -1")
	}
}

// testChrome is the browser to test with, under the same switch as the other
// tests that run one.
func testChrome(t *testing.T) string {
	if os.Getenv("GDSLIM_E2E") == "" {
		t.Skip("set GDSLIM_E2E=1 to run headless Chrome")
	}
	chrome := os.Getenv("CHROME")
	if chrome == "" {
		var err error
		if chrome, err = FindChrome(); err != nil {
			t.Skip(err)
		}
	}
	return chrome
}
