package agentloop

import (
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

func TestVisualInputs(t *testing.T) {
	part := func(path, mime string, data []byte) llm.Part {
		return llm.Part{Type: llm.PartAttachment, Attachment: &llm.Attachment{Path: path, Mime: mime, Text: "extracted", Data: data}}
	}
	data := []byte("native data")
	image := part("current.jpg", "image/jpeg", data)
	shot := part("tool.png", "image/png", data)
	shot.Attachment.FromTool = true
	got := visualInputs([]llm.Message{
		{Role: llm.RoleUser, Parts: []llm.Part{part("previous.png", "image/png", data)}},
		{Role: llm.RoleAssistant},
		{Role: llm.RoleUser, Parts: []llm.Part{shot, image, part("text-only.pdf", "application/pdf", nil), part("file.txt", "text/plain", data)}},
		{Role: llm.RoleUser, Parts: []llm.Part{image, part("scan.pdf", "application/pdf", data)}},
	})
	if len(got) != 2 || got[0].Path != "current.jpg" || got[1].Path != "scan.pdf" || got[0].Data != nil || got[0].Text != "" {
		t.Fatalf("unexpected visual input references: %+v", got)
	}
}
