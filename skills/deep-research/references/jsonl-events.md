# `--jsonl` events

One JSON object per line on stdout, nothing else on stdout; warnings go to
stderr. Every field except `type` and `time` is optional. The full struct is
`Event` in `internal/ui/events.go`.

## Types

| `type` | When | Fields worth reading |
| --- | --- | --- |
| `source` | `--domains` only, one per site, before planning | `check`: `domain`, `status` (`ok`, `snippet-only`, `unindexed`, `unreadable`, `search-failed`), `pages`, `sample`, `chars`, `detail` |
| `clarify` | `--clarify-only` finishes | `questions` (each has `id`, `text`, `options`) and `cost`. For a clear question or with `--clarify off`, the list is empty (`"questions":[]`). |
| `plan` | once, before the first search | `plan`: the plan about to run, the same shape `--plan` reads; `plan.title` is the report's headline when the planner gave one |
| `cost` | `--plan-only` or `--refine` records spending but produces no plan | `cost` includes spending carried into the step. |
| `phase` | a pipeline phase starts | `phase`, `detail` |
| `thinking` | a model streams reasoning | `detail` adds text since the last chunk. `status` is `start` on the first chunk of each attempt. Parallel fact-check calls carry `part`. URL suggestions carry `part` and `sub_id`. |
| `call` | a parallel fact-check call starts or changes state or count | `phase`, `part` and `call` with `state` (`waiting`, `thinking`, `writing`, `stalled`, `retrying`, `done`, `failed`), `attempt`, `attempts`, `judged`, `asked`, `seconds` |
| `throttle` | a concurrency limit changes | `detail` and `throttle` with `resource` (`model`, `search` or `papers`), `from`, `to`, `reason` (`rate-limited`, `recovered`, `saved`), `retry_after_ms`, `since_s` `engine` for a search limit with `search_fallback` or for a paper API and `model` for the limit of a `models.<phase>` model |
| `subagent` | a sub-agent changes state | `sub_id`, `sub_name`, `sub_state` (`running`, `queued`, `done`, `error`), `progress`, `line` |
| `search` | a sub-agent issues a query | `query`, `terms`, `sub_id` |
| `read` | a page fetch starts; its `verify` follows (none for a page fetched past the branch's budget) | `url`, `domain` |
| `verify` | a source's availability | `url`, `status` (`ok`, `degraded`, `dropped`), `code`, `coverage` (for a paper: `full_text`, `abstract_only` or `inaccessible`) |
| `citation` | a distinct source joins the run | `source_title`, `source_url`, `sources` (running count) |
| `token` | running totals | `tokens`, `cost_usd` (estimated US dollars when priced), `sources` when a page joins the run |
| `info` | progress, retries, which model is asked | `detail`, `phase`, `sub_id`, `sub_name`, `code`, `revisit`. `transient: true` replaces the previous status line. |
| `error` | a failure, fatal or not | `detail` |
| `report` | the driver finishes the report | `phase`, `detail`, final `tokens`, `sources` and estimated `cost_usd` when priced |
| `done` | last line of every run | `status` (`complete`, `incomplete`, `failed`, `cancelled`), `detail` (error), `artifacts` (files written), `checkpoint` (file for `--resume`), `answers` (file for `--answers` when a failed plan step saved the answers) |

The `cost` object on `clarify` and `cost` records stage statistics, including
`model_calls`, `input_tokens`, `output_tokens` and `cost_usd` when priced.
Pass it back with the answers in `--answers` or keep it on the plan after
a failed refinement.

## Reading progress

- On `info`, `code` is `plan-grown` when refinement takes the plan past its
  tier or `unpriced-cap` when the model's unknown price prevents enforcing
  the cost cap, or the calls of a `model_fallback` backup or `models.<phase>` model are not counted in it
  (`detail` says which). `sub_id` identifies the sub-topic for its progress lines.
- Each chosen page gets an `info` line with `revisit.id`, `revisit.url` and
  `revisit.outcome` (`read`, `gone`, `refused`, `unreadable`, `out_of_scope`,
  `target_rejected`, `duplicate`, `budget_skipped`, `cancelled`). The object
  can also carry `read_url` after a redirect, `run_date`, a failure `code`,
  or the text comparison (`text`, `text_reason`, `reader`, `saved_reader`).
- `info` lines with `transient: true` arrive at least every five seconds
  while a streamed model call (planning, analysis, fact-check, report) is
  running. For a reasoning model, `detail` is the status line, a newline,
  then the latest of its reasoning.
- Search, scraping and LLM-search calls have no heartbeat and can be silent
  until their per-call timeout (doubled on retry).
- `done` is written after the report files and history record. Validation
  errors (empty question, bad `--mode`, no key) also end on `done` with
  `status: failed`.
