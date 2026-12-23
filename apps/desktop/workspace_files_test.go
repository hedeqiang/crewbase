package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkspaceFileTarget(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "work")
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(root, "docs", "hello 中文.md")
	if err := os.WriteFile(file, []byte("hi"), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agents/primary" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer test" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"workspace": root})
	}))
	defer server.Close()
	d := &daemon{addr: strings.TrimPrefix(server.URL, "http://"), token: "test"}
	for rel, want := range map[string]string{"docs": filepath.Dir(file), "docs/hello 中文.md": file} {
		dir, p, err := d.workspaceFile(t.Context(), "primary", rel)
		if err != nil || dir != root || p != want {
			t.Fatalf("resolve %q = %q, %q, %v", rel, dir, p, err)
		}
	}
	for _, rel := range []string{"", ".", "..", "../work/docs", "docs/../docs", file, "missing", "docs//hello 中文.md"} {
		if _, _, err := d.workspaceFile(t.Context(), "primary", rel); err == nil {
			t.Errorf("accepted %q", rel)
		}
	}
	for _, id := range []string{"", ".", "..", "unknown", "nested/primary"} {
		if _, _, err := d.workspaceFile(t.Context(), id, "docs"); err == nil {
			t.Errorf("accepted agent %q", id)
		}
	}
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(base, filepath.Join(root, "escape")); err != nil {
			t.Skip(err)
		}
		if _, _, err := d.workspaceFile(t.Context(), "primary", "escape"); err == nil {
			t.Fatal("accepted link outside workspace")
		}
	})
}

func TestCopyWorkspaceFile(t *testing.T) {
	root := t.TempDir()
	from, to := filepath.Join(root, "src.bin"), filepath.Join(root, "copy.bin")
	data := []byte{0, 255, 80, 10, 0}
	if err := os.WriteFile(from, data, 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(from)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := copyWorkspaceFile(f, from); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, []byte("previous"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := copyWorkspaceFile(f, to); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{from, to} {
		got, err := os.ReadFile(file)
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("%s: %v, %v", file, got, err)
		}
	}
}

func TestWorkspaceFilesRequireTrustedPage(t *testing.T) {
	d := Desktop{&shell{}}
	if _, err := d.WorkspaceEditors(context.Background()); err == nil {
		t.Fatal("untrusted editor discovery")
	}
	if err := d.SaveRemoteText(context.Background(), "README.md", "text"); err == nil {
		t.Fatal("untrusted remote save")
	}
	for _, action := range []string{"open", "save", "reveal"} {
		if err := d.WorkspaceFileAction(context.Background(), workspaceFileRequest{Action: action}); err == nil {
			t.Errorf("untrusted %s", action)
		}
	}
}
