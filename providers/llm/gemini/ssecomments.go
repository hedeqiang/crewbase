package gemini

import (
	"bufio"
	"io"
	"net/http"
	"strings"
)

// withoutSSEComments returns c with event-stream responses rid of comment
// lines (": keep-alive" from a proxy in front of the API): the SDK takes
// any line that is not "data:" for a broken chunk and ends the stream on
// it, losing the rest of the reply.
func withoutSSEComments(c *http.Client) *http.Client {
	if c == nil {
		c = http.DefaultClient
	}
	if _, ok := c.Transport.(sseCommentTransport); ok {
		return c
	}
	cc := *c
	base := cc.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	cc.Transport = sseCommentTransport{base}
	return &cc
}

type sseCommentTransport struct{ base http.RoundTripper }

func (t sseCommentTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(r)
	if err != nil || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return resp, err
	}
	resp.Body = &commentFilter{rc: resp.Body, br: bufio.NewReaderSize(resp.Body, 64<<10), lineStart: true, eventStart: true}
	return resp, nil
}

// commentFilter passes a body through without its comment lines (those
// that start with ':'). A comment that opens an event goes with the blank
// line closing it, since the SDK splits events at blank lines and would
// read what is left as part of the next one. Lines longer than its buffer
// pass through in pieces.
type commentFilter struct {
	rc         io.ReadCloser
	br         *bufio.Reader
	buf        []byte
	pending    []byte
	lineStart  bool // the next byte read starts a line
	eventStart bool // no line of the current event was passed on yet
	drop       bool // the current line is dropped
	skipBlank  bool // a comment opened this event: drop the blank line closing it
	err        error
}

func (f *commentFilter) Read(p []byte) (int, error) {
	for len(f.pending) == 0 {
		if f.err != nil {
			return 0, f.err
		}
		chunk, err := f.br.ReadSlice('\n')
		if err != nil && err != bufio.ErrBufferFull {
			f.err = err
		}
		if len(chunk) == 0 {
			continue
		}
		if f.lineStart {
			blank := chunk[0] == '\n' || (chunk[0] == '\r' && len(chunk) > 1 && chunk[1] == '\n')
			switch {
			case chunk[0] == ':':
				f.drop = true
				f.skipBlank = f.skipBlank || f.eventStart
			case blank && f.skipBlank:
				f.drop, f.skipBlank = true, false
			default:
				f.drop, f.skipBlank = false, false
				f.eventStart = blank
			}
		}
		f.lineStart = chunk[len(chunk)-1] == '\n'
		if !f.drop {
			f.buf = append(f.buf[:0], chunk...)
			f.pending = f.buf
		}
	}
	n := copy(p, f.pending)
	f.pending = f.pending[n:]
	return n, nil
}

func (f *commentFilter) Close() error { return f.rc.Close() }
