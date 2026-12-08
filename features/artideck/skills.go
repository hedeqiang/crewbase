package artideck

// Crewbase-adapted Artideck skills & Full Workflow session-start routing.
//
// Attribution: Inspired by Artideck (https://github.com/Innei/artideck) workflows
// and adapted specifically for Crewbase's native tools (Artideck, ArtideckComments,
// skill_load, read_file, write_file, edit_file, exec, subagent) with peaceful
// coexistence alongside Open Artifact (@crewbase/open-artifact).

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const managedMarker = "artideck-managed: v1"

type managedSkill struct {
	Name        string
	Description string
	ArgHint     string
	Workflow    bool // true = only installed when Full Workflow mode is enabled
	Body        string
}

var allSkills = []managedSkill{
	{
		Name:        "artideck",
		Description: "Create and iterate on interactive Artideck artifacts (artboard, document, whiteboard, html, slides, report, storyboard, verify) stored in .artideck/artifacts/ inside the workspace.",
		ArgHint:     "<artboard|document|whiteboard|html|slides|report|storyboard|verify> <topic>",
		Workflow:    false,
		Body: `# Artideck Artifacts in Crewbase

Artideck gives you interactive pages inside Crewbase's Preview panel where your human partner can compare options, comment inline, vote on layouts, tune HTML benches, or pass/reject verify reports — and their feedback comes straight back into this conversation.

## Coexistence with Open Artifact
Crewbase can run both **Artideck** and **Open Artifact** side by side:
- Use **Artideck** (tools: ` + "`Artideck`" + `, ` + "`ArtideckComments`" + `) when the user asks for ` + "`/artideck`" + `, interactive artboards, design reviews with inline asks, verify reports, storyboards, HTML benches, or coding-agent decision workflows.
- Use **Open Artifact** (tools: ` + "`Artifact`" + `, ` + "`ArtifactData`" + `, ` + "`ArtifactComments`" + `) when the user asks for ` + "`/open-artifacts`" + ` or general office deliverables (PPTX/PDF decks, spreadsheets, standalone pages) unless they specify Artideck.

## Artifact Types
| What is being decided / delivered | Type |
|---|---|
| Compare multiple UI screens, layouts, states, or visual directions side by side | ` + "`artboard`" + ` |
| Architecture, design doc, RFC, investigation, review, or proposal with inline questions | ` + "`document`" + ` |
| Collaborative boxes-and-arrows architecture / flow diagram | ` + "`whiteboard`" + ` |
| Single tunable interactive UI component, motion, or visual bench | ` + "`html`" + ` |
| Presentation deck with speaker notes | ` + "`slides`" + ` |
| Live data charts and tables refreshed by scripts | ` + "`report`" + ` |
| Product demo video planned shot by shot with voiceover and timeline | ` + "`storyboard`" + ` |
| Claim-by-claim execution proof (tests, API responses, commands) for pass/reject/waive | ` + "`verify`" + ` |

## Workflow
1. **Start first**: Call ` + "`Artideck`" + ` with ` + "`action: \"start\"`" + ` and ` + "`artifact: \"<type>/<slug>\"`" + ` (for new documents/artifacts, include ` + "`purpose`" + ` such as ` + "`design|plan|investigation|review|explainer`" + ` and ` + "`discipline`" + ` such as ` + "`ui|backend|infra|ai|devx|data`" + `).
2. **Read the returned contract**: When content is missing, ` + "`start`" + ` returns the exact ` + "`write`" + ` file path (inside ` + "`.artideck/artifacts/<type>/<slug>/`" + `) AND the complete ` + "`writing`" + ` format guide for that type.
3. **Write native files directly**: Use Crewbase's ` + "`write_file`" + ` / ` + "`edit_file`" + ` tools to author the file at ` + "`write`" + ` (e.g. ` + "`doc.xml`" + ` for documents, ` + "`canvas.json`" + ` / board files for artboards). Never manually edit server-owned ` + "`properties.json`" + `, ` + "`comments.json`" + `, or ` + "`.state/`" + `.
4. **Validate**: Call ` + "`Artideck`" + ` with ` + "`action: \"check\"`" + ` and fix any reported errors before sharing.
5. **Apply feedback**: When the user comments, votes, or submits a verdict in the Preview panel, call ` + "`ArtideckComments`" + ` (` + "`action: \"list\"`" + `, ` + "`sections: \"all\"`" + `, ` + "`detail: true`" + `), make the requested edits, run ` + "`check`" + `, and reply/resolve via ` + "`ArtideckComments`" + ` (` + "`action: \"reply\"`" + ` / ` + "`action: \"resolve\"`" + `).`,
	},
	{
		Name:        "artideck-brainstorming",
		Description: "Artideck full-workflow brainstorming: explore requirements, present visual artboard options or an interactive design doc with inline questions, and lock an approved spec before writing code.",
		Workflow:    true,
		Body: `# Artideck Brainstorming

Use this skill before writing code for a new feature, UI screen, or significant behavior change.

## Steps
1. **Understand the workspace first**: Quickly inspect the relevant project files, conventions, and design system (if any) without making edits yet.
2. **Clarify high-leverage decisions visually**:
   - For UI / multi-screen / layout tasks: call ` + "`Artideck`" + ` (` + "`action: \"start\"`" + `, ` + "`artifact: \"artboard/<topic>\"`" + `) to sketch 2–3 concrete directions side by side with a choice group so the user can pick visually instead of reading walls of Markdown.
   - For architecture / API / spec decisions: call ` + "`Artideck`" + ` (` + "`action: \"start\"`" + `, ` + "`artifact: \"document/<topic>\"`" + `, ` + "`purpose: \"design\"`" + `, ` + "`discipline: \"...\"`" + `) and include structured inline questions/options for unresolved decisions.
3. **Wait for human decision**: Summarize the trade-offs concisely and link the opened Artideck page. When the user picks an option or leaves comments, read them with ` + "`ArtideckComments`" + ` and update the artifact.
4. **Produce the approved spec**: Once direction is approved, finalize the written design/spec (scope, interfaces, edge cases, verification criteria) and transition to ` + "`artideck-executing-specs`" + `.`,
	},
	{
		Name:        "artideck-executing-specs",
		Description: "Artideck full-workflow spec execution: slice an approved spec into small tasks, implement under red-green TDD, keep a decision ledger, review the branch, and hand off to verification.",
		Workflow:    true,
		Body: `# Artideck Executing Specs (TDD)

Use this skill once a design or spec is approved and ready to build.

## Execution Rules
1. **Choose workspace isolation**: Consider ` + "`artideck-using-git-worktrees`" + ` when building a non-trivial feature branch so main stays clean.
2. **Slice into verifiable tasks**: Break the spec into small vertical increments, each with an explicit test or runnable proof.
3. **Red-Green-Refactor**:
   - For logic, contracts, and bug fixes: write a failing test first, run it to see it fail, implement the minimal fix/feature, then re-run until green.
   - For pure copy/styling/wiring diffs: apply directly and run typecheck/build checks.
4. **Three-Failure Stop Rule**: If three attempts at fixing the same failure do not resolve it, stop stacking patches, diagnose the root architectural cause, and discuss with the user.
5. **Fresh Review & Handoff**: Before claiming completion, review ` + "`git diff`" + ` critically (or dispatch a subagent reviewer), ensure all tests/linters pass in this session, and run ` + "`artideck-verifying`" + `.`,
	},
	{
		Name:        "artideck-verifying",
		Description: "Artideck full-workflow verification: prove built behavior with real command outputs in a verify report and compare built screens side-by-side against approved designs.",
		Workflow:    true,
		Body: `# Artideck Verifying

Never claim work is done, fixed, or passing without fresh evidence executed in this session.

## What to Verify
1. **Execution Claims (` + "`verify/<topic>`" + ` artifact)**:
   - Call ` + "`Artideck`" + ` (` + "`action: \"start\"`" + `, ` + "`artifact: \"verify/<topic>\"`" + `) when delivering a non-trivial change or release.
   - Record concrete claims backed by real commands and outputs (unit tests, integration runs, API responses, build logs) AND explicitly list anything in **Not verified** with why.
   - Run ` + "`Artideck`" + ` (` + "`action: \"check\"`" + `) before presenting to the user for Pass / Reject / Waive.
2. **Visual Comparison (when UI was approved on an Artboard)**:
   - Place the built UI screenshot/state beside the approved design in an artboard verify group so the user can visually compare and click Pass or Reject.
3. **Respond to Rejections**:
   - If the user rejects a claim or screen, read feedback via ` + "`ArtideckComments`" + `, fix the root cause, re-run verification, update the evidence, reply, and leave it open for the user to Pass.`,
	},
	{
		Name:        "artideck-design-system",
		Description: "Artideck design system skill: inspect or define project design tokens, typography, color palette, spacing, and component consistency before drawing multi-screen mockups.",
		Workflow:    true,
		Body: `# Artideck Design System

Before drawing multiple UI screens or redesigning an interface:
1. Inspect the repository's existing CSS tokens, theme variables, component primitives, and typography scale (` + "`read_file`" + `).
2. Reuse the project's real tokens and light/dark palettes rather than inventing mismatched colors.
3. If the project has no design system yet, establish a concise token baseline (color roles, typography scale, radii, spacing, elevation) and document it clearly before expanding to multiple screens.`,
	},
	{
		Name:        "artideck-interface-craft",
		Description: "Artideck interface craft skill: craft high-signal UI mockups and interactive HTML benches using real domain copy, both light/dark themes, realistic states, and clear visual hierarchy.",
		Workflow:    true,
		Body: `# Artideck Interface Craft

When designing UI artboards or interactive HTML benches:
- Use realistic domain copy and real data shapes — never lorem ipsum.
- Show key interactive states (default, hover/focus, empty, loading, error) relevant to the decision.
- Support both light and dark themes when the target app supports both.
- Keep layouts intentional, scannable, and faithful to the target platform's density and navigation patterns.`,
	},
	{
		Name:        "artideck-using-git-worktrees",
		Description: "Artideck git worktree workflow: isolate feature/fix branches cleanly using git worktrees before editing code when working on multi-step specs.",
		Workflow:    true,
		Body: `# Artideck Using Git Worktrees

When starting a multi-step spec implementation in a git repository:
1. Check current branch and working tree cleanliness (` + "`git status`" + `).
2. If the user wants branch isolation or parallel work, create a dedicated worktree (` + "`git worktree add`" + `) or branch before the first edit.
3. Verify tests pass in the isolated worktree before merging or handing off to ` + "`artideck-verifying`" + `.`,
	},
}

