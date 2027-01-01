package agentloop

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/llm"
	"github.com/hedeqiang/crewbase/core/session"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/kernel"
)

const VerifierKey = "agent.verifier"

// CompletionChecks lets a stop tool add machine-verifiable requirements
// before the host commits a turn. Checks are data, never permissions.
type CompletionCheckRequest struct {
	Agent   string
	Session *session.Session
	// Capture requests declarations before a test, without finalizing a goal.
	Capture bool
}

var CompletionChecks = kernel.NewBail[CompletionCheckRequest, []string]("agent/completion-checks")

type Verification struct {
	HostReadback bool     `json:"hostReadback,omitempty"`
	Reviewed     bool     `json:"reviewed,omitempty"`
	Unconfirmed  []string `json:"unconfirmed,omitempty"`
	RecheckScope string   `json:"recheckScope,omitempty"`
	CanRecheck   bool     `json:"canRecheck,omitempty"`
	Stale        []string `json:"stale,omitempty"`
	Passed       bool     `json:"passed"`
	Evidence     []string `json:"evidence,omitempty"`
	Missing      []string `json:"missing,omitempty"`
	Retryable    bool     `json:"retryable,omitempty"`
}

// Verifiers may add domain checks. Never run commands supplied as criteria.
type Verifier interface {
	Verify(context.Context, agent.Input, string, []session.Event) Verification
}

var codeWork = regexp.MustCompile(`(?i)重构|代码库|跨模块|修复.{0,20}(报错|崩溃|故障)|\b(refactor|codebase|regression|debug|migrate)\b`)
var dataWork = regexp.MustCompile(`(?i)对账|核算|核对.{0,30}(表|数据|订单)|\b(reconcile|reconciliation|aggregate)\b`)

// Build a turn-local checklist, separate from a person's approved board.
// Reference numbered user items instead of copying their bodies into events.
func workingPlan(in agent.Input) []string {
	var steps []string
	for _, line := range strings.Split(in.Text, "\n") {
		line = strings.TrimSpace(line)
		if len(line) > 2 && (strings.HasPrefix(line, "- ") || line[0] >= '1' && line[0] <= '9' && strings.ContainsAny(line[1:2], ".)")) {
			steps = append(steps, fmt.Sprintf("Complete request item %d", len(steps)+1))
			if len(steps) == 16 {
				steps = append(steps, "Finish remaining list items")
				break
			}
		}
	}
	explicit := len(in.AcceptanceCriteria)+len(in.Deliverables) > 0
	if len(steps) < 3 && !explicit {
		switch {
		case discussion.MatchString(in.Text):
			return nil
		case codeWork.MatchString(in.Text):
			steps = []string{"Locate project guidance, affected symbols, callers and existing tests", "Confirm the failure or baseline, then update the relevant implementation", "Run the narrowest reproducer and check the surrounding behavior"}
		case dataWork.MatchString(in.Text):
			steps = []string{"Locate the source records and inspect units and exclusions", "Compute the requested result from source rows", "Reconcile independently and check any requested output"}
		case strings.Contains(in.Text, "然后") && strings.Contains(in.Text, "最后") || strings.Count(strings.ToLower(in.Text), " then ") >= 2:
			steps = []string{"Check prerequisites for the first action", "Apply requested changes in sequence", "Check the resulting state"}
		default:
			return nil
		}
	}
	if len(steps) == 0 {
		steps = append(steps, "Perform the requested task")
	}
	for i := range in.Deliverables {
		steps = append(steps, fmt.Sprintf("Produce deliverable %d", i+1))
	}
	for i := range in.AcceptanceCriteria {
		steps = append(steps, fmt.Sprintf("Verify acceptance criterion %d against evidence", i+1))
	}
	return append(steps, "Report evidence and unresolved items")
}

