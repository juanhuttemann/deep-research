# How drsh fact-checks AI research

On every research run (`quick`, `standard` or `deep`), drsh runs a fact-check
before writing the report. The same configured model writes the analysis, checks
the claims, and writes the report in separate calls with their own
instructions; there is no separate checker model setting. With the default
`openrouter/free`, drsh selects from OpenRouter's live free models, so calls in
one run can be answered by different models. When the run retrieved pages—either
full scraped pages or retained search snippets (`snippet only` when a scrape
failed)—the model receives bounded excerpts of long entries and code verifies
exact quotes on `supported` verdicts against the stored page or snippet text.
When search is off, the model suggests URLs and drsh fetches them: `404` and
`410` pages are dropped, while other fetch failures keep the model's own
description marked `unverified` (`never fetched`). Only when neither pages nor
snippets were retrieved (for example when search is off or every search/scrape
fails, leaving only unretrieved model-suggested fallback marked `never fetched`)
is the stored page set empty: the check still examines that fallback material
for conflicts or gaps, but no claim can pass as `supported` and checked claims
end as `insufficient`. When the analyzer returns conclusions or recommendations,
drsh blocks any statement that fails either check and writes the `Answer`
section in code from what passed. Instant runs (`--mode instant`) skip the
fact-check and are marked `unchecked`. Every run's full audit stays in its
`.json` file.

