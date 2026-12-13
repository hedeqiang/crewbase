// Package lark is @crewbase/lark: official Lark / Feishu CLI (github.com/larksuite/cli)
// integrated as a first-class Crewbase app plugin.
//
// Why host-managed rather than raw sandbox bash:
//   - Sandboxed agent shells cannot access ~/.lark-cli or the OS keychain.
//   - Crewbase installs & updates the single native Go binary (SHA-256 verified
//     against checksums.txt, zero Node.js dependency), injects Crewbase's proxy
//     settings, and exposes host-executed `lark_cli` + `lark_skill` deferred
//     tools with smart read/write/delete approval classification.
//   - Settings UI provides 1-click install, 1-click reuse of Crewbase's existing
//     Feishu/Lark IM Gateway App credentials (from Vault), 1-click browser app
//     creation (`config init --new`), and OAuth user login (`auth login --recommend`).
package lark

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/hedeqiang/crewbase/capabilities/credentials"
	"github.com/hedeqiang/crewbase/core/prompt"
	"github.com/hedeqiang/crewbase/core/tools"
	"github.com/hedeqiang/crewbase/features/imconfig"
	"github.com/hedeqiang/crewbase/internal/atomicfile"
	"github.com/hedeqiang/crewbase/kernel"
)

// ServiceKey is the kernel service key (*Service).
const ServiceKey = "lark"

// Repo is the upstream GitHub repository.
const Repo = "larksuite/cli"

// Config of @crewbase/lark.
type Config struct {
	Dir        string `json:"dir"`        // Crewbase data dir (binary/state in <dir>/apps/lark)
	GitHubAPI  string `json:"githubApi"`  // override GitHub API base (tests)
	ReleaseURL string `json:"releaseUrl"` // override GitHub release download base (tests)
	MirrorURL  string `json:"mirrorUrl"`  // override npmmirror binary base (tests)
	Binary     string `json:"binary"`     // explicit lark-cli binary path override (tests)
}

// state is persisted in <dir>/apps/lark/state.json.
type state struct {
	Enabled bool   `json:"enabled"`
	Version string `json:"version,omitempty"`
}

// AuthInfo summarizes the current lark-cli configuration and OAuth identity.
type AuthInfo struct {
	Configured  bool   `json:"configured"`
	Brand       string `json:"brand,omitempty"` // "feishu" | "lark"
	AppID       string `json:"appId,omitempty"`
	Identity    string `json:"identity,omitempty"` // "user" | "bot" | "none"
	LoggedIn    bool   `json:"loggedIn"`
	UserName    string `json:"userName,omitempty"`
	OpenID      string `json:"openId,omitempty"`
	ScopesCount int    `json:"scopesCount,omitempty"`
	Verified    *bool  `json:"verified,omitempty"`
	VerifyError string `json:"verifyError,omitempty"`
	Note        string `json:"note,omitempty"`
}

// IMGatewayOption describes a Feishu/Lark IM gateway already configured in
// Crewbase that can be reused for lark-cli in one click.
type IMGatewayOption struct {
	ID     string `json:"id"`
	AppID  string `json:"appId"`
	Region string `json:"region"` // "cn" | "intl"
	Brand  string `json:"brand"`  // "feishu" | "lark"
}

// PendingFlow tracks an active browser device-authorization flow (either
// `config init --new` or `auth login --recommend`).
type PendingFlow struct {
	Kind            string `json:"kind"` // "init" | "login"
	VerificationURL string `json:"verificationUrl,omitempty"`
	UserCode        string `json:"userCode,omitempty"`
	DeviceCode      string `json:"deviceCode,omitempty"`
	Message         string `json:"message,omitempty"`
	Error           string `json:"error,omitempty"`
	Done            bool   `json:"done,omitempty"`
	StartedAt       int64  `json:"startedAt,omitempty"`
}

// Status is returned by GET /api/lark for the Settings UI.
type Status struct {
	EventChecks *EventChecks      `json:"eventChecks,omitempty"` // only on explicit verification
	Enabled     bool              `json:"enabled"`
	Installed   bool              `json:"installed"`
	Managed     bool              `json:"managed"` // true if installed inside <dir>/apps/lark
	BinaryPath  string            `json:"binaryPath,omitempty"`
	Version     string            `json:"version,omitempty"`
	Latest      string            `json:"latest,omitempty"`
	Busy        string            `json:"busy,omitempty"`
	Error       string            `json:"error,omitempty"`
	Auth        AuthInfo          `json:"auth"`
	SkillsCount int               `json:"skillsCount"`
	Tools       []string          `json:"tools,omitempty"`
	IMGateways  []IMGatewayOption `json:"imGateways,omitempty"`
	PendingFlow *PendingFlow      `json:"pendingFlow,omitempty"`
}

