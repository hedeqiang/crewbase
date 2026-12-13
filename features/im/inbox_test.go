package im_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"

	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
)

func TestInboxConcurrentRedeliveryAndRestart(t *testing.T) {
	e := imtest.New(t)
	a := e.Agent("Kai")
	dir := t.TempDir()
	cfg := map[string]any{"stateDir": dir, "defaultAgent": a.ID(), "ratePerMinute": 6000}
	f, g := start(t, e, cfg)
	msg := im.Inbound{User: im.User{ID: "u-ada"}, Chat: "room", MessageID: "same", Text: "hello", Direct: true}
	var wg sync.WaitGroup
	for range 24 {
		wg.Go(func() { g.Message(context.Background(), msg) })
	}
	wg.Wait()
	if len(a.Queue()) != 1 || len(f.Posts()) != 1 {
		t.Fatalf("queued %d acked %d", len(a.Queue()), len(f.Posts()))
	}
	// Simulate the crash window with only the pre-append reservation on disk.
	p := filepath.Join(dir, "im-fake-threads.json")
	snapshot, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if !e.Host.Unload("imtest-fake") {
		t.Fatal("unload")
	}
	if err = os.WriteFile(p, snapshot, 0600); err != nil {
		t.Fatal(err)
	}
	f, g = start(t, e, cfg)
	g.Message(context.Background(), msg)
	if len(a.Queue()) != 1 || len(f.Posts()) != 0 {
		t.Fatal("replayed after restart")
	}
	msg.Chat = "elsewhere"
	g.Message(context.Background(), msg)
	if len(a.Queue()) != 2 || len(f.Posts()) != 1 {
		t.Fatal("suppressed a different room")
	}
	if !e.Host.Unload("imtest-fake") {
		t.Fatal("unload")
	}
	_, g = start(t, e, cfg)
	g.Message(context.Background(), msg)
	if len(a.Queue()) != 2 {
		t.Fatal("replayed after clean restart")
	}
}

