# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

Crewbase is a local-first, model-agnostic workspace for a team of AI agents: a Go daemon (`crewd`) built as a small plugin host plus plugins, with an embedded React UI, a desktop shell and an iOS client (both MyGo), and a CLI (`crew`). Pre-1.0.

## Commands

Requires the Go version in `go.mod`, Node 22 and pnpm 10.

**Set `GOWORK=off` when running `go` directly.** The Makefile does this; without it, a `go.work` in a parent directory makes every package fail with `[setup failed]`.

```sh
make build          # web UI, then bin/crewd and bin/crew
make check          # gofmt check + go vet + go test -race ./...
make check-web      # CSS tokens + i18n checks, plus typecheck/lint/test when node_modules exists
make check-all      # make check + make check-web
make fmt            # gofmt all Go files
make desktop        # app/installer in apps/desktop/build (PLATFORM=... to cross-build)

GOWORK=off go test -race -count=1 ./features/schedule                    # one package
GOWORK=off go test -count=1 ./features/schedule -run '^TestDST' -v       # one test

# Run without touching ~/.crewbase or the default port
./bin/crewd -root /tmp/crew-dev -addr 127.0.0.1:7799
# Print the resolved plugin tree and exit (may contain private config on a real root)
GOWORK=off go run ./apps/crewd -root "$(mktemp -d)" -profile desktop -dump-config
GOWORK=off go run ./apps/desktop    # desktop shell in dev mode
```

Web UI, from `apps/web`:

```sh
pnpm dev            # hot reload; proxies /api to 127.0.0.1:7788, or $CREWD_ADDR (a full URL)
pnpm build          # CSS, i18n, tsc, eslint and vite in parallel, plus bundle and CSS-split checks
pnpm test           # node --test over scripts/*.test.ts
node --test --experimental-strip-types scripts/duration.test.ts    # one test file
```

- The UI is embedded into `crewd` from `apps/web/dist`: rebuild the web UI and then `crewd` to see UI changes in the binary.
- CI runs gofmt, vet and race tests on Linux and macOS, `GOOS=windows go build ./...`, and the web build and tests. Platform-specific code needs Windows stubs.
- `test/live` is behind `-tags live`. It calls real models and some tests reach real external services (IM, DeepSeek), so don't run it wholesale. `make test-magpie`, `make test-assistant` and `make measure-assistant` run explicit subsets and consume real tokens.

## Architecture

The design docs in `docs/` are in Chinese. Start with `docs/project-guide.md` (which files to read for a given symptom), then `04-architecture.md`, `05-plugin-system.md` and `06-security-model.md`. `docs/glossary.md` fixes the terminology. When a doc and the code disagree, the code is authoritative.

### Everything is a plugin

`kernel/` is the only non-replaceable part: a service registry, typed events, reversible effects and dependency resolution. Even the agent loop is a plugin.

- A plugin is a package-level `kernel.Register(kernel.Spec{Name, Inject, Optional, Apply})`. `Apply` runs once all `Inject` service keys exist; until then the plugin is `PENDING`, which is not an error. If a dependency disappears, the plugin is unloaded and later re-applied.
- Get services by key: `kernel.Use[T](ctx, pkg.ServiceKey)`, or `kernel.Lookup` for `Optional` ones. Publish with `ctx.Provide`; there is one provider per key.
- Everything registered must be undone on unload, in reverse order. Pass the plugin's `ctx` to registration calls, use `ctx.Defer`/`ctx.Effect` for other resources, and `ctx.Go`/`ctx.GoLoop` instead of a bare `go`.
- Events have a fixed dispatch mode, declared with `kernel.NewEmit`, `NewWaterfall`, `NewParallel`, `NewSerial` or `NewBail`. A Waterfall listener that doesn't call `next()` short-circuits everything downstream; only policy that owns the decision should do that.
- Scope is flat: global, or one agent. Agent-scoped registrations shadow global ones by name and are not inherited by sub-agents.

**Adding a built-in plugin takes two edits in `bundles/bundles.go`**: a blank import, which registers it, and an entry in the `Base`, `Desktop` or `Server` bundle, which loads it. Profiles are `desktop` (base + desktop), `server` (base + server) and `sdk` (base only). `sdk` has no gateway, so features usually split the service plugin (`Base`) from a separate `*-api` plugin that injects the gateway. `Server` lists its own API plugins and has fewer than `Desktop`. `apps/launch` resolves bundles, then patch files, then flags; `${root}` in config is the data directory.

### Layers

