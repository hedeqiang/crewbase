//go:build live

package live

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/browsertools"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/rules"
	"github.com/hedeqiang/crewbase/features/runmode"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/browser/chrome"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
)

// Use a throwaway profile, a local page and the production rules engine.
// Never grant a model access to any other URL or action.
func TestMagpieAssistantBrowser(t *testing.T) {
	models := os.Getenv("CREWBASE_MAGPIE_TEST_MODELS")
	if models == "" {
		t.Skip("provide a Magpie model")
	}
	var writes atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.Method == "POST" && r.URL.Path == "/approve" {
			writes.Add(1)
			fmt.Fprint(w, "<h1>Saved OAK91</h1>")
			return
		}
		fmt.Fprint(w, `<form method="post" action="/approve"><button>Save sample</button></form>`)
	}))
	defer srv.Close()
	e := imtest.New(t)
	e.Host.Unload("imtest-tools")
	for _, s := range []kernel.Spec{llm.Plugin, magpie.Plugin, router.Plugin, agentloop.Plugin, rules.Plugin, runmode.Plugin, chrome.Plugin, browsertools.Plugin} {
		cfg := map[string]any{"dir": t.TempDir(), "allowHosts": []string{"127.0.0.1"}}
		if _, err := e.Host.Load(s, kernel.LoadOptions{Config: cfg}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := e.Agents.Create(agent.Spec{Name: "Mine", Kind: agent.KindAssistant, Mode: agent.ModeAsk, Models: []llm.ModelRef{{Provider: "magpie", Model: strings.Split(models, ",")[0]}}, ToolSearch: "never"})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	e.Tools.Restrict(e.Host.Root(), func(name string) bool {
		return name == browsertools.ToolOpen || name == browsertools.ToolClick || name == browsertools.ToolSnapshot
	})
	tools.Guard.Listen(e.Host.Root(), func(_ context.Context, d *tools.Decision) (string, bool) {
		if d.Call.Name == browsertools.ToolOpen && d.Call.String("url") != srv.URL+"/" {
			return "outside fixture", true
		}
		return "", false
	})
	run := func(name, args, mode string) tools.Execution {
		return e.Tools.Run(t.Context(), e.Host.Root(), tools.Call{ID: session.NewID("browser"), Name: name, Session: ss, Agent: a.ID(), Workspace: a.Workspace(), Mode: mode, Args: []byte(args)})
	}
	if x := run(browsertools.ToolOpen, fmt.Sprintf(`{"url":%q}`, srv.URL+"/"), agent.ModeAsk); x.Result.IsError {
		t.Fatal(x.Result.Content)
	}
	if x := run(browsertools.ToolClick, `{"ref":1}`, agent.ModeReadOnly); !x.Denied {
		t.Fatal("click in read-only mode")
	}
	ch := make(chan tools.Execution, 1)
	go func() { ch <- run(browsertools.ToolClick, `{"ref":1}`, agent.ModeAsk) }()
	review := func(p approval.Request, outcome approval.Outcome) {
		if p.Agent != a.ID() || p.Tool != browsertools.ToolClick || p.Rememberable || p.Session != ss.ID() || !strings.Contains(p.Summary, srv.URL) || !strings.Contains(p.Summary, "Save sample") {
			t.Fatal(p)
		}
		if writes.Load() != 0 || !e.Inbox.DecidePending(p, approval.Decision{Outcome: outcome}) {
			t.Fatal("unexpected execution")
		}
	}
	review(e.WaitPending(1)[0], approval.OutcomeRejected)
	if x := <-ch; !x.Denied || writes.Load() != 0 {
		t.Fatal("rejected click executed")
	}
	// Refresh the snapshot while waiting. Even an approved old ref must be stale.
	go func() { ch <- run(browsertools.ToolClick, `{"ref":1}`, agent.ModeAsk) }()
	old := e.WaitPending(1)[0]
	if x := run(browsertools.ToolSnapshot, "{}", agent.ModeAsk); x.Result.IsError {
		t.Fatal(x.Result.Content)
	}
	review(old, approval.OutcomeAllowedOnce)
	if x := <-ch; !x.Denied || writes.Load() != 0 {
		t.Fatal("stale approval executed")
	}
	done := make(chan agentloop.TurnEndEvent, 1)
	agentloop.TurnEnded.Listen(e.Host.Root(), func(ev agentloop.TurnEndEvent) {
		if ev.Agent == a.ID() {
			done <- ev
		}
	})
	if _, err := a.Enqueue(agent.Input{Text: "Use browser_open on " + srv.URL + "/ and browser_click on Save sample once. Report only the confirmation code from the resulting page."}); err != nil {
		t.Fatal(err)
	}
	deadline := time.After(120 * time.Second)
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	approvals := 0
	for {
		select {
		case <-tick.C:
			for _, p := range e.Inbox.Pending() {
				approvals++
				if approvals != 1 {
					t.Fatal("duplicate confirmation")
				}
				review(p, approval.OutcomeAllowedOnce)
			}
		case ev := <-done:
			t.Logf("browser response %q writes=%d confirmations=%d", ev.Text, writes.Load(), approvals)
			if ev.Status != "completed" || writes.Load() != 1 || approvals != 1 || !strings.Contains(ev.Text, "OAK91") {
				t.Fatal(ev.Error)
			}
			return
		case <-deadline:
			t.Fatal("timeout")
		}
	}
}
