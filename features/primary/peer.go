package primary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/subagent"
	"github.com/hedeqiang/crewbase/features/redact"
)

// Never follow redirects or environment proxies with the node credential.
var peerHTTP = &http.Client{
	Transport:     &http.Transport{DisableKeepAlives: true},
	Timeout:       5 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

func (cfg *nodeConfig) exchange(ctx context.Context, v nodeRequest) (nodeReply, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nodeReply{}, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", cfg.endpoint(), bytes.NewReader(b))
	if err != nil {
		return nodeReply{}, err
	}
	req.Header.Set(nodeHeader, cfg.Key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := peerHTTP.Do(req)
	if err != nil {
		return nodeReply{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nodeReply{Status: "refused"}, nil
	}
	var r nodeReply
	if json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&r) != nil {
		return nodeReply{Status: "invalid"}, nil
	}
	return r, nil
}
func remoteBrief(t assignment) (string, error) {
	for _, key := range t.Checks {
		if !strings.HasPrefix(key, "answer:") && !strings.HasPrefix(key, "json:") {
			return "", errors.New("remote text jobs accept answer and JSON checks only")
		}
	}
	// Never serialize the originating request, memory, workspace or approvals.
	b, err := json.Marshal(map[string]any{"task": t.Task, "constraints": t.Constraints, "checks": t.Checks})
	text := string(b)
	if err != nil || len(b) > 16000 || redact.Redact(text) != text {
		return "", errors.New("remote brief too large or contains sensitive material")
	}
	return text, nil
}
func remoteResult(reply nodeReply, checks []string) (subagent.Result, error) {
	if reply.Status != "completed" || strings.TrimSpace(reply.Text) == "" || len(reply.Text) > 24576 {
		return subagent.Result{}, errors.New("remote work incomplete; no automatic replay")
	}
	text := redact.Redact(reply.Text)
	// Verify exactly what will be stored for local review and delivery.
	if len(text) > 5000 {
		return subagent.Result{}, errors.New("remote answer exceeds the review limit")
	}
	h := &subagent.Handoff{AcceptanceCriteria: checks, Outcome: "completed"}
	for _, key := range checks {
		kind, v, _ := strings.Cut(key, ":")
		var obj map[string]json.RawMessage
		switch {
		case kind == "answer" && v != "" && strings.Contains(text, v):
			h.Evidence = append(h.Evidence, "answer:matched")
		case kind == "json" && json.Unmarshal([]byte(text), &obj) == nil && len(obj[v]) > 0:
			h.Evidence = append(h.Evidence, "json:matched")
		default:
			return subagent.Result{}, errors.New("remote submission failed acceptance checks")
		}
	}
	return subagent.Result{StopReason: subagent.StopCompleted, Output: text, Handoff: h}, nil
}

// The first request uses a stable, scoped ID. After the acknowledgment
// survives locally, only query the receipt, including after a client restart.
func (s *Service) remoteStep(ctx context.Context, j *Job, t assignment) (subagent.Result, error) {
	brief, err := remoteBrief(t)
	if err != nil {
		return subagent.Result{}, err
	}
	id := fingerprint([]string{j.ID, j.Scope, j.Matter})
	delay := time.Second
	defer func() {
		if s.c.Context().Err() == nil && !s.allowedWork(*j) {
			cancelCtx, cancel := context.WithTimeout(s.c.Context(), 2*time.Second)
			defer cancel()
			_, _ = s.peer.exchange(cancelCtx, nodeRequest{Op: "cancel", ID: id})
		}
	}()
	for ctx.Err() == nil && s.allowedWork(*j) {
		request := nodeRequest{Op: "get", ID: id}
		if !j.Accepted {
			request.Op = "submit"
			request.Brief = brief
			request.Expires = j.Expires.Unix()
		}
		r, err := s.peer.exchange(ctx, request)
		if err == nil && r.Status != "busy" {
			if r.Status != "running" && r.Status != "completed" {
				return subagent.Result{}, errors.New("node could not confirm the task; check its receipt before retrying")
			}
			if !j.Accepted {
				j.Accepted = true
				if err := s.record(*j); err != nil {
					return subagent.Result{}, err
				}
			}
			if r.Status == "completed" {
				j.RemoteTokens = max(0, min(10000000, r.Tokens))
				return remoteResult(r, t.Checks)
			}
		}
		select {
		case <-ctx.Done():
			return subagent.Result{}, ctx.Err()
		case <-time.After(delay):
		}
		delay = min(30*time.Second, delay*2)
	}
	return subagent.Result{}, errors.New("remote task expired or cancelled")
}
