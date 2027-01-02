package im

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/brief"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// DeliveryIssue is safe for the desktop settings page. Message contents,
// file paths, credentials and transport errors stay out of the response.
type DeliveryIssue struct {
	Reason    string    `json:"reason,omitempty"`
	Waiting   bool      `json:"waiting,omitempty"`
	ID        string    `json:"id"`
	Agent     string    `json:"agent"`
	Chat      string    `json:"chat"`
	Created   time.Time `json:"created"`
	Remaining int       `json:"remaining"`
}

type delivery struct {
	MarkDone                                           bool         `json:"markDone,omitempty"`
	AutoBrief                                          bool         `json:"autoBrief,omitempty"`
	PrimaryGroup                                       bool         `json:"primaryGroup,omitempty"`
	PrimarySender                                      string       `json:"primarySender,omitempty"`
	Private                                            bool         `json:"private,omitempty"`
	Reason                                             string       `json:"reason,omitempty"`
	Unsent                                             bool         `json:"unsent,omitempty"`
	Brief                                              *brief.Scope `json:"brief,omitempty"`
	ID, Agent, Chat, Thread, ReplyTo, Binding, Session string
	Scope                                              [32]byte
	Created                                            time.Time
	Parts                                              []string
	Files                                              []deliveryFile
}

type deliveryFile struct {
	Name, Kind, Mime, Path string
	Hash                   [32]byte
}

type outbox struct {
	mu      sync.Mutex
	jobs    map[string]delivery
	sending map[string]bool
}

func (g *Gateway) outboxPath() string {
	return filepath.Join(g.cfg.StateDir, "im-"+safeFile(g.name)+"-outbox.json")
}

func (g *Gateway) loadOutbox() error {
	g.out.jobs = make(map[string]delivery)
	g.out.sending = make(map[string]bool)
	if g.cfg.StateDir == "" {
		return nil
	}
	b, err := os.ReadFile(g.outboxPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = json.Unmarshal(b, &g.out.jobs); err != nil || g.out.jobs == nil {
		return errors.New("invalid IM outbox")
	}
	return nil
}

// checkpoint replaces the remaining work after each platform receipt. Never
// automatically replay a write whose outcome is unknown, including on boot.
func (g *Gateway) checkpoint(j delivery) error {
	g.out.mu.Lock()
	defer g.out.mu.Unlock()
	return g.checkpointLocked(j)
}

func (g *Gateway) checkpointLocked(j delivery) error {
	if len(j.Parts)+len(j.Files) == 0 {
		delete(g.out.jobs, j.ID)
	} else {
		g.out.jobs[j.ID] = j
	}
	if g.cfg.StateDir == "" {
		return nil
	}
	b, err := json.Marshal(g.out.jobs)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(g.outboxPath(), b, 0600)
}

// DismissDelivery removes a pending receipt without contacting the platform.
func (g *Gateway) DismissDelivery(id string) error {
	g.out.mu.Lock()
	defer g.out.mu.Unlock()
	j, ok := g.out.jobs[id]
	if !ok || g.out.sending[id] {
		return errors.New("delivery unavailable")
	}
	if err := g.checkpointLocked(delivery{ID: id}); err != nil {
		g.out.jobs[id] = j
		return err
	}
	if j.Brief != nil {
		g.recordRun(*j.Brief, "dismissed")
	}
	return nil
}

func (g *Gateway) DeliveryIssues() []DeliveryIssue {
	g.out.mu.Lock()
	defer g.out.mu.Unlock()
	var issues []DeliveryIssue
	for _, j := range g.out.jobs {
		if !g.out.sending[j.ID] {
			issues = append(issues, DeliveryIssue{Reason: j.Reason, Waiting: j.Unsent, ID: j.ID, Agent: j.Agent, Chat: j.Chat, Created: j.Created, Remaining: len(j.Parts) + len(j.Files)})
		}
	}
	sort.Slice(issues, func(i, j int) bool { return issues[i].Created.After(issues[j].Created) })
	return issues
}

func (g *Gateway) deliveryScope() [32]byte {
	fields := []any{g.provider, g.name, g.cfg.Channel, g.cfg.Team, g.cfg.BotTokenRef, g.cfg.AllowUsers}
	if g.cfg.PrivateScope != "" {
		fields = append(fields, g.cfg.PrivateScope)
	}
	if len(g.cfg.ChatUsers) > 0 || g.cfg.Approvers != nil {
		fields = append(fields, g.cfg.ChatUsers, g.cfg.Approvers)
	}
	b, _ := json.Marshal(fields)
	return sha256.Sum256(b)
}

// Read once per attempt and pass the verified bytes to the transport. A
// replaced file must never be sent when someone retries an earlier result.
func readDeliveryFile(workspace, path string) ([]byte, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	f, err := root.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, errors.New("invalid IM file")
	}
	b, err := io.ReadAll(io.LimitReader(f, maxInboundAttachmentBytes+1))
	if err != nil || len(b) == 0 || len(b) > maxInboundAttachmentBytes {
		return nil, errors.New("IM file unreadable or too large")
	}
	return b, nil
}

