package api

import (
	"context"
	"fmt"

	"github.com/hedeqiang/crewbase/capabilities/approval"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/kernel"
)

type decideBody struct {
	Outcome   approval.Outcome `json:"outcome"`
	Message   string           `json:"message,omitempty"`
	Remember  bool             `json:"remember,omitempty"`
	Confirmed bool             `json:"confirmed,omitempty"`
	// Values: an elicitation form's answers
	Values map[string]any `json:"values,omitempty"`
}

// listApprovals lists the pending approvals the caller may see.
func (h *handlers) listApprovals(_ context.Context, r *gateway.Request) (any, error) {
	in, ok := kernel.Lookup[*approval.Inbox](h.c, approval.InboxKey)
	if !ok {
		return map[string]any{"pending": []any{}}, nil
	}
	p := []approval.Request{}
	acc, limited := kernel.Lookup[Access](h.c, "access")
	for _, x := range in.Pending() {
		if !limited || acc.Session(r.DeviceID, x.Session) {
			p = append(p, x)
		}
	}
	return map[string]any{"pending": p}, nil
}

// validateDecide checks an approval decision's outcome.
func (h *handlers) validateDecide(r *gateway.Request) error {
	var b decideBody
	if err := r.Decode(&b); err != nil {
		return err
	}
	// an elicitation may also be dismissed (cancelled): the server
	// tells it apart from an explicit no
	if b.Outcome == approval.OutcomeCancelled {
		if in, ok := kernel.Lookup[*approval.Inbox](h.c, approval.InboxKey); ok {
			for _, p := range in.Pending() {
				if p.CallID == r.Params["callId"] && p.Elicit != nil {
					return nil
				}
			}
		}
	}
	if b.Outcome != approval.OutcomeAllowedOnce && b.Outcome != approval.OutcomeRejected {
		return gateway.BadRequest("outcome must be allowed-once or rejected")
	}
	return nil
}

// decide answers a pending approval.
func (h *handlers) decide(_ context.Context, r *gateway.Request) (any, error) {
	in, ok := kernel.Lookup[*approval.Inbox](h.c, approval.InboxKey)
	if !ok {
		return nil, gateway.NotFound()
	}
	var b decideBody
	if err := r.Decode(&b); err != nil {
		return nil, err
	}
	// Mobile/IM may not remember choices (rules changes are desktop-only).
	if r.Device != "desktop" {
		b.Remember = false
	}
	by := r.Device
	// Team members approve only what their role trusts them with.
	if who, ok := kernel.Lookup[Approver](h.c, "members"); ok && r.DeviceID != "" {
		cat := ""
		found := false
		for _, p := range in.Pending() {
			if p.CallID == r.Params["callId"] {
				cat = p.Category
				found = true
				break
			}
		}
		if !found {
			return nil, gateway.NotFound()
		}
		name, allowed := who.CanApprove(r.DeviceID, cat)
		if cat == "question" || cat == "plan" {
			allowed = true
		}
		if !allowed && b.Outcome != approval.OutcomeRejected {
			return nil, &gateway.Error{Status: 403, Code: "forbidden", Message: fmt.Sprintf("your role cannot approve %s actions; you can reject it or ask the owner", cat)}
		}
		if name != "" {
			by = name
		}
	}
	if !in.Decide(r.Params["callId"], approval.Decision{Outcome: b.Outcome, Message: b.Message, Remember: b.Remember, Confirmed: b.Confirmed, By: by, Values: b.Values}) {
		return nil, gateway.NotFound()
	}
	return nil, nil
}
