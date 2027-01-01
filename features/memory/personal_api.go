package memory

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agentloop"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/teams"
	"github.com/hedeqiang/crewbase/kernel"
)

// No entry or identity in broadcasts. Each client must fetch its own view.
var personalChanged = kernel.NewEmit[struct{}]("memory/personal-changed")

type personalShelf struct {
	Status   string         `json:"status,omitempty"`
	Primary  bool           `json:"primary,omitempty"`
	Shared   bool           `json:"shared"`
	Agent    string         `json:"agent"`
	Team     string         `json:"team"`
	Name     string         `json:"name"`
	Paused   bool           `json:"paused"`
	Assist   bool           `json:"assist"`
	Revision uint64         `json:"revision"`
	Items    []personalItem `json:"items"`
}

type personalChange struct {
	Due      *time.Time `json:"due"`
	Agent    string     `json:"agent"`
	Action   string     `json:"action"`
	Revision *uint64    `json:"revision"`
	ID       string     `json:"id"`
	Text     string     `json:"text"`
}

// PersonalAPIPlugin exposes only the signed-in person's desktop records.
// A device cannot request another subject, even if it administers the team.
var PersonalAPIPlugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/memory-agent-api",
	Inject:      []string{gateway.ServiceKey, agentloop.PrivateContextKey},
	Optional:    []string{teams.ServiceKey},
	Description: "Manage personal memory, corrections and pending commitments.",
	Apply: func(c *kernel.Context) error {
		g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
		s := kernel.Use[*personalService](c, agentloop.PrivateContextKey)
		personalChanged.Listen(c, func(struct{}) { g.Hub().Publish("memory.changed", map[string]any{"reason": "personal"}) })
		// Chat and the agent panel only need counts. Never load note text
		// into the feed or store these badges in a transcript.
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/memory/personal/summary", Devices: []string{"mobile"}, Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			q := r.HTTP.URL.Query()
			id, sid := q.Get("agent"), q.Get("session")
			if id == "" {
				return nil, gateway.BadRequest("agent is required")
			}
			shelves, err := s.shelves(c, r.DeviceID, id, nil)
			if err != nil {
				return nil, err
			}
			if len(shelves) == 0 {
				return nil, gateway.NotFound()
			}
			shelf := shelves[0]
			turns := make(map[string]int)
			if sid != "" && !shelf.Shared {
				for _, item := range shelf.Items {
					if item.Session == sid {
						turns[item.Input]++
					}
				}
			}
			return map[string]any{"agent": id, "session": sid, "count": len(shelf.Items), "turns": turns, "paused": shelf.Paused, "shared": shelf.Shared}, nil
		}})
		// Only send opaque delivery keys. Details are fetched by the current
		// recipient when they enter the memory page, never sent via broadcast.
		g.Handle(c, gateway.Route{Method: "GET", Path: "/api/memory/personal/due", Handle: func(_ context.Context, r *gateway.Request) (any, error) {
			due := []string{}
			if notifications, ok := kernel.Lookup[*notify.Service](c, notify.ServiceKey); ok && notifications.QuietNow() {
				return due, nil
			}
			shelves, err := s.shelves(c, r.DeviceID, "", nil)
			if err != nil {
				return nil, err
			}
			team := r.HTTP.URL.Query().Get("team")
			now := time.Now()
			for _, shelf := range shelves {
				if shelf.Paused || shelf.Shared || (!shelf.Primary && team != "" && shelf.Team != team) {
					continue
				}
				for _, item := range shelf.Items {
					if item.Due != nil && !item.Due.After(now) {
						due = append(due, item.ID+"/"+item.Due.Format(time.RFC3339Nano))
					}
				}
			}
			return due, nil
		}})
		for _, method := range []string{"GET", "POST"} {
			g.Handle(c, gateway.Route{Method: method, Path: "/api/memory/personal", Devices: []string{"mobile"}, Handle: func(_ context.Context, r *gateway.Request) (any, error) {
				var change *personalChange
				if method == "POST" {
					change = &personalChange{}
					if err := r.Decode(change); err != nil {
						return nil, err
					}
					if change.Agent == "" || change.Revision == nil {
						return nil, gateway.BadRequest("agent and revision are required")
					}
				}
				result, err := s.shelves(c, r.DeviceID, "", change)
				if change != nil && err == nil {
					personalChanged.Emit(c, struct{}{})
				}
				return result, err
			}})
		}
		return nil
	},
})

