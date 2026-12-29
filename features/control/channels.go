package control

import (
	"context"
	"strings"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/kernel"
)

func (s *Service) channelsTool() *tools.Tool {
	return &tools.Tool{
		Name:        "crew_channels",
		Category:    tools.CategoryWrite,
		Description: "Create, inspect, configure, and drive multi-agent collaboration channels: list all channels, get details, create a channel with member agents and optional initial kick-off message, rename/update settings, add member agents, reassign the active responsible agent, post messages or start threads, archive/stop/resume, or delete a channel (snapshotted for recovery).",
		Params: tools.Schema(map[string]any{
			"action": map[string]any{
				"type": "string",
				"enum": []string{"list", "get", "create", "update", "add_members", "reassign", "post", "archive", "stop", "resume", "delete"},
			},
			"id":               tools.Prop("string", "Channel ID or exact channel title."),
			"name":             tools.Prop("string", "Channel title (required for create; optional new title for update)."),
			"members":          map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Member agent IDs or names (at least 1 required for create; used by add_members)."},
			"folder":           tools.Prop("string", "Optional sidebar folder grouping label."),
			"handover_confirm": tools.Prop("boolean", "Whether agent-to-agent handovers wait for human confirmation (default false = immediate handover)."),
			"template":         tools.Prop("string", "Optional channel workflow template key."),
			"to":               tools.Prop("string", "Target member agent ID or name for reassign (or initial owner on create)."),
			"note":             tools.Prop("string", "Optional handover/reassignment note."),
			"text":             tools.Prop("string", "Message text to post into the channel (used by post, or as an immediate kick-off message on create)."),
			"thread":           tools.Prop("integer", "Optional topic root message seq when replying inside an existing channel topic."),
		}, "action"),
		Execute: s.execChannels,
	}
}

