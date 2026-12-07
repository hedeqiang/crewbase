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
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/features/toolsbasic"
	"github.com/hedeqiang/crewbase/kernel"
	fslocal "github.com/hedeqiang/crewbase/providers/fs/local"
	sandboxnone "github.com/hedeqiang/crewbase/providers/sandbox/none"
	shelllocal "github.com/hedeqiang/crewbase/providers/shell/local"
)

func setupSecretsEnv(t *testing.T) (*kernel.Host, *tools.Registry, *session.Session, *credentials.Service, *approval.Inbox, string) {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(func() { h.Close() })
	root := t.TempDir()
	for _, l := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{approval.DesktopPlugin, nil},
		{credentials.Plugin, map[string]any{"root": root}},
		{redact.Plugin, nil},
		{sandboxnone.Plugin, nil},
		{fslocal.Plugin, nil},
		{shelllocal.Plugin, nil},
		{toolsbasic.Plugin, nil},
	} {
		if _, err := h.Load(l.s, kernel.LoadOptions{Config: l.cfg}); err != nil {
			t.Fatalf("load %s: %v", l.s.Name, err)
		}
	}
	r := h.Root()
	reg := kernel.Use[*tools.Registry](r, tools.ServiceKey)
	cs := kernel.Use[*credentials.Service](r, credentials.ServiceKey)
	inbox := kernel.Use[*approval.Inbox](r, approval.InboxKey)
	st := kernel.Use[*session.Store](r, session.ServiceKey)
	ss, err := st.Create(session.Meta{Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	ws := t.TempDir()
	return h, reg, ss, cs, inbox, ws
}

func runTool(t *testing.T, h *kernel.Host, reg *tools.Registry, ss *session.Session, ws, name string, args any) tools.Execution {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	return reg.Run(context.Background(), h.Root(), tools.Call{
		ID:        session.NewID("call"),
		Name:      name,
		Args:      raw,
		Agent:     "kai",
		Mode:      agent.ModeHost,
		Workspace: ws,
		Session:   ss,
	})
}

func waitPending(t *testing.T, inbox *approval.Inbox) approval.Request {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if p := inbox.Pending(); len(p) > 0 {
			return p[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for pending secret request")
	return approval.Request{}
}

func TestRequestSecretAndBashInjectionWithRedaction(t *testing.T) {
	h, reg, ss, cs, inbox, ws := setupSecretsEnv(t)

	const secretVal = "sk-live-secret-token-9876543210"

	// 1. Agent calls request_secret; user fills masked card in Inbox.
	done := make(chan tools.Execution, 1)
	go func() {
		done <- runTool(t, h, reg, ss, ws, "request_secret", map[string]any{
			"name":    "STRIPE_API_KEY",
			"reason":  "查询 Stripe 账单",
			"env_var": "STRIPE_API_KEY",
		})
	}()

	req := waitPending(t, inbox)
	if req.Elicit == nil || req.Elicit.Mode != "secret" || req.Elicit.SecretName != "stripe_api_key" || req.Elicit.EnvHint != "STRIPE_API_KEY" || req.Elicit.Exists {
		t.Fatalf("unexpected secret elicit request: %+v", req.Elicit)
	}
	if !inbox.Decide(req.CallID, approval.Decision{
		Outcome: approval.OutcomeAllowedOnce,
		By:      "desktop",
		Values:  map[string]any{"name": "stripe_key", "value": secretVal},
	}) {
		t.Fatal("Decide returned false")
	}

	ex := <-done
	if ex.Result.IsError {
		t.Fatalf("request_secret failed: %s", ex.Result.Content)
	}
	if !strings.Contains(ex.Result.Content, "vault:crewbase/stripe_key") {
		t.Fatalf("result missing vault ref: %s", ex.Result.Content)
	}
	if strings.Contains(ex.Result.Content, secretVal) {
		t.Fatalf("result leaked plaintext secret: %s", ex.Result.Content)
	}
	for _, ev := range ss.Since(0) {
		if strings.Contains(string(ev.Data), secretVal) {
			t.Fatalf("session event %s leaked plaintext secret", ev.Type)
		}
	}

	// Verify it is actually persisted in the encrypted vault.
	gotVal, err := cs.Resolve(context.Background(), "vault:crewbase/stripe_key")
	if err != nil || gotVal != secretVal {
		t.Fatalf("vault resolve = %q, %v", gotVal, err)
	}

	// 2. Agent calls bash with secrets map: command receives real value in env...
	ex2 := runTool(t, h, reg, ss, ws, "bash", map[string]any{
		"command": `test "$STRIPE_API_KEY" = "` + secretVal + `" && echo "LEN=${#STRIPE_API_KEY}"`,
		"secrets": map[string]string{"STRIPE_API_KEY": "vault:crewbase/stripe_key"},
	})
	if ex2.Result.IsError || !strings.Contains(ex2.Result.Content, "LEN=31") {
		t.Fatalf("bash with secret failed: %+v", ex2.Result)
	}

	// 3. Even if bash accidentally prints $STRIPE_API_KEY, redact scrubs stdout!
	ex3 := runTool(t, h, reg, ss, ws, "bash", map[string]any{
		"command": `echo "oops=$STRIPE_API_KEY"`,
		"secrets": map[string]string{"STRIPE_API_KEY": "vault:crewbase/stripe_key"},
	})
	if strings.Contains(ex3.Result.Content, secretVal) {
		t.Fatalf("bash output leaked secret: %s", ex3.Result.Content)
	}
	if !strings.Contains(ex3.Result.Content, "oops=[redacted]") {
		t.Fatalf("expected redacted stdout, got: %s", ex3.Result.Content)
	}

	// 4. Subsequent request_secret detects Exists=true and allows reusing existing secret.
	done2 := make(chan tools.Execution, 1)
	go func() {
		done2 <- runTool(t, h, reg, ss, ws, "request_secret", map[string]any{
			"name":   "stripe_key",
			"reason": "再次调用 Stripe",
		})
	}()
	req2 := waitPending(t, inbox)
	if req2.Elicit == nil || !req2.Elicit.Exists || req2.Elicit.Masked == "" {
		t.Fatalf("expected Exists=true and Masked preview: %+v", req2.Elicit)
	}
	inbox.Decide(req2.CallID, approval.Decision{
		Outcome: approval.OutcomeAllowedOnce,
		By:      "desktop",
		Values:  map[string]any{"name": "stripe_key", "reuse": true},
	})
	ex4 := <-done2
	if ex4.Result.IsError || !strings.Contains(ex4.Result.Content, "Authorized existing vault secret vault:crewbase/stripe_key") {
		t.Fatalf("reuse failed: %+v", ex4.Result)
	}
}

func TestBashSecretsBlocksInternalAndDangerousEnv(t *testing.T) {
	h, reg, ss, cs, _, ws := setupSecretsEnv(t)

	// Seed internal system credentials that bash must NEVER be allowed to access.
	_ = cs.Set("vault:crewbase/openai", "sk-internal-provider-key-123456")
	_ = cs.Set("vault:crewbase/provider-magpie", "sk-internal-magpie-key-123456")
	_ = cs.Set("vault:crewbase/mcp-github-token", "ghp_internalmcptoken1234567890")
	_ = cs.Set("vault:crewbase/agentdocs-admin", "ad_internal_admin_token_123456")
	_ = cs.Set("vault:crewbase/my_ok_secret", "ok-secret-123456")

	for _, badRef := range []string{
		"vault:crewbase/openai",
		"vault:crewbase/provider-magpie",
		"vault:crewbase/mcp-github-token",
		"vault:crewbase/agentdocs-admin",
		"env:PATH",
		"mem:foo",
	} {
		ex := runTool(t, h, reg, ss, ws, "bash", map[string]any{
			"command": "echo hi",
			"secrets": map[string]string{"MY_VAR": badRef},
		})
		if !ex.Result.IsError || !strings.Contains(ex.Result.Content, "only user vault references") {
			t.Fatalf("ref %q should be rejected, got: %+v", badRef, ex.Result)
		}
	}

	for _, badEnv := range []string{"PATH", "HOME", "LD_PRELOAD", "DYLD_INSERT_LIBRARIES", "NODE_OPTIONS", "123BAD"} {
		ex := runTool(t, h, reg, ss, ws, "bash", map[string]any{
			"command": "echo hi",
			"secrets": map[string]string{badEnv: "vault:crewbase/my_ok_secret"},
		})
		if !ex.Result.IsError || !strings.Contains(ex.Result.Content, "invalid or disallowed secret environment variable") {
			t.Fatalf("env %q should be rejected, got: %+v", badEnv, ex.Result)
		}
	}

	// Missing secret returns guidance to call request_secret.
	ex := runTool(t, h, reg, ss, ws, "bash", map[string]any{
		"command": "echo hi",
		"secrets": map[string]string{"API_KEY": "vault:crewbase/missing_key"},
	})
	if !ex.Result.IsError || !strings.Contains(ex.Result.Content, "request_secret") {
		t.Fatalf("missing secret should guide to request_secret, got: %+v", ex.Result)
	}
}
