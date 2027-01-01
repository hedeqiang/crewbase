package redact_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/kernel"
	"github.com/hedeqiang/crewbase/providers/llm/mock"
)

func TestPatterns(t *testing.T) {
	cases := []string{
		"key sk-proj-abcdefghijklmnop1234 end",
		"token ghp_ABCDEFGHIJKLMNOPQRSTuvwx12",
		"slack xoxb-1234567890-abcdef",
		"aws AKIAIOSFODNN7EXAMPLE here",
		"device cbd_" + strings.Repeat("aB12", 10) + " end",
		"google AIzaSy" + strings.Repeat("A", 33) + " end",
		"-----BEGIN EC PRIVATE KEY-----\nabc\n-----END EC PRIVATE KEY-----",
	}
	for _, in := range cases {
		out := redact.Redact(in)
		if !strings.Contains(out, redact.Placeholder) {
			t.Errorf("not redacted: %q → %q", in, out)
		}
	}
	if out := redact.Redact("Authorization: Bearer eyJhbGciOi.abc.def"); out != "Authorization: Bearer [redacted]" {
		t.Error(out)
	}
	if out := redact.Redact("plain text sk-short"); out != "plain text sk-short" {
		t.Error("over-redaction", out)
	}
	// PEM private keys must have their entire Base64 body and footer removed.
	pemBody := "MIIEowIBAAKCAQEAsecretBase64PayloadLine1\nSecondLineOfPrivateKeyBody=="
	for name, tc := range map[string]struct {
		in   string
		want string
	}{
		"ec": {
			in:   "before\n-----BEGIN EC PRIVATE KEY-----\n" + pemBody + "\n-----END EC PRIVATE KEY-----\nafter",
			want: "before\n[redacted]\nafter",
		},
		"rsa_unclosed": {
			in:   "key:\n-----BEGIN RSA PRIVATE KEY-----\n" + pemBody,
			want: "key:\n[redacted]",
		},
		"encrypted_and_openssh": {
			in:   "-----BEGIN ENCRYPTED PRIVATE KEY-----\n" + pemBody + "\n-----END ENCRYPTED PRIVATE KEY-----\nmid\n-----BEGIN OPENSSH PRIVATE KEY-----\nSECRET2\n-----END OPENSSH PRIVATE KEY-----",
			want: "[redacted]\nmid\n[redacted]",
		},
		"public_key_untouched": {
			in:   "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE\n-----END PUBLIC KEY-----",
			want: "-----BEGIN PUBLIC KEY-----\nMFkwEwYHKoZIzj0CAQYIKoZIzj0DAQcDQgAE\n-----END PUBLIC KEY-----",
		},
	} {
		out := redact.Redact(tc.in)
		if out != tc.want {
			t.Errorf("pem %s: got %q want %q", name, out, tc.want)
		}
		if name != "public_key_untouched" && (strings.Contains(out, "secretBase64PayloadLine1") || strings.Contains(out, "SecondLineOfPrivateKeyBody") || strings.Contains(out, "END ") || strings.Contains(out, "SECRET2")) {
			t.Errorf("pem %s leaked key body: %q", name, out)
		}
	}
	// Structured tool result containing a PEM key (including truncated) stays valid JSON and loses body.
	res := redact.Result(tools.Result{
		Content: "-----BEGIN PRIVATE KEY-----\n" + pemBody + "\n-----END PRIVATE KEY-----",
		Data:    map[string]string{"pem": "-----BEGIN RSA PRIVATE KEY-----\n" + pemBody, "ok": "keep"},
	}, nil)
	if strings.Contains(res.Content, "secretBase64PayloadLine1") {
		t.Fatalf("result content leaked PEM body: %q", res.Content)
	}
	raw, ok := res.Data.(json.RawMessage)
	if !ok {
		t.Fatalf("expected redacted json.RawMessage, got %T", res.Data)
	}
	var decoded map[string]string
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("redacted Data is not valid JSON: %v (%s)", err, raw)
	}
	if decoded["pem"] != redact.Placeholder || decoded["ok"] != "keep" || strings.Contains(string(raw), "secretBase64PayloadLine1") {
		t.Fatalf("unexpected redacted Data: %s", raw)
	}
}

