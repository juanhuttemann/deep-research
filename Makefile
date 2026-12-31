.PHONY: web catalog diagram site test e2e perf eval-replay eval-test build run fmt fmt-check vet cyclo ineffassign golangci deadcode lint verify tools pi

# -race is part of the gate, not an extra step: the tools and driver both fan
# work out across goroutines, and a race that only `go test -race` sees is a
# race the shipped verify target used to miss entirely.
test:
	go test -race ./...

# The e2e suite runs the built binary against the real provider and search.
# It is not part of verify: a run spends about four model requests, which
# free models cap per day, and public SearXNG can refuse it on any given day.
# Needs OPENAI_API_KEY; without one only the rejected-key test runs.
e2e:
	go test -tags e2e -count=1 -timeout 15m -v ./cmd/drsh/

# The hermetic rate-limit benchmark (docs/evaluation.md): the captured run's
# pipeline against a fake provider that answers 429 above a cap, with and
# without the model limit. No model, no network; about a minute, so not in
# the gate.
perf:
	DRSH_PERF=1 go test -count=1 -run '^TestRateLimitBenchmark$$' -v ./internal/perf/

# The checker eval runs the live fact-check and the governance code on
# frozen analyses whose right outcome is known (internal/ui/testdata/checker)
# and reports false approvals, false blocks, false accepts and false rejects.
# It spends a model request per fact-check call (two for most cases, one call
# per claim share and per inference share), times EVAL_REPEAT (default 1), so
# it is not part of verify. Needs the model configured as for a run.
# EVAL_CASE=name runs only the cases whose name contains it.
# EVAL_OUTPUT=/absolute/path.json saves judgments; EVAL_BASELINE compares one.
# EVAL_MODELS=a,b checks the same cases with each model, named as
# models.fact_check takes them, and compares them in one table; with several,
# only the calls' own timeouts limit the run.
# EVAL_STRICT=1 fails on any wrong judgment or provider error. See docs/evaluation.md.
eval-replay:
	go test -tags eval -count=1 -timeout $(if $(EVAL_MODELS),0,30m) -run '^TestEvalChecker$$' -v ./internal/ui/

# Every TestEval helper is offline except the explicit live entrypoint above.
eval-test:
	go test -race -tags eval -run '^TestEval' -skip '^TestEvalChecker$$' ./internal/ui/

# The provider/model list `drsh login` shows offline: Catwalk's
# catalog (MIT), kept to the provider types deep-research has a client for and
# the fields it reads. The binary refreshes it at login when online; this
# updates the copy built in. Not part of verify: it needs the network.
CATALOG_FILTER = [.[] | select((.type | IN("openai","openai-compat","openrouter","vercel","anthropic")) and .api_key != null) | {id, name, type, api_endpoint, api_key, default_large_model_id, models: [.models[] | {id, name, cost_per_1m_in, cost_per_1m_out, context_window}]}]

# One shell line with each step checked: piped, a failed curl still let jq
# exit 0 on empty input and replace the snapshot with an empty file.
catalog:
	curl -fsSL https://catwalk.charm.land/v2/providers -o internal/catalog/catwalk.raw.tmp && \
	jq -ce '$(CATALOG_FILTER) | select(length > 0)' internal/catalog/catwalk.raw.tmp > internal/catalog/catwalk.json.tmp && \
	test -s internal/catalog/catwalk.json.tmp && \
	mv internal/catalog/catwalk.json.tmp internal/catalog/catwalk.json; \
	status=$$?; rm -f internal/catalog/catwalk.raw.tmp internal/catalog/catwalk.json.tmp; exit $$status

# The README's picture of a run and the Pi extension's cover, in docs/images,
# and the landing page's run figures, spliced into site/index.html, all
# drawn by scripts/pipeline-diagram. Its tests (part of verify) fail while the
# SVGs differ from what it draws or the cover's PNG was made from another SVG.
# The PNG needs Node 22.2+ and Playwright's Chromium (see web).
diagram:
	go run ./scripts/pipeline-diagram
	node scripts/pipeline-diagram/png.mjs

# The landing page (site/, published by .github/workflows/pages.yml) with its
# current docs. Preview with python -m http.server --directory dist/site.
site:
	go run ./scripts/docs-index

# VERSION is stamped into the binary so --version reports the build rather
# than the hardcoded "dev" it used to print for every release.
VERSION ?= $(shell git describe --tags --match 'v*' --always --dirty 2>/dev/null || echo dev)

build:
	go build -ldflags "-X main.version=$(VERSION)" -o drsh ./cmd/drsh

run:
	go run ./cmd/drsh

fmt:
	gofmt -l -w .

fmt-check:
	@files=$$(gofmt -l .) || exit 1; \
	if [ -n "$$files" ]; then echo "$$files"; exit 1; fi

vet:
	go vet ./...

# The lint tools are not vendored, so a fresh checkout has none of them. A
# missing binary used to fail `make verify` with "command not found" and no
# hint, which made the advertised gate look broken rather than uninstalled.
# Each check now says how to install what it needs and keeps going, while a
# tool that is present still fails the build when it finds something: a
# warning is an honest "not checked", an abort would report nothing at all.
# $(1) binary, $(2) the check to run, $(3) how to install it.
define run_tool
@if command -v $(1) >/dev/null 2>&1; then $(2); \
	else echo "warning: $(1) not installed — skipping (make tools, or: go install $(3))"; fi
