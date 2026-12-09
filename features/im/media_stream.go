package im

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

const (
	maxInboundAttachmentBytes = 20 << 20 // 20 MiB
	maxInboundAttachments     = 8
	maxOutboundAttachments    = 5
	streamPatchInterval       = 800 * time.Millisecond
)

type streamCard struct {
	mu        sync.Mutex
	inputID   string
	agentID   string
	sessionID string
	agentName string
	binding   *binding
	ref       Ref
	buf       strings.Builder
	lastFlush time.Time
	closed    bool
}

func (g *Gateway) supportsStreaming() bool {
	if st, ok := g.t.(StreamingTransport); ok {
		return st.SupportsStreaming()
	}
	return false
}

func streamActiveKey(agentID, sessionID string) string {
	return agentID + "\x00" + sessionID
}

func (g *Gateway) registerStreamCard(inputID string, b *binding, agentName string, ref Ref) {
	sc := &streamCard{
		inputID:   inputID,
		agentID:   b.agent,
		sessionID: b.session,
		agentName: agentName,
		binding:   b,
		ref:       ref,
	}
	g.mu.Lock()
	if g.streamsByInput == nil {
		g.streamsByInput = map[string]*streamCard{}
	}
	g.streamsByInput[inputID] = sc
	g.mu.Unlock()
}

func (g *Gateway) dropStreamCard(inputID string) {
	g.mu.Lock()
	if sc, ok := g.streamsByInput[inputID]; ok {
		delete(g.streamsByInput, inputID)
		if g.streamsByActive != nil {
			key := streamActiveKey(sc.agentID, sc.sessionID)
			if g.streamsByActive[key] == sc {
				delete(g.streamsByActive, key)
			}
		}
	}
	g.mu.Unlock()
}

func (g *Gateway) takeStreamCard(inputID, agentID, sessionID string) *streamCard {
	g.mu.Lock()
	defer g.mu.Unlock()
	sc := g.streamsByInput[inputID]
	delete(g.streamsByInput, inputID)
	key := streamActiveKey(agentID, sessionID)
	if sc == nil && g.streamsByActive != nil {
		if cur := g.streamsByActive[key]; cur != nil && cur.inputID == inputID {
			sc = cur
		}
	}
	if g.streamsByActive != nil && g.streamsByActive[key] == sc {
		delete(g.streamsByActive, key)
	}
	if sc != nil {
		sc.mu.Lock()
		sc.closed = true
		sc.mu.Unlock()
	}
	return sc
}

func (g *Gateway) onTurnStarted(e agentloop.TurnStartEvent) {
	if e.Input.ID == "" || e.Agent == nil || e.Session == nil {
		return
	}
	g.mu.Lock()
	sc := g.streamsByInput[e.Input.ID]
	if sc != nil {
		if g.streamsByActive == nil {
			g.streamsByActive = map[string]*streamCard{}
		}
		sc.agentID = e.Agent.ID()
		sc.sessionID = e.Session.ID()
		g.streamsByActive[streamActiveKey(sc.agentID, sc.sessionID)] = sc
	}
	g.mu.Unlock()
}

func (g *Gateway) onStreamChunk(e agentloop.StreamEvent) {
	if e.Chunk.Type != "text" || e.Chunk.Text == "" {
		return
	}
	g.mu.Lock()
	var sc *streamCard
	if g.streamsByActive != nil {
		sc = g.streamsByActive[streamActiveKey(e.Agent, e.Session)]
	}
	g.mu.Unlock()
	if sc == nil {
		return
	}

	now := g.now()
	sc.mu.Lock()
	if sc.closed {
		sc.mu.Unlock()
		return
	}
	sc.buf.WriteString(e.Chunk.Text)
	if !sc.lastFlush.IsZero() && now.Sub(sc.lastFlush) < streamPatchInterval {
		sc.mu.Unlock()
		return
	}
	preview := strings.TrimSpace(sc.buf.String())
	if preview == "" {
		sc.mu.Unlock()
		return
	}
	sc.lastFlush = now
	ref := sc.ref
	b := sc.binding
	agentName := sc.agentName
	sc.mu.Unlock()

	if len([]rune(preview)) > MaxRelay-24 {
		preview = string([]rune(preview)[:MaxRelay-24]) + "…"
	}
	g.later(func(ctx context.Context) {
		sc.mu.Lock()
		closed := sc.closed
		sc.mu.Unlock()
		if closed {
			return
		}
		_ = g.Edit(ctx, ref, Message{
			Chat:   b.chat,
			Thread: b.anchor,
			Agent:  agentName,
			Body:   preview + " ▍",
			Footer: "生成中…",
		})
	})
}

var safeFileRe = regexp.MustCompile(`[^a-zA-Z0-9._\-\p{Han}]+`)

func sanitizeFilename(name, kind, mimeType string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == "/" || base == ".." {
		if kind == "image" {
			base = "image"
		} else {
			base = "attachment"
		}
	}
	base = safeFileRe.ReplaceAllString(base, "_")
	base = strings.Trim(base, "._")
	if base == "" {
		base = "attachment"
	}
	if filepath.Ext(base) == "" {
		if exts, _ := mime.ExtensionsByType(mimeType); len(exts) > 0 {
			base += exts[0]
		} else if kind == "image" {
			base += ".png"
		}
	}
	if len([]rune(base)) > 80 {
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		r := []rune(stem)
		if len(r) > 64 {
			stem = string(r[:64])
		}
		base = stem + ext
	}
	return base
}

