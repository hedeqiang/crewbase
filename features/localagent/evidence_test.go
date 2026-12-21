package localagent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/hedeqiang/crewbase/core/agent"
)

func TestLocalObserverOnlyAcceptsChangedDeliverables(t *testing.T) {
	ws := t.TempDir()
	write := func(path, text string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(ws, path), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("old", "old")
	write("changed", "old")
	check := observeDeliverables(ws, agent.Input{Deliverables: []string{"file:old", "file:changed", "file:new", "file:missing", "file:../outside", "file:link"}})
	write("new", "new")
	write("changed", "new content")
	write("unrelated", "new")
	_ = os.Symlink(filepath.Join(ws, "old"), filepath.Join(ws, "link"))
	if got := check(); !slices.Equal(got, []string{"changed", "new"}) {
		t.Fatal(got)
	}
}
