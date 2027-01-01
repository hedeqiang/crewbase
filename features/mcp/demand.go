package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// Only an explicitly selected, stateless tools-only server may sleep.
// Cache metadata outside serverDir (which the subprocess can write).
const maxCatalogBytes = 1 << 20

type toolCatalog struct {
	Binding [32]byte
	Updated time.Time
	Dynamic bool
	Tools   []*sdk.Tool
}

// A server advertising list_changed can add tools while disconnected.
// Keep its cold-start cache shorter and allow an explicit refresh in the UI.
func (v toolCatalog) validAt(now time.Time) bool {
	ttl := 24 * time.Hour
	if v.Dynamic {
		ttl = time.Hour
	}
	age := now.Sub(v.Updated)
	return age >= 0 && age < ttl
}

func (c *conn) catalogPath() string {
	return filepath.Join(c.s.dir, "mcp-catalog", c.srv.Name+".json")
}

func (c *conn) binding() [32]byte {
	srv := c.srv
	// The catalog stores all tools. Always apply the current local filter
	// when installing it, including after a filter edit made while asleep.
	srv.Tools = nil
	b, _ := json.Marshal(srv)
	return sha256.Sum256(b)
}

func (c *conn) restoreCatalog() bool {
	if c.srv.IdleSeconds == 0 || c.s.dir == "" {
		return false
	}
	path := c.catalogPath()
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxCatalogBytes {
		return false
	}
	b, err := os.ReadFile(path)
	var v toolCatalog
	if err != nil || json.Unmarshal(b, &v) != nil || v.Binding != c.binding() || !v.validAt(time.Now()) || len(v.Tools) == 0 || len(v.Tools) > MaxTools {
		return false
	}
	for _, t := range v.Tools {
		if t == nil || t.Name == "" {
			return false
		}
	}
	c.install(v.Tools, nil)
	return true
}

func (c *conn) cacheCatalog(sess *session, list []*sdk.Tool) bool {
	if c.srv.IdleSeconds == 0 {
		return false
	}
	ir := sess.cs.InitializeResult()
	ok := ir != nil && ir.Capabilities != nil && ir.Capabilities.Resources == nil && ir.Capabilities.Prompts == nil && !sess.tasks && !declaresSkills(sess) && len(list) > 0
	if c.s.dir != "" {
		path := c.catalogPath()
		if ok {
			dynamic := ir.Capabilities.Tools != nil && ir.Capabilities.Tools.ListChanged
			b, err := json.Marshal(toolCatalog{Binding: c.binding(), Updated: time.Now().UTC(), Dynamic: dynamic, Tools: list})
			if err == nil && len(b) <= maxCatalogBytes && atomicfile.WriteFile(path, b, 0600) == nil {
				return true
			}
		}
		_ = os.Remove(path)
	}
	return ok
}

// Fingerprint the exact mapping that passed policy and argument validation.
// On wake, refuse a stale invocation if the remote tool or local policy changed.
func definitionID(info ToolInfo, t *sdk.Tool, roots []string) [32]byte {
	b, _ := json.Marshal([]any{info.Name, info.Category, t, roots})
	return sha256.Sum256(b)
}

type toolBinding struct {
	tool *tools.Tool
	id   [32]byte
}

// A cold start can take seconds. Recheck the originating request and the
// registry's team and connector restrictions after waiting, outside c.mu.
// Re-registration creates a new pointer on wake: match it to the current
// connection and compare its definition with the one approved before wake.
func (c *conn) authorized(ctx context.Context, call tools.Call, sess *session, expected [32]byte) (*tools.Tool, bool) {
	if call.CheckAccess != nil && !call.CheckAccess() {
		return nil, false
	}
	// installLocked registers tools before publishing the matching bindings.
	// A newly visible tool must not be checked against the previous catalog.
	c.instMu.Lock()
	defer c.instMu.Unlock()
	current, ok := c.s.tools.Get(call.Agent, call.Name)
	if !ok {
		return nil, false
	}
	if call.Session != nil {
		meta := call.Session.Meta()
		if meta.Deleted || !current.AvailableIn(meta.Kind) {
			return nil, false
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.bindings[call.Name]
	return current, ctx.Err() == nil && c.ctx.Context().Err() == nil && c.cur == sess && b.tool == current && b.id == expected
}

func (c *conn) signalLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

func (c *conn) waitDemand(ctx context.Context) bool {
	c.mu.Lock()
	c.st.State, c.st.PID, c.st.Since = StateSleeping, 0, time.Now().UTC()
	c.signalLocked()
	c.mu.Unlock()
	c.s.emit(c.srv.Name)
	c.settle.Do(func() { close(c.settled) })
	select {
	case <-ctx.Done():
		return false
	case <-c.wake:
		return true
	}
}

// The supervisor is the only dialer. Callers wait for the same connection
// attempt, and hold it live through tool execution including elicitation.
func (c *conn) acquire(ctx context.Context) (*session, error) {
	if c.srv.IdleSeconds == 0 {
		return c.session(), nil
	}
	ctx, cancel := context.WithTimeout(ctx, c.s.t.connect)
	defer cancel()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c.mu.Lock()
		if c.ctx.Context().Err() != nil {
			c.mu.Unlock()
			return nil, context.Canceled
		}
		if c.cur != nil {
			defer c.mu.Unlock()
			c.inUse++
			return c.cur, nil
		}
		switch c.st.State {
		case StateSleeping:
			c.st.State = StateConnecting
			select {
			case c.wake <- struct{}{}:
			default:
			}
		case StateError:
			c.mu.Unlock()
			return nil, errors.New("server could not reconnect")
		}
		changed := c.changed
		c.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-c.ctx.Context().Done():
			return nil, context.Canceled
		case <-changed:
		}
	}
}

func (c *conn) release() {
	if c.srv.IdleSeconds > 0 {
		c.mu.Lock()
		c.inUse--
		c.lastUsed = time.Now()
		c.mu.Unlock()
	}
}

func (c *conn) idle(now time.Time) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.sleepable || c.inUse != 0 || now.Sub(c.lastUsed) < time.Duration(c.srv.IdleSeconds)*time.Second {
		return false
	}
	c.cur = nil
	return true
}