endef

TOOLS = \
	github.com/fzipp/gocyclo/cmd/gocyclo@latest \
	github.com/gordonklaus/ineffassign@latest \
	github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest \
	golang.org/x/tools/cmd/deadcode@latest

# Installs every binary lint needs into $(shell go env GOPATH)/bin.
tools:
	@for t in $(TOOLS); do echo "installing $$t"; go install $$t || exit 1; done

cyclo:
	$(call run_tool,gocyclo,gocyclo -over 15 .,github.com/fzipp/gocyclo/cmd/gocyclo@latest)

ineffassign:
	$(call run_tool,ineffassign,ineffassign ./...,github.com/gordonklaus/ineffassign@latest)

golangci:
	$(call run_tool,golangci-lint,golangci-lint run,github.com/golangci/golangci-lint/v2/cmd/golangci-lint@latest)

# deadcode exits 0 even when it finds unreachable functions, so the gate has
# to look at the output. Without this an entire dead package sat in the tree
# with `make verify` green.
deadcode:
	@if ! command -v deadcode >/dev/null 2>&1; then \
		echo "warning: deadcode not installed — skipping (make tools, or: go install golang.org/x/tools/cmd/deadcode@latest)"; \
		exit 0; fi; \
	out=$$(deadcode ./...); \
	if [ -n "$$out" ]; then echo "unreachable code:"; echo "$$out"; exit 1; fi

# Fails if any .go file is gitignored (unanchored patterns like `standup`
# once swallowed cmd/standup/ and CI checked out a tree with no entrypoint).
ignored-go:
	@ignored=$$(git ls-files --others --ignored --exclude-standard | grep '\.go$$' || true); \
	if [ -n "$$ignored" ]; then \
		echo "gitignored .go files:"; echo "$$ignored"; \
		echo "anchor the .gitignore pattern (e.g. /drsh, not drsh)"; exit 1; fi

lint: fmt-check vet cyclo ineffassign golangci deadcode

# The Pi extension (integrations/pi): typecheck and tests, the bridge's run
# against a drsh built from this tree (a stale binary would test last
# release's contract). Without Node, or with one older than the extension's
# engines field (22.19, whose test runner takes the glob below), it is
# reported and skipped, as a missing lint binary is; corepack's npm stands in
# for a Node with no npm. The dependencies are installed again only when the
# lockfile is newer than the install (npm ci clears and refetches them all,
# on every `make verify`, and fails offline), and the drsh built for the
# tests is removed after them.
PI_DIR = integrations/pi
pi:
	@if ! command -v node >/dev/null 2>&1; then \
		echo "warning: node not installed — skipping the Pi extension (needs Node 22.19+)"; exit 0; fi; \
	if ! node -e 'const [a, b] = process.versions.node.split(".").map(Number); process.exit(a > 22 || (a === 22 && b >= 19) ? 0 : 1)'; then \
		echo "warning: node $$(node --version) is older than 22.19 — skipping the Pi extension"; exit 0; fi; \
	if command -v npm >/dev/null 2>&1; then npm=npm; \
	elif command -v corepack >/dev/null 2>&1; then npm="corepack npm@10"; \
	else echo "warning: neither npm nor corepack installed — skipping the Pi extension"; exit 0; fi; \
	tmp=$$(mktemp -d) && trap 'rm -rf "$$tmp"' EXIT && bin=$$tmp/drsh && go build -o $$bin ./cmd/drsh && \
	cd $(PI_DIR) && \
	if [ ! node_modules/.package-lock.json -nt package-lock.json ]; then \
		COREPACK_ENABLE_DOWNLOAD_PROMPT=0 $$npm ci --ignore-scripts --no-audit --no-fund --silent; fi && \
	COREPACK_ENABLE_DOWNLOAD_PROMPT=0 $$npm run --silent typecheck && \
	DRSH_BIN=$$bin COREPACK_ENABLE_DOWNLOAD_PROMPT=0 $$npm test --silent

# The serve page's browser tests (internal/web/browser): its live frame
# driven through a run's events, one test per feature it shares with the
# terminal UI (docs/surfaces.md), and the public site's docs search.
# Without Node, npm or Playwright's Chromium it is reported and skipped, as the Pi extension is; WEB_REQUIRED=1 (CI)
# fails instead, or the parity check could vanish from the gate unseen.
WEB_DIR = internal/web/browser
web:
	@skip() { if [ -n "$$WEB_REQUIRED" ]; then echo "error: $$1"; exit 1; fi; echo "warning: $$1 — skipping the browser tests"; exit 0; }; \
	command -v node >/dev/null 2>&1 || skip "node not installed"; \
	command -v npm >/dev/null 2>&1 || skip "npm not installed"; \
	cd $(WEB_DIR) && \
	if [ ! node_modules/.package-lock.json -nt package-lock.json ]; then \
		npm ci --ignore-scripts --no-audit --no-fund --silent || exit 1; fi && \
	if ! node -e 'const {chromium}=require("@playwright/test");process.exit(require("fs").existsSync(chromium.executablePath())?0:1)'; then \
		skip "Playwright's Chromium is not installed (cd $(WEB_DIR) && npx playwright install chromium)"; fi && \
	npm test --silent

verify: lint test eval-test ignored-go pi web
