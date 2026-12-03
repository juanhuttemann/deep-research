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

## Measure a change of concurrency

How much work a run does comes from its plan; concurrency changes how long
each stage takes, how long its calls wait, and how many attempts fail and are
paid for again. A run's `.json` and `--trace` file record that per stage
(`stages`, see `agent.StageStats`): `wall_ms`, `model_calls`, `attempts`,
`retries`, `rate_limited` (429s), `queued_ms` (time calls waited for the
model limit), `call_ms`, `input_tokens`, `output_tokens`, `reasoning_tokens`
and `cached_tokens` when the provider reports them, `wasted_tokens` (those of
failed attempts), `searches`, `search_rate_limited`, `search_queued_ms`, and
the model limit's range (`limit_min`, `limit_max`). A 429 usually costs time,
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
the fact-check's 8 calls, cap 2 below the default concurrency), each run as
runs go now, a second time from the limit the first one saved, and as they
went before the model limit (no limit started: a 429 is one of the call's
retries, which waits out `Retry-After` and rejoins the burst). It asserts
counts only, never times: with no cap no 429s and a steady limit; with a cap
a decrease that never takes the limit below what the provider takes, no
fact-check part lost, no more 429s or
wasted tokens than without the limit, and fewer 429s on the second run. The
per-stage table is logged (`-v`). No model, no network; about a minute.

A first run with a fresh limit takes as many 429s as before: the parts go
out at once at 8, and the first burst is the same. What the limit saves is
the parts the retries lost, and the next run's burst.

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

- **Run-to-run spread dwarfs them.** The same question, build and settings
  took from 43 s to 150 s with no 429 at all: the model writes a longer or
  shorter plan and analysis, plans a follow-up round or not, finds more or
  fewer claims, and the provider answers the same call in 10 s or 40 s. A
  normal-provider arm, where no limit ever acts, moved 6–12 s between two
  batches of nine. A median of nine runs cannot show a 5–10% difference;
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
its runs) are 6ff4e0d. Medians over nine runs, ranges in brackets:

| condition | arm | total s | 429s | tokens k | claims checked / made | failed runs |
|---|---|---|---|---|---|---|
| rate-limited | A | 72 (55–96) | 9 (5–15) | 79 (70–91) | 62 / 176 | 0 |
| rate-limited | B | 97 (43–150) | 7 (1–10) | 115 (78–129) | 193 / 193 | 0 |
| rate-limited | X | 84 (60–139) | 1 (1–1) | 103 (98–119) | 177 / 177 | 0 |
| normal | A | 67 (49–142) | 0 | 101 (61–124) | 179 / 179 | 0 |
| normal | B | 80 (43–108) | 0 | 107 (61–121) | 166 / 173 | 0 |
| normal | X | 81 (55–119) | 0 | 100 (92–123) | 150 / 150 | 0 |

Against the thresholds:

- **Missed: median total time**, in both conditions and both new arms. It
  was accepted, on the spread above.
- **Missed: 429s on a first run** (B: 7 vs 9, not 50% fewer). A first run
  starts at the ceiling and takes the same opening burst as the baseline.
- **Met: 429s with a saved limit** (X: 1 vs 9). Every X run took a single
  429.
- **No difference to measure: failed runs and wasted tokens.** No arm
  failed a run. Wasted tokens are 0 in every arm: a 429 bills nothing, and
  no answer was cut off. A's 0 cannot include discarded answers (see
  above).
- **Claims checked, rate-limited:** the baseline checked 62 of 176 claims.
  B and X checked every claim they made.
- **Normal B, 7 claims unchecked:** in one run the model answered its
  fact-check calls at the first try, with no 429 and the limit at 8, but
  gave verdicts for four of eleven claims.
