package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestWebhookIdentity(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	creds := credentials.New()
	creds.SetBackend("vault", credentials.NewMemory())
	h.Root().MustProvide(credentials.ServiceKey, creds)
	dir := t.TempDir()
	s, err := New(h.Root(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	def := Job{ID: "stable", Owner: "test", Spec: "webhook"}
	j, err := s.Add(def)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(def); err == nil {
		t.Fatal("duplicate job accepted")
	}
	s, err = New(h.Root(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !s.CheckSecret(j.ID, j.Secret) {
		t.Fatal("duplicate add rotated the original secret")
	}
	if err := s.Remove(j.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := creds.Resolve(t.Context(), j.SecretRef); !errors.Is(err, credentials.ErrNotFound) {
		t.Fatalf("removed webhook left a vault entry: %v", err)
	}
}

func TestJobSnapshotsAreIsolated(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	clk := &clock{t: time.Now().Truncate(time.Second)}
	s, err := New(h.Root(), "", clk.now)
	if err != nil {
		t.Fatal(err)
	}
	s.Handle(h.Root(), "test", func(_ context.Context, f Firing) error {
		f.Job.Payload[0] = '7'
		return nil
	})
	body := json.RawMessage("1")
	j, err := s.Add(Job{Owner: "test", Spec: "every 1m", MissPolicy: Ask, Payload: body})
	if err != nil {
		t.Fatal(err)
	}
	body[0] = '2'
	j.Payload[0] = '3'
	clk.add(time.Hour)
	s.Tick(t.Context())
	got, _ := s.Get(j.ID)
	if got.Miss == nil || got.Miss.Token == "" {
		t.Fatal("no pending decision")
	}
	token := got.Miss.Token
	got.Miss.Token = ""
	s.List("test")[0].Payload[0] = '4'
	if _, err := s.Update(j.ID, func(j *Job) { j.Payload[0] = '5'; j.Spec = "invalid" }); err == nil {
		t.Fatal("invalid edit accepted")
	}
	if err := s.Resolve(t.Context(), j.ID, token, true); err != nil {
		t.Fatal(err)
	}
	got, _ = s.Get(j.ID)
	if string(got.Payload) != "1" || got.Fires != 1 {
		t.Fatalf("aliased job: %+v", got)
	}
}

func TestHandlerCanReadAndRemoveOwnJob(t *testing.T) {
	h := kernel.NewHost(nil)
	s, err := New(h.Root(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.Add(Job{Owner: "test", Spec: "webhook"})
	if err != nil {
		t.Fatal(err)
	}
	s.Handle(h.Root(), "test", func(_ context.Context, f Firing) error {
		got, ok := s.Get(j.ID)
		if !ok || got.Fires != 1 || got.LastKey != f.Key {
			return errors.New("missing delivery claim")
		}
		if err := s.Remove(j.ID); err != nil {
			return err
		}
		_, err := s.Add(Job{ID: j.ID, Owner: "test", Spec: "every 1m"})
		if err != nil {
			return err
		}
		return errors.New("old delivery failed")
	})
	done := make(chan error, 1)
	go func() { done <- s.Trigger(t.Context(), j.ID, "once", nil) }()
	select {
	case err := <-done:
		defer h.Close()
		if err == nil || err.Error() != "old delivery failed" {
			t.Fatalf("handler error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("handler deadlocked on its own schedule")
	}
	if got, ok := s.Get(j.ID); !ok || got.Fires != 0 || got.LastErr != "" || got.IsWebhook() {
		t.Fatalf("late result changed replacement: %+v", got)
	}
}

func TestFailedWritePublishesNothing(t *testing.T) {
	h := kernel.NewHost(nil)
	defer h.Close()
	dir := t.TempDir()
	s, err := New(h.Root(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	j, err := s.Add(Job{Owner: "test", Spec: "every 1m"})
	if err != nil {
		t.Fatal(err)
	}
	changes := 0
	Changed.Listen(h.Root(), func(struct{}) { changes++ })
	if err := os.Remove(filepath.Join(dir, "schedule.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "schedule.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Add(Job{Owner: "test", Spec: "every 1m"}); err == nil {
		t.Fatal("add succeeded")
	}
	if _, err := s.Update(j.ID, func(j *Job) { j.Enabled = false }); err == nil {
		t.Fatal("update succeeded")
	}
	if got := s.List(""); len(got) != 1 || !got[0].Enabled || changes != 0 {
		t.Fatalf("failed write published a change: %d, jobs %+v", changes, got)
	}
}
