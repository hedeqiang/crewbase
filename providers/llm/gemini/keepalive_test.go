package gemini

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

// A proxy in front of Gemini that sends SSE keep-alive comments.
func TestStreamSkipsKeepAliveComments(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, ": keep-alive\n\n")
		fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[{\"text\":\"Hi\"}]},\"finishReason\":\"STOP\"}]}\n\n")
	}))
	defer srv.Close()
	resp, err := newAdapter(srv.URL).Stream(context.Background(), llm.Request{Model: "gemini-2.5-pro",
		Messages: []llm.Message{llm.TextMessage(llm.RoleUser, "hi")}}, func(c llm.Chunk) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if got := resp.Message.Text(); got != "Hi" {
		t.Fatalf("text %q, want Hi", got)
	}
}

// The filter drops whole comment lines only, long data lines included.
func TestCommentFilterKeepsDataLines(t *testing.T) {
	long := "data: " + strings.Repeat("x", 200<<10) + "\n"
	in := ": keep-alive\n\n" + long + ":c\ndata: {}\n\n:tail-no-newline"
	f := &commentFilter{rc: io.NopCloser(strings.NewReader(in)), br: bufio.NewReaderSize(strings.NewReader(in), 64<<10), lineStart: true, eventStart: true}
	out, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	// the opening comment event goes whole; the comment inside an event
	// leaves the blank line that ends it
	if want := long + "data: {}\n\n"; string(out) != want {
		t.Fatalf("got %d bytes, want %d", len(out), len(want))
	}
}
