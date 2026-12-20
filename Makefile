BINARY  ?= bin/gospider
VERSION ?= v2.0.0
COMMIT  ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo none)
DATE    ?= $(shell date -u +%Y-%m-%dT%H:%M:%SZ)
MODULE  := github.com/lunalully/gospider-2026
LDFLAGS := -s -w \
	-X $(MODULE)/pkg/version.Version=$(VERSION) \
	-X $(MODULE)/pkg/version.Commit=$(COMMIT) \
	-X $(MODULE)/pkg/version.Date=$(DATE)

.PHONY: build install test race cover vet fmt fmt-check bench bench-compare clean help

help: ## Show available targets
	@grep -E '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) | awk 'BEGIN {FS = ":.*?## "}; {printf "  %-14s %s\n", $$1, $$2}'

build: ## Build bin/gospider (static, CGO disabled)
	CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/gospider

install: ## Install the binary into $GOBIN / $GOPATH/bin
	go install -trimpath -ldflags "$(LDFLAGS)" ./cmd/gospider

test: ## Run the full test suite
	go test -timeout 5m ./...

race: ## Run the test suite with the race detector
	go test -race -timeout 10m ./...

cover: ## Run tests with a coverage summary
	go test -covermode=atomic -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out | tail -1

vet: ## Run go vet
	go vet ./...

fmt: ## Format all Go sources
	gofmt -w .

fmt-check: ## Fail if any Go file is not gofmt-formatted
	@unformatted="$$(gofmt -l .)"; \
	if [ -n "$$unformatted" ]; then echo "Unformatted files:"; echo "$$unformatted"; exit 1; fi

bench: ## Run Go micro-benchmarks
	go test -run '^$$' -bench . -benchmem ./pkg/...

bench-compare: build ## Compare against an original v1 binary (ORIGINAL=/path/to/gospider-v1)
	@test -n "$(ORIGINAL)" || (echo "Set ORIGINAL=/path/to/gospider-v1 (see docs/PERFORMANCE.md)"; exit 1)
	python3 scripts/bench_compare.py --original "$(ORIGINAL)" --new $(BINARY) --repeats 7 --pages 2000 --endpoints 40

clean: ## Remove build and coverage artifacts
	rm -rf bin dist coverage.out
