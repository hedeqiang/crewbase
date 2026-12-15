package toolsbasic_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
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
