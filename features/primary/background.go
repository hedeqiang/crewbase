package primary

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
)

const (
	requested = "primary/requested"
	submitted = "primary/submitted"
	reportTag = "primary-report:"
)

type workRef struct {
	ID      string `json:"id"`
	Version int    `json:"version"`
}
type ticket struct {
	workRef
	Task         assignment `json:"task"`
	Requirements contract   `json:"requirements"`
}
type submission struct {
	workRef
	Output string `json:"output"`
}

// Queued work and evidence live in the originating private session. Keep
// only references in the overview so another audience never gets its text.
func readWorkEvent(ss *session.Session, seq int64, kind, id string, dst any) bool {
	if seq <= 0 {
		return false
	}
	for e := range ss.Backward() {
		if e.Seq > seq {
			continue
		}
		var ref workRef
		return e.Seq == seq && e.Type == kind && e.Decode(&ref) == nil && ref.ID == id && e.Decode(dst) == nil
	}
	return false
}

type workRuntime struct {
	wake    chan struct{}
	active  sync.Map // job -> context.CancelFunc
	slots   sync.Mutex
	running int
	writing bool
	changed chan struct{}
}

// Foreground and detached work share the same limit and exclusive writer.
func (s *Service) acquire(ctx context.Context, write bool) bool {
	for {
		cap := max(1, s.snapshot().Settings.Parallel)
		s.slots.Lock()
		if !s.writing && s.running < cap && (!write || s.running == 0) {
			s.running++
			s.writing = write
			s.slots.Unlock()
			return true
		}
		if s.changed == nil {
			s.changed = make(chan struct{})
		}
		changed := s.changed
		s.slots.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-changed:
		}
	}
}
func (s *Service) release(write bool) {
	s.slots.Lock()
	s.running--
	if write {
		s.writing = false
	}
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
	s.slots.Unlock()
}
func pendingWork(j Job) bool {
	return j.Status == "queued" || j.Status == "running" || j.Status == "reviewing" || j.Pending
}
func keepJobs(jobs []Job) []Job {
	n := len(jobs) - 100
	if n <= 0 {
		return jobs
	}
	return slices.DeleteFunc(jobs, func(j Job) bool {
		if n > 0 && !pendingWork(j) {
			n--
			return true
		}
		return false
	})
}
func backgroundTask(t assignment) bool {
	if t.Write || len(t.After) > 0 || t.Agent != "" && t.Agent != "temporary" {
		return false
	}
	for _, key := range t.Checks {
		if !strings.HasPrefix(key, "answer:") && !strings.HasPrefix(key, "json:") && !strings.HasPrefix(key, "tool:") {
			return false
		}
	}
	return true
}

func (s *Service) install(jobs []Job) error {
	var cancel []string
	first := jobs[0]
	err := s.change(func(d *state) error {
		count := 0
		for i, j := range d.Jobs {
			if j.Matter == first.Matter {
				if j.Version >= first.Version {
					return errors.New("stale matter version")
				}
				if pendingWork(j) {
					if !j.Background {
						return errors.New("foreground work still running")
					}
					d.Jobs[i].Status = "cancelled"
					d.Jobs[i].Pending = false
					cancel = append(cancel, j.ID)
				}
			} else if j.Background && pendingWork(j) {
				count++
			}
		}
		if first.Background && count+len(jobs) > 32 {
			return errors.New("too many outstanding tasks")
		}
		d.Jobs = keepJobs(append(d.Jobs, jobs...))
		return nil
	})
	if err == nil {
		s.stopWorkers(cancel)
	}
	return err
}
func (s *Service) stopWorkers(ids []string) {
	for _, id := range ids {
		if stop, ok := s.active.Load(id); ok {
			stop.(context.CancelFunc)()
		}
	}
}

func (s *Service) enqueueWork(ctx context.Context, c tools.Call, jobs []Job, tasks []assignment) tools.Result {
	in := s.activeInput()
	if ctx.Err() != nil || !s.privateInput(in) || in.Tag != "" || in.Session != s.a.Spec().Session || c.CheckAccess != nil && !c.CheckAccess() {
		return tools.Errorf("private desktop conversation required for background work")
	}
	now := time.Now()
	for i, t := range tasks {
		j := &jobs[i]
		j.Background = true
		j.Updated, j.Expires = now, now.Add(24*time.Hour)
		j.Scope = s.a.VerificationScope(j.Session)
		ev, err := c.Session.Append(requested, c.Agent, ticket{workRef: workRef{j.ID, j.Version}, Task: t, Requirements: t.contract})
		if err != nil {
			return tools.Errorf("cannot save background work")
		}
		j.Ticket = ev.Seq
	}
	if err := s.install(jobs); err != nil {
		return tools.Errorf("%v", err)
	}
	s.signal()
	b, _ := json.Marshal(map[string]any{"matter": jobs[0].Matter, "version": jobs[0].Version, "status": "queued", "steps": len(jobs)})
	return tools.Result{Content: string(b)}
}

