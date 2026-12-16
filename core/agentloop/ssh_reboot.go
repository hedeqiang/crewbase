package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

// Reconstructible from step/start and tool results, even when
// the daemon and the remote server both restart during the same turn.
type sshProgress struct {
	tools.SSHStep
	reboots int
}

func (p *sshProgress) observeBoot(boot string) bool {
	if boot == "" || boot == p.Boot {
		return false
	}
	changed := p.Boot != ""
	p.Boot = boot
	if changed {
		p.reboots++
		p.NeedsInspection = true
	}
	return changed
}

const interruptedLaunch = "SSH server rebooted during an unconfirmed terminal launch. The command may have committed work. Do not resend it. Check the durable job status first."

// A missing tool result normally blocks crash recovery. If a verified
// reboot destroyed the PTY, reconcile the launch without retrying it.
func (p *sshProgress) lostLaunch(ctx context.Context, l *loop, agent, session, remote string, c llm.ToolCall) bool {
	if p.Boot == "" || remote == "" || c.Name != "bash" {
		return false
	}
	var args struct{ Terminal, Command string }
	if json.Unmarshal(c.Args, &args) != nil || args.Terminal != "line" || strings.TrimSpace(args.Command) == "" {
		return false
	}
	reporter, ok := kernel.Lookup[tools.SSHBootReporter](l.c, tools.SSHKey)
	if !ok || reporter.ResumeWorkspace(ctx, agent, session, remote) != nil {
		return false
	}
	boot := reporter.BootMarker(agent, session, remote)
	return boot != "" && boot != p.Boot
}

func (p *sshProgress) record(name string, args json.RawMessage, success bool) {
	if p.Boot == "" {
		return
	}
	switch name {
	case "read_file":
		if success {
			p.NeedsInspection = false
		}
	case "bash":
		var b struct {
			Terminal, Command string
			Background        bool
		}
		if json.Unmarshal(args, &b) != nil {
			return
		}
		switch {
		case !p.NeedsInspection && (b.Terminal == "line" || b.Background && b.Terminal == ""):
			p.LastLine = strings.TrimSpace(b.Command)
		case success && b.Terminal == "" && !b.Background && strings.TrimSpace(b.Command) != "":
			p.NeedsInspection = false
		case success && b.Terminal == "close":
			p.LastLine = ""
		}
	}
}

func (p *sshProgress) guidance() string {
	if p.reboots == 0 {
		return ""
	}
	if !p.NeedsInspection {
		return "\nThe SSH host rebooted during this task. Use only post-reboot evidence. Never replay completed work. Verify the final result."
	}
	return fmt.Sprintf("\nSSH HOST REBOOT DETECTED (change %d this turn). The old PTY is gone. Check committed work and inputs via read_file or a standalone read-only status command (exit 0). Check active workers separately. Checkpoints may lag. Verify completed work, monitor restarted jobs, or resume only verified unfinished work. Never repeat uncertain side effects. Stop if safe recovery is unclear.", p.reboots)
}
