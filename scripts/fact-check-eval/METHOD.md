# Fact-check measurement: method

Written and committed before any measured run. Changes made after the first
run are listed at the end, with the reason.

## What is measured

How often drsh's fact-check and a second model disagree about the same item:

- **Kept claims the reviewer does not find supported**: claims drsh marked
  `supported` that the reviewer answers `not_supported`.
- **Dropped claims the reviewer finds supported**: claims drsh marked
  `partial`, `contradicted`, `disputed`, `insufficient` or `unsourced` that the
  reviewer answers `supported`.

The same is counted for statements (conclusions and recommendations): approved
or rewritten ones the reviewer says do not follow, and blocked ones it says do.

The reviewer is an AI model, not a person, and can be wrong. These figures are
disagreement with the reviewer. They are not drsh's accuracy or a verified
error rate.

## Models and settings

| | |
| --- | --- |
| Measured | drsh 0.93.0, built from tag `v0.93.0` |
| Its model | `deepseek/deepseek-v4.1-flash-1214` on OpenRouter, every phase, drsh's default reasoning effort |
| Its command | `drsh --mode standard --clarify=off --silent --reports <dir> -p "<question>"` |
| Its configuration | [`drsh-config.yaml`](drsh-config.yaml) only: self-hosted SearXNG and Firecrawl, defaults for the rest |
| Reviewer | `google/gemini-4-neon` on OpenRouter, reasoning effort `medium`, 16000 output tokens at most |
| Reviewer's prompts | [`prompt-claim.md`](prompt-claim.md), [`prompt-statement.md`](prompt-statement.md) |
| Budget | $20 for runs and review together |

## Budget

Two things keep it:

1. **The API key's own limit.** The script takes only an OpenRouter key whose
   total credit limit is $20 or less and never resets, and asks OpenRouter for
   that limit before each step that spends. Past it OpenRouter refuses the key.
   The key is made for this measurement and used for nothing else.
2. **A meter in the script**, which stops sooner, at $19. Every paid request,
   drsh's and the reviewer's, goes through it. Before sending one it adds up
   what is spent, what is open, and a bound on this request's cost, and refuses
   it if the sum passes $19.

The bound is:

- prompt: one token for each byte of the request, which no tokenizer exceeds,
  plus 1024 for the chat template;
- output: the limit the request states, or the model's own when it states none,
  plus 1024, as an answer can be billed slightly past its limit;
- both at a price sent with the request as OpenRouter's `max_price`, which
  refuses dearer providers: per million tokens $1 and $4 for the measured
  model, above every provider listed on 2026-12-28, and $3 and $15 for the
  reviewer.

The bound is on disk before the request is sent, and is replaced by the cost
OpenRouter reports. One whose cost is never learned, as after an interruption,
stays counted in full. If a request ever costs more than its bound, nothing
more is sent, also after a restart.
No run starts with less than $3 left of the meter's $19.

drsh reaches the meter as it reaches the Pi extension's bridge, through its
`harness` and `upstream_endpoint` settings, so it does not take it for a local
model server. The meter changes nothing in a request but the maximum price.

## Questions

The 20 in [`questions.json`](questions.json): four each of single fact,
comparison, contested, numeric and recent. The difficulty is a guess made in
advance. None is replaced or dropped.

## Runs

- Each question is launched once, in order. That launch is final, whatever comes
  of it: a report marked incomplete, none at all (`no_report`), or an
  interruption of the script (`interrupted`, unless the run had already saved
  its report).
- After a launch that saves no report the script stops, for a person to look at
  the cause. Started again, it goes on with the next question.
- A run where `served_by` names any other model is reported and left out of the
  sample.

## Counts

- **Kept**: status `supported`. **Dropped**: every other status, by status.
- **Unchecked**: the check failed, gave no verdict, or had no page to check
  against. Not counted as dropped.
- **Computed**: claims that state the result of a calculation, which code
  decides. Counted, and not sampled.
- **Quote not found**: dropped claims the checker supported, where code did not
  find its quote on the page.
- **Rewritten**: a blocked statement with an approved revision. **Blocked**: one
  without.
- Runs with no claims are listed separately.

## Sample

Items of all runs are pooled and ordered by the SHA-256 of
`222|draw|<run>|<item>` (222 is the seed), and the first ones are taken:

| Pool | Taken |
| --- | --- |
| Kept claims | 100 |
| Dropped claims | all, up to 100 |
| Blocked statements and revisions of them | all, up to 100 |
| Statements approved as first written | 20 |

The approved statements are there so that the reviewer does not only see
statements drsh had doubts about. A claim that cites no page, or a page with no
saved text, cannot be reviewed; the results say how many there were.

## Review

- For a claim the reviewer gets the claim, its scope, and the title and full
  saved text of every page it cites. For a statement it gets the statement and
  the claims it rests on, and is asked to take them as true.
- It is not told drsh's verdict or reason, or the group an item is from. Each
  item is a separate request, in an order set by the seed, groups mixed.
- It answers `supported`, `not_supported` or `cant_tell`, with a reason and an
  exact quote. Code looks for the quote in the text it was given, by the rule
  drsh uses for its own checker's quotes.
- Every item has one answer. Only a request that brought no answer back is
  sent again. A reply that is not in the form asked for is counted as invalid.

Before the sample, the reviewer answers the labelled cases in
`internal/ui/testdata/checker`, put to it in the same way, and its score
against their labels is published beside the results. Left out are labels its
question does not fit: computed claims, and statements expected to be blocked
because a claim under them is false.

Seven claims are labelled false only because of a page they do not cite, while
the page they cite does state them. The reviewer sees cited pages only, so
`supported` is the right answer to its question. They are answered too, and
counted on their own (`contradicted_elsewhere`), outside the score.

## Rates

A rate is the disagreements divided by the answers that decide something:
`supported` or `not_supported` with a quote that was found. `cant_tell`,
quotes not found and invalid replies are counted beside it. Each rate has a 95%
Wilson interval.

Statements blocked because a claim under them failed get no rate: the reviewer
takes the claims as true, so it cannot confirm or dispute that. Its answers are
published.

Every disagreement is published with both reasons. None is settled by hand.

## Limits

- Two models can make the same mistake, which this does not show.
- The reviewer sees only the pages a claim cites. drsh may have dropped a claim
  because another page contradicts it, so dropped claims are also given by status.
- Claims from one run share pages and are not independent, so the true
  uncertainty is wider than the intervals.
- 20 questions, one model and one search setup do not stand for all use.
- It does not measure whether a report is complete, well written or uses good
  sources.

## Changes after the first run

None.
