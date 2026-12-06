.PHONY: build test vet check web desktop bin/crewd bin/crew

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

check: vet test

web: apps/web/node_modules/.modules.yaml
	cd apps/web && pnpm build

# Crewbase.app + .dmg (macOS), installer (Windows) or packages (Linux) in
# apps/desktop/build/<os>-<arch>/, with the web UI embedded. MyGo needs no
# cgo; pass PLATFORM=darwin/universal,windows/amd64,linux/amd64 to cross-build.
desktop: web
	CGO_ENABLED=0 go tool mygo build $(if $(PLATFORM),-platform $(PLATFORM)) apps/desktop
