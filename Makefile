.PHONY: build test vet fmt fmt-check check web desktop ios-sim ios-dev ios-ipa bin/crewd bin/crew

apps/web/node_modules/.modules.yaml: apps/web/package.json apps/web/pnpm-lock.yaml
	cd apps/web && (pnpm install --frozen-lockfile || pnpm install)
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

fmt:
	gofmt -w $$(git ls-files '*.go')

fmt-check:
	@out=$$(gofmt -l $$(git ls-files '*.go')); if [ -n "$$out" ]; then echo "needs gofmt:"; echo "$$out"; exit 1; fi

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

# General assistant regression. Only the explicitly listed tests may call
# the loopback model. Real IM gateways and desktop actions stay opt-in.
.PHONY: test-assistant
test-assistant:
	@test -n "$$CREWBASE_LOCAL_URL" && test -n "$$CREWBASE_LOCAL_MODEL" || { echo "Set CREWBASE_LOCAL_URL and CREWBASE_LOCAL_MODEL (see docs/10-assistant-validation.md)" >&2; exit 1; }
	go test -race -count=1 ./capabilities/approval ./core/tools ./features/schedule ./features/followups ./features/routines ./features/workflows ./features/memory ./features/library ./features/taskboard ./features/subagent ./features/computertools ./features/teams ./features/webhooks ./features/im ./features/workitems ./features/heartbeat
	cd apps/web && pnpm test
	go test -race -count=1 -tags live ./test/live -run '^TestLocal(Code|IM|IMParked|FeishuMembers|FeishuReconnect|Library|Memory|ProjectLabel|Recovery|RoutineRevision)$$' -v

# A benchmark, not a pass/fail smoke test. MISS lines identify wrong answers.
.PHONY: measure-assistant
measure-assistant:
	@test -n "$$CREWBASE_LOCAL_URL" && test -n "$$CREWBASE_LOCAL_MODEL" || { echo "Set CREWBASE_LOCAL_URL and CREWBASE_LOCAL_MODEL" >&2; exit 1; }
	go test -race -count=1 -timeout 25m -tags live ./test/live -run '^Test(LocalPaired|LocalScenarios|ScalarAnswer|ValidFixtureRead)$$' -v

# Opt-in only. Magpie can forward these synthetic requests to paid providers.
.PHONY: test-magpie-assistant test-assistant-ui
test-magpie-assistant:
	@case "$$CREWBASE_MAGPIE_TEST_MODELS" in ?*,?*) ;; *) echo "Set CREWBASE_MAGPIE_TEST_MODELS=primary,coding (see docs/11-personal-assistant.md)" >&2; exit 1 ;; esac
	go test -race -tags live ./test/live -run '^TestAssistantRateFormat$$|^TestMagpieAssistant(Browser|Work)?$$' -count=1 -timeout=12m -v

test-assistant-ui: web
	CREWBASE_TEST_ASSISTANT_UI=1 go test -tags live ./test/live -run '^TestAssistantUI$$' -count=1 -v