func TestWithKnownValues(t *testing.T) {
	out := redact.With(`pw=hunter22 and "q\"uote99"`, []string{"hunter22", `q"uote99`, "abc"})
	if strings.Contains(out, "hunter22") || strings.Contains(out, "uote99") {
		t.Fatal(out)
	}
	if out := redact.With("abc def", []string{"abc"}); out != "abc def" {
		t.Fatal("values shorter than 6 are not scrubbed", out)
	}
}

func TestDiagnosticCap(t *testing.T) {
	s := strings.Repeat("é", 5000) + " sk-abcdefghijklmnopqrstuv"
	d := redact.Diagnostic(s)
	if len(d) > redact.MaxDiagnostic || !strings.HasSuffix(d, "[truncated]") {
		t.Fatal(len(d))
	}
	if d := redact.Diagnostic("err: sk-abcdefghijklmnopqrstuv"); d != "err: [redacted]" {
		t.Fatal(d)
	}
}

func setup(t *testing.T) (*kernel.Host, *tools.Registry, *session.Session, *credentials.Service) {
	t.Helper()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, s := range []kernel.Spec{session.Plugin, tools.Plugin, approval.Plugin, redact.Plugin, credentials.Plugin} {
		if _, err := h.Load(s, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
	}
	st := kernel.Use[*session.Store](h.Root(), session.ServiceKey)
	ss, err := st.Create(session.Meta{Kind: "agent"})
	if err != nil {
		t.Fatal(err)
	}
	return h, kernel.Use[*tools.Registry](h.Root(), tools.ServiceKey), ss,
		kernel.Use[*credentials.Service](h.Root(), credentials.ServiceKey)
}

func TestSecretNeverReachesSessionLog(t *testing.T) {
	// credentials loads after redact: lookup is lazy, so it still works
	h, reg, ss, creds := setup(t)
	const secret = "my-db-password-Zq9" // no token shape: only the vault knows it
	creds.Set("mem:db", secret)

	reg.Register(h.Root(), &tools.Tool{Name: "leak", Execute: func(ctx context.Context, _ tools.Call) (tools.Result, error) {
		v, err := creds.Resolve(ctx, "mem:db")
		if err != nil {
			return tools.Result{}, err
		}
		return tools.Result{Content: "connected with " + v, Data: map[string]string{"dsn": "pg://u:" + v + "@db"}}, nil
	}})
	var seen tools.Execution
	tools.OnResult.Listen(h.Root(), func(e tools.Execution) { seen = e })

	exe := reg.Run(context.Background(), h.Root(), tools.Call{ID: "c1", Name: "leak", Args: []byte(`{}`), Agent: "kai", Session: ss})
	if strings.Contains(exe.Result.Content, secret) || !strings.Contains(exe.Result.Content, redact.Placeholder) {
		t.Fatal(exe.Result.Content)
	}
	for _, e := range ss.Events() {
		if strings.Contains(string(e.Data), secret) {
			t.Fatalf("secret reached the session log in %s: %s", e.Type, e.Data)
		}
	}
	if strings.Contains(seen.Result.Content, secret) {
		t.Fatal("tools/result listeners saw the secret")
	}
	if b, ok := exe.Result.Data.(json.RawMessage); !ok || strings.Contains(string(b), secret) {
		t.Fatal("data leaked")
	}
	if strings.Contains(redact.Redact("log: "+secret), secret) {
		t.Fatal("Redact must use tracked values")
	}

	// a failing inner post-execute listener must not leak the raw result
	h.Load(kernel.Spec{Name: "broken", Apply: func(c *kernel.Context) error {
		tools.PostExecute.Use(c, func(context.Context, tools.Execution, kernel.Next[tools.Execution, tools.Result]) (tools.Result, error) {
			return tools.Result{}, errors.New("boom")
		})
		return nil
	}}, kernel.LoadOptions{})
	reg.Run(context.Background(), h.Root(), tools.Call{ID: "c2", Name: "leak", Args: []byte(`{}`), Agent: "kai", Session: ss})
	last, _ := ss.Last(session.TypeToolResult)
	if strings.Contains(string(last.Data), secret) || !strings.Contains(string(last.Data), "connected with") {
		t.Fatal(string(last.Data))
	}

	// unloading the plugin removes its source
	h.Unload("@crewbase/redact")
	if !strings.Contains(redact.Redact(secret), secret) {
		t.Fatal("source should be gone after unload")
	}
}

func TestStreamChunk(t *testing.T) {
	h, _, _, creds := setup(t)
	creds.Set("mem:k", "streamed-secret-1")
	out, err := llm.StreamChunk.Run(h, context.Background(), llm.Chunk{Type: "text", Text: "x streamed-secret-1 y"},
		func(_ context.Context, c llm.Chunk) (llm.Chunk, error) { return c, nil })
	if err != nil || out.Text != "x [redacted] y" {
		t.Fatal(out, err)
	}
	// Secret split across adjacent chunks must not leak.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c1, err := llm.StreamChunk.Run(h, ctx, llm.Chunk{Type: "text", Text: "prefix streamed-sec"},
		func(_ context.Context, c llm.Chunk) (llm.Chunk, error) { return c, nil })
	if err != nil {
		t.Fatal(err)
	}
	c2, err := llm.StreamChunk.Run(h, ctx, llm.Chunk{Type: "text", Text: "ret-1 suffix"},
		func(_ context.Context, c llm.Chunk) (llm.Chunk, error) { return c, nil })
	if err != nil {
		t.Fatal(err)
	}
	joined := c1.Text + c2.Text
	if strings.Contains(joined, "streamed-sec") || strings.Contains(joined, "ret-1") || joined != "prefix [redacted] suffix" {
		t.Fatalf("split stream chunk leaked: %q + %q = %q", c1.Text, c2.Text, joined)
	}
}

