package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/tools"
)

func (s *Service) mountTools() {
	s.unmountTools()
	tc := s.c.Fork("")
	s.mu.Lock()
	s.toolCtx = tc
	s.mu.Unlock()
	s.reg.Register(tc, s.cliTool())
	s.reg.Register(tc, s.skillTool())
}

func (s *Service) unmountTools() {
	s.mu.Lock()
	tc := s.toolCtx
	s.toolCtx = nil
	s.mu.Unlock()
	if tc != nil {
		tc.Dispose()
	}
}

func (s *Service) promptFragment(_ string) string {
	s.mu.Lock()
	enabled := s.st.Enabled
	auth := s.cachedAuth
	s.mu.Unlock()
	if !enabled || s.resolveBinary() == "" {
		return ""
	}
	brand := "Feishu / Lark"
	switch auth.Brand {
	case "feishu":
		brand = "Feishu"
	case "lark":
		brand = "Lark"
	}
	identity := auth.Identity
	if identity == "" {
		identity = "unconfigured"
	}
	return fmt.Sprintf(
		"Lark / Feishu CLI (%s, identity: %s): Use `lark_cli` (host-executed with configured credentials) instead of `bash` for all Lark/Feishu workspace operations (Calendar, IM, Docs, Drive, Markdown, Base, Sheets, Slides, Tasks, Wiki, Contact, Mail, Meetings, Attendance, Approval, OKR). "+
			"Before calling an unfamiliar domain, call `lark_skill` to read the embedded `lark-<domain>` skill (and `lark-shared` for auth/identity/risk rules) or run `lark_cli` with `[\"<service>\", \"--help\"]` / `[\"schema\", \"<method>\"]`. "+
			"Check `ok == true` (or exit code 0) under `--format json`, never `code == 0`. "+
			"If a command exits with code 10 (`confirmation_required` / `high-risk-write`), stop, explain the action and risk to the user, and retry with the confirmation flag only after explicit consent.",
		brand, identity,
	)
}

func (s *Service) cliTool() *tools.Tool {
	return &tools.Tool{
		Name:  "lark_cli",
		Load:  tools.LoadDeferred,
		Group: "lark",
		Description: "Run the official Lark / Feishu CLI (`lark-cli`) on the host with the user's configured credentials and proxy. " +
			"Covers Calendar, Messenger/IM, Docs, Drive, Markdown, Base/Bitable, Sheets, Slides, Tasks, Wiki, Contact, Mail, Meetings, Attendance, Approval, OKR, and raw OpenAPI calls. " +
			"Always check `lark_skill` or `--help` / `schema` before guessing flags. " +
			"`--format json` is added automatically for API/shortcut commands: treat `ok == true` (or exit code 0) as success, never `code == 0`. " +
			"File arguments (`--file`, `--output`, `--output-dir`) must be relative to the workspace; use `stdin` for large JSON or Markdown payloads. " +
			"Use `--dry-run` to preview risky mutations when supported. Exit code 10 means high-risk confirmation is required — confirm explicitly with the user before retrying with the hint's flag.",
		Params: tools.Schema(map[string]any{
			"args": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Arguments passed to lark-cli, e.g. [\"calendar\", \"+agenda\"] or [\"doc\", \"+fetch\", \"--doc\", \"<token>\"].",
			},
			"stdin":           tools.Prop("string", "Optional stdin content (e.g. JSON or Markdown for commands accepting stdin or @-)."),
			"timeout_seconds": tools.Prop("integer", "Optional timeout in seconds (default 60, max 300)."),
		}, "args"),
		Category: tools.CategoryWrite,
		Classify: func(call tools.Call) (string, string) {
			var a struct {
				Args []string `json:"args"`
			}
			_ = call.Decode(&a)
			cat, _ := ClassifyArgs(a.Args)
			summary := "lark-cli " + strings.Join(a.Args, " ")
			if len(summary) > 180 {
				summary = summary[:180] + "..."
			}
			return cat, summary
		},
		Execute: s.execCLITool,
	}
}

