package gateway

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const testTok = "desktop-token-0123456789abcdef0123456789"

func testGateway(routes ...*Route) *Gateway {
	g := &Gateway{tokens: map[string]string{testTok: "desktop"}, hub: NewHub()}
	g.routes = routes
	return g
}

func TestBodyTimeoutBySize(t *testing.T) {
	if d := bodyTimeout(DefaultMaxBody); d != bodyReadTimeout {
		t.Fatalf("default body: %v", d)
	}
	if d := bodyTimeout(64 << 20); d <= bodyReadTimeout || d > maxBodyTimeout {
		t.Fatalf("upload body: %v", d)
	}
	if d := bodyTimeout(1 << 40); d != maxBodyTimeout {
		t.Fatalf("huge body: %v", d)
	}
}

// A body that trickles in is cut off with 408; a handler that runs long
// after its body arrived is not cancelled by that deadline.
func TestRequestBodyDeadline(t *testing.T) {
	old := bodyReadTimeout
	bodyReadTimeout = 300 * time.Millisecond
	t.Cleanup(func() { bodyReadTimeout = old })
	longDone := make(chan error, 1)
	g := testGateway(
		&Route{Method: "POST", Path: "/api/slow", Handle: func(context.Context, *Request) (any, error) { return nil, nil }},
		&Route{Method: "POST", Path: "/api/long", Handle: func(ctx context.Context, _ *Request) (any, error) {
			select {
			case <-ctx.Done():
				longDone <- ctx.Err()
			case <-time.After(3 * bodyReadTimeout):
				longDone <- nil
			}
			return nil, nil
		}},
	)
	srv := httptest.NewServer(g)
	defer srv.Close()

	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "POST /api/slow HTTP/1.1\r\nHost: 127.0.0.1\r\nAuthorization: Bearer %s\r\nContent-Length: 100\r\n\r\n{\"a\":", testTok)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	start := time.Now()
	status, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(status, "408") {
		t.Fatalf("slow body answered %q", status)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("slow body held for %v", took)
	}

	req, _ := http.NewRequest("POST", srv.URL+"/api/long", strings.NewReader(`{"x":1}`))
	req.Header.Set("Authorization", "Bearer "+testTok)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Fatalf("long handler: %d", resp.StatusCode)
	}
	if err := <-longDone; err != nil {
		t.Fatalf("long handler cancelled: %v", err)
	}
}

type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadlines []time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(t time.Time) error {
	d.deadlines = append(d.deadlines, t)
	return nil
}

func TestResponseWritesRenewDeadline(t *testing.T) {
	big := strings.Repeat("x", 64<<10)
	g := testGateway(&Route{Method: "GET", Path: "/api/big", Handle: func(context.Context, *Request) (any, error) {
		return &Blob{Name: "a.bin", Mime: "application/octet-stream", Content: strings.NewReader(big)}, nil
	}})
	rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	req := httptest.NewRequest("GET", "/api/big", nil)
	req.Header.Set("Authorization", "Bearer "+testTok)
	g.ServeHTTP(rec, req)
	if rec.Code != 200 || rec.Body.Len() != len(big) {
		t.Fatalf("download: %d %d", rec.Code, rec.Body.Len())
	}
	if len(rec.deadlines) < 2 {
		t.Fatalf("write deadline set %d times", len(rec.deadlines))
	}
	for _, d := range rec.deadlines {
		if until := time.Until(d); until <= 0 || until > writeTimeout {
			t.Fatalf("deadline %v away", until)
		}
	}
}
