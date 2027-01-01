# Build this module independently of unrelated parent workspaces.
export GOWORK ?= off

.PHONY: build test vet vet-native fmt fmt-check check check-web check-all web desktop ios-sim ios-dev ios-ipa bin/crewd bin/crew

apps/web/node_modules/.modules.yaml: apps/web/package.json apps/web/pnpm-lock.yaml apps/web/.pnpmfile.cjs apps/web/.npmrc
	cd apps/web && pnpm install --frozen-lockfile
	@touch $@

bin/crewd: web
	go build -o bin/crewd ./apps/crewd

bin/crew:
	go build -o bin/crew ./apps/cli

build:
	@go build -o bin/crew ./apps/cli & pid=$$!; \
	$(MAKE) web && go build -o bin/crewd ./apps/crewd; rc=$$?; \
	wait $$pid || rc=$$?; exit $$rc

test:
	go test -race ./...

vet: vet-native
	go vet ./...

vet-native:
	go tool mygo vet apps/desktop
	go tool mygo vet apps/mobile

GOFILES = $(wildcard $(shell git ls-files --cached --others --exclude-standard -- '*.go'))

fmt:
	gofmt -w $(GOFILES)

fmt-check:
	@out=$$(gofmt -l $(GOFILES)) || exit 1; if [ -n "$$out" ]; then echo "needs gofmt:"; echo "$$out"; exit 1; fi

check: fmt-check vet test

# Read-only web checks aligned with CI: always runs pure-Node CSS token and
# i18n checks, plus typecheck/lint/unit tests when node_modules is installed.
check-web:
	cd apps/web && node scripts/check-css-tokens.mjs && node --experimental-strip-types scripts/check-i18n.mjs
	@if [ -d apps/web/node_modules ]; then \
		cd apps/web && pnpm typecheck && pnpm lint && pnpm test; \
	else \
		echo "apps/web/node_modules not installed; skipping typecheck, lint, and web tests"; \
	fi

check-all: check check-web

web: apps/web/node_modules/.modules.yaml
	cd apps/web && pnpm build

# Crewbase.app + .dmg (macOS), installer (Windows) or packages (Linux) in
# apps/desktop/build/<os>-<arch>/, with the web UI embedded. MyGo needs no
# cgo; pass PLATFORM=darwin/universal,windows/amd64,linux/amd64 to cross-build.
desktop: web
	CGO_ENABLED=0 go tool mygo build $(if $(PLATFORM),-platform $(PLATFORM)) apps/desktop

# Native iOS client (apps/mobile) built with MyGo:
#   make ios-sim  — builds apps/mobile/build/ios-simulator/Crewbase.app (no Apple ID needed)
#   make ios-dev  — builds and boots on a connected iOS Simulator or iPhone
#   make ios-ipa  — builds a device .app / .ipa (requires Xcode signing identity or SideStore)
ios-sim: web
	go tool mygo build -platform ios/simulator apps/mobile

ios-dev: web
	go tool mygo dev -platform ios apps/mobile

ios-ipa: web
	go tool mygo build -platform ios apps/mobile

# Real calls through the local magpie gateway. Keep this list explicit:
# other live tests can interact with external systems.
.PHONY: test-magpie
test-magpie:
	CREWBASE_TEST_MAGPIE=1 go test -count=1 -timeout=12m -tags live ./test/live -run '^Test(ChatAcrossVendors|LiveHandoff|LiveAcceptance|MagpieHarness|MagpieCompaction|WorkflowWithApprovalGateAndParallelSteps|DelegateToSubagent|MemoryTool|LocalRecovery|LocalRoutineRevision|LocalCode|LocalMemory|LocalLibrary|LocalIM|LiveRestartQueue|MagpieQueuedInputs|MagpieWebhookSession|MagpieWorkflowQueue|MagpieWorkflowEdit|MagpieEmbeddings|MagpieSkillUpdate)$$' -v

# Isolated verification, recovery, recall and routing with real models.
.PHONY: test-autonomy
test-autonomy:
	CREWBASE_TEST_MAGPIE=1 GOWORK=off go test -count=1 -timeout=12m -tags live ./core/agentloop ./test/live -run '^Test(ReviewRealModel|LiveAutonomy|LiveLocateAfterMove|LiveGoalCorrection|LivePrivateRecallAndRouting|LiveAcceptance|LiveHandoff|MagpieHarness)$$' -v

# Real Magpie requests on isolated hosts. No external IM or live connectors.
.PHONY: test-assistant-rollout
test-assistant-rollout:
	CREWBASE_TEST_MAGPIE=1 go test -count=1 -timeout=15m -tags live ./test/live -run '^Test(PrimaryBriefPages|MagpieCatalogTail|MagpieReadBatch|MagpieBackgroundCompaction|MagpieHarness|MagpieCompaction|PrimaryBackgroundDelivery|PrimaryCoordination|PrimaryMemoryAndBrief)$$' -v

# Multi-turn tasks with synthetic workspaces and real model inference.
.PHONY: test-assistant-long
test-assistant-long:
	CREWBASE_TEST_MAGPIE=1 go test -count=1 -timeout=24m -tags live ./test/live -run '^TestLong(StoreReconciliation|OrderInvestigation|ReleaseContinuity|BriefBacklog)$$' -v

# Nine paid long-task samples across three background policies. For
# separate metrics files, export CREWBASE_LONG_REPORT_DIR before running.
.PHONY: test-assistant-cache
test-assistant-cache:
	CREWBASE_TEST_MAGPIE=1 go test -count=1 -timeout=40m -tags live ./test/live -run '^TestCacheEconomics$$' -v

# General assistant regression. Only the explicitly listed tests may call
# the loopback model. Real IM gateways and desktop actions stay opt-in.
.PHONY: test-assistant
test-assistant:
	@test -n "$$CREWBASE_LOCAL_URL" && test -n "$$CREWBASE_LOCAL_MODEL" || { echo "Set CREWBASE_LOCAL_URL and CREWBASE_LOCAL_MODEL" >&2; exit 1; }
	go test -race -count=1 ./capabilities/approval ./core/tools ./features/schedule ./features/followups ./features/routines ./features/workflows ./features/memory ./features/library ./features/taskboard ./features/subagent ./features/computertools ./features/teams ./features/webhooks ./features/im
	cd apps/web && pnpm test
	go test -race -count=1 -tags live ./test/live -run '^TestLocal(Code|IM|IMParked|FeishuMembers|FeishuReconnect|Library|Memory|ProjectLabel|Recovery|RoutineRevision)$$' -v

# Keep separate reports for each run. The score threshold is opt-in.
.PHONY: measure-assistant
measure-assistant:
	@test -n "$$CREWBASE_LOCAL_URL" && test -n "$$CREWBASE_LOCAL_MODEL" || { echo "Set CREWBASE_LOCAL_URL and CREWBASE_LOCAL_MODEL" >&2; exit 1; }
	@export CREWBASE_QUALITY_DIR="$${CREWBASE_QUALITY_DIR:-$(CURDIR)/bin/quality/$$(date -u +%Y%m%dT%H%M%SZ)-$$$$}"; \
	echo "Quality reports: $$CREWBASE_QUALITY_DIR"; \
	go test -race -count=1 -timeout 25m -tags live ./test/live -run '^Test(LocalPaired|LocalScenarios|ScalarAnswer|ValidFixtureRead)$$' -v
