# Deep research for Pi, with fact-checking and citations (drsh)

Official [Pi](https://pi.dev) extension for [drsh](https://drsh.app/docs/pi/),
a free, open-source deep research CLI. It uses Pi's own model by default to
plan sub-topics, read the web in parallel, check claims against the pages it
read, and save a cited Markdown, PDF and JSON report.

![Deep research for Pi, on Pi’s own model by default: four stages — ask and approve or refine the plan in words, parallel sub-agents search and read pages, a focal fact-check gate marks claims supported, partial or contradicted so only supported claims back the cited Markdown, PDF and JSON report, and saved runs loop back through research_kb offline search and live page revisits](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-cover.png)

- **Uses Pi's model by default:** no separate model API key needed, and usage
  counts in Pi's session totals.
- **Fact-checks claims against read pages:** verifies quotes against saved page
  text, marks contradicted or unconfirmed claims, and keeps an offline audit
  (`/research-audit`).
- **Interactive plan and live view:** review settings, refine the plan in plain
  words, and follow progress in Pi or in your browser (`/research-watch`).
- **Offline knowledge base:** search earlier runs without calling a model
  (`/research-kb`), ask follow-ups, or revisit saved pages live (`--revisit`).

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

Needs `drsh` 0.30.0 or newer; run `drsh update` for the latest features
([version requirements](#compatibility)).

## Use

Ask Pi to research something, or run `/research question`. A run Pi
starts for a quick lookup skips steps 1 and 2: see
[When the agent asks first](#when-the-agent-asks-first).

1. **Settings.** Confirm the question, the depth and the model. Choices the
   agent made are marked `· agent`. Esc stops here, with nothing spent.
   The screenshot shows `/research`. When Pi starts the run, the settings
   screen also shows **ask before running** below the model.

   ![The settings screen: a Start button, then the question in bold, then depth, sub-topics, pages per topic, follow-ups, format, words, pages, tables, images, clarify, concurrency, effort, max tokens, max cost and the model, with the help for depth under the list](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research-settings.png)

2. **Questions and plan.** Answer the clarifying questions, if any, then
   run, refine (say in words what to change), edit or cancel the plan. It lists earlier runs of the same question.

   ![The plan review: the change asked for shown as refined: cover quantized models too, then three sub-topics, each with its search, the last one added by that change, and a Run this plan button above Refine, Edit sub-topics and Cancel](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research-plan.png)

3. **Run.** It takes minutes and many model calls. A run Pi started is
   drawn in its tool call's row, its stage on Pi's working line; a
   `/research` run above the editor. Esc stops a run Pi started,
   `/research-stop` any run; `/research-resume` continues it.

   ![A research run in Pi: the four planned sub-topics searched, one follow-up search done and two running, then the searches, pages, sources and tokens so far with the estimated cost, and Watch in browser: /research-watch on the last line](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research.png)

4. **Result.** The card shows confidence, then previews up to three supported
   claims followed by up to three unconfirmed claims. The card breaks down insufficient claims by cause, including
   unavailable checks and quotes missing from the cited page. Ctrl+O shows
   every supported claim, followed by every unconfirmed claim with its saved reason.
   The card shows the PDF page count and, if you set `--pages`, the target.
   When images are enabled, it shows how many were approved and lists their
   captions, credits, licenses and files. Pi answers from the report, with its citations.

   ![The result of a run: complete, confidence medium, 32 claims supported, 2 contradicted and 1 insufficient, with three supported claims previewed, then the three unconfirmed ones and a blocked recommendation, the PDF's page count and the tokens used](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research-result.png)

Flags skip the settings screen: `/research --mode quick --domains a.com question`.

For a PDF of about 10 pages including citations, use `/research --pages 10 question`
or set the `deep_research` tool's `pages` parameter to `10`. The report can
be shorter if the checked evidence supports less. On the settings screen,
choosing a page count sets **words** to **auto**. Choosing a word count
sets **pages** to **auto**. Use only one length target per run.

For optional report illustrations, use `/research --images on question` or
set the `deep_research` tool's `images` parameter to `on`. Images are off by
default. Choose a depth other than `instant` and a research model that
accepts pixel input and passes drsh's vision probe. The PDF embeds approved
licensed images. Keep the Markdown's adjacent asset folder when moving it.

Use `/research --revisit r1,r2 --revisit r3 What changed?` to read saved pages
again. Repeat the flag, separate IDs with commas, or combine both. You can
mix session references from `/research-kb` with full or short capture IDs.
Choose up to ten pages and a depth other than `instant`.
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
| `/research-watch [run-folder or run.json]` | Opens a live run or a saved report in the browser ([below](#watching-in-the-browser)). `/research-watch stop` closes the servers. |
| `/research-resume [checkpoint]` | Continues a stopped, failed or incomplete run: the session's last one, or one you pick from a list ([below](#resuming-a-stopped-run)). |
| `/research-delete [path]` | Deletes a finished run or discards a stopped checkpoint after you confirm ([below](#deleting-a-run)). |
| `/research-reshape [flags] [run-folder or run.json]` | Writes a finished report again in another format or length: the session's last one, or one you pick from a list ([below](#reshaping-a-report)). |
| `/research-model` | Picks the model runs use: Pi's current one (the default), another of Pi's, or drsh's own. |
| `/research-confirm` | Picks when a run the agent starts asks you first. |
| `/research-kb [flags] [query]` | Searches what earlier runs saved ([filters](#earlier-research)), or lists and searches one run with `--run` or `--latest`. Also `show <id>`, `check <question>` and [`list`](#earlier-research). |
| `/research-audit [flags] [run-folder or run.json]` | Shows a finished run's fact-check: the session's last one, or one you pick from a list ([below](#auditing-a-report)). |
| `/research-doctor` | Checks the model, search and the scraper. |

## Deleting a run

With drsh 0.77.0 or newer, `/research-delete` opens a filterable list of the
newest 100 finished runs and the stopped checkpoints in Pi's runs folder.
Type to filter, select a row and check the path before confirming.

You can also pass a run folder or its `.json` file. A folder selects only
the finished report named after it. To discard a checkpoint by path, give
its `.partial.json` file explicitly. Quote paths with spaces, as in
`/research-delete "saved runs/clouds.partial.json"`.

Deleting a finished run removes its report and associated files. Discarding
a checkpoint ends the option to resume it. drsh refuses to delete a run
or checkpoint in use. After deletion, Pi clears any matching last run or
report in the session, including when you reopen it.

## Watching in the browser

Once a run's search has started, `/research-watch` opens it in your browser:
the whole run so far, then live, and its report, audit and downloads when it
ends. It works while Pi's agent waits on the run too. The run's view in Pi
shows the command, and the page's address once it is open. After a run,
`/research-watch` opens the session's last one, stopped and failed ones
included, while drsh still has its live events. Once those are gone, Pi opens
the session's last saved report. With neither, pick from the newest 100
finished runs in Pi's runs folder. Type to filter in the terminal. The list
includes reports that can't be reshaped.

To open a specific report, use `/research-watch path/to/run/` or give its
`.json` path, even while another run is going. Quote paths with spaces.
The page opens on that
report with its reading and audit views. For older runs, copy the path from
`/research-kb list`.

Pi starts a local `drsh serve` on a free port for live runs and a separate
one for each saved report, serving the reports folder it was saved in.
They stay up until `/research-watch stop` or the end of the Pi session (`/new`, `/resume`,
`/fork` and `/reload` end it too). Where no browser can be opened, as over
SSH, Pi shows the address; forward its port to open it from your computer.

For this, drsh copies each run's question and progress events to
`~/.deep-research/live`, readable by you only, and a later run deletes those
that ended over a day ago. To turn the copy and the command off, start Pi with
`DEEP_RESEARCH_LIVE_RUNS=false` in its environment; `live_runs: false` in
drsh's `config.yaml` does not. Live watching needs drsh 0.77.0 or newer.
Opening saved reports needs drsh 0.80.0 or newer.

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

On one of Pi's models, the default, the dollar cap goes by what Pi says each
call cost. This needs a `drsh` newer than 0.94.0 (`drsh update`).

**The dollar cap cannot stop a run on a model with no known price**, such as a
local one, or one a subscription pays for: a subscription sign-in in Pi, or the
`kimi-coding`, `opencode-go`, `zai` and `zai-coding-cn` providers. Use max
tokens there. The settings screen, the run's view and Pi's answer say so. On
drsh's own model (`/research-model`) it works when drsh knows the model's
price.

With a [`model_fallback`](https://github.com/juanhuttemann/deep-research/blob/main/docs/configuration.md#falling-back-to-another-model-provider)
backup that has no known price, the cap still counts the calls of a main model
that has one, but not those the backup answers. Max tokens counts both. The run's view starts the
warning but can cut it before the backup's name; Pi gets it whole, to pass on
with its answer.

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

Give a finished run folder or its `.json` path to `/research-reshape`, or as
`run` to `research_reshape` or `research_ask`. These and `/research-watch`
accept `reports/ice` and `reports/ice/` for
`reports/ice/ice.json`. The folder must contain that regular file.
Without a path, reshape uses the session's last report.
With neither, `/research-reshape` lists the finished reports of earlier
sessions, newest first, to pick one from: type to filter, Esc to cancel. Runs
that cannot be reshaped are left out, and only the newest 100 are checked. The
list needs drsh 0.76.0 or newer.
The new `.md`, `.pdf` and `.json` are saved beside the run, which is not
changed, and follow-up questions then go to the new report. `/research-stop`
stops it. It is written on your `/research-model` choice; if the agent names
another model, Pi asks you first. Instant runs cannot be reshaped.

## Auditing a report

`/research-audit` shows the fact-check of a finished run, from its saved
file. Nothing is searched and no model is called. It lists:

- the conclusions and recommendations that passed, and those blocked, with
  the reason;
- each claim's verdict, the checker's reason and its quotes, marked found or
  not in the saved text;
- each source: read in full, seen only as a search snippet or never fetched,
  and whether the report cites it;
- the further searches the analysis suggested.

Without a path it shows the session's last report or, when there is none,
lists the newest 100 finished reports to pick from. For another run, give its
folder or `.json` path, as `/research-kb list` prints it.
`--claims unconfirmed|supported` and `--sources cited|unread` shorten those
two lists: `/research-audit --claims unconfirmed reports/ice/`.

You can also ask Pi ("why was that recommendation blocked?"): its
`research_audit` tool reads the same audit. The audit joins the conversation,
so it counts toward the context of later turns. One over 40,000 characters is
cut, and says so.

The audit needs drsh 0.58.0 or newer, its filters 0.77.0 and the list of
reports 0.76.0.

## When the agent asks first

On the first research call in an interactive session, Pi asks when you want to
review settings and the plan before starting:

- **Always ask me:** show prompts before every run (instant runs still skip the
  plan review).
- **Only ask for big research** (default): start instant and quick runs
  automatically; prompt for standard and deep runs.
- **Don't ask me:** start runs automatically unless an exception below applies.

Your choice saves immediately across sessions, and closing the initial picker
cancels that run. Change it anytime with `/research-confirm`, the **ask before
running** row on an agent's settings screen, or by explicitly asking Pi to open
the confirmation picker (print and JSON modes never prompt). Pi's footer shows
the active mode (`always asks first`, `asks if standard/deep`, or `starts
without asking`).

Runs that start automatically show their plan above the editor; stop them with
`Esc` or `/research-stop`. Any clarifying questions go to the agent, which
answers from context or asks you in chat, and clarifier tokens count toward the
run's totals and spending caps.

The settings screen still opens first when a run:

- revisits pages from earlier runs (each page requires approval);
- uses a model other than your `/research-model` choice;
- runs deeper than your default depth;
- sets a spending cap above your configured limit (or your `drsh` is too old to
  report it).

`/research` always opens the settings screen, and you can ask the agent to skip
prompts for a single run.

## Earlier research

When a run records its model, Pi shows it in `research_kb` and `/research-kb`
list and check results, the plan review's earlier runs and the report pickers
for `/research-reshape`, `/research-watch` and `/research-audit`.

- **Before a new run**, Pi is told to look for an earlier one that covers
  the question, and to ask whether to use it or research afresh.
- **Ask about saved research** ("what did I find about X?"). Pi searches the
  saved runs offline; results are named `r1`, `r2`, …
- **Narrow that search** to some sites, to sources a report cites, or to those
  saved with the page's text: ask Pi for it, or put the flags before the
  words, as in `/research-kb --domains go.dev,github.com --cited --full-text
  generics`. A source must pass every filter given. Needs drsh 0.75.0 or newer.
- **List or search one finished run** with `--run <run-folder | run.json>` (or
  the `run` parameter of `research_kb` with `action: "search"`): omit the query
  to list the run's captures in citation order (up to 100, or set `limit` in
  `research_kb`), or add a query and
  filters to search only inside it. Quote paths with spaces, as in
  `/research-kb --run "saved runs/ice.json"`. Needs drsh 0.86.0 or newer.
  In place of a path, `--latest` (or `latest: true`) takes this session's last
  finished run, or the newest saved one when it has none, as in
  `/research-kb --latest --cited glacier`. Failed runs and reshaped reports are
  passed over.
- **List the runs themselves** ("what have I researched lately?"), from any
  session, with their dates, states and files, to ask about, reshape or resume
  one. `/research-kb list` takes `--state complete|failed|stopped` and
  `--limit N` (1–100, default 20) with drsh 0.76.0 or newer. To search for
  the word, type `/research-kb -- list`.
  With drsh 0.78.0 or newer, the list also accepts these filters together.
  `research_kb` with `action: "list"` takes the same options as parameters.
  - `--query TEXT` or `-q TEXT` matches every word in the title or question,
    ignoring case.
  - `--mode` selects `quick`, `standard`, `deep` or `instant`.
  - `--confidence` selects `high`, `medium`, `low`, `unchecked` (instant)
    or `unknown` (no confidence recorded).
  - `--blocked` selects runs with a conclusion or recommendation the
    fact-check did not approve. In the tool, set `blocked` to `true`.

  With an up-to-date drsh, `--model NAME` (tool parameter `model`) also
  matches any part of the saved model name, ignoring case. It leaves out
  runs without a recorded model. If drsh rejects the flag, run `drsh update`.

  For example, `/research-kb list -q "ice blue" --mode deep --confidence low --blocked`
  lists deep runs that match both words, have low confidence and have a
  blocked conclusion or recommendation.
- **Ask a follow-up**, and Pi answers from the pages a run read. These
  answers are not fact-checked.
- **Read pages again** with `/research --revisit r1,r3 What changed?`.
  Pi checks the IDs before starting. The plan lists the pages and the
  expanded result card shows how each read went. You can also ask the
  agent "research X again, revisit r1 and r3". You approve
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

## Compatibility

The extension needs `drsh` 0.30.0 or newer, plus newer releases for later
features: 0.44.0 to search earlier runs or revisit saved pages, 0.46.0 to
refine a plan, 0.56.0 to reshape a report (0.66.0 by PDF pages), 0.58.0 to
audit one, 0.63.0 to cap a run's spending (newer than 0.94.0 for dollar caps on
Pi models), 0.75.0 for knowledge base filters, 0.76.0 to list saved runs or
pick one from a list, 0.77.0 to watch a run in the browser or filter an audit,
0.78.0 for run list filters, 0.80.0 to open a saved report in the browser, and
0.86.0 for `--run` / `--latest` in `/research-kb`. Run `drsh update` to stay
current.

## Development

```sh
npm ci
npm run typecheck
DRSH_BIN=/path/to/drsh npm test   # bridge tests run that drsh offline
```

`make pi`, from the repo root, builds drsh and runs all three. To try a
clone: `pi install ./integrations/pi`.
