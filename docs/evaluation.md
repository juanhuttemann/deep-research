# Investigating research quality

Use the existing Go checker evaluation to test model judgments on fixed,
reviewed evidence. It is a maintainer command, separate from normal research
and `make verify`. Live evaluations spend provider requests; they do not
search the web.

## Reproduce the excerpt regression without a model

```sh
go test ./internal/tools -run '^TestExcerpt(SelectsPublicRegistryRowsForClaims|SharesBudgetBetweenLongTableAndProse|RegistryRowsWithReferences)$' -v
```

This uses the frozen public IANA HTTP status-code registry. It checks that
requested rows and the column header survive beside other relevant passages
within the excerpt limit; it
requires no provider key, model requests or network. Scope and budget
counterexamples run with `go test ./internal/tools`. Offline evaluation helper
tests run with `make eval-test` and are included in `make verify`.

## Run and inspect

```sh
# Focus on one committed case first; repeat model judgments to expose variance.
EVAL_CASE=units EVAL_REPEAT=3 EVAL_OUTPUT=/absolute/path/before.json make eval-replay
# After a change, use the same cases, labels and model settings.
EVAL_CASE=units EVAL_REPEAT=3 EVAL_OUTPUT=/absolute/path/after.json EVAL_BASELINE=/absolute/path/before.json make eval-replay
# Check all current expectations; fail on mistakes or provider errors.
EVAL_STRICT=1 make eval-replay
```

Choose separate output paths. JSON contains frozen cases and expected labels;
exact user prompts (`runs[].trace.prompts`), with system instructions hashed;
per-call parsed checker responses captured before merge/validation
(`runs[].trace.calls[].response`); governed outcomes (`governed_analysis`);
per-ID results; model, reasoning effort and prompt hash; HEAD and whether the
working tree was dirty; a source SHA-256 including untracked source inputs;
provider-reported tokens and elapsed time. New output files use private
permissions. Do not commit generated reports or secrets.
A fingerprint identifies source inputs but is not an archive: record the
reviewed diff with results.

`not_supported` means the final claim must not be accepted as supported; it
does not require a particular rejection category. Provider errors remain
errors. `EVAL_STRICT=1` also fails on incorrect raw inference judgments even
when a failed premise prevented the conclusion from being approved.

