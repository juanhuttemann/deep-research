# How drsh fact-checks AI research

On every research run (`quick`, `standard`, or `deep`), drsh checks claims
against the pages it read before writing the report. The same configured model
writes the analysis, runs the check, and writes the report in separate calls
(with `openrouter/free` or `model_fallback`, calls in one run can be answered
by different models or providers). To have another model check, set
[`models.fact_check`](configuration.md#a-model-for-one-phase).

- **Verified against stored text:** code checks that every quote backing a
  `supported` claim appears verbatim in the fetched page or retained search
  snippet.
- **Code controls `Answer`:** only approved statements backed by `supported`
  claims enter `Answer`. Blocked statements stay out of it and remain in the
  audit.
- **Always inspectable:** every claim, verdict, quote, and fetched page is
  saved in `reports/<run>/<run>.json`. Instant runs (`--mode instant`) skip the
  check and are marked `unchecked`.

For how strict checking behaves on real runs, see the
[20-run fact-check test](https://drsh.app/examples/fact-check-test/),
[what the fact-check missed](https://drsh.app/examples/copilot-55-percent/) on
GitHub Copilot's 55% claim, and the
[GPT-4 bar exam run](https://drsh.app/examples/gpt4-bar-exam/).

## Steps in a fact-check

When the analyzer extracts claims, drsh splits the check into up to eight
parallel calls ([`fact_check_max_calls`](configuration.md#fewer-fact-check-calls)
lowers that) and applies code rules the model cannot override:

1. **Claims against cited pages (up to 4 calls).** Each call sees bounded
   excerpts of the cited pages (up to 10,000 chars per page, 28,000 per call;
   up to 48,000 per call when `fact_check_max_calls` puts more claims in each)
   and returns verdicts with exact quotes. To accept `supported`, code must
   locate every quote verbatim in the stored page, snippet, or recorded title
   (titles may back publication-identity claims only). If only quote matching
   fails, one re-check asks for verbatim quotes or a downgrade; if quotes still
   do not match, the claim becomes `insufficient` (`quote_not_located`). With
   no retrieved pages or snippets, nothing can pass as `supported`.
2. **Cross-source contradiction sweep (1 call).** When more than one page was
   fetched and uncited pages match terms from a checked claim, one parallel
   call scans bounded excerpts (up to 5,000 chars per page, 48,000 total) for
   conflicts. A `contradicted` or `disputed` sweep verdict overrides
   `supported` only when code locates its quotes on a *different* fetched page
   than the one that backed `supported`. Code sets the sweep's verdict aside,
   with a note in the audit, when the claim and every quote against it say the
   same thing with overlapping figures: "fell 25%" and "fell 20–30%". Each must
   give one figure or range in the same unit, and differ in nothing else but
   articles and words like "about"; a second number, a year, a bound ("over
   25%"), another unit (MB and Mb are two, and so are 15' and 15") or a figure
   that can be misread (".5", "(25)") leaves the contradiction standing.
   With [`models.recheck`](configuration.md#a-second-opinion-on-contradictions)
   set, one more call on that model judges the `contradicted` and `disputed`
   claims again. Its verdict replaces the first; a claim it does not judge
   becomes `insufficient` (`recheck_failed`).
   In deep runs, or with `--resolve-conflicts on`, claims still `contradicted`
   or `disputed` then get up to two more searches and one more judgement
   against the old and new pages
   ([how](configuration.md#searches-that-settle-contradictions)). The earlier
   verdict stands unless the new one's quotes are located.
3. **Computed figures (in code).** Sums, shares, differences, and growth rates
   are evaluated by code, not the model. Code recalculates from `supported`
   input claims whose exact numbers appear in both the claim text and a located
   supporting quote, marking the computed claim `supported`, `contradicted`, or
   `insufficient`.
4. **Conclusions and recommendations against their premises (up to 3 calls).**
   Each call checks whether a statement follows from its cited claims (plus
   capped clarifying passages from analyzer `refs` and full-name lookups in
   fetched pages), and that it keeps the hedge of a tentative or speculative
   one. Code approves a statement only when every cited claim is
   `supported` and the check confirms it follows.
5. **Premise recovery and one repair pass.** If a statement's cited claims are
   all `supported` but inference failed, code first checks whether attaching
   matching `supported` claims from the same run makes it pass. If statements
   remain blocked and some claims passed, one repair call rewrites them using
   only `supported` claims (prompted to preserve question figures, primary
   attributions, and prerequisites). Code drops revisions that duplicate an
   approved statement or invent unstated non-question figures, then one
   re-check judges the rest against located quotes. Unresolved items are named
   in `Answer` under *Not confirmed by the sources* alongside verified
   `supported` facts.
6. **Report writing, `Answer`, and confidence.**
   - **Who writes `Answer`:** whenever the analysis has claims or statements,
     code writes `Answer` from approved statements (statements without claims
     are all blocked). For a zero-claim analysis with no statements, code still
     writes a `no_conclusion` `Answer` section and marks the run incomplete if
     the analysis is empty or malformed; only a non-malformed prose-only
     analysis leaves `Answer` to the summarizer.
   - **What the summarizer sees:** with extracted claims, the checked decision
     replaces the analyzer's draft answer; without claims, a fallback checker
     call splits prose into claims and filters verdicts by quote lookup before
     the summarizer writes the report.
   - **Quotation check:** when pages were fetched, code strips quotation marks
     from any linked quote of six words or more not found in a fetched page (or
     the question).
   - **Citation check:** code takes out of the model's prose each citation that
     names none of the run's sources: markers such as `[3]`, `[c1]` or `[1.2]`,
     and links to pages the run did not read, whose words stay as plain text. A
     `never fetched` source counts as not read when the run fetched anything
     else. Code blocks, numbers inside quotations and ranges such as "in [1, 5]"
     are left alone. A link to another address of a source (a paper's DOI where
     the run read its preprint, or the page without its tracking parameters) goes
     to the page the run read; when two sources match, it is taken out. The Audit
     and `citation_repairs` in the `.json` list what was taken out or changed.
     Instant answers and `drsh reshape` get the same check.
   - **Short reports** are written from a pick of the claims, in which
     conflicting claims stay or go
     [together](usage.md#short-reports).
   - **When the report call fails** (a timeout, a refusal, a spending cap, an
     empty answer, or one cut off at the model's output limit), code
     puts a report together from the checked claims: `Answer`, the supported
     claims with a quote and links to the pages the check found each on, every side of what the sources
     disagree on, and the open questions. For an analysis with no claims it uses
     the statements the check supported in its prose, and none of the rest. It says so at the top, the run is
     still marked incomplete, and [`drsh reshape`](usage.md#reshape) can write
     the usual report later.
   - **Low confidence:** report confidence drops to `low` in three cases — the
     analysis stated no claims (with a leading notice distinguishing fallback
     prose verdicts from an unchecked run), the check failed in part or whole,
     or statements were made and none was approved.

## What each verdict means

| Verdict | Meaning |
| --- | --- |
| `supported` | Supported within scope with at least one quote and every cited quote located in code against the cited page or snippet — or verified by code arithmetic from quoted `supported` inputs. |
| `partial` | Only part of the claim, or a narrower scope than stated, is supported. |
| `contradicted` | A cited page, cross-source sweep, or code calculation states something incompatible. |
| `disputed` | Relevant sources conflict and the material read cannot settle the claim. |
| `insufficient` | Material cannot settle the claim, no pages or snippets were retrieved, a computed input lacked a quoted figure, or governance rejected the verdict (`quote_not_located`, missing, or conflicting). |

Claims with no qualifying source URL are marked `unsourced` (including claims
citing only `never fetched` fallback entries when other pages or snippets were
retrieved). Statements are recorded as `approved` or `blocked` with their
reason.

## How strong the evidence is

A verdict says whether a source states a claim. Four more things in the audit
say how much to rest on it. None of them changes a verdict, an approval or the
report's `confidence`.

- **Assertion strength** (`assertion_strength` on a claim): how firmly the
  source itself says it: `established`, `reported`, `tentative` or
  `speculative`. The analyzer proposes one and the fact-check reads one from
  the quotes; code keeps the weaker, and only when the quotes were located. It
  is absent when the checker gave none. The report writer is told to keep the
  hedge of a tentative or speculative claim.
- **Evidence strength** (`evidence_strength`): a score from 0 to 100 worked out
  in code, the same way every time:

  | What the claim rests on | Points |
  | --- | --- |
  | One site or owner read | 60 |
  | Two, three, four of them | 75, 83, 86: each adds half of what the last did, up to 90 |
  | A paper read in full, or a page of a government or intergovernmental body (not a paper it hosts) | +10, once |
  | Nothing read beyond search snippets or abstracts | −25 |
  | Conflicts with another claim | −15 |
  | `partial`, `disputed`, not confirmed, `contradicted` | −20, −30, −40, −50 |

  75 and over is `strong`, 50 and over `moderate`, the rest `weak`. A computed
  claim scores as its weakest input, and an approved statement as its weakest
  claim. A source that is not known to be primary loses nothing: an address
  cannot show that a source is second-hand.
- **Source dates** (`published`, `modified` on a citation): read from a page's
  JSON-LD, then its meta tags, then its `<time>` elements, by the built-in
  reader and the browser. Papers have their index's date. Future and malformed
  dates are dropped, and pages read by Firecrawl, Exa or Tavily have none. The
  analyzer sees the dates.
- **Stale conflicts** (`staleness`): when the two sides of a conflict rest on
  sources published 365 days or more apart, the audit names the older one as
  possibly outdated.

Long pages reach the model as excerpts. Up to 15% of each excerpt is kept for
the page's corrections, limitations and methods, after the best match for the
query, since such passages seldom share its words. They are recognised by
common headings and openings in English, Spanish, Portuguese, French, German
and Italian.

## Inspecting the audit

Every run keeps its claims, verdicts, quotes, blocked statements, and fetched
pages in `reports/<run>/<run>.json`, inspectable offline or in the browser:

```bash
drsh audit --latest
drsh audit --latest --claims unconfirmed
drsh audit --latest --sources unread
drsh list --blocked

# Or inspect any saved run from `drsh list`:
drsh audit "reports/example-run/example-run.json"
```

- **`drsh audit`** prints the **Answer**, **Not established** reasons, every
  **Claim** with verdict and quotes, **Sources** (`snippet only` / `never
  fetched`), **Revisited pages**, **Conflict follow-ups** (what was
  searched for each contradicted claim, and its status before and after), and
  **Further searches**.
- **`drsh serve`** opens the **Audit** view with claim/source filters, located
  quotes, computed figures, distinct backing sites (`source_clusters`), and
  one-click `--revisit`.
- **`.json` fields** store `analysis.claims`, `analysis.conclusions`,
  `analysis.recommendations`, `fact_check.verdicts`, `passages` (with
  `located`), `source_clusters`, `evidence_strength`, `staleness`, `citation_repairs`,
  `table`, and `pages`.

[`drsh verify`](usage.md#verify) looks for a finished run's quotes again, in the
saved text or with `--live` in the pages as they read now.

## Known limits

- **Source accuracy is not guaranteed.** `supported` means a fetched page or
  snippet states the claim and its quote was located in code — not that the
  source itself is right or corroborated. `source_clusters` counts distinct
  backing sites without changing verdicts. Quote matching gates `supported`
  verdicts and sweep overrides; quotes on other verdicts are checked only for
  audit display.
- **A claim can match its page while the report misses the point.** If a run
  reads only a summary instead of the primary paper, every claim can pass and
  still miss a key fact — as in the
  [GitHub Copilot run](https://drsh.app/examples/copilot-55-percent/), which
  missed that the
  [primary paper](https://demirermert.github.io/Papers/Demirer_AI_productivity.pdf)
  explicitly tested Copilot.
- **Model judgment can misfire.** Entailment and premise checks are model
  judgments that can both miss subtle errors and produce false alarms (as in
  the [GPT-4 bar exam run](https://drsh.app/examples/gpt4-bar-exam/)). On the
  30-case frozen checker replay (`deepseek/deepseek-v4.1-flash-1214`,
  [results](evaluation.md#results-fact-checker-replay-30-frozen-cases)), the
  checker scored 0/51 false accepts and 0/162 false rejects, but live runs
  exposed false alarms the small dev set did not show
  ([v0.87.0 20-run test](https://drsh.app/examples/fact-check-test/); see also
  the [v0.93.0 20-question cross-model eval](https://drsh.app/examples/cross-model-eval/)
  and the [10-run default-setup trial](https://drsh.app/examples/default-setup-trial/)
  on `openrouter/free`).
- **Evidence boundaries and prose outside `Answer`.** Retained search snippets
  (`snippet only`) can back `supported` claims when a scrape fails, whereas
  `never fetched` fallback URLs never enter the stored page set (`404`/`410`
  URLs are dropped). Clarifying passages in premise checks depend on analyzer
  `refs`. Outside a program-written `Answer`, code strips unfound linked quotes
  of six or more words (when pages were fetched) and citations to pages the run
  did not read, rather than re-checking every paraphrase. Follow-ups in `drsh ask` and `--mode instant` runs are not
  fact-checked.