// Service manages the lark-cli binary, configuration, OAuth login, tools,
// prompt fragment, and managed /lark skill.
type Service struct {
	c      *kernel.Context
	cfg    Config
	apps   string
	reg    *tools.Registry
	prompt *prompt.Assembler
	client *http.Client

	mu          sync.Mutex
	st          state
	latest      string
	busy        string
	lastErr     string
	cachedAuth  AuthInfo
	authAt      time.Time
	skillsCount int
	skillsAt    time.Time
	toolCtx     *kernel.Context
	flow        *PendingFlow
	flowCancel  context.CancelFunc
}

func newService(c *kernel.Context, cfg Config, reg *tools.Registry, pr *prompt.Assembler) (*Service, error) {
	if cfg.GitHubAPI == "" {
		cfg.GitHubAPI = "https://api.github.com"
	}
	if cfg.ReleaseURL == "" {
		cfg.ReleaseURL = "https://github.com/" + Repo + "/releases/download"
	}
	if cfg.MirrorURL == "" {
		cfg.MirrorURL = "https://registry.npmmirror.com/-/binary/lark-cli"
	}
	s := &Service{
		c:      c,
		cfg:    cfg,
		apps:   filepath.Join(cfg.Dir, "apps", "lark"),
		reg:    reg,
		prompt: pr,
		client: &http.Client{Timeout: 5 * time.Minute},
	}
	s.loadState()
	if s.st.Enabled && s.resolveBinary() != "" {
		s.mountTools()
		s.syncManagedSkill()
	}
	return s, nil
}

func (s *Service) statePath() string { return filepath.Join(s.apps, "state.json") }

func (s *Service) loadState() {
	b, err := os.ReadFile(s.statePath())
	if err != nil {
		return
	}
	_ = json.Unmarshal(b, &s.st)
}

