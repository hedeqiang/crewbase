//go:build live

package live

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/apps/launch"
	"github.com/hedeqiang/crewbase/apps/web"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/browser/chrome"
)

// A production web build, local API and disposable Chrome profile. No user
// configuration, connected providers or browser cookies are required.
func TestAssistantUI(t *testing.T) {
	if os.Getenv("CREWBASE_TEST_ASSISTANT_UI") == "" {
		t.Skip("build apps/web, then set CREWBASE_TEST_ASSISTANT_UI=1")
	}
	if !web.Available() {
		t.Fatal("build apps/web first")
	}
	t.Setenv("CREWBASE_PATCH", "")
	root := t.TempDir()
	entries, err := launch.Resolve(launch.Options{Root: root, Addr: "127.0.0.1:0", Profile: "desktop"})
	if err != nil {
		t.Fatal(err)
	}
	prev := gateway.Static
	gateway.Static = web.Dist
	defer func() { gateway.Static = prev }()
	h := kernel.NewHost(nil)
	defer h.Close()
	var enabled []kernel.Entry
	for _, p := range entries {
		switch p.ID {
		case "llm-mock":
			p.Disabled = false
		case "session", "prompt", "tools", "approval", "rules", "llm", "agents", "agent-loop", "router", "approval-desktop", "gateway", "api", "workitems", "channel", "channel-api", "devices", "members", "teams", "taskboard", "taskboard-api", "console", "ui", "ui-api", "notify", "heartbeat", "heartbeat-api":
		default:
			continue
		}
		enabled = append(enabled, p)
	}
	if err := h.ApplyEntries(enabled); err != nil {
		t.Fatal(err)
	}
	gw := kernel.Use[*gateway.Gateway](h.Root(), gateway.ServiceKey)
	token, err := os.ReadFile(filepath.Join(root, "token"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := chrome.New(chrome.Config{ProfileRoot: filepath.Join(root, "test-profile")}, chrome.Options{})
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 70*time.Second)
	defer cancel()
	page, err := b.Session(ctx, "ui")
	if err != nil {
		t.Fatal(err)
	}
	if err := page.Navigate(ctx, "http://"+gw.Addr()+"/?token="+strings.TrimSpace(string(token))); err != nil {
		t.Fatal("open UI")
	}
	wait := func(expr string) {
		t.Helper()
		deadline := time.Now().Add(18 * time.Second)
		for time.Now().Before(deadline) {
			var ok bool
			if page.Eval(ctx, expr, &ok) == nil && ok {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		var body string
		_ = page.Eval(ctx, `location.hash + " " + document.body.innerText.slice(0,500)`, &body)
		t.Fatal(expr, body)
	}
	wait(`document.body.innerText.includes("小舟")`)
	agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	if len(agents.List()) != 1 || agents.List()[0].Spec().Kind != agent.KindAssistant {
		t.Fatal("missing home")
	}
	a := agents.List()[0]
	wait(`location.hash.startsWith("#/c/` + a.Spec().Session + `")`)
	click := func(expr string) {
		t.Helper()
		wait("(()=>{const b=" + expr + ";if(!b)return false;b.click();return true})()")
	}
	wait(`document.querySelectorAll('.assistant-pin').length === 1 && document.querySelectorAll('.assistant-prompts button').length === 3`)
	click(`document.querySelector('.assistant-prompts button')`)
	wait(`document.querySelector('.composer textarea')?.value.length > 0`)
	click(`document.querySelectorAll('.assistant-prompts button')[1]`)
	wait(`document.querySelector('.composer textarea')?.value.includes("\n")`)
	if ss, err := a.Session(); err != nil {
		t.Fatal(err)
	} else if _, sent := ss.Last(session.TypeInputQueued); sent {
		t.Fatal("assistant shortcut sent a message")
	}
	click(`document.querySelector('.ib.bordered[aria-haspopup=menu]')`)
	click(`[...document.querySelectorAll('button.mi')].find(x=>/新对话|New chat/.test(x.innerText))`)
	wait(`location.hash.startsWith("#/c/") && !location.hash.includes("` + a.Spec().Session + `")`)
	if len(agents.List()) != 1 || len(agents.Sessions().List()) < 2 {
		t.Fatal("no fresh conversation")
	}
	click(`[...document.querySelectorAll('button.dk')].find(x=>/工作台|Workbench/.test(x.innerText))`)
	wait(`!!document.querySelector('.my-work .seg') && !document.querySelector('.my-work [role=alert]')`)
	if _, err := a.Enqueue(agent.Input{Text: "DEMO81"}); err != nil {
		t.Fatal(err)
	}
	wait(`document.querySelector('.my-work')?.innerText.includes("DEMO81")`)
	// A navigation issued while the fresh conversation request is on
	// the wire must win. Both clicks are in the same browser event loop.
	click(`document.querySelector('button[data-session="` + a.Spec().Session + `"]')`)
	wait(`location.hash.startsWith("#/c/` + a.Spec().Session + `")`)
	click(`document.querySelector('.ib.bordered[aria-haspopup=menu]')`)
	wait(`(()=>{const b=[...document.querySelectorAll('button.mi')].find(x=>/新对话|New chat/.test(x.innerText));const w=[...document.querySelectorAll('button.dk')].find(x=>/工作台|Workbench/.test(x.innerText));if(!b||!w)return false;b.click();w.click();return true})()`)
	wait(`location.hash.startsWith("#/desk/work") && document.querySelectorAll("button.ci[data-session]").length>=3 && !!document.querySelector(".my-work")`)
	t.Log("assistant, fresh conversation, work list and pending navigation verified")
}
