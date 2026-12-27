package artideck

// Native Crewbase tools for Artideck:
//   - Artideck: start, get, check, list, changes, modules, tags, scene, canvas,
//     publish, pull, report, storyboard, stop
//   - ArtideckComments: list, read, reply, resolve, add, ack, answer, note,
//     choose, submit, pass, reject, waive
//
// Tool group is "artideck" (separate from Open Artifact's "artifact" group)
// so both plugins coexist cleanly without any name or schema collision.

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/tools"
)

// Group is the tool family for Artideck tools.
const Group = "artideck"

// Card is persisted in session events (artideck/artifact) to render an
// interactive artifact card in the conversation timeline.
type Card struct {
	URL         string `json:"url"` // canonical id: artideck://<type>/<id>
	Title       string `json:"title,omitempty"`
	Type        string `json:"type,omitempty"`        // artboard|document|whiteboard|html|slides|report|storyboard|verify
	Root        string `json:"root,omitempty"`        // project directory or relative artifact path
	ViewURL     string `json:"viewUrl,omitempty"`     // iframe-embeddable proxy URL
	ExternalURL string `json:"externalUrl,omitempty"` // direct localhost URL for browser
	Action      string `json:"action,omitempty"`
	Agent       string `json:"agent,omitempty"`
	Source      string `json:"source"` // "artideck"
}

func (s *Service) registerTools() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.toolCtx != nil {
		return
	}
	tc := s.c.Fork("")
	s.reg.Register(tc, s.artideckTool())
	s.reg.Register(tc, s.commentsTool())
	s.toolCtx = tc
	s.status.Tools = []string{"Artideck", "ArtideckComments"}
}

func (s *Service) dropTools() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.toolCtx != nil {
		s.toolCtx.Dispose()
		s.toolCtx = nil
		s.status.Tools = nil
	}
}

func (s *Service) artideckTool() *tools.Tool {
	return &tools.Tool{
		Name: "Artideck",
		Description: "Manage Artideck interactive artifacts (artboard, document, whiteboard, html, slides, report, storyboard, verify) stored in .artideck/artifacts/ inside the workspace. " +
			"Use action='start' before writing a new artifact to start the local server, get the exact native file path (write) and format writing guide, and open a live preview card in Crewbase. " +
			"Edit the returned native file directly with write_file/edit_file, then call action='check' to validate.",
		Params: tools.Schema(map[string]any{
			"action": map[string]any{
				"type":        "string",
				"enum":        []string{"start", "get", "check", "list", "changes", "modules", "tags", "scene", "canvas", "publish", "pull", "report", "storyboard", "stop"},
				"description": "Operation to perform. Use 'start' to create/open an artifact, 'check' to validate edits, 'get' or 'list' to inspect artifacts, 'changes' to inspect human edits, 'publish' to share on Artideck Cloud.",
			},
			"artifact": map[string]any{
				"type":        "string",
				"description": "Artifact locator in <type>/<slug> format, e.g. artboard/settings-layout, document/auth-spec, whiteboard/arch, html/slider, slides/q2, report/metrics, storyboard/demo, verify/release-v1.",
			},
			"project_dir": map[string]any{
				"type":        "string",
				"description": "Project directory (defaults to your workspace). Must stay inside your workspace outside host mode.",
			},
			"purpose": map[string]any{
				"type":        "string",
				"description": "Required when creating a new artifact (e.g. for document: design, plan, investigation, review, explainer).",
			},
			"discipline": map[string]any{
				"type":        "string",
				"description": "Required when creating a new artifact, comma-separated (e.g. ui, backend, infra, ai, devx, data, growth, media).",
			},
			"title": map[string]any{
				"type":        "string",
				"description": "Optional display title for the artifact card shown in Crewbase.",
			},
			"detail": map[string]any{
				"type":        "boolean",
				"description": "Pass --detail (for get: full markdown / native source).",
			},
			"source": map[string]any{
				"type":        "boolean",
				"description": "Pass --source (for get on document: raw LiteXML).",
			},
			"mockup": map[string]any{
				"type":        "boolean",
				"description": "Pass --mockup on start to include phone device mockup guide.",
			},
			"open": map[string]any{
				"type":        "boolean",
				"description": "Whether to open the artifact in Crewbase's Preview panel on start (default true).",
			},
			"public": map[string]any{
				"type":        "boolean",
				"description": "For publish: publish publicly.",
			},
			"private": map[string]any{
				"type":        "boolean",
				"description": "For publish: publish as owner-only private link.",
			},
			"target": map[string]any{
				"type":        "string",
				"description": "Optional Cloud URL/ID for get, or sub-action for modules/tags/canvas/report/storyboard/changes (e.g. 'ack').",
			},
			"receipt": map[string]any{
				"type":        "string",
				"description": "Receipt token for changes ack.",
			},
			"extra_args": map[string]any{
				"type":        "array",
				"items":       map[string]any{"type": "string"},
				"description": "Optional additional CLI flags passed directly to the Artideck subcommand.",
			},
		}, "action"),
		Category: tools.CategoryWrite,
		PathArgs: []string{"project_dir"},
		Load:     tools.LoadDeferred,
		Group:    Group,
		Classify: func(call tools.Call) (string, string) {
			var a struct {
				Action   string `json:"action"`
				Artifact string `json:"artifact"`
			}
			_ = call.Decode(&a)
			sum := "Artideck " + a.Action
			if a.Artifact != "" {
				sum += ": " + a.Artifact
			}
			switch a.Action {
			case "get", "list", "check", "changes", "scene":
				return tools.CategoryRead, sum
			case "publish":
				return tools.CategoryPublish, sum
			case "stop":
				return tools.CategoryDelete, sum
			default:
				return tools.CategoryWrite, sum
			}
		},
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			return s.execArtideck(ctx, call)
		},
	}
}

