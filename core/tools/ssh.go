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

func SSHAllowed(name string) bool {
	switch name {
	case "read_file", "list_dir", "write_file", "edit_file", "bash":
		return true
	}
	return false
}

// SSHSchemas narrows the advertised tools without mutating shared local schemas.
// Reapply after request middleware, which may have changed the available tools.
func SSHSchemas(schemas []llm.ToolSchema) []llm.ToolSchema {
	schemas = slices.DeleteFunc(slices.Clone(schemas), func(t llm.ToolSchema) bool { return !SSHAllowed(t.Name) })
	for i, t := range schemas {
		if t.Name == "bash" {
			schemas[i].Description = "Run on the SSH host. Omit terminal for a fresh sh process with exit code (120 seconds max). Use terminal=line for interactive or long tasks: this starts or continues your dedicated persistent PTY, preserving cd, environment and running programs across calls and turns. Output is a snapshot, not a completion signal. Inspect it before sending further input. Use terminal=read to check new output. Never send passwords. The user has separate private terminals."
			schemas[i].Parameters = Schema(map[string]any{
				"command":         Prop("string", "Shell command or raw input. Pass an empty string for read, interrupt or close."),
				"cwd":             Prop("string", "Project-relative working directory for a new process only."),
				"timeout_seconds": Prop("integer", "One-shot command timeout, max 120 seconds."),
				"terminal":        map[string]any{"type": "string", "enum": []string{"line", "input", "read", "interrupt", "close"}, "description": "line appends Enter. input sends exact keys without Enter. read returns new output. interrupt sends Ctrl+C. close terminates the PTY."},
				"wait_ms":         Prop("integer", "Time to collect interactive output before returning (default 800 ms, max 10000)."),
			}, "command")
		}
	}

	return schemas
}
