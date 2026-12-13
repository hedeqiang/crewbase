package console

import (
	"context"
	"sort"
	"strconv"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/rules"
	"github.com/hedeqiang/crewbase/kernel"
)

// historyItem is one approval asked, with its decision once made.
type historyItem struct {
	approval.Request
	Decision *approval.Decision `json:"decision,omitempty"`
	Decided  time.Time          `json:"decided,omitzero"`
}

// listRemembered lists remembered approval choices.
func (h *handlers) listRemembered(context.Context, *gateway.Request) (any, error) {
	e, ok := kernel.Lookup[*rules.Engine](h.c, rules.ServiceKey)
	if !ok {
		return map[string]any{"remembered": []any{}}, nil
	}
	list := e.Remembered()
	if list == nil {
		list = []rules.Choice{}
	}
	return map[string]any{"remembered": list}, nil
}

// forgetRemembered revokes one remembered choice.
func (h *handlers) forgetRemembered(_ context.Context, r *gateway.Request) (any, error) {
	e, ok := kernel.Lookup[*rules.Engine](h.c, rules.ServiceKey)
	if !ok {
		return nil, gateway.NotFound()
	}
	if err := e.Revoke(r.Params["agent"], r.Params["category"]); err != nil {
		return nil, gateway.NotFound()
	}
	return nil, nil
}

// approvalHistory lists past approvals (newest first) the caller may see.
func (h *handlers) approvalHistory(_ context.Context, r *gateway.Request) (any, error) {
	limit, _ := strconv.Atoi(r.HTTP.URL.Query().Get("limit"))
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	var items []historyItem
	see := h.visibleTo(r)
	for _, m := range h.sessions.List() {
		// what this person may see (other teams' and people's chats are not)
		if !see(m.ID) {
			continue
		}
		asked := map[string]int{}
		_ = h.sessions.Scan(m.ID, 0, func(e session.Event) bool {
			switch e.Type {
			case session.TypeApprovalAsked:
				var req approval.Request
				if e.Decode(&req) == nil && (!req.DesktopOnly || (r.Device == "desktop" && r.DeviceID == "")) {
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
			return true
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Asked.After(items[j].Asked) })
	if len(items) > limit {
		items = items[:limit]
	}
	if items == nil {
		items = []historyItem{}
	}
	return map[string]any{"history": items}, nil
}
