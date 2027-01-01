package tools

import (
	"context"
	"slices"

	"github.com/hedeqiang/crewbase/core/llm"
)

const SSHKey = "workspace.ssh"

// SSHService is the remote executor for a single selected conversation.
// The input carries an opaque binding, never a destination from the model.
type SSHService interface {
	Target(agent, session, id string) (address, dir string, ok bool)
	Execute(context.Context, Call) (Result, error)
}

// SSHResumer prepares the exact binding referenced by an already queued
// input. Only the driver can request restoration, never a model tool.
type SSHResumer interface {
	ResumeWorkspace(context.Context, string, string, string) error
}

// SSHBootReporter returns a stable marker across reconnects within a boot.
// An empty marker means that host reboot detection is unavailable.
type SSHBootReporter interface {
	SSHResumer
	BootMarker(agent, session, id string) string
}

// SSHFileChecker verifies a recorded write on the original binding without
// reading file contents or running a command.
type SSHFileChecker interface {
	RegularFile(ctx context.Context, agent, session, id, name string) bool
}

// SSHStep is fixed at model request time. Neither the model nor a tool
// waiting for a connection can opt into a new boot or bypass inspection.
type SSHStep struct {
	Boot            string
	NeedsInspection bool
	LastLine        string
}

func SSHAllowed(name string) bool {
	switch name {
	case "read_file", "list_dir", "write_file", "edit_file", "bash":
		return true
	}
	return false
}

// sshBashValidateParams merges SSH-specific optional PTY parameters onto
// base without overriding the tool's own required fields (preserving test
// stubs that register a minimal bash tool).
func sshBashValidateParams(base map[string]any) map[string]any {
	if len(base) == 0 {
		return nil
	}
	props, hasProps := base["properties"].(map[string]any)
	if !hasProps {
		return base
	}
	mergedProps := make(map[string]any, len(props)+2)
	for k, v := range props {
		mergedProps[k] = v
	}
	sshProps := sshBashParams()["properties"].(map[string]any)
	for _, k := range []string{"terminal", "wait_ms"} {
		if _, exists := mergedProps[k]; !exists {
			mergedProps[k] = sshProps[k]
		}
	}
	out := make(map[string]any, len(base))
	for k, v := range base {
		out[k] = v
	}
	out["properties"] = mergedProps
	return out
}

func sshBashParams() map[string]any {
	return Schema(map[string]any{
		"command":         Prop("string", "Shell command or raw input. Pass an empty string for read, interrupt or close."),
		"cwd":             Prop("string", "Project-relative working directory for a new process only."),
		"timeout_seconds": Prop("integer", "One-shot command timeout, max 120 seconds."),
		"terminal":        map[string]any{"type": "string", "enum": []string{"line", "input", "read", "interrupt", "close"}, "description": "line appends Enter. input sends exact keys without Enter. read returns new output. interrupt sends Ctrl+C. close terminates the PTY."},
		"wait_ms":         Prop("integer", "Time to collect interactive output before returning (default 800 ms, max 10000)."),
	}, "command")
}

// SSHSchemas narrows the advertised tools without mutating shared local schemas.
// Reapply after request middleware, which may have changed the available tools.
func SSHSchemas(schemas []llm.ToolSchema) []llm.ToolSchema {
	schemas = slices.DeleteFunc(slices.Clone(schemas), func(t llm.ToolSchema) bool { return !SSHAllowed(t.Name) })
	for i, t := range schemas {
		if t.Name == "bash" {
			schemas[i].Description = "Run on the SSH host. Omit terminal for a fresh sh process with exit code (120 seconds max). Use terminal=line for interactive or long tasks: this starts or continues your dedicated persistent PTY, preserving cd, environment and running programs across calls and turns. Output is a snapshot, not a completion signal. Inspect it before sending further input. Use terminal=read to check new output. For long jobs, use durable checkpoints and idempotent or transactional writes. A reboot kills tmux. Verify committed results before resuming. Never send passwords. The user has separate private terminals."
			schemas[i].Parameters = sshBashParams()
		}
	}

	return schemas
}
