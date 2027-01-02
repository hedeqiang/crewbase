// Package bundles declares the builtin bundles and profiles, and imports
// every builtin plugin so the kernel catalog is populated. Config strings may
// use ${root} (the data directory, default ~/.crewbase).
package bundles

import (
	"runtime"

	"github.com/hedeqiang/crewbase/kernel"

	_ "github.com/hedeqiang/crewbase/capabilities/approval"
	_ "github.com/hedeqiang/crewbase/capabilities/credentials"
	_ "github.com/hedeqiang/crewbase/capabilities/notify"
	_ "github.com/hedeqiang/crewbase/capabilities/subagent"
	_ "github.com/hedeqiang/crewbase/capabilities/ui"
	_ "github.com/hedeqiang/crewbase/core/agent"
	_ "github.com/hedeqiang/crewbase/core/agentloop"
	_ "github.com/hedeqiang/crewbase/core/llm"
	_ "github.com/hedeqiang/crewbase/core/prompt"
	_ "github.com/hedeqiang/crewbase/core/session"
	_ "github.com/hedeqiang/crewbase/core/tools"
	_ "github.com/hedeqiang/crewbase/features/achievements"
	_ "github.com/hedeqiang/crewbase/features/addonupdates"
	_ "github.com/hedeqiang/crewbase/features/agentdocs"
	_ "github.com/hedeqiang/crewbase/features/alerts"
	_ "github.com/hedeqiang/crewbase/features/api"
	_ "github.com/hedeqiang/crewbase/features/arena"
	_ "github.com/hedeqiang/crewbase/features/artideck"
	_ "github.com/hedeqiang/crewbase/features/attachments"
	_ "github.com/hedeqiang/crewbase/features/audit"
	_ "github.com/hedeqiang/crewbase/features/autodraft"
	_ "github.com/hedeqiang/crewbase/features/browsertools"
	_ "github.com/hedeqiang/crewbase/features/catalog"
	_ "github.com/hedeqiang/crewbase/features/channel"
	_ "github.com/hedeqiang/crewbase/features/compaction"
	_ "github.com/hedeqiang/crewbase/features/computertools"
	_ "github.com/hedeqiang/crewbase/features/console"
	_ "github.com/hedeqiang/crewbase/features/control"
	_ "github.com/hedeqiang/crewbase/features/datasources"
	_ "github.com/hedeqiang/crewbase/features/deepseek"
	_ "github.com/hedeqiang/crewbase/features/devices"
	_ "github.com/hedeqiang/crewbase/features/diagnostics"
	_ "github.com/hedeqiang/crewbase/features/followups"
	_ "github.com/hedeqiang/crewbase/features/gateway"
	_ "github.com/hedeqiang/crewbase/features/git"
	_ "github.com/hedeqiang/crewbase/features/goals"
	_ "github.com/hedeqiang/crewbase/features/heartbeat"
	_ "github.com/hedeqiang/crewbase/features/hooks"
	_ "github.com/hedeqiang/crewbase/features/im"
	_ "github.com/hedeqiang/crewbase/features/imconfig"
	_ "github.com/hedeqiang/crewbase/features/lark"
	_ "github.com/hedeqiang/crewbase/features/library"
	_ "github.com/hedeqiang/crewbase/features/linkpreview"
	_ "github.com/hedeqiang/crewbase/features/localagent"
	_ "github.com/hedeqiang/crewbase/features/mcp"
	_ "github.com/hedeqiang/crewbase/features/media"
	_ "github.com/hedeqiang/crewbase/features/members"
	_ "github.com/hedeqiang/crewbase/features/memory"
	_ "github.com/hedeqiang/crewbase/features/modelcatalog"
	_ "github.com/hedeqiang/crewbase/features/openartifact"
	_ "github.com/hedeqiang/crewbase/features/plugins"
	_ "github.com/hedeqiang/crewbase/features/preview"
	_ "github.com/hedeqiang/crewbase/features/primary"
	_ "github.com/hedeqiang/crewbase/features/providers"
	_ "github.com/hedeqiang/crewbase/features/proxy"
	_ "github.com/hedeqiang/crewbase/features/reactions"
	_ "github.com/hedeqiang/crewbase/features/redact"
	_ "github.com/hedeqiang/crewbase/features/relay"
	_ "github.com/hedeqiang/crewbase/features/roles"
	_ "github.com/hedeqiang/crewbase/features/router"
	_ "github.com/hedeqiang/crewbase/features/routines"
	_ "github.com/hedeqiang/crewbase/features/rules"
	_ "github.com/hedeqiang/crewbase/features/runmode"
	_ "github.com/hedeqiang/crewbase/features/schedule"
	_ "github.com/hedeqiang/crewbase/features/skills"
	_ "github.com/hedeqiang/crewbase/features/subagent"
	_ "github.com/hedeqiang/crewbase/features/suggest"
	_ "github.com/hedeqiang/crewbase/features/taskboard"
	_ "github.com/hedeqiang/crewbase/features/teams"
	_ "github.com/hedeqiang/crewbase/features/telemetry"
	_ "github.com/hedeqiang/crewbase/features/terminal"
	_ "github.com/hedeqiang/crewbase/features/toolsbasic"
	_ "github.com/hedeqiang/crewbase/features/topics"
	_ "github.com/hedeqiang/crewbase/features/usage"
	_ "github.com/hedeqiang/crewbase/features/vaultapi"
	_ "github.com/hedeqiang/crewbase/features/webhooks"
	_ "github.com/hedeqiang/crewbase/features/workflows"
	_ "github.com/hedeqiang/crewbase/providers/browser/chrome"
	_ "github.com/hedeqiang/crewbase/providers/computer/macos"
	_ "github.com/hedeqiang/crewbase/providers/fs/local"
	_ "github.com/hedeqiang/crewbase/providers/gitcli"
	_ "github.com/hedeqiang/crewbase/providers/im/discord"
	_ "github.com/hedeqiang/crewbase/providers/im/feishu"
	_ "github.com/hedeqiang/crewbase/providers/im/slack"
	_ "github.com/hedeqiang/crewbase/providers/im/telegram"
	_ "github.com/hedeqiang/crewbase/providers/llm/anthropic"
	_ "github.com/hedeqiang/crewbase/providers/llm/gemini"
	_ "github.com/hedeqiang/crewbase/providers/llm/local"
	_ "github.com/hedeqiang/crewbase/providers/llm/magpie"
	_ "github.com/hedeqiang/crewbase/providers/llm/mock"
	_ "github.com/hedeqiang/crewbase/providers/llm/openai"
	_ "github.com/hedeqiang/crewbase/providers/sandbox/bubblewrap"
	_ "github.com/hedeqiang/crewbase/providers/sandbox/docker"
	_ "github.com/hedeqiang/crewbase/providers/sandbox/none"
	_ "github.com/hedeqiang/crewbase/providers/sandbox/seatbelt"
	_ "github.com/hedeqiang/crewbase/providers/shell/local"
)

