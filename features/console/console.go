// Package console serves the desktop UI's remaining remote methods: session
// summaries, context breakdown, compact now / new conversation, workspace
// files (INSTRUCTIONS.md, MEMORY.md…), remembered approval choices and
// history, router controls, defaults for new agents, and hosts.
package console

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/compaction"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/router"
	"github.com/hedeqiang/crewbase/features/rules"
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

func lastLine(ss *session.Session) *LastLine {
	evs := ss.Events()
	for i := len(evs) - 1; i >= 0; i-- {
		e := evs[i]
		var text string
		switch e.Type {
		case session.TypeUserMessage:
			var m session.UserMessage
			_ = e.Decode(&m)
			if m.From == "heartbeat" {
				continue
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
				continue
			}
		case session.TypeApprovalAsked:
			var r approval.Request
			_ = e.Decode(&r)
			text = r.Summary
		default:
			continue
		}
		if strings.TrimSpace(text) == "" {
			continue
		}
		if r := []rune(text); len(r) > 140 {
			text = string(r[:140]) + "…"
		}
		return &LastLine{Type: e.Type, Text: text, Agent: e.Agent, Time: e.Time}
	}
	return nil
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
		sessions := kernel.Use[*session.Store](c, session.ServiceKey)
		mobile := []string{"mobile", "im"}
		getAgent := func(r *gateway.Request) (*agent.Agent, error) {
			a, ok := agents.Get(r.Params["id"])
			if !ok {
				return nil, gateway.NotFound()
			}
			return a, nil
		}

		// ---- 改动 (changes.go): what changed in an agent's workspace
		ch := &changes{root: filepath.Join(cfg.Dir, "changes")}
		if cfg.Dir == "" {
			ch.root = filepath.Join(os.TempDir(), "crewbase-changes")
		}
		tools.PreExecute.Use(c, ch.hook)
		changeAPIErr := func(err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return gateway.NotFound()
			}
			return gateway.BadRequest("%v", err)
		}
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/changes", Devices: mobile,
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				v, err := ch.view(ctx, a.ID(), a.Workspace())
				if err != nil {
					return nil, changeAPIErr(err)
				}
				return v, nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/changes/diff", Devices: mobile,
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				rel := r.HTTP.URL.Query().Get("path")
				if _, err := resolveIn(a.Workspace(), rel); err != nil || rel == "" {
					return nil, gateway.BadRequest("bad path")
				}
				d, err := ch.diff(ctx, a.ID(), a.Workspace(), rel)
				if err != nil {
					return nil, changeAPIErr(err)
				}
				return d, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/changes/revert",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				var b struct {
					Path string `json:"path"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				if _, err := resolveIn(a.Workspace(), b.Path); err != nil || b.Path == "" {
					return nil, gateway.BadRequest("bad path")
				}
				if err := ch.undo(ctx, a.ID(), a.Workspace(), b.Path); err != nil {
					return nil, changeAPIErr(err)
				}
				return ch.view(ctx, a.ID(), a.Workspace())
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/changes/accept",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				if inGit(a.Workspace()) {
					return nil, gateway.BadRequest("a git workspace is compared with its last commit: commit to keep the changes")
				}
				if err := ch.accept(a.ID(), a.Workspace()); err != nil {
					return nil, err
				}
				return ch.view(ctx, a.ID(), a.Workspace())
			}})

		// ---- turn snapshots (snapshots.go): what each turn changed, and undo
		snaps := &snapshots{root: filepath.Join(filepath.Dir(ch.root), "snapshots")}
		agentloop.TurnStarted.Listen(c, func(e agentloop.TurnStartEvent) {
			if e.Agent == nil || e.Session == nil {
				return
			}
			if err := snaps.take(e.Agent.ID(), e.Session.ID(), e.Input.ID, e.Agent.Workspace()); err != nil {
				c.Log().Warn("turn snapshot", "agent", e.Agent.ID(), "err", err)
			}
		})
		agentloop.TurnEnded.Listen(c, func(e agentloop.TurnEndEvent) {
			if err := snaps.finish(e.Agent, e.Input.ID); err != nil && !errors.Is(err, os.ErrNotExist) {
				c.Log().Warn("turn snapshot end", "agent", e.Agent, "err", err)
			}
		})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/turns", Devices: mobile,
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				return snaps.summaries(a.ID(), r.HTTP.URL.Query().Get("session")), nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/turns/{turn}", Devices: mobile,
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				tc, err := snaps.turnChanges(a.ID(), r.Params["turn"])
				if err != nil {
					return nil, changeAPIErr(err)
				}
				return tc, nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/turns/{turn}/diff", Devices: mobile,
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				d, err := snaps.turnDiff(a.ID(), r.Params["turn"], r.HTTP.URL.Query().Get("path"))
				if err != nil {
					return nil, changeAPIErr(err)
				}
				return d, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/turns/{turn}/restore",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				if st, _ := a.Status(); st == agent.StatusRunning || st == agent.StatusWaiting {
					return nil, gateway.BadRequest("the agent is working: stop it first")
				}
				sn, err := snaps.get(a.ID(), r.Params["turn"])
				if err != nil {
					return nil, changeAPIErr(err)
				}
				if sn.Workspace != a.Workspace() {
					return nil, gateway.BadRequest("the agent works in another folder now")
				}
				// the workspace as it is now is kept too (not listed), in case
				_ = snaps.take(a.ID(), sn.Session, "before-restore-"+time.Now().UTC().Format("20060102T150405"), sn.Workspace)
				tc, _ := snaps.turnChanges(a.ID(), sn.Turn)
				n, err := snaps.restore(a.ID(), sn)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				// the agent learns it at its next request (its memory of those
				// edits is out of date now)
				if ss, err := sessions.Get(sn.Session); err == nil && n > 0 {
					var paths []string
					for i, f := range tc.Files {
						if i == 20 {
							paths = append(paths, fmt.Sprintf("… %d more", len(tc.Files)-20))
							break
						}
						paths = append(paths, f.Path)
					}
					note := "[undone] The person undid the file changes of one of your earlier turns" +
						" (and of any later turn, for those files): " + strings.Join(paths, ", ") +
						" are back as they were before it; files it created are gone. Read a file again before relying on it."
					_ = a.Inject(ss, note, "undo")
				}
				return map[string]int{"restored": n}, nil
			}})

		// ---- settings (defaults for new agents)
		settingsPath := ""
		if cfg.Dir != "" {
			settingsPath = filepath.Join(cfg.Dir, "settings.json")
		}
		load := func() Settings {
			st := Settings{DefaultMode: agent.ModeSandbox}
			if settingsPath != "" {
				if b, err := os.ReadFile(settingsPath); err == nil {
					_ = json.Unmarshal(b, &st)
				}
			}
			if len(st.DefaultModels) == 0 {
				for _, m := range agents.DefaultModels() {
					st.DefaultModels = append(st.DefaultModels, m.Full())
				}
			}
			return st
		}
		var smu sync.Mutex // serialises read-modify-write of settings.json
		save := func(st Settings) error {
			if settingsPath == "" {
				return nil
			}
			data, _ := json.MarshalIndent(st, "", "  ")
			tmp := settingsPath + ".tmp"
			if err := os.WriteFile(tmp, data, 0o600); err != nil {
				return err
			}
			return os.Rename(tmp, settingsPath)
		}
		apply := func(st Settings) {
			if n, ok := kernel.Lookup[*notify.Service](c, notify.ServiceKey); ok {
				var until time.Time
				if st.DndUntil != "" {
					until, _ = time.Parse(time.RFC3339, st.DndUntil)
				}
				n.SetDoNotDisturb(until)
				if st.Notify != nil {
					n.SetPrefs(*st.Notify)
				} else {
					n.SetPrefs(notify.Prefs{})
				}
			}
			var refs []llm.ModelRef
			for _, s := range st.DefaultModels {
				if ref, err := llm.ParseRef(s); err == nil {
					refs = append(refs, ref)
				}
			}
			if len(refs) > 0 {
				agents.SetDefaultModels(refs)
			}
		}
		apply(load())
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/settings",
			Handle: func(context.Context, *gateway.Request) (any, error) {
				// show the order a new agent really gets: concrete models,
				// providers that are gone left out
				st := load()
				if av := agents.AvailableDefaults(); len(av) > 0 {
					st.DefaultModels = st.DefaultModels[:0]
					for _, m := range av {
						st.DefaultModels = append(st.DefaultModels, m.Full())
					}
				}
				return st, nil
			}})
		g.Handle(c, gateway.Route{Method: "PATCH", Path: "/api/settings",
			Validate: func(r *gateway.Request) error {
				var b Settings
				if err := r.Decode(&b); err != nil {
					return err
				}
				if b.DefaultMode == agent.ModeHost {
					return gateway.BadRequest("host mode cannot be a default")
				}
				if b.DefaultMode != "" && b.DefaultMode != agent.ModeSandbox && b.DefaultMode != agent.ModeAsk && b.DefaultMode != agent.ModeReadOnly {
					return gateway.BadRequest("unknown mode %q", b.DefaultMode)
				}
				for _, m := range b.DefaultModels {
					if _, err := llm.ParseRef(m); err != nil {
						return gateway.BadRequest("%v", err)
					}
				}
				if b.DndUntil != "" {
					if _, err := time.Parse(time.RFC3339, b.DndUntil); err != nil {
						return gateway.BadRequest("dndUntil must be RFC 3339")
					}
				}
				if len([]rune(b.DisplayName)) > 40 {
					return gateway.BadRequest("displayName is too long")
				}
				if b.Notify != nil {
					if err := b.Notify.Validate(); err != nil {
						return gateway.BadRequest("%v", err)
					}
				}
				return nil
			},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				smu.Lock()
				defer smu.Unlock()
				cur := load()
				var b Settings
				_ = r.Decode(&b)
				if b.DefaultMode != "" {
					cur.DefaultMode = b.DefaultMode
				}
				if b.DefaultModels != nil {
					cur.DefaultModels = b.DefaultModels
				}
				var raw map[string]json.RawMessage
				_ = json.Unmarshal(r.Body, &raw)
				if _, ok := raw["displayName"]; ok {
					cur.DisplayName = strings.TrimSpace(b.DisplayName)
				}
				if _, ok := raw["dndUntil"]; ok {
					cur.DndUntil = b.DndUntil
				}
				if _, ok := raw["notify"]; ok {
					cur.Notify = b.Notify
				}
				if err := save(cur); err != nil {
					return nil, err
				}
				apply(cur)
				return cur, nil
			}})

		// ---- notifications (settings › 通知)
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/notify",
			Handle: func(context.Context, *gateway.Request) (any, error) {
				n, ok := kernel.Lookup[*notify.Service](c, notify.ServiceKey)
				if !ok {
					return nil, gateway.NotFound()
				}
				chans := n.Channels()
				matrix := map[string]map[string]bool{}
				for _, k := range notify.Kinds {
					matrix[k] = map[string]bool{}
					for _, ch := range chans {
						matrix[k][ch] = n.Enabled(k, ch)
					}
				}
				var dnd string
				if t := n.DoNotDisturb(); !t.IsZero() {
					dnd = t.Format(time.RFC3339)
				}
				return map[string]any{
					"kinds": notify.Kinds, "channels": chans, "matrix": matrix,
					"quiet": n.Prefs().Quiet, "quietNow": n.Quiet(), "dndUntil": dnd,
				}, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/notify/test",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Channel string `json:"channel"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				n, ok := kernel.Lookup[*notify.Service](c, notify.ServiceKey)
				if !ok {
					return nil, gateway.NotFound()
				}
				if err := n.SendTo(ctx, b.Channel, notify.Notification{Kind: notify.KindBrief, Title: "Crewbase 测试通知", Body: "如果你看到这条消息，说明这个渠道可以收到通知。"}); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				return map[string]any{"ok": true}, nil
			}})

		// ---- session summaries
		// visibleTo: what the caller may see (teams; everything without them)
		visibleTo := func(r *gateway.Request) func(string) bool {
			if acc, ok := kernel.Lookup[interface{ Session(deviceID, id string) bool }](c, "access"); ok {
				return func(id string) bool { return acc.Session(r.DeviceID, id) }
			}
			return func(string) bool { return true }
		}
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/search", Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var list []*session.Session
				for _, m := range sessions.List() {
					if ss, err := sessions.Get(m.ID); err == nil {
						list = append(list, ss)
					}
				}
				return map[string]any{"hits": searchSessions(list, r.HTTP.URL.Query().Get("q"), visibleTo(r))}, nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/sessions/summary", Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				out := []SessionSummary{}
				visible := visibleTo(r)
				for _, m := range sessions.List() {
					if !visible(m.ID) {
						continue
					}
					ss, err := sessions.Get(m.ID)
					if err != nil {
						continue
					}
					if m.Kind == "channel" {
						if e, ok := ss.Last("channel/state"); ok {
							var st map[string]string
							if e.Decode(&st) == nil && st["state"] == "deleted" {
								continue
							}
						}
					}
					evs := ss.Events()
					sum := SessionSummary{Meta: m, Updated: m.Created, Last: lastLine(ss), Events: int64(len(evs)), Read: readSeq(ss)}
					sum.Unread = unread(ss, sum.Read)
					if n := len(evs); n > 0 {
						sum.Updated = evs[n-1].Time
					}
					out = append(out, sum)
				}
				sort.Slice(out, func(i, j int) bool { return out[i].Updated.After(out[j].Updated) })
				return map[string]any{"sessions": out}, nil
			}})

		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/sessions/{id}/read", Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				ss, err := sessions.Get(r.Params["id"])
				if err != nil {
					return nil, gateway.NotFound()
				}
				var b struct {
					Seq int64 `json:"seq"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				if b.Seq <= 0 {
					b.Seq = int64(len(ss.Events()))
				}
				return map[string]int64{"read": markRead(ss, b.Seq)}, nil
			}})

		// ---- context / compaction / new conversation
		compactor := func() (*compaction.Service, error) {
			cs, ok := kernel.Lookup[*compaction.Service](c, agentloop.CompactionKey)
			if !ok {
				return nil, gateway.Conflict("compaction is not enabled")
			}
			return cs, nil
		}
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/context",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				cs, err := compactor()
				if err != nil {
					return nil, err
				}
				return cs.Usage(a.ID(), r.HTTP.URL.Query().Get("session"))
			}})
		// one block of the context map: its content, redacted and capped
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/context/item",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				cs, err := compactor()
				if err != nil {
					return nil, err
				}
				q := r.HTTP.URL.Query()
				if q.Get("id") == "" {
					return nil, gateway.BadRequest("id is required")
				}
				it, err := cs.Item(a.ID(), q.Get("session"), q.Get("id"))
				if err != nil {
					return nil, &gateway.Error{Status: 404, Code: "not_found", Message: err.Error()}
				}
				return it, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/compact",
			Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				cs, err := compactor()
				if err != nil {
					return nil, err
				}
				var b struct {
					Session string `json:"session"`
				}
				_ = r.Decode(&b)
				res, err := cs.CompactNow(context.WithoutCancel(ctx), a.ID(), b.Session)
				if err != nil {
					return nil, gateway.Conflict("%v", err)
				}
				return res, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/agents/{id}/sessions",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				if cs, ok := kernel.Lookup[*compaction.Service](c, agentloop.CompactionKey); ok {
					ss, err := cs.NewConversation(a)
					if err != nil {
						return nil, err
					}
					return ss.Meta(), nil
				}
				sp := a.Spec()
				ss, err := sessions.Create(session.Meta{Kind: "agent", Title: sp.Name, Agents: []string{sp.ID}, Folder: sp.Folder})
				if err != nil {
					return nil, err
				}
				if err := a.SetSession(ss.ID()); err != nil {
					return nil, err
				}
				return ss.Meta(), nil
			}})

		registerDirs(c, g)

		// ---- workspace files
		type entry struct {
			Name     string    `json:"name"`
			Dir      bool      `json:"dir"`
			Size     int64     `json:"size"`
			Modified time.Time `json:"modified"`
			// Index: a folder with an index.html (the files panel offers 预览)
			Index bool `json:"index,omitempty"`
			// Project: a folder with a package.json (a Vite / React / Vue app
			// that runs through its dev server, not as plain files)
			Project bool `json:"project,omitempty"`
		}
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/files",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				p, err := resolveIn(a.Workspace(), r.HTTP.URL.Query().Get("path"))
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				des, err := os.ReadDir(p)
				if err != nil {
					return nil, gateway.NotFound()
				}
				out := []entry{}
				for _, d := range des {
					if d.Name() == "agent.json" || d.Name() == "browser" || d.Name() == ".remote" || d.Name() == ".git" || d.Name() == ".DS_Store" {
						continue // internal (agent.json: spec of older versions, migrated out at start)
					}
					info, err := d.Info()
					if err != nil {
						continue
					}
					e := entry{Name: d.Name(), Dir: d.IsDir(), Size: info.Size(), Modified: info.ModTime()}
					if e.Dir {
						if fi, err := os.Stat(filepath.Join(p, d.Name(), "index.html")); err == nil && fi.Mode().IsRegular() {
							e.Index = true
						}
						if fi, err := os.Stat(filepath.Join(p, d.Name(), "package.json")); err == nil && fi.Mode().IsRegular() {
							e.Project = true
						}
					}
					out = append(out, e)
				}
				sort.Slice(out, func(i, j int) bool {
					if out[i].Dir != out[j].Dir {
						return out[i].Dir
					}
					return out[i].Name < out[j].Name
				})
				return map[string]any{"entries": out}, nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/files/search",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				rootDir := a.Workspace()
				q := strings.ToLower(strings.TrimSpace(r.HTTP.URL.Query().Get("q")))
				limit := 24
				if s := r.HTTP.URL.Query().Get("limit"); s != "" {
					if n, err := strconv.Atoi(s); err == nil && n > 0 && n <= 100 {
						limit = n
					}
				}
				type fileHit struct {
					Path     string    `json:"path"`
					Name     string    `json:"name"`
					Size     int64     `json:"size"`
					Modified time.Time `json:"modified"`
					rank     int
				}
				skipDirs := map[string]bool{
					".git": true, "node_modules": true, "dist": true, "build": true,
					"target": true, ".venv": true, "__pycache__": true, ".next": true,
					".cache": true, "vendor": true, ".remote": true, "browser": true,
				}
				var hits []fileHit
				visited := 0
				const maxWalk = 4000
				_ = filepath.WalkDir(rootDir, func(p string, d fs.DirEntry, walkErr error) error {
					if walkErr != nil {
						return nil
					}
					if p == rootDir {
						return nil
					}
					name := d.Name()
					if d.IsDir() {
						if skipDirs[name] {
							return filepath.SkipDir
						}
						return nil
					}
					if name == "agent.json" || name == ".DS_Store" {
						return nil
					}
					visited++
					if visited > maxWalk {
						return fs.SkipAll
					}
					rel, err := filepath.Rel(rootDir, p)
					if err != nil {
						return nil
					}
					rel = filepath.ToSlash(rel)
					rank := 3
					if q != "" {
						lname := strings.ToLower(name)
						lrel := strings.ToLower(rel)
						switch {
						case lname == q:
							rank = 0
						case strings.HasPrefix(lname, q):
							rank = 1
						case strings.Contains(lname, q):
							rank = 2
						case strings.Contains(lrel, q):
							rank = 3
						default:
							return nil
						}
					}
					info, err := d.Info()
					if err != nil {
						return nil
					}
					hits = append(hits, fileHit{Path: rel, Name: name, Size: info.Size(), Modified: info.ModTime(), rank: rank})
					return nil
				})
				sort.Slice(hits, func(i, j int) bool {
					if hits[i].rank != hits[j].rank {
						return hits[i].rank < hits[j].rank
					}
					if q == "" && !hits[i].Modified.Equal(hits[j].Modified) {
						return hits[i].Modified.After(hits[j].Modified)
					}
					return hits[i].Path < hits[j].Path
				})
				if len(hits) > limit {
					hits = hits[:limit]
				}
				return map[string]any{"files": hits}, nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/agents/{id}/file",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				rel := r.HTTP.URL.Query().Get("path")
				p, err := resolveIn(a.Workspace(), rel)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				info, err := os.Stat(p)
				if err != nil || info.IsDir() {
					return nil, gateway.NotFound()
				}
				if info.Size() > maxFileBytes {
					return map[string]any{"path": rel, "size": info.Size(), "tooLarge": true}, nil
				}
				b, err := os.ReadFile(p)
				if err != nil {
					return nil, err
				}
				return map[string]any{"path": rel, "size": info.Size(), "content": string(b), "binary": !utf8ish(b)}, nil
			}})
		g.Handle(c, gateway.Route{Method: "PUT", Path: "/api/agents/{id}/file",
			Validate: func(r *gateway.Request) error {
				var b struct {
					Path    string `json:"path"`
					Content string `json:"content"`
				}
				if err := r.Decode(&b); err != nil {
					return err
				}
				if b.Path == "" || len(b.Content) > maxFileBytes {
					return gateway.BadRequest("path is required and content must be under 1 MiB")
				}
				return nil
			},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				a, err := getAgent(r)
				if err != nil {
					return nil, err
				}
				var b struct {
					Path    string `json:"path"`
					Content string `json:"content"`
				}
				_ = r.Decode(&b)
				p, err := resolveIn(a.Workspace(), b.Path)
				if err != nil {
					return nil, gateway.BadRequest("%v", err)
				}
				rootReal, err := filepath.EvalSymlinks(a.Workspace())
				if err != nil {
					return nil, err
				}
				relPath, err := filepath.Rel(rootReal, p)
				if err != nil || relPath == "." || relPath == ".." || strings.HasPrefix(relPath, ".."+string(filepath.Separator)) {
					return nil, gateway.BadRequest("path is outside the workspace")
				}
				root, err := os.OpenRoot(rootReal)
				if err != nil {
					return nil, err
				}
				defer root.Close()
				if dir := filepath.Dir(relPath); dir != "." {
					if err := root.MkdirAll(dir, 0o755); err != nil {
						return nil, err
					}
				}
				var rnd [8]byte
				if _, err := rand.Read(rnd[:]); err != nil {
					return nil, err
				}
				tmpRel := filepath.Join(filepath.Dir(relPath), "."+filepath.Base(relPath)+".crewbase-tmp-"+hex.EncodeToString(rnd[:]))
				f, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
				if err != nil {
					return nil, err
				}
				ok := false
				defer func() {
					if !ok {
						_ = root.Remove(tmpRel)
					}
				}()
				if _, err := f.WriteString(b.Content); err != nil {
					_ = f.Close()
					return nil, err
				}
				if err := f.Sync(); err != nil {
					_ = f.Close()
					return nil, err
				}
				if err := f.Close(); err != nil {
					return nil, err
				}
				if err := root.Rename(tmpRel, relPath); err != nil {
					return nil, err
				}
				ok = true
				return map[string]any{"path": b.Path, "size": len(b.Content)}, nil
			}})

		// ---- approvals: remembered choices and history
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/approvals/remembered",
			Handle: func(context.Context, *gateway.Request) (any, error) {
				e, ok := kernel.Lookup[*rules.Engine](c, rules.ServiceKey)
				if !ok {
					return map[string]any{"remembered": []any{}}, nil
				}
				list := e.Remembered()
				if list == nil {
					list = []rules.Choice{}
				}
				return map[string]any{"remembered": list}, nil
			}})
		g.Handle(c, gateway.Route{Method: "DELETE", Path: "/api/approvals/remembered/{agent}/{category}",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				e, ok := kernel.Lookup[*rules.Engine](c, rules.ServiceKey)
				if !ok {
					return nil, gateway.NotFound()
				}
				if err := e.Revoke(r.Params["agent"], r.Params["category"]); err != nil {
					return nil, gateway.NotFound()
				}
				return nil, nil
			}})
		type historyItem struct {
			approval.Request
			Decision *approval.Decision `json:"decision,omitempty"`
			Decided  time.Time          `json:"decided,omitzero"`
		}
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/approvals/history", Devices: mobile,
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				limit, _ := strconv.Atoi(r.HTTP.URL.Query().Get("limit"))
				if limit <= 0 || limit > 500 {
					limit = 100
				}
				var items []historyItem
				see := visibleTo(r)
				for _, m := range sessions.List() {
					// what this person may see (other teams' and people's chats are not)
					if !see(m.ID) {
						continue
					}
					ss, err := sessions.Get(m.ID)
					if err != nil {
						continue
					}
					asked := map[string]int{}
					for _, e := range ss.Events() {
						switch e.Type {
						case session.TypeApprovalAsked:
							var req approval.Request
							if e.Decode(&req) == nil {
								asked[req.CallID] = len(items)
								items = append(items, historyItem{Request: req})
							}
						case session.TypeApprovalDecided:
							var d approval.DecidedData
							if e.Decode(&d) == nil {
								if i, ok := asked[d.CallID]; ok {
									dec := d.Decision
									items[i].Decision, items[i].Decided = &dec, e.Time
								}
							}
						}
					}
				}
				sort.Slice(items, func(i, j int) bool { return items[i].Asked.After(items[j].Asked) })
				if len(items) > limit {
					items = items[:limit]
				}
				if items == nil {
					items = []historyItem{}
				}
				return map[string]any{"history": items}, nil
			}})

		// ---- router controls
		getRouter := func() (*router.Router, error) {
			rt, ok := kernel.Lookup[agentloop.Router](c, agentloop.RouterKey)
			if !ok {
				return nil, gateway.Conflict("router is not enabled")
			}
			r, ok := rt.(*router.Router)
			if !ok {
				return nil, gateway.Conflict("router does not support this")
			}
			return r, nil
		}
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/models/reset",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				rt, err := getRouter()
				if err != nil {
					return nil, err
				}
				var b struct {
					Model string `json:"model"`
				}
				if err := r.Decode(&b); err != nil {
					return nil, err
				}
				if ref, err := llm.ParseRef(b.Model); err == nil {
					b.Model = ref.String()
				}
				rt.Reset(b.Model)
				return nil, nil
			}})
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/router/routes",
			Handle: func(context.Context, *gateway.Request) (any, error) {
				rt, err := getRouter()
				if err != nil {
					return nil, err
				}
				routes := rt.Routes()
				if routes == nil {
					routes = []router.Route{}
				}
				// the model each task goes to now (the first usable rule):
				// background jobs (titles, briefs, summaries) say what they use
				inUse := map[string]string{}
				for _, k := range router.Tasks {
					if ref, ok := rt.RouteFor(k); ok {
						inUse[k] = ref.String()
					}
				}
				return map[string]any{"routes": routes, "tasks": router.Tasks, "inUse": inUse}, nil
			}})
		g.Handle(c, gateway.Route{Method: "PUT", Path: "/api/router/routes",
			Validate: func(r *gateway.Request) error {
				var b struct {
					Routes []router.Route `json:"routes"`
				}
				if err := r.Decode(&b); err != nil {
					return err
				}
				for _, rt := range b.Routes {
					if _, err := llm.ParseRef(rt.Model); err != nil {
						return gateway.BadRequest("%v", err)
					}
				}
				return nil
			},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				rt, err := getRouter()
				if err != nil {
					return nil, err
				}
				var b struct {
					Routes []router.Route `json:"routes"`
				}
				_ = r.Decode(&b)
				for _, x := range b.Routes {
					if _, err := llm.ParseRef(x.Model); err != nil || x.Task == "" {
						return nil, gateway.BadRequest("bad route %q → %q", x.Task, x.Model)
					}
				}
				if err := rt.SaveRoutes(b.Routes); err != nil {
					return nil, fmt.Errorf("save routes: %w", err)
				}
				return map[string]any{"routes": rt.Routes()}, nil
			}})

		// ---- folders: a folder is the `folder` of agents and sessions.
		// Renaming moves every member; deleting dissolves the folder (its
		// agents and channels move to the top level, nothing is deleted).
		moveFolder := func(from, to string) int {
			n := 0
			for _, a := range agents.List() {
				if a.Spec().Folder == from {
					_ = a.Update(func(s *agent.Spec) { s.Folder = to })
					n++
				}
			}
			for _, m := range sessions.List() {
				if m.Folder != from || m.Kind == "agent" {
					continue
				}
				if ss, err := sessions.Get(m.ID); err == nil {
					_ = ss.UpdateMeta(func(mm *session.Meta) { mm.Folder = to })
					n++
				}
			}
			return n
		}
		folderName := func(raw string) (string, error) {
			n := strings.TrimSpace(raw)
			if n == "" || len([]rune(n)) > 60 || strings.ContainsAny(n, "/\\") {
				return "", gateway.BadRequest("a folder name is required (at most 60 characters, no slashes)")
			}
			return n, nil
		}
		// setSaved edits the saved folder list under smu.
		setSaved := func(f func([]string) []string) error {
			smu.Lock()
			defer smu.Unlock()
			cur := load()
			cur.Folders = f(cur.Folders)
			return save(cur)
		}
		hasSaved := func(name string) bool { return slices.Contains(load().Folders, name) }
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/folders", Devices: mobile,
			Handle: func(context.Context, *gateway.Request) (any, error) {
				type folder struct {
					Name  string `json:"name"`
					Count int    `json:"count"`
				}
				counts := map[string]int{}
				for _, n := range load().Folders {
					counts[n] += 0
				}
				for _, a := range agents.List() {
					if f := a.Spec().Folder; f != "" {
						counts[f]++
					}
				}
				for _, m := range sessions.List() {
					if m.Folder != "" && m.Kind != "agent" && !m.Deleted {
						counts[m.Folder]++
					}
				}
				out := []folder{}
				for n, k := range counts {
					out = append(out, folder{n, k})
				}
				sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
				return map[string]any{"folders": out}, nil
			}})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/folders",
			Validate: func(r *gateway.Request) error {
				var b struct {
					Name string `json:"name"`
				}
				if err := r.Decode(&b); err != nil {
					return err
				}
				_, err := folderName(b.Name)
				return err
			},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Name string `json:"name"`
				}
				_ = r.Decode(&b)
				name, _ := folderName(b.Name)
				err := setSaved(func(fs []string) []string {
					if slices.Contains(fs, name) {
						return fs
					}
					return append(fs, name)
				})
				if err != nil {
					return nil, err
				}
				return map[string]any{"name": name}, nil
			}})
		g.Handle(c, gateway.Route{Method: "PATCH", Path: "/api/folders/{name}",
			Validate: func(r *gateway.Request) error {
				var b struct {
					Name string `json:"name"`
				}
				if err := r.Decode(&b); err != nil {
					return err
				}
				_, err := folderName(b.Name)
				return err
			},
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var b struct {
					Name string `json:"name"`
				}
				_ = r.Decode(&b)
				from := r.Params["name"]
				to, _ := folderName(b.Name)
				saved := hasSaved(from)
				n := moveFolder(from, to)
				if n == 0 && !saved {
					return nil, gateway.NotFound()
				}
				if err := setSaved(func(fs []string) []string {
					out := slices.DeleteFunc(slices.Clone(fs), func(x string) bool { return x == from || x == to })
					if saved {
						out = append(out, to)
					}
					return out
				}); err != nil {
					return nil, err
				}
				return map[string]any{"moved": n}, nil
			}})
		g.Handle(c, gateway.Route{Method: "DELETE", Path: "/api/folders/{name}",
			Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				name := r.Params["name"]
				saved := hasSaved(name)
				n := moveFolder(name, "")
				if n == 0 && !saved {
					return nil, gateway.NotFound()
				}
				if saved {
					if err := setSaved(func(fs []string) []string {
						return slices.DeleteFunc(slices.Clone(fs), func(x string) bool { return x == name })
					}); err != nil {
						return nil, err
					}
				}
				return map[string]any{"moved": n}, nil
			}})

		// ---- updates (crewd in a browser / server; the desktop app has its own)
		up := &updates{enabled: cfg.UpdateCheck == nil || *cfg.UpdateCheck, client: &http.Client{}}
		c.Go(up.run)
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/updates", Devices: mobile,
			Handle: func(context.Context, *gateway.Request) (any, error) { return up.get(), nil }})
		g.Handle(c, gateway.Route{Method: "POST", Path: "/api/updates/check",
			Handle: func(ctx context.Context, _ *gateway.Request) (any, error) { return up.check(ctx), nil }})

		// ---- system info (profile menu, about)
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/system", Devices: mobile,
			Handle: func(context.Context, *gateway.Request) (any, error) {
				name, _ := os.Hostname()
				return map[string]any{
					"version": kernel.Version, "startedAt": kernel.StartedAt, "hostname": name,
					"os": runtime.GOOS, "arch": runtime.GOARCH, "dataDir": agents.Root(),
				}, nil
			}})

		// ---- hosts (remote hosts arrive with Phase 3)
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/hosts", Devices: mobile,
			Handle: func(context.Context, *gateway.Request) (any, error) {
				name, _ := os.Hostname()
				return map[string]any{"hosts": []map[string]any{{
					"id": "local", "name": name, "online": true, "os": runtime.GOOS, "arch": runtime.GOARCH,
					"latencyMs": 0, "allowHost": true, "local": true,
				}}}, nil
			}})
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
