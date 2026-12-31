# The `.json` artifact

The structured result of one run, written beside the `.md` and `.pdf`. The
full struct is `Meta` in `internal/ui/export.go`. It can be several MB,
mostly `pages` and `timeline`; read the fields you need (for example with
`jq`) instead of loading it whole.

## Top level

| Field | Meaning |
| --- | --- |
| `question`, `timestamp`, `depth` | what was asked, when, at which `--mode` tier |
| `instant` | `true` for a run in instant mode, which has no analysis or fact-check; absent otherwise. The report is one call's answer from the search, unless `error` is set: then the answer call failed or a spending cap stopped the run first, and the report is incomplete |
| `replay` | `true` for a replay of a saved trace, or a reshape of one; `false` for an ordinary run; absent when not recorded, as in older runs |
| `reshaped_from` | set when the report was rewritten from another run's findings (`drsh reshape`): `run` (that run's `.json`, relative to the reports directory), `id` (tells it from a later run saved under the same name) and `failed` (`true` when that run's own report call failed). Such a run keeps the other's `revisits`; its `stages`, `tokens` and `cost_usd` are the rewrite's alone. Absent for a run that did its own research |
| `clarifications` | what the user settled before the research: a list of `question` and `answer`. An empty `question` marks a change they asked for when reviewing the plan. Absent when there were none |
| `title` | the report's short headline, which the question is printed under; absent for a run with none (instant and older runs) |
| `model`, `provider`, `served_by` | what wrote the report; `served_by` is what a router alias picked. With `models.<phase>` settings `model` is still the main model: read `stages[].models` for what each phase used |
| `domains` | sites the run was confined to (`--domains`), if any |
| `cost_usd` | the run's estimated cost in US dollars; absent when none of its calls had a known price, which does not mean it was free |
| `confidence` | the report's overall confidence |
| `executive_summary`, `report` | the report text, with inline citations |
| `error` | set when a late phase failed and the report is incomplete |
| `report_spec` | the requested report settings (`format`, `words`, `pages`, `tables`, `images`), omitted when all are at their defaults. `report_spec.images` is `true` when images were requested and omitted when off. See `images` for the outcome |
| `pdf_pages` | how many pages the run's `.pdf` has; absent from older runs |
| `report_cut_off` | the provider cut the report off at its output limit, a known reason a report is shorter than its `report_spec.pages`. After drsh 0.100.0 a checked run replaces such a report with one made from its checked claims and sets `error` instead, so this is seen on reshaped and instant runs |
| `images` | the image selection manifest, below. Absent when the run recorded no selection |
| `analysis` | the analysis, below |
| `fact_check` | the verification pass, below |
| `citations` | every source: `title`, `url`, `domain`, `query`, `status` (`ok` fetched, `degraded` snippet only, `unverified` never fetched), `cited` (whether the report body references it), `reader` (what read the page: `firecrawl`, `liteparse`, `direct/3` for the built-in reader…; absent for a snippet and in older runs), `search_engine` (the search engine that found the source: `searxng`, `degoog`…; present when the run had another engine to fall back on, named in `search_fallback` or the automatic public degoog behind public SearXNG; absent in a run with no fallback, for a page that no search found, and in older runs), `paper` (for an academic paper: `doi`, `arxiv_id`, `pmid`, `pmcid`, `published`, `first_author`, and `coverage`: `full_text`, `abstract_only` or `inaccessible`), `published` and `modified` (the dates the page gives, `YYYY-MM-DD` or less precise; absent when unknown) |
| `pages` | URL → the stored text of each fetched page |
| `source_clusters` | the distinct sites or owners behind each claim and approved statement, below |
| `evidence_strength` | a score for the evidence behind each claim and approved statement, below |
| `staleness` | conflicts whose sides rest on sources published 365 days or more apart, below. Absent when there are none |
| `passages` | every quote the fact-check gave, below |
| `topics` | per-topic findings with their own confidence |
| `revisits` | how each page chosen with `--revisit` went, below. Absent for a run that chose none |
| `stages` | what each stage took and cost, below. Absent from older runs |
| `sub_agent_notes`, `timeline` | how the run went; rarely needed for an answer. A `verify` entry is one page read: `status` (`ok`, `degraded`, `dropped`…) and, when it failed, `code` (`403`, `empty`, `challenge`…), and `fetch`, how the read went when `status` says what became of the page (`offtopic`, `unused`), and `fetch_code`, why the page itself failed when a paper is cited there by its abstract or snippet; absent from older runs |

## `images`

Each field is optional. A request can yield zero approved images.

- `approved[]` lists the illustrations. Resolve each `file` relative to
  the JSON directory. The manifest stores the `sha256` digest and metadata
  in place of the image bytes. `anchor` identifies the illustrated paragraph.
  Each entry includes `caption`, `alt`, `verdict` and, when supplied,
  `verdict_reason`. For attribution and reuse, see `source_url`, `asset_url`,
  `artist`, `license`, `license_url` and `permission_evidence`.
- `rejected` maps reasons to counts. `reason` gives an overall explanation
  when available, for example when no candidate passed the checks.
- `planned` counts the images a page target kept room for. Fewer approvals
  can leave the PDF shorter than `report_spec.pages`.

## `analysis`

- `answer`, `interpretation`: the answer and how the question was read.
- `claims[]`: `id` (`c1`, `c2`, …), `claim`, `scope`, `sources`, `status`,
  `note`. `status` is what the run concluded after the fact-check; only
  `supported` lets a claim carry a recommendation. A numeric claim also
  has `value` and `unit`; one with `computed` (`m1`) states that
  computation's result and was decided by the program, not the fact-check:
  `supported` when its figure is the result, `contradicted` when it is not,
  with the arithmetic in `note`. It has no verdict in `fact_check`.
  `assertion_strength` is how firmly the quoted source asserts the claim:
  `established`, `reported`, `tentative` or `speculative`; absent when the
  fact-check did not say. Keep the hedge when repeating a `tentative` or
  `speculative` claim.
- `computations[]`: `id`, `label`, `op`, `inputs` (claim or computation
  IDs), and the program's `result` (plain digits), `unit`, `formula`.
  Only one with `valid` true may be stated as a figure; otherwise `reason`
  says why it is not established.
- `charts[]`: `id`, `title`, `kind` (`bar` or `line`), `points` (`label`,
  `ref`, `value`, or `reason` for a point left out) and `unit`. `file` is
  the SVG beside the report when it was drawn, from the points that stand
  (at least two); `reason` says why it was not.
- `recommendations[]` / `conclusions[]`: `choose` + `when`, or `statement`,
  resting on `claims`. One with `blocked` set was **not** approved
  (`failed` names the claims that did not pass): report it as not
  established.
- `conflicts[]`: `claims`, `resolution` (or `unresolved`), `why`.
- `gaps`, `follow_up`: what the run could not establish, and queries that
  would.

## `fact_check`

- `verdicts[]`: `id` (the claim), `claim`, `status`, `reason`,
  `evidence[]` (`source`, `quote`). Statuses: `supported`, `partial`,
  `disputed`, `contradicted`, `insufficient`, `unsourced`. A verdict can also
  have `assertion_strength`, as the checker read it from the quotes, and
  `sweep_note`, why a contradiction on another page was set aside.
- `inferences[]`: whether each recommendation follows from its claims.
- `verified`, `unverified`, `contradictions`: lists derived from the
  verdicts, for the reports.

## `conflict_round`

Present when claims were contradicted or disputed and the run was set to
search for what would settle them.

- `claims[]`: `claim` (ID), `before` and `after` (statuses), `searches` (IDs),
  `rejudged`, and `note`, why the earlier verdict was kept.
- `searches[]`: `id`, `name`, `query`, `claims`, `pages` (new URLs read).
- `skipped`: why no search was made, such as a cap nearly reached.

## `passages`

One per quote: `verdict` (index into `fact_check.verdicts`), `page` (key in
`pages`, empty when no fetched page matches), `quote`, `located`. `located`
proves only that the words are on that page; whether they support the claim
is the verdict's `status`.

## `source_clusters`

`claims[]` and `units[]` (approved recommendations `r1`… and conclusions
`k1`…, numbered by their place in `analysis`), each with `id`, `count` and
`clusters`: the distinct registrable domains, or owners on a shared host
(`github.com/ana`), its sources come from. A `count` of 1 says every source
is one site's or owner's; it is not a fault, as one authoritative source can
be enough, and a higher count does not prove the sources independent. Absent
from older runs and runs with no claims.

## `evidence_strength`

`claims[]` and `units[]`, identified as in `source_clusters`, each with
`score` (0 to 100), `band` (`strong` from 75, `moderate` from 50, else `weak`)
and `reasons`. drsh computes it from the distinct sites, whether a page was
read in full, the verdict and conflicts with other claims; a statement scores
as its weakest claim. It is information: it changed no verdict, approval or
`confidence`. Absent from older runs and runs with no claims.

## `staleness`

One per conflict: `claims` (the IDs in it), and `older` and `newer`, each with
`url` and `published`. The older source may be outdated; it is not proof that
it is wrong.

## `revisits`

One per page chosen with `--revisit`, in the order chosen:

- `id`, `url`: the saved capture's ID and the page's address. `run_date` is
  the earlier run's date, when known. `read_url` is where a redirect led, the
  URL the run cites.
- `outcome`: `read`, `gone`, `refused`, `unreadable`, `out_of_scope` (outside
  the run's `domains`), `target_rejected` (an address drsh does not fetch),
  `duplicate` (the same page as another source of the run, kept once),
  `budget_skipped` (past the run's page budget) or `cancelled`. Only `read`
  added the page as a source. `code` is the reader's reason for a page not
  read, when it gave one.
- `text`: for a `read` page, whether the extracted text is the `same` as the
  earlier run saved, `differs`, or is `not_comparable`. `differs` does not
  prove the page changed.
- `text_reason`: why a text is `not_comparable`: `saved_snippet`,
  `no_saved_text`, `saved_text_kind_unknown`, `saved_digest_missing`,
  `reader_unknown` (the two are not both known to be the built-in reader) or
  `reader_differs` (different versions of it).
- `reader`, `saved_reader`: what read the page now and what read the saved
  text, each absent when not recorded.

## `stages`

One per stage, in the order they ran. A run has only the stages it reached:

- `name`: `Plan`, `Revisits`, `Research`, `Follow-ups`, `Analyze`,
  `Fact-Check`, `Revise`, `Summarize`, `Images` or `Answer` (an instant run's
  one call).
- `wall_ms`: how long the stage took, without time spent waiting for the user.
  `call_ms` and `queued_ms` are summed over calls that can run at once, so
  either can exceed it: the time in model calls, and the time waiting for the
  model limit.
- `model_calls`, `attempts` (every try at a call), `retries` (tries after the
  first), `rate_limited` (attempts the provider refused as rate-limited or
  overloaded, a 429 or 529; a free model's daily cap is not counted).
- `input_tokens`, `output_tokens`: every token billed, including
  `wasted_tokens`: those of failed attempts and of answers the run discarded,
  such as an analysis with no claims that was asked for again.
  `reasoning_tokens` and `cached_tokens` are absent when the provider reported
  none.
- `cost_usd`: the stage's estimated cost, absent when none was priced.
- `models`: the models that answered the stage's calls, set only for a run with
  `models.<phase>` settings. A phase model or backup is written
  `provider:model`.
- `searches`, `search_rate_limited`, `search_queued_ms`: search queries, the
  engine's 429s and the time spent waiting for the search limit.
- `limit_min`, `limit_max`: the lowest and highest model concurrency limit seen
  when each attempt was admitted and just before and after its outcome was
  counted, so a reduction made by the last attempt is included. Not every rate
  limit lowers it (an instant run's is already 1): use `rate_limited` to tell
  whether there were any. Absent without a limit.