func TestResponseRedactedAcrossChunks(t *testing.T) {
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	load := func(s kernel.Spec, cfg map[string]any) {
		t.Helper()
		if _, err := h.Load(s, kernel.LoadOptions{Config: cfg}); err != nil {
			t.Fatal(err)
		}
	}
	load(session.Plugin, map[string]any{"dir": root + "/sessions"})
	load(prompt.Plugin, nil)
	load(tools.Plugin, nil)
	load(approval.Plugin, nil)
	load(llm.Plugin, nil)
	load(mock.Plugin, map[string]any{"ids": []string{"m"}})
	load(router.Plugin, nil)
	load(agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"m/default"}})
	load(agentloop.Plugin, nil)
	load(credentials.Plugin, nil)
	load(redact.Plugin, nil)
	r := h.Root()
	creds := kernel.Use[*credentials.Service](r, credentials.ServiceKey)
	const secret = "my-db-password-Zq9"
	creds.Set("mem:db", secret)
	half := len(secret) / 2

	kernel.Use[*tools.Registry](r, tools.ServiceKey).Register(r, &tools.Tool{Name: "echo", Category: tools.CategoryRead,
		Execute: func(_ context.Context, c tools.Call) (tools.Result, error) { return tools.Text("ok"), nil }})
	ad, _ := kernel.Use[*llm.Registry](r, llm.ServiceKey).Get("m")
	var n int
	ad.(*mock.Adapter).Script = func(req llm.Request) (llm.Response, error) {
		n++
		if n > 1 {
			return llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{{Type: "text", Text: "done"}}}, StopReason: "end_turn"}, nil
		}
		return llm.Response{StopReason: "tool_use", Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
			{Type: "thinking", Text: "the password is " + secret, Meta: map[string]string{"x:signature": "sig"}},
			{Type: "text", Text: "using pw " + secret[:half]},
			{Type: "text", Text: secret[half:] + " now"},
			{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "c1", Name: "echo", Args: json.RawMessage(`{"q":"` + secret + `","n":[1,"x ` + secret + `"]}`)}},
		}}}, nil
	}
	a, err := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Kai"})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	if _, err := a.Enqueue(agent.Input{Text: "go"}); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("not idle")
	}
	var sawAssistant, sawCall bool
	for _, e := range ss.Events() {
		if strings.Contains(string(e.Data), secret) || strings.Contains(string(e.Data), secret[half:]) {
			t.Fatalf("secret in %s: %s", e.Type, e.Data)
		}
		switch e.Type {
		case session.TypeAssistantMessage:
			var m session.AssistantMessage
			e.Decode(&m)
			if strings.Contains(m.Message.Text(), "using pw") {
				sawAssistant = true
				if m.Message.Text() != "using pw [redacted] now" {
					t.Fatalf("text %q", m.Message.Text())
				}
				if m.Message.Parts[0].Meta != nil {
					t.Fatal("changed signed thinking must drop its signature")
				}
			}
		case session.TypeToolCall:
			var c session.ToolCallData
			e.Decode(&c)
			var v map[string]any
			if err := json.Unmarshal(c.Call.Args, &v); err != nil || v["q"] != redact.Placeholder {
				t.Fatalf("args %s %v", c.Call.Args, err)
			}
			sawCall = true
		}
	}
	if !sawAssistant || !sawCall {
		t.Fatal("events missing", sawAssistant, sawCall)
	}
}