A case can also expect a **revision** of a blocked statement (`revised` in its
`expect`, with the case's `question`). The repair pass then runs on it as in a
real run, for two more requests, and the result is scored as `<ID> revision`:
approved, writing each figure in `keeps`, citing a claim from each group in
`cites`, and using a word that starts with an entry from each group in `says`.
A failed request in the repair pass is an error, not a wrong revision.
These are checks on words, not on meaning: read the revision in
`governed_analysis` too.

Comparisons aggregate correct judgments as k/n for each case/ID; individual
repetition numbers do not pair independent model samples. Fewer than three
samples are insufficient. A 0/n to n/n change (n ≥ 3 in both variants) is
reported as consistent **on that case**, not statistical significance. Mixed
outcomes are unstable. Unchanged passes and failures are explicit. Changed
models, prompts or effort are noted; do not attribute their effects to code.
Different evidence or labels require both variants to be rerun. Tokens are
not dollar estimates, and timings vary with provider load and reasoning.

## Find the responsible layer

1. Read the expected label and source context. If relevant evidence was never
   retrieved, investigate search and extraction; a checker fixture cannot
   measure coverage of the open web.
2. Compare the full source with the **recorded prompt**. If the needed passage
   is missing from the input, reproduce that omission with a deterministic
   excerpt test. No paid model calls are needed to measure passage retention.
3. If the passage reached the model, inspect its verdict and supporting quote.
   An incorrect semantic judgment points to instructions/model behavior;
   a malformed quote or a difference between raw and final outcomes points
   to validation or governance. Inspect dependencies before changing code.
4. If checking is sound but final prose misstates the evidence, investigate
   summarization. This harness does not evaluate final-report quality.

## Make and verify a correction

Use a public, reproducible source for new failures and record its URL, frozen
text and label rationale. Put checker cases in `internal/ui/testdata/checker`;
use supported and unsupported controls. A model-generated label is a lead,
not an expected answer. Never change a label to make a test pass; justify a
correction from the source and rerun both variants.

First reproduce the defect against the current code. For deterministic code
errors, add a failing regression and counterexamples before editing production
code. Keep the correction in the responsible layer. Verify the failing case
and the existing regressions, then run `make verify`. For model-judgment
changes, compare repeated runs and inspect every regression and unresolved
failure. Report actual counts, model/settings, errors, token/time observations
and limitations. A small development corpus is not general accuracy.

Known-case regression tests do not discover unknown failures. Review new
completed runs and final reports separately, confirm suspected problems
against their sources, and turn confirmed public examples into committed
cases. Keep private material and personal run details out of project docs,
fixtures and agent instructions.

## Verify the finished report

Checker accuracy is an intermediate measure. Before claiming a research-quality
improvement, compare final reports produced by the full analysis, fact-check
and summarization flow. Use the existing trace/replay commands, not a second
pipeline implementation.

Choose a public question and write its answer criteria from authoritative
sources **before** reading generated answers. Include required facts, source
support, material errors and unsupported advice; distinguish an unanswered
requirement from a false statement. Add a held-out question and an ordinary
prose control. Fix the rule for what would count as an improvement in advance.

Set `QUESTION`, `CAPTURE_DIR`, `TRACE`, `BASELINE_BIN`, `CANDIDATE_BIN`,
`BEFORE_DIR` and `AFTER_DIR` to your own public task, binaries and output paths:

```sh
drsh -p "$QUESTION" --trace --no-follow-ups --silent --reports "$CAPTURE_DIR"
"$BASELINE_BIN" --replay "$TRACE" --trace --silent --reports "$BEFORE_DIR"
"$CANDIDATE_BIN" --replay "$TRACE" --trace --silent --reports "$AFTER_DIR"
```

`TRACE` is the recorded `.trace.json` from the capture. Verify that it includes
the intended source material; record exclusions by an advance evidence rule,
not by which report scores better. Build parity matters: hold all other code,
model settings and report settings fixed. Replays must use the same trace and
must not fetch new evidence. Both variants incur live model usage.

Repeat into separate directories, alternating variants. Inspect the earliest
phase the change affects, using deterministic tests on identical inputs to
confirm the mechanism. If model inputs are identical throughout, differences
in reports are not evidence of a code improvement. Review final Markdown blind
to the variant where practical, checking citations against the actual fetched
pages, not just model memory. Report required-fact coverage, hedging, errors,
citation support, per-run results, tokens and time. Three repetitions on one
question are still a targeted regression experiment, not general accuracy.

## Measure linked-page follow-ups

The follow-up round may read a link from a page the run has
(`internal/ui/links.go`). To see what it was offered and chose, record a run
with `--trace`: the `follow-ups` phase's prompt ends with the offered links,
its output names the reads, each read is a `searches` entry marked
`direct_read`, and `follow_up_round` lists the follow-ups the round ran:
the answer's, after the round cut, renamed or dropped those written in
another script than the question's.

Results of three quick runs on public questions (restic's repository
encryption, PostgreSQL autovacuum thresholds, Go and C++ atomic ordering),
on one local 35B model with the built-in reader. Three runs show the
mechanism working; they do not measure whether reports got better.

- Choice: the first two runs each read two official documentation pages and
  searched once; the third searched three times, its links holding little on
  the open points. No follow-up went to site boilerplate.
- Cap: the chosen links ranked 3rd, 8th and 3rd, 9th of the 15 offered. The
  list added 4,100–5,100 characters to a 42,000–56,000-character prompt.
- Noise: wiki edit and old-revision links and an http/https duplicate took
  places in two lists; both are now dropped. A code forge's file controls
  ("History", "Raw") and photo credits still appear.
- Links per page: 0 to 100 (the per-page limit) after navigation is pruned.
- 40 KB page cap: a PostgreSQL chapter and restic's design reference were
  cut at the cap and still held the threshold formulas and the key
  derivation.
- Code forge files: a rendered document (`.rst`) reads in full; a source
  file's `blob` page reads as a few hundred bytes of page shell, since the
  code is filled in by script.

## Measure a change of concurrency

How much work a run does comes from its plan; concurrency changes how long
each stage takes, how long its calls wait, and how many attempts fail and are
paid for again. A run's `.json` and `--trace` file record that per stage
(`stages`, see `agent.StageStats`): `wall_ms`, `model_calls`, `attempts`,
`retries`, `rate_limited` (429s), `queued_ms` (time calls waited for the
model limit), `call_ms`, `input_tokens`, `output_tokens`, `reasoning_tokens`
and `cached_tokens` when the provider reports them, `wasted_tokens` (those of
failed attempts, and of answers the run could use nothing of), `searches`, `search_rate_limited`, `search_queued_ms`, and
the model limit's range (`limit_min`, `limit_max`: the limit at each
attempt's admission and just before and after its outcome, so the lowest
can be one a 429 cut it to that no call started under). A 429 usually costs time,
not tokens; tokens are wasted by attempts that die partway, which are billed
all the same.

