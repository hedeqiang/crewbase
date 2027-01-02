package feishu

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	larkim "github.com/larksuite/oapi-sdk-go/v3/service/im/v1"

	"github.com/hedeqiang/crewbase/features/im"
)

const maxFeishuResourceBytes = 20 << 20 // 20 MiB

// MediaAPI is an optional extension of API supporting binary image/file
// download and upload. sdkAPI implements both API and MediaAPI.
type MediaAPI interface {
	DownloadResource(ctx context.Context, messageID, fileKey, resType string) ([]byte, string, error)
	UploadImage(ctx context.Context, data []byte) (string, error)
	UploadFile(ctx context.Context, fileType, fileName string, data []byte) (string, error)
}

// Native chat replies are sent once. Only approval cards need patching.
func (t *Transport) SupportsStreaming() bool { return false }

// Download implements im.MediaTransport.
func (t *Transport) Download(ctx context.Context, messageID string, att im.Attachment) ([]byte, string, error) {
	api, err := t.client()
	if err != nil {
		return nil, "", err
	}
	ma, ok := api.(MediaAPI)
	if !ok {
		return nil, "", errors.New("feishu: media download unsupported by client")
	}
	resType := "file"
	if att.Kind == "image" {
		resType = "image"
	}
	return ma.DownloadResource(ctx, messageID, att.Key, resType)
}

// SendAttachment implements im.MediaTransport: uploads a workspace image or
// file to Feishu and sends it to chat (or replies to replyTo).
func (t *Transport) SendAttachment(ctx context.Context, chat, replyTo string, att im.Attachment) (im.Ref, error) {
	api, err := t.client()
	if err != nil {
		return im.Ref{}, err
	}
	ma, ok := api.(MediaAPI)
	if !ok {
		return im.Ref{}, errors.New("feishu: media upload unsupported by client")
	}
	data := att.Data
	if len(data) == 0 && att.Path != "" {
		f, err := os.Open(att.Path)
		if err != nil {
			return im.Ref{}, fmt.Errorf("feishu read attachment: %w", err)
		}
		defer f.Close()
		if fi, err := f.Stat(); err == nil && fi.Size() > maxFeishuResourceBytes {
			return im.Ref{}, fmt.Errorf("feishu: attachment exceeds %d MiB limit", maxFeishuResourceBytes>>20)
		}
		b, err := io.ReadAll(io.LimitReader(f, maxFeishuResourceBytes+1))
		if err != nil {
			return im.Ref{}, fmt.Errorf("feishu read attachment: %w", err)
		}
		if len(b) > maxFeishuResourceBytes {
			return im.Ref{}, fmt.Errorf("feishu: attachment exceeds %d MiB limit", maxFeishuResourceBytes>>20)
		}
		data = b
	}
	if len(data) == 0 {
		return im.Ref{}, errors.New("feishu: empty attachment")
	}
	if len(data) > maxFeishuResourceBytes {
		return im.Ref{}, fmt.Errorf("feishu: attachment exceeds %d MiB limit", maxFeishuResourceBytes>>20)
	}

	var msgType, content string
	if att.Kind == "image" || strings.HasPrefix(att.Mime, "image/") {
		key, err := ma.UploadImage(ctx, data)
		if err != nil {
			return im.Ref{}, err
		}
		b, _ := json.Marshal(map[string]string{"image_key": key})
		msgType, content = "image", string(b)
	} else {
		name := strings.TrimSpace(att.Name)
		if name == "" && att.Path != "" {
			name = filepath.Base(att.Path)
		}
		if name == "" {
			name = "attachment.bin"
		}
		key, err := ma.UploadFile(ctx, feishuFileType(name), name, data)
		if err != nil {
			return im.Ref{}, err
		}
		b, _ := json.Marshal(map[string]string{"file_key": key})
		msgType, content = "file", string(b)
	}

	reply := replyTo
	if strings.HasPrefix(reply, "omt_") {
		reply = ""
	}
	var id, thread string
	if reply != "" {
		id, thread, err = api.Reply(ctx, reply, msgType, content, t.shouldReplyInThread(ctx, chat, false))
	} else {
		id, err = api.Create(ctx, chat, msgType, content)
	}
	if err != nil {
		return im.Ref{}, err
	}
	return im.Ref{Chat: chat, ID: id, Thread: thread}, nil
}

func feishuFileType(name string) string {
	switch strings.ToLower(strings.TrimPrefix(filepath.Ext(name), ".")) {
	case "pdf":
		return "pdf"
	case "doc", "docx":
		return "doc"
	case "xls", "xlsx":
		return "xls"
	case "ppt", "pptx":
		return "ppt"
	case "opus":
		return "opus"
	case "mp4":
		return "mp4"
	default:
		return "stream"
	}
}

