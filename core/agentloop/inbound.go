package agentloop

import (
	"context"
	"errors"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/kernel"
)

// Look up the active gateway at claim time. A gateway-installed middleware
// alone would disappear precisely when a disabled gateway must deny access.
type inboundGateway interface {
	AuthorizeInput(agent.Input) (context.Context, bool)
	AllowsInput(agent.Input) bool
}

func (l *loop) authorizedIM(a *agent.Agent, in agent.Input) bool {
	name, _, _ := strings.Cut(strings.TrimPrefix(in.Tag, "im:"), ":")
	gateway, ok := kernel.Lookup[inboundGateway](l.c, "im."+name)
	return ok && in.Agent == a.ID() && gateway.AllowsInput(in)
}

func (l *loop) inboundContext(a *agent.Agent, in agent.Input) (context.Context, error) {
	tag, im := strings.CutPrefix(in.Tag, "im:")
	if !im {
		return nil, nil
	}
	name, _, _ := strings.Cut(tag, ":")
	if gateway, ok := kernel.Lookup[inboundGateway](l.c, "im."+name); ok && in.Agent == a.ID() {
		if lifetime, allowed := gateway.AuthorizeInput(in); allowed && lifetime.Err() == nil {
			return lifetime, nil
		}
	}
	return nil, errors.New("IM 网关或原会话权限已失效，任务已停止")
}
