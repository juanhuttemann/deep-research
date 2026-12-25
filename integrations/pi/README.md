# @juanhuttemann/pi-deep-research

drsh is a free, open-source deep research CLI that checks claims against the
pages it read and saves a cited report. This extension runs it inside
[Pi](https://pi.dev): review the plan, watch it work, ask follow-ups, and
search what your earlier research found.

![Deep research for Pi: you ask, you approve the settings and the plan, or refine it in words, sub-agents search and read in parallel, the fact-check judges each claim against the pages, and Pi answers with citations, on Pi’s own model by default. Saved runs form a knowledge base that research_kb searches; a new run tries the pages you tick again, live](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-cover.png)

## Install

```sh
pi install npm:@juanhuttemann/pi-deep-research
```

The research is done by [drsh](https://github.com/juanhuttemann/deep-research),
on Pi's own model by default. If `drsh` is missing, the extension
offers to install it, or install it yourself:

```sh
# Linux, macOS, WSL2
curl -fsSL https://drsh.app/install.sh | bash
# Windows (PowerShell)
iex (irm https://drsh.app/install.ps1)
```

It needs drsh 0.30.0 or newer, 0.44.0 to search earlier runs or read their
pages again, 0.46.0 to refine a plan, 0.56.0 to reshape a report (0.66.0 by
PDF pages), and 0.63.0 to cap a run's spending.

## Use

Ask Pi to research something, or run `/research question`. A run Pi
starts for a quick lookup skips steps 1 and 2: see
[When the agent asks first](#when-the-agent-asks-first).

1. **Settings.** Confirm the question, the depth and the model. Choices the
   agent made are marked `· agent`. Esc stops here, with nothing spent.

   ![The settings screen: a Start button, then the question in bold, then depth, sub-topics, pages per topic, follow-ups, format, words, pages, tables, images, clarify, concurrency, effort, max tokens, max cost and the model, with the help for depth under the list](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research-settings.png)

2. **Questions and plan.** Answer the clarifying questions, if any, then
   run, refine (say in words what to change), edit or cancel the plan. It lists earlier runs of the same question.

   ![The plan review: the change asked for shown as refined: cover quantized models too, then three sub-topics, each with its search, the last one added by that change, and a Run this plan button above Refine, Edit sub-topics and Cancel](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research-plan.png)

3. **Run.** It takes minutes and many model calls. A run Pi started is
   drawn in its tool call's row, its stage on Pi's working line; a
   `/research` run above the editor. Esc stops a run Pi started,
   `/research-stop` any run; `/research-resume` continues it.

   ![A research run in Pi: the three planned sub-topics searched, one follow-up search done and two running, and the searches, pages and sources so far](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research.png)

4. **Result.** The card shows confidence, then previews up to three supported
   claims followed by up to three unconfirmed claims. The card breaks down insufficient claims by cause, including
   unavailable checks and quotes missing from the cited page. Ctrl+O shows
   every supported claim, followed by every unconfirmed claim with its saved reason. Pi answers from the report, with its
   citations.

   ![The result of a run: complete, confidence medium, 32 claims supported, 2 contradicted and 1 insufficient, with three supported claims previewed, then the three unconfirmed ones and a blocked recommendation, the PDF's page count and the tokens used](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research-result.png)

Flags skip the settings screen: `/research --mode quick --domains a.com question`.
The instant depth, for a fast lookup, skips the plan review and the
fact-check. With no UI (print or JSON mode) a run the agent starts goes
unattended.

The agent sizes the run to the request: a single fact, figure, date,
version or definition runs `instant`, a short answer from a few pages
`quick`, and a question with several sides to weigh your default depth.
It may pick a depth lighter than your default on its own, a heavier one
(`deep` included) only when you ask, and a depth or setting you name always
wins. When it answers from an instant run it says the answer is not
fact-checked. The depth's help says what a run does at each depth.

| Command | What it does |
| --- | --- |
| `/research [flags] question` | Runs a research. |
| `/research-stop` | Stops the run. |
| `/research-resume [checkpoint]` | Continues a stopped, failed or incomplete run: the session's last one, or one you pick from a list ([below](#resuming-a-stopped-run)). |
| `/research-reshape [flags] [run.json]` | Writes a finished report again in another format or length ([below](#reshaping-a-report)). |
| `/research-model` | Picks the model runs use: Pi's current one (the default), another of Pi's, or drsh's own. |
| `/research-confirm` | Picks when a run the agent starts asks you first. |
| `/research-kb [flags] query` | Searches what earlier runs saved ([filters](#earlier-research)). Also `show <id>` and `check <question>`. |
| `/research-doctor` | Checks the model, search and the scraper. |

## Spending caps

A cap stops a run's model calls once it is reached, and the run delivers what
it gathered, marked incomplete. Set one for a run in any of these ways:

- the **max tokens** and **max cost** rows of the settings screen. Enter
  changes one; empty or `0` goes back to the cap in drsh's `config.yaml`,
  which the row shows;
- `/research --max-tokens 40000 --max-cost-usd 0.50 question`;
- asking Pi for it: "research X with at most 40000 tokens".

A cap covers the clarifying questions, the plan, changes to it and the run. A
run resumed in the session that started it keeps its caps; one from another
session goes by your configured caps.

**The dollar cap cannot stop a run on one of Pi's models**, the default: drsh
does not know their price. Use max tokens there. The settings screen, the run's
view and Pi's answer say so. On drsh's own model (`/research-model`) it works
when drsh knows the model's price.

## Resuming a stopped run

`/research-resume` continues the session's last run when it was stopped,
failed or incomplete. When there is nothing to resume in the session (a new
one, or its last run finished), it lists the stopped runs saved by any
session, newest first, with when each was last saved and its question. Type
to filter, Enter resumes one, Esc closes the list. A run from another session
resumes on your default research model.

The list can include a run still going in another Pi session; picking it
fails with "checkpoint is in use by an active run" and leaves that run alone.
`/research-resume <checkpoint>` resumes a checkpoint by its path.

## Reshaping a report

A finished report can be written again in another format, length or table
amount, in one model call. Nothing is searched or fact-checked again: the
verdicts, sources and confidence stay the run's.

- Ask Pi: "make that report brief", "as a 10-page PDF", "with no tables".
- `/research-reshape` picks each part from a list, starting on the report's
  own. Flags skip the lists: `/research-reshape --format brief --tables none`.
  They are `--format`, `--words` or `--pages` (not both), `--tables` and
  `--effort`.

It reshapes the session's last report, or the run whose `.json` path you give.
The new `.md`, `.pdf` and `.json` are saved beside the run, which is not
changed, and follow-up questions then go to the new report. `/research-stop`
stops it. It is written on your `/research-model` choice; if the agent names
another model, Pi asks you first. Instant runs cannot be reshaped.

## When the agent asks first

On its first research call in an interactive session, Pi's agent asks
when you want to see the settings screen and the plan review first:

- **Always ask me:** before every run (the plan review is skipped at
  instant, as always).
- **Only ask for big research** (the default): instant and quick runs just
  start; standard and deep runs ask first.
- **Don't ask me:** runs just start, subject to the exceptions below.

Your choice is saved immediately and holds for every session. Closing the
first picker cancels that run. Change it any time with the **ask before
running** row below the model on an agent's settings screen, using the
arrows or Enter. Changes there save immediately for future agent runs.
Pi's footer says what the agent's research does now (`always asks first`,
`asks if standard/deep` or `starts without asking`) and the command that
changes it, `/research-confirm`. The exceptions below apply to all three
choices, and the picker lists them.
You can also ask Pi in chat with an explicit request such as “Open the
research confirmation picker” or “Change my research approval preference”.
The `research_confirm` tool opens the picker once for that request, and
only your selection changes the setting. For other or ambiguous wording,
use `/research-confirm` directly. Print and JSON sessions never show the
picker or change the preference.

A run that starts without asking shows its plan above the editor as it
starts. Esc or `/research-stop` stops it, as any run. Its clarifying
scope questions go to the agent, which answers them from the conversation
or asks you there. The agent continues research with those answers, or
an empty answers list if suitable. The approval picker only opens for an
explicit request to change the preference (or when setting it up for the
first time). When the agent continues the same question with answers, the
clarifier's spending counts toward the run's totals and spending caps,
including in print and JSON sessions. The agent is told the run started
without asking, and at which depth and settings. The plan and the agent's
result tell you how to change confirmation with `/research-confirm`.

The settings screen still comes first, whatever you picked, when the run:

- reads pages from earlier runs again (you approve each one there);
- uses a model the agent named that is not your `/research-model` choice;
- goes deeper than your default depth;
- has a spending cap the agent set above the one you configured (or your drsh
  is too old to say what you configured).

`/research` always shows the settings screen. If you ask the agent to skip
the settings screen or the plan review for a run, it can do that for that
one run.

## Earlier research

- **Before a new run**, Pi is told to look for an earlier one that covers
  the question, and to ask whether to use it or research afresh.
- **Ask about saved research** ("what did I find about X?"). Pi searches the
  saved runs offline; results are named `r1`, `r2`, …
- **Narrow that search** to some sites, to sources a report cites, or to those
  saved with the page's text: ask Pi for it, or put the flags before the
  words, as in `/research-kb --domains go.dev,github.com --cited --full-text
  generics`. A source must pass every filter given. Needs drsh 0.75.0 or newer.
- **Ask a follow-up**, and Pi answers from the pages a run read. These
  answers are not fact-checked.
- **Read pages again**: "research X again, revisit r1 and r3". You approve
  the pages on the settings screen (so not in print or JSON mode), and the
  result says how each went.

Saved text is what a page said when the run read it.

## Search

drsh's search settings apply: SearXNG needs no setup, and Exa, Tavily, Brave
and Firecrawl use their keys from `drsh setup`; your own degoog or OpenSERP works too. Public SearXNG instances often
refuse searches, so where drsh has no search of its own, the extension
offers to have Pi set up a local one in Docker or Podman
([guide](https://github.com/juanhuttemann/deep-research/blob/main/docs/services.md)).
"Don't ask again" stops the offer before runs; `/research-doctor` still
makes it.

If your own SearXNG is running but its search engines refuse it (CAPTCHA, too
many requests), the extension names them and asks before the run: cancel, run
anyway, or change the search engine (`drsh setup search` in a terminal).
"Don't ask again" stops this question too.

drsh's built-in page reader reads HTML and text-based PDFs with nothing to
install. For PDFs with complex tables or columns, drsh can use
[LiteParse](https://github.com/juanhuttemann/deep-research/blob/main/docs/services.md#reading-pdfs-with-liteparse-optional)
instead: install it and set `liteparse_path` in drsh's `config.yaml`.

Ask Pi whether any of this is set up ("is LiteParse set up for PDFs?"): its
`research_doctor` tool runs the check `/research-doctor` does and points Pi
at the guide for your drsh. It only reports, and changes nothing.

## Files

Each finished run saves its report as `.md` and `.pdf` and, beside them,
a `.json` with every claim, its verdict and the page text it was checked
against; the research tool's result lists their paths. Runs are saved in
`~/.cache/deep-research-pi/runs/` (your system's cache folder), never in
your project. Set `DEEP_RESEARCH_PI_RUNS` to keep them in
a folder the system will not clear, and `DRSH_BIN` to use another `drsh`.
Your research confirmation choice is saved apart from the runs, in
`~/.config/deep-research-pi/ask-first.json` (your system's config folder),
so moving the runs or clearing the cache keeps it.

## How it reaches the model

Each call starts an endpoint on `127.0.0.1`, open only to that call's
random token, where Pi's model answers drsh. The usage counts in Pi's
session totals. With a Pi model, drsh needs no key of its own.

On drsh's own configured model (`/research-model`) Pi counts nothing: the
run's card shows the tokens drsh counted and, when drsh knows the model's
price, the estimated cost.

## Development

```sh
npm ci
npm run typecheck
DRSH_BIN=/path/to/drsh npm test   # bridge tests run that drsh offline
```

`make pi`, from the repo root, builds drsh and runs all three. To try a
clone: `pi install ./integrations/pi`.

Optional report illustrations are available with `/research --images on <question>`
or the research tool's `images` setting. The selected research model must
accept pixel input and pass drsh's vision probe. The PDF embeds approved
licensed images; keep the Markdown's adjacent asset folder when moving it.
Images are off by default.