What this looks like in practice shows up in the
[GPT-4 bar exam run](https://drsh.app/examples/gpt4-bar-exam/). That run is
an example of strict checking and its limits, not of drsh catching a factual mistake in the
sources: all 27 extracted claims passed against their cited pages, while two
conclusions were blocked because the first omitted the `90th-percentile`
figure and the author's first name from its cited claim text, and the second
omitted baseline claims it relied on. Both rewrites then dropped the
90th-percentile figure the question asked about. Changes after v0.69.0 pass the
cited source passages and first-name lookups to the check and ask rewrites to
keep the question's figures, while the saved sample keeps the original run.

## Steps in a fact-check

When the analyzer extracts claims, the driver splits the check into parallel
calls (up to eight before retries) and enforces deterministic code rules that
the model cannot override:

1. **Claims against their cited pages.** Checked claims are split into up to
   four parallel calls. Each call reads bounded excerpts of the pages a claim
   cites (up to 10,000 characters per cited page and 28,000 per call, or the
   full page when shorter) and returns a verdict and exact quotes from the
   page (recorded page-title metadata may back claims about the page's own
   title or publication identity, never substantive body findings). When
   accepting a `supported` verdict, code verifies that at least one quote is
   given and every quote appears in the stored text (or recorded title) of the
   fetched page it names (ignoring inline HTML formatting markup while keeping
   numeric superscript/subscript safety); if only quote matching fails, one
   re-check call asks the model to supply verbatim quotes from the cited
   excerpts or downgrade the verdict (for example to `partial` or
   `insufficient`).
   Governance then evaluates that replacement: it can recover `supported`
   with valid located quotes, adopt a downgraded verdict such as `partial`, or
   fall back to `insufficient` (`quote_not_located`) if `supported` still
   lacks located quotes or the re-check returns no replacement. Quotes attached
   to `partial`, `contradicted`,
   `disputed` or `insufficient` verdicts from the cited-page check do not
   gate those verdicts in governance, though export still checks every quote
   and records `located` in the audit. With no retrieved pages or snippets,
   nothing can pass as `supported`.
2. **Cross-source contradiction sweep.** When the run fetched pages, has
   checked claims and more than one finding, each fetched page is excerpted
   using the search terms of the checked claims that do not cite *that* page
   (so even if every page is cited by some claim, other claims can still be
   checked against it). When at least one fetched page matches terms from a
   non-citing claim, one parallel call scans bounded excerpts (up to 5,000
   characters per page and 48,000 total) to surface contradictions across
   sources; otherwise, the sweep call is skipped. A `contradicted` or
   `disputed` verdict from the sweep overrides a `supported` verdict only
   when code locates its quotes in the stored text of the named fetched pages
   and at least one located quote comes from a fetched page other than the
   page(s) the `supported` verdict already located its quotes on; unlocated or
   same-page sweep overrides are ignored.
3. **Computed figures settled in code.** Claims that state an arithmetic
   result (such as sums, shares, differences or growth rates) are settled by
   the program rather than the model. The computed result itself does not
   need to appear in any source: code re-evaluates the formula using only
   `supported` input claims whose exact input figure also appears in a located
   supporting quote (and in the input claim's text). The computed claim is
   then `supported` when its text states the program's result and units agree,
   `contradicted` when it states another figure or unit, and `insufficient` if
   the formula could not be computed—even when every input claim passed
   `supported`, if a supporting quote omitted its figure—or if the claim text
   does not state the computed result.
4. **Conclusions and recommendations against their premises.** Up to three
   parallel calls check whether each conclusion and recommendation follows
   from the claims it cites. Alongside each cited claim, the check sees
   length-capped passages from the analyzer's page references to clarify what
   a phrase refers to (without adding new findings), plus a quote of the name
   from the fetched pages when a conclusion uses a full name its cited claims
   leave out. Code approves a statement only when every cited claim is
   `supported` and the check confirms it follows.
5. **Missing-premise recovery, one repair pass, and conditional re-check.**
   Before repairing a statement blocked only because its inference did not
   follow from its cited claims (all of which are already `supported`), code
   looks for matching already-`supported` claims in the same run (never adding
   any claim not marked `supported`), attaches them, and re-checks the
   statement; if it still fails, its original claim list is restored. When a
   statement remains blocked and some claims passed, one repair call rewrites
   blocked statements from `supported` claims only; the prompt *asks* rewrites
   to keep figures the question asks about, primary source attributions, and
   explicit prerequisites when supported claims state them, though code does
   not verify every wording detail was retained. Code then prefilters the
   proposed revisions, blocking any that repeat an already-approved statement
   or introduce an unstated non-question figure. Only if at least one revision
   clears that prefilter does one re-check call judge those remaining
   revisions against the located quotes of their supported claims. Re-checked
   revisions that pass replace blocked originals in the report's `Answer`;
   blocked originals remain in the audit. When a blocked conclusion has no
   passing revision, `Answer` names the unanswered aspect(s) under `Not
   confirmed by the sources` and lists the verified `supported` facts behind
   them rather than dropping them silently.
6. **Report writing and quotation check.** Whenever the analysis contains
   claims, conclusions or recommendations, the program writes the `Answer`
   section from approved statements (or notes none stood and lists a few
   supported claims; statements made without any claims are all blocked). What
   the summarizer sees depends on claims: when claims exist, the checked
   decision replaces the analyzer's draft answer in the summarizer input
   (alongside the source findings, the analyzer's reading of the question and
   open gaps, while withholding unchecked conflict resolutions); when there are
   no claims (whether the analyzer wrote prose alone or statements with no
   claims), one fact-check call splits the prose into claims, quote validation
   filters its verdict lists, and the summarizer receives the analyzer's
   prose, findings and fact-check results. A checker reply in the older list
   shape, which marks a claim verified without a quote to locate, counts as
   unverified; the `.json` keeps the entry with the evidence the checker gave.
   Only when there are neither claims nor statements is `Answer` left to the
   summarizer. When the run fetched at least one page, code strips quotation
   marks from any linked quotation of six words or more that is not found in
   any fetched page (or the question); runs with no fetched pages skip this
   quotation check and are already reported unverified. If the check failed in
   part or whole while claims exist, or approved nothing when conclusions or
   recommendations were made, report confidence drops to `low`.

## What each verdict means

Every claim in the analysis receives one of these statuses:

| Verdict | Meaning |
| --- | --- |
| `supported` | Source material supports the whole claim within its scope with at least one quote and every cited quote located in code against the cited page or snippet, or—for a computed claim—code verified the arithmetic from `supported` input claims whose figures appeared in located supporting quotes. |
| `partial` | Source material supports only part of the claim, or a narrower scope than stated. |
| `contradicted` | Applicable source material states something incompatible, either in a cited page, the cross-source sweep or code arithmetic. |
| `disputed` | Relevant sources conflict and the material read cannot settle the claim. |
| `insufficient` | Available material cannot settle the claim, the run retrieved no pages or snippets (for claims citing unretrieved fallback findings), a computed claim lacked a `supported` input or a quoted input figure, or a verdict failed governance (`quote_not_located`, no verdict, conflicting verdicts). |

Claims with no qualifying source URL are marked `unsourced`: in a run that
retrieved pages or search snippets (`snippet only`), that includes claims
citing only `never fetched` fallback entries or unvisited URLs; in a run with
no retrieved pages or snippets at all, claims citing unretrieved fallback
findings remain checked and become `insufficient` instead, while claims citing
nothing remain `unsourced`. Conclusions and recommendations in structured runs
are recorded as either approved or blocked, with the recorded reason kept
beside them.

## Inspecting the audit

Every finished run keeps its claims, verdicts, quotes, blocked statements and
fetched pages in `reports/<run>/<run>.json`. You can inspect them offline or in
the browser:

```bash
drsh audit --latest
drsh audit --latest --claims unconfirmed
drsh audit --latest --sources unread
drsh list --blocked

# Or inspect any saved run from `drsh list` (set RUN_JSON to its Report path):
RUN_JSON="reports/example-run/example-run.json"
drsh audit "$RUN_JSON"
```

- **`drsh audit`** prints the **Answer**, what was **Not established** and why,
  every **Claim** with its verdict and quotes, **Sources** (marking any that
  were `snippet only` or `never fetched`), **Revisited pages** and **Further
  searches**.
- **`drsh serve`** opens the **Audit** view for any run, with filters for
  unconfirmed or supported claims and cited or unread sources, located quotes,
  computed figures, distinct sites behind each statement and a button to revisit
  a source in a later run.
- **`.json` fields** record `analysis.claims`, `analysis.conclusions`,
  `analysis.recommendations`, `fact_check.verdicts`, `passages` (with
  `located` status), `source_clusters` and `pages`.

## Known limits

- **Checks provenance and quote checks have scope limits.** For a non-computed
  claim, `supported` means a retrieved page or snippet states the claim and
  its quote was located in code, not that independent sources agree or that the
  source itself is right. For a computed claim, located quotes verify the
  input figures on the `supported` input claims rather than the derived
  result, which code calculates. Verdict enforcement requires quote matching
  only to accept
  `supported` verdicts and cross-source sweep overrides; when saving the
  `.json`, drsh still looks up quotes attached to `partial`, `contradicted`,
  `disputed` and `insufficient` verdicts and records `located`, so lookup
  failures on those verdicts can appear in the audit without changing the
  verdict. Code also skips the report-prose quotation check when no pages or
  snippets were retrieved. `source_clusters` records how many distinct sites
  back each claim, without changing verdicts.
- **A claim can match its source while the report still misses the point.**
  Because checking verifies claims against the pages drsh fetched, a report can
  pass every claim check and still miss a key fact if it relied on a summary
  page rather than the primary source. In the
  [GitHub Copilot run](https://drsh.app/examples/copilot-55-percent/), claims
  matched the fetched pages and the report gave `high` confidence, yet it
  concluded the 4,867-developer field study could not be tied to GitHub Copilot
  even though the
  [full primary paper](https://demirermert.github.io/Papers/Demirer_AI_productivity.pdf)
  explicitly states it tested Copilot.
- **Model judgment can still misfire.** Whether a passage supports a claim or
  whether premises justify a conclusion is a model judgment. Strict premise
  checks can produce false alarms when a cited claim leaves out a label or
  context, as in the
  [GPT-4 bar exam run](https://drsh.app/examples/gpt4-bar-exam/), and subtle
  errors can still slip past. On the 30-case frozen checker replay (3 repeats on
  `deepseek/deepseek-v4.1-flash-1214`, commit `c7ac95b`), 0/51 unsupported
  claims were wrongly accepted (17 unsupported claims × 3 runs), 0/162 supported
  claims were wrongly rejected, 1/3 blocked-conclusion revisions missed required
  premises, and 0 provider errors occurred
  ([full results and raw JSON](evaluation.md#results-fact-checker-replay-30-frozen-cases)).
  This is a small development set, some of it built from past failures, and is
  not a measure of general accuracy. Live runs had false alarms the frozen test
  set did not show
  ([20-run fact-check test](https://drsh.app/examples/fact-check-test/)); see
  the [10-run default-setup trial](evaluation.md#results-default-setup-trial-10-runs)
  for `openrouter/free`.
- **Passage context depends on analyzer references.** In the first inference
  check, clarifying passages come from the analyzer's `refs`; claims without
  `refs` are judged on their claim text alone, except for first-name lookup on
  cited pages.
- **Parallel checks and withholding the analyzer's draft answer require extracted claims.**
  Blocking statements and writing `Answer` in code apply whenever conclusions
  or recommendations exist (with no claims, every statement is blocked).
  However, parallel claim/inference calls and replacing the analyzer's draft
  answer with the checked decision in the summarizer input only happen when
  the analysis includes claims; with no claims, one checker call splits prose
  and the summarizer receives that prose alongside the filtered verdicts and
  findings (and writes `Answer` too when no statements exist).
- **Explanation prose is not re-verified claim by claim.** Outside a
  program-written `Answer` (and only when pages were fetched), code strips
  quotation marks from unfound linked quotations of six words or more, rather
  than verifying every paraphrase or non-`supported` verdict quote. Follow-up
  answers from `drsh ask` and runs with `--mode instant` are not fact-checked.
- **Retained search snippets can support claims, while `never fetched` entries cannot.**
  When a page fails to scrape and search returned a snippet (`snippet only`),
  drsh retains that snippet as retrieved evidence: a claim can pass as
  `supported` if its quote matches the stored snippet, even though the full
  page was not read. By contrast, `never fetched` entries (where neither a
  page nor a snippet was retrieved, such as model-suggested fallback URLs with
  search off whose fetch failed for reasons other than `404` or `410`—those are
  dropped) never enter the stored page set and cannot support a claim.
