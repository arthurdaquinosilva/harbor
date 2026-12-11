BINARY  := harbor
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)

# tuikit is a private module: fetch it from GitHub with your git
# credentials rather than the public module proxy.
export GOPRIVATE ?= github.com/arthurdaquinosilva/*

.PHONY: build run check test race frames live-frames screenshots fixtures fixtures-clean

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

race: ## tests with the race detector
	go test -race ./...

screenshots: ## write docs/*.svg from the demo engine
	@mkdir -p docs
	HARBOR_SCREENSHOTS=$(CURDIR)/docs go test ./internal/ui -run TestScreenshots -count=1 -v | grep wrote

frames: ## print every screen, in mono, at three sizes (from the demo engine)
	TUIKIT_DUMP=1 go test ./internal/ui -run TestDumpFrames -count=1 -v

live-frames: ## print frames rendered from the local engine (start the fixtures first: make fixtures)
	HARBOR_LIVE=1 TUIKIT_DUMP=1 go test ./internal/ui -run TestLiveFrames -count=1 -v

# Test containers that exercise every view: CPU throttling (busy), an
# out-of-memory restart loop (hog), a published port (web), disk and
# network traffic (writer) and a failed run (once). All carry the label
# harbor.fixture=1, which fixtures-clean removes.
FIXTURE := --label harbor.fixture=1 --network harbor-net

fixtures: ## start the test containers (see the Makefile)
	docker network create --label harbor.fixture=1 harbor-net >/dev/null
	docker run -d $(FIXTURE) --name web -p 8080:80 --memory 128m nginx:1.29.8 >/dev/null
	docker run -d $(FIXTURE) --name busy --cpus 0.5 alpine:3.23 sh -c 'while :; do :; done' >/dev/null
	docker run -d $(FIXTURE) --name hog --memory 64m --restart on-failure python:3.14-slim \
		python -c 'exec("import time\na=[]\nwhile True: a.append(\" \"*4*10**6); time.sleep(0.05)")' >/dev/null
	-docker run $(FIXTURE) --name once alpine:3.23 sh -c 'echo hello; exit 3'
	docker run -d $(FIXTURE) --name writer -v harbor-data:/data alpine:3.23 sh -c \
		'while :; do dd if=/dev/zero of=/data/f bs=1M count=50 2>/dev/null; sync; wget -qO- http://web >/dev/null 2>&1; sleep 2; done' >/dev/null

fixtures-clean: ## remove the test containers, their network and volume
	-docker rm -f $$(docker ps -aq --filter label=harbor.fixture=1)
	-docker network rm harbor-net
	-docker volume rm harbor-data
