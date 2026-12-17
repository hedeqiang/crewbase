package followups

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/features/schedule"
)

// Restart from the real on-disk claim, first without a queue receipt, then
// with a persisted receipt (including one later cancelled by the user).
func TestInterruptedFollowup(t *testing.T) {
	for _, scenario := range []string{"before queue", "after queue", "cancelled", "changed audience", "conflicting receipt", "approved replay"} {
		t.Run(scenario, func(t *testing.T) {
			root := t.TempDir()
			clk := &clock{t: time.Now().Truncate(time.Second)}
			e := newEnv(t, root, clk)
			a, err := e.agents.Create(agent.Spec{Name: "Ops"})
			if err != nil {
				t.Fatal(err)
			}
			a.Pause()
			due := clk.now().Add(time.Hour)
			f, err := e.s.Set(a.ID(), "", due, "check release")
			if err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(root, "schedule.json")
			var claim []byte
			e.sched.Handle(e.h.Root(), Owner, func(ctx context.Context, firing schedule.Firing) error {
				var err error
				claim, err = os.ReadFile(path)
				if err != nil {
					return err
				}
				if scenario == "after queue" || scenario == "cancelled" {
					return e.s.fire(ctx, firing)
				}
				return nil
			})
			clk.add(time.Hour)
			var oldToken string
			if scenario == "approved replay" {
				clk.add(time.Hour)
				e.sched.Tick(t.Context())
				j, _ := e.sched.Get(f.ID)
				oldToken = j.Miss.Token
				if err := e.sched.Resolve(t.Context(), f.ID, oldToken, true); err != nil {
					t.Fatal(err)
				}
			} else {
				e.sched.Tick(t.Context())
			}
			if len(claim) == 0 {
				t.Fatal("claim was not persisted")
			}
			if scenario == "cancelled" {
				if q := a.Queue(); len(q) != 1 || !a.Cancel(q[0].ID) {
					t.Fatal("could not cancel input")
				}
			}
			if scenario == "conflicting receipt" {
				in, err := a.Enqueue(agent.Input{Tag: "followup:" + f.ID, From: Owner})
				if err != nil || !a.Cancel(in.ID) {
					t.Fatal("could not record an unscoped receipt", err)
				}
			}
			if scenario == "changed audience" {
				if err := a.Update(func(sp *agent.Spec) { sp.Team = "other" }); err != nil {
					t.Fatal(err)
				}
			}
			e.h.Close()
			if err := os.WriteFile(path, claim, 0600); err != nil {
				t.Fatal(err)
			}
			restart := func() {
				e = newEnv(t, root, clk)
				a, _ = e.agents.Get(f.Agent)
				e.sched.Tick(t.Context())
			}
			restart()
			pending := e.s.List(a.ID())
			switch scenario {
			case "after queue", "cancelled":
				expected := 0
				if scenario == "after queue" {
					expected = 1
				}
				if len(pending) != 0 || len(a.Queue()) != expected {
					t.Fatalf("receipt ignored: %v, queue %v", pending, a.Queue())
				}
			case "changed audience", "conflicting receipt":
				if len(pending) != 1 || pending[0].ScheduleError == "" || pending[0].Miss != nil || len(a.Queue()) != 0 {
					t.Fatalf("unexpected recovery with unverified scope: %v", pending)
				}
			default:
				if len(pending) != 1 || pending[0].Miss == nil || pending[0].Miss.Token == "" ||
					pending[0].Miss.Token == oldToken || !pending[0].Due.Equal(due) || len(a.Queue()) != 0 {
					t.Fatalf("want a new pending decision without auto-delivery: %+v", pending)
				}
				token := pending[0].Miss.Token
				e.h.Close()
				restart()
				if err := e.sched.Resolve(t.Context(), f.ID, token, true); err != nil {
					t.Fatal(err)
				}
				if err := e.sched.Resolve(t.Context(), f.ID, token, true); err == nil {
					t.Fatal("decision consumed twice")
				}
				e.h.Close()
				restart()
				if q := a.Queue(); len(q) != 1 || q[0].Session != f.Session || q[0].Mode != agent.ModeReadOnly || len(e.s.List(a.ID())) != 0 {
					t.Fatalf("expected one read-only input in original conversation: %v", q)
				}
			}
		})
	}
}
