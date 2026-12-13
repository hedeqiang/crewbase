package library

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/features/attachments"
)

func TestEvidenceLifecycle(t *testing.T) {
	s := open(t)
	v := Viewer{Agent: "kai"}
	req := AddRequest{Name: "handbook.md", Agent: v.Agent, Private: true, Replace: true, Data: []byte("# 导言\n🍎\n## 交接\n代号松树")}
	it, err := s.Add(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	indexAll(s)
	it, body, err := s.readText(v, it.ID)
	if err != nil {
		t.Fatal(err)
	}
	start := len([]rune("# 导言\n🍎\n## 交接\n"))
	_, ref := describeSource(it, body, start)
	check := func(archived bool) {
		t.Helper()
		e, err := s.Evidence(v, ref)
		if err != nil || e.Heading != "交接" || e.Text != "代号松树" || e.Archived != archived {
			t.Fatal(e, err)
		}
	}
	deny := func(w Viewer, r Reference) {
		t.Helper()
		if _, err := s.Evidence(w, r); !errors.Is(err, ErrNotFound) {
			t.Fatalf("accepted %+v %+v: %v", w, r, err)
		}
	}
	check(false)
	deny(Viewer{Agent: "mia"}, ref)
	deny(Viewer{Team: "other"}, ref)
	for _, mutate := range []func(*Reference){
		func(r *Reference) { r.Created = "" }, func(r *Reference) { r.Digest = "" }, func(r *Reference) { r.From++ }, func(r *Reference) { r.To++ }, func(r *Reference) { r.SHA256 = "../../bad" },
	} {
		bad := ref
		mutate(&bad)
		deny(v, bad)
	}
	req.Data = []byte(strings.ReplaceAll(string(req.Data), "松树", "枫树"))
	next, err := s.Add(t.Context(), req)
	if err != nil || next.ID != it.ID || s.Body(it.ID) != "" {
		t.Fatal(next, err)
	}
	check(true)
	indexAll(s)
	check(true)
	bad := ref
	bad.SHA256 = next.SHA256
	deny(v, bad)
	deny(Viewer{Agent: "mia"}, ref)
	vs, err := s.Versions(v, it.ID)
	if err != nil || len(vs) != 1 {
		t.Fatal(vs, err)
	}
	restored, err := s.Restore(t.Context(), Viewer{}, it.ID, vs[0].ID, "desktop")
	if err != nil || restored.ID != it.ID || !restored.Private || restored.Agent != v.Agent {
		t.Fatal(restored, err)
	}
	indexAll(s)
	check(false)
	if err := os.WriteFile(s.File(it), []byte("outside change"), 0600); err != nil {
		t.Fatal(err)
	}
	deny(v, ref)
	if err := s.Delete(v, it.ID); err != nil {
		t.Fatal(err)
	}
	deny(v, ref)
	var count int
	if err := s.db.QueryRow("SELECT count(*) FROM source_text").Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}

type blockingOCR struct{ started, release chan struct{} }

func (o blockingOCR) OCRAvailable(context.Context) bool { return true }
func (o blockingOCR) Recognize(ctx context.Context, _ string, _ string, data []byte) (string, error) {
	if strings.HasSuffix(string(data), "old") {
		close(o.started)
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-o.release:
		}
		return "stale extraction", nil
	}
	return "new extraction", nil
}
func TestLateIndexCannotReplaceNewText(t *testing.T) {
	s := open(t)
	o := blockingOCR{make(chan struct{}), make(chan struct{})}
	s.ocr = func() attachments.OCR { return o }
	req := AddRequest{Name: "note.png", Data: []byte("\x89PNG\r\n\x1a\nold"), Replace: true}
	it, err := s.Add(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); s.index(t.Context(), it.ID) }()
	select {
	case <-o.started:
	case <-done:
		t.Fatal("expected OCR")
	}
	req.Data = []byte("\x89PNG\r\n\x1a\nnew")
	_, err = s.Add(t.Context(), req)
	indexAll(s)
	close(o.release)
	<-done
	if err != nil || s.Body(it.ID) != "new extraction" {
		t.Fatal(s.Body(it.ID), err)
	}
}
