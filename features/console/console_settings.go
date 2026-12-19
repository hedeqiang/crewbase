package console

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// settingsStore is settings.json: user defaults and saved folders. Without
// a path (no data dir) nothing is kept and load returns the defaults.
type settingsStore struct {
	path   string
	agents *agent.Registry
	mu     sync.Mutex // serialises read-modify-write of settings.json
}

// load reads the settings, filling in the defaults.
func (s *settingsStore) load() Settings {
	st := Settings{DefaultMode: agent.ModeSandbox}
	if s.path != "" {
		if b, err := os.ReadFile(s.path); err == nil {
			_ = json.Unmarshal(b, &st)
		}
	}
	if len(st.DefaultModels) == 0 && s.agents != nil {
		for _, m := range s.agents.DefaultModels() {
			st.DefaultModels = append(st.DefaultModels, m.Full())
		}
	}
	return st
}

// save writes the settings atomically (callers hold mu).
func (s *settingsStore) save(st Settings) error {
	if s.path == "" {
		return nil
	}
	data, _ := json.MarshalIndent(st, "", "  ")
	return atomicfile.WriteFile(s.path, data, 0o600)
}

// settingsView is the settings other plugins read ("console.settings").
type settingsView struct{ s *settingsStore }

// PromptSuggestionsOn reports whether next-message suggestions are on.
func (v settingsView) PromptSuggestionsOn() bool {
	st := v.s.load()
	return st.PromptSuggestions == nil || *st.PromptSuggestions
}

// applySettings hands the settings to the services they configure:
// notifications (do not disturb, preferences) and new agents' models.
func (h *handlers) applySettings(st Settings) {
	if n, ok := kernel.Lookup[*notify.Service](h.c, notify.ServiceKey); ok {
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
		h.agents.SetDefaultModels(refs)
	}
}

// moveFolder moves every agent and channel in folder from to folder to
// ("" = the top level) and returns how many moved.
func (h *handlers) moveFolder(from, to string) int {
	n := 0
	for _, a := range h.agents.List() {
		if a.Spec().Folder == from {
			_ = a.Update(func(s *agent.Spec) { s.Folder = to })
			n++
		}
	}
	for _, m := range h.sessions.List() {
		if m.Folder != from || m.Kind == "agent" {
			continue
		}
		if ss, err := h.sessions.Get(m.ID); err == nil {
			_ = ss.UpdateMeta(func(mm *session.Meta) { mm.Folder = to })
			n++
		}
	}
	return n
}

// folderName checks and trims a folder name.
func folderName(raw string) (string, error) {
	n := strings.TrimSpace(raw)
	if n == "" || len([]rune(n)) > 60 || strings.ContainsAny(n, "/\\") {
		return "", gateway.BadRequest("a folder name is required (at most 60 characters, no slashes)")
	}
	return n, nil
}

// setSaved edits the saved folder list under the settings lock.
func (h *handlers) setSaved(f func([]string) []string) error {
	h.settings.mu.Lock()
	defer h.settings.mu.Unlock()
	cur := h.settings.load()
	cur.Folders = f(cur.Folders)
	return h.settings.save(cur)
}

func (h *handlers) hasSaved(name string) bool {
	return slices.Contains(h.settings.load().Folders, name)
}

// getSettings shows the defaults a new agent really gets.
func (h *handlers) getSettings(context.Context, *gateway.Request) (any, error) {
	// show the order a new agent really gets: concrete models,
	// providers that are gone left out
	st := h.settings.load()
	if av := h.agents.AvailableDefaults(); len(av) > 0 {
		st.DefaultModels = st.DefaultModels[:0]
		for _, m := range av {
			st.DefaultModels = append(st.DefaultModels, m.Full())
		}
	}
	return st, nil
}

// validatePatchSettings checks a settings PATCH.
func (h *handlers) validatePatchSettings(r *gateway.Request) error {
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
}