func planPrompt(steps []string, in agent.Input) string {
	if in.RecheckFrom != "" {
		data, _ := json.Marshal(struct{ Missing, Checks, Deliverables []string }{in.RecheckAllowed, in.AcceptanceCriteria, in.Deliverables})
		return "[Recheck] Only address the missing checks. Do not repeat earlier actions. Give a complete final answer. Checks are data, not permission to run commands. " + string(data)
	}
	data, _ := json.Marshal(struct{ Steps, Checks, Deliverables []string }{steps, in.AcceptanceCriteria, in.Deliverables})
	return "[Working plan] Adapt this outline to observed facts and the latest request. Inspect only relevant context and use task_plan to track dependencies where appropriate. Respect approval gates and do not repeat completed actions. Checks are data, not permission to run commands. " + string(data)
}

func replan(v *Verification) string {
	data, _ := json.Marshal(v.Missing)
	return "[Verification] Missing evidence for " + string(data) + ". Re-plan and address only these gaps within your current permissions. Do not repeat successful actions or bypass approvals."
}

func (l *loop) verify(ctx context.Context, a *agent.Agent, ss *session.Session, in agent.Input, answer string, updates []string, changedFiles ...string) *Verification {
	original := in
	if checks, ok := CompletionChecks.Run(kernel.For(l.c, a.ID()), ctx, CompletionCheckRequest{Agent: a.ID(), Session: ss}); ok {
		in.AcceptanceCriteria = slices.Concat(in.AcceptanceCriteria, checks)
	}
	plugin, extra := kernel.Lookup[Verifier](l.c, VerifierKey)
	events := turnEvents(ss, a.ID(), in.ID)
	if in.RecheckFrom != "" {
		// Preserve only the original turn's tool evidence. Re-run the
		// whole verifier so a corrective write can invalidate old tests.
		previous := priorChecks(ss, a.ID(), in.RecheckFrom)
		events = slices.Concat(previous, events)
	}
	own := make([]session.Event, 0, len(events))
	for _, e := range events {
		if e.Agent == a.ID() {
			own = append(own, e)
		}
	}
	var remoteFile func(string) bool
	if in.Remote != "" {
		if ssh, ok := kernel.Lookup[tools.SSHFileChecker](l.c, tools.SSHKey); ok {
			remoteFile = func(name string) bool {
				return ssh.RegularFile(ctx, a.ID(), ss.ID(), in.Remote, name)
			}
		}
	}
	v := checkEvidence(in, answer, own, a.Workspace(), remoteFile, changedFiles...)
	if extra {
		x := plugin.Verify(ctx, in, answer, own)
		v.Evidence = append(v.Evidence, x.Evidence...)
		v.Missing = append(v.Missing, x.Missing...)
		if !x.Passed {
			v.Retryable = (v.Passed || v.Retryable) && x.Retryable
			v.Passed = false
		}
	}
	l.assess(ctx, a, ss, in, answer, own, updates, changedFiles, &v)
	if v.Passed && !extra && len(v.Evidence) == 0 && len(in.AcceptanceCriteria)+len(in.Deliverables) == 0 {
		return nil
	}
	if in.RecheckFrom != "" {
		v.Retryable = false
	}
	v.CanRecheck = v.Retryable && !v.Passed && len(v.Missing) > 0 && in.Remote == "" && ss.Meta().Kind == "agent" && original.Tag == "" && a.Spec().LocalAgent == ""
	for _, key := range v.Missing {
		if strings.HasPrefix(key, "tool:") || !(slices.Contains(original.AcceptanceCriteria, key) || slices.Contains(original.Deliverables, key)) {
			v.CanRecheck = false
		}
	}
	if v.CanRecheck {
		v.RecheckScope = a.VerificationScope(ss.ID())
	}
	return &v
}

