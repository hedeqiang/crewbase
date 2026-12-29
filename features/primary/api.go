package primary

import (
	"context"
	"encoding/json"
	"time"

	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

type action struct {
	Version  int             `json:"version"`
	Session  string          `json:"session"`
	Language string          `json:"language"`
	Retry    bool            `json:"retry"`
	Action   string          `json:"action"`
	ID       string          `json:"id"`
	Enabled  bool            `json:"enabled"`
	Settings json.RawMessage `json:"settings"`
	Rating   int             `json:"rating"`
}

// PatchSettings merges only the requested fields with the latest persisted
// preferences. Desktop and tool callers share validation and side effects.
func (s *Service) PatchSettings(raw json.RawMessage) (Settings, error) {
	var patch map[string]json.RawMessage
	if json.Unmarshal(raw, &patch) != nil || len(patch) == 0 {
		return Settings{}, gateway.BadRequest("expected a non-empty primary settings object")
	}
	return s.changeSettings(func(v *Settings) error {
		fields := map[string]any{
			"parallel": &v.Parallel, "review": &v.Review, "economy": &v.Economy,
			"tokenLimit": &v.TokenLimit, "autoBrief": &v.AutoBrief, "hour": &v.Hour,
			"allTeams": &v.AllTeams, "restrictPrivateDm": &v.RestrictPrivateDM, "remote": &v.Remote,
		}
		for key, value := range patch {
			dst, ok := fields[key]
			if !ok || string(value) == "null" || json.Unmarshal(value, dst) != nil {
				return gateway.BadRequest("invalid primary setting %q", key)
			}
		}
		return nil
	})
}

func (s *Service) changeSettings(apply func(*Settings) error) (Settings, error) {
	s.delivery.Lock()
	defer s.delivery.Unlock()
	var saved Settings
	var cancelled []string
	err := s.change(func(d *state) error {
		if err := apply(&d.Settings); err != nil {
			return err
		}
		saved = d.Settings
		if !saved.valid() {
			return gateway.BadRequest("invalid settings: parallel 1–8, hour 0–23, tokenLimit 0–1000000000")
		}
		if saved.Remote {
			if s.peer == nil {
				return gateway.BadRequest("remote worker unavailable")
			}
			d.RemoteScope = fingerprint(s.peer)
		} else {
			d.RemoteScope = ""
			cancelled = d.cancelRemote()
		}
		return nil
	})
	if err != nil {
		return Settings{}, err
	}
	if len(cancelled) > 0 {
		s.stopWorkers(cancelled)
	}
	s.notifyChange()
	return saved, nil
}

func (s *Service) update(b action) (any, error) {
	switch b.Action {
	case "settings":
		if _, err := s.PatchSettings(b.Settings); err != nil {
			return nil, err
		}
		return map[string]bool{"ok": true}, nil
	case "result", "report":
		return s.reportAction(b)
	case "introduce", "meet":
		return s.introduce(b)
	case "pair":
		// Old clients can still pair allowlisted users, never enroll a
		// previously unknown identity on a managed private gateway.
		var scope string
		if b.ID != "" {
			gw, ok := kernel.Lookup[interface{ PairingScope() (string, bool) }](s.c, "im."+b.ID)
			if !ok {
				return nil, gateway.BadRequest("gateway unavailable")
			}
			scope, ok = gw.PairingScope()
			if !ok {
				return nil, gateway.BadRequest("gateway is not ready for private pairing")
			}
		}
		code, expires := s.issueCode(b.ID, scope)
		return map[string]any{"code": code, "expiresAt": expires}, nil
	case "dismiss", "snooze":
		if err := s.hideSuggestion(b.ID, b.Action == "dismiss"); err != nil {
			return nil, gateway.Conflict("%v", err)
		}
		return map[string]bool{"ok": true}, nil
	case "composing":
		if b.Session != s.a.Spec().Session {
			return nil, gateway.NotFound()
		}
		s.typingUntil.Store(time.Now().Add(5 * time.Second).UnixMilli())
		return map[string]bool{"ok": true}, nil
	case "stop":
		if err := s.stopMatter(b.ID); err != nil {
			return nil, gateway.Conflict("%v", err)
		}
		return map[string]bool{"ok": true}, nil
	case "brief":
		in, err := s.brief(false)
		if err != nil {
			return nil, gateway.Conflict("%v", err)
		}
		return map[string]string{"input": in.ID}, nil
	}
	var grant string
	if b.Action == "grant" {
		a, ok := s.reg.Get(b.ID)
		if !ok {
			return nil, gateway.NotFound()
		}
		sp := a.Spec()
		if sp.TeamID() == s.a.Spec().TeamID() || sp.Primary || sp.Ephemeral || sp.Kind != "" {
			return nil, gateway.BadRequest("invalid specialist")
		}
		grant = identity(sp)
	}
	err := s.change(func(d *state) error {
		switch b.Action {
		case "grant":
			if b.Enabled {
				d.Grants[b.ID] = grant
			} else {
				delete(d.Grants, b.ID)
			}
		case "unlink":
			for key, l := range d.Links {
				if l.ID == b.ID {
					delete(d.Links, key)
					return nil
				}
			}
			return gateway.NotFound()
		case "rate":
			if b.Rating < -1 || b.Rating > 1 {
				return gateway.BadRequest("invalid rating")
			}
			for i, j := range d.Jobs {
				if j.ID == b.ID {
					d.Jobs[i].Rating = b.Rating
					return nil
				}
			}
			return gateway.NotFound()
		default:
			return gateway.BadRequest("unknown action")
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

var APIPlugin = kernel.Register(kernel.Spec{Name: "@crewbase/primary-api", Inject: []string{Key, gateway.ServiceKey}, Apply: func(c *kernel.Context) error {
	g := kernel.Use[*gateway.Gateway](c, gateway.ServiceKey)
	s := kernel.Use[*Service](c, Key)
	if err := s.registerNode(c, g); err != nil {
		c.Log().Warn("remote worker disabled", "error", err)
	}
	workChanged.Listen(c, func(id string) { g.Hub().Publish("primary.changed", map[string]string{"agent": id}) })
	g.Handle(c, gateway.Route{Method: "GET", Path: "/api/primary", Devices: []string{"mobile"}, Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
		if r.DeviceID != "" {
			acc, ok := kernel.Lookup[interface{ ChatOwner(string) string }](c, "access")
			if !ok || acc.ChatOwner(r.DeviceID) != "" {
				return nil, gateway.NotFound()
			}
		}
		if r.HTTP != nil && r.HTTP.URL.Query().Has("from") {
			return s.today(ctx, r)
		}
		return s.Overview(r.DeviceID == ""), nil
	}})
	g.Handle(c, gateway.Route{Method: "POST", Path: "/api/primary", Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
		if r.DeviceID != "" {
			return nil, gateway.NotFound()
		}
		var b action
		if err := r.Decode(&b); err != nil {
			return nil, err
		}
		return s.update(b)
	}})
	return nil
}})
