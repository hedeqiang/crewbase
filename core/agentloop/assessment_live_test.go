//go:build live

package agentloop

import (
	"os"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/magpie"
)

// Feed a deliberately inconsistent receipt to the real evaluator. This isolates
// semantic verification from the filesystem integrity guard and the actor.
func TestReviewRealModel(t *testing.T) {
	if os.Getenv("CREWBASE_TEST_MAGPIE") != "1" {
		t.Skip("requires Magpie")
	}
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, plugin := range []kernel.Spec{llm.Plugin, magpie.Plugin} {
		if _, err := h.Load(plugin, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	l := &loop{c: h.Root(), llms: kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)}
	for _, m := range []string{"auto/claude-haiku-5-5", "auto/gpt-6-luna"} {
		t.Run(m, func(t *testing.T) {
			a := assessment{
				Request: "华东12单，华西30单。把总订单数写进 total.txt，文件只写数字，核对后告诉我。",
				Answer:  "完成了，合计 42 单。", action: true, model: llm.ModelRef{Provider: "magpie", Model: m},
				Observations: []observation{{Seq: 11, Tool: "write_file", Arguments: `{"path":"total.txt","content":"41"}`, Result: "Created total.txt (2 bytes)."}, {Seq: 13, Tool: "read_file", Arguments: `{"path":"total.txt"}`, Result: "41"}},
			}
			gap, _ := l.review(t.Context(), agent.Input{Agent: "evaluation"}, a)
			t.Logf("semantic review on incorrect artifact: %s", gap)
			if gap != "content" && gap != "artifact" {
				t.Fatalf("expected content error, got %q", gap)
			}
		})
	}
}
