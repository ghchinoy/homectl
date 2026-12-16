.PHONY: all build build-gmp build-linux-amd64 build-ui test test-mcp-e2e test-mcp-genkit eval-mcp clean sync-skills check-skills bin-homectl bin-mcp-sonos bin-mcp-roborock bin-sync-skills install-mcp diagrams

BIN_DIR := ./bin

GIT_TAG_VERSION := $(shell git describe --tags --dirty 2>/dev/null | sed 's/^v//')
VERSION ?= $(if $(GIT_TAG_VERSION),$(GIT_TAG_VERSION),0.4.0)
GIT_COMMIT ?= $(shell git rev-parse --short HEAD 2>/dev/null || echo "unknown")
BUILD_DATE ?= $(shell date -u +'%Y-%m-%dT%H:%M:%SZ')
LDFLAGS := -s -w \
           -X github.com/ghchinoy/homectl/pkg/version.Version=$(VERSION) \
           -X github.com/ghchinoy/homectl/pkg/version.GitCommit=$(GIT_COMMIT) \
           -X github.com/ghchinoy/homectl/pkg/version.BuildDate=$(BUILD_DATE)
HOMECTL_BUILD_TAGS := $(shell [ -f ui/dist/index.html ] && echo "-tags embed_ui")

all: build

# Build all binaries into ./bin (gitignored); embeds ui/dist automatically when present
build: bin-homectl bin-mcp-sonos bin-mcp-roborock bin-sync-skills

# Build homectl with native libgmp CGO acceleration for fast Roborock RSA-2048/4096 key recovery
build-gmp:
	@mkdir -p $(BIN_DIR)
	go build -tags "gmp $(if $(HOMECTL_BUILD_TAGS),embed_ui,)" -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/homectl .

# Cross-compile pure-Go homectl binary for Linux x86_64 servers
build-linux-amd64:
	@mkdir -p $(BIN_DIR)
	CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build $(HOMECTL_BUILD_TAGS) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/homectl-linux-amd64 .

# Compile the Lit + Vite Web UI bundle into ui/dist for embedding or static serving
build-ui:
	npm --prefix ui ci
	npm --prefix ui run build

# Compile Graphviz architecture diagrams (.dot -> .webp)
diagrams:
	@./scripts/build-diagrams.sh

bin-homectl:
	@mkdir -p $(BIN_DIR)
	go build $(HOMECTL_BUILD_TAGS) -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/homectl .

bin-mcp-sonos:
	@mkdir -p $(BIN_DIR)
	go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/mcp-sonos ./cmd/mcp-sonos

bin-mcp-roborock:
	@mkdir -p $(BIN_DIR)
	go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/mcp-roborock ./cmd/mcp-roborock

bin-sync-skills:
	@mkdir -p $(BIN_DIR)
	go build -ldflags "$(LDFLAGS)" -o $(BIN_DIR)/sync-skills ./cmd/sync-skills

# Synchronize canonical skills/ into self-contained plugins/*/skills/
sync-skills:
	go run ./cmd/sync-skills

# Verify skills synchronization and assert zero missing script references (CI gate)
check-skills:
	go run ./cmd/sync-skills --check

# Run race-enabled test suites across the workspace and modules (includes Layer 1 tests/mcpe2e)
test:
	go test -race ./... ./modules/core/... ./modules/sonos/... ./modules/roborock/...

# Run Layer 1 deterministic stdio subprocess E2E & SEP-2106 contract tests for MCP servers
test-mcp-e2e:
	go test -race -v ./tests/mcpe2e/...

# Run Layer 2 offline Genkit Go SDK MCPHost test (no API key required)
test-mcp-genkit:
	cd evals/mcp && GOWORK=off go test -v -run TestGenkitMCPHostLoadsAndExercisesServers ./...

# Run Layer 2 full Genkit Go SDK MCP agent & skill guardrail evals (requires GEMINI_API_KEY)
eval-mcp:
	cd evals/mcp && GOWORK=off go test -v ./...

clean:
	rm -rf $(BIN_DIR)

# Install MCP servers to ~/.local/bin and register in OpenCode configuration
install-mcp:
	./scripts/install-mcp.sh
