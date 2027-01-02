package browsertools

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// RuleAction defines how a browser actuation rule handles a matching host.
type RuleAction string

const (
	RuleAllow RuleAction = "allow"
	RuleAsk   RuleAction = "ask"
	RuleDeny  RuleAction = "deny"
)

// DomainRule matches a domain (e.g. "github.com", "*.docs.dev") or a
// port-scoped loopback host ("localhost:3000", "127.0.0.1:5173").
type DomainRule struct {
	Pattern string     `json:"pattern"`
	Action  RuleAction `json:"action"`
}

// RulesConfig is persisted as browser-rules.json and managed in Settings › 浏览器.
type RulesConfig struct {
	// Mode: "open" (allow unlisted hosts unless denied/ask) or "allowlist"
	// (ask in conversation for any unlisted host, matching Antigravity's
	// Browser Actuation Rules).
	Mode          string       `json:"mode"`
	ExecuteRules  []DomainRule `json:"executeRules"`
	DownloadRules []DomainRule `json:"downloadRules"`
}

// HostFacts are host-observed (unfakeable) origins visited or blocked during
// an agent's browser operations.
type HostFacts struct {
	Visited []string `json:"visited"`
	Blocked []string `json:"blocked"`
}

// rulesStore manages persistent Browser Actuation Rules, conversation-scoped
// grants, and host-verified origin tracking.
type rulesStore struct {
	mu   sync.Mutex
	path string
	cfg  RulesConfig
	// sessionGrants[sessionID][hostKey] = true for "allow in this conversation"
	sessionGrants map[string]map[string]bool
	// host-verified facts per agent
	visited map[string]map[string]bool
	blocked map[string]map[string]bool
}

const RulesServiceKey = "browser-rules"

func newRulesStore(path string) *rulesStore {
	rs := &rulesStore{
		path: path,
		cfg: RulesConfig{
			Mode:          "open",
			ExecuteRules:  []DomainRule{},
			DownloadRules: []DomainRule{},
		},
		sessionGrants: map[string]map[string]bool{},
		visited:       map[string]map[string]bool{},
		blocked:       map[string]map[string]bool{},
	}
	if path != "" {
		if b, err := os.ReadFile(path); err == nil {
			var loaded RulesConfig
			if json.Unmarshal(b, &loaded) == nil {
				if loaded.Mode != "open" && loaded.Mode != "allowlist" {
					loaded.Mode = "open"
				}
				if loaded.ExecuteRules == nil {
					loaded.ExecuteRules = []DomainRule{}
				}
				if loaded.DownloadRules == nil {
					loaded.DownloadRules = []DomainRule{}
				}
				rs.cfg = loaded
			}
		}
	}
	return rs
}

func (rs *rulesStore) Get() RulesConfig {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	exec := make([]DomainRule, len(rs.cfg.ExecuteRules))
	copy(exec, rs.cfg.ExecuteRules)
	dl := make([]DomainRule, len(rs.cfg.DownloadRules))
	copy(dl, rs.cfg.DownloadRules)
	return RulesConfig{
		Mode:          rs.cfg.Mode,
		ExecuteRules:  exec,
		DownloadRules: dl,
	}
}

func (rs *rulesStore) Set(cfg RulesConfig) error {
	if cfg.Mode != "open" && cfg.Mode != "allowlist" {
		cfg.Mode = "open"
	}
	clean := func(in []DomainRule) []DomainRule {
		out := make([]DomainRule, 0, len(in))
		seen := map[string]bool{}
		for _, r := range in {
			p := strings.ToLower(strings.TrimSpace(r.Pattern))
			if p == "" || seen[p] {
				continue
			}
			a := r.Action
			if a != RuleAllow && a != RuleAsk && a != RuleDeny {
				a = RuleAsk
			}
			seen[p] = true
			out = append(out, DomainRule{Pattern: p, Action: a})
		}
		return out
	}
	cfg.ExecuteRules = clean(cfg.ExecuteRules)
	cfg.DownloadRules = clean(cfg.DownloadRules)

	rs.mu.Lock()
	rs.cfg = cfg
	path := rs.path
	rs.mu.Unlock()
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(path, append(b, '\n'), 0o600)
}

