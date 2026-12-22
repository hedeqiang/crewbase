# Build this module independently of unrelated parent workspaces.
export GOWORK ?= off

.PHONY: build test vet fmt fmt-check check web desktop ios-sim ios-dev ios-ipa bin/crewd bin/crew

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

vet:
	go vet ./...

GOFILES = $(wildcard $(shell git ls-files --cached --others --exclude-standard -- '*.go'))

fmt:
	gofmt -w $(GOFILES)

fmt-check:
	@out=$$(gofmt -l $(GOFILES)) || exit 1; if [ -n "$$out" ]; then echo "needs gofmt:"; echo "$$out"; exit 1; fi

check: fmt-check vet test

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
