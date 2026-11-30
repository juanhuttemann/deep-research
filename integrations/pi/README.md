# @juanhuttemann/pi-deep-research

Ask [Pi](https://pi.dev) a research question and get a cited report, its
claims checked against the pages it read. Review the plan, watch it work,
ask follow-ups, and search what your earlier research found.

![Deep research for Pi: you ask, you approve the settings and the plan, sub-agents search and read in parallel, the fact-check judges each claim against the pages, and Pi answers with citations, on Pi’s own model by default. Saved runs form a knowledge base that research_kb searches; a new run tries the pages you tick again, live](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-cover.png)

It plans sub-topics, searches them in parallel, analyzes the evidence, and
checks the claims against the text of the pages it fetched (the instant
depth, for a fast lookup, skips the plan review and the fact-check). Pi's
own model answers the model calls by default, through Pi's sign-in; the
research itself is [deep-research](https://github.com/juanhuttemann/deep-research) (`drsh`),
which the extension runs.

## Install

```sh
pi install npm:@juanhuttemann/pi-deep-research
```

The extension runs `drsh`, the deep-research CLI (0.30.0 or newer). If it
is not installed, `/research`, `/research-doctor` and the agent's first
`deep_research` call offer to run drsh's installer, naming the command
and where drsh will go; "Not now" is the default. Where that folder
(`~/.local/bin`) is not on your `PATH`, "Install drsh and add it to PATH"
also has the installer add it to your shell's startup file, so `drsh` runs
from a new terminal too; Pi finds it either way. What the installer did
about `PATH`, or how to do it yourself, is shown when it is done. `/research`, the
doctor and the agent's call go on once it is installed, the call with the
question it was given. With
no UI (print or JSON mode) nothing is offered: install it yourself.

```sh
# Linux, macOS, WSL2
curl -fsSL https://raw.githubusercontent.com/juanhuttemann/deep-research/main/scripts/install.sh | bash
# Windows (PowerShell); adds its folder to your user PATH
iex (irm https://raw.githubusercontent.com/juanhuttemann/deep-research/main/scripts/install.ps1)
```

From a clone, `pi install ./integrations/pi`. For one session,
`pi -e ./integrations/pi/src/index.ts`.

drsh's search and scraper settings still apply. SearXNG works with no
setup, while Exa, Tavily and Firecrawl use their keys from `drsh setup`.
`/research-doctor` checks them.

### Local search

Public SearXNG instances often refuse a run's searches, and with search
off the model names pages from memory. Where search has nothing of its own,
the first run of a session (yours or the agent's) offers to set up a local
SearXNG in Docker or Podman, or to start the one you have;
`/research-doctor` offers it each time. Search off or public instances are
read from drsh's configuration (`drsh settings`), so the offer shows at
once; a SearXNG you configured gets one search first (`drsh doctor --only
search`, shown with a spinner that Esc skips), and the offer when that
search fails. A check that runs past 15s or is skipped offers nothing, and
the run goes on. Before a run, a hosted engine (Exa, Tavily) is neither
checked nor offered; `/research-doctor` checks
everything, and offers local search when its search check fails. With a
drsh older than 0.42.0, only `/research-doctor` offers it. "Not now" is
the default, and "Don't ask again" stops the offer before runs (delete
`deep-research-pi/no-search-offer` in your cache folder, `~/.cache` on
Linux, to undo it). Accepted, the
agent does it, following deep-research's
[setup guide](https://github.com/juanhuttemann/deep-research/blob/main/docs/services.md)
for the drsh installed, and asks you before anything that needs sudo; the
run waits. The request asks the agent to point drsh at it, to check with
`drsh doctor --only search` (the full doctor's search line, for a drsh
before 0.42.0 or one that names no release) until it shows your SearXNG
answering, and then to make the run again; the extension does not check
that itself. It also says that runs on a Pi model (the session's, or one the agent
names; not drsh's own, picked with `/research-model`) need no key of
drsh's, and not to read or copy credentials.

## Ask Pi

Ask Pi to research something, and it calls the `deep_research` tool. A run
takes minutes and makes many model calls, so Pi uses it for questions that
need sources, not quick lookups.

With Pi's UI, a run the agent starts goes as [`/research`](#run-it-yourself)
does:

- **You confirm it first.** The same settings screen opens, with the
  question as the agent put it on its first row: Enter on it to change it.
  A setting the agent chose is marked `· agent`, the rest are your
  defaults. The last row is the model that answers the run, marked
  `· agent` when the agent named one; Enter picks another of Pi's models,
  or your default, for this run. A model Pi has no sign-in for is refused
  before the screen opens. Esc there ends the call before anything is spent, and the agent
  is told not to start it again.
- **You answer the clarifying questions and review the plan**, as with
  `/research`. Ask the agent to skip the review and it passes
  `review_plan: false`.
- **While it runs**, the same view as `/research` shows above the prompt:
  the phase with a spinner and its clock, what the model is doing, each
  sub-agent and its search (follow-ups marked), and the searches, pages
  and sources so far.

  ![A research run in Pi: the planned sub-topics searched, two follow-up searches running, and the searches, pages and sources so far](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research.png)

- **When it ends**, the call shows the result: the confidence, the claims
  as the run concluded them, the ones the fact-check did not confirm, and
  the folder the run's files are in. Ctrl+O expands it to every claim and
  each file's full path. Pi then answers from the report, keeping its
  citations.

  ![The result of a run: complete, confidence high, 7 claims supported and 1 partial, with the partial claim named and the run's files](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research-result.png)

- **Esc or `/research-stop` stops a run.** Stopped once its search has
  started, it keeps a checkpoint, and `/research-resume` skips the
  searches already done; stopped before, at the questions or the plan,
  `/research-resume` asks it again with the same settings.
- **One run at a time.** While one goes, from `/research` or the agent,
  another is refused, and the agent is told to tell you rather than retry.

In Pi's RPC mode the screens are the client's plain dialogs, and the
call's row shows the progress as well.

What stays different from `/research`: the result comes back to the agent
in the same turn instead of as a message of its own, and in print or JSON
mode, with no UI, the run goes unattended on the agent's settings, its
clarifying questions going back to the model, which asks you.

Every run setting drsh has is a tool parameter: depth (instant, quick,
standard, deep), sub-topics, pages per topic, follow-ups, format, words,
tables and clarify. `domains`, `trace` and `review_plan` are parameters
too. The settings come from `drsh settings`, so a new setting in drsh
appears here with no update.

For a follow-up, Pi uses the `research_ask` tool: it answers from the pages
a run already fetched, without searching again. Its answers are not
fact-checked.

To find what earlier runs read ("did I research this before?"), Pi uses
`research_kb`: it searches the sources saved runs kept, offline (no
model, no search), and shows one with its saved text and the fact-check's
quotes, verdicts and claim statuses; `check` lists the earlier runs of one
question. A search names each capture `r1`, `r2`, … for the session, in
place of drsh's capture ids (a few hundred characters each): `show`
takes those names (with the same `reports` folder the search used), and so
does `deep_research`'s `revisit` for captures of this extension's runs. A
name this conversation's searches never gave is refused. Saved text is what the page said on
the run's date; for current evidence, start a new run, which can read the
pages you pick again (`deep_research`'s `revisit`, approved on the start
screen). It needs drsh
0.44.0 or newer.

## Run it yourself

`/research question` runs a research from the prompt.

1. **Settings.** With no flags, the settings screen opens first: the
   question, which Enter changes, then the settings, then the model the
   run uses (your `/research-model` choice; Enter picks another for this
   run). ←/→ steps the setting
   under the cursor through its values, Enter lists them all, and the line
   under the list says what the setting does. Flags skip it:
   `/research --mode quick --follow-ups off --domains a.com,b.org question`.

   ![The settings screen: Start, then depth, sub-topics, pages per topic, follow-ups, format, words, tables and clarify, with the help for depth under the list](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research-settings.png)

2. **Questions.** You answer the clarifying questions, if any.
3. **Plan.** You review the plan: its depth, pages per topic, follow-ups,
   and the search each sub-topic starts from. Run it, edit the sub-topics
   (one per line), or cancel. An edit past drsh's sub-topic limit is
   refused here. When the question was researched before (the same
   question, ignoring case and spacing, under the extension's runs), the
   review lists those runs under the plan, each complete, failed or
   stopped; the run still searches afresh, and nothing of them goes into
   it. A plan that revisits pages lists them too. An instant run has no
   plan review: it searches the question as asked.

When the agent asks to read again pages an earlier run saved (`revisit`,
the ids `research_kb` search gave), the start screen has a `revisit` row
naming each page. Enter opens the list, each page by its URL: tick the ones
to read again. Start approves those, and the agent is told which you dropped
or added. Agents often leave the pages off the call, so the row is also there
when the last `research_kb` or `/research-kb` search, of this extension's
runs and made under your last message or the one before it, found any: none
ticked, for you to add. If you press Start with none selected, choose
**Start without rereading** or return to settings to select pages. The
start screen preselects the pages from explicit lists such as
`revisit r1 and r3` or `reread r1, r3` in your latest message, including
names from older searches. Start still requires your approval and names
any requested pages left unselected. A request like “reread the first and
third results” uses the numbered positions in the recent saved search. If
there are competing recent lists, or a position has no rereadable page,
Pi asks for explicit IDs. For an open-ended request like “reread the
relevant pages,” confirm the suggested pages or pick from the offer.
With zero selected, you must explicitly choose to start without rereading.
The offer stays through plan review
and goes once the approved plan starts (`/research` too), another search is made or the conversation moves to
another branch. An added page that is gone or changed since the search is
named when you press Start, to untick. Each page is read live before the search, as `drsh --revisit` does,
and the result says how each went: read (and whether the extracted text
matches what was saved), gone, refused, and so on. With no UI (print or JSON
mode) a call with `revisit` is refused, since nobody is there to approve the
pages. It needs drsh 0.44.0 or newer.

   ![The plan review: three sub-topics, each with its search, the depth and pages per topic above them, and Run this plan, Edit sub-topics and Cancel below](https://raw.githubusercontent.com/juanhuttemann/deep-research/main/docs/images/pi-research-plan.png)

4. **Run.** The run shows above the prompt, and ends in the same result
   as the tool's, with the tokens it used. Pi then reports what it found.

| Command | What it does |
| --- | --- |
| `/research [flags] question` | Runs a research, as above. |
| `/research-stop` | Ends the research run, `/research`'s or the agent's. One stopped after its search began keeps a checkpoint; one stopped before can be asked again with `/research-resume`. |
| `/research-resume [checkpoint]` | Continues the last stopped, failed or incomplete run, or the checkpoint given, without repeating finished searches. A run stopped before drsh's first checkpoint starts again with the same question, settings and answers, and the plan you approved, edits included. A run on a model picked for it asks whether to resume on that model or your default, and asks before your default stands in for one Pi can no longer use. |
| `/research-model` | Picks the model runs use: Pi's current model (the default), another of Pi's models (a cheaper one, say, for the many calls a run makes), or drsh's own configured model. Type to filter the list. |
| `/research-kb query` | Searches the sources earlier runs saved (offline); `/research-kb show <id>` shows one; `/research-kb check <question>` lists the earlier runs of that same question. |
| `/research-doctor` | Checks the model (through Pi), search and the scraper; first offers a local SearXNG where search has nothing of its own ([Local search](#local-search)). |

## Files

Each run's files (`.md`, `.pdf`, `.json`, checkpoint) go in
`~/.cache/deep-research-pi/runs/` (`$DEEP_RESEARCH_PI_RUNS` to change it),
never into your project. That folder is in your cache, which the system
may clear: to keep runs searchable with `research_kb`, set
`$DEEP_RESEARCH_PI_RUNS` to a folder that lasts; the same folder can be
searched with `drsh kb search --reports DIR -- "QUERY"`. The extension runs `DRSH_BIN` when it is set,
else `drsh` on `PATH`, else the one drsh's installer put in
`~/.local/bin` (`%LOCALAPPDATA%\deep-research` on Windows) when that is
not on `PATH`.

## How the model is reached

For each call, the extension starts an HTTP endpoint on `127.0.0.1` that
speaks the OpenAI chat-completions API. The endpoint accepts only a random
token, given to drsh as its API key, and closes when the call ends.

drsh runs with `OPENAI_BASE_URL` pointed at that endpoint, and each request
it sends is answered by `ctx.modelRegistry.streamSimple`. Streamed
reasoning, JSON mode, tool calls (for `research_ask`) and usage all pass
through. The run's usage is added to the tool result, so Pi's session
totals count it.

## Development

```sh
npm ci
npm run typecheck
DRSH_BIN=/path/to/drsh npm test   # bridge tests run that drsh offline
```

From the repo root, `make pi` builds drsh from the tree and runs all three.
