package im_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/im"
	"github.com/hedeqiang/crewbase/features/im/imtest"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestSendReportScrubsBeforeSplitReply(t *testing.T) {
	vaultDir := filepath.Join(t.TempDir(), credentials.VaultDir)
	stateDir := t.TempDir()
	e := imtest.New(t)
	v, err := credentials.OpenVault(vaultDir)
	if err != nil {
		t.Fatal(err)
	}
	e.Creds.UseVault(v)

	secret := "REPORT-BOUNDARY-SECRET-PART1-AND-PART2-987654321"
	if err := e.Creds.Set("vault:crewbase/report_sec", secret); err != nil {
		t.Fatal(err)
	}

	a := e.Agent("Kai")
	f, _ := start(t, e, map[string]any{
		"channel":       "C-report",
		"allowUsers":    []string{"u-ada"},
		"relayReplies":  true,
		"stateDir":      stateDir,
		"ratePerMinute": 6000,
	})

	// Place secret right across the MaxRelay (2950) split boundary.
	pad := strings.Repeat("a", im.MaxRelay-20)
	body := pad + secret + "\ntrailer"
	rcpts := e.Notify.SendReport(t.Context(), notify.Notification{
		Agent: a.ID(),
		Kind:  notify.KindRoutine,
		Title: "Daily",
	}, notify.Report{
		Body:    body,
		Allowed: func() bool { return true },
	})
	if len(rcpts) == 0 || rcpts[0].Status != "sent" {
		t.Fatalf("unexpected report receipt: %+v", rcpts)
	}
	posts := f.Posts()
	if len(posts) < 2 {
		t.Fatalf("expected multi-part report, got %d posts", len(posts))
	}
	var combined strings.Builder
	for _, p := range posts {
		if strings.Contains(p.Msg.Body, "REPORT-BOUNDARY-SECRET") || strings.Contains(p.Msg.Body, "PART2-987654321") {
			t.Fatalf("secret fragment leaked across SendReport split boundary: %q", p.Msg.Body)
		}
		combined.WriteString(p.Msg.Body)
	}
	if !strings.Contains(combined.String(), "[redacted]") {
		t.Fatalf("expected [redacted] in scrubbed report: %q", combined.String())
	}
}

func TestDeliveryScrubsOctetStreamAndInvalidUTF8TextAttachments(t *testing.T) {
	vaultDir := filepath.Join(t.TempDir(), credentials.VaultDir)
	stateDir := t.TempDir()
	e := imtest.New(t)
	v, err := credentials.OpenVault(vaultDir)
	if err != nil {
		t.Fatal(err)
	}
	e.Creds.UseVault(v)
	const secret = "vault-env-attachment-secret-554433"
	if err := e.Creds.Set("vault:crewbase/env_sec", secret); err != nil {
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
		User: im.User{ID: "u-ada"}, Chat: "C-group", MessageID: "m1", Direct: true, Text: "send env",
	})
	in, ok := a.Claim()
	if !ok {
		t.Fatal("expected claimed input")
	}
	ss, err := kernel.Use[*session.Store](e.Host.Root(), session.ServiceKey).Get(in.Session)
	if err != nil {
		t.Fatal(err)
	}

	// File with application/octet-stream MIME and an invalid UTF-8 byte + real Vault secret.
	raw := append([]byte{0xff, 0xfe}, []byte("\nAPI_KEY="+secret+"\n")...)
	if err := os.WriteFile(filepath.Join(a.Workspace(), ".env"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	_, _ = ss.Append(session.TypeTurnStart, a.ID(), agentloop.TurnStart{Input: in.ID})
	_, _ = ss.Append(session.TypeToolResult, a.ID(), llm.ToolResult{
		CallID: "c1", Name: "write", Content: "ok",
		Attachments: []llm.Attachment{{Path: ".env", Name: ".env", Mime: "application/octet-stream", Size: int64(len(raw))}},
	})
	e.EndTurn(a, in, "attached")

	imtest.Eventually(t, func() bool {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		return len(tr.sentAtt) == 1
	})
	tr.mu.Lock()
	got := string(tr.sentAtt[0].Data)
	tr.mu.Unlock()
	if strings.Contains(got, secret) || !strings.Contains(got, "[redacted]") {
		t.Fatalf("expected byte-level secret scrubbing in octet-stream .env attachment, got %q", got)
	}
}

func TestInterruptedTurnFinalizesStreamCard(t *testing.T) {
	stateDir := t.TempDir()
	e := imtest.New(t)
	a := e.Agent("Kai")
	tr := &streamMediaTransport{}
	cfg := im.Config{
		Channel:       "C-stream",
		DefaultAgent:  a.ID(),
		AllowUsers:    []string{"u-ada"},
		RelayReplies:  true,
		StateDir:      stateDir,
		RatePerMinute: 6000,
	}
	g, err := im.Start(e.Host.Root(), "slack", cfg, func(*im.Gateway) (im.Transport, error) { return tr, nil })
	if err != nil {
		t.Fatal(err)
	}
	g.Message(context.Background(), im.Inbound{
		User: im.User{ID: "u-ada"}, Chat: "C-stream", MessageID: "m1", Direct: true, Text: "start work",
	})
	in, ok := a.Claim()
	if !ok {
		t.Fatal("expected claimed input")
	}
	// Wait for the placeholder "思考中…" stream card to be posted.
	imtest.Eventually(t, func() bool {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		return len(tr.posts) >= 1
	})

	// Emit interrupted turn end: stream card must be finalized (no stuck "思考中…"/"生成中…").
	agentloop.TurnEnded.Emit(e.Host.Root(), agentloop.TurnEndEvent{
		Agent:   a.ID(),
		Session: in.Session,
		Input:   in,
		TurnEnd: agentloop.TurnEnd{Status: "interrupted"},
	})
	imtest.Eventually(t, func() bool {
		tr.mu.Lock()
		defer tr.mu.Unlock()
		return len(tr.edits) >= 1
	})
	tr.mu.Lock()
	last := tr.edits[len(tr.edits)-1]
	tr.mu.Unlock()
	if last.Footer != "" || !strings.Contains(last.Body, "中断") {
		t.Fatalf("expected finalized interruption card without progress footer, got %+v", last)
	}
}
