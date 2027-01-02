package addonupdates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/features/agentdocs"
	"github.com/hedeqiang/crewbase/features/catalog"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/plugins"
	"github.com/hedeqiang/crewbase/features/skills"
	"github.com/hedeqiang/crewbase/kernel"
)

type fakePlugins struct {
	mu          sync.Mutex
	updates     []plugins.PluginUpdate
	updatesErr  error
	updateErr   map[string]error
	updateDelay time.Duration
	checkDelay  time.Duration
	inFlight    *atomic.Int32
	maxInFlight *atomic.Int32
}

func (f *fakePlugins) track() func() {
	if f.inFlight == nil {
		return func() {}
	}
	cur := f.inFlight.Add(1)
	for {
		prev := f.maxInFlight.Load()
		if cur <= prev || f.maxInFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	return func() { f.inFlight.Add(-1) }
}

func (f *fakePlugins) Updates(_ context.Context) ([]plugins.PluginUpdate, error) {
	done := f.track()
	defer done()
	if f.checkDelay > 0 {
		time.Sleep(f.checkDelay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]plugins.PluginUpdate(nil), f.updates...), f.updatesErr
}

func (f *fakePlugins) Update(_ context.Context, name string) (plugins.Installed, error) {
	done := f.track()
	defer done()
	if f.updateDelay > 0 {
		time.Sleep(f.updateDelay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.updateErr[name]; err != nil {
		return plugins.Installed{}, err
	}
	return plugins.Installed{Name: name, Version: "2.0.0"}, nil
}

type fakeCatalog struct {
	mu          sync.Mutex
	updates     []catalog.SkillUpdate
	updatesErr  error
	updateErr   map[string]error
	updateDelay time.Duration
	inFlight    *atomic.Int32
	maxInFlight *atomic.Int32
}

func (f *fakeCatalog) track() func() {
	if f.inFlight == nil {
		return func() {}
	}
	cur := f.inFlight.Add(1)
	for {
		prev := f.maxInFlight.Load()
		if cur <= prev || f.maxInFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	return func() { f.inFlight.Add(-1) }
}

func (f *fakeCatalog) SkillUpdates(_ context.Context) ([]catalog.SkillUpdate, error) {
	done := f.track()
	defer done()
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]catalog.SkillUpdate(nil), f.updates...), f.updatesErr
}

func (f *fakeCatalog) UpdateSkill(_ context.Context, agentID, folder string) (skills.Skill, error) {
	done := f.track()
	defer done()
	if f.updateDelay > 0 {
		time.Sleep(f.updateDelay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.updateErr[agentID+":"+folder]; err != nil {
		return skills.Skill{}, err
	}
	return skills.Skill{Name: folder}, nil
}

type fakeDocs struct {
	mu          sync.Mutex
	localStatus agentdocs.LocalStatus
	checkErr    error
	updateErr   error
	updateCalls int
}

func (f *fakeDocs) CheckLocal(_ context.Context) (agentdocs.LocalStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.localStatus, f.checkErr
}

func (f *fakeDocs) UpdateLocal(_ context.Context) (agentdocs.Status, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.updateCalls++
	if f.updateErr != nil {
		return agentdocs.Status{}, f.updateErr
	}
	return agentdocs.Status{}, nil
}

type recHub struct {
	mu     sync.Mutex
	events []map[string]any
}

func (h *recHub) Publish(_ string, v any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if m, ok := v.(map[string]any); ok {
		h.events = append(h.events, m)
	}
}

func (h *recHub) count() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.events)
}

func newTestService(t *testing.T, pb pluginBackend, sb skillBackend, ab appBackend) (*Service, *recHub) {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	if pb != nil {
		if err := h.Root().Provide(plugins.ServiceKey, pb); err != nil {
			t.Fatal(err)
		}
	}
	if sb != nil {
		if err := h.Root().Provide(catalog.ServiceKey, sb); err != nil {
			t.Fatal(err)
		}
	}
	if ab != nil {
		if err := h.Root().Provide(agentdocs.ServiceKey, ab); err != nil {
			t.Fatal(err)
		}
	}
	hub := &recHub{}
	return &Service{c: h.Root(), hub: hub, state: State{Items: []Item{}}}, hub
}

func TestCheckOrderingPartialErrorAndAppAutoUpdate(t *testing.T) {
	fp := &fakePlugins{
		updates: []plugins.PluginUpdate{
			{Name: "z-plug", Current: "1.0.0", Latest: "1.1.0"},
			{Name: "a-plug", Current: "0.1.0", Latest: "0.2.0", NewPermissions: []string{"network"}},
		},
	}
	fc := &fakeCatalog{
		updates: []catalog.SkillUpdate{
			{Name: "s-beta", Agent: "a1", Title: "Beta Skill"},
		},
		updatesErr: errors.New("github rate limited"),
	}
	fd := &fakeDocs{
		localStatus: agentdocs.LocalStatus{Update: &agentdocs.Release{Tag: "v1.2.3"}},
	}

	svc, hub := newTestService(t, fp, fc, fd)
	st := svc.Check(context.Background())

	if st.Checked.IsZero() {
		t.Fatal("expected non-zero Checked timestamp")
	}
	if !strings.Contains(st.Error, "github rate limited") {
		t.Fatalf("expected partial error recorded, got %q", st.Error)
	}
	// Plugins come before skills, sorted alphabetically by Name within each kind.
	if len(st.Items) != 3 {
		t.Fatalf("len(Items) = %d, want 3: %+v", len(st.Items), st.Items)
	}
	if st.Items[0].Kind != KindPlugin || st.Items[0].ID != "a-plug" ||
		st.Items[1].Kind != KindPlugin || st.Items[1].ID != "z-plug" ||
		st.Items[2].Kind != KindSkill || st.Items[2].ID != "s-beta" {
		t.Fatalf("unexpected ordering: %+v", st.Items)
	}
	if fd.updateCalls != 1 {
		t.Fatalf("expected docs auto-update once, got %d", fd.updateCalls)
	}
	if hub.count() != 1 {
		t.Fatalf("expected 1 hub publish, got %d", hub.count())
	}

	// Mutating returned State().Items must not corrupt internal state.
	st.Items[0].Name = "mutated"
	if got := svc.State().Items[0].Name; got != "a-plug" {
		t.Fatalf("State() did not return a defensive copy: got %q", got)
	}
}

func TestUpdateErrorRollbackAndStateConsistency(t *testing.T) {
	fp := &fakePlugins{
		updates: []plugins.PluginUpdate{
			{Name: "p-fail", Current: "1.0.0", Latest: "2.0.0"},
			{Name: "p-ok", Current: "1.0.0", Latest: "2.0.0"},
		},
		updateErr: map[string]error{
			"p-fail": errors.New("checksum mismatch"),
		},
	}
	fc := &fakeCatalog{
		updates: []catalog.SkillUpdate{
			{Name: "shared-skill", Agent: "agent-a", Title: "Shared"},
			{Name: "shared-skill", Agent: "agent-b", Title: "Shared"},
		},
		updateErr: map[string]error{
			"agent-b:shared-skill": errors.New("disk full"),
		},
	}
	fd := &fakeDocs{}

	svc, hub := newTestService(t, fp, fc, fd)
	svc.Check(context.Background())
	beforePub := hub.count()

	// Failed plugin update must NOT drop item or publish removal.
	if _, err := svc.Update(context.Background(), UpdateRequest{Kind: KindPlugin, ID: "p-fail"}); err == nil {
		t.Fatal("expected error for failing plugin update")
	}
	if len(svc.State().Items) != 4 || hub.count() != beforePub {
		t.Fatalf("failed plugin update mutated state or published: items=%d pubs=%d", len(svc.State().Items), hub.count())
	}

	// Failed skill update preserves state.
	if _, err := svc.Update(context.Background(), UpdateRequest{Kind: KindSkill, ID: "shared-skill", Agent: "agent-b"}); err == nil {
		t.Fatal("expected error for failing skill update")
	}
	if len(svc.State().Items) != 4 {
		t.Fatalf("failed skill update mutated state: %+v", svc.State().Items)
	}

	// Invalid kind and unknown app return errors without mutating state.
	if _, err := svc.Update(context.Background(), UpdateRequest{Kind: "bogus", ID: "x"}); err == nil {
		t.Fatal("expected error for invalid kind")
	}
	if _, err := svc.Update(context.Background(), UpdateRequest{Kind: KindApp, ID: "other-app"}); err == nil {
		t.Fatal("expected error for unknown app")
	}

	// Successful skill update removes ONLY agent-a's item, preserving agent-b's.
	if _, err := svc.Update(context.Background(), UpdateRequest{Kind: KindSkill, ID: "shared-skill", Agent: "agent-a"}); err != nil {
		t.Fatalf("update agent-a skill: %v", err)
	}
	items := svc.State().Items
	if len(items) != 3 {
		t.Fatalf("expected 3 items remaining, got %+v", items)
	}
	for _, it := range items {
		if it.Kind == KindSkill && it.Agent == "agent-a" {
			t.Fatalf("agent-a skill should have been removed: %+v", items)
		}
	}
	foundB := false
	for _, it := range items {
		if it.Kind == KindSkill && it.ID == "shared-skill" && it.Agent == "agent-b" {
			foundB = true
		}
	}
	if !foundB {
		t.Fatalf("agent-b skill was accidentally dropped: %+v", items)
	}

	// Valid app update invokes docs backend.
	if _, err := svc.Update(context.Background(), UpdateRequest{Kind: KindApp, ID: "open-agent-docs"}); err != nil {
		t.Fatalf("app update failed: %v", err)
	}
	if fd.updateCalls != 1 {
		t.Fatalf("expected 1 UpdateLocal call, got %d", fd.updateCalls)
	}
}

func TestUpdateUnavailableBackends(t *testing.T) {
	svc, _ := newTestService(t, nil, nil, nil)
	for _, req := range []UpdateRequest{
		{Kind: KindPlugin, ID: "p1"},
		{Kind: KindSkill, ID: "s1", Agent: "a1"},
		{Kind: KindApp, ID: "open-agent-docs"},
	} {
		if _, err := svc.Update(context.Background(), req); err == nil {
			t.Fatalf("expected error when backend unavailable for %+v", req)
		}
	}
}

func TestConcurrentCheckAndUpdateSerialized(t *testing.T) {
	var inFlight, maxInFlight atomic.Int32
	fp := &fakePlugins{
		updates: []plugins.PluginUpdate{
			{Name: "p1", Current: "1.0.0", Latest: "2.0.0"},
			{Name: "p2", Current: "1.0.0", Latest: "2.0.0"},
		},
		checkDelay:  20 * time.Millisecond,
		updateDelay: 20 * time.Millisecond,
		inFlight:    &inFlight,
		maxInFlight: &maxInFlight,
	}
	fc := &fakeCatalog{
		updates: []catalog.SkillUpdate{
			{Name: "s1", Agent: "a1", Title: "S1"},
		},
		updateDelay: 15 * time.Millisecond,
		inFlight:    &inFlight,
		maxInFlight: &maxInFlight,
	}

	svc, _ := newTestService(t, fp, fc, nil)
	svc.Check(context.Background())

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			st := svc.Check(context.Background())
			if st.Checked.IsZero() {
				t.Error("concurrent Check returned zero Checked")
			}
		}()
	}
	for _, req := range []UpdateRequest{
		{Kind: KindPlugin, ID: "p1"},
		{Kind: KindSkill, ID: "s1", Agent: "a1"},
	} {
		wg.Add(1)
		go func(r UpdateRequest) {
			defer wg.Done()
			if _, err := svc.Update(context.Background(), r); err != nil {
				t.Errorf("concurrent Update %+v: %v", r, err)
			}
		}(req)
	}
	// Concurrent readers while busy lock is held.
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				_ = svc.State()
				time.Sleep(5 * time.Millisecond)
			}
		}()
	}
	wg.Wait()

	if got := maxInFlight.Load(); got != 1 {
		t.Fatalf("expected busy mutex to serialize Check/Update (maxInFlight=1), got %d", got)
	}
}