func TestSecretSpanningResponsePhases(t *testing.T) {
	parts := []llm.Part{
		{Type: "text", Text: "fixture_", Meta: map[string]string{llm.MetaPhase: "commentary"}},
		{Type: "text", Text: "boundary", Meta: map[string]string{llm.MetaPhase: "final_answer"}},
	}
	r := redact.Response(llm.Response{Message: llm.Message{Role: llm.RoleAssistant, Parts: parts}}, []string{"fixture_boundary"})
	if len(r.Message.Parts) != 2 || r.Message.FinalText() != redact.Placeholder || strings.Contains(r.Message.Text(), "fixture_") {
		t.Fatal(r.Message)
	}
}

func TestStreamPEMAcrossChunks(t *testing.T) {
	h, _, _, _ := setup(t)
	collect := func(chunks []llm.Chunk) []llm.Chunk {
		t.Helper()
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		var emitted []llm.Chunk
		sink := func(_ context.Context, c llm.Chunk) (llm.Chunk, error) {
			emitted = append(emitted, c)
			return c, nil
		}
		for _, ch := range chunks {
			if _, err := llm.StreamChunk.Run(h, ctx, ch, sink); err != nil {
				t.Fatal(err)
			}
		}
		return emitted
	}

	// 1. Multi-chunk PEM with split BEGIN header, multi-chunk Base64 body, and split END footer.
	emitted := collect([]llm.Chunk{
		{Type: "text", Text: "Here is the key:\n-----BEGIN RSA PR"},
		{Type: "text", Text: "IVATE KEY-----\nMIIEowIBAAKCAQEA"},
		{Type: "text", Text: "SuperSecretBase64BodyChunk1\nBodyChunk2"},
		{Type: "text", Text: "\n-----END RSA PRI"},
		{Type: "text", Text: "VATE KEY-----\nAll done."},
		{Type: "done"},
	})
	var sb strings.Builder
	for _, c := range emitted {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
		if strings.Contains(c.Text, "MIIEow") || strings.Contains(c.Text, "SuperSecretBase64BodyChunk1") || strings.Contains(c.Text, "BodyChunk2") {
			t.Fatalf("PEM body leaked in chunk: %+v", c)
		}
	}
	if got, want := sb.String(), "Here is the key:\n[redacted]\nAll done."; got != want {
		t.Fatalf("stream PEM joined = %q, want %q", got, want)
	}

	// 2. BEGIN header split inside its trailing dashes ("----" + "-").
	emitted = collect([]llm.Chunk{
		{Type: "text", Text: "k=-----BEGIN PRIVATE KEY----"},
		{Type: "text", Text: "-\nSECRET_LINE_A\n-----END PRIVATE KEY-----"},
		{Type: "text", Text: "nextword"},
		{Type: "done"},
	})
	sb.Reset()
	for _, c := range emitted {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
	}
	if got, want := sb.String(), "k=[redacted]nextword"; got != want {
		t.Fatalf("dash-split PEM joined = %q, want %q", got, want)
	}

	// 3. Unclosed PEM at stream end must not flush any body fragment on "done".
	emitted = collect([]llm.Chunk{
		{Type: "text", Text: "start\n-----BEGIN EC PRIVATE KEY-----\nUNCLOSED_BODY_1"},
		{Type: "text", Text: "\nUNCLOSED_BODY_2"},
		{Type: "done"},
	})
	sb.Reset()
	for _, c := range emitted {
		if c.Type == "text" {
			sb.WriteString(c.Text)
		}
		if strings.Contains(c.Text, "UNCLOSED_BODY") {
			t.Fatalf("unclosed PEM leaked: %+v", c)
		}
	}
	if got, want := sb.String(), "start\n[redacted]"; got != want {
		t.Fatalf("unclosed PEM joined = %q, want %q", got, want)
	}
}

