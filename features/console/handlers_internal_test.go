package console

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/features/gateway"
)

// req builds a gateway request with a JSON body (nil = no body).
func req(t *testing.T, body any) *gateway.Request {
	t.Helper()
	r := &gateway.Request{HTTP: httptest.NewRequest("GET", "/", nil), Params: map[string]string{}, Device: "desktop"}
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r.Body = b
	}
	return r
}

// status is the HTTP status of a gateway error (0 for nil, -1 for another error).
func status(err error) int {
	if err == nil {
		return 0
	}
	var ge *gateway.Error
	if errors.As(err, &ge) {
		return ge.Status
	}
	return -1
}

func TestValidatePatchSettings(t *testing.T) {
	h := &handlers{}
	for _, tc := range []struct {
		name string
		body any
		want int
	}{
		{"empty", map[string]any{}, 0},
		{"sandbox", map[string]any{"defaultMode": "sandbox"}, 0},
		{"host", map[string]any{"defaultMode": "host"}, 400},
		{"unknown mode", map[string]any{"defaultMode": "yolo"}, 400},
		{"models", map[string]any{"defaultModels": []string{"mock/default", "a/b@high"}}, 0},
		{"bad model", map[string]any{"defaultModels": []string{"nope"}}, 400},
		{"dnd", map[string]any{"dndUntil": "2026-01-02T03:04:05Z"}, 0},
		{"bad dnd", map[string]any{"dndUntil": "tomorrow"}, 400},
		{"long name", map[string]any{"displayName": strings.Repeat("名", 41)}, 400},
		{"name", map[string]any{"displayName": strings.Repeat("名", 40)}, 0},
		{"unknown notify kind", map[string]any{"notify": map[string]any{"matrix": map[string]any{"nope": map[string]bool{}}}}, 400},
		{"bad json", json.RawMessage(`{"defaultModels": "x"}`), 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := status(h.validatePatchSettings(req(t, tc.body))); got != tc.want {
				t.Fatalf("status %d, want %d", got, tc.want)
			}
		})
	}
}

func TestFolderNames(t *testing.T) {
	h := &handlers{}
	for raw, want := range map[string]int{
		"Work":                  0,
		"  padded  ":            0,
		"":                      400,
		"   ":                   400,
		"a/b":                   400,
		`a\b`:                   400,
		strings.Repeat("x", 60): 0,
		strings.Repeat("x", 61): 400,
		strings.Repeat("文", 60): 0,
	} {
		if got := status(h.validateFolderBody(req(t, map[string]string{"name": raw}))); got != want {
			t.Errorf("%q: status %d, want %d", raw, got, want)
		}
	}
	if n, err := folderName("  padded  "); err != nil || n != "padded" {
		t.Fatalf("folderName trims: %q %v", n, err)
	}
}

func TestValidateWriteFile(t *testing.T) {
	h := &handlers{}
	if got := status(h.validateWriteFile(req(t, map[string]string{"path": "a.md", "content": "x"}))); got != 0 {
		t.Fatal(got)
	}
	if got := status(h.validateWriteFile(req(t, map[string]string{"content": "x"}))); got != 400 {
		t.Fatal("a path is required", got)
	}
	big := strings.Repeat("x", maxFileBytes+1)
	if got := status(h.validateWriteFile(req(t, map[string]string{"path": "a.md", "content": big}))); got != 400 {
		t.Fatal("content over 1 MiB must be refused", got)
	}
}

func TestValidatePutRoutes(t *testing.T) {
	h := &handlers{}
	ok := map[string]any{"routes": []map[string]string{{"task": "title", "model": "mock/default"}}}
	if got := status(h.validatePutRoutes(req(t, ok))); got != 0 {
		t.Fatal(got)
	}
	bad := map[string]any{"routes": []map[string]string{{"task": "title", "model": "nomodel"}}}
	if got := status(h.validatePutRoutes(req(t, bad))); got != 400 {
		t.Fatal(got)
	}
}

func TestChangeAPIErr(t *testing.T) {
	if got := status(changeAPIErr(fmt.Errorf("x: %w", os.ErrNotExist))); got != 404 {
		t.Fatal(got)
	}
	if got := status(changeAPIErr(errors.New("boom"))); got != 400 {
		t.Fatal(got)
	}
}

func TestSettingsStoreRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not-yet")
	s := &settingsStore{path: filepath.Join(dir, "settings.json")}
	if st := s.load(); st.DefaultMode != "sandbox" || st.DisplayName != "" {
		t.Fatalf("defaults: %+v", st)
	}
	want := Settings{DefaultMode: "ask", DefaultModels: []string{"mock/default"}, DisplayName: "Ana", Folders: []string{"Work"}}
	if err := s.save(want); err != nil {
		t.Fatal(err)
	}
	got := s.load()
	if got.DefaultMode != "ask" || got.DisplayName != "Ana" || len(got.Folders) != 1 || got.DefaultModels[0] != "mock/default" {
		t.Fatalf("round trip: %+v", got)
	}
	fi, err := os.Stat(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("settings.json mode %v", fi.Mode().Perm())
	}
	ents, _ := os.ReadDir(dir)
	if len(ents) != 1 {
		t.Fatalf("temp files left behind: %v", ents)
	}
	// no data dir: nothing is written
	if err := (&settingsStore{}).save(want); err != nil {
		t.Fatal(err)
	}
}

func TestRoutesTable(t *testing.T) {
	h := &handlers{}
	seen := map[string]bool{}
	for _, rt := range h.routes() {
		key := rt.Method + " " + rt.Path
		if seen[key] {
			t.Errorf("%s registered twice", key)
		}
		seen[key] = true
		if rt.Handle == nil {
			t.Errorf("%s has no handler", key)
		}
	}
	if len(seen) != 37 {
		t.Errorf("%d routes, want 37", len(seen))
	}
}