func TestPluginHTTPRoutes(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()

	const tok = "addon-updates-test-token-1234567890"
	addr := make(chan string, 1)
	gateway.Listening.Listen(h.Root(), func(a string) { addr <- a })
	if _, err := h.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": tok}}); err != nil {
		t.Fatal(err)
	}
	fp := &fakePlugins{
		updates: []plugins.PluginUpdate{{Name: "demo", Current: "1.0.0", Latest: "1.2.0"}},
	}
	if err := h.Root().Provide(plugins.ServiceKey, fp); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}

	base := "http://" + <-addr
	call := func(method, path string, body any) (int, map[string]any) {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req, _ := http.NewRequest(method, base+path, &buf)
		req.Header.Set("Authorization", "Bearer "+tok)
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(resp.Body).Decode(&out)
		return resp.StatusCode, out
	}

	code, st := call("POST", "/api/addons/updates/check", nil)
	if code != 200 || len(st["items"].([]any)) != 1 {
		t.Fatalf("check: code=%d body=%v", code, st)
	}
	code, st = call("GET", "/api/addons/updates", nil)
	if code != 200 || len(st["items"].([]any)) != 1 {
		t.Fatalf("get: code=%d body=%v", code, st)
	}
	code, _ = call("POST", "/api/addons/update", UpdateRequest{Kind: "invalid", ID: "demo"})
	if code != 400 {
		t.Fatalf("invalid update kind: code=%d, want 400", code)
	}
	code, out := call("POST", "/api/addons/update", UpdateRequest{Kind: KindPlugin, ID: "demo"})
	if code != 200 {
		t.Fatalf("valid update: code=%d body=%v", code, out)
	}
	stateMap := out["state"].(map[string]any)
	if len(stateMap["items"].([]any)) != 0 {
		t.Fatalf("expected item removed after update: %v", stateMap)
	}
}

