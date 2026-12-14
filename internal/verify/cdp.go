package verify

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
)

// cdp is a Chrome DevTools Protocol connection over --remote-debugging-pipe:
// Chrome reads messages on its fd 3 and writes them on fd 4, each JSON
// object ending in a NUL byte. No WebSocket, so no dependency.
type cdp struct {
	w       io.WriteCloser
	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan response
	onEvent func(method, session string, params json.RawMessage)
	done    chan struct{}
	err     error // why the connection closed, once done is closed
}

type response struct {
	Result json.RawMessage `json:"result"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

type message struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	response
}

type request struct {
	ID        int64           `json:"id"`
	Method    string          `json:"method"`
	SessionID string          `json:"sessionId,omitempty"`
	Params    json.RawMessage `json:"params"`
}

// startChrome launches Chrome with a debugging pipe. onEvent receives every
// event; it runs on the reading goroutine and must not call send.
func startChrome(ctx context.Context, chrome string, args []string, stderr io.Writer,
	onEvent func(method, session string, params json.RawMessage)) (*cdp, *exec.Cmd, error) {
	toChrome, ourW, err := os.Pipe()
	if err != nil {
		return nil, nil, err
	}
	ourR, fromChrome, err := os.Pipe()
	if err != nil {
		_ = toChrome.Close()
		_ = ourW.Close()
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, chrome, append([]string{"--remote-debugging-pipe"}, args...)...)
	cmd.ExtraFiles = []*os.File{toChrome, fromChrome} // fd 3 and fd 4
	cmd.Stdout, cmd.Stderr = stderr, stderr
	if err := cmd.Start(); err != nil {
		for _, f := range []*os.File{toChrome, ourW, ourR, fromChrome} {
			_ = f.Close()
		}
		return nil, nil, fmt.Errorf("cannot start %s (%v): pass -chrome or set CHROME to Chrome or Chromium", chrome, err)
	}
	_ = toChrome.Close()
	_ = fromChrome.Close()
	c := &cdp{w: ourW, pending: map[int64]chan response{}, onEvent: onEvent, done: make(chan struct{})}
	go c.read(ourR)
	return c, cmd, nil
}

func (c *cdp) read(r io.ReadCloser) {
	defer func() { _ = r.Close() }()
	br := bufio.NewReaderSize(r, 1<<20)
	var err error
	for {
		var data []byte
		if data, err = br.ReadBytes(0); err != nil {
			break
		}
		var m message
		if err = json.Unmarshal(data[:len(data)-1], &m); err != nil {
			break
		}
		if m.ID != 0 {
			c.mu.Lock()
			ch := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m.response
			}
		} else if c.onEvent != nil {
			c.onEvent(m.Method, m.SessionID, m.Params)
		}
	}
	if errors.Is(err, io.EOF) {
		err = errors.New("the browser closed the connection")
	}
	c.mu.Lock()
	c.err = err
	c.mu.Unlock()
	close(c.done)
}

// send calls a method and decodes its result into result, if not nil.
func (c *cdp) send(ctx context.Context, session, method string, params, result any) error {
	p, err := json.Marshal(params)
	if err != nil {
		return err
	}
	if params == nil {
		p = []byte("{}")
	}
	ch := make(chan response, 1)
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.pending[id] = ch
	c.mu.Unlock()
	data, err := json.Marshal(request{ID: id, Method: method, SessionID: session, Params: p})
	if err != nil {
		return err
	}
	if _, err := c.w.Write(append(data, 0)); err != nil {
		return fmt.Errorf("%s: %w", method, err)
	}
	select {
	case r := <-ch:
		if r.Error != nil {
			return fmt.Errorf("%s: %s (%d)", method, r.Error.Message, r.Error.Code)
		}
		if result != nil {
			return json.Unmarshal(r.Result, result)
		}
		return nil
	case <-c.done:
		c.mu.Lock()
		defer c.mu.Unlock()
		return fmt.Errorf("%s: %w", method, c.err)
	case <-ctx.Done():
		return fmt.Errorf("%s: %w", method, ctx.Err())
	}
}
