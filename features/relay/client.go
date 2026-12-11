package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/coder/websocket"
)

// Client is a device's tunnel to a host through a relay (the Go
// counterpart of the web app's client; used by tests and tools).
type Client struct {
	c  *websocket.Conn
	ch *Channel

	mu      sync.Mutex
	writeMu sync.Mutex
	next    int64
	wait    map[int64]chan tResp
	err     error
}

// Response is a tunnelled response.
type Response struct {
	Status int
	Header map[string]string
	Body   []byte
}

// Connect dials the relay, completes the handshake against the pinned
// host key and starts reading.
func Connect(ctx context.Context, relayURL, hostID string, hostPub []byte) (*Client, error) {
	u := "ws" + strings.TrimPrefix(strings.TrimRight(relayURL, "/"), "http") + "/v1/client?host=" + hostID
	c, _, err := websocket.Dial(ctx, u, nil)
	if err != nil {
		return nil, err
	}
	c.SetReadLimit(MaxFrame + 64)
	d, hello, err := NewDial(hostPub)
	if err != nil {
		c.CloseNow()
		return nil, err
	}
	if err := c.Write(ctx, websocket.MessageBinary, hello); err != nil {
		c.CloseNow()
		return nil, err
	}
	_, reply, err := c.Read(ctx)
	if err != nil {
		c.CloseNow()
		return nil, err
	}
	ch, err := d.Finish(reply)
	if err != nil {
		c.CloseNow()
		return nil, err
	}
	cl := &Client{c: c, ch: ch, wait: map[int64]chan tResp{}}
	go cl.read()
	return cl, nil
}

func (cl *Client) read() {
	for {
		_, b, err := cl.c.Read(context.Background())
		if err == nil {
			var p []byte
			if p, err = cl.ch.Open(b); err == nil {
				var r tResp
				if err = json.Unmarshal(p, &r); err == nil {
					cl.mu.Lock()
					w := cl.wait[r.ID]
					cl.mu.Unlock()
					if w != nil {
						select {
						case w <- r:
						default:
							cl.mu.Lock()
							if cl.wait[r.ID] == w {
								delete(cl.wait, r.ID)
							}
							cl.mu.Unlock()
						}
					}
					continue
				}
			}
		}
		cl.mu.Lock()
		cl.err = err
		for _, w := range cl.wait {
			close(w)
		}
		cl.wait = map[int64]chan tResp{}
		cl.mu.Unlock()
		return
	}
}

// Do performs one request and collects the whole response.
func (cl *Client) Do(ctx context.Context, method, path string, header map[string]string, body []byte) (Response, error) {
	var out Response
	err := cl.DoStream(ctx, method, path, header, body, func(status int, h map[string]string) {
		out.Status, out.Header = status, h
	}, func(chunk []byte) error {
		out.Body = append(out.Body, chunk...)
		return nil
	})
	if err != nil {
		return out, err
	}
	if out.Status == 0 {
		return out, fmt.Errorf("no response")
	}
	return out, nil
}

// DoStream performs one tunnelled request and streams response headers and body
// chunks (such as SSE /api/events) as they arrive without buffering the full body.
func (cl *Client) DoStream(
	ctx context.Context,
	method, path string,
	header map[string]string,
	body []byte,
	onHead func(status int, header map[string]string),
	onChunk func(chunk []byte) error,
) error {
	cl.mu.Lock()
	if cl.err != nil {
		err := cl.err
		cl.mu.Unlock()
		return err
	}
	cl.next++
	id := cl.next
	w := make(chan tResp, 64)
	cl.wait[id] = w
	cl.mu.Unlock()
	defer func() {
		cl.mu.Lock()
		if cl.wait[id] == w {
			delete(cl.wait, id)
		}
		cl.mu.Unlock()
	}()
	b, _ := json.Marshal(tReq{ID: id, M: method, P: path, H: header, B: body})
	cl.writeMu.Lock()
	frame := cl.ch.Seal(b)
	err := cl.c.Write(ctx, websocket.MessageBinary, frame)
	cl.writeMu.Unlock()
	if err != nil {
		return err
	}
	sentHead := false
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case r, ok := <-w:
			if !ok {
				return errors.New("connection closed")
			}
			if r.S != 0 && !sentHead {
				sentHead = true
				if onHead != nil {
					onHead(r.S, r.H)
				}
			}
			if len(r.B) > 0 && onChunk != nil {
				if err := onChunk(r.B); err != nil {
					return err
				}
			}
			if r.End {
				return nil
			}
		}
	}
}

// Closed reports whether the underlying tunnel connection has terminated.
func (cl *Client) Closed() bool {
	cl.mu.Lock()
	defer cl.mu.Unlock()
	return cl.err != nil
}

// Close ends the tunnel.
func (cl *Client) Close() { cl.c.Close(websocket.StatusNormalClosure, "") }
