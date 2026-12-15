//go:build unix

package local_test

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/sandbox"
	"github.com/hedeqiang/crewbase/capabilities/shell"
	"github.com/hedeqiang/crewbase/providers/shell/local"
)

func TestCancelKillsProcessesThatLeftTheGroup(t *testing.T) {
	l, err := local.New(local.Config{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	// job control gives the background child its own process group
	res, err := l.Exec(ctx, shell.ExecRequest{Command: "set -m; sleep 317.3 >/dev/null 2>&1 & sleep 60", Cwd: os.TempDir(),
		Policy: sandbox.Policy{Mode: sandbox.ModeFull}})
	t.Logf("res cancelled=%v timedout=%v err=%v dur=%v", res.Cancelled, res.TimedOut, err, res.Duration)
	time.Sleep(200 * time.Millisecond)
	out, _ := exec.Command("pgrep", "-f", "sleep 317.3").Output()
	pids := strings.Fields(string(out))
	for _, p := range pids {
		exec.Command("kill", "-9", p).Run()
	}
	if len(pids) > 0 {
		t.Errorf("ORPHAN: child still alive after cancel: pids %v", pids)
	}
}
