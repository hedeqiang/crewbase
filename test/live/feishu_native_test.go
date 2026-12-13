//go:build live

package live

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	ws "github.com/larksuite/oapi-sdk-go/v3/ws"

	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/providers/im/feishu"
)

// Exercise the production WebSocket client, HTTP client and model. Only
// the Feishu endpoints are local, so dropping a connection is safe.
func TestLocalFeishuReconnect(t *testing.T) {
	e, a, obs := localAgent(t)
	conns := make(chan *websocket.Conn, 4)
	replies := make(chan string, 8)
	edits := make(chan string, 32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/socket" {
			up := websocket.Upgrader{}
			c, err := up.Upgrade(w, r, nil)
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
		case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/reply"):
			replies <- r.URL.Path
			fmt.Fprint(w, `{"code":0,"data":{"message_id":"om_card"}}`)
		case r.Method == "PATCH" && r.URL.Path == "/open-apis/im/v1/messages/om_card":
			var edit struct{ Content string }
			if err := json.NewDecoder(r.Body).Decode(&edit); err != nil {
				t.Error(err)
			}
			edits <- edit.Content
			fmt.Fprint(w, `{"code":0}`)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	if err := e.Creds.Set("mem:loopback", "local-only"); err != nil {
		t.Fatal(err)
	}
	cfg := feishu.Config{AppID: "cli_loopback", Domain: srv.URL, Config: im.Config{BotTokenRef: "mem:loopback", DefaultAgent: a.ID(), AllowUsers: []string{"ou_test"}, RelayReplies: true, StateDir: t.TempDir(), RatePerMinute: 6000}}
	g, err := im.Start(e.Host.Root(), "feishu", cfg.Config, func(g *im.Gateway) (im.Transport, error) { return feishu.New(g, cfg), nil })
	if err != nil {
		t.Fatal(err)
	}
	connect := func() *websocket.Conn {
		c := imtest.Recv(t, (<-chan *websocket.Conn)(conns))
		t.Cleanup(func() { c.Close() })
		imtest.Eventually(t, func() bool { return g.Status().Connected })
		return c
	}
	send := func(c *websocket.Conn, id string) {
		payload := fmt.Sprintf(`{"schema":"2.0","header":{"event_id":"%s","event_type":"im.message.receive_v1"},"event":{"sender":{"sender_id":{"open_id":"ou_test"},"sender_type":"user"},"message":{"message_id":"om_question","chat_id":"oc_room","chat_type":"group","message_type":"text","content":"{\"text\":\"@_user_1 /no_think Reply only with the sum of 19 and 23 in digits.\"}","mentions":[{"key":"@_user_1","mentioned_type":"bot"}]}}}`, id)
		f := ws.Frame{Service: 1, Method: int32(ws.FrameTypeData), Headers: []ws.Header{{Key: ws.HeaderType, Value: "event"}, {Key: ws.HeaderMessageID, Value: id}}, Payload: []byte(payload)}
		b, err := f.Marshal()
		if err != nil {
			t.Fatal(err)
		}
		if err = c.WriteMessage(websocket.BinaryMessage, b); err != nil {
			t.Fatal(err)
		}
		c.SetReadDeadline(time.Now().Add(5 * time.Second))
		for {
			_, b, err := c.ReadMessage()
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
			return
		}
	}
	c := connect()
	send(c, "first")
	if path := imtest.Recv(t, (<-chan string)(replies)); path != "/open-apis/im/v1/messages/om_question/reply" {
		t.Fatal(path)
	}
	c.Close()
	send(connect(), "redelivery")
	deadline := time.After(90 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("missing final card")
		case <-replies:
			t.Fatal("duplicate reply after reconnect")
		case m := <-edits:
			if strings.Contains(m, "生成中") {
				continue
			}
			if !strings.Contains(m, "42") {
				t.Fatalf("unexpected card %s", m)
			}
			imtest.Eventually(t, func() bool { return len(g.DeliveryIssues()) == 0 })
			obs.mu.Lock()
			defer obs.mu.Unlock()
			if len(obs.prompts) != 1 || len(replies) != 0 {
				t.Fatal("duplicate model call or reply")
			}
			return
		}
	}
}
