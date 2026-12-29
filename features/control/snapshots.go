package control

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/features/channel"
	"github.com/hedeqiang/crewbase/features/datasources"
	"github.com/hedeqiang/crewbase/features/mcp"
	"github.com/hedeqiang/crewbase/features/providers"
	"github.com/hedeqiang/crewbase/features/routines"
	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/features/workflows"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// Match path segments with the gateway's escaping and trailing-slash rules.
func deleteTarget(method, path string) (string, string) {
	if !strings.EqualFold(strings.TrimSpace(method), "DELETE") {
		return "", ""
	}
	u, err := url.Parse(strings.TrimSpace(path))
	if err != nil {
		return "", ""
	}
	parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	if len(parts) != 3 || parts[0] != "api" {
		return "", ""
	}
	group, err := url.PathUnescape(parts[1])
	if err != nil {
		return "", ""
	}
	id, err := url.PathUnescape(parts[2])
	if err != nil {
		return "", ""
	}
	switch group {
	case "agents", "providers", "datasources", "channels", "routines", "workflows":
		return strings.TrimSuffix(group, "s"), id
	case "mcp":
		return group, id
	}
	return "", ""
}

func (s *Service) loadSnapshotsLocked() ([]Snapshot, error) {
	if s.snapPath == "" {
		return nil, errors.New("snapshot storage unavailable")
	}
	raw, err := os.ReadFile(s.snapPath)
	if os.IsNotExist(err) {
		return []Snapshot{}, nil
	}
	if err != nil {
		return nil, err
	}
	var list []Snapshot
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	for _, snap := range list {
		if snap.ID == "" || snap.Kind == "" || snap.TargetID == "" || len(snap.Payload) == 0 {
			return nil, errors.New("invalid snapshot record")
		}
	}
	return list, nil
}

func (s *Service) writeSnapshotsLocked(list []Snapshot) error {
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(s.snapPath, b, 0600)
}

func (s *Service) listSnapshots() ([]Snapshot, error) {
	s.snapMu.Lock()
	defer s.snapMu.Unlock()
	list, err := s.loadSnapshotsLocked()
	if err != nil {
		return nil, err
	}
	for i := range list {
		list[i].Payload = nil
	}
	return list, nil
}

func (snap Snapshot) backupRef() string { return "vault:control/" + snap.ID }

func (s *Service) discardSecret(snap Snapshot) {
	if !snap.Credential {
		return
	}
	cs, ok := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
	if !ok || cs.Delete(snap.backupRef()) != nil {
		s.c.Log().Warn("could not clean up snapshot credential", "snapshot", snap.ID)
	}
}