type panickingPlugins struct {
	fakePlugins
}

func (p *panickingPlugins) Update(context.Context, string) (plugins.Installed, error) {
	panic("boom")
}

func TestCancelledCheckPreservesStateAndUpdateUnlocksOnPanic(t *testing.T) {
	fp := &fakePlugins{
		updates: []plugins.PluginUpdate{{Name: "p1", Current: "1.0.0", Latest: "2.0.0"}},
	}
	svc, _ := newTestService(t, fp, nil, nil)
	st := svc.Check(context.Background())
	if len(st.Items) != 1 {
		t.Fatalf("expected 1 item, got %+v", st)
	}

	// Cancelled Check must NOT overwrite valid cached state with an empty list.
	fp.mu.Lock()
	fp.updates = nil
	fp.mu.Unlock()
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	got := svc.Check(cctx)
	if len(got.Items) != 1 || got.Items[0].ID != "p1" {
		t.Fatalf("cancelled Check overwrote existing state: %+v", got)
	}

	// Panic inside Update must still unlock s.busy so subsequent calls do not deadlock.
	pp := &panickingPlugins{}
	svc2, _ := newTestService(t, pp, nil, nil)
	func() {
		defer func() { _ = recover() }()
		_, _ = svc2.Update(context.Background(), UpdateRequest{Kind: KindPlugin, ID: "x"})
	}()
	done := make(chan struct{})
	go func() {
		_ = svc2.Check(context.Background())
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("s.busy deadlocked after Update panic")
	}
}
