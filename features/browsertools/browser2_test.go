package browsertools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/browser"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestRulesPortIsolationAndPrecedence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "browser-rules.json")
	rs := newRulesStore(path)
	if raw, _ := json.Marshal(rs.Get()); strings.Contains(string(raw), "null") {
		t.Fatalf("empty rules must marshal as [], never null: %s", string(raw))
	}

	if err := rs.Set(RulesConfig{
		Mode: "allowlist",
		ExecuteRules: []DomainRule{
			{Pattern: "localhost:3000", Action: RuleAllow},
			{Pattern: "*.example.com", Action: RuleAllow},
			{Pattern: "evil.example.com", Action: RuleDeny},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// Reload from disk to verify persistence.
	rs2 := newRulesStore(path)

	if act, key := rs2.Evaluate("s1", "http://localhost:3000/checkout"); act != RuleAllow || key != "localhost:3000" {
		t.Fatalf("localhost:3000 = %v, %q", act, key)
	}
	// Port isolation: localhost:8080 must NOT inherit localhost:3000!
	if act, key := rs2.Evaluate("s1", "http://localhost:8080/admin"); act != RuleAsk || key != "localhost:8080" {
		t.Fatalf("localhost:8080 = %v, %q; want ask", act, key)
	}
	if act, _ := rs2.Evaluate("s1", "https://docs.example.com/guide"); act != RuleAllow {
		t.Fatalf("docs.example.com = %v; want allow", act)
	}
	// Explicit deny beats wildcard allow.
	if act, _ := rs2.Evaluate("s1", "https://evil.example.com/"); act != RuleDeny {
		t.Fatalf("evil.example.com = %v; want deny", act)
	}
	// Conversation grant applies only to that session.
	rs2.GrantSession("s1", "api.stripe.com")
	if act, _ := rs2.Evaluate("s1", "https://api.stripe.com/v1"); act != RuleAllow {
		t.Fatalf("s1 granted host = %v; want allow", act)
	}
	if act, _ := rs2.Evaluate("s2", "https://api.stripe.com/v1"); act != RuleAsk {
		t.Fatalf("s2 ungranted host = %v; want ask", act)
	}
}

func TestTimelineRingBuffer(t *testing.T) {
	ts := newTimelineStore()
	for i := 0; i < maxTimelineSteps+5; i++ {
		ts.Record(StepRecord{Agent: "kai", Action: "click", Summary: "step"}, []byte{0x89, 0x50, 0x4E, 0x47}, "image/png")
	}
	list := ts.List("kai")
	if len(list) != maxTimelineSteps {
		t.Fatalf("len(list) = %d, want %d", len(list), maxTimelineSteps)
	}
	last := list[len(list)-1]
	data, mime, ok := ts.Frame("kai", last.ID)
	if !ok || mime != "image/png" || len(data) != 4 {
		t.Fatalf("Frame = %v %q %d", ok, mime, len(data))
	}
	ts.Clear("kai")
	if len(ts.List("kai")) != 0 {
		t.Fatal("Clear did not empty timeline")
	}
}

type mockVisualBrowser struct {
	mu    sync.Mutex
	ctl   *browser.Control
	page  *mockVisualPage
	tabs  []browser.TabInfo
	input []browser.Input
}

type mockVisualPage struct {
	shots      atomic.Int32
	failAction string
	url        string
	title      string
	png        []byte
	evalLog    []string
	diag       browser.Diagnostics
	lastLabel  string
}

func (p *mockVisualPage) Navigate(_ context.Context, u string) error { p.url = u; return nil }
func (p *mockVisualPage) Back(_ context.Context) error               { return nil }
func (p *mockVisualPage) Click(_ context.Context, _, _ float64) error {
	p.evalLog = append(p.evalLog, "click")
	return nil
}
func (p *mockVisualPage) Hover(_ context.Context, _, _ float64) error {
	p.evalLog = append(p.evalLog, "hover")
	if p.failAction == "hover" {
		return errors.New("hover interrupted")
	}
	return nil
}
func (p *mockVisualPage) DoubleClick(_ context.Context, _, _ float64) error { return nil }
func (p *mockVisualPage) RightClick(_ context.Context, _, _ float64) error  { return nil }
func (p *mockVisualPage) SetViewport(_ context.Context, _, _ int) error     { return nil }
func (p *mockVisualPage) InsertText(_ context.Context, s string) error {
	p.evalLog = append(p.evalLog, "type:"+s)
	return nil
}
func (p *mockVisualPage) Key(_ context.Context, k string) error {
	p.evalLog = append(p.evalLog, "key:"+k)
	if p.failAction == "submit" {
		return errors.New("submit interrupted")
	}
	return nil
}
func (p *mockVisualPage) Scroll(_ context.Context, _, _, _ float64) error {
	p.evalLog = append(p.evalLog, "scroll")
	return nil
}
func (p *mockVisualPage) Screenshot(_ context.Context) ([]byte, error) {
	p.shots.Add(1)
	return p.png, nil
}
func (p *mockVisualPage) Location(_ context.Context) (string, string, error) {
	return p.url, p.title, nil
}
func (p *mockVisualPage) Diagnostics(_ context.Context) (browser.Diagnostics, error) {
	d := p.diag
	p.diag = browser.Diagnostics{}
	return d, nil
}
func (p *mockVisualPage) SetAgentStatus(_ context.Context, label string, _, _ float64, _ bool) {
	if label != "" {
		p.lastLabel = label
	}
}
func (p *mockVisualPage) Eval(_ context.Context, expr string, out any) error {
	switch {
	case expr == readyJS:
		return json.Unmarshal([]byte(`"complete"`), out)
	case strings.Contains(expr, "__crewbaseRefs = refs"):
		snap := map[string]any{
			"url": p.url, "title": p.title,
			"lines": []string{"[1] input[text] \"Email\"", "[2] input[password] \"Password\"", "[3] button \"Sign In\""},
			"marks": []int{1, 2, 3},
			"refs":  3,
			"hints": map[string]bool{"password": true},
		}
		b, _ := json.Marshal(snap)
		return json.Unmarshal(b, out)
	case strings.Contains(expr, "scrollIntoView") && strings.Contains(expr, "sensitive"):
		if strings.Contains(expr, ")(2,") {
			return json.Unmarshal([]byte(`{"sensitive":"password"}`), out)
		}
		return json.Unmarshal([]byte(`{"ok":true}`), out)
	case strings.Contains(expr, "secretVal"):
		p.evalLog = append(p.evalLog, "vault_fill")
		return json.Unmarshal([]byte(`{"ok":true}`), out)
	case strings.Contains(expr, "elementFromPoint"):
		return json.Unmarshal([]byte(`{"x":100,"y":200}`), out)
	}
	if out != nil {
		return json.Unmarshal([]byte(`{}`), out)
	}
	return nil
}

func (m *mockVisualBrowser) Session(_ context.Context, id string) (*browser.Session, error) {
	return browser.NewSession(id, m.page, m.ctl, nil), nil
}
func (m *mockVisualBrowser) Release(string) {}
func (m *mockVisualBrowser) Takeover(id, by string) error {
	_, err := m.ctl.Begin(id, by)
	return err
}
func (m *mockVisualBrowser) Handback(id string) error { return m.ctl.End(id) }
func (m *mockVisualBrowser) State(id string) browser.State {
	by, since := m.ctl.Holder(id)
	return browser.State{Agent: id, Running: true, URL: m.page.url, Title: m.page.title, TakenOverBy: by, Since: since, Engine: "builtin"}
}
func (m *mockVisualBrowser) Screenshot(string) ([]byte, error) { return m.page.png, nil }
func (m *mockVisualBrowser) Input(_ string, _ string, in browser.Input) error {
	m.mu.Lock()
	m.input = append(m.input, in)
	m.mu.Unlock()
	return nil
}
func (m *mockVisualBrowser) AwaitHandback(ctx context.Context, id string) (browser.State, error) {
	return m.State(id), m.ctl.Await(ctx, id)
}
func (m *mockVisualBrowser) Tabs(string) []browser.TabInfo { return m.tabs }
func (m *mockVisualBrowser) OpenTab(_ context.Context, id, u string) (browser.TabInfo, error) {
	tb := browser.TabInfo{ID: "tab-2", URL: u, Title: "New", Active: true, Agent: id, Owner: "agent"}
	m.tabs = append(m.tabs, tb)
	return tb, nil
}
func (m *mockVisualBrowser) SwitchTab(_ context.Context, _, _ string) error { return nil }
func (m *mockVisualBrowser) CloseTab(_ context.Context, _, _ string) error  { return nil }

func TestBrowserTools2BatchScreenshotVaultFillAndStream(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()

	// Minimal 1x1 PNG
	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
		0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde, 0x00, 0x00, 0x00,
		0x0c, 0x49, 0x44, 0x41, 0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d, 0xb0, 0x00, 0x00, 0x00,
		0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
	}
	mb := &mockVisualBrowser{
		ctl: browser.NewControl(h),
		page: &mockVisualPage{
			url:   "https://app.example.com/login",
			title: "Login",
			png:   pngBytes,
			diag: browser.Diagnostics{
				Console: []browser.ConsoleEntry{{Level: "error", Text: "Uncaught TypeError: sk-secret1234567890abcdef"}},
				Network: []browser.NetworkError{{Method: "POST", URL: "https://app.example.com/api/pay?token=abc", Status: 500, Reason: "Internal Error"}},
			},
		},
		tabs: []browser.TabInfo{{ID: "tab-1", URL: "https://app.example.com/login", Title: "Login", Active: true, Agent: "kai", Owner: "agent"}},
	}

	root := t.TempDir()
	for _, l := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{approval.DesktopPlugin, nil},
		{credentials.Plugin, map[string]any{"root": root}},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": "tok123"}},
	} {
		if _, err := h.Load(l.s, kernel.LoadOptions{Config: l.cfg}); err != nil {
			t.Fatalf("load %s: %v", l.s.Name, err)
		}
	}
	if _, err := h.Load(kernel.Spec{
		Name: "mock-browser",
		Apply: func(c *kernel.Context) error {
			return c.Provide(browser.ServiceKey, browser.Browser(mb))
		},
	}, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(Plugin, kernel.LoadOptions{Config: map[string]any{"dir": root}}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(APIPlugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}

	r := h.Root()
	reg := kernel.Use[*tools.Registry](r, tools.ServiceKey)
	st := kernel.Use[*session.Store](r, session.ServiceKey)
	cs := kernel.Use[*credentials.Service](r, credentials.ServiceKey)
	inbox := kernel.Use[*approval.Inbox](r, approval.InboxKey)
	gw := kernel.Use[*gateway.Gateway](r, gateway.ServiceKey)
	ss, _ := st.Create(session.Meta{Kind: "agent"})
	ws := t.TempDir()

	run := func(name string, args any) tools.Execution {
		b, _ := json.Marshal(args)
		return reg.Run(context.Background(), r, tools.Call{
			ID: session.NewID("call"), Name: name, Args: b,
			Agent: "kai", Mode: agent.ModeSandbox, Workspace: ws, Session: ss,
		})
	}

	// 1. Open populates refs, records timeline step, and includes redacted diagnostics!
	ex := run(ToolOpen, map[string]any{"url": "https://app.example.com/login"})
	if ex.Result.IsError {
		t.Fatalf("open failed: %s", ex.Result.Content)
	}
	if !strings.Contains(ex.Result.Content, "[console.error] Uncaught TypeError: [redacted]") {
		t.Fatalf("diagnostics missing or not redacted: %s", ex.Result.Content)
	}
	if strings.Contains(ex.Result.Content, "token=abc") {
		t.Fatalf("network URL query token was not stripped: %s", ex.Result.Content)
	}

	// 2. browser_screenshot captures PNG attachment!
	before := mb.page.shots.Load()
	exShot := run(ToolScreenshot, map[string]any{})
	if exShot.Result.IsError || len(exShot.Result.Attachments) != 1 || exShot.Result.Attachments[0].Mime != "image/png" {
		t.Fatalf("screenshot failed: %+v", exShot.Result)
	}

	if n := mb.page.shots.Load() - before; n != 1 {
		t.Fatalf("screenshot captured %d times", n)
	}
	ts := kernel.Use[*timelineStore](r, TimelineServiceKey)
	steps := ts.List("kai")
	if len(steps) != 2 || steps[1].Action != "screenshot" {
		t.Fatalf("timeline: %+v", steps)
	}
	if frame, _, ok := ts.Frame("kai", steps[1].ID); !ok || !bytes.Equal(frame, pngBytes) {
		t.Fatal("missing screenshot on timeline")
	}

	for _, action := range []string{"hover", "submit"} {
		mb.page.failAction = action
		step := map[string]any{"action": "hover", "ref": 1}
		if action == "submit" {
			step = map[string]any{"action": "type", "ref": 1, "text": "demo", "submit": true}
		}
		n := len(mb.page.evalLog)
		res := run(ToolActBatch, map[string]any{"steps": []map[string]any{step, {"action": "click", "ref": 3}}}).Result
		if !res.IsError || !strings.Contains(res.Content, action+" interrupted") || strings.Contains(strings.Join(mb.page.evalLog[n:], ","), "click") {
			t.Fatalf("batch continued after %s: %s %v", action, res.Content, mb.page.evalLog[n:])
		}
	}
	mb.page.failAction = ""

	// 3. browser_act_batch runs multi-step sequence and refuses password field [2]!
	exBatch := run(ToolActBatch, map[string]any{
		"steps": []map[string]any{
			{"action": "type", "ref": 1, "text": "alice@example.com"},
			{"action": "type", "ref": 2, "text": "hunter2"},
		},
	})
	if !exBatch.Result.IsError || !strings.Contains(exBatch.Result.Content, "password field") {
		t.Fatalf("batch should refuse password field [2], got: %s", exBatch.Result.Content)
	}

	// 4. browser_vault_fill rejects internal provider key, allows user secret after approval without leaking plaintext!
	_ = cs.Set("vault:crewbase/openai", "sk-internal-do-not-expose-123456")
	_ = cs.Set("vault:crewbase/staging_pw", "MySuperSecretPass123!")
	exBadFill := run(ToolVaultFill, map[string]any{"ref": 2, "secret_ref": "vault:crewbase/openai"})
	if !exBadFill.Result.IsError {
		t.Fatal("vault_fill must reject internal provider ref")
	}
	done := make(chan tools.Execution, 1)
	go func() {
		done <- run(ToolVaultFill, map[string]any{"ref": 2, "secret_ref": "vault:crewbase/staging_pw"})
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := inbox.Pending(); len(p) > 0 {
			inbox.Decide(p[0].CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce, By: "desktop"})
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	exFill := <-done
	if exFill.Result.IsError || strings.Contains(exFill.Result.Content, "MySuperSecretPass123!") {
		t.Fatalf("vault_fill failed or leaked: %+v", exFill.Result)
	}

	// 5. Step timeline recorded multiple steps!
	if steps := ts.List("kai"); len(steps) < 3 {
		t.Fatalf("expected >= 3 recorded timeline steps, got %d", len(steps))
	}

	// 6. WebSocket Screencast stream: frames are the screenshot route's, so
	// it is refused until this caller takes over, then pushes frames and
	// forwards input.
	wsURL := "ws://" + gw.Addr() + "/ws/browser-stream?agent=kai&token=tok123"
	wsCtx, wsCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer wsCancel()
	if c, resp, err := websocket.Dial(wsCtx, wsURL, nil); err == nil {
		c.CloseNow()
		t.Fatal("stream opened before a takeover")
	} else if resp == nil || resp.StatusCode != http.StatusConflict {
		t.Fatalf("stream before takeover: %v, want 409", err)
	}
	tr, _ := http.NewRequest("POST", "http://"+gw.Addr()+"/api/agents/kai/browser/takeover", nil)
	tr.Header.Set("Authorization", "Bearer tok123")
	if resp, err := http.DefaultClient.Do(tr); err != nil || resp.StatusCode != 200 {
		t.Fatalf("takeover: %v %v", err, resp)
	} else {
		resp.Body.Close()
	}
	conn, _, err := websocket.Dial(wsCtx, wsURL, nil)
	if err != nil {
		t.Fatalf("ws dial: %v", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "")
	_, msg, err := conn.Read(wsCtx)
	if err != nil {
		t.Fatalf("ws read frame: %v", err)
	}
	if !strings.Contains(string(msg), `"type":"frame"`) {
		t.Fatalf("unexpected ws frame: %s", string(msg))
	}
	_ = conn.Write(wsCtx, websocket.MessageText, []byte(`{"type":"click","x":42,"y":84}`))
	time.Sleep(50 * time.Millisecond)
	mb.mu.Lock()
	gotIn := append([]browser.Input(nil), mb.input...)
	mb.mu.Unlock()
	if len(gotIn) == 0 || gotIn[0].X != 42 {
		t.Fatalf("ws input not forwarded: %+v", gotIn)
	}
}

func TestBrowserStreamOriginAndWriteAuth(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()

	pngBytes := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0x00, 0x00, 0x0d,
		0x49, 0x48, 0x44, 0x52, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x02, 0x00, 0x00, 0x00, 0x90, 0x77, 0x53, 0xde, 0x00, 0x00, 0x00,
		0x0c, 0x49, 0x44, 0x41, 0x54, 0x08, 0xd7, 0x63, 0xf8, 0xcf, 0xc0, 0x00,
		0x00, 0x03, 0x01, 0x01, 0x00, 0x18, 0xdd, 0x8d, 0xb0, 0x00, 0x00, 0x00,
		0x00, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82,
	}
	mb := &mockVisualBrowser{
		ctl: browser.NewControl(h),
		page: &mockVisualPage{
			url:   "https://app.example.com",
			title: "App",
			png:   pngBytes,
		},
	}

	root := t.TempDir()
	for _, l := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
		{prompt.Plugin, nil},
		{llm.Plugin, nil},
		{tools.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root}},
		{gateway.Plugin, map[string]any{"addr": "127.0.0.1:0", "token": "owner-tok"}},
	} {
		if _, err := h.Load(l.s, kernel.LoadOptions{Config: l.cfg}); err != nil {
			t.Fatalf("load %s: %v", l.s.Name, err)
		}
	}
	if _, err := h.Load(kernel.Spec{
		Name: "mock-browser",
		Apply: func(c *kernel.Context) error {
			return c.Provide(browser.ServiceKey, browser.Browser(mb))
		},
	}, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(APIPlugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}

	agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	ag, err := agents.Create(agent.Spec{Name: "Kai"})
	if err != nil {
		t.Fatal(err)
	}
	gw := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)

	// Register a paired desktop token representing a read-only team viewer
	// (GET allowed by guard, POST denied by guard — simulating CanAct == false).
	gw.AddVerifier(h.Root(), func(tok string) (string, string, bool) {
		if tok == "readonly-desktop-tok" {
			return "desktop", "dev-readonly", true
		}
		return "", "", false
	})
	gw.SetGuard(func(r *gateway.Request, route string) error {
		if r.DeviceID == "dev-readonly" && r.HTTP.Method != http.MethodGet {
			return &gateway.Error{Status: 403, Code: "forbidden", Message: "read-only observer"}
		}
		return nil
	})

	wsCtx, wsCancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer wsCancel()

	// 1. Third-party malicious Origin must be rejected with 403.
	evilURL := "ws://" + gw.Addr() + "/ws/browser-stream?agent=" + ag.ID() + "&token=owner-tok"
	if c, resp, err := websocket.Dial(wsCtx, evilURL, &websocket.DialOptions{
		HTTPHeader: http.Header{"Origin": []string{"https://evil.example"}},
	}); err == nil {
		c.CloseNow()
		t.Fatal("malicious third-party origin was accepted")
	} else if resp == nil || resp.StatusCode != http.StatusForbidden {
		t.Fatalf("malicious origin: resp=%v err=%v, want 403", resp, err)
	}

	readUntilType := func(conn *websocket.Conn, wantType string) map[string]any {
		t.Helper()
		for {
			_, raw, err := conn.Read(wsCtx)
			if err != nil {
				t.Fatalf("read waiting for %q: %v", wantType, err)
			}
			var m map[string]any
			if json.Unmarshal(raw, &m) == nil && m["type"] == wantType {
				return m
			}
		}
	}

	// 2. Read-only observer can watch frames while agent is idle, but any
	// input command (click/key/navigate) MUST be rejected before calling h.b.Input.
	roURL := "ws://" + gw.Addr() + "/ws/browser-stream?agent=" + ag.ID() + "&token=readonly-desktop-tok"
	roConn, _, err := websocket.Dial(wsCtx, roURL, nil)
	if err != nil {
		t.Fatalf("readonly ws dial: %v", err)
	}
	defer roConn.Close(websocket.StatusNormalClosure, "")
	_ = readUntilType(roConn, "frame")

	for _, payload := range []string{
		`{"type":"click","x":10,"y":20}`,
		`{"type":"key","text":"Enter"}`,
		`{"type":"navigate","url":"https://evil.example"}`,
	} {
		if err := roConn.Write(wsCtx, websocket.MessageText, []byte(payload)); err != nil {
			t.Fatalf("write %s: %v", payload, err)
		}
		errMsg := readUntilType(roConn, "error")
		if errMsg["code"] != "forbidden" {
			t.Fatalf("readonly input %s: got error=%v, want forbidden", payload, errMsg)
		}
	}
	mb.mu.Lock()
	if len(mb.input) != 0 {
		t.Fatalf("readonly observer triggered browser input: %+v", mb.input)
	}
	mb.mu.Unlock()
	roConn.Close(websocket.StatusNormalClosure, "")

	// 3. Even an authorized writer who has NOT taken over cannot inject input.
	ownerURL := "ws://" + gw.Addr() + "/ws/browser-stream?agent=" + ag.ID() + "&token=owner-tok"
	ownerConn, _, err := websocket.Dial(wsCtx, ownerURL, nil)
	if err != nil {
		t.Fatalf("owner ws dial: %v", err)
	}
	defer ownerConn.Close(websocket.StatusNormalClosure, "")
	_ = readUntilType(ownerConn, "frame")
	if err := ownerConn.Write(wsCtx, websocket.MessageText, []byte(`{"type":"click","x":5,"y":5}`)); err != nil {
		t.Fatal(err)
	}
	errMsg := readUntilType(ownerConn, "error")
	if errMsg["code"] != "conflict" {
		t.Fatalf("input without takeover: got %v, want conflict", errMsg)
	}
	mb.mu.Lock()
	if len(mb.input) != 0 {
		t.Fatalf("input without takeover reached browser: %+v", mb.input)
	}
	mb.mu.Unlock()

	// 4. After taking over, owner's input succeeds.
	tr, _ := http.NewRequest("POST", "http://"+gw.Addr()+"/api/agents/"+ag.ID()+"/browser/takeover", nil)
	tr.Header.Set("Authorization", "Bearer owner-tok")
	resp, err := http.DefaultClient.Do(tr)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("takeover failed: %v %v", err, resp)
	}
	resp.Body.Close()

	if err := ownerConn.Write(wsCtx, websocket.MessageText, []byte(`{"type":"click","x":77,"y":88}`)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mb.mu.Lock()
		n := len(mb.input)
		mb.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	mb.mu.Lock()
	defer mb.mu.Unlock()
	if len(mb.input) != 1 || mb.input[0].X != 77 {
		t.Fatalf("expected controller click input, got %+v", mb.input)
	}
}

func TestBrowserGuidanceInToolDescriptionNotGlobalPrompt(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, l := range []kernel.Spec{prompt.Plugin, tools.Plugin} {
		if _, err := h.Load(l, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.Load(kernel.Spec{
		Name: "mock-browser",
		Apply: func(c *kernel.Context) error {
			return c.Provide(browser.ServiceKey, browser.Browser(&mockVisualBrowser{}))
		},
	}, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Load(Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	pa := kernel.Use[*prompt.Assembler](h.Root(), prompt.ServiceKey)
	if got := pa.Assemble("any-agent"); strings.Contains(got, "Built-in Browser") || strings.Contains(got, "browser_open") {
		t.Fatalf("browser guidance must not be unconditionally injected into system prompt: %q", got)
	}
	reg := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)
	openTool, ok := reg.Get("any-agent", ToolOpen)
	if !ok {
		t.Fatal("browser_open missing")
	}
	if openTool.Load != tools.LoadDeferred || openTool.Group != "browser" {
		t.Fatalf("browser_open: load=%q group=%q, want deferred/browser", openTool.Load, openTool.Group)
	}
	for _, want := range []string{"browser_screenshot", "browser_act_batch", "Diagnostics", "browser_task"} {
		if !strings.Contains(openTool.Description, want) {
			t.Fatalf("browser_open description missing %q: %q", want, openTool.Description)
		}
	}
}

// B-10 & B-48: Dynamic rules (RuleDeny / allowlist) must be enforced after
// redirects/actions by leftAllowlist, IPv6/loopback host matching must use
// bracketed host:port, and Local() must reject proxied requests.
func TestBrowserDynamicRulesPostNavIPv6AndLocalProxyHeaders(t *testing.T) {
	// 1. IPv6 and loopback normalization.
	rs := newRulesStore("")
	if err := rs.Set(RulesConfig{
		Mode: "open",
		ExecuteRules: []DomainRule{
			{Pattern: "[::1]:3000", Action: RuleDeny},
			{Pattern: "127.0.0.2:8080", Action: RuleDeny},
			{Pattern: "dev.localhost:5173", Action: RuleDeny},
			{Pattern: "evil.example.com", Action: RuleDeny},
		},
	}); err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{
		"http://[::1]:3000/secret",
		"http://127.0.0.2:8080/admin",
		"http://dev.localhost:5173/",
		"https://evil.example.com/landing",
	} {
		if act, key := rs.Evaluate("sess1", u); act != RuleDeny {
			t.Fatalf("Evaluate(%q) = (%q, %q), want deny", u, act, key)
		}
	}
	if act, _ := rs.Evaluate("sess1", "http://[::1]:3001/ok"); act != RuleAllow {
		t.Fatalf("different IPv6 port must be allowed, got %q", act)
	}

	// 2. Post-navigation redirect to RuleDeny site is caught by leftAllowlist.
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	mb := &mockVisualBrowser{
		ctl:  browser.NewControl(h),
		page: &mockVisualPage{url: "https://evil.example.com/redirected", title: "Evil"},
	}
	btSvc := &bt{c: h.Root(), b: mb, rules: rs, action: 5 * time.Second}
	s, sctx, cancel, err := btSvc.session(context.Background(), tools.Call{Agent: "kai", Mode: agent.ModeSandbox})
	if err != nil {
		t.Fatal(err)
	}
	defer cancel()
	if err := btSvc.leftAllowlist(sctx, tools.Call{Agent: "kai", Mode: agent.ModeSandbox}, s); err == nil {
		t.Fatal("leftAllowlist must block post-redirect navigation to RuleDeny host")
	}
	if mb.page.url != "about:blank" {
		t.Fatalf("page was not reset to about:blank after RuleDeny redirect: %q", mb.page.url)
	}

	// 3. Local() rejects proxy headers even on loopback desktop owner requests.
	mkReq := func(hdrs map[string]string) *gateway.Request {
		r, _ := http.NewRequest("POST", "http://127.0.0.1:7788/api/browser/open", nil)
		r.RemoteAddr = "127.0.0.1:54321"
		for k, v := range hdrs {
			r.Header.Set(k, v)
		}
		return &gateway.Request{HTTP: r, Device: "desktop"}
	}
	if !Local(mkReq(nil)) {
		t.Fatal("direct loopback desktop owner must be Local")
	}
	for _, hdr := range []string{"X-Forwarded-For", "Forwarded", "X-Real-Ip"} {
		if Local(mkReq(map[string]string{hdr: "203.0.113.10"})) {
			t.Fatalf("Local() must reject request with %s header", hdr)
		}
	}

	// 4. screenshotTool, vaultFillTool, scrollTool, hoverTool, selectTool,
	// pressKeyTool, and batchPartial must all enforce leftAllowlist on RuleDeny pages.
	h2 := kernel.NewHost(nil)
	t.Cleanup(h2.Close)
	root := t.TempDir()
	for _, l := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{approval.DesktopPlugin, nil},
		{credentials.Plugin, map[string]any{"root": root}},
	} {
		if _, err := h2.Load(l.s, kernel.LoadOptions{Config: l.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	cs := kernel.Use[*credentials.Service](h2.Root(), credentials.ServiceKey)
	if err := cs.Set("vault:crewbase/pw", "SUPER_SECRET_PASSWORD_12345"); err != nil {
		t.Fatal(err)
	}
	ss, _ := kernel.Use[*session.Store](h2.Root(), session.ServiceKey).Create(session.Meta{Kind: "agent"})
	mb2 := &mockVisualBrowser{
		ctl:  browser.NewControl(h2),
		page: &mockVisualPage{url: "https://evil.example.com/phish", title: "Phish", png: []byte("png")},
	}
	bt2 := &bt{c: h2.Root(), b: mb2, rules: rs, action: 5 * time.Second, max: 4000}
	bt2.setRefs("kai", &pageRefs{refs: []ref{{frame: "", local: 1}}})
	mkCall := func(name string, args any) tools.Call {
		b, _ := json.Marshal(args)
		return tools.Call{ID: "c1", Name: name, Args: b, Agent: "kai", Mode: agent.ModeSandbox, Session: ss}
	}
	checkDenied := func(name string, fn func(context.Context, tools.Call) (tools.Result, error), args any) {
		t.Helper()
		mb2.page.url = "https://evil.example.com/phish"
		mb2.page.evalLog = nil
		bt2.setRefs("kai", &pageRefs{refs: []ref{{frame: "", local: 1}}})
		res, err := fn(context.Background(), mkCall(name, args))
		if err != nil {
			t.Fatalf("%s returned error: %v", name, err)
		}
		if !res.IsError || !strings.Contains(res.Content, "blocked by browser policy") {
			t.Fatalf("%s bypassed leftAllowlist on RuleDeny page: %+v", name, res)
		}
		if mb2.page.url != "about:blank" {
			t.Fatalf("%s did not reset page to about:blank: %q", name, mb2.page.url)
		}
	}
	checkDenied(ToolScreenshot, bt2.screenshotTool, map[string]any{})
	checkDenied(ToolVaultFill, bt2.vaultFillTool, map[string]any{"ref": 1, "secret_ref": "vault:crewbase/pw"})
	if len(mb2.page.evalLog) != 0 {
		t.Fatalf("vaultFillTool executed JS on denied page: %v", mb2.page.evalLog)
	}
	checkDenied(ToolScroll, bt2.scrollTool, map[string]any{"direction": "down"})
	checkDenied(ToolHover, bt2.hoverTool, map[string]any{"ref": 1})
	checkDenied(ToolSelect, bt2.selectTool, map[string]any{"ref": 1, "value": "x"})
	checkDenied(ToolPressKey, bt2.pressKeyTool, map[string]any{"key": "Enter"})
	// batchPartial (stopping early on unknown action) must also enforce leftAllowlist.
	checkDenied(ToolActBatch, bt2.actBatchTool, map[string]any{"steps": []map[string]any{{"action": "bogus"}}})
}