func (s *Service) capture(ctx context.Context, kind, id string) (Snapshot, error) {
	snap := Snapshot{ID: session.NewID("snap"), Kind: kind, TargetID: id, DeletedAt: time.Now().UTC()}
	var payload any
	var ref, webhook string
	switch kind {
	case "agent":
		if a, ok := s.agents.Get(id); ok && !a.Spec().Primary && !a.Spec().Ephemeral {
			sp := a.Spec()
			snap.Name, payload = sp.Name, sp
		}
	case "channel":
		if svc, ok := kernel.Lookup[*channel.Service](s.c, channel.ServiceKey); ok {
			v, err := svc.Get(id)
			if err != nil {
				return snap, err
			}
			snap.Name, payload = v.Title, map[string]string{"state": v.State}
		}
	case "provider":
		if svc, ok := kernel.Lookup[*providers.Service](s.c, providers.ServiceKey); ok {
			if p, ok := svc.Get(id); ok {
				snap.Name, payload = p.Name, p
				if p.KeyRef == "vault:crewbase/provider-"+id || p.KeyRef == "keychain:crewbase/provider-"+id {
					ref = p.KeyRef
				}
			}
		}
	case "datasource":
		if svc, ok := kernel.Lookup[*datasources.Service](s.c, datasources.ServiceKey); ok {
			if v, _, ok := svc.Get(id); ok {
				snap.Name, payload = v.Name, v.DataSourceConfig
				if strings.HasPrefix(v.PasswordRef, "vault:datasources/") {
					ref = v.PasswordRef
				}
			}
		}
	case "mcp":
		if svc, ok := kernel.Lookup[*mcp.Service](s.c, mcp.ServiceKey); ok {
			if err := svc.Backup(ctx, id, snap.backupRef()); err != nil {
				return snap, err
			}
			snap.Name, payload, snap.Credential = id, struct{}{}, true
		}
	case "routine":
		if svc, ok := kernel.Lookup[*routines.Service](s.c, routines.ServiceKey); ok {
			if r, ok := svc.Get(id); ok {
				r.Secret = ""
				if r.Schedule == "webhook" {
					webhook = r.ID
				}
				snap.Name, payload = r.Name, r
			}
		}
	case "workflow":
		if svc, ok := kernel.Lookup[*workflows.Service](s.c, workflows.ServiceKey); ok {
			if v, ok := svc.Get(id); ok {
				snap.Name, payload = v.Name, v.Workflow
				if v.Trigger == workflows.TriggerWebhook {
					webhook = v.Job
				}
			}
		}
	}
	if payload == nil {
		return snap, fmt.Errorf("cannot snapshot unavailable %s %q", kind, id)
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return snap, err
	}
	snap.Payload = b
	if webhook != "" {
		scheduler, ok := kernel.Lookup[*schedule.Service](s.c, schedule.ServiceKey)
		if !ok {
			return snap, errors.New("scheduler unavailable")
		}
		job, ok := scheduler.Get(webhook)
		if !ok || !job.IsWebhook() || job.SecretRef == "" {
			return snap, errors.New("webhook credential unavailable")
		}
		ref = job.SecretRef
	}
	if ref != "" {
		cs, ok := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
		if !ok {
			return snap, errors.New("credential vault unavailable")
		}
		val, err := cs.Resolve(ctx, ref)
		if err != nil {
			return snap, fmt.Errorf("back up credential: %w", err)
		}
		if err := cs.Set(snap.backupRef(), val); err != nil {
			return snap, err
		}
		snap.Credential = true
	}
	return snap, nil
}

// DeleteRoutine protects the conversation-level routine_cancel path too.
func (s *Service) DeleteRoutine(ctx context.Context, id string) (string, error) {
	svc, ok := kernel.Lookup[*routines.Service](s.c, routines.ServiceKey)
	if !ok {
		return "", errors.New("routines unavailable")
	}
	sid, err := s.deleteWithSnapshot(ctx, "routine", id, func() error { return svc.Delete(id) })
	if err == nil {
		s.recordAudit("control/routine.delete", map[string]any{"id": id, "snapshot": sid})
	}
	return sid, err
}

// Persist before deleting. Some services remove in memory before saving to
// disk, so retain the recovery record even if the final delete reports an error.
func (s *Service) deleteWithSnapshot(ctx context.Context, kind, id string, remove func() error) (string, error) {
	s.snapMu.Lock()
	defer s.snapMu.Unlock()
	list, err := s.loadSnapshotsLocked()
	if err != nil {
		return "", fmt.Errorf("delete cancelled, read snapshots: %w", err)
	}
	snap, err := s.capture(ctx, kind, id)
	if err != nil {
		return "", fmt.Errorf("delete cancelled, capture snapshot: %w", err)
	}
	next := append([]Snapshot{snap}, list...)
	n := min(len(next), maxSnapshots)
	if err := s.writeSnapshotsLocked(next[:n]); err != nil {
		s.discardSecret(snap)
		return "", fmt.Errorf("delete cancelled, save snapshot: %w", err)
	}
	for _, old := range next[n:] {
		s.discardSecret(old)
	}
	if err := remove(); err != nil {
		return snap.ID, fmt.Errorf("deletion failed (snapshot %s retained): %w", snap.ID, err)
	}
	return snap.ID, nil
}

func (s *Service) restoreSnapshot(ctx context.Context, id string) (any, error) {
	s.snapMu.Lock()
	defer s.snapMu.Unlock()
	list, err := s.loadSnapshotsLocked()
	if err != nil {
		return nil, err
	}
	idx := slices.IndexFunc(list, func(it Snapshot) bool { return it.ID == id })
	if idx < 0 {
		for i, it := range list {
			if it.TargetID != id {
				continue
			}
			if idx >= 0 {
				return nil, errors.New("multiple snapshots match, use a snapshot ID")
			}
			idx = i
		}
	}
	if idx < 0 {
		return nil, fmt.Errorf("snapshot %q not found", id)
	}
	snap := list[idx]
	if err := s.restore(ctx, snap); err != nil {
		return nil, err
	}
	s.recordAudit("control/restore", map[string]any{"snapshot": snap.ID, "kind": snap.Kind, "target": snap.TargetID})
	if err := s.writeSnapshotsLocked(slices.Delete(list, idx, idx+1)); err != nil {
		return nil, fmt.Errorf("restored %s, could not retire snapshot: %w", snap.TargetID, err)
	}
	s.discardSecret(snap)
	return map[string]string{"restored": snap.Kind, "id": snap.TargetID, "name": snap.Name}, nil
}

