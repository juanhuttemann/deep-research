package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
)

// cdpClient speaks the Chrome DevTools Protocol over one WebSocket: commands
// matched to their replies by id, and events queued for the read to take.
// The queue is unbounded on purpose: a read waiting on a command's reply
// must never stop the connection's reader, and a full event channel would,
// with the reply behind the events it holds.
type cdpClient struct {
	ws *wsConn

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan cdpMessage
	queue   []cdpMessage

	// notify has a value whenever the queue may have grown.
	notify chan struct{}
	// done is closed when the connection's reader stops, err set first.
	done chan struct{}
	err  error
}

// cdpMessage is any message on the connection: a command, its reply or an
// event.
type cdpMessage struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

// cdpError is the browser's refusal of a command.
type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *cdpError) Error() string { return fmt.Sprintf("devtools error %d: %s", e.Code, e.Message) }

func newCDP(ws *wsConn) *cdpClient {
	c := &cdpClient{ws: ws, pending: map[int64]chan cdpMessage{}, notify: make(chan struct{}, 1), done: make(chan struct{})}
	go c.readLoop()
	return c
}

func (c *cdpClient) readLoop() {
	defer close(c.done)
	for {
		raw, err := c.ws.ReadMessage()
		if err != nil {
			c.err = err
			return
		}
		var m cdpMessage
		if json.Unmarshal(raw, &m) != nil {
			continue
		}
		c.mu.Lock()
		if m.ID != 0 {
			ch := c.pending[m.ID]
			delete(c.pending, m.ID)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
			continue
		}
		c.queue = append(c.queue, m)
		c.mu.Unlock()
		select {
		case c.notify <- struct{}{}:
		default:
		}
	}
}

// call sends method to session ("" for the browser itself) and decodes its
// result into out, when out is not nil.
func (c *cdpClient) call(ctx context.Context, session, method string, params, out any) error {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	reply := make(chan cdpMessage, 1)
	c.pending[id] = reply
	c.mu.Unlock()
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if session != "" {
		msg["sessionId"] = session
	}
	raw, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	if err := c.ws.WriteText(raw); err != nil {
		return fmt.Errorf("devtools %s: %w", method, err)
	}
	select {
	case m := <-reply:
		if m.Error != nil {
			return m.Error
		}
		if out != nil && len(m.Result) > 0 {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-c.done:
		if errors.Is(c.err, context.DeadlineExceeded) || errors.Is(c.err, context.Canceled) {
			return c.err
		}
		return fmt.Errorf("devtools %s: connection lost: %w", method, c.err)
	case <-ctx.Done():
		return ctx.Err()
	}
}

// drain takes every event queued so far.
func (c *cdpClient) drain() []cdpMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	q := c.queue
	c.queue = nil
	return q
}

func (c *cdpClient) Close() error { return c.ws.Close() }
