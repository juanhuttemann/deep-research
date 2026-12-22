# Usage

A research run is `drsh -p "question"`, or a bare `drsh` on a terminal,
which asks for the question ([below](#a-bare-drsh)); `setup`, `serve`, `ask`, `list`,
`init`, `doctor` and `update` are subcommands of the same binary, built by `make build`. `drsh --version` reports the version stamped in at
build time (`dev` for a plain `go build`).

First time, or changing the model, search or page extraction: [`drsh setup`](#setup).

## `-p` / `--prompt`

```bash
drsh -p "What are the latest advances in fusion energy?"
```

On a terminal this draws a live UI: a research brief you confirm, then a
frame showing the pipeline stage, one row per parallel sub-agent with its
progress meter, a rolling activity tail, and running source/token counters.
The activity tail is hidden until you press `a`, which shows it; `a` again
hides it. The tail files each sub-agent's rows under one header for its
topic, named as the tree names it, in the colour of its tree row, with
the topic's number, how many rows it holds and its latest one. The groups
start shut: press the topic's number (`1`–`9`) or click its header to
open it and see what it did, a search's query, a page, or a note on the
results; the same again shuts it, as does a click on its rows. A topic
open in the tail grows as it reads, moving the headers under it, so a click
on a header that moved a moment before still opens it. A number with the
tail hidden shows it
with that topic open. A phase starting is a row of its own, and what the
run reports of itself (the search engine, the model a phase uses) is
gray. While the live frame is up drsh asks the terminal for mouse clicks,
so selecting text or opening a link in it takes Shift (Shift+drag,
Shift+click) in most terminals; the brief and the report keep the
terminal's own. The live frame is drawn on the terminal's alternate
screen, as full-screen programs are, so it is gone once the run ends and
the report prints where the brief was. Each page in the tail is one row naming it, site and path: a spinner while
it is read, then a dot, green when read in full, yellow for snippet only,
red when dropped (with `--no-color` or `NO_COLOR`, `✓`, `!` or `✗`). A
page read in full or as a snippet is a link to it: in a terminal that
supports OSC 8 hyperlinks, ctrl-click (cmd-click on macOS, plain click in
some) opens it. Only `http`/`https` addresses are linked.

Click a phase on the strip the run has reached (Plan, Research, Analyze,
Fact-Check, and on an instant run Research and Answer) to see what it did,
in place of the tree and the tail: the plan with each sub-topic's notes,
search and terms; every row of each topic's research, not only the latest
that fit in the tail; and for the other phases the rows the run logged
during them (the model asked, retries, the analysis's outcome, the
fact-check's counts) and the reasoning the model streamed, whole, each of
the fact-check's parallel calls under its own name. The phase open is
underlined; the arrows, Page Up/Down and the mouse wheel scroll it, and the
phase still running follows its newest rows until you scroll up. `Esc` or
a second click on the phase goes back to the run: with a view open, `Esc`
closes it rather than cancelling. The views last as long as the live frame.

The planner fixes misspelled words, capitalization, hyphenation, punctuation
and unclosed brackets in the question ("best selling modules (arduino, etc"
becomes "Best selling modules (Arduino, etc.)", "overalll" becomes
"overall"), and a question typed over several lines is joined into one. The
fixed question names the report's files and is printed in full under the
report's title (below); the brief
shows what you typed under it (the browser's plan review strikes through each
word it replaced), so you can cancel before the run starts. Only a
word-for-word fix is taken: a correction that adds, drops, reorders or
replaces a word, or alters a word with a digit in it or one of three letters
or fewer ("not"), is ignored, the progress log says so, and the question runs
as typed. Grammar is left as typed.

With web search on, the planner first searches the question twice,
fetching no page: as asked, and for archived, deprecated or discontinued
projects. For each GitHub repository in the results (up to six) it asks
GitHub whether the repository is archived and when it last received
commits; this sends GitHub only the repository's name. Shown all of it,
the model writes down the status of each option it considers (current,
archived, unmaintained or unknown), from the results and today's date, not
from memory, then plans only on the current ones and those it cannot
judge, unless you named one in the question. It is the model's judgement,
not a filter, so check the brief before launching.
The progress log says "searching the question to plan from today's web"; a
search that fails, or takes over 20 seconds, is logged and the plan is made
without it. The searches are made again only for a new question or source
list.

The planner also gives the run a short title, a headline of eight words or
fewer naming its subject ("EU Wind and Solar Share 2024"), asked for in the
same call, so it costs no request. It heads the report (`.md`, `.pdf`, the
completion card, `/resume`, the serve page) with the question under it in
smaller type, and `drsh list` and the serve page's recent runs list the run
by it. A run with no title is headed by its question as before: an instant
run, which makes no plan, a run from before titles existed, or a run whose
planner gave none.

### A bare `drsh`

On a terminal, `drsh` with no question opens a start screen, the
terminal's side of what [`serve`](#serve)'s page offers, headed as the
live frame is: the title with the model and search the runs will use, as
the page's top bar names them, and the page's `research ▸` box for the
question, with an example in it that Tab takes. Up in the empty box
brings back the last question you ran, and each Up the one before, as at a
shell; Down goes the other way, and past the last empties the box. They
come from the history (`data_file`), newest first and each once. Once you
type, or edit a question brought back, Up and Down are the box's own again.
It takes the terminal's alternate screen, as full-screen programs do, and
is drawn from its top, with the `/resume` and `/model` lists, the
clarifying questions, the brief and the live frame that follow it on the
same screen. Enter runs it as `-p` would, the brief and the
live frame included; when the run ends `drsh` leaves the alternate screen,
prints the report on the shell's screen, where it stays in the scrollback,
and then takes questions about it in an
`ask ▸` box drawn like the start screen's (see [`ask`](#ask)). An empty
line or Esc there brings the start screen back on the alternate screen
for the next question, the report left where it was printed; Esc on
the screen ends it and gives the shell's screen back, with the reports
printed during the session on it. Every way out does (Esc, Ctrl-C, Ctrl-D,
an error, a signal from outside). `--no-fullscreen`, or `fullscreen:
false` in [`config.yaml`](configuration.md), draws the start screen, its
lists and the brief in place instead, under what the terminal already
shows, as the `ask ▸` box is, and an empty line or Esc at `ask ▸` clears
the terminal's screen and brings the start screen back on it; the live
frame is on the alternate screen either way. Esc on
the screen ends it, and Ctrl-D at `ask ▸` ends `drsh` at once. Ctrl-C in
either box clears what is typed; on an empty box it says to press it
again, and a second press quits (an empty `ask ▸` box: ends `drsh`). Cmd-C
on macOS is the terminal's copy and never reaches `drsh`. A run that
fails, or that the brief cancels, returns to the screen, which says why:
a failure the reader can act on (no search answered, too little evidence
because public SearXNG refused the run) is headed by the problem, with the
cause and reason under it and each fix on its own `→` line.
Under the box is the next run's settings row: any of `depth`,
`sub-topics`, `pages per topic`, `follow-ups`, `format`, `words`, `tables`,
`clarify`, `concurrency` and `effort` that the config, the flags or a command set away from its
default, none when all are at theirs (the brief shows the depth, and `d`
changes it there); the rest are counted (`+9 more`), and `/` lists them all.
When `--domains` or `/domains` limits the run to some sites, the row names
them before the settings (`sites go.dev, pkg.go.dev`; past two, the first and
a count: `sites go.dev +3`, as two hosts are too when they do not fit the
screen). A `--domains` list a run would refuse is said under the box, with
the reason, and the row names no sites, until `/domains` changes it. They
are the same settings the serve page's form draws. Each setting has a
command that changes it for every run the screen starts after: `/mode`,
`/topics`, `/sources`, `/follow-ups`, `/format`, `/words`, `/tables`, `/clarify`,
`/concurrency` (1 up to the configured `concurrency`; a higher value is refused)
and `/effort` (`auto`, `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max`),
alone for a list of its choices or with the value (`/mode deep`,
`/topics 2`, `/follow-ups off`, `/format brief`, `/effort low`). `/mode instant` also sets
the settings it stands for (see [Instant answers](#instant-answers)) and
holds them: a command for one of them says to pick another depth first,
and another depth puts back what it replaced.
Flags given
with it (`--mode`, `--topics`, `--sources`, `--no-follow-ups`, `--format`,
`--words`, `--tables`, `--effort`, `--domains`,
`--reports`, `-o`, `--trace`) apply to every run it starts. A run resumed
from `/resume` keeps its checkpoint's tier, budget, report shape and effort whatever
the row says. With `--silent`, `--jsonl` or a
pipe on either side it prints the help, as it always did.

Under `TERM=dumb` a run is taken as a piped one is, since a dumb terminal
prints escape codes as text: a `-p` run asks no questions, shows no brief to
confirm, logs one plain line per event instead of drawing the live frame,
and writes no escape code. `drsh reshape` logs the same way. Someone is
still at the keyboard, though, so the prompts stay, as plain lines the
terminal echoes and edits itself:

- a bare `drsh` has no start screen. It says the start screen's notes
  (a run that failed or was cancelled, an update, a refused `--domains`
  list, what a command did) as plain lines, then reads a question at a
  plain `research ▸` prompt; an empty line quits. There is no settings row:
  flags given with it apply to every run, as on the start screen;
- after a run, from there or from `-p`, questions about its report are read
  at a plain `ask ▸` prompt, as `drsh ask <run>` reads them. An empty line
  goes back to `research ▸`, or ends a `-p` run;
- the commands that take what they need typed after them work at both:
  a setting with its value (`/mode deep`), `/domains …`, `/audit`,
  `/reshape brief 400 none`, and `/save`, `/discard`, `/undo` and `/diff`.
  The ones that open a picker (`/resume`, `/model`, `/kb`, a bare
  `/reshape` or a setting with no value) say they are not available and
  what does the same from the command line: `drsh --resume <checkpoint>`
  or `drsh ask <run.json>`, `drsh model`, `drsh kb search` and
  `--revisit`, the setting's value or its flag. `--no-color` and `NO_COLOR` only turn the colour off: the live frame,
the brief and the boxes are still drawn.

Every box the terminal types in (the start screen's, `ask ▸`, the brief's
add and rename prompts, the `/resume` and setting pickers) edits at a
cursor: Left and Right move it, Ctrl-Left and Ctrl-Right (Option-Left and
Option-Right on macOS) by a word, Home and End or Ctrl-A and Ctrl-E to the
ends; typing inserts at it, Backspace and Delete remove the character
before and under it, Ctrl-W the word before it, Ctrl-U everything before
it and Ctrl-K everything after. A paste goes in at the cursor and waits
for Enter; where keys are read instead (the brief, the live run) a paste is
ignored. This takes a terminal with bracketed paste, which the common ones
have; in one without it, a pasted line break still presses Enter.

A picker row too wide for the terminal ends with `…`. When the highlighted
row is cut that way, its full text, and its note, is shown wrapped under
the list, above the keys, taking at most a third of the screen.

Setting pickers such as `/mode` and the report shape pickers in `/reshape`
show the setting's help under their title, wrapped to the terminal width.
On very short screens the help ends with `…` to leave room for the choices
and keys.

The question boxes (the start screen's and `ask ▸`) take several lines.
Ctrl-J starts a new line, as does Enter right after a `\`; Enter alone runs
the question. Up and Down move between the lines, and a paste keeps its
line breaks (tabs become spaces, and a break at its end is dropped). The
other boxes, a sub-topic's name or a picker's filter, are one line: a paste
goes in with its breaks as spaces. The model gets the question with its
lines; titles (the brief, the live frame, the line under the report's
heading, the history, `/resume`) show it on one line. Shift-Enter is not a new line: most
terminals send it as Enter.

Each run is a session. Its questions and answers are kept beside its
`.json`, as `<name>.chat.jsonl`, one JSON line per question, shared with
[`drsh ask`](#ask) and the [serve page](#serve). Either box
takes the setting commands above and five more. In either box, a `/` opens a menu of the commands
what is typed can still become, that part of each bold: Tab completes the
highlighted one, the arrows move, and Enter on the start of one (`/r`)
runs it.

- `/resume` lists the runs in the reports directory by their question, the
  last one run or asked about first, and keeps those holding every word
  typed; the arrows move and Enter opens one. Each finished run's row says
  its confidence and, when the fact-check blocked any, how many of its
  conclusions and recommendations (`· high confidence · 2 blocked`); an
  instant or older run, whose `.json` says neither, shows only its time. A finished run prints its
  report, its fact-check counts and its conversation so far and takes the
  next question, which the model is asked with the earlier ones ahead of it. An interrupted run,
  marked `stopped`, continues as `--resume` would; a checkpoint whose run is
  still active in another process is omitted until that run ends. A question asked again
  keeps the earlier run, its files and conversation, and saves the new one
  beside it; the finished runs of one question are numbered after the time
  ("· run 2"), as the serve page's list does (a report from before the
  current file names starts no such series). Esc goes back to where you
  were. Sessions are the `--reports` directory's, so a `drsh` started
  elsewhere lists that directory's.
- `/model` lists the model runs use and the ones picked before it, newest
  first; `other model…` opens the [`drsh model`](#setup) picker. The pick is
  saved as `drsh model` saves it (`model.json` keeps the last ten under
  `recent`), and the next run and the open report's questions use it; an
  edit of the report proposed and not saved yet stays pending. A
  model set in the environment (`OPENAI_MODEL`, `.env`) still wins, and the
  switch says so.
- `/kb` (or `/kb <query>`) searches saved captures offline in `--reports`,
  matching the results of [`drsh kb search`](#kb) with each page's title,
  domain, date, citation/text summary, and 12-character short ID. Selecting a
  result opens its saved text and fact-check quotes/verdicts and lets you
  stage or unstage up to ten pages for `--revisit` on the next new run.
  Opening `/kb` bare also lists any currently staged pages to inspect,
  unstage, or clear all at once. Esc steps back one screen; Ctrl-C leaves
  `/kb` from any of them. Staged revisits are shown on the start screen,
  passed only to new runs (never to `/resume`), and cleared once a run is
  launched from its brief, even one cancelled while it researches: its
  checkpoint keeps them for `/resume`. A brief discarded, a stop before
  planning and a failed run keep them for the next question.
- `/domains a.com, b.org` limits every run the session starts after to those
  sites, as [`--domains`](#researching-only-your-own-sites) does and as the
  serve page's "Only these sites" box does for its run. The sites may be
  separated by commas or spaces. They are checked as a run checks them, so
  an entry a run would refuse (`localhost`, a private address, more than
  20 sites) is reported at once, with the reason, and the list stays as it
  was. A new list replaces the old one. `/domains clear` (or `off`) searches
  the whole web again, and a bare `/domains` says which it is now; a list
  too long to read under the box opens as a list that scrolls, as `/resume`'s
  does (Esc closes it). The list
  lasts for the session and is not saved. `/resume` ignores it: a
  checkpoint continues on the sites it was started with.
- `/save`, `/discard`, `/undo` and `/diff`, at the `ask ▸` box only, act on
  an edit of the open report without asking the model; see
  [Editing the report](#editing-the-report).
- `/reshape`, at the `ask ▸` box, writes the open report again in another
  format, length or table amount, in one model call; see
  [`reshape`](#reshape). On the start screen it says to open a report first.
- `/audit`, at the `ask ▸` box, prints the open report's fact-check claim by
  claim, as [`drsh audit`](#audit) does. On the start screen it says to open a
  report first.

### Flags

| Flag | Default | Meaning |
| ---- | ------- | ------- |
| `--prompt`, `-p QUESTION` | — | the question to research; without it a terminal gets the start screen, `TERM=dumb` a plain `research ▸` prompt, and a pipe the help |
| `--output`, `-o FILE` | — | write the report to a file as well |
| `--mode quick\|standard\|deep\|instant` | `standard` | research budget tier. `quick`, `standard` and `deep` are checked runs of growing breadth; `instant` is one search and one call that answers from the pages it found, with no plan to review, no analysis and no fact-check, and every setting below not given at its least; see [Instant answers](#instant-answers) |
| `--sources N` | `0` | sources per sub-agent; `0` lets `--mode` decide (quick 3, standard 4, deep 5) |
| `--topics N` | `0` | plan exactly N sub-topics (1–8); `0` lets the planner choose: it judges the question narrow (one or two sub-topics), multi-part (one per part) or a comparison (one per alternative), up to the `--mode` tier's count (quick 3, standard 4, deep 6), and the brief shows the scope beside the sub-topics. `sub_topics` in `config.yaml` sets it for every run |
| `--no-follow-ups` | off | skip the follow-up round: one model call and up to three searches or linked-page reads fewer, and the analysis gets what the planned searches found. `follow_ups: false` in `config.yaml` makes it the default |
| `--format standard\|brief\|detailed\|table` | `standard` | the report's shape: `standard` organizes the explanation as the question needs; `brief` is about 300 words with at most a table or two and the limits in a sentence or two; `detailed` is about 1500 words, discussing each claim it may state; `table` puts the comparison in tables, with prose only to connect them. Every format keeps the program-written answer, the key figures and the citations. `report_format` sets the default |
| `--words N` | `0` | about N words for the explanation (the answer section the program writes is not counted); `0` leaves it to `--format`. At most 6000. `report_words` sets the default. The length is a target the model aims at, not a guarantee |
| `--tables auto\|none\|some\|many` | `auto` | how much of the report is in tables, over the format's own amount; `report_tables` sets the default |
| `--clarify auto\|off` | `auto` | before planning, ask up to three questions about what the question leaves open (the audience, the market, the period, which product), none for a clear question; `off` never asks. Only a run someone can answer asks: the terminal, or `--clarify-only`. `clarify` in `config.yaml` sets the default; see [Clarifying questions](#clarifying-questions) |
| `--concurrency N` | `0` | searches at once for this run, 1 up to the configured `concurrency` (`0` takes that value); below 3 it also limits model calls, otherwise up to 8. A value above the configured one is refused: raise `concurrency` in `config.yaml` to allow more. Allowed with `--plan` (over the plan's) and `--resume`, not with `--replay`. Both limits also drop on their own on a 429; see [Rate limits](configuration.md#rate-limits) |
| `--effort LEVEL` | `auto` | cap how hard each pipeline phase reasons for this run: `auto` (keep each phase's configured `reasoning_effort`), `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max`. Phases left at `default` or configured higher take this level; phases already configured lower (such as `plan`, `clarify` and `follow_up` at `low` under `--effort high`) stay lower, and post-run `chat` stays on `reasoning_effort.chat`. Untouched by `--mode instant`; carried on plans (`--plan-only`) and checkpoints (`--resume`), and allowed beside `--plan`, `--resume` and `--replay` to override |
| `--max-tokens N` | `0` | stop this run's model calls once it has used N tokens, and deliver a report from what it gathered, marked incomplete; `0` keeps `max_tokens` from the config. See [Spending caps](#spending-caps) |
| `--max-cost-usd N` | `0` | the same cap on the run's cost in US dollars. `0` keeps `max_cost_usd`. OpenCode Go counts reported balance charges. The run warns before its first model call when costs may be unknown |
| `--clarify-only` | off | ask the clarifying questions, print them as JSON (under `--jsonl`, as the `clarify` event) and stop before planning |
| `--refine TEXT` | — | change the plan given with `--plan` as asked in words, print the new one (under `--jsonl`, as the `plan` event) and stop before the research; not with `--resume`, `--replay` or `--trace` |
| `--answers JSON\|FILE\|-` | — | plan for these answers instead of asking: the JSON `--clarify-only` printed, with `answers` filled in, inline (it starts with `{`), in a file, or on stdin with `-` |
| `--reports DIR` | `reports` | where the `.md` / `.pdf` / `.json` artifacts are written |
| `--jsonl` | off | machine-readable event stream instead of the live UI |
| `--silent`, `-s` | off | no live UI; print only the report |
| `--no-color` | off | disable ANSI colour (`NO_COLOR=1` does the same); the live frame is still drawn, while `TERM=dumb` logs plain lines as a pipe does |
| `--no-fullscreen` | off | a bare `drsh` draws its start screen, lists and brief in place, under the shell's output, instead of on the terminal's alternate screen (`fullscreen: false` in `config.yaml` for every session); see [A bare `drsh`](#a-bare-drsh) |
| `--trace` | off | also write `<report>.trace.json`: the plan, every search result with its full page text, and each model phase's prompt and output |
| `--replay TRACE` | — | re-run analyze, fact-check and summarize on a trace's recorded plan and search results, without searching; see below |
| `--plan-only` | off | make the plan, print it as JSON (under `--jsonl`, as the `plan` event) and stop before searching; see below |
| `--plan FILE` | — | run a plan `--plan-only` wrote, edited or not, without planning again; `-` reads stdin |
| `--domains LIST` | — | research only these sites (comma-separated hosts or URLs); each is checked before planning; see below |
| `--resume CHECKPOINT` | — | continue an interrupted run from its `<reports>/*.partial.json`, without searching again what it searched; see below |
| `--revisit ID` | — | read again, live, a page an earlier run saved, by its short or full capture ID (or unambiguous 8+ hex prefix) from [`drsh kb search`](#kb); repeatable, up to 10; see below |
| `--kb DIR` | `--reports` | where the `--revisit` capture IDs are looked up |
| `--depth N` | — | **deprecated** alias for `--sources`, kept for existing scripts; refused beside `--sources` |

`--jsonl` and `--silent` both write to stdout, so they cannot be combined.

### Spending caps

A run shows its estimated cost beside its tokens, in the live frame, on the
completion card and on the serve page: `42.3k tokens · ~$0.14`, or
`<$0.01` under a cent. It is the model's price per million input and output
tokens in the provider catalog `drsh setup` lists, times the tokens the
provider reported; cached input is priced as input, so it errs high. Each
call is priced by what answered it: on provider claude, calls answered on the
Claude Code subscription are paid by its plan and carry no cost, and the
calls its usage limit sends to the API key are priced at the model's API
price, each by where that call went, whatever the others running beside it
did. A call on its way to the API key after the cap was reached is stopped
before the request. A model with no known price (a local or custom endpoint, a model the
catalog lists at 0 or not at all) shows no cost rather than `$0.00`, and so
do the GLM Coding Plan (the Z.AI and Zhipu Coding entries) and
MiniMax with an M Plan key (`sk-cp-…`), whose plans pay for their calls
whatever per-token prices the catalog lists; MiniMax with any other key is
priced. The base URL is matched with or without a final `/v1`
(`https://api.deepseek.com` is priced as the catalog's
`https://api.deepseek.com/v1`). The
`.json` artifact, the history and the `token` and `report` events carry it
as `cost_usd`, absent when unknown.

OpenCode Go counts the amount charged to the pay-as-you-go balance when
Use balance is enabled and the provider reports `usage.cost` with
`usage.opencode.billing_source` equal to `balance`. Calls covered by the
plan and calls without these billing fields add no cost. The bundled
`https://opencode.ai/zen/go/v1` and the documented
`https://opencode.ai/inference/go/openai/v1` chat bases both use this
accounting. The provider's reported balance charges count toward
`max_cost_usd` as each call ends.

`max_tokens` and `max_cost_usd` in `config.yaml` (or `--max-tokens` and
`--max-cost-usd` for one run) cap what a run spends. Usage arrives when a
call ends, so the call that crosses a cap finishes; no call starts after it,
including calls already waiting for the model limit (`--concurrency` below
3), which are checked again when their turn comes. A run that reaches a cap
while searching stops there; one that reaches it later skips what is left.
Either way it delivers a report from what it gathered, the checked analysis
where there is one, marked incomplete with the cap as the reason. A run
stopped before it gathered anything fails and keeps its checkpoint.
A cap the clarifying questions' call crosses refuses the plan that follows
them; the answers given are saved (see [Clarifying
questions](#clarifying-questions)), so a run with a higher cap plans from
them without asking again.

A run made in steps counts as one: what the clarifying questions and the
plan cost in an earlier step (`--clarify-only`, `--plan-only`, the serve
page's review), handed on with the answers or the plan, is where the run's
tokens, cost and caps start, as its Plan stage already counts it. The run
says those totals as a `token` event before its first model call, so the
counters show them from the start. The cost
is the one those steps recorded (`cost_usd` in the plan's and the answers'
`cost`), not their tokens priced again: a plan made on the API key keeps its
cost in a run on the subscription, and in a run on a model with no price,
where it still counts toward `max_cost_usd`, though that run still warns
that its own calls cannot be held to it. A resumed
run starts from what its plan cost, not from what the interrupted run spent
after it.

A dollar cap on a model with no known price, or on the Claude Code
subscription, cannot be enforced from those calls alone. OpenCode Go has
a conditional dollar cap, which depends on receiving billing fields.
The run warns before any model call beside the model on the start screen and the
serve page, and as the run's first event (an `info` event with `code`
`unpriced-cap`, in every step, `--jsonl` included), which the live frame
keeps in yellow under the tree. Every run but a `--jsonl` one also prints
it to stderr before its first model call, which leaves it on the terminal
under and after the live frame, and after an interactive `--plan-only` or
`--clarify-only`; a run started from a bare `drsh`'s start screen has it
beside the model there instead, for the cap the run will have
(`--max-cost-usd` over the config). On a dumb terminal, where the start
screen is a plain prompt, each run prints it to stderr. The setup `/api/info` serves carries it as
`cost_note`.

### Instant answers

```bash
drsh -p "how much did the James Webb telescope cost?" --mode instant
```

`instant` is a depth of its own, beside `quick`, `standard` and `deep`, and
the only one that is not fact-checked; `quick` is still the smallest checked
run. An instant run searches the question as asked, derives lexical relevance
terms from the question to skip off-topic search results and drop fetched
pages with zero overlap, and makes one Answer model call when relevant pages
remain, answering concisely from them, citing each, quoting them verbatim and
saying what they leave open. If the search engine fails or returns no usable
results (including when every result is filtered off-topic), search fallback
can first make a separate model call to suggest URLs to fetch. If search,
fallback or overlap filtering leaves no relevant pages, the run stops with an
error before Answer rather than summarizing unrelated scrapes. There is no
planner call, no brief to confirm, no clarifying question, no follow-up round,
and no analysis, fact-check or report call after the search. In runs measured side by side on four questions it took a median
of 22 seconds and about 5 thousand tokens, against 113 seconds and 30 thousand
for a quick run with every setting at its least.

`--mode instant` puts every option at its least: one sub-topic (the
question), two pages (`--sources 2`), no follow-ups, no clarifying
questions, one search and model call at a time (`--concurrency 1`), and the
report settings locked at `brief` with no tables (`--words 0`). Unlike a
checked `brief` report, the instant answer call is not padded to a 300-word
target; it writes concise prose proportional to the question with no tables.
Neither the config's values nor flags given beside it change those settings:
`--mode instant --format detailed` still runs with instant's defaults, and the
run warns that `--format` was ignored. To change one of them, pick another
depth.

The answer is not fact-checked, and says so: the report opens with
"_Instant answer, written from N sources in one pass and not
fact-checked._", its confidence is `unchecked`, and its `.json` has
`"instant": true` and no `analysis` or `fact_check`. What the program
checks without a model call still runs: a quote that is in no fetched page
loses its quotation marks. A search that mostly failed still marks the
report incomplete. An instant run needs a search engine: with
`search_engine: off` the model would write the findings it then answers
from, so the run is refused before any model call.

The brief's `d` key and the serve page's review cycle through instant too
(quick, standard, deep, instant), shown as `instant (not fact-checked)`.
Choosing it there puts every option at its least, as `--mode instant`
does: the planned sub-topics give way to the question as the one search,
two pages, no follow-ups and a `brief` report without tables, and Enter
launches the instant run. While it is chosen only `d`, Enter and `q` do
anything in the brief, and the page's review locks its other controls and
the topic; an instant plan handed in with `--plan` is run at its least
whatever it says. Another depth after it puts back the plan instant
replaced, its sub-topics, follow-ups and format as they were, at that
depth, checked again. With search off, a run switched to instant
in the brief is refused at launch.
`--plan-only --mode instant` prints the plan without a model call, and the
plan records `"instant": true`, as the checkpoint and the trace do:
`--plan`, `--resume` and `--replay` end the way the run they continue did,
whatever `--mode` a replay is given, so a checked run, `quick` included, is
never replayed unchecked. A replay of an instant trace runs the same lexical
overlap filter on the recorded evidence and makes its one answer call when
relevant pages remain (or stops with an error before Answer if none overlap).
The answer call's reasoning is
`reasoning_effort.answer`, and its instructions `answerer_instructions` in
`agent.yaml`.

### Earlier runs of the question

The brief, and the serve page's plan review, name an earlier run of the
plan's question when the reports directory holds one, as `drsh kb check`
finds them: the newest, with how long ago it ran, how many runs there are,
its confidence and how many of its conclusions and recommendations the
fact-check blocked ("Researched before, yesterday · medium confidence · 2
blocked"), or "stopped" for an interrupted run. With no run of the same
question, the closest related one is named with its title ("A related
question was researched Nov 2: …"). It does not hold the run: Enter launches
the plan as before. In the terminal session it ends with how to open the
earlier run ("Esc, then /resume to open it", or "to continue it" for a
stopped run), and in a `drsh -p` brief with the `drsh ask` or
`drsh --resume` command and its path; on the page an **open** button
discards the plan and opens a finished run in the reports directory. Instant
plans, headless runs and `--jsonl` have no review and no hint.

### Editing the plan

The interactive brief lets you rename, add and delete sub-topics before a
run starts. `--plan-only` and `--plan` do the same from a file, for a
script, an editor or a terminal without the live UI:

```bash
drsh -p "question" --plan-only > plan.json   # one model request
$EDITOR plan.json                                     # sub_topics: add, delete, rename
drsh --plan plan.json
```

A plan carries its question, depth tier (`depth.key`), any pinned
`pinned_per_topic` budget and whether the follow-up round is off
(`no_follow_ups`, absent for on) and the report's shape (`report`, absent
for the standard report: `{"format": "brief", "words": 300, "tables":
"none"}`, each part optional) and the concurrency the run was given
(`concurrency`, absent for the configured value; `--concurrency` beside
`--plan` replaces it, and a plan whose value is above the configured
`concurrency` is refused before any search) and any per-run reasoning effort
cap (`effort`, absent for `auto`; `--effort` beside `--plan` replaces it, and
`--effort auto` clears it), so `--plan` cannot be combined with `-p`,
`--mode`, `--sources`, `--topics`, `--no-follow-ups`, `--format`, `--words`,
`--tables`, `--clarify`, `--clarify-only` or `--answers` (an instant plan
also has `"instant": true`); it also carries
the clarifying questions and answers it was made for (`questions`,
`clarifications`) and what making it took (`cost`, absent from a plan
written by hand or before drsh recorded it): the steps that made it,
`--clarify-only`, `--plan-only` and each `--refine`, add their own planning
to it, and the run of the plan counts it in its Plan stage (see `stages`
under [Output and exports](#output-and-exports)). Edit it and the run's figures are yours; a
negative count or time is refused, and one past 2^53-1 (the largest a
JavaScript reader keeps exact) is read as 2^53-1, as every sum is held. A format or table amount that is not one of the choices is
refused. It is checked before it runs: the tier must exist,
at least one sub-topic must have a name and at most 8 may (the `--topics`
ceiling), sub-topics are renumbered in
order, and the source budget is worked out again from the tier rather than
read from the file. When you rename a sub-topic, clear its `query` and
`terms`: they were written for the old name, and the run searches them as
written. A plan-only run writes no report and no history record; `-o FILE`
writes its plan to FILE instead of stdout.

### Clarifying questions

A question can leave open what to research: "the best heat pump" for which
market, which kind, which climate. Before planning, one low-effort call
(`clarifier_instructions`, `reasoning_effort.clarify`) checks for that,
with the question's web search results in front of it when search is on
(on the `--domains` sites when there are some; a plan made in the same
run reuses that search, while after `--clarify-only` the `--answers` run
searches again), and asks up to three questions, each with two to four readings, the likeliest
first. A clear question gets none, and the run goes straight to its plan.

In the terminal each question lists its readings, then `your own answer`,
then `skip`: arrows and Enter pick one. Typing writes your own answer in
its row (and moves there), and Enter takes it; typing filters nothing.
`skip` leaves one to the research, Esc leaves the rest,
and Ctrl-C ends the run. The answers go to the planner, the analysis, the
follow-up round and the report as the reading to research and answer in;
the fact-check never sees them, and they never rewrite the question, which
the report still prints under its title. The brief shows each under the question it
answers (`read as  Which kind of heat pump? Ductless mini-split`), the live
run keeps the answers under the question (`read as  Ductless mini-split ·
Canada`), and the report opens with them as "Read as", in the terminal,
the `.md`, the PDF and `/resume`; the serve page shows them under the
run's question. Their effect is first seen in the brief's sub-topics,
which were planned for them: `c` asks the questions again, and new
answers make a new plan to compare, so sub-topics edited in the brief are
replaced, while its depth, budget, follow-up and format choices stay. Esc
out of them keeps the plan.

Only a run someone can answer asks: not `--jsonl`, `--silent`, a pipe, `TERM=dumb`, `--plan`, `--resume` or `--replay`, which make no call for it. A
script asks in two steps:

```bash
drsh -p "best heat pump" --clarify-only -o questions.json   # one model request
# fill in "answers": [{"question": "...", "answer": "..."}]
drsh -p "best heat pump" --answers questions.json
```

`--answers` takes the JSON inline as well (a value starting with `{`), or
reads it from stdin with `--answers -`, as `--plan -` reads a plan.

What `--clarify-only` prints (and its `clarify` event) also carries
`cost`, what asking took; handed back in `--answers`, it goes into the
plan's `cost`, so the run counts the clarifier's call too. Answers typed
without it plan as before.

When the plan step fails after the questions were answered (a spending
cap the clarifier's call crossed, a planner error), the answers are not
lost: the run saves them, with the questions and what asking cost, as
`<stem>.<id>.answers.json` in the reports directory, in the shape
`--answers` reads, and its error names the file and the command that
plans from it (`drsh -p "…" --answers <file>`). Answers handed in with
`--answers` are saved the same way, and under `--jsonl` the `done` event's
`answers` field names the file. A run cancelled while planning, or one
with every question skipped, saves none.

A run started from `drsh serve`'s page saves them in the reports directory
the server opened, even when that directory is moved or replaced while the
plan is under way. Its path then names another directory, so the error
gives the file's name and a command that carries the answers inline
(`drsh -p "…" --answers '{…}'`), and the `done` event's `answers` field is
empty.

`--answers '{"answers":[]}'` answers nothing and asks nothing. An answer
with no `question` is an instruction of your own, as a refinement is
([below](#refining-the-plan)). A plan
carries the questions (`questions`) and the answers (`clarifications`), and
so do checkpoints, traces, the `.json` sidecar and the history record: a resumed run, a replay
and `ask` keep the reading. `--clarify-only` cannot be combined with
`--plan-only`, `--answers` or `--replay`, and checks no `--domains` list:
the plan that follows does.

### Refining the plan

A plan that is not what you meant can be changed in words: `p` in the
terminal's brief, "refine plan" on the serve page's review, "Refine…" in Pi's.
"Cover night trains too" or "drop the history, compare prices instead" is one
planner call over the plan as it stands, your edits included, with a search of
the question and the change when search is on. Sub-topics the change leaves
alone stay as they are, query and terms included; the others are the
planner's, up to 8, and the budget follows their count. The depth, the pinned
budget, the sites, the follow-up round and the format stay. A change that
fails leaves the plan as it was, with the reason.

A change that adds sub-topics past the number the depth plans (quick 3,
standard 4, deep 6) says so, with the new count and max sources before and
after: in the terminal's brief, on the serve page's review, and after
`--refine` as a warning on stderr, or under `--jsonl` as an `info` event
with `"code": "plan-grown"`. A plan you had already made larger with `--topics` says
nothing while a change leaves its count as it was.

Each change is shown under the question (`refined  cover night trains too`),
is kept when you answer the clarifying questions again, and goes with the
answers to the analysis, the follow-up round and the report, where a later
one holds over an earlier one for the plan. A plan takes ten, each up to 300
characters; an instant plan, which searches the question alone, takes none.

A script changes a saved plan and gets the new one:

```bash
drsh -p "best heat pump" --plan-only > plan.json
drsh --plan plan.json --refine "cover ground source too" > plan2.json
drsh --plan plan2.json
```

### Researching only your own sites

`--domains` confines every search to a list of sites instead of the open
web:

```bash
drsh -p "how do Go generics constrain type parameters" \
  --domains go.dev,pkg.go.dev
```

Each entry is a host or a URL, from the flag, an edited plan or a
checkpoint alike. It is reduced to its lower-case host, without `www.`,
and covers the host's subdomains, so a path in it is dropped. Only public
sites are accepted: a private or loopback address, `localhost` or a
single-label intranet name is refused, as it would be as a scrape target. A list holds at most
20 sites.

Before planning, so before any model request, each site is checked the way
a run will use it. A search scoped to the site must return pages on it,
and one of the first three must be readable through the scraper (or come
with its text, on Exa and Tavily), with at least 200 characters of text. A
search that comes back empty, rate-limited, or with unresponsive SearXNG
upstream engines (such as a CAPTCHA or suspension) is asked once more, a few
seconds later, before the site is judged: a throttled engine often answers
the second time. A site that fails is named with the reason and
dropped, and the run goes on with the rest. A run where none pass stops
there, naming each site and why. When the search failed on every site
(SearXNG not running, say), no site was really checked, so the run says
instead that no search answered and what to check, as a run without a list
does. The table goes to stderr, and under `--jsonl` each site is a `source`
event.

| Status | Meaning | Researched |
| ------ | ------- | ---------- |
| `ok` | pages found and one read in full | yes |
| `snippet-only` | pages found, but read only from their search snippets: no scraper is configured, or it could not read them | yes |
| `unindexed` | the search engine returned no pages on the site, asked twice; the detail says whether its home page loads, and on SearXNG notes how many upstream engines were unresponsive if any failed while others worked | no |
| `unreadable` | pages found, but none of the first three could be read (blocked, an error status, or a JavaScript shell with no text) and none came with a snippet | no |
| `search-failed` | the search itself failed (a refusal, a rate limit, an outage, or SearXNG's own engines not answering) | no |

Exa and Tavily take the list as their own domain filter. SearXNG and the
Brave Search API have no such parameter, so the list goes into the query as
`site:` operators, which Google, Bing, DuckDuckGo and Brave honour and other
engines ignore (on Brave, a list too long for its 600-character query is
split across several searches). Either
way, a result from a site not on the list is dropped before it is ranked,
so the scope holds even when an engine ignores it. A listed page can
still redirect to a site off the list. The built-in reader stops at such a
redirect. Firecrawl, Exa and Tavily follow it themselves: when the final URL
they report is off the list, `drsh` discards the scraped text. Either way
the page keeps its search snippet, if it has one, with the code `off_scope`.
When the service reports no final URL, `drsh` cannot tell and uses the text
(see [the scraping trust boundary](configuration.md#scraping-trust-boundary)).
A site that SearXNG's
engines do not index is reported `unindexed` before the run starts. When a
probe returns no pages alongside unresponsive upstream engines (for example,
one or two suspended or CAPTCHA'd engines), `drsh` checks whether another
site in the list found pages; if none did, it sends one shared `site:`
check for `w3.org` (or `iana.org` if `w3.org` is in the list). If that
proves other `site:`-capable engines still answer, the empty sites are
reported `unindexed` with the unresponsive engine count instead of
`search-failed`; if it fails too, they stay `search-failed`. With several
instances (a comma-separated `SEARXNG_URL` or `auto`), a site is reported
`unindexed` this way only when every instance answered with no pages and
unresponsive engines; if any refused, timed out or was not asked, the site
stays `search-failed`, since that instance never searched it.

On SearXNG, the list works only as well as the instance's engines that
honour `site:` and still answer this machine. Google, Brave, DuckDuckGo and
Qwant suspend or challenge an address that searches in bursts, and Bing
can answer `site:` with nothing. Yahoo honours `site:` and an OR group of
them, but SearXNG's default settings leave it out of general search. If the
check reports `search-failed` naming suspended engines — or `unindexed`
with unresponsive upstream engines on a site you expect to be indexed —
enable it in `searxng/settings.yml`:

```yaml
engines:
  - name: yahoo
    disabled: false
```

Exa, Tavily and Brave's own API need none of this.

A plan made with `--domains` carries the list (`domains` in `--plan-only`
output), and so does a checkpoint. `--plan` and `--resume` check the sites
again and take no `--domains` of their own. `--replay` searches nothing and
rejects it. With search off there is nothing to confine, and the run
refuses the flag. The run's `.json` and history record list the sites it
used.

`drsh doctor --domains LIST` runs the same check on its own, so a
list can be proved before a run is started on it.

### Revisiting pages from earlier runs

`--revisit ID` reads again, now, a page an earlier run saved: `ID` is a
capture ID from `drsh kb search` — either a 12-character short ID (or an
unambiguous 8+ hex character prefix) or a full `a1.*` capture ID (`best.id` /
`best.short_id`, or an `other_captures` ID) — looked up in `--kb DIR` (default
`--reports`). Give it once per page, up to ten. Each ID is resolved before
anything else, and saved plans, traces and run `.json` artifacts record the
canonical full `a1.*` ID; an ID that is malformed, ambiguous, gone, or whose
run's `.json` changed since the search fails the start, with the kb's code,
before a model request is spent.

Only where the page is goes into the run. Nothing the earlier run kept of it
reaches a model: not its saved text, title, search query, date or verdicts.
The pages are read before the sub-topics search, always trying the built-in
reader first: it fetches each page itself under dial-time address checks and,
under `--domains`, holds every redirect hop to the list before following it.
Static HTML and plain text stay on `direct/3` (preserving deterministic text
comparisons). PDFs are also fetched directly under those same checks and parsed
with LiteParse (`liteparse`) when `liteparse_path` is set, or the built-in
pure-Go PDF parser (`direct-pdf/1`) otherwise.

A JavaScript page whose markup is empty but whose JSON-LD or Next.js/Nuxt
page data holds text is read from that data (still `direct/3`), unless an
external scraper is configured: then that scraper reads it first, and the
data reading is kept only when the scraper fails.

When direct reading fails because a page is an empty JavaScript shell, a bot
challenge, an unsupported content type, or refused by the site (`401`, `403`,
`429`, `451`), and an external scraper is configured (`firecrawl`, `exa`, or
`tavily`), `--revisit` falls back to that scraper with live/uncached fetch
options (Firecrawl `maxAge: 0` and `storeInCache: false`; Exa `maxAgeHours: 0`;
Tavily `/extract` fetches live directly). Missing pages (`404`, `410`), server
errors, off-scope redirects, private targets, and stopped reads never fall back.
Any final URL the fallback scraper reports is checked against target safety
rules and `--domains`, rejecting off-scope destinations as `out_of_scope` and
private targets as `target_rejected`; see
[the scraping trust boundary](configuration.md#scraping-trust-boundary) for the
redirect scope difference on hosted scrapers. A page that is read is a source
like any other. Its text is the page as it is now, it is cited under the URL the
text came from, and the analysis and fact-check judge it with the rest. A page
that cannot be read adds nothing.

Revisited pages share the run's page budget. At most one sub-topic's share
is revisited, and never so many that a sub-topic is left without a page:
`min(10, pages per sub-topic, pages − sub-topics)`. The sub-topics then
divide what the pages read left. The follow-up round keeps its own pages.
A page a search finds again is the one source, with that search's query on
it.

Each chosen page's outcome is an `info` event with a `revisit` field
(`{"id", "url", "read_url", "run_date", "outcome", "code", "text",
"text_reason"}`, the last two for a page read; see below) and is listed
in the run's `.json` under `revisits`, in the order given. `outcome` is one
of:
- `read`; `read_url` is set when a redirect moved the page;
- `gone` (a 404 or 410) or `refused` (a 401, 403, 429 or 451, or a bot check);
- `unreadable`;
- `out_of_scope` (off the `--domains` list, or redirected off it);
- `target_rejected` (not a public web page);
- `duplicate` (chosen twice, or redirected to a page already read);
- `budget_skipped`;
- `cancelled`.

A page that is read is compared with the text the earlier run saved of it,
in the outcome's `text`. The value is `same` or `differs` when one version
of the built-in reader (`direct/3`, …) extracted both. Otherwise it is
`not_comparable`, with `text_reason` the first that applies:
- `saved_snippet`: the earlier run kept only a search snippet;
- `no_saved_text`;
- `saved_text_kind_unknown`;
- `saved_digest_missing`;
- `reader_unknown`: either reading's reader is unrecorded, a PDF reader
  (`liteparse`, `direct-pdf/1`), or a hosted service's (`firecrawl`,
  `exa/contents`, `tavily/extract`), as it is for every run from before drsh
  recorded readers;
- `reader_differs`: another version of the built-in reader.

The comparison is of the extracted text, within the reader's 40,000-byte
cap. `differs` says the text drsh extracted is not the same, not that the
page changed, and `same` says nothing of the page past the cap. The
activity says "the extracted text matches the saved capture" or "differs
from the saved capture".

`--plan-only` writes the pages into the plan as `revisit`: ID, URL and run
date, and the saved text's reader, kind and digest, never the text. `--plan` then reads them without the knowledge base, even if the
earlier run is gone. A checkpoint and a trace keep them too. `--resume` keeps
each recorded outcome, and reads a page again only when its read was cut
short, failed for a passing reason (a timeout, a rate limit, a server
error) or never happened. `--replay` serves the recorded reads without
fetching, and only at the recorded depth and budget, which decide what was
read. `--revisit` is refused with
`--plan`, `--resume`, `--replay`, `--clarify-only` and an instant run, and
the brief or the page's review refuses to switch such a plan to instant: an
instant answer is not fact-checked, and a revisited page is evidence to
check. Both the terminal brief and the serve page's plan review list the
pages before launch, and pages can also be searched, inspected, and staged
interactively via `/kb` on the terminal start screen or the Knowledge Base
drawer in `drsh serve`.

### Resuming an interrupted run

A run that is killed, cancelled, or stopped by an error (a search server
that was down, a timeout) keeps what it did. From the moment its plan is
confirmed it saves a checkpoint after each step, beside its reports:
`<reports>/<name>.<id>.partial.json`, rewritten whole so a kill mid-save
leaves the previous one. It holds the question, the confirmed plan with its
tier and budget, and every search that finished, with its page text. A run
that completes in full removes it; one that is cancelled, fails or ends
incomplete keeps it, and an incomplete run's error names the `--resume`
command for it. While a run is active it holds an OS lock on a hidden
companion file beside the checkpoint (`.<name>.<id>.partial.json.lock`), so
another process will not list it as `stopped`, resume it, or discard it until
the run ends or exits. A run cut short by rate limits is best resumed a few minutes
later: search engines suspend a client for that long.

```bash
drsh --resume reports/<name>.<id>.partial.json
```

A resume runs the saved plan, without planning again or showing the brief.
It does not search again what finished: those searches are served from the
checkpoint. It searches live what did not finish, and what failed, often the
failure being recovered from. So a resume reuses the confirmed plan and
the completed web searches and fetches, and nothing else: the model phases
(choosing the follow-up searches, analyze, fact-check, revise, summarize)
always run again live, and the run gets a fresh `run_timeout`. It
keeps saving to the same checkpoint, so it can be stopped and resumed again.
Its sub-agents may take saved results in another order than the first run
did, so its evidence is close to, not always identical with, what that run
would have reached. `--resume` cannot be combined with `-p`, `--plan`,
`--replay`, `--mode`, `--sources`, `--topics`, `--no-follow-ups`, `--format`,
`--words` or `--tables`: the checkpoint carries all of them, instant or not.
It carries the concurrency and reasoning effort cap the run was given too:
`--concurrency` beside `--resume` throttles the resumed run (a run that kept
hitting rate limits can go on gentler), and `--effort` beside `--resume`
overrides the checkpoint's effort cap (`--effort auto` clears it). A
`/concurrency` chosen on the start screen applies to a run resumed from
`/resume` as well (the 1 that `/mode instant` set does not); `/effort` does
not, so a checkpoint resumed from `/resume` keeps its own effort.

A run killed before its plan was confirmed has nothing saved beyond the
question; run it again.

A run cancelled in the terminal says where its checkpoint is and how to go
on from it: `drsh -p` prints, after `cancelled`,

```text
checkpoint kept: reports/<name>.<id>.partial.json
resume with: drsh --resume reports/<name>.<id>.partial.json (completed web searches are reused; the analysis and fact-check run again)
```

and the interactive session says the same under "research cancelled" on
the start screen. A run cancelled before its plan was confirmed has no
checkpoint and names none.

Since the analysis onward is most of a run's model calls and time, and a
resume does all of it again, cancelling there asks first. In the terminal,
`Esc` during Analyze, Fact-Check or Summarize shows "press esc again to
cancel: a resume keeps the searches, the analysis and fact-check start
over" in place of the hints ("the analysis will be lost" for a `--replay`,
which saves no checkpoint), and only a second `Esc` within 5 seconds
cancels; any other key, or the 5 seconds passing, takes the warning back.
On the serve page the first click on **cancel run** there turns it into
**confirm cancel** with the same warning, and a second click within 5
seconds cancels; any other click takes it back. Before the analysis, one
`Esc` or one click cancels at once. `Ctrl-C` in the terminal, and SIGINT or
SIGTERM to a headless run, always cancel at once.

### Replaying a run

A live run searches again and plans differently every time, so a prompt or
model change cannot be told apart from a change in what the web returned.
`--trace` records a run; `--replay` runs the model phases again on exactly
that evidence:

```bash
drsh -p "question" --trace          # reports/<name>/<name>.trace.json
drsh --replay reports/<name>/<name>.trace.json
OPENAI_MODEL=other/model drsh --replay reports/<name>/<name>.trace.json
```

A replay takes its question, `--mode` and `--sources` from the trace (the
flags override them) and runs the recorded plan whole: the plan the run
used, with the sub-topics the brief added, not the planner's first answer.
It writes its report under `<reports>/replay/`, apart from the original, and
is not saved to the history. Each replay is kept: a second one of the same
question is saved as `<name>-2`, so two models' reports on one trace can be
read side by side (the serve page's [compare](#serve) does). A checked
replay spends model requests on analyze, fact-check and summarize only; an
instant replay spends one model request on answer when relevant recorded
pages remain (and none if overlap filtering drops them all). Its follow-up
round runs the follow-ups the recorded run ran, as it chose them from the
model's answer, without asking the model for new ones, so both runs end on
the same evidence (a trace from before the round was recorded serves the
answer's follow-ups that were searched or read, in its order); any other
search that was not recorded fails instead of searching live. Its
sub-agents run one at a time whatever `concurrency` says, and
`--concurrency` is refused beside it: in parallel they race for pages several
searches return, which changes the pages each counts and whether it runs its
fallback query. Two replays of one trace therefore see the same evidence,
but a replay can differ from the live run it was recorded from by a page or
so; compare replays with replays. `--replay` cannot be combined with `-p`.
A replay of an instant trace ends in its one answer call when relevant
recorded pages remain (or fails before Answer if none overlap), and of a
checked trace in analyze, fact-check and summarize, whatever `--mode` it is
given. Both accept `--effort` to cap the replay's reasoning effort (without
`--effort`, a replay uses the current `reasoning_effort` config rather than
the trace's cap). A checked replay writes the report in the shape the trace
recorded and takes `--format`, `--words` and `--tables` to reshape it: each
replaces its own part of the recorded shape (`--words 600` keeps the recorded
format), and analyze and fact-check run again too, so a reshaped replay is
not only the same decision written differently; [`drsh reshape`](#reshape)
is, in one call. An instant replay keeps
instant's locked settings and dedicated concise, table-free answer prompt
(discarding `--format`, `--words` and `--tables` and any word target).

An empty question is rejected, and so is a run with no API key; neither
writes anything.

If the analyze or report call fails — a provider error after its retries, or
`run_timeout` expiring mid-report — the run still saves what it gathered:
the history record and the `.md` / `.pdf` / `.json` artifacts, with a report
that says it could not be written and includes the analysis when there is
one. The command then exits non-zero, so a script does not mistake it for a
complete report.

While a model call streams, the live frame shows one status line for it,
replaced in place: how long it has waited for the model to start, then, for
a reasoning model, how long it has been thinking (the reasoning itself is
on the serve page, not in the terminal), then progress in a unit that
fits the phase — the part of the analysis being written and its claims so
far, statements judged for the fact-check, words for the report — with the
change since the last line, and "no new output for Ns" once the stream stops
growing. The fact-check runs as several calls at once, and then each has a
row of its own in place of the line, in an order that does not change: its
share ("claims c1-c6", "recommendations r1-r2, conclusion k1"), and whether
it is waiting, thinking, has judged so many of what it was given ("~3 of 7",
an estimate until it is done), has gone quiet, or is being retried. A frame
too short for the rows shows one that counts the calls running and names the
one silent longest.
The clarifying check and the planning, which come before the live frame, show
the same progress beside their spinner, with the questions or sub-topics
written so far. Where escape codes are off (`--no-color`, `NO_COLOR` or
`TERM=dumb`) nothing is animated there: each status is a plain line on stderr,
as in a log.
The status lines are not added to the activity tail, so they cannot push the
source lines out of it; `--jsonl` still carries every one
(`"transient": true`).
See [Driving it from another program](#driving-it-from-another-program).

### Examples

```bash
# Save the report next to the terminal output
drsh -p "question" --output report.md

# Widen the budget
drsh -p "question" --mode deep

# Feed another program or agent
drsh -p "question" --jsonl
```

## Driving it from another program

`--jsonl` is the integration surface: one JSON event per line on stdout,
nothing else on stdout, warnings on stderr.

```bash
dir=$(mktemp -d)
drsh -p "question" --jsonl --reports "$dir" > "$dir/events.jsonl"
tail -n 1 "$dir/events.jsonl"   # progress, and at the end the outcome
```

- **Every run ends on one `done` line**, written after the report files and
  the history record: `status` is `complete`, `incomplete` (a late phase
  failed, or more searches gave nothing than gave something; the report was
  saved), `failed` or `cancelled`, `detail`
  is the error, `artifacts` lists the `.md`, `.pdf` and `.json` it wrote
  and any chart `.svg`,
  and `checkpoint` is the file `--resume` continues from, when a cancelled,
  failed or incomplete run left one (a run stopped before its plan has
  none), and `answers` is the file a run whose plan step failed saved the
  clarifying answers to, for `--answers`. Validation errors (conflicting flags, an empty question, a bad
  `--mode`, no key) end on it too. An invocation rejected before the run
  command starts, such as an unknown flag, can exit without a `done` line.
- **SIGINT or SIGTERM ends a headless run as a cancellation**: it stops,
  writes `done` with `status: cancelled` and its `checkpoint`, and then the
  process ends by that signal, so its exit status (130, 143 in a shell)
  says it was stopped. A second signal ends it at once. A signal drsh was
  started with ignored stays ignored: a script's background
  `drsh --jsonl -p … &` keeps running through Ctrl-C at the script, as
  background jobs do. (The terminal UI handles signals its own way, and
  `serve` is stopped by them, not its runs.)
- When the fact-check runs as several calls at once, `call` events give each
  one's state: `part` names it and `call` holds `state` (`waiting`,
  `thinking`, `writing`, `stalled`, `retrying`, `done` or `failed`),
  `attempt` of `attempts`, how many of the `asked` statements are `judged`
  (an estimate until `done`), and `seconds`, how long the state's clock had
  run at `time`. The first ones list every call, in order; after that one is
  sent when a call starts an attempt or its state or count changes, not every
  second. A `phase`
  event ends them. A count or clock that is zero is left out, as is one that
  does not apply. Versions 0.44 and earlier send none.
- During the clarifying, planning, analysis, follow-up, fact-check,
  summarization and answer calls, a `transient` `info` line arrives every
  second — waiting for the model to start, thinking, the count so far, or "no
  new output for Ns" after ten seconds without any — each with the call's
  clock. Through a shorter pause the last status comes again with the clock
  moved on (in 0.60 and earlier, only the clarifying and planning calls did
  that; the others stood still until the stall notice). `detail` is that one
  line (in 0.39 and earlier, a reasoning model's status also carried its
  latest reasoning after a newline). The reasoning itself comes as `thinking` events, at most
  one a second: `detail` is the text added since the last one, line breaks
  kept, so the `detail`s of one attempt joined are its whole reasoning, and
  `status` is `start` on each attempt's first: a retried call starts its
  reasoning over. They carry the `phase` like any other
  event, and the fact-check's, whose calls run at once and interleave, carry
  the call they belong to in `part` ("claims c1-c6", "conclusions k2-k4"):
  join each `part`'s own. Retries and which model is asked are `info` lines too,
  planning included. The calls where the model suggests URLs (search off,
  search fallback, and unread-page replacement) also stream: their per-second
  progress arrives on each topic's `subagent` event (`line`, with `sub_state`
  omitted so the topic stays running), and their reasoning arrives as `Research`
  `thinking` events carrying the topic's name in `part` and its ID in `sub_id`
  (join by `sub_id` and `part`, since two topics in a hand-edited plan can share
  a name). On an OpenAI-compatible endpoint that ignores `stream: true`, drsh
  retries once without streaming and keeps ticking `suggesting URLs — waiting
  for response · …` on the topic's `subagent` event, though such endpoints
  cannot send live reasoning. Web search HTTP requests and scraping have no periodic
  heartbeat; silence alone does not establish that the process is stuck.
- When the run's limit on model calls or searches at once changes, a
  `throttle` event says so: `throttle` holds `resource` (`model` or
  `search`), `from`, `to`, `reason` (`rate-limited`, `recovered`, or
  `saved` for a run that starts below its ceiling from a limit an earlier
  run learned), `retry_after_ms` (the pause a 429 started) and `since_s`
  (how long ago a saved limit was learned); `detail` is the line the
  terminal and the serve page show ("model calls: 6 at once, down from 8
  (rate-limited; pausing 2s)"). A run with no 429 and nothing saved sends
  none. See [Rate limits](configuration.md#rate-limits).
- Cancelling during provider connection setup also ends with `cancelled`.
- The exit status is non-zero for `incomplete` and `failed`.
- Artifact names come from the question, and a run's files are in a folder
  of the same name (`<reports>/<name>/<name>.json`). The same question
  asked again into one directory keeps the earlier run and saves the new
  one as `<name>-2` (then `-3`, …); the `done` event's `artifacts` name the
  files this run wrote, by their full paths.

The `plan` event arrives once, before the first search, and carries the
plan the run is about to execute in `plan`: the input `--plan` reads.
A `--plan-only` or `--refine` step that ends with no plan (a planner that
gave none, a cancel) sends a `cost` event first, with what it took in
`cost`, the cost of the plan it was given included: the calls were billed,
so a review that keeps the plan it had puts this on it (the serve page and
the Pi extension do), for the run to count them.
A run with `--domains` first sends one `source` event per site, before
planning, with the check's result in `check` (`domain`, `status`, `pages`,
`sample`, `chars`, `detail`).
The other event types are `phase`, `subagent`, `search`, `read`, `verify`,
`citation`, `token`, `report`, `thinking` and `error`; their fields are the
`Event` struct in `internal/ui/events.go`. A `token` event carries the
run's token total in `tokens`, sent after each model call that reports its
usage, and its estimated cost in US dollars in `cost_usd` when the model's
price is known (the `report` event carries both for the whole run; see
[Spending caps](#spending-caps)). The `.json` artifact carries the
structured result: analysis, fact-check, sources and the whole timeline.

`drsh settings` prints the run settings as JSON: each setting's `key`,
`label`, `help`, current `value` (the config's, else the default), its
`choices` (each with the exact `arg` that selects it, such as
`--no-follow-ups=true` for follow-ups off, and what it `implies` for the
others), and for a count its `flag`, its `max` and, for one with no auto
(`concurrency`), its `min` (a count without `min` takes 0, auto). The
`concurrency` setting's `max` and default are the configured
`concurrency`: a value above it is refused. It is the list the terminal
and the serve page draw their controls from; a program offering the
settings should draw from it too, rather than keep its own copy of the
tiers and counts. Beside the list, `search_source` says where a run's
searches go, read from the configuration without a request: `off`,
`public_searxng`, `configured_searxng` (a `searxng_url` of your own, here
or elsewhere), `hosted` (Exa, Tavily or Brave) or `invalid` (a setting the engine
refuses, such as a hosted engine without its key).

For [Pi](https://pi.dev), [`integrations/pi`](../integrations/pi/README.md)
is an extension built on this contract: a `deep_research` tool with live
progress, clarifying questions and plan review in Pi's dialogs, every
setting above as a parameter, and the model calls answered by Pi's own
model.

For a coding agent, [`skills/deep-research`](../skills/deep-research/SKILL.md)
is an [Agent Skill](https://agentskills.io) that follows this contract: it
checks the install with `doctor`, asks before running without a scraper,
runs with `--jsonl` into a fresh
`--reports` directory, waits for `done`, answers from the artifacts, and
uses `ask` and `--resume`. Install it with
`/plugin install deep-research --marketplace juanhuttemann/deep-research` in
Claude Code or `npx skills add juanhuttemann/deep-research` elsewhere. A
test fails if it mentions a flag no command defines.

## `serve`

```bash
drsh serve                      # http://localhost:7777
drsh serve --addr 127.0.0.1:0   # any free port
```

A page for launching a run and auditing what it decided. `serve` opens it
in the default browser once it is listening (`$BROWSER` if set, a program or
a command line such as `firefox --new-window` or `firefox %s`; `wslview` or
Windows' browser under WSL; nothing on a Linux session with no display, such
as SSH, where the URL it prints is the way in); `--no-open` leaves that to
you. On start it prints the page's link, the model and search the page's
runs will use, and the reports folder, to stderr. It follows the system's light or dark setting until the toggle in its top bar picks one, which the browser keeps. The form takes the
question and the same settings the terminal's start screen shows: `--mode`,
`--topics` (as "Sub-topics", auto by default), `--sources` (as "Pages per
topic"), `--no-follow-ups` (as "Follow-ups"), `--format`, `--words`,
`--tables` and `--clarify`, drawn from the list
`/api/info` serves (each with its `value` and its `default`) and launched
as those flags. The instant depth, marked "not fact-checked", sets the
settings it stands for (its served option's `implies`) and disables their
controls, and another depth puts them back; the line above the box then says the
answer is not fact-checked, and an instant run is launched straight away,
with no clarifying questions or plan to review, and its stepper shows
Research and Answer. The depth sits beside the question; the rest, and Search,
are under "settings", which names beside it whatever is set away from its
default, as the terminal's row does. Beside it, "knowledge base" opens a
collapsible offline browser backed by the reports directory (`GET /api/kb/search`,
`GET /api/kb/show`, `GET /api/kb/check`): switch between **sources** (search
saved captures, inspect their saved text and fact-check quotes/verdicts, and
stage up to ten pages to revisit in the next run) and **prior runs** (check
exact and related earlier runs for a question, each with its tier,
confidence and blocked count, with links to open completed reports). Staged revisits appear as removable chips in the form, are carried
through clarify into the plan review (where they are listed above the
sub-topics and preserved in the edited plan), stay staged if a plan review is
discarded, and clear once the reviewed run starts; instant mode rejects
launching while revisits are staged. Search is the
web, or "Only these sites", which opens a box for the list (`--domains`)
and keeps the last one typed. The empty question box shows an example, and
Tab takes it as the question: a hot question from Stack Exchange's space,
history or physics site, which the browser fetches from
`api.stackexchange.com` on each load, or one of ten built-in ones until
that answers or when it cannot. The run then opens with a checklist of the
sites, each marked usable, from snippets only, or dropped with the reason,
and the plan review shows them. Research first asks the clarifying
questions (the same as `--clarify-only`), as radio groups with a box for a
reading of your own and a skip, when the question leaves something open;
otherwise, or with Clarify off, it goes on by itself. Then it makes the
plan (the same as `--plan-only`, with `--answers`) and opens it for review, as the CLI's brief does: rename,
add and remove sub-topics, change the search each one runs, change the
depth, turn the follow-up round off or on, or change the report's format:
the review settings the terminal brief's keys change (`d`, `f`, `t`), drawn
from the same list. Under the question is the reading the plan was made
for, with "change answers", which opens the questions again and makes a new
plan for the new answers, keeping the review's settings. The box above the
sub-topics takes a change in words ([Refining the plan](#refining-the-plan)).
Each
change is worked out by the server (`/api/plan`) as the brief works it out,
budget per sub-agent included. Under each name is the planner's description of the sub-topic, which
is for reading: research never sends it. Below that is the query the
sub-agent searches, editable in place; a sub-topic added here can be given
one too. A renamed sub-topic drops the query the planner wrote for its old
name unless you type one, and a sub-topic with no query searches the question
with its name. A query you change drops the terms the planner wrote to judge
results for its own, so that sub-topic keeps every result its search returns. Start research runs the
edited plan (the same as `--plan`, history record included). While it runs
the page shows the live frame, the terminal's in a browser
([surfaces.md](surfaces.md) lists what the two share): each topic's
activity under one header in the topic's colour, opened by a click or its
digit (`a` shows or hides the activity); a page's read as one row with a
spinner, then a green, yellow or red dot, linked; and the reached phases
on the strip as buttons that open what each phase did (the plan's
sub-topics with their searches and terms, every topic's rows, each phase's
reasoning), closed again with `Esc`. While a model reasons, the status row says
which phase is thinking and for how long, and a thinking row below the
sub-agents holds the reasoning, a section per model call headed by its
phase; open it to read along. It follows the newest text unless you scroll up. Interrupted runs are listed on the start
screen with Resume (the same as `--resume`) and Discard, which deletes the
checkpoint. A tab left open while the server was killed and started again
offers to resume the run it was showing. When it ends it opens on
the Reading view: the report's text without its inline citations or claim
IDs. The "citations" button above it shows the links to the sources in the
text, and hides them again; the browser remembers the choice for every
report. A report with no such links has no button, and one made only of
citations says so until they are shown. The Reading view is not
the `.md` or `.pdf` download, which adds the title, confidence and the cited
sources, and keeps the citations. Audit, beside it, reads the run's `.json` artifact and shows what the report leaves out
as working: the answer, the statements the fact-check blocked and why,
every claim with its verdict, each quote inside the saved source text the
check located it in, every source the run retrieved (cited or not), how
each key figure was computed and what could not be, and the searches the
analysis would run next. Every source is marked `fetched`, `snippet only` or
`never fetched`, and named by its site, path and query under its title, or
by its full URL where two sources would read the same; hovering a row in
the source list shows the full URL. Cards use readable kinds (Conclusion or
Recommendation) instead of internal IDs. Open “Based on … claims” to read
the full supporting statements and their verdicts, then select “Inspect
evidence” to see why each claim received its result. Claim references in
blocking reasons open the same inspector; revision links return to the
earlier statement. The inspector explains the selected verdict and source
availability beside the evidence, and distinguishes a quote found in a
search snippet from one found in fetched page text. Each approved statement,
and each claim in the inspector, also says how many distinct sites or owners
its sources come from, or names the one they all come from. This is
information, not a warning: an official source can be enough alone, and
different owners are no proof of independence (a blog on its own domain and
its author's GitHub count as two). Runs saved before this was counted do not
show it. “Back to selection”
returns to the card or list row you opened.
Time and tokens, closed at the end of the Audit until opened, is what each
stage of the run took and cost, from the `.json`'s
[`stages`](#output-and-exports): one table of time (with the time its calls
waited for the model limit), model calls, retries, 429s and searches, and
one of input, output, reasoning (with its share of the output), cached and
wasted tokens, each with a total. Reasoning and cached tokens read "–" where
the provider reported none, and their totals add only the stages that did.
On a model with a known price, the tokens table ends with each stage's
estimated cost (`cost_usd`) and their total; a stage paid by a subscription
plan is blank there, and a run with no price has no cost column.
A run saved before stages were recorded has no such section.
A run in which no page was read in full says so above both views: every claim was then
checked against a search snippet. While a run is going, five snippets in a
row with no page read, with a scraper set up, put up a notice that the
scraper may be down, while the run can still be cancelled. A quote is highlighted where it appears verbatim; one
the check located only after normalising markup and whitespace is marked
located but not highlighted. The start screen lists the 50 most recent runs
in the reports directory, and `/?run=<name>/<name>.json` opens any of them
(`/?run=<name>.json` for a run saved straight in the directory, as runs once
were). The
search box beside Recent runs searches every run in the directory, not only
those 50, as you type. It keeps the finished runs holding every word typed,
in any case, in their headline, question or file name, as `/resume` does
(`GET /api/runs?q=…`). `/` puts the cursor in it from anywhere on the start
screen but a field, Enter opens the top match, and Esc clears the search.
Each of Recent runs says its confidence and blocked count after its time, as
`/resume` does.

**delete**, on each of the Recent runs and beside an open report's downloads,
deletes a finished run for good. It asks first, in place of the button; keep
or Esc leaves the run alone. The run's `.json`, `.md`, `.pdf`, `.chat.jsonl`,
`.trace.json` and `.edits` go, with the exports of its edits
(`<name>.r<N>.md` and `.pdf`) and its charts, and then its folder; a file
put in the folder by hand is left, and the folder with it. For a run saved
straight in the directory, as runs once were, the charts that go are those
no other run beside it uses; when another run's file cannot be read, they
are kept. Its saved
sources leave the [knowledge base](#kb) with it. The run's record in the
history file stays: `drsh list` leaves it out, and `drsh list --all` labels it
`[deleted]`. A delete is refused while a run is active, while a question about
the report is being answered or an edit of it saved, and when another run was
saved under the same name since the page listed or opened it: reload the page
then. A question counts wherever it was asked, `drsh ask` and the terminal
session included. Replays have no delete, also when their own directory is the
one served.
(`DELETE /api/runs/<name>%2F<name>.json`.)

It needs no terminal, so it is also the live view where the terminal UI is
not available (Windows). Copy report, beside the views, copies the report
shown to the clipboard as Markdown. It is made from the saved run and the
revision in effect, in the form of the run's `.md`; changes made to the `.md`
by hand are not in it. Below them, Ask about this report takes
follow-up questions, answered as `ask` answers them, and edits of the
report ([Editing the report](#editing-the-report)): a proposed edit's diff
shows in the conversation with apply and discard buttons, and once one is
saved the report and its downloads are that revision's, with an undo above
it. The conversation is saved with the run: opening a report, or reloading
the page, shows the questions asked about it there, in the terminal and by
`drsh ask`, and Recent runs dates and orders a run by its last question when
that is newer, as `/resume` does. What another tab or the terminal asks
meanwhile shows when the page is reloaded. If the earlier questions cannot be
read, or take more than five seconds to come, the report opens without them
and the page says "The earlier questions could not be read."; a question asked
then is answered without them. They are not deleted, and reloading tries again.
If another run was written over this one while it was loading, the page does
not open it and asks you to reload. An earlier turn shows its
question, its answer and a note of what it did to the report, not the edit's
diff: a proposed edit can be applied or discarded only until the page is
reloaded or another run is opened, so ask for it again after that.

Beside the downloads, **reshape** writes the report again in another format,
length or table amount, as [`drsh reshape`](#reshape) does: the form starts on
the report's own shape, and rewrite makes one model call and opens the new
report. It is not shown on a run that cannot be reshaped. **compare** lists
the question's other reports (asked again, reshaped, and the replays in
`reports/replay`, which Recent runs leaves out; not a run whose report was
never written) and shows one beside this one:
model, format, confidence, claims supported, sources, tokens and time, then
both reports in two columns. Either side can be changed to any of the
question's reports, so two replays can be compared with each other. A reshaped
report's tokens and time are its one call's. It is not shown when the question
has one report. Replays saved away from their run (`--replay` with another
`--reports`) are opened by serving their own directory, where they are listed
as its runs: `drsh serve --reports <dir>/replay`.

| Flag | Default | Meaning |
|---|---|---|
| `--addr HOST:PORT` | `127.0.0.1:7777` | address to listen on |
| `--reports DIR` | `reports` | where runs write their artifacts, which the page can [delete](#serve); served at `/reports/`, with a directory listing |
| `--no-open` | off | do not open the page in the default browser |

- The top bar shows what the next run uses: the model, and the search
  engine with what reads the pages (`searxng + firecrawl`), without their
  hosts. Page text comes from `firecrawl`,
  `exa`, `tavily`, `page text included` when the engine sends it with each
  result, or `snippets only`; a search setting a run would refuse shows
  `not usable:` with the reason. Hover a chip for the full text.
- Click the model to switch it: the menu lists the model saved and the ones
  picked before it, as [`/model`](#a-bare-drsh) does. A pick is saved for
  every later `drsh` run, not only this page's, and the next question about a
  report uses it too. On a Claude model those questions need an Anthropic API
  key, the subscription's too: Claude Code runs the research but cannot answer
  them. A model set in the environment (`OPENAI_MODEL`, `.env`) still wins,
  and the menu says so. A model whose provider has no key any more is
  refused, and so is a Claude subscription's with Claude Code signed out and
  no Anthropic API key to use instead. For a model not listed, run
  `drsh model` in a terminal.
- A configuration change needs no restart: `drsh model`, `drsh login`, `drsh
  setup` and edits to `config.yaml`, `agent.yaml` or the config directory's
  `.env` take effect on the next run or question, and show when the page is
  refreshed. A run already going keeps the settings it started with. That
  includes the proxy (`HTTPS_PROXY`) and the trusted certificates
  (`SSL_CERT_FILE`) a `.env` names. Variables set in the shell that started
  `serve` are read once: those need a restart. Resuming a run from the page
  takes the configured concurrency when the run had more. A file that no
  longer loads fails the next run with the reason, which the start screen
  shows too.
- One run at a time: a second launch is refused until the first ends. While
  a launch waits for its configuration (a key command asking a password
  manager, for example) the page says "starting", and Cancel drops it.
- Closing or reloading the tab does not cancel the run; the Cancel button
  does. A dropped connection resumes from the last event it saw
  (`Last-Event-ID`); a reloaded tab replays the run from the events the
  server kept, which are the current run's last 10000. A tab that needs
  events no longer kept gets a `gap` event and a frame marked incomplete,
  not a stream that silently starts mid-run. Event ids keep counting across runs and
  restarts, and each run begins with a `start` line carrying its request. A
  server that has not run anything yet sends `idle` on connect, so a tab
  left open across a restart stops showing the old run as live.
- It is a tool for this machine, with no authentication. It answers only
  requests from this machine addressed to `localhost`, `127.0.0.1` or
  `[::1]`, whatever `--addr` binds, so a page that rebinds its own name to
  your address is refused, and so is another machine, whatever `Host` it
  sends. It refuses cross-site POSTs, and a launch or a question must be
  `application/json`, so another site cannot spend your API credits.
- A question does not wait for the run slot: you can ask about one run
  while another runs.

### Watching runs started elsewhere

With `live_runs: true` ([configuration](configuration.md#configyaml-keys)),
a research run started with `--jsonl` by something other than the page
(the Claude Code skill, the Pi extension, a script) also copies its events
to `~/.deep-research/live/<id>.jsonl`, beside a manifest, `<id>.json`, that
names its question and its reports folder. Its stdout does not change, so
the harness needs nothing new. Steps that stop before the research
(`--clarify-only`, `--plan-only`, `--refine`), replays, `reshape` and the
page's own runs are not copied. A run holds a lock on `<id>.lock` while it
runs, which is how serve tells a live run from one that ended, on every
platform. Its files stay after it ends, and a run that starts later deletes
those that ended more than 24 hours before.

`drsh serve`, started with `live_runs` on, looks at the folder every 2
seconds. When it is idle and exactly one run is live, it shows that run in
the live frame by itself, from its first event. With several, the start
screen lists them under "Live runs", to pick one. A run serve watched, or
that you left, is not shown again by itself.

Watching is read-only:

- The setup line gives way to a "watching" tag: the model and search shown
  there are serve's, not those of the run, which its harness configured.
- Cancel becomes "stop watching". It leaves the run going and takes the
  page back to the start screen. The page cannot stop another program's run.
- A launch from the page is refused while it watches, as while a run is
  active.
- Once the run ends, its report, audit, charts, downloads and permalink are
  served from its own folder, as `live/<id>/<file>`, and only for a run in
  the folder. Asking about the report, editing it, reshaping, comparing and
  deleting are hidden: they would use serve's model and change a folder that
  is the harness's.
- A run that ends without a done line (killed) is shown as failed.

## `ask`

```bash
drsh ask reports/<run>/<run>.json -p "Which source gives the price?"
drsh ask reports/<run>/<run>.json        # one question per line; an empty line ends it
drsh ask reports/<run>/<run>.json --fresh -p "Which source gives the price?"  # without the earlier questions
```

Answers follow-up questions about a finished run from what the run saved:
its report, its claims with the status the fact-check gave each, and the
stored text of every page it fetched (the `.json` artifact's `pages`). The
model reads the pages through two tools, `search_sources` (which pages
mention something) and `read_source` (one page's passages about it), so a
question can reach a passage the report never quoted. Nothing is searched
again; a question the run's pages do not answer is answered as such, with
the suggestion to research it as a new question.

Each question carries the conversation before it, so "and the second one?"
works: its latest 8 questions and answers, each cut to 4000 characters, so a
long conversation never outgrows the model's context. The whole of it is
still saved, in `<run>.chat.jsonl` beside the `.json`, and it is one
conversation wherever it is asked: `drsh ask`, with or without `-p`, the
terminal's `ask ▸` box and the serve page each continue from what the others
saved. `drsh ask` without `-p` says on a terminal how many earlier questions
it continues after. `--fresh` starts without them: the model is told nothing
of them, they stay saved, and the new ones are saved after them. A question
that cannot be saved (a read-only directory, or a `.chat.jsonl` that is a
symlink or otherwise not a regular file, which is neither read nor written)
is still answered, with a warning on stderr and exit status 0. A note of an
edit that cannot be saved is saved with the conversation's next question or
edit that can be. The answers are not fact-checked: the model is told to state as fact
only what the run established and to give the status of a claim that was
not, but nothing holds it to that the way the report's answer is held.
Asking needs a model that supports tool calls; with one that does not, the
first question fails at once and says to set `OPENAI_MODEL` to one that does.
With `provider: claude` it needs `ANTHROPIC_API_KEY`, even when Claude Code is
signed in: `claude -p` cannot call the two tools.

### Editing the report

The same conversation edits the report. Ask for a change in your own words
("cut the background section", "add a paragraph on the limitations") and
the model proposes an edit instead of answering: you are shown its diff
above its reply, and nothing is saved. On a terminal the added text is
rendered as the report is, under a green bar in the margin, and a removed
paragraph is one struck-out row under a red one; piped or with
`--no-color`, `NO_COLOR` or `TERM=dumb` it is a plain `+`/`-` line diff,
added and removed paragraphs wrapped whole. The serve page shows it the
same way, above the reply, with apply and discard under it. Reply to change it ("keep the first
paragraph"), or say "save it", "discard that" or "undo the last edit". In
the terminal, `/save`, `/discard` and `/undo` do the same at once, without
asking the model, as the serve page's buttons do, and `/diff` prints the
pending edit's whole line diff: every changed line wrapped and none cut
short, blank lines and indentation as written, and a line holding a tab,
trailing spaces, a carriage return or another character that prints as
nothing shown in quotes with its escapes (`"\tcode"`, `"a line  "`).
They work at the `ask ▸` prompt and in `drsh ask`'s line-by-line mode; the
next question's model is told what they did, and it is saved with the
question before it. An
instruction that says to save ("remove the background and save it") saves
in the same turn. A request that can be read more than one way is proposed
on its likelier reading ("summarize in one sentence" adds a summary at the
top), with the other said in the reply, rather than asked about: amending
the diff is quicker than answering a question. Whether a message asks to
save is the model's judgement, so a save is always said as `Saved revision
N` under the answer, and undo takes it back.

An edit keeps the citations and caveats of the prose it revises, and an
addition is written from the run's saved pages, cited by their URLs; a
link to a page the run did not read is refused, and the model says when
the pages do not support what was asked. Edits are not fact-checked.

Each save is a revision, kept beside the run as `<name>.edits` with its
own exports, `<name>.r<N>.md` and `<name>.r<N>.pdf`, which open with a note
that they were edited and that the confidence, fact-check and sources below
are the original run's. The run's own `.md`, `.pdf` and `.json` are never
changed. Undoing a save deletes that revision's `.r<N>.md` and `.pdf`:
nothing can put an undone revision back in effect (saving the same text
again makes a new revision), so its files would only be left over. Its text
stays in the `.edits` history. Later questions and edits are about the revision in effect, and
`/resume` and the serve page show it. An unsaved edit lasts as long as the
conversation; one made before another session saved an edit of the same
report is dropped rather than saved over it. On the serve page each tab's
conversation saves only the edit it was shown: when another tab on the same
report has proposed one since, "save it" saves nothing and says so. Running
the same question again keeps the run, its revisions and its
conversation, and saves the new run under a name of its own, as a replay
and a [reshape](#reshape) are. A reshaped report is written from the run's
findings, so it does not carry the edits over.

### `reshape`

`drsh reshape` writes a finished run's report again in another format, length
or table amount, from what the run already found and checked:

```bash
drsh reshape reports/<run>/<run>.json --format brief
drsh reshape reports/<run>/<run>.json --words 1200 --tables none
drsh reshape reports/<run>/<run>.json --effort high     # the same shape, written again
```

It makes one model call. Nothing is searched, analyzed or fact-checked again,
so the verdicts, the sources and the confidence are the run's own. Where
[`--replay`](#replaying-a-run) needs a trace and repeats the analysis and the
fact-check, this needs only the run's `.json`.

| Flag | Default | Meaning |
|---|---|---|
| `--format`, `--words`, `--tables` | the run's | the new shape, as for a run; one not given stays as the run had it, and `--words 0` goes back to the format's own length |
| `--effort LEVEL` | `auto` | cap how hard the call reasons |
| `--jsonl`, `--silent`, `--no-color` | off | as for a run |

The new report is saved in the reports directory as `<name>-2`, `-3` and so
on, in a folder of its own like any run's, and the run's own files are not
touched. It is in `drsh list`, `/resume` and the serve
page's Recent runs as a run of the same question. A replay's rewrite stays in
`reports/replay` with it and, like a replay, is in none of those lists; the
page's compare finds it. Its `.json` names the run it
came from in `reshaped_from`, and its tokens and times are the one call's.

A run whose report call failed after its findings were checked can be
reshaped too, which writes the report it never got. One marked as incomplete
research stays marked. Refused: an instant run, a run that was never
analyzed, and one that kept no page text (a run without web search).

In the terminal, `/reshape` at a report's `ask ▸` box does the same for the
report open there. Alone it asks for the format, the length and the tables,
each starting on the report's own; `/reshape brief 400` takes them as typed.
The new report is printed and takes the next question.

A run watched in the terminal UI takes questions under "Ask about this
report" once its report is printed, in an `ask ▸` box with its keys under
it; an empty line, Esc, Ctrl-D or Ctrl-C twice ends them, `/save`,
`/discard`, `/undo` and `/diff` act on the report's edits ([Editing the
report](#editing-the-report)), and `/resume` and `/model` work as
in [a bare `drsh`](#a-bare-drsh). Those questions, unlike `ask`'s, are kept
in the run's session.

| Flag | Default | Meaning |
|---|---|---|
| `-p`, `--prompt` | | one question; without it, questions are read one per line from stdin |
| `--no-color` | `false` | print the answer's Markdown as is, with no colour and no spinner |

While it waits, `ask` shows a spinner on stderr. It shows none, and prints no
status line in its place, when stdout or stderr is not a terminal or under
`--no-color`, `NO_COLOR` or `TERM=dumb`. The same three settings turn all its
colour off. Without them, each stream is coloured only if it is a terminal:
the answer, an edit's diff and its note go to stdout, the `ask ▸` prompt to
stderr. So with stdout piped the answer is plain, while the prompt on the
terminal keeps its colour.

## `audit`

`drsh audit` prints a finished run's audit from its `.json`, as the serve
page's Audit view shows it. It reads only that file: no configuration, key,
search or model call is needed.

```bash
drsh audit reports/<run>/<run>.json
drsh audit reports/<run>/<run>.json | grep -A3 "Contradicted"
```

It opens with the run's title, confidence and counts (statements passed and
blocked, claims supported, sources fetched in full), then lists:

- **Answer**: the conclusions and recommendations that passed the
  fact-check, each with the statement it revises, how many sites or owners
  it rests on, and the claims it is based on with their verdicts.
- **Not established**: those that were blocked, with the reason, and the
  claim that blocked each.
- **Claims**: every claim with what the run concluded of it, the checker's
  verdicts and reasons, its cited sources, and each quote, marked as found in
  the saved page text, found only in a search snippet, not found, or with no
  saved text to check.
- **Sources**: each source's provenance (fetched, snippet only, never
  fetched) and whether the report cites it.
- **Further searches**: what the analysis would search next. These were not
  run.

Claims, conclusions and recommendations are numbered as on the serve page
("Claim #2"), and the ids in the checker's reasons are written as those
numbers. An instant run says it was not fact-checked. A report with a saved
edit is audited as the original run, and the audit says so. The page's
Figures and its evidence inspector are not in it.

On a terminal the audit is coloured and wrapped to its width. Through a pipe,
or under `--no-color`, `NO_COLOR` or `TERM=dumb`, it has no escape codes, and
through a pipe each item is one line.

| Flag | Default | Meaning |
|---|---|---|
| `--no-color` | `false` | no ANSI colour |

## `list`

```bash
drsh list
drsh list -q "wind turbine" --model claude -n 5
drsh list --all
drsh list --json
```

Lists past runs from the JSONL history file (`data_file` in `config.yaml`,
default `~/.deep-research/research.jsonl`), newest first. Each entry shows its
date, title (or question), confidence, how many conclusions and
recommendations the fact-check blocked (`Blocked: N`, only when any were;
`blocked` in `--json`, absent for a run never fact-checked), findings,
successfully fetched sources, and token usage, along with the model, depth tier (`quick`, `standard`, `deep`,
or `instant`), total duration (sum of recorded stage wall times when present),
and the saved `.json` artifact path (`Report: <path>`, printed relative to the
current directory when inside it and absolute otherwise, directly usable with
[`drsh ask`](#ask)).

Runs whose recorded `json_path` no longer exists on disk, or now holds a later
run saved under the same name, are hidden by default; pass `--all` to include
them, labelled `[deleted]`. Older history records that
predate `json_path` remain visible. When any are hidden, the text output says
how many after the list (`N hidden with deleted report files; pass --all to
include them`), or in place of an empty list. The count includes only the
hidden runs that match `-q` and `--model`.

| Flag | Default | Meaning |
| ---- | ------- | ------- |
| `--query`, `-q TEXT` | — | case-insensitive multi-word match: every word must appear across title, question, or model |
| `--model TEXT` | — | case-insensitive substring filter on the model name |
| `--limit`, `-n N` | unlimited | cap output to the newest `N` matching runs (`>= 1`) |
| `--all` | off | include runs whose saved `.json` file was deleted on disk, labelled `[deleted]` |
| `--json` | off | print a single JSON object `{"runs": [...], "total": N, "skipped": M}` |

In `--json` mode, `runs` is always a JSON array (`[]` when empty) capped by
`--limit`, `total` is the total number of matching runs before `--limit`, and
`skipped` counts unreadable lines in the history file (omitting the stderr
warning printed in text mode). Each entry carries `timestamp`, `question`,
`confidence`, `findings`, `fetched`, and `tokens`, plus `id` (absent for older
records saved without one), `title`, `model`,
`provider`, `depth`, `duration_ms`, `json_path` (stored canonical path),
`deleted` (`true` under `--all` when the file is missing or is a later run's), and `error` when
present.

History keeps each source's text bounded — the first 4000 characters, marked
when cut — because the file is an append-only index that is read back whole.
The stored text of every fetched source is in that run's `.json` artifact,
under `pages`.

New history records contain the full research result plus a run `id`, its
absolute `json_path` and `depth` tier, structured `analysis`, `fact_check`,
`summary`, source statuses and `tokens`, and `cost_usd`, the estimated cost,
when the model's price was known. Older records still load, with their
string analysis and top-level confidence and gaps converted on read; fields and
verification data that old records never carried stay omitted or unknown.

## `kb`

```bash
drsh kb search "glacier erosion" [--limit 10] [--full-ids] [--reports DIR] [--json]
drsh kb show <capture-id> [--reports DIR] [--json]
drsh kb check "<question>" [--limit 10] [--reports DIR] [--json]
```

Searches the sources saved runs kept: each run's `.json` in the reports
directory (default `reports`) and in its immediate subdirectories, which is
where each run's own folder is, and where the Pi extension and the bundled
skill put one run each. A run's own folder one level further down
(`<subdirectory>/<name>/<name>.json`, as a run the Pi extension started is
saved) is searched too. It reads
files only, so it needs no key, search engine or network, and a run is
searchable as soon as its `.json` is written.

`search` is full-text search (SQLite FTS5) over each source's title and URL
and the text the run saved of it. Words are matched whole, case and accents
ignored ("energie" finds "Énergie"); a word of four or more characters,
letters or digits ("gpt4"), also finds longer words that start with it
("glacier" finds "glaciers", but not "subglacier"), and a shorter one
("AI", "ice") only itself. Common English words and repeats are dropped.
Text in Chinese, Japanese or Korean is not split into words: a run of such
characters is one word, found by a query that is that run or, at four
characters or more, its start. A source
matches when its title and URL together, or its text, hold at least half the
query's words (`match.coverage` is that share). Matches are ranked by BM25,
a title match weighing most and the text least; the run's date only breaks
ties. Results are grouped by page: one page cited by several runs is one
result, its best match first, with up to five other captures of it listed
by ID and run date. `--limit` (1–100) counts pages. A query over 1024
bytes, or with more than 32 words once common words and repeats are
dropped, is refused.

Each result says whether the run cited the source in its report or only
retrieved it (unknown for runs from before drsh recorded that), and what
text it saved: the **page text** read at the time, a
**search snippet** (the page could not be read and the search engine's
snippet was kept), text of unknown kind, or none. Dates are the run's date; a run records no
per-page fetch time. Instant runs are marked as not fact-checked.

`show` prints one capture: the run it came from, the saved text, and each
fact-check quote taken from it with whether the quote was found in the page,
the checker's verdict and the run's conclusion on the claim. A run from
before quotes were tied to sources says so.

The search index is kept in your cache folder
(`$XDG_CACHE_HOME/deep-research/kb/`, by default
`~/.cache/deep-research/kb/`, on Linux;
`~/Library/Caches/deep-research/kb/` on macOS;
`%LOCALAPPDATA%\deep-research\kb` on Windows), one file per reports
directory. On Linux and macOS the folder and file are made readable only by
you, and a search that cannot make them so keeps its index in memory
instead; on Windows they take the cache folder's access, which is yours by
default. It holds a copy of the saved text of every run indexed (106 MB for
312 runs whose `.json` files took 146 MB) and only speeds searches up: each
search reads and hashes every run file, re-indexes the ones whose contents
changed and drops the ones that are gone, so an answer is built from the
files as the search read them. A run rewritten after that read shows up in
the next search; `show` on an ID from the earlier one then says the capture
is stale. Deleting the index is safe while no `drsh kb search` is
running; the next search builds it again, which takes longer (1.6 s for those 312 runs, against 0.3 s once
built). When the file cannot be used (a full disk, a damaged file, another
command holding it for more than five seconds), `search` and short-ID `show`
build the index in memory instead and say so on stderr; a damaged file is left
for you to delete. Two commands using the index at once take turns.

A capture ID (`a1.*`) names the run's file, the exact version of it and the
source. Each capture also has a deterministic 12-character lowercase hex
`short_id` (`sha256(id)[:12]`): `drsh kb search` prints short IDs in text
output (`--full-ids` prints the full `a1.*` IDs instead), and both `drsh kb
show` and `drsh --revisit` accept either a full `a1.*` ID or a short ID /
unambiguous 8–12 hex character prefix (case-insensitive). Full `a1.*` IDs never
touch the index and read the run's file directly; short IDs and prefixes
resolve through the index to the full ID and then read and digest-verify the
run's file the same way. Rerunning a question in the same directory keeps the
earlier run's file, so its IDs keep working; when the file at an ID's path has
changed since, a full `a1.*` ID answers `stale_capture` while an old short ID
answers `not_found`: search again. Moving the whole reports directory keeps
IDs; moving one run's file within it does not.

`check` says whether this same question was researched before: the saved
runs of it, newest first (a run with no date last), each `complete`,
`failed` (saved with an error, its report incomplete) or `stopped` (a
checkpoint, `.partial.json`, which `--resume` continues; dated when it was
last written). The same question means equal once case is set aside (simple
Unicode case folding) and runs of spaces, tabs and newlines are one space;
punctuation, numbers and wording count, so "cheaper than" and "more
expensive than" are two questions. Non-exact runs (complete, failed or
stopped) whose question and title cover at least half of the query's
distinctive terms (Unicode case- and accent-folded, common English words
dropped, exact or bidirectional 4+ character prefix match) are also
returned as `related`, ranked by term overlap then newest first, capped by
`--limit`; stopword-only queries return no related runs. When no exact
match is found, text output still says so and then lists `related past
runs:` with each run's date, state, path and verbatim question so you can
tell whether a paraphrase answers yours. Each line ends with what the run's
file says of its depth tier, confidence and blocked conclusions and
recommendations, `(standard · high confidence · 2 blocked)`, when it says
any; broader source lookup remains
`search`'s job. `check` reads only the head of each file (the question,
title, date, outcome, tier, confidence and analysis come before the pages), never the index: about
0.3 s for 312 runs. It looks where `search` does, checkpoints included;
replays, reshaped reports and traces are not runs of their own. `--limit` (1–100) caps both
`runs` and `related`; `total` counts all exact runs. Files it passed over
are listed in `skipped`, and `unread` counts those that may be runs (every
reason but `not_a_run`). With no exact match and any unread, the text says
so rather than "not researched before" (still listing `related past runs:`
below if any matched): one of the unread files may be a run of the
question.

Not searched: checkpoints (`.partial.json`), traces, replays (`replay/`),
reshaped reports (their pages are the original run's; a run whose report had
failed is not searched, so one report made from it is),
edit histories, drsh helper JSON files (saved plans, clarifying questions or
answers, and `drsh settings` output, recognized by schema regardless of
filename), hidden files and folders, runs that ended with an error or are
marked as incomplete research (and reports reshaped from those), symlinks and
anything deeper than one subdirectory but a run's own folder in it.

### `--json`

One document on stdout. Arrays are always present; an unknown value is
`null`.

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

`show` prints `{"kb": 1, "capture": {…}, "error": null}`; the capture
carries `id`, `short_id`, `path`, `artifact_sha256`, `url`, `canonical_url`, `title`,
`search_query`, `status`, `cited`, `text_kind`, `text`, `text_sha256`,
`reader` (what extracted the saved text: `direct/3` for the built-in HTML
reader at its version, `direct-pdf/1` for the built-in pure-Go PDF parser,
`liteparse`, `firecrawl`, `exa/search`, `exa/contents`,
`tavily/search` or `tavily/extract`; `null` for a snippet and for runs from
before drsh recorded it),
`run`, `passages_available` and `passages` (`quote`, `located`, `verdict`,
`claim`).

`check` prints `{"kb": 1, "question": "…", "root": "reports", "runs":
[{"path": "…", "question": "…", "title": "…", "run_date": "…", "state":
"complete", "depth": "standard", "confidence": "high", "blocked": 2}],
"total": 1, "related": […], "skipped": […], "unread": 0,
"error": null}`; `related` holds non-exact runs in the same entry shape
(capped by `--limit`, always `[]` when empty), and `state` is `complete`,
`failed` or `stopped`. `depth` and `confidence` are the run's tier and
confidence, and `blocked` counts its conclusions and recommendations the
fact-check did not approve (revisions included, as the Audit's "Not
established" does); each is `null` where the file does not say: a
checkpoint, an instant run (no analysis to count) or an older run. No earlier exact run is `"runs": []`, `"total": 0`,
exit 0, which a failed check (an `error`, exit 1) never is.

`text_kind` is `page_text`, `search_snippet`, `unknown` or `null` (no
text). `error.code` is one of `root_unreadable`, `not_found`,
`stale_capture`, `capture_unreadable`, `invalid_id`, `ambiguous_id`; a `skipped` reason is
one of `unreadable`, `invalid_json`, `not_a_run` (no question or no report,
or no question or plan in a checkpoint), `unsupported_run` (a run this drsh
cannot read: another version's, or with another field missing or any of the
wrong type), `errored_run`, `too_large`. For `search` and `check`, a missing reports directory is an empty
result, exit 0; for `show` it is `not_found`. An `error` exits 1. A usage error (no
words to search for, an empty question, a bad `--limit`, a missing argument) exits 1 with
nothing on stdout and the message on stderr. `--help` prints to stdout as
usual.

## `setup`

| To set up or change | Run |
| ------------------- | --- |
| everything (the first time) | `drsh setup` |
| only the model | `drsh setup model` |
| only the web search | `drsh setup search` |
| only page extraction | `drsh setup scraper` |

Each step opens on what you have now, so Enter keeps it. Nothing is saved
until you confirm the review screen at the end; Esc quits without saving.

The choices:

- **Model**: any provider's model, searchable; it asks for the key when the
  provider needs one, and checks it with one free request.
- **Web search**: public SearXNG instances (free, the default), a local
  SearXNG in Docker, your own SearXNG, Exa, Tavily, Brave, or none. With none, the
  model suggests URLs and drsh fetches them; with any of the
  others, a search that fails or finds nothing on the subject is followed
  the same way (`model suggesting URLs to fetch` in the activity log, see
  [When search fails](configuration.md#when-search-fails)).
- **Page extraction**: the built-in page reader (free), none (search snippets
  only), Firecrawl self-hosted, Firecrawl hosted, Exa or Tavily.

`setup search` also asks about page extraction when the new search needs it,
e.g. switching to Exa with nothing reading pages.

The review screen also warns when an environment variable (from your shell
or `.env`) will override a choice, and says where to remove it.

### Without a terminal

A check runs before saving; if it fails, nothing is saved (`--no-check`
skips it). If an environment variable (from your shell or `.env`) overrides
what you are saving, `setup search` and `setup scraper` warn before checking
and name the overriding variable and file. The summary after `setup search`
or `setup scraper` marks an OpenAI-compatible model that has no API key yet,
and names `drsh setup` as the next step in place of a run.

```bash
echo "$KEY" | drsh login --provider openrouter --model openrouter/free --key-stdin
drsh setup search --engine searxng                       # public instances
drsh setup search --engine searxng --url http://localhost:8888
echo "$EXA_KEY" | drsh setup search --engine exa --key-stdin
drsh setup scraper --scraper firecrawl --url http://localhost:3002
echo "$FC_KEY" | drsh setup scraper --scraper firecrawl --url https://api.firecrawl.dev --key-stdin
drsh setup scraper --scraper none
drsh setup scraper --scraper direct                      # back to the built-in page reader
```

To turn web search off:

```bash
drsh setup search --engine off
```

`setup scraper --scraper` needs web search on: with it off, the command stops
with an error and saves nothing.

| Flag | Meaning |
| ---- | ------- |
| `--engine` | `setup search`: `searxng`, `exa`, `tavily`, `brave` or `off` |
| `--scraper` | `setup scraper`: `direct` (the built-in page reader), `none`, `firecrawl`, `exa` or `tavily` |
| `--url` | the SearXNG address(es), or Firecrawl's |
| `--key-stdin` | read the service's key from stdin |
| `--no-check` | save without checking |

### Where it saves

All in the config directory: keys in `auth.json` (readable only by you), the
model in `model.json`, search settings in `config.yaml` (only those keys
change; the rest of the file is left as you wrote it). It never writes
`.env`. Details: [configuration](configuration.md#what-drsh-setup-writes).

## `init`

```bash
drsh init
```

Writes `config.yaml` and a `.env` into the config directory, and points at `drsh setup` and where to get a free API key. `setup` does
what `init` does and more; `init` stays for scripts that write the files. Existing
files are never clobbered. The agent prompts are built into the binary, so
no `agent.yaml` is written; create one only to override a prompt
([configuration](configuration.md#agent-prompts)).

`init --docker` also writes a `docker-compose.yml` and `searxng/settings.yml`
into the config directory: a SearXNG on `127.0.0.1:8888` with the JSON API
enabled and a generated secret. It writes `search_engine: "searxng"` and
`searxng_url: "http://localhost:8888"` into `config.yaml` (not `.env`) unless
`config.yaml` already configures search (a re-run says when it already
points at the local SearXNG), warns if an active `.env` or shell variable
overrides it, and prints the one command left, `docker compose -f <config dir>/docker-compose.yml up -d`;
Docker restarts the container from then on. This is the recommended search
setup; `drsh setup search` writes the same files and `config.yaml` keys when
"local SearXNG in Docker" is chosen. Its settings turn on Bing, Google, Yahoo and Qwant beside SearXNG's
default Brave, DuckDuckGo and Google CSE: engines rate-limit by IP address,
so a local SearXNG is still throttled after many searches, and more engines
keep one engine's limit from leaving a search unanswered. An existing
`searxng/settings.yml` is never overwritten; add its `engines:` block by
hand to get them. Full page text is already read by the built-in HTML and PDF
reader; optional Firecrawl (for JS-rendered pages and complex PDFs) is not
included — it runs from its own repository ([services.md](services.md)).

## `login`, `model`, `logout`

The model step of [`setup`](#setup) on its own, and the way to script it.

```bash
drsh login              # pick a model, paste its provider's key if it needs one
drsh login --new-key    # the same, replacing the stored key
drsh model              # the same picker; for switching models
drsh logout openrouter  # remove a stored key
drsh logout exa         # or a search service's
```

Both open in two steps. First the providers, each saying where its key
comes from: stored, from your environment (only for the endpoint the
environment names), or not needed (the Claude subscription); the ones with a
key come first. Then the chosen provider's models, each with its context
size and price per million tokens (not for the subscription, which your plan
pays for), and an "other model ID…" row last, for a model the catalog does
not list yet. Type to search either list: `deep` finds DeepSeek among the
providers, `v4.1` narrows its models. Esc goes back a step (from the models
to the providers, from the key to the models) and quits from the providers.

Pick a model with Enter. If its provider has no key, the key is asked for next,
shown as `*`. Then one free request — the same one `doctor` makes — checks the
pair before anything is saved; when it fails you can enter the key again,
pick another model, or save anyway. `login --new-key` asks for a key even
when one is stored. The current model is shown at the top and preselected.

"Custom endpoint" asks for a base URL (the stored one filled in), takes an
optional key, and lists the models its `/models` serves; a stored key counts
only for the URL it was entered with, so a new URL asks for its own.

`logout` with no argument removes the only stored key, or lists them when
there are several. Removing a search service's key (`exa`, `tavily`,
`brave`, `firecrawl`) leaves a run on its `*_API_KEY` from the environment or
`config.yaml`, if one is set.

Without a terminal, script it; the key comes from stdin, so it stays out of
shell history and the process list, and nothing is saved when the check fails:

```bash
echo "$KEY" | drsh login --provider openrouter --model openrouter/free --key-stdin
echo "" | drsh login --provider custom --base-url http://localhost:8000/v1 --model qwen --key-stdin
```

| Flag | Meaning |
| ---- | ------- |
| `--new-key` | ask for the key even when one is stored |
| `--provider` | provider ID (as in the picker; `custom` for your own endpoint) |
| `--model` | model ID |
| `--base-url` | endpoint for `--provider custom` |
| `--key-stdin` | read the key from stdin; without it the stored or environment key is used (switching models by script) |

Where the files go and how they rank against the environment:
[configuration.md](configuration.md#stored-keys-drsh-login).

## `settings`

```bash
drsh settings        # the run settings, their choices and flags, as JSON
```

Prints the settings a run takes, at the values a run started now would
take, for a program that offers them (see
[Driving it from another program](#driving-it-from-another-program)).
It spends nothing and needs no key.

## `doctor`

```bash
drsh doctor
drsh doctor --domains go.dev,pkg.go.dev   # also check a site list
drsh doctor --only search                 # the search check alone
```

One line per dependency a run has, each from one cheap request that spends
no model tokens: which `config.yaml` is read; whether the model endpoint
answers with your key (and, for OpenRouter, the key's usage and tier, plus
the free-model cap note and today's free-model requests used and left when a
free model is configured), or, with `provider: claude`,
whether runs go through your Claude Code subscription or the key, checked
by looking the model up;
and where the key came from (`auth.json`, the environment or `config.yaml`);
whether the search backend answers a real query, and which instance did;
whether the scraper can fetch a page; with `liteparse_path` set, whether
`lit` runs (`pdf`, see [PDFs: built-in fallback and LiteParse](configuration.md#pdfs-built-in-fallback-and-liteparse));
with `browser_path` set, whether the browser starts headless and which version
it reports (`browser`, see [Rendering script-built pages](services.md#rendering-script-built-pages-with-a-local-browser-optional)); and how many model requests a run at
each `--mode` tier spends. With `--domains`, one more line per site says
whether a run could search and read it (see "Researching only your own
sites"). It exits non-zero when any check fails. `--only search` prints
the search line alone, with no model or scraper request, and exits
non-zero when it fails; it does not combine with `--domains`.

Each line is marked `✓` (fine), `!` (works, at lower quality) or `✗`
(broken), and an `→` line under a `!` or `✗` gives the next step: the
command to run or the setting to change. Two setups warn rather than pass:
a search that answers with no results for a common query, and no scraper
behind an engine that sends no page text (SearXNG, Brave), which leaves
every claim on a search result checked against its snippet
instead of the page (URLs the model suggests after a failed search are
still read). When public SearXNG instances refuse the check, the `→` line names
both ways out, both chosen with `drsh setup search`: a local SearXNG in
Docker, or a hosted engine (Exa, Tavily or Brave). Public instances warn even when
they answer, since they often refuse a run's later searches; the `→` line
recommends the local SearXNG. A missing key points at `drsh setup`, no
scraper at `drsh setup scraper`. The `config` line names the `config.yaml` read, or where
`drsh init` would write one, and an `! config` line names a
`config/config.yaml` or `.env` in the working directory that holds
deep-research settings and is no longer read. A doctor with no failures ends
on `ready to run`.

On a terminal, a spinner on stderr names the active check (`checking model`,
`checking search`, `checking scraper`, `checking pdf`, `checking browser`, and `checking domains`
when `--domains` is given, or `checking search` under `--only search`). It
prints nothing when stderr is not a terminal, under `TERM=dumb` or `NO_COLOR`,
or on Windows.

## `update`

```bash
drsh update             # install the latest release over this binary
drsh update --check     # only say whether one exists
drsh update --no-color  # plain text, no ANSI colour
```

Finds the latest GitHub release and, when it is newer, replaces the running
binary with it — where it actually lives, if you run it through a symlink.
The archive is checked against the release's `deep-research_checksums.txt`
as the install scripts check it, and the new binary must run and report the
expected `--version` before it replaces the old one; any failure leaves the
installed binary untouched. It reads no config and needs no API key.
`--check` changes nothing.

Both print "What's new:" when a newer release is available for a released
build, a short summary of the releases between yours and the
latest, read from that release's `CHANGELOG.md`: the newest three releases,
each with up to five of its entries, marked `added`, `changed`, `fixed` or
`removed` and wrapped to the terminal's width (100 columns when the output is
not a terminal), then a link to the full changelog. An entry is never cut:
a release shows as many whole entries as fit in twelve lines, its first
always, and counts the others in `… N more`. When the changelog cannot be read the update goes ahead
without it.

On a terminal, a spinner on stderr names the step under way: checking the
latest release, reading the changelog, downloading, installing. It prints
nothing under `--no-color`, `NO_COLOR` or `TERM=dumb`, or when stderr is not
a terminal (and so never on Windows, where the terminal UI is unavailable). The result line (`updated vX -> vY`,
`update available: …`, `up to date (…)`, `latest release: …`) reads the same
with or without colour; colour is off when stdout is not a terminal, under
`--no-color`, `NO_COLOR` or `TERM=dumb`.

It needs write access to the binary's directory: a root install in
`/usr/local/bin` needs `sudo drsh update`. `drsh update` refuses a binary
built from source (`dev`, or a `git describe` version from `make build`):
replacing it with a release could install an older version than it is.
`drsh update --check` still runs on a source build and reports the latest
published release (without installing or printing a changelog diff).
On Windows the running `.exe` cannot be deleted, so the previous version is
left beside it as `drsh.exe.old-*`; the next update removes it.

### The "is available" line

A released drsh says when a newer release exists, in one line and without
asking anything:

```
↑ drsh v0.48.0 is available (you have v0.47.0): run drsh update
```

It shows at the bottom of a bare `drsh`'s start screen and as an `update`
row in `drsh serve`'s banner (not on the serve page itself). Nothing waits
for it. The line comes from the last check, kept in the user cache directory
(`deep-research/update-check.json` under `~/.cache` on Linux,
`~/Library/Caches` on macOS, `%LocalAppData%` on Windows). When that check is
a day old, drsh starts the next one in the background, with a five-second
limit, and the answer shows the next time the start screen opens or the next
launch. A check that fails (offline, rate-limited), or does not finish
before drsh quits, shows nothing, not even a release an earlier check found,
and is not tried again until the next day. The check is claimed in the cache,
under an OS file lock (`update-check.json.lock` beside it), before it is
sent, so several drsh launched at once make one request between them. A
cache past its day still names the release its last successful check found
while the next check runs. The request is the same anonymous one
`drsh update --check` makes, and it carries nothing about you or your
research. Nothing is ever installed without `drsh update`.

There is no line and no request under `-p` (even on a terminal), `--silent`,
`--jsonl`, a pipe, or serve with its stdout or stderr not on a terminal; nor for a
source build, which `drsh update` refuses anyway. `update_check: false` in
`config.yaml`, or `DEEP_RESEARCH_UPDATE_CHECK=false`, turns it off (see
[configuration](configuration.md)).

## Keys

The interactive UI is unix-only. On other platforms (Windows) raw terminal
mode is unavailable, so the brief is skipped, the keys below do nothing, and
the run degrades to headless output: one log line per event, then the report.
Everything else — search, the pipeline, the exports and `list` — is unchanged.

In the brief, the row under the question is the plan's settings and what
they come to: `depth`, `follow-ups`, `max sources` and `per sub-agent`. The
sub-topics' heading names how the planner read the question
(`planned sub-topics · narrow question`) when it chose their number.

| Key | Action |
| --- | ------ |
| `Enter` | launch the research |
| `p` | refine: say in words what to change, and the plan is made again for it ([Refining the plan](#refining-the-plan)) |
| `e` | add a sub-topic (type it, `Enter` confirms) |
| `r` | rename a sub-topic (pick its number, then edit); it is then searched by its new name, not the planner's query |
| `x` | delete a sub-topic (pick its number; one must stay) |
| `d` | cycle depth: quick → standard → deep |
| `f` | turn the follow-up round on or off (the brief's `follow-ups` field says which) |
| `t` | cycle the report's format: standard → brief → detailed → table (the words and tables chosen with the question stay) |
| `c` | answer the clarifying questions again and plan for the new answers (only when questions were asked); sub-topics edited here are replaced, the depth, budget, follow-up and format choices stay, and Esc keeps the plan |
| `q` / `Esc` / `Ctrl-C` | cancel |

Keys pressed while the plan is still being made are discarded — a plan
cannot be confirmed before it is on screen — and the brief says how many were
ignored.

During a run:

| Key | Action |
| --- | ------ |
| `a` | show or hide the activity tail (hidden at the start) |
| `1`–`9` / click | open or shut that topic's group in the activity tail |
| click a phase | show what that phase did; again (or `Esc`) goes back |
| `↑` `↓` / `PgUp` `PgDn` / wheel | scroll an open phase's view |
| `Esc` / `Ctrl-C` | cancel the run (`Esc` first closes an open phase's view) |

## Output and exports

Reports are rendered as styled Markdown in the terminal — headings, tables,
quotes, links, syntax-highlighted code blocks — using
[Glamour](https://github.com/charmbracelet/glamour), the renderer behind Glow;
no separate Glow installation is needed. Rendering also applies to `--silent`
and wraps to the terminal width. Pipes, redirected output, saved reports and
JSONL stay unstyled. The default style is `dark`, drawing prose in the
terminal's own foreground colour so a theme that repaints the 256-colour
greys cannot dim it; set `GLAMOUR_STYLE=light` for a light terminal, or
point `GLAMOUR_STYLE` at a Glamour JSON stylesheet.

Each run writes its `.md`, `.pdf` and `.json` artifacts into a folder of its
own in `--reports`, named after them: `reports/<name>/<name>.json`. The
rest of the run's files go there too: its charts, its trace
(`<name>.trace.json`), its conversation (`<name>.chat.jsonl`), its edits
(`<name>.edits`) and their exports (`<name>.r<N>.md` and `.pdf`), so a run
is moved, shared, backed up or deleted as one folder. Every file keeps the
run's name, so one copied out of the folder still says what it is of. Runs
saved before this layout stay where they are, straight in `--reports`, and
every command, the serve page and the knowledge base read both. An
interrupted run's checkpoint (`<name>.<id>.partial.json`) stays straight in
`--reports`, and replays are saved flat in `reports/replay`.
Markdown and PDF exports include one executive summary. The PDF is typeset
from the Markdown: headings, bulleted and numbered lists, tables with their
header repeated on each page, code blocks and page numbers. Links are
clickable, and each link's URL is printed once, at its last link, so a
source the report cites shows its URL in the citation list rather than in
every paragraph that cites it.

The PDF draws text in the standard Helvetica and Courier fonts (WinAnsi:
Latin-1 and typographic punctuation) and the Symbol font (Greek letters and
mathematical signs such as →, ≤, ≠, ∞, √, ∑), which every viewer has, so a
report in those characters embeds no font. A character they lack is drawn
from a font embedded in the PDF, only the glyphs used:

- the fonts bundled with drsh, Liberation Sans (regular and bold) and
  Liberation Mono: Extended Latin (č, ř, ł, ğ, ş, ő), Greek with its accents,
  Cyrillic, Hebrew letters, box drawing (code-block diagrams line up), and
  more;
- then the font files `pdf_font` names, in order, every face of a `.ttc`
  collection in the collection's order (see
  [configuration](configuration.md));
- then the system's fonts (the usual font folders of Linux, the BSDs, macOS
  and Windows, your own included), for CJK, Arabic, Devanagari and the like.
  They are looked through only when a report has a character the earlier
  fonts lack.

Chinese, Japanese and Korean share most of their characters but draw many
of them differently, and a CJK font often holds a face for each region
(Noto Sans CJK's `.ttc` has Japanese, Korean, Simplified Chinese,
Traditional Chinese and Hong Kong faces, the Japanese first). The PDF draws
a report's CJK text from the face of the report's region, read from its
text: kana makes it Japanese and Hangul Korean (whichever there is more
of), Han characters alone Chinese, Traditional when more of its characters
are only written that way, Simplified otherwise. Hong Kong text cannot be
told from Taiwan's and gets the Traditional face. The face's region is read
from its name. The region's face is looked for among the fonts that have
the character first, `pdf_font` before the system's: a `pdf_font` face of
another region still comes before a system font of the report's.

Fonts with TrueType or CFF outlines are embedded (`.ttf`, `.otf` and
`.ttc`), so Noto Sans CJK, the usual CJK font on Linux, works as it is
installed. Only the glyphs a report draws go into the PDF, about 0.2 KB
each from Noto Sans CJK: a report with a thousand different characters
adds some 200 KB, not the font's 16 MB.
Variable fonts with CFF2 outlines are skipped. Italic text in an embedded
font is slanted, and bold text in a font with no bold drawn thicker. Text
copied from the PDF, or searched in it, is the report's text.

Hebrew and Arabic are set right to left, by the Unicode Bidirectional
Algorithm: a line reads from the right, numbers and Latin words inside it
stay left to right, and brackets are mirrored. A paragraph or list item is
right to left when its first letter is, and is then set flush right, its
bullet or number on the right; headings, table cells and code keep their
left edge, with each line reordered. Arabic letters are joined (lam-alef
too) from the font's own joined forms (its OpenType GSUB table), or from
the Arabic Presentation Forms an older font has instead. Vowel marks and
Hebrew points sit on their own letter where the font's mark positioning
(its OpenType GPOS table) puts them. With a font that has no mark
positioning for the script, they are centred over the letter.

Text copied from a right-to-left line reads in its written order, Latin
words and numbers in their place. Viewers differ in the details: MuPDF
(and viewers built on it) copies the text as written. When a vowel mark is
on the last letter before a Latin word, a number or the line's end, the
copied text also has an invisible right-to-left mark (U+200F) after it,
which keeps the vowel on its letter. pdf.js (Firefox and others) keeps
the spaces where the direction changes, but a space that follows
right-to-left letters comes with an invisible zero-width space (U+200B)
before it; MuPDF's copy has no such character. pdf.js also moves a
word-final vowel to the start of the line or onto a line of its own, and
puts a space before a vowel mark at the end of a word. No PDF drawing
fixes that in pdf.js without putting a visible character into MuPDF's
copied text.

Devanagari, Bengali, Gurmukhi, Gujarati, Odia, Tamil, Telugu, Kannada,
Malayalam and Sinhala are typeset as the font says (its OpenType GSUB and
GPOS tables): conjuncts are formed (क्ष, त्र), a vowel sign that goes before
its consonant is drawn there (कि), and marks sit on their letter. The bundled
fonts have none of these scripts, so one of the system's or a `pdf_font` must.
A conjunct the font has no shape for is drawn with its virama. Copied or
searched text is the report's, syllable by syllable: a selection takes a
whole syllable, not a letter of it. MuPDF and pdf.js both copy it as written.

Khmer, Myanmar, Tibetan and other scripts that combine letters into one
shape are not typeset: they are drawn one glyph per character, left to
right, legible letter by letter. The `.md` and `.json` keep them whole.

When no font has a character it is drawn as `?`, and the CLI warns on
stderr, chart titles and labels included; use `.md` or `.json` for the full
text, or name a font that has it in `pdf_font`.

Artifact filenames use a readable question stem plus a 128-bit hash. The
stem keeps the question's letters and digits from every script, with one
`-` for each run of anything else: accented Latin is written without its
accents (`Cafés in München` → `Cafes-in-Munchen-<hash>`), and other scripts
keep their letters in UTF-8 (`Что такое квантовая точка` →
`Что-такое-квантовая-точка-<hash>`), where they used to be dropped. Runs
saved under earlier names keep them; reports created with the earlier short
hash keep their old filenames. The same question asked again into the same
directory never writes over the earlier run: that run keeps its files and
name (so links to it, its downloads, its chat log, edits and trace still
point at it), and the new one is saved as `<name>-2`, `<name>-3` and so on.
A name whose `.json` is gone but whose report, chat log, edits or trace are
left is still taken, and so is one with a folder of that name. A resumed run is saved the same way, so a report of
the question already saved keeps its name. Replays, under `reports/replay`,
and reshaped reports are numbered alike.

When the answer needs figures the sources do not state outright (a total,
a change, a share, a growth rate), the program computes them rather than
the model, and closes the report with a **Key figures** section: each
figure by name with its value, and the charts. A figure is shown only when
every value it uses passed the fact-check and is written in a passage it
was supported on. How each was computed (its formula over claim IDs, `m1 =
c2 + c3 + c4 + c5`, and each input's value and page) and which figures
could not be computed, with why, are in the `.json` and the serve page's
Audit, not the report. A figure resting on the side of a disagreement the
approved answer was decided against (the sources publish another total
than the one computed, and the answer takes theirs) is left out of Key
figures too, as from the charts: the `.json` keeps it, with why in its
`omitted` field, and the Audit marks it "Not in Key figures". A figure that only restates one of its own inputs
(the quarters summed after the last quarter was derived from the year's
total) is refused, since it checks nothing. A claim that states a computed figure is supported
when it matches the result at its own precision, and contradicted when it
does not. The operations are `sum`, `difference`, `product`, `ratio`,
`share`, `percent_change`, `mean`, `min`, `max` and `cagr`; they are exact
(`cagr`'s root is a float), and they never convert units. Charts are drawn whenever the figures make a
series, asked for or not, from the checked claims measuring the same thing
(the same criterion and unit):

- one subject over three or more years is a line, with one figure for each
  year: the first that passed the check when the sources give several;
- two or more subjects in one year are a bar chart, a bar for each;
- two or more subjects over the same two years are one bar chart, a bar for
  each subject and year ("Acme 2023", "Acme 2024", "Beta 2023");
- two years of a single subject are not charted unless the analysis asks for
  it: they are clear in a sentence.

The years counted are those with a figure that passed the check.

Every point has a label of its own. A figure the sources disagree on names
the site it was confirmed on ("Acme, example.org"), and both sides are shown in
a bar chart when their sites differ; a side the approved answer was decided
against is left out. Bars whose labels do not fit whole under them, on two
lines at most, are drawn as horizontal bars, a row each, in a taller chart.
In a PDF, a chart higher than a page goes on over the next.

A claim with no value given takes the one number its text states, when it states
exactly one besides years and its scope's numbers, under the same checks. A chart is drawn
from the same figures as `chart-<digest>.svg` beside the report, in the
run's folder, named by its content so a rerun never changes a chart an
earlier report links to,
and followed by its points as a table. A point that is not a supported
figure is left out, and a line under the chart names it ("Not shown, for
want of a confirmed figure: Q1"; the Audit says why); a chart needs two
points that stand. One the analysis asked for that has fewer, since the
approved answer was decided against a figure in it, is not drawn, but its
title and that line are in the report. The terminal shows the table, the
PDF draws the chart, and `serve` shows the image.

`--output FILE` writes the same document as the `.md` artifact: the run's
title with the question under it (the question alone for a run with no
title), the confidence and model lines, the report body (the answer, with
what the sources did not confirm under "Not confirmed by the sources" and,
when no statement of the answer passed the fact-check, up to six claims that
did under "What the sources do support", the
explanation and the key figures) and the sources it cites, one line each:
the title linked to the page, its site, and `snippet only` or `never
fetched` when it was not read in full. The PDF sets that list smaller and
prints no URLs. A source with no URL is listed by title and marked `no
URL`. Just before the sources, one line counts the claims by what the
fact-check concluded, in the Audit's words (`Fact-check: 18 supported · 2
partly supported · 1 contradicted by sources · 3 not enough evidence`;
statuses no claim has are left out), with a bullet naming each contradicted
claim. An instant run has no such line. The completion card, a run reopened
with `/resume` and the serve page's run header show the same counts. The rest
of the run's working stays out of the report: each verdict and its reason,
the searches the analysis suggests and the sources retrieved but not cited
are in the `.json` and the serve page's Audit. The `.json` sidecar carries
the same `title` (absent for
a run with none), `model`, `provider` (the endpoint's host; absent for
a loopback endpoint, which names no provider), `harness` (the program drsh
ran inside, `Pi` under the Pi extension, whose provider is then the model's
first segment; absent otherwise),
`served_by`, the whole `analysis` (its reading of the question, claims with
sources, recommendations, resolved conflicts, gaps and follow-ups), `topics`
and every `fact_check` verdict, plus `error` for an incomplete run, and each
`citation` event in its timeline names its source. `pages` maps each fetched
source's URL to its stored text, the text the fact-check located quotes in.
`stages` (absent from older runs) is what each stage of the run
took and cost, in the order it ran them: `name` (`Plan`, `Revisits`,
`Research`, `Follow-ups`, `Analyze`, `Fact-Check`, `Revise`, `Summarize` or
`Answer`), `wall_ms`, its `model_calls`, `attempts` and `retries`, the
`rate_limited` answers (429) among them, `queued_ms` (time calls waited for
the model limit, summed over calls) and `call_ms` (time in attempts),
`input_tokens` and `output_tokens` (every token billed, failed attempts
included), `reasoning_tokens` and `cached_tokens` when the provider reports
them, `cost_usd` (its estimated cost, each attempt priced by what served it;
absent when none was priced), `wasted_tokens` (those of attempts that failed, and of answers billed
and thrown away: cut off, declined, an empty stream asked again without
streaming, a fact-check call with nothing usable
in it, no verdict at all or none for what it was asked about, an analysis
replaced or dropped as malformed, a follow-up reply with no query in it
(prose, or JSON without a list or whose entries hold no query; an empty
list is an answer), or a repair pass with no usable
revision), `searches` (queries that sent a request to the engine; one
whose every instance was resting sent none and is not counted),
`search_rate_limited` and `search_queued_ms` (time searches
waited for the search limit, a wait cut off by a deadline included), and
`limit_min` and
`limit_max`, the lowest and highest model limit the stage's attempts saw,
sampled three times an attempt: when it was admitted, and just before and
just after its outcome was applied. The after sample is what a 429 cut the
limit to, so `limit_min` can be a limit no call of the stage started under
(a fact-check that took 8 → 6 → 2 shows 2). The Plan stage leaves out the time a clarifying question waited for
its answer. A run started from a plan made elsewhere (`--plan`, the serve
page's or the Pi extension's review) adds the plan's `cost` to its Plan
stage: the clarifying, planning and refining calls of the steps before it,
each step's time its own, so the time the reader spent answering and
reviewing between them is not counted. A plan with no `cost` and no
planning in this run (one written by hand) records no Plan stage. The
checkpoint keeps the plan's `cost` (`plan_cost`), so a `--resume`d run
counts that planning once in its Plan stage; a checkpoint written before
it resumes with no Plan stage.
`tokens` stays the run's total. A `--trace` file carries the
same `stages`, and each of its `phases` names its `stage`.
`passages` lists every quote the fact-check gave, with `verdict` (its index
in `fact_check.verdicts`), `page` (its key in `pages`, empty when the run
fetched no page the quote names) and `located`, whether the check found it
in that text, not cut inside one of its words or numbers. `located` proves
only that the words are the page's; the claim's `status` is what the check
concluded.
`source_clusters` counts the distinct sites or owners behind each claim
(`claims`) and each approved recommendation or conclusion (`units`: `r1`,
`k1`, numbered by their place in `analysis`). Each entry has `id`, `count`
and `clusters`, the names counted: a registrable domain (`example.com`), or
the owner on a shared host (`github.com/ana`). Every source a claim cites
counts, read in full or not; a computed claim, or a computation a statement
names itself, counts its inputs' sources. A claim citing no fetched page has
a `count` of 0.
No verdict or confidence depends on it. It is absent from a run with no
claims and from older runs.

Token counts come from the usage the provider reports.

### Report evidence and reading order

Reports lead with concise checked answers; model provenance follows the references. Unconfirmed conclusion text
stays in the audit rather than being printed as long candidate paragraphs;
limits explain only the uncertainty that changes the answer. Long citation
titles are shortened in the document; metadata keeps their complete text.
Chart titles wrap within their frame in SVG and PDF, and the PDF keeps a
figure section heading with its first chart. Named options
that could not be established remain visible. The explanation favors
mechanisms, comparable outcomes and practical conditions, with short source
labels and quotations only where their wording matters. Detailed format
adds explanatory substance rather than a paragraph for every claim.

For fuller evidence without another service, choose `direct` in
`drsh setup scraper` (in a script, with web search on,
`drsh setup scraper --scraper direct`), or run with
`DEEP_RESEARCH_SCRAPER=direct`. It reads HTML, plain text and text-based
PDFs; pages requiring JavaScript and scanned or complex PDFs can still be
snippet-only. For higher-fidelity PDF Markdown install LiteParse and set
`liteparse_path`
([services.md](services.md#reading-pdfs-with-liteparse-optional)).
A report based entirely on snippets says so beside its confidence.
The saved `.json` and `.trace.json` retain the evidence and checking details.