func (s *Service) skillTool() *tools.Tool {
	return &tools.Tool{
		Name:  "lark_skill",
		Load:  tools.LoadDeferred,
		Group: "lark",
		Description: "List or read the official AI Agent Skills embedded inside the installed `lark-cli` binary (always in sync with the CLI version). " +
			"Omit `name` to list all 25+ skills (`lark-shared`, `lark-calendar`, `lark-doc`, `lark-im`, `lark-base`, `lark-sheets`, `lark-drive`, `lark-mail`, `lark-task`, `lark-wiki`, `lark-meeting`, `lark-approval`, `lark-okr`, etc.); " +
			"pass `name` (e.g. `lark-calendar` or `lark-shared/references/lark-shared-identity-and-permissions.md`) to read its full instructions.",
		Params: tools.Schema(map[string]any{
			"name": tools.Prop("string", "Skill name or relative reference path, e.g. 'lark-calendar' or 'lark-shared/references/lark-shared-output-contract.md'. Omit to list all embedded skills."),
		}),
		Category: tools.CategoryRead,
		Classify: func(call tools.Call) (string, string) {
			name := strings.TrimSpace(call.String("name"))
			if name == "" {
				return tools.CategoryRead, "lark-cli skills list"
			}
			return tools.CategoryRead, "lark-cli skills read " + name
		},
		Execute: s.execSkillTool,
	}
}

func (s *Service) execSkillTool(ctx context.Context, call tools.Call) (tools.Result, error) {
	name := strings.TrimSpace(call.String("name"))
	args := []string{"skills", "list"}
	if name != "" {
		if strings.Contains(name, "..") || strings.HasPrefix(name, "/") || strings.HasPrefix(name, "\\") {
			return tools.Errorf("invalid skill name %q", name), nil
		}
		args = []string{"skills", "read", name}
	}
	tctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	res, err := s.run(tctx, args, call.Workspace, "")
	if err != nil {
		return tools.Errorf("lark_skill: %v", err), nil
	}
	out := strings.TrimSpace(res.Stdout)
	if out == "" {
		out = strings.TrimSpace(res.Stderr)
	}
	if res.ExitCode != 0 {
		return tools.Result{Content: clipOutput(out), IsError: true}, nil
	}
	return tools.Text(clipOutput(out)), nil
}

