# Deep research in Pi with drsh

`@juanhuttemann/pi-deep-research` is the official [Pi](https://pi.dev)
extension for drsh. Ask Pi a research question or run `/research` and drsh
plans sub-topics, reads the web in parallel, checks every claim against the
pages it read, and saves a cited report in Markdown, PDF and JSON.

By default, runs use Pi's own active model—no separate model API key is needed,
and token usage stays in Pi's session totals.

## Install

In a terminal, install the package with Pi's package manager
([npm](https://www.npmjs.com/package/@juanhuttemann/pi-deep-research)):

```sh
pi install npm:@juanhuttemann/pi-deep-research
```

The extension runs the `drsh` CLI binary under the hood. If `drsh` is not
installed yet, the extension offers to install it for you, or you can install
it directly:

```sh
# Linux, macOS, WSL2
curl -fsSL https://drsh.app/install.sh | bash
# Windows (PowerShell)
iex (irm https://drsh.app/install.ps1)
```

## Why use drsh inside Pi

- **Uses Pi's model by default:** no separate model setup required. Use
  `/research-model` to switch to another Pi model or drsh's own configured
  model.
- **Fact-checks claims against read pages:** checked runs verify quotes against
  saved page text, mark contradicted or unconfirmed claims, and keep a full
  offline audit (`/research-audit`). See
  [how drsh fact-checks AI research](fact-checking.md).
- **Interactive plan review:** confirm settings, answer clarifying questions,
  and refine planned sub-topics in plain words before searching begins.
- **Live browser view:** run `/research-watch` to follow searches live or open
  any saved report and its claim audit in `drsh serve`.
- **Offline knowledge base:** saved runs stay searchable without calling a
  model (`/research-kb`), Pi checks earlier runs before starting a duplicate
  search, and `--revisit` reads selected saved pages again live.

## How a run works

Ask Pi in chat ("research how mixture-of-experts models cut inference cost") or
run `/research question`:

1. **Settings:** confirm the question, depth (`instant`, `quick`, `standard` or
   `deep`), output length, spending caps and model. Pass flags like
   `/research --mode quick --pages 8 question` to skip the settings screen.
2. **Questions and plan:** answer any clarifying questions, then run, refine in
   words, edit sub-topics or cancel. Earlier runs of the same question appear
   here.
3. **Run:** sub-agents search and read pages in parallel while Pi shows live
   progress, token counts and estimated cost. Press `Esc` or run
   `/research-stop` to stop early; `/research-resume` picks up from the
   checkpoint.
4. **Result and follow-ups:** Pi displays confidence, supported and unconfirmed
   claims, and answers from the cited report. Ask follow-up questions from the
   pages already read, reshape the report into another format or length
   (`/research-reshape`), or inspect every verdict offline (`/research-audit`).

On the first agent-started research call, Pi asks whether to prompt before
every run, only before `standard`/`deep` runs (default), or not at all. Change
this anytime with `/research-confirm`.

## Common commands

| Command | What it does |
| --- | --- |
| `/research [flags] question` | Start a new research run (flags skip the settings screen). |
| `/research-watch [path]` | Open a live run or a saved report in the browser (`/research-watch stop` closes servers). |
| `/research-audit [flags] [path]` | Inspect every claim verdict, quote and source offline. |
| `/research-kb [flags] [query]` | Search saved sources offline, or list saved runs with `/research-kb list`. |
| `/research-reshape [flags] [path]` | Rewrite a finished report in another format, length or table style. |
| `/research-resume [checkpoint]` | Continue a stopped, failed or incomplete run. |
| `/research-stop` | Stop the active run. |
| `/research-delete [path]` | Delete a finished run or discard a checkpoint after confirmation. |
| `/research-model` | Choose Pi's current model, another Pi model or drsh's own model. |
| `/research-confirm` | Choose when agent-started runs ask before starting. |
| `/research-doctor` | Check the model, search backend and page/PDF readers. |

For every flag, tool parameter, spending-cap rule and version requirement, see
the [Pi extension README](../integrations/pi/README.md).

## Search and PDF reading

The extension uses drsh's search and scraper settings. Public web search works
out of the box with no key, though public SearXNG instances can rate-limit
queries. When drsh has no dedicated search configured, the extension can help
set up a local SearXNG container in Docker or Podman, or you can configure
degoog, OpenSERP, Exa, Tavily or Brave with `drsh setup search`. See the
[search and scraping guide](services.md).

HTML and text-based PDFs are read with drsh's built-in reader. For PDFs with
complex tables or multi-column layouts, install LiteParse and configure
`liteparse_path` in `config.yaml` (see [configuration](configuration.md)).

## Common problems

**Public searches are rate-limited or empty.** Run `/research-doctor` to check
which engines are responding, or configure self-hosted SearXNG or a hosted
search key (`drsh setup search`).

**Dollar spending cap is ignored on a subscription or local model.** Dollar
caps (`--max-cost-usd`) require known per-token pricing. For subscription
logins or local models, set a token cap (`--max-tokens`) instead.

**A newer command or flag says drsh is too old.** Update the CLI binary with
`drsh update`.

**Where runs are saved.** Finished reports (`.md`, `.pdf`, `.json`) are saved
under `~/.cache/deep-research-pi/runs/`, never inside your project folder. Set
`DEEP_RESEARCH_PI_RUNS` to keep them in another directory.

## Other agents

Use drsh in [Claude Code](claude-code.md), via its [MCP server](usage.md#mcp)
(`drsh mcp` for Claude Desktop, Cursor, Windsurf, VS Code, Goose and Zed), or
with any agent supporting Agent Skills (`npx skills add juanhuttemann/deep-research`).
