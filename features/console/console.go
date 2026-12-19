// Package console serves the desktop UI's remaining remote methods: session
// summaries, context breakdown, compact now / new conversation, workspace
// files (INSTRUCTIONS.md, MEMORY.md…), remembered approval choices and
// history, router controls, defaults for new agents, and hosts.
//
// Apply only wires things up: the handlers are methods on handlers, grouped
// by domain (console_changes.go, console_settings.go, console_sessions.go,
// console_files.go, console_approvals.go, console_router.go,
// console_system.go), and routes lists them in registration order.
package console

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

// SessionSummary is one row of the session list.
type SessionSummary struct {
	session.Meta
	Updated time.Time `json:"updated"`
	Last    *LastLine `json:"last,omitempty"`
	Events  int64     `json:"events"`
	// Read: the last event seen; Unread: replies after it (unread.go).
	Read   int64 `json:"read"`
	Unread int   `json:"unread,omitempty"`
}

// LastLine is the latest visible line of a session.
type LastLine struct {
	Type  string    `json:"type"`
	Text  string    `json:"text"`
	Agent string    `json:"agent,omitempty"`
	Time  time.Time `json:"time"`
}

// lastLine is the latest visible line of ss.
func lastLine(ss *session.Session) *LastLine {
	for e := range ss.Backward() {
		if l := lineOf(e); l != nil {
			return l
		}
	}
	return nil
}