func (s *Service) execCLITool(ctx context.Context, call tools.Call) (tools.Result, error) {
	var a struct {
		Args    []string `json:"args"`
		Stdin   string   `json:"stdin"`
		Timeout float64  `json:"timeout_seconds"`
	}
	if err := call.Decode(&a); err != nil {
		return tools.Errorf("invalid arguments: %v", err), nil
	}
	if len(a.Args) == 0 {
		return tools.Errorf("args must not be empty"), nil
	}
	if _, blocked := ClassifyArgs(a.Args); blocked != "" {
		return tools.Errorf("%s", blocked), nil
	}

	args := append([]string(nil), a.Args...)
	if shouldInjectFormatJSON(args) {
		args = append(args, "--format", "json")
	}

	timeout := defaultExecTimeout
	if a.Timeout > 0 {
		timeout = time.Duration(a.Timeout * float64(time.Second))
		if timeout > maxExecTimeout {
			timeout = maxExecTimeout
		}
	}
	tctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	res, err := s.run(tctx, args, call.Workspace, a.Stdin)
	if err != nil {
		return tools.Errorf("lark_cli: %v", err), nil
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Exit code: %d\n", res.ExitCode)
	if strings.TrimSpace(res.Stdout) != "" {
		b.WriteString(strings.TrimRight(res.Stdout, "\n") + "\n")
	}
	if strings.TrimSpace(res.Stderr) != "" {
		if strings.TrimSpace(res.Stdout) != "" {
			b.WriteString("\n<stderr>\n")
			b.WriteString(strings.TrimRight(res.Stderr, "\n") + "\n")
			b.WriteString("</stderr>\n")
		} else {
			b.WriteString(strings.TrimRight(res.Stderr, "\n") + "\n")
		}
	}
	if res.ExitCode == 10 {
		b.WriteString("\n[High-risk confirmation required (exit code 10)] Do NOT retry automatically. Show the user the action, risk, and key parameters from the JSON above, and only re-run with the confirmation flag specified in `hint` after explicit user approval.\n")
	}
	return tools.Result{
		Content: clipOutput(b.String()),
		IsError: res.ExitCode != 0 && res.ExitCode != 10,
		Data:    parseJSONMaybe(res.Stdout),
	}, nil
}

func parseJSONMaybe(s string) any {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	var v any
	if json.Unmarshal([]byte(s), &v) == nil {
		return v
	}
	return nil
}

// shouldInjectFormatJSON adds `--format json` for operational commands while
// leaving help/schema/skills/version/auth/config commands untouched.
func shouldInjectFormatJSON(args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, tok := range args {
		if tok == "--format" || strings.HasPrefix(tok, "--format=") ||
			tok == "--help" || tok == "-h" || tok == "--version" || tok == "-v" {
			return false
		}
	}
	switch strings.ToLower(args[0]) {
	case "skills", "schema", "help", "version", "completion", "update", "auth", "config", "doctor":
		return false
	}
	return true
}

// ClassifyArgs maps a lark-cli argv to a Crewbase approval category and blocks
// sensitive credential/config-tampering subcommands from model execution.
func ClassifyArgs(args []string) (category string, blockedReason string) {
	if len(args) == 0 {
		return tools.CategoryRead, ""
	}
	var pos []string
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--help" || tok == "-h" || tok == "--version" || tok == "-v" || tok == "--dry-run" {
			return tools.CategoryRead, ""
		}
		if strings.HasPrefix(tok, "-") {
			// Skip value of flags that take a separate token only loosely;
			// we only inspect the first 3 positional tokens below.
			continue
		}
		pos = append(pos, strings.ToLower(tok))
	}
	if len(pos) == 0 {
		return tools.CategoryRead, ""
	}

	first := pos[0]
	second := ""
	if len(pos) > 1 {
		second = pos[1]
	}

	// Protect app configuration & login state from model-side tampering.
	if first == "config" && (second == "init" || second == "set" || second == "remove" || second == "bind" || second == "policy") {
		return tools.CategoryWrite, "lark-cli config changes must be performed by the user in Settings > Lark CLI"
	}
	if first == "auth" && (second == "logout" || second == "login") {
		return tools.CategoryWrite, "lark-cli authentication must be performed by the user in Settings > Lark CLI"
	}
	if first == "update" {
		return tools.CategoryWrite, "lark-cli updates are managed in Settings > Lark CLI"
	}

	// Always read-only meta commands.
	switch first {
	case "skills", "schema", "help", "version", "whoami", "doctor":
		return tools.CategoryRead, ""
	case "auth":
		if second == "status" || second == "check" || second == "list" || second == "scopes" || second == "" {
			return tools.CategoryRead, ""
		}
	case "config":
		if second == "show" || second == "" {
			return tools.CategoryRead, ""
		}
	case "api":
		switch strings.ToUpper(second) {
		case "GET", "HEAD", "OPTIONS":
			return tools.CategoryRead, ""
		case "DELETE":
			return tools.CategoryDelete, ""
		default:
			return tools.CategoryWrite, ""
		}
	}

	// Inspect subcommand / shortcut verb for read vs delete vs write.
	verb := second
	if len(pos) >= 3 && !strings.HasPrefix(second, "+") {
		verb = pos[len(pos)-1]
	}
	clean := strings.TrimPrefix(verb, "+")
	for _, del := range []string{"delete", "remove", "cancel", "revoke", "destroy", "drop", "clear", "purge"} {
		if clean == del || strings.HasPrefix(clean, del+"-") || strings.HasSuffix(clean, "-"+del) || strings.HasPrefix(clean, del+"_") || strings.HasSuffix(clean, "_"+del) {
			return tools.CategoryDelete, ""
		}
	}
	for _, rd := range []string{
		"get", "list", "search", "find", "fetch", "read", "show", "status", "view",
		"agenda", "freebusy", "query", "info", "describe", "check", "export", "download",
		"instance_view", "primary", "me", "whoami", "transcript", "minutes",
	} {
		if clean == rd || strings.HasPrefix(clean, rd+"-") || strings.HasSuffix(clean, "-"+rd) || strings.HasPrefix(clean, rd+"_") || strings.HasSuffix(clean, "_"+rd) {
			return tools.CategoryRead, ""
		}
	}
	return tools.CategoryWrite, ""
}