func (s *personalService) shelves(c *kernel.Context, device, onlyAgent string, change *personalChange) ([]personalShelf, error) {
	ts, ok := kernel.Lookup[*teams.Service](c, teams.ServiceKey)
	who := teams.Who{ID: "owner", HostRole: "owner"}
	if ok {
		who = ts.WhoIs(device)
	} else if device != "" {
		return nil, gateway.NotFound()
	}
	result := []personalShelf{}
	s.mu.Lock()
	defer s.mu.Unlock()
	var changed bool
	for _, a := range s.agents.List() {
		if onlyAgent != "" && a.ID() != onlyAgent {
			continue
		}
		sp := a.Spec()
		if !listable(a) || (ts != nil && (!ts.AgentVisible(who, a) || !ts.CanAct(who, sp.TeamID()))) {
			continue
		}
		key := a.PersonalAudience("desktop", who.ID)
		if key == "" {
			continue
		}
		f, err := s.read(a.ID(), key)
		if err != nil {
			return nil, err
		}
		if change != nil && change.Agent == a.ID() {
			if f.Revision != *change.Revision {
				return nil, gateway.Conflict("memory has changed, refresh and try again")
			}
			if err := applyPersonalChange(&f, *change, time.Now().UTC()); err != nil {
				return nil, err
			}
			if !a.OwnsAudience(key, "desktop") {
				return nil, gateway.Conflict("agent changed")
			}
			if err := s.write(a.ID(), key, f); err != nil {
				s.mark(a.ID(), key, "writeFailed")
				return nil, err
			}
			delete(s.health, shelfKey{a.ID(), key})
			f.Revision++
			changed = true
		}
		shared := s.sharedDesktop(a)
		status := ""
		if !shared && !f.Paused {
			status = s.health[shelfKey{a.ID(), key}].status
		}
		result = append(result, personalShelf{Status: status, Primary: sp.Primary, Shared: shared, Agent: sp.ID, Team: sp.TeamID(), Name: sp.Name, Paused: f.Paused, Assist: f.Assist, Revision: f.Revision, Items: f.Items})
	}
	if change != nil && !changed {
		return nil, gateway.NotFound()
	}
	return result, nil
}

func applyPersonalChange(f *personalFile, x personalChange, now time.Time) error {
	f.Fence = now
	switch x.Action {
	case "enable-assist", "disable-assist":
		f.Assist = x.Action == "enable-assist"
	case "pause", "resume":
		f.Paused = x.Action == "pause"
	case "clear":
		f.Procedures = nil
		f.Items = []personalItem{}
	case "edit", "forget", "done", "snooze":
		i := slices.IndexFunc(f.Items, func(it personalItem) bool { return it.ID == x.ID })
		if i < 0 {
			return gateway.NotFound()
		}
		if x.Action == "done" || x.Action == "snooze" {
			if f.Items[i].Kind != "pending" {
				return gateway.BadRequest("not a pending item")
			}
			if x.Action == "snooze" {
				due := now.Add(24 * time.Hour)
				f.Items[i].Due = &due
				break
			}
		}
		if x.Action == "forget" || x.Action == "done" {
			f.Items = slices.Delete(f.Items, i, i+1)
			break
		}
		text := strings.Join(strings.Fields(x.Text), " ")
		if !safePersonal(text) {
			return gateway.BadRequest("invalid or sensitive memory text")
		}
		for j, it := range f.Items {
			if i != j && strings.EqualFold(it.Text, text) {
				return gateway.Conflict("memory already exists")
			}
		}
		it := &f.Items[i]
		if x.Due != nil {
			if it.Kind != "pending" || !x.Due.After(now) {
				return gateway.BadRequest("choose a future review time for a pending item")
			}
			due := x.Due.UTC()
			it.Due = &due
		}
		it.Text, it.Saved, it.Source = text, now, "edited"
	default:
		return gateway.BadRequest("unknown personal memory action")
	}
	return nil
}
