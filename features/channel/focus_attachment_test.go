package channel

import (
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestMarkFocusFiltersQueuedTurnAttachments(t *testing.T) {
	t.Parallel()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	st, err := session.NewStore(h, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ss, err := st.Create(session.Meta{Kind: "channel", Title: "att", Agents: []string{"a1"}})
	if err != nil {
		t.Fatal(err)
	}
	e1, err := ss.Append(session.TypeUserMessage, "", session.UserMessage{
		From:   "lin",
		To:     "a1",
		Text:   "current request",
		Inputs: map[string]string{"a1": "in_1"},
		Attachments: []llm.Attachment{
			{Path: "uploads/cur.png", Name: "cur.png", Mime: "image/png", Text: "current-image"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	e2, err := ss.Append(session.TypeUserMessage, "", session.UserMessage{
		From:   "lin",
		To:     "a1",
		Text:   "queued secret request",
		Inputs: map[string]string{"a1": "in_2"},
		Attachments: []llm.Attachment{
			{Path: "uploads/queued.pdf", Name: "queued.pdf", Mime: "application/pdf", Text: "queued-secret-pdf"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	msgs := ss.DeriveMessages("a1", map[string]string{"a1": "Ada"}, session.DeriveOptions{})
	marked := markFocus(msgs, focus{
		Seq:     e1.Seq,
		Current: []int64{e1.Seq},
		Queued:  []int64{e2.Seq},
	})

	var sawCurAtt, sawQueuedAtt bool
	for _, m := range marked {
		for _, p := range m.Parts {
			if p.Type == llm.PartAttachment && p.Attachment != nil {
				switch p.Attachment.Name {
				case "cur.png":
					sawCurAtt = true
				case "queued.pdf":
					sawQueuedAtt = true
				}
			}
		}
	}
	if !sawCurAtt {
		t.Fatal("current turn attachment should be preserved")
	}
	if sawQueuedAtt {
		t.Fatal("queued turn attachment leaked into current turn")
	}
}
