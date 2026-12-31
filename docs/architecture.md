# Architecture

How drsh turns a question into a checked report, and the rules a change to it
has to respect. Details that matter only inside one file are in that file's
comments.

## The pipeline

A research run has four phases. One round of follow-up searches can extend
the first, one round for contradicted claims can extend the fact-check, and one
repair pass can follow it:

```
research → [follow-ups] → analyze
        → fact-check → [conflict searches → re-check]
        → [repair → fact-check] → summarize
```

Three rules hold it together:

- **Only `ui.Driver` sequences the pipeline.** It plans the sub-topics, runs
  them in parallel and writes the prompt for each phase. The `agent` package
  talks to one model and parses its answers. It never decides what to ask or
  in what order.
- **Each agent method is a single model call.** No agent method loops. The
  Driver may split a phase into independent calls that run at once, as the
  fact-check does, but those calls never feed each other.
- **Choices about a run live in its plan.** Follow-ups, the conflict round, the
  report's format, the instant bit and pages to revisit are fields of
  `ui.Plan`, so a plan that is edited, saved, resumed or replayed keeps them.

Every prompt opens with today's date (`impl.dated`). Without it a model takes
its training cutoff for the present and doubts anything newer.

### Planning

If someone can answer, one call (`Clarify`) first asks up to three questions
about what the request leaves open. The answers go to the planner beside the
question, not inside it, because the report prints the question as asked. They
also reach the analysis, follow-up, repair and summary prompts, but not the
fact-check's.

The planner sees two searches of the question before it answers: the question
as asked, and the same with "archived deprecated discontinued" added. Today's
date alone does not tell a model what changed since its cutoff. It must write
down the status of each option before planning, and it plans on the current
ones (`agent/leads.go`). Code never removes a sub-topic for its status. If both
searches fail, the plan is made from memory.

The planner also judges the question's scope: `narrow`, `multi-part` or
`comparison`. Asked only for "as few sub-topics as needed", it filled the
limit almost every time. Naming a scope first gives it a decision to make, and
gives the Driver a rule: a narrow plan runs at most two sub-topics
(`ui.scopeCap`). An exact count (`--topics`) replaces the scope.

Changing a plan in words is another planner call. The draft goes in, and a
sub-topic left alone is copied from it in code, so the model cannot reword it.

### Research

Each sub-topic is a sub-agent with its own search query, the terms a relevant
page must mention, and a budget of pages. Results that mention none of the
terms are never fetched. If the planned query does not fill the budget, the
sub-agent also searches the original question plus its own facet.

A search that fails, or finds nothing on the subject, falls back to URLs the
model suggests (`agent/pages.go`). drsh fetches them itself, and none of the
model's own words count as a source. With search turned off the same call
supplies every page. There, a page that could not be fetched for a reason
other than being gone keeps the model's description, marked `unverified`.

The same page found twice is one source (`tools.CanonicalURL`), under the
address found first. A trailing slash, a fragment, or `http` for `https` with no
port of its own makes no other page. Once a page is
cited with its full text, later searches skip it and read something else.

A sub-topic the planner marked `papers`, or every one with `academic: on`, also
asks arXiv and PubMed (`tools/papersearch.go`, `tools/paperapis.go`). The
Driver says which through the search's context (`tools.WithPapers`); without it
nothing treats a page as a paper. The results of the engine and the indexes are
joined by paper (`Paper.Keys`), then ranked and read as one list within the
same budget. A paper found at two addresses by two sub-topics is one source too:
`ui.mergePapers` cites the copy that was read best and makes the other address
an alias of it. Requests to the three services are paced for the whole process
(`apiGate`), one at a time to each, and go through the run's own limiter
(`Papers.SetLimiters`), which holds them after a 429. An Unpaywall error never carries its address, which
holds the user's email.

Prompts carry excerpts, not whole pages. An excerpt is the set of passages
that match the queries, each with the heading above it, because the opening of
a page is mostly navigation (`tools.ExcerptFor`). When no passage matches, the
excerpt is the start of the page. Up to 15% of an excerpt goes to the page's
corrections, limitations and methods, which a query seldom names
(`tools/caveats.go`). The analyzer's excerpts tag each block with
its number on the whole page (`tools.ExcerptNumbered`), in that case too, so
that a claim's `refs` lead back to the text it was taken from
(`tools.BlockPassage`).

