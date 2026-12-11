VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/Enforc3rr/agentctl/internal/cli.Version=$(VERSION)

.PHONY: build test e2e lint install clean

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
