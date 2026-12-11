package subagent_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/kernel"
)

// fake is a scriptable provider.
type fake struct {
	name string
	fn   func(ctx context.Context, req subagent.Request) (subagent.Result, error)
}

func (f *fake) Name() string { return f.name }
func (f *fake) Spawn(ctx context.Context, req subagent.Request) (subagent.Result, error) {
	if f.fn == nil {
		return subagent.Result{Output: f.name + ":" + req.Task}, nil
	}
	return f.fn(ctx, req)
}

func newHost(t *testing.T) *kernel.Host {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	return h
}

func TestNewServiceDefaults(t *testing.T) {
	got := subagent.NewService(subagent.Limits{}).Limits()
	want := subagent.Limits{MaxDepth: subagent.DefaultMaxDepth, MaxConcurrent: subagent.DefaultMaxConcurrent}
	if got != want {
		t.Fatalf("defaults %+v, want %+v", got, want)
	}
	if l := subagent.NewService(subagent.Limits{MaxDepth: 5, MaxConcurrent: 1}).Limits(); l.MaxDepth != 5 || l.MaxConcurrent != 1 {
		t.Fatalf("explicit limits %+v", l)
	}
}

func TestRegisterAndProviderSelection(t *testing.T) {
	h := newHost(t)
	s := subagent.NewService(subagent.Limits{})
	if _, ok := s.Provider(""); ok {
		t.Fatal("empty service has a default provider")
	}

	forkCtx := h.Root().Fork("")
	if err := s.Register(forkCtx, &fake{name: "fork"}); err != nil {
		t.Fatal(err)
	}
	if p, ok := s.Provider(""); !ok || p.Name() != "fork" {
		t.Fatal("first registered provider should be the default")
	}
	if err := s.Register(h.Root(), &fake{name: "fork"}); err == nil {
		t.Fatal("duplicate name accepted")
	}

	localCtx := h.Root().Fork("")
	if err := s.Register(localCtx, &fake{name: "local"}); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.Provider(""); p.Name() != "local" {
		t.Fatalf("\"local\" should win the default, got %s", p.Name())
	}
	if !reflect.DeepEqual(s.Providers(), []string{"fork", "local"}) {
		t.Fatalf("order %v", s.Providers())
	}
	if _, ok := s.Provider("acp"); ok {
		t.Fatal("unknown provider found")
	}

	// withdrawing a provider removes it with its context
	localCtx.Dispose()
	if !reflect.DeepEqual(s.Providers(), []string{"fork"}) {
		t.Fatalf("after dispose %v", s.Providers())
	}
	if p, _ := s.Provider(""); p.Name() != "fork" {
		t.Fatal("default should fall back to the first provider")
	}
	// the name is free again
	if err := s.Register(h.Root(), &fake{name: "local"}); err != nil {
		t.Fatal(err)
	}
}