func (s *Service) restore(ctx context.Context, snap Snapshot) error {
	id := snap.TargetID
	var webhookRef string
	if snap.Credential {
		webhookRef = snap.backupRef()
	}
	switch snap.Kind {
	case "agent":
		var sp agent.Spec
		if err := json.Unmarshal(snap.Payload, &sp); err != nil {
			return err
		}
		if sp.ID != id {
			return errors.New("agent snapshot ID mismatch")
		}
		_, err := s.agents.Restore(sp)
		return err
	case "provider":
		svc, ok := kernel.Lookup[*providers.Service](s.c, providers.ServiceKey)
		if !ok {
			break
		}
		var p providers.Provider
		if err := json.Unmarshal(snap.Payload, &p); err != nil {
			return err
		}
		if _, exists := svc.Get(id); exists || p.ID != id {
			return errors.New("provider ID unavailable")
		}
		if snap.Credential {
			p.KeyRef = snap.backupRef()
		}
		_, err := svc.Add(providers.Input{ID: p.ID, Name: p.Name, Preset: p.Preset, API: p.API, BaseURL: p.BaseURL, KeyRef: p.KeyRef, Models: p.Models, Kinds: p.Kinds, Icon: p.Icon, Responses: p.Responses})
		return err
	case "datasource":
		svc, ok := kernel.Lookup[*datasources.Service](s.c, datasources.ServiceKey)
		if !ok {
			break
		}
		var cfg datasources.DataSourceConfig
		if err := json.Unmarshal(snap.Payload, &cfg); err != nil {
			return err
		}
		if _, _, exists := svc.Get(id); exists || cfg.ID != id {
			return errors.New("data source ID unavailable")
		}
		if snap.Credential {
			cfg.PasswordRef = snap.backupRef()
		}
		if cfg.PasswordRef != "" {
			cs, ok := kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
			if !ok {
				return errors.New("credentials service unavailable")
			}
			if _, err := cs.Resolve(ctx, cfg.PasswordRef); err != nil {
				return err
			}
		}
		_, err := svc.Create(datasources.SaveRequest{DataSourceConfig: cfg})
		return err
	case "mcp":
		svc, ok := kernel.Lookup[*mcp.Service](s.c, mcp.ServiceKey)
		if !ok {
			break
		}
		if !snap.Credential {
			return errors.New("legacy masked MCP snapshot lacks its server credentials")
		}
		_, err := svc.Restore(ctx, id, snap.backupRef())
		return err
	case "channel":
		svc, ok := kernel.Lookup[*channel.Service](s.c, channel.ServiceKey)
		if !ok {
			break
		}
		var v struct{ State string }
		if err := json.Unmarshal(snap.Payload, &v); err != nil {
			return err
		}
		_, err := svc.Restore(id, v.State, "desktop")
		if err == nil {
			s.publishSSE("control.changed", map[string]any{"channel": id})
		}
		return err
	case "routine":
		svc, ok := kernel.Lookup[*routines.Service](s.c, routines.ServiceKey)
		if !ok {
			break
		}
		var r routines.Routine
		if err := json.Unmarshal(snap.Payload, &r); err != nil {
			return err
		}
		if r.ID != id {
			return errors.New("routine snapshot ID mismatch")
		}
		_, err := svc.Restore(r, webhookRef)
		return err
	case "workflow":
		svc, ok := kernel.Lookup[*workflows.Service](s.c, workflows.ServiceKey)
		if !ok {
			break
		}
		var wf workflows.Workflow
		if err := json.Unmarshal(snap.Payload, &wf); err != nil {
			return err
		}
		if wf.ID != id {
			return errors.New("workflow snapshot ID mismatch")
		}
		_, err := svc.Restore(wf, webhookRef)
		return err
	}
	return fmt.Errorf("recovery service unavailable for %q", snap.Kind)
}