// Base is shared by every profile: model adapters, tools, persistence,
// approval, agents and the default loop.
var Base = kernel.Bundle{Name: "base", Entries: []kernel.Entry{
	{ID: "session", Name: "@crewbase/session", Config: map[string]any{"dir": "${root}/sessions"}},
	{ID: "prompt", Name: "@crewbase/prompt"},
	{ID: "tools", Name: "@crewbase/tools", Config: map[string]any{"requirePolicy": "rules"}},
	{ID: "approval", Name: "@crewbase/approval"},
	{ID: "rules", Name: "@crewbase/rules", Config: map[string]any{"dir": "${root}"}},
	{ID: "credentials", Name: "@crewbase/credentials", Config: map[string]any{"root": "${root}"}},
	// Settings › 网络代理: every outbound connection after this point follows it
	{ID: "proxy", Name: "@crewbase/proxy", Config: map[string]any{"dir": "${root}"}},
	// Exact known Vault secret scrubbing is always active across streams,
	// tool outputs, spilled files, and IM delivery; broad regex patterns are
	// off by default on model streams (to avoid mangling code examples) and
	// on by default on cloud tool outputs (skipped for pure local models).
	{ID: "redact", Name: "@crewbase/redact", Config: map[string]any{"redactStreamPatterns": false, "redactToolPatterns": true}},
	{ID: "llm", Name: "@crewbase/llm"},
	// Local models; API providers (llm-openai / llm-anthropic / llm-gemini)
	// are added by the user ("add provider"), which writes a patch entry.
	{ID: "llm-local", Name: "@crewbase/llm-local"},
	// magpie gateway, registered only while magpie runs (github.com/yetone/magpie).
	{ID: "llm-magpie", Name: "@crewbase/llm-magpie", Config: map[string]any{"stateDir": "${root}"}},
	// Model metadata (context window, prices) from OpenRouter + LiteLLM:
	// embedded snapshot, cached and refreshed daily under ${root}.
	{ID: "model-catalog", Name: "@crewbase/model-catalog", Config: map[string]any{"dir": "${root}"}},
	// API providers added from the UI (keys in the vault), hot-applied.
	{ID: "providers", Name: "@crewbase/providers", Config: map[string]any{"dir": "${root}"}},
	// Deterministic mock for demos and tests; enable with a patch:
	//   - id: llm-mock
	//     disabled: false
	{ID: "llm-mock", Name: "@crewbase/llm-mock", Config: map[string]any{"ids": []string{"mock"}}, Disabled: true},
	// Cheap chores go to DeepSeek Flash when it is reachable (directly or
	// through magpie); otherwise the agent's own model order applies.
	{ID: "router", Name: "@crewbase/router-default", Config: map[string]any{"routes": cheapRoutes(), "stateDir": "${root}"}},
	{ID: "agents", Name: "@crewbase/agents", Config: map[string]any{"root": "${root}"}}, // default models: the best of what is connected
	{ID: "local-agent", Name: "@crewbase/local-agent", Config: map[string]any{"dir": "${root}"}},
	// modelReview applies only to turns with an explicit delivery contract
	// (goal_complete, explicit acceptanceCriteria/deliverables, or BeforeReview scope).
	{ID: "agent-loop", Name: "@crewbase/agent-loop", Config: map[string]any{"modelReview": true}},
	{ID: "channel", Name: "@crewbase/channel-local"},
	{ID: "sandbox", Name: defaultSandbox(), Config: map[string]any{"root": "${root}"}},
	{ID: "shell", Name: "@crewbase/shell-local"},
	{ID: "fs", Name: "@crewbase/fs-local"},
	{ID: "tools-basic", Name: "@crewbase/tools-basic"},
	{ID: "hooks", Name: "@crewbase/hooks", Config: map[string]any{"dir": "${root}"}},
	{ID: "diagnostics", Name: "@crewbase/diagnostics"},
	{ID: "runmode", Name: "@crewbase/runmode"},
	{ID: "notify", Name: "@crewbase/notify"},
	{ID: "ui", Name: "@crewbase/ui"},
	{ID: "attachments", Name: "@crewbase/attachments"},
	// DeepSeek Search / Fetch / OCR for any model, once a DeepSeek key exists.
	{ID: "deepseek-tools", Name: "@crewbase/deepseek-tools"},
	// image_generate / image_edit / video_generate, once an image or video
	// model exists (OpenAI, Gemini, magpie).
	{ID: "media", Name: "@crewbase/media"},
	{ID: "schedule", Name: "@crewbase/schedule", Config: map[string]any{"dir": "${root}"}},
	{ID: "routines", Name: "@crewbase/routines", Config: map[string]any{"dir": "${root}"}},
	{ID: "heartbeat", Name: "@crewbase/heartbeat", Config: map[string]any{"dir": "${root}"}},
	{ID: "followups", Name: "@crewbase/followups"},
	{ID: "alerts", Name: "@crewbase/alerts"},
	{ID: "topics", Name: "@crewbase/topics"},
	{ID: "agent-brief", Name: "@crewbase/agent-brief"},
	{ID: "audit", Name: "@crewbase/audit", Config: map[string]any{"dir": "${root}"}},
	{ID: "usage", Name: "@crewbase/usage"},
	{ID: "goals", Name: "@crewbase/goals"},
	{ID: "taskboard", Name: "@crewbase/taskboard"},
	// OpenTelemetry export is off by default (no telemetry leaves the machine).
	{ID: "otel", Name: "@crewbase/otel", Config: map[string]any{"endpoint": "http://127.0.0.1:4318"}, Disabled: true},
	// IM gateways: outbound connections only (no public webhook). Enable
	// with a patch once channel and allowUsers are set; tokens live in the
	// vault under these refs.
	{ID: "im-slack", Name: "@crewbase/im-slack", Config: map[string]any{"stateDir": "${root}", "botTokenRef": "vault:crewbase/slack-bot", "appTokenRef": "vault:crewbase/slack-app"}, Disabled: true},
	{ID: "im-telegram", Name: "@crewbase/im-telegram", Config: map[string]any{"stateDir": "${root}", "botTokenRef": "vault:crewbase/telegram-bot"}, Disabled: true},
	{ID: "im-discord", Name: "@crewbase/im-discord", Config: map[string]any{"stateDir": "${root}", "botTokenRef": "vault:crewbase/discord-bot"}, Disabled: true},
	{ID: "im-feishu", Name: "@crewbase/im-feishu", Config: map[string]any{"stateDir": "${root}", "botTokenRef": "vault:crewbase/feishu-app"}, Disabled: true},
	{ID: "subagent", Name: "@crewbase/subagent", Config: map[string]any{"maxDepth": 2, "maxConcurrent": 3, "maxCoordinated": 8}},
	{ID: "subagent-runner", Name: "@crewbase/subagent-runner"},
	{ID: "subagent-local", Name: "@crewbase/subagent-local"},
	{ID: "subagent-fork", Name: "@crewbase/subagent-fork"},
	{ID: "delegate", Name: "@crewbase/delegate"},
	{ID: "workflows", Name: "@crewbase/workflows", Config: map[string]any{"dir": "${root}"}},
	{ID: "browser", Name: "@crewbase/browser-chrome"},
	{ID: "browser-tools", Name: "@crewbase/browser-tools", Config: map[string]any{"dir": "${root}"}},
	{ID: "mcp", Name: "@crewbase/mcp", Config: map[string]any{"dir": "${root}"}},
	// Open Agent Docs (docs/agentdocs.md): idle until a server is connected.
	{ID: "agentdocs", Name: "@crewbase/agentdocs", Config: map[string]any{"dir": "${root}"}},
	{ID: "skills", Name: "@crewbase/skills", Config: map[string]any{"dirs": []string{"${root}/skills"}}},
	{ID: "catalog", Name: "@crewbase/catalog"},
	{ID: "compaction", Name: "@crewbase/compaction-summary"},
	{ID: "memory", Name: "@crewbase/memory-markdown-sqlite", Config: map[string]any{"root": "${root}"}},
	// 文档库: uploads, generated media and saved documents per team (<root>/library).
	{ID: "library", Name: "@crewbase/library", Config: map[string]any{"root": "${root}"}},
	// Git for agents side by side: optional worktrees (<root>/worktrees),
	// freeze locks, local code review, merge previews, approved pushes.
	{ID: "vcs", Name: "@crewbase/vcs-gitcli"},
	{ID: "git", Name: "@crewbase/git", Config: map[string]any{"root": "${root}"}},
	// Webhooks in (verified, filtered, fanned out) and out (signed, retried).
	{ID: "webhooks", Name: "@crewbase/webhooks", Config: map[string]any{"dir": "${root}"}},
	// Open Artifact (docs/open-artifact.md): idle until installed and turned
	// on in Settings › Open Artifact.
	{ID: "open-artifact", Name: "@crewbase/open-artifact", Config: map[string]any{"dir": "${root}"}},
	// Artideck (docs/artideck.md): idle until installed and turned on in
	// Settings › Plugins & skills › Apps › Artideck. Coexists with Open Artifact.
	{ID: "artideck", Name: "@crewbase/artideck", Config: map[string]any{"dir": "${root}"}},
	// Lark / Feishu CLI (larksuite/cli): idle until installed and enabled in
	// Settings › Plugins & skills › Apps › Lark CLI.
	{ID: "lark", Name: "@crewbase/lark", Config: map[string]any{"dir": "${root}"}},
	// Nightly: agents curate an overgrown MEMORY.md (backed up first).
	{ID: "memory-tidy", Name: "@crewbase/memory-tidy"},
	{ID: "memory-working", Name: "@crewbase/memory-working"},
	{ID: "memory-agent", Name: "@crewbase/memory-agent"},
	{ID: "control", Name: "@crewbase/control"},
}}

