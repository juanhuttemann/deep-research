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

The analyzer writes the revision, on its own reasoning effort
(`reasoning_effort.analyze`) and instructions (`analyzer_instructions`). When a
selected case expects a revision, the report also records them, as
`revision_settings.analyze_effort` (empty for the provider's default) and
`revision_settings.analyzer_prompt_sha256`, a hash of the instructions in use,
including those overridden in your config directory.

Comparisons aggregate correct judgments as k/n for each case/ID; individual
repetition numbers do not pair independent model samples. Fewer than three
samples are insufficient. A 0/n to n/n change (n ≥ 3 in both variants) is
reported as consistent **on that case**, not statistical significance. Mixed
outcomes are unstable. Unchanged passes and failures are explicit. Changed
models, prompts or effort are noted, the analyzer's on their own line where a
case expects a revision; do not attribute their effects to code. A baseline
saved before `revision_settings` existed still compares, with a notice that
analyzer changes cannot be ruled out: rerun it before trusting a revision
difference.
Different evidence or labels require both variants to be rerun. Tokens are
not dollar estimates, and timings vary with provider load and reasoning.

### Results: fact-checker replay (30 frozen cases)

This is a small 30-case development set, partly built from past failures, and
not a measure of general accuracy. Labels, prompts and cases were not changed
after seeing the output, and worse or mixed results are published as recorded.
Live runs had false alarms the frozen test set did not show
([20-run fact-check test](https://drsh.app/examples/fact-check-test/): 0 real
catches, 7 minor catches, 4 unclear, 17 false alarms across 28 flagged items;
labels were drafted with AI help and approved by the author),
this score covers 17 unsupported claims × 3 runs (`0/51`) on
`deepseek/deepseek-v4.1-flash-1214` (see the
[10-run default-setup trial](#results-default-setup-trial-10-runs) below for
`openrouter/free`).

- **Model:** `deepseek/deepseek-v4.1-flash-1214` via OpenRouter (`provider: openai`)
- **Reasoning effort (`fact_check`):** `default` (unset)
- **Commit:** `c7ac95b` (`dirty_working_tree: false`)
- **Date:** 2026-12-27 (`2026-12-28T02:46:40Z`), 716,878 tokens, 676.2 s across 90 case runs (30 cases × 3 repeats)
- **Raw results:** [checker-replay-2026-12-27.json](https://drsh.app/eval/checker-replay-2026-12-27.json) (repo copy: `site/eval/checker-replay-2026-12-27.json`, audited for keys and private data)
- **Reproduce:**
  ```sh
  OPENAI_MODEL=deepseek/deepseek-v4.1-flash-1214 EVAL_REPEAT=3 EVAL_OUTPUT=/absolute/path/results.json make eval-replay
  ```

| Metric | Result | Notes |
| --- | --- | --- |
| **Unsupported claims wrongly accepted** | **0/51** | Most important metric: 17 `not_supported` claims × 3 repeats (0 false accepts) |
| Supported claims wrongly rejected | 0/162 | 54 `supported` claims × 3 repeats (0 false rejects) |
| Conclusions/recommendations wrongly approved | 0/63 | 21 `blocked` statements × 3 repeats |
| Conclusions/recommendations wrongly blocked | 0/45 | 15 `approved` statements × 3 repeats (0 wrong raw inference judgments) |
| Blocked-statement revisions failed | 1/3 | `repair-keeps-figure` `k2 revision` (2/3 passed, 1/3 failed) |
| Cases with mixed results across repeats | 1/30 (pass/fail) | `repair-keeps-figure` (2/3 pass, 1/3 fail); 4 other cases (`combined`, `drnoise-roster`, `other-version`, `unmentioned-coauthor`) varied between rejection categories (`contradicted` vs `partial`/`disputed`) while staying `not_supported` in all 3 repeats, and 5 unscored claims in `and-or-at-scale` varied across repeats |
| Provider errors | 0 | Counted separately across all 90 case runs |
| Total expected judgments correct | 323/324 | 30 cases × 3 repeats |

**Failed cases (1):**

- `repair-keeps-figure` (`k2 revision`, repeat 3 of 3): the repair pass kept the `85 percent` figure and cited `c6`, but dropped the overall `61 percent` premise (`c2`) and handwritten/scanned-form details (`c3`/`c4`) expected by the case (`cites none of c2`).

### Results: default-setup trial (10 runs)

Ten sequential runs of the fixed Batch 2 public questions
(`site/eval/fact-check-batch-2-questions.md`) with the released `drsh 0.93.0`
binary on a clean isolated config and cache directory containing only an
OpenRouter API key (built-in defaults: `openrouter/free`, public web search
with automatic public `degoog` fallback, built-in page reader, `--mode standard
--clarify=off`). Full per-run breakdown and downloadable JSONs (with full page
text removed): [10-run default-setup trial](https://drsh.app/examples/default-setup-trial/)
(repo copies: `site/eval/default-trial/q01.json`–`q10.json`). This measures
end-to-end reliability of the default setup rather than human-labelled
fact-checker accuracy; free-model availability and speed vary over time.

- **Release:** `drsh 0.93.0`
- **Date:** 2026-12-29
- **Model:** `openrouter/free` (served by `nvidia/nemotron-3.5-super-vl:free`, `particle-ai/particle-1:free`, and `nvidia/nemotron-3.5-lightning:free`)
- **Command:** `drsh --mode standard --clarify=off --jsonl --reports <dir> -p "<question>"`

| Metric | Result | Notes |
| --- | --- | --- |
| **Runs completed** | **10/10** | 0 incomplete, 0 failed (up from 4/10 on `v0.91.0`) |
| Search & evidence gathering | 10/10 | 140 citations total (115 full page fetches, 25 snippet-only), 0 search failures; 10/10 automatic public `degoog` failovers |
| Free-model failover | 36 switches | 35 pre-stream rotations past upstream 429/404 refusals + 1 mid-stream failover (`Q07`), $0 model cost |
| Wall time per run | 3.9–15.5 min | Median 8.3 min; total 84.5 min for all 10 runs (1,120,040 tokens) |
| Claims supported | 64/64 | Automated fact-check verdicts; not human-reviewed accuracy |
| Statements blocked | 11/38 | Across conclusions and recommendations (8 repair revisions generated) |

## Compare models on the same cases

```sh
EVAL_MODELS=openrouter:vendor/one,openrouter:vendor/two EVAL_REPEAT=3 EVAL_OUTPUT=/absolute/path/models.json make eval-replay
```

`EVAL_MODELS` runs the selected cases once per model. Name each as
`models.fact_check` takes it (`<provider>` or `<provider>:<model>`), with a
stored key for its provider. All names are checked before the first request.
Backups from `model_fallback` are off, so no other model answers for a
candidate. The analyzer that writes revisions stays the same for all of them.

The run ends with one table, and `EVAL_OUTPUT` holds `models`, each model's
full report, and `summary`, one row per model: correct judgments, false
accepts, rejects, approvals and blocks, wrong inferences, errors, time, tokens
and cost. The file is written after each model. `EVAL_BASELINE` is refused
with `EVAL_MODELS`; `EVAL_STRICT=1` fails if any model has a wrong judgment or
an error.

`cost_per_supported_claim` is what the fact-check calls cost, failed attempts
included, divided by the claims labelled `supported` that the model judged and
accepted. Computed claims, which the program decides, do not count.
The analyzer's calls are not in it. It is absent when the model's price is
unknown or no such claim was accepted. Read it beside the false accepts: a
model that accepts everything has a low cost per claim. It appears only in
this comparison, not in a run's `.json`.

## Re-run a recorded run without a model

```sh
drsh -p "public question" --trace
drsh --replay-offline reports/<name>/
```

[`--replay-offline`](usage.md#replaying-offline) redoes the governance, the
repair decisions and the report on the answers the trace holds, with no
request. Compare the `.json` in `reports/replay/` with the run's own to see
what a code change does. No warning at the end means every call sent the
recorded prompt. A warning counts the calls whose prompt has changed since:
they got the answer to the old one. To measure a prompt change, use `--replay` or
`make eval-replay`, which ask the model. The parsing of replies and the
retries are not exercised.

## Measure the fact-checker on whole runs

`scripts/fact-check-eval` runs 20 fixed public questions once each, then asks
a second model whether it agrees with a random sample of what drsh kept and
dropped. The questions, sample sizes, seed, error definitions and budget are in
its [method](../scripts/fact-check-eval/METHOD.md), and were fixed before any
run. `run` and `review` spend provider requests, up to $20 in total; `sample`
and `score` are offline.

It needs SearXNG and Firecrawl running locally ([services.md](services.md)) and
an [OpenRouter key](https://openrouter.ai/settings/keys) made for it, with a
total credit limit of $20 or less that never resets; it refuses any other. From
the repository root:

```sh
export FACT_CHECK_EVAL_KEY=sk-or-...
go run ./scripts/fact-check-eval run -drsh /path/to/drsh-0.93.0
go run ./scripts/fact-check-eval sample
go run ./scripts/fact-check-eval review
go run ./scripts/fact-check-eval score
```

Each step keeps its state under the user cache directory (`-work` changes it)
and continues where it stopped; a question is never launched twice. `score` writes the data to publish, without
page text, to `site/eval/fact-check-results` (`-out` changes it).

### Results: 20-question cross-model review (v0.93.0)

- **Measured:** `drsh 0.93.0`, `deepseek/deepseek-v4.1-flash-1214` (default effort), self-hosted SearXNG + Firecrawl
- **Reviewer:** `google/gemini-4-neon` (`reasoning_effort: medium`, seed `222`)
- **Date & spend:** 2026-12-29, `$7.22` total (`$0.35` across 20 drsh runs + `$1.66` labelled calibration + `$5.21` sample review)
- **Raw data & full report:** [v0.93.0 cross-model eval page](https://drsh.app/examples/cross-model-eval/), [results.json](https://drsh.app/eval/fact-check-results/results.json), [sample.json](https://drsh.app/eval/fact-check-results/sample.json), [labelled.json](https://drsh.app/eval/fact-check-results/labelled.json) (repo copies in `site/eval/fact-check-results/`, no full page text)
- **Run outcomes:** 18/20 complete (all 18 served 100% by `deepseek/deepseek-v4.1-flash-1214`, 276 kept claims, 11 dropped claims, 2 computed claims, 0 unchecked); 2 `no_report` (`q09`, `q16`, local SearXNG upstream engine rate limits).

**Live sample disagreement with `google/gemini-4-neon` (144 items):**

| Group | Population | Asked | Reviewer agreed | Reviewer disagreed | Disagreement rate (95% Wilson CI) | Notes |
| --- | --- | --- | --- | --- | --- | --- |
| **Kept claims** (`supported`) | 276 | 100 | 98 | 1 | **1.0%** (0.2%–5.5%) | 1 reviewer quote not found |
| **Dropped claims** (all) | 11 | 11 | 2 | 8 | **80.0%** (49.0%–94.3%) | 1 reviewer quote not found; includes 4/4 `disputed` (reviewer sees cited pages only), 1/1 `partial`, 3/5 `insufficient` (`quote_not_found`) |
| **Blocked statements** | 3 | 3 | 3 | 0 | **0.0%** (0.0%–56.1%) | 1 blocked statement not reviewable; 4 premise-blocked statements reviewed separately (`2` supported / `2` not supported) |
| **Rewritten statements** | 6 | 6 | 5 | 1 | **16.7%** (3.0%–56.4%) | — |
| **Approved statements** | 43 | 20 | 12 | 8 | **40.0%** (21.9%–61.3%) | Matches the reviewer's 40.0% baseline disagreement on human-labelled `approved` cases below |

**Reviewer calibration on the 33 labelled cases (`labelled.json`, 112 items):**

| Labelled group | Asked | Agreed | Disagreed | Rate (95% Wilson CI) |
| --- | --- | --- | --- | --- |
| Kept claims | 56 | 56 | 0 | 0.0% (0.0%–6.4%) |
| Dropped claims | 15 | 14 | 0 | 0.0% (0.0%–21.5%; 1 `cant_tell`) |
| Blocked statements | 19 | 19 | 0 | 0.0% (0.0%–16.8%) |
| Approved statements | 15 | 9 | 6 | 40.0% (19.8%–64.3%) |
| Contradicted elsewhere | 7 | 7 `supported` | — | Expected: reviewer sees cited pages only |

These figures measure disagreement with an AI reviewer, not ground-truth
accuracy. See [METHOD.md](../scripts/fact-check-eval/METHOD.md) for the exact
protocol and limits.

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

The follow-up round may read a link from a page the run already fetched
(`internal/ui/links.go`). To inspect what it was offered and chose, record a
run with `--trace`: the `follow-ups` phase prompt ends with the offered links,
its output names the reads, each read appears as a `searches` entry marked
`direct_read`, and `follow_up_round` lists the follow-ups the round ran
(after cutting, renaming, or dropping any written in a different script than
the question). `conflict_round` lists the searches made for contradicted claims
the same way, chosen in the `conflict searches` phase.

Across three test runs on public questions with a local 35B model and the
built-in reader (which verify the mechanism rather than report quality), two
runs picked official documentation pages from the up to 15 offered links
(adding 4,100–5,100 characters, out of up to 100 links extracted per page after
pruning navigation) and skipped boilerplate, while the third searched instead.
Long documentation pages cut at the 40 KB cap still kept the needed content; a
rendered `.rst` file on a code forge read in full, while a `blob` page returned
only a script-loaded shell.

## Measure a change of concurrency

How much work a run does comes from its plan; concurrency changes how long
each stage takes, how long calls wait, and how many attempts fail and get
retried. A run's `.json` and `--trace` files record per-stage metrics
(`stages`, see `agent.StageStats`): `wall_ms`, `model_calls`, `attempts`,
`retries`, `rate_limited` (429s), `queued_ms` (time waiting for the model
limit), `call_ms`, `input_tokens`, `output_tokens`, `reasoning_tokens`,
`cached_tokens`, `wasted_tokens` (failed attempts and answers the run could not
use), `searches`, `search_rate_limited`, `search_queued_ms`, and `limit_min` /
`limit_max` (lowest and highest model limit across admissions and post-outcome
cuts, so `limit_min` can be a cut limit no call started under). A 429
typically costs time, while interrupted attempts waste billed tokens.

### Hermetic benchmark

```sh
make perf
```

`TestRateLimitBenchmark` in `internal/perf` replays a captured run's analysis,
fact-check parts, and report through the real assistant against a fake provider
that enforces fixed overhead, per-token timing, and 429 responses (with
`Retry-After`) above `k` in-flight calls. It tests three cases (no cap, cap 4
under an 8-call ceiling, and cap 2 below default concurrency), each run fresh,
restarted from the saved limit, and without a limit.

The benchmark checks counts rather than wall times: no 429s when uncapped, no
lost fact-check parts (read from `--jsonl` events), no limit cuts below provider
capacity, at most one probe 429 after a fresh run's opening 7-call wave, at most
one 429 on the next run from a saved limit, and no more wasted tokens than the
clean uncapped run. On fresh runs, the fake provider holds all 7 opening
fact-check requests until they arrive so wave counts are exact. Run with `-v`
to print the per-stage table; it uses no real model or network and takes about a
minute.

### Live A/B

Live A/B spends model requests: confirm the questions, model, and run count
first, using at least one public question each at quick, standard, and deep
tiers, and never anyone's own research.

1. Build the baseline (commit before the change) and candidate binaries.
2. Give each run its own `XDG_CACHE_HOME` (macOS: `HOME`, see
   [Rate limits](configuration.md#rate-limits)) and `DEEP_RESEARCH_DATA_FILE`
   so saved limits and history do not leak across arms, unless measuring saved
   limits across runs in one arm.
3. Run the arms interleaved, rotating their order (N ≥ 3 each), under both
   conditions:
   - **normal provider**: default settings;
   - **rate-limited**: through `scripts/ratelimit-proxy`, which returns 429
     above `-k` in flight:

     ```sh
     go run ./scripts/ratelimit-proxy -upstream https://openrouter.ai/api/v1 -k 2
     OPENAI_BASE_URL=http://127.0.0.1:8429/v1 drsh --jsonl --clarify=off --mode=standard -p "$QUESTION"
     ```

     Through the Pi bridge, point the harness model at the proxy instead (the
     bridge forwards 429 status without `Retry-After`).
4. Collect total time, per-stage time (`--jsonl` phase events and `stages`),
   tokens, 429s, retries, and completion status.

Thresholds for a concurrency change:

- **normal provider**: median total time within +5%, Fact-Check stage within
  +10%, input + output tokens within ±5%, and wasted tokens no higher;
- **rate-limited**: no failed run where the baseline failed one (or fewer), at
  least 50% fewer 429s per run, lower wasted tokens, and median total time
  within +10%;
- **saved limits**: fewer 429s from the second rate-limited run onward than on
  the first.

Report any missed threshold with its numbers rather than loosening it. Keep in
mind that natural run-to-run variance on a 9-run sample can exceed 5–10% (so
compare 429s, queued Fact-Check time, retries, and claims checked first), and
under a rate limit the baseline drops fact-check parts once its retries run out,
finishing sooner with fewer checked claims (report claims checked beside
time). If a baseline predates `stages`, log proxy or harness requests externally
and map them to `--jsonl` phase events (queued time is unavailable there, retries
equal 429s, and discarded-answer waste reads 0).

### Results: adaptive concurrency

In a 54-run live A/B (27 per provider condition: 9 runs each for baseline A,
fresh-cache candidate B, and candidate X seeded from a rate-limited B run's
saved limits across quick, standard, and deep public questions on
`deepseek/deepseek-v4.1-flash-1017`), the rate-limited runs (`-k 2` proxy) met
the 429, total-time, and saved-limit targets: median model 429s fell from 9 (A)
to 4 (B, 56% fewer) and 1 (X, 89% fewer), total time stayed within +7% (75 s
and 77 s vs 72 s), and 174–186 claims were checked versus 62/176 on A. Failed
runs (0 in all arms) showed no reduction, and wasted tokens (0 recorded in all
arms, with A measured externally) could not be compared. Under normal provider
conditions with zero 429s, Fact-Check stage time met the threshold (10 s and
8 s vs 11 s) and X met tokens (−1%), while median total time (80 s and 81 s vs
67 s) and B tokens (+5.9%) missed their thresholds and were accepted as
run-to-run spread; X still queued 0.7–4.5 s in three runs from its seeded
limit. The user accepted these runs as evidence for the release revision
without a rerun after a later revision changed burst in-flight counting, save
timing, and search recovery.

## Measure page targets

`drsh reshape <run.json> --pages N` reruns only the report call from saved
claims (`--pages 0` for `auto`), and `drsh --replay <trace.json> --pages N`
reruns analyze, fact-check, and summarize against the saved cache. Compare body
words (prose after the answer section, without link URLs) against `pdf_pages`
and `report_cut_off` in the new `.json`.

### Results: page targets (`claude-opus-5-5`)

Across earlier 10–20 page `reshape` runs and a 54-run evaluation over six
public cases (`reshape` on five cases, `--replay` on one) at `auto`, `5`, and
`10` pages, an agent (not a human) judged 45 reports blind to target length.
`--pages 5` on the narrow case and `--pages 5` and `--pages 10` on the
snippet-only case doubled prose length without adding verified details (only 1
of 3 `--pages 10` narrow runs was judged), and `--pages 5` added padding to
17 of 18 judged runs (2 of 3 on snippet-only, 3 of 3 on the other five
cases). Richer cases gained 1–4 median details with low-to-moderate filler,
overshooting `--pages 5` up to 7 pages while falling short of 10–20 pages.
Because `auto` stayed free of filler in all 18 judged runs with full topic
coverage, `auto` was left unchanged. Two confirmed `claude-opus-5-5` checker
failures found during replay were added as regression cases
(`unmentioned-coauthor.json` and `scope-leap-standard-practice.json`).