Whatever writes retrieved text into a prompt, or text that may repeat some (a
claim, a statement, a checker's note, a report), wraps it in `agent.Untrusted`,
one block for each item. That puts fixed marks around it, so recorded prompts
compare from run to run, and spells out any mark the text itself holds. Each
model call swaps the marks for delimiters with a random code of its own and
names the code in the system message (`agent/untrusted.go`). The chat's tools
answer past that point, so they use `agent.UntrustedReply`, which takes the
code from the call's context. A clarifying question and its answer are wrapped
too, since the answer can be an option the model wrote from search results; the
prompt says outside the block that it still settles the reading
(`agent.ClarifiedBlock`). IDs stay outside, since the model answers by them:
`checkAnalysis` replaces any claim or computation ID that is not a short plain
word. `TestPromptsMarkEveryRetrievedText` lists the
prompts: add a new one there.

`--domains` is checked before planning. Each site is searched and its first
page read. If none passes, the run stops before it spends a planner call.
Results from other sites are dropped even when the engine was given the
filter, since an engine may ignore it.

### Reading pages

The built-in reader validates every address when it connects and at every
redirect, so a page cannot lead drsh to a private address. The same path reads
PDFs, with LiteParse when `liteparse_path` is set and the built-in parser
otherwise, or when `lit` did not start (`DirectClient.parsePDF`); a `lit` that
ran and failed is the PDF's failure. When another scraper is configured, a set `liteparse_path` still
sends URLs ending in `.pdf` down this path first; the scraper reads what it
cannot (`SearchTools.litPDF`).

Every built-in reader in the process shares one gate (`tools/hostgate.go`): two
fetches at once per host, a rest after a 429, and with `respect_robots` the
site's `Crawl-delay`. `DirectClient.get` follows redirects itself, so each hop
takes its own host's turn and is checked against that site's `robots.txt`
(`tools/robots.go`). It gives up one host's turn before it waits for the next,
and those waits are off the page's read time. A `robots.txt` is fetched by the
same loop, held to the run's domain list as a page is. Each document the
browser asks for, by a redirect, a script or a frame, takes its host's turn for
its own fetch (`withDocumentTurns`), not for the whole render.

A page whose HTML holds no text is read from the data it carries (JSON-LD,
Next.js or Nuxt payloads), which is parsed and never run. If that is empty too
and `browser_path` is set, a headless browser renders it. The browser opens no
connection for the page: drsh pauses each request, checks it, fetches it
itself and hands back the answer. If drsh cannot prove that holds, for example
because a browser policy overrides its proxy, it does not render the page
(`tools/browser_render.go`).

Each finding records which reader produced its text. The HTML reader has a
version, pinned by golden files, because `--revisit` compares a page's old and
new text only when the same version read both. Change the reader's output and
you must bump `DirectReaderVersion`.

### Follow-ups

One call reads the findings and names up to three searches that would most
improve the answer. It can also pick a page that the read pages link to, from
a list drsh offers. This is a single hop, and the round never repeats.

A separate short call does this so that the analysis runs once. When a full
analysis chose the follow-ups, most runs paid for a second one.

If the call fails or names nothing, the analysis uses what the first round
found. A plan with follow-ups off makes no call.

The prompt carries a digest of the research so far (`Driver.digest`): per
topic, the pages read, the queries tried and what failed (rate-limited,
blocked, empty, unreadable, or search unavailable), and how much of the run's
caps is left. It keeps the model from asking again for what already failed.

### Analysis

The analysis returns structure, not prose:

- its reading of the question;
- atomic claims, each with its scope and sources;
- conclusions, and recommendations when the question is a choice, each naming
  the claims it rests on;
- conflicts between sources.

`checkAnalysis` then holds it to the run: a claim keeps only sources the run
fetched, and claim IDs are unique.

Arithmetic belongs to the program. The analyzer names the operation and the
claims it uses, and `ui/compute.go` calculates the result twice: once before
the check, so the checker sees it, and once after, from supported claims only.
A conclusion that states a number none of its claims states is blocked. The
program also draws the charts. What this guarantees is the arithmetic, and
that each input is a number a fetched page contains. Whether the number means
what the claim says is still the checker's judgement.

### Fact-check

The fact-check is the longest phase, so the Driver splits it into at most
eight independent calls that run at once (`ui/factcheck.go`, `MaxCheckCalls`):
up to four judging claims against cited excerpts, one cross-source
contradiction sweep over uncited excerpts, and up to three judging whether
each conclusion and recommendation follows from its cited claims (with
clarifying passages from `refs` and name lookups in `ui/premises.go`: a full
name that neither those claims nor their passages state is looked up in the
rest of the run, even where they contain the first name as another word).
`fact_check_max_calls` lowers the split (`splitFor`), keeping the sweep's call.

`models.<phase>` changes which model answers, never the sequence. The Driver
calls the same agent methods; each names its phase in the context, and the
phase's own chain of targets (`internal/agent/phasemodels.go`) picks the
address, key and model: its model, then the `model_fallback` entries, never the
main model. The one step it adds is `models.recheck` (`ui/recheck.go`), a call
after the sweep that judges the contradicted and disputed claims again before
the rules below apply.

The conflict round (`ui/conflicts.go`) comes next, inside the same stage, when
claims are still contradicted or disputed and the plan's setting allows it. One
call reads the digest and those claims' passages and names at most two
searches, each with the claims it is for (one that names none is dropped, unless
only one claim is contested). They run as ordinary topics (`x1`, `x2`), held to
three fetched pages each, replacements included. One fact-check call judges
only those claims against the old and new pages. A verdict stands only when its
quotes are located, else the earlier one is kept. The round never repeats, and
a run with less than a quarter of a cap left skips it, so that the report can
still be written. `ConflictRound` in the `.json` links each claim to its
searches and outcome, and the trace records the searches so that a replay makes
the same ones.

Code then enforces rules the model cannot override (`govern` in
`ui/decision.go`): missing or duplicate verdicts become `insufficient`,
`supported` requires every quote to match the stored text of its fetched page
(`quotesLocated`, with one retry call if only quotes fail), computed figures
are settled by arithmetic (`settleFigures`), nothing passes with no fetched
pages, and conclusions or recommendations pass only when every cited claim is
`supported` and the check confirms they follow. When something is blocked and
some claims passed, one repair call rewrites it from supported claims and one
re-check judges the rewrite against located quotes.

[How drsh fact-checks AI research](fact-checking.md) documents the steps,
verdict meanings, audit inspection and known limits in full, and
[Evaluation](evaluation.md) covers measuring checker accuracy.

### Report

The program writes the answer section from what was approved, so no blocked
statement appears in it. If nothing was approved, the section says so and
lists a few supported claims.

The summarizer writes the explanation below the answer. It gets only the
checked decision, not the analyzer's draft, and is told not to assert what was
not established. That instruction is not enforced in code, with two exceptions:
a linked quotation of six words or more that is in no fetched page loses its
quotation marks (`ui/quotes.go`), and a citation marker or link that names none
of the run's sources is taken out and recorded (`ui/lint.go`).

A short report (`shortClaimCount`) gets a pick of the claims, ranked by evidence
strength, with the sides of a conflict in or out together. When the report call
fails, `fallbackReport` writes the explanation from the checked claims instead,
and the run stays incomplete (both in `ui/fallback.go`).

The table format's rows (`ui/table.go`) are made from the claims' options and
criteria, never from the model's Markdown. They go in the `.json` and the CSV
export, and with `--columns` also in the report, under the answer.

A report format changes only this explanation. A length in pages becomes a
word budget by measuring the PDF layout (`ui/pages.go`), since a model cannot
count pages. Images are chosen after the report is written, so the budget sets
aside their space first and limits how many there can be (`ui/pages_images.go`).

`confidence` is the analyzer's own rating of how well the evidence answers the
question, not a probability that the report is true. The program lowers it to
`low` in three cases (`checkedDown`): the analysis stated no claims (the report
notes that no structured claims were checked when fallback prose verdicts ran,
or that nothing was fact-checked when none did, and marks the run incomplete
with a `no_conclusion` answer section when the analysis is also empty or
malformed), the check failed for some or all of the claims, or it states
conclusions or recommendations and none was approved.
A run with too little evidence is also set to `low` when it is marked
incomplete.

A run that fails late saves what it has, marked incomplete. The `.json` keeps
everything the report leaves out: verdicts, reasons, blocked statements and
uncited sources.

### Instant answers

An instant run (`--mode instant`) is `research → answer`: one search without a
planner call, then one call that writes the answer. Nothing checks it, so its
confidence is `unchecked` and the report says so at the top. If no page read
is relevant, it stops before the answer call.

Instant is a bit on the plan, not a faster `quick`. A resumed or replayed run
therefore ends the way it started.

## Cost and spending caps

`cli` takes the model's price from `model_pricing`, or looks it up in the cached
provider catalog (`config.PriceOf`), and passes it to `agent`, which never
imports `catalog`. A price of zero means unknown, and
every surface then shows no cost rather than $0.00. OpenCode Go has no list
price, so its cost comes from the billing fields in its responses. A harness
that sets `harness_costs` (the Pi extension's bridge) reports each call's cost
as `usage.cost`, which replaces the model's price for calls it answers.

The clients of the hosted search and page services report each request they had
answered to the run's meter (`tools.PaidMeter`), which `agent` implements: it
prices the request from `search_pricing`, adds it to the run's cost and its
stage's, and refuses the next one once `max_cost_usd` is reached. Calls outside
a run carry no meter, so they are not counted.

`max_tokens` and `max_cost_usd` are checked before every attempt, retries
included, and again once the rate limiter admits it. Usage is known only when
a call ends, so the call that crosses the cap finishes. The Driver then
delivers what the run gathered. Questions about a finished run are not capped,
except through `drsh mcp`, where an agent asks them (`Chat.SetBudget`): there
the cap is also checked between the requests of the tool loop, which are all
one attempt (`collectWhole`).

The Driver keeps the last 15% of each cap and of the run's time for the report
(`ui/reserve.go`). An optional step starts through `Driver.optional`, which
skips it once only that is left and ends its context when the report's time
starts. A new step that a run can do without must start there too.

A run made in steps (clarify, plan, then run) counts as one. Each step hands
its recorded cost to the next. A cost cap that cannot be enforced, because the
price is unknown, or that leaves out the calls of an unpriced `model_fallback`
backup or phase model, is announced before the first call.

## Concurrency and rate limits

The plan decides how much work a run does. `internal/limit` decides how much
of it happens at once. A model never does.

There is one limiter for model calls, one for each `models.<phase>` model and
one for each search engine. Each works like TCP
congestion control: a 429 lowers the limit by a quarter and holds new calls
for the `Retry-After`, and a run of successes raises it by one. Page reads are
not limited this way, since they go to many different sites.

- **Each attempt is admitted, not each call.** A retry waits its turn under
  the lowered limit, and its timeout starts only once it is admitted. A queued
  call is never killed for being silent.
- **Only a real 429 (or 529) counts.** A daily cap, a 401 or a 5xx says
  nothing about concurrency. Neither does a SearXNG or a degoog that answers 200
  with its engines refused, nor an OpenSERP that passes on a search site's
  CAPTCHA, as a 429 or not.
- **A silent local server is not a rate limit, but it ends parallel calls.**
  When a server on the user's machine or network sends nothing for a whole
  attempt, the run drops to one model call at a time and the call is retried
  once (never with `model_call_retries: 0`). If the retry fails, later calls get
  one attempt each until the server answers (`internal/agent/localserver.go`).
  Nothing is saved for the next run. A silent call beside a streaming one of its
  phase may only be queued (`SiblingTracker`): it is not given up on while that
  one streams, unless it reaches the stream ceiling.
- **A fallback engine sits above the limits.** `engineChain`
  (`internal/tools/fallback.go`) asks the engines of `search_fallback` in order,
  each under its own limiter, and rests the one that failed. Queries queued for
  an engine when it is benched move on at once, and so does a query whose next
  request a pause holds (`pausedError`). The Driver sees one search. One
  that ends on a setting to fix matches `ErrSearchConfig`, so the agent neither
  asks the model for URLs instead nor plans without the search. A switch made while planning, before the Driver
  exists, reaches the events through `SetSwitch`.
- **One burst is one lesson.** Calls already in flight when the first 429
  arrives cannot each lower the limit again.
- **Limits are remembered.** One run makes too few calls to learn its limit,
  so a lowered one is saved in `limits.json` in the user cache folder. Each
  clean run raises it by one.

- **One query is asked once.** A search engine query repeated within a run,
  with the same words and the same site list, reuses the first answer
  (`tools/querycache.go`), and two at the same time share one request. Letter
  case and spacing do not count, but quotes, word order and `AND`, `OR` and
  `NOT` do. Errors and empty answers are not kept, so asking again can still
  help. A reused answer is logged and is not a search in the counts. arXiv and
  PubMed queries are not cached.

The limiters impose no order. The Driver starts a call, and the call may wait.

## Asking about a finished run

A run's `.json` holds the report, the claims with their verdicts, and the text
of every page read. `drsh ask`, the terminal's `ask` box and the page's
follow-up box answer from that file alone, without searching.

This is not a pipeline phase. `agent.Chat` is a conversation, and the agent
framework runs its tool loop until the model answers. Its tools read the
saved run and nothing else. Answers are not fact-checked. A question that
needs new evidence is a new run.

**Editing the report.** The report editor (`ui.Editor`) is the one exception
that writes. The model proposes find-and-replace edits through its tools. The
editor owns the file names, the history and the stale check, and refuses a
link to a page the run did not read. A save adds a new revision, and the run's
own files are never rewritten. A proposal made against an older revision is
refused. The buttons and slash commands call the same editor methods with no
model call.

**Files.** A new run is saved in a folder of its own,
`reports/<name>/<name>.json`, and every other file of the run goes beside it.
Runs from before that layout stay flat, and everything that reads a run
accepts both. Questions and answers are appended to `<name>.chat.jsonl`.

**From an agent.** `research_ask` of `drsh mcp` is the same conversation with
the source tools alone (`talk.readOnly`): the editor's are not given to it.

**Several processes share these files.** The terminal and `drsh serve` may
have the same run open, so saves, chat turns and deletes take file locks. No
delete waits for a lock, because one that waited out a save would remove the
revision just saved. The server reads and writes through an `os.Root` and
refuses anything that is not a regular file or a folder. Each request from the
page names the run it loaded, so a tab left open on a replaced run is told to
reload.

**Reshaping** (`drsh reshape`) repeats only the pipeline's last call, from the
saved analysis and verdicts, and saves the result as a new run.

**Exporting** (`drsh export`, `ui.ExportRun`) makes the Markdown and PDF again
from the `.json`, the edits and the saved images, and with `--csv` a
table-format run's table. It calls no model and reads
the configuration without the stored keys. It is the one command that writes
over a run's own `.md` and `.pdf`; it never writes the `.json`.

**Verifying** (`drsh verify`, `ui.VerifyRun`) looks for a finished run's
fact-check quotes in its saved pages again, by the rule that first located
them, and with `--live` in the pages as the built-in reader reads them now. It
calls no model, loads no configuration and writes only its receipt, with
`--save`.

**Revisiting** (`--revisit`) reads pages from an earlier run again. Only the
page's address goes into the new run. Its old text never reaches a model.

## Providers

`agent.connect` is the one place that knows the provider. Retries, deadlines,
progress and token counts above it are the same for all of them.

`provider: claude` uses the Claude Code CLI when it is signed in to a
subscription, and the Messages API otherwise. The CLI runs `claude -p` once
per call with no tools, so a phase is still one model call. When the
subscription reaches its limit, the run moves to the API for the rest of its
calls if there is an API key. Questions about a finished run always use the
API, because their tools are Go functions.

## Packages

| Path | What it does |
| ---- | ------------ |
| `cmd/drsh` | entry point |
| `internal/agent` | one method per model call, the providers, `doctor`'s checks, chat |
| `internal/auth` | stored keys (`auth.json`) and the selected model (`model.json`) |
| `internal/catalog` | the provider and model list, and prices |
| `internal/cli` | the commands, and the wiring between the other packages |
| `internal/compute` | arithmetic, number parsing, range comparison and chart layout |
| `internal/config` | resolves settings from the environment, files and defaults |
| `internal/kb` | offline search over saved runs, and which sites they failed to read |
| `internal/limit` | the rate limiter and its saved limits |
| `internal/live` | the event files that let `serve` watch runs started elsewhere |
| `internal/period` | the dates, times and ages that bound runs, in lists and saved-source searches |
| `internal/replay` | `--trace`, `--replay`, `--replay-offline`, checkpoints and `--resume` |
| `internal/setup` | the setup screens; they return choices and save nothing |
| `internal/store` | the run history |
| `internal/tools` | search engines, page readers and excerpts |
| `internal/ui` | the Driver, the terminal UI, governance, exports, the report editor |
| `internal/update` | `drsh update`, and which package manager owns the binary |
| `internal/web` | `drsh serve` and its page |
| `config` | the embedded default `config.yaml` and `agent.yaml` |
| `integrations/pi` | the Pi extension, a TypeScript package |

A run setting is one entry in `ui.Settings`. The flags, the terminal's start
screen and brief, the serve page and the Pi extension all draw from that list,
so a new setting is that entry, its flag and its effect on the run.

The terminal and the serve page show a run the same way.
[Surfaces](surfaces.md) is the contract between them, and tests hold it.

`--replay` serves the searches of a trace. `--replay-offline` replaces the model as
well: `replay.Offline` answers each
phase call from the trace, by prompt, else by stage and part. The Driver runs
as it does live, so the trace also records the settings that decide which calls
it makes (`fact_check_max_calls`, whether a recheck model was set). A failed
search is recorded with its kind (`tools.SearchFailure`), so both replays stop or
mark the report incomplete where the run did. Sub-agents race for a page two of
them find, so the trace also records who got it (`Trace.Claims`), and an offline
replay stops where the run's spending cap did (`OfflineInfo.Stopped`).

## Layering

Imports go one way only:

```
cli → { agent, auth, catalog, config, kb, limit, live, period, replay, setup, store, ui, update, web }
config → { agent, auth, catalog, tools }
setup → { auth, catalog }
replay → agent
store → agent
ui → { agent, compute, tools }
agent → { limit, tools }
kb → tools
tools → limit
web → { live, period }
```

`auth`, `catalog`, `compute`, `limit`, `live`, `period` and `update` import
nothing else from this module. `tools` must not import `agent`, and sequencing must not
move into `agent`.

**`kb`** treats the run files as the evidence. Its SQLite index is a cache
that can be deleted: files are matched by digest, and if the index file fails,
the search builds one in memory. Nothing it finds enters a new run's prompts.

**`web`** passes a run's `--jsonl` events through unparsed and does not import
`ui`. A launch is the CLI's own command, run in the same process. If the page
needs something it lacks, that belongs in the event stream or the `.json`, not
in a special case in the Driver. The page is plain HTML, CSS and scripts with
no build step. The scripts load in order and share their top-level names.

**`drsh mcp`** (`internal/cli/mcp*.go`) launches a run as the serve page does,
through `webRun`, and learns how it goes from the run's `--jsonl` events. The
run's context is the server's, not the call's that started it. Its settings
are generated from `ui.Settings`. A run is found by comparing an ID with the
runs in the reports folder, so a client never names a path. stdout carries the
protocol alone: anything else a command says there breaks the client.

**`integrations/pi`** imports nothing from this module. It knows drsh only
through the command line, the `--jsonl` events, the `.json` file and
`drsh settings`, so a change to any of those changes its contract. drsh
reaches Pi's model through a local OpenAI-compatible bridge, and nothing in
`agent` knows Pi exists.

## Platform split

The terminal UI runs on Unix and Windows. Elsewhere the CLI prints one log line
per event. Split files are tagged `unix`, `windows` and `!unix && !windows`,
such as `term_unix.go`, `term_windows.go` and `term_other.go`.

A Windows console draws escape codes only once its output mode says so.
`rawTermSize` switches that on, and a console that refuses counts as no
terminal. The mode outlives the process, so `main`, the signal guard and a
console control handler give the old one back (`ui.RestoreConsole`). Keys are
read as console input records, in a mode that delivers arrows and pastes as the
escape sequences a Unix terminal sends, so everything above `Input` is shared.
An older Windows 10 console window marks no pastes: several lines arriving at
once are marked by the reader (`markPaste`).

`unix` includes macOS and the BSDs, where the terminal ioctl constants differ
from Linux. Those live in `ioctl_linux.go` and `ioctl_bsd.go`. A Linux-only
constant in a `unix` file builds locally and breaks every macOS build, so
cross-compile after touching one. CI builds all the released targets.

## Compatibility constraints

- `store.ResearchResult.UnmarshalJSON` accepts older history records on
  purpose. A change to the result's fields must keep them loading.
- Deprecated flags (`--depth`) and old environment names (`OPENROUTER_*`)
  stay for existing scripts. A comment beside each says why.
- A new config key must work through the environment, `config.yaml` and the
  embedded defaults.

## Evidence context and report editing

Two rules span several packages:

- **A snippet is not a page.** A source known only from its search snippet is
  marked as such in every phase and in the report.
- **A qualified figure is not an exact one.** A claim may carry a `qualifier`
  such as "over" or "up to". Such a figure stays in the prose and is never an
  input to a calculation or a point on a chart.

### Optional report images

With `--images on`, the Driver picks candidates from Wikimedia Commons after
the checked report is written. `tools.CommonsClient` checks each file's
license and bytes. The model must first pass a test that it can see images,
then it judges the candidates (`agent.Vision`). Those calls count toward the
run's limits and spending. The serve page makes that test from the plan's
review (`/api/plan`) before it launches a changed plan or one for new
answers: made by the launched step, a failure would end it and lose the
reviewed plan. The run records each image's origin and digest, and
the PDF, the serve page and replays use only images whose digest matches.
