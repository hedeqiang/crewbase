package process

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
)

// An explicit, operator-reviewed initialize reply, never a file supplied by
// the plugin. Only tools can be idle: listeners need to run before a request.
func (p *proxy) validateDemand(reg Registrations) error {
	if reg.Name != p.m.Name || reg.Version != p.m.Version || reg.ProtocolVersion != ProtocolVersion {
		return fmt.Errorf("on-demand tool catalog must pin plugin name, version and protocol")
	}
	if !slices.Equal(p.granted.Services, []string{tools.ServiceKey}) || len(p.granted.Events)+len(p.granted.Hooks)+len(p.granted.Credentials) > 0 ||
		len(reg.Tools) == 0 || len(reg.Prompts)+len(reg.Notify)+len(reg.Events)+len(reg.UI) > 0 {
		return fmt.Errorf("on-demand startup requires a tools-only plugin and grant")
	}
	return nil
}

func (p *proxy) checkManifest() error {
	m, err := ReadManifest(p.cfg.Dir)
	if err != nil {
		return err
	}
	if !reflect.DeepEqual(m, p.m) || !p.granted.Covers(m.Requested()) {
		return fmt.Errorf("plugin manifest changed since approval; reload before use")
	}
	return nil
}

// All callers wait on the same attempt. A caller cancelling its own request
// cannot cancel another caller's startup. Only the host owns the process.
type launchAttempt struct {
	done chan struct{}
	g    *generation
	err  error
}

func (p *proxy) acquire(ctx context.Context) (*generation, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.mu.Lock()
	a := p.launch
	if a == nil && !p.c.Disposed() {
		if p.blockedUntil.After(time.Now()) {
			err := fmt.Errorf("plugin startup paused after failure: %s", p.st.LastError)
			p.mu.Unlock()
			return nil, err
		}
		a = &launchAttempt{done: make(chan struct{})}
		p.launch = a
		p.st.State = "starting"
		p.c.Go(func(host context.Context) { p.activate(host, a) })
	}
	p.mu.Unlock()
	if a == nil {
		return nil, context.Canceled
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.c.Context().Done():
		return nil, context.Canceled
	case <-a.done:
		return a.g, a.err
	}
}

func (p *proxy) activate(host context.Context, a *launchAttempt) {
	a.err = p.checkManifest()
	if a.err == nil && host.Err() == nil {
		a.g, a.err = p.spawn()
	}
	if a.err == nil {
		a.err = host.Err()
	}
	close(a.done)
	if a.err == nil {
		select {
		case <-host.Done():
			return
		case <-a.g.exited:
		}
		a.g.ctx.Dispose()
	}
	if host.Err() != nil {
		return
	}
	why := ""
	if a.err != nil {
		why = a.err.Error()
	} else {
		why = a.g.exitReason()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.launch = nil
	p.st.PID, p.st.State, p.st.LastError = 0, "idle", capDiag(why)
	now := time.Now()
	window := ms(p.cfg.RestartWindowMs)
	p.crashes = slices.DeleteFunc(p.crashes, func(t time.Time) bool { return now.Sub(t) >= window })
	p.crashes = append(p.crashes, now)
	p.blockedUntil = now.Add(ms(p.cfg.BackoffMs))
	if len(p.crashes) > p.cfg.MaxRestarts {
		p.blockedUntil = now.Add(window)
	}
}

// A registration may have been revoked while cold starting. Recheck both
// the active tool binding and the originating request's access before RPC.
func (p *proxy) dispatch(ctx context.Context, call tools.Call, t *tools.Tool, reg *tools.Registry, timeout int) (tools.Result, error) {
	g, err := p.acquire(ctx)
	if err != nil {
		return tools.Errorf("plugin %s: %s", p.m.Name, capDiag(err.Error())), nil
	}
	if current, ok := reg.Get(call.Agent, call.Name); !ok || current != t || p.c.Disposed() || ctx.Err() != nil || call.CheckAccess != nil && !call.CheckAccess() {
		return tools.Errorf("plugin %s: request cancelled or access changed", p.m.Name), nil
	}
	return g.executeTool(ctx, t.Name, timeout, call)
}
