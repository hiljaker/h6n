SHELL := /bin/sh
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
GO ?= go
PNPM ?= pnpm
LDFLAGS := -s -w -X main.version=$(VERSION)

.PHONY: help build web-install web-build build-full test test-race test-integration lint fmt vet fmt-check security load-test seed-demo run db-up db-down clean ci openapi-lint web-types

help:
	@echo "h6n targets:"
	@echo "  make build             Build bin/h6n (embeds the current internal/webui/dist)"
	@echo "  make web-install       Install web dependencies with pnpm"
	@echo "  make web-build         Build the Next.js static export and copy it into internal/webui/dist"
	@echo "  make build-full        web-build + build"
	@echo "  make test              Run unit tests"
	@echo "  make test-race         Run unit tests with the race detector"
	@echo "  make test-integration  Run tagged integration tests (needs TEST_DATABASE_URL)"
	@echo "  make lint              gofmt check, go vet, golangci-lint (if installed)"
	@echo "  make security          gitleaks, gosec, govulncheck (if installed)"
	@echo "  make openapi-lint      Validate api/openapi.yaml with Redocly"
	@echo "  make load-test         Send 2,000 events to a running server (KEY=... URL=...)"
	@echo "  make seed-demo         Seed the demo workspace using DATABASE_URL"
	@echo "  make run               Run the server from source"
	@echo "  make ci                fmt-check + vet + test + build"

build:
	mkdir -p bin
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o bin/h6n ./cmd/h6n

web-install:
	cd web && $(PNPM) install --frozen-lockfile

web-build:
	cd web && $(PNPM) install --frozen-lockfile && $(PNPM) build
	rm -rf internal/webui/dist && mkdir -p internal/webui/dist
	cp -r web/out/. internal/webui/dist/
	touch internal/webui/dist/.gitkeep

build-full: web-build build

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

test-integration:
	@test -n "$(TEST_DATABASE_URL)" || (echo "TEST_DATABASE_URL is required" && exit 1)
	$(GO) test -tags=integration -count=1 ./...

fmt:
	$(GO) fmt ./...

fmt-check:
	@files="$$(gofmt -l . | grep -v '^web/' || true)"; if [ -n "$$files" ]; then echo "gofmt needed:"; echo "$$files"; exit 1; fi

vet:
	$(GO) vet ./...

lint: fmt-check vet
	@if command -v golangci-lint >/dev/null 2>&1; then golangci-lint run; else echo "golangci-lint not installed; skipped"; fi

security:
	@if command -v gitleaks >/dev/null 2>&1; then gitleaks detect --no-banner --redact; else echo "gitleaks not installed; skipped"; fi
	@if command -v gosec >/dev/null 2>&1; then gosec -quiet ./...; else echo "gosec not installed; skipped"; fi
	@if command -v govulncheck >/dev/null 2>&1; then govulncheck ./...; else echo "govulncheck not installed; skipped"; fi

load-test:
	@test -n "$(KEY)" || (echo "KEY=<routing key> is required" && exit 1)
	$(GO) run ./cmd/loadgen -url "$(or $(URL),http://localhost:8080/v2/enqueue)" -key "$(KEY)" -n "$(or $(N),2000)" -concurrency "$(or $(CONCURRENCY),20)"

openapi-lint:
	pnpm --package=@redocly/cli dlx redocly lint api/openapi.yaml

web-types:
	pnpm --package=openapi-typescript dlx openapi-typescript api/openapi.yaml -o web/lib/api-types.gen.ts

seed-demo:
	$(GO) run ./cmd/h6n seed --demo

run:
	$(GO) run ./cmd/h6n serve

db-up:
	docker compose up -d db

db-down:
	docker compose down

clean:
	rm -rf bin web/out web/.next .run

ci: fmt-check vet test build
