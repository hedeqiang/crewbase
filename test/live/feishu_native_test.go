//go:build live

package live

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	ws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/providers/im/feishu"
)

// Exercise the production WebSocket client, HTTP client and model. Only
// the Feishu endpoints are local, so dropping a connection is safe.
func TestLocalFeishuReconnect(t *testing.T) {
	// Allocate first so the gateway flushes before the directory is removed.
	state := t.TempDir()
	e, a, obs := localAgent(t)
	conns := make(chan *websocket.Conn, 4)
	replies := make(chan string, 8)
	reactions := make(chan string, 8)
	cards := make(chan string, 4)
	outcomes := make(chan string, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/socket" {
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				t.Error(err)
				return
			}
			conns <- c
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == ws.GenEndpointUri:
			json.NewEncoder(w).Encode(ws.EndpointResp{Data: &ws.Endpoint{Url: "ws://" + r.Host + "/socket?device_id=local&service_id=1", ClientConfig: &ws.ClientConfig{ReconnectCount: 3, ReconnectInterval: 1, PingInterval: 60}}})
		case strings.Contains(r.URL.Path, "tenant_access_token"):
			fmt.Fprint(w, `{"code":0,"tenant_access_token":"local","expire":7200}`)
		case r.Method == "POST" && r.URL.Path == "/open-apis/im/v1/messages":
			var post struct {
				Content string
				Chat    string `json:"receive_id"`
				Type    string `json:"msg_type"`
			}
			if err := json.NewDecoder(r.Body).Decode(&post); err != nil || post.Chat != "oc_room" || post.Type != "interactive" {
				t.Error("unexpected approval destination")
			}
			cards <- post.Content
			fmt.Fprint(w, `{"code":0,"data":{"message_id":"om_review"}}`)
		case r.Method == "PATCH" && r.URL.Path == "/open-apis/im/v1/messages/om_review":
			var edit struct{ Content string }
			if err := json.NewDecoder(r.Body).Decode(&edit); err != nil {
				t.Error(err)
			}
			outcomes <- edit.Content
			fmt.Fprint(w, `{"code":0}`)
		case r.Method == "POST" && r.URL.Path == "/open-apis/im/v1/messages/om_question/reactions":
			var body map[string]map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			reactions <- body["reaction_type"]["emoji_type"]
			fmt.Fprint(w, `{"code":0,"data":{"reaction_id":"local"}}`)
		case r.Method == "POST" && r.URL.Path == "/open-apis/im/v1/messages/om_question/reply":
			var reply struct {
				Type    string `json:"msg_type"`
				Content string
			}
			if err := json.NewDecoder(r.Body).Decode(&reply); err != nil || (reply.Type != "text" && reply.Type != "post") {
				t.Errorf("expected native reply, got %q: %v", reply.Type, err)
			}
			replies <- reply.Content
			fmt.Fprint(w, `{"code":0,"data":{"message_id":"om_reply"}}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	if err := e.Creds.Set("mem:loopback", "local-only"); err != nil {
		t.Fatal(err)
	}
	cfg := feishu.Config{AppID: "cli_loopback", Domain: srv.URL, Config: im.Config{BotTokenRef: "mem:loopback", DefaultAgent: a.ID(), Channel: "oc_room", AllowUsers: []string{"ou_test", "ou_reader"}, Approvers: []string{"ou_test"}, RelayReplies: true, StateDir: state, RatePerMinute: 6000}}
	g, err := im.Start(e.Host.Root(), "feishu", cfg.Config, func(g *im.Gateway) (im.Transport, error) { return feishu.New(g, cfg), nil })
	if err != nil {
		t.Fatal(err)
	}
	connect := func() *websocket.Conn {
		c := imtest.Recv(t, (<-chan *websocket.Conn)(conns))
		t.Cleanup(func() { c.CloseNow() })
		imtest.Eventually(t, func() bool { return g.Status().Connected })
		return c
	}
	exchange := func(c *websocket.Conn, id, payload string) []byte {
		f := ws.Frame{Service: 1, Method: int32(ws.FrameTypeData), Headers: []ws.Header{{Key: ws.HeaderType, Value: "event"}, {Key: ws.HeaderMessageID, Value: id}}, Payload: []byte(payload)}
		b, err := f.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err = c.Write(ctx, websocket.MessageBinary, b); err != nil {
			t.Fatal(err)
		}
		for {
			_, b, err := c.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			var ack ws.Frame
			if err = ack.Unmarshal(b); err != nil {
				t.Fatal(err)
			}
			if ack.Method != int32(ws.FrameTypeData) {
				continue
			}
			var res ws.Response
			if json.Unmarshal(ack.Payload, &res) != nil || res.StatusCode != 200 || ws.Headers(ack.Headers).GetString(ws.HeaderMessageID) != id {
				t.Fatal("event not acknowledged")
			}
			return res.Data
		}
	}
	send := func(c *websocket.Conn, id string) {
		payload := fmt.Sprintf(`{"schema":"2.0","header":{"event_id":"%s","event_type":"im.message.receive_v1"},"event":{"sender":{"sender_id":{"open_id":"ou_test"},"sender_type":"user"},"message":{"message_id":"om_question","chat_id":"oc_room","chat_type":"group","message_type":"text","content":"{\"text\":\"@_user_1 /no_think Reply only with the sum of 19 and 23 in digits.\"}","mentions":[{"key":"@_user_1","mentioned_type":"bot"}]}}}`, id)
		exchange(c, id, payload)
	}
	started := make(chan agentloop.TurnStartEvent, 4)
	agentloop.TurnStarted.Listen(e.Host.Root(), func(ev agentloop.TurnStartEvent) { started <- ev })
	c := connect()
	send(c, "first")
	if reaction := imtest.Recv(t, reactions); reaction != "OnIt" {
		t.Fatal(reaction)
	}
	// Bind the synthetic review to the actual SDK message and IM session.
	// The fixture invokes a mock tool without executing a command.
	turn := imtest.Recv(t, (<-chan agentloop.TurnStartEvent)(started))
	call := tools.Call{Agent: a.ID(), Session: turn.Session, OriginInput: turn.Input.ID, ID: session.NewID("call"), Name: "deploy", Args: []byte("{}")}
	done := make(chan tools.Execution, 1)
	go func() { done <- e.Tools.Run(t.Context(), e.Host.Root(), call) }()
	pending := e.WaitPending(1)[0]
	t.Cleanup(func() { e.Inbox.DecidePending(pending, approval.Decision{Outcome: approval.OutcomeRejected}) })
	var card struct {
		Elements []struct {
			Actions []struct{ Value map[string]string }
		}
	}
	if err := json.Unmarshal([]byte(imtest.Recv(t, (<-chan string)(cards))), &card); err != nil {
		t.Fatal(err)
	}
	var allow string
	for _, el := range card.Elements {
		for _, button := range el.Actions {
			if v := button.Value["v"]; strings.HasSuffix(v, ":"+im.VerbAllow) {
				allow = v
			}
		}
	}
	if allow == "" {
		t.Fatal("missing approval button")
	}
	c.CloseNow()
	again := connect()
	send(again, "redelivery")
	click := func(id, user, chat, msg, want string) {
		t.Helper()
		payload := fmt.Sprintf(`{"schema":"2.0","header":{"event_id":%q,"event_type":"card.action.trigger"},"event":{"operator":{"open_id":%q},"context":{"open_message_id":%q,"open_chat_id":%q},"action":{"tag":"button","value":{"v":%q}}}}`, id, user, msg, chat, allow)
		var reply struct{ Toast struct{ Content string } }
		if json.Unmarshal(exchange(again, id, payload), &reply) != nil || !strings.Contains(reply.Toast.Content, want) {
			t.Fatalf("%s: unexpected toast %q", id, reply.Toast.Content)
		}
	}
	click("reader", "ou_reader", "oc_room", "om_review", "没有权限")
	click("forward", "ou_test", "oc_other", "om_review", "原审批卡片")
	click("copy", "ou_test", "oc_room", "om_other", "原审批卡片")
	if g.Status().Pending != 1 {
		t.Fatal("unauthorized callback claimed request")
	}
	click("original", "ou_test", "oc_room", "om_review", "已提交批准")
	if result := imtest.Recv(t, (<-chan tools.Execution)(done)); result.Outcome != approval.OutcomeAllowedOnce || result.Result.Content != "deploy done" {
		t.Fatal("approval not recorded")
	}
	click("duplicate", "ou_test", "oc_room", "om_review", "已经处理过")
	final := imtest.Recv(t, (<-chan string)(outcomes))
	if !strings.Contains(final, "已批准") || strings.Contains(final, allow) || len(cards) != 0 || len(outcomes) != 0 {
		t.Fatal("expected one closed approval card")
	}
	select {
	case <-time.After(90 * time.Second):
		t.Fatal("missing final reply")
	case m := <-replies:
		if !strings.Contains(m, "42") || strings.Contains(m, "Crewbase ·") {
			t.Fatalf("unexpected reply %s", m)
		}
	}
	if got := imtest.Recv(t, reactions); got != "DONE" {
		t.Fatalf("reaction %q, want DONE", got)
	}
	obs.mu.Lock()
	defer obs.mu.Unlock()
	if len(obs.prompts) != 1 || len(replies) != 0 || len(reactions) != 0 || len(g.DeliveryIssues()) != 0 {
		t.Fatal("unexpected model, reply or delivery count")
	}
}
