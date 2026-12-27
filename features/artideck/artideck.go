// Package artideck is @crewbase/artideck: Artideck
// (github.com/Innei/artideck) inside Crewbase. Agents create interactive
// artboards, design docs, whiteboards, HTML benches, slides, data reports,
// video storyboards and verify reports in .artideck/artifacts/ inside their
// workspace; the human partner reviews, picks options, comments and passes
// or rejects right inside Crewbase's Preview panel, and feedback flows back
// to the conversation that created the artifact.
//
// Designed to coexist cleanly with @crewbase/open-artifact:
//   - Separate runtime folder (<root>/apps/artideck) and npm package ("artideck").
//   - Separate tool family ("artideck": Artideck, ArtideckComments).
//   - Optional Full Workflow mode (on by default): Brainstorm → Artifacts →
//     Spec → TDD → Verify, with managed Crewbase skills and a session-start
//     routing prompt fragment.
//   - Built-in loopback reverse proxy rewriting CSP frame-ancestors so
//     Artideck's Library and artifacts render natively inside Crewbase iframes.
package artideck

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/features/internal/npmruntime"

	"github.com/hedeqiang/crewbase/core/agent"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// Package is the npm package of the Artideck runtime.
const Package = "artideck"

// MinNode is the oldest Node.js version Artideck supports.
var MinNode = [3]int{20, 12, 0}

// ServiceKey is the kernel service key (*Service).
const ServiceKey = "artideck"

// EventPreviewOpened is features/preview's event (opens in the right Preview panel).
const EventPreviewOpened = "preview/opened"

// EventArtifact is the conversation card event for an Artideck artifact.
const EventArtifact = "artideck/artifact"

// Config of @crewbase/artideck.
type Config struct {
	Dir        string `json:"dir"`        // Crewbase data dir (runtime in <dir>/apps/artideck)
	Registry   string `json:"registry"`   // npm registry (default https://registry.npmjs.org)
	Home       string `json:"home"`       // RYUGI_SERVER_HOME ("" = Artideck's default ~/.artideck/server)
	Node       string `json:"node"`       // node binary ("" = discover on PATH / common locations)
	Ports      string `json:"ports"`      // optional RYUGI_ARTIFACTS_PORTS override (tests)
	BoardPorts string `json:"boardPorts"` // optional RYUGI_ARTIFACTS_BOARD_PORTS override (tests)
}

// state is persisted in <dir>/apps/artideck/state.json.
type state struct {
	Enabled  bool   `json:"enabled"`
	Workflow *bool  `json:"workflow,omitempty"` // nil = default true (full workflow enabled)
	Version  string `json:"version,omitempty"`
}

func (st state) workflowEnabled() bool {
	if st.Workflow == nil {
		return true
	}
	return *st.Workflow
}

// Status is returned by GET /api/artideck for the Settings UI.
type Status struct {
	Enabled       bool                `json:"enabled"`
	Workflow      bool                `json:"workflow"`
	Installed     []string            `json:"installed"`
	Version       string              `json:"version,omitempty"`
	Latest        string              `json:"latest,omitempty"`
	Node          npmruntime.NodeInfo `json:"node"`
	Running       bool                `json:"running"`
	ServerVersion string              `json:"serverVersion,omitempty"`
	Error         string              `json:"error,omitempty"`
	Home          string              `json:"home"`
	HomeURL       string              `json:"homeUrl,omitempty"`     // iframe-embeddable loopback proxy URL
	ExternalURL   string              `json:"externalUrl,omitempty"` // direct Artideck URL for external browser
	Tools         []string            `json:"tools,omitempty"`
	Sessions      int                 `json:"sessions"`
	Artifacts     int                 `json:"artifacts"`
	Busy          string              `json:"busy,omitempty"`
}

// Service manages the Artideck runtime, local server, iframe proxy, tools,
// full workflow skills, and comment watcher.
type Service struct {
	c       *kernel.Context
	cfg     Config
	runtime *npmruntime.Runtime
	agents  *agent.Registry
	reg     *tools.Registry
	prompt  *prompt.Assembler

	mu        sync.Mutex
	st        state
	status    Status
	proxy     *embedProxy
	toolCtx   *kernel.Context
	subs      map[string]*subscription // key = projectDir + "\x00" + artifact
	kick      chan struct{}
	startGate chan struct{} // serialize hub startup and artifact opens
}

