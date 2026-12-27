package artideck

// Feedback watcher: polls tracked (projectDir, artifact) subscriptions via
// `comment list --sections all --detail --hold --format json` and delivers
// newly posted human comments, submitted artboard rounds/choices, answered
// document asks, and verify pass/reject verdicts directly back into the owning
// Crewbase conversation via agent.Enqueue.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
)

type subscription struct {
	Session    string `json:"session"`
	Agent      string `json:"agent"`
	ProjectDir string `json:"projectDir"`
	Artifact   string `json:"artifact"`
	// The CLI returns the stable viewer path only on start, not check.
	ViewPath  string          `json:"viewPath,omitempty"`
	Title     string          `json:"title,omitempty"`
	Root      string          `json:"root,omitempty"`
	Seen      map[string]bool `json:"seen,omitempty"`
	UpdatedAt time.Time       `json:"updatedAt"`
}

func subKey(projectDir, artifact string) string {
	return filepath.Clean(projectDir) + "\x00" + strings.TrimSpace(artifact)
}

func (s *Service) subsFile() string {
	return filepath.Join(s.runtime.Dir, "subscriptions.json")
}

func (s *Service) loadSubscriptions() {
	b, err := os.ReadFile(s.subsFile())
	if err != nil {
		return
	}
	var list []*subscription
	if json.Unmarshal(b, &list) != nil {
		return
	}
	for _, sub := range list {
		if sub == nil || sub.Session == "" || sub.ProjectDir == "" || sub.Artifact == "" {
			continue
		}
		if sub.Seen == nil {
			sub.Seen = map[string]bool{}
		}
		s.subs[subKey(sub.ProjectDir, sub.Artifact)] = sub
	}
}

func (s *Service) saveSubscriptionsLocked() {
	list := make([]*subscription, 0, len(s.subs))
	for _, sub := range s.subs {
		list = append(list, sub)
	}
	b, _ := json.MarshalIndent(list, "", "  ")
	_ = atomicfile.WriteFile(s.subsFile(), b, 0o600)
}

func (s *Service) trackSubscription(sessionID, agentID, projectDir, artifact string, card *Card) {
	if sessionID == "" || agentID == "" || projectDir == "" || artifact == "" {
		return
	}
	k := subKey(projectDir, artifact)
	s.mu.Lock()
	defer s.mu.Unlock()
	sub := s.subs[k]
	if sub == nil {
		sub = &subscription{ProjectDir: filepath.Clean(projectDir), Artifact: strings.TrimSpace(artifact), Seen: map[string]bool{}}
		s.subs[k] = sub
	}
	sub.Session, sub.Agent, sub.UpdatedAt = sessionID, agentID, time.Now().UTC()
	if card != nil && card.Action == "start" {
		sub.Title, sub.Root = card.Title, card.Root
		if u, err := url.Parse(card.ExternalURL); err == nil && u.Path != "" {
			sub.ViewPath = u.EscapedPath()
		}
	}
	s.saveSubscriptionsLocked()
}

func (s *Service) pollComments(ctx context.Context) {
	s.mu.Lock()
	snapshot := make([]*subscription, 0, len(s.subs))
	for _, sub := range s.subs {
		cp := *sub
		cp.Seen = make(map[string]bool, len(sub.Seen))
		for k, v := range sub.Seen {
			cp.Seen[k] = v
		}
		snapshot = append(snapshot, &cp)
	}
	s.mu.Unlock()

	for _, sub := range snapshot {
		if ctx.Err() != nil {
			return
		}
		s.pollOne(ctx, sub)
	}
}

type commentListData struct {
	Artifact string `json:"artifact"`
	Sections struct {
		Threads *struct {
			Items []commentThread `json:"items"`
		} `json:"threads"`
		Asks *struct {
			Items []commentAsk `json:"items"`
		} `json:"asks"`
		Groups *struct {
			Items []commentGroup `json:"items"`
		} `json:"groups"`
		Rounds *struct {
			Items []commentRound `json:"items"`
		} `json:"rounds"`
	} `json:"sections"`
}

type commentThread struct {
	ID       string           `json:"id"`
	Status   string           `json:"status"`
	Quote    string           `json:"quote"`
	Anchor   json.RawMessage  `json:"anchor"`
	Messages []commentMessage `json:"messages"`
}

