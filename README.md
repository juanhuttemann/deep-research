# drsh: deep research CLI

drsh is a free, open-source deep research CLI for people who need answers they
can check. Ask a question in your terminal, your browser or your coding agent.
It plans the research, reads the web in parallel and saves a cited report as
Markdown, PDF and JSON.

What makes it different: before it writes the report, drsh [checks the
claims](https://drsh.app/docs/fact-checking/) against the text of the pages it
read. A conclusion that fails the check is kept out of the answer, and you can
inspect recorded outcomes and quotes.

```sh
curl -fsSL https://drsh.app/install.sh | bash   # Linux, macOS, WSL2, Termux
drsh setup                                      # choose a model and a search
drsh -p "Can AI agents do real software engineering work yet?"
```

On Windows, use the [PowerShell installer](#quick-install).

<div align="center">

[![Go version](https://img.shields.io/github/go-mod/go-version/juanhuttemann/deep-research?style=for-the-badge&logo=go&logoColor=white)](https://github.com/juanhuttemann/deep-research/blob/main/go.mod)
[![CI](https://img.shields.io/github/actions/workflow/status/juanhuttemann/deep-research/ci.yml?style=for-the-badge&logo=githubactions&logoColor=white)](https://github.com/juanhuttemann/deep-research/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/juanhuttemann/deep-research?style=for-the-badge&logo=github)](https://github.com/juanhuttemann/deep-research/releases)
[![golangci-lint](https://img.shields.io/badge/golangci--lint-enabled-3FB950?style=for-the-badge&logo=go&logoColor=white&labelColor=1B2127)](https://github.com/juanhuttemann/deep-research/actions/workflows/ci.yml)
[![MIT license](https://img.shields.io/badge/License-MIT-3FB950?style=for-the-badge&labelColor=1B2127)](https://github.com/juanhuttemann/deep-research/blob/main/LICENSE)
![Platform](https://img.shields.io/badge/platform-Linux%20%7C%20macOS%20%7C%20Windows-E8EDF2?style=for-the-badge&labelColor=1B2127)

</div>

[Website](https://drsh.app/) · [Install](#quick-install) · [See a run](#what-a-run-looks-like) · [20-run fact-check test](https://drsh.app/examples/fact-check-test/) · [Example report](https://drsh.app/examples/moe/) · [Use it from an agent](#use-it-from-an-agent) · [Documentation](#documentation)

![How a run works: the question is planned into sub-topics, which you can refine, each a thread of pages read in parallel, with optional follow-up searches; the pages become claims, the fact-check marks each supported, partial or contradicted, and only what passed reaches the cited report. Saved runs form a knowledge base: drsh kb check and kb search look through them, and --revisit has a new run try the pages you pick again, live](docs/images/pipeline.svg)

- **Free by default.** It uses OpenRouter's free models and public SearXNG
  search, so a free key is all it needs.
- **It says what it did not read.** Reports mark sources that were
  `snippet only` or `never fetched`. Instant answers skip the fact-check and
  are marked unchecked.
- **Your past runs stay searchable, offline.** `drsh kb search` needs no key
  or model.

## Quick install

Linux, macOS, WSL2, Termux (installs to `~/.local/bin`):

```sh
curl -fsSL https://drsh.app/install.sh | bash
```

Windows (native, PowerShell):

```powershell
iex (irm https://drsh.app/install.ps1)
```

Both fetch the latest [release](https://github.com/juanhuttemann/deep-research/releases)
and verify its checksum. `drsh update` installs newer ones.

The Windows installer adds its folder to your user `PATH`. `install.sh` does
not edit your shell's startup files: if `~/.local/bin` is not on `PATH`, it
says how to add it. To have it add the line for bash, zsh or fish:

```sh
curl -fsSL https://drsh.app/install.sh | env DEEP_RESEARCH_MODIFY_PATH=1 bash
```

To undo that, delete the `# Added by the drsh installer` comment and the line
under it.

From source (Go 1.27+):

```sh
git clone https://github.com/juanhuttemann/deep-research.git
cd deep-research
make build
```

This puts a `drsh` binary in the repo root. Move it onto your `PATH`, or run
it as `./drsh`.

On Windows the live terminal UI needs Windows 10 or later, in Windows Terminal
or a console window. In Git Bash's own window (mintty) a run prints one log line
per event, then the report; `drsh serve` shows it live in your browser.

## Quick start

```bash
drsh setup
drsh -p "Can AI agents do real software engineering work yet?"
```

`drsh setup` asks for a model, a web search and a page reader, and saves
nothing until you confirm. A free OpenRouter key (no card) is at
<https://openrouter.ai/keys> ([50 requests/day and 20/min](https://openrouter.ai/docs/api_reference/limits),
or 1,000/day after buying 10 credits — about 2 to 3 runs/day at the
17-request planned maximum, fewer with failed searches or retries). The default [search](#search) goes to
public SearXNG servers whose operators can see your queries; to avoid
third-party instances, [run your own SearXNG](https://drsh.app/docs/services/)
(it still queries upstream search engines).

Something off? `drsh doctor` checks the model, search, and what reads pages and PDFs.

## What a run looks like

![drsh's start screen set to quick depth, then the brief sizing a question about mixture-of-experts LLMs to two sub-topics, a change asked for in words (compare with quantization too) that brings it to three, the research with its follow-up searches, the fact-check with a row for each of its calls, the report's answer, with its sources, and a table comparing routing, serving optimizations and quantization, and drsh kb search finding the run's sources](demo.gif)

In the terminal:

1. **Start screen** (a bare `drsh`): type the question. Commands such as
   `/mode deep`, `/topics 2`, `/format brief`, `/pages 10` or `/images on`
   change the run's settings.
2. **Clarifying questions**, only when the question leaves open what to
   research. There are up to three, and you can skip any of them.
3. **Research brief**: the planned sub-topics. Say in words what to change
   (`p`), or edit them yourself. You can also change the depth (`d`),
   follow-up searches (`f`), report format (`t`) and images (`i`), or answer
   the questions again (`c`). Enter starts the research.
4. **Live view**: each sub-topic, the sources as they are read, and the model
   calls in progress.
5. **Report**: shown in the terminal and saved to `reports/` as `.md`, `.pdf`
   and `.json`.

The report opens with the answer. Below it are the reasoning with linked
sources, the limits that could change the answer, a count of what the
fact-check decided, and the sources, each marked if it was not read in full.

Read the [20-run fact-check test](https://drsh.app/examples/fact-check-test/) (all 20 public runs and 28 flagged items: 0 real catches, 7 minor catches, 4 unclear, 17 false alarms; labels were drafted with AI help and approved by the author, and full page text was removed from the published run JSONs), [what the fact-check missed](https://drsh.app/examples/copilot-55-percent/) on GitHub Copilot's 55% claim, or a [sample report on MoE models](https://drsh.app/examples/moe/).

A run that fails late still saves what it gathered, marked incomplete. If most
searches came back empty, the report says so at the top.

Every setting, key and command is in the
[CLI usage reference](https://drsh.app/docs/usage/).

### In the browser

`drsh serve` runs the same research from a page on localhost. Type the
question, pick the settings and change the plan before it searches:

![The serve page's plan review for "Are AI models running out of training data?": the depth, follow-up, report format and images settings, a box to say in words what to change in the plan, and two sub-topics for what the planner read as a narrow question, each with the search it will run](docs/images/web-plan.webp)

Follow each sub-topic, its sources and the model's reasoning live:

![The live frame mid-analysis, under the run's title and its question: Plan and Research done, 13 sources split into 8 planned and 5 from follow-ups, five numbered and coloured sub-agents complete including three follow-ups, and the model thinking through the analysis](docs/images/web-live.webp)

When the run ends, open the audit to see what the fact-check decided: which
statements passed or were blocked, every claim's verdict, and the quote and
page behind it:

![The audit view: 3 statements passed and 1 blocked, 23 of 25 claims supported, the question as the analysis read it, a conclusion with the two claims it is based on, and the inspector showing a supported claim about when public text will be used up, with its source, the checker's assessment and the quote found in the page](docs/images/web-audit.jpg)

## How the fact-check works

- **Same model, separate calls.** The same configured model writes, checks, and
  summarizes in separate calls with separate instructions (no separate checker
  model); `openrouter/free` picks a free model per request.
- **Bounded excerpts.** For structured claims, it reads excerpts of cited pages
  plus an uncited sweep when applicable; prose-only runs check findings once.
- **Code confirms quotes.** On non-computed `supported` verdicts, the model
  copies quotes and code verifies each in the stored page text (ignoring
  markup and whitespace), retrying missed quotes at most once; computed claims
  are settled in code.
- **Claims stay; conclusions get blocked.** Claims are never rewritten
  (`supported`, `partial`, `contradicted`, `disputed`, `insufficient`, or
  `unsourced`). Only `supported` claims can back the `Answer`; blocked
  conclusions or recommendations may be rewritten once from `supported` claims.
  Recorded outcomes stay in `.json` and `drsh audit`. Other claims go to the
  report writer as limits (or disagreements if `disputed`), with an unenforced
  instruction never to state them as fact.
- **Unread pages, search off, instant mode.** Unread search results keep
  `snippet only` (can back quotes). Search off drops `404`/`410` pages and
  marks other failures `unverified` (cannot back quotes). With no retrieved
  pages or snippets, checked claims end `insufficient`. `--mode instant` skips
  checking (`unchecked`).

Where it fails: a real quote not supporting the claim, misjudged support or
inference, evidence outside excerpts, `snippet only` evidence, a wrong source, a
sound conclusion blocked, and prose only instructed—not forced—to omit failed
claims. Details:
[How drsh fact-checks AI research](https://drsh.app/docs/fact-checking/).

On drsh's 30-case frozen checker replay (3 repeats on
`deepseek/deepseek-v4.1-flash-1214`, commit `c7ac95b`), 0/51 unsupported claims
were wrongly accepted (17 unsupported claims × 3 runs), 0/162 supported claims
were wrongly rejected, 1/3 blocked conclusion revisions missed required
premises, and 0 provider errors occurred
([full table and raw JSON](https://drsh.app/docs/evaluation/#results-fact-checker-replay-30-frozen-cases)).
This is a small development set, some of it built from past failures, and is not
a measure of general accuracy. Live runs had false alarms the frozen test set
did not show ([20-run fact-check test](https://drsh.app/examples/fact-check-test/)),
and `openrouter/free` was not tested.

## Knowledge base

Every saved run stays searchable, offline, with no key and no model:

```bash
drsh kb check "question"     # did I research this same question before?
drsh kb search "words"       # find the sources my runs kept
drsh kb list                 # every run saved in the reports folder
drsh kb show "CAPTURE_ID"    # one source: its saved text, quotes and verdicts
drsh -p "question" --revisit "CAPTURE_ID"   # try that page again, live, in a new run
```

Nothing an earlier run saved reaches a new run's model. `--revisit` reads the
page again as it is now. More in the
[knowledge base reference](https://drsh.app/docs/usage/#kb).

## Search

`drsh setup search` picks the search:

- **Free, no setup:** public SearXNG, the default. Third parties see the
  queries, and often refuse a run partway.
- **Self-hosted, free:** a local SearXNG in Docker (**recommended**: private
  and more reliable; setup writes the files, one `docker compose` command
  starts it), your own SearXNG at one address or several, or your own
  [degoog](docs/services.md#using-degoog-instead-of-searxng), which asks
  several engines at once, or your own
  [OpenSERP](docs/services.md#using-openserp-instead-of-searxng), which
  searches in a real browser.
- **Hosted API, paid per search, needs an API key:** [Exa](https://exa.ai)
  and [Tavily](https://tavily.com) return each result's page text;
  [Brave](https://brave.com/search/api/) searches its own index and returns
  snippets only, so the page reader below reads the pages.
- **No search:** the model suggests URLs and drsh fetches them.

Try the default first. For regular use, run the local SearXNG: the
[search and scraping guide](https://drsh.app/docs/services/) has the steps.

`drsh setup scraper` picks what reads each result's full page, so a claim is
checked against the page and not just its snippet:

- **Free, no setup:** the built-in reader, for HTML and text-based PDFs
  ([LiteParse](docs/services.md#reading-pdfs-with-liteparse-optional),
  optional, for PDFs with complex tables or columns).
- **Self-hosted, free:** [Firecrawl](docs/services.md#3-add-firecrawl-optional).
- **Hosted API, paid, needs an API key:** Firecrawl, Exa or Tavily.
- **None:** claims are checked against search snippets only.

### When a search fails

If a search is refused or finds nothing on the subject, the model suggests up
to three URLs and drsh keeps only the pages that load
([details](docs/configuration.md#when-search-fails)). If a run is cut short,
`--resume` runs only the searches that failed or never finished.

## Models

`drsh setup model` lists OpenRouter, OpenAI, Anthropic and other compatible
providers (from [Catwalk](https://github.com/charmbracelet/catwalk)'s catalog),
your Claude subscription through Claude Code,
[Ollama](https://drsh.app/docs/ollama/), and a custom endpoint for any other
[local model server](https://drsh.app/docs/local-models/). With a local model,
web searches and page downloads still leave your machine.

The default, `openrouter/free`, costs nothing and picks a free model per
request, so every report records which model answered.
[OpenRouter's free models](https://openrouter.ai/docs/api_reference/limits) are
capped at 20 requests a minute and 50 a day, or 1,000 a day after buying 10
credits (checked December 2026). The planned steps of a run with web search,
including every recheck and one repair pass, take at most 17 model requests —
about 2 to 3 runs a day at the 50-request cap. A run can go over that: each
failed search adds one (the model then suggests pages), and retries,
[report images](docs/usage.md#report-images) and more sub-topics add others.
`drsh doctor` shows how many free requests your OpenRouter key has left today.

## Common commands

```bash
drsh                                     # ask on the start screen, one run after another
drsh -p "question" --mode deep          # quick | standard | deep (all fact-checked)
drsh -p "question" --mode instant       # one search, one answer, not fact-checked
drsh -p "question" --topics 3           # exactly 3 sub-topics (default: the planner decides)
drsh -p "question" --no-follow-ups      # skip the follow-up searches
drsh -p "question" --format brief       # standard | brief | detailed | table
drsh -p "question" --output report.md   # also save to a file
drsh -p "question" --silent             # just the report
drsh -p "question" --jsonl              # machine-readable events
drsh serve                               # launch and audit runs in the browser
drsh serve reports/<run>/<run>.json      # open a finished run in the browser
drsh --resume reports/<run>.partial.json # continue an interrupted run
drsh view reports/<run>/<run>.json       # its report, printed in the terminal, offline
drsh reshape reports/<run>/<run>.json --format brief  # its report in another shape, in one model call
drsh export reports/<run>/<run>.json     # its Markdown and PDF made again, offline
drsh audit reports/<run>/<run>.json      # its fact-check claim by claim, offline
drsh list                                # past runs
drsh delete reports/<run>/<run>.json     # delete a run and its files, or a stopped run's checkpoint
drsh kb search "words"                   # sources saved runs kept (also: kb check, kb list, kb show)
drsh setup                               # set up the model, search and page extraction
drsh setup search                        # change only the search (or: model, scraper)
drsh doctor                              # check model, key, search
drsh config                              # the settings in effect and where they come from, offline
drsh update                              # install the latest release
```

Every flag, key and export option is in the
[CLI usage reference](https://drsh.app/docs/usage/).

## Use it from an agent

The repo ships an [Agent Skill](skills/deep-research/SKILL.md) that teaches a
coding agent to run `drsh`, wait for the result and report the answer with its
sources. It looks for an earlier run of the question first. Install the `drsh`
binary before the skill.

Claude Code (see the guide to
[deep research in Claude Code](https://drsh.app/docs/claude-code/)):

```
/plugin install deep-research --marketplace juanhuttemann/deep-research
```

Codex, Cursor, Gemini CLI, OpenCode and other agents that read Agent
Skills (and Claude Code too):

```sh
npx skills add juanhuttemann/deep-research
```

Or copy `skills/deep-research/` into the agent's skills directory.

[Pi](https://pi.dev) has a native extension with live progress, plan review
and follow-up questions in Pi's own dialogs. By default it uses the model you
use in Pi, so drsh needs no model setup of its own:

```sh
pi install npm:@juanhuttemann/pi-deep-research
```

See the [Pi extension's README](integrations/pi/README.md).

## Configuration

`drsh setup` saves everything in `~/.config/deep-research/`
(`$DEEP_RESEARCH_CONFIG_DIR` when set): keys in `auth.json`, readable only by
you, the model in `model.json`, the rest in `config.yaml`.

Environment variables override what setup saved, for CI and one-off runs:

```bash
OPENAI_MODEL=deepseek/deepseek-v4.1-flash drsh -p "question"
```

Timeouts, retries, spending caps, concurrency and every variable are in the
[configuration reference](https://drsh.app/docs/configuration/).

## Documentation

- [Install the drsh deep research CLI](https://drsh.app/docs/getting-started/)
- [Deep research in Claude Code with drsh](https://drsh.app/docs/claude-code/)
- [Run deep research with local models](https://drsh.app/docs/local-models/)
- [Run deep research locally with Ollama](https://drsh.app/docs/ollama/)
- [CLI usage: every command and flag](https://drsh.app/docs/usage/)
- [Configuration: files, variables and defaults](https://drsh.app/docs/configuration/)
- [Search and scraping: SearXNG, Firecrawl and hosted APIs](https://drsh.app/docs/services/)
- [Architecture: how a run works](https://drsh.app/docs/architecture/)
- [How drsh fact-checks AI research](https://drsh.app/docs/fact-checking/)

## Development

```bash
make verify   # fmt, vet, lint, deadcode, go test -race — the gate
make tools    # installs the lint binaries
```

Conventions, test style and the rules a change has to respect are in
[CONTRIBUTING.md](CONTRIBUTING.md) and [docs/architecture.md](docs/architecture.md);
cutting a release is [RELEASING.md](RELEASING.md). Notable changes are
recorded in [CHANGELOG.md](CHANGELOG.md).

## License

MIT. See [LICENSE](LICENSE).