// Desktop adds the local gateway, API and desktop approval cards.
var Desktop = kernel.Bundle{Name: "desktop", Entries: []kernel.Entry{
	{ID: "approval-desktop", Name: "@crewbase/approval-desktop"},
	{ID: "gateway", Name: "@crewbase/gateway", Config: map[string]any{"addr": "127.0.0.1:7788", "tokenFile": "${root}/token"}},
	{ID: "suggest", Name: "@crewbase/suggest"},
	{ID: "api", Name: "@crewbase/api"},
	{ID: "channel-api", Name: "@crewbase/channel-api"},
	{ID: "webhook", Name: "@crewbase/webhook"},
	{ID: "routines-api", Name: "@crewbase/routines-api"},
	{ID: "heartbeat-api", Name: "@crewbase/heartbeat-api"},
	{ID: "memory-agent-api", Name: "@crewbase/memory-agent-api"},
	{ID: "primary", Name: "@crewbase/primary"},
	{ID: "primary-api", Name: "@crewbase/primary-api"},
	{ID: "agentdocs-api", Name: "@crewbase/agentdocs-api"},
	// 插件与技能 › 更新: plugins, skills from GitHub, apps Crewbase runs.
	{ID: "addon-updates", Name: "@crewbase/addon-updates"},
	{ID: "followups-api", Name: "@crewbase/followups-api"},
	{ID: "reactions", Name: "@crewbase/reactions"},
	{ID: "memory-working-api", Name: "@crewbase/memory-working-api"},
	{ID: "workflows-api", Name: "@crewbase/workflows-api"},
	// 从对话生成例行流程: a routine / workflow drafted from a conversation.
	{ID: "automation-draft", Name: "@crewbase/automation-draft"},
	{ID: "mcp-api", Name: "@crewbase/mcp-api"},
	{ID: "catalog-api", Name: "@crewbase/catalog-api"},
	{ID: "skills-api", Name: "@crewbase/skills-api"},
	{ID: "vault-api", Name: "@crewbase/vault-api"},
	{ID: "proxy-api", Name: "@crewbase/proxy-api"},
	{ID: "browser-api", Name: "@crewbase/browser-api"},
	// Operating native apps (docs/computer-use.md): the permissions are
	// given to Crewbase.app, so only the desktop process has it. Provides
	// nothing off macOS.
	{ID: "computer", Name: "@crewbase/computer-macos"},
	// Operating native apps (docs/computer-use.md): the tools and their policy
	// wait for a computer provider (macOS only) and register nothing until
	// the switch in Settings › 电脑操作 is on; without a provider the API is
	// absent too and the page says it is unavailable.
	{ID: "computer-tools", Name: "@crewbase/computer-tools", Config: map[string]any{"dir": "${root}"}},
	{ID: "computer-api", Name: "@crewbase/computer-api"},
	{ID: "im-api", Name: "@crewbase/im-api"},
	{ID: "im-config", Name: "@crewbase/im-config", Config: map[string]any{"dir": "${root}"}},
	{ID: "audit-api", Name: "@crewbase/audit-api"},
	{ID: "goals-api", Name: "@crewbase/goals-api"},
	{ID: "plugin-manager", Name: "@crewbase/plugin-manager", Config: map[string]any{"dir": "${root}/plugins"}},
	{ID: "plugin-manager-api", Name: "@crewbase/plugin-manager-api"},
	{ID: "console", Name: "@crewbase/console", Config: map[string]any{"dir": "${root}"}},
	{ID: "providers-api", Name: "@crewbase/providers-api"},
	{ID: "local-agent-api", Name: "@crewbase/local-agent-api"},
	{ID: "model-catalog-api", Name: "@crewbase/model-catalog-api"},
	{ID: "usage-api", Name: "@crewbase/usage-api"},
	// 模型擂台: one task to several models side by side (<root>/arena.json).
	{ID: "arena", Name: "@crewbase/arena", Config: map[string]any{"dir": "${root}"}},
	// 记忆 page, 成就殿堂, and agent 档案 (track record and badges).
	{ID: "memory-panel-api", Name: "@crewbase/memory-panel-api"},
	{ID: "achievements", Name: "@crewbase/achievements", Config: map[string]any{"dir": "${root}"}},
	{ID: "datasources", Name: "@crewbase/datasources", Config: map[string]any{"dir": "${root}"}},
	{ID: "agent-profile", Name: "@crewbase/agent-profile"},
	{ID: "roles", Name: "@crewbase/roles"},
	{ID: "ui-api", Name: "@crewbase/ui-api"},
	{ID: "attachments-api", Name: "@crewbase/attachments-api"},
	{ID: "library-api", Name: "@crewbase/library-api"},
	{ID: "git-api", Name: "@crewbase/git-api"},
	{ID: "webhooks-api", Name: "@crewbase/webhooks-api"},
	{ID: "hooks-api", Name: "@crewbase/hooks-api"},
	{ID: "terminal", Name: "@crewbase/terminal"},
	{ID: "terminal-api", Name: "@crewbase/terminal-api"},
	{ID: "open-artifact-api", Name: "@crewbase/open-artifact-api"},
	{ID: "artideck-api", Name: "@crewbase/artideck-api"},
	{ID: "lark-api", Name: "@crewbase/lark-api"},
	// Link cards (docs/previews.md): GET /api/unfurl, public addresses only.
	{ID: "linkpreview", Name: "@crewbase/linkpreview"},
	// 预览: preview_open and the right panel's preview tab (docs/previews.md).
	{ID: "preview", Name: "@crewbase/preview"},
	{ID: "preview-api", Name: "@crewbase/preview-api"},
	{ID: "voice-api", Name: "@crewbase/voice-api"},
	{ID: "devices", Name: "@crewbase/devices", Config: map[string]any{"dir": "${root}"}},
	{ID: "members", Name: "@crewbase/members", Config: map[string]any{"dir": "${root}"}},
	{ID: "teams", Name: "@crewbase/teams", Config: map[string]any{"dir": "${root}"}},
	{ID: "taskboard-api", Name: "@crewbase/taskboard-api"},
	// Outbound relay link (zero inbound ports); set config.url to enable.
	{ID: "relay", Name: "@crewbase/relay", Config: map[string]any{"dir": "${root}"}, Disabled: true},
	{ID: "audit-ui", Name: "@crewbase/audit-ui"},
}}

