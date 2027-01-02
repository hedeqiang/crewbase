package agentloop

import (
	"context"
	"encoding/json"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestIsPureLocalModelFailClosed(t *testing.T) {
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, item := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{llm.Plugin, nil},
		// Load agents with NO defaultModels and before mock models are registered
		// so we can create an agent whose Spec().Models is genuinely empty.
		{agent.Plugin, map[string]any{"root": root}},
		{Plugin, nil},
	} {
		if _, err := h.Load(item.s, kernel.LoadOptions{Config: item.cfg}); err != nil {
			t.Fatalf("load %s: %v", item.s.Name, err)
		}
	}

	r := h.Root()
	agents := kernel.Use[*agent.Registry](r, agent.ServiceKey)
	llms := kernel.Use[*llm.Registry](r, llm.ServiceKey)

	emptyAgent, err := agents.Create(agent.Spec{Name: "NoModels"})
	if err != nil {
		t.Fatal(err)
	}
	if len(emptyAgent.Spec().Models) != 0 {
		t.Fatalf("expected empty Spec().Models, got %v", emptyAgent.Spec().Models)
	}

	// Register one local adapter ("ollama") and one cloud adapter ("openai").
	localAd := mock.New("ollama", 128000)
	localAd.SetKind("local")
	if err := llms.Register(r, localAd); err != nil {
		t.Fatal(err)
	}
	cloudAd := mock.New("openai", 128000)
	if err := llms.Register(r, cloudAd); err != nil {
		t.Fatal(err)
	}

	// Ensure emptyAgent's Spec().Models stays empty even after adapters register.
	if len(emptyAgent.Spec().Models) != 0 {
		if err := emptyAgent.Update(func(sp *agent.Spec) { sp.Models = nil }); err != nil {
			t.Fatal(err)
		}
	}

	pureLocalAgent, err := agents.Create(agent.Spec{
		Name:   "PureLocal",
		Models: []llm.ModelRef{{Provider: "ollama", Model: "default"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	mixedAgent, err := agents.Create(agent.Spec{
		Name: "Mixed",
		Models: []llm.ModelRef{
			{Provider: "ollama", Model: "default"},
			{Provider: "openai", Model: "default"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	cloudAgent, err := agents.Create(agent.Spec{
		Name:   "Cloud",
		Models: []llm.ModelRef{{Provider: "openai", Model: "default"}},
	})
	if err != nil {
		t.Fatal(err)
	}

	l := &loop{llms: llms}
	localRef := llm.ModelRef{Provider: "ollama", Model: "default"}
	cloudRef := llm.ModelRef{Provider: "openai", Model: "default"}

	if l.isPureLocalModel(nil, nil, localRef) {
		t.Fatal("nil agent must fail closed (isPureLocalModel == false)")
	}
	if l.isPureLocalModel(emptyAgent, nil, localRef) {
		t.Fatal("agent with empty Spec().Models must fail closed (isPureLocalModel == false)")
	}
	if !l.isPureLocalModel(pureLocalAgent, nil, localRef) {
		t.Fatal("agent with only local models should report isPureLocalModel == true")
	}
	chSess, err := kernel.Use[*session.Store](r, session.ServiceKey).Create(session.Meta{Kind: "channel", Title: "shared", Agents: []string{pureLocalAgent.ID(), cloudAgent.ID()}})
	if err != nil {
		t.Fatal(err)
	}
	if l.isPureLocalModel(pureLocalAgent, chSess, localRef) {
		t.Fatal("multi-agent channel session must fail closed (isPureLocalModel == false)")
	}
	if l.isPureLocalModel(mixedAgent, nil, localRef) {
		t.Fatal("agent with local primary + cloud fallback must fail closed (isPureLocalModel == false)")
	}
	if l.isPureLocalModel(cloudAgent, nil, cloudRef) {
		t.Fatal("cloud agent must report isPureLocalModel == false")
	}

	// End-to-end turn check: empty Spec().Models + explicit local in.Model
	// override must NOT annotate tool execution ctx with IsLocalModel(ctx)==true.
	var toolRan atomic.Bool
	var sawLocal atomic.Bool
	kernel.Use[*tools.Registry](r, tools.ServiceKey).Register(r, &tools.Tool{
		Name:     "probe_local",
		Category: tools.CategoryRead,
		Params:   tools.Schema(map[string]any{}),
		Execute: func(ctx context.Context, _ tools.Call) (tools.Result, error) {
			toolRan.Store(true)
			sawLocal.Store(IsLocalModel(ctx))
			return tools.Text("ok"), nil
		},
	})
	var step atomic.Int32
	localAd.Script = func(req llm.Request) (llm.Response, error) {
		if step.Add(1) == 1 {
			return llm.Response{
				StopReason: "tool_use",
				Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{
					Type:     "tool_call",
					ToolCall: &llm.ToolCall{ID: "c1", Name: "probe_local", Args: json.RawMessage(`{}`)},
				}}},
			}, nil
		}
		return llm.Response{StopReason: "end", Message: llm.TextMessage(llm.RoleAssistant, "done")}, nil
	}

	end, err := RunInput(t.Context(), r, emptyAgent, agent.Input{
		Text:  "run probe",
		Model: &localRef,
	}, nil)
	if err != nil || end.Status != "completed" {
		t.Fatalf("empty-models turn with local override failed: end=%+v err=%v", end, err)
	}
	if !toolRan.Load() {
		t.Fatal("expected probe_local tool to run")
	}
	if sawLocal.Load() {
		t.Fatal("empty Spec().Models + local in.Model override must stay fail-closed (IsLocalModel == false)")
	}
}
