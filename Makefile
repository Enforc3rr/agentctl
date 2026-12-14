VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/Enforc3rr/agentctl/internal/cli.Version=$(VERSION)

.PHONY: build test e2e lint install clean setup demo codemap codemap-check new-module help

build:
	go build -ldflags "$(LDFLAGS)" -o bin/agentctl ./cmd/agentctl
	go build -o bin/fakecloud ./cmd/fakecloud

install:
	go install -ldflags "$(LDFLAGS)" ./cmd/agentctl

test:
	go test -race ./...

# End-to-end: drives the real binary against fake GCP/GitHub/Kubernetes
# servers and, if Docker is available, LocalStack for AWS.
e2e: build
	./test/e2e.sh

lint:
	gofmt -l . | (! grep .)
	go vet ./...

clean:
	rm -rf bin dist

## setup: check Go, download modules, build both binaries, run a smoke test
setup:
	./scripts/dev-setup.sh

## demo: scripted tour against fakecloud (no real cloud)
demo: build
	./scripts/demo.sh

## codemap: regenerate docs/codemap.md
codemap:
	go run ./tools/codemap

## codemap-check: fail if docs/codemap.md is stale
codemap-check:
	go run ./tools/codemap -check

## new-module: scaffold a module, e.g. make new-module NAME=x [PLUGIN=1]
new-module:
	@test -n "$(NAME)" || { echo "usage: make new-module NAME=x [PLUGIN=1]" >&2; exit 2; }
	go run ./tools/newmodule -name $(NAME) $(if $(PLUGIN),-plugin)

## help: list the targets
help:
	@grep -E '^## ' $(MAKEFILE_LIST) | sed 's/^## //' | awk -F': ' '{ printf "  %-15s %s\n", $$1, $$2 }'
	@echo "  build, test, e2e, lint, install, clean: see the Makefile"
