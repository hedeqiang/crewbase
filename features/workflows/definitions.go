package workflows

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/features/schedule"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
)

func jobID(wfID string) string { return "wf-" + wfID }

func (s *Service) path(id string) string { return filepath.Join(s.dir, id+".json") }

// A temporarily unreadable or invalid definition still owns its name and
// trigger. Only a missing file is evidence that the definition was deleted.
func (s *Service) fileMissing(id string) bool {
	if s.dir == "" {
		return true
	}
	_, err := os.Lstat(s.path(id))
	return os.IsNotExist(err)
}

func (s *Service) load() error {
	if s.dir == "" {
		return nil
	}
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return err
	}
	ents, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.dir, e.Name()))
		if err != nil {
			s.c.Log().Warn("read workflow file", "file", e.Name(), "err", err)
			continue
		}
		var wf Workflow
		if json.Unmarshal(b, &wf) != nil || !idRe.MatchString(wf.ID) || wf.ID+".json" != e.Name() {
			s.c.Log().Warn("skipping invalid workflow file", "file", e.Name())
			continue
		}
		// Older definitions did not persist identities. Bind them once
		// on upgrade, and leave invalid ones inert until edited.
		if len(wf.Participants) == 0 && len(agentIDs(wf)) > 0 {
			if bound, err := s.Check(wf); err == nil {
				if err := s.writeDefinition(wf.ID, bound); err != nil {
					return err
				}
				wf = bound
			}
		}
		s.defs[wf.ID] = wf
	}
	return nil
}

func cloneWorkflow(wf Workflow) Workflow {
	wf.Participants = maps.Clone(wf.Participants)
	wf.Steps = slices.Clone(wf.Steps)
	for i := range wf.Steps {
		st := &wf.Steps[i]
		st.AcceptanceCriteria = slices.Clone(st.AcceptanceCriteria)
		st.Deliverables = slices.Clone(st.Deliverables)
		st.Parallel = slices.Clone(st.Parallel)
		for j := range st.Parallel {
			sub := &st.Parallel[j]
			sub.AcceptanceCriteria = slices.Clone(sub.AcceptanceCriteria)
			sub.Deliverables = slices.Clone(sub.Deliverables)
		}
		if st.Approval != nil {
			g := *st.Approval
			st.Approval = &g
		}
	}
	return wf
}

func (s *Service) view(wf Workflow) View {
	wf = cloneWorkflow(wf)
	v := View{Workflow: wf}
	if j, ok := s.sched.Get(jobID(wf.ID)); ok && j.Owner == Owner {
		v.Miss, v.ScheduleError = j.Miss, j.LastErr
		v.Job, v.NextRun, v.LastRun = j.ID, j.NextFire, j.LastFire
		if j.IsWebhook() {
			v.Hook = "/api/hooks/" + j.ID
		}
	}
	return v
}

type triggerRef struct {
	Workflow string `json:"workflow"`
	Version  string `json:"version"`
}

// syncJob changes a trigger in one scheduler operation. In-place edits keep
// delivery history and idempotency keys. An unchanged spec keeps its deadline.
func (s *Service) syncJob(wf Workflow, webhookRef string) (string, error) {
	id := jobID(wf.ID)
	j, exists := s.sched.Get(id)
	if exists && j.Owner != Owner {
		if wf.Trigger == TriggerManual {
			return "", nil
		}
		return "", fmt.Errorf("schedule job %s belongs to another owner", id)
	}
	if wf.Trigger == TriggerManual {
		if exists {
			return "", s.sched.Remove(id)
		}
		return "", nil
	}
	ref := triggerRef{Workflow: wf.ID, Version: wf.Updated.Format(time.RFC3339Nano)}
	var previous triggerRef
	if exists && j.Spec == wf.Trigger && j.Name == wf.Name && j.MissPolicy == wf.MissPolicy &&
		json.Unmarshal(j.Payload, &previous) == nil && previous == ref {
		// Do not re-plan an already scheduled occurrence during startup.
		return "", nil
	}
	payload, err := json.Marshal(ref)
	if err != nil {
		return "", err
	}
	if exists {
		j, err = s.sched.Update(id, func(j *schedule.Job) {
			j.Name, j.Spec, j.MissPolicy, j.Payload = wf.Name, wf.Trigger, wf.MissPolicy, payload
		})
	} else {
		j, err = s.sched.AddWithState(schedule.Job{ID: id, Owner: Owner, Name: wf.Name, Spec: wf.Trigger, MissPolicy: wf.MissPolicy, Payload: payload}, true, webhookRef)
	}
	return j.Secret, err
}