// Server is headless: same API bound to localhost (remote access goes
// through outbound relays, never inbound ports).
var Server = kernel.Bundle{Name: "server", Entries: []kernel.Entry{
	{ID: "approval-desktop", Name: "@crewbase/approval-desktop"},
	{ID: "gateway", Name: "@crewbase/gateway", Config: map[string]any{"addr": "127.0.0.1:7788", "tokenFile": "${root}/token"}},
	{ID: "suggest", Name: "@crewbase/suggest"},
	{ID: "api", Name: "@crewbase/api"},
	{ID: "channel-api", Name: "@crewbase/channel-api"},
	{ID: "linkpreview", Name: "@crewbase/linkpreview"},
	{ID: "devices", Name: "@crewbase/devices", Config: map[string]any{"dir": "${root}"}},
	{ID: "members", Name: "@crewbase/members", Config: map[string]any{"dir": "${root}"}},
	{ID: "teams", Name: "@crewbase/teams", Config: map[string]any{"dir": "${root}"}},
	{ID: "taskboard-api", Name: "@crewbase/taskboard-api"},
	{ID: "heartbeat-api", Name: "@crewbase/heartbeat-api"},
	{ID: "memory-agent-api", Name: "@crewbase/memory-agent-api"},
	{ID: "primary", Name: "@crewbase/primary"},
	{ID: "primary-api", Name: "@crewbase/primary-api"},
	{ID: "proxy-api", Name: "@crewbase/proxy-api"},
	{ID: "relay", Name: "@crewbase/relay", Config: map[string]any{"dir": "${root}"}, Disabled: true},
}}

