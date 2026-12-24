package primary

import (
	"context"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/features/gateway"
	"github.com/hedeqiang/crewbase/features/redact"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// One trusted peer per dedicated worker. This key can only request bounded
// text inference. Never send the full desktop gateway token across a tunnel.
const nodePath = "/api/primary/node"
const nodeHeader = "X-Crewbase-Worker"

type nodeConfig struct {
	Key   string `json:"key"`
	Port  int    `json:"port,omitempty"`
	Model string `json:"model,omitempty"`
	Daily int    `json:"daily,omitempty"`
}

func loadNodeConfig(root, filename string) (*nodeConfig, error) {
	path := filepath.Join(root, filename)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 4096 || runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("worker configuration requires a private regular file")
	}
	data, err := os.ReadFile(path)
	var cfg nodeConfig
	if err != nil || json.Unmarshal(data, &cfg) != nil {
		return nil, errors.New("invalid worker configuration")
	}
	if key, err := hex.DecodeString(cfg.Key); err != nil || len(key) != 32 {
		return nil, errors.New("worker key must contain 32 random bytes encoded as hex")
	}
	if filename == "primary-peer.json" {
		if cfg.Port < 1 || cfg.Port > 65535 || cfg.Model != "" {
			return nil, errors.New("peer requires a loopback port")
		}
	} else {
		if _, err := llm.ParseRef(cfg.Model); err != nil || cfg.Port != 0 || cfg.Daily < 0 || cfg.Daily > 1000 {
			return nil, errors.New("worker requires a model and a valid daily limit")
		}
		if cfg.Daily == 0 {
			cfg.Daily = 10
		}
	}
	return &cfg, nil
}

type nodeRequest struct {
	Op      string `json:"op"`
	ID      string `json:"id"`
	Brief   string `json:"brief,omitempty"`
	Expires int64  `json:"expires,omitempty"`
}
type nodeReply struct {
	Status string `json:"status"`
	Text   string `json:"text,omitempty"`
	Tokens int    `json:"tokens,omitempty"`
}
type nodeReceipt struct {
	Reply   nodeReply `json:"reply"`
	Digest  string    `json:"digest"`
	Expires int64     `json:"expires"`
}
type nodeLedger struct {
	Owner string                 `json:"owner"`
	Day   string                 `json:"day"`
	Calls int                    `json:"calls"`
	Items map[string]nodeReceipt `json:"items"`
}
type nodeService struct {
	c       *kernel.Context
	cfg     nodeConfig
	path    string
	mu      sync.Mutex
	ledger  nodeLedger
	running map[string]context.CancelFunc
}

