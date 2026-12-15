BINARY  := harbor
VERSION ?= $(shell git describe --tags --always --dirty 2>/dev/null || echo dev)
LDFLAGS := -s -w -X main.version=$(VERSION)
PREFIX  ?= /usr/local
MANDIR  ?= $(PREFIX)/share/man/man1
FUZZTIME ?= 30s
SOAK    ?= 1m

.PHONY: build run check test race fuzz test-linux test-podman podman-fixtures sandbox sandbox-podman test-sandbox crowd soak bench sandbox-clean cgroupv1-vm test-cgroupv1 frames live-frames screenshots fixtures fixtures-clean dist formula tap install uninstall clean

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

fuzz: ## run every fuzz target for FUZZTIME each (default 30s)
	@for pkg in ./internal/docker ./internal/ui; do \
		for t in $$(go test -list '^Fuzz' $$pkg | grep '^Fuzz'); do \
			echo "== $$pkg $$t"; go test $$pkg -run '^$$' -fuzz "^$$t\$$" -fuzztime $(FUZZTIME) || exit 1; \
		done; \
	done

dist: ## release binaries: static Linux and macOS, amd64 and arm64, with their checksums
	rm -rf dist && mkdir -p dist
	@for os in linux darwin; do for arch in amd64 arm64; do \
		echo "dist/$(BINARY)-$$os-$$arch"; \
		GOOS=$$os GOARCH=$$arch CGO_ENABLED=0 go build -trimpath -ldflags "$(LDFLAGS)" -o dist/$(BINARY)-$$os-$$arch ./cmd/harbor || exit 1; \
	done; done
	cd dist && shasum -a 256 $(BINARY)-* > SHA256SUMS
	@ls -lh dist

formula: ## print the Homebrew formula for VERSION (make dist first, with the tag checked out)
	@./scripts/formula.sh $(VERSION)

tap: ## point the Homebrew formula at VERSION, once its release is published (with the tag checked out)
	./scripts/tap.sh $(VERSION)

# install never builds as root: under sudo, go may not be on the PATH,
# and the module cache would end up owned by root. Build with make first,
# as yourself.
install: ## install the binary and man page under $(PREFIX): make, then sudo make install
	@if [ "$$(id -u)" != 0 ]; then $(MAKE) --no-print-directory build; \
	elif [ ! -x bin/$(BINARY) ]; then \
		echo "bin/$(BINARY) is not built: run make first, as yourself (not with sudo), then sudo make install"; exit 1; \
	fi
	install -d $(PREFIX)/bin $(MANDIR)
	install -m 0755 bin/$(BINARY) $(PREFIX)/bin/$(BINARY)
	install -m 0644 docs/harbor.1 $(MANDIR)/harbor.1

uninstall:
	rm -f $(PREFIX)/bin/$(BINARY) $(MANDIR)/harbor.1

clean:
	rm -rf bin dist

# Linux runs use this machine's module cache: no network inside.
LINUX_RUN := docker run --rm -v "$(CURDIR)":/src -v "$$(go env GOMODCACHE)":/go/pkg/mod:ro -w /src \
	-e GOFLAGS=-buildvcs=false -e GOPROXY=off -e GOCACHE=/tmp/gocache -e GOWORK=off

test-linux: ## full suite on Linux, then live tests against the engine at its default socket
	go mod download
	$(LINUX_RUN) -v /var/run/docker.sock:/var/run/docker.sock golang:1.26-bookworm \
		sh -c 'go vet ./... && go test -race ./... && HARBOR_LIVE=1 go test ./internal/docker ./internal/ui -run Live -count=1'

# test-podman runs Podman's API service in a privileged container, with
# cgroups on (the image turns them off, for building images), starts test
# containers inside it, and runs the live tests against its socket.
PODRUN := docker exec harbor-podman podman run --cgroups=enabled --cgroupns=private

podman-fixtures: ## start Podman's API service and test containers in it (pulls quay.io/podman/stable)
	docker run -d --name harbor-podman --privileged --label harbor.fixture=1 -v harbor-podsock:/run/podman \
		quay.io/podman/stable podman system service --time=0 unix:///run/podman/podman.sock >/dev/null
	sleep 3
	$(PODRUN) -d --name busy --cpus 0.5 docker.io/library/alpine:3.23 sh -c 'while :; do :; done' >/dev/null
	$(PODRUN) -d --name web -p 8080:80 --memory 128m docker.io/library/nginx:1.29.8 >/dev/null
	$(PODRUN) -d --name hog --memory 64m --restart on-failure docker.io/library/alpine:3.23 \
		sh -c 'x=a; while :; do x="$$x$$x"; done' >/dev/null
	-$(PODRUN) --name once docker.io/library/alpine:3.23 sh -c 'echo hi; exit 3'
	$(PODRUN) -d --name noshell registry.k8s.io/pause:3.10 >/dev/null

