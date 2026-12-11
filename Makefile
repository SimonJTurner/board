VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X github.com/SimonJTurner/board/internal/board.Version=$(VERSION)

.PHONY: all build test lint install install-skill update release release-major release-minor
all: test build

build:
	go build -ldflags "$(LDFLAGS)" -o board ./cmd/board

test:
	go test -race ./...

lint:
	go vet ./...
	go run honnef.co/go/tools/cmd/staticcheck@2025.1.1 ./...

install:
	go install -ldflags "$(LDFLAGS)" ./cmd/board

install-skill:
	scripts/install-skill.sh

update:
	board update

release:
	MAJOR=$(MAJOR) MINOR=$(MINOR) PATCH=$(PATCH) scripts/release.sh patch

release-major:
	MAJOR=$(MAJOR) MINOR=$(MINOR) PATCH=$(PATCH) scripts/release.sh major

release-minor:
	MAJOR=$(MAJOR) MINOR=$(MINOR) PATCH=$(PATCH) scripts/release.sh minor
