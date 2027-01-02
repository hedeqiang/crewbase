package im_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestOutboundIMProtectsVaultSecretsAndPreservesCodeExamples(t *testing.T) {
	const (
		vaultSecret = "vault-im-prod-db-secret-998877"
		exampleKey  = "sk-proj-examplegroupkey1234567890"
		examplePEM  = "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAExampleGroupPEM\n-----END RSA PRIVATE KEY-----"
	)

	t.Run("group_post_edit_and_reply_with_redact_plugin", func(t *testing.T) {
		vaultDir := filepath.Join(t.TempDir(), credentials.VaultDir)
		stateDir := t.TempDir()
		e := imtest.New(t)
		v, err := credentials.OpenVault(vaultDir)
		if err != nil {
			t.Fatal(err)
		}
		e.Creds.UseVault(v)
		if _, err := e.Host.Load(redact.Plugin, kernel.LoadOptions{}); err != nil {
			t.Fatal(err)
		}
		if err := e.Creds.Set("vault:crewbase/prod_db", vaultSecret); err != nil {
			t.Fatal(err)
		}

		f, g := start(t, e, map[string]any{
			"channel":      "C-group",
			"allowUsers":   []string{"u-ada"},
			"relayReplies": true,
			"stateDir":     stateDir,
		})

		// 1. Direct Post to group chat: known Vault secret is scrubbed, code examples stay intact.
		body := "Example key: " + exampleKey + "\n" + examplePEM + "\nLeaked: " + vaultSecret
		ref, err := g.Post(t.Context(), im.Message{
			Chat:   "C-group",
			Title:  "Alert " + vaultSecret,
			Body:   body,
			Footer: "ref " + vaultSecret,
		})
		if err != nil {
			t.Fatal(err)
		}
		posts := f.Posts()
		if len(posts) != 1 {
			t.Fatalf("expected 1 post, got %d", len(posts))
		}
		got := posts[0].Msg
		for _, field := range []string{got.Title, got.Body, got.Footer} {
			if strings.Contains(field, vaultSecret) {
				t.Fatalf("vault secret leaked into group Post: %+v", got)
			}
		}
		if !strings.Contains(got.Body, exampleKey) || !strings.Contains(got.Body, examplePEM) {
			t.Fatalf("code example falsely redacted in group Post: %q", got.Body)
		}
		if !strings.Contains(got.Body, "Leaked: [redacted]") {
			t.Fatalf("expected [redacted] in group Post body: %q", got.Body)
		}

		// 2. Edit (streaming card / approval update): exact Vault secret scrubbed, code example preserved.
		if err := g.Edit(t.Context(), ref, im.Message{
			Chat: "C-group",
			Body: "Updated: " + exampleKey + " secret=" + vaultSecret,
		}); err != nil {
			t.Fatal(err)
		}
		edits := f.Edits()
		if len(edits) != 1 {
			t.Fatalf("expected 1 edit, got %d", len(edits))
		}
		if strings.Contains(edits[0].Msg.Body, vaultSecret) || !strings.Contains(edits[0].Msg.Body, "[redacted]") {
			t.Fatalf("vault secret leaked in group Edit: %q", edits[0].Msg.Body)
		}
		if !strings.Contains(edits[0].Msg.Body, exampleKey) {
			t.Fatalf("code example falsely redacted in group Edit: %q", edits[0].Msg.Body)
		}
	})

	t.Run("credentials_only_and_text_attachment_upload", func(t *testing.T) {
		vaultDir := filepath.Join(t.TempDir(), credentials.VaultDir)
		stateDir := t.TempDir()
		e := imtest.New(t)
		// Test WITHOUT redact.Plugin loaded to ensure IM outbound still
		// protects known Vault secrets directly via credentials.Service.
		v, err := credentials.OpenVault(vaultDir)
		if err != nil {
			t.Fatal(err)
		}
		e.Creds.UseVault(v)
		if err := e.Creds.Set("vault:crewbase/im_att_secret", vaultSecret); err != nil {
			t.Fatal(err)
		}

		a := e.Agent("Kai")
		tr := &streamMediaTransport{}
		cfg := im.Config{
			Channel:       "C-group",
			DefaultAgent:  a.ID(),
			AllowUsers:    []string{"u-ada"},
			RelayReplies:  true,
			StateDir:      stateDir,
			RatePerMinute: 6000,
		}
		g, err := im.Start(e.Host.Root(), "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return tr, nil })
		if err != nil {
			t.Fatal(err)
		}

		g.Message(context.Background(), im.Inbound{
			User: im.User{ID: "u-ada"}, Chat: "C-group", MessageID: "m1", Direct: true, Text: "export report",
		})
		in, ok := a.Claim()
		if !ok {
			t.Fatal("expected claimed input")
		}
		ss, err := kernel.Use[*session.Store](e.Host.Root(), session.ServiceKey).Get(in.Session)
		if err != nil {
			t.Fatal(err)
		}
		// Write a text attachment containing both a Vault secret and an example key.
		attPath := filepath.Join(a.Workspace(), "notes.txt")
		attBody := "example=" + exampleKey + "\nreal=" + vaultSecret + "\n"
		if err := os.WriteFile(attPath, []byte(attBody), 0o600); err != nil {
			t.Fatal(err)
		}
		_, _ = ss.Append(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: in.ID})
		_, _ = ss.Append(session.TypeToolResult, a.ID(), llm.ToolResult{
			CallID: "c1", Name: "write", Content: "ok",
			Attachments: []llm.Attachment{{Path: "notes.txt", Name: "notes.txt", Mime: "text/plain", Size: int64(len(attBody))}},
		})
		e.EndTurn(a, in, "Done: "+exampleKey+" / "+vaultSecret)

		imtest.Eventually(t, func() bool {
			tr.mu.Lock()
			defer tr.mu.Unlock()
			return len(tr.edits) > 0 && len(tr.sentAtt) > 0
		})
		tr.mu.Lock()
		edits := append([]im.Message(nil), tr.edits...)
		atts := append([]im.Attachment(nil), tr.sentAtt...)
		tr.mu.Unlock()

		finalReply := edits[len(edits)-1].Body
		if strings.Contains(finalReply, vaultSecret) || !strings.Contains(finalReply, "[redacted]") {
			t.Fatalf("vault secret leaked in group reply: %q", finalReply)
		}
		if !strings.Contains(finalReply, exampleKey) {
			t.Fatalf("example key falsely redacted in group reply: %q", finalReply)
		}
		gotAtt := string(atts[0].Data)
		if strings.Contains(gotAtt, vaultSecret) || !strings.Contains(gotAtt, "[redacted]") {
			t.Fatalf("vault secret leaked in text attachment: %q", gotAtt)
		}
		if !strings.Contains(gotAtt, exampleKey) {
			t.Fatalf("example key falsely redacted in text attachment: %q", gotAtt)
		}
	})
}

