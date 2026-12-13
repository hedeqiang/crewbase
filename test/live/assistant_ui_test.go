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
	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/heartbeat"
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

	// Use a real task projection, receipt and daily brief on the local server.
	ss, err := a.Session()
	if err != nil {
		t.Fatal(err)
	}
	ss.MustAppend(session.TypeInputQueued, a.ID(), agent.Input{ID: "read", Session: ss.ID(), Text: "QUERY81"})
	ss.MustAppend(session.TypeInputClaimed, a.ID(), map[string]string{"id": "read"})
	ss.MustAppend(session.TypeUserMessage, "", session.UserMessage{Text: "QUERY81"})
	ss.MustAppend(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: "read"})
	ss.MustAppend(session.TypeToolCall, a.ID(), session.ToolCallData{Call: llm.ToolCall{ID: "query", Name: "ds_query", Args: []byte("{}")}})
	ss.MustAppend(session.TypeToolResult, a.ID(), llm.ToolResult{CallID: "query", Name: "ds_query", Content: "RECEIPT81"})
	ss.MustAppend(session.TypeAssistantMessage, a.ID(), session.AssistantMessage{Message: llm.TextMessage("assistant", "RESULT81")})
	ss.MustAppend(session.TypeTurnEnd, a.ID(), agentloop.TurnEnd{Status: "completed"})
	for _, step := range [][3]string{{"1", "FIRST", "done"}, {"2", "SECOND", "doing"}, {"3", "THIRD", "blocked"}} {
		ss.MustAppend("board/task", a.ID(), map[string]string{"id": step[0], "title": step[1], "status": step[2]})
	}
	hb := kernel.Use[*heartbeat.Service](h.Root(), heartbeat.ServiceKey)
	now := time.Now()
	hb.SetClock(func() time.Time { return time.Date(now.Year(), now.Month(), now.Day(), 11, 0, 0, 0, now.Location()) })
	hb.CheckBrief(ctx, a)
	click(`document.querySelector('.assistant-pin')`)
	click(`document.querySelector('.reminder-bell')`)
	click(`document.querySelector('.reminder-menu .notice-actions .btn')`)
	wait(`document.querySelector(".work-notices")?.innerText.includes("今日工作简报")`)
	click(`document.querySelector('.work-notices .notice-actions .btn')`)
	wait(`!document.querySelector(".work-notices, .work-unread")`)
	wait(`document.querySelector('.work-plan progress')?.value === 1 && document.querySelector('.work-plan progress')?.max === 3`)
	click(`document.querySelector('.work-evidence summary')`)
	wait(`document.querySelector(".work-evidence")?.innerText.includes("RECEIPT81")`)
	click(`document.querySelector('.work-row:has(.work-evidence) footer .pri')`)
	wait(`!document.querySelector(".work-main")?.innerText.includes("QUERY81")`)
	click(`document.querySelectorAll('.work-tools .seg button')[2]`)
	wait(`document.querySelector(".work-main")?.innerText.includes("QUERY81")`)
	wait(`(()=>{const el=document.querySelector('.work-tools input'); if(!el)return false; Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(el,'SECOND');el.dispatchEvent(new Event('input',{bubbles:true}));return true})()`)
	wait(`document.querySelector(".work-main")?.innerText.includes("SECOND") && !document.querySelector(".work-main").innerText.includes("THIRD") && document.querySelector(".work-plan progress").max===3`)

	// Narrow layouts surface progress before the list and retain the full plan.
	if err := page.SetViewport(ctx, 390, 844); err != nil {
		t.Fatal(err)
	}
	wait(`document.querySelector(".agenda-toggle")?.offsetWidth>0 && !document.querySelector(".work-plan").offsetWidth`)
	click(`document.querySelector('.agenda-toggle')`)
	wait(`(()=>{const w=document.querySelector(".my-work");return w.scrollWidth<=w.clientWidth && document.querySelector(".work-plan").offsetWidth>0})()`)
	if err := page.SetViewport(ctx, 1400, 900); err != nil {
		t.Fatal(err)
	}

	// The inbox must route a send request back to its full preview, leaving
	// the decision pending. Never connect a data source or send a message.
	inbox := kernel.Use[*approval.Service](h.Root(), approval.ServiceKey)
	child, done := context.WithCancel(ctx)
	defer done()
	go inbox.Ask(child, ss, approval.Request{CallID: "preview", Agent: a.ID(), Tool: "ds_send_lark", Category: "write", Summary: "Synthetic", Preview: "PREVIEW81"})
	wait(`document.querySelectorAll('.ciapr .aprq button').length===1`)
	click(`document.querySelector('.ciapr .aprq button')`)
	wait(`document.querySelector('.personal-approval.wait .apreview[open]')?.innerText.includes("PREVIEW81") && /发送到飞书|Send to Feishu/.test(document.querySelector('.personal-approval .qs').innerText)`)
	t.Log("assistant navigation, reminders, evidence, review, search, responsive progress and approval preview verified")
}
