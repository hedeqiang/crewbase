package feishu_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/im/feishu"
)

type fakeMediaAPI struct {
	mu      sync.Mutex
	created []struct{ chat, msgType, content string }
	replied []struct {
		msgID, msgType, content string
		inThread                bool
	}
	patched []struct{ msgID, content string }
	dlData  []byte
	dlMime  string
}

func (f *fakeMediaAPI) Create(_ context.Context, chat, msgType, content string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created = append(f.created, struct{ chat, msgType, content string }{chat, msgType, content})
	return "om_created", nil
}

func (f *fakeMediaAPI) Reply(_ context.Context, msgID, msgType, content string, replyInThread bool) (string, string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replied = append(f.replied, struct {
		msgID, msgType, content string
		inThread                bool
	}{msgID, msgType, content, replyInThread})
	th := ""
	if replyInThread {
		th = "omt_media"
	}
	return "om_replied", th, nil
}

func (f *fakeMediaAPI) Patch(_ context.Context, msgID, content string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.patched = append(f.patched, struct{ msgID, content string }{msgID, content})
	return nil
}

func (f *fakeMediaAPI) DownloadResource(_ context.Context, _, _, _ string) ([]byte, string, error) {
	return f.dlData, f.dlMime, nil
}

func (f *fakeMediaAPI) UploadImage(_ context.Context, _ []byte) (string, error) {
	return "img_uploaded_1", nil
}

func (f *fakeMediaAPI) UploadFile(_ context.Context, _, _ string, _ []byte) (string, error) {
	return "file_uploaded_1", nil
}

func TestFeishuInboundImageFileAndPost(t *testing.T) {
	// Image message
	imgContent, _ := json.Marshal(map[string]string{"image_key": "img_abc"})
	imgEv := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{SenderId: &larkim.UserId{OpenId: sp("ou_1")}, SenderType: sp("user")},
			Message: &larkim.EventMessage{
				MessageId: sp("om_img"), ChatId: sp("oc_1"), ChatType: sp("p2p"),
				MessageType: sp("image"), Content: sp(string(imgContent)),
			},
		},
	}
	in, ok := feishu.Inbound(imgEv)
	if !ok || len(in.Attachments) != 1 || in.Attachments[0].Kind != "image" || in.Attachments[0].Key != "img_abc" {
		t.Fatalf("unexpected image inbound: ok=%v in=%+v", ok, in)
	}

	// File message
	fileContent, _ := json.Marshal(map[string]string{"file_key": "file_xyz", "file_name": "report.pdf"})
	fileEv := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{SenderId: &larkim.UserId{OpenId: sp("ou_1")}, SenderType: sp("user")},
			Message: &larkim.EventMessage{
				MessageId: sp("om_file"), ChatId: sp("oc_1"), ChatType: sp("p2p"),
				MessageType: sp("file"), Content: sp(string(fileContent)),
			},
		},
	}
	inF, ok := feishu.Inbound(fileEv)
	if !ok || len(inF.Attachments) != 1 || inF.Attachments[0].Kind != "file" || inF.Attachments[0].Name != "report.pdf" {
		t.Fatalf("unexpected file inbound: ok=%v in=%+v", ok, inF)
	}

	// Post rich-text message with text + inline image
	postRaw := `{"zh_cn":{"title":"Bug 截图","content":[[{"tag":"text","text":"请看这张图"},{"tag":"img","image_key":"img_inline_1"}]]}}`
	postEv := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{SenderId: &larkim.UserId{OpenId: sp("ou_1")}, SenderType: sp("user")},
			Message: &larkim.EventMessage{
				MessageId: sp("om_post"), ChatId: sp("oc_1"), ChatType: sp("p2p"),
				MessageType: sp("post"), Content: sp(postRaw),
			},
		},
	}
	inP, ok := feishu.Inbound(postEv)
	if !ok || !strings.Contains(inP.Text, "Bug 截图") || !strings.Contains(inP.Text, "请看这张图") || len(inP.Attachments) != 1 || inP.Attachments[0].Key != "img_inline_1" {
		t.Fatalf("unexpected post inbound: ok=%v in=%+v", ok, inP)
	}
}

