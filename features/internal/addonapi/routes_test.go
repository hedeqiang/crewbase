package addonapi

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

type fakeInstaller struct{ calls int }

func (*fakeInstaller) Status(context.Context) string          { return "ready" }
func (*fakeInstaller) Latest(context.Context) (string, error) { return "v2", nil }
func (s *fakeInstaller) Install(ctx context.Context, v string) (string, error) {
	s.calls++
	if d, ok := ctx.Deadline(); !ok || time.Until(d) > time.Minute || ctx.Err() != nil {
		return "", errors.New("install must have its own timeout")
	}
	if v == "bad" {
		return "partial", errors.New("unknown version")
	}
	return "installed " + v, nil
}

func TestSettingsRoutes(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	const token = "desktop-token-0123456789abcdef0123456789"
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": token}}); err != nil {
		t.Fatal(err)
	}
	g := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	s := &fakeInstaller{}
	Register(h.Root(), g, "/api/addon", time.Minute, s)
	for _, tc := range []struct {
		method, path, body string
		code               int
		want               string
	}{
		{"GET", "", "", 200, `"ready"`},
		{"GET", "/latest", "", 200, `{"version":"v2"}`},
		{"POST", "/install", `{"version":42}`, 400, "invalid JSON body"},
		{"POST", "/install", `{"version":"bad"}`, 400, "unknown version"},
		{"POST", "/install", `{"version":"v1"}`, 200, `"installed v1"`},
		{"POST", "/install", "", 200, `"installed "`},
	} {
		req := httptest.NewRequest(tc.method, "http://127.0.0.1/api/addon"+tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+token)
		ctx, cancel := context.WithCancel(req.Context())
		cancel() // closing the page must not cancel installation
		rec := httptest.NewRecorder()
		g.ServeHTTP(rec, req.WithContext(ctx))
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.want) || strings.Contains(rec.Body.String(), "partial") {
			t.Errorf("%+v: got %d %s", tc, rec.Code, rec.Body)
		}
	}
	if s.calls != 3 {
		t.Errorf("got %d installs, want 3", s.calls)
	}
}
