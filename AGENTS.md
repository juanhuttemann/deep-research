# AGENTS.md

Operating notes for AI agents working in this repo. Human-facing docs:
[README](README.md), [CONTRIBUTING](CONTRIBUTING.md),
[RELEASING](RELEASING.md), [docs/](docs/) for usage, configuration and
architecture.

## What this is

Go 1.27 CLI. Cobra + viper, `openai-go/v3` +
`microsoft/agent-framework-go` for LLM calls, Glamour for terminal Markdown,
SearXNG/Firecrawl (optional) for web search and scraping. Four-phase
pipeline: research → analyze → fact-check → summarize.

## The gate

`make verify`: fmt, vet, gocyclo <15, ineffassign, golangci-lint, deadcode,
`go test -race ./...`, and a gitignored-`.go` check. **Run it before
considering any change done.** A lint binary that is not installed is
reported and skipped, not a build failure; `make tools` installs all four.

Other targets: `make test`, `make build`, `make lint`,
`go test -race ./internal/ui/` for one package.
`make e2e` runs the built binary against the real provider (spends model
requests, needs `OPENAI_API_KEY` in the environment; not part of the gate).
`make eval-replay` runs the live fact-check and governance on the frozen
analyses in `internal/ui/testdata/checker` and reports false approvals,
blocks, accepts and rejects (`EVAL_REPEAT=n` to measure variance,
`EVAL_MODELS=a,b` to compare fact-check models; spends one
request per fact-check call, two for most cases, per case and repeat; not
part of the gate). Add a case there for
each checker failure found in a real run.
`make web` runs the serve page's browser tests (`internal/web/browser`,
Playwright, hermetic: the page is fed a recorded run's events); it needs
Node and Playwright's Chromium (`cd internal/web/browser && npx playwright
install chromium`), is skipped without them, and is part of `make verify`.
Verify a page change there or with Playwright yourself, not by reading the
HTML. `make pi` typechecks and tests the Pi extension in `integrations/pi`
(TypeScript; needs Node 22.19+ and npm or corepack, skipped when absent),
including its bridge driving a drsh built from the tree. It is part of
`make verify`. The extension knows drsh only through the CLI, the
`--jsonl` events, the `.json` artifact and `drsh settings`: a change to
any of those is a change to its contract, and its fixtures
(`integrations/pi/test/fixtures`) must follow.
`./drsh -p "question"` to exercise the CLI (needs an API key).
`make diagram` redraws the presentation images, `docs/images/pipeline.svg`
(the README's run diagram), `docs/images/pi-cover.svg`/`.png` (the Pi
extension's cover) and `docs/images/pi-gallery.svg`/`.png` (its image in
pi.dev's package list), from `scripts/pipeline-diagram` (`run.go`, `pi.go`,
`gallery.go`), and splices the landing page's run figures into
`site/index.html` between their markers (`steps.go`);
edit those, never the images or the spliced SVG. Its tests fail while the SVGs differ from the
drawing or the PNG names another SVG as its source (its pixels are not
compared: look at it). The PNG step needs Node 22.2+, `npm ci` and
Playwright's Chromium in `internal/web/browser`, and the JetBrains Mono
font. When to
redraw them, and how: [Presentation images](#presentation-images).

`make verify` does not cross-compile. CI does
(`.github/workflows/ci.yml`), and so should you after touching a
platform-split file: `GOOS=darwin GOARCH=arm64 go build -o /dev/null ./...`.
`//go:build unix` includes darwin, so a Linux-only constant there breaks
every macOS build while the local build stays green. That has already
happened once.

## Research-quality evaluation

Read [docs/evaluation.md](docs/evaluation.md) before investigating research
quality: it documents commands, traces, label review, failure triage and the
fix/verification procedure, including finished-report replay comparisons.
Checker-only scores do not establish research-quality gains.
Use public reproducible cases; do not put private
run material or personal examples in project instructions or fixtures.

## Presentation images

`docs/images/pipeline.svg` opens the README and `docs/images/pi-cover.png`
opens the Pi extension's README. `docs/images/pi-gallery.png` is its image in
pi.dev's package list (`pi.image`), which shows it about 168px wide, cropped to
16:10: a title, the stages, large neutral labels, colour in the marks only.
Before pushing a feature that changes what either shows or should show (a
phase, a command, an approval, a call count), bring them up to date:

1. Read the unpushed commits and both `CHANGELOG.md`s, and list what the
   images and READMEs miss. Check every label against the code or docs:
   commands and flags, verdict names, call counts, what is a default, what
   is offline. A feature absent from the README's text needs a section too.
2. Draft in a scratch directory, outside the repo, with the
   `diagram-design` skill where it is installed. Keep the house style unless
   the user asks for another: the serve page's dark theme
   (`internal/web/static/css/page.css`) and its monospace font, sub-topics as coloured
   threads, pages as small sheets above them, claims as squares, gates as
   vertical lines with a rounded square for each thing judged there (a claim
   at the fact-check, a thread at the approval), no rings threaded on a line,
   the knowledge base as the pink line
   underneath. Lines and outlines are the theme's hues mixed into the
   background (`ink` in canvas.go); only text and verdict marks take
   them whole, or they glow. Dark in either theme, no headline slogans, few words.
3. A reference the user likes is for its qualities (colour, clarity).
   Never take its composition, card layout, titling or proportions.
4. Render and look: at full size, at GitHub's column (838px) and, for the
   gallery image, at 168px. Fix clipped, touching or
   unreadable text first.
5. Show the user the images and wait for approval. Nothing goes into the
   repo before it.
6. Once approved, port the drawing to `scripts/pipeline-diagram`, reading
   counts from `internal/ui` where it exports them, run `make diagram`,
   and compare the result with the approved draft. Update the alt text in
   both READMEs, `pi.image` if the file moved, and both changelogs.

`demo.gif` (README, "What a run looks like") goes stale the same way: compare
its frames with the current screens before a push that changes the terminal
UI. `demo.tape` says how to record it again: `scripts/demo` captures one real
run of a public question, which spends its requests, so ask first; never show
the user's own runs, and get the new GIF approved like the images.

## Code style

- Standard library `testing` only. No testify, no external test frameworks.
  `t.Fatalf` / `t.Errorf`, `t.Helper()`, and `httptest` servers for HTTP
  clients; copy the shape of the existing test doubles (see
  `newSearXNGServer` in `internal/tools/tools_test.go`).
- `<pkg>_test.go` holds unit tests; `regression_test.go` holds the suite that
  pins behaviour a shipped bug got wrong, each test naming the failure it
  prevents. These were once called `pending_test.go`, which read as
  unfinished work; don't reintroduce that name.
- Keep functions short: gocyclo ceiling is 15, enforced by `make verify`.
- Comments explain *why*, not *what*. Non-obvious decisions (timeout
  doubling, hash-suffixed filenames, deprecations) are documented inline;
  match that.

## Architecture rules

Full picture in [docs/architecture.md](docs/architecture.md). The
invariants:

- `internal/ui`'s `Driver` is the ONLY thing that sequences the pipeline
  (plans sub-topics, fans out parallel sub-agents, composes prompts).
  `internal/agent` talks to one model and parses its answers; it never
  decides what to ask or in what order. Don't move sequencing into agent.