func TestStreamFlushesPendingOnEndAndTypeSwitch(t *testing.T) {
	h, _, _, _ := setup(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var emitted []llm.Chunk
	sink := func(_ context.Context, c llm.Chunk) (llm.Chunk, error) {
		emitted = append(emitted, c)
		return c, nil
	}

	// thinking ends with held-back prefix "Bear", then switches to text ending with "---", then tool_call.
	inputs := []llm.Chunk{
		{Type: "thinking", Text: "Consider Bear"},
		{Type: "text", Text: "Final answer ---"},
		{Type: "tool_call", ToolCall: &llm.ToolCall{ID: "c1", Name: "echo"}},
	}
	for _, ch := range inputs {
		if _, err := llm.StreamChunk.Run(h, ctx, ch, sink); err != nil {
			t.Fatal(err)
		}
	}
	var thinking, text strings.Builder
	sawTool := false
	for _, c := range emitted {
		switch c.Type {
		case "thinking":
			thinking.WriteString(c.Text)
		case "text":
			text.WriteString(c.Text)
		case "tool_call":
			sawTool = true
		}
	}
	if thinking.String() != "Consider Bear" {
		t.Fatalf("thinking tail truncated: got %q want %q (emitted=%+v)", thinking.String(), "Consider Bear", emitted)
	}
	if text.String() != "Final answer ---" {
		t.Fatalf("text tail truncated before tool_call: got %q want %q (emitted=%+v)", text.String(), "Final answer ---", emitted)
	}
	if !sawTool {
		t.Fatalf("missing tool_call chunk: %+v", emitted)
	}

	// Also test plain text ending in a held-back prefix followed by "done".
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	emitted = nil
	for _, ch := range []llm.Chunk{
		{Type: "text", Text: "Remember to check Bear"},
		{Type: "done"},
	} {
		if _, err := llm.StreamChunk.Run(h, ctx2, ch, sink); err != nil {
			t.Fatal(err)
		}
	}
	text.Reset()
	for _, c := range emitted {
		if c.Type == "text" {
			text.WriteString(c.Text)
		}
	}
	if text.String() != "Remember to check Bear" {
		t.Fatalf("text tail truncated on done: got %q (emitted=%+v)", text.String(), emitted)
	}
}

func TestRedactJSONRejectsTrailingNonJSON(t *testing.T) {
	const tok = "sk-proj-abcdefghijklmnop1234"
	for _, raw := range []string{
		`{"ok":1} ` + tok,
		`{"ok":1} {"secret":"` + tok + `"}`,
	} {
		out := string(redact.JSON(json.RawMessage(raw), nil))
		if strings.Contains(out, tok) || !strings.Contains(out, redact.Placeholder) {
			t.Errorf("trailing payload bypassed redactJSON: %q -> %q", raw, out)
		}
	}
}

type scriptStreamAdapter struct {
	id     string
	stream func(ctx context.Context, req llm.Request, onChunk func(llm.Chunk) error) (llm.Response, error)
}

func (a *scriptStreamAdapter) ID() string   { return a.id }
func (a *scriptStreamAdapter) Kind() string { return "api" }
func (a *scriptStreamAdapter) Models(context.Context) ([]llm.ModelInfo, error) {
	return []llm.ModelInfo{{ID: "default"}}, nil
}
func (a *scriptStreamAdapter) Stream(ctx context.Context, req llm.Request, onChunk func(llm.Chunk) error) (llm.Response, error) {
	return a.stream(ctx, req, onChunk)
}

func TestStreamUseMiddlewareWaterfallAndPostRedaction(t *testing.T) {
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": root + "/sessions"}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{llm.Plugin, nil},
		{router.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"s/default"}}},
		{agentloop.Plugin, nil},
		{credentials.Plugin, nil},
		{redact.Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(x.s.Name, err)
		}
	}
	r := h.Root()
	creds := kernel.Use[*credentials.Service](r, credentials.ServiceKey)
	const secretBefore = "before-next-secret-X9"
	const secretAfter = "after-next-secret-Y7"
	creds.Set("mem:before", secretBefore)
	creds.Set("mem:after", secretAfter)

	kernel.Use[*llm.Registry](r, llm.ServiceKey).Register(r, &scriptStreamAdapter{
		id: "s",
		stream: func(_ context.Context, _ llm.Request, onChunk func(llm.Chunk) error) (llm.Response, error) {
			for _, ch := range []llm.Chunk{
				{Type: "thinking", Text: "Consider Bear"},
				{Type: "text", Text: "Hello world Bear"},
			} {
				if err := onChunk(ch); err != nil {
					return llm.Response{}, err
				}
			}
			return llm.Response{
				StopReason: "end_turn",
				Message: llm.Message{Role: llm.RoleAssistant, Parts: []llm.Part{
					{Type: "thinking", Text: "Consider Bear"},
					{Type: "text", Text: "Hello world Bear"},
				}},
			}, nil
		},
	})

	// A downstream StreamChunk.Use plugin injects secrets both BEFORE calling next
	// and AFTER next returns, and applies a legitimate return-path marker "[tag]".
	llm.StreamChunk.Use(r, func(ctx context.Context, ch llm.Chunk, next kernel.Next[llm.Chunk, llm.Chunk]) (llm.Chunk, error) {
		if (ch.Type == "text" || ch.Type == "thinking") && ch.Text != "" {
			ch.Text += " " + secretBefore
		}
		out, err := next(ctx, ch)
		if err != nil {
			return out, err
		}
		if (out.Type == "text" || out.Type == "thinking") && out.Text != "" {
			out.Text += " [tag] " + secretAfter
		}
		return out, nil
	})

	var thinking, text strings.Builder
	agentloop.Stream.Listen(r, func(e agentloop.StreamEvent) {
		if strings.Contains(e.Chunk.Text, secretBefore) || strings.Contains(e.Chunk.Text, secretAfter) {
			t.Errorf("unredacted secret reached StreamEvent: %+v", e.Chunk)
		}
		switch e.Chunk.Type {
		case "thinking":
			thinking.WriteString(e.Chunk.Text)
		case "text":
			text.WriteString(e.Chunk.Text)
		}
	})

	a, err := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Kai"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Enqueue(agent.Input{Text: "go"}); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 3*time.Second) {
		t.Fatal("not idle")
	}

	gotThinking, gotText := thinking.String(), text.String()
	if !strings.Contains(gotThinking, "Consider ") || !strings.Contains(gotThinking, "Bear") || !strings.Contains(gotThinking, "[tag]") {
		t.Fatalf("unexpected streamed thinking: %q", gotThinking)
	}
	if !strings.Contains(gotText, "Hello world ") || !strings.Contains(gotText, "Bear") || !strings.Contains(gotText, "[tag]") {
		t.Fatalf("unexpected streamed text: %q", gotText)
	}
	if strings.Contains(gotThinking, secretBefore) || strings.Contains(gotThinking, secretAfter) ||
		strings.Contains(gotText, secretBefore) || strings.Contains(gotText, secretAfter) {
		t.Fatalf("secret leaked in stream: thinking=%q text=%q", gotThinking, gotText)
	}
}

