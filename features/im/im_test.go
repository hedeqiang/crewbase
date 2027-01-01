package im_test

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
)

func start(t *testing.T, e *imtest.Env, cfg map[string]any) (*imtest.Fake, *im.Gateway) {
	t.Helper()
	f := imtest.NewFake()
	if cfg == nil {
		cfg = map[string]any{}
	}
	if cfg["channel"] == nil {
		cfg["channel"] = "C1"
	}
	if cfg["allowUsers"] == nil {
		cfg["allowUsers"] = []string{"u-ada"}
	}
	if _, err := e.Host.Load(imtest.Plugin("fake", f), kernel.LoadOptions{Config: cfg}); err != nil {
		t.Fatal(err)
	}
	g, ok := kernel.Lookup[*im.Gateway](e.Host.Root(), im.ServicePrefix+"fake")
	if !ok {
		p, _ := e.Host.Plugin("imtest-fake")
		t.Fatalf("gateway not provided: %+v", p)
	}
	f.Events(t)
	return f, g
}

func TestQuietHours(t *testing.T) {
	q := &im.QuietHours{From: "22:00", To: "08:00", TZ: "UTC"}
	at := func(h, m int) time.Time { return time.Date(2026, 1, 1, h, m, 0, 0, time.UTC) }
	for _, c := range []struct {
		t    time.Time
		want bool
	}{{at(23, 0), true}, {at(2, 0), true}, {at(8, 0), false}, {at(12, 0), false}, {at(22, 0), true}} {
		if q.Active(c.t) != c.want {
			t.Errorf("%v: want %v", c.t, c.want)
		}
	}
	day := &im.QuietHours{From: "12:00", To: "13:00"}
	if !day.Active(time.Date(2026, 1, 1, 12, 30, 0, 0, time.Local)) || day.Active(time.Date(2026, 1, 1, 13, 30, 0, 0, time.Local)) {
		t.Fatal("same-day window")
	}
	var none *im.QuietHours
	if none.Active(time.Now()) {
		t.Fatal("nil quiet hours")
	}
}

func TestParseMention(t *testing.T) {
	for in, want := range map[string][2]string{
		"@kai hello there": {"kai", "hello there"},
		"  @Kai: hi":       {"Kai", "hi"},
		"@kai\nmultiline":  {"kai", "multiline"},
		"@kai":             {"kai", ""},
	} {
		n, r, ok := im.ParseMention(in)
		if !ok || n != want[0] || r != want[1] {
			t.Errorf("%q → %q %q %v", in, n, r, ok)
		}
	}
	if _, _, ok := im.ParseMention("hello @kai"); ok {
		t.Fatal("mention must lead")
	}
}

func TestApprovalCardButtons(t *testing.T) {
	c := im.ApprovalCard(approval.Request{Agent: "kai", Category: "exec", Summary: "run make"}, "Kai", "tok")
	if len(c.Buttons) != 3 || c.Buttons[0].Label != im.LabelAllow || c.Buttons[2].Label != im.LabelLater {
		t.Fatalf("%+v", c.Buttons)
	}
	for _, cat := range []string{"push", "payment"} {
		c = im.ApprovalCard(approval.Request{Agent: "kai", Category: cat}, "Kai", "tok")
		if len(c.Buttons) != 2 || c.Buttons[0].Label != im.LabelDeny || c.Buttons[1].Label != im.LabelLater {
			t.Fatalf("%s: %+v", cat, c.Buttons)
		}
	}
	for _, b := range c.Buttons {
		if strings.Contains(b.Label, "以后都允许") || len(b.Value) > 64 {
			t.Fatal(b)
		}
	}
}