func (s *Service) registerNode(c *kernel.Context, g *gateway.Gateway) error {
	cfg, err := loadNodeConfig(s.reg.Root(), "primary-worker.json")
	if err != nil || cfg == nil {
		return err
	}
	n := &nodeService{c: c, cfg: *cfg, path: filepath.Join(s.reg.Root(), "primary-receipts.json"), running: map[string]context.CancelFunc{}}
	b, err := os.ReadFile(n.path)
	if err == nil {
		if json.Unmarshal(b, &n.ledger) != nil || n.ledger.Items == nil {
			return errors.New("invalid worker receipt store")
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if owner := fingerprint(cfg.Key); n.ledger.Owner != owner {
		// Don't expose the previous owner's receipts after key rotation.
		n.ledger.Owner, n.ledger.Items = owner, map[string]nodeReceipt{}
	}
	// No live operation survives a worker restart. Never bill the request twice.
	for id, it := range n.ledger.Items {
		if it.Reply.Status == "running" {
			it.Reply.Status = "interrupted"
			n.ledger.Items[id] = it
		}
	}
	n.expire()
	if err := n.save(); err != nil {
		return err
	}
	g.Handle(c, gateway.Route{Method: "POST", Path: nodePath, Public: true, MaxBody: 32 << 10, Validate: n.validate,
		Handle: func(ctx context.Context, r *gateway.Request) (any, error) {
			var req nodeRequest
			if err := r.Decode(&req); err != nil {
				return nil, err
			}
			return n.handle(req)
		}})
	c.Go(func(ctx context.Context) {
		tick := time.NewTicker(15 * time.Minute)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				n.mu.Lock()
				if n.expire() {
					if err := n.save(); err != nil {
						c.Log().Warn("could not expire worker receipts")
					}
				}
				n.mu.Unlock()
			}
		}
	})
	return nil
}
func (n *nodeService) validate(r *gateway.Request) error {
	if r.HTTP == nil {
		return gateway.NotFound()
	}
	host, _, err := net.SplitHostPort(r.HTTP.RemoteAddr)
	if err != nil || !net.ParseIP(host).IsLoopback() || r.HTTP.Header.Get("Origin") != "" || subtle.ConstantTimeCompare([]byte(r.HTTP.Header.Get(nodeHeader)), []byte(n.cfg.Key)) != 1 {
		return gateway.NotFound()
	}
	return nil
}
func (n *nodeService) expire() bool {
	changed := false
	for id, it := range n.ledger.Items {
		if it.Expires <= time.Now().Unix() {
			delete(n.ledger.Items, id)
			changed = true
		}
	}
	return changed
}
func (n *nodeService) save() error {
	b, err := json.Marshal(n.ledger)
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(n.path, b, 0600)
}
func (n *nodeService) handle(req nodeRequest) (nodeReply, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if id, err := hex.DecodeString(req.ID); err != nil || len(id) != 32 {
		return nodeReply{}, gateway.BadRequest("invalid task id")
	}
	n.expire()
	item, exists := n.ledger.Items[req.ID]
	if req.Op == "get" || req.Op == "cancel" {
		if !exists {
			return nodeReply{Status: "unknown"}, nil
		}
		if req.Op == "cancel" {
			if stop := n.running[req.ID]; stop != nil {
				stop()
			}
			item.Reply = nodeReply{Status: "cancelled"}
			n.ledger.Items[req.ID] = item
			if n.save() != nil {
				return nodeReply{}, gateway.Conflict("cannot save cancellation")
			}
		}
		return item.Reply, nil
	}
	now := time.Now()
	if req.Op != "submit" || req.Expires <= now.Unix() || req.Expires > now.Add(24*time.Hour).Unix() || strings.TrimSpace(req.Brief) == "" || len(req.Brief) > 16000 {
		return nodeReply{}, gateway.BadRequest("invalid task")
	}
	digest := fingerprint(req)
	if exists {
		if item.Digest != digest {
			return nodeReply{}, gateway.Conflict("task conflict")
		}
		return item.Reply, nil
	}
	if n.ledger.Day != today() {
		n.ledger.Day, n.ledger.Calls = today(), 0
	}
	if len(n.running) >= 2 {
		return nodeReply{Status: "busy"}, nil
	}
	if n.ledger.Calls >= n.cfg.Daily {
		return nodeReply{Status: "limited"}, nil
	}
	model, _ := llm.ParseRef(n.cfg.Model)
	reg, ok := kernel.Lookup[*llm.Registry](n.c, llm.ServiceKey)
	if !ok {
		return nodeReply{}, gateway.Conflict("worker unavailable")
	}
	adapter, ok := reg.Get(model.Provider)
	if !ok {
		return nodeReply{}, gateway.Conflict("worker unavailable")
	}
	item = nodeReceipt{Reply: nodeReply{Status: "running"}, Digest: digest, Expires: req.Expires}
	n.ledger.Items[req.ID] = item
	n.ledger.Calls++
	if n.save() != nil {
		delete(n.ledger.Items, req.ID)
		n.ledger.Calls--
		return nodeReply{}, gateway.Conflict("cannot persist request")
	}
	// The worker owns this context. Closing the originating app/HTTP stream
	// must not cancel an accepted request.
	ctx, cancel := context.WithDeadline(n.c.Context(), minTime(now.Add(5*time.Minute), time.Unix(req.Expires, 0)))
	n.running[req.ID] = cancel
	n.c.Go(func(_ context.Context) {
		defer cancel()
		reply := nodeReply{Status: "failed"}
		defer func() {
			if recover() != nil {
				reply = nodeReply{Status: "failed"}
			}
			n.mu.Lock()
			defer n.mu.Unlock()
			delete(n.running, req.ID)
			curr, ok := n.ledger.Items[req.ID]
			if !ok || curr.Reply.Status != "running" {
				return
			}
			curr.Reply = reply
			n.ledger.Items[req.ID] = curr
			if n.save() != nil {
				n.c.Log().Warn("worker result could not be persisted")
			}
		}()
		resp, err := adapter.Stream(ctx, llm.Request{Model: model.Model, Effort: model.Effort, Mode: agent.ModeReadOnly, MaxTokens: 3000,
			System:   "Solve the supplied text task only. No tools, network, file or workspace access. Do not claim to have taken external actions. Respect all constraints. Return just the requested result within 5000 UTF-8 bytes.",
			Messages: []llm.Message{llm.TextMessage(llm.RoleUser, req.Brief)}}, func(llm.Chunk) error { return ctx.Err() })
		if err != nil || ctx.Err() != nil || len(resp.Message.ToolCalls()) > 0 || resp.StopReason == "max_tokens" {
			return
		}
		text := strings.TrimSpace(resp.Message.Text())
		if text == "" || len(text) > 24576 {
			return
		}
		reply = nodeReply{Status: "completed", Text: redact.Redact(text), Tokens: resp.Usage.InputTokens + resp.Usage.OutputTokens}
	})
	return item.Reply, nil
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (cfg *nodeConfig) endpoint() string {
	return fmt.Sprintf("http://127.0.0.1:%d%s", cfg.Port, nodePath)
}