test-podman: ## live tests against Podman's Docker-compatible API (make podman-fixtures first)
	go mod download
	$(LINUX_RUN) -v harbor-podsock:/run/podman -e DOCKER_HOST=unix:///run/podman/podman.sock golang:1.26-bookworm \
		sh -c 'HARBOR_LIVE=1 go test ./internal/docker ./internal/ui -run Live -count=1 -v >/tmp/out 2>&1; s=$$?; \
			grep -E "engine at|cgroup v|^(ok|FAIL|---)|SKIP|cannot|error" /tmp/out; exit $$s'

# The sandbox is a Docker engine of its own inside a container, for the one
# test that empties an engine. Never point that test at another: it checks.
sandbox: ## start the sandbox engine and fill it (pulls docker:29-dind)
	docker run -d --name harbor-sandbox --hostname harbor-sandbox --privileged --label harbor.fixture=1 \
		-v harbor-sandbox-sock:/run/sandbox docker:29-dind dockerd --host unix:///run/sandbox/docker.sock >/dev/null
	until docker exec -e DOCKER_HOST=unix:///run/sandbox/docker.sock harbor-sandbox docker info >/dev/null 2>&1; do sleep 1; done
	docker exec -i -e DOCKER_HOST=unix:///run/sandbox/docker.sock harbor-sandbox sh < scripts/sandbox.sh

sandbox-podman: ## the same with Podman as the engine, instead (pulls quay.io/podman/stable)
	docker run -d --name harbor-sandbox --hostname harbor-sandbox --privileged --label harbor.fixture=1 \
		-v harbor-sandbox-sock:/run/sandbox quay.io/podman/stable podman system service --time=0 unix:///run/sandbox/docker.sock >/dev/null
	sleep 3
	docker exec -i harbor-sandbox sh < scripts/sandbox-podman.sh

test-sandbox: ## every removal and prune against the sandbox (make sandbox first; it is empty afterwards)
	go mod download
	$(LINUX_RUN) -v harbor-sandbox-sock:/run/sandbox -e DOCKER_HOST=unix:///run/sandbox/docker.sock -e HARBOR_SANDBOX=1 \
		golang:1.26-bookworm go test ./internal/plan -run Sandbox -count=1 -v

crowd: ## start 150 idle containers in the sandbox engine (make sandbox first)
	docker exec -i -e DOCKER_HOST=unix:///run/sandbox/docker.sock harbor-sandbox sh < scripts/crowd.sh

soak: ## what harbor costs while watching the sandbox engine, for SOAK (default 1m)
	go mod download
	$(LINUX_RUN) -v harbor-sandbox-sock:/run/sandbox -e DOCKER_HOST=unix:///run/sandbox/docker.sock -e HARBOR_SOAK=$(SOAK) \
		golang:1.26-bookworm go test ./internal/ui -run Soak -count=1 -v -timeout 0

bench: ## how long reading and drawing take
	go test ./internal/ui -run NONE -bench . -benchmem

sandbox-clean: ## remove the sandbox engine and all it holds
	-docker rm -f -v harbor-sandbox
	-docker volume rm harbor-sandbox-sock

# test-cgroupv1 runs the live tests against Ubuntu 20.04's Docker (26.1)
# on a cgroup v1 kernel, in a lima VM that cgroupv1-vm creates.
V1_HOST := unix://$(HOME)/.lima/harbor-v1/sock/docker.sock

cgroupv1-vm: ## create the cgroup v1 VM (lima, Ubuntu 20.04) and start the fixtures in it
	limactl start --name harbor-v1 --tty=false scripts/lima-cgroupv1.yaml
	DOCKER_HOST=$(V1_HOST) $(MAKE) fixtures

test-cgroupv1: ## live tests against the cgroup v1 VM (make cgroupv1-vm first; limactl delete -f harbor-v1 removes it)
	DOCKER_HOST=$(V1_HOST) HARBOR_LIVE=1 go test ./internal/docker ./internal/ui -run Live -count=1 -v

screenshots: ## write docs/*.svg from the demo engine
	@mkdir -p docs
	HARBOR_SCREENSHOTS=$(CURDIR)/docs go test ./internal/ui -run TestScreenshots -count=1 -v | grep wrote

frames: ## print every screen, in mono, at three sizes (from the demo engine)
	TUIKIT_DUMP=1 go test ./internal/ui -run TestDumpFrames -count=1 -v

live-frames: ## print frames rendered from the local engine (start the fixtures first: make fixtures)
	HARBOR_LIVE=1 TUIKIT_DUMP=1 go test ./internal/ui -run TestLiveFrames -count=1 -v

# Test containers that exercise every view: CPU throttling (busy), an
# out-of-memory restart loop (hog), a published port (web), disk and
# network traffic (writer), a failed run (once) and an image without a
# shell (noshell). All carry the label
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
	docker run -d $(FIXTURE) --name noshell registry.k8s.io/pause:3.10 >/dev/null

fixtures-clean: ## remove the test containers, their network and volume
	-docker rm -f $$(docker ps -aq --filter label=harbor.fixture=1)
	-docker network rm harbor-net
	-docker volume rm harbor-data harbor-podsock
