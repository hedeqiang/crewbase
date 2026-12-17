//go:build live

package live

import (
	"context"
	"net"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
	"github.com/hedeqiang/crewbase/providers/llm/openai"
)

// Observe the actual requests sent through the local adapter. Session IDs
// alone would not catch accidental injection of another room's history.
type observedLocal struct {
	llm.Adapter
	mu      sync.Mutex
	prompts []string
}

func (o *observedLocal) Stream(ctx context.Context, req llm.Request, onChunk func(llm.Chunk) error) (llm.Response, error) {
	var prompt strings.Builder
	prompt.WriteString(req.System)
	for _, m := range req.Messages {
		prompt.WriteString(m.Text())
	}
	o.mu.Lock()
	o.prompts = append(o.prompts, prompt.String())
	o.mu.Unlock()
	return o.Adapter.Stream(ctx, req, onChunk)
}

func localAgent(t *testing.T) (*imtest.Env, *agent.Agent, *observedLocal) {
	t.Helper()
	model, base := os.Getenv("CREWBASE_LOCAL_MODEL"), os.Getenv("CREWBASE_LOCAL_URL")
	var key string
	kind := "local"
	if os.Getenv("CREWBASE_TEST_MAGPIE") == "1" {
		kind = "gateway" // Unknown gateway prices must not be reported as free local inference.
		model = strings.TrimPrefix(toolModel, magpie.ProviderID+"/")
		base, key = magpie.DiscoverBaseURL()+"/v1", magpie.AppKey
	}
	if model == "" || base == "" {
		t.Skip("set CREWBASE_LOCAL_MODEL and CREWBASE_LOCAL_URL")
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !(u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()) {
		t.Fatal("CREWBASE_LOCAL_URL must point at a loopback model server")
	}
	e := imtest.New(t)
	for _, s := range []kernel.Spec{llm.Plugin, router.Plugin, agentloop.Plugin} {
		if _, err := e.Host.Load(s, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	const provider = "local-im"
	ad, err := openai.New(e.Host.Root(), openai.ProviderConfig{ID: provider, Kind: kind, BaseURL: base, APIKey: key, Models: []openai.ModelSpec{{ID: model}}})
	if err != nil {
		t.Fatal(err)
	}
	obs := &observedLocal{Adapter: ad}
	if err := kernel.Use[*llm.Registry](e.Host.Root(), llm.ServiceKey).Register(e.Host.Root(), obs); err != nil {
		t.Fatal(err)
	}
	a, err := e.Agents.Create(agent.Spec{Name: "Kai", Mode: agent.ModeReadOnly, Models: []llm.ModelRef{{Provider: provider, Model: model}}})
	if err != nil {
		t.Fatal(err)
	}
	return e, a, obs
}

// Run against a local OpenAI-compatible model with CREWBASE_LOCAL_MODEL
// and CREWBASE_LOCAL_URL (including /v1). Only the IM transport is simulated.
func TestLocalIM(t *testing.T) {
	state := t.TempDir()
	e, a, obs := localAgent(t)
	model := a.Spec().Models[0].Model
	f := imtest.NewFake()
	g, err := im.Start(e.Host.Root(), "test", im.Config{DefaultAgent: a.ID(), AllowUsers: []string{"tester"}, RelayReplies: true, RatePerMinute: 6000, StateDir: state}, func(*im.Gateway) (im.Transport, error) { return f, nil })
	if err != nil {
		t.Fatal(err)
	}
	var sessions []string
	agentloop.TurnStarted.Listen(e.Host.Root(), func(ev agentloop.TurnStartEvent) { sessions = append(sessions, ev.Session.ID()) })
	cases := []struct{ room, question, answer string }{
		{"one", "19 and 23", "42"},
		{"two", "16 and 15", "31"},
	}
	for i, tc := range cases {
		room := tc.room
		msg := im.Inbound{Chat: room, User: im.User{ID: "tester"}, Direct: true, MessageID: "101", Text: "/no_think Reply only with the sum of " + tc.question + " in digits."}
		g.Message(context.Background(), msg)
		// Duplicate the platform event with the same ID in the same room.
		g.Message(context.Background(), msg)
		if !agentloop.WaitIdle(a, 90*time.Second) {
			t.Fatal("model timeout")
		}
		imtest.Eventually(t, func() bool { return len(f.Posts()) >= 2*(i+1) })
		p := f.Posts()[2*i+1].Msg
		t.Logf("%s room %s: %s", model, room, p.Body)
		if p.Chat != room || !regexp.MustCompile(`\b`+tc.answer+`\b`).MatchString(p.Body) {
			t.Fatalf("unexpected result %+v", p)
		}
	}
	obs.mu.Lock()
	defer obs.mu.Unlock()
	if len(obs.prompts) != len(cases) {
		t.Fatalf("got %d model calls", len(obs.prompts))
	}
	for i, tc := range cases {
		if !strings.Contains(obs.prompts[i], tc.question) || strings.Contains(obs.prompts[i], cases[1-i].question) {
			t.Fatalf("incorrect context for %s", tc.room)
		}
	}
	if len(f.Posts()) != 4 || len(sessions) != 2 || sessions[0] == sessions[1] || sessions[0] == a.Spec().Session {
		t.Fatalf("sessions %v", sessions)
	}
}

// Two synthetic Feishu users with identical display names share a thread.
// Inspect actual model input, including the first follow-up after a restart.
func TestLocalFeishuMembers(t *testing.T) {
	state := t.TempDir()
	e, a, obs := localAgent(t)
	f := imtest.NewFake()
	cfg := im.Config{DefaultAgent: a.ID(), AllowUsers: []string{"one", "two", "other"}, ChatUsers: map[string][]string{"oc_a": {"one", "two"}, "oc_b": {"other"}}, RelayReplies: true, RatePerMinute: 6000, StateDir: state}
	load := func() *im.Gateway {
		_, err := e.Host.Load(kernel.Spec{Name: "members", Apply: func(c *kernel.Context) error {
			_, err := im.Start(c, "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return f, nil })
			return err
		}}, kernel.LoadOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return kernel.Use[*im.Gateway](e.Host.Root(), im.ServicePrefix+"feishu")
	}
	g := load()
	ask := func(id, user, q string) {
		g.Message(t.Context(), im.Inbound{Chat: "oc_a", Thread: "same", Direct: true, MessageID: id, User: im.User{ID: user, Name: "Sam"}, Text: "/no_think Sum in digits: " + q})
		if !agentloop.WaitIdle(a, 90*time.Second) {
			t.Fatal("model timeout")
		}
	}
	ask("denied", "other", "77 and 11")
	ask("first", "one", "18 and 27")
	ask("second", "two", "13 and 21")
	imtest.Eventually(t, func() bool { return len(f.Posts()) >= 4 })
	a.Pause()
	for _, user := range []string{"two", "one"} {
		g.Message(t.Context(), im.Inbound{Chat: "oc_a", Thread: "same", Direct: true, MessageID: "queued-" + user, User: im.User{ID: user, Name: "Sam"}, Text: "/no_think Sum in digits: 32 and 15 for " + user})
	}
	if len(a.Queue()) != 2 || len(f.Posts()) != 6 {
		t.Fatal("both messages must be accepted before revocation")
	}
	if !e.Host.Unload("members") {
		t.Fatal("unload")
	}
	// Retire one member while keeping them authorized in another room.
	cfg.ChatUsers = map[string][]string{"oc_a": {"one"}, "oc_b": {"other", "two"}}
	g = load()
	a.Resume()
	if !agentloop.WaitIdle(a, 90*time.Second) {
		t.Fatal("model timeout after reload")
	}
	imtest.Eventually(t, func() bool { return len(f.Posts()) >= 7 })
	ask("revoked", "two", "66 and 12")
	obs.mu.Lock()
	n := len(obs.prompts)
	obs.mu.Unlock()
	if n != 3 || len(f.Posts()) != 7 || len(g.DeliveryIssues()) != 0 {
		t.Fatal("revoked member reached the model or received a reply")
	}
	ask("third", "one", "24 and 12")
	imtest.Eventually(t, func() bool { return len(f.Posts()) >= 9 })
	obs.mu.Lock()
	defer obs.mu.Unlock()
	p := obs.prompts
	if len(p) != 4 || strings.Contains(strings.Join(p, "\n"), "32 and 15 for two") {
		t.Fatal("revoked input reached a model request")
	}
	if !strings.Contains(p[2], "32 and 15 for one") || !strings.Contains(p[2], "team chat (Feishu / Lark)") || !strings.Contains(p[3], "32 and 15 for one") {
		t.Fatal("authorized queued input lost its chat context")
	}
	if !strings.Contains(p[0], "18 and 27") || !strings.Contains(p[1], "13 and 21") || strings.Contains(p[1], "18 and 27") || !strings.Contains(p[2], "18 and 27") || strings.Contains(p[2], "13 and 21") {
		t.Fatal("unexpected cross-member context or lost history")
	}
}

// The fixture selects a harmless test tool and parks the real approval.
// Only an authorized continuation may reach the local model after reload.
func TestLocalIMParked(t *testing.T) {
	state := t.TempDir()
	e, a, obs := localAgent(t)
	root := e.Host.Root()
	f := imtest.NewFake()
	cfg := map[string]any{"defaultAgent": a.ID(), "stateDir": state, "allowUsers": []string{"one", "two"}, "approvals": false, "relayReplies": true}
	load := func() *im.Gateway {
		if _, err := e.Host.Load(imtest.Plugin("feishu", f), kernel.LoadOptions{Config: cfg}); err != nil {
			t.Fatal(err)
		}
		return kernel.Use[*im.Gateway](root, im.ServicePrefix+"feishu")
	}
	g := load()
	a.Pause()
	for _, user := range []string{"two", "one"} {
		g.Message(t.Context(), im.Inbound{User: im.User{ID: user, Name: "Sam"}, Chat: "room", Direct: true, MessageID: user, Text: "synthetic request"})
	}
	q := a.Queue()
	if len(q) != 2 {
		t.Fatal("expected two queued inputs")
	}
	for i, in := range q {
		if !a.Cancel(in.ID) {
			t.Fatal("fixture failed to take input")
		}
		ss, err := e.Agents.Sessions().Get(in.Session)
		if err != nil {
			t.Fatal(err)
		}
		call := tools.Call{Agent: a.ID(), Session: ss, ID: session.NewID("call"), OriginInput: in.ID, Name: "deploy", Args: []byte("{}")}
		done := make(chan tools.Execution, 1)
		go func() { done <- e.Tools.Run(t.Context(), root, call) }()
		req := e.WaitPending(1)[0]
		if req.Rememberable || !e.Tools.Park(a.ID()) || !imtest.Recv(t, (<-chan tools.Execution)(done)).Parked {
			t.Fatal("not parked")
		}
		e.Tools.Unpark(a.ID())
		if !e.Inbox.DecidePending(req, approval.Decision{Outcome: approval.OutcomeRejected, Message: "/no_think Say only OK."}) {
			t.Fatal("missing approval")
		}
		imtest.Eventually(t, func() bool { return len(a.Queue()) == 2 })
		if a.Queue()[1].OriginInput != q[i].ID {
			t.Fatal("wrong request")
		}
	}
	if !e.Host.Unload("imtest-feishu") {
		t.Fatal("unload")
	}
	cfg["allowUsers"] = []string{"one"}
	g = load()
	a.Resume()
	if !agentloop.WaitIdle(a, 90*time.Second) {
		t.Fatal("model timeout")
	}
	imtest.Eventually(t, func() bool { return len(f.Posts()) >= 3 })
	obs.mu.Lock()
	defer obs.mu.Unlock()
	if len(obs.prompts) != 1 || !strings.Contains(obs.prompts[0], "[Not approved]") || len(f.Posts()) != 3 || f.Posts()[2].Msg.ReplyTo != "one" || len(g.DeliveryIssues()) != 0 {
		t.Fatal("unexpected model invocation or destination")
	}
}