- Each agent method is a single model call; no multi-turn loops inside an
  agent method. The Driver may run one phase as several independent calls
  at once (the fact-check's parts, see `ui/factcheck.go`), never as calls
  that feed each other. `agent.Chat` (`ask`, the page's follow-up questions) is not a
  phase: it comes after the run, and the framework's tool loop runs its
  calls to tools that read the run's saved `.json`. Keep them local; a
  question that needs new evidence is a new run. The one exception that
  writes is the report editor's (`ui.Editor`, see the architecture doc's
  "Asking about a finished run"): its tools change the report only through
  the editor, which owns the file names, the history and the stale check,
  and never rewrites the run's own files.
- Layering: `cli` → {agent, config, kb, limit, live, period, replay, store, ui, web}; `web` → {`live`, `period`}; `kb` → `tools`; `replay` → `agent`;
  `store` → `agent`; `ui` → {`agent`, `compute`, `tools`}; `agent` → {`limit`, `tools`}; `tools`
  → `limit`, otherwise standalone HTTP clients; `limit` is the stdlib-only
  AIMD limiter and its saved-limits store; `compute` is the pure arithmetic and charts;
  `period` is the stdlib-only parser of the dates and ages runs are listed by. Don't import upward.
- Config precedence is env > the config dir's `config.yaml` > embedded
  defaults (the config dir is `$DEEP_RESEARCH_CONFIG_DIR` or the user
  config dir, never the working directory; repo `config/` is only the
  embed source), and
  every `config.yaml` key is overridable as `DEEP_RESEARCH_<KEY>`. New config
  keys must work through all three channels, and be documented in
  [docs/configuration.md](docs/configuration.md).
- A run setting is one entry in `ui.Settings` (internal/ui/settings.go),
  which the CLI flags, the terminal start screen and brief, and the serve
  page all draw from. Don't add a control to one surface or copy tiers,
  counts or budget rules into the serve page (`internal/web/index.html`
  and `internal/web/static`); add the setting there and every surface gets
  it.
- The terminal live frame and the serve page show a run the same way:
  [docs/surfaces.md](docs/surfaces.md) lists every feature they share (topic
  groups, colours, labels, phase views, read rows, the report's title…)
  with the Go function and the `data-feature` marker that draw it. A change
  to what one surface shows of a run changes the other in the same commit,
  with its row in that table and a `[feature-id]` test in
  `internal/web/browser/parity.spec.js`; a difference that must stay goes
  under its "Deliberate differences" with the reason. `TestSurfacesParity`
  fails on a feature missing from either side; `make web` (in `make verify`)
  runs the browser tests, and skips without Node or Playwright's Chromium.
- The terminal UI runs on unix and Windows. Platform-split files come in
  threes, `//go:build unix`, `windows` and `!unix && !windows`
  (`term_unix.go`/`term_windows.go`/`term_other.go`, and `input_*.go` the
  same), and the termios ioctl request numbers that differ between unix
  families live in `ioctl_linux.go`/`ioctl_bsd.go`. Every variant must
  compile; elsewhere the CLI degrades to headless output. CI runs
  `go test ./...` on Windows too; after touching its files run the console
  tests there first (`GOOS=windows go test -c ./internal/ui`, then the
  `.exe` on Windows).

## Boundaries

- Never commit `.env` (API keys) or anything matching `.gitignore` (the
  `/drsh` binary, `reports/`, `TODO.md`, `ISSUES.md`, `PENDING.md`).
  `.env.example` is the committed template. If you add a gitignore pattern
  for a directory of Go code, anchor it with a leading `/`, or `make verify`
  fails on hidden `.go` files.
- `store.ResearchResult.UnmarshalJSON` intentionally accepts legacy JSONL
  history schemas. Changing result fields must keep old records loading:
  test both schemas.
- Deprecated flags (`--depth`) and legacy env names (`OPENROUTER_*`) are kept
  on purpose for existing scripts; don't remove them without reading the
  inline deprecation comment.
- `PENDING.md` and `ISSUES.md` are local working notes, never committed.
- Never put the user's own research in anything committed or published:
  code, comments, tests, testdata, docs, `CHANGELOG.md`, commit messages,
  tags, release notes, PRs or issues. That means the questions they ran
  (`reports/`, `~/.deep-research/research.jsonl`, a pasted screenshot or
  log), the subjects, products, IDs and URLs in them, and quotes from
  their results. Describe the failure in general terms ("a comparison
  planned a project archived after the model's cutoff") and give tests
  invented subjects. A fixture that needs real data uses a public case
  chosen for it, never a run the user made. Before committing, check the
  diff and the message for the subjects of the user's recent runs and of
  the question that prompted the change. Removing a leak after it is pushed
  means rewriting history.
- User-facing behaviour changes need the matching doc updated in the same
  commit: flags and keys in `docs/usage.md`, config keys in
  `docs/configuration.md`, package or layering changes in
  `docs/architecture.md`, and an entry under `## [Unreleased]` in
  `CHANGELOG.md`.
- Keep each entry in `CHANGELOG.md` and `integrations/pi/CHANGELOG.md` to one or
  two sentences saying what changed for the user. Omit rationale, failure
  history, and internals.

## Git

Commit on `main`. Never create a branch for work in this repo unless the user
explicitly asks for one: every commit in `git log` is on the main line and
that is deliberate.

Imperative, sentence-case commit messages describing the change and its
reason (see `git log`). No conventional-commit prefixes. One commit per
review/fix pass, with a body that explains each finding and why it mattered,
is the established shape here.

No Co-Author trailers in commits.
