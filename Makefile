# Development tasks. `make check` runs what CI runs (.github/workflows/ci.yml).

# Keep in step with the lint job in ci.yml, which also pins the Go version
# this golangci-lint supports. To use a binary you installed yourself:
# make lint GOLANGCI_LINT=golangci-lint
GOLANGCI_LINT_VERSION := v2.15.0
GOLANGCI_LINT ?= go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@$(GOLANGCI_LINT_VERSION)
GOVULNCHECK ?= go run golang.org/x/vuln/cmd/govulncheck@latest

# The race detector needs a C compiler on Linux and Windows. Without one:
# make test RACE=
RACE ?= -race

# How long make fuzz fuzzes each target, and the packages whose targets it
# fuzzes.
FUZZTIME ?= 30s
FUZZPKGS := ./internal/schwab ./internal/mask ./internal/history/schwabfile

.PHONY: all check build test volume fuzz cover lint libc schemas fmt tidy vuln clean help

all: check

check: ## Everything CI checks
	go mod tidy -diff
	$(MAKE) --no-print-directory libc
	$(MAKE) --no-print-directory lint
	$(MAKE) --no-print-directory schemas
	go test $(RACE) -shuffle=on -timeout 20m ./...
	$(GOVULNCHECK) ./...

build: ## Build the commands into bin/
	go build -o bin/ ./cmd/...

test: ## Run the tests with the race detector
	go test $(RACE) -shuffle=on -timeout 20m ./...

volume: ## Run the store's and the valuation's property tests with many more seeds and operations than CI, and the store's tests of volume
	go test ./internal/history -run '^TestIncrementalEqualsRebuild$$' -history.seeds=50 -history.ops=30
	go test ./internal/valuation -run '^TestSoundness$$' -valuation.seeds=1000
	go test ./internal/history -run '^(TestVolume|TestPricesViewOneBasis)$$' -history.volume -v -timeout 30m

# Needs Go 1.27. On Go 1.26, a FAIL whose only message is "context deadline
# exceeded" comes from the fuzzing engine at the -fuzztime deadline
# (go.dev/issue/75804), not from a target. The targets come from go test
# -list, whose own failure, as when the tests do not build, ends the run, as
# does the first target that fails. A failing input is saved under the
# package's testdata/fuzz, to commit with the fix.
fuzz: ## Fuzz each target in internal/schwab, internal/mask and schwabfile in turn
	@for p in $(FUZZPKGS); do \
		targets=$$(go test -list '^Fuzz' $$p) || { echo "$$targets"; exit 1; }; \
		targets=$$(echo "$$targets" | grep '^Fuzz') || { echo "no fuzz targets in $$p"; exit 1; }; \
		for t in $$targets; do \
			go test $$p -run '^$$' -fuzz "^$$t$$" -fuzztime $(FUZZTIME) -fuzzminimizetime 2s || exit 1; \
		done; \
	done

cover: ## Run the tests and print coverage per function
	go test -coverprofile=coverage.out ./...
	go tool cover -func=coverage.out

lint: ## Run the linters, go vet, the format check and ShellCheck
	$(GOLANGCI_LINT) run
	@if command -v shellcheck >/dev/null; then shellcheck cmd/schwabtx/schedule/*.sh; \
	else echo "shellcheck not found; skipping the shell scripts"; fi

# modernc.org/sqlite builds only with the libc its own go.mod requires, so
# the two move together (.github/dependabot.yml ignores libc). CI's lint job
# runs this too.
libc: ## Check that modernc.org/libc is the one modernc.org/sqlite requires
	@sqlite=$$(go list -m -f '{{.Version}}' modernc.org/sqlite) && \
	want=$$(go mod graph | awk -v m="modernc.org/sqlite@$$sqlite" \
		'$$1 == m && $$2 ~ /^modernc\.org\/libc@/ { sub(/.*@/, "", $$2); print $$2 }') && \
	have=$$(go list -m -f '{{.Version}}' modernc.org/libc) && \
	if [ "$$have" != "$$want" ]; then \
		echo "go.mod has modernc.org/libc $$have, but modernc.org/sqlite $$sqlite requires $${want:-no libc}; set libc to that version" >&2; \
		exit 1; \
	fi

# CI's schemas job: Ajv, set up as clients built on the TypeScript MCP SDK set
# it up, compiles each schema the MCP server serves (scripts/ajvcheck). npm ci
# installs the versions that package-lock.json pins.
schemas: ## Compile the MCP server's schemas with Ajv as the TypeScript MCP SDK's clients do (needs npm)
	@if command -v npm >/dev/null; then \
		npm ci --ignore-scripts --prefix scripts/ajvcheck && \
		node scripts/ajvcheck/check.mjs internal/mcpserver/testdata/schemas/*.json; \
	else echo "npm not found; skipping the MCP server's schemas"; fi

fmt: ## Format the code (gofumpt and goimports)
	$(GOLANGCI_LINT) fmt

tidy: ## Tidy go.mod and go.sum
	go mod tidy

vuln: ## Check for known vulnerabilities in the code and the Go toolchain
	$(GOVULNCHECK) ./...

clean: ## Remove build and test output, and the schemas check's packages
	rm -rf bin coverage.out scripts/ajvcheck/node_modules

help: ## List the targets
	@grep -E '^[a-z]+:.*## ' $(MAKEFILE_LIST) | awk -F':.*## ' '{printf "  %-8s %s\n", $$1, $$2}'
