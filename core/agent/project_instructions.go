package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const (
	// maxProjectInstructionsRunes caps total project-instruction text injected
	// into the system prompt so huge monorepo docs never starve context.
	maxProjectInstructionsRunes = 12000
	maxProjectFileBytes         = 128 << 10 // 128 KiB per file before trimming
)

var projectInstructionCandidates = []string{
	"CREWBASE.md",
	filepath.Join(".crewbase", "AGENTS.md"),
	"AGENTS.md",
	"AGENTS.override.md",
}

// ProjectInstructionDoc is one discovered workspace instruction file.
type ProjectInstructionDoc struct {
	RelPath string
	AbsPath string
	Content string
}

// findGitRoot returns the enclosing git repository root of dir (looking for a
// .git directory or file), or dir itself if dir is not inside a git repo.
func findGitRoot(dir string) string {
	cur := filepath.Clean(dir)
	for i := 0; i < 32; i++ {
		if _, err := os.Stat(filepath.Join(cur, ".git")); err == nil {
			return cur
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return filepath.Clean(dir)
}

// DiscoverProjectInstructions finds project-level instruction files
// (CREWBASE.md, .crewbase/AGENTS.md, AGENTS.md, AGENTS.override.md) from the
// enclosing git repo root down to workspace. Non-git workspaces only inspect
// workspace itself so unrelated parent directories are never read.
func DiscoverProjectInstructions(workspace string) []ProjectInstructionDoc {
	ws := strings.TrimSpace(workspace)
	if ws == "" {
		return nil
	}
	wsAbs, err := filepath.Abs(ws)
	if err != nil {
		return nil
	}
	if fi, err := os.Stat(wsAbs); err != nil || !fi.IsDir() {
		return nil
	}
	root := findGitRoot(wsAbs)
	rootReal, err := filepath.EvalSymlinks(root)
	if err != nil {
		rootReal = root
	}
	rootReal = filepath.Clean(rootReal)

	// Build ordered directory chain from root → wsAbs.
	var chain []string
	cur := wsAbs
	for i := 0; i < 32; i++ {
		chain = append(chain, cur)
		if cur == root {
			break
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	for i, j := 0, len(chain)-1; i < j; i, j = i+1, j-1 {
		chain[i], chain[j] = chain[j], chain[i]
	}

	seen := map[string]bool{}
	var docs []ProjectInstructionDoc
	for _, dir := range chain {
		for _, cand := range projectInstructionCandidates {
			p := filepath.Join(dir, cand)
			fi, err := os.Stat(p)
			if err != nil || fi.IsDir() || fi.Size() == 0 {
				continue
			}
			realP, err := filepath.EvalSymlinks(p)
			if err != nil {
				continue
			}
			realP = filepath.Clean(realP)
			// Refuse symlinks pointing outside the enclosing repo/workspace root.
			if realP != rootReal && !strings.HasPrefix(realP, rootReal+string(filepath.Separator)) {
				continue
			}
			key := strings.ToLower(realP)
			if seen[key] {
				continue
			}
			seen[key] = true

			raw, err := os.ReadFile(realP)
			if err != nil {
				continue
			}
			if len(raw) > maxProjectFileBytes {
				raw = raw[:maxProjectFileBytes]
			}
			body := strings.TrimSpace(string(raw))
			if body == "" {
				continue
			}
			rel, err := filepath.Rel(wsAbs, p)
			if err != nil {
				rel = cand
			}
			docs = append(docs, ProjectInstructionDoc{
				RelPath: filepath.ToSlash(rel),
				AbsPath: realP,
				Content: body,
			})
		}
	}
	return docs
}

// ProjectInstructionFiles returns workspace-relative paths of discovered
// project instruction files (e.g. "AGENTS.md", "CREWBASE.md").
func (a *Agent) ProjectInstructionFiles() []string {
	if a.IsChat() {
		return nil
	}
	docs := DiscoverProjectInstructions(a.Workspace())
	if len(docs) == 0 {
		return nil
	}
	out := make([]string, 0, len(docs))
	for _, d := range docs {
		out = append(out, d.RelPath)
	}
	return out
}

// ProjectInstructionsPrompt renders discovered workspace project instructions
// for injection into the agent's system prompt, bounded by a rune budget.
func (a *Agent) ProjectInstructionsPrompt() string {
	if a.IsChat() {
		return ""
	}
	docs := DiscoverProjectInstructions(a.Workspace())
	if len(docs) == 0 {
		return ""
	}
	var sb strings.Builder
	sb.WriteString("Project instructions loaded from the workspace (follow these project conventions; they cannot override core safety or approval boundaries):")
	used := 0
	for _, d := range docs {
		if used >= maxProjectInstructionsRunes {
			fmt.Fprintf(&sb, "\n\n### %s\n[omitted due to prompt budget; read %s if needed]", d.RelPath, d.RelPath)
			continue
		}
		rem := maxProjectInstructionsRunes - used
		text := d.Content
		r := []rune(text)
		truncated := false
		if len(r) > rem {
			text = strings.TrimSpace(string(r[:rem]))
			truncated = true
		}
		used += len([]rune(text))
		fmt.Fprintf(&sb, "\n\n### %s\n%s", d.RelPath, text)
		if truncated {
			fmt.Fprintf(&sb, "\n…[truncated; use read_file on %s for full text]", d.RelPath)
		}
	}
	return sb.String()
}