type commentMessage struct {
	ID        string `json:"id"`
	Author    string `json:"author"`
	Role      string `json:"role"`
	Text      string `json:"text"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
}

type commentAsk struct {
	ID       string   `json:"id"`
	Question string   `json:"question"`
	Status   string   `json:"status"`
	Answer   string   `json:"answer"`
	Choices  []string `json:"choices"`
	Note     string   `json:"note"`
}

type commentGroup struct {
	ID      string   `json:"id"`
	Kind    string   `json:"kind"`
	Title   string   `json:"title"`
	Status  string   `json:"status"`
	Verdict string   `json:"verdict"`
	Chosen  []string `json:"chosen"`
	Choice  string   `json:"choice"`
	Note    string   `json:"note"`
}

type commentRound struct {
	ID        string `json:"id"`
	Status    string `json:"status"`
	Submitted bool   `json:"submitted"`
	Summary   string `json:"summary"`
}

func (s *Service) pollOne(ctx context.Context, sub *subscription) {
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	// Use --hold so we do not mark threads as delivered until Crewbase enqueues them.
	env, _, err := s.runCLI(cctx, sub.ProjectDir, "comment", "list", "--sections", "all", "--detail", "--hold", "--project-dir", sub.ProjectDir, "--artifact", sub.Artifact)
	if err != nil || env == nil || len(env.Data) == 0 {
		return
	}
	var data commentListData
	if json.Unmarshal(env.Data, &data) != nil {
		return
	}
	updates, newKeys := collectFeedback(sub.Artifact, data, sub.Seen)
	if len(updates) == 0 {
		return
	}
	msg := formatFeedbackWake(sub.Artifact, sub.ProjectDir, updates)
	if !s.deliverFeedback(sub, msg) {
		return
	}
	// Mark keys seen only after Enqueue succeeds.
	k := subKey(sub.ProjectDir, sub.Artifact)
	s.mu.Lock()
	if cur, ok := s.subs[k]; ok {
		for _, nk := range newKeys {
			cur.Seen[nk] = true
		}
		cur.UpdatedAt = time.Now().UTC()
		s.saveSubscriptionsLocked()
	}
	s.mu.Unlock()
}

func collectFeedback(artifact string, data commentListData, seen map[string]bool) ([]string, []string) {
	var updates []string
	var keys []string

	if data.Sections.Threads != nil {
		for _, th := range data.Sections.Threads.Items {
			if strings.EqualFold(th.Status, "resolved") {
				continue
			}
			for _, m := range th.Messages {
				role := strings.ToLower(strings.TrimSpace(m.Role))
				author := strings.ToLower(strings.TrimSpace(m.Author))
				if role == "agent" || role == "assistant" || author == "agent" || author == "assistant" {
					continue
				}
				txt := strings.TrimSpace(m.Text)
				if txt == "" {
					txt = strings.TrimSpace(m.Body)
				}
				if txt == "" {
					continue
				}
				fp := fingerprint("thread", th.ID, m.ID, txt)
				if seen[fp] {
					continue
				}
				keys = append(keys, fp)
				line := fmt.Sprintf("- Comment thread `%s`", th.ID)
				if th.Quote != "" {
					line += fmt.Sprintf(" (on %q)", th.Quote)
				}
				line += fmt.Sprintf(": %s", txt)
				updates = append(updates, line)
			}
		}
	}

	if data.Sections.Asks != nil {
		for _, ask := range data.Sections.Asks.Items {
			st := strings.ToLower(strings.TrimSpace(ask.Status))
			hasAnswer := strings.TrimSpace(ask.Answer) != "" || len(ask.Choices) > 0
			if !hasAnswer || st == "draft" || st == "withdrawn" || st == "settled" {
				continue
			}
			ans := strings.TrimSpace(ask.Answer)
			if len(ask.Choices) > 0 {
				if ans != "" {
					ans = strings.Join(ask.Choices, ", ") + " — " + ans
				} else {
					ans = strings.Join(ask.Choices, ", ")
				}
			}
			fp := fingerprint("ask", ask.ID, st, ans)
			if seen[fp] {
				continue
			}
			keys = append(keys, fp)
			updates = append(updates, fmt.Sprintf("- Document question `%s` answered: %s", ask.ID, ans))
		}
	}

	if data.Sections.Groups != nil {
		for _, g := range data.Sections.Groups.Items {
			verdict := strings.ToLower(strings.TrimSpace(g.Verdict))
			if verdict == "" {
				verdict = strings.ToLower(strings.TrimSpace(g.Status))
			}
			if verdict == "passed" || verdict == "pass" || verdict == "rejected" || verdict == "reject" {
				fp := fingerprint("verdict", g.ID, verdict, g.Note)
				if !seen[fp] {
					keys = append(keys, fp)
					line := fmt.Sprintf("- Verify group `%s` verdict: **%s**", g.ID, verdict)
					if g.Note != "" {
						line += " — " + g.Note
					}
					updates = append(updates, line)
				}
			}
			chosen := append([]string(nil), g.Chosen...)
			if len(chosen) == 0 && g.Choice != "" {
				chosen = []string{g.Choice}
			}
			if len(chosen) > 0 {
				val := strings.Join(chosen, ",")
				fp := fingerprint("choice", g.ID, val, g.Note)
				if !seen[fp] {
					keys = append(keys, fp)
					updates = append(updates, fmt.Sprintf("- Artboard choice group `%s` selected: %s", g.ID, val))
				}
			}
		}
	}

	if data.Sections.Rounds != nil {
		for _, r := range data.Sections.Rounds.Items {
			if !r.Submitted && !strings.EqualFold(r.Status, "submitted") {
				continue
			}
			fp := fingerprint("round", r.ID, r.Status, r.Summary)
			if seen[fp] {
				continue
			}
			keys = append(keys, fp)
			line := fmt.Sprintf("- Artboard round `%s` submitted", r.ID)
			if r.Summary != "" {
				line += ": " + r.Summary
			}
			updates = append(updates, line)
		}
	}
	return updates, keys
}

func fingerprint(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))[:24]
}

func formatFeedbackWake(artifact, projectDir string, updates []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Feedback received on Artideck artifact `%s`:\n\n", artifact)
	for _, u := range updates {
		b.WriteString(u)
		b.WriteByte('\n')
	}
	fmt.Fprintf(&b, "\nUse `ArtideckComments` (action='list', sections='all', detail=true, artifact=%q, project_dir=%q) to read full context, apply any requested edits, run `Artideck` (action='check'), and reply/resolve each open thread.", artifact, projectDir)
	return b.String()
}

func (s *Service) deliverFeedback(sub *subscription, text string) bool {
	if s.agents == nil {
		return false
	}
	a, ok := s.agents.Get(sub.Agent)
	if !ok {
		return false
	}
	if _, err := s.agents.Sessions().Get(sub.Session); err != nil {
		return false
	}
	_, err := a.Enqueue(agent.Input{
		Session: sub.Session,
		Text:    text,
		From:    "Artideck",
		Tag:     "artideck:" + sub.Artifact,
	})
	return err == nil
}
