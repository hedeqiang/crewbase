package mcp_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/mcp"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func sleepingHTTP(t *testing.T, s *sdk.Server, scope string) *env {
	t.Helper()
	ts := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return s }, nil))
	t.Cleanup(func() { ts.CloseClientConnections(); ts.Close() })
	e := newEnv(t, nil)
	e.tools.SetTeamOf(func(string) string { return "red" })
	_, err := e.svc.Add(mcp.Server{Name: "lazy", Transport: mcp.TransportHTTP, URL: ts.URL, Scope: scope, Enabled: true, IdleSeconds: 1})
	if err != nil {
		t.Fatal(err)
	}
	e.waitState(t, "lazy", mcp.StateSleeping)
	return e
}

func TestWakeRechecksAccessBeforeDispatch(t *testing.T) {
	for _, change := range []string{"origin", "team", "connector", "filter", "definition"} {
		t.Run(change, func(t *testing.T) {
			t.Parallel()
			s := newTestServer(nil)
			var lists, calls atomic.Int32
			started, resume := make(chan struct{}), make(chan struct{})
			release := sync.OnceFunc(func() { close(resume) })
			defer release()
			s.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
				return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
					if method == "tools/list" && lists.Add(1) == 2 {
						close(started)
						select {
						case <-ctx.Done():
							return nil, ctx.Err()
						case <-resume:
						}
					}
					if method == "tools/call" {
						calls.Add(1)
					}
					return next(ctx, method, req)
				}
			})
			e := sleepingHTTP(t, s, "team:red")
			if change == "definition" {
				// Same name, different schema after a disconnect.
				addExtra(s, "echo")
			}
			var revoked atomic.Bool
			result := make(chan tools.Execution, 1)
			go func() {
				result <- e.tools.Run(t.Context(), e.h.Root(), tools.Call{
					Agent: "a", Name: "lazy__echo", Args: json.RawMessage(`{"text":"hello"}`),
					CheckAccess: func() bool { return !revoked.Load() },
				})
			}()
			select {
			case <-started:
			case <-time.After(5 * time.Second):
				t.Fatal("did not reach the wake handshake")
			}
			switch change {
			case "origin":
				revoked.Store(true)
			case "team":
				e.tools.SetTeamOf(func(string) string { return "blue" })
			case "connector":
				e.tools.SetConnectorsOf(func(string) ([]string, bool) { return nil, true })
			case "filter":
				if _, err := e.svc.Update("lazy", func(v *mcp.Server) {
					v.Tools = &mcp.ToolFilter{Exclude: []string{"echo"}}
				}); err != nil {
					t.Fatal(err)
				}
			}
			release()
			x := <-result
			if !x.Result.IsError || !strings.Contains(x.Result.Content, "changed") || calls.Load() != 0 {
				t.Fatalf("dispatched stale action: %+v, calls %d", x.Result, calls.Load())
			}
		})
	}
}

func TestSleepingProbeAndConcurrentFilterUseFreshList(t *testing.T) {
	t.Parallel()
	s := newTestServer(nil)
	var lists atomic.Int32
	s.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
		return func(ctx context.Context, method string, req sdk.Request) (sdk.Result, error) {
			if method == "tools/list" {
				lists.Add(1)
			}
			return next(ctx, method, req)
		}
	})
	e := sleepingHTTP(t, s, "")
	addExtra(s, "new")
	// Pause the install between registering the new tool and publishing the
	// snapshot. An overlapping filter update must not reuse the sleeping list.
	registered, resume := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(resume) })
	defer release()
	hold := sync.OnceFunc(func() { close(registered); <-resume })
	tools.Changed.Listen(e.h.Root(), func(struct{}) {
		if _, ok := e.tools.Get("", "lazy__new"); ok {
			hold()
		}
	})
	probed := make(chan error, 1)
	go func() {
		_, err := e.svc.ProbeNamed(t.Context(), "lazy")
		probed <- err
	}()
	select {
	case <-registered:
	case <-time.After(5 * time.Second):
		t.Fatal("probe did not refresh registrations")
	}
	updated := make(chan error, 1)
	go func() {
		_, err := e.svc.Update("lazy", func(v *mcp.Server) {
			v.Tools = &mcp.ToolFilter{Include: []string{"new"}}
		})
		updated <- err
	}()
	waitFor(t, "concurrent filter persisted", func() bool {
		b, err := os.ReadFile(filepath.Join(e.dir, "mcp.json"))
		return err == nil && strings.Contains(string(b), `"include"`)
	})
	release()
	if err := <-probed; err != nil {
		t.Fatal(err)
	}
	if err := <-updated; err != nil {
		t.Fatal(err)
	}
	if names := e.visible(""); len(names) != 1 || names[0] != "lazy__new" {
		t.Fatalf("filter installed a stale list: %v", names)
	}
	if x := e.call("", "lazy__new", "{}"); x.Result.IsError || x.Result.Content != "new" {
		t.Fatalf("new tool unavailable: %+v", x)
	}
	e.waitState(t, "lazy", mcp.StateSleeping)
	// The saved filter changes visibility, not the unfiltered catalog.
	e.h.Close()
	before := lists.Load()
	r := newEnv(t, map[string]any{"dir": e.dir})
	r.waitState(t, "lazy", mcp.StateSleeping)
	if names := r.visible(""); len(names) != 1 || names[0] != "lazy__new" || lists.Load() != before {
		t.Fatalf("restored wrong list or filter: %v", names)
	}
	r.h.Close()

	// A cold start with an expired list_changed catalog must refresh it,
	// even when no old tool has been invoked.
	path := filepath.Join(e.dir, "mcp-catalog", "lazy.json")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var catalog map[string]any
	if err := json.Unmarshal(b, &catalog); err != nil {
		t.Fatal(err)
	}
	catalog["Updated"] = time.Now().Add(-2 * time.Hour)
	b, err = json.Marshal(catalog)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	s.RemoveTools("new")
	fresh := newEnv(t, map[string]any{"dir": e.dir})
	fresh.waitState(t, "lazy", mcp.StateReady)
	if names := fresh.visible(""); len(names) != 0 || lists.Load() == before {
		t.Fatalf("stale catalog survived restart: %v", names)
	}
}
