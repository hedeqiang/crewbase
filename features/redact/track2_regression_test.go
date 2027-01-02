package redact

import (
	"context"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/llm"
)

func TestStreamTailReHoldsMissingPrefixes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name   string
		chunks []string
		secret string
	}{
		{"cbd_prefix", []string{"token=", "cbd", "_0123456789abcdef0123456789abcdef"}, "cbd_0123456789abcdef0123456789abcdef"},
		{"github_pa_prefix", []string{"gh=", "github_pa", "t_11AAAAAA0123456789_abcdefghijklmnop"}, "github_pat_11AAAAAA0123456789_abcdefghijklmnop"},
		{"AI_prefix", []string{"key=", "AI", "zaSyA1234567890abcdefghijklmnopqrstuvwx"}, "AIzaSyA1234567890abcdefghijklmnopqrstuvwx"},
		{"Bea_prefix", []string{"auth: ", "Bea", "rer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.abc.def"}, "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"},
	}
	empty := compile(nil)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sr := newStreamRedactor()
			ctx := context.WithValue(context.Background(), struct{}{}, tc.name)
			var out strings.Builder
			for _, part := range tc.chunks {
				flushed, ch := sr.process(ctx, llm.Chunk{Type: "text", Text: part}, empty, true)
				if flushed != nil {
					out.WriteString(flushed.Text)
				}
				out.WriteString(ch.Text)
			}
			// Flush remaining pending text at end of stream.
			if end, _ := sr.process(ctx, llm.Chunk{Type: "end"}, empty, true); end != nil {
				out.WriteString(end.Text)
			}
			got := out.String()
			if strings.Contains(got, tc.secret) {
				t.Fatalf("secret leaked across chunk boundary: %q", got)
			}
			if !strings.Contains(got, "[redacted]") {
				t.Fatalf("expected [redacted] in output: %q", got)
			}
		})
	}
}

func TestStreamRedactorEvictsOldestPreservingActivePEM(t *testing.T) {
	t.Parallel()
	sr := newStreamRedactor()
	empty := compile(nil)

	// Start an active PEM stream.
	pemCtx := context.WithValue(context.Background(), struct{}{}, "pem-stream")
	_, _ = sr.process(pemCtx, llm.Chunk{Type: "text", Text: "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAK"}, empty, true)

	// Fill > maxStreamEntries other streams so eviction runs.
	for i := range maxStreamEntries + 10 {
		otherCtx := context.WithValue(context.Background(), struct{}{}, i)
		_, _ = sr.process(otherCtx, llm.Chunk{Type: "text", Text: "hello sk"}, empty, true)
	}

	// The active PEM stream's inPEM state must still be intact, redacting the body!
	_, ch := sr.process(pemCtx, llm.Chunk{Type: "text", Text: "SENSITIVEPEMBODY123456\n-----END RSA PRIVATE KEY-----\ndone"}, empty, true)
	if strings.Contains(ch.Text, "SENSITIVEPEMBODY123456") {
		t.Fatalf("PEM stream state was wiped on map eviction; body leaked: %q", ch.Text)
	}
	if !strings.Contains(ch.Text, "done") {
		t.Fatalf("expected trailing text after END PEM: %q", ch.Text)
	}
}