func TestSpawnAdmission(t *testing.T) {
	h := newHost(t)
	s := subagent.NewService(subagent.Limits{MaxDepth: 2})
	var gotDepth int
	if err := s.Register(h.Root(), &fake{name: "local", fn: func(_ context.Context, req subagent.Request) (subagent.Result, error) {
		gotDepth = req.Depth
		return subagent.Result{Output: "ok"}, nil
	}}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if _, err := s.Spawn(ctx, "", subagent.Request{Parent: "a"}); !errors.Is(err, subagent.ErrEmptyTask) {
		t.Fatalf("empty task: %v", err)
	}
	if _, err := s.Spawn(ctx, "", subagent.Request{Parent: "a", Task: "t", Depth: 3}); !errors.Is(err, subagent.ErrDepthExceeded) {
		t.Fatalf("depth: %v", err)
	}
	if _, err := s.Spawn(ctx, "acp", subagent.Request{Parent: "a", Task: "t"}); !errors.Is(err, subagent.ErrNoProvider) {
		t.Fatalf("no provider: %v", err)
	}

	r, err := s.Spawn(ctx, "", subagent.Request{Parent: "a", Task: "t"})
	if err != nil || r.Output != "ok" || r.StopReason != subagent.StopCompleted {
		t.Fatalf("spawn: %+v %v", r, err)
	}
	if gotDepth != 1 {
		t.Fatalf("depth 0 should default to 1, provider saw %d", gotDepth)
	}
	if _, err := s.Spawn(ctx, "", subagent.Request{Parent: "a", Task: "t", Depth: 2}); err != nil {
		t.Fatalf("depth at the limit refused: %v", err)
	}
	if s.Active("a") != 0 {
		t.Fatalf("slot leaked: %d", s.Active("a"))
	}
}

func TestSpawnResultNormalisation(t *testing.T) {
	h := newHost(t)
	s := subagent.NewService(subagent.Limits{})
	boom := errors.New("boom")
	long := strings.Repeat("é", subagent.MaxDiagnostic) // 2 bytes each
	_ = s.Register(h.Root(), &fake{name: "fail", fn: func(context.Context, subagent.Request) (subagent.Result, error) {
		return subagent.Result{Diagnostic: long}, boom
	}})
	_ = s.Register(h.Root(), &fake{name: "explicit", fn: func(context.Context, subagent.Request) (subagent.Result, error) {
		return subagent.Result{StopReason: subagent.StopFailed, Output: "partial"}, nil
	}})
	_ = s.Register(h.Root(), &fake{name: "panic", fn: func(context.Context, subagent.Request) (subagent.Result, error) {
		panic("kaboom")
	}})
	ctx := context.Background()
	req := subagent.Request{ParentSession: "s1", Task: "t"}

	r, err := s.Spawn(ctx, "fail", req)
	if !errors.Is(err, boom) || r.StopReason != subagent.StopFailed {
		t.Fatalf("fail: %+v %v", r, err)
	}
	if len(r.Diagnostic) > subagent.MaxDiagnostic || !utf8.ValidString(r.Diagnostic) || !strings.HasSuffix(r.Diagnostic, "…") {
		t.Fatalf("diagnostic not bounded: %d bytes", len(r.Diagnostic))
	}

	if r, err := s.Spawn(ctx, "explicit", req); err != nil || r.StopReason != subagent.StopFailed || r.Output != "partial" {
		t.Fatalf("explicit stop reason overwritten: %+v %v", r, err)
	}

	r, err = s.Spawn(ctx, "panic", req)
	if err == nil || !strings.Contains(err.Error(), "kaboom") || r.StopReason != subagent.StopFailed {
		t.Fatalf("panic: %+v %v", r, err)
	}
	if s.Active("session:s1") != 0 {
		t.Fatal("slot leaked after panic")
	}
}

func TestSpawnConcurrencyPerParent(t *testing.T) {
	h := newHost(t)
	s := subagent.NewService(subagent.Limits{MaxConcurrent: 1})
	started := make(chan struct{})
	release := make(chan struct{})
	_ = s.Register(h.Root(), &fake{name: "local", fn: func(context.Context, subagent.Request) (subagent.Result, error) {
		started <- struct{}{}
		<-release
		return subagent.Result{}, nil
	}})
	ctx := context.Background()

	done := make(chan error, 1)
	go func() {
		_, err := s.Spawn(ctx, "", subagent.Request{Parent: "a", Task: "t"})
		done <- err
	}()
	<-started
	if s.Active("a") != 1 {
		t.Fatalf("active %d", s.Active("a"))
	}
	if _, err := s.Spawn(ctx, "", subagent.Request{Parent: "a", Task: "t2"}); !errors.Is(err, subagent.ErrBusy) {
		t.Fatalf("second child of a: %v", err)
	}
	// another parent has its own budget
	go func() { <-started }()
	other := make(chan error, 1)
	go func() {
		_, err := s.Spawn(ctx, "", subagent.Request{Parent: "b", Task: "t"})
		other <- err
	}()
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if err := <-other; err != nil {
		t.Fatal(err)
	}
	if s.Active("a") != 0 || s.Active("b") != 0 {
		t.Fatal("slots not released")
	}
}

func TestSpawnCancellationHoldsSlotUntilProviderReturns(t *testing.T) {
	h := newHost(t)
	s := subagent.NewService(subagent.Limits{MaxConcurrent: 1})
	stopped := make(chan struct{})
	providerExit := make(chan struct{})
	_ = s.Register(h.Root(), &fake{name: "local", fn: func(ctx context.Context, _ subagent.Request) (subagent.Result, error) {
		<-ctx.Done()
		close(stopped)
		<-providerExit // a slow shutdown
		return subagent.Result{}, ctx.Err()
	}})

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for s.Active("a") == 0 {
			time.Sleep(time.Millisecond)
		}
		cancel()
	}()
	r, err := s.Spawn(ctx, "", subagent.Request{Parent: "a", Task: "t"})
	if !errors.Is(err, context.Canceled) || r.StopReason != subagent.StopCancelled {
		t.Fatalf("cancel: %+v %v", r, err)
	}
	<-stopped
	if s.Active("a") != 1 {
		t.Fatal("slot released before the provider returned")
	}
	close(providerExit)
	deadline := time.Now().Add(5 * time.Second)
	for s.Active("a") != 0 {
		if time.Now().After(deadline) {
			t.Fatal("slot never released")
		}
		time.Sleep(time.Millisecond)
	}

	// an already cancelled context never reaches the provider
	_ = s.Register(h.Root(), &fake{name: "never", fn: func(context.Context, subagent.Request) (subagent.Result, error) {
		t.Error("provider called with a cancelled context")
		return subagent.Result{}, nil
	}})
	r, err = s.Spawn(ctx, "never", subagent.Request{Parent: "a", Task: "t"})
	if !errors.Is(err, context.Canceled) || r.StopReason != subagent.StopCancelled {
		t.Fatalf("pre-cancelled: %+v %v", r, err)
	}
	if s.Active("a") != 0 {
		t.Fatal("slot leaked on pre-cancelled spawn")
	}
}

func TestTruncate(t *testing.T) {
	cases := []struct {
		s    string
		n    int
		want string
	}{
		{"short", 10, "short"},
		{"exactly", 7, "exactly"},
		{"abcdefgh", 6, "abc…"}, // the ellipsis (3 bytes) counts toward n
		{"abcdefgh", 2, "…"},
		{"你好世界", 9, "你好…"},
		{"你好世界", 8, "你…"}, // backs off to a rune boundary
	}
	for _, c := range cases {
		got := subagent.Truncate(c.s, c.n)
		if got != c.want {
			t.Errorf("Truncate(%q, %d) = %q, want %q", c.s, c.n, got, c.want)
		}
		if len(c.s) > c.n && c.n >= len("…") && len(got) > c.n {
			t.Errorf("Truncate(%q, %d) is %d bytes", c.s, c.n, len(got))
		}
	}
}

func TestPlugin(t *testing.T) {
	h := newHost(t)
	if _, err := h.Load(subagent.Plugin, kernel.LoadOptions{Config: map[string]any{"maxDepth": 4}}); err != nil {
		t.Fatal(err)
	}
	s, ok := kernel.Lookup[*subagent.Service](h.Root(), subagent.ServiceKey)
	if !ok {
		t.Fatal("service missing")
	}
	if l := s.Limits(); l.MaxDepth != 4 || l.MaxConcurrent != subagent.DefaultMaxConcurrent {
		t.Fatalf("limits %+v", l)
	}
}
