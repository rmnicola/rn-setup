BINARY ?= bin/rn-setup
VERSION ?= dev
GO ?= go
LDFLAGS ?= -s -w -X main.version=$(VERSION)

.PHONY: build test vet fmt fmt-check check clean

build:
	$(GO) build -trimpath -ldflags "$(LDFLAGS)" -o $(BINARY) ./cmd/rn-setup

test:
	$(GO) test ./...

vet:
	$(GO) vet ./...

fmt:
	gofmt -w ./cmd ./internal

fmt-check:
	@test -z "$$(gofmt -l ./cmd ./internal)" || (echo "gofmt needed on:" && gofmt -l ./cmd ./internal && exit 1)

check: fmt-check vet test

clean:
	rm -rf -- bin dist