// lineOf is e as a line of the session list, or nil when e is not one (not
// a message, a heartbeat, nothing to show).
func lineOf(e session.Event) *LastLine {
	var text string
	switch e.Type {
	case session.TypeUserMessage:
		var m session.UserMessage
		_ = e.Decode(&m)
		if m.From == "heartbeat" {
			return nil
		}
		text = m.Text
		if strings.TrimSpace(text) == "" && len(m.Attachments) > 0 {
			names := make([]string, len(m.Attachments))
			for i, at := range m.Attachments {
				names[i] = at.Name
			}
			text = "📎 " + strings.Join(names, "、")
		}
	case session.TypeAssistantMessage:
		var m session.AssistantMessage
		_ = e.Decode(&m)
		text = m.Message.Text()
		if isQuietHeartbeatText(text) {
			return nil
		}
	case session.TypeApprovalAsked:
		var r approval.Request
		if e.Decode(&r) != nil || r.DesktopOnly {
			return nil
		}
		text = r.Summary
	default:
		return nil
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if r := []rune(text); len(r) > 140 {
		text = string(r[:140]) + "…"
	}
	return &LastLine{Type: e.Type, Text: text, Agent: e.Agent, Time: e.Time}
}

// Settings are user defaults (settings › general / routing).
type Settings struct {
	DefaultMode   string   `json:"defaultMode"`
	DefaultModels []string `json:"defaultModels"`
	// DisplayName is how the person is shown (default "你").
	DisplayName string `json:"displayName,omitempty"`
	// DndUntil (RFC 3339) suppresses non-urgent notifications; "" = off.
	DndUntil string `json:"dndUntil,omitempty"`
	// Notify holds the event × channel choices and quiet hours.
	Notify *notify.Prefs `json:"notify,omitempty"`
	// Folders created from the list (＋ › 新建文件夹); a folder also exists
	// while any agent or channel is in it, so this mainly keeps empty ones.
	Folders []string `json:"folders,omitempty"`
	// PromptSuggestions: predict the person's next message after a turn
	// (features/suggest); nil = on.
	PromptSuggestions *bool `json:"promptSuggestions,omitempty"`
}

// realPath resolves symlinks in p; for a path that does not exist yet it
// resolves the deepest existing ancestor and appends the remaining segments.
func realPath(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	parent := filepath.Dir(p)
	if parent == p {
		return p
	}
	return filepath.Join(realPath(parent), filepath.Base(p))
}

// resolveIn returns an absolute path inside root, refusing escapes
// (including through symlinks).
func resolveIn(root, rel string) (string, error) {
	if rel == "" {
		rel = "."
	}
	if filepath.IsAbs(rel) {
		return "", errors.New("path must be relative to the workspace")
	}
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	p := filepath.Join(rootReal, filepath.Clean(rel))
	real := realPath(p)
	if real != rootReal && !strings.HasPrefix(real, rootReal+string(filepath.Separator)) {
		return "", errors.New("path is outside the workspace")
	}
	return real, nil
}

const maxFileBytes = 1 << 20

// handlers holds what the console's handlers use. Optional services
// (notify, compaction, rules, router, access) are looked up through c on
// each request, as they may load after this plugin.
type handlers struct {
	c         *kernel.Context
	agents    *agent.Registry
	sessions  *session.Store
	ch        *changes
	snaps     *snapshots
	settings  *settingsStore
	summaries *summaryCache
	up        *updates
}

// getAgent is the agent named by the {id} path parameter.
func (h *handlers) getAgent(r *gateway.Request) (*agent.Agent, error) {
	a, ok := h.agents.Get(r.Params["id"])
	if !ok {
		return nil, gateway.NotFound()
	}
	return a, nil
}

// changeAPIErr maps a changes / snapshots error to an API error.
func changeAPIErr(err error) error {
	if errors.Is(err, os.ErrNotExist) {
		return gateway.NotFound()
	}
	return gateway.BadRequest("%v", err)
}

// mobile is the device list of routes phones and IM may call too.
var mobile = []string{"mobile", "im"}

// routes is every console route but /api/fs/dirs (dirs.go), in
// registration order.
func (h *handlers) routes() []gateway.Route {
	return []gateway.Route{
		// ---- 改动 (changes.go): what changed in an agent's workspace
		{Method: "GET", Path: "/api/agents/{id}/changes", Devices: mobile, Handle: h.changesView},
		{Method: "GET", Path: "/api/agents/{id}/changes/diff", Devices: mobile, Handle: h.changesDiff},
		{Method: "POST", Path: "/api/agents/{id}/changes/revert", Handle: h.revertChange},
		{Method: "POST", Path: "/api/agents/{id}/changes/accept", Handle: h.acceptChanges},

		// ---- turn snapshots (snapshots.go): what each turn changed, and undo
		{Method: "GET", Path: "/api/agents/{id}/turns", Devices: mobile, Handle: h.listTurns},
		{Method: "GET", Path: "/api/agents/{id}/turns/{turn}", Devices: mobile, Handle: h.getTurn},
		{Method: "GET", Path: "/api/agents/{id}/turns/{turn}/diff", Devices: mobile, Handle: h.getTurnDiff},
		{Method: "POST", Path: "/api/agents/{id}/turns/{turn}/restore", Handle: h.restoreTurn},

		// ---- settings (defaults for new agents)
		{Method: "GET", Path: "/api/settings", Handle: h.getSettings},
		{Method: "PATCH", Path: "/api/settings", Validate: h.validatePatchSettings, Handle: h.patchSettings},

		// ---- notifications (settings › 通知)
		{Method: "GET", Path: "/api/notify", Handle: h.getNotify},
		{Method: "POST", Path: "/api/notify/test", Handle: h.testNotify},

		// ---- session summaries
		{Method: "GET", Path: "/api/search", Devices: mobile, Handle: h.search},
		{Method: "GET", Path: "/api/sessions/summary", Devices: mobile, Handle: h.sessionSummaries},
		{Method: "POST", Path: "/api/sessions/{id}/read", Devices: mobile, Handle: h.markSessionRead},

		// ---- context / compaction / new conversation
		{Method: "GET", Path: "/api/agents/{id}/context", Handle: h.agentContext},
		{Method: "GET", Path: "/api/agents/{id}/context/item", Handle: h.contextItem},
		{Method: "POST", Path: "/api/agents/{id}/compact", Handle: h.compactNow},
		{Method: "POST", Path: "/api/agents/{id}/sessions", Handle: h.newConversation},

		// ---- workspace files
		{Method: "GET", Path: "/api/agents/{id}/files", Handle: h.listFiles},
		{Method: "GET", Path: "/api/agents/{id}/files/search", Handle: h.searchFiles},
		{Method: "GET", Path: "/api/agents/{id}/file", Handle: h.readFile},
		{Method: "PUT", Path: "/api/agents/{id}/file", Validate: h.validateWriteFile, Handle: h.writeFile},

		// ---- approvals: remembered choices and history
		{Method: "GET", Path: "/api/approvals/remembered", Handle: h.listRemembered},
		{Method: "DELETE", Path: "/api/approvals/remembered/{agent}/{category}", Handle: h.forgetRemembered},
		{Method: "GET", Path: "/api/approvals/history", Devices: mobile, Handle: h.approvalHistory},

		// ---- router controls
		{Method: "POST", Path: "/api/models/reset", Handle: h.resetModel},
		{Method: "GET", Path: "/api/router/routes", Handle: h.getRoutes},
		{Method: "PUT", Path: "/api/router/routes", Validate: h.validatePutRoutes, Handle: h.putRoutes},

		// ---- folders: a folder is the `folder` of agents and sessions.
		// Renaming moves every member; deleting dissolves the folder (its
		// agents and channels move to the top level, nothing is deleted).
		{Method: "GET", Path: "/api/folders", Devices: mobile, Handle: h.listFolders},
		{Method: "POST", Path: "/api/folders", Validate: h.validateFolderBody, Handle: h.createFolder},
		{Method: "PATCH", Path: "/api/folders/{name}", Validate: h.validateFolderBody, Handle: h.renameFolder},
		{Method: "DELETE", Path: "/api/folders/{name}", Handle: h.deleteFolder},

		// ---- updates (crewd in a browser / server; the desktop app has its own)
		{Method: "GET", Path: "/api/updates", Devices: mobile, Handle: h.getUpdates},
		{Method: "POST", Path: "/api/updates/check", Handle: h.checkUpdates},

		// ---- system info (profile menu, about)
		{Method: "GET", Path: "/api/system", Devices: mobile, Handle: h.systemInfo},

		// ---- hosts (remote hosts arrive with Phase 3)
		{Method: "GET", Path: "/api/hosts", Devices: mobile, Handle: h.listHosts},
	}
}

// Plugin registers the console API.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/console",
	Inject:      []string{gateway.ServiceKey, agent.ServiceKey, session.ServiceKey},
	Description: "Remote methods backing the desktop UI.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[struct {
			Dir string `json:"dir"`
			// UpdateCheck: daily check for a newer release (default on)
			UpdateCheck *bool `json:"updateCheck"`
		}](c)
		if err != nil {
			return err
		}
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		agents := kernel.Use[*agent.Registry](c, agent.ServiceKey)
		h := &handlers{
			c:         c,
			agents:    agents,
			sessions:  kernel.Use[*session.Store](c, session.ServiceKey),
			ch:        &changes{root: filepath.Join(cfg.Dir, "changes")},
			settings:  &settingsStore{agents: agents},
			summaries: newSummaryCache(),
			up:        &updates{enabled: cfg.UpdateCheck == nil || *cfg.UpdateCheck, client: &http.Client{}},
		}

		// changes.go: what changed in an agent's workspace
		if cfg.Dir == "" {
			h.ch.root = filepath.Join(os.TempDir(), "crewbase-changes")
		}
		tools.PreExecute.Use(c, h.ch.hook)

		// snapshots.go: what each turn changed, and undo
		h.snaps = &snapshots{root: filepath.Join(filepath.Dir(h.ch.root), "snapshots")}
		agentloop.TurnStarted.Listen(c, func(e agentloop.TurnStartEvent) {
			if e.Agent == nil || e.Session == nil {
				return
			}
			if err := h.snaps.take(e.Agent.ID(), e.Session.ID(), e.Input.ID, e.Agent.Workspace()); err != nil {
				c.Log().Warn("turn snapshot", "agent", e.Agent.ID(), "err", err)
			}
		})
		agentloop.TurnEnded.Listen(c, func(e agentloop.TurnEndEvent) {
			if err := h.snaps.finish(e.Agent, e.Input.ID); err != nil && !errors.Is(err, os.ErrNotExist) {
				c.Log().Warn("turn snapshot end", "agent", e.Agent, "err", err)
			}
		})

		// settings (defaults for new agents)
		if cfg.Dir != "" {
			h.settings.path = filepath.Join(cfg.Dir, "settings.json")
		}
		h.applySettings(h.settings.load())
		// features/suggest reads the person's choice before each guess
		if err := c.Provide("console.settings", settingsView{h.settings}); err != nil {
			return err
		}

		for _, rt := range h.routes() {
			g.Handle(c, rt)
		}
		registerDirs(c, g)

		c.Go(h.up.run)
		return nil
	},
})

func utf8ish(b []byte) bool {
	n := len(b)
	if n > 8000 {
		n = 8000
	}
	for _, c := range b[:n] {
		if c == 0 {
			return false
		}
	}
	return true
}