func TestNotificationsQuietHoursAndDedup(t *testing.T) {
	e := imtest.New(t)
	now := time.Now().UTC()
	from := now.Add(-time.Hour).Format("15:04")
	to := now.Add(time.Hour).Format("15:04")
	f, _ := start(t, e, map[string]any{"quietHours": map[string]any{"from": from, "to": to, "tz": "UTC"}})

	e.Notify.Send(context.Background(), notify.Notification{Kind: notify.KindTaskDone, Title: "done"})
	if len(f.Posts()) != 0 {
		t.Fatal("non-urgent notification must respect quiet hours")
	}
	e.Notify.Send(context.Background(), notify.Notification{Kind: notify.KindFailed, Title: "urgent thing", Urgent: true})
	if p := f.Posts(); len(p) != 1 || p[0].Msg.Title != "urgent thing" || p[0].Ref.Chat != "C1" {
		t.Fatalf("%+v", p)
	}

	// A needs-you notification for a request that already has a card is
	// not posted twice.
	kai := e.Agent("Kai")
	done := e.RunTool(kai, "deploy")
	e.WaitPending(1)
	imtest.Eventually(t, func() bool { return len(f.Posts()) == 2 })
	ss, _ := kai.Session()
	e.Notify.Send(context.Background(), notify.Notification{Kind: notify.KindNeedsYou, Urgent: true, Agent: kai.ID(), Session: ss.ID(), Title: "Kai 等你批准"})
	if len(f.Posts()) != 2 {
		t.Fatalf("needs-you duplicated the card: %+v", f.Posts())
	}
	// Decided on the desktop: the IM card is updated with the outcome.
	req := e.Inbox.Pending()[0]
	e.Inbox.Decide(req.CallID, approval.Decision{Outcome: approval.OutcomeRejected, By: "desktop"})
	if exe := imtest.Recv(t, done); exe.Outcome != approval.OutcomeRejected {
		t.Fatal(exe.Outcome)
	}
	imtest.Eventually(t, func() bool {
		for _, ed := range f.Edits() {
			if strings.Contains(ed.Msg.Footer, "已在其他端拒绝") && len(ed.Msg.Buttons) == 0 {
				return true
			}
		}
		return false
	})
}