func (s *Service) commentsTool() *tools.Tool {
	return &tools.Tool{
		Name:        "ArtideckComments",
		Description: "Read and respond to human feedback on an Artideck artifact: comments, inline document asks, artboard option choices/rounds, and verify pass/reject/waive verdicts.",
		Params: tools.Schema(map[string]any{
			"action": map[string]any{
				"type": "string",
				"enum": []string{"list", "read", "reply", "resolve", "add", "ack", "deliver", "answer", "note", "choose", "submit", "pass", "reject", "waive"},
			},
			"artifact":    map[string]any{"type": "string", "description": "Artifact locator (<type>/<slug>)."},
			"project_dir": map[string]any{"type": "string", "description": "Project directory (defaults to your workspace)."},
			"sections":    map[string]any{"type": "string", "description": "For list: e.g. 'all', 'threads,asks', 'threads,groups,rounds'."},
			"section":     map[string]any{"type": "string", "description": "For list: single collection (threads|asks|groups|rounds)."},
			"detail":      map[string]any{"type": "boolean", "description": "For list/read: include complete evidence."},
			"all":         map[string]any{"type": "boolean", "description": "For list: include all threads (not only unread); for pass: pass all remaining."},
			"thread":      map[string]any{"type": "string", "description": "Thread ID for read, reply, or resolve."},
			"text":        map[string]any{"type": "string", "description": "Message text for add, reply, note, answer, reject, pass, or waive."},
			"snapshot":    map[string]any{"type": "string", "description": "Snapshot token for read/list."},
			"receipt":     map[string]any{"type": "string", "description": "Receipt token for ack/deliver."},
			"block":       map[string]any{"type": "string", "description": "Document/report block ID for add."},
			"quote":       map[string]any{"type": "string", "description": "Quoted text for add."},
			"board":       map[string]any{"type": "string", "description": "Artboard board ID for add/choose."},
			"element":     map[string]any{"type": "string", "description": "Whiteboard element ID for add."},
			"slide":       map[string]any{"type": "string", "description": "Slides slide ID for add."},
			"shot":        map[string]any{"type": "string", "description": "Storyboard shot ID for add."},
			"ask":         map[string]any{"type": "string", "description": "Document ask question ID for answer/note."},
			"choice":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Choice value(s) for answer."},
			"group":       map[string]any{"type": "string", "description": "Artboard choice/verify group ID for choose/pass/reject."},
			"round":       map[string]any{"type": "string", "description": "Artboard round ID for submit."},
			"claim":       map[string]any{"type": "string", "description": "Verify report claim ID for pass/reject."},
			"gap":         map[string]any{"type": "string", "description": "Verify report gap ID for waive."},
			"clear":       map[string]any{"type": "boolean", "description": "Clear choice or answer."},
			"withdraw":    map[string]any{"type": "boolean", "description": "Withdraw submission."},
			"extra_args":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
		}, "action", "artifact"),
		Category: tools.CategoryWrite,
		PathArgs: []string{"project_dir"},
		Load:     tools.LoadDeferred,
		Group:    Group,
		Classify: func(call tools.Call) (string, string) {
			var a struct {
				Action   string `json:"action"`
				Artifact string `json:"artifact"`
			}
			_ = call.Decode(&a)
			sum := "ArtideckComments " + a.Action
			if a.Artifact != "" {
				sum += ": " + a.Artifact
			}
			if a.Action == "list" || a.Action == "read" {
				return tools.CategoryRead, sum
			}
			return tools.CategoryWrite, sum
		},
		Execute: func(ctx context.Context, call tools.Call) (tools.Result, error) {
			return s.execComments(ctx, call)
		},
	}
}

