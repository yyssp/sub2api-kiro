.PHONY: build generate test test-unit test-integration test-e2e

# Full local package runs retain every test with an explicit configurable budget.
GO_TEST_TIMEOUT ?= 90m

VERSION ?= $(shell ./scripts/resolve-version.sh)
LDFLAGS ?= -s -w -X main.Version=$(VERSION)

build:
	CGO_ENABLED=0 go build -ldflags="$(LDFLAGS)" -trimpath -o bin/server ./cmd/server

generate:
	go generate ./ent
	go generate ./cmd/server

test:
	go test ./...
	golangci-lint run ./...

test-unit:
	go test -count=1 -timeout=$(GO_TEST_TIMEOUT) -tags=unit ./...

test-integration:
	go test -count=1 -timeout=$(GO_TEST_TIMEOUT) -tags=integration ./...

test-e2e:
	./scripts/e2e-test.sh

test-e2e-local:
	go test -tags=e2e -v -timeout=300s ./internal/integration/...
