package agentloop_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

// A restart while an approval card is open: the call never ran, so the turn
// goes on and the model may ask again. It is not blocked with "check
// whether it took effect", as a call that may have run is.
func TestRestartWithAnOpenApprovalContinues(t *testing.T) {
	root := t.TempDir()
	var runs atomic.Int32
	reg := func(c *kernel.Context, r *tools.Registry) {
		r.Register(c, &tools.Tool{Name: "ship", Category: "push", Description: "ship it",
			Execute: func(context.Context, tools.Call) (tools.Result, error) {
				runs.Add(1)
				return tools.Text("shipped"), nil
			}})
		tools.PreExecute.Use(c, func(ctx context.Context, d *tools.Decision, next kernel.Next[*tools.Decision, *tools.Decision]) (*tools.Decision, error) {
			d.RequireApproval("test")
			return next(ctx, d)
		})
	}
	h1, agents1, _ := scriptedEnv(t, root, func(*mock.Adapter) func(llm.Request) (llm.Response, error) {
		return func(llm.Request) (llm.Response, error) { return callResp("c1", "ship", `{}`), nil }
	}, reg)
	a, err := agents1.Create(agent.Spec{Name: "Rae"})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	if _, err := a.Enqueue(agent.Input{Text: "ship"}); err != nil {
		t.Fatal(err)
	}
	until := func(ss *session.Session, typ string) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			if _, ok := ss.Last(typ); ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("no", typ)
			}
		}
	}
	until(ss, session.TypeApprovalAsked)
	// Closing answers the card as cancelled. A killed process leaves
	// nothing after the question: cut the log there for the second host.
	copyRoot := cutAfter(t, root, ss.ID(), session.TypeApprovalAsked)
	h1.Close()

	var got atomic.Value
	_, agents2, _ := scriptedEnv(t, copyRoot, func(*mock.Adapter) func(llm.Request) (llm.Response, error) {
		return func(req llm.Request) (llm.Response, error) {
			for _, m := range req.Messages {
				for _, p := range m.Parts {
					if p.ToolResult != nil {
						got.Store(p.ToolResult.Content)
					}
				}
			}
			return llm.Response{Message: llm.TextMessage(llm.RoleAssistant, "ask again?"), StopReason: "end"}, nil
		}
	}, reg)
	ss2, err := agents2.Sessions().Get(ss.ID())
	if err != nil {
		t.Fatal(err)
	}
	until(ss2, session.TypeTurnEnd)
	e, _ := ss2.Last(session.TypeTurnEnd)
	var te agentloop.TurnEnd
	if e.Decode(&te) != nil || te.Status != "completed" {
		t.Fatalf("turn ended %+v", te)
	}
	if s, _ := got.Load().(string); !strings.Contains(s, "Not run: Crewbase restarted") {
		t.Fatalf("tool result %q", s)
	}
	if _, ok := ss2.Last(session.TypeApprovalDecided); !ok {
		t.Error("the question stays open in the log")
	}
	if runs.Load() != 0 {
		t.Fatal("the call ran without approval")
	}
}

// cutAfter copies a data directory with one session's log ending at the
// first event of type typ, as a killed process leaves it.
func cutAfter(t *testing.T, root, id, typ string) string {
	t.Helper()
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(root)); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dst, "sessions", id, "session.v1.jsonl")
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	i := strings.Index(string(b), `"`+typ+`"`)
	if i < 0 {
		t.Fatal("no", typ, "in the log")
	}
	end := i + strings.IndexByte(string(b[i:]), '\n') + 1
	if err := os.WriteFile(p, b[:end], 0o600); err != nil {
		t.Fatal(err)
	}
	return dst
}
