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

	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/providers/im/feishu"
)

type fakeMediaAPI struct {
	mu      sync.Mutex
	created []struct{ chat, msgType, content string }
	replied []struct{ msgID, msgType, content string }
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

func (f *fakeMediaAPI) Reply(_ context.Context, msgID, msgType, content string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replied = append(f.replied, struct{ msgID, msgType, content string }{msgID, msgType, content})
	return "om_replied", nil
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

func TestFeishuMediaDownloadUploadAndStreaming(t *testing.T) {
	tr := feishu.New(nil, feishu.Config{AppID: "cli_test"})
	if !tr.SupportsStreaming() {
		t.Fatal("expected feishu transport to support streaming")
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
	if err != nil || ref.ID != "om_replied" {
		t.Fatalf("unexpected image send: ref=%+v err=%v", ref, err)
	}
	if len(fake.replied) != 1 || fake.replied[0].msgType != "image" || !strings.Contains(fake.replied[0].content, "img_uploaded_1") {
		t.Fatalf("unexpected replied image payload: %+v", fake.replied)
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