// parsePostContent extracts plain text and inline image attachments from a
// Feishu "post" rich-text message payload.
func parsePostContent(raw string) (string, []im.Attachment) {
	var root map[string]any
	if err := json.Unmarshal([]byte(raw), &root); err != nil {
		return "", nil
	}
	// Post JSON may be direct {"title": ..., "content": [[...]]} or locale-wrapped {"zh_cn": {...}}
	body := root
	if _, hasContent := root["content"]; !hasContent {
		for _, loc := range []string{"zh_cn", "en_us", "ja_jp"} {
			if sub, ok := root[loc].(map[string]any); ok {
				body = sub
				break
			}
		}
	}
	var lines []string
	if title, ok := body["title"].(string); ok && strings.TrimSpace(title) != "" {
		lines = append(lines, strings.TrimSpace(title))
	}
	var atts []im.Attachment
	if rows, ok := body["content"].([]any); ok {
		for _, row := range rows {
			elems, ok := row.([]any)
			if !ok {
				continue
			}
			var sb strings.Builder
			for _, elem := range elems {
				m, ok := elem.(map[string]any)
				if !ok {
					continue
				}
				tag, _ := m["tag"].(string)
				switch tag {
				case "text":
					if t, ok := m["text"].(string); ok {
						sb.WriteString(t)
					}
				case "a":
					if t, ok := m["text"].(string); ok {
						sb.WriteString(t)
					}
					if href, ok := m["href"].(string); ok && href != "" {
						sb.WriteString(" (" + href + ")")
					}
				case "at":
					if name, ok := m["user_name"].(string); ok && name != "" {
						sb.WriteString("@" + name)
					}
				case "img":
					if key, ok := m["image_key"].(string); ok && strings.TrimSpace(key) != "" {
						atts = append(atts, im.Attachment{
							Key:  key,
							Kind: "image",
							Name: key + ".png",
						})
					}
				}
			}
			if line := strings.TrimSpace(sb.String()); line != "" {
				lines = append(lines, line)
			}
		}
	}
	return strings.Join(lines, "\n"), atts
}

// ---- sdkAPI MediaAPI implementation

func (a sdkAPI) DownloadResource(ctx context.Context, messageID, fileKey, resType string) ([]byte, string, error) {
	resp, err := a.c.Im.MessageResource.Get(ctx, larkim.NewGetMessageResourceReqBuilder().
		MessageId(messageID).
		FileKey(fileKey).
		Type(resType).
		Build())
	if err != nil || !resp.Success() {
		if resp != nil {
			return nil, "", a.fail("download resource", err, resp.Code, resp.Msg)
		}
		return nil, "", a.fail("download resource", err, 0, "")
	}
	if resp.File == nil {
		return nil, "", errors.New("feishu download resource: empty body")
	}
	data, err := io.ReadAll(io.LimitReader(resp.File, maxFeishuResourceBytes+1))
	if err != nil {
		return nil, "", fmt.Errorf("feishu download resource read: %w", err)
	}
	if len(data) > maxFeishuResourceBytes {
		return nil, "", fmt.Errorf("feishu download resource exceeds %d MiB limit", maxFeishuResourceBytes>>20)
	}
	return data, http.DetectContentType(data), nil
}

func (a sdkAPI) UploadImage(ctx context.Context, data []byte) (string, error) {
	resp, err := a.c.Im.Image.Create(ctx, larkim.NewCreateImageReqBuilder().
		Body(larkim.NewCreateImageReqBodyBuilder().
			ImageType("message").
			Image(bytes.NewReader(data)).
			Build()).
		Build())
	if err != nil || !resp.Success() {
		if resp != nil {
			return "", a.fail("upload image", err, resp.Code, resp.Msg)
		}
		return "", a.fail("upload image", err, 0, "")
	}
	if resp.Data == nil || str(resp.Data.ImageKey) == "" {
		return "", errors.New("feishu upload image: empty image_key")
	}
	return str(resp.Data.ImageKey), nil
}

func (a sdkAPI) UploadFile(ctx context.Context, fileType, fileName string, data []byte) (string, error) {
	resp, err := a.c.Im.File.Create(ctx, larkim.NewCreateFileReqBuilder().
		Body(larkim.NewCreateFileReqBodyBuilder().
			FileType(fileType).
			FileName(fileName).
			File(bytes.NewReader(data)).
			Build()).
		Build())
	if err != nil || !resp.Success() {
		if resp != nil {
			return "", a.fail("upload file", err, resp.Code, resp.Msg)
		}
		return "", a.fail("upload file", err, 0, "")
	}
	if resp.Data == nil || str(resp.Data.FileKey) == "" {
		return "", errors.New("feishu upload file: empty file_key")
	}
	return str(resp.Data.FileKey), nil
}