func (g *Gateway) newDelivery(b *binding, reply string, parts []string) delivery {
	return delivery{ID: session.NewID("im"), Agent: b.agent, Chat: b.chat, Thread: b.threadFor(reply), ReplyTo: reply, Binding: b.id, Session: b.session, Private: b.private, Scope: g.deliveryScope(), Created: g.now(), Parts: parts}
}

// Primary replies are text-only. Revalidate the original sender even on
// delayed retries. Ordinary name lookup must never expose this assistant.
func (g *Gateway) deliveryAgent(j delivery) (*agent.Agent, bool) {
	if j.PrimarySender == "" {
		if j.PrimaryGroup || !g.allowsGroup(j.Chat) {
			return nil, false
		}
		return g.chatAgentByID(j.Chat, j.Agent)
	}
	p, ok := kernel.Lookup[interface{ Assistant() *agent.Agent }](g.c, "primary")
	if !ok || !g.member(j.Chat, j.PrimarySender) {
		return nil, false
	}
	a := p.Assistant()
	if a == nil || a.ID() != j.Agent || len(j.Files) > 0 || j.Brief != nil || j.PrimaryGroup && g.cfg.Team != "" && agent.TeamOf(g.cfg.Team) != a.Spec().TeamID() {
		return nil, false
	}
	if j.PrimaryGroup {
		return a, g.primaryGroup(j.Chat, j.PrimarySender)
	}
	return a, g.linkedAssistant(j.Chat, j.PrimarySender) == a
}
func (g *Gateway) stageDelivery(b *binding, reply string, parts []string, atts []Attachment, card *streamCard, input agent.Input, completed bool) {
	scrubbed := make([]string, len(parts))
	for i, p := range parts {
		scrubbed[i] = g.scrubOutboundKnown(p)
	}
	j := g.newDelivery(b, reply, scrubbed)
	if a, ok := kernel.Use[*agent.Registry](g.c, agent.ServiceKey).Get(j.Agent); ok && a.Spec().Primary {
		j.PrimarySender = input.SenderID
		j.PrimaryGroup = input.Personal == ""
	}
	a, ok := g.deliveryAgent(j)
	if !ok {
		return
	}
	for _, att := range atts {
		rel, err := filepath.Rel(a.Workspace(), att.Path)
		if err != nil || !filepath.IsLocal(rel) {
			g.log.Warn("IM attachment outside workspace")
			continue
		}
		data, err := readDeliveryFile(a.Workspace(), rel)
		if err != nil {
			g.log.Warn("IM attachment unavailable")
			continue
		}
		j.Files = append(j.Files, deliveryFile{att.Name, att.Kind, att.Mime, rel, sha256.Sum256(data)})
	}
	if len(j.Files) < len(atts) {
		j.Parts = append(j.Parts, "部分附件不可用或超出发送限制，请在桌面查看。")
	}
	j.MarkDone = completed && reply != b.listen && len(j.Files) == len(atts)
	g.queueDelivery(j, b, card)
}

