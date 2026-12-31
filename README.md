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
drsh demo                                       # inspect a sample report, offline (no key)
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

[Website](https://drsh.app/) · [Install](#quick-install) · [See a run](#what-a-run-looks-like) · [20-run fact-check test](https://drsh.app/examples/fact-check-test/) · [10-run default trial](https://drsh.app/examples/default-setup-trial/) · [Example report](https://drsh.app/examples/moe/) · [Use it from an agent](#use-it-from-an-agent) · [Documentation](#documentation)

![How a drsh deep research run works across terminal, browser, Pi, MCP and skill: four stages — Plan splits the question into 1–6 sub-topics you can clarify and refine, Research reads pages in parallel with up to 3 follow-ups and analyzes them to extract claims, a focal Fact-check gate marks claims supported, partial or contradicted so only supported claims back the cited Markdown, PDF and JSON Report, and saved runs loop back through drsh kb search offline and --revisit live page rereads](docs/images/pipeline.svg)

- **Free by default.** It uses OpenRouter's free models and public web search
  out of the box, so a free OpenRouter key is all it needs.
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
and verify its checksum (`drsh update` installs newer ones). The Windows
installer adds its folder to your user `PATH`; on Unix, `install.sh` leaves
shell files alone unless you pass `DEEP_RESEARCH_MODIFY_PATH=1` (delete the
`# Added by the drsh installer` block to undo).

With a package manager:

```sh
brew install juanhuttemann/tap/drsh        # Homebrew, macOS and Linux
# Debian, Ubuntu (arm64: drsh_linux_arm64.deb)
curl -fLO https://github.com/juanhuttemann/deep-research/releases/latest/download/drsh_linux_amd64.deb && sudo dpkg -i drsh_linux_amd64.deb
# Fedora, RHEL (arm64: drsh_linux_arm64.rpm)
sudo dnf install https://github.com/juanhuttemann/deep-research/releases/latest/download/drsh_linux_amd64.rpm
```

`drsh update` leaves these to their package manager and prints the command
that upgrades them. There is no apt or yum repository: install the newer file. For openSUSE see
the [usage reference](https://drsh.app/docs/usage/#update).

From source (Go 1.27+): `git clone https://github.com/juanhuttemann/deep-research.git && cd deep-research && make build`
(builds `./drsh`). On Windows, the live terminal UI needs Windows 10+ in
Windows Terminal or a console window; in Git Bash (`mintty`), runs log one line
per event and `drsh serve` shows live progress in the browser.

## Quick start

Try a bundled sample report first, offline and with no API key:

```bash
drsh demo            # read the sample report in your terminal
drsh demo --audit    # inspect its fact-check claim by claim
drsh demo --serve    # open it in your browser
```

To run live questions:

```bash
drsh setup
drsh -p "Can AI agents do real software engineering work yet?"
```

`drsh setup` asks for a model, a web search and a page reader, and saves
nothing until you confirm. A free OpenRouter key (no card) is at
<https://openrouter.ai/keys> ([50 requests/day and 20/min](https://openrouter.ai/docs/api_reference/limits),
or 1,000/day after buying 10 credits — about 2 to 3 runs/day at the
17-request planned maximum of a quick or standard run, fewer with failed
searches or retries); free
no-card keys from [NVIDIA NIM](https://build.nvidia.com) and
[Google AI Studio](https://aistudio.google.com/apikey) also work, directly or
as automatic backups via [`model_fallback`](#models). The default
[search](#search) works out of the box using public search instances, whose
operators can see your queries; to avoid third-party instances,
[self-host SearXNG, degoog or OpenSERP](https://drsh.app/docs/services/)
(they still query upstream search engines).

Something off? `drsh doctor` checks the model, search, and what reads pages and PDFs.

## What a run looks like

![drsh's start screen set to quick depth, then the brief sizing a question about mixture-of-experts LLMs to two sub-topics, a change asked for in words (compare with quantization too) that brings it to three, the research with its follow-up searches, the fact-check with a row for each of its calls, the report's answer, with its sources, and a table comparing routing, serving optimizations and quantization, and drsh kb search finding the run's sources](demo.gif)

In the terminal:

1. **Start screen** (bare `drsh`): enter a question; `/mode`, `/topics`,
   `/format`, `/pages`, `/images` adjust settings.
2. **Clarifying questions** (when ambiguous): up to three, all skippable.
3. **Research brief**: review the planned sub-topics, edit them in plain words
   (`p`) or directly, adjust depth (`d`), follow-ups (`f`), format (`t`) or
   images (`i`), then press Enter to launch.
4. **Live view** & **Report**: watch sub-topics, reads and model calls live;
   finished reports are saved to `reports/` as `.md`, `.pdf` and `.json`, with
   the answer, reasoning, limits, fact-check counts and source provenance.

Read the [20-run fact-check test](https://drsh.app/examples/fact-check-test/) (20 public runs, 28 flagged items: 0 real catches, 7 minor catches, 4 unclear, 17 false alarms; AI-drafted labels approved by the author; full page text removed from published JSONs), [what the fact-check missed](https://drsh.app/examples/copilot-55-percent/) on GitHub Copilot's 55% claim, or a [sample report on MoE models](https://drsh.app/examples/moe/).

Late failures still save partial findings marked incomplete; empty searches are
flagged at the top. Full reference: [CLI usage](https://drsh.app/docs/usage/).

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

The same configured model writes the analysis, checks claims against bounded
excerpts of the fetched pages, and writes the report in separate calls (with
`openrouter/free` or `model_fallback`, calls in one run can be answered by
different models or providers). To have another model check, set
[`models.fact_check`](docs/configuration.md#a-model-for-one-phase). For non-computed
`supported` claims, code verifies each quoted passage in the stored page or
snippet text; computed figures are checked in code. Only `supported` claims
back the `Answer` section, blocked conclusions may be rewritten once, and all
verdicts stay in `.json` and `drsh audit` (`--mode instant` skips checking).

Limits: a verbatim quote may not entail the claim, evidence can sit outside
excerpts, and report prose outside `Answer` is instructed—not forced—to omit
failed claims. Full details, verdict rules and failure modes are in
[How drsh fact-checks AI research](https://drsh.app/docs/fact-checking/).
On the 30-case frozen checker replay (`deepseek/deepseek-v4.1-flash-1214`,
[results](https://drsh.app/docs/evaluation/#results-fact-checker-replay-30-frozen-cases)),
0/51 unsupported claims were wrongly accepted and 0/162 supported claims were
wrongly rejected, but that small dev set is not general accuracy: live runs had
false alarms it did not show
([v0.87.0 20-run test](https://drsh.app/examples/fact-check-test/)). In a
20-question cross-model evaluation on `drsh 0.93.0` (`deepseek/deepseek-v4.1-flash-1214`
reviewed by `google/gemini-4-neon`, 18/20 complete), the reviewer disagreed on
1/99 kept claims (1.0%) and 0/3 blocked statements (0.0%), while 40.0%
approved-statement disagreement matched its 40.0% calibration baseline on
human-labelled cases
([full results and JSONs](https://drsh.app/examples/cross-model-eval/)). In a
10-run clean default-setup trial on `drsh 0.93.0` (`openrouter/free` + public
web search, `--mode standard`), 10/10 runs completed in 3.9–15.5 minutes
(140 citations, 64/64 claims supported;
[results and JSONs](https://drsh.app/examples/default-setup-trial/)).

## Knowledge base

Every saved run stays searchable, offline, with no key and no model:

```bash
drsh kb check "question"     # did I research this same question before?
drsh kb search "words"       # find the sources my runs kept
drsh kb list                 # every run saved in the reports folder
drsh kb domains              # which sites my runs could not read, and what may help
drsh kb show "CAPTURE_ID"    # one source: its saved text, quotes and verdicts
drsh -p "question" --revisit "CAPTURE_ID"   # try that page again, live, in a new run
```

Nothing an earlier run saved reaches a new run's model. `--revisit` reads the
page again as it is now. More in the
[knowledge base reference](https://drsh.app/docs/usage/#kb).

## Search

`drsh setup search` chooses the search backend (and `drsh setup scraper`
chooses what extracts full page text — built-in HTML/PDF reader by default,
optional [LiteParse](docs/services.md#reading-pdfs-with-liteparse-optional),
[Firecrawl](docs/services.md#3-add-firecrawl-optional), Exa, Tavily or snippets
only):

- **Free, no setup (default):** works out of the box across public search
  instances (public SearXNG with automatic fallback to public
  [degoog](https://github.com/degoog-org/degoog); `search_fallback: off`
  disables fallback). Third parties see the queries.
- **Self-hosted, free (optional, for privacy):** local SearXNG in Docker (setup
  writes the compose files), your own SearXNG,
  [degoog](docs/services.md#using-degoog-instead-of-searxng), or
  [OpenSERP](docs/services.md#using-openserp-instead-of-searxng).
- **Hosted API (key required):** [Exa](https://exa.ai), [Tavily](https://tavily.com)
  (both return page text), or [Brave](https://brave.com/search/api/) (snippets only).
- **No search:** the model suggests URLs and drsh fetches them.

If a search is refused or empty, the model suggests up to three URLs and drsh
keeps the pages that load ([details](docs/configuration.md#when-search-fails));
`--resume` retries only failed searches. Full setup:
[search and scraping guide](https://drsh.app/docs/services/).

## Models

`drsh setup model` lists OpenRouter, NVIDIA NIM, Google AI Studio, OpenAI,
Anthropic and other compatible providers (from
[Catwalk](https://github.com/charmbracelet/catwalk)'s catalog),
your Claude subscription through Claude Code,
[Ollama](https://drsh.app/docs/ollama/), and a custom endpoint for any other
[local model server](https://drsh.app/docs/local-models/).

- **Free default (`openrouter/free`):** drsh selects from OpenRouter's live
  large-context `:free` models, bounds reasoning tokens so free reasoning
  models finish within timeout, fails over past upstream rate limits or stuck
  streams, and records which model answered.
  [OpenRouter's free tier](https://openrouter.ai/docs/api_reference/limits) is
  capped at 20 requests/min and 50/day (or 1,000/day after buying 10 credits,
  checked December 2026) — about 2 to 3 runs/day at the 17-request planned
  maximum of a quick or standard run, 19 in deep (retries, failed searches,
  [report images](docs/usage.md#report-images) and extra sub-topics add
  requests). `drsh doctor` shows how many free requests your key has left
  today.
- **Backup providers (`model_fallback`):** to keep running past a daily cap,
  rate limit or outage, store keys for backup providers with
  `drsh login --keep-model` (for example free keys for `nvidia` or
  `google-ai-studio`), which leaves your primary model as it is, and pick
  them in order in `drsh setup model`, or script it with
  `drsh setup model --fallback nvidia,google-ai-studio`
  ([details](docs/configuration.md#falling-back-to-another-model-provider)). Each key
  stays bound to its own endpoint.
- **A model per phase (`models.<phase>`):** plan on a cheap model, or have
  another provider's check the claims and give contradictions a second opinion
  ([details](docs/configuration.md#a-model-for-one-phase)).
- **Paid APIs, subscriptions and local servers:** pick any paid provider, your
  Claude subscription via Claude Code, Ollama, or another OpenAI-compatible
  local server (vLLM, LM Studio, llama.cpp). With a local model, web searches
  and page downloads still leave your machine.

## Common commands

```bash
drsh demo                                 # inspect a bundled sample report, offline (also --audit, --serve)
drsh                                      # interactive start screen
drsh -p "question" --mode deep            # quick | standard | deep (checked) | instant (unchecked)
drsh -p "question" --format brief         # standard | brief | detailed | table (--topics, --pages, --jsonl)
drsh serve [reports/<run>/<run>.json]     # launch or audit runs in the browser
drsh mcp                                  # serve research to an MCP client (Claude Desktop, Cursor, VS Code)
drsh --resume reports/<run>.partial.json  # continue an interrupted run (or --resume-latest)
drsh view reports/<run>/<run>.json        # print a saved report, offline (also --latest)
drsh audit reports/<run>/<run>.json       # inspect fact-check claims and quotes, offline
drsh verify reports/<run>/<run>.json      # check its quotes again, offline (--live reads the pages again)
drsh reshape reports/<run>/<run>.json --format brief  # rewrite a saved report in one call
drsh export reports/<run>/<run>.json      # regenerate Markdown and PDF, offline
drsh kb search "words"                    # search saved sources offline (kb check, kb list, kb show, kb domains)
drsh list                                 # list past runs (drsh delete removes one)
drsh setup                                # configure model, search and scraper (drsh doctor checks them)
drsh config                               # show effective settings and sources, offline
drsh update                               # install the latest release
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

### MCP server

`drsh mcp` gives any MCP client (Claude Desktop, Cursor, Windsurf, VS Code,
Goose, Zed) tools to run fact-checked research, ask about finished runs and
search their saved sources offline. Run `drsh setup` first, then add it to the
client's configuration:

```json
{"mcpServers": {"drsh": {"command": "drsh", "args": ["mcp"]}}}
```

Runs go on in the background while the agent works, and are kept in
`~/.deep-research/runs`. `--max-tokens` and `--max-cost-usd` cap what the
agent can spend. The [usage reference](https://drsh.app/docs/usage/#mcp) lists
the tools and other clients' setup.

### Pi

[Pi](https://pi.dev) has a native extension with live progress, plan review
and follow-up questions in Pi's own dialogs. By default it uses the model you
use in Pi, so drsh needs no model setup of its own:

```sh
pi install npm:@juanhuttemann/pi-deep-research
```

See the [Pi setup guide](https://drsh.app/docs/pi/) or the
[Pi extension's README](integrations/pi/README.md).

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
- [Deep research in Pi with drsh](https://drsh.app/docs/pi/)
- [Run deep research with local models](https://drsh.app/docs/local-models/)
- [Run deep research locally with Ollama](https://drsh.app/docs/ollama/)
- [CLI usage: every command and flag](https://drsh.app/docs/usage/)
- [Configuration: files, variables and defaults](https://drsh.app/docs/configuration/)
- [Search and scraping: public, self-hosted and hosted APIs](https://drsh.app/docs/services/)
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