### Hermetic benchmark

```sh
make perf
```

`internal/perf`'s `TestRateLimitBenchmark` runs the captured run's pipeline
with the analysis, the fact-check's parts and the report sent through the
real assistant to a fake provider: a fixed overhead plus a cost per output
token for each call, and a 429 (with `Retry-After`) to any call arriving
while k are in flight. The plan and the research stay the captured ones; the
search limit is covered by its own tests. Three cases (no cap, cap 4 below
the fact-check's 7 parts under a model ceiling of 8, cap 2 below the
default concurrency), each run as
runs go now, a second time from the limit the first one saved, and as they
went before the model limit (no limit started: a 429 is one of the call's
retries, which waits out `Retry-After` and rejoins the burst). It asserts
counts only, never times: with no cap no 429s and a steady limit; with a cap
a decrease that never takes the limit below what the provider takes, no
fact-check part lost, no more 429s than without the limit and at most one
(a probe one step up) after the first run's opening wave, no more wasted
tokens than the same run with no cap, and a next run that starts at the
limit the first one saved and takes one 429 at most. On a first run the
fake provider holds each request of the opening wave, taken or refused,
until all 7 of its fact-check requests have arrived, so no request sent
after a 429 can arrive among them and none ends before the last is
counted: the first 7 fact-check arrivals are the wave, the cap of them
are taken and the rest refused (asserted, with the limit and without), a
429 to any later request (or another agent's) is late, and a wave that
never fills fails the run. Both counts come from the provider's records
once its server has drained. Its peak in flight then includes the held
requests. The uncapped run that waste is compared with must itself answer
all 7 parts with no 429 and no retry in any stage. A failed fact-check
part is read from the run's own `--jsonl` events (the phase's error, or a
part's failed call, which is all a failed contradiction sweep leaves), not
inferred from its attempts: an answer cut off at the output limit is
billed, not a 429 and not retried, and fails its part all the same. A
complete answer the run cannot use fails nothing: its tokens are counted
as waste. The per-stage table is logged (`-v`). No model, no network;
about a minute.

A first run with a fresh limit cannot avoid its opening wave: the
fact-check's 7 parts go out at once under the ceiling of 8, before any 429
says what the provider takes, and all but the cap are refused (5 at cap 2;
the baseline takes 9, 4 of them after its opening wave). That is why the
benchmark holds a first run to its opening wave and one probe rather than
to half the baseline's 429s; the live A/B, whose calls do not all arrive at
once, is where that threshold is measured. Waste is compared with the
uncapped run, not the baseline: under a cap the baseline gives fact-check
parts up, and an answer never given is never thrown away.

### Live A/B

Spends model requests: confirm the questions, the model and the number of
runs first. Use public questions chosen for the test, at least one each of
quick, standard and deep, never anyone's own research.

1. Build the baseline (the commit before the change) and the candidate.
2. Give each run its own `XDG_CACHE_HOME` (macOS: `HOME`, see
   [Rate limits](configuration.md#rate-limits)) and `DEEP_RESEARCH_DATA_FILE`,
   so saved limits and history do not leak between arms. An arm that
   measures saved limits keeps one cache across its runs instead.
3. Run the arms interleaved, rotating their order, N ≥ 3 each, under two
   conditions:
   - **normal provider**: default settings;
   - **rate-limited**: through `scripts/ratelimit-proxy`, which answers 429
     to any call above `-k` in flight and forwards the rest, streamed:

     ```sh
     go run ./scripts/ratelimit-proxy -upstream https://openrouter.ai/api/v1 -k 2
     OPENAI_BASE_URL=http://127.0.0.1:8429/v1 drsh --jsonl --clarify=off --mode=standard -p "$QUESTION"
     ```

     Behind a harness (the Pi bridge), point the harness's model at the
     proxy instead; the bridge passes a 429 on, but not its `Retry-After`.
4. Collect per run: total time, per-stage time (from the `--jsonl` phase
   events, which the baseline also sends, and from `stages`), tokens, 429s
   (counted at the proxy or the harness: the baseline records none), retries
   and whether it finished.

Thresholds a change of concurrency is held to:

- normal provider: median total time within +5% of the baseline, the
  Fact-Check stage's within +10%, input + output tokens within ±5%, wasted
  tokens not higher;
- rate-limited: no failed run where the baseline failed one (or fewer),
  429s per run at least 50% fewer, wasted tokens lower, median total time
  no more than 10% worse;
- saved limits: in a series of rate-limited runs, the second onward takes
  fewer 429s than the first.

A threshold missed is reported with its numbers, not loosened.

Two things to know before reading the time thresholds:

- **Run-to-run spread dwarfs them.** The baseline, on the normal provider
  where no 429 came, took 51 s, 67 s and 142 s for the same standard
  question, with the same build and settings: the model writes a longer or
  shorter plan and analysis, plans a follow-up round or not, finds more or
  fewer claims, and the provider answers the same call in 10 s or 40 s. A
  normal-provider arm, where no 429 came, moved between two batches of
  nine: from 68 s to 80 s (B) and from 74 s to 81 s (X). They are two
  builds, the change as first handed to review and 6ff4e0d; their 429
  changes did not act in these runs, but 6ff4e0d also changed which billed
  failures count as wasted and how an instant plan is normalized. A median
  of nine runs cannot show a 5–10% difference;
  that takes many times more runs per arm. What the limits change is
  steadier and is what to compare first: 429s per run, queued time in the
  Fact-Check stage, retries, and claims checked.
- **A baseline that does less is faster.** Under a rate limit the baseline
  gives up a fact-check part once its retries are spent, so it ends sooner
  having checked fewer claims. Report claims checked beside time.

A baseline from before `stages` records none. Measure it from outside: log
every request the harness or proxy sends (start, end, outcome, the
provider's usage) and assign each to the phase it started in, by the
`--jsonl` phase events. Queued time cannot be seen that way, retries are
the 429s, and a billed answer the run threw away cannot be told from a
used one, so its wasted tokens read 0 whatever was discarded.

### Results: adaptive concurrency

deepseek/deepseek-v4.1-flash-1017 through the Pi bridge, SearXNG and
Firecrawl, three public questions (quick, standard, deep) three times each:
nine runs per arm and condition. Rate-limited is the proxy at `-k 2`. A is
the baseline (485cfde), measured from outside as above. B (a fresh cache)
and X (a cache seeded from a rate-limited B run's saved limits, kept across
its runs) are, under the rate limit, 1e94681 with its review's next fixes
(Go diff `8563946b30fc` on it), and under the normal provider 6ff4e0d.
Neither is the revision proposed for release, which changed since:

- What a burst's later 429s lower the limit to. The measured build counted
  the burst's calls not refused, running or done, and every other call not
  refused that was in flight when one of the burst's calls was sent, even
  one answered before the burst began. The release revision counts, for each refused call, the most
  calls not refused in flight at one moment of its life. No limit in the
  measured runs fell below the proxy's 2, but this does not show the
  release revision would have cut them the same.
- When a lowered limit is saved and told: saved at once, told only once
  saved. This changes when the file is written and its event shown, not
  the limit.
- A search 429's slot, once its 429 is applied, ends without resetting the
  run of successes again. With the same answers the release revision can
  recover the search limit where the measured build did not (a test shows
  7 where it stayed at 6); what that did in these runs is not known.
- Which fact-check answers count as wasted, and how each search request's
  answer counts toward the search limit, which act without a 429 too.

The user accepted these runs as the evidence for the release revision
without a rerun. In the 27 normal runs, no model call was answered 429:
B's and X's `stages` record 0 in every stage, and so do A's model requests
as the bridge recorded them. Search 429s were recorded for B and X only,
0 in every stage of every run; A's searches do not go through the bridge
and were not counted. So no 429 cut a limit in these runs, and the 429
handling revised since did not act in them; the changes that act without
a 429 did. A limit did act all the same: X started from the lower model
limit its seeded cache had saved, and its Fact-Check stage queued for it
0.7, 3.1 and 4.5 s in three runs (0 s in the other six). Medians over
nine runs, ranges in brackets (the 429 column too):

| condition | arm | total s | model 429s per run | tokens k | claims checked / made | failed runs |
|---|---|---|---|---|---|---|
| rate-limited | A | 72 (55–96) | 9 (5–15) | 79 (70–91) | 62 / 176 | 0 |
| rate-limited | B | 75 (48–153) | 4 (1–6) | 102 (84–136) | 174 / 175 | 0 |
| rate-limited | X | 77 (61–184) | 1 (1–4) | 112 (103–125) | 186 / 186 | 0 |
| normal | A | 67 (49–142) | 0 (0–0) | 101 (61–124) | 179 / 179 | 0 |
| normal | B | 80 (43–108) | 0 (0–0) | 107 (61–121) | 166 / 173 | 0 |
| normal | X | 81 (55–119) | 0 (0–0) | 100 (92–123) | 150 / 150 | 0 |

Rate-limited, the Fact-Check stage: B took 4 429s (1–6), waited 9 s (2–41)
for the limit and ran 12 s (8–21); X took 1 (1–4), waited 19 s (10–43) and
ran 13 s (10–25); A ran it in 10 s (4–17), giving parts up. No run's model
limit went below 2, the proxy's capacity.

Against the thresholds:

- **Met under the rate limit: 429s and total time.** Model 429s per run 56%
  fewer on a first run (B 4 vs 9) and 89% fewer from a saved limit (X 1 vs
  9). Median total time 4% longer (B 75 s) and 7% longer (X 77 s) than the
  baseline's 72 s, inside the 10% allowed. B and X spent more tokens than
  A (102k and 112k against 79k) and checked more claims (174 of 175 and
  186 of 186 against 62 of 176); the comparison did not isolate how much
  of the difference the claims account for. The token band is the normal
  provider's.
- **No observed reduction: failed runs.** No run failed in any arm, the
  baseline included, so there was none to reduce.
- **Not measurable under the rate limit: lower wasted tokens.** The target
  is less waste than the baseline, and every arm recorded 0. A's 0 is
  measured from outside and cannot include answers it discarded (see
  below), so it cannot show that B and X waste less.
- **Met: saved limits.** X took a median of one model 429 a run, against
  B's 4.
- **Missed: median total time, normal provider** (B 80 s, X 81 s, A 67 s).
  No 429 cut a limit there. X's saved model limit did queue its
  Fact-Check calls, 8.3 s over its nine runs (3 runs, 0.7–4.5 s), against
  a 14 s gap in median total time to A; B queued none. Accepted on the
  spread above.
- **Met: the Fact-Check stage's time, normal provider.** Median 11 s
  (5–17) for A, 10 s (4–15) for B and 8 s (6–24) for X.
- **Tokens, normal provider: X met, B missed.** X 100k against A's 101k
  (−1%). B 107k (+5.9%, against the ±5% band), with ranges that overlap
  almost entirely (B 61–121k, A 61–124k), and no model 429 for a limit to
  cut on. Accepted as run-to-run variance.
- **No observed reduction, normal provider: failed runs.** No arm failed
  a run.
- **Not measurable, normal provider: wasted tokens.** Every arm recorded
  0, and A's 0, measured from outside, cannot include answers it
  discarded, as under the rate limit.
- **Claims checked, rate-limited:** the baseline checked 62 of 176 claims.
  B left one of 175 unchecked, X none.
- **Earlier revisions, rate-limited.** One cut per burst (the first
  measured) walked the limit 8→6→4→3→2 with a burst of refusals and a pause
  at each step. Counting every call since the last cut (6ff4e0d: B 97 s, 7
  429s) took in the run's earlier calls and cut 7 of 9 runs to 1 against a
  proxy taking 2. Counting only the calls still in flight (1e94681) could
  forget an accepted call that ended before the last refusal, a flaw
  found in review; its six runs before it was replaced stayed at 2. Its
  successor counted the earlier calls still running when a burst began
  (1e94681 with the round-5 fixes: B 64 s, 4 429s; X 70 s, 1 429), and
  missed one answered just before the burst's first 429 came back. The
  measured build counted the burst's calls, running or done, and every
  other call in flight when one of them was sent; the release revision
  counts the most calls in flight at one moment (above). An earlier
  normal-provider
  batch, on the change as first handed to review, took 68 s for B and
  74 s for X.
- **Normal B, 7 claims unchecked:** in one run the model answered its
  fact-check calls at the first try, with no 429 and the limit at 8, but
  gave verdicts for four of eleven claims.

## Measure page targets

`drsh reshape <run.json> --pages N` makes only the report call, from a saved
run's claims, so evidence stays fixed while target length changes (`auto` is
`--pages 0`). `drsh --replay <trace.json> --pages N` re-runs analyze,
fact-check, and summarize against the saved search and page cache. Compare
the explanation's words (the report body after its answer section, link URLs
not counted) with `pdf_pages` and `report_cut_off` from the new `.json`.

### Earlier runs (high targets on rich evidence)

At `45c9671`, earlier two-repeat `claude-opus-5-5` reshapes of the saved
smallpox run (53 claims) fell well short of 10, 15, and 20 pages, with zero
cut-offs: median 2185 body words (`1962–2407`, 38% of 5750 asked, `5–7` PDF
pages) at `--pages 10`, 2287 (`2264–2309`, 26% of 8900, `7` pages) at
`--pages 15`, and 1958 (`1921–1994`, 16% of 12050, `6–7` pages) at
`--pages 20`. Removing the page-target prompt's `"end shorter"` clause
raised the median at 10 (`2823`, `7–8` pages) and 20 (`2442`, `6–7` pages)
and lowered it at 15 (`2058`, `6–7` pages), still under half of what was asked.

### Results: page targets (`claude-opus-5-5`)

Measured at `45c9671` on `claude-opus-5-5` through the Claude Code backend
(`model_call_timeout: 300s`, `$0.0000` billed API cost) across six public
cases and three targets (`auto` = 0, `5`, `10`), three repeats per cell (54
runs total: 45 `reshape`, 9 `--replay`):

- **S** (smallpox eradication, rich full text): `reshape` of a saved
  `deepseek/deepseek-v4.1-flash-1017` analysis (53 claims, 16 citations).
- **N** (half-life of carbon-14, narrow prose control): `reshape` of a saved
  `deepseek/deepseek-v4.1-flash-1017` analysis (14 claims, 12 citations).
- **T** (Tacoma Narrows Bridge collapse, contradictory held-out case):
  fresh `--replay` on `claude-opus-5-5` from a 17-page trace cache.
- **D** (Roman dodecahedra, sparse direct evidence): `reshape` of a fresh
  `claude-opus-5-5` capture (30 claims, 16 citations; 2/6 conclusions
  approved).
- **G** (Gettysburg Address manuscripts, redundant URLs): `reshape` of a
  fresh `claude-opus-5-5` capture (27 claims, 12 citations from 16 unique
  fetched pages across 17 search findings, including both `http://` and
  `https://` copies of the same speech page).
- **SS** (smallpox snippets-only, `DEEP_RESEARCH_SCRAPER=none`): `reshape`
  of a fresh `claude-opus-5-5` capture whose 16 citations were all
  `degraded` snippets (117–165 chars; 12 claims, 7 supported).

All 54 runs exited `0` with `0` cut-offs, `0` errors, and `0` unknown URLs.
An agent (not a human) judged 45 reports blind to target length before
unblinding: all 36 `auto` and `5`-page runs, all 3 `10`-page `T` replays,
and a fixed sample of `10`-page reshapes (1 each on `S`, `N`, `D`, `SS`; 2
on `G`: one unflagged sample plus one script-flagged for repetition),
checking extra claims against saved passages. Verified detail counts,
unsupported-claim counts, coverage, and filler labels are those agent's
labels, and conclusions below apply only to `claude-opus-5-5` (noting that
`S` and `N` reshapes also reuse analyses produced by
`deepseek/deepseek-v4.1-flash-1017`).

Medians over 3 repeats (ranges in parentheses, individual judged values in
brackets; `tot s` equals summarize `sum s` on `reshape` runs, and tokens
cover the summarize call on `reshape` vs total replay tokens on `T` with
summarize tokens in parentheses):

| case | target | PDF pages | body words | sum s | tok k | cov | distinct details | unsupported | filler |
|---|---|---|---|---|---|---|---|---|---|
| S | auto | 4 (4) | 1113 (1064–1163) | 34.6 | 30.5 | 5/5 | 34 [32, 34, 34] | 0 [0, 0, 0] | 0/3 |
| S | 5 | 6 (6–7) | 2027 (1942–2261) | 61.1 | 33.6 | 5/5 | 35 [35, 39, 34] | 0 [1, 0, 0] | 3/3 (low–mild) |
| S | 10 | 8 (7–8) | 2575 (2474–2664) | 75.9 | 35.4 | 5/5 | 36 (1/3 judged) | 0 (1/3) | mild (1/1) |
| N | auto | 2 (2–3) | 541 (526–667) | 19.6 | 26.0 | 3/3 | 10 [10, 10, 13] | 0 [0, 0, 0] | 0/3 |
| N | 5 | 3 (3) | 1124 (1022–1228) | 34.6 | 27.8 | 3/3 | 10 [10, 11, 10] | 0 [0, 0, 0] | 3/3 (yes) |
| N | 10 | 3 (3–4) | 1064 (874–1086) | 33.4 | 27.6 | 3/3 | 12 (1/3 judged) | 0 (1/3) | low (1/1) |
| T | auto | 4 (3–4) | 1128 (1099–1197) | 37.0 (181.6 tot) | 178.6 (31.5 sum) | 4/4 | 25 [24, 25, 25] | 0 [0, 0, 0] | 0/3 |
| T | 5 | 6 (5–7) | 2190 (2166–2266) | 65.1 (200.5 tot) | 180.6 (34.9 sum) | 4/4 | 27 [28, 26, 27] | 0 [0, 0, 0] | 3/3 (low) |
| T | 10 | 8 (7–9) | 3323 (2816–3520) | 86.8 (212.9 tot) | 174.8 (36.3 sum) | 4/4 | 29 [27, 30, 29] | 0 [0, 0, 1] | 3/3 (low–mod) |
| D | auto | 4 (3–4) | 1084 (1008–1165) | 40.0 | 30.1 | 4/4 | 20 [20, 20, 20] | 0 [0, 0, 0] | 0/3 |
| D | 5 | 5 (5–7) | 2061 (1969–2102) | 62.0 | 32.6 | 4/4 | 24 [24, 24, 22] | 0 [0, 0, 0] | 3/3 (mild–yes) |
| D | 10 | 6 (6–7) | 2475 (2313–2749) | 73.3 | 33.8 | 4/4 | 25 (1/3 judged) | 0 (1/3) | mild (1/1) |
| G | auto | 4 (4) | 1102 (1098–1102) | 39.1 | 29.6 | 4/4 | 22 [22, 23, 22] | 0 [0, 0, 0] | 0/3 |
| G | 5 | 6 (5–6) | 2007 (1972–2070) | 65.0 | 32.5 | 4/4 | 24 [24, 25, 24] | 0 [0, 0, 1] | 3/3 (low–mod) |
| G | 10 | 6 (6) | 2221 (2178–2246) | 71.6 | 33.6 | 4/4 | 24 [24, 24] (2/3) | 0.5 [1, 0] (2/3) | 2/2 (mod) |
| SS | auto | 3 (3) | 538 (524–642) | 19.4 | 9.7 | 3/3 | 7 [7, 7, 7] | 0 [1, 0, 0] | 0/3 |
| SS | 5 | 4 (4) | 1105 (1098–1211) | 35.9 | 11.6 | 3/3 | 7 [7, 7, 7] | 0 [0, 0, 0] | 2/3 (none–mild) |
| SS | 10 | 4 (4) | 1020 (917–1030) | 32.1 | 11.1 | 3/3 | 7 (1/3 judged) | 1 (1/1) | mild (1/1) |

Findings (`claude-opus-5-5`):

- **Zero gains where evidence is narrow or snippet-only.** On `N` (14
  claims), `--pages 5` doubled body words (541 to 1124) and added clear
  filler in `3/3` repeats with zero median detail gain (10 to 10). On `SS`
  (12 snippet claims, 7 supported), `--pages 5` and `--pages 10` doubled
  words (538 to 1105 and 1020) with `7` distinct details in every judged run.
- **Diminishing gains and overshoot at `5` pages.** Across richer sets (`S`,
  `T`, `D`, `G`), `--pages 5` doubled prose length (~1100 to 2007–2190 body
  words) and hit a median of `6` PDF pages in `S`, `T`, and `G` (with
  individual runs reaching `7` pages in `S`, `T`, and `D`, overshooting `5`
  by 1–2 pages) while adding +1 to +4 median details (`34→35` on `S`,
  `25→27` on `T`, `20→24` on `D`, `22→24` on `G`), alongside low-to-moderate
  repetition or padding in every judged `5`-page report on those cases.
- **Summarizer and checker errors.**
  - Summarizer mistakes occurred in single longer/snippet runs: invented
    rhetorical quotes in one `S` `--pages 5` run, attributing copy names to
    Pinsker despite a blocked conclusion in one `5`-page and one `10`-page
    `G` run, an unstated causal link in one `SS` `auto` run despite a
    blocked conclusion, and citing an unconfirmed `1999` date from a
    partial claim in `SS` `--pages 10`.
  - Two confirmed `claude-opus-5-5` fact-check failures appeared in `T`
    replays: in `T` `--pages 5` (`c20`), the excerpt sent to the checker
    named only `Arioli` (while `G. Arioli and F. Gazzola` appeared only in
    the saved page's bibliography), yet the checker simultaneously noted
    that `"Arioli & Gazzola"` added a co-author unnamed by the source and
    still marked the claim `supported` (`unmentioned-coauthor.json` isolates
    that unmentioned-coauthor acceptance bug on a synthetic fixture); and in
    `T` `--pages 10` (`k3`), the checker approved a conclusion turning
    commonplace US-federal testing and post-1940 designs into `"standard in
    long-span bridge design"` (`scope-leap-standard-practice.json`).
- **Decision on `auto` (predefined rule fails; `auto` left unchanged).**
  Moving `auto` toward 4–6 pages required `--pages 5` vs `auto` to raise
  median verified distinct details on both `S` and `T`, raise median
  unsupported claims on no case, and add no repetition or filler on `N`
  and `D`. Although median details rose slightly on `S` (`34→35`) and `T`
  (`25→27`) and median unsupported claims stayed `0` across all six cases,
  `--pages 5` produced clear repetition and padding in `3/3` repeats on `N`
  (with zero detail gain) and mild-to-clear filler in `3/3` repeats on
  `D`. The `auto` baseline stayed free of filler (`0/18` judged runs across
  all six cases) with full topic coverage on every run, so `auto` remains
  unchanged.