// writeDefinition deletes the file when the new definition is absent.
func (s *Service) writeDefinition(id string, wf Workflow) error {
	if s.dir == "" {
		return nil
	}
	if wf.ID == "" {
		if err := os.Remove(s.path(id)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	b, err := json.MarshalIndent(wf, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(s.path(id), b, 0o600)
}

// commitDefinition runs under editMu. The scheduler rolls back its own
// failed writes. Restore the previous definition file as well and publish
// only after both writes have succeeded. Startup reconciliation handles a
// process exit between the two writes.
func (s *Service) commitDefinition(before, after Workflow, webhookRef string) (View, error) {
	id := after.ID
	trigger := after
	if id == "" {
		id = before.ID
		trigger = Workflow{ID: id, Trigger: TriggerManual}
	}
	if err := s.writeDefinition(id, after); err != nil {
		return View{}, err
	}
	secret, err := s.syncJob(trigger, webhookRef)
	if err != nil {
		if restore := s.writeDefinition(id, before); restore != nil {
			return View{}, errors.Join(err, fmt.Errorf("restore workflow %s: %w", id, restore))
		}
		return View{}, err
	}
	s.mu.Lock()
	if after.ID == "" {
		delete(s.defs, id)
	} else {
		s.defs[id] = after
	}
	s.mu.Unlock()
	if after.ID == "" {
		return View{}, nil
	}
	v := s.view(after)
	v.Secret = secret
	return v, nil
}

// Create validates, persists and schedules a workflow.
func (s *Service) Create(wf Workflow) (View, error) {
	return s.create(wf, "", false)
}

// Restore checks that the original participants still own their roles.
func (s *Service) Restore(wf Workflow, webhookRef string) (View, error) {
	return s.create(wf, webhookRef, true)
}

func (s *Service) create(wf Workflow, webhookRef string, restore bool) (View, error) {
	saved := wf.Participants
	wf, err := s.Check(wf)
	if err != nil {
		return View{}, err
	}
	if restore && !maps.EqualFunc(saved, wf.Participants, func(a, b Participant) bool { return a.Team == b.Team && a.Created.Equal(b.Created) }) {
		return View{}, errors.New("workflow participants changed, review the definition before restoring")
	}
	if err := upcoming(wf.Trigger); err != nil {
		return View{}, err
	}
	s.editMu.Lock()
	defer s.editMu.Unlock()
	s.mu.Lock()
	if wf.ID == "" {
		base := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(wf.Name), "-"), "-")
		if base == "" || !idRe.MatchString(base) {
			base = "workflow"
		}
		if len(base) > 50 {
			base = strings.TrimRight(base[:50], "-")
		}
		wf.ID = base
		for i := 2; s.defs[wf.ID].ID != ""; i++ {
			wf.ID = fmt.Sprintf("%s-%d", base, i)
		}
	} else if _, ok := s.defs[wf.ID]; ok {
		s.mu.Unlock()
		return View{}, fmt.Errorf("workflow %s exists", wf.ID)
	}
	s.mu.Unlock()
	if !s.fileMissing(wf.ID) {
		return View{}, fmt.Errorf("workflow %s already has a definition on disk", wf.ID)
	}
	now := time.Now().UTC()
	wf.Created, wf.Updated = now, now
	return s.commitDefinition(Workflow{}, wf, webhookRef)
}

// upcoming refuses a trigger that would never start the workflow, such as
// a one-time "at" in the past: it would be saved with no next run and
// nothing would ever tell the person why it stays silent. Check cannot do
// this, since it also rebinds stored definitions whose time has passed.
func upcoming(trigger string) error {
	if trigger == TriggerManual || trigger == TriggerWebhook {
		return nil
	}
	sp, err := schedule.Parse(trigger)
	if err != nil {
		return fmt.Errorf("trigger: %w", err)
	}
	if sp.Next(time.Now()).IsZero() {
		return fmt.Errorf("trigger %q would never run: its time has already passed", trigger)
	}
	return nil
}

var errStaleDefinition = errors.New("workflow changed since it was opened; reload before saving")

// Update replaces a definition. Clients that supply Updated can only
// replace the revision they read, even when two requests race.
func (s *Service) Update(id string, wf Workflow) (View, error) {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	s.mu.Lock()
	cur, ok := s.defs[id]
	s.mu.Unlock()
	if !ok {
		return View{}, fmt.Errorf("workflow %s not found", id)
	}
	if !wf.Updated.IsZero() && !wf.Updated.Equal(cur.Updated) {
		return View{}, errStaleDefinition
	}
	wf.ID = id
	wf, err := s.Check(wf)
	if err != nil {
		return View{}, err
	}
	// Only a changed trigger: a one-time workflow that already ran must
	// stay editable.
	if wf.Trigger != cur.Trigger {
		if err := upcoming(wf.Trigger); err != nil {
			return View{}, err
		}
	}
	wf.Created, wf.Updated = cur.Created, time.Now().UTC()
	return s.commitDefinition(cur, wf, "")
}

// Delete removes a definition and its trigger (run sessions stay).
func (s *Service) Delete(id string) error {
	s.editMu.Lock()
	defer s.editMu.Unlock()
	s.mu.Lock()
	cur, ok := s.defs[id]
	s.mu.Unlock()
	if !ok {
		return fmt.Errorf("workflow %s not found", id)
	}
	_, err := s.commitDefinition(cur, Workflow{}, "")
	return err
}

// Get returns a workflow.
func (s *Service) Get(id string) (View, bool) {
	s.mu.Lock()
	wf, ok := s.defs[id]
	s.mu.Unlock()
	if !ok {
		return View{}, false
	}
	return s.view(wf), true
}

// List returns all workflows ordered by creation.
func (s *Service) List() []View {
	s.mu.Lock()
	wfs := make([]Workflow, 0, len(s.defs))
	for _, wf := range s.defs {
		wfs = append(wfs, wf)
	}
	s.mu.Unlock()
	sort.Slice(wfs, func(i, j int) bool {
		if wfs[i].Created.Equal(wfs[j].Created) {
			return wfs[i].ID < wfs[j].ID
		}
		return wfs[i].Created.Before(wfs[j].Created)
	})
	out := make([]View, 0, len(wfs))
	for _, wf := range wfs {
		out = append(out, s.view(wf))
	}
	return out
}

// reconcileJobs makes schedule jobs match the loaded definitions.
func (s *Service) reconcileJobs() {
	for _, j := range s.sched.List(Owner) {
		id := strings.TrimPrefix(j.ID, "wf-")
		if _, ok := s.Get(id); !ok && idRe.MatchString(id) && s.fileMissing(id) {
			if err := s.sched.Remove(j.ID); err != nil {
				s.c.Log().Warn("remove orphan workflow trigger", "job", j.ID, "err", err)
			}
		}
	}
	for _, v := range s.List() {
		if _, err := s.syncJob(v.Workflow, ""); err != nil {
			s.c.Log().Warn("workflow trigger", "workflow", v.ID, "err", err)
		}
	}
}