func (g *Gateway) queueDelivery(j delivery, b *binding, card *streamCard) {
	if len(j.Parts) > 0 {
		parts := make([]string, len(j.Parts))
		for i, p := range j.Parts {
			parts[i] = g.scrubOutboundKnown(p)
		}
		j.Parts = parts
	}
	if j.Brief != nil {
		j.Unsent = true
		if err := g.checkpoint(j); err != nil {
			g.recordRun(*j.Brief, "failed")
			g.log.Warn("saving brief delivery", "err", err)
			return
		}
		// Check after persisting so a concurrent ready event cannot miss us.
		if g.Status().Connected {
			g.resumeBrief(j.ID)
		}
		return
	}
	g.out.mu.Lock()
	g.out.sending[j.ID] = true
	g.out.mu.Unlock()
	if err := g.checkpoint(j); err != nil {
		g.endDelivery(j.ID)
		g.log.Warn("saving IM delivery", "err", err)
		return
	}
	// The rate limiter may take longer than one network timeout to drain a
	// long reply. Limit individual writes, not the lifetime of the whole job.
	g.c.Go(func(ctx context.Context) {
		defer g.endDelivery(j.ID)
		if err := g.sendDelivery(ctx, j, b, card); err != nil {
			g.log.Warn("IM delivery waiting for confirmation", "id", j.ID, "err", g.ScrubErr(err))
		}
	})
}

func (g *Gateway) endDelivery(id string) {
	g.out.mu.Lock()
	delete(g.out.sending, id)
	g.out.mu.Unlock()
}

// Only jobs with proof that no platform write has started are replayable.
func (g *Gateway) resumeBriefs() {
	g.out.mu.Lock()
	var ids []string
	for _, j := range g.out.jobs {
		if j.Brief != nil && j.Unsent {
			ids = append(ids, j.ID)
		}
	}
	g.out.mu.Unlock()
	for _, id := range ids {
		g.resumeBrief(id)
	}
}

func (g *Gateway) resumeBrief(id string) {
	g.later(func(ctx context.Context) {
		if err := g.retryDelivery(ctx, id, true); err != nil {
			g.log.Warn("brief delivery needs attention", "id", id, "err", g.ScrubErr(err))
		}
	})
}

func (g *Gateway) RetryDelivery(ctx context.Context, id string) error {
	return g.retryDelivery(ctx, id, false)
}

func (g *Gateway) retryDelivery(ctx context.Context, id string, automatic bool) error {
	g.out.mu.Lock()
	j, ok := g.out.jobs[id]
	if automatic && (!ok || !j.Unsent || j.Brief == nil || g.out.sending[id]) {
		g.out.mu.Unlock()
		return nil
	}
	if !ok || g.out.sending[id] {
		g.out.mu.Unlock()
		return errors.New("delivery unavailable")
	}
	if j.Unsent {
		if _, ready := kernel.Lookup[brief.Source](g.c, "datasources"); !ready {
			g.out.mu.Unlock()
			return errors.New("waiting for data sources")
		}
		if !g.Status().Connected {
			g.out.mu.Unlock()
			return errors.New("waiting for IM connection")
		}
		// Commit the transition BEFORE trying the write. A lost response or
		// crash afterwards requires checking the original chat before retry.
		j.Unsent = false
		if err := g.checkpointLocked(j); err != nil {
			g.out.mu.Unlock()
			return err
		}
	}
	g.out.sending[id] = true
	g.out.mu.Unlock()
	defer g.endDelivery(id)
	g.mu.Lock()
	b := g.byID[j.Binding]
	g.mu.Unlock()
	if b == nil || b.agent != j.Agent || b.session != j.Session || b.chat != j.Chat || b.threadFor(j.ReplyTo) != j.Thread {
		return errors.New("reply destination changed")
	}
	err := g.sendDelivery(ctx, j, b, nil)
	if err != nil && j.Brief != nil {
		// Never expose raw transport errors, destinations or credentials.
		reason := "unconfirmed"
		var network net.Error
		switch {
		case errors.Is(err, brief.ErrScope), errors.Is(err, errScopeChanged):
			reason = "scope"
		case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded), errors.As(err, &network) && network.Timeout():
			reason = "timeout"
		}
		g.out.mu.Lock()
		if current, exists := g.out.jobs[id]; exists {
			current.Reason = reason
			if saveErr := g.checkpointLocked(current); saveErr != nil {
				g.log.Warn("saving delivery status", "err", saveErr)
			}
		}
		g.out.mu.Unlock()
	}
	return err
}