func TestInboxUnloggedReservationMayRetry(t *testing.T) {
	e := imtest.New(t)
	a := e.Agent("Kai")
	dir := t.TempDir()
	b, err := json.Marshal([]any{map[string]any{"id": "old", "agent": a.ID(), "session": a.Spec().Session, "chat": "room", "receipts": []any{map[string]string{"message": "m1", "input": "never-queued"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "im-fake-threads.json"), b, 0600); err != nil {
		t.Fatal(err)
	}
	_, g := start(t, e, map[string]any{"stateDir": dir})
	in := im.Inbound{User: im.User{ID: "u-ada"}, Chat: "room", MessageID: "m1", Text: "@kai hi", Direct: true}
	g.Message(context.Background(), in)
	g.Message(context.Background(), in)
	if len(a.Queue()) != 1 {
		t.Fatal(a.Queue())
	}
}

func TestInboxUnavailableStateDoesNotAcknowledgeSuccess(t *testing.T) {
	e := imtest.New(t)
	a := e.Agent("Kai")
	path := filepath.Join(t.TempDir(), "state")
	f, g := start(t, e, map[string]any{"stateDir": path})
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	in := im.Inbound{User: im.User{ID: "u-ada"}, Chat: "room", MessageID: "m1", Text: "@kai test"}
	g.Message(context.Background(), in)
	if len(a.Queue()) != 0 || len(f.Posts()) != 1 || f.Posts()[0].Msg.Body != "没能把消息交给 Kai，请稍后再试。" {
		t.Fatal("acknowledged without persistent state")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	g.Message(context.Background(), in)
	if len(a.Queue()) != 1 {
		t.Fatal("failed acceptance suppressed retry")
	}
}

func TestGatewayRetiresInboundHandlersBeforeReload(t *testing.T) {
	dir := t.TempDir()
	e := imtest.New(t)
	a := e.Agent("Kai")
	cfg := map[string]any{"stateDir": dir, "defaultAgent": a.ID()}
	_, old := start(t, e, cfg)
	in := im.Inbound{Chat: "room", MessageID: "first", Direct: true, Text: "hello", User: im.User{ID: "u-ada"}}
	old.Message(t.Context(), in)
	handler := &waitingInbound{Events: old, started: make(chan struct{}), stopped: make(chan struct{})}
	old.DispatchMessage(handler, in)
	imtest.Recv(t, (<-chan struct{})(handler.started))
	if !e.Host.Unload("imtest-fake") {
		t.Fatal("unload")
	}
	select {
	case <-handler.stopped:
	default:
		t.Fatal("dispatch outlived gateway")
	}
	data, err := os.ReadFile(filepath.Join(dir, "im-fake-threads.json"))
	if err != nil || strings.Contains(string(data), `"input":`) || !strings.Contains(string(data), `"message":"first"`) {
		t.Fatal("incomplete shutdown snapshot", err)
	}
	cfg["allowUsers"] = []string{"new-user"}
	_, current := start(t, e, cfg)
	in.MessageID = "second"
	old.Message(t.Context(), in)
	current.Message(t.Context(), in)
	if len(a.Queue()) != 1 {
		t.Fatal("retired user queued after reload")
	}
	if toast := old.Action(t.Context(), im.Action{User: in.User, Value: im.ActionValue("token", im.VerbAllow)}); !strings.Contains(toast, "停用") {
		t.Fatal(toast)
	}
}

type waitingInbound struct {
	im.Events
	started, stopped chan struct{}
}

func (w *waitingInbound) Message(ctx context.Context, _ im.Inbound) {
	close(w.started)
	<-ctx.Done()
	close(w.stopped)
}

// Load the driver before the gateway, just as the desktop does. Both the
// queue and the gateway bindings must survive reconstruction from disk.
func TestRestoredIMQueueRechecksGatewayBeforeModel(t *testing.T) {
	for _, tc := range []struct{ name, user string }{
		{"authorized", "ada"}, {"revoked", "different"}, {"disabled", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			load := func() (*kernel.Host, *agent.Registry) {
				h := kernel.NewHost(nil)
				for _, item := range []struct {
					spec kernel.Spec
					cfg  map[string]any
				}{
					{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
					{prompt.Plugin, nil}, {tools.Plugin, nil}, {llm.Plugin, nil},
					{mock.Plugin, map[string]any{"ids": []string{"local"}}},
					{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"local/default"}}},
				} {
					if _, err := h.Load(item.spec, kernel.LoadOptions{Config: item.cfg}); err != nil {
						t.Fatal(err)
					}
				}
				return h, kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
			}
			h, r := load()
			a, err := r.Create(agent.Spec{Name: "Kai"})
			if err != nil {
				t.Fatal(err)
			}
			cfg := im.Config{AllowUsers: []string{"ada"}, DefaultAgent: a.ID(), StateDir: root, RelayReplies: true}
			g, err := im.Start(h.Root(), "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return imtest.NewFake(), nil })
			if err != nil {
				t.Fatal(err)
			}
			g.Message(t.Context(), im.Inbound{User: im.User{ID: "ada", Name: "Sam"}, Direct: true, Chat: "room", MessageID: "first", Text: "from the queue"})
			q := a.Queue()
			if len(q) != 1 {
				t.Fatal(q)
			}
			h.Close()

			h, r = load()
			defer h.Close()
			a, ok := r.Get(a.ID())
			if !ok || len(a.Queue()) != 1 {
				t.Fatal("lost restored input")
			}
			transport := imtest.NewFake()
			cfg.AllowUsers = []string{tc.user}
			if tc.user != "" {
				// A pending plugin activates during profile load after the loop.
				_, err = h.Load(kernel.Spec{Name: "late-im", Inject: []string{agentloop.SentRequestsKey}, Apply: func(c *kernel.Context) error {
					_, err := im.Start(c, "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return transport, nil })
					return err
				}}, kernel.LoadOptions{})
				if err != nil {
					t.Fatal(err)
				}
			}
			if err := h.ApplyEntries([]kernel.Entry{{Name: agentloop.Plugin.Name}}); err != nil {
				t.Fatal(err)
			}
			if !agentloop.WaitIdle(a, 3*time.Second) {
				t.Fatal("queue stuck")
			}
			ad, _ := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey).Get("local")
			reqs := ad.(*mock.Adapter).Requests()
			ss, err := r.Sessions().Get(q[0].Session)
			if err != nil {
				t.Fatal(err)
			}
			if tc.user == "ada" {
				imtest.Eventually(t, func() bool { return len(transport.Posts()) == 1 })
				if len(reqs) != 1 || !strings.Contains(reqs[0].System, "team chat (Feishu / Lark)") {
					t.Fatal("lost authorized request")
				}
			} else {
				_, notice := ss.Last(session.TypeNotice)
				_, message := ss.Last(session.TypeUserMessage)
				if len(reqs) != 0 || !notice || message {
					t.Fatal("unauthorized restored input was not rejected before model history")
				}
			}
		})
	}
}
