BINARY  := harbor
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

# tuikit is a private module: fetch it from GitHub with your git
# credentials rather than the public module proxy.
export GOPRIVATE ?= github.com/arthurdaquinosilva/*

.PHONY: build run check test frames

build:
	go build -trimpath -ldflags "$(LDFLAGS)" -o bin/$(BINARY) ./cmd/harbor

run: build
	./bin/$(BINARY)

check: ## gofmt + vet + tests
	@test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)
	go vet ./...
	go test ./...

test:
	go test ./...

frames: ## print every view at every size
	TUIKIT_DUMP=1 go test ./internal/ui -run TestFramesFitTerminal -count=1 -v