func (s *Service) skillsDir() string {
	return filepath.Join(s.cfg.Dir, "skills")
}

// syncSkills installs or removes managed Artideck skills under <dir>/skills/.
// User-authored skills without the artideck-managed marker are never touched.
func (s *Service) syncSkills(enabled, workflow bool) {
	base := s.skillsDir()
	for _, sk := range allSkills {
		dir := filepath.Join(base, sk.Name)
		file := filepath.Join(dir, "SKILL.md")
		want := enabled && (!sk.Workflow || workflow)
		if !want {
			if b, err := os.ReadFile(file); err == nil && strings.Contains(string(b), managedMarker) {
				_ = os.Remove(file)
				_ = os.Remove(dir)
			}
			continue
		}
		if b, err := os.ReadFile(file); err == nil && !strings.Contains(string(b), managedMarker) {
			continue // keep user-authored skill with the same name
		}
		var fm strings.Builder
		fm.WriteString("---\n")
		fmt.Fprintf(&fm, "name: %s\n", sk.Name)
		fmt.Fprintf(&fm, "description: %s\n", yamlString(sk.Description))
		if sk.ArgHint != "" {
			fmt.Fprintf(&fm, "argument-hint: %s\n", yamlString(sk.ArgHint))
		}
		fmt.Fprintf(&fm, "%s\n---\n\n%s\n", managedMarker, strings.TrimSpace(sk.Body))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			continue
		}
		_ = os.WriteFile(file, []byte(fm.String()), 0o644)
	}
}