func TestNotifyKindsAndStatus(t *testing.T) {
	e := imtest.New(t)
	e.Creds.Set("mem:fake", "SECRET-TOKEN-123456")
	f, g := start(t, e, map[string]any{"notifyKinds": []string{notify.KindFailed}, "botTokenRef": "mem:fake"})
	e.Notify.Send(context.Background(), notify.Notification{Kind: notify.KindTaskDone, Title: "done"})
	e.Notify.Send(context.Background(), notify.Notification{Kind: notify.KindFailed, Title: "failed"})
	if p := f.Posts(); len(p) != 1 || p[0].Msg.Title != "failed" {
		t.Fatalf("%+v", p)
	}
	if _, err := g.Resolve(context.Background(), "mem:fake"); err != nil {
		t.Fatal(err)
	}
	g.Connected(false, context.DeadlineExceeded)
	g.Connected(false, errString("dial https://x/botSECRET-TOKEN-123456/getMe: refused"))
	st := g.Status()
	if st.Connected || strings.Contains(st.Error, "SECRET") || !strings.Contains(st.Error, "***") {
		t.Fatalf("%+v", st)
	}
	if strings.Contains(e.Logs.String(), "SECRET-TOKEN") {
		t.Fatal("token leaked into logs")
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestNoApproverWithoutAllowedUsers(t *testing.T) {
	e := imtest.New(t)
	f, _ := start(t, e, map[string]any{"allowUsers": []string{}})
	ev := f.Events(t)
	kai := e.Agent("Kai")
	done := e.RunTool(kai, "deploy")
	e.WaitPending(1)
	imtest.Eventually(t, func() bool { return len(f.Posts()) == 1 })
	card := f.Posts()[0]
	if toast := ev.Action(context.Background(), im.Action{User: im.User{ID: "u-ada"}, Value: card.Msg.Buttons[0].Value}); !strings.Contains(toast, "没有权限") {
		t.Fatal(toast)
	}
	if len(e.Inbox.Pending()) != 1 {
		t.Fatal("still pending")
	}
	e.Inbox.Decide(e.Inbox.Pending()[0].CallID, approval.Decision{Outcome: approval.OutcomeAllowedOnce})
	if exe := imtest.Recv(t, done); exe.Outcome != approval.OutcomeAllowedOnce {
		t.Fatal(exe.Outcome)
	}
}

func TestAPI(t *testing.T) {
	e := imtest.New(t)
	if _, err := e.Host.Load(gateway.Plugin, kernel.LoadOptions{Config: map[string]any{"addr": "127.0.0.1:0", "token": "desk-token-0123456789"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Host.Load(im.APIPlugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	e.Creds.Set("mem:fake", "SECRET-BOT-TOKEN-xyz")
	f, _ := start(t, e, map[string]any{"botTokenRef": "mem:fake"})
	gw := kernel.Use[*gateway.Gateway](e.Host.Root(), gateway.ServiceKey)
	do := func(method, path string) (int, string) {
		r := httptest.NewRequest(method, path, nil)
		r.Header.Set("Authorization", "Bearer desk-token-0123456789")
		w := httptest.NewRecorder()
		gw.ServeHTTP(w, r)
		return w.Code, w.Body.String()
	}
	code, body := do("GET", "/api/im")
	if code != 200 || !strings.Contains(body, `"name":"fake"`) || !strings.Contains(body, `"connected":true`) || strings.Contains(body, "SECRET") || strings.Contains(body, "mem:fake") {
		t.Fatal(code, body)
	}
	if code, body = do("POST", "/api/im/fake/test"); code != 200 || !strings.Contains(body, `"ok":true`) || len(f.Posts()) != 1 {
		t.Fatal(code, body)
	}
	if code, _ = do("POST", "/api/im/nope/test"); code != 404 {
		t.Fatal(code)
	}
}

func TestSplitTableReply(t *testing.T) {
	header := "| 渠道 | 金额 (U) |\n| --- | ---: |\n"
	rows := "| 甲 | 1.20 |\n| 乙 | 2.30 |\n| 丙 | 4.56 |\n"
	// A compact table fits on the next page, including its header.
	parts := im.SplitReply(strings.Repeat("简", 34)+"\n"+header+rows, 85)
	if len(parts) != 2 || strings.Contains(parts[0], "|") || !strings.HasPrefix(parts[1], header+strings.TrimSpace(rows)) {
		t.Fatalf("split a short table: %q", parts)
	}
	// A longer table continues with its original header, without dropping
	// or duplicating any data. Page numbers stay outside the table.
	parts = im.SplitReply(header+strings.Repeat(rows, 5), 100)
	var got strings.Builder
	for _, p := range parts {
		body, _, ok := strings.Cut(p, "\n\n（")
		if !ok || !strings.HasPrefix(body, header) || !strings.HasSuffix(body, "|") || utf8.RuneCountInString(body) > 100 {
			t.Fatalf("broken table part: %q", p)
		}
		got.WriteString(strings.TrimPrefix(body, header) + "\n")
	}
	if got.String() != strings.Repeat(rows, 5) {
		t.Fatalf("changed data: %q", got.String())
	}
}

func TestSplitReply(t *testing.T) {
	if p := im.SplitReply("短消息", 100); len(p) != 1 || p[0] != "短消息" {
		t.Fatalf("%q", p)
	}
	long := strings.Repeat("第一段内容。", 30) + "\n\n" + strings.Repeat("第二段内容。", 30)
	p := im.SplitReply(long, 200)
	if len(p) < 2 || !strings.HasSuffix(p[0], "（1/"+strconv.Itoa(len(p))+"）") {
		t.Fatalf("%d parts: %q", len(p), p)
	}
	for _, x := range p {
		if n := utf8.RuneCountInString(x); n > 220 {
			t.Fatalf("part too long: %d", n)
		}
		if !strings.Contains(x, "。") {
			t.Fatalf("cut mid-sentence: %q", x)
		}
	}
	// code fences stay balanced
	code := "看代码：\n```go\n" + strings.Repeat("fmt.Println(1)\n", 40) + "```\n完"
	for _, x := range im.SplitReply(code, 200) {
		if strings.Count(x, "```")%2 != 0 {
			t.Fatalf("unbalanced fence: %q", x)
		}
	}
	// No reply cap. Supplementary characters count as two UTF-16 units.
	p = im.SplitReply(strings.Repeat("📊", 1000)+"尾", 200)
	if len(p) != 11 || !strings.HasPrefix(p[10], "尾") || strings.Count(strings.Join(p, ""), "📊") != 1000 {
		t.Fatalf("lost content across %d parts", len(p))
	}
}

// Thread bindings survive a restart: a reply in an old thread still
// reaches the same agent and conversation.
func TestBindingsPersist(t *testing.T) {
	dir := t.TempDir()
	e := imtest.New(t)
	a := e.Agent("Kai")
	_, g := start(t, e, map[string]any{"stateDir": dir, "relayReplies": true})
	g.Message(context.Background(), im.Inbound{User: im.User{ID: "u-ada"}, Chat: "C1", MessageID: "m1", Text: "@kai 你好", Direct: true})
	imtest.Eventually(t, func() bool { return len(a.Queue()) > 0 || a.CurrentInput() != "" })
	imtest.Eventually(t, func() bool {
		b, err := os.ReadFile(filepath.Join(dir, "im-fake-threads.json"))
		return err == nil && strings.Contains(string(b), `"m1"`)
	})
	// a new gateway on the same state (a restart) loads the binding: a reply
	// in the old thread goes to the same agent and conversation
	saved, _ := os.ReadFile(filepath.Join(dir, "im-fake-threads.json"))
	if strings.Contains(string(saved), a.Spec().Session) || !strings.Contains(string(saved), a.Queue()[0].Session) || !strings.Contains(string(saved), `"agent":"`+a.ID()+`"`) {
		t.Fatalf("saved %s", saved)
	}
	if !e.Host.Unload("imtest-fake") {
		t.Fatal("unload")
	}
	_ = g
	_, g2 := start(t, e, map[string]any{"stateDir": dir, "relayReplies": true})
	g2.Message(context.Background(), im.Inbound{User: im.User{ID: "u-ada"}, Chat: "C1", MessageID: "m2", Thread: "m1", Text: "接着说"})
	ss, _ := e.Agents.Sessions().Get(a.Queue()[0].Session)
	imtest.Eventually(t, func() bool {
		for _, ev := range ss.Events() {
			if ev.Type == session.TypeInputQueued && strings.Contains(string(ev.Data), "接着说") {
				return true
			}
		}
		return false
	})
}

// With a default agent, what the bot is sent without naming an agent goes
// to it: a direct message (one conversation per chat, no @ needed after
// the first), or "@bot …" in a group (already stripped to the text). An
// @name that is no agent is still said to be unknown; an @agent still
// reaches that agent; without a default the bot says how to name one.
func TestDefaultAgent(t *testing.T) {
	e := imtest.New(t)
	kai := e.Agent("Kai")
	ivy := e.Agent("Ivy")
	f, g := start(t, e, map[string]any{"defaultAgent": kai.ID(), "relayReplies": true})
	ctx := context.Background()
	queued := func(a *agent.Agent, text string) func() bool {
		return func() bool {
			for _, in := range a.Queue() {
				if in.Text == text {
					return true
				}
			}
			return false
		}
	}
	lastPost := func() string {
		ps := f.Posts()
		if len(ps) == 0 {
			return ""
		}
		return ps[len(ps)-1].Msg.Body
	}

	// a direct message, no @
	g.Message(ctx, im.Inbound{User: im.User{ID: "u-ada"}, Chat: "D1", Private: true, MessageID: "d1", Text: "帮我看看今天的提交", Direct: true})
	imtest.Eventually(t, queued(kai, "帮我看看今天的提交"))
	// the next direct message in the same chat: same agent, same conversation
	g.Message(ctx, im.Inbound{User: im.User{ID: "u-ada"}, Chat: "D1", Private: true, MessageID: "d2", Text: "再看看昨天的", Direct: true})
	imtest.Eventually(t, queued(kai, "再看看昨天的"))
	if kai.Queue()[0].Session != kai.Queue()[1].Session {
		t.Fatal("private conversation split")
	}
	// "@bot …" in a group (the transport strips the bot mention)
	g.Message(ctx, im.Inbound{User: im.User{ID: "u-ada"}, Chat: "C1", MessageID: "g1", Text: "整理一下会议记录", Direct: true})
	imtest.Eventually(t, queued(kai, "整理一下会议记录"))
	// naming another agent still reaches it
	g.Message(ctx, im.Inbound{User: im.User{ID: "u-ada"}, Chat: "D1", Private: true, MessageID: "d3", Text: "@ivy 你来看看", Direct: true})
	imtest.Eventually(t, queued(ivy, "你来看看"))
	// an @name that is no agent: said, not given to the default agent
	g.Message(ctx, im.Inbound{User: im.User{ID: "u-ada"}, Chat: "D1", Private: true, MessageID: "d4", Text: "@nobody 在吗", Direct: true})
	imtest.Eventually(t, func() bool { return strings.Contains(lastPost(), "找不到 Agent「nobody」") })
	if queued(kai, "在吗")() {
		t.Fatal("an unknown @name went to the default agent")
	}
	// someone not allowed is refused, default or not
	g.Message(ctx, im.Inbound{User: im.User{ID: "u-eve"}, Chat: "D9", MessageID: "x1", Text: "给我看看密钥", Direct: true})
	if queued(kai, "给我看看密钥")() {
		t.Fatal("a person not allowed reached the default agent")
	}
}

func TestNoDefaultAgentAsksForAName(t *testing.T) {
	e := imtest.New(t)
	e.Agent("Kai")
	f, g := start(t, e, nil)
	g.Message(context.Background(), im.Inbound{User: im.User{ID: "u-ada"}, Chat: "D1", Private: true, MessageID: "d1", Text: "你好", Direct: true})
	imtest.Eventually(t, func() bool {
		ps := f.Posts()
		return len(ps) > 0 && strings.Contains(ps[len(ps)-1].Msg.Body, "用「@agent 消息」")
	})
}

func TestLegacyThreadStartsClean(t *testing.T) {
	e := imtest.New(t)
	a := e.Agent("Kai")
	dir := t.TempDir()
	state := `[{"id":"old","agent":"kai","chat":"C1","session":"` + a.Spec().Session + `","msgs":["m1"]}]`
	if err := os.WriteFile(filepath.Join(dir, "im-fake-threads.json"), []byte(state), 0600); err != nil {
		t.Fatal(err)
	}
	_, g := start(t, e, map[string]any{"stateDir": dir})
	g.Message(context.Background(), im.Inbound{Chat: "C1", MessageID: "m2", Thread: "m1", User: im.User{ID: "u-ada"}, Text: "hello"})
	q := a.Queue()
	if len(q) != 1 || q[0].Session == a.Spec().Session {
		t.Fatalf("unexpected queue: %+v", q)
	}
}

// Slack sections and Feishu card divs show at most 3000 runes and cut the
// rest: every relayed part, fences and "（i/n）" included, must fit whole.
func TestSplitReplyPartsFitTransportBody(t *testing.T) {
	var b strings.Builder
	b.WriteString("```go\n")
	for b.Len() < 40000 {
		b.WriteString("fmt.Println(\"字字字字字字字字字字字字字字字字字字字字字字字字字字\")\n")
	}
	for _, text := range []string{b.String(), strings.Repeat("字", 3213), strings.Repeat("长段落没有换行", 2000)} {
		parts := im.SplitReply(text, im.MaxRelay)
		for i, p := range parts {
			if n := utf8.RuneCountInString(p); n > 3000 {
				t.Fatalf("part %d/%d has %d runes, over 3000", i+1, len(parts), n)
			}
		}
	}
}

// A conversation still owed a reply, or used recently, must outlive the
// bound on kept conversations: its reply still arrives and a direct chat
// goes on in the same session.
func TestBindingEvictionKeepsActiveConversations(t *testing.T) {
	e := imtest.New(t)
	kai := e.Agent("Kai")
	f, g := start(t, e, map[string]any{"defaultAgent": kai.ID(), "relayReplies": true, "ratePerMinute": 600000})
	ctx := context.Background()
	g.Message(ctx, im.Inbound{User: im.User{ID: "u-ada"}, Chat: "D1", Private: true, MessageID: "d1", Text: "long task", Direct: true})
	dm := kai.Queue()[0]
	for i := range 1100 {
		g.Message(ctx, im.Inbound{User: im.User{ID: "u-ada"}, Chat: "C1", MessageID: "g" + strconv.Itoa(i), Text: "@kai hi", Direct: true})
		q := kai.Queue()
		e.EndTurn(kai, q[len(q)-1], "ok")
	}
	before := len(f.Posts())
	e.EndTurn(kai, dm, "result of the long task")
	deadline := time.Now().Add(3 * time.Second)
	for len(f.Posts()) == before && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(f.Posts()) == before {
		t.Fatal("reply to the busy direct chat was dropped")
	}
	g.Message(ctx, im.Inbound{User: im.User{ID: "u-ada"}, Chat: "D1", Private: true, MessageID: "d2", Text: "follow-up", Direct: true})
	q := kai.Queue()
	if last := q[len(q)-1]; last.Session != dm.Session {
		t.Fatalf("direct chat restarted in a new session (%s -> %s)", dm.Session, last.Session)
	}
}

func TestDeletedIMConversationStartsFresh(t *testing.T) {
	for _, chat := range []string{"D1", "C1"} {
		t.Run(chat, func(t *testing.T) {
			e := imtest.New(t)
			a := e.Agent("Kai")
			_, g := start(t, e, map[string]any{"defaultAgent": a.ID()})
			in := im.Inbound{User: im.User{ID: "u-ada"}, Chat: chat, Private: chat == "D1", Direct: true, MessageID: "first", Text: "hello"}
			g.Message(t.Context(), in)
			first := a.Queue()[0]
			ss, err := e.Agents.Sessions().Get(first.Session)
			if err != nil {
				t.Fatal(err)
			}
			if err := ss.UpdateMeta(func(m *session.Meta) { m.Deleted = true }); err != nil {
				t.Fatal(err)
			}
			a.Cancel(first.ID)
			g.Message(t.Context(), in) // a platform retry must not resurrect the conversation
			if !in.Private {
				in.Thread, in.Direct = in.MessageID, false
			}
			for _, id := range []string{"second", "third"} {
				in.MessageID = id
				g.Message(t.Context(), in)
			}
			q := a.Queue()
			if len(q) != 2 || q[0].Session == first.Session || q[0].Session == a.Spec().Session || q[1].Session != q[0].Session {
				t.Fatalf("expected both new messages in a fresh IM session, got %+v", q)
			}
		})
	}
}

func TestIMSessionSource(t *testing.T) {
	e := imtest.New(t)
	a := e.Agent("Kai")
	_, g := start(t, e, map[string]any{"defaultAgent": a.ID()})
	for i, tc := range []struct{ chat, thread, want string }{
		{"D1", "", "private"},
		{"D1", "other", "private"},
		{"C1", "", "group"},
	} {
		g.Message(t.Context(), im.Inbound{User: im.User{ID: "u-ada"}, Chat: tc.chat, MessageID: strconv.Itoa(i), Thread: tc.thread, Private: tc.chat == "D1", Direct: true, Text: "hello"})
		q := a.Queue()
		if len(q) != i+1 {
			t.Fatal("missing input")
		}
		m, err := e.Agents.Sessions().Meta(q[i].Session)
		if err != nil || m.Kind != "im" || m.IMPlatform != "fake" || m.IMChatType != tc.want {
			t.Fatalf("source for %s: %+v, %v", tc.chat, m, err)
		}
	}
}

func TestRelayDoesNotCapGroupOrPrivateReplies(t *testing.T) {
	for _, provider := range []string{"feishu", "slack", "telegram", "discord"} {
		for _, private := range []bool{false, true} {
			t.Run(provider+"/private="+strconv.FormatBool(private), func(t *testing.T) {
				e := imtest.New(t)
				a := e.Agent("Kai")
				f := imtest.NewFake()
				cfg := im.Config{Channel: "room", AllowUsers: []string{"ada"}, RelayReplies: true, RatePerMinute: 60000}
				g, err := im.Start(e.Host.Root(), provider, cfg, func(*im.Gateway) (im.Transport, error) { return f, nil })
				if err != nil {
					t.Fatal(err)
				}
				f.Events(t)
				g.Message(t.Context(), im.Inbound{Chat: "room", User: im.User{ID: "ada"}, MessageID: "question", Text: "@kai report", Direct: true, Private: private})
				in, ok := a.Claim()
				if !ok {
					t.Fatal("missing input")
				}
				body := strings.Repeat("长", 5*im.MaxRelay) + "结束"
				e.EndTurn(a, in, body)
				var replies []im.Message
				imtest.Eventually(t, func() bool {
					replies = replies[:0]
					for _, post := range f.Posts() {
						if post.Msg.Agent == a.Spec().Name {
							replies = append(replies, post.Msg)
						}
					}
					return len(replies) >= 6
				})
				for i, part := range im.SplitReply(body, im.MaxRelay) {
					m := replies[i]
					if m.Body != part || m.Chat != "room" || m.ReplyTo != "question" {
						t.Fatalf("incorrect content or destination for part %d", i+1)
					}
				}
			})
		}
	}
}

type reportContact struct{}

func (reportContact) PrivateContact(string, string) (string, string, string, time.Time) {
	return "dm", "owner", "pair", time.Now()
}

func TestRoutineReportDeliversEveryPage(t *testing.T) {
	for _, target := range []string{"feishu", "feishu-dm", "slack", "telegram", "discord"} {
		t.Run(target, func(t *testing.T) {
			e := imtest.New(t)
			a := e.Agent("Monitor")
			f := imtest.NewFake()
			cfg := im.Config{Channel: "room", AllowUsers: []string{"ada"}, RatePerMinute: 60000}
			provider, chat := target, cfg.Channel
			if target == "feishu-dm" {
				provider, chat = "feishu", "dm"
				cfg.NotifyTarget, cfg.ChatMode, cfg.PrivateScope, cfg.RelayReplies = "private", "both", "scope", true
				e.Host.Root().MustProvide("primary", reportContact{})
			}
			if _, err := im.Start(e.Host.Root(), provider, cfg, func(*im.Gateway) (im.Transport, error) { return f, nil }); err != nil {
				t.Fatal(err)
			}
			f.Events(t)
			n := notify.Notification{Kind: notify.KindRoutine, Agent: a.ID(), Title: "日报", Body: "preview"}
			body := "## 对比\n\n" + strings.Repeat("完整数据。", im.MaxRelay) + "\n\n最后一行"
			got := e.Notify.SendReport(t.Context(), n, notify.Report{Body: body, Allowed: func() bool { return true }})
			posts := f.Posts()
			want := im.SplitReply(n.Title+"\n"+body, im.MaxRelay)
			if len(want) < 6 || len(posts) != len(want) || len(got) != 1 || got[0].Status != "sent" || got[0].Sent != len(want) || got[0].Total != len(want) {
				t.Fatalf("posts=%d want=%d receipt=%+v", len(posts), len(want), got)
			}
			for i, p := range posts {
				if p.Msg.Chat != chat || !p.Msg.ChatReply() || p.Msg.Body != want[i] {
					t.Fatalf("incorrect destination, format or content for page %d", i+1)
				}
			}
			if !strings.Contains(posts[len(posts)-1].Msg.Body, "最后一行") {
				t.Fatal("missing report tail")
			}
		})
	}
}

func TestRoutineReportChecksGroupAndRechecksEachPart(t *testing.T) {
	e := imtest.New(t)
	monitor, other := e.Agent("Monitor"), e.Agent("Other")
	f, _ := start(t, e, map[string]any{"chatAgents": map[string]any{"C1": map[string]any{"allowed": []string{monitor.ID()}}}})
	n := notify.Notification{Kind: notify.KindRoutine, Agent: other.ID(), Title: "report", Body: "preview"}
	report := notify.Report{Body: strings.Repeat("界", im.MaxRelay*2), Allowed: func() bool { return len(f.Posts()) == 0 }}
	got := e.Notify.SendReport(t.Context(), n, report)
	if len(got) != 1 || got[0].Status != "denied" || len(f.Posts()) != 0 {
		t.Fatalf("group restriction bypassed: %+v", got)
	}
	n.Agent = monitor.ID()
	got = e.Notify.SendReport(t.Context(), n, report)
	if len(got) != 1 || got[0].Status != "denied" || got[0].Sent != 1 || got[0].Total != 3 || len(f.Posts()) != 1 {
		t.Fatalf("report continued after revocation: %+v", got)
	}
	n.DesktopOnly = true
	report.Allowed = func() bool { return true }
	if got := e.Notify.SendReport(t.Context(), n, report); len(got) != 0 || len(f.Posts()) != 1 {
		t.Fatal("private notification leaked", got)
	}
}
