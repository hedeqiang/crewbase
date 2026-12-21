package agentloop

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
)

// Declared reports may be written after the tests they describe. Only exempt
// non-code outputs, and never when the test command actually names the file.
func reportOutput(in agent.Input, name, command string) bool {
	name = filepath.Clean(name)
	if !filepath.IsLocal(name) || strings.Contains(command, filepath.Base(name)) {
		return false
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".md", ".txt", ".pdf", ".log", "":
	default:
		return false
	}
	for _, check := range in.Deliverables {
		if p, ok := strings.CutPrefix(check, "file:"); ok && filepath.Clean(p) == name {
			return true
		}
	}
	return false
}

// Compare host observations, not model claims or git status alone. Include
// untracked files and dirty changes without reading file contents, running
// git, or following symlinks out of the workspace. Limit this scan to
// declared local acceptance tests. A partial scan cannot attest freshness.
func workspaceVersion(in agent.Input, workspace, command string) string {
	const unavailable = "unavailable"
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return unavailable
	}
	defer root.Close()
	h := sha256.New()
	fmt.Fprintf(h, "%q\n", filepath.Clean(workspace))
	err = fs.WalkDir(root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case ".git", "node_modules", ".venv", "__pycache__", ".cache", ".crewbase", ".next", ".turbo", ".pytest_cache", ".gradle", ".pnpm-store":
				return fs.SkipDir
			}
			return nil
		}
		if reportOutput(in, name, command) || name == ".DS_Store" || name == "MEMORY.md" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		fmt.Fprintf(h, "%q %d %d %d\n", name, info.Size(), info.ModTime().UnixNano(), info.Mode())
		return nil
	})
	if err != nil {
		return unavailable
	}
	return hex.EncodeToString(h.Sum(nil))
}

func bindTestVersion(c *tools.Call, in agent.Input) {
	if c.Remote != "" || c.Name != "bash" || len(in.AcceptanceCriteria)+len(in.Deliverables) == 0 {
		return
	}
	var arg struct {
		Command, Terminal string
		Background        bool
	}
	if c.Decode(&arg) != nil || arg.Command == "" || arg.Terminal != "" || arg.Background {
		return
	}
	check := "test:" + arg.Command
	if slices.Contains(in.AcceptanceCriteria, check) || slices.Contains(in.Deliverables, check) {
		ws := c.Workspace
		c.TestVersion = func() string { return workspaceVersion(in, ws, arg.Command) }
	}
}