func TestOutboundIMSplitReplyScrubsVaultSecretAcrossMaxRelayBoundary(t *testing.T) {
	vaultDir := filepath.Join(t.TempDir(), credentials.VaultDir)
	stateDir := t.TempDir()
	e := imtest.New(t)
	v, err := credentials.OpenVault(vaultDir)
	if err != nil {
		t.Fatal(err)
	}
	e.Creds.UseVault(v)

	const (
		pemBodyLine1 = "MIIEowIBAAKCAQEAVaultSplitBoundaryLineOne1111111111"
		pemBodyLine2 = "SecondLineAcrossMaxRelayBoundaryVaultKey2222222222=="
		exampleKey   = "sk-proj-splitreplyexamplekey1234567890"
	)
	vaultPEM := "-----BEGIN RSA PRIVATE KEY-----\n" + pemBodyLine1 + "\n" + pemBodyLine2 + "\n-----END RSA PRIVATE KEY-----"
	if err := e.Creds.Set("vault:crewbase/prod_pem", vaultPEM); err != nil {
		t.Fatal(err)
	}

	a := e.Agent("Kai")
	f, g := start(t, e, map[string]any{
		"channel":       "C-group",
		"defaultAgent":  a.ID(),
		"allowUsers":    []string{"u-ada"},
		"relayReplies":  true,
		"stateDir":      stateDir,
		"ratePerMinute": 6000,
	})

	g.Message(context.Background(), im.Inbound{
		User: im.User{ID: "u-ada"}, Chat: "C-group", MessageID: "m-split", Direct: true, Text: "show long output",
	})
	in, ok := a.Claim()
	if !ok {
		t.Fatal("expected claimed input")
	}

	// Place the multi-line Vault PEM right across the im.MaxRelay (2950) split boundary
	// so splitting before scrubbing would sever the secret and leak raw fragments.
	prefix := "Example: " + exampleKey + "\n" + strings.Repeat("a", im.MaxRelay-len("Example: "+exampleKey+"\n")-45)
	suffix := "\n" + strings.Repeat("b", 600)
	fullReply := prefix + vaultPEM + suffix

	e.EndTurn(a, in, fullReply)

	imtest.Eventually(t, func() bool {
		return len(f.Posts()) >= 2
	})
	var joined strings.Builder
	for _, p := range f.Posts() {
		if strings.Contains(p.Msg.Body, pemBodyLine1) || strings.Contains(p.Msg.Body, pemBodyLine2) {
			t.Fatalf("vault PEM fragment leaked across MaxRelay split: %q", p.Msg.Body)
		}
		joined.WriteString(p.Msg.Body)
	}
	got := joined.String()
	if !strings.Contains(got, "[redacted]") {
		t.Fatalf("expected [redacted] marker in split IM reply: %q", got)
	}
	if !strings.Contains(got, exampleKey) {
		t.Fatalf("example code key was falsely redacted in split IM reply")
	}
}