func newService(c *kernel.Context, cfg Config, agents *agent.Registry, reg *tools.Registry, pr *prompt.Assembler) (*Service, error) {
	s := &Service{
		c: c, cfg: cfg, agents: agents, reg: reg, kick: make(chan struct{}, 1), startGate: make(chan struct{}, 1),
		runtime: &npmruntime.Runtime{
			Package: Package, MinNode: MinNode, Registry: cfg.Registry, NodePath: cfg.Node,
			Dir: filepath.Join(cfg.Dir, "apps", "artideck"), Entry: "bin/ryugi.cjs",
			Bins: []string{"adeck", "artideck", "ryugi"},
		},
		prompt: pr, subs: map[string]*subscription{},
	}
	if err := os.MkdirAll(s.runtime.Dir, 0o755); err != nil {
		return nil, err
	}
	if b, err := os.ReadFile(filepath.Join(s.runtime.Dir, "state.json")); err == nil {
		_ = json.Unmarshal(b, &s.st)
	}
	s.loadSubscriptions()
	return s, nil
}

func (s *Service) saveLocked() error {
	b, _ := json.MarshalIndent(s.st, "", "  ")
	return atomicfile.WriteFile(filepath.Join(s.runtime.Dir, "state.json"), b, 0o600)
}

func (s *Service) wake() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}

// serverHome is Artideck's RYUGI_SERVER_HOME (default ~/.artideck/server,
// falling back to ~/.ryugi/server if legacy exists and .artideck does not).
func (s *Service) serverHome() string {
	if s.cfg.Home != "" {
		return s.cfg.Home
	}
	if h := os.Getenv("RYUGI_SERVER_HOME"); h != "" {
		return h
	}
	d, _ := os.UserHomeDir()
	newDir := filepath.Join(d, ".artideck", "server")
	if _, err := os.Stat(newDir); err == nil {
		return newDir
	}
	legacy := filepath.Join(d, ".ryugi", "server")
	if _, err := os.Stat(legacy); err == nil {
		return legacy
	}
	return newDir
}

func (s *Service) runtimeScript() string {
	s.mu.Lock()
	version := s.st.Version
	s.mu.Unlock()
	return s.runtime.Resolve(version).Script
}

// Status returns the current Artideck state for Settings and discovery UI.
func (s *Service) Status(ctx context.Context) Status {
	info, running := readServerInfo(s.serverHome())
	s.mu.Lock()
	st := s.status
	st.Enabled = s.st.Enabled
	st.Workflow = s.st.workflowEnabled()
	st.Version = s.st.Version
	st.Artifacts = len(s.subs)
	sessSet := map[string]struct{}{}
	for _, sub := range s.subs {
		if sub.Session != "" {
			sessSet[sub.Session] = struct{}{}
		}
	}
	st.Sessions = len(sessSet)
	p := s.proxy
	s.mu.Unlock()

	st.Installed = s.runtime.Installed()
	st.Node = s.runtime.Node(ctx)
	st.Home = s.serverHome()
	st.Running = running
	if running {
		st.ServerVersion = info.Version
		st.Error = ""
		st.ExternalURL = info.externalBase() + "/"
		if p != nil {
			st.HomeURL = p.embedURL("/")
		} else {
			st.HomeURL = st.ExternalURL
		}
	}
	return st
}

// Latest queries npm for the newest published artideck release.
func (s *Service) Latest(ctx context.Context) (string, error) {
	version, err := s.runtime.Latest(ctx)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	s.status.Latest = version
	s.mu.Unlock()
	return version, nil
}

// Install downloads version ("" = latest), verifies sha512, enables Artideck,
// syncs skills, and starts the local Artideck server.
func (s *Service) Install(ctx context.Context, version string) (Status, error) {
	s.mu.Lock()
	if s.status.Busy != "" {
		s.mu.Unlock()
		return s.Status(ctx), errors.New("an install is already running")
	}
	s.status.Busy = "installing"
	s.mu.Unlock()

	selected, err := s.runtime.Install(ctx, version)
	s.mu.Lock()
	if err == nil {
		prev := s.st
		s.st.Version, s.st.Enabled = selected, true
		if err = s.saveLocked(); err != nil {
			s.st = prev
		} else {
			s.status.Latest, s.status.Error = "", ""
		}
	}
	s.mu.Unlock()
	if err == nil {
		s.runtime.Prune(selected)
		s.syncActiveState()
	}
	s.mu.Lock()
	s.status.Busy = ""
	s.mu.Unlock()
	return s.Status(ctx), err
}

// SetEnabled turns the Artideck integration on or off.
func (s *Service) SetEnabled(ctx context.Context, on bool) error {
	s.mu.Lock()
	if on && s.st.Version == "" {
		if vs := s.runtime.Installed(); len(vs) > 0 {
			s.st.Version = vs[0]
		}
	}
	if on && s.st.Version == "" {
		s.mu.Unlock()
		return errors.New("install the Artideck runtime first")
	}
	s.st.Enabled = on
	if !on {
		s.status.Error = ""
	}
	err := s.saveLocked()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	s.syncActiveState()
	return nil
}