func (s *Service) execChannels(ctx context.Context, call tools.Call) (tools.Result, error) {
	if err := s.authorize(call); err != nil {
		return tools.Errorf("%v", err), nil
	}
	svc, ok := kernel.Lookup[*channel.Service](s.c, channel.ServiceKey)
	if !ok {
		return tools.Errorf("channel service is not loaded"), nil
	}

	var args struct {
		Action          string   `json:"action"`
		ID              string   `json:"id"`
		Name            *string  `json:"name"`
		Members         []string `json:"members"`
		Folder          *string  `json:"folder"`
		HandoverConfirm *bool    `json:"handover_confirm"`
		Template        string   `json:"template"`
		To              string   `json:"to"`
		Note            string   `json:"note"`
		Text            string   `json:"text"`
		Thread          int64    `json:"thread"`
	}
	if err := call.Decode(&args); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}

	resolveAgentIDs := func(refs []string) ([]string, error) {
		var ids []string
		for _, r := range refs {
			a, found := s.findAgent(r)
			if !found {
				return nil, errAgentNotFound(r)
			}
			ids = append(ids, a.ID())
		}
		return ids, nil
	}

	findChannel := func(ref string) (channel.View, bool) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return channel.View{}, false
		}
		if v, err := svc.Get(ref); err == nil {
			return v, true
		}
		for _, v := range svc.List() {
			if strings.EqualFold(v.Meta.Title, ref) {
				return v, true
			}
		}
		return channel.View{}, false
	}

	switch args.Action {
	case "list":
		list := svc.List()
		return jsonResult(map[string]any{"count": len(list), "channels": list}), nil

	case "get":
		v, found := findChannel(args.ID)
		if !found {
			return tools.Errorf("channel %q not found", args.ID), nil
		}
		return jsonResult(v), nil

	case "create":
		if args.Name == nil || strings.TrimSpace(*args.Name) == "" {
			return tools.Errorf("name is required to create a channel"), nil
		}
		if len(args.Members) == 0 {
			return tools.Errorf("members requires at least one agent ID or name"), nil
		}
		memberIDs, err := resolveAgentIDs(args.Members)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		folder := ""
		if args.Folder != nil {
			folder = strings.TrimSpace(*args.Folder)
		}
		v, err := svc.Create(strings.TrimSpace(*args.Name), memberIDs, folder, "desktop")
		if err != nil {
			return tools.Errorf("create channel: %v", err), nil
		}
		hc := args.HandoverConfirm != nil && *args.HandoverConfirm
		if hc || args.Template != "" {
			_ = svc.SetSettings(v.ID, channel.Settings{HandoverConfirm: hc, Template: args.Template})
		}
		if strings.TrimSpace(args.To) != "" {
			if target, ok := s.findAgent(args.To); ok {
				_ = svc.Reassign(v.ID, target.ID(), "desktop", args.Note)
			}
		}
		var posted any
		if strings.TrimSpace(args.Text) != "" {
			res, perr := svc.Post(v.ID, strings.TrimSpace(args.Text), "owner")
			if perr != nil {
				posted = map[string]any{"error": perr.Error()}
			} else {
				posted = res
			}
		}
		v, _ = svc.Get(v.ID)
		s.recordAudit("control/channel.create", map[string]any{"id": v.ID, "title": v.Meta.Title, "members": v.Members})
		s.publishSSE("sessions.changed", map[string]any{"channel": v.ID})
		return jsonResult(map[string]any{"created": true, "channel": v, "posted": posted}), nil

	case "update":
		v, found := findChannel(args.ID)
		if !found {
			return tools.Errorf("channel %q not found", args.ID), nil
		}
		if args.Name != nil || args.Folder != nil {
			if err := svc.Rename(v.ID, args.Name, args.Folder); err != nil {
				return tools.Errorf("rename channel: %v", err), nil
			}
		}
		if args.HandoverConfirm != nil || args.Template != "" {
			st := v.Settings
			if args.HandoverConfirm != nil {
				st.HandoverConfirm = *args.HandoverConfirm
			}
			if args.Template != "" {
				st.Template = args.Template
			}
			if err := svc.SetSettings(v.ID, st); err != nil {
				return tools.Errorf("update channel settings: %v", err), nil
			}
		}
		v, _ = svc.Get(v.ID)
		s.publishSSE("sessions.changed", map[string]any{"channel": v.ID})
		return jsonResult(map[string]any{"updated": true, "channel": v}), nil

	case "add_members":
		v, found := findChannel(args.ID)
		if !found {
			return tools.Errorf("channel %q not found", args.ID), nil
		}
		if len(args.Members) == 0 {
			return tools.Errorf("members is required for add_members"), nil
		}
		memberIDs, err := resolveAgentIDs(args.Members)
		if err != nil {
			return tools.Errorf("%v", err), nil
		}
		for _, mid := range memberIDs {
			if err := svc.AddMember(v.ID, mid); err != nil {
				return tools.Errorf("add member %s: %v", mid, err), nil
			}
		}
		v, _ = svc.Get(v.ID)
		s.publishSSE("sessions.changed", map[string]any{"channel": v.ID})
		return jsonResult(map[string]any{"ok": true, "channel": v}), nil

	case "reassign":
		v, found := findChannel(args.ID)
		if !found {
			return tools.Errorf("channel %q not found", args.ID), nil
		}
		target, ok := s.findAgent(args.To)
		if !ok {
			return tools.Errorf("target agent %q not found", args.To), nil
		}
		if err := svc.Reassign(v.ID, target.ID(), "desktop", args.Note); err != nil {
			return tools.Errorf("reassign channel: %v", err), nil
		}
		v, _ = svc.Get(v.ID)
		return jsonResult(map[string]any{"ok": true, "channel": v}), nil

	case "post":
		v, found := findChannel(args.ID)
		if !found {
			return tools.Errorf("channel %q not found", args.ID), nil
		}
		text := strings.TrimSpace(args.Text)
		if text == "" {
			return tools.Errorf("text is required for post"), nil
		}
		var (
			res channel.PostResult
			err error
		)
		if args.Thread > 0 {
			res, err = svc.PostTopic(v.ID, text, "owner", nil, args.Thread)
		} else {
			res, err = svc.Post(v.ID, text, "owner")
		}
		if err != nil && len(res.Agents) == 0 {
			return tools.Errorf("post to channel: %v", err), nil
		}
		return jsonResult(map[string]any{"posted": true, "channel": v.ID, "result": res}), nil

	case "archive", "stop", "resume":
		v, found := findChannel(args.ID)
		if !found {
			return tools.Errorf("channel %q not found", args.ID), nil
		}
		var err error
		switch args.Action {
		case "archive":
			err = svc.Archive(v.ID, "desktop")
		case "stop":
			err = svc.Stop(v.ID, "desktop")
		case "resume":
			err = svc.Resume(v.ID, "desktop")
		}
		if err != nil {
			return tools.Errorf("%s channel: %v", args.Action, err), nil
		}
		v, _ = svc.Get(v.ID)
		s.publishSSE("sessions.changed", map[string]any{"channel": v.ID})
		return jsonResult(map[string]any{"ok": true, "action": args.Action, "channel": v}), nil

	case "delete":
		v, found := findChannel(args.ID)
		if !found {
			return tools.Errorf("channel %q not found", args.ID), nil
		}
		snapID, err := s.deleteWithSnapshot(ctx, "channel", v.ID, func() error { return svc.Delete(v.ID, "desktop") })
		if err != nil {
			return tools.Errorf("delete channel: %v", err), nil
		}
		s.recordAudit("control/channel.delete", map[string]any{"id": v.ID, "title": v.Meta.Title, "snapshot": snapID})
		s.publishSSE("sessions.changed", map[string]any{"channel": v.ID})
		return jsonResult(map[string]any{"deleted": true, "id": v.ID, "snapshot": snapID}), nil

	default:
		return tools.Errorf("unknown action %q", args.Action), nil
	}
}

type agentNotFoundErr string

func (e agentNotFoundErr) Error() string { return "agent not found: " + string(e) }
func errAgentNotFound(r string) error    { return agentNotFoundErr(r) }