// renderPromptFragment returns the dynamic system prompt fragment when
// Artideck is active. When Full Workflow is enabled, it provides the automatic
// session-start routing bootstrap mapped to Crewbase's native tools while
// preserving coexistence with Open Artifact.
func (s *Service) renderPromptFragment(agentID string) string {
	if !s.isActive() {
		return ""
	}
	// Skip full workflow routing for ephemeral subagents (matching <SUBAGENT-STOP>).
	isSubagent := false
	if agentID != "" && s.agents != nil {
		if ag, ok := s.agents.Get(agentID); ok && ag.Spec().Ephemeral {
			isSubagent = true
		}
	}
	if !s.isWorkflowActive() || isSubagent {
		return "## Artideck\n" +
			"Artideck is available (`Artideck` and `ArtideckComments` tools, `/artideck` skill) for interactive artboards, design docs, whiteboards, HTML benches, slides, reports, storyboards and verify reports inside `.artideck/artifacts/`. " +
			"If Open Artifact is also enabled, both coexist: use Artideck for coding-agent decision artifacts, artboards, verify reports, or `/artideck`, and Open Artifact for `/open-artifacts` or general office deliverables."
	}
	return "## Artideck Full Workflow\n" +
		"Artideck Full Workflow is enabled (`Artideck`, `ArtideckComments`, and `skill_load`).\n" +
		"Before reading project files or writing code for a non-trivial task, load the matching skill with `skill_load`:\n" +
		"- New feature, UI design, or behavior change (\"let's build X\"): `artideck-brainstorming` (sketch options on an Artideck artboard or design doc before coding).\n" +
		"- Approved spec to build: `artideck-executing-specs` (red-green TDD, three-failure stop rule; use `artideck-using-git-worktrees` when isolating a branch).\n" +
		"- Work built or bug fixed: `artideck-verifying` (prove claims with fresh commands in this session; create a `verify/<topic>` report or visual check before claiming done).\n" +
		"- Standalone interactive artifact (artboard, design doc, whiteboard, HTML bench, slides, report, storyboard, verify): `artideck`.\n" +
		"Plain questions, quick read-only checks, and explicit user overrides do not need a workflow gate. " +
		"Coexistence: if Open Artifact (`Artifact` tools) is also enabled, respect the user's choice (`/open-artifacts` vs `/artideck`) rather than overriding Open Artifact."
}

func yamlString(v string) string {
	v = strings.ReplaceAll(v, "\n", " ")
	v = strings.ReplaceAll(v, "\\", "\\\\")
	v = strings.ReplaceAll(v, "\"", "\\\"")
	return `"` + v + `"`
}