- `core/`: session log, agents and input queues, agent loop (`core/agentloop/loop.go` plus staged turn files `turn_prepare.go`, `turn_step.go`, `turn_tools.go`, `turn_finish.go`), tool registry, prompt assembly, LLM vocabulary and adapter contract.
- `capabilities/`: interfaces with swappable implementations (sandbox, approval, credentials, browser, fs, shell, ...). `providers/` holds the implementations, including the model adapters.
- `features/`: product features (channels, workflows, memory, MCP, IM — split into `im.go`, `types.go`, `bindings.go`, `routing.go`, `approval.go`, `format.go`, git, ...).
- `bridge/`: third-party plugins, run out of process (JSON-RPC over stdio) or in WASM. SDKs are in `sdk/`, examples in `examples/plugins/`.

### The session log is the source of truth

Each session is an append-only `sessions/<id>/session.v1.jsonl`. Model history, the UI, audit, forks and crash recovery are all projections of it, and written files are never rewritten. Anything the model sees must be reconstructable from the log, so add context through session events or an agent inject, never by silently altering the outgoing request. New event types are namespaced (`feature/thing`).

To trace a stuck or repeated task, follow the input ID through `input/queued` → `input/claimed` → `turn/start` → `turn/end`, and pair `tool/call` with `tool/result` by call ID.

### Tool pipeline

Every tool call goes through `core/tools` `Registry.Run`: log `tool/call` → `tools/pre-execute` (rules, run mode, hooks) → `tools/guard` (can only deny) → approval if the verdict is Ask, then the guard again → `tools/execute` → `tools/post-execute` (redaction) → `tools/result`.

- Give each tool a `Category` (or a `Classify` function), since rules and approvals key off it. An empty category becomes `none`, which skips the policy-engine requirement.
- List file-system arguments in `PathArgs` so guards can confine them.
- `OfferTo` and `Relevant` only shape what the model is shown; they are not permission checks, so check access again in `Execute`.
- Approvals and sandboxes fail closed: no responder or an unavailable backend means denied, never a silent downgrade. Full-access (`host`) mode deliberately skips per-call approvals.

### Gateway and access control

HTTP routes are `gateway.Route`s registered with `Gateway.Handle`; live updates go out over SSE through `Gateway.Hub().Publish`. Access is easy to get wrong here:

- `Route.Devices` defaults to desktop-only. List device tiers to open a route to paired phones. `Public` routes must authenticate in `Validate`.
- Team permissions are enforced centrally in `features/teams/access.go` by route prefix, and **unmatched routes are allowed through**. A new route exposing team, agent or session data needs a case there or its own check via the `access` service (`teams.Visible`), and list endpoints must filter their results.
- SSE events are filtered by top-level payload keys (`team`, `agent`, `session`, `channel`, `root`). An event with none of them reaches every subscriber, so include the scope keys on anything private.

Credentials are stored as references (`vault:crewbase/<name>`, `env:VAR`) and resolved at use through the `credentials` service.

### Web UI (`apps/web/src`)

- `store.ts` is the barrel for global state (`useSyncExternalStore`), backed by domain submodules in `src/store/` (`types.ts`, `core.ts`, `actions.ts`, `sync.ts`, `sse.ts`, `persist.ts`) and refreshed from REST and SSE. `projection.ts` folds session events into conversation items; a new event type shown in chat is handled there. `api.ts` re-exports the modules in `api/`, whose types mirror the Go structs by hand.
- All user-visible text goes through `t()`. Add `[key, Chinese, English]` rows in `src/i18n/<feature>.ts`, and register new files in `src/i18n.catalog.ts`.
- CSS lives in `src/styles`. `index.css` holds the boot styles; feature sheets are imported by their lazy component. The build fails on undefined tokens, hard-coded colours outside token definitions, raw px font sizes (use `--fs-*`), `prefers-color-scheme` (use `:root[data-theme="dark"]`), unused classes, classes styled only in a sheet the component's chunk doesn't load, and boot JS/CSS over the gzip budget.
- Icons come from `lucide-react`, never emoji. Check light and dark themes and a phone-width window (about 390px).
- Unit tests live in `scripts/*.test.ts`, not next to the source, so keep testable logic in plain `.ts` modules such as `src/lib/`.

## Testing Go code

Tests build a real host: `kernel.NewHost(nil)`, load the plugins needed, and assert they are `ACTIVE` (see `newEnv` in `core/agentloop/loop_test.go`). Use `providers/llm/mock` as the model: a message `/tool <name> <json-args>` makes it call that tool, and `SetExhausted(true)` triggers quota failover.

## Conventions

- Prefer a plugin over a kernel change, and a service's official SDK over a hand-written client. Pin exact versions for new `apps/web` dependencies.
- Commits follow `type(scope): summary`, e.g. `fix(web): ...`.
- `CHANGELOG.md` is written by the maintainers at release time and shown to users in the update window. Describe user-visible changes in the pull request instead.
- Releases (`docs/release.md`) run from a `v*` tag. The version must match in `apps/desktop/mygo.json`, `apps/web/package.json` and a `## <version>` changelog section; release commits also bump `apps/mobile/mygo.json` and `mobileDevVersion` in `apps/mobile/main.go`.