// patchSettings saves and applies a settings PATCH.
func (h *handlers) patchSettings(_ context.Context, r *gateway.Request) (any, error) {
	h.settings.mu.Lock()
	defer h.settings.mu.Unlock()
	cur := h.settings.load()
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
	if _, ok := raw["promptSuggestions"]; ok {
		cur.PromptSuggestions = b.PromptSuggestions
	}
	if err := h.settings.save(cur); err != nil {
		return nil, err
	}
	h.applySettings(cur)
	return cur, nil
}

// getNotify is the notification matrix (settings › 通知).
func (h *handlers) getNotify(context.Context, *gateway.Request) (any, error) {
	n, ok := kernel.Lookup[*notify.Service](h.c, notify.ServiceKey)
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
}

// testNotify sends a test notification to one channel.
func (h *handlers) testNotify(ctx context.Context, r *gateway.Request) (any, error) {
	var b struct {
		Channel string `json:"channel"`
	}
	if err := r.Decode(&b); err != nil {
		return nil, err
	}
	n, ok := kernel.Lookup[*notify.Service](h.c, notify.ServiceKey)
	if !ok {
		return nil, gateway.NotFound()
	}
	if err := n.SendTo(ctx, b.Channel, notify.Notification{Kind: notify.KindBrief, Title: "Crewbase 测试通知", Body: "如果你看到这条消息，说明这个渠道可以收到通知。"}); err != nil {
		return nil, gateway.BadRequest("%v", err)
	}
	return map[string]any{"ok": true}, nil
}

// listFolders lists folders with how many agents and channels each holds.
func (h *handlers) listFolders(context.Context, *gateway.Request) (any, error) {
	type folder struct {
		Name  string `json:"name"`
		Count int    `json:"count"`
	}
	counts := map[string]int{}
	for _, n := range h.settings.load().Folders {
		counts[n] += 0
	}
	for _, a := range h.agents.List() {
		if f := a.Spec().Folder; f != "" {
			counts[f]++
		}
	}
	for _, m := range h.sessions.List() {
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
}

// validateFolderBody checks the name of a folder being created or renamed.
func (h *handlers) validateFolderBody(r *gateway.Request) error {
	var b struct {
		Name string `json:"name"`
	}
	if err := r.Decode(&b); err != nil {
		return err
	}
	_, err := folderName(b.Name)
	return err
}

// createFolder saves an (empty) folder.
func (h *handlers) createFolder(_ context.Context, r *gateway.Request) (any, error) {
	var b struct {
		Name string `json:"name"`
	}
	_ = r.Decode(&b)
	name, _ := folderName(b.Name)
	err := h.setSaved(func(fs []string) []string {
		if slices.Contains(fs, name) {
			return fs
		}
		return append(fs, name)
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"name": name}, nil
}

// renameFolder moves every member of a folder to a new name.
func (h *handlers) renameFolder(_ context.Context, r *gateway.Request) (any, error) {
	var b struct {
		Name string `json:"name"`
	}
	_ = r.Decode(&b)
	from := r.Params["name"]
	to, _ := folderName(b.Name)
	saved := h.hasSaved(from)
	n := h.moveFolder(from, to)
	if n == 0 && !saved {
		return nil, gateway.NotFound()
	}
	if err := h.setSaved(func(fs []string) []string {
		out := slices.DeleteFunc(slices.Clone(fs), func(x string) bool { return x == from || x == to })
		if saved {
			out = append(out, to)
		}
		return out
	}); err != nil {
		return nil, err
	}
	return map[string]any{"moved": n}, nil
}

// deleteFolder dissolves a folder: its members move to the top level.
func (h *handlers) deleteFolder(_ context.Context, r *gateway.Request) (any, error) {
	name := r.Params["name"]
	saved := h.hasSaved(name)
	n := h.moveFolder(name, "")
	if n == 0 && !saved {
		return nil, gateway.NotFound()
	}
	if saved {
		if err := h.setSaved(func(fs []string) []string {
			return slices.DeleteFunc(slices.Clone(fs), func(x string) bool { return x == name })
		}); err != nil {
			return nil, err
		}
	}
	return map[string]any{"moved": n}, nil
}
