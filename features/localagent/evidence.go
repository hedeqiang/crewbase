package localagent

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
)

// Observe only the deliverables named by the caller. The CLI's own success
// messages do not count as proof. No reading file contents or chasing links.
func observeDeliverables(ws string, in agent.Input) func() []string {
	var before map[string]os.FileInfo
	for _, c := range slices.Concat(in.AcceptanceCriteria, in.Deliverables) {
		p, ok := strings.CutPrefix(c, "file:")
		if !ok || !filepath.IsLocal(p) {
			continue
		}
		if before == nil {
			before = make(map[string]os.FileInfo)
		}
		before[filepath.Clean(p)] = nil
	}
	if len(before) == 0 {
		return func() []string { return nil }
	}
	root, err := os.OpenRoot(ws)
	if err != nil {
		return func() []string { return nil }
	}
	for p := range before {
		stat, err := root.Lstat(p)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			delete(before, p)
			continue
		}
		before[p] = stat
	}
	root.Close()
	return func() []string {
		root, err := os.OpenRoot(ws)
		if err != nil {
			return nil
		}
		defer root.Close()
		var changed []string
		for name, old := range before {
			fi, err := root.Lstat(name)
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			if old == nil || !os.SameFile(old, fi) || fi.Size() != old.Size() || !fi.ModTime().Equal(old.ModTime()) {
				changed = append(changed, name)
			}
		}
		slices.Sort(changed)
		return changed
	}
}
