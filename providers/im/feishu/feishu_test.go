package feishu_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	"github.com/larksuite/oapi-sdk-go/v3/event/dispatcher/callback"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/im/feishu"
)

func sp(s string) *string { return &s }

func msgEvent(user, chatType, text, parent string, mentions ...*larkim.MentionEvent) *larkim.P2MessageReceiveV1 {
	c, _ := json.Marshal(map[string]string{"text": text})
	return &larkim.P2MessageReceiveV1{EventV2Base: &larkevent.EventV2Base{}, Event: &larkim.P2MessageReceiveV1Data{
		Sender: &larkim.EventSender{SenderId: &larkim.UserId{OpenId: sp(user)}, SenderType: sp("user")},
		Message: &larkim.EventMessage{MessageId: sp("om_" + strconv.Itoa(len(text))), ChatId: sp("oc_1"), ChatType: sp(chatType),
			MessageType: sp("text"), Content: sp(string(c)), ParentId: sp(parent), Mentions: mentions},
	}}
}

func TestCardAndConversions(t *testing.T) {
	card := feishu.Card(im.ApprovalCard(approval.Request{Agent: "kai", Category: "exec", Summary: "deploy"}, "Kai", "tok"))
	for _, want := range []string{`"update_multi":true`, "Kai 等你批准", `"tag":"action"`, `"v":"ap:tok:allow"`, `"type":"danger"`, im.LabelLater} {
		if !strings.Contains(card, want) {
			t.Errorf("missing %s in %s", want, card)
		}
	}
	if c := feishu.Card(im.ApprovalCard(approval.Request{Category: "push"}, "Kai", "tok")); strings.Contains(c, "ap:tok:allow") {
		t.Fatal("push card offers approve")
	}

	in, ok := feishu.Inbound(msgEvent("ou_7", "group", "@_user_1 @kai hi", "",
		&larkim.MentionEvent{Key: sp("@_user_1"), MentionedType: sp("bot"), Name: sp("Crew")}))
	if !ok || !in.Direct || in.Text != "@kai hi" || in.User.ID != "ou_7" || in.Chat != "oc_1" {
		t.Fatalf("%+v", in)
	}
	in, _ = feishu.Inbound(msgEvent("ou_7", "group", "ping @_user_1", "",
		&larkim.MentionEvent{Key: sp("@_user_1"), MentionedType: sp("user"), Name: sp("Bob")}))
	if in.Text != "ping @Bob" || in.Direct {
		t.Fatalf("%+v", in)
	}
	bot := msgEvent("x", "p2p", "x", "")
	bot.Event.Sender.SenderType = sp("app")
	if _, ok := feishu.Inbound(bot); ok {
		t.Fatal("app messages dropped")
	}

	a, ok := feishu.CardAction(&callback.CardActionTriggerEvent{Event: &callback.CardActionTriggerRequest{
		Operator: &callback.Operator{OpenID: "ou_7"}, Action: &callback.CallBackAction{Value: map[string]any{"v": "ap:t:deny"}},
		Context: &callback.Context{OpenChatID: "oc_1", OpenMessageID: "om_9"}}})
	if !ok || a.Value != "ap:t:deny" || a.User.ID != "ou_7" || a.Ref.Chat != "oc_1" || a.Ref.ID != "om_9" {
		t.Fatalf("%+v", a)
	}
}

type fakeReply struct {
	msgID    string
	msgType  string
	content  string
	inThread bool
}

type fakeAPI struct {
	mu          sync.Mutex
	created     []string
	replies     []fakeReply
	patches     [][2]string
	seq         int
	replyThread string
	react       func(context.Context, string, string) error
	failCreate  func(int) error
}

func (f *fakeAPI) AddReaction(ctx context.Context, id, emoji string) error {
	if f.react == nil {
		return nil
	}
	return f.react(ctx, id, emoji)
}

func (f *fakeAPI) Create(_ context.Context, chat, _, content string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	if f.failCreate != nil {
		if err := f.failCreate(f.seq); err != nil {
			return "", err
		}
	}
	f.created = append(f.created, content)
	return "om_c" + strconv.Itoa(f.seq), nil
}

func (f *fakeAPI) Reply(_ context.Context, id, msgType, content string, replyInThread bool) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.seq++
	f.replies = append(f.replies, fakeReply{msgID: id, msgType: msgType, content: content, inThread: replyInThread})
	th := ""
	if replyInThread {
		th = f.replyThread
	}
	return "om_r" + strconv.Itoa(f.seq), th, nil
}

func (f *fakeAPI) Patch(_ context.Context, id, content string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.patches = append(f.patches, [2]string{id, content})
	return nil
}

func (f *fakeAPI) snap() ([]string, []fakeReply, [][2]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.created...), append([]fakeReply(nil), f.replies...), append([][2]string(nil), f.patches...)
}

type offline struct {
	*feishu.Transport
	ev chan im.Events
}

func (o offline) Run(ctx context.Context, ev im.Events) error {
	ev.Connected(true, nil)
	o.ev <- ev
	<-ctx.Done()
	return nil
}

