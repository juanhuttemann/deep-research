# The `.json` artifact

The structured result of one run, written beside the `.md` and `.pdf`. The
full struct is `Meta` in `internal/ui/export.go`. It can be several MB,
mostly `pages` and `timeline`; read the fields you need (for example with
`jq`) instead of loading it whole.

## Top level

| Field | Meaning |
| --- | --- |
| `question`, `timestamp`, `depth` | what was asked, when, at which `--mode` tier |
| `title` | the report's short headline, which the question is printed under; absent for a run with none (instant and older runs) |
| `model`, `provider`, `served_by` | what wrote the report; `served_by` is what a router alias picked |
| `domains` | sites the run was confined to (`--domains`), if any |
| `confidence` | the report's overall confidence |
| `executive_summary`, `report` | the report text, with inline citations |
| `error` | set when a late phase failed and the report is incomplete |
| `report_spec` | the requested report settings (`format`, `words`, `pages`, `tables`, `images`), omitted when all are at their defaults. `report_spec.images` is `true` when images were requested and omitted when off. See `images` for the outcome |
| `pdf_pages` | how many pages the run's `.pdf` has; absent from older runs |
| `report_cut_off` | the provider cut the report off at its output limit, a known reason a report is shorter than its `report_spec.pages` |
| `images` | the image selection manifest, below. Absent when the run recorded no selection |
| `analysis` | the analysis, below |
| `fact_check` | the verification pass, below |
| `citations` | every source: `title`, `url`, `domain`, `query`, `status` (`ok` fetched, `degraded` snippet only, `unverified` never fetched), `cited` (whether the report body references it), `reader` (what read the page: `firecrawl`, `liteparse`, `direct/3` for the built-in reader…; absent for a snippet and in older runs), `search_engine` (the search engine that found the source: `searxng`, `degoog`…; present when the run had another engine to fall back on, named in `search_fallback` or the automatic public degoog behind public SearXNG; absent in a run with no fallback, for a page that no search found, and in older runs) |
| `pages` | URL → the stored text of each fetched page |
| `source_clusters` | the distinct sites or owners behind each claim and approved statement, below |
| `passages` | every quote the fact-check gave, below |
| `topics` | per-topic findings with their own confidence |
| `sub_agent_notes`, `timeline` | how the run went; rarely needed for an answer |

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
  `disputed`, `contradicted`, `insufficient`, `unsourced`.
- `inferences[]`: whether each recommendation follows from its claims.
- `verified`, `unverified`, `contradictions`: lists derived from the
  verdicts, for the reports.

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