func (s *Service) saveStateLocked() error {
	if err := os.MkdirAll(s.apps, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s.st, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.WriteFile(s.statePath(), b, 0o600)
}

// SetEnabled toggles agent access to Lark CLI tools and the /lark skill.
func (s *Service) SetEnabled(ctx context.Context, enabled bool) error {
	bin := s.resolveBinary()
	if enabled && bin == "" {
		return fmt.Errorf("lark-cli is not installed yet")
	}
	s.mu.Lock()
	s.st.Enabled = enabled
	s.lastErr = ""
	err := s.saveStateLocked()
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if enabled {
		s.mountTools()
		s.syncManagedSkill()
		_, _ = s.refreshAuth(ctx, false)
	} else {
		s.unmountTools()
		s.removeManagedSkill()
	}
	return nil
}

// Status returns the current runtime, binary, auth, and IM gateway reuse state.
func (s *Service) Status(ctx context.Context) Status {
	bin, managed := s.resolveBinaryWithKind()
	installed := bin != ""
	var ver string
	if installed {
		ver = s.detectVersion(ctx, bin)
	}

	s.mu.Lock()
	st := Status{
		Enabled:    s.st.Enabled && installed,
		Installed:  installed,
		Managed:    managed,
		BinaryPath: bin,
		Version:    ver,
		Latest:     s.latest,
		Busy:       s.busy,
		Error:      s.lastErr,
	}
	if s.flow != nil {
		cp := *s.flow
		st.PendingFlow = &cp
	}
	needAuth := installed && (s.authAt.IsZero() || time.Since(s.authAt) > 15*time.Second)
	needSkills := installed && (s.skillsAt.IsZero() || time.Since(s.skillsAt) > 5*time.Minute)
	cachedAuth := s.cachedAuth
	cachedSkills := s.skillsCount
	s.mu.Unlock()

	if needAuth {
		if a, err := s.refreshAuth(ctx, false); err == nil {
			cachedAuth = a
		}
	}
	if needSkills {
		if n, err := s.countSkills(ctx); err == nil {
			cachedSkills = n
		}
	}
	st.Auth = cachedAuth
	st.SkillsCount = cachedSkills
	if st.Enabled {
		st.Tools = []string{"lark_cli", "lark_skill"}
	}
	st.IMGateways = s.listReusableIMGateways()
	return st
}

func (s *Service) listReusableIMGateways() []IMGatewayOption {
	imSvc, ok := kernel.Lookup[*imconfig.Service](s.c, imconfig.ServiceKey)
	if !ok || imSvc == nil {
		return nil
	}
	var out []IMGatewayOption
	for _, gw := range imSvc.List() {
		if gw.Platform != "feishu" || strings.TrimSpace(gw.AppID) == "" || !gw.HasToken {
			continue
		}
		brand := "feishu"
		region := gw.Region
		if region == "intl" {
			brand = "lark"
		} else if region == "" {
			region = "cn"
		}
		out = append(out, IMGatewayOption{
			ID:     gw.ID,
			AppID:  gw.AppID,
			Region: region,
			Brand:  brand,
		})
	}
	return out
}

func (s *Service) creds() (*credentials.Service, bool) {
	return kernel.Lookup[*credentials.Service](s.c, credentials.ServiceKey)
}

func (s *Service) managedSkillDir() string {
	if s.cfg.Dir == "" {
		return ""
	}
	return filepath.Join(s.cfg.Dir, "skills", "lark")
}

func (s *Service) syncManagedSkill() {
	dir := s.managedSkillDir()
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	content := `---
name: lark
description: Operate Lark / Feishu workspace via official lark-cli (Calendar, Messenger/IM, Docs, Drive, Markdown, Base/Bitable, Sheets, Slides, Tasks, Wiki, Contact, Mail, Meetings/Minutes, Attendance, Approval, OKR).
---

# Lark / Feishu CLI

You have host-side access to the official ` + "`lark-cli`" + ` via the ` + "`lark_cli`" + ` and ` + "`lark_skill`" + ` tools (do not run ` + "`lark-cli`" + ` via sandboxed ` + "`bash`" + ` — credentials and OS keychain live on the host).

## Workflow
1. **Load domain guidance first**: Call ` + "`lark_skill`" + ` with no name to list all embedded official skills, or call ` + "`lark_skill(name=\"lark-<domain>\")`" + ` (e.g. ` + "`lark-shared`" + `, ` + "`lark-calendar`" + `, ` + "`lark-doc`" + `, ` + "`lark-im`" + `, ` + "`lark-base`" + `, ` + "`lark-sheets`" + `, ` + "`lark-drive`" + `, ` + "`lark-mail`" + `, ` + "`lark-task`" + `, ` + "`lark-wiki`" + `, ` + "`lark-meeting`" + `, ` + "`lark-approval`" + `, ` + "`lark-okr`" + `) before calling unfamiliar commands. You can also inspect exact arguments with ` + "`lark_cli(args=[\"<service>\", \"--help\"])`" + ` or ` + "`lark_cli(args=[\"schema\", \"<method>\"])`" + `.
2. **Check identity**: ` + "`--as user`" + ` acts as the signed-in user (personal calendar, drive, mail, docs); ` + "`--as bot`" + ` acts as the app bot. Verify with ` + "`lark_cli(args=[\"auth\", \"status\"])`" + ` when unsure.
3. **JSON contract**: Under ` + "`--format json`" + ` (enforced by default), check ` + "`ok == true`" + ` or exit code ` + "`0`" + ` — never ` + "`code == 0`" + `.
4. **Safety & high-risk confirmation**: Use ` + "`--dry-run`" + ` to preview risky writes when supported. If a command returns exit code ` + "`10`" + ` (` + "`confirmation_required`" + ` / ` + "`high-risk-write`" + `), stop, show the user the action, risk, and key parameters, and only retry with the confirmation flag after explicit user approval.
5. **File paths**: Pass paths relative to your workspace for ` + "`--file`" + `, ` + "`--output`" + `, ` + "`--output-dir`" + `, or pipe large JSON/Markdown via ` + "`stdin`" + `.
`
	_ = os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644)
}

func (s *Service) removeManagedSkill() {
	if dir := s.managedSkillDir(); dir != "" {
		_ = os.RemoveAll(dir)
	}
}

func (s *Service) shutdown() {
	s.mu.Lock()
	cancel := s.flowCancel
	s.flowCancel = nil
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.unmountTools()
}

// Plugin is @crewbase/lark.
var Plugin = kernel.Register(kernel.Spec{
	Name:        "@crewbase/lark",
	Inject:      []string{tools.ServiceKey},
	Optional:    []string{prompt.ServiceKey, credentials.ServiceKey, imconfig.ServiceKey},
	Description: "Official Lark / Feishu CLI (larksuite/cli): 200+ workspace commands and embedded skills, host-executed with Crewbase approvals.",
	Apply: func(c *kernel.Context) error {
		cfg, err := kernel.Decode[Config](c)
		if err != nil {
			return err
		}
		if cfg.Dir == "" {
			if cfg.Dir, err = os.MkdirTemp("", "crewbase-lark-"); err != nil {
				return err
			}
		}
		reg := kernel.Use[*tools.Registry](c, tools.ServiceKey)
		pr, _ := kernel.Lookup[*prompt.Assembler](c, prompt.ServiceKey)
		s, err := newService(c, cfg, reg, pr)
		if err != nil {
			return err
		}
		if pr != nil {
			pr.Register(c, &prompt.Fragment{
				Name:   "lark-cli",
				Order:  32,
				Render: s.promptFragment,
			})
		}
		c.Defer(s.shutdown)
		return c.Provide(ServiceKey, s)
	},
})