func TestOutboundIMStreamPreviewScrubsVaultSecretAcrossTruncateBoundary(t *testing.T) {
	vaultDir := filepath.Join(t.TempDir(), credentials.VaultDir)
	stateDir := t.TempDir()
	e := imtest.New(t)
	v, err := credentials.OpenVault(vaultDir)
	if err != nil {
		t.Fatal(err)
	}
	e.Creds.UseVault(v)

	const (
		vaultHead  = "VAULT_PREVIEW_SECRET_HEAD_1111111111"
		vaultTail  = "VAULT_PREVIEW_SECRET_TAIL_2222222222"
		exampleKey = "sk-proj-streampreviewexample1234567890"
	)
	vaultSecret := vaultHead + "\n" + vaultTail
	if err := e.Creds.Set("vault:crewbase/stream_preview_secret", vaultSecret); err != nil {
		t.Fatal(err)
	}

	a := e.Agent("Kai")
	tr := &streamMediaTransport{}
	cfg := im.Config{
		Channel:       "C-group",
		DefaultAgent:  a.ID(),
		AllowUsers:    []string{"u-ada"},
		RelayReplies:  true,
		StateDir:      stateDir,
		RatePerMinute: 6000,
	}
	g, err := im.Start(e.Host.Root(), "feishu", cfg, func(*im.Gateway) (im.Transport, error) { return tr, nil })
	if err != nil {
		t.Fatal(err)
	}

	g.Message(context.Background(), im.Inbound{
		User: im.User{ID: "u-ada"}, Chat: "C-group", MessageID: "m-stream", Direct: true, Text: "stream reply",
	})
	in, ok := a.Claim()
	if !ok {
		t.Fatal("expected claimed input")
	}
	ss, err := kernel.Use[*session.Store](e.Host.Root(), session.ServiceKey).Get(in.Session)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate turn start and emit a streaming chunk whose Vault secret straddles
	// the MaxRelay-24 preview truncation boundary.
	d := kernel.For(e.Host.Root(), a.ID())
	agentloop.TurnStarted.Emit(d, agentloop.TurnStartEvent{Agent: a, Session: ss, Input: in})
	headPrefix := "Example: " + exampleKey + "\n" + strings.Repeat("x", im.MaxRelay-24-len("Example: "+exampleKey+"\n")-len(vaultHead)+8)
	chunkText := headPrefix + vaultSecret + "\ntrailing"
	agentloop.Stream.Emit(d, agentloop.StreamEvent{
		Agent:   a.ID(),
		Session: ss.ID(),
		Chunk:   llm.Chunk{Type: "text", Text: chunkText},
	})

	imtest.Eventually(t, func() bool {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		return len(tr.edits) > 0
	})
	tr.mu.Lock()
	previewBody := tr.edits[0].Body
	tr.mu.Unlock()

	if strings.Contains(previewBody, vaultHead) || strings.Contains(previewBody, vaultTail) {
		t.Fatalf("vault secret fragment leaked in truncated stream preview: %q", previewBody)
	}
	if !strings.Contains(previewBody, "[redacted]") {
		t.Fatalf("expected [redacted] in stream preview: %q", previewBody)
	}
	if !strings.Contains(previewBody, exampleKey) {
		t.Fatalf("example code key was falsely redacted in stream preview")
	}
}