func resolveProjectDir(call tools.Call, requested string) (string, error) {
	proj := strings.TrimSpace(requested)
	if proj == "" {
		proj = call.Workspace
	} else if !filepath.IsAbs(proj) && call.Workspace != "" {
		proj = filepath.Join(call.Workspace, proj)
	}
	if proj == "" {
		return "", fmt.Errorf("project_dir is required")
	}
	proj = filepath.Clean(proj)
	if call.Mode != agent.ModeHost {
		ok := false
		for _, r := range append([]string{call.Workspace}, call.Roots...) {
			if r != "" && within(proj, r) {
				ok = true
				break
			}
		}
		if !ok {
			return "", fmt.Errorf("%s is outside your workspace; switch to host mode to work outside the workspace", proj)
		}
	}
	return proj, nil
}

func within(p, dir string) bool {
	p, dir = filepath.Clean(p), filepath.Clean(dir)
	if rp, err := filepath.EvalSymlinks(p); err == nil {
		p = rp
	}
	if rd, err := filepath.EvalSymlinks(dir); err == nil {
		dir = rd
	}
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (s *Service) execArtideck(ctx context.Context, call tools.Call) (tools.Result, error) {
	if !s.isActive() {
		return tools.Errorf("Artideck is turned off (Settings › Plugins & skills › Apps › Artideck)"), nil
	}
	var a struct {
		Action     string   `json:"action"`
		Artifact   string   `json:"artifact"`
		ProjectDir string   `json:"project_dir"`
		Purpose    string   `json:"purpose"`
		Discipline string   `json:"discipline"`
		Title      string   `json:"title"`
		Detail     bool     `json:"detail"`
		Source     bool     `json:"source"`
		Mockup     bool     `json:"mockup"`
		Open       *bool    `json:"open"`
		Public     bool     `json:"public"`
		Private    bool     `json:"private"`
		Target     string   `json:"target"`
		Receipt    string   `json:"receipt"`
		ExtraArgs  []string `json:"extra_args"`
	}
	if err := call.Decode(&a); err != nil {
		return tools.Errorf("arguments: %v", err), nil
	}
	proj, err := resolveProjectDir(call, a.ProjectDir)
	if err != nil {
		return tools.Errorf("%v", err), nil
	}
	var cliArgs []string
	switch a.Action {
	case "start":
		cliArgs = append(cliArgs, "start", "--background", "--no-open", "--project-dir", proj)
		if a.Artifact != "" {
			cliArgs = append(cliArgs, "--artifact", a.Artifact)
		}
		if a.Purpose != "" {
			cliArgs = append(cliArgs, "--purpose", a.Purpose)
		}
		if a.Discipline != "" {
			cliArgs = append(cliArgs, "--discipline", a.Discipline)
		}
		if a.Mockup {
			cliArgs = append(cliArgs, "--mockup")
		}
	case "list":
		cliArgs = append(cliArgs, "get", "--project-dir", proj)
	case "get":
		cliArgs = append(cliArgs, "get")
		if a.Target != "" {
			cliArgs = append(cliArgs, a.Target)
		} else {
			cliArgs = append(cliArgs, "--project-dir", proj)
			if a.Artifact != "" {
				cliArgs = append(cliArgs, "--artifact", a.Artifact)
			}
		}
		if a.Detail {
			cliArgs = append(cliArgs, "--detail")
		}
		if a.Source {
			cliArgs = append(cliArgs, "--source")
		}
	case "check":
		cliArgs = append(cliArgs, "check", "--project-dir", proj)
		if a.Artifact != "" {
			cliArgs = append(cliArgs, "--artifact", a.Artifact)
		}
	case "changes":
		cliArgs = append(cliArgs, "changes")
		if a.Target == "ack" {
			cliArgs = append(cliArgs, "ack")
			if a.Receipt != "" {
				cliArgs = append(cliArgs, "--receipt", a.Receipt)
			}
		}
		cliArgs = append(cliArgs, "--project-dir", proj)
		if a.Artifact != "" {
			cliArgs = append(cliArgs, "--artifact", a.Artifact)
		}
	case "publish":
		cliArgs = append(cliArgs, "publish", "--project-dir", proj)
		if a.Artifact != "" {
			cliArgs = append(cliArgs, "--artifact", a.Artifact)
		}
		if a.Public {
			cliArgs = append(cliArgs, "--public")
		}
		if a.Private {
			cliArgs = append(cliArgs, "--private")
		}
	case "pull", "modules", "tags", "scene", "canvas", "report", "storyboard":
		cliArgs = append(cliArgs, a.Action)
		if a.Target != "" {
			cliArgs = append(cliArgs, a.Target)
		}
		cliArgs = append(cliArgs, "--project-dir", proj)
		if a.Artifact != "" {
			cliArgs = append(cliArgs, "--artifact", a.Artifact)
		}
	case "stop":
		cliArgs = append(cliArgs, "stop")
	default:
		return tools.Errorf("unknown action %q", a.Action), nil
	}
	cliArgs = append(cliArgs, a.ExtraArgs...)

	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	env, raw, runErr := s.runCLI(cctx, proj, cliArgs...)
	if runErr != nil {
		return tools.Result{Content: runErr.Error(), IsError: true}, nil
	}
	if env == nil {
		return tools.Result{Content: raw}, nil
	}

	var data map[string]any
	_ = json.Unmarshal(env.Data, &data)
	pretty := raw
	if b, err := json.MarshalIndent(env, "", " "); err == nil {
		pretty = string(b)
	}
	out := tools.Result{Content: pretty}

	// Track subscription, emit card, and open in Preview panel on start/check.
	if a.Artifact != "" && (a.Action == "start" || a.Action == "check") {
		card := s.buildCard(a.Action, a.Artifact, a.Title, proj, call.Agent, data)
		if card != nil {
			out.Data = card
			if call.Session != nil {
				s.trackSubscription(call.Session.ID(), call.Agent, proj, a.Artifact, card)
				_, _ = call.Session.Append(EventArtifact, call.Agent, card)
				shouldOpen := a.Action == "start" && (a.Open == nil || *a.Open)
				if shouldOpen && card.ViewURL != "" {
					title := card.Title
					if title == "" {
						title = a.Artifact
					}
					_, _ = call.Session.Append(EventPreviewOpened, call.Agent, map[string]any{
						"title":    title,
						"url":      card.ViewURL,
						"kind":     "url",
						"agent":    call.Agent,
						"source":   "artideck",
						"artifact": card.URL,
						"time":     time.Now().UTC(),
					})
				}
			}
		}
	}
	return out, nil
}

func (s *Service) buildCard(action, artifact, title, proj, agentID string, data map[string]any) *Card {
	artType, slug, _ := strings.Cut(artifact, "/")
	extURL := ""
	if data != nil {
		if u, _ := data["localUrl"].(string); u != "" {
			extURL = u
		} else if u, _ := data["url"].(string); u != "" {
			extURL = u
		}
	}
	path := "/" + strings.TrimLeft(artifact, "/")
	root := filepath.Base(proj)
	s.mu.Lock()
	p := s.proxy
	if sub := s.subs[subKey(proj, artifact)]; action == "check" && sub != nil {
		if sub.ViewPath != "" {
			path = sub.ViewPath
		}
		if title == "" {
			title = sub.Title
		}
		if sub.Root != "" {
			root = sub.Root
		}
	}
	s.mu.Unlock()
	if extURL == "" {
		if info, ok := readServerInfo(s.serverHome()); ok {
			extURL = info.externalBase() + path
		}
	}
	viewURL := extURL
	if p != nil && extURL != "" {
		viewURL = p.embedURL(extURL)
	}
	if title == "" {
		if data != nil {
			if t, _ := data["title"].(string); t != "" {
				title = t
			}
		}
		if title == "" {
			title = slug
		}
		if title == "" {
			title = artifact
		}
	}
	if w, _ := data["write"].(string); w != "" {
		// The CLI resolves symlinks, e.g. /tmp to /private/tmp on macOS.
		if real, err := filepath.EvalSymlinks(proj); err == nil {
			proj = real
		}
		if rel, err := filepath.Rel(proj, filepath.Dir(w)); err == nil && filepath.IsLocal(rel) {
			root = rel
		}
	}
	return &Card{
		URL:         "artideck://" + artifact,
		Title:       title,
		Type:        artType,
		Root:        root,
		ViewURL:     viewURL,
		ExternalURL: extURL,
		Action:      action,
		Agent:       agentID,
		Source:      "artideck",
	}
}

func (s *Service) execComments(ctx context.Context, call tools.Call) (tools.Result, error) {
	if !s.isActive() {
		return tools.Errorf("Artideck is turned off (Settings › Plugins & skills › Apps › Artideck)"), nil
	}
	var a struct {
		Action     string   `json:"action"`
		Artifact   string   `json:"artifact"`
		ProjectDir string   `json:"project_dir"`
		Sections   string   `json:"sections"`
		Section    string   `json:"section"`
		Detail     bool     `json:"detail"`
		All        bool     `json:"all"`
		Thread     string   `json:"thread"`
		Text       string   `json:"text"`
		Snapshot   string   `json:"snapshot"`
		Receipt    string   `json:"receipt"`
		Block      string   `json:"block"`
		Quote      string   `json:"quote"`
		Board      string   `json:"board"`
		Element    string   `json:"element"`
		Slide      string   `json:"slide"`
		Shot       string   `json:"shot"`
		Ask        string   `json:"ask"`
		Choice     []string `json:"choice"`
		Group      string   `json:"group"`
		Round      string   `json:"round"`
		Claim      string   `json:"claim"`
		Gap        string   `json:"gap"`
		Clear      bool     `json:"clear"`
		Withdraw   bool     `json:"withdraw"`
		ExtraArgs  []string `json:"extra_args"`
	}
	if err := call.Decode(&a); err != nil {
		return tools.Errorf("arguments: %v", err), nil
	}
	proj, err := resolveProjectDir(call, a.ProjectDir)
	if err != nil {
		return tools.Errorf("%v", err), nil
	}
	cliArgs := []string{"comment", a.Action, "--project-dir", proj, "--artifact", a.Artifact}
	if a.Sections != "" {
		cliArgs = append(cliArgs, "--sections", a.Sections)
	}
	if a.Section != "" {
		cliArgs = append(cliArgs, "--section", a.Section)
	}
	if a.Detail {
		cliArgs = append(cliArgs, "--detail")
	}
	if a.All {
		cliArgs = append(cliArgs, "--all")
	}
	if a.Thread != "" {
		cliArgs = append(cliArgs, "--thread", a.Thread)
	}
	if a.Text != "" {
		cliArgs = append(cliArgs, "--text", a.Text)
	}
	if a.Snapshot != "" {
		cliArgs = append(cliArgs, "--snapshot", a.Snapshot)
	}
	if a.Receipt != "" {
		cliArgs = append(cliArgs, "--receipt", a.Receipt)
	}
	if a.Block != "" {
		cliArgs = append(cliArgs, "--block", a.Block)
	}
	if a.Quote != "" {
		cliArgs = append(cliArgs, "--quote", a.Quote)
	}
	if a.Board != "" {
		cliArgs = append(cliArgs, "--board", a.Board)
	}
	if a.Element != "" {
		cliArgs = append(cliArgs, "--element", a.Element)
	}
	if a.Slide != "" {
		cliArgs = append(cliArgs, "--slide", a.Slide)
	}
	if a.Shot != "" {
		cliArgs = append(cliArgs, "--shot", a.Shot)
	}
	if a.Ask != "" {
		cliArgs = append(cliArgs, "--ask", a.Ask)
	}
	for _, ch := range a.Choice {
		if ch != "" {
			cliArgs = append(cliArgs, "--choice", ch)
		}
	}
	if a.Group != "" {
		cliArgs = append(cliArgs, "--group", a.Group)
	}
	if a.Round != "" {
		cliArgs = append(cliArgs, "--round", a.Round)
	}
	if a.Claim != "" {
		cliArgs = append(cliArgs, "--claim", a.Claim)
	}
	if a.Gap != "" {
		cliArgs = append(cliArgs, "--gap", a.Gap)
	}
	if a.Clear {
		cliArgs = append(cliArgs, "--clear")
	}
	if a.Withdraw {
		cliArgs = append(cliArgs, "--withdraw")
	}
	cliArgs = append(cliArgs, a.ExtraArgs...)

	if call.Session != nil && a.Artifact != "" {
		s.trackSubscription(call.Session.ID(), call.Agent, proj, a.Artifact, nil)
	}

	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	env, raw, runErr := s.runCLI(cctx, proj, cliArgs...)
	if runErr != nil {
		return tools.Result{Content: runErr.Error(), IsError: true}, nil
	}
	if env == nil {
		return tools.Result{Content: raw}, nil
	}
	if b, err := json.MarshalIndent(env, "", " "); err == nil {
		return tools.Result{Content: string(b)}, nil
	}
	return tools.Result{Content: raw}, nil
}