func (rs *rulesStore) AddPermanentAllow(hostKey string) {
	hostKey = strings.ToLower(strings.TrimSpace(hostKey))
	if hostKey == "" {
		return
	}
	cfg := rs.Get()
	updated := false
	for i := range cfg.ExecuteRules {
		if strings.EqualFold(cfg.ExecuteRules[i].Pattern, hostKey) {
			cfg.ExecuteRules[i].Action = RuleAllow
			updated = true
			break
		}
	}
	if !updated {
		cfg.ExecuteRules = append(cfg.ExecuteRules, DomainRule{Pattern: hostKey, Action: RuleAllow})
	}
	_ = rs.Set(cfg)
}

func (rs *rulesStore) GrantSession(sessionID, hostKey string) {
	if sessionID == "" || hostKey == "" {
		return
	}
	rs.mu.Lock()
	if rs.sessionGrants[sessionID] == nil {
		rs.sessionGrants[sessionID] = map[string]bool{}
	}
	rs.sessionGrants[sessionID][strings.ToLower(hostKey)] = true
	rs.mu.Unlock()
}

func (rs *rulesStore) HasSessionGrant(sessionID, hostKey string) bool {
	if sessionID == "" || hostKey == "" {
		return false
	}
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.sessionGrants[sessionID][strings.ToLower(hostKey)]
}

func (rs *rulesStore) RecordVisited(agentID, rawURL string) {
	origin := originOf(rawURL)
	if agentID == "" || origin == "" {
		return
	}
	rs.mu.Lock()
	if rs.visited[agentID] == nil {
		rs.visited[agentID] = map[string]bool{}
	}
	rs.visited[agentID][origin] = true
	rs.mu.Unlock()
}

func (rs *rulesStore) RecordBlocked(agentID, rawURL string) {
	origin := originOf(rawURL)
	if agentID == "" || origin == "" {
		return
	}
	rs.mu.Lock()
	if rs.blocked[agentID] == nil {
		rs.blocked[agentID] = map[string]bool{}
	}
	rs.blocked[agentID][origin] = true
	rs.mu.Unlock()
}

func (rs *rulesStore) ResetFacts(agentID string) {
	rs.mu.Lock()
	delete(rs.visited, agentID)
	delete(rs.blocked, agentID)
	rs.mu.Unlock()
}

func (rs *rulesStore) Facts(agentID string) HostFacts {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	var out HostFacts
	for o := range rs.visited[agentID] {
		out.Visited = append(out.Visited, o)
	}
	for o := range rs.blocked[agentID] {
		out.Blocked = append(out.Blocked, o)
	}
	sort.Strings(out.Visited)
	sort.Strings(out.Blocked)
	return out
}

func originOf(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + strings.ToLower(u.Host)
}

func isLoopbackHost(hostname string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.Trim(strings.TrimSpace(hostname), "[]"), "."))
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// hostKeyOf returns the canonical matching key for u: loopback hosts preserve
// their port ("localhost:3000" vs "localhost:8080", "[::1]:3000") for strict
// port isolation; standard internet hosts use lowercase hostname.
func hostKeyOf(u *url.URL) string {
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if isLoopbackHost(h) {
		p := u.Port()
		if p == "" {
			if strings.EqualFold(u.Scheme, "https") {
				p = "443"
			} else {
				p = "80"
			}
		}
		return net.JoinHostPort(h, p)
	}
	return h
}

// matchDomainPattern matches a hostKey against pattern.
//   - Loopback rules ("localhost:3000") match strictly by host+port.
//   - Standard rules ("example.com" or "*.example.com" / ".example.com") match
//     the exact domain and (when wildcarded or standard domain) subdomains.
func matchDomainPattern(pattern, hostKey string) bool {
	p := strings.ToLower(strings.TrimSpace(pattern))
	h := strings.ToLower(strings.TrimSpace(hostKey))
	if p == "" || h == "" {
		return false
	}
	if p == "*" {
		return true
	}
	if strings.Contains(h, ":") {
		// Loopback host with port: strict exact match required!
		return p == h
	}
	sub := strings.HasPrefix(p, "*.") || strings.HasPrefix(p, ".")
	p = strings.TrimPrefix(strings.TrimPrefix(p, "*"), ".")
	if p == "" {
		return false
	}
	if h == p {
		return true
	}
	if sub && strings.HasSuffix(h, "."+p) {
		return true
	}
	return false
}

