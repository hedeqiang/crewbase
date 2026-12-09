package agent_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestDiscoverProjectInstructionsGitLayeringAndSymlinkSafety(t *testing.T) {
	repo := t.TempDir()
	// Mark repo as a git repository.
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(repo, "apps", "web")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("Root repo rules"), 0o644)
	_ = os.WriteFile(filepath.Join(sub, "CREWBASE.md"), []byte("Web subproject rules"), 0o644)
	_ = os.WriteFile(filepath.Join(sub, "AGENTS.override.md"), []byte("Local override"), 0o644)

	// External symlink must be ignored.
	outside := filepath.Join(t.TempDir(), "leak.md")
	_ = os.WriteFile(outside, []byte("secret outside"), 0o600)
	_ = os.Symlink(outside, filepath.Join(sub, "AGENTS.md"))

	docs := agent.DiscoverProjectInstructions(sub)
	if len(docs) != 3 {
		t.Fatalf("expected 3 docs (root AGENTS.md, sub CREWBASE.md, sub AGENTS.override.md), got %d: %+v", len(docs), docs)
	}
	if docs[0].RelPath != "../../AGENTS.md" || docs[0].Content != "Root repo rules" {
		t.Fatalf("unexpected doc[0]: %+v", docs[0])
	}
	if docs[1].RelPath != "CREWBASE.md" || docs[1].Content != "Web subproject rules" {
		t.Fatalf("unexpected doc[1]: %+v", docs[1])
	}
	if docs[2].RelPath != "AGENTS.override.md" || docs[2].Content != "Local override" {
		t.Fatalf("unexpected doc[2]: %+v", docs[2])
	}

	// Non-git folder must NOT walk up into parent directories.
	parent := t.TempDir()
	child := filepath.Join(parent, "isolated")
	_ = os.MkdirAll(child, 0o755)
	_ = os.WriteFile(filepath.Join(parent, "AGENTS.md"), []byte("Parent should not leak"), 0o644)
	if got := agent.DiscoverProjectInstructions(child); len(got) != 0 {
		t.Fatalf("non-git workspace leaked parent AGENTS.md: %+v", got)
	}
}

func TestProjectInstructionsPromptFragment(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	root := t.TempDir()
	for _, x := range []struct {
		s   kernel.Spec
		cfg map[string]any
	}{
		{session.Plugin, map[string]any{"dir": filepath.Join(root, "sessions")}},
		{prompt.Plugin, nil},
		{agent.Plugin, map[string]any{"root": root}},
	} {
		if _, err := h.Load(x.s, kernel.LoadOptions{Config: x.cfg}); err != nil {
			t.Fatal(err)
		}
	}
	agents := kernel.Use[*agent.Registry](h.Root(), agent.ServiceKey)
	pa := kernel.Use[*prompt.Assembler](h.Root(), prompt.ServiceKey)

	a, err := agents.Create(agent.Spec{Name: "Coder"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a.Workspace(), "AGENTS.md"), []byte("Always run go test -race before pushing."), 0o644); err != nil {
		t.Fatal(err)
	}
	got := pa.Assemble(a.ID())
	if !strings.Contains(got, "### AGENTS.md") || !strings.Contains(got, "Always run go test -race before pushing.") {
		t.Fatalf("assembled prompt missing AGENTS.md:\n%s", got)
	}
	if files := a.ProjectInstructionFiles(); len(files) != 1 || files[0] != "AGENTS.md" {
		t.Fatalf("ProjectInstructionFiles = %v", files)
	}

	// Blank chats must NOT receive project instructions.
	chat, _ := agents.Create(agent.Spec{Kind: agent.KindChat})
	_ = os.WriteFile(filepath.Join(chat.Workspace(), "AGENTS.md"), []byte("Should not inject"), 0o644)
	if strings.Contains(pa.Assemble(chat.ID()), "Should not inject") {
		t.Fatal("blank chat should not load AGENTS.md")
	}
}