func (s *Service) sameScope(j Job) bool {
	if !j.Background || j.Agent != "" || s.a.Spec().Session != j.Session || j.Scope == "" || s.a.VerificationScope(j.Session) != j.Scope {
		return false
	}
	m, err := s.reg.Sessions().Meta(j.Session)
	return err == nil && !m.Deleted && m.Kind == "agent" && len(m.SourceTeams) == 0 && len(m.Agents) == 1 && m.Agents[0] == s.a.ID()
}
func (s *Service) allowedWork(j Job) bool {
	if !s.sameScope(j) || !time.Now().Before(j.Expires) {
		return false
	}
	for _, v := range s.snapshot().Jobs {
		if v.ID == j.ID {
			return v.Version == j.Version && v.Status != "cancelled" && v.Scope == j.Scope
		}
	}
	return false
}
func (s *Service) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}
func (s *Service) startWork() {
	s.wake = make(chan struct{}, 1)
	s.c.Go(func(ctx context.Context) {
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-s.wake:
			case <-ticker.C:
			}
			if s.a.Paused() {
				continue
			}
			d := s.snapshot()
			for _, j := range d.Jobs {
				if !j.Background || j.Status != "queued" && j.Status != "reviewing" {
					continue
				}
				taskCtx, stop := context.WithDeadline(ctx, j.Expires)
				if _, busy := s.active.LoadOrStore(j.ID, stop); busy {
					stop()
					continue
				}
				s.c.Go(func(_ context.Context) {
					defer stop()
					defer s.signal()
					defer s.active.Delete(j.ID)
					s.runWork(taskCtx, j)
				})
			}
			s.reportWork(d.Jobs)
		}
	})
	s.signal()
}
func (s *Service) runWork(ctx context.Context, j Job) {
	ss, err := s.reg.Sessions().Get(j.Session)
	var t ticket
	if err != nil || !s.allowedWork(j) || !readWorkEvent(ss, j.Ticket, requested, j.ID, &t) || t.Version != j.Version || t.Requirements.Matter != j.Matter || !backgroundTask(t.Task) {
		j.Status = "cancelled"
		_ = s.record(j)
		return
	}
	t.Task.contract = t.Requirements
	c := tools.Call{ID: j.ID, Agent: s.a.ID(), Session: ss, Mode: agent.ModeReadOnly}
	settings := s.snapshot().Settings
	settings.Review = true
	s.execute(ctx, c, t.Task, j, "", settings)
}

func (s *Service) stopMatter(id string) error {
	var ids []string
	err := s.change(func(d *state) error {
		for i, j := range d.Jobs {
			if j.Background && j.Matter == id && pendingWork(j) {
				d.Jobs[i].Status = "cancelled"
				d.Jobs[i].Pending = false
				ids = append(ids, j.ID)
			}
		}
		if len(ids) == 0 {
			return errors.New("matter is no longer running")
		}
		return nil
	})
	if err == nil {
		s.stopWorkers(ids)
	}
	return err
}

// A durable queue receipt closes the delivery gap after a restart. If the
// app exited after enqueue but before recording delivery, don't enqueue again.
func (s *Service) reportWork(jobs []Job) {
	if !s.a.Idle() || exhausted(s.snapshot()) {
		return
	}
	for _, j := range jobs {
		if !j.Pending {
			continue
		}
		if !s.allowedWork(j) {
			j.Pending = false
			j.Status = "cancelled"
			_ = s.record(j)
			continue
		}
		ss, err := s.reg.Sessions().Get(j.Session)
		if err != nil {
			return
		}
		var report submission
		if j.Status == "completed" && !readWorkEvent(ss, j.Submission, submitted, j.ID, &report) {
			return
		}
		tag := reportTag + j.ID
		sent := false
		for e := range ss.Backward() {
			if e.Seq <= j.Ticket {
				break
			}
			if e.Type == session.TypeInputQueued {
				var in agent.Input
				if e.Decode(&in) == nil && in.Tag == tag {
					sent = true
					break
				}
			}
		}
		if !sent {
			data, _ := json.Marshal(map[string]string{"task": j.Title, "status": j.Status, "result": report.Output})
			if !s.allowedWork(j) {
				return
			}
			_, err = s.a.Enqueue(agent.Input{Session: j.Session, From: "primary-report", Text: string(data), Tag: tag, Queue: true, Mode: agent.ModeReadOnly, Scope: s.reg.ConversationScope(s.a.ID(), j.Session)})
			if err != nil {
				return
			}
		}
		j.Pending = false
		_ = s.record(j)
		return
	}
}

func (s *Service) retire(sid string) {
	if !slices.ContainsFunc(s.snapshot().Jobs, func(j Job) bool { return j.Session == sid }) {
		return
	}
	var ids []string
	err := s.change(func(d *state) error {
		d.Jobs = slices.DeleteFunc(d.Jobs, func(j Job) bool {
			if j.Session != sid {
				return false
			}
			ids = append(ids, j.ID)
			return true
		})
		return nil
	})
	s.stopWorkers(ids)
	if err != nil {
		s.c.Log().Warn("cannot retire primary jobs", "err", err)
	}
}
