package feishu

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	lark "github.com/larksuite/oapi-sdk-go/v3"
	larkevent "github.com/larksuite/oapi-sdk-go/v3/event"
	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/hedeqiang/crewbase/features/im"
)

func strPtr(s string) *string { return &s }

func TestGroupHumanReplyDoesNotSetDirect(t *testing.T) {
	c, _ := json.Marshal(map[string]string{"text": "同意，就这么办"})
	ev := &larkim.P2MessageReceiveV1{
		EventV2Base: &larkevent.EventV2Base{},
		Event: &larkim.P2MessageReceiveV1Data{
			Sender: &larkim.EventSender{
				SenderId:   &larkim.UserId{OpenId: strPtr("ou_human_2")},
				SenderType: strPtr("user"),
			},
			Message: &larkim.EventMessage{
				MessageId:   strPtr("om_reply_2"),
				ChatId:      strPtr("oc_group_1"),
				ChatType:    strPtr("group"),
				MessageType: strPtr("text"),
				Content:     strPtr(string(c)),
				RootId:      strPtr("om_human_1"),
				ParentId:    strPtr("om_human_1"),
			},
		},
	}
	in, ok := Inbound(ev)
	if !ok {
		t.Fatal("expected valid inbound")
	}
	if in.Direct {
		t.Fatalf("human-to-human group reply without @bot must not set Direct=true: %+v", in)
	}
	if in.Thread != "om_human_1" {
		t.Fatalf("expected Thread preserved for bound-thread lookup, got %q", in.Thread)
	}
}

type noopMediaAPI struct{}

func (noopMediaAPI) Create(context.Context, string, string, string) (string, error) { return "id", nil }
func (noopMediaAPI) Reply(context.Context, string, string, string, bool) (string, string, error) {
	return "id", "", nil
}
func (noopMediaAPI) Patch(context.Context, string, string) error { return nil }
func (noopMediaAPI) DownloadResource(context.Context, string, string, string) ([]byte, string, error) {
	return nil, "", nil
}
func (noopMediaAPI) UploadImage(context.Context, []byte) (string, error) { return "img_1", nil }
func (noopMediaAPI) UploadFile(context.Context, string, string, []byte) (string, error) {
	return "file_1", nil
}

func TestSendAttachmentRejectsOversizedFileAndUploadNilData(t *testing.T) {
	// 1. Oversized file via Path is rejected without reading >20MiB into memory.
	bigPath := filepath.Join(t.TempDir(), "huge.bin")
	f, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(maxFeishuResourceBytes + 1024); err != nil {
		f.Close()
		t.Fatal(err)
	}
	f.Close()

	tr := New(nil, Config{})
	tr.SetAPI(noopMediaAPI{})
	_, err = tr.SendAttachment(t.Context(), "oc_1", "", im.Attachment{Path: bigPath, Name: "huge.bin"})
	if err == nil || !strings.Contains(err.Error(), "exceeds") {
		t.Fatalf("expected oversized attachment error, got %v", err)
	}

	// 2. UploadImage / UploadFile handle resp.Data == nil / empty key without panic.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "tenant_access_token") {
			_, _ = w.Write([]byte(`{"code":0,"tenant_access_token":"tok","expire":3600}`))
			return
		}
		// Success response with missing "data" field.
		_, _ = w.Write([]byte(`{"code":0,"msg":"ok"}`))
	}))
	defer srv.Close()

	api := sdkAPI{c: lark.NewClient("cli_x", "sec_x", lark.WithOpenBaseUrl(srv.URL))}
	if _, err := api.UploadImage(t.Context(), []byte{1, 2, 3}); err == nil || !strings.Contains(err.Error(), "empty image_key") {
		t.Fatalf("expected empty image_key error without panic, got %v", err)
	}
	if _, err := api.UploadFile(t.Context(), "stream", "a.txt", []byte("hi")); err == nil || !strings.Contains(err.Error(), "empty file_key") {
		t.Fatalf("expected empty file_key error without panic, got %v", err)
	}
}
