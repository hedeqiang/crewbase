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
	// the file keeps its name, which names a CSV's table, and a second
	// upload of the same name does not replace the first
	p2, err := svc.SaveUpload("ok.csv", strings.NewReader("c\n3\n"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(p) != "ok.csv" || filepath.Base(p2) != "ok.csv" || p == p2 {
		t.Fatalf("saved as %s and %s", p, p2)
	}
	if b, _ := os.ReadFile(p); string(b) != "a,b\n1,2\n" {
		t.Fatalf("first upload replaced: %q", b)
	}
}

// Codes are not quantities: an employee number "0003", a zero-padded postcode
// or a 20-digit order number must come back as it was written.
func TestCSVKeepsCodesAsText(t *testing.T) {
	svc, err := NewService(t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	p := filepath.Join(t.TempDir(), "staff.csv")
	data := "\xef\xbb\xbf员工编号,邮编,订单号,年龄,月薪,比例\n" +
		"0003,010020,12345678901234567890,31,12000,0.5\n" +
		"0010,200000,12345678901234567891,28,15000.5,-0.25\n"
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "staff", Driver: DriverSQLite, CSVPath: p}})
	if err != nil {
		t.Fatal(err)
	}
	res, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Query: `SELECT 员工编号, 邮编, 订单号, 年龄, 月薪, 比例 FROM staff WHERE 员工编号 = '0003'`}, "user:test", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fmt.Sprintf("%#v", res.Rows), `[][]interface {}{[]interface {}{"0003", "010020", "12345678901234567890", 31, 12000, 0.5}}`; got != want {
		t.Fatalf("rows\n got %s\nwant %s", got, want)
	}
	// the quantities still add up as numbers
	res, err = svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Query: `SELECT SUM(年龄), SUM(月薪), SUM(比例) FROM staff`}, "user:test", "", "", "")
	if err != nil || fmt.Sprint(res.Rows) != "[[59 27000.5 0.25]]" {
		t.Fatalf("sums %v, %v", res, err)
	}
}

// A roster exported from a Chinese spreadsheet: the headers are Chinese and
// the phone numbers are bare digits. Neither may get past AutoMaskPII.
func TestCSVChineseRosterIsMasked(t *testing.T) {
	svc, err := NewService(t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	p := filepath.Join(t.TempDir(), "roster.csv")
	data := "姓名,手机号,联系方式,邮箱,身份证号,登录密码,部门\n" +
		"张伟,13931689555,13800138000,zhang@example.com,110101199001011234,hunter2,研发部\n" +
		"王芳,13968407815,13900139000,wang@example.com,11010119900101123X,s3cret,销售部\n"
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "roster", Driver: DriverSQLite, CSVPath: p, AutoMaskPII: true}})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := svc.SyncSchema(t.Context(), ds.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]MaskMode{"姓名": MaskNone, "手机号": MaskPartial, "邮箱": MaskPartial, "身份证号": MaskPartial, "登录密码": MaskRedact, "部门": MaskNone}
	for _, c := range snap.Tables[0].Columns {
		if m, ok := want[c.Name]; ok && c.AutoMask != m {
			t.Errorf("column %s: mask %q, want %q", c.Name, c.AutoMask, m)
		}
	}
	res, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Query: `SELECT * FROM roster ORDER BY 姓名`}, "user:test", "", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fmt.Sprint(res.Rows[0]), "[张伟 139****9555 138****8000 z***@example.com 110****234 [REDACTED] 研发部]"; got != want {
		t.Fatalf("row\n got %s\nwant %s", got, want)
	}
}

func TestQueryWithTrailingCommentRuns(t *testing.T) {
	svc, cfg := newScoresSource(t, "10\n20\n")
	for _, q := range []string{"SELECT COUNT(*) FROM stats -- all rows", "SELECT COUNT(*) FROM stats; -- done"} {
		res, err := svc.ExecuteQuery(t.Context(), cfg.ID, QueryRequest{Query: q}, "user:test", "", "", "")
		if err != nil || fmt.Sprint(res.Rows) != "[[2]]" {
			t.Errorf("%q: %v, %v", q, res, err)
		}
	}
}

// export_file writes the rows the query returned. When those were cut at the
// row cap, the result must not suggest the file is the way round the cap.
func TestExportOfATruncatedResultSaysTheFileIsPartial(t *testing.T) {
	svc, cfg := newScoresSource(t, "1\n2\n3\n4\n5\n")
	ws := t.TempDir()
	res, err := svc.ExecuteQuery(t.Context(), cfg.ID, QueryRequest{Query: "SELECT score FROM stats", Limit: 3, ExportFile: "out/scores.csv"}, "agent:a", "", "", ws)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(ws, "out", "scores.csv"))
	if err != nil || string(raw) != "score\n1\n2\n3\n" {
		t.Fatalf("file %q, %v", raw, err)
	}
	all := strings.Join(res.Warnings, "\n")
	if !res.Truncated || !strings.Contains(all, "out/scores.csv holds only these 3 rows") {
		t.Fatalf("warnings: %v", res.Warnings)
	}
	if strings.Contains(all, "or export_file instead") {
		t.Fatalf("a truncated result still offers export_file as the way to all rows: %v", res.Warnings)
	}
	// a complete result: the file is complete, nothing to add
	res, err = svc.ExecuteQuery(t.Context(), cfg.ID, QueryRequest{Query: "SELECT score FROM stats", ExportFile: "out/all.csv"}, "agent:a", "", "", ws)
	if err != nil || res.Truncated || len(res.Warnings) != 0 || res.ExportedPath != "out/all.csv" {
		t.Fatalf("complete export: %+v %v", res, err)
	}
}

// A cache built by the earlier import (phone numbers as INTEGER) must not
// outlive the upgrade just because the CSV itself has not changed.
func TestCSVCacheFromAnOlderImportIsRebuilt(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	p := filepath.Join(t.TempDir(), "c.csv")
	if err := os.WriteFile(p, []byte("联系方式\n13800138000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ds, err := svc.Create(SaveRequest{DataSourceConfig: DataSourceConfig{Name: "c", Driver: DriverSQLite, CSVPath: p, AutoMaskPII: true}})
	if err != nil {
		t.Fatal(err)
	}
	// what the earlier import left: same mtime as the CSV, other content
	old := oldCSVCachePath(root, ds.ID, p)
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(old, []byte("stale"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(p)
	_ = os.Chtimes(old, st.ModTime(), st.ModTime())

	res, err := svc.ExecuteQuery(t.Context(), ds.ID, QueryRequest{Query: "SELECT * FROM c"}, "user:test", "", "", "")
	if err != nil || fmt.Sprint(res.Rows) != "[[138****8000]]" {
		t.Fatalf("%v, %v", res, err)
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatalf("the old cache is left behind: %v", err)
	}
}