// SetWorkflow enables or disables Artideck's Full Workflow skills and
// session-start routing prompt (Brainstorm → Artifacts → Spec → TDD → Verify).
func (s *Service) SetWorkflow(on bool) error {
	s.mu.Lock()
	v := on
	s.st.Workflow = &v
	err := s.saveLocked()
	enabled := s.st.Enabled && s.st.Version != ""
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if enabled {
		s.syncSkills(true, on)
	}
	return nil
}

// StartServer ensures the local Artideck server is running using a default
// project directory (the Artideck home or Crewbase dir) so the Library UI is
// immediately ready in Settings › Artideck.
func (s *Service) StartServer(ctx context.Context) error {
	if s.runtimeScript() == "" {
		return errors.New("Artideck runtime is not installed")
	}
	if _, ok := readServerInfo(s.serverHome()); ok {
		s.mu.Lock()
		s.status.Error = ""
		s.mu.Unlock()
		return nil
	}
	proj := filepath.Join(s.runtime.Dir, "default-project")
	_ = os.MkdirAll(proj, 0o755)
	cctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	_, _, err := s.runCLI(cctx, proj, "start", "--background", "--no-open", "--project-dir", proj)
	s.mu.Lock()
	if err != nil {
		s.status.Error = err.Error()
	} else {
		s.status.Error = ""
	}
	s.mu.Unlock()
	return err
}

func (s *Service) ensureProxy() error {
	s.mu.Lock()
	if s.proxy != nil {
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()
	p, err := startEmbedProxy(func() (serverInfo, bool) {
		return readServerInfo(s.serverHome())
	})
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.proxy != nil {
		s.mu.Unlock()
		p.close()
		return nil
	}
	s.proxy = p
	s.mu.Unlock()
	return nil
}

func (s *Service) closeProxy() {
	s.mu.Lock()
	p := s.proxy
	s.proxy = nil
	s.mu.Unlock()
	if p != nil {
		p.close()
	}
}

func (s *Service) syncActiveState() {
	s.mu.Lock()
	on := s.st.Enabled && s.st.Version != ""
	wf := s.st.workflowEnabled()
	s.mu.Unlock()
	if on && s.runtimeScript() != "" {
		_ = s.ensureProxy()
		s.registerTools()
		s.syncSkills(true, wf)
		// The install/enable request ends immediately. Only the plugin loop
		// owns background startup, so closing the dialog cannot cancel it.
		s.wake()
	} else {
		s.dropTools()
		s.syncSkills(false, false)
		s.closeProxy()
	}
}

func (s *Service) loop(ctx context.Context) {
	defer func() {
		s.dropTools()
		s.closeProxy()
	}()
	// Initialize immediately if already installed & enabled from a previous run.
	s.syncActiveState()

	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.kick:
			if s.isActive() {
				if err := s.StartServer(ctx); err != nil && ctx.Err() == nil {
					s.c.Log().Warn("artideck: start server failed", "err", err)
				}
			}
		case <-ticker.C:
			s.mu.Lock()
			on := s.st.Enabled && s.st.Version != ""
			hasSubs := len(s.subs) > 0
			s.mu.Unlock()
			if !on || !hasSubs {
				continue
			}
			if _, ok := readServerInfo(s.serverHome()); !ok {
				continue
			}
			s.pollComments(ctx)
		}
	}
}

func (s *Service) isActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Enabled && s.st.Version != "" && s.toolCtx != nil
}

func (s *Service) isWorkflowActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.st.Enabled && s.st.Version != "" && s.st.workflowEnabled()
}

// Plugin is @crewbase/artideck.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/artideck",
	Inject:      []string{agent.ServiceKey, tools.ServiceKey},
	Optional:    []string{prompt.ServiceKey},
	Description: "Artideck: interactive artboards, design docs, whiteboards, HTML benches, slides, reports, storyboards and verify reports with full workflow and live feedback.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		if cfg.Dir == "" {
			if cfg.Dir, err = os.MkdirTemp("", "crewbase-artideck-"); err != nil {
				return err
			}
		}
		pr, _ := kernel.Lookup[*prompt.Assembler](c, prompt.ServiceKey)
		s, err := newService(c, cfg, kernel.Use[*agent.Registry](c, agent.ServiceKey), kernel.Use[*tools.Registry](c, tools.ServiceKey), pr)
		if err != nil {
			return err
		}
		if err := c.Provide(ServiceKey, s); err != nil {
			return err
		}
		if pr != nil {
			pr.Register(c, &prompt.Fragment{
				Name:  "artideck-workflow",
				Order: 45,
				Render: func(agentID string) string {
					return s.renderPromptFragment(agentID)
				},
			})
		}
		c.GoLoop("artideck", kernel.Supervised(s.loop))
		return nil
	},
})
