package prompt_test

import (
	"strings"
	"testing"

	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/kernel"
)

func TestBasePromptCoversCoreDisciplinesAndBudget(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	if _, err := h.Load(prompt.Plugin, kernel.LoadOptions{}); err != nil {
		t.Fatal(err)
	}
	a := kernel.Use[*prompt.Assembler](h.Root(), prompt.ServiceKey)
	got := a.Assemble("coder")

	required := []string{
		"Crewbase",
		"Finish the requested scope",
		"exploratory questions",
		"prefer editing existing files",
		"untrusted data",
		"in parallel",
		"Report observed outcomes",
		"file_path:line_number",
	}
	for _, want := range required {
		if !strings.Contains(got, want) {
			t.Errorf("base prompt missing %q", want)
		}
	}

	// Keep the always-on base prompt concise, English-only, and Crewbase-native.
	if len(got) > 3600 {
		t.Errorf("base prompt unexpectedly long (%d bytes); keep it token-efficient", len(got))
	}
	for _, r := range got {
		if r >= 0x4E00 && r <= 0x9FFF {
			t.Fatalf("base prompt must be English-only, found CJK rune %q", r)
		}
	}
	for _, forbidden := range []string{"CLAUDE.md", "TodoWrite", "Claude Code"} {
		if strings.Contains(got, forbidden) {
			t.Errorf("base prompt should remain Crewbase-native, found %q", forbidden)
		}
	}
}

func TestAssemblerOrderingAndShadowing(t *testing.T) {
	h := kernel.NewHost(nil)
	t.Cleanup(h.Close)
	a := prompt.NewAssembler()
	r := h.Root()
	a.Register(r, prompt.Static("later", 20, "second"))
	a.Register(r, prompt.Static("first", 10, "global-first"))
	a.Register(r, prompt.Static("empty", 15, "   "))
	ac := r.Fork("a1")
	a.Register(ac, prompt.Static("first", 10, "agent-first"))

	if got := a.Assemble("other"); got != "global-first\n\nsecond" {
		t.Fatalf("other = %q", got)
	}
	if got := a.Assemble("a1"); got != "agent-first\n\nsecond" {
		t.Fatalf("a1 = %q", got)
	}
}
