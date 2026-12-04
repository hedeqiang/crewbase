package llm

import (
	"context"
	"testing"

	"github.com/hedeqiang/crewbase/kernel"
)

func TestEstimateAttachmentBeforeLoading(t *testing.T) {
	for _, c := range []struct {
		at  Attachment
		min int
		max int
	}{
		{Attachment{Name: "a.png", Mime: "image/png", Size: 900_000}, 1600, 1600},
		{Attachment{Name: "r.txt", Mime: "text/plain", Size: 273_780}, 60_000, 75_000},
		{Attachment{Name: "huge.txt", Mime: "text/plain", Size: 50_000_000}, 120_000, 120_000},
		{Attachment{Name: "d.pdf", Mime: "application/pdf", Size: 400_000}, 11_000, 12_000},
		{Attachment{Name: "loaded.txt", Mime: "text/plain", Size: 273_780, Text: "short"}, 1, 10},
		{Attachment{Name: "x", Mime: "text/plain", Size: 10, Tokens: 777}, 777, 777},
	} {
		if n := EstimateAttachment(&c.at); n < c.min || n > c.max {
			t.Errorf("%s: %d not in [%d, %d]", c.at.Name, n, c.min, c.max)
		}
	}
}

func TestEstimateRequestCountsToolResultAttachments(t *testing.T) {
	base := Request{
		Messages: []Message{{
			Role: RoleTool,
			Parts: []Part{{
				Type: "tool_result",
				ToolResult: &ToolResult{
					CallID:  "c1",
					Content: "ok",
				},
			}},
		}},
	}
	withImg := Request{
		Messages: []Message{{
			Role: RoleTool,
			Parts: []Part{{
				Type: "tool_result",
				ToolResult: &ToolResult{
					CallID:  "c1",
					Content: "ok",
					Attachments: []Attachment{
						{Name: "shot.png", Mime: "image/png", Size: 500_000},
					},
				},
			}},
		}},
	}
	diff := EstimateRequest(withImg) - EstimateRequest(base)
	if diff != 1600 {
		t.Fatalf("expected tool result image attachment to add 1600 tokens, got diff=%d", diff)
	}
}

type stubAdapter struct {
	id     string
	models []ModelInfo
}

func (s *stubAdapter) ID() string                                       { return s.id }
func (s *stubAdapter) Kind() string                                     { return "test" }
func (s *stubAdapter) Models(context.Context) ([]ModelInfo, error)      { return s.models, nil }
func (s *stubAdapter) Stream(context.Context, Request, func(Chunk) error) (Response, error) {
	return Response{}, nil
}

type stubSwitches map[string]bool

func (s stubSwitches) Off(provider, model string) bool { return s[provider+"/"+model] }

func TestModelsOfDoesNotMutateAdapterSlice(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()

	backing := []ModelInfo{
		{ID: "m1", Provider: "p", Enabled: true},
		{ID: "m2", Provider: "p", Enabled: true},
	}
	ad := &stubAdapter{id: "p", models: backing}
	reg := NewRegistry()
	reg.Register(h.Root(), ad)
	reg.SetSwitches(h.Root(), stubSwitches{"p/m1": true})

	got, err := reg.ModelsOf(context.Background(), ad)
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Enabled || !got[1].Enabled {
		t.Fatalf("expected m1 disabled and m2 enabled, got %+v", got)
	}
	if !backing[0].Enabled {
		t.Fatal("ModelsOf mutated the adapter's backing slice")
	}
}
