package primary

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/notify"
	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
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
	Mode string `json:"mode,omitempty"`
	workRef
	Task         assignment `json:"task"`
	Requirements contract   `json:"requirements"`
}
type submission struct {
	Complete bool `json:"complete,omitempty"`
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

var workChanged = kernel.NewEmit[string]("primary/changed")

func (s *Service) notifyChange() {
	if s.c != nil && s.a != nil {
		workChanged.Emit(s.c, s.a.ID())
	}
}

type workRuntime struct {
	typingUntil atomic.Int64
	delivery    sync.Mutex
	wake        chan struct{}
	active      sync.Map // job -> context.CancelFunc
	slots       sync.Mutex
	running     int
	writing     bool
	changed     chan struct{}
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
func (j *Job) cancelWork() {
	j.Status, j.Pending, j.Report, j.ReportInput = "cancelled", false, "", ""
}
func pendingWork(j Job) bool {
	return j.Status == "queued" || j.Status == "running" || j.Status == "reviewing" || j.Pending || j.Report == "queued"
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

func ownerBackgroundTask(t assignment) bool {
	return len(t.After) == 0
}

func (s *Service) install(jobs []Job) error {
	s.delivery.Lock()
	defer s.delivery.Unlock()
	var cancel []string
	first := jobs[0]
	err := s.change(func(d *state) error {
		if first.Remote && (!d.Settings.Remote || d.RemoteScope != first.Peer) {
			return errors.New("remote permission changed")
		}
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
					d.Jobs[i].cancelWork()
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
		s.notifyChange()
	}
	return err
}
func (d *state) cancelRemote() []string {
	var ids []string
	for i, j := range d.Jobs {
		if j.Remote && pendingWork(j) {
			d.Jobs[i].cancelWork()
			ids = append(ids, j.ID)
		}
	}
	return ids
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
	if ctx.Err() != nil || !s.ownerRootInput(in, s.snapshot()) || (in.Tag != "" && !strings.HasPrefix(in.Tag, "im:")) || c.CheckAccess != nil && !c.CheckAccess() {
		return tools.Errorf("authorized private owner conversation required for background work")
	}
	now := time.Now()
	for i, t := range tasks {
		j := &jobs[i]
		if strings.HasPrefix(in.Tag, "im:") {
			j.LinkID = s.snapshot().Links[in.Personal].ID
			if j.LinkID == "" {
				return tools.Errorf("private link revoked")
			}
		}
		j.Background = true
		j.Updated, j.Expires = now, now.Add(24*time.Hour)
		j.Scope = s.a.VerificationScope(j.Session)
		ev, err := c.Session.Append(requested, c.Agent, ticket{Mode: agent.Stricter(c.Mode, s.a.Mode()), workRef: workRef{j.ID, j.Version}, Task: t, Requirements: t.contract})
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
	if !j.Background || j.Scope == "" || s.a.VerificationScope(j.Session) != j.Scope {
		return false
	}
	if j.Agent != "" {
		a, ok := s.reg.Get(j.Agent)
		if !ok || identity(a.Spec()) != j.Identity || !s.allowed(a.Spec(), s.snapshot()) {
			return false
		}
	}
	m, err := s.reg.Sessions().Meta(j.Session)
	if err != nil || m.Deleted || len(m.Agents) != 1 || m.Agents[0] != s.a.ID() || len(m.SourceTeams) > 0 {
		return false
	}
	if m.Kind == "im" && j.LinkID != "" {
		d := s.snapshot()
		if d.Settings.RestrictPrivateDM {
			return false
		}
		for key, link := range d.Links {
			if link.ID == j.LinkID && s.a.OwnsAudience(key, "dm") {
				return true
			}
		}
	}
	return m.Kind == "agent" && s.a.Spec().Session == j.Session && j.LinkID == ""
}
func (s *Service) allowedWork(j Job) bool {
	if !s.sameScope(j) || !time.Now().Before(j.Expires) {
		return false
	}
	d := s.snapshot()
	if j.Remote && (s.peer == nil || !d.Settings.Remote || j.Peer != fingerprint(s.peer)) {
		return false
	}
	for _, v := range d.Jobs {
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
			if slices.ContainsFunc(d.Jobs, func(j Job) bool { return (j.Pending || j.Report == "queued") && time.Since(j.Updated) >= time.Second }) {
				s.reportWork(d.Jobs)
			}
		}
	})
	s.signal()
}
func (s *Service) runWork(ctx context.Context, j Job) {
	ss, err := s.reg.Sessions().Get(j.Session)
	var t ticket
	if err != nil || !s.allowedWork(j) || !readWorkEvent(ss, j.Ticket, requested, j.ID, &t) || t.Version != j.Version || t.Requirements.Matter != j.Matter || (!backgroundTask(t.Task) && !ownerBackgroundTask(t.Task)) {
		j.Status = "cancelled"
		_ = s.record(j)
		return
	}
	t.Task.contract = t.Requirements
	mode := agent.ModeReadOnly
	if j.Write {
		if (t.Mode != agent.ModeAsk && t.Mode != agent.ModeSandbox && t.Mode != agent.ModeHost) || s.a.Mode() == agent.ModeReadOnly {
			j.Status = "cancelled"
			_ = s.record(j)
			return
		}
		mode = agent.Stricter(s.a.Mode(), t.Mode)
	}
	c := tools.Call{ID: j.ID, Agent: s.a.ID(), Session: ss, Mode: mode, OwnerConfirmed: j.Write}
	settings := s.snapshot().Settings
	settings.Review = settings.Review || j.Status == "reviewing"
	s.execute(ctx, c, t.Task, j, "", settings)
}

func (s *Service) stopMatter(id string) error {
	s.delivery.Lock()
	defer s.delivery.Unlock()
	var ids []string
	err := s.change(func(d *state) error {
		for i, j := range d.Jobs {
			if j.Background && j.Matter == id && pendingWork(j) {
				d.Jobs[i].cancelWork()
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
		s.notifyChange()
	}
	return err
}

func (s *Service) quiet() bool {
	if time.Now().UnixMilli() < s.typingUntil.Load() {
		return true
	}
	n, ok := kernel.Lookup[*notify.Service](s.c, notify.ServiceKey)
	return ok && n.QuietNow()
}
func (s *Service) reportWork(jobs []Job) {
	s.delivery.Lock()
	defer s.delivery.Unlock()
	if !s.a.Idle() {
		return
	}
	if !slices.ContainsFunc(jobs, func(j Job) bool { return j.Pending || j.Report == "queued" }) {
		return
	}
	if exhausted(s.snapshot()) || s.quiet() {
		return
	}
	if err := s.restoreReports(false); err != nil {
		return
	}
	jobs = s.snapshot().Jobs
	var batch []Job
	for _, j := range jobs {
		if !j.Pending {
			continue
		}
		if !s.allowedWork(j) {
			j.cancelWork()
			_ = s.record(j)
			continue
		}
		if len(batch) > 0 && (batch[0].Session != j.Session || batch[0].Scope != j.Scope) {
			continue
		}
		batch = append(batch, j)
		if len(batch) >= 6 {
			break
		}
	}
	if len(batch) == 0 {
		return
	}
	sid := batch[0].Session
	ss, err := s.reg.Sessions().Get(sid)
	if err != nil {
		return
	}
	total := 0
	var items []map[string]string
	var ids []string
	for _, j := range batch {
		var result submission
		if j.Status == "completed" && (!readWorkEvent(ss, j.Submission, submitted, j.ID, &result) || result.Version != j.Version || !result.Complete && strings.HasSuffix(result.Output, "…")) {
			j.Status, j.Issue, j.Pending, j.Report = "blocked", "evidence", false, "failed"
			_ = s.record(j)
			continue
		}
		// Bound the report context without cutting any individual result.
		if len(items) > 0 && total+len(result.Output) > reviewBytes {
			break
		}
		total += len(result.Output)
		items = append(items, map[string]string{"task": j.Title, "status": j.Status, "result": result.Output})
		ids = append(ids, reportKey(j))
	}
	if len(ids) > 0 {
		data, _ := json.Marshal(items)
		if !s.a.Idle() || !s.sameScope(batch[0]) {
			return
		}
		in := agent.Input{ID: session.NewID("in"), Session: sid, From: "primary-report", Text: string(data), Tag: reportTag + strings.Join(ids, ","), Queue: true, Mode: agent.ModeReadOnly, Scope: s.reg.ConversationScope(s.a.ID(), sid)}
		_, err = s.a.EnqueueWithReceipt(in, func() {
			// Called after the durable event, before the agent can claim it.
			if err := s.change(func(d *state) error {
				for i := range d.Jobs {
					j := &d.Jobs[i]
					if j.Pending && slices.Contains(ids, reportKey(*j)) {
						j.Pending, j.Report, j.ReportInput = false, "queued", in.ID
					}
				}
				return nil
			}); err != nil {
				s.c.Log().Warn("report receipt pending recovery", "err", err)
			}
		})
		if err == nil {
			s.notifyChange()
		}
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
	s.notifyChange()
	if err != nil {
		s.c.Log().Warn("cannot retire primary jobs", "err", err)
	}
}