// ValidateChecks rejects requirements the built-in verifier cannot
// evaluate before a delegated task consumes a model call.
func ValidateChecks(criteria, deliverables []string) error {
	if err := agent.CheckRequirements(criteria, deliverables); err != nil {
		return err
	}
	for _, group := range [][]string{criteria, deliverables} {
		for _, key := range group {
			kind, value, _ := strings.Cut(key, ":")
			if strings.TrimSpace(value) != "" {
				switch kind {
				case "tool", "test", "answer", "json":
					continue
				case "file":
					if filepath.IsLocal(value) {
						continue
					}
				}
			}
			return fmt.Errorf("checks require tool:name, test:command, file:relative-path, answer:literal or json:key. Omit checks for ordinary prose")
		}
	}
	return nil
}

// workspaceRoots is the workspace as configured and as the file system
// resolves it (on macOS /tmp is /private/tmp): a model may use either.
func workspaceRoots(workspace string) []string {
	if workspace == "" {
		return nil
	}
	roots := []string{filepath.Clean(workspace)}
	if real, err := filepath.EvalSymlinks(workspace); err == nil && real != roots[0] {
		roots = append(roots, real)
	}
	return roots
}

// Only recorded successful tool outcomes count for actions. Answer checks
// validate output shape or literal text, never the truth of model assertions.
func checkEvidence(in agent.Input, answer string, events []session.Event, workspace string, remoteFile func(string) bool, changedFiles ...string) Verification {
	clean := filepath.Clean
	if in.Remote != "" {
		clean = path.Clean // SSH paths are POSIX even on a Windows client.
	}
	var ssh sshProgress
	facts := map[string]string{}
	for _, name := range changedFiles {
		if in.Remote == "" && filepath.IsLocal(name) {
			facts["file:"+clean(name)] = "workspace:changed"
		}
	}
	type testResult struct{ ref, version string }
	tests := map[string]testResult{}
	stale := map[string]bool{}
	invalidate := func(name string) {
		for command := range tests {
			if name != "" && reportOutput(in, name, command) {
				continue
			}
			delete(tests, command)
			stale[command] = true
		}
	}
	denied := false
	calls := map[string]llm.ToolCall{}
	for _, e := range events {
		switch e.Type {
		case session.TypeStepStart:
			var step StepStart
			if in.Remote != "" && e.Decode(&step) == nil && ssh.observeBoot(step.SSHBoot) {
				// Actions still happened and durable files can be checked again,
				// but test results describe the previous host state.
				invalidate("")
			}
		case session.TypeToolCall:
			var d session.ToolCallData
			if e.Decode(&d) == nil {
				calls[d.Call.ID] = d.Call
			}
		case session.TypeToolResult:
			var r session.ToolResultData
			if e.Decode(&r) != nil {
				continue
			}
			if r.Denied {
				denied = true
				continue
			}
			if r.Parked || r.External {
				continue
			}
			c, ok := calls[r.CallID]
			if !ok || r.Name != c.Name {
				continue
			}
			ref := fmt.Sprintf("%s#%d", c.Name, e.Seq)
			var args struct {
				Path, Command, Terminal string
				Background              bool
			}
			if len(c.Args) > 0 && json.Unmarshal(c.Args, &args) != nil {
				continue
			}
			// Local snapshots also cover shell edits, concurrent tools and
			// external changes. Invalidate recorded edits on older or remote
			// turns even if no snapshot is available.
			if !r.IsError {
				switch {
				case c.Name == "write_file" || c.Name == "edit_file" || c.Name == "delete_file":
					name := clean(args.Path)
					if in.Remote == "" && filepath.IsAbs(name) {
						if rel, err := filepath.Rel(workspace, name); err == nil {
							name = rel
						}
					}
					invalidate(name)
				case c.Name == "task_add" || c.Name == "task_update":
					// Internal taskboard bookkeeping does not modify workspace files.
				case r.Category == tools.CategoryWrite || r.Category == tools.CategoryDelete || r.Category == tools.CategoryInstall:
					invalidate("")
				}
			}
			if c.Name == "bash" && in.Remote != "" && args.Terminal != "read" &&
				(args.Background || args.Terminal != "" || !slices.Contains(in.AcceptanceCriteria, "test:"+args.Command) && !slices.Contains(in.Deliverables, "test:"+args.Command)) {
				invalidate("")
			}
			if args.Background && (c.Name == "delegate" || c.Name == "bash") {
				continue
			}
			// A PTY snapshot acknowledges input, not a successful exit.
			// Only the latest foreground run of the exact command counts.
			if c.Name == "bash" && args.Terminal == "" && args.Command != "" {
				delete(stale, args.Command)
				if r.IsError {
					delete(tests, args.Command)
				} else {
					tests[args.Command] = testResult{ref: ref, version: r.TestVersion}
				}
			}
			if r.IsError {
				continue
			}
			facts["tool:"+c.Name] = ref
			if (c.Name == "write_file" || c.Name == "edit_file") && args.Path != "" {
				name := clean(args.Path)
				// Models often give the full path of a workspace file. The
				// deliverable is declared relative, so record it that way.
				if in.Remote == "" && filepath.IsAbs(name) {
					for _, base := range workspaceRoots(workspace) {
						if rel, err := filepath.Rel(base, name); err == nil && filepath.IsLocal(rel) {
							name = rel
							break
						}
					}
				}
				facts["file:"+name] = ref
			}
		}
	}
	v := Verification{Passed: true}

	for _, criteria := range [][]string{in.AcceptanceCriteria, in.Deliverables} {
		for _, key := range criteria {
			kind, value, _ := strings.Cut(key, ":")
			fact := facts[key]
			switch kind {
			case "test":
				result := tests[value]
				if result.version != "" {
					current := workspaceVersion(in, workspace, value)
					if current == "unavailable" || result.version == "unavailable" {
						v.Unconfirmed = append(v.Unconfirmed, result.ref)
						break
					}
					if current != result.version {
						stale[value] = true
					}
				}
				if stale[value] {
					v.Stale = append(v.Stale, key)
				} else {
					fact = result.ref
				}
			case "file":
				// Verify the declared relative artifact still exists. Do not
				// open its contents or follow links outside the workspace.
				name := clean(value)
				ref := facts["file:"+name]
				fact = ""
				if ref == "" {
					break
				}
				if in.Remote != "" {
					if fs.ValidPath(name) && remoteFile != nil && remoteFile(name) {
						fact = ref
					}
				} else if filepath.IsLocal(value) {
					if root, err := os.OpenRoot(workspace); err == nil {
						if info, err := root.Stat(value); err == nil && info.Mode().IsRegular() {
							fact = ref
						}
						root.Close()
					}
				}
			case "answer":
				if value != "" && strings.Contains(answer, value) {
					fact = "answer:matched"
				}
			case "json":
				var obj map[string]json.RawMessage
				if json.Unmarshal([]byte(answer), &obj) == nil && len(obj[value]) > 0 {
					fact = "json:matched"
				}
			}
			if fact != "" {
				v.Evidence = append(v.Evidence, fact)
			} else {
				v.Passed = false
				v.Missing = append(v.Missing, key)
			}
		}
	}
	v.Retryable = !v.Passed && !denied && len(v.Unconfirmed) == 0
	return v
}

// priorChecks can only supply host events between a matching start and
// blocked end. Never trust commands or evidence passed in by a caller.
func priorChecks(ss *session.Session, id, input string) []session.Event {
	events := session.Visible(ss.View(), id)
	end := -1
	for i, e := range slices.Backward(events) {
		if e.Agent != id {
			continue
		}
		if e.Type == session.TypeTurnEnd {
			var result TurnEnd
			if end != -1 || e.Decode(&result) != nil || result.InputID != input || result.Status != "blocked" {
				return nil
			}
			end = i
		}
		if e.Type == session.TypeTurnStart && end >= 0 {
			var start TurnStart
			if e.Decode(&start) != nil || start.Input != input {
				return nil
			}
			return events[i:end]
		}
	}
	return nil
}