// Evaluate determines the policy action for navigating to rawURL.
func (rs *rulesStore) Evaluate(sessionID, rawURL string) (RuleAction, string) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return RuleAllow, ""
	}
	key := hostKeyOf(u)
	if rs.HasSessionGrant(sessionID, key) {
		return RuleAllow, key
	}
	rs.mu.Lock()
	cfg := rs.cfg
	rs.mu.Unlock()

	// Precedence: explicit deny > explicit allow > explicit ask > mode default.
	var matched RuleAction
	for _, r := range cfg.ExecuteRules {
		if !matchDomainPattern(r.Pattern, key) {
			continue
		}
		if r.Action == RuleDeny {
			return RuleDeny, key
		}
		if r.Action == RuleAllow && matched != RuleDeny {
			matched = RuleAllow
		}
		if r.Action == RuleAsk && matched == "" {
			matched = RuleAsk
		}
	}
	if matched != "" {
		return matched, key
	}
	if cfg.Mode == "allowlist" {
		return RuleAsk, key
	}
	return RuleAllow, key
}

// checkDynamicRule enforces Browser Actuation Rules; when a domain requires
// confirmation ("ask"), it opens an interactive in-conversation approval card
// letting the user choose: allow once, allow for this conversation, always
// allow, or deny.
func (t *bt) checkDynamicRule(ctx context.Context, call tools.Call, rawURL string) error {
	if t.rules == nil || rawURL == "" || rawURL == "about:blank" {
		return nil
	}
	sid := ""
	if call.Session != nil {
		sid = call.Session.ID()
	}
	action, key := t.rules.Evaluate(sid, rawURL)
	switch action {
	case RuleAllow:
		return nil
	case RuleDeny:
		t.rules.RecordBlocked(call.Agent, rawURL)
		return fmt.Errorf("access to %s is denied by your Browser Actuation Rules (Settings › Browser)", key)
	case RuleAsk:
		ap, ok := kernel.Lookup[*approval.Service](t.c, approval.ServiceKey)
		if !ok || call.Session == nil {
			t.rules.RecordBlocked(call.Agent, rawURL)
			return fmt.Errorf("access to %s requires approval (add it to your Browser Allowlist in Settings › Browser)", key)
		}
		schema, _ := json.Marshal(map[string]any{
			"type": "object",
			"properties": map[string]any{
				"scope": map[string]any{
					"type":    "string",
					"title":   "放行范围 / Scope",
					"default": "conversation",
					"oneOf": []map[string]string{
						{"const": "once", "title": "仅本次允许"},
						{"const": "conversation", "title": "本对话内允许 " + key},
						{"const": "always", "title": "永久加入白名单"},
					},
				},
			},
			"required": []string{"scope"},
		})
		req := approval.Request{
			CallID:   call.ID + "~nav-" + session.NewID("r"),
			Parent:   call.ID,
			Session:  call.Session.ID(),
			Agent:    call.Agent,
			Tool:     call.Name,
			Category: "browser-nav",
			Summary:  fmt.Sprintf("允许浏览器访问 %s", key),
			Reason:   "Browser Actuation Rules require confirmation before opening " + key,
			Elicit: &approval.Elicitation{
				Server:  key,
				Mode:    "form",
				Message: fmt.Sprintf("Agent 请求在内置浏览器中打开并操作：\n%s\n\n选择放行范围后继续执行，或拒绝本次访问。", safeURL(rawURL)),
				Schema:  schema,
			},
		}
		d := ap.Authorize(ctx, call.Session, req, call.Mode)
		if d.Outcome != approval.OutcomeAllowedOnce {
			t.rules.RecordBlocked(call.Agent, rawURL)
			return fmt.Errorf("user declined browser access to %s", key)
		}
		scope, _ := d.Values["scope"].(string)
		switch scope {
		case "always":
			t.rules.AddPermanentAllow(key)
		case "conversation":
			t.rules.GrantSession(sid, key)
		}
		return nil
	}
	return nil
}
