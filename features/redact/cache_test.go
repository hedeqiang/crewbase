package redact_test

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestCachedSetFollowsCredentialChanges(t *testing.T) {
	h, _, _, creds := setup(t)
	creds.Set("mem:a", "first-secret-aaa")
	if out := redact.Redact("x first-secret-aaa"); out != "x [redacted]" {
		t.Fatal(out) // warms the cache
	}
	// a secret added after the cache was built must be scrubbed
	creds.Set("mem:b", "second-secret-bbb")
	if out := redact.Redact("y second-secret-bbb"); out != "y [redacted]" {
		t.Fatal("stale cache:", out)
	}
	pass := func(_ context.Context, c llm.Chunk) (llm.Chunk, error) { return c, nil }
	out, err := llm.StreamChunk.Run(h, context.Background(), llm.Chunk{Type: "tool_use", Text: `{"k":"second-secret-bbb"}`}, pass)
	if err != nil || strings.Contains(out.Text, "second-secret-bbb") {
		t.Fatal(out, err)
	}
	// a later listener that injects a secret is still scrubbed on the way out
	inject := func(_ context.Context, c llm.Chunk) (llm.Chunk, error) {
		c.Text += " first-secret-aaa"
		return c, nil
	}
	out, err = llm.StreamChunk.Run(h, context.Background(), llm.Chunk{Type: "tool_use", Text: "hi"}, inject)
	if err != nil || out.Text != "hi [redacted]" {
		t.Fatal(out, err)
	}
}

func TestPatternsPrefilterCaseInsensitiveBearer(t *testing.T) {
	if out := redact.Redact("authorization: BEARER abcdefgh12345"); out != "authorization: BEARER [redacted]" {
		t.Fatal(out)
	}
}

// BenchmarkStreamChunk measures the per-chunk cost of the llm/stream
// redaction middleware with 50 tracked secrets.
func BenchmarkStreamChunk(b *testing.B) {
	h := kernel.NewHost(nil)
	b.Cleanup(h.Close)
	for _, s := range []kernel.Spec{credentials.Plugin, redact.Plugin} {
		if _, err := h.Load(s, kernel.LoadOptions{}); err != nil {
			b.Fatal(err)
		}
	}
	creds := kernel.Use[*credentials.Service](h.Root(), credentials.ServiceKey)
	for i := range 50 {
		creds.Set(fmt.Sprintf("mem:k%d", i), fmt.Sprintf("secret-value-%03d-\"quoted\"-%s", i, strings.Repeat("x", i)))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	chunk := llm.Chunk{Type: "text", Text: "The quick brown fox jumps over the lazy dog, 42 times. "}
	pass := func(_ context.Context, c llm.Chunk) (llm.Chunk, error) { return c, nil }
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := llm.StreamChunk.Run(h, ctx, chunk, pass); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkRedact measures Redact (logs) with 50 tracked secrets.
func BenchmarkRedact(b *testing.B) {
	h := kernel.NewHost(nil)
	b.Cleanup(h.Close)
	for _, s := range []kernel.Spec{credentials.Plugin, redact.Plugin} {
		if _, err := h.Load(s, kernel.LoadOptions{}); err != nil {
			b.Fatal(err)
		}
	}
	creds := kernel.Use[*credentials.Service](h.Root(), credentials.ServiceKey)
	for i := range 50 {
		creds.Set(fmt.Sprintf("mem:k%d", i), fmt.Sprintf("secret-value-%03d-%s", i, strings.Repeat("x", i)))
	}
	line := "level=info msg=\"request done\" path=/api/v1/things status=200 dur=12ms"
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_ = redact.Redact(line)
	}
}
