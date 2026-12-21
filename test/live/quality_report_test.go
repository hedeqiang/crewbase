package live

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/internal/atomicfile"
)

// Only aggregate usage and fixture IDs are exported. Never include prompts,
// responses, gateway addresses or credentials in a benchmark artifact.
type qualityScore struct {
	n, correct, tokens, unpriced int
	elapsed                      time.Duration
	usd                          float64
	misses                       []string
}

func (s *qualityScore) record(t *testing.T, id string, ok bool, started time.Time) {
	s.n++
	s.elapsed += time.Since(started)
	if ok {
		s.correct++
	} else {
		s.misses = append(s.misses, id)
		t.Logf("MISS %s", id)
	}
}

type qualityGroup struct {
	Name      string   `json:"name"`
	Correct   int      `json:"correct"`
	Total     int      `json:"total"`
	ElapsedMS int64    `json:"elapsedMs"`
	Tokens    int      `json:"tokens"`
	USD       float64  `json:"modelUSD"`
	Unpriced  int      `json:"unpriced"`
	Misses    []string `json:"misses,omitempty"`
}

func (s qualityScore) report(t *testing.T, group string) qualityGroup {
	t.Logf("SCORE %s %d/%d elapsed=%s tokens=%d modelUSD=%.6f unpriced=%d", group, s.correct, s.n, s.elapsed.Round(time.Millisecond), s.tokens, s.usd, s.unpriced)
	return qualityGroup{Name: group, Correct: s.correct, Total: s.n, ElapsedMS: s.elapsed.Milliseconds(), Tokens: s.tokens, USD: s.usd, Unpriced: s.unpriced, Misses: s.misses}
}

type qualityReport struct {
	MaxTokens  int            `json:"maxTokens,omitempty"`
	Requests   int            `json:"requests,omitempty"`
	Truncated  int            `json:"truncated,omitempty"`
	Model      string         `json:"model"`
	Finished   time.Time      `json:"finished"`
	MinPercent int            `json:"minPercent"`
	Groups     []qualityGroup `json:"groups"`
}

// Validate an optional per-group threshold before the first model request.
func qualityThreshold(raw string) (int, error) {
	if raw == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || n > 100 {
		return 0, fmt.Errorf("CREWBASE_QUALITY_MIN_PERCENT must be an integer from 0 to 100")
	}
	return n, nil
}

func newQualityReport(t *testing.T, model string) qualityReport {
	t.Helper()
	minimum, err := qualityThreshold(os.Getenv("CREWBASE_QUALITY_MIN_PERCENT"))
	if err != nil {
		t.Fatal(err)
	}
	return qualityReport{Model: model, MinPercent: minimum}
}

func (r qualityReport) write(dir, suite string) error {
	if dir != "" {
		data, err := json.MarshalIndent(r, "", "  ")
		if err != nil {
			return err
		}
		if err := atomicfile.WriteFile(filepath.Join(dir, suite+".json"), append(data, '\n'), 0600); err != nil {
			return err
		}
	}
	for _, g := range r.Groups {
		if g.Total == 0 || g.Correct*100 < r.MinPercent*g.Total {
			return fmt.Errorf("%s scored %d/%d, minimum %d%%", g.Name, g.Correct, g.Total, r.MinPercent)
		}
	}
	return nil
}

func (r qualityReport) finish(t *testing.T, groups ...qualityGroup) {
	t.Helper()
	r.Finished = time.Now().UTC()
	r.Groups = groups
	if err := r.write(os.Getenv("CREWBASE_QUALITY_DIR"), t.Name()); err != nil {
		t.Error(err)
	}
}

func TestQualityReport(t *testing.T) {
	for _, raw := range []string{"101", "-1", "0.5", "bad"} {
		if _, err := qualityThreshold(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	dir := t.TempDir()
	r := qualityReport{MaxTokens: 96, Requests: 30, Truncated: 1, Model: "fixture", Finished: time.Now().UTC(), MinPercent: 92, Groups: []qualityGroup{
		{Name: "solo", Correct: 12, Total: 12},
		{Name: "evidence", Correct: 11, Total: 12, Misses: []string{"conflict"}, Tokens: 42, Unpriced: 1, ElapsedMS: 58},
	}}
	if err := r.write(dir, "suite"); err == nil {
		t.Fatal("rounded up or averaged across groups")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "suite.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved qualityReport
	if err := json.Unmarshal(raw, &saved); err != nil || saved.MaxTokens != 96 || saved.Requests != 30 || saved.Truncated != 1 || len(saved.Groups) != 2 || saved.Model != "fixture" || saved.Groups[1].Tokens != 42 || saved.Groups[1].Unpriced != 1 || saved.Groups[1].ElapsedMS != 58 || len(saved.Groups[1].Misses) != 1 || saved.Groups[1].Misses[0] != "conflict" {
		t.Fatalf("incomplete report: %s, %v", raw, err)
	}
	r.MinPercent = 91
	if err := r.write(dir, "suite"); err != nil {
		t.Fatal(err)
	}
}
