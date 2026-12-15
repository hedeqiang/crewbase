package agentloop_test

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

// scriptedEnv installs the mock script and tools before agents load, so a
// turn resumed while the host loads is scripted too.
func scriptedEnv(t *testing.T, root string, script func(*mock.Adapter) func(llm.Request) (llm.Response, error), reg func(*kernel.Context, *tools.Registry)) (*kernel.Host, *agent.Registry, *mock.Adapter) {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	load := func(s kernel.Spec, cfg map[string]any) {
		if _, err := h.Load(s, kernel.LoadOptions{Config: cfg}); err != nil {
			t.Fatal(err)
		}
	}
	load(session.Plugin, map[string]any{"dir": root + "/sessions"})
	load(prompt.Plugin, nil)
	load(tools.Plugin, nil)
	load(approval.Plugin, nil)
	load(approval.DesktopPlugin, nil)
	load(llm.Plugin, nil)
	load(mock.Plugin, map[string]any{"ids": []string{"claude-code", "codex"}})
	load(router.Plugin, nil)
	llms := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	ad, _ := llms.Get("claude-code")
	m := ad.(*mock.Adapter)
	m.Script = script(m)
	reg(h.Root(), kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey))
	load(agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"claude-code/default"}})
	load(agentloop.Plugin, nil)
	return h, kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey), m
}

func callResp(id, name, args string) llm.Response {
	return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
		{Type: "tool_call", ToolCall: &llm.ToolCall{ID: id, Name: name, Args: json.RawMessage(args)}}}}}
}

// After a restart, a read repeated after a change returns the stale
// pre-restart result instead of running again.
func TestResumedTurnRerunsCallsAfterAChange(t *testing.T) {
	root := t.TempDir()
	var note atomic.Value
	note.Store("v1")
	var reads atomic.Int32
	regTools := func(c *kernel.Context, r *tools.Registry) {
		r.Register(c, &tools.Tool{Name: "read_note", Category: "read", Description: "read the note",
			Execute: func(context.Context, tools.Call) (tools.Result, error) {
				reads.Add(1)
				return tools.Text("note=" + note.Load().(string)), nil
			}})
		r.Register(c, &tools.Tool{Name: "set_note", Category: "none", Description: "set the note",
			Execute: func(_ context.Context, call tools.Call) (tools.Result, error) {
				var a struct{ V string }
				_ = json.Unmarshal(call.Args, &a)
				note.Store(a.V)
				return tools.Text("ok"), nil
			}})
	}
	// host 1: read, then hang in the next model call until shutdown
	h1, agents1, m1 := scriptedEnv(t, root, func(m *mock.Adapter) func(llm.Request) (llm.Response, error) {
		n := 0
		return func(llm.Request) (llm.Response, error) {
			n++
			if n == 1 {
				m.SetDelay(time.Minute)
				return callResp("c1", "read_note", `{}`), nil
			}
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "x"), StopReason: "end"}, nil
		}
	}, regTools)
	a, err := agents1.Create(agent.Spec{Name: "Rae"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Enqueue(agent.Input{Text: "update the note"}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(m1.Requests()) < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if reads.Load() != 1 {
		t.Fatalf("reads = %d", reads.Load())
	}
	h1.Close()

	// host 2: the resumed turn sets the note, reads it again, then answers
	var mu sync.Mutex
	var seen []string
	_, agents2, _ := scriptedEnv(t, root, func(m *mock.Adapter) func(llm.Request) (llm.Response, error) {
		n := 0
		return func(req llm.Request) (llm.Response, error) {
			n++
			switch n {
			case 1:
				return callResp("c2", "set_note", `{"V":"v2"}`), nil
			case 2:
				return callResp("c3", "read_note", `{}`), nil
			default:
				last := req.Messages[len(req.Messages)-1]
				mu.Lock()
				for _, p := range last.Parts {
					if p.ToolResult != nil {
						seen = append(seen, p.ToolResult.Content)
					}
				}
				mu.Unlock()
				return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "done"), StopReason: "end"}, nil
			}
		}
	}, regTools)
	a2, _ := agents2.Get(a.ID())
	time.Sleep(50 * time.Millisecond)
	agentloop.WaitIdle(a2, 5*time.Second)
	mu.Lock()
	defer mu.Unlock()
	t.Logf("note now=%v, read_note executions=%d, result model saw for the re-read: %q", note.Load(), reads.Load(), seen)
	if note.Load() != "v2" {
		t.Fatalf("set_note did not run")
	}
	if len(seen) == 0 || !strings.Contains(strings.Join(seen, "|"), "note=v2") {
		t.Fatalf("BUG: after set_note(v2), read_note returned stale cached %q; executions=%d", seen, reads.Load())
	}
}
