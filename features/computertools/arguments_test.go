package computertools

import (
	"encoding/json"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/computer"
	"github.com/hedeqiang/crewbase/core/tools"
)

// Both encodings occurred on the same Magpie route. The quoted batch
// must reach the same approval classification as the ordinary array.
func TestComputerArgumentEncoding(t *testing.T) {
	const app = "com.tencent.xinWeChat"
	const steps = `[{"action":"click","x":780,"y":570},{"action":"type","text":"[123]"},{"action":"key","keys":"return"}]`
	for _, quoted := range []bool{false, true} {
		var screenshot, batch any = true, json.RawMessage(steps)
		if quoted {
			screenshot, batch = "true", steps
		}
		raw, err := json.Marshal(map[string]any{"screenshot": screenshot, "actions": batch})
		if err != nil {
			t.Fatal(err)
		}
		var obs observeArgs
		if err := json.Unmarshal(raw, &obs); err != nil || !obs.Screenshot.value {
			t.Fatalf("screenshot quoted=%v: %v", quoted, err)
		}
		actions, err := decodeActions(tools.Call{Name: ToolBatch, Args: raw}, app)
		if err != nil || len(actions) != 3 || actions[0].X != 780 || actions[0].Y != 570 || actions[1].Text != "[123]" {
			t.Fatalf("batch quoted=%v: %+v %v", quoted, actions, err)
		}
		if category, _ := classifyActions(computer.App{ID: app}, nil, actions, ""); category != tools.CategoryPublish {
			t.Fatalf("quoted=%v: Return in chat classified as %q", quoted, category)
		}
	}
}

func TestInvalidComputerBatchIsNotPartiallyDecoded(t *testing.T) {
	call := tools.Call{Name: ToolBatch, Args: json.RawMessage(`{"actions":[{"action":"type","text":"draft"},{"action":"key"}]}`)}
	if actions, err := decodeActions(call, ""); err == nil || len(actions) != 0 {
		t.Fatal("invalid key left an executable prefix")
	}
}
