package datasources

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeScoresCSV(t *testing.T, data string, mtime time.Time) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "stats.csv")
	if err := os.WriteFile(p, []byte("score\n"+data), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(p, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	return p
}

func newScoresSource(t *testing.T, data string) (*Service, DataSourceConfig) {
	t.Helper()
	svc, err := NewService(t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	a := writeScoresCSV(t, data, time.Unix(1600000000, 0))
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "scores", Driver: DriverSQLite, CSVPath: a}})
	if err != nil {
		t.Fatal(err)
	}
	return svc, ds.DataSourceConfig
}

func checkScores(t *testing.T, svc *Service, id, want string) {
	t.Helper()
	res, err := svc.ExecuteQuery(t.Context(), id, QueryRequest{Query: "SELECT AVG(score), COUNT(score) FROM stats"}, "user:test", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprint(res.Rows); got != want {
		t.Fatalf("avg/count %s, expected %s", got, want)
	}
}

func TestCSVNumericNAIsNull(t *testing.T) {
	svc, cfg := newScoresSource(t, "10\nNA\n")
	checkScores(t, svc, cfg.ID, "[[10 1]]")
	svc, cfg = newScoresSource(t, "2.5\nna\n")
	checkScores(t, svc, cfg.ID, "[[2.5 1]]")
	svc, cfg = newScoresSource(t, "NA\nEU\n")
	res, err := svc.ExecuteQuery(t.Context(), cfg.ID, QueryRequest{Query: "SELECT score FROM stats WHERE score = 'NA'"}, "user:test", "", "", "")
	if err != nil || len(res.Rows) != 1 {
		t.Fatalf("expected literal NA in text column, got %v, %v", res, err)
	}
}

func TestCSVSwitchSameNameAndTime(t *testing.T) {
	svc, cfg := newScoresSource(t, "10\n20\n")
	checkScores(t, svc, cfg.ID, "[[15 2]]")
	if _, err := svc.SyncSchema(t.Context(), cfg.ID); err != nil {
		t.Fatal(err)
	}
	cfg.CSVPath = writeScoresCSV(t, "30\n40\n", time.Unix(1600000000, 0))
	if _, err := svc.Update(cfg.ID, SaveRequest{DataSourceConfig: cfg}); err != nil {
		t.Fatal(err)
	}
	if saved, snap, ok := svc.Get(cfg.ID); !ok || snap != nil || saved.SchemaSyncedAt != "" {
		t.Fatal("old schema survived CSV switch")
	}
	checkScores(t, svc, cfg.ID, "[[35 2]]")
}

func TestCSVPreviewIsIsolated(t *testing.T) {
	svc, cfg := newScoresSource(t, "10\n20\n")
	checkScores(t, svc, cfg.ID, "[[15 2]]")
	draft := cfg
	draft.CSVPath = writeScoresCSV(t, "30\n40\n", time.Now().Add(time.Second))
	if r := svc.Test(t.Context(), SaveRequest{DataSourceConfig: draft}); !r.OK {
		t.Fatal(r.Error)
	}
	saved, _, ok := svc.Get(cfg.ID)
	if !ok || saved.CSVPath != cfg.CSVPath || saved.LastTestedAt != "" {
		t.Fatal("stored config changed")
	}
	checkScores(t, svc, cfg.ID, "[[15 2]]")
}

type failingReader struct{ sent bool }

func (r *failingReader) Read(p []byte) (int, error) {
	if r.sent {
		return 0, fmt.Errorf("connection reset")
	}
	r.sent = true
	return copy(p, "a,b\n1,"), nil
}

// An upload that is too large or breaks off halfway must not be kept: the
// cut-off file would be registered as a dataset and read as if complete.
func TestSaveUploadRejectsOversizedAndBrokenUploads(t *testing.T) {
	svc, err := NewService(t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	old := maxUploadBytes
	maxUploadBytes = 8
	t.Cleanup(func() { maxUploadBytes = old })

	left := func() []os.DirEntry {
		t.Helper()
		entries, err := os.ReadDir(svc.uploadDir())
		if err != nil {
			t.Fatal(err)
		}
		return entries
	}
	if _, err := svc.SaveUpload("big.csv", strings.NewReader("a,b\n1,2\n3,4\n")); err == nil {
		t.Fatal("an upload over the limit was accepted")
	}
	if _, err := svc.SaveUpload("cut.csv", &failingReader{}); err == nil {
		t.Fatal("an upload that failed halfway was accepted")
	}
	if got := left(); len(got) != 0 {
		t.Fatalf("rejected uploads left %d file(s) behind", len(got))
	}
	p, err := svc.SaveUpload("ok.csv", strings.NewReader("a,b\n1,2\n"))
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(p); err != nil || string(b) != "a,b\n1,2\n" {
		t.Fatalf("saved %q, %v", b, err)
	}
}
