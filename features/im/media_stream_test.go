package im_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
)

type streamMediaTransport struct {
	mu      sync.Mutex
	posts   []im.Message
	edits   []im.Message
	sentAtt []im.Attachment
	dlBytes []byte
}

func (s *streamMediaTransport) Run(ctx context.Context, ev im.Events) error {
	ev.Connected(true, nil)
	<-ctx.Done()
	return nil
}

func (s *streamMediaTransport) Post(_ context.Context, m im.Message) (im.Ref, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.posts = append(s.posts, m)
	return im.Ref{Chat: m.Chat, ID: "m_card_1", Thread: m.Thread}, nil
}

func (s *streamMediaTransport) Edit(_ context.Context, _ im.Ref, m im.Message) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.edits = append(s.edits, m)
	return nil
}

func (s *streamMediaTransport) SupportsStreaming() bool { return true }

func (s *streamMediaTransport) Download(_ context.Context, _ string, _ im.Attachment) ([]byte, string, error) {
	return s.dlBytes, "image/png", nil
}

func (s *streamMediaTransport) SendAttachment(_ context.Context, chat, _ string, att im.Attachment) (im.Ref, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sentAtt = append(s.sentAtt, att)
	return im.Ref{Chat: chat, ID: "m_att_1"}, nil
}

func TestGatewayInboundAttachmentAndStreamingCard(t *testing.T) {
	env := imtest.New(t)
	a := env.Agent("Nova")

	tr := &streamMediaTransport{dlBytes: []byte("\x89PNG\r\n\x1a\nFAKEPNG")}
	g, err := im.Start(env.Host.Root(), "feishu", im.Config{
		Channel:      "oc_1",
		AllowUsers:   []string{"ou_1"},
		DefaultAgent: a.ID(),
		RelayReplies: true,
	}, func(_ *im.Gateway) (im.Transport, error) { return tr, nil })
	if err != nil {
		t.Fatal(err)
	}

	// Send inbound image-only message (no text)
	g.Message(context.Background(), im.Inbound{
		User:      im.User{ID: "ou_1", Name: "Alice"},
		Chat:      "oc_1",
		MessageID: "om_in_1",
		Direct:    true,
		Attachments: []im.Attachment{
			{Key: "img_k1", Kind: "image", Name: "screen.png"},
		},
	})

	// Claim enqueued input and verify workspace attachment saved & forwarded
	in, ok := a.Claim()
	if !ok {
		t.Fatal("expected agent input enqueued")
	}
	if len(in.Attachments) != 1 || !strings.HasSuffix(in.Attachments[0].Name, ".png") {
		t.Fatalf("expected 1 saved png attachment, got %+v", in.Attachments)
	}
	absSaved := filepath.Join(a.Workspace(), in.Attachments[0].Path)
	if b, err := os.ReadFile(absSaved); err != nil || string(b) != string(tr.dlBytes) {
		t.Fatalf("saved attachment mismatch: err=%v len=%d", err, len(b))
	}

	// Verify initial thinking card was posted
	tr.mu.Lock()
	postCount := len(tr.posts)
	firstBody := ""
	if postCount > 0 {
		firstBody = tr.posts[0].Body
	}
	tr.mu.Unlock()
	if postCount != 1 || firstBody != "思考中…" {
		t.Fatalf("expected initial streaming card '思考中…', got count=%d body=%q", postCount, firstBody)
	}

	// Simulate streaming chunks & turn completion with an outbound generated image
	st := kernel.Use[*session.Store](env.Host.Root(), session.ServiceKey)
	ss, err := st.Get(in.Session)
	if err != nil {
		t.Fatal(err)
	}
	outImg := filepath.Join(a.Workspace(), "out.png")
	if err := os.WriteFile(outImg, []byte("OUTPNG"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, _ = ss.Append(session.TypeTurnStart, a.ID(), map[string]string{"input": in.ID})
	_, _ = ss.Append(session.TypeToolResult, a.ID(), llm.ToolResult{
		CallID: "c1", Name: "image_generate", Content: "done",
		Attachments: []llm.Attachment{{Path: "out.png", Name: "out.png", Mime: "image/png"}},
	})

	d := kernel.For(env.Host.Root(), a.ID())
	agentloop.TurnStarted.Emit(d, agentloop.TurnStartEvent{Agent: a, Session: ss, Input: in})
	agentloop.Stream.Emit(d, agentloop.StreamEvent{Agent: a.ID(), Session: ss.ID(), Chunk: llm.Chunk{Type: "text", Text: "正在分析截图"}})
	time.Sleep(50 * time.Millisecond)
	agentloop.TurnEnded.Emit(d, agentloop.TurnEndEvent{
		Agent: a.ID(), Session: ss.ID(), Input: in, Text: "分析完成：这是一张测试截图。",
		TurnEnd: agentloop.TurnEnd{Status: "completed", Steps: 1},
	})

	// Wait for async edit finalization & outbound attachment delivery
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tr.mu.Lock()
		done := len(tr.edits) >= 2 && len(tr.sentAtt) == 1
		tr.mu.Unlock()
		if done {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	tr.mu.Lock()
	defer tr.mu.Unlock()
	if len(tr.edits) < 1 {
		t.Fatalf("expected progressive and/or final card edits, got %d", len(tr.edits))
	}
	lastEdit := tr.edits[len(tr.edits)-1]
	if lastEdit.Body != "分析完成：这是一张测试截图。" || lastEdit.Footer != "" {
		t.Fatalf("unexpected finalized card edit: %+v", lastEdit)
	}
	if len(tr.sentAtt) != 1 || tr.sentAtt[0].Name != "out.png" || tr.sentAtt[0].Kind != "image" {
		t.Fatalf("expected outbound out.png sent, got %+v", tr.sentAtt)
	}
}