func approvalGateway(t *testing.T, e *imtest.Env, members ...string) (*fakeAPI, im.Events) {
	t.Helper()
	api := &fakeAPI{}
	evs := make(chan im.Events, 1)
	spec := kernel.Spec{Name: "feishu-test", Apply: func(c *kernel.Context) error {
		cfg := feishu.Config{AppID: "cli_x", Config: im.Config{
			Team: agent.DefaultTeam, Channel: "oc_1", RelayReplies: true,
			AllowUsers: []string{"ou_7", "ou_8"}, ChatUsers: map[string][]string{"oc_1": members, "oc_2": {"ou_7"}},
		}}
		_, err := im.Start(c, "feishu", cfg.Config, func(g *im.Gateway) (im.Transport, error) {
			tr := feishu.New(g, cfg)
			tr.SetAPI(api)
			return offline{tr, evs}, nil
		})
		return err
	}}
	if _, err := e.Host.Load(spec, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	ev := imtest.Recv(t, (<-chan im.Events)(evs))
	return api, ev
}

func pressCard(t *testing.T, ev im.Events, value string, ref im.Ref) string {
	t.Helper()
	raw := fmt.Sprintf(`{"schema":"2.0","header":{"event_type":"card.action.trigger"},"event":{
		"operator":{"open_id":"ou_7"}, "action":{"tag":"button","value":{"v":%q}},
		"context":{"open_chat_id":%q,"open_message_id":%q}}}`, value, ref.Chat, ref.ID)
	var event callback.CardActionTriggerEvent
	if err := json.Unmarshal([]byte(raw), &event); err != nil {
		t.Fatal(err)
	}
	a, ok := feishu.CardAction(&event)
	if !ok {
		t.Fatal("missing card action")
	}
	return ev.Action(t.Context(), a)
}

func firstButton(t *testing.T, raw string) string {
	t.Helper()
	var card struct {
		Elements []struct {
			Tag     string `json:"tag"`
			Actions []struct {
				Value map[string]string `json:"value"`
			} `json:"actions"`
		} `json:"elements"`
	}
	if err := json.Unmarshal([]byte(raw), &card); err != nil {
		t.Fatal(err)
	}
	for _, el := range card.Elements {
		if el.Tag == "action" && len(el.Actions) > 0 {
			return el.Actions[0].Value["v"]
		}
	}
	t.Fatal("missing action button")
	return ""
}

func TestFeishuApprovalAfterMemberRemoval(t *testing.T) {
	e := imtest.New(t)
	api, old := approvalGateway(t, e, "ou_7", "ou_8")
	done := e.RunTool(e.Agent("Kai"), "deploy")
	req := e.WaitPending(1)[0]
	imtest.Eventually(t, func() bool { c, _, _ := api.snap(); return len(c) == 1 })
	c, _, _ := api.snap()
	allow := firstButton(t, c[0])
	ref := im.Ref{Chat: "oc_1", ID: "om_c1"}
	if !e.Host.Unload("feishu-test") {
		t.Fatal("could not retire gateway")
	}
	// ou_7 stays on the global allowlist and in oc_2, but loses oc_1.
	_, current := approvalGateway(t, e, "ou_8")
	if toast := pressCard(t, old, allow, ref); !strings.Contains(toast, "停用") {
		t.Fatalf("retired gateway accepted click: %q", toast)
	}
	if toast := pressCard(t, current, allow, ref); !strings.Contains(toast, "没有权限") {
		t.Fatalf("removed member still authorized: %q", toast)
	}
	if !e.Inbox.DecidePending(req, approval.Decision{Outcome: approval.OutcomeRejected, By: "desktop"}) ||
		imtest.Recv(t, done).Outcome != approval.OutcomeRejected {
		t.Fatal("desktop lost request")
	}
}

func TestFeishuApprovalAfterTeamChange(t *testing.T) {
	e := imtest.New(t)
	api, ev := approvalGateway(t, e, "ou_7")
	kai := e.Agent("Kai")
	done := e.RunTool(kai, "deploy")
	req := e.WaitPending(1)[0]
	imtest.Eventually(t, func() bool { c, _, _ := api.snap(); return len(c) == 1 })
	c, _, _ := api.snap()
	allow := firstButton(t, c[0])
	if !strings.HasSuffix(allow, ":allow") {
		t.Fatal("missing approval button")
	}
	if err := kai.Update(func(s *agent.Spec) { s.Team = "other" }); err != nil {
		t.Fatal(err)
	}
	click := func() string { return pressCard(t, ev, allow, im.Ref{Chat: "oc_1", ID: "om_c1"}) }
	var toast string
	imtest.Eventually(t, func() bool {
		toast = click()
		return !strings.Contains(toast, "原审批卡片")
	})
	if !strings.Contains(toast, "权限已变更") {
		t.Errorf("revoked click: %q", toast)
	}
	if toast := click(); !strings.Contains(toast, "已经处理过") {
		t.Errorf("duplicate click: %q", toast)
	}
	if !e.Inbox.DecidePending(req, approval.Decision{Outcome: approval.OutcomeRejected, By: "desktop"}) ||
		imtest.Recv(t, done).Outcome != approval.OutcomeRejected {
		t.Fatal("desktop lost request")
	}
	imtest.Eventually(t, func() bool { _, _, patches := api.snap(); return len(patches) > 0 })
	_, _, patches := api.snap()
	for _, patch := range patches {
		if patch[0] != "om_c1" || !strings.Contains(patch[1], "已失效") || strings.Contains(patch[1], "deploy") ||
			strings.Contains(patch[1], "desktop") || strings.Contains(patch[1], "ap:") {
			t.Fatalf("old team received review details: %v", patch)
		}
	}
}

func TestFeishuApprovalAndChat(t *testing.T) {
	e := imtest.New(t)
	api, ev := approvalGateway(t, e, "ou_7")
	kai := e.Agent("Kai")

	done := e.RunTool(kai, "git_push")
	imtest.Eventually(t, func() bool { c, _, _ := api.snap(); return len(c) == 1 })
	c, _, _ := api.snap()
	if strings.Contains(c[0], ":allow") {
		t.Fatal("push card offers approve")
	}
	deny := firstButton(t, c[0])
	if toast := ev.Action(context.Background(), im.Action{User: im.User{ID: "ou_x"}, Value: deny}); !strings.Contains(toast, "没有权限") {
		t.Fatal(toast)
	}
	press := func(ref im.Ref) string {
		return pressCard(t, ev, deny, ref)
	}
	for _, ref := range []im.Ref{
		{}, {Chat: "oc_1"}, {ID: "om_c1"},
		{Chat: "oc_2", ID: "om_c1"}, {Chat: "oc_1", ID: "om_c2"},
	} {
		if toast := press(ref); !strings.Contains(toast, "原审批卡片") {
			t.Fatalf("unexpected result for %+v: %q", ref, toast)
		}
	}
	original := im.Ref{Chat: "oc_1", ID: "om_c1"}
	// The fake API records the card just before Post returns its ID.
	imtest.Eventually(t, func() bool { return strings.Contains(press(original), "已提交拒绝") })
	if toast := press(original); !strings.Contains(toast, "已经处理过") {
		t.Fatalf("replayed action: %q", toast)
	}
	if exe := imtest.Recv(t, done); exe.Outcome != approval.OutcomeRejected {
		t.Fatal(exe.Outcome)
	}
	imtest.Eventually(t, func() bool {
		_, _, p := api.snap()
		return len(p) == 1 && strings.Contains(p[0][1], "已拒绝 · Kai") && !strings.Contains(p[0][1], "等你批准") && !strings.Contains(p[0][1], "ap:")
	})

	queued := make(chan agent.Input, 2)
	agent.QueueChanged.Listen(e.Host.Root(), func(string) {
		for _, in := range kai.Queue() {
			queued <- in
		}
	})
	in, _ := feishu.Inbound(msgEvent("ou_7", "p2p", "@kai 早上好", ""))
	ev.Message(context.Background(), in)
	q := imtest.Recv(t, queued)
	if q.Text != "早上好" || q.From != "ou_7" {
		t.Fatalf("%+v", q)
	}
	kai.Claim()
	_, before, approvalEdits := api.snap()
	if len(before) != 0 {
		t.Fatalf("unexpected progress message: %v", before)
	}
	e.EndTurn(kai, q, "早，今天一切正常")
	imtest.Eventually(t, func() bool {
		_, r, p := api.snap()
		return len(r) == 1 && r[0].msgID == in.MessageID && r[0].content == `{"text":"早，今天一切正常"}` && !r[0].inThread && len(p) == len(approvalEdits)
	})
}

func TestFeishuNativeRichReplies(t *testing.T) {
	for _, tc := range []struct{ body, tag string }{
		{"**状态**\n- [链接](https://example.com)\n- `code`", "md"},
		{"| 时间 | 数量 |\n| --- | --- |\n| 今日 | 42 |", "md"},
		{"今天有 2 笔处理中。\n\n渠道 | 笔数\n:--- | ---:\n甲 | 2\n\n截至 17:35", "md"},
		{"**充值**\n\n| 渠道 | 笔数 |\n| --- | ---: |\n| 甲 | 58 |\n\n**提现**\n\n| 渠道 | 金额 (U) |\n| --- | ---: |\n| 乙 | 42 |\n\n- 有 2 笔处理中", "md"},
		{`引用 <at user_id="all">所有人</at>`, "text"},
	} {
		api := &fakeMediaAPI{}
		tr := feishu.New(nil, feishu.Config{})
		tr.SetAPI(api)
		m := im.Message{Chat: "oc_1", Thread: "om_root", ReplyTo: "om_q", Body: tc.body, Agent: "Kai"}
		if _, err := tr.Post(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if len(api.replied) != 1 || api.replied[0].msgID != "om_q" || api.replied[0].msgType != "post" || !api.replied[0].inThread {
			t.Fatalf("expected one native thread reply on original message, got %+v", api.replied)
		}
		var post map[string]struct{ Content [][]map[string]string }
		if err := json.Unmarshal([]byte(api.replied[0].content), &post); err != nil {
			t.Fatal(err)
		}
		rows := post["zh_cn"].Content
		if len(rows) != 1 || len(rows[0]) != 1 || rows[0][0]["tag"] != tc.tag || rows[0][0]["text"] != tc.body {
			t.Fatalf("unexpected post: %s", api.replied[0].content)
		}
	}
}

func TestFeishuNativeLongReply(t *testing.T) {
	e := imtest.New(t)
	api, ev := approvalGateway(t, e, "ou_7")
	a := e.Agent("Kai")
	in, _ := feishu.Inbound(msgEvent("ou_7", "p2p", "@kai 总结", ""))
	ev.Message(t.Context(), in)
	q, ok := a.Claim()
	if !ok {
		t.Fatal("expected queued message")
	}
	body := strings.Repeat("长", im.MaxRelay*4+10)
	wantParts := 5
	e.EndTurn(a, q, body)
	imtest.Eventually(t, func() bool { _, r, _ := api.snap(); return len(r) >= wantParts })
	created, replies, patches := api.snap()
	if len(created)+len(patches) != 0 || len(replies) != wantParts {
		t.Fatalf("creates=%d replies=%d patches=%d", len(created), len(replies), len(patches))
	}
	for i, part := range im.SplitReply(body, im.MaxRelay) {
		want, _ := json.Marshal(map[string]string{"text": part})
		if replies[i].msgID != in.MessageID || replies[i].content != string(want) || replies[i].inThread {
			t.Fatalf("part %d was not a native p2p text reply to the original message: %+v", i+1, replies[i])
		}
	}
}

func TestFeishuNotificationFormats(t *testing.T) {
	e := imtest.New(t)
	api, _ := approvalGateway(t, e, "ou_7")
	for _, kind := range []string{notify.KindTaskDone, notify.KindBrief} {
		n := notify.Notification{Kind: kind, Title: "今日进度", Body: "已完成 42 项"}
		if err := e.Notify.SendTo(t.Context(), "feishu", n); err != nil {
			t.Fatal(err)
		}
	}
	c, _, _ := api.snap()
	if len(c) != 2 || c[0] != `{"text":"今日进度\n已完成 42 项"}` || !strings.Contains(c[1], `"header"`) {
		t.Fatalf("expected a native notification and a report card, got %v", c)
	}
}

func TestFeishuThreadProgress(t *testing.T) {
	e := imtest.New(t)
	api, ev := approvalGateway(t, e, "ou_7")
	a := e.Agent("Kai")
	events := make(chan [2]string, 8)
	release := make(chan struct{})
	api.react = func(ctx context.Context, id, emoji string) error {
		if emoji == "OnIt" {
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		events <- [2]string{id, emoji}
		return nil
	}
	in, ok := feishu.Inbound(msgEvent("ou_7", "group", "@_user_1 @kai 查下状态", "om_parent",
		&larkim.MentionEvent{Key: sp("@_user_1"), MentionedType: sp("bot")}))
	if !ok {
		t.Fatal("missing inbound")
	}
	ev.Message(t.Context(), in)
	ev.Message(t.Context(), in) // redelivery
	q, ok := a.Claim()
	if !ok || len(a.Queue()) != 0 {
		t.Fatal("expected one queued message")
	}
	if _, replies, patches := api.snap(); len(replies)+len(patches) != 0 {
		t.Fatal("posted a placeholder before the answer")
	}
	e.EndTurn(a, q, "已查到")
	// Holding the first reaction must not hold up the actual reply.
	imtest.Eventually(t, func() bool {
		_, replies, patches := api.snap()
		return len(replies) == 1 && len(patches) == 0 && replies[0].msgID == in.MessageID && replies[0].content == `{"text":"已查到"}` && replies[0].inThread
	})
	close(release)
	for _, want := range []string{"OnIt", "DONE"} {
		if got := imtest.Recv(t, events); got != [2]string{in.MessageID, want} {
			t.Fatalf("reaction = %v, want %s on original message %s", got, want, in.MessageID)
		}
	}
	if !e.Host.Unload("feishu-test") || len(events) != 0 {
		t.Fatal("unexpected extra reaction")
	}
}

func TestFeishuNoFalseCompletion(t *testing.T) {
	for _, status := range []string{"failed", "cancelled", "completed"} {
		t.Run(status, func(t *testing.T) {
			e := imtest.New(t)
			api, ev := approvalGateway(t, e, "ou_7")
			a := e.Agent("Kai")
			events := make(chan [2]string, 4)
			api.react = func(_ context.Context, id, emoji string) error {
				events <- [2]string{id, emoji}
				return fmt.Errorf("reaction permission denied")
			}
			ev.Message(t.Context(), im.Inbound{Chat: "oc_1", User: im.User{ID: "ou_8"}, Direct: true, MessageID: "om_denied", Text: "@kai no"})
			in, _ := feishu.Inbound(msgEvent("ou_7", "p2p", "@kai hello", ""))
			ev.Message(t.Context(), in)
			q, ok := a.Claim()
			if !ok || imtest.Recv(t, events) != [2]string{in.MessageID, "OnIt"} {
				t.Fatal("missing reaction on authorized message")
			}
			// "completed" with no content produces a fallback, not a success.
			agentloop.TurnEnded.Emit(kernel.For(e.Host, a.ID()), agentloop.TurnEndEvent{
				Agent: a.ID(), Session: q.Session, Input: q, TurnEnd: agentloop.TurnEnd{Status: status},
			})
			imtest.Eventually(t, func() bool {
				_, replies, patches := api.snap()
				return len(replies) == 1 && strings.Contains(replies[0].content, `"text":`) && !replies[0].inThread && len(patches) == 0
			})
			if !e.Host.Unload("feishu-test") || len(events) != 0 {
				t.Fatal("unexpected reaction for rejected or unfinished work")
			}
		})
	}
}

// TestSDKAPI exercises the real SDK wrapper against a fake OpenAPI server.
func TestSDKAPI(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "t-abc", "expire": 7200})
		case r.Method == "POST" && r.URL.Path == "/open-apis/im/v1/messages/om_1/reactions":
			var body struct {
				Reaction struct {
					Emoji string `json:"emoji_type"`
				} `json:"reaction_type"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			switch body.Reaction.Emoji {
			case "OnIt":
				fmt.Fprint(w, `{"code":0,"data":{"reaction_id":"r1"}}`)
			case "DONE":
				fmt.Fprint(w, `{"code":231002,"msg":"no permission"}`)
			default:
				t.Errorf("unexpected reaction %q", body.Reaction.Emoji)
			}
		case r.URL.Path == "/open-apis/im/v1/messages/om_empty/reply":
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{}})
		case r.URL.Query().Get("receive_id_type") == "open_id":
			json.NewEncoder(w).Encode(map[string]any{"code": 0})
		case r.URL.Path == "/open-apis/im/v1/messages/om_bad":
			json.NewEncoder(w).Encode(map[string]any{"code": 230001, "msg": "bad message"})
		default:
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "om_new"}})
		}
	}))
	defer srv.Close()
	e := imtest.New(t)
	var g *im.Gateway
	e.Host.Load(kernel.Spec{Name: "g", Apply: func(c *kernel.Context) error {
		g = im.New(c, "feishu", im.Config{})
		return nil
	}}, kernel.LoadOptions{})
	api := feishu.NewAPI(g, lark.NewClient("cli_x", "app-secret-xyz", lark.WithOpenBaseUrl(srv.URL)))
	tr := feishu.New(g, feishu.Config{})
	tr.SetAPI(api)
	if err := tr.React(t.Context(), "om_1", im.ReactionWorking); err != nil {
		t.Fatal(err)
	}
	if err := tr.React(t.Context(), "om_1", im.ReactionDone); err == nil || !strings.Contains(err.Error(), "231002") {
		t.Fatalf("reaction error = %v", err)
	}
	if id, err := api.Create(context.Background(), "oc_1", "interactive", "{}"); err != nil || id != "om_new" {
		t.Fatal(id, err)
	}
	if id, _, err := api.Reply(context.Background(), "om_1", "interactive", "{}", true); err != nil || id != "om_new" {
		t.Fatal(id, err)
	}
	if _, err := api.Create(context.Background(), "ou_empty", "interactive", "{}"); err == nil {
		t.Fatal("missing create receipt treated as delivery")
	}
	if _, _, err := api.Reply(context.Background(), "om_empty", "interactive", "{}", true); err == nil {
		t.Fatal("missing reply receipt treated as delivery")
	}
	if err := api.Patch(context.Background(), "om_bad", "{}"); err == nil || !strings.Contains(err.Error(), "230001") {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	all := strings.Join(paths, "\n")
	for _, want := range []string{"POST /open-apis/im/v1/messages?receive_id_type=chat_id", "POST /open-apis/im/v1/messages/om_1/reply", "PATCH /open-apis/im/v1/messages/om_bad"} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %s in\n%s", want, all)
		}
	}
}

func TestSDKBriefRequestIDs(t *testing.T) {
	type request struct {
		UUID          string `json:"uuid"`
		Type          string `json:"msg_type"`
		ReplyInThread bool   `json:"reply_in_thread"`
	}
	requests := make(chan request, 6)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "test", "expire": 7200})
			return
		}
		var body request
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "om_one"}})
	}))
	defer srv.Close()
	e := imtest.New(t)
	g := im.New(e.Host.Root(), "feishu", im.Config{})
	tr := feishu.New(g, feishu.Config{})
	tr.SetAPI(feishu.NewAPI(g, lark.NewClient("cli_ids", "fake", lark.WithOpenBaseUrl(srv.URL))))
	for _, tc := range []struct {
		parent, id string
		private    bool
	}{
		{"", "daily", false},
		{"om_parent", "requested", false},
		{"", "daily", false},
		{"om_parent", "requested", true},
		{"", "", false},
	} {
		m := im.Message{Chat: "oc_one", ReplyTo: tc.parent, Private: tc.private, RequestID: tc.id, Body: "sample", Report: tc.id != ""}
		if _, err := tr.Post(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		want := request{UUID: tc.id, Type: "interactive", ReplyInThread: tc.parent != "" && !tc.private}
		if !m.Report {
			want.Type = "text"
		}
		if got := imtest.Recv(t, requests); got != want {
			t.Fatalf("got %+v want %+v", got, want)
		}
	}
}

func TestFeishuReportPreservesMarkdownAndTables(t *testing.T) {
	e := imtest.New(t)
	api, _ := approvalGateway(t, e, "ou_7")
	a := e.Agent("Monitor")
	title := "生产巡检"
	header := "| 服务 | 错误数 |\n| --- | ---: |"
	body := "## 日报\n\n" + header + "\n" + strings.Repeat("| 测试服务 | 123 |\n", 410) + "\n**待办** 核实尾部数据。"
	got := e.Notify.SendReport(t.Context(), notify.Notification{Title: title, Body: "preview", Kind: notify.KindRoutine, Agent: a.ID()}, notify.Report{Body: body, Allowed: func() bool { return true }})
	created, _, _ := api.snap()
	if len(created) < 2 || len(got) != 1 || got[0].Status != "sent" || got[0].Sent != len(created) {
		t.Fatal(len(created), got)
	}
	var joined strings.Builder
	for i, raw := range created {
		var post map[string]struct{ Content [][]map[string]string }
		if err := json.Unmarshal([]byte(raw), &post); err != nil {
			t.Fatal(err)
		}
		rows := post["zh_cn"].Content
		if len(rows) != 1 || len(rows[0]) != 1 || rows[0][0]["tag"] != "md" {
			t.Fatal("not a native Markdown post", i)
		}
		text := rows[0][0]["text"]
		if !strings.Contains(text, fmt.Sprintf("（%d/%d）", i+1, len(created))) || strings.Contains(text, "测试服务") && !strings.Contains(text, header) {
			t.Fatal("missing numbering or table header", i)
		}
		joined.WriteString(text)
	}
	if !strings.HasPrefix(joined.String(), title+"\n") || strings.Count(joined.String(), "测试服务") != 410 || !strings.Contains(joined.String(), "核实尾部数据") {
		t.Fatal("report text was clipped")
	}
}

type rejectedReport struct{}

func (rejectedReport) Error() string     { return "sensitive response" }
func (rejectedReport) PlatformCode() int { return 98765 }

func TestFeishuReportStopsOnUnconfirmedPage(t *testing.T) {
	e := imtest.New(t)
	api, _ := approvalGateway(t, e, "ou_7")
	a := e.Agent("Monitor")
	api.failCreate = func(seq int) error {
		if seq == 2 {
			return rejectedReport{}
		}
		return nil
	}
	report := notify.Report{Body: strings.Repeat("长", im.MaxRelay*3), Allowed: func() bool { return true }}
	got := e.Notify.SendReport(t.Context(), notify.Notification{Agent: a.ID(), Kind: notify.KindRoutine}, report)
	created, _, _ := api.snap()
	if len(created) != 1 || len(got) != 1 || got[0].Status != "failed" || got[0].Code != 98765 || got[0].Sent != 1 || got[0].Total != 3 {
		t.Fatalf("failed receipt: %+v, %d sent", got, len(created))
	}
	raw, _ := json.Marshal(got)
	if strings.Contains(string(raw), "sensitive") {
		t.Fatal("provider message leaked into report history")
	}
}

func threadMsgEvent(user, chatType, msgID, text, rootID, parentID, threadID string, mentions ...*larkim.MentionEvent) *larkim.P2MessageReceiveV1 {
	c, _ := json.Marshal(map[string]string{"text": text})
	m := &larkim.EventMessage{
		MessageId:   sp(msgID),
		ChatId:      sp("oc_1"),
		ChatType:    sp(chatType),
		MessageType: sp("text"),
		Content:     sp(string(c)),
		Mentions:    mentions,
	}
	if rootID != "" {
		m.RootId = sp(rootID)
	}
	if parentID != "" {
		m.ParentId = sp(parentID)
	}
	if threadID != "" {
		m.ThreadId = sp(threadID)
	}
	return &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender:  &larkim.EventSender{SenderId: &larkim.UserId{OpenId: sp(user)}, SenderType: sp("user")},
			Message: m,
		},
	}
}

func TestFeishuGroupThreadReplyAndContinuity(t *testing.T) {
	e := imtest.New(t)
	api, ev := approvalGateway(t, e, "ou_7")
	api.replyThread = "omt_1"
	kai := e.Agent("Kai")

	// Unmentioned top-level topic-group post carries thread_id only: must not
	// be treated as directly addressed.
	unmentioned, ok := feishu.Inbound(threadMsgEvent("ou_7", "group", "om_topic_noise", "随便聊聊", "", "", "omt_other"))
	if !ok || unmentioned.Direct || unmentioned.Thread != "omt_other" {
		t.Fatalf("unexpected topic-group unmentioned inbound: %+v", unmentioned)
	}
	ev.Message(t.Context(), unmentioned)
	if len(kai.Queue()) != 0 {
		t.Fatal("unmentioned topic-group post should not enqueue")
	}

	// Turn 1: top-level group message with @bot @kai starts a thread reply.
	t1, ok := feishu.Inbound(threadMsgEvent("ou_7", "group", "om_root", "@_user_1 @kai 查下今天订单", "", "", "",
		&larkim.MentionEvent{Key: sp("@_user_1"), MentionedType: sp("bot"), Name: sp("Crew")}))
	if !ok || t1.Private || !t1.Direct || t1.Thread != "" {
		t.Fatalf("unexpected turn 1 inbound: %+v", t1)
	}
	ev.Message(t.Context(), t1)
	q1, ok := kai.Claim()
	if !ok {
		t.Fatal("expected turn 1 queued")
	}
	e.EndTurn(kai, q1, "今天有 12 笔订单")
	imtest.Eventually(t, func() bool { _, r, _ := api.snap(); return len(r) == 1 })
	created, replies, _ := api.snap()
	if len(created) != 0 || replies[0].msgID != "om_root" || !replies[0].inThread || replies[0].content != `{"text":"今天有 12 笔订单"}` {
		t.Fatalf("turn 1 reply must open a thread: created=%d reply=%+v", len(created), replies[0])
	}

	// Turn 2: follow-up inside the thread (root_id=om_root, parent_id=om_root, thread_id=omt_1)
	// without re-mentioning @bot or @kai.
	t2, ok := feishu.Inbound(threadMsgEvent("ou_7", "group", "om_follow1", "按渠道拆一下", "om_root", "om_root", "omt_1"))
	if !ok || t2.Thread != "om_root" || t2.Private {
		t.Fatalf("unexpected turn 2 inbound: %+v", t2)
	}
	ev.Message(t.Context(), t2)
	q2, ok := kai.Claim()
	if !ok || q2.Session != q1.Session {
		t.Fatalf("turn 2 lost session continuity: q1=%s q2=%+v", q1.Session, q2)
	}
	e.EndTurn(kai, q2, "渠道 A 8 笔，渠道 B 4 笔")
	imtest.Eventually(t, func() bool { _, r, _ := api.snap(); return len(r) == 2 })
	_, replies, _ = api.snap()
	if replies[1].msgID != "om_follow1" || !replies[1].inThread {
		t.Fatalf("turn 2 reply did not stay in thread: %+v", replies[1])
	}

	// Turn 3: follow-up quoting an unrelated message inside the same thread
	// (parent_id differs, root_id still points to om_root).
	t3, ok := feishu.Inbound(threadMsgEvent("ou_7", "group", "om_follow2", "再看下退款率", "om_root", "om_untracked_quote", "omt_1"))
	if !ok || t3.Thread != "om_root" {
		t.Fatalf("expected root_id priority over parent_id, got %+v", t3)
	}
	ev.Message(t.Context(), t3)
	q3, ok := kai.Claim()
	if !ok || q3.Session != q1.Session {
		t.Fatalf("turn 3 quoting another message inside thread split session: q1=%s q3=%+v", q1.Session, q3)
	}
	e.EndTurn(kai, q3, "退款率 1.2%")
	imtest.Eventually(t, func() bool { _, r, _ := api.snap(); return len(r) == 3 })
	_, replies, _ = api.snap()
	if replies[2].msgID != "om_follow2" || !replies[2].inThread {
		t.Fatalf("turn 3 reply did not stay in thread: %+v", replies[2])
	}

	// Turn 4: follow-up carrying only thread_id (omt_1) still resolves to the
	// bound session because ref.Thread from reply 1 was bound.
	t4, ok := feishu.Inbound(threadMsgEvent("ou_7", "group", "om_follow3", "谢谢，导出汇总", "", "", "omt_1"))
	if !ok || t4.Thread != "omt_1" {
		t.Fatalf("unexpected thread_id-only inbound: %+v", t4)
	}
	ev.Message(t.Context(), t4)
	q4, ok := kai.Claim()
	if !ok || q4.Session != q1.Session {
		t.Fatalf("turn 4 thread_id-only follow-up split session: q1=%s q4=%+v", q1.Session, q4)
	}
	e.EndTurn(kai, q4, "汇总已准备好")
	imtest.Eventually(t, func() bool { _, r, _ := api.snap(); return len(r) == 4 })
	_, replies, _ = api.snap()
	if replies[3].msgID != "om_follow3" || !replies[3].inThread {
		t.Fatalf("turn 4 reply must target message_id (not omt_) in thread: %+v", replies[3])
	}
}

func TestFeishuGroupLongReplyStaysInThread(t *testing.T) {
	e := imtest.New(t)
	api, ev := approvalGateway(t, e, "ou_7")
	api.replyThread = "omt_long"
	a := e.Agent("Kai")
	in, ok := feishu.Inbound(threadMsgEvent("ou_7", "group", "om_long_q", "@_user_1 @kai 详细总结", "", "", "",
		&larkim.MentionEvent{Key: sp("@_user_1"), MentionedType: sp("bot")}))
	if !ok {
		t.Fatal("missing inbound")
	}
	ev.Message(t.Context(), in)
	q, ok := a.Claim()
	if !ok {
		t.Fatal("expected queued message")
	}
	body := strings.Repeat("长", im.MaxRelay*4+10)
	wantParts := 5
	e.EndTurn(a, q, body)
	imtest.Eventually(t, func() bool { _, r, _ := api.snap(); return len(r) >= wantParts })
	created, replies, patches := api.snap()
	if len(created)+len(patches) != 0 || len(replies) != wantParts {
		t.Fatalf("creates=%d replies=%d patches=%d", len(created), len(replies), len(patches))
	}
	for i, part := range im.SplitReply(body, im.MaxRelay) {
		want, _ := json.Marshal(map[string]string{"text": part})
		if replies[i].msgID != "om_long_q" || replies[i].content != string(want) || !replies[i].inThread {
			t.Fatalf("group chunk %d escaped thread: %+v", i+1, replies[i])
		}
	}
}

func TestFeishuGroupThreadApprovalCard(t *testing.T) {
	e := imtest.New(t)
	api, ev := approvalGateway(t, e, "ou_7")
	api.replyThread = "omt_appr"
	kai := e.Agent("Kai")

	in, ok := feishu.Inbound(threadMsgEvent("ou_7", "group", "om_deploy_q", "@_user_1 @kai 发布到生产", "", "", "",
		&larkim.MentionEvent{Key: sp("@_user_1"), MentionedType: sp("bot")}))
	if !ok {
		t.Fatal("missing inbound")
	}
	ev.Message(t.Context(), in)
	q, ok := kai.Claim()
	if !ok {
		t.Fatal("expected queued message")
	}
	ss, err := e.Agents.Sessions().Get(q.Session)
	if err != nil {
		t.Fatal(err)
	}
	call := tools.Call{ID: session.NewID("call"), Name: "deploy", Args: json.RawMessage(`{}`), Agent: kai.ID(), Session: ss, OriginInput: q.ID}
	done := make(chan tools.Execution, 1)
	go func() { done <- e.Tools.Run(t.Context(), e.Host.Root(), call) }()

	// Approval card for an IM group turn must be replied into that thread,
	// not posted as a top-level message in the main stream.
	imtest.Eventually(t, func() bool { _, r, _ := api.snap(); return len(r) == 1 })
	created, replies, _ := api.snap()
	if len(created) != 0 || replies[0].msgID != "om_deploy_q" || replies[0].msgType != "interactive" || !replies[0].inThread {
		t.Fatalf("approval card did not land in thread: created=%d replies=%+v", len(created), replies)
	}
	allow := firstButton(t, replies[0].content)
	ref := im.Ref{Chat: "oc_1", ID: "om_r1"}
	imtest.Eventually(t, func() bool { return strings.Contains(pressCard(t, ev, allow, ref), "已提交批准") })
	if exe := imtest.Recv(t, (<-chan tools.Execution)(done)); exe.Outcome != approval.OutcomeAllowedOnce {
		t.Fatalf("approval outcome = %v", exe.Outcome)
	}
	imtest.Eventually(t, func() bool {
		_, _, p := api.snap()
		return len(p) == 1 && p[0][0] == "om_r1" && strings.Contains(p[0][1], "已批准 · Kai") && !strings.Contains(p[0][1], "ap:")
	})
}

func TestFeishuP2PRepliesWithoutThread(t *testing.T) {
	e := imtest.New(t)
	api, ev := approvalGateway(t, e, "ou_7")
	kai := e.Agent("Kai")

	// Top-level P2P message
	in1, ok := feishu.Inbound(threadMsgEvent("ou_7", "p2p", "om_p1", "@kai 第一句", "", "", ""))
	if !ok || !in1.Private || !in1.Direct {
		t.Fatalf("unexpected p2p inbound: %+v", in1)
	}
	ev.Message(t.Context(), in1)
	q1, ok := kai.Claim()
	if !ok {
		t.Fatal("expected p2p turn 1")
	}
	e.EndTurn(kai, q1, "收到第一句")
	imtest.Eventually(t, func() bool { _, r, _ := api.snap(); return len(r) == 1 })

	// Quote-reply in P2P (carries root_id & parent_id, still p2p so no reply_in_thread)
	in2, ok := feishu.Inbound(threadMsgEvent("ou_7", "p2p", "om_p2", "追问一句", "om_p1", "om_p1", ""))
	if !ok || !in2.Private || in2.Thread != "om_p1" {
		t.Fatalf("unexpected p2p quote inbound: %+v", in2)
	}
	ev.Message(t.Context(), in2)
	q2, ok := kai.Claim()
	if !ok || q2.Session != q1.Session {
		t.Fatalf("p2p quote-reply lost session: q1=%s q2=%+v", q1.Session, q2)
	}
	e.EndTurn(kai, q2, "收到追问")
	imtest.Eventually(t, func() bool { _, r, _ := api.snap(); return len(r) == 2 })

	created, replies, _ := api.snap()
	if len(created) != 0 {
		t.Fatalf("unexpected creates: %d", len(created))
	}
	for i, r := range replies {
		if r.inThread {
			t.Fatalf("p2p reply %d unexpectedly set reply_in_thread=true: %+v", i+1, r)
		}
	}
}

func TestSDKAPIReplyInThreadAndFallback(t *testing.T) {
	type seenReq struct {
		path          string
		hasField      bool
		replyInThread bool
		uuid          string
	}
	var mu sync.Mutex
	var reqs []seenReq
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "tenant_access_token": "tok", "expire": 7200})
			return
		}
		var raw map[string]any
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil {
			t.Error(err)
		}
		v, has := raw["reply_in_thread"]
		inThread, _ := v.(bool)
		uuid, _ := raw["uuid"].(string)
		mu.Lock()
		reqs = append(reqs, seenReq{path: r.URL.Path, hasField: has, replyInThread: inThread, uuid: uuid})
		mu.Unlock()

		switch r.URL.Path {
		case "/open-apis/im/v1/messages/om_group/reply":
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "om_r_grp", "thread_id": "omt_grp_1"}})
		case "/open-apis/im/v1/messages/om_p2p/reply":
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "om_r_p2p"}})
		case "/open-apis/im/v1/messages/om_no_thread/reply":
			if inThread {
				json.NewEncoder(w).Encode(map[string]any{"code": 230071, "msg": "does not support reply in thread"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "om_r_fb1"}})
		case "/open-apis/im/v1/messages/om_agg/reply":
			if inThread {
				json.NewEncoder(w).Encode(map[string]any{"code": 230072, "msg": "aggregated message does not support reply in thread"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": map[string]any{"message_id": "om_r_fb2"}})
		case "/open-apis/im/v1/messages/om_err/reply":
			json.NewEncoder(w).Encode(map[string]any{"code": 230001, "msg": "bad param"})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
		}
	}))
	defer srv.Close()

	e := imtest.New(t)
	g := im.New(e.Host.Root(), "feishu", im.Config{})
	tr := feishu.New(g, feishu.Config{})
	tr.SetAPI(feishu.NewAPI(g, lark.NewClient("cli_th", "sec", lark.WithOpenBaseUrl(srv.URL))))

	// 1. Group reply sends reply_in_thread: true and surfaces returned thread_id.
	ref, err := tr.Post(t.Context(), im.Message{Chat: "oc_g", ReplyTo: "om_group", Body: "hi group"})
	if err != nil || ref.ID != "om_r_grp" || ref.Thread != "omt_grp_1" {
		t.Fatalf("group post: ref=%+v err=%v", ref, err)
	}
	// 2. P2P reply omits reply_in_thread.
	refP2P, err := tr.Post(t.Context(), im.Message{Chat: "oc_p", ReplyTo: "om_p2p", Private: true, Body: "hi dm"})
	if err != nil || refP2P.ID != "om_r_p2p" {
		t.Fatalf("p2p post: ref=%+v err=%v", refP2P, err)
	}
	// 3. Fallback on 230071 (unsupported chat) and 230072 (aggregated message).
	refFB1, err := tr.Post(t.Context(), im.Message{Chat: "oc_g", ReplyTo: "om_no_thread", RequestID: "req-1", Body: "fallback 1"})
	if err != nil || refFB1.ID != "om_r_fb1" {
		t.Fatalf("230071 fallback: ref=%+v err=%v", refFB1, err)
	}
	refFB2, err := tr.Post(t.Context(), im.Message{Chat: "oc_g", ReplyTo: "om_agg", RequestID: "req-2", Body: "fallback 2"})
	if err != nil || refFB2.ID != "om_r_fb2" {
		t.Fatalf("230072 fallback: ref=%+v err=%v", refFB2, err)
	}
	// 4. Other API errors (230001) must NOT retry.
	if _, err := tr.Post(t.Context(), im.Message{Chat: "oc_g", ReplyTo: "om_err", Body: "bad"}); err == nil || !strings.Contains(err.Error(), "230001") {
		t.Fatalf("expected 230001 error, got %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	// Expected sequence: group(true), p2p(omitted), 230071(true)+fallback(omitted), 230072(true)+fallback(omitted), 230001(true only).
	if len(reqs) != 7 {
		t.Fatalf("expected 7 HTTP reply calls, got %d: %+v", len(reqs), reqs)
	}
	if !reqs[0].hasField || !reqs[0].replyInThread {
		t.Fatalf("group call missing reply_in_thread=true: %+v", reqs[0])
	}
	if reqs[1].hasField && reqs[1].replyInThread {
		t.Fatalf("p2p call must not set reply_in_thread=true: %+v", reqs[1])
	}
	if !reqs[2].replyInThread || reqs[3].replyInThread || reqs[3].uuid != "req-1" {
		t.Fatalf("230071 fallback mismatch: %+v -> %+v", reqs[2], reqs[3])
	}
	if !reqs[4].replyInThread || reqs[5].replyInThread || reqs[5].uuid != "req-2" {
		t.Fatalf("230072 fallback mismatch: %+v -> %+v", reqs[4], reqs[5])
	}
	if !reqs[6].replyInThread {
		t.Fatalf("230001 initial call mismatch: %+v", reqs[6])
	}
}
