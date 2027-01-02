# Usage

`drsh -p "question"` runs a research; a bare `drsh` on a terminal asks for
the question ([below](#a-bare-drsh)). `setup`, `serve`, `mcp`, `demo`, `view`, `ask`,
`reshape`, `export`, `audit`, `list`, `delete`, `kb`, `init`, `login`, `model`,
`logout`, `settings`, `config`, `doctor` and `update` are subcommands of the
same binary (`make build`).
`drsh --version` prints the build's version (`dev` for a plain `go build`);
`--help` prints any command's usage.

First time, or changing the model, search or page extraction:
[`drsh setup`](#setup).

## `-p` / `--prompt`

```bash
drsh -p "Can AI agents do real software engineering work yet?"
```

On a terminal this shows a research brief to confirm, then a live frame: the
pipeline stage, a row per parallel sub-agent, an activity tail, and source
and token counts. When the run ends, the report prints where the brief was.

- `a` shows the activity tail, grouped by topic. Press a topic's number
  (`1`–`9`) or click its header to open it. Each page is one row ending in a
  green (full text), yellow (snippet or abstract only) or red (dropped) dot (`✓`, `!`,
  `✗` with `--no-color` or `NO_COLOR`), linked to the page with OSC 8.
- Click a phase on the strip to see everything it did: the plan, every
  research row, each phase's log and streamed reasoning. `Esc` goes back.
- drsh captures mouse clicks, so selecting text or opening a link takes
  Shift in most terminals.
- A status line shows each model call's wait, thinking time, progress, and
  "no new output for Ns" when it stalls; parallel fact-check calls get a row
  each. With `--no-color`, `NO_COLOR` or `TERM=dumb` these are plain stderr
  lines.

Before the brief, the planner:

- fixes spelling, capitals and punctuation in the question word for word
  ("overalll" becomes "overall"); a fix that adds, drops or reorders words
  is ignored. The terminal brief shows only the corrected question; the
  plan's review in `drsh serve` also marks what you typed.
- with web search on, searches the question as asked and for archived or
  discontinued projects, and asks GitHub (sending only the name) whether up
  to six repositories found are archived. It plans on current options unless
  you named one. This is the model's judgement, not a filter: check the
  brief.
- titles the run in eight words or fewer. The title heads the report,
  `drsh list` and the serve page.

An empty question or a missing API key is refused and writes nothing. If
the analyze or report call fails, the run still saves the history record
and its files, with a report saying it could not be written, and exits
non-zero.

### A bare `drsh`

On a terminal, `drsh` with no question opens a start screen, the terminal's
version of the [serve page](#serve), with a `research ▸` box (Tab takes the
example; Up and Down step through past questions from `data_file`). Enter
runs the question as `-p` would. Afterwards the report prints to the shell's
scrollback and an `ask ▸` box takes questions about it ([`ask`](#ask)). An
empty line or Esc returns to the start screen; Esc there ends the session.
Ctrl-C clears a box, and twice on an empty box quits; Ctrl-D at `ask ▸`
quits. A failed or cancelled run returns to the start screen with the cause
and fixes.

It uses the terminal's alternate screen; `--no-fullscreen` or
`fullscreen: false` ([config](configuration.md#configyaml-keys)) draws in
place instead. With `--silent`, `--jsonl` or a pipe, a bare `drsh` prints
the help.

A settings row under the box names settings changed from their defaults, any
site limit and any spending cap. Commands change a setting for the rest of the session; alone,
each lists its choices:

| Command | Sets |
| ------- | ---- |
| `/mode` | depth (`/mode deep`); `/mode instant` locks what [instant](#instant-answers) sets until another depth |
| `/topics`, `/sources`, `/follow-ups`, `/resolve-conflicts`, `/academic`, `/format`, `/words`, `/pages`, `/tables`, `/images`, `/clarify` | as the flag of the same name (`/topics 2`, `/follow-ups off`) |
| `/concurrency` | 1 up to the configured `concurrency` |
| `/effort` | `auto`, `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max` |

Flags given with a bare `drsh` (`--mode`, `--topics`, `--sources`,
`--no-follow-ups`, `--resolve-conflicts`, `--academic`, `--format`, `--words`,
`--pages`, `--tables`, `--images`, `--clarify`, `--concurrency`, `--effort`, `--domains`,
`--max-tokens`, `--max-cost-usd`, `--reports`, `-o`, `--trace`) apply to every
run it starts. Typing `/` opens a menu of commands. The others:

- `/resume` lists the runs in `--reports`, filtered by what you type, with
  confidence and blocked count. A finished run reopens with its report and
  conversation; a `stopped` one continues as `--resume` would, keeping its
  own settings except `/concurrency`.
- `/model` switches model ([`drsh model`](#login-model-logout) for one not
  listed). The pick is saved; `OPENAI_MODEL` in the environment still wins.
- `/kb` (or `/kb <query>`) searches saved pages as [`drsh kb search`](#kb)
  does, and stages up to ten for `--revisit` on the next new run.
  `/kb --latest` lists the sources of the newest finished run in `--reports`,
  in citation order, and `/kb --latest <query>` searches only that run,
  picking it as [`drsh kb search --latest`](#kb) does. Bare `/kb` offers the
  same list, and at `ask ▸` the open report's sources; a reshaped report, or
  one outside `--reports`, has no list of its own.
- `/domains a.com, b.org` limits later runs to those sites, like
  [`--domains`](#researching-only-your-own-sites); `/domains clear` (or
  `off`) lifts it. `/resume` ignores it.
- `/max-tokens 40000` and `/max-cost-usd 0.50` (or `$0.50`) cap each later
  run, resumed ones included ([Spending caps](#spending-caps)); alone, each
  says the cap in force. `clear` (or `off`, or `0`) goes back to the
  configured cap, dropping one given as a flag too.
- `/save`, `/discard`, `/undo` and `/diff` act on a pending edit
  ([Editing the report](#editing-the-report)); `/reshape` rewrites the open
  report ([`reshape`](#reshape)) and `/audit` prints its fact-check
  ([`audit`](#audit)). These need a report open at `ask ▸`.

A run's questions and answers are kept as `<name>.chat.jsonl` beside its
`.json`, shared with [`drsh ask`](#ask) and the serve page.

Boxes take the usual line-editing keys (Ctrl-A, Ctrl-E, Ctrl-W, Ctrl-U,
Ctrl-K, word moves with Ctrl- or Option-arrows) and bracketed paste. Ctrl-J,
or Enter after `\`, starts a new line in a question; most terminals send
Shift-Enter as Enter. Setting pickers (`/mode`, `/reshape`'s) show the
setting's help under their title.

Under `TERM=dumb` drsh works as if piped (no brief, no live frame, plain
lines), but still reads questions at plain `research ▸` and `ask ▸`
prompts. Commands with an inline value work there (`/mode deep`,
`/reshape brief 400 none`); pickers name the command to use instead
(`drsh --resume <checkpoint>`, `drsh ask <run.json>`, `drsh model`,
`drsh kb search`).

### Flags

| Flag | Default | Meaning |
| ---- | ------- | ------- |
| `--prompt`, `-p QUESTION` | — | the question |
| `--output`, `-o FILE` | — | also write the report here |
| `--mode quick\|standard\|deep\|instant` | `standard` | budget tier; `instant` is one unchecked search and answer ([Instant answers](#instant-answers)) |
| `--sources N` | `0` | sources per sub-agent; `0` lets `--mode` decide (3, 4, 5) |
| `--topics N` | `0` | exactly N sub-topics (1–8); `0` lets the planner choose up to the tier's count (3, 4, 6) |
| `--no-follow-ups` | off | skip the follow-up round |
| `--resolve-conflicts auto\|on\|off` | `auto` | when claims are contradicted, search for what would settle them and judge them again: in deep with follow-ups on, at every checked depth, or never ([details](configuration.md#searches-that-settle-contradictions)) |
| `--academic auto\|on\|off` | `auto` | search arXiv and PubMed for papers beside the web: for the sub-topics the planner marks (never when the search engine is your own), for every sub-topic, or never ([details](configuration.md#academic-papers)) |
| `--format standard\|brief\|detailed\|table` | `standard` | report shape: `brief` ~300 words, `detailed` ~1500, `table` mostly tables |
| `--words N` | `0` | target words for the explanation, at most 6000; `0` leaves it to `--format` or `--pages` |
| `--pages N` | `0` | target PDF pages including citations, 1–20; `0` leaves it to `--format` or `--words` ([Report length in pages](#report-length-in-pages)) |
| `--tables auto\|none\|some\|many` | `auto` | how much of the report is tables |
| `--columns "A,B"` | | the table's columns, at most 8 ([Tables with your own columns](#tables-with-your-own-columns)); selects `--format table` |
| `--images on\|off` | `off` | include licensed Commons images; the chosen model must pass a pixel-input probe |
| `--clarify auto\|off` | `auto` | ask up to three questions first when needed ([Clarifying questions](#clarifying-questions)) |
| `--concurrency N` | `0` | searches at once, 1 up to the configured `concurrency` (`0` takes it); below 3 also limits model calls. Not with `--replay` |
| `--effort LEVEL` | `auto` | cap every phase's reasoning: `auto`, `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max` ([Reasoning effort](configuration.md#reasoning-effort)). Overrides a plan's or checkpoint's |
| `--max-tokens N` | `0` | stop the run's model calls after N tokens and report what it gathered, marked incomplete; `0` keeps `max_tokens` ([Spending caps](#spending-caps)) |
| `--max-cost-usd N` | `0` | the same cap on estimated cost in US dollars; `0` keeps `max_cost_usd` |
| `--clarify-only` | off | print the clarifying questions as JSON and stop |
| `--answers JSON\|FILE\|-` | — | plan for these answers instead of asking (inline JSON, a file, or `-` for stdin) |
| `--plan-only` | off | print the plan as JSON and stop ([Editing the plan](#editing-the-plan)) |
| `--plan FILE` | — | run a saved plan; `-` reads stdin |
| `--refine TEXT` | — | change the `--plan` plan as asked, print it and stop; not with `--resume`, `--resume-latest`, `--replay` or `--trace` |
| `--domains LIST` | — | search only these sites ([below](#researching-only-your-own-sites)) |
| `--revisit ID` | — | read again a page an earlier run saved, by [`drsh kb`](#kb) capture ID; up to 10 |
| `--kb DIR` | `--reports` | where `--revisit` IDs are looked up |
| `--resume CHECKPOINT` | — | continue an interrupted run ([below](#resuming-an-interrupted-run)) |
| `--resume-latest` | off | continue the newest unlocked checkpoint in `--reports` ([below](#resuming-an-interrupted-run)) |
| `--trace` | off | also write `<name>.trace.json` in the run's folder with the plan, every page and each prompt and output |
| `--replay TRACE_OR_FOLDER` | — | re-run the model phases from a trace file or its run folder ([below](#replaying-a-run)) |
| `--replay-offline TRACE_OR_FOLDER` | — | re-run a trace with the model answers it recorded: no key, model call or network ([below](#replaying-offline)) |
| `--reports DIR` | `reports` | where the `.md`, `.pdf` and `.json` go |
| `--jsonl` | off | JSON events on stdout instead of the live UI |
| `--silent`, `-s` | off | print only the report; not with `--jsonl` |
| `--no-color` | off | no ANSI colour (as `NO_COLOR=1`) |
| `--no-fullscreen` | off | draw a bare `drsh` in place |
| `--depth N` | — | **deprecated** alias for `--sources`; refused beside it |

A plan carries its settings, so `--plan` refuses `-p`, `--mode`, `--sources`
(and `--depth`), `--topics`, `--no-follow-ups`, `--resolve-conflicts`, `--academic`,
`--format`, `--words`, `--pages`, `--tables`, `--columns`, `--images`, `--domains`,
`--revisit`, `--clarify`, `--clarify-only`, `--answers`, `--plan-only`,
`--replay` and `--resume` or `--resume-latest`. `--clarify-only` refuses
`--plan-only`, `--answers` and `--replay`. Under `--jsonl`, the
`--clarify-only`, `--plan-only` and `--refine` results are the `clarify` or
`plan` event.

### Spending caps

A run shows its estimated cost beside its tokens (`42.3k tokens · ~$0.14`,
or `<$0.01`) in the live frame, on the completion card and on the serve
page. It is the model's price per million input and output tokens (yours in
[`model_pricing`](configuration.md#your-own-prices), else the one in the
catalog `drsh setup` lists) times the tokens the provider reported; cached
input is priced as input unless you give its price, so it errs high. A base URL matches the
catalog with or without a final `/v1`. The `.json`, the history and the
`token` and `report` events carry it as `cost_usd`, absent when unknown.

Paid searches and page reads (Exa, Tavily, Brave, hosted Firecrawl) are part of
it, at the rates in [`search_pricing`](configuration.md#your-own-prices), and
named beside the total: `~$0.21 (search ~$0.07)`, or `~$0.07 (search only)`
when the model has no known price. `search_cost_usd` is that part, beside
`cost_usd`.

No model cost is shown for one with no known price (a local or custom
endpoint, one the catalog lists at 0 or not at all), for calls on the Claude
Code subscription, or for plans that pay per call: the GLM Coding Plan (Z.AI
and Zhipu Coding entries) and MiniMax with an M Plan key (`sk-cp-…`).
Calls the subscription's limit sends to the API key are priced. OpenCode Go
counts only the pay-as-you-go balance charges it reports (`usage.cost` with
`usage.opencode.billing_source` of `balance`). A run on one of Pi's models
counts the cost Pi reports for each call, when Pi knows the model's price and
no subscription pays for it ([`harness_costs`](configuration.md)).

`max_tokens` and `max_cost_usd` in `config.yaml`, or `--max-tokens` and
`--max-cost-usd`, cap a run. Usage arrives when a call ends, so the call
that crosses a cap finishes and no call starts after it, including queued
ones. The run then delivers a report from what it gathered (the checked
analysis if there is one), marked incomplete with the cap as the reason; a
run that gathered nothing fails and keeps its checkpoint. At `max_cost_usd`
no paid search or page read starts either.

The last 15% of each cap, and of `run_timeout` (at least 2 minutes, at most
half of it), is kept for the report. Once only that is left, the run skips what
it can do without, saying why: the follow-up round, the recheck of
contradictions, the quote and premise rechecks, and the repair pass. One of
these still running when the report's time starts is cut short. The planned
searches, the analysis and the fact-check may use all of it, so a cap they reach
still ends the run without a written report. The 15% is not a setting.

A run made in
steps counts as one: what `--clarify-only`, `--plan-only` or the serve
page's review spent, handed on with the answers or plan, is where its
tokens, cost and caps start (sent as a `token` event before the first
call). That includes the review's vision probe when images are turned on.
The probe and its retry use the plan's effort cap and count toward the
run's spending caps from what the plan already spent (none
starts past a cap), and what it spends, failed or not, goes into the
plan's cost. A resumed run starts from what its plan cost.

The terminal and serve start screens check vision when you turn images on
or change the model with images on. Each of these checks and each
`drsh doctor` image check starts with its own full allowance under the
configured `max_tokens` and `max_cost_usd`. The provider bills the check,
but its tokens and cost leave the next run's budget untouched. Caps set
for a launch with flags or on a start screen apply to the run, including
plan review. See [Report images](#report-images) for when a cap stops a
retry.

Changing the model while serve shows a plan for review is not: with the
plan's images on, the new model's check is the review's, under the same
caps and in the plan's cost; with them off, none is made. A model picked
during the questions or a run is checked by the next of these two screens
to show with images on: going "back to the plan" from "change answers"
makes the review's check. "start research" and "refine plan" wait for a
pending model change and its check. If the check fails, the plan stays on
screen with images off and the reason. "make
the plan" from "change answers" makes the review's check first when the
plan's images are on. If it fails, no plan is made: the answers stay on
screen with the reason and images off, ready to be sent again, and "back to
the plan" still has the reviewed plan. "make the plan" from the first
questions, before there is a plan, makes the same check when images are on:
it runs under the launch's caps, and its cost, passed or failed, goes with
the questions' into the plan's. If it fails, the answers stay on screen in
the same way.

On the start screens, a bare `drsh` sets the caps with `/max-tokens` and
`/max-cost-usd`, and the serve page with the "max tokens" and "max cost"
boxes under "settings". Both name the caps in force. A cap typed on the page
wins over `drsh serve`'s flags, and those over `config.yaml`; an empty box
or `0` keeps the cap in force, so neither screen can lift a configured one.
A typed cap covers the whole launch: questions, plan, changes to it, its
image check and the run. It covers resuming an interrupted run too, but not
a reshape. `/api/info` carries the caps in force as `max_tokens` and
`max_cost_usd`, `0` for none.

A dollar cap can't be enforced on model calls with no price (an unpriced
model, the subscription), where it counts only paid searches and page reads, and depends on billing fields for OpenCode Go. When the
main model has a price and a
[`model_fallback`](configuration.md#falling-back-to-another-model-provider)
backup has none, the cap still stops the run on the main model's calls, but
calls that backup answers are not counted, and the warning names it;
`max_tokens` counts both. The run
warns before any model call: under the model on the terminal's start screen,
by the launch button on the serve page (start screen, clarifying questions and
plan review), as an `info` event with `code` `unpriced-cap` (`--jsonl` too), and on
stderr. `/api/info` carries it as `cost_note`, and what a dollar
cap would be warned with, set or not, as `cost_cap_note`; the page shows it as
soon as one is typed.

The [Pi extension](../integrations/pi/README.md#spending-caps) sets the caps for
its runs too.

### Report length in pages

`--pages N` asks for a PDF of about N pages, citations included. Before the
report call, drsh lays out the report's own sections as the PDF will and
gives the explanation the words the remaining pages hold. The summarizer is
told to use that room for detail the checked claims support and to end
shorter rather than pad; a narrow question or thin run can come back well
under the target.

With `--images on`, the target covers the images too. They are chosen after
the report is written, so drsh keeps room for them beforehand, each as tall as
the PDF draws an image. The target allows as many as fit in half the pages the
report's own sections leave, from one to four: about one at 3 pages, three at
5 and four at 10. One is always allowed, so a target of a page or two can go
over. When fewer images are approved, the PDF comes out shorter.
[`reshape`](#reshape) and `--replay` keep room only for the images the run
saved, at their sizes.

`--pages` and `--words` are alternatives: either given for one run puts the
other's configured value at auto, both positive at once is refused, and so
are `report_pages` and `report_words` both set in `config.yaml`. A `brief`
report with an explicit `--words` or `--pages` target drops its "keep it
short" guidance while keeping its structure. `--pages` does not raise depth
or budgets; the plan's review shows the target beside the budgets (`pdf
about 10 pages`). Choices on the start screen and serve page are auto, 5,
10, 15 and 20; any integer 1–20 works.

On both, choosing a length in pages or words puts the other at auto, and it
stays there when the first goes back to auto: with `report_words: 1500`,
`/pages 10` then `/pages 0` leaves both at auto for the session.

The finished run shows the PDF's actual page count beside the target (`pdf
8 pages, about 10 asked`) on the terminal card, the serve page and the Pi
extension's result, with the reason when images moved it: `images take part of
the pages asked`, or `room was kept for 3 images, 1 used`. The `.json` saves
`pdf_pages`, `report_spec.pages`, `report_cut_off` and `images.planned` (how
many images room was kept for).

### Tables with your own columns

```bash
drsh -p "Compare the open source feature flag servers" --columns "License,Storage,SDK languages"
```

With `--columns` the program writes the comparison table itself, from the
checked claims, after the answer: a row for each option, and your columns in
your order. The analysis is told to look for each of them. A cell says one of:

- what the supported claims state, with links to the pages the fact-check found
  them on;
- `Disputed`, with every side and its source, when the sources disagree;
- `Not confirmed`, when the claims found did not pass the fact-check;
- `Not found in sources`, when the run has no claim on it.

A run whose analysis failed or stated no claims has the table with your columns and no
rows, in the report, the `.json` and the CSV.

Names are separated by commas, at most 8 of them and 60 characters each.
`--columns` selects `--format table`, and is refused beside another `--format`,
`--tables none`, `--mode instant` or a replayed instant run. Without it, the model writes the tables of
a `--format table` report. Both kinds of run keep the rows in the `.json` as
`table`, and [`drsh export --csv`](#export) writes them as CSV.

### Short reports

For `--format brief`, or a length of 600 words or less (what `--pages` leaves
for the explanation included), the report is written from a pick of the claims:
those behind the approved statements, then the ones with the strongest
[evidence](fact-checking.md#how-strong-the-evidence-is), about one per 25 words.
Claims that conflict are kept or left out together, and the model is asked to
name both sides. The Audit and the `.json` keep every claim.

### Instant answers

```bash
drsh -p "What is a mixture-of-experts model?" --mode instant
```

`instant` searches the question once and answers from the pages found in
one model call, citing them. No plan, clarifying questions, follow-ups,
analysis or fact-check. Pages sharing no words with the question are
dropped; if none remain, the run stops with an error. Measured on four
questions: a median 22 seconds and 5 thousand tokens, against 113 seconds
and 30 thousand for the leanest quick run.

It forces one sub-topic, two pages, no follow-ups or questions,
`--concurrency 1` and a short report with no tables, whatever the config or
other flags say (the run warns). It needs a search engine, and refuses
`--revisit`.

The answer is not fact-checked: the report says so, its confidence is
`unchecked`, and its `.json` has `"instant": true` and no `analysis` or
`fact_check`. The brief's `d` key and the serve page can switch a plan to
instant. Plans, checkpoints and traces record `"instant": true`, so a
checked run is never resumed or replayed unchecked.

### Earlier runs of the question

The brief and the serve page name an earlier run of the same question in
the reports directory, as `drsh kb check` finds it ("Researched before,
yesterday · vendor/Atlas-2 · medium confidence · 2 blocked"), or the closest
related one, and how to open it. Both hints include the recorded model when
available. For a stopped run they show "stopped" and omit the model.
Enter still launches the new plan.

### Editing the plan

The brief lets you rename, add and delete sub-topics. For a script or
editor:

```bash
drsh -p "question" --plan-only > plan.json   # one planner request; images on can add a vision check
$EDITOR plan.json                            # sub_topics: add, delete, rename
drsh --plan plan.json
```

With images on, by `--images on` or `report_images`, `--plan-only` first
checks that the model can see images, unless a pass is cached. The check is
one request besides the planner's, two if the model misreads the test image,
and a failed check stops the command before planning
([Report images](#report-images)).

A plan holds the question, `sub_topics`, the tier (`depth.key`),
`pinned_per_topic`, `no_follow_ups`, `resolve_conflicts` and `academic`
(`on` or `off`, absent for auto), `report` (`{"format": "brief",
"words": 300, "tables": "none"}`), `concurrency`, `effort`, `domains`,
`revisit`, the clarifying `questions` and `clarifications`, and `cost`
(what planning took). Before running, drsh checks the tier, requires one to
eight named sub-topics and recomputes the budget. When renaming a
sub-topic, clear its `query` and `terms`. A plan-only run writes no report
or history.

### Clarifying questions

Before planning, one low-effort call (`clarifier_instructions`,
`reasoning_effort.clarify`) checks whether the question leaves something
open ("best local LLM for coding" on which hardware?) and asks up to three
questions, each with likely readings. A clear question gets none. Pick a
reading or type your own; `skip` leaves one open. The answers guide the
plan, analysis and report (shown as "Read as"), never the fact-check. `c`
in the brief asks again and replans.

Only runs someone can answer ask: not `--jsonl`, `--silent`, a pipe,
`TERM=dumb`, `--plan`, `--resume` or `--replay`. A script asks in two steps:

```bash
drsh -p "best local LLM for coding" --clarify-only -o questions.json   # one model request
# fill in "answers": [{"question": "...", "answer": "..."}]
drsh -p "best local LLM for coding" --answers questions.json
```

`--answers '{"answers":[]}'` asks nothing; an answer with no `question` is
an instruction of your own. Plans, checkpoints, traces and the `.json` keep
the answers.

If the plan step fails after the questions were answered (a spending cap,
a planner error), the answers are saved with the questions and their cost
as `<stem>.<id>.answers.json` in the reports directory, and the error gives
the command to plan from them (`drsh -p "…" --answers <file>`); under
`--jsonl` the `done` event's `answers` field names the file. Answers given
with `--answers` are saved too. A cancelled run, or one with every question
skipped, saves none. For a serve-page run whose reports directory moved
meanwhile, the error carries the answers inline instead.

### Refining the plan

Change a plan in words: `p` in the brief, "refine plan" on the serve page,
"Refine…" in Pi. "Cover quantized models too" is one planner call over the
current plan, edits included; untouched sub-topics stay, and depth, sites,
follow-ups and format don't change. Growing past the depth's count says so
(an `info` event with `"code": "plan-grown"` under `--jsonl`). A plan takes
ten changes of up to 300 characters.

```bash
drsh -p "best local LLM for coding" --plan-only > plan.json
drsh --plan plan.json --refine "cover quantized models too" > plan2.json
drsh --plan plan2.json
```

### Researching only your own sites

```bash
drsh -p "how do Go generics constrain type parameters" \
  --domains go.dev,pkg.go.dev
```

`--domains` confines searches to up to 20 public sites (hosts or URLs,
subdomains included; no private addresses or `localhost`). Before planning,
each site is checked: a scoped search must find pages on it, and one of the
first three must be readable with at least 200 characters. Failing sites are
dropped with the reason; if none pass, the run stops. The results go to
stderr, or as `source` events under `--jsonl`:

| Status | Meaning | Researched |
| ------ | ------- | ---------- |
| `ok` | pages found, one read in full | yes |
| `snippet-only` | pages found, only snippets read | yes |
| `unindexed` | the engine has no pages on the site | no |
| `unreadable` | none of the first three pages readable | no |
| `search-failed` | the search itself failed | no |

Exa and Tavily filter by domain; SearXNG, degoog, OpenSERP and Brave get `site:` operators.
Off-list results, and pages that redirect off the list, are dropped
(`off_scope`; see the
[scraping trust boundary](configuration.md#scraping-trust-boundary)). On
SearXNG, `site:` works only through engines that honour it and still answer
you; if expected sites come back `search-failed` or `unindexed`, enable
Yahoo in `searxng/settings.yml`:

```yaml
engines:
  - name: yahoo
    disabled: false
```

Plans and checkpoints carry the list; `--plan` and `--resume` recheck it.
`--replay` and search off refuse `--domains`. `drsh doctor --domains LIST`
runs the check alone.

### Revisiting pages from earlier runs

`--revisit ID` reads again, live, a page an earlier run saved, by capture ID
from `drsh kb search` (short ID, 8+ character prefix, or full `a1.*` ID),
looked up in `--kb DIR`. Up to ten. A bad, ambiguous or stale ID fails
before any model call. Only the URL enters the run, never the saved text.

Pages are read first by the built-in reader (HTML as `direct/3`). A page
that is a JavaScript shell with JSON-LD or Next.js/Nuxt data goes first to a
configured external scraper, keeping the data reading only if that fails.
If the reader gets a JavaScript shell,
a bot check, an unsupported type or a refusal (`401`, `403`, `429`, `451`),
a configured Firecrawl, Exa or Tavily tries with caching off. A page its site's
`robots.txt` disallows, with `respect_robots` on, is `refused` with the code
`robots` and goes to no other scraper. Revisits
share the page budget: at most `min(10, pages per sub-topic, pages −
sub-topics)`.

A page picked at both its `http://` and `https://` addresses is read once: the
second address is tried only when the first gives no text.

Each outcome is an `info` event with a `revisit` field (`id`, `url`,
`read_url`, `run_date`, `outcome`, `code`, `text`, `text_reason`, `reader`,
`saved_reader`) and a
`revisits` entry in the `.json`; `outcome` is `read`, `gone`, `refused`, `unreadable`,
`out_of_scope`, `target_rejected`, `duplicate`, `budget_skipped` or
`cancelled`. Its `text` says whether the extracted text is `same` as saved,
`differs`, or is `not_comparable` (with `text_reason`: `saved_snippet`,
`no_saved_text`, `saved_text_kind_unknown`, `saved_digest_missing`,
`reader_unknown` or `reader_differs`). `differs` doesn't prove the page
changed. `reader` is what read the page now and `saved_reader` what read the
saved copy, each absent when not recorded. `reader_unknown` means the two are
not both known to be the built-in page reader: with both names present, at least
one is another reader, and the activity line names them.

The audit of a finished run lists them under **Revisited pages**, in
`drsh audit`, `/audit` and `drsh serve`'s Audit view: each page's outcome, the
earlier run's date, where a redirect led, and how the text compared. In
`drsh serve`, a page that was read opens its saved text.

Plans, checkpoints and traces keep the pages, so `--plan` works after the
earlier run is gone. `--revisit` itself is refused with `--plan`,
`--resume`, `--replay`, `--clarify-only` and instant runs.

### Resuming an interrupted run

Once its plan is confirmed, a run saves a checkpoint after each step:
`<reports>/<name>.<id>.partial.json`. A complete run deletes it; a
cancelled, failed or incomplete one keeps it and prints:

```text
checkpoint kept: reports/<name>.<id>.partial.json
resume with: drsh --resume reports/<name>.<id>.partial.json (completed web searches are reused; the analysis and fact-check run again)
```

To continue the most recently updated checkpoint in a directory, run
`drsh --resume-latest --reports DIR` (default `reports`). It skips locked
and unreadable checkpoints. If none qualify, it fails before loading
configuration. Use either `--resume-latest` or `--resume CHECKPOINT`.

A resume reuses the plan and finished searches, searches the rest live, and
reruns every model phase with a fresh `run_timeout`. It refuses `-p`, `--mode`,
`--sources` (and `--depth`), `--topics`, `--no-follow-ups`,
`--resolve-conflicts`, `--academic`, `--format`, `--words`, `--pages`,
`--tables`, `--columns`, `--images`, `--domains`, `--revisit`, `--clarify`, `--clarify-only`,
`--answers`, `--plan`, `--plan-only`, `--refine` and `--replay`;
`--concurrency` and `--effort` override the checkpoint's. A running run locks
its checkpoint (`.<name>.<id>.partial.json.lock`). After rate limits, wait a
few minutes before resuming.

Since a resume redoes the analysis, cancelling during Analyze, Fact-Check or
Summarize takes two `Esc` presses (or two clicks on the serve page) within 5
seconds. `Ctrl-C`, SIGINT and SIGTERM cancel at once.

### Replaying a run

`--trace` records a run's evidence; `--replay` reruns the model phases on it,
to compare prompts or models:

```bash
drsh -p "question" --trace          # reports/<name>/<name>.trace.json
drsh --replay reports/<name>/
OPENAI_MODEL=other/model drsh --replay reports/<name>/<name>.trace.json
```

With or without a trailing slash, `--replay reports/<name>` reads
`reports/<name>/<name>.trace.json`. The trace must be a regular file.

A replay uses the trace's question, plan, recorded follow-ups and searches for
contradicted claims, and fails any search that wasn't recorded. It writes to
`<reports>/replay/` (`-2` for the next), not the history. Sub-agents run one at
a time, so replays of one trace match each other but may differ from the live
run by a page. It refuses `-p`, `--topics`, `--no-follow-ups`,
`--resolve-conflicts`, `--academic`, `--domains`, `--revisit`, `--clarify`,
`--clarify-only`,
`--answers`, `--plan`, `--plan-only`, `--refine`, `--resume`, `--resume-latest`
and `--concurrency`.

`--format`, `--words`, `--pages`, `--tables` and `--columns` reshape a checked replay,
which still reruns the analysis; for a rewrite only, use
[`drsh reshape`](#reshape). `--images on` looks for no new images and makes
no vision calls: it reuses the [images](#report-images) the traced run saved,
each only if the paragraph it illustrates comes out word for word the same. A
run traced without images has none to reuse. `--images off` leaves them out.
Without the flag, a replay follows the traced run's setting.

#### Replaying offline

`--replay-offline` runs a trace again with the model answers it recorded. It
calls no model, searches nothing, and reads no configuration or key:

```bash
drsh --replay-offline reports/<name>/
```

Use it to see what a new drsh version, or a change to its code, makes of the
same answers: the checks on claims, the report and the files are all redone.
It writes where `--replay` does, refuses the same flags, and reports no tokens
or cost. It does not test how drsh parses a model's reply or retries a call,
since a trace keeps the parsed answers.

Each call gets the recorded answer to the same prompt. When drsh now words the
prompt differently, it gets the recorded answer of the same step, and a warning
at the end counts these calls. If the trace has no answer for a call, the
replay stops, names the call and writes no report. A run that `--max-tokens` or
`--max-cost-usd` ended early is replayed to the same point, with the same reason.

A trace from before this option is refused: record a new one with `--trace`,
or run `drsh --replay <trace> --trace`, which calls the model on the old
trace's sources.

### Examples

```bash
drsh -p "question" --output report.md   # also save the report here
drsh -p "question" --mode deep          # wider budget
drsh -p "question" --jsonl              # feed another program
```

## Driving it from another program

`--jsonl` writes one JSON event per line to stdout and nothing else;
warnings go to stderr.

```bash
dir=$(mktemp -d)
drsh -p "question" --jsonl --reports "$dir" > "$dir/events.jsonl"
tail -n 1 "$dir/events.jsonl"   # progress, and at the end the outcome
```

- Every run ends with one `done` event, after its files are written:
  `status` is `complete`, `incomplete`, `failed` or `cancelled`; `detail` is
  the error; `artifacts` lists the files by full path; `checkpoint` is the
  `--resume` file, if any; `answers` is the saved clarifying answers' file
  when the plan step failed. Validation errors end on it too; an unknown
  flag may not.
- For a run started on `serve`'s page whose reports directory was moved or
  replaced meanwhile, `artifacts` lists the files relative to the directory
  the server opened (`<name>/<name>.json`), where they are saved, and
  `checkpoint` is empty: resume it from the page.
- The exit status is non-zero for `incomplete` and `failed`.
- SIGINT or SIGTERM cancels, writes `done`, then exits by that signal; a
  second signal ends it at once.
- A run's files are in a folder named after the question
  (`<reports>/<name>/<name>.json`); asking again saves `<name>-2`.

### Events

- `plan`: once, before the first search, with what `--plan` reads. A
  `--plan-only` or `--refine` step with no result sends `cost` instead.
- `source`: one per `--domains` site, first, with `check` (`domain`,
  `status`, `pages`, `sample`, `chars`, `detail`).
- `info` with `"transient": true`: each second during a model call
  (waiting, thinking, progress, stalls). Retries are `info` too.
- `thinking`: the model's reasoning, at most once a second; `detail` is the
  text added, `status` is `start` on each attempt. Parallel fact-check calls
  carry `part` ("claims c1-c6"); URL-suggestion calls carry `part` and
  `sub_id`.
- `call`: each parallel fact-check call's `state` (`waiting`, `thinking`,
  `writing`, `stalled`, `retrying`, `done`, `failed`), `attempt`,
  `attempts`, `judged`, `asked` and `seconds`.
- `throttle`: a concurrency limit changed: `resource`, `from`, `to`,
  `reason` (`rate-limited`, `recovered`, `saved`), `retry_after_ms`,
  `since_s`, and with `search_fallback` the `engine` whose search limit it is,
  or for the resource `papers` the API's name
  ([Rate limits](configuration.md#rate-limits)), or the `model` when it is a
  phase model's.
- `token`: the run's total `tokens` after each call, `cost_usd` when a
  price is known, and `search_cost_usd`, the part of it paid searches and page
  reads cost (the `report` event carries them for the whole run).
- `phase`, `subagent`, `search`, `read`, `verify`, `citation`, `report`,
  `error`. Every field is in the `Event` struct in
  `internal/ui/events.go`.

Searches and scraping send no heartbeat; silence alone doesn't mean a hang.

[`drsh settings`](#settings) prints the run settings as JSON: each one's
`key`, `label`, `help`, `value`, `choices` (with the exact `arg`, such as
`--no-follow-ups=true`, and what it `implies`), and for counts `flag`,
`max` and `min`. `search_source` is `off`, `public_searxng`,
`configured_searxng`, `configured_degoog`, `configured_openserp`, `hosted` or
`invalid`; with a `search_fallback` it is the first engine's, and
`search_fallback` lists the others in order. `max_tokens` and `max_cost_usd`
are the configured [spending caps](#spending-caps), `0` for none. `run_pages`
is `true` when `drsh serve` has [a page for one run](#a-page-for-one-run), and
`harness_costs` is `true` when drsh counts the call costs a harness reports
(`DEEP_RESEARCH_HARNESS_COSTS`). Programs should offer settings from
this list, not a copy.

[`integrations/pi`](../integrations/pi/README.md) is a [Pi](https://pi.dev)
extension built on this contract (a `deep_research` tool; see the
[Pi setup guide](pi.md)), and
[`skills/deep-research`](../skills/deep-research/SKILL.md) an
[Agent Skill](https://agentskills.io) for coding agents: install with
`/plugin install deep-research --marketplace juanhuttemann/deep-research`
in Claude Code or `npx skills add juanhuttemann/deep-research` elsewhere.

## `serve`

```bash
drsh serve                      # http://localhost:7777
drsh serve --addr 127.0.0.1:0   # any free port
drsh serve --latest
drsh serve --latest --reports ~/research
drsh serve reports/<run>/<run>.json   # open the page on this run
```

| Flag | Default | Meaning |
|---|---|---|
| `--addr HOST:PORT` | `127.0.0.1:7777` | address to listen on |
| `--latest` | off | open the finished run most recently saved or asked about in `--reports` |
| `--reports DIR` | `reports`; with a `<run.json>`, the folder it was saved in | where runs are written; served at `/reports/` |
| `--no-open` | off | don't open the browser |
| `--max-tokens N` | `0` | cap for each run launched from the page, unless the page sets its own; `0` keeps `max_tokens` ([Spending caps](#spending-caps)) |
| `--max-cost-usd N` | `0` | the same cap on estimated cost in US dollars; `0` keeps `max_cost_usd` |

A page for launching runs and auditing them. It opens in the default
browser (`$BROWSER` if set) and is the live view where the terminal UI is
unavailable (a pipe, Git Bash's mintty window on Windows). If the address is
already in use (for example by another `drsh serve`), stop the other server or
pass `--addr 127.0.0.1:0` to bind any free port.

With a finished run's `.json`, the page opens on that run and the printed URL
is the run's. The reports folder it was saved in is served, so a run saved
elsewhere (by the Claude Code skill or the Pi extension) opens too, and runs
launched from the page are saved there. With `--reports DIR`, the run must be
in that folder. A file that is not a finished run is an error.

Use `--latest` in place of a run file or folder. It follows the same
[selection rules as `drsh view`](#view) for flat files and run folders.
If the directory is missing or has no finished runs, `serve` exits before
reading settings or starting the server.

For programs starting `drsh serve --managed`, stdout carries one JSON line
and closing stdin stops the server. Without a run the line contains only
`url`, the server's base address. With a run path or `--latest`, `url` is the
full report address and `opened` says whether the browser opened it.
`opened` is false with `--no-open`, no display or a failed browser launch.

- **Launch**: the question, depth and the start screen's settings, "Only
  these sites" (`--domains`), and a knowledge base of saved pages and prior
  runs (`GET /api/kb/search`, `/api/kb/show`, `/api/kb/check`). The prior runs
  list shows the recorded model when available for each exact or related
  match. Its saved
  sources can be narrowed to some sites, to **cited** ones, to those with
  their **full text** and by the date of their run (`domains=`, `cited=true`,
  `full_text=true`, `since=`, `until=`), with the meaning of
  [`drsh kb search`](#kb)'s flags. The date menu is the one of Recent runs. **latest run** (`latest=true`)
  keeps them to the run [`drsh kb search --latest`](#kb) picks; with no search
  terms it lists that run's sources in citation order, the first 100 on the
  page. With no such run the endpoint answers 404. Partial matches show the
  percentage of query terms matched and the missing terms. An opened source links to the
  run it was saved in, when that run is one the page can open. Checked runs
  ask the clarifying questions, then open the plan for review like the
  brief: edit sub-topics and their queries, depth, follow-ups, format, or
  refine in words.
- **Live run**: the terminal's frame in the browser
  ([surfaces.md](surfaces.md)), plus the model's reasoning. Closing the tab
  doesn't cancel; Cancel does. Interrupted runs offer Resume and Discard.
- **Report**: a Reading view; Audit (every claim, verdict, quote and source,
  how each revisited page went,
  how key figures were computed, sites behind each statement, time, tokens
  and estimated cost per stage), where Claims can be filtered to
  **unconfirmed** or **supported** and Sources to **cited** or **not read in
  full**. The search box beside the Sources filter narrows them further: each
  word must appear in a source's title, address or saved text, ignoring case,
  and part of a word counts. A source opened from the search has every match
  in its saved text marked and opens at the first. Esc clears the box. The
  report also has Copy report; questions and edits
  ([Editing the report](#editing-the-report)); **reshape**
  ([`reshape`](#reshape)); **compare** with any other finished report with a
  body, including incomplete reports and replays (`drsh serve --reports <dir>/replay`
  for replays saved elsewhere). The picker lists exact question matches first,
  then other questions, newest first within each group. Type in **Filter reports**
  to narrow the picker. Each word must appear in the question, title, model
  or label, ignoring case. Opening Compare clears the filter. Both selectors
  put the open report first, followed by all candidates. The picker and both
  selectors show each question and the model when recorded. The two reports
  appear side by side with their questions under a table of
  each run's model, date, format, confidence, blocked statements, supported
  claims, sources, tokens, estimated cost (when either run has one)
  and time. **Blocked** counts conclusions and recommendations the fact-check
  blocked. Compare shows – for this count on instant runs or runs without an
  analysis, and for the date when the run has no timestamp. Use **citations** in
  Compare to show or hide inline source links in both reports; the choice stays
  synced with Reading view.
  **run again** puts the run's question, and
  its sites if it was limited to some, back on the start screen to launch or
  edit. Depth and the other settings stay as the start screen has them.
  **research →** beside one of Audit's **Further searches** does the same
  with that search as the question.
  A source opened in Audit has **revisit in next run**: it stages the page for
  [`--revisit`](#revisiting-pages-from-earlier-runs), up to ten, and a second
  click takes it back. Staged pages show on the start screen, and stay while
  you move between runs in the same tab until a reviewed plan is started or
  you clear them, so **run again** launches with them. Deleting a run on the
  page unstages its pages. When a staged page's run was deleted another way,
  or changed since, the launch is refused before any model call, naming the
  page to remove; the question and the other staged pages stay. The button is
  missing on a source the [knowledge base](#kb) does not have, such as a
  replay's or one with no web address
  (`GET /api/kb/capture?run=<name>/<name>.json&url=…`).
- **Recent runs**: the 50 newest; the search box covers all
  (`GET /api/runs?q=…`); `/?run=<name>/<name>.json` opens one
  (`/?run=<name>.json` for an older run saved straight in the directory).
  Each row shows the model recorded in the run's `.json`, when present,
  wherever the file has it: one with no `model` before its sources is read
  on until it is found.
  Enter part of its name in **model** (`GET /api/runs?model=…`) to match
  it in any case. Runs without a recorded model are skipped while this
  filter is active. The filters cover all runs and combine with the search
  and each other, including depth, confidence, date, **blocked** and
  **incomplete** (`mode=`, `confidence=`, `since=`, `until=`, `blocked=true`,
  `incomplete=true`), with the values and meaning of [`drsh list`](#list)'s
  flags. The date menu offers the last 24 hours, 7 days or 30 days, or
  **custom dates**, where either box may stay empty. It goes by when the run
  was made, so the age in a row can differ: that restarts when you ask
  the run a question. Interrupted runs keep their own
  list, which neither changes. Returning to the start screen clears the
  search and filters.
  With a search or filter, or more runs than the list shows, a line over it
  counts all the matching finished runs with their tokens and estimated cost,
  such as
  `Showing 50 of 127 matching runs · 1.2M tokens · ~$3.40 (100 of 127 runs priced)`.
  The cost is left out when no run has one. A run whose model has no known
  price adds only its paid searches, and is not one of the runs priced.
  `GET /api/runs` sends the same in the headers `X-Total-Count`,
  `X-Total-Tokens`, `X-Priced-Runs` and, when there is a cost,
  `X-Total-Cost-USD` and `X-Total-Search-Cost-USD` for the paid searches' part;
  its body is still the array of up to 50 runs.
  **delete** removes a run's folder (files you added by hand stay) and its
  [knowledge base](#kb) pages after asking; the history keeps a `[deleted]`
  record (`DELETE /api/runs/<name>%2F<name>.json`).
- **Model chip**: switch model as [`/model`](#a-bare-drsh) does.

Config changes, including `HTTPS_PROXY` and `SSL_CERT_FILE` in the config
directory's `.env`, apply to the next run without a restart; variables from
the launching shell need one. One run at a time, but questions don't wait
for it. A reconnecting tab resumes from `Last-Event-ID` (the last 10000
events, else a `gap` event). There is no authentication: it answers only
local requests addressed to `localhost`, `127.0.0.1` or `[::1]`, refuses
cross-site POSTs, and requires `application/json`, so other sites can't
spend your credits.

### Watching runs started elsewhere

With `live_runs: true` ([configuration](configuration.md#configyaml-keys)),
a research run started with `--jsonl` outside the page (the Claude Code
skill, the Pi extension, a script) also copies its events to
`~/.deep-research/live/<id>.jsonl`, with a manifest `<id>.json` naming its
question and reports folder; its stdout is unchanged. The runs of
[`drsh mcp`](#mcp) are copied too. `--clarify-only`,
`--plan-only`, `--refine`, replays, `reshape` and the page's own runs are
not copied. A run holds `<id>.lock` while it runs; files of runs that ended
over 24 hours ago are deleted by the next run.

`drsh serve` started with `live_runs` on checks the folder every 2 seconds.
When idle with exactly one live run, it shows that run; with several, the
start screen lists them under "Live runs". Watching is read-only: a
"watching" tag replaces the setup line (the model shown is serve's, not the
run's), Cancel becomes "stop watching" and leaves the run going, launches
are refused, and once the run ends its report is served from its folder as
`live/<id>/<file>`, without asking, editing, reshaping, comparing or
deleting. A run that ends with no `done` line is shown as failed.

The Pi extension turns `live_runs` on for the runs it starts and opens them
with `/research-watch`
([how](../integrations/pi/README.md#watching-in-the-browser)).

#### A page for one run

`/?watch=<id>` shows one run of the live folder, going or ended, from its
first event. It has an event stream of its own
(`GET /api/events?watch=<id>`), so several runs can be watched at once, each
in its tab, and runs launched from the page or shown by `drsh serve` itself
don't replace it. "Stop watching" leaves that tab only. A run deleted from
the live folder is a 404, and the page says so.

`POST /api/open` with `{"reports": "<absolute folder>"}` opens that page in the
browser for the newest run writing to that folder, and answers
`{"url": "…", "opened": true}`; `opened` is `false` where there is no browser
to open. It opens it under `--no-open` too, which is about the start of
`drsh serve`. A folder with no run in the live folder is a 404.

## `mcp`

```bash
drsh mcp                              # started by an MCP client, not by hand
drsh mcp --reports ~/research --max-cost-usd 0.5
```

| Flag | Default | Meaning |
|---|---|---|
| `--reports DIR` | `~/.deep-research/runs` | where runs are written, and the only folder the tools read. Not `reports`, as the client chooses the working directory |
| `--max-tokens N` | `max_tokens` from the config | cap each run, and all the questions about one run |
| `--max-cost-usd N` | `max_cost_usd` from the config | the same in US dollars |

Serves the [Model Context Protocol](https://modelcontextprotocol.io) on stdin
and stdout, so an agent or desktop app can research and read saved runs
through tools. Set drsh up first (`drsh setup`), then add it to the client.
Most take this form (Claude Desktop's `claude_desktop_config.json`, Cursor's
`mcp.json`):

```json
{"mcpServers": {"drsh": {"command": "drsh", "args": ["mcp"]}}}
```

VS Code's `.vscode/mcp.json` calls the outer key `servers`, and Zed's
`settings.json` `context_servers`. In Claude Code, run
`claude mcp add drsh -- drsh mcp`. A desktop app may not have your shell's
`PATH`: give `command` the full path of the binary if it does not start.

| Tool | Arguments | What it does |
|---|---|---|
| `research_start` | `question` or `resume`; `domains`, `max_tokens`, `max_cost_usd` and the run settings | starts a run and returns its `id` at once |
| `research_status` | `id` | status, phase, sub-topics, sources, tokens and estimated cost |
| `research_result` | `id` | the answer, confidence, blocked statements with the reason, citations, file paths and the whole Markdown report |
| `research_cancel` | `id` | cancels a run this server started, and keeps its checkpoint |
| `research_list` | `limit` (20) | this server's runs, then the finished and stopped ones in the folder, newest first |
| `research_ask` | `id`, `question`, `max_tokens`, `max_cost_usd` | answers from the run's report and saved pages, as [`drsh ask`](#ask) does |
| `kb_search` | `query`, `limit` (10), `domains`, `cited`, `full_text`, `since`, `until` | `drsh kb search --json` |
| `kb_show` | `id` | `drsh kb show --json` |

The run settings are those of the [flags](#flags): `mode`, `topics`,
`sources`, `follow_ups` (`on` or `off`), `resolve_conflicts` and `academic`
(`auto`, `on` or `off`), `format`, `words`, `pages`, `tables`,
`images`, `concurrency` and `effort`. No clarifying questions are asked, and
the plan is not reviewed.

**Runs.** One runs at a time; another `research_start` is refused until it
ends. The other tools answer meanwhile. When the client disconnects, the run
is cancelled and its checkpoint kept. `resume` goes on from a stopped run and
takes only the caps beside it. An `id` is the one `research_start` gave or one
from `research_list`, never a path. Those of `research_start` last as long as
the server; `run_id` and `resume_id` name the files the run left, on a later
server too.

**Caps.** A call's `max_tokens` or `max_cost_usd` can only lower the server's:
a higher one is refused. The server's caps also hold all the questions about
one run together, for as long as the server is up. They are checked before
each model request, so the request that crosses one finishes, and a question
stopped before its answer is an error that says what it used. With no caps
configured or given, nothing is capped. `cost_note` says when a dollar cap
cannot be enforced ([Spending caps](#spending-caps)).

**Questions.** `research_ask` cannot edit the report. Its questions and
answers are saved with the run, where `drsh ask` and `drsh serve` show them.
They are not fact-checked.

To watch its runs in the browser, set `live_runs: true` and run `drsh serve`
([how](#watching-runs-started-elsewhere)).

## `demo`

```bash
drsh demo
drsh demo --audit
drsh demo --audit --claims supported --sources cited
drsh demo --serve
```

Inspects a bundled sample run (Mixture-of-Experts inference cost and
quantization) offline, without configuration, an API key or network access.
Without flags it prints the report as [`drsh view`](#view) does; `--audit`
prints its fact-check claim by claim as [`drsh audit`](#audit) does; `--serve`
opens the sample in the browser as [`drsh serve`](#serve) does (read-only,
from a temporary folder removed on exit). Full scraped page texts are omitted
from the bundled sample.

| Flag | Default | Meaning |
|---|---|---|
| `--audit` | `false` | print the sample's fact-check audit instead of the report; not with `--serve` |
| `--serve` | `false` | open the sample in the browser, offline; not with `--audit` |
| `--claims` | `all` | with `--audit`: `all`, `unconfirmed` or `supported` |
| `--sources` | `all` | with `--audit`: `all`, `cited` or `unread` |
| `--addr` | `127.0.0.1:7777` | with `--serve`: address to listen on |
| `--no-open` | `false` | with `--serve`: do not open the page in the default browser |
| `--no-color` | `false` | plain Markdown or disable ANSI colour |

## `view`

```bash
drsh view --latest
drsh view --latest --reports ~/research
drsh view reports/<run>/<run>.json
drsh view reports/<run>/<run>.json | less
```

For `view`, `audit`, `ask`, `export` and `reshape`, give either a run's
`.json` or [folder](#output-and-exports), or use `--latest` in its place.
`--latest` picks the finished run most recently saved or asked about in
`--reports DIR` (default `reports`). It checks files directly in DIR and
`<name>/<name>.json` one level down, skipping checkpoints, traces, helper
files and replays under `replay/`. An empty or missing directory gives an
error before settings are read.

Prints a finished run's report from its saved files, with no config, key or
network. It shows what `/resume` does: the
[saved edit](#editing-the-report) when one is in effect, marked as a
revision, with the run's confidence, its fact-check counts and notes on its
PDF and images. The questions asked about the run are not printed; for those
use `drsh ask <run.json> --history`.

On a terminal the report is formatted. Through a pipe, or under `NO_COLOR` or
`TERM=dumb`, it is plain Markdown.

| Flag | Default | Meaning |
|---|---|---|
| `--no-color` | `false` | plain Markdown, without colour or formatting |

If the saved edits can't be read, it prints the original report and a warning
on stderr. A run with no report is an error, which names
[`drsh reshape`](#reshape) when that can write one.

## `ask`

```bash
drsh ask --latest -p "Which source gives the price?"
drsh ask --latest --history
drsh ask reports/<run>/<run>.json -p "Which source gives the price?"
drsh ask reports/<run>/<run>.json        # one question per line; an empty line ends it
drsh ask reports/<run>/<run>.json --fresh -p "Which source gives the price?"  # without the earlier questions
drsh ask reports/<run>/<run>.json --history  # print the conversation so far
```

| Flag | Default | Meaning |
|---|---|---|
| `-p`, `--prompt` | | one question; without it, one per line from stdin |
| `--fresh` | off | don't send earlier questions (they stay saved) |
| `--history` | off | print the saved questions, answers and edit notes, and exit; needs no key and asks no model; not with `-p` or `--fresh` |
| `--no-color` | `false` | plain Markdown, no colour or spinner |

Answers questions about a finished run from what it saved: the report, the
claims and their verdicts, and each fetched page's text, read through the
`search_sources` and `read_source` tools. Nothing is searched again. Each
question carries the latest 8 exchanges; the whole conversation is saved in
`<run>.chat.jsonl`, shared with the `ask ▸` box and the serve page. Typing
`/history` instead of a question prints it, with `--fresh` too, without the
model. Answers are not fact-checked. It needs a model with tool calls, and with
`provider: claude`, `ANTHROPIC_API_KEY`. Colour and the spinner need a
terminal and are off under `NO_COLOR` or `TERM=dumb`.

### Editing the report

Ask for a change ("cut the background section") and the model proposes an
edit as a diff, saving nothing. Reply to amend it, or say "save it",
"discard that" or "undo the last edit"; `/save`, `/discard`, `/undo` and
`/diff` do it without the model. A save prints `Saved revision N`. Edits keep
citations, cite only pages the run read, and are not fact-checked. Each
revision is kept in `<name>.edits` and exported as `<name>.r<N>.md` and
`.pdf`; the run's own files never change. Undoing a save deletes that
revision's exports (its text stays in `.edits`).

## `reshape`

```bash
drsh reshape --latest --format brief
drsh reshape reports/<run>/<run>.json --format brief
drsh reshape reports/<run>/<run>.json --words 1200 --tables none
drsh reshape reports/<run>/<run>.json --pages 10
drsh reshape reports/<run>/<run>.json --effort high     # the same shape, written again
```

| Flag | Default | Meaning |
|---|---|---|
| `--format`, `--words`, `--pages`, `--tables` | the run's | the new shape; `--words 0` returns to the format's length, `--pages` replaces words and `--words` replaces pages (both positive are refused) |
| `--columns "A,B"` | the run's | the [table's columns](#tables-with-your-own-columns); `--columns ""` for none |
| `--effort LEVEL` | `auto` | cap the call's reasoning |
| `--jsonl`, `--silent`, `--no-color` | off | as for a run |

Rewrites a finished run's report in one model call, keeping its verdicts,
sources and confidence. It is saved as `<name>-2` and so on, in its own
folder, with `reshaped_from`, and listed as a run of the question. Saved edits are not
carried over. It also writes a report for a run whose report call failed.
The claims are not analyzed again, so `--columns` finds only the criteria the
run's claims already have: it warns about a column none has, and is refused when
none of the columns is there, naming the ones that are.
Refused for instant runs, unanalyzed runs and runs with no page text.
`/reshape` at `ask ▸` does the same: alone it asks for the format, words,
pages and tables in turn, or type them after it without flags, `10p` meaning
10 pages (`/reshape detailed 10p`, `/reshape brief 400 none`).

## `export`

```bash
drsh export --latest --reports ~/research
drsh export reports/<run>/<run>.json                      # its .md and .pdf, made again
drsh export reports/<run>/<run>.json --pdf ~/report.pdf   # only this file
drsh export reports/<run>/<run>.json --csv ~/table.csv    # the table of a --format table run
```

| Flag | Default | Meaning |
|---|---|---|
| `--md FILE` | | write the Markdown to FILE, with its charts and images beside it |
| `--pdf FILE` | | write the PDF to FILE |
| `--csv FILE` | | write the table of a `--format table` run to FILE |

Makes a finished run's Markdown and PDF again from what it saved, with no
key, network or model call: after changing
[`pdf_font`](#pdf-fonts-and-scripts), or to get a newer drsh's PDF layout.
The report's text stays the same; to rewrite it, use [`reshape`](#reshape).

`--csv` makes the table from the run's checked claims, whatever the report's
own tables or a saved edit say: a row for each option and, for each column, its
text, `status` (`supported`, `disputed`, `not_confirmed` or `missing`), `claims`
(their IDs) and `sources`. The columns are those of `--columns`, or else what the
claims are about. A cell a spreadsheet would run as a formula gets a leading `'`.
A run in another format is refused.

Without flags it writes over the run's own `<name>.md` and `<name>.pdf`, and
over `<name>.r<N>.md` and `.pdf` when a
[saved edit](#editing-the-report) is in effect. With `--md`, `--pdf` or `--csv` it
writes only the files named, over any already there, with the edited report
when there is one. Each file written is printed on its own line; warnings go
to stderr.

If a saved image is missing or changed on disk, the run's own files are left
as they are, since the PDF may hold its only copy. `--md` and `--pdf` still
write the report, without that image. The `.json` never changes, so its
`pdf_pages` stays the first PDF's.

## `audit`

```bash
drsh audit --latest
drsh audit reports/<run>/<run>.json
drsh audit reports/<run>/<run>.json --claims unconfirmed
drsh audit reports/<run>/<run>.json --sources unread
drsh audit reports/<run>/<run>.json | grep -A3 "Contradicted"
```

Prints a run's audit from its `.json`, with no config, key or network: the
**Answer**, what was **Not established** and why, every **Claim** with its
verdicts and quotes, the **Sources**, the **Revisited pages** when the run
had any ([how each went](#revisiting-pages-from-earlier-runs)), the **Conflict
follow-ups** when claims were contradicted (each one's status before and after,
[the searches made for it](configuration.md#searches-that-settle-contradictions)
and their pages, or why there were none), and **Further searches**. It is plain text, one item per line, through a pipe.

The audit covers the original report, and says so when a saved edit is in
effect. If the saved edits can't be read, a warning on stderr says that
instead. `/audit` does the same.

`--claims` and `--sources` narrow those two sections, as the filters in
`drsh serve`'s Audit do. The heading then says how many are listed
(`CLAIMS (2 of 9)`), and claims keep their numbers. The counts at the top and
the other sections stay those of the whole run.

| Flag | Default | Meaning |
|---|---|---|
| `--claims` | `all` | `unconfirmed` lists every claim that is not supported, `supported` only those that are |
| `--sources` | `all` | `cited` lists the sources the report cites, `unread` those not read in full (a search snippet only, or never fetched) |
| `--no-color` | `false` | no ANSI colour |

## `verify`

```bash
drsh verify --latest
drsh verify reports/<run>/<run>.json --strict
drsh verify reports/<run>/<run>.json --live
drsh verify reports/<run>/<run>.json --live --json --save
```

Checks a finished run's evidence again: each quote of its fact-check, and each
page its report links to. It needs no config or key, asks no model and never
changes the run's `.json`. By default it is offline: each quote is looked for
in the page text the run saved, and each cited source must have its text there.

Quotations in the report's own prose are not checked, and neither is whether a
quote supports its claim: that is the fact-check's verdict, in
[`drsh audit`](#audit). A run with a saved edit is checked as first written.

`--live` then reads the quoted and cited pages again, a few at once, with
drsh's built-in reader (HTML, plain text and PDFs). It uses no scraping
service, LiteParse or browser, whatever your config says (it reads only
[`respect_robots`](configuration.md#reading-a-site-politely-host-limit-and-robotstxt) from it), reaches no private
address, and keeps a run made with `--domains` to those sites, redirects
included.

| Status | Meaning |
|---|---|
| `verified` | the quote is in the text; for a source, the run holds its text, or with `--live` the page can still be read |
| `offset_changed` | the quote is still on the live page, at another place in its text |
| `mismatch` | a quote the run once found is no longer in the saved text, or on the live page |
| `unreachable` | the page was not read; `code` says why (`404`, `403`, `challenge`, `robots`, `scrape_failed`) |
| `not_comparable` | the quote was not found, but the texts can't be compared, or the page gave no readable text |
| `skipped` | not checked: see `reason` |

A quote missing from the live page is a `mismatch` only when the same version
of the built-in reader read both texts in full. When it did not, `reason` says
why, and a quote that is found is `verified` with the same `reason`, its
position not compared:

- `saved_snippet`: the run had only a search snippet.
- `reader_unknown`, `reader_differs`: another reader, or another version, read
  the page for the run. PDFs always count as `reader_unknown`.
- `no_saved_text`: the run's `.json` does not hold the page's text.
- `live_text_cut`: the page is longer than the reader's 40,000-byte cap.
- `position_unknown`: the quote was found only with a broken word joined or in
  the page's markup.

A quote the fact-check never found is `skipped` with reason
`not_located_in_run`, also with `--live` when it is still not found or its page
can't be read. Found now, it is `verified` with that reason, as there is no
earlier position to compare. A report link to a page that is none of the run's
sources is `skipped` with reason `not_a_run_source`: the run holds nothing to
back it, and `--live` does not read it.

The other reasons are `not_in_saved_text`, `not_on_live_page`, `no_live_text`, and
`off_scope` or `target_rejected` for a page `--live` may not read.

The terminal lists what did not plainly verify; the receipt has everything.

| Flag | Default | Meaning |
|---|---|---|
| `--live` | `false` | read the quoted and cited pages again |
| `--strict` | `false` | exit non-zero on any `mismatch` or `unreachable`, or when nothing could be verified |
| `--json` | `false` | print the receipt instead of the summary |
| `--save` | `false` | save the receipt beside the run as `<run>.verify.json`, over an earlier one |
| `--no-color` | `false` | no ANSI colour |

Without `--strict` a completed check exits 0 whatever it found.

The receipt has `receipt_version` (`"1"`), `checked_at`, `drsh_version`,
`reader` (the built-in reader's version), `mode` (`saved` or `live`), `run`
(`file`, `timestamp` and the `.json`'s `sha256`), `counts` by status for
`quotes` and `citations`, and the two lists:

- `quotes`: `verdict` (its place in `fact_check.verdicts`), `claim`, `page`,
  `quote`, `status`, `reason`, and `saved_offset` and `live_offset`, the
  characters before the quote in the page's text as quotes are compared with
  it: links as their labels, emphasis removed, spaces collapsed.
- `citations`: `url`, `title`, `status`, `reason`, and with `--live` `text`
  (`same`, `differs` or `not_comparable` with `text_reason`), which compares
  the whole text with the saved one.

With `--live` both also have `code`, `reader`, `saved_reader`, and `read_url`
when a redirect moved the page. Two offline receipts of one run by one drsh
version differ only in `checked_at`.

## `list`

```bash
drsh list
drsh list -q "reasoning models" --model claude -n 5
drsh list --mode deep --confidence low
drsh list --blocked
drsh list --all
drsh list --model claude --totals
drsh list --since 7d --totals
drsh list --since 2026-01-01 --until 2026-01-31
drsh list --json
```

Lists past runs from `data_file`, newest first, with title, confidence,
blocked count, sources, tokens, estimated cost (`Cost: ~$0.14`, left out when
no price was known), model, tier, duration and the `.json` path
(`Report: <path>`, for [`drsh view`](#view) and [`drsh ask`](#ask)). Runs
whose `.json` is gone are hidden unless `--all`.

| Flag | Default | Meaning |
| ---- | ------- | ------- |
| `--query`, `-q TEXT` | — | every word must appear in the title, question or model |
| `--model TEXT` | — | substring of the model name |
| `--mode TIER` | — | `quick`, `standard`, `deep` or `instant` |
| `--confidence LEVEL` | — | `high`, `medium`, `low`, `unchecked` (instant runs) or `unknown` (none recorded) |
| `--blocked` | off | only runs with a conclusion or recommendation the fact-check did not approve |
| `--incomplete` | off | only runs that ended with an error |
| `--since WHEN` | — | only runs made at or after this time |
| `--until WHEN` | — | only runs made at or before this time |
| `--limit`, `-n N` | unlimited | newest N matches |
| `--all` | off | include runs whose `.json` was deleted, as `[deleted]` |
| `--totals` | off | add the tokens, estimated cost and duration of all matches, those past `--limit` included |
| `--json` | off | print `{"runs": [...], "total": N, "skipped": M}` |

A run is listed when it matches every filter given, and `total` counts those
matches before `--limit`. `--mode` leaves out older runs that recorded no
tier, `--mode standard` included; `--blocked` leaves out runs that were never
fact-checked.

`--since` and `--until` take a date (`2026-01-31`, in local time; `--until`
includes that whole day), an RFC 3339 time (`2026-01-31T15:04:05Z`) or an age
counted back from now (`90m`, `24h`, `7d`). They bound `--totals` too. Older
records with no timestamp match neither. A value in another form, or `--since`
after `--until`, is an error and prints no list.

Each `--json` entry has `timestamp`, `question`, `confidence`, `findings`,
`fetched` and `tokens`, and when known `id`, `title`, `model`, `provider`,
`depth`, `cost_usd`, `search_cost_usd`, `duration_ms`, `json_path`, `blocked`, `deleted` and
`error`.

`--totals` ends the list with one line, such as
`Total: 3 runs | Tokens: 7000 | Cost: ~$0.75 (2 of 3 runs priced) | Duration: 1m42s`.
The cost is left out when no run has one, and names the part of paid searches
and page reads: `~$0.75 (search ~$0.12)`. A run whose model has no known price
adds only that part, and is not one of the runs priced. With `--json` it adds
`"totals": {"runs", "priced_runs", "tokens", "cost_usd", "search_cost_usd", "duration_ms"}`,
without the costs there are none of. Runs whose `.json` was deleted
count only with `--all`.

History records keep 4000 characters of each page; the full text is
in the run's `.json`.

## `delete`

```bash
drsh delete reports/<run>/<run>.json                 # a finished run, after asking
drsh delete reports/<name>.<id>.partial.json --yes   # a stopped run's checkpoint, without asking
```

| Flag | Default | Meaning |
|---|---|---|
| `--yes`, `-y` | off | delete without asking; needed when stdin is not a terminal |

Deletes one saved run, with no config, key or network. A finished run goes
with every file drsh saved for it: report, PDF, trace, questions, edits,
verification receipt, images, and the charts no other run uses. Its folder goes too, unless you
added files of your own, which stay. Its [knowledge base](#kb) pages go with
it; the history keeps a record, which [`drsh list --all`](#list) shows as
`[deleted]`. A [replay](#replaying-a-run) is deleted the same way. Without its
[checkpoint](#resuming-an-interrupted-run), a stopped run can't be resumed.

It shows the run's question and path and deletes only on `y` or `yes`, then
prints `deleted <path>`. Any other answer deletes nothing and exits 0. It
refuses, with a non-zero exit, a checkpoint whose run is still active, a run
being asked about or edited in another session, a trace on its own, a plan, a
link, and any other file that is not a run.

## `kb`

```bash
drsh kb search "attention mechanism" [--limit 10] [--full-ids] [--reports DIR] [--json]
drsh kb search "attention mechanism" [--domains arxiv.org,github.com] [--cited] [--full-text]
drsh kb search "attention mechanism" [--since WHEN] [--until WHEN]
drsh kb search --run reports/ice [query] [--cited] [--full-text] [--domains LIST] [--since WHEN] [--until WHEN] [--limit 10] [--full-ids] [--json]
drsh kb search --latest [query] [--reports DIR]      # the newest finished run, with the same flags as --run
drsh kb show <capture-id> [--reports DIR] [--json]
drsh kb check "<question>" [--limit 10] [--reports DIR] [--json]
drsh kb list [--state complete|failed|stopped] [--limit 20] [--reports DIR] [--json]
drsh kb list [-q "words"] [--model NAME] [--mode TIER] [--confidence LEVEL] [--blocked]
drsh kb list [--since WHEN] [--until WHEN]
drsh kb domains [--since WHEN] [--until WHEN] [--limit 20] [--reports DIR] [--json]
```

Searches the pages saved runs kept, and lists the runs, in the reports
directory, its immediate subdirectories (each run's folder, or a Pi or skill
run's), and a run's folder one level below those. Files only: no key or
network.

- `search`: full-text search (SQLite FTS5) over titles, URLs and saved
  text, ignoring case and accents; words of four or more characters match
  longer words too. Search drops common English words and counts repeats once.
  A one-word query needs that word, a two-word query needs both, and longer
  queries need at least half the words in the title and URL together or in
  the saved text alone. When a query mixes subject words with generic terms
  such as “longest” or “world”, the match must include a subject word.
  For multi-word searches of saved text, two matching words must fit in a
  32-token span, including a subject word for mixed queries. Search ignores
  link and image destinations in saved text. Results rank by the share of
  query words in the best qualifying group, then by BM25 relevance, with
  titles weighted most. For partial matches, text output shows the rounded
  percentage of query terms matched and the terms missing from that group.
  JSON gives the fraction in `best.match.coverage` and the missing terms in
  `best.match.missing`.
  Results are grouped by page. `--limit` is 1–100. These filters narrow it,
  and a source must pass every one given:
  - `--domains LIST`: on these sites or their subdomains (`go.dev` also finds
    `pkg.go.dev`). Hosts or URLs, comma-separated or repeated, up to 20
    public sites. A source without a web URL is on no site.
  - `--cited`: cited in its run's report. Older runs did not record this, so
    their sources are left out.
  - `--full-text`: saved with the page's text, not a search snippet or nothing.
  - `--since WHEN`, `--until WHEN`: saved by a run dated at or after, or at or
    before, WHEN: a date, an RFC 3339 time or an age such as `30d`, as in
    [`drsh list`](#list). Sources of runs with no date are left out. A value in
    another form, or `--since` after `--until`, is an error and prints no JSON.

  Use `--run` with a finished run's JSON path or its folder under `--reports`
  (for example, `reports/ice/ice.json` or `reports/ice`). Paths are relative
  to the working directory or absolute. Omit the query to list captures in
  citation order, or include it to search only that run. The same filters
  apply. Each result contains one capture, and `--limit` counts captures.
  Without a query, JSON has an empty `query` and zero match coverage.

  Use `--latest` in place of `--run` for the finished run most recently saved
  or asked about in `--reports`. It looks where [`drsh view --latest`](#view)
  does, but passes over runs this search cannot read: failed runs, and reports
  reshaped from a finished run. So after a reshape it can pick another run,
  if that one was saved or asked about later than the original; each result
  names its run, and `--run` picks one. When none is left, or with `--run` as
  well, it is an error and prints no JSON.

  Across runs, `--limit` counts only pages with a source that passes. The filters choose a
  page's `best` capture; its other captures are listed and counted whether
  they pass or not.
- `show`: one capture's run, saved text and fact-check quotes.
- `check`: earlier runs of the same question (`complete`, `failed` or
  `stopped`), plus `related` ones, with tier, recorded model, confidence and blocked count.
- `list`: every run saved there, newest first, with date, state, path, title
  (the question when it has none), tier, recorded model, confidence and blocked count.
  `--limit` is 1–100. A report reshaped from a finished run is not listed, and
  several reshaped from one failed run count once. It reads the folder, so it
  finds runs from Pi, a skill or another machine; [`drsh list`](#list) reads
  this machine's history instead. A run is listed when it matches every filter
  given:
  - `--state STATE`: `complete`, `failed` or `stopped`.
  - `--query`, `-q TEXT`: every word appears in the title or question,
    ignoring case.
  - `--model NAME`: the recorded model name contains NAME, ignoring case.
    Runs without a recorded model, including checkpoints, are left out.
  - `--mode TIER`: `quick`, `standard`, `deep` or `instant`. Runs that
    recorded no tier, stopped ones included, are left out.
  - `--confidence LEVEL`: `high`, `medium`, `low`, `unchecked` (instant runs)
    or `unknown` (none recorded, as in stopped runs).
  - `--blocked`: a conclusion or recommendation the fact-check did not approve.
  - `--since WHEN`, `--until WHEN`: dated at or after, or at or before, WHEN:
    a date, an RFC 3339 time or an age such as `7d`, as in
    [`drsh list`](#list). A stopped run's date is when its checkpoint was last
    written. Runs with no date are left out.

  `check` and `list` read each run's `.json` up to its sources, not its saved
  pages. A file whose keys are in another order, or that lacks one every run
  has before them, such as `model`, is read whole. If only its `title`,
  `error` or `reshaped_from` was moved after the sources, that key is not seen.
- `domains`: the sites your runs could not read, most failed pages first, with
  the reasons and the setting that may help. A site is listed once 2 of its
  pages failed; a page counts once per run, and as read if any try read it.

  | What failed | Suggested setting |
  | --- | --- |
  | pages with no text, often built by JavaScript | `browser_path` |
  | refusals (401, 403, 429, 451) and bot checks | `scraper`, an external service such as Firecrawl |
  | PDFs that gave no text | `liteparse_path` |

  Pages that are gone (404, 410) or that `robots.txt` disallows are shown but
  are not failures. The command does not read your configuration, so a setting
  it suggests may already be set. It also totals the cited academic papers by
  how much of each was read: in full, the abstract only, or not at all.

  `--limit` is 1–100, and `--since` and `--until` work as in `list`. Runs that
  ended in an error count here; replays and reshaped reports do not. Runs saved
  by older versions did not keep every reason: those pages show as
  `reason not saved` and get no suggestion.

The index lives in the user cache directory (`~/.cache/deep-research/kb/`,
honouring `$XDG_CACHE_HOME`; `~/Library/Caches/deep-research/kb/` on macOS;
`%LOCALAPPDATA%\deep-research\kb` on Windows). It copies all saved text
(about 106 MB for 312 runs), updates on each search, and is safe to delete.

A capture ID (`a1.*`) names a run file, its version and a page; `short_id`
is 12 hex characters. Text output shows short IDs (`--full-ids` for full).
`show` and `--revisit` take either, or an 8+ character prefix. When the run
file changed, search again.

Not searched: checkpoints, traces, replays, reshaped reports, edits, helper
files, hidden files, failed or incomplete runs, symlinks, and anything
deeper than one subdirectory but a run's own folder in it.

### `--json`

One document on stdout; arrays are always present, unknowns `null`.

```json
{"kb": 1, "query": "…", "root": "reports",
 "results": [{"url": "<canonical>", "best": {"id": "a1.…", "short_id": "…", "url": "…", "title": "…",
   "search_query": "…", "status": "ok", "cited": true, "text_kind": "page_text",
   "match": {"metadata": false, "page": true, "coverage": 1}, "excerpt": "…",
   "run": {"path": "…", "question": "…", "title": "…", "run_date": "…",
           "instant": false, "fact_checked": true}},
   "other_captures": [{"id": "…", "short_id": "…", "path": "…", "run_date": "…", "matched": true}],
   "captures_total": 2}],
 "skipped": [{"path": "…", "reason": "not_a_run"}],
 "unread": 0,
 "error": null}
```

`show` prints `{"kb": 1, "capture": {…}, "error": null}` with `id`,
`short_id`, `path`, `artifact_sha256`, `url`, `canonical_url`, `title`,
`search_query`, `status`, `cited`, `text_kind`, `text`, `text_sha256`,
`reader` (`direct/3`, `direct-pdf/1`, `browser/1`, `liteparse`, `firecrawl`,
`exa/search`, `exa/contents`, `tavily/search`, `tavily/extract` or `null`),
`run`, `passages_available` and `passages` (`quote`, `located`, `verdict`,
`claim`).

`check` prints `{"kb": 1, "question": "…", "root": "reports", "runs":
[{"path": "…", "question": "…", "title": "…", "run_date": "…", "state":
"complete", "model": "vendor/atlas", "depth": "standard", "confidence": "high", "blocked": 2}],
"total": 1, "related": […], "skipped": […], "unread": 0, "error": null}`.

`list` prints `{"kb": 1, "root": "reports", "runs": […], "total": 1,
"skipped": […], "unread": 0, "error": null}`, its `runs` with the same fields
as `check`'s. Both omit `model` when the run recorded none. `total` counts the runs that match the filters, before
`--limit`; `skipped` and `unread` cover the whole folder, whatever the
filters.

`domains` prints `{"kb": 1, "root": "reports", "domains": [{"domain":
"docs.example", "runs": 2, "pages": 5, "read": 1, "failed": 3, "gone": 1,
"robots": 0, "failure_rate": 0.6, "reasons": [{"code": "403", "pages": 3}, …],
"fixes": [{"setting": "scraper", "pages": 3}]}], "total": 1, "sites": 40,
"runs": 12, "papers": {"full_text": 4, "abstract_only": 2, "not_accessible": 1},
"skipped": […], "unread": 0, "error": null}`. `total` counts the sites listed
without `--limit`, `sites` every site tried, and the code `unknown` is a reason
the run did not save.

`text_kind` is `page_text`, `search_snippet`, `unknown` or `null`.
`error.code` is `root_unreadable`, `not_found`, `stale_capture`,
`capture_unreadable`, `invalid_id` or `ambiguous_id`. A `skipped` reason is
`unreadable`, `invalid_json`, `not_a_run`, `unsupported_run`, `errored_run`
or `too_large`. An error exits 1.

## `setup`

| To set up or change | Run |
| ------------------- | --- |
| everything (the first time) | `drsh setup` |
| only the model | `drsh setup model` |
| only the web search | `drsh setup search` |
| only page extraction | `drsh setup scraper` |

Each step starts on your current choice. Nothing is saved until you confirm
the review, which warns about overriding environment variables. The check uses
what a run would: a saved setting hidden by a `DEEP_RESEARCH_*` variable that
holds only spaces counts as not set. When a stored key cannot be read, as with
a locked password manager, the search and page steps still start on your saved
settings; an engine whose own key is locked cannot be checked.

- **Model**: any provider's model; a free check of the key and [the model](#the-model-line) follows.
  `drsh setup model` alone then offers [backups](configuration.md#falling-back-to-another-model-provider)
  (`model_fallback`): the providers whose key is stored or in the environment,
  each with its default model or the one `config.yaml` names. Space adds or
  removes one, numbered in the order they are tried; `m` chooses another of its
  provider's models, from the list or by typing its ID. The `[+]` rows add a
  model of a provider with no default one to offer: local Ollama, your
  [custom endpoint](configuration.md#a-custom-endpoint-as-a-backup) once its key
  is stored or in the environment, and a provider whose default model you just
  picked as the main one. Enter confirms; "no fallback" clears them. Backups you leave as they are are
  not written again; one whose key is no longer stored is marked and not kept. A Claude model takes no backups, so the step is skipped,
  and the review warns when a `model_fallback` would stop its runs.
  Confirming the review checks every backup before saving, changed or not, with
  the free check of [`drsh doctor --only model`](#the-model-fallback-lines): no
  model tokens, but Ollama loads a backup's model to read its context. A key stored as a
  [`!command`](configuration.md#stored-keys-drsh-login) is run then; the review
  names it first. If a backup fails you can check again, edit, save anyway or quit.
- **Web search**: public SearXNG (default), local SearXNG in Docker, your
  own SearXNG, your own degoog, your own OpenSERP, Exa, Tavily, Brave, or none
  (the model suggests URLs; see
  [When search fails](configuration.md#when-search-fails)). `drsh setup search`
  alone also offers a [fallback](configuration.md#falling-back-to-another-engine),
  one engine to ask when that one fails; for several, use `--fallback`. For
  SearXNG as the fallback, enter its address, or `auto` for public instances.
- **Page extraction**: the built-in reader (default), none, Firecrawl
  self-hosted or hosted, Exa or Tavily.

### Without a terminal

```bash
echo "$KEY" | drsh login --provider openrouter --model openrouter/free --key-stdin
drsh setup model --fallback nvidia,google-ai-studio      # backups, tried in order when the model's provider fails
drsh setup search --engine searxng                       # public instances
drsh setup search --engine searxng --url http://localhost:8888
drsh setup search --engine degoog --url http://localhost:4444
drsh setup search --engine openserp --url http://localhost:7000
echo "$EXA_KEY" | drsh setup search --engine exa --key-stdin
drsh setup search --engine off                           # no web search
drsh setup search --fallback degoog,openserp             # asked, in order, when the engine fails
drsh setup scraper --scraper firecrawl --url http://localhost:3002
echo "$FC_KEY" | drsh setup scraper --scraper firecrawl --url https://api.firecrawl.dev --key-stdin
drsh setup scraper --scraper direct                      # the built-in page reader
drsh setup scraper --scraper none
```

| Flag | Meaning |
| ---- | ------- |
| `--engine` | `setup search`: `searxng`, `degoog`, `openserp`, `exa`, `tavily`, `brave` or `off` |
| `--fallback` | `setup search`: engines to ask, in order, when the first fails, or `off`; each needs its address or key saved already. Without `--engine`, the first engine stays |
| `--fallback` | `setup model`: [backup providers](configuration.md#falling-back-to-another-model-provider) to try, in order, each `provider` or `provider:model`, or `off`. Each needs its key stored already ([`drsh login --keep-model`](#login-model-logout)), or `OPENAI_API_KEY` set for it; `ollama` needs none. The model and the keys stay as they are. Each backup is checked before saving, as in `drsh doctor --only model`: its server, key and model, with no model tokens. A stored `!command` key is run for it. When `DEEP_RESEARCH_MODEL_FALLBACK` is set, the list given here is still the one checked |
| `--scraper` | `setup scraper`: `direct`, `none`, `firecrawl`, `exa` or `tavily`; needs web search on |
| `--url` | SearXNG address(es), degoog's, OpenSERP's or Firecrawl's |
| `--key-stdin` | read the service's key from stdin (a degoog needs one only when it protects its search routes) |
| `--no-check` | save without checking: no request is made and no backup's `!command` key is run. `setup model` takes it only with `--fallback` |

A failed check saves nothing.

### Where it saves

Keys in `auth.json`, the model in `model.json`, its backups and search settings in
`config.yaml`, all in the config directory; never `.env`. See
[configuration](configuration.md#what-drsh-setup-writes).

## `init`

```bash
drsh init
drsh init --docker
```

Writes `config.yaml` and a `.env` template to the config directory, never
overwriting. `setup` does more; `init` is for scripts.

`init --docker` also writes `docker-compose.yml` and `searxng/settings.yml`
for a SearXNG on `127.0.0.1:8888` with more engines enabled, sets
`search_engine` and `searxng_url` in `config.yaml` unless search is already
set, and prints the command to start it:
`docker compose -f <config dir>/docker-compose.yml up -d`. This is the
recommended search setup. Firecrawl is separate ([services.md](services.md)).
It warns about variables in your shell or `.env` that override these settings.
If the `.env` cannot be read, it still writes the files, says that its
variables were not checked, and runs stop until the file is fixed.

## `login`, `model`, `logout`

The model step of [`setup`](#setup) alone.

```bash
drsh login              # pick a model, paste its provider's key if it needs one
drsh login --new-key    # the same, replacing the stored key
drsh login --keep-model # store a provider's key and keep the model runs use now
drsh model              # the same picker; for switching models
drsh logout openrouter  # remove a stored key
drsh logout exa         # or a search service's
```

Pick a provider, then a model (type to filter, Esc to go back, "other model
ID…" for an unlisted one). A missing key is asked for, and a free check of the
key and [the model](#the-model-line) comes before saving. If it could not
verify the key, a `note:` says so. "Ollama" lists the models of the Ollama at
`http://localhost:11434/v1` and needs no key; a key already stored or set for
that address is used. "Custom endpoint" takes a base URL and lists its
`/models`. `logout` alone removes the only key or lists them.

```bash
echo "$KEY" | drsh login --provider openrouter --model openrouter/free --key-stdin
drsh login --provider ollama --model qwen3.5:4b
echo "" | drsh login --provider custom --base-url http://localhost:8000/v1 --model qwen --key-stdin
echo "$KEY" | drsh login --provider nvidia --key-stdin --keep-model   # a model_fallback backup's key
```

| Flag | Meaning |
| ---- | ------- |
| `--new-key` | ask for the key even when one is stored |
| `--provider` | provider ID (`ollama` for a local Ollama, `custom` for your own endpoint) |
| `--model` | model ID; with `--keep-model` it is only used to check the key, and may be left out for a provider that has a default model |
| `--base-url` | endpoint for `--provider custom`, or for `ollama` when it is not at `http://localhost:11434/v1`; refused for any other provider, whose endpoint is fixed |
| `--key-stdin` | read the key from stdin; without it the stored or environment key is used, and `ollama` needs none |
| `--keep-model` | check and store the key without changing the selected model, for a [`model_fallback`](configuration.md#falling-back-to-another-model-provider) backup. Each provider keeps one key, so one for another `custom` or `ollama` address is refused when it would replace the key of the endpoint runs use now, whether the environment, the saved selection or `config.yaml` names it, the key of a saved selection the environment overrides, or the key a configured `model_fallback` backup uses |

Where the files go: [configuration.md](configuration.md#stored-keys-drsh-login).

## `settings`

```bash
drsh settings        # the run settings, their choices and flags, as JSON
```

The settings a run would take now, for programs ([Events](#events)). No key
needed.

## `config`

```bash
drsh config          # the configuration in effect and where it comes from
drsh config --json   # the same as one JSON object
```

Shows what a run would use, without the network and without a key: for a setup
choice that seems ignored, or to check a CI environment. It prints

- the config directory, which of its files are there, and any
  `config/config.yaml` or `.env` in the working directory that holds
  deep-research settings but is not read;
- the model, its endpoint and provider, the search and page reading settings,
  the run defaults, limits and caps, and each phase's
  [model](configuration.md#a-model-for-one-phase) and reasoning effort;
- where the model's key, the key of each `model_fallback` backup and phase model, and the key of
  each search service in use, comes from: `auth.json`, a variable and where it
  was set, `config.yaml` or `none`. An `ollama` backup needs no key, so `none`
  is fine there;
- every environment or `.env` variable that sets a `config.yaml` key, with the
  resulting value and the different value it replaces in `model.json` or
  `config.yaml`. An API key's variable is listed by name, with `not used` when
  a run would not send it.

With `provider: claude` and no API chosen over the subscription, a run tries
Claude Code first: the output says so and marks the endpoint and key as the
fallback (`model.claude_code_first` in the JSON), without checking whether
Claude Code is signed in.

Keys are never printed, and addresses lose their credentials. A stored
[`!command` key](configuration.md#stored-keys-drsh-login) is not run: it shows
as `auth.json (command, not run)`. A missing key is not an error here; a
configuration that does not load is, with nothing on stdout and an error that
names the setting but not its value. Whether the
services answer is for [`drsh doctor`](#doctor).

In the JSON, `search`, `run`, `models`, `limits`, `app` and `reasoning_effort` hold the
`config.yaml` keys with their values, `model.key`, `model.fallback_keys` (in the
order of `model.fallback`, left out with no backups), `model.phase_keys` (each
`models.<phase>` that is set) and `service_keys` say where
keys come from, and `environment` lists the variables.

## `doctor`

```bash
drsh doctor
drsh doctor --domains go.dev,pkg.go.dev   # also check a site list
drsh doctor --only model                  # the model check alone, with a local server's context
drsh doctor --only search                 # the search check alone
drsh doctor --only scraper                # page and PDF reading alone, with the browser if set
drsh doctor --images                      # also check that the model can see images
drsh doctor --only vision                 # that image check alone
drsh doctor --pdf https://example.com/report.pdf   # read one PDF, nothing else
drsh doctor --json                        # one JSON document, for scripts
```

The full check covers the `config.yaml` read, the model endpoint and key
(and where the key came from; an OpenRouter key's usage; for
`provider: claude`, subscription or key), the
model's `vision` status, the search backend, the scraper, what reads PDFs
(running `lit --version` if `liteparse_path` is set), the browser if
`browser_path` is set (does it start headless, and which version:
[services.md](services.md#rendering-script-built-pages-with-a-local-browser-optional)),
and each `--mode`'s request budget. A model on your own machine or network
also gets a [`context` line](#the-context-line), and each backup in
`model_fallback` a [`fallback` line](#the-model-fallback-lines), and each model in
`models.<phase>` a [`phase` line](#the-phase-lines). `--domains` checks sites too; `--only search` checks search
alone. Each engine in `search_fallback` gets a `fallback` line and one query,
which a hosted engine charges for. One without its address or key is `✗`, as no
run starts with it, and the others are still checked.

`--only model` checks the model alone: its [`model` line](#the-model-line) and,
for a server on your machine or network, its [`context` line](#the-context-line),
the [`fallback` lines](#the-model-fallback-lines) of `model_fallback` and the
[`phase` lines](#the-phase-lines) of `models.<phase>`. When
[`fact_check_max_calls`](configuration.md#fewer-fact-check-calls) or
`models.recheck` changes how many requests a run makes, it also prints the
`budget` line of the full check.
Use it after changing the model, its key, a backup, a phase model or a local server's context. It spends
no model tokens, whatever `report_images` is, makes no search and reads no
page, so broken search settings or a locked search key do not stop it. It
refuses `--domains` and `--images`.

`--only scraper` checks what reads pages: the `scraper` line, the `pdf` line
and, if `browser_path` is set, the `browser` line. Use it after changing
`scraper`, `liteparse_path` or `browser_path`. It asks neither the model nor a
search engine, so a missing or locked key of theirs does not stop it; the key
of the service that reads pages is still needed. A hosted scraper charges for
the one page read. It refuses `--domains`, `--images` and `--pdf`.

Only the [vision probe](#report-images) spends model tokens. With
`report_images` on, `--images` or `--only vision`, doctor sends a test
image to the model unless it has a cached pass. If the model misreads the
image, doctor tries once more, with a new image, only if the check is still
below its [configured spending caps](#spending-caps). That is at most two
images, not two requests: when the provider fails, the same image is sent
again, up to `model_call_retries` times
([Report images](#report-images)).

`--images` and `--only vision` tell you whether the model can be used with
`--images on` while `report_images` is off. `--images` adds the image check to
the others; `--only vision` makes it alone, without asking search or the
scraper or running the commands that print their keys, and refuses
`--domains`. Both report a cached pass without a new
request, and exit non-zero with a fix when the check fails. `--images` is a
switch, without the `on` or `off` a run takes, and does not go with
`--only model`, `--only search` or `--only scraper`.

Lines are `✓` (fine), `!` (works, at lower quality) or `✗` (broken), with an
`→` fix. It warns about a search returning nothing, about no scraper behind
SearXNG, degoog, OpenSERP or Brave, about public SearXNG (which often refuses later
searches), about a local model's context, and about a stale `config/config.yaml` or `.env` in the working
directory. A search engine that fails while a fallback answers is a warning
too, as is a model backup that fails while the model itself passes. It ends with `ready to run`, or exits non-zero.

### The `model` line

Doctor, `setup`, `login` and `model` read the endpoint's `/models` list. Some
servers show that list to anyone, so drsh also asks for it without your key. If
that works too, or you gave no key, it sends an empty request (`{}`) to
`/chat/completions`, which names no model and has no messages, to see whether
the key is refused. None of this spends tokens or runs the model. OpenRouter's
key is checked at its own `/key` instead.

- `<model> via <host> answers`: the endpoint lists the model and checked the key.
- `<host> lists <model>; the key was not verified`, or without a key `whether a
  run needs a key was not verified`: the list does not depend on the key, and
  the empty request was not refused for it. Many local servers that need no key
  read this way. The setup passes, and `login`, `model` and `setup` say the same
  after saving.
- `✗ <host> lists its models to anyone but refused the key`, or `needs a key`:
  the empty request got a 401 or 403, as a run would. A scripted login saves
  nothing; the menus offer another key, or saving anyway.
- `<host> answers, but does not list <model>; only the endpoint and key were
  checked`: the list does not settle it. Hosted providers can take names they
  do not list, and so can some local servers: one whose list is empty or has a
  wildcard, a llama.cpp server with one model, Ollama for its cloud models, and
  LM Studio for a model's key. When the key was not checked either, the line
  says `only the endpoint was checked` and which of the two notes above applies.
- `✗ <model> is not in the model list of <host>`: a server on this machine or a
  local network (as for the [`context` line](#the-context-line)) lists other
  models only. Pull or load the model, or pick another with `drsh model`. Nothing
  is saved and the previous model stays; the menus do not offer to save it
  anyway, as they do after other failures.

With `provider: claude`, doctor checks the subscription, or looks the model up
with the key.

### The model `fallback` lines

```
✓ fallback nvidia: z-ai/glm-5.3-flash via integrate.api.nvidia.com answers
! fallback ollama: qwen3:8b is not in the model list of localhost, which has llama3.2:3b
           → pull or load the model on that server, or name another in model_fallback
```

Each [`model_fallback`](configuration.md#falling-back-to-another-model-provider)
entry gets one line, above the `search` line, from the same free checks as the
`model` line, with its own key. A backup on a local server has its context on
the same line, with the same warnings as the `context` line; with Ollama, doctor
loads the backup's model to read it, which may unload another model. A backup
on an Ollama with no models at all fails, unless it is a cloud model.

A backup that fails is `!`, and doctor still says `ready to run`, as long as the
main model passes. If the main model fails, doctor fails: its line names a
backup that passed, and a backup that fails too is `✗`.

### The `phase` lines

```
✓ phase    plan, recheck: nvidia: z-ai/glm-5.3-flash via integrate.api.nvidia.com answers
```

Each model set for a phase
([`models.<phase>`](configuration.md#a-model-for-one-phase)) gets one line with
its phases, from the same checks as a backup's. One that fails is `✗` and
doctor fails, as those phases do not go to the main model. It is `!` when a
`model_fallback` backup passed, which the run would then use. A phase set to the
main model has no line: the `model` line ends with `also set for recheck`.

### The `context` line

```
! context  4096 tokens in Ollama: too small for a fact-checked run
```

For a server on this machine or a local network (a loopback, private or
link-local address, a name without a dot, `.local` or `host.docker.internal`),
doctor reports the context the model runs with, not the most it supports.
Hosted providers are not asked, nor is the model Pi lends a run.

- **Ollama**: doctor loads the model, as a run would, because its context is
  only known then. This uses no tokens, but it can take up to a minute, may
  unload another model, and keeps this one in memory until Ollama unloads it.
  If Ollama unloads it at once (`OLLAMA_KEEP_ALIVE=0`), doctor loads it a
  second time and has it kept for ten seconds.
  Ollama's cloud models are not loaded and get no line.
- **LM Studio**: read from the loaded model. Doctor does not load one.
- **llama.cpp**: the context of one slot. From a router (`--models-dir`), it is
  read for a model already loaded; doctor does not load one.

It warns below 16,384 tokens; [32,768 is a good start](local-models.md#prerequisites).
With LM Studio it also warns when the model takes several calls at once and
`concurrency` is above 1: those calls may share one context, so use
`concurrency: 1`. LM Studio does not say whether they do.

There is no line when the server does not say, or when Ollama does not load
the model within a minute.

### Reading one PDF

`--pdf URL` reads that one PDF through the readers and address checks a run
uses, and prints what read it, how many characters it kept, the time, and the
first 10 lines of text. It checks nothing else, so it makes no model request
or search and refuses `--only`, `--images` and `--domains`. A hosted scraper charges for
the page as in a run. It takes `http` and `https` URLs, not local files.

- `✓`: read. With `scraper: none`, it adds that PDFs in search results are not
  read.
- `!`: Firecrawl, Exa or Tavily read it because LiteParse, asked first, could
  not, or the built-in reader did because LiteParse did not start; the line
  says why. Exits zero.
- `✗`: not read, and why; exits non-zero. A URL that serves something other
  than a PDF is "not a PDF" when drsh downloads it itself; an external scraper
  does not say what kind of file it read.

### JSON output

`--json` prints one JSON document on stdout instead of the lines, with any of
the flags above, and draws no progress:

```json
{
  "config": {
    "source": "/home/me/.config/deep-research/config.yaml",
    "warnings": []
  },
  "checks": [
    {
      "name": "search",
      "ok": true,
      "warn": true,
      "detail": "what the check found",
      "fix": "what to do about it"
    }
  ],
  "problems": 0,
  "warnings": 1,
  "ready": true,
  "budget": "model requests per run: …"
}
```

| Field | Meaning |
| --- | --- |
| `checks` | one entry per line: `ok` false is `✗`, `warn` true is `!`; `fix` is empty when there is nothing to do |
| `problems`, `warnings` | how many failed, and how many warned, `config`'s included |
| `ready` | no problem among the checks made: with `--only` or `--pdf` it says nothing of the others |
| `config` | the `config.yaml` read (or that the embedded defaults are), and a warning (`detail`, `fix`) for each settings file that is not; not with `--only` or `--pdf` |
| `budget` | the request budget, as text; not with `--pdf` or `--only`, except `--only model` when `fact_check_max_calls` or `models.recheck` changes it |
| `preview` | with `--pdf`, the first lines of the text read |
| `error` | why the configuration did not load; it counts as one problem, and the checks that need it are missing |

It exits non-zero when `problems` is not 0. Flags that do not go together
are an error on stderr, with no document. `detail`, `fix` and `budget` are
written for people and their wording changes; test the other fields.

## `update`

```bash
drsh update             # install the latest release over this binary
drsh update --check     # only say whether one exists
drsh update --no-color  # plain text, no ANSI colour
```

Replaces the binary with the latest GitHub release if newer, after checking
it against `deep-research_checksums.txt` and its `--version`; on failure the
old binary stays.

`drsh update` and `drsh update --check` first print one status line:
`updated vX -> vY`, `update available: …`, `up to date (…)`,
`vX is newer than the latest release vY`, or, for `--check` on a source
build, `latest release: …`. When there is a newer release, "What's new:"
follows with the changes since your version, unless the changelog could not
be read.

It needs write access to the binary's directory (`sudo drsh update` for
`/usr/local/bin`). It refuses source builds (`--check` still works). On
Windows the old binary is left as `drsh.exe.old-*` until the next update.

### Installed with a package manager

`drsh update` never replaces a binary that Homebrew, dpkg or rpm
installed: it changes nothing, exits non-zero and prints the command that
upgrades it. `--check` works as usual, and its status line names that command.

| installed with | install and upgrade |
| --- | --- |
| Homebrew (macOS, Linux) | `brew install juanhuttemann/tap/drsh`, then `brew upgrade drsh` |
| `.deb` (Debian, Ubuntu) | `curl -fLO https://github.com/juanhuttemann/deep-research/releases/latest/download/drsh_linux_amd64.deb && sudo dpkg -i drsh_linux_amd64.deb` |
| `.rpm` (Fedora, RHEL) | `sudo dnf install https://github.com/juanhuttemann/deep-research/releases/latest/download/drsh_linux_amd64.rpm` |
| `.rpm` (openSUSE) | `sudo zypper install --allow-unsigned-rpm https://github.com/juanhuttemann/deep-research/releases/latest/download/drsh_linux_amd64.rpm` |

On arm64 the files are `drsh_linux_arm64.deb` and `drsh_linux_arm64.rpm`.
There is no apt or yum repository, so `apt upgrade` and `dnf upgrade` do not
find new releases, and the packages are not signed. The macOS binary is not notarized by Apple; the Homebrew
cask removes its quarantine flag so that it opens.

### The "is available" line

```
↑ drsh v0.48.0 is available (you have v0.47.0): run drsh update
```

A released drsh shows this on the start screen and in `drsh serve`'s banner,
from an anonymous background check at most once a day, cached in
`deep-research/update-check.json` in the user cache directory. Never under
`-p`, `--silent`, `--jsonl` or a pipe. `update_check: false` or
`DEEP_RESEARCH_UPDATE_CHECK=false` turns it off. On a drsh a package manager
installed, it names that manager's command instead.

## Keys

The interactive UI works in terminals on Linux, macOS and Windows (Windows 10
or later: Windows Terminal, or a PowerShell or cmd window). In a pipe, an older
Windows console or Git Bash's own window (mintty), a run prints a log line per
event, then the report. On Windows `--silent` prints the report as plain
Markdown, and a run whose output is redirected prints its progress as plain
lines.

In the brief (keys pressed before the plan appears are discarded):

| Key | Action |
| --- | ------ |
| `Enter` | launch the research |
| `p` | refine the plan in words ([Refining the plan](#refining-the-plan)) |
| `e` | add a sub-topic |
| `r` | rename a sub-topic; it is then searched by its new name |
| `x` | delete a sub-topic (one must stay) |
| `d` | cycle depth: quick → standard → deep → instant |
| `f` | turn the follow-up round on or off |
| `t` | cycle the format: standard → brief → detailed → table |
| `i` | turn [report images](#report-images) on or off |
| `c` | answer the clarifying questions again and replan |
| `q` / `Esc` / `Ctrl-C` | cancel |

During a run:

| Key | Action |
| --- | ------ |
| `a` | show or hide the activity tail |
| `1`–`9` / click | open or shut a topic in the tail |
| click a phase | show what it did; again (or `Esc`) goes back |
| `↑` `↓` / `PgUp` `PgDn` / wheel | scroll a phase's view |
| `Esc` / `Ctrl-C` | cancel (`Esc` twice during the analysis) |

## Output and exports

Reports render as styled Markdown in the terminal with
[Glamour](https://github.com/charmbracelet/glamour); pipes and files stay
plain. Set `GLAMOUR_STYLE=light` for a light terminal, or to a Glamour JSON
stylesheet.

Each run writes its files into a folder of its own in `--reports`:
`reports/<name>/<name>.json` with its `.md` and `.pdf`, charts, trace
(`<name>.trace.json`), conversation (`<name>.chat.jsonl`), edits
(`<name>.edits`) and their exports, and the [verification receipt](#verify)
(`<name>.verify.json`), so a run moves or is deleted as one
folder. Older runs saved straight in `--reports` still work everywhere.
Checkpoints (`<name>.<id>.partial.json`) stay straight in `--reports`, and
replays flat in `reports/replay`. `<name>` is the question's letters and
digits in any script, accents dropped from Latin, other characters as `-`
(`Cafés in München` → `Cafes-in-Munchen-<hash>`), plus a hash. Asking again
never overwrites: the new run is `<name>-2` and so on.

For `drsh view`, `audit`, `verify`, `ask`, `export`, `reshape` and `serve`, you can
pass `reports/<name>` or `reports/<name>/` in place of
`reports/<name>/<name>.json`. The folder must contain that regular file.
To serve a collection of runs, use `drsh serve --reports DIR`.
`drsh delete` requires the explicit `.json` or `.partial.json` file path.

The report (and `--output FILE`) has the title and question, confidence and
model, the answer, the explanation, key figures, a fact-check count line
(`Fact-check: 18 supported · 2 partly supported · 1 contradicted by sources
· 3 not enough evidence`) and the cited sources, marked `snippet only` or
`never fetched` when not read in full.

### PDF fonts and scripts

The PDF uses the standard Helvetica, Courier and Symbol fonts, which embed
nothing. Other characters come from embedded fonts, only the glyphs used
(about 0.2 KB each), looked up in order:

1. the bundled Liberation Sans and Liberation Mono: extended Latin, accented
   Greek, Cyrillic, Hebrew, box drawing;
2. the files `pdf_font` names ([configuration](configuration.md#configyaml-keys));
3. the system's fonts, for CJK, Arabic, Devanagari and the like.

TrueType and CFF fonts (`.ttf`, `.otf`, `.ttc`) are embedded; CFF2 variable
fonts are skipped. CJK text takes the face of its region from a multi-region
font such as Noto Sans CJK (kana: Japanese, Hangul: Korean, Han alone:
Traditional or Simplified Chinese, by which characters it uses). Hebrew and
Arabic are set right to left with joined Arabic letters and placed marks.
Devanagari, Bengali, Gurmukhi, Gujarati, Odia, Tamil, Telugu, Kannada,
Malayalam and Sinhala are shaped from the font's tables (conjuncts, reordered
vowel signs). Khmer, Myanmar, Tibetan and similar scripts are drawn one
glyph per character. Copied text is the report's, conjuncts and vowel signs
included, though PDF viewers differ on right-to-left text: pdf.js may add a
zero-width space or move a word-final vowel. A character no font has becomes
`?`, with a warning on stderr; use the `.md` or `.json`, or add a font in
`pdf_font` and make the PDF again with [`drsh export`](#export).

### Key figures and charts

Figures the sources imply but don't state (totals, changes, shares, growth)
are computed by drsh, not the model, from claims that passed the
fact-check, and listed under **Key figures**. Operations: `sum`,
`difference`, `product`, `ratio`, `share`, `percent_change`, `mean`, `min`,
`max` and `cagr`, with no unit conversion. Series become charts (lines over
years, bars across subjects), saved as `chart-<digest>.svg` and followed by
a table. Parts of a calendar date, such as the 12 of June 12, are not charted.

### The `.json` artifact

It holds `title`, `model`, `provider`, `harness`, `served_by`, the full
`analysis`, `topics`, every `fact_check` verdict, `error`, the timeline (its
`verify` entries give each page read's `status`, when it failed its `code`, as
`fetch` how the read went when `status` is `offtopic` or `unused`, and as
`fetch_code` why a paper's own page failed when only its abstract or snippet is
cited),
`tokens`, and:

- `pages`: each fetched URL's text.
- `passages`: each fact-check quote with `verdict`, `page` and `located`.
- `conflict_round`: the searches made for contradicted claims, absent when
  there were none: `claims` (`claim`, `before`, `after`, `searches`, `rejudged`,
  `note`), `searches` (`id`, `name`, `query`, `claims`, `pages`) and `skipped`,
  why it was not made.
- `source_clusters`: how many distinct sites or owners back each claim.
- `evidence_strength`: a 0 to 100 score for each claim and approved statement
  ([how it is worked out](fact-checking.md#how-strong-the-evidence-is)).
- `staleness`: the conflicts whose sides were published a year or more apart.
- `citation_repairs`: the markers and links taken out of the report for citing
  none of the run's sources (`kind` `marker` or `link`, `text`, and a link's `url`),
  and the links sent `to` the page the run read (`kind` `address`).
- `table`: a `--format table` run's checked claims as `columns` and `rows`, each
  cell with its `status` and the claims, texts and sources behind it (`values`).
- `stages`: per stage (`Plan`, `Revisits`, `Research`, `Follow-ups`,
  `Analyze`, `Fact-Check`, `Revise`, `Summarize`, `Images`, `Answer`): `wall_ms`,
  `model_calls`, `attempts`, `retries`, `rate_limited`, `queued_ms`,
  `call_ms`, `input_tokens`, `output_tokens`, `reasoning_tokens`,
  `cached_tokens`, `wasted_tokens`, `searches`, `search_rate_limited`,
  `search_queued_ms`, `limit_min`, `limit_max`, `cost_usd`, its part
  `search_cost_usd` for the `paid_searches` and `paid_pages`, and `models`, the
  models that answered, when [`models.<phase>`](configuration.md#a-model-for-one-phase)
  is set. A plan made
  earlier adds its `cost` to Plan (`plan_cost` in a checkpoint).
- `cost_usd`: the run's estimated cost, absent when unknown, and
  `search_cost_usd`, the part of it paid searches and page reads cost
  ([Spending caps](#spending-caps)).

### Report evidence and reading order

Reports open with the checked answer; the model's provenance follows the
references. Unconfirmed conclusions stay in the audit. A report based only
on snippets says so beside its confidence. For fuller evidence, use the
built-in reader (`drsh setup scraper --scraper direct`, or
`DEEP_RESEARCH_SCRAPER=direct`), and LiteParse for PDFs
([services.md](services.md#reading-pdfs-with-liteparse-optional)).

### Report images

Use `drsh -p "How does a transformer model work?" --images on` to request
illustrations, or choose images in the start screen or brief. The setting
is also available in serve and Pi. Set `report_images: "on"` or
`DEEP_RESEARCH_REPORT_IMAGES=on` to enable it by default. Instant lookup
stays text-only and refuses an explicit images-on request.

The research model must recognize a generated pixel challenge before
planning or research. Successful probes are cached in the configuration
directory for the selected provider, model and endpoint. Claude Code and
OpenCode endpoints are declined for image runs. Doctor shows vision status
and probes when images are enabled, or when asked with
[`--images` or `--only vision`](#doctor). The serve page's review probes when
images are turned on there, and counts that probe in the plan's cost
([Spending caps](#spending-caps)). Turning images on in a start screen
probes too, before any run: the provider bills that probe, but no run
counts it. A pass is cached, so the runs after it do not probe again; a
failure is not, so each new try is another probe. A run whose model has no
cached pass probes for itself and counts it.

A probe shows the model one test image, or two when it misreads the first.
Each image can take several requests, as any model call can. After a server
error such as an HTTP 500, the same image is sent again, up to
[`model_call_retries`](configuration.md#configyaml-keys) more times (2 by
default, `0` for none). `model_call_timeout` applies to each request, an
image gets 45 seconds in all, retries included, and no request starts past
a spending cap.

After a misread, drsh shows the second image unless the first reply reaches
or exceeds the token cap or, when the price is known, the dollar cap.
For example, if the first reply uses 18 tokens with `max_tokens: 10`,
doctor and both start screens stop after one image. Each setup check
counts its own usage. During review or research, earlier spending on the
plan or run counts too ([Spending caps](#spending-caps)).

A run may make up to twelve visual verdict calls, plus
ordinary retry and image download time. The run can finish with zero
approved images. A report has at most four, or fewer with a short
[page target](#report-length-in-pages).

The probe shows the model eight coloured squares and asks for their letters.
When it fails, the error says which way:

- **spending cap reached**: the check stopped before the next request.
  Raise the indicated cap or leave images off.
- **the model misread the test image** (`expected RGBY…, got RGYY…`): it
  answered with colours, twice, but the wrong ones. Too little reasoning does
  this to models that can see, so raise `reasoning_effort.vision` (`low` by
  default; [Reasoning effort](configuration.md#reasoning-effort)) and any
  `--effort` below it. A model that cannot see may also guess colours; if a
  higher effort changes nothing, choose another model.
- **could not verify the supplied pixels**, or the call itself failed: the
  model described no colours, the endpoint refused or dropped the image, or
  the call timed out or got a server error. Choose a vision-capable API model
  or turn images off.
- **the model was never asked**: the endpoint could not be reached, the key
  was rejected, credits ran out, or a rate or daily limit was hit. This says
  nothing about the model, so the error names the cause and does not suggest
  another one. Fix the cause or turn images off.

Commons file metadata supplies reuse permission and creator credit. The
accepted licenses are public domain, CC0, CC BY and CC BY-SA. The chosen
image must pass raster checks and a visual judgment against a passage of the
checked report. Images are illustrations of that passage. The manifest
records the source, permission metadata, caption, alt text, digest and
selection outcomes. PDF embeds the approved pixels. Markdown references
local files in the report's `<basename>.assets/` folder. Keep this folder
beside the Markdown when copying or moving it. JSON contains provenance
and relative filenames, without image bytes. Revisions and replay reuse
captured assets only for paragraphs that still match, and omit missing or
changed images. The serve page loads the approved local assets; the terminal
and Pi can show the captions, credits and file paths.
