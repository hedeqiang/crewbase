package toolsbasic_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/features/toolsbasic"
	"github.com/hedeqiang/crewbase/kernel"
	fslocal "github.com/hedeqiang/crewbase/providers/fs/local"
	sandboxnone "github.com/hedeqiang/crewbase/providers/sandbox/none"
	shelllocal "github.com/hedeqiang/crewbase/providers/shell/local"
)

func TestJobReportKeepsSecretsOut(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": root + "/sessions"}}, {prompt.Plugin, nil}, {tools.Plugin, nil},
		{approval.Plugin, nil}, {credentials.Plugin, map[string]any{"root": root}}, {redact.Plugin, nil},
		{sandboxnone.Plugin, nil}, {fslocal.Plugin, nil}, {shelllocal.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root}}, {toolsbasic.Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	const secretVal = "sk-live-secret-token-9876543210"
	cs := kernel.Use[*credentials.Service](h.Root(), credentials.ServiceKey)
	if err := cs.Set("vault:crewbase/k", secretVal); err != nil {
		t.Fatal(err)
	}
	reg := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)
	agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	a, _ := agents.Create(agent.Spec{Name: "B"})
	ss, _ := a.Session()
	a.Pause()
	run := func(name string, args any) tools.Result {
		b, _ := json.Marshal(args)
		return reg.Run(context.Background(), h.Root(), tools.Call{ID: session.NewID("call"), Name: name, Args: b, Agent: a.ID(), Session: ss, Mode: "host", Workspace: a.Workspace()}).Result
	}
	// foreground: redacted
	if r := run("bash", map[string]any{"command": "echo $K", "secrets": map[string]string{"K": "vault:crewbase/k"}}); strings.Contains(r.Content, secretVal) {
		t.Fatalf("foreground leaked: %s", r.Content)
	}
	run("bash", map[string]any{"command": "echo $K", "background": true, "secrets": map[string]string{"K": "vault:crewbase/k"}})
	deadline := time.Now().Add(5 * time.Second)
	for len(a.Queue()) == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	q := a.Queue()
	if len(q) == 0 {
		t.Fatal("no report")
	}
	if strings.Contains(q[0].Text, secretVal) {
		t.Errorf("LEAK: background job report enqueued with plaintext secret: %q", q[0].Text)
	}
	for _, ev := range ss.Since(0) {
		if strings.Contains(string(ev.Data), secretVal) {
			t.Errorf("LEAK: session event %s persisted plaintext secret", ev.Type)
		}
	}
}

type stubAdapter struct {
	name string
	kind string
}

func (s stubAdapter) ID() string                                      { return s.name }
func (s stubAdapter) Kind() string                                    { return s.kind }
func (s stubAdapter) Models(context.Context) ([]llm.ModelInfo, error) { return nil, nil }
func (s stubAdapter) Stream(context.Context, llm.Request, func(llm.Chunk) error) (llm.Response, error) {
	return llm.Response{}, nil
}

func TestJobOutputRedactsSecretsUTF8AndRechecksLocalModel(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": root + "/sessions"}}, {prompt.Plugin, nil}, {llm.Plugin, nil}, {tools.Plugin, nil},
		{approval.Plugin, nil}, {credentials.Plugin, map[string]any{"root": root}}, {redact.Plugin, nil},
		{sandboxnone.Plugin, nil}, {fslocal.Plugin, nil}, {shelllocal.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root}}, {toolsbasic.Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	llms := kernel.Use[*llm.Registry](h.Root(), llm.ServiceKey)
	llms.Register(h.Root(), stubAdapter{name: "ollama", kind: "local"})
	llms.Register(h.Root(), stubAdapter{name: "openai", kind: "api"})

	const secretVal = "CUSTOM_ROTATED_SECRET_TOKEN_XYZ123"
	cs := kernel.Use[*credentials.Service](h.Root(), credentials.ServiceKey)
	if err := cs.Set("vault:crewbase/rot", secretVal); err != nil {
		t.Fatal(err)
	}
	reg := kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey)
	agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	a, err := agents.Create(agent.Spec{
		Name:   "LocalToCloud",
		Models: []llm.ModelRef{{Provider: "ollama", Model: "llama3"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	a.Pause()

	// Start a background job under pure-local context that outputs a non-vault
	// PEM key, a rotated secret, and multibyte Chinese text, then waits briefly.
	localCtx := agentloop.WithLocalModel(context.Background(), true)
	cmd := `printf '中文日志%.0s' 1 2 3 4 5 6 7 8 9 10; printf '\n-----BEGIN RSA PRIVATE KEY-----\nSECRET_PEM_BODY_1234567890\n-----END RSA PRIVATE KEY-----\n'; printf 'val=%s\n' "$ROT"; sleep 0.3`
	b, _ := json.Marshal(map[string]any{
		"command":    cmd,
		"background": true,
		"secrets":    map[string]string{"ROT": "vault:crewbase/rot"},
	})
	startRes := reg.Run(localCtx, h.Root(), tools.Call{ID: session.NewID("call"), Name: "bash", Args: b, Agent: a.ID(), Session: ss, Mode: "host", Workspace: a.Workspace()}).Result
	if startRes.IsError {
		t.Fatalf("start job failed: %+v", startRes)
	}
	// Remove secret from credentials store (simulating secret rotation > retireGrace)
	// and switch agent to a cloud model while the job is still running (B-31).
	_ = cs.Delete("vault:crewbase/rot")
	if err := a.Update(func(sp *agent.Spec) {
		sp.Models = []llm.ModelRef{{Provider: "openai", Model: "gpt-5"}}
	}); err != nil {
		t.Fatal(err)
	}

	// Wait for completion report in agent queue.
	deadline := time.Now().Add(5 * time.Second)
	for len(a.Queue()) == 0 && time.Now().Before(deadline) {
		time.Sleep(30 * time.Millisecond)
	}
	q := a.Queue()
	if len(q) == 0 {
		t.Fatal("expected completion report")
	}
	if strings.Contains(q[0].Text, "SECRET_PEM_BODY_1234567890") {
		t.Fatalf("B-31 violation: PEM leaked after agent switched to cloud model: %q", q[0].Text)
	}
	if strings.Contains(q[0].Text, secretVal) {
		t.Fatalf("secret leaked in report: %q", q[0].Text)
	}

	// Calling job_output with small max_bytes must still redact j.secrets and remain valid UTF-8.
	outArgs, _ := json.Marshal(map[string]any{"id": "job1", "max_bytes": 50})
	outRes := reg.Run(context.Background(), h.Root(), tools.Call{ID: session.NewID("call"), Name: "job_output", Args: outArgs, Agent: a.ID(), Session: ss, Mode: "host", Workspace: a.Workspace()}).Result
	if outRes.IsError {
		t.Fatalf("job_output failed: %+v", outRes)
	}
	if strings.Contains(outRes.Content, secretVal) || strings.Contains(outRes.Content, "SECRET_PEM_BODY_1234567890") {
		t.Fatalf("job_output leaked secret/PEM: %q", outRes.Content)
	}
	if !utf8.ValidString(outRes.Content) {
		t.Fatalf("job_output produced invalid UTF-8: %q", outRes.Content)
	}
}