func cheapRoutes() []map[string]string {
	var out []map[string]string
	for _, task := range []string{"title", "summarize"} {
		for _, m := range []string{"deepseek/deepseek-flash", "magpie/deepseek/deepseek-flash"} {
			out = append(out, map[string]string{"task": task, "model": m})
		}
	}
	return out
}

// defaultSandbox picks the sandbox provider for this platform: Seatbelt on
// macOS, bubblewrap (Linux namespaces) on Linux, Docker elsewhere. Switch with a patch:
//   - id: sandbox
//     name: '@crewbase/sandbox-docker'
//     config: {root: '${root}'} # hides this data directory's vault and token
func defaultSandbox() string {
	switch runtime.GOOS {
	case "darwin":
		return "@crewbase/sandbox-seatbelt"
	case "linux":
		return "@crewbase/sandbox-namespace"
	}
	return "@crewbase/sandbox-docker"
}

// Init registers bundles and profiles. Call once at startup.
func Init() {
	kernel.RegisterBundle(Base)
	kernel.RegisterBundle(Desktop)
	kernel.RegisterBundle(Server)
	kernel.RegisterProfile(kernel.Profile{Name: "desktop", Bundles: []string{"base", "desktop"}})
	kernel.RegisterProfile(kernel.Profile{Name: "server", Bundles: []string{"base", "server"}})
	kernel.RegisterProfile(kernel.Profile{Name: "sdk", Bundles: []string{"base"}})
}