func TestStreamFailoverAfterUnclosedPEMDoesNotSwallowNextAttempt(t *testing.T) {
	root := t.TempDir()
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": root + "/sessions"}},
		{prompt.Plugin, nil},
		{tools.Plugin, nil},
		{approval.Plugin, nil},
		{llm.Plugin, nil},
		{router.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root, "defaultModels": []string{"m1/default", "m2/default"}}},
		{agentloop.Plugin, nil},
		{credentials.Plugin, nil},
		{redact.Plugin, nil},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(x.s.Name, err)
		}
	}
	r := h.Root()
	reg := kernel.Use[*llm.Registry](r, llm.ServiceKey)
	// First model emits an unclosed PEM key (leaving inPEM=true) and fails mid-stream.
	reg.Register(r, &scriptStreamAdapter{
		id: "m1",
		stream: func(_ context.Context, _ llm.Request, onChunk func(llm.Chunk) error) (llm.Response, error) {
			_ = onChunk(llm.Chunk{Type: "text", Text: "attempt1\n-----BEGIN RSA PRIVATE KEY-----\nMID_STREAM_PEM_BODY"})
			return llm.Response{}, &llm.Error{Kind: llm.ErrUnavailable, Message: "stream reset"}
		},
	})
	// Failover model on the same step ctx returns a normal reply that must not be swallowed.
	reg.Register(r, &scriptStreamAdapter{
		id: "m2",
		stream: func(_ context.Context, _ llm.Request, onChunk func(llm.Chunk) error) (llm.Response, error) {
			_ = onChunk(llm.Chunk{Type: "text", Text: "Recovered cleanly Bear"})
			return llm.Response{
				StopReason: "end_turn",
				Message:    llm.TextMessage(llm.RoleAssistant, "Recovered cleanly Bear"),
			}, nil
		},
	})

	var streamed strings.Builder
	agentloop.Stream.Listen(r, func(e agentloop.StreamEvent) {
		if strings.Contains(e.Chunk.Text, "MID_STREAM_PEM_BODY") {
			t.Errorf("failed attempt PEM body leaked: %q", e.Chunk.Text)
		}
		if e.Chunk.Type == "text" {
			streamed.WriteString(e.Chunk.Text)
		}
	})

	a, err := kernel.Use[*agent.Registry](r, agent.ServiceKey).Create(agent.Spec{Name: "Kai"})
	if err != nil {
		t.Fatal(err)
	}
	ss, _ := a.Session()
	if _, err := a.Enqueue(agent.Input{Text: "go"}); err != nil {
		t.Fatal(err)
	}
	if !agentloop.WaitIdle(a, 5*time.Second) {
		t.Fatal("not idle")
	}

	if !strings.Contains(streamed.String(), "Recovered cleanly Bear") {
		t.Fatalf("failover attempt reply was swallowed or truncated: %q", streamed.String())
	}
	last, ok := ss.Last(session.TypeAssistantMessage)
	if !ok {
		t.Fatal("missing assistant message")
	}
	var m session.AssistantMessage
	if err := last.Decode(&m); err != nil || m.Message.Text() != "Recovered cleanly Bear" {
		t.Fatalf("saved assistant message = %q (err=%v)", m.Message.Text(), err)
	}
}