// Only retry connection setup failures. Timeouts after a write need a human
// to check the original chat before resending.
func retryDial(ctx context.Context, send func() (Ref, error)) (Ref, error) {
	ref, err := send()
	var op *net.OpError
	if !errors.As(err, &op) || op.Op != "dial" {
		return ref, err
	}
	select {
	case <-ctx.Done():
		return Ref{}, ctx.Err()
	case <-time.After(400 * time.Millisecond):
		return send()
	}
}

var errScopeChanged = errors.New("IM scope changed")

func (g *Gateway) validateDelivery(j delivery, b *binding) (*agent.Agent, error) {
	a, ok := g.deliveryAgent(j)
	if !ok || (b.owner != "" && !g.member(j.Chat, b.owner)) || !g.cfg.RelayReplies || !g.allowsChat(j.Chat) || (g.cfg.BriefOnly && j.Brief == nil && !j.PrimaryGroup) || (j.PrimaryGroup && (b.owner != j.PrimarySender || b.chat != j.Chat)) || j.Scope != g.deliveryScope() {
		return nil, errScopeChanged
	}
	meta, err := kernel.Use[*session.Store](g.c, session.ServiceKey).Meta(j.Session)
	if err != nil || meta.Deleted || meta.Kind != "im" || meta.Team != a.Spec().TeamID() || len(meta.Agents) != 1 || meta.Agents[0] != j.Agent {
		return nil, errors.New("IM conversation unavailable")
	}
	if j.Brief != nil {
		if j.AutoBrief {
			if a.Mode() != agent.ModeHost || g.cfg.DefaultAgent != a.ID() {
				return nil, brief.ErrScope
			}
			if rules, ok := kernel.Lookup[approval.FullAccessPolicy](g.c, "rules"); ok {
				if deny, manual := rules.FullAccessPolicy(a.ID(), "publish"); deny || manual {
					return nil, brief.ErrScope
				}
			}
		}
		ds, ok := kernel.Lookup[brief.Source](g.c, "datasources")
		if j.Brief.Day != "" && (j.Brief.Day != brief.Date(g.now()) || g.cfg.DefaultAgent != j.Agent) {
			return nil, brief.ErrScope
		}
		if !ok || g.provider != "feishu" || j.Brief.Chat != j.Chat || j.Brief.Agent != j.Agent || j.Brief.Gateway != g.name || !ds.BriefAllowed(*j.Brief) {
			return nil, brief.ErrScope
		}
	}
	return a, nil
}