func (g *Gateway) saveInboundAttachments(ctx context.Context, a *agent.Agent, in Inbound) []llm.Attachment {
	ws := a.Workspace()
	if ws == "" {
		return nil
	}
	mt, hasMedia := g.t.(MediaTransport)
	dirRel := filepath.Join("uploads", "im", g.now().UTC().Format("2006-01-02"))
	dirAbs := filepath.Join(ws, dirRel)
	if err := os.MkdirAll(dirAbs, 0o755); err != nil {
		g.log.Warn("im inbound attachment mkdir failed", "err", err)
		return nil
	}

	limit := len(in.Attachments)
	if limit > maxInboundAttachments {
		limit = maxInboundAttachments
	}
	var out []llm.Attachment
	for i := 0; i < limit; i++ {
		att := in.Attachments[i]
		data := att.Data
		detectedMime := att.Mime
		if len(data) == 0 {
			if !hasMedia || att.Key == "" {
				continue
			}
			dlCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			b, m, err := mt.Download(dlCtx, in.MessageID, att)
			cancel()
			if err != nil {
				g.log.Warn("im inbound attachment download failed", "key", att.Key, "err", err)
				continue
			}
			data = b
			if detectedMime == "" {
				detectedMime = m
			}
		}
		if len(data) == 0 || len(data) > maxInboundAttachmentBytes {
			continue
		}
		if detectedMime == "" {
			detectedMime = http.DetectContentType(data)
		}
		if idx := strings.IndexByte(detectedMime, ';'); idx > 0 {
			detectedMime = strings.TrimSpace(detectedMime[:idx])
		}
		safeName := sanitizeFilename(att.Name, att.Kind, detectedMime)
		diskName := fmt.Sprintf("%s-%s", newToken()[:8], safeName)
		absPath := filepath.Join(dirAbs, diskName)
		if err := os.WriteFile(absPath, data, 0o600); err != nil {
			g.log.Warn("im inbound attachment write failed", "err", err)
			continue
		}
		sum := sha256.Sum256(data)
		out = append(out, llm.Attachment{
			Path:   filepath.ToSlash(filepath.Join(dirRel, diskName)),
			Name:   safeName,
			Mime:   detectedMime,
			Size:   int64(len(data)),
			SHA256: hex.EncodeToString(sum[:]),
		})
	}
	return out
}

// collectTurnAttachments finds workspace attachments generated by tools during
// the completed turn so MediaTransport providers can send them back over IM.
func (g *Gateway) collectTurnAttachments(agentID, sessionID, _ string) []Attachment {
	if _, ok := g.t.(MediaTransport); !ok {
		return nil
	}
	a, ok := g.findAgent(agentID)
	if !ok || a.Workspace() == "" {
		return nil
	}
	st, ok := kernel.Lookup[*session.Store](g.c, session.ServiceKey)
	if !ok {
		return nil
	}
	ss, err := st.Get(sessionID)
	if err != nil {
		return nil
	}
	evs := ss.Events()
	// Walk back to the most recent TurnStart for this agent.
	startIdx := 0
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Type == session.TypeTurnStart && evs[i].Agent == agentID {
			startIdx = i
			break
		}
	}
	seen := map[string]bool{}
	var out []Attachment
	for _, ev := range evs[startIdx:] {
		if ev.Type != session.TypeToolResult || ev.Agent != agentID {
			continue
		}
		var tr llm.ToolResult
		if err := ev.Decode(&tr); err != nil {
			continue
		}
		for _, aItem := range tr.Attachments {
			if aItem.Path == "" || seen[aItem.Path] {
				continue
			}
			abs := aItem.Path
			if !filepath.IsAbs(abs) {
				abs = filepath.Join(a.Workspace(), abs)
			}
			info, err := os.Stat(abs)
			if err != nil || info.IsDir() || info.Size() == 0 || info.Size() > maxInboundAttachmentBytes {
				continue
			}
			seen[aItem.Path] = true
			kind := "file"
			if strings.HasPrefix(aItem.Mime, "image/") {
				kind = "image"
			}
			name := aItem.Name
			if name == "" {
				name = filepath.Base(abs)
			}
			out = append(out, Attachment{
				Name: name,
				Mime: aItem.Mime,
				Kind: kind,
				Path: abs,
			})
			if len(out) >= maxOutboundAttachments {
				return out
			}
		}
	}
	return out
}

func (g *Gateway) sendOutboundAttachments(ctx context.Context, b *binding, replyTo string, atts []Attachment) {
	mt, ok := g.t.(MediaTransport)
	if !ok {
		return
	}
	for _, att := range atts {
		if err := g.limiter.Wait(ctx); err != nil {
			return
		}
		ref, err := mt.SendAttachment(ctx, b.chat, replyTo, att)
		if err != nil {
			if ctx.Err() == nil {
				g.log.Warn("im send attachment failed", "name", att.Name, "err", err.Error())
			}
			continue
		}
		if ref.ID != "" {
			g.bind(b, b.chat, ref.ID)
		}
	}
}
