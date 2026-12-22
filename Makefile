SHELL := /bin/sh

BINARY ?= bin/databasement
COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo dev)
GO_LDFLAGS := -X main.commit=$(COMMIT)

.PHONY: build build-web install install-web dev-web serve agent test vet fmt-check lint clean

## Build the embedded Svelte SPA and the single binary.
build: build-web
	go build -ldflags "$(GO_LDFLAGS)" -o $(BINARY) ./cmd/databasement

build-web:
	npm --prefix web run build

## Install Go modules and frontend dependencies.
install:
	go mod download
	npm --prefix web ci

install-web:
	npm --prefix web ci

dev-web:
	npm --prefix web run dev

## Run the server (web + worker + scheduler in one process).
serve: build-web
	go run ./cmd/databasement serve

## Run the remote agent loop.
agent: build-web
	go run ./cmd/databasement agent

test:
	go test ./... -count=1

vet:
	go vet ./...

fmt-check:
	@files="$$(gofmt -l .)"; if [ -n "$$files" ]; then echo "Go files need gofmt:"; echo "$$files"; exit 1; fi

lint: vet fmt-check

clean:
	rm -rf bin web/dist