func TestFeishuMediaDownloadUpload(t *testing.T) {
	tr := feishu.New(nil, feishu.Config{AppID: "cli_test"})
	if tr.SupportsStreaming() {
		t.Fatal("native replies must not create a streaming card")
	}

	fake := &fakeMediaAPI{dlData: []byte("PNGDATA"), dlMime: "image/png"}
	tr.SetAPI(fake)

	data, mime, err := tr.Download(context.Background(), "om_1", im.Attachment{Key: "img_1", Kind: "image"})
	if err != nil || string(data) != "PNGDATA" || mime != "image/png" {
		t.Fatalf("unexpected download: data=%q mime=%q err=%v", string(data), mime, err)
	}

	// Send image from local workspace path
	tmp := filepath.Join(t.TempDir(), "chart.png")
	if err := os.WriteFile(tmp, []byte("FAKEPNG"), 0o644); err != nil {
		t.Fatal(err)
	}
	ref, err := tr.SendAttachment(context.Background(), "oc_1", "om_orig", im.Attachment{Path: tmp, Kind: "image", Mime: "image/png"})
	if err != nil || ref.ID != "om_replied" || ref.Thread != "omt_media" {
		t.Fatalf("unexpected image send: ref=%+v err=%v", ref, err)
	}
	if len(fake.replied) != 1 || fake.replied[0].msgType != "image" || !fake.replied[0].inThread || !strings.Contains(fake.replied[0].content, "img_uploaded_1") {
		t.Fatalf("unexpected replied image payload: %+v", fake.replied)
	}

	// Private (p2p) attachment reply must NOT set reply_in_thread
	refDM, err := tr.SendAttachment(im.WithPrivateChat(context.Background(), true), "oc_dm", "om_dm1", im.Attachment{Path: tmp, Kind: "image", Mime: "image/png"})
	if err != nil || refDM.ID != "om_replied" || refDM.Thread != "" {
		t.Fatalf("unexpected p2p image send: ref=%+v err=%v", refDM, err)
	}
	if len(fake.replied) != 2 || fake.replied[1].inThread {
		t.Fatalf("p2p attachment unexpectedly set reply_in_thread: %+v", fake.replied[1])
	}

	// Send file attachment
	pdfPath := filepath.Join(t.TempDir(), "summary.pdf")
	if err := os.WriteFile(pdfPath, []byte("%PDF-1.4"), 0o644); err != nil {
		t.Fatal(err)
	}
	ref2, err := tr.SendAttachment(context.Background(), "oc_1", "", im.Attachment{Path: pdfPath, Kind: "file", Name: "summary.pdf"})
	if err != nil || ref2.ID != "om_created" {
		t.Fatalf("unexpected file send: ref=%+v err=%v", ref2, err)
	}
	if len(fake.created) != 1 || fake.created[0].msgType != "file" || !strings.Contains(fake.created[0].content, "file_uploaded_1") {
		t.Fatalf("unexpected created file payload: %+v", fake.created)
	}
}

func TestFeishuMediaReplyThreadVsP2P(t *testing.T) {
	for _, tc := range []struct {
		name     string
		chatType string
		wantTh   bool
	}{
		{"group", "group", true},
		{"p2p", "p2p", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := imtest.New(t)
			fake := &fakeMediaAPI{}
			evs := make(chan im.Events, 1)
			spec := kernel.Spec{Name: "feishu-media-test", Apply: func(c *kernel.Context) error {
				cfg := feishu.Config{AppID: "cli_m", Config: im.Config{
					Team: agent.DefaultTeam, Channel: "oc_1", RelayReplies: true,
					AllowUsers: []string{"ou_7"}, ChatUsers: map[string][]string{"oc_1": {"ou_7"}},
				}}
				_, err := im.Start(c, "feishu", cfg.Config, func(g *im.Gateway) (im.Transport, error) {
					tr := feishu.New(g, cfg)
					tr.SetAPI(fake)
					return offline{tr, evs}, nil
				})
				return err
			}}
			if _, err := e.Host.Load(spec, kernel.LoadOptions{}); err != nil {
				t.Fatal(err)
			}
			ev := imtest.Recv(t, (<-chan im.Events)(evs))
			kai := e.Agent("Kai")

			var mentions []*larkim.MentionEvent
			text := "@kai 生成图表和报告"
			if tc.chatType == "group" {
				text = "@_user_1 " + text
				mentions = []*larkim.MentionEvent{{Key: sp("@_user_1"), MentionedType: sp("bot")}}
			}
			in, ok := feishu.Inbound(threadMsgEvent("ou_7", tc.chatType, "om_media_q", text, "", "", "", mentions...))
			if !ok {
				t.Fatal("missing inbound")
			}
			ev.Message(t.Context(), in)
			q, ok := kai.Claim()
			if !ok {
				t.Fatal("expected queued input")
			}
			ss, err := e.Agents.Sessions().Get(q.Session)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(kai.Workspace(), "chart.png"), []byte("PNG"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(kai.Workspace(), "report.pdf"), []byte("%PDF"), 0o600); err != nil {
				t.Fatal(err)
			}
			_, _ = ss.Append(session.TypeTurnStart, kai.ID(), map[string]string{"input": q.ID})
			_, _ = ss.Append(session.TypeToolResult, kai.ID(), llm.ToolResult{
				CallID: "c1", Name: "export", Content: "ok",
				Attachments: []llm.Attachment{
					{Path: "chart.png", Name: "chart.png", Mime: "image/png"},
					{Path: "report.pdf", Name: "report.pdf", Mime: "application/pdf"},
				},
			})
			e.EndTurn(kai, q, "图表和报告已生成")

			imtest.Eventually(t, func() bool {
				fake.mu.Lock()
				defer fake.mu.Unlock()
				return len(fake.replied) == 3
			})
			fake.mu.Lock()
			defer fake.mu.Unlock()
			if len(fake.created) != 0 {
				t.Fatalf("unexpected top-level creates: %+v", fake.created)
			}
			wantTypes := []string{"text", "image", "file"}
			for i, wantType := range wantTypes {
				r := fake.replied[i]
				if r.msgID != "om_media_q" || r.msgType != wantType || r.inThread != tc.wantTh {
					t.Fatalf("%s reply[%d] = %+v, want msgID=om_media_q type=%s inThread=%v", tc.name, i, r, wantType, tc.wantTh)
				}
			}
		})
	}
}