func (g *Gateway) sendDelivery(ctx context.Context, j delivery, b *binding, card *streamCard) error {
	a, err := g.validateDelivery(j, b)
	if err != nil {
		return err
	}
	check := func() error {
		current, err := g.validateDelivery(j, b)
		if err != nil {
			return err
		}
		if current != a {
			return errScopeChanged
		}
		return nil
	}
	private := j.Private || b.private
	for len(j.Parts) > 0 {
		m := Message{Chat: j.Chat, Thread: j.Thread, ReplyTo: j.ReplyTo, Private: private, Agent: a.Spec().Name, Body: j.Parts[0]}
		if j.Brief != nil {
			m.Report = true
			m.RequestID = j.ID
		}
		if card != nil {
			// The platform may have applied the edit even if we lost its
			// receipt. A new post must wait for an operator's decision.
			if err := g.finishCard(ctx, card, m); err != nil {
				return err
			}
			card = nil
		} else {
			ref, err := retryDial(ctx, func() (Ref, error) { return g.postChecked(ctx, m, check) })
			if err != nil {
				return err
			}
			if j.Brief != nil {
				if ref.ID == "" || ref.Chat != j.Chat {
					return errors.New("invalid brief receipt")
				}
				ss, err := kernel.Use[*session.Store](g.c, session.ServiceKey).Get(j.Session)
				if err != nil {
					return err
				}
				if _, err = ss.Append("im/brief_delivered", j.Agent, map[string]string{"callId": j.ID, "chat": j.Chat, "messageId": ref.ID}); err != nil {
					return err
				}
				g.recordRun(*j.Brief, "delivered")
			}
			g.bind(b, b.chat, ref.ID, ref.Thread)
		}
		j.Parts = j.Parts[1:]
		if err := g.checkpoint(j); err != nil {
			return err
		}
	}
	for len(j.Files) > 0 {
		f := j.Files[0]
		mt, ok := g.t.(MediaTransport)
		if !ok {
			return errors.New("IM file transport unavailable")
		}
		data, err := readDeliveryFile(a.Workspace(), f.Path)
		if err != nil || sha256.Sum256(data) != f.Hash {
			return errors.New("IM file missing or changed")
		}
		if isTextAttachment(f.Mime, f.Name, data) {
			if scrubbed := g.scrubOutboundKnown(string(data)); scrubbed != string(data) {
				data = []byte(scrubbed)
			}
		}
		att := Attachment{Name: f.Name, Kind: f.Kind, Mime: f.Mime, Data: data}
		ref, err := retryDial(ctx, func() (Ref, error) {
			if err := g.limiter.Wait(ctx); err != nil {
				return Ref{}, err
			}
			if err := check(); err != nil {
				return Ref{}, err
			}
			writeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			return mt.SendAttachment(WithPrivateChat(writeCtx, private), j.Chat, j.ReplyTo, att)
		})
		if err != nil {
			return err
		}
		g.bind(b, b.chat, ref.ID, ref.Thread)
		j.Files = j.Files[1:]
		if err := g.checkpoint(j); err != nil {
			return err
		}
	}
	// This also runs after a successful outbox retry. Reactions are not
	// part of the delivery receipt and cannot trigger a second reply.
	if j.MarkDone {
		g.react(j.ReplyTo, ReactionDone)
	}
	return nil
}

func isTextAttachment(mime, name string, data []byte) bool {
	if isTextAttachmentMime(mime) {
		return true
	}
	norm := strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	if norm != "" && norm != "application/octet-stream" {
		return false
	}
	base := strings.ToLower(filepath.Base(name))
	if base == ".env" || strings.HasPrefix(base, ".env.") {
		return true
	}
	switch strings.ToLower(filepath.Ext(base)) {
	case ".txt", ".md", ".log", ".env", ".csv", ".tsv", ".json", ".jsonl",
		".yaml", ".yml", ".toml", ".ini", ".cfg", ".conf", ".xml", ".html", ".htm",
		".css", ".js", ".ts", ".tsx", ".jsx", ".py", ".go", ".sh", ".bash", ".zsh",
		".sql", ".rb", ".rs", ".java", ".c", ".h", ".cpp", ".hpp", ".properties":
		return true
	}
	if len(data) == 0 {
		return false
	}
	sample := data[:min(len(data), 4096)]
	if bytes.IndexByte(sample, 0) >= 0 {
		return false
	}
	return strings.HasPrefix(http.DetectContentType(sample), "text/")
}

func isTextAttachmentMime(mime string) bool {
	mime = strings.ToLower(strings.TrimSpace(strings.Split(mime, ";")[0]))
	if strings.HasPrefix(mime, "text/") {
		return true
	}
	switch mime {
	case "application/json", "application/xml", "application/yaml", "application/x-yaml",
		"application/toml", "application/javascript", "application/x-sh":
		return true
	}
	return strings.HasSuffix(mime, "+json") || strings.HasSuffix(mime, "+xml")
}
