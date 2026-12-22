# Architecture

## The pipeline

A run is four phases, in order, with one bounded follow-up round closing
research:

```
research → [follow-ups → follow-up research] → analyze → fact-check → [repair → fact-check] → summarize
```

Each agent method is a single model call. There are no multi-turn loops
inside an agent method. The fact-check is the one phase the Driver runs as
several calls at once (`ui/factcheck.go`): it is the longest call of a run,
and nearly all of it is the model reasoning through each claim in turn, so
its time grows with the claims it is given. Each finding shown to the
analyzer carries `[source.block]` passage tags (`tools.ExcerptNumbered`),
and each claim may record the tag(s) it drew from in `refs`. Claims are
clustered by shared cited pages into at most four support calls of six or
more, each given only the pages it cites at higher resolution (up to 10 KB
per page within a 28 KB batch budget, pinning each cited `[s.b]` block and
its immediate neighbors `[s.b-1]`/`[s.b+1]` via `tools.ExcerptWithRefs`).
In parallel, one cross-source contradiction sweep inspects uncited pages
excerpted exclusively by non-citing claims (with findings placed before
claims), and located `contradicted` or `disputed` verdicts from the sweep
override `supported` support verdicts (`applySweepContradictions`).
Recommendations and conclusions are judged in parallel against their
premises alone, up to four to a call and in at most three calls; figures
absent from both premises and the question remain a hard deterministic
block, while figures echoed from the question are flagged for explicit
audit in the inference prompt. If any claim judged `supported` fails strict
verbatim quote locating, the Driver makes one focused quote-rescue call for
just those claims and their cited pages (`d.rescueQuotes`) before the repair
pass. Concurrent fact-check calls share a `SiblingTracker` so a call queued
on a serializing server does not trip the silence timer while a sibling is
actively streaming. The repair pass's recheck pre-filters revisions with
invented figures before making one inference call.

The follow-up round is the Driver's. One call (`agent.FollowUps`, its own
short `follow_up_instructions`) reads the findings and names the searches
that would most improve the answer, and the Driver searches the first three
as extra sub-agents, each named by that call (a query given without a name
is its own name). The analysis then runs once, on everything found. The
searches used to come from a whole first analysis, replaced by a second
once their evidence was in, which put two full analyses on the critical
path of nine runs in ten; the call that only names the searches reasons a
tenth as long. A follow-up call that fails or names nothing leaves the
analysis to what the first round found, and with search refusing queries
it is not made. The round never repeats. It is the plan's to skip
(`Plan.NoFollowUps`, set from `follow_ups`/`--no-follow-ups` and toggled by
the terminal brief's `f` and the serve page's review alike), so a plan
written out, edited, checkpointed or replayed keeps it; skipped, no call is
made.

A follow-up may also read a page the run's pages link to, in place of a
search: an overview (a documentation index, a README) is often retrieved
while no search returns the page it points to. The readers keep each
page's links beside its text (`tools.PageLink`): the built-in reader from
the pruned HTML, whose text holds no link targets, and the others from the
Markdown or URLs their text spells out. The Driver ranks the unread ones
by the words of the question and plan (`ui/links.go`), offers the best 15
to the follow-up call outside the page excerpts, and reads only a URL it
offered, through `agent.PageReader` and the same direct read as
`--revisit` (SSRF checks, `--domains` at every redirect, scraper
fallback). Reads and searches share the three follow-ups, and a read page's
links are not followed: the round is one hop. Traces record the reads, so
replay and resume serve them; the history drops the links.

The report's shape is the plan's too (`Plan.Report`, an `agent.ReportSpec`
so the replay trace can carry it without importing `ui`). The Driver
appends a "Report shape" block, rendered from the format preset and its
overrides (`ui/report.go`), to the summarizer's input; for the standard
report the block is empty and the input is what it was. A page target
(`ReportSpec.Pages`) is turned into the explanation's word budget there, in
the program, not by the model (`ui/pages.go`): the report's own sections
with an empty explanation are laid out by the PDF code, and the pages they
leave are multiplied by the words a page of sample explanation holds, also
measured from the layout. `Driver.finish` counts the finished report's PDF
pages the same way (`ResearchResult.PDFPages`, the `.json`'s `pdf_pages`),
and `Summary.CutOff` keeps whether the provider cut the report off, the one
cause of a short report the program knows. The shape changes
only the summarizer's prose: the program-written answer, the quote check,
the key figures and the cited sources are the same in every format. The
report carries none of the pipeline's working (the fact-check's verdicts
and reasons, the suggested searches, the sources not cited): the `.json`
keeps it and the serve page's Audit shows it.

The fact-check establishes that a fetched page states a claim, not that
independent sources agree on it. `BuildMeta` therefore counts, with no model
call, the source clusters each claim and each approved unit rests on
(`ui/clusters.go`, the `.json`'s `source_clusters`). A cluster is what
`tools.SourceCluster` makes of a URL: its registrable domain (the public
suffix list), or the owner on a shared host (`github.com/<owner>`,
`medium.com/@<author>`). Two hosts are one cluster only where the URL proves
it, as `<owner>.github.io` does for `github.com/<owner>`; a blog on its own
domain and its author's repositories are two, since similar names prove
nothing. So the count is of distinct sites or owners, not of independent
ones. It is written after governance, for the Audit and the Pi extension to
show: no verdict, approval, confidence or prompt of the run depends on it, and
one authoritative source stays enough.

An instant run (`Plan.Instant`, from the `instant` depth, `--mode instant`)
ends differently:

```
research → answer
```

`ui.InstantPlan` derives lexical relevance terms from the question via
`tools.QuestionTerms` (NFC-normalized, filtering English stopwords and
interrogatives while preserving identifiers and non-English scripts) so
`SearchTools.Search` (with `tools.WithAnyTermMatch`) ranks by term share and
drops zero-overlap results without a planner call, while issuing a single
search query. During research the Driver drops fetched pages with zero
overlap against those terms (`tools.TermOverlap`) before claiming, counting or
citing them (preserving the read event for audit). After research it skips
`followUp`, fails cleanly before Answer if no relevant pages remain, and
composes a dedicated `answerPrompt` (plain `writeFindings` excerpts without
`[source.block]` tags, plan boilerplate or Summarize's word target) for one
call, `agent.Assistant.Answer` (`answerer_instructions`), whose prose is the
report. Defensive tag cleanup (`cleanAnswerText`) uses goldmark's AST to strip
any stray `[N.M]` or internal refs from prose while leaving code blocks,
inline code, inline links and resolved reference links/definitions intact
before the quote check runs. There is no analysis, fact-check, repair or summarize call, so
nothing governs the answer: its confidence is `unchecked`
(`ui.ConfidenceUnchecked`), its report opens with a note saying so, and
`ResearchResult.Instant` and the export's `instant` mark it. The quote check
is the program's and still runs on it. A one-sub-topic instant plan is made
without the planner (`ui.InstantPlan`, the question searched as asked) and
is never put on review: `ui.Run` skips the brief and the page launches it
without its clarify and plan steps. The bit is the plan's, so a plan file, a
checkpoint and a trace carry it, and a resume or replay of an instant run
ends in the answer call when relevant pages remain (or stops with an error
before Answer if overlap filtering leaves none). Instant is a depth tier (`ui.ModeInstant`) and not quick made faster:
quick is a checked run, and a run is instant only when it was started at
the instant tier; a saved plan, checkpoint or trace says so in its own bit,
never through its tier's name. The settings the tier implies
(`Option.Implies` on the depth's instant option) are applied by each
surface from that one table, over every other value: `RunSettings.WithImplied`
for the flags and the config, `/mode instant` and the page's depth control for the start
screens. On review (the brief's `d`, the page's review) `ApplyToPlan`
turns the plan instant, every option at its least, keeping the plan it
replaced in `Plan.Before`; another depth puts that plan back at that depth
(`fromInstant`), checked. `Before` travels through the page's JSON round
trip and is never run: an instant plan is launched through
`Plan.Instantly`; `ui.Run`
refuses an instant plan at launch with search off (`Options.SearchOff`),
since the brief can choose it after the CLI's check. With search off
the CLI refuses it, since the model would write the findings it answers
from.

Before the plan, a run someone can answer (the terminal, or a
`--clarify-only` caller such as the serve page) asks the clarifier
(`agent.Assistant.Clarify`, one call) what the question leaves open. With
web search on, that call carries the question's own search results
(`impl.questionLeads`, the plan's search below, made first): asked from
memory, a clarifier offered only the senses of a name it knew before its
cutoff. Its
questions are put to the reader by `ui.Run` (the picker on the terminal,
radio groups on the page from the `clarify` event) and the answers
(`agent.Clarification`, aliased in `ui`) go on the plan beside the
questions (`Plan.Clarifications`, `Plan.Questions`). The planner gets them
as its own argument, never folded into the question, which the report
still prints under its title (the planner's `Outline.Title`, carried on
`Plan.Title` into `ResearchResult.Title`; `ui.ReportTitle` falls back to the
question for a run with none); the Driver appends them to the question it composes into the
analysis, follow-up, repair and summarizer prompts (`statedQuestion`), and
never into the fact-check's. With none, every prompt is what it was. A
brief that asks the questions again returns to `ui.Run`, which makes the
new plan: the brief's key loop calls no model. A run with no one to ask
makes no call.

A refinement (`p` in the brief, the page's and Pi's review, `--refine`) is one
more planner call, made by `ui.Run` too (`Options.refined`): `agent.Breadth`
carries the plan under review as `Draft`, and `impl.Plan` then asks for that
plan changed, in which a sub-topic left alone is only its id and is copied
from the draft in code. The change is a `Clarification` with no question, the
last of the reading, so whatever carries the answers carries it. The planner
reads the reading last, after the search results: before them, their closing
instruction to plan from what they name outweighed it.

`ui.Driver` is the only thing that sequences the pipeline: it plans the
sub-topics, fans them out as parallel sub-agents, and composes the prompt for
each phase. One thing goes on every call below it: `agent` opens each
prompt with today's date (`impl.dated`, in `callWith`), since a model
otherwise takes its training cutoff for the present and doubts anything
newer. Today's date does not tell it what changed since then, so with web
search on, the plan call also carries two searches of the question
(`impl.planLeadsBlock`, `tools.SearchTools.Leads`): as asked, and with
"archived deprecated discontinued" added, up to eight titles and snippets
each and no page fetched, with what GitHub says of each repository among
them (`tools.GitHubClient.Repo`: archived, last push). The planner must
first give each option's status as `options` beside `subtopics`, judged
from those results and the date, then plan only on the current ones; the
decision is the model's, and nothing in code removes a sub-topic. Shown
the results with only an instruction to leave out what they showed
archived, a planner at low effort still planned an archived project in six
plans of eight; made to write the judgement first, in none of eight. The
searches sit inside `Plan`, as `ResearchDetail`'s does, before the one
model call, unless the clarifier made them first, and with the GitHub
lookups they are bounded to 20 seconds; they are cached per question and
source list, so a plan after the clarifier's call in the same process and
the brief's replans reuse them (a `--clarify-only` process's results end
with it). GitHub is asked only at the plan, once per set of results. If
both searches fail, the plan is made from memory as before. A trace records the plan, not the results
it was made from, so a replay cannot show why a plan chose what it did.
The planner is given a breadth (`agent.Breadth`): by default a
ceiling, the depth tier's sub-topic count. Under it the planner first
judges the question's scope (`agent.Outline.Scope`): `narrow` (one thing
about one subject, one or two sub-topics), `multi-part` (one per part) or
`comparison` (one per alternative, and one for the criteria only if they
need research). Told only "as few as needed" it filled the ceiling for
nearly every question; a label it must choose first gives it a decision,
and the Driver a rule: a narrow plan runs two sub-topics at most whatever
it wrote (`ui.scopeCap`), and the plan carries the scope for the brief and
the page's review to show. `sub_topics`/`--topics` asks for an exact count
instead, and no scope applies. Code cuts a plan to the ceiling either way, and the run's source
budget follows the sub-topics the plan has. The planner writes, for each sub-topic and in the question's
language, a keyword search query and the terms a relevant page must mention.
It also returns the question with its typos fixed (`agent.Outline.Question`);
`agent` takes it only when it keeps every word (case, hyphens and
punctuation aside) and spells each one at most a few letters differently, and the
`Plan` then carries the fix as its question and the original as `asked`.
A sub-agent searches the planner's query first; if that does not fill the
branch's source budget, it falls back to the research question plus its own
facet. Both searches rank results by the branch's terms, and results that
mention none of them are reported off-topic and never fetched. A plan without
query or terms (the planner's fallback) searches the anchored question and
keeps the engines' order.

A search that fails, or answers with nothing on the subject, is followed
inside the same `ResearchDetail` by URLs the model suggests
(`agent/pages.go`): one call with `search_instructions`, its URLs fetched by
`tools.SearchTools.Read` within the branch's budget, the source list and
`Skip`, never with the model's text as a snippet, so a URL that does not
load is dropped. With no scraper (`scraper: none`, or Exa and Tavily, which
bring their own text) they are fetched by the built-in reader
(`SearchTools.Named`), since a snippet-only search keeps nothing of a URL
with no snippet. The method still makes one model call. The pages come back
even when none loaded, since each was announced as its fetch began, with
the search's error on `ResearchDetail.SearchErr`; the Driver counts that
search as failed when nothing usable came back (`noteSearch`). With search
off the same call suggests every query's URLs and a reader
(`tools.NewReader`, the scraper with no engine) fetches them; there, a page
that cannot be fetched for a reason other than a `404` or `410` keeps the
model's description, `unverified`, as every such finding was before pages
were fetched. When a search leaves such pages (fetched, not loaded, and not
gone), the Driver asks once more (`ui.replaceUnread`, through the optional
`agent.Replacer` that the live assistant, the replay recorder, player and
resumer implement): one call names the unread pages and their codes and
asks for readable pages with the same evidence, and only those that load
come back. The Driver puts them after the search's read pages and before
its unverified ones, so the budget goes to what was read first, and asks
nothing when the read pages already fill what is left of the budget. A
site that turned the reader away (`tools.Refused`: `401`, `403`, `429`,
`451` or a bot check) is remembered for the run and named to every later
suggestion as one to prefer others to; a page on it is still fetched, since
a walled article's site can serve its abstract. A status from the scraping
service itself (a rejected Firecrawl key) is coded `scraper_<status>` and
is no word on the site. A trace records a replacement as a search with
`replaces` set, apart from the query's own; a resume passes the signals it
serves to the live assistant (`NoteSignals`), so it knows the refusing
sites too.
The built-in reader writes a page as Markdown through
html-to-markdown, after pruning what is not the page's text
(`tools.extractHTML`).
For PDFs (`application/pdf` or `%PDF-`-prefixed `application/octet-stream`,
up to 20 MiB), `DirectClient` downloads the bytes under its address checks
and `--domains` redirect scope (`tools.holdToDomains`), then parses them with
LiteParse (`tools.LiteParse`, `DirectClient.Docs`, tagged
`tools.ReaderLiteParse`) when `liteparse_path` is set, or otherwise with the
built-in pure-Go parser (`tools.DirectPDF` backed by the hardened
`internal/tools/pdf` package, `DirectClient.BuiltinPDF`, tagged
`tools.ReaderDirectPDF`, capped at 50 pages and 30s with context cancellation
and panic recovery). Neither PDF reader uses `DirectReader`, so the pinned
HTML output and `--revisit`'s `direct/3` comparisons are untouched; a revisit's
built-in reader (`SearchTools.directReader`) wires LiteParse when configured
and `BuiltinPDF` by default, so PDFs are fetched directly under dial-time SSRF
and hop-by-hop `--domains` checks. A hosted scraper follows redirects itself,
so `SearchTools.body` checks the final URL it reports (`tools.checkFinalURL`),
as a revisit's fallback does.
An HTML page whose markup and data both read empty goes, when
`browser_path` is set, to `tools.Browser` (`DirectClient.Browser`,
`internal/tools/browser.go`), tagged `tools.ReaderBrowser` (`browser/1`).
Each read starts its own headless browser with a temporary profile, drives
it over the DevTools protocol (`cdp.go`, on the hand-written WebSocket
client in `websocket.go`: no browser library is linked), and kills its
process tree afterwards (`procTree`, as for `lit`), in what is left of the reader's timeout after
the HTML fetch (`DirectClient.render`; none below `minRenderTime`). The
browser opens no connection for the page: `requestPatterns` pause every
request at the Request stage, and `browserNav.vet` checks it
(`checkScrapeTarget`, the domain list for documents) and has drsh fetch it
(`fulfil`, `fetchPaused` in `browser_fetch.go`, over `newPageClient`: a
per-read cookie jar, redirects not followed, `Browser.transport` dialling
through `dialPublicPage`), then hands the answer back with
`Fetch.fulfillRequest`. The address is judged at the dial, so neither a
browser policy routing a destination past the proxy (`ProxyOverrideRules`)
nor the browser's own resolver answering differently (split-horizon DNS)
reaches a private address. A redirect goes back as it came, and the
browser's request for its target is paused and vetted in turn; a
main-frame document with a status other than 200 or a redirect fails the
read as an `httpError`. Images, media and fonts are failed unfetched
(`textless`). A dedicated worker's requests are paused by the page's Fetch
(a worker target has none), except the script of a worker it starts in
turn, which only a Fetch enabled on the browser's own session pauses
(`browserSession`). What the browser still sends itself (time and
update checks, sign-in and search services; the switches in `browserArgs`
stop only some of it) goes to `--proxy-server`, a proxy for that read alone
(`browser_proxy.go`) that answers its check page and refuses everything else
without connecting; preloading, which
connects without a request, is off in the profile (`profilePrefs`), and
since a policy (`NetworkPredictionOptions`) outranks the profile,
`preloadOff` reads `net.network_prediction_options` in effect from
`chrome://prefs-internals` after the proxy check, still in the check phase,
and renders only when it is 2 (never); any other value or an unreadable
page is `errPreloading`. A
browser policy (`ProxySettings`) outranks `--proxy-server`, so the tab,
already held (`holdFrame`) before it loads anything, first loads
`pageProxy.CheckURL`, an `.invalid` host named by a random id, which the
proxy answers with a separate random secret that is in no request, and
renders only if the page shows the secret (`proxyCheck.prove`; otherwise
`errProxyBypassed`), so a proxy that echoes the URL in an error page
proves nothing. While `browserNav.checking`, the check URL is the only
request continued; every other, a portal's redirect included, is failed.
Its commit and load never count as the page's (`handleEvent`). What Fetch cannot pause is removed before page code runs
(`noSockets`, by `Page.addScriptToEvaluateOnNewDocument` in the page and
each frame target, by `Runtime.evaluate` in a paused worker): WebSocket,
WebTransport, WebRTC, SharedWorker and `navigator.serviceWorker`, since
`Network.setBlockedURLs` does not stop WebSockets. A shared or service
worker target ends the read (`errUnheldWorker`). Frames the browser starts in
targets of their own are auto-attached paused (`Target.setAutoAttach`,
`attachChild`) and get the same vetting before they run, recursively. The
final `location.href` is checked again. The page is taken once it has
loaded, no `awaited` request (document, script, XHR, fetch, preflight) is
being fetched (`browserNav.pending`; a poll that finds one starts the
comparison over), and its text, read by `readMarkup`, is the same at two
polls in a row; a main-frame navigation (`Page.frameNavigated`) starts that over. A failure is
`errEmptyScrape` with the reason in the search's log (`logScrape`; the
tools' logger reaches it through `SearchTools.scrapeLog`); a refusal or an
error status keeps its own code. The tests drive a fake DevTools endpoint and a fake browser
process, never a real browser.

A run given `--domains` checks its sites first, before the plan
(`ui.Options.checkSources`, through the optional `agent.SourceScoper` the
live assistant and the replay recorder and resumer implement). Each site is
searched on its own and its first page read (`tools.SearchTools.CheckDomains`).
The ones that pass are handed to the search (`SearchTools.Domains`): Exa and
Tavily filter by them natively (`tools.DomainSearcher`), SearXNG gets
`site:` operators in the query, as does Brave, split across searches when
they pass its 600-character limit, and `SearchTools.Search` drops any result
from elsewhere before ranking, because an engine may ignore the operator.
A list where nothing passes ends the run before the planner's model call.

A page that several searches return is one source, counted and cited once;
the queries that found it are kept on it. Once a page is cited with its full
text, later searches do not fetch it again and spend their budget on other
pages (`tools.SearchTools.Skip`); a page only judged off-topic, cited from its
snippet, or fetched past a branch's budget is still fetched by a search it
suits. "The same page" is `tools.CanonicalURL`: scheme and host case, a
trailing slash, the fragment and a default port (80, 443) do not make a
second source; any other port does. Each phase's prompt caps a source at
1500 characters, and what fills them is the page's passages that match those
queries (`tools.ExcerptFor`), not its opening, which on a documentation site is
navigation and a cookie dialog. Each passage carries its section context,
the heading above it and the section's opening sentence, inside the same
budget, so its scope survives the cut. Oversized multi-line blocks also
compete by their best matching line, using the same page-level term weights.
A Markdown table is also scored as the excerpt would show it, its header
and the rows that mention a query word, the length penalty charged on those
lines alone, so a table naming each subject asked for, a row each, is not
outranked by a shorter sentence naming some of them; a table whose rows
name nothing asked for scores nothing by this. A row answers by a query
word that tells rows apart (in no more than half of them) and weighs at
least half the weightiest such word, so a word every row shares does not
make every row an answer, and a subject named in one word answers like one
named in two. A table that fits the budget
is also shown that way, its header and answering rows with `| … |` for the
rows left out, so two tables of the same subjects both fit; and a table
takes its heading's score when that is higher, so a claim naming "Table 3"
is shown Table 3's rows, not only its heading.
Equal-tier ties favor the passage answering more queries, so metadata cannot
exclude an entire table needed by several claims. Their compact matching lines are budgeted
beside other passages before spare space is filled, retaining headers and
section context. A single overlong line still uses a conservative prefix.

The analysis is a decision, not only prose: its reading of the question,
atomic claims (each with the option and criterion it is about, its scope and
its sources), conclusions (the answer's statements) and, for a choice,
conditional recommendations, each naming the claims it rests on, and
resolved conflicts. Conclusions (k1, k2, ...) and recommendations (r1,
r2, ...) are governed alike; "recommendation" below means either. The Driver holds it to the run in code
(`internal/ui/decision.go`):

- `checkAnalysis`: a claim keeps only sources that are pages the run
  fetched (one left with none is `unsourced`), and claim IDs are unique.
- `govern`: the fact-check returns one verdict per claim ID (`supported`,
  `partial`, `contradicted`, `disputed`, `insufficient`). A claim with no
  verdict, several, or one for an ID it does not have is `insufficient`; a
  `supported` verdict must quote contiguous passages that `locate` finds, every
  one, in the cited pages' stored text (a quote that starts or stops inside
  a word or a number of the page is not found: "costs 1" is not in "costs
  1,000", see `ui/edges.go`), and with search off (no fetched page)
  nothing is supported. A recommendation is approved only when every
  claim it names is supported and the fact-check judges (by its ID, r1,
  r2, ...) that it follows from them; otherwise it is kept, `blocked`, for
  audit, and the answer names it as not established with the claim that
  failed. Before retrying an unreadable reply, the Go fact-check parser can
  repair a prematurely closed verdict list followed by a square bracket at
  the start of the next verdict. It verifies the boundary with a JSON decoder
  and accepts the repair only when the entire reply decodes. The usual ID
  and evidence checks still apply. A fact-check that did not run approves
  nothing. If a call with claims returns no verdicts or inferences, the
  Driver retries it once. Two empty replies mark the check as unavailable.
- The repair pass: when a recommendation is blocked and some claims passed,
  one analyzer call revises the blocked ones from the supported claims only
  (`repairPrompt`), shown the approved ones so it does not restate them; code drops a revision that cites any other claim
  (`acceptRevisions`) and keeps only the first valid replacement per blocked
  ID; one fact-check call judges whether each revision follows from the
  claims it names, given those claims as premises and no pages: their
  verdicts are already in. A revision that only repeats an approved unit of
  its kind is blocked as `duplicate of approved <id>` (`duplicateOf`), before
  that call or, between two revisions, after it: the same text, or no other
  claim and no word or figure the approved one lacks. An approved revision
  takes its original's place in the answer, and a duplicate leaves it to the
  unit it repeats; the original stays, blocked. The answer does not name an
  option as not confirmed when it recommends that option above.
- What the fact-check sees: each page excerpted by the claims under check,
  those citing it first, then the others (`tools.ExcerptFor`), so a
  contradiction on a page a claim does not cite reaches the check; and each
  recommendation followed by the text of the claims it names, judged first
  and against those alone. `make eval-replay` measures both on frozen
  analyses (`internal/ui/testdata/checker`); see [evaluation](evaluation.md).

What this guarantees, and what it does not: the report's answer section is
written by the program from what passed, so no statement the check blocked
is stated there, and every claim it stands on quotes a passage that is in a
page the run fetched. Whether a passage supports a claim, and whether claims
justify a statement, are the checking model's judgements. The explanation
the summarizer writes below the answer is model prose held mostly by its
instructions: it is given nothing but checked material, and told never to
assert what was not established. A supported claim on the side of a
conflict the approved answer was decided against (the conflict names a
claim an approved statement rests on, and this one, which none does) is
given apart from the facts to state, as true of what a source says and
never to be stated as fact. One thing in it is held in code, its
quotations of sources (`ui/quotes.go`): a double-quoted passage of six
words or more with a link in its sentence that is in no fetched page, nor
in the question, loses its quotation marks and keeps its words, as does
the executive summary taken from it. A quote must begin and end where the
page's words do, so "size is 10" is not found in "size is 100". An elision
(its pieces on one page, in order), a bracketed letter, a capital the
sentence needed, trailing punctuation, either quotation mark nested inside,
bold and links are accepted, as a reader accepts them; a quote containing
code is compared with code kept as written on both sides, and with its
quotation marks as written in its prose too (a page that lost its
backticks shows its code as prose); quotation marks in code and in link
titles are left alone. Words that would open a block once their marks are
gone ("1. Install …" at a line's start) are escaped. Only the
summarizer's text is checked, after the program has put its answer at the
top. The analysis's own wording
is not a source: quoted beside a link, it reads as the source's words. The
check narrows what reaches the reader as a source's words, and does not
prove the rest: a quotation under six words, one with no link in its
sentence, one after a lone quotation mark on its line (an inch mark, the
close of a quote begun on the line above, which pairs with its opening
mark), one cut inside a number at its separator ("costs 1" from "costs
1,000", a comma that also parts a list's items), or one that matches a page only once Markdown is read as prose
(code quoted without its backticks) is left as the summarizer wrote it.
The run's confidence is the analyzer's own rating of how well its
conclusions and recommendations answer the question asked and how well the
evidence supports them (the prompt defines high, medium and low): a rating
of the answer's adequacy, not a probability that everything printed is
true. It is made before the check, so it is lowered to low when the check
did not run, left a share of the claims unchecked, or approved none of the
answer's statements, whether the report was written or the run fell back
to the checked decision.
- Computed figures are the program's: the analyzer marks a numeric claim
  with `value` and `unit`, names operations over claim IDs
  (`computations`) and series to draw (`charts`), and never states the
  arithmetic itself. `ui/compute.go` evaluates them with `compute` twice.
  Before the check it uses the stated values alone, so every claim call is
  shown what they add up to. After the check (`settleFigures`, in `govern`
  before the units are blocked) only supported inputs count, and only when
  the value is a whole number token in a located passage the claim was
  supported on. A claim with `computed` is left out of the fact-check and
  decided against its computation: supported at its own precision,
  contradicted otherwise, insufficient when an input failed. A computation
  whose result is one of its input claims by construction (the quarters
  summed after the last was derived from the year's total) is refused as
  checking nothing: `echo` redoes it exactly with each input claim nudged
  by one, and a result that moves one for one with a single input and not
  at all with the others is that input restated. It is asked only of
  computations made of sums, differences and means throughout: being
  linear, a nudge moves them by each input's coefficient at any values, so
  the test is an identity; a product or ratio moves by a value-dependent
  amount (product(0, 1) would look like its first input). A
  recommendation or conclusion that states a number none of its claims
  states (in their text, option, criterion or scope) is blocked in
  `blockUnits`: its words are printed as the answer, and the inference
  check only asks whether it follows, so arithmetic done in a statement's
  own words would reach the answer unchecked. The idiom "24/7" (or
  "24/7/365") is no number, and a claim writing an English number word
  from "two" to "twenty", or a tens word to "ninety", states its digit
  (`compute.Unstated`); a signed figure ("-1") is not stated by its
  unsigned value. Charts are the program's to
  draw when the numbers are there: `autoCharts` groups the claims with a
  value by criterion and unit and draws the groups the analyzer did not
  chart (a line from three years up, else bars; see `figureGroups`), and `inferValues` gives a claim with no value the
  one number its text states (years and its scope's numbers aside), so a
  model that skips the value fields does not leave a run with no figures.
  Charts are drawn (`drawCharts`, `ui/charts.go`) after the recommendations
  and conclusions are approved or blocked, and again when the repair pass
  approves one: which side of a conflict lost, and is left out, is read from
  what the approved ones rest on. Point labels are settled there and saved
  with the chart, so the drawing, the table and the Audit agree. A chart's
  file name digests its drawing, so a reshape of a run an older version drew
  names its charts anew.
  The Markdown and PDF reports cite no ID: `ui/names.go` names each
  claim by its subject (or year, or own words), each computation by its
  label and each of the checker's "finding N" by that source's title,
  wherever the report prints a formula, an input, a reason or a fact-check
  note; the IDs stay in the `.json`, for the audit and tools.
  The PDF writer (`ui/pdf.go`, `pdf_layout.go`, `pdf_chart.go`) uses no PDF
  library: text is drawn in the standard Type1 fonts, and a rune they
  lack from an embedded font subset (`ui/pdf_ttf.go` reads OpenType fonts
  and subsets glyf outlines; `ui/pdf_cff.go` subsets CFF outlines into a
  CID-keyed CFF, following each kept glyph's charstring to keep only the
  subroutines it calls; `ui/pdf_fonts.go` holds the process-wide fallback
  list: the bundled Liberation faces, `pdf_font` (each face of a
  collection), which `cli.LoadDeps` hands over with `ui.SetPDFFonts`, then
  the system's fonts, scanned once and lazily). A CJK rune is drawn from
  the face of the report's region (`ui/pdf_cjk.go`: the region read from
  the report's text, a face's from its PostScript name) within the tier
  that has it; since the list is the process's, `buildReportPDF` builds
  one report at a time. Glyph IDs are kept as the
  PDF's CIDs (a TrueType subset keeps the font's numbering, a CFF subset's
  charset maps each glyph to its original number), so a content stream
  never depends on the subset.
  Lines are wrapped in logical order and each finished line holding
  right-to-left text is put in display order (`ui/pdf_bidi.go`: directions
  from `golang.org/x/text/unicode/bidi`, levels rebuilt and reversed per
  UAX #9 L2); Arabic letters are joined before a piece is measured
  (`ui/pdf_arabic.go`, with the GSUB forms and `rlig` ligatures
  `ui/pdf_gsub.go` reads, honouring IgnoreMarks, or the Presentation
  Forms). Glyphs stand in display order with a per-glyph `/ToUnicode`.
  Extractors (pdf.js, MuPDF) reverse right-to-left text only within one
  string and give strings in content-stream order, so each right-to-left
  stretch is drawn as one string, the strings in logical order: the
  stretch's spaces and punctuation come from the face of its letters, a
  space's advance corrected to the measured one with `TJ`, while a bracket
  (MuPDF mirrors it, pdf.js does not) and a space at a stretch's edge
  (MuPDF drops it) are strings of their own. A glyph standing for two texts
  (lam-alef as "لا", or as lam with the alef after a vowel mark) is drawn
  from a second font resource of the same face (`ttFont.variant`), with its
  own `/ToUnicode`; aliased character IDs are not used, since pdf.js gives
  a CID past the face's glyph count no width. `/ActualText` marks no line:
  pdf.js ignores it and MuPDF dropped the text it covered. pdf.js skips a
  glyph whose text begins with a space and adds a space back only between
  glyphs that follow on rightwards, while the line's strings step left
  where its direction changes, so it lost the spaces there. A space after a
  number or a Latin word is carried by that word (`carrySpaces`): the word
  is drawn from the fallback face at the measured widths, and its last
  glyph copies out with the space after it, which is not drawn. Any other
  space drawn alone copies out as U+200B and a space (`edgeSpace`), which
  pdf.js keeps, inside an `/ActualText` of a plain space, which MuPDF
  copies instead. A string whose
  first glyph is a combining mark (a stretch's word-final vowel, first in
  display order) opens with a blank glyph of no advance that copies out as
  U+200F (`withRTLLead`): MuPDF places a mark where the glyph drawn before
  it ends, with that glyph's direction, and without it moved the vowel to
  the start of the line. pdf.js skips that glyph, and still cuts such a
  vowel off: a glyph whose text has a nonspacing mark sets no position,
  so the next one is compared with the previous string's end.
  Indic text (`ui/pdf_indic.go`) is shaped by
  `github.com/go-text/typesetting`, a pure-Go port of HarfBuzz: its fonts
  need contextual lookups `pdf_gsub.go` does not read. A shaped syllable's
  glyphs match its characters neither in order nor in number, so each
  syllable is embedded as one glyph composed of them (`ui/pdf_made.go`: a
  composite glyph in a TrueType subset, a charstring in a CFF one), numbered
  after the face's own and mapped by `/ToUnicode` to the syllable as
  written. The layout, which measures one ref per glyph, needs no notion of
  marks or offsets, and a word wider than its line is cut between
  syllables.
  Hebrew points and Arabic vowel marks (`ui/pdf_marks.go`) are placed the
  same way: a letter and its marks become one composed glyph. A Hebrew
  letter with its points is shaped on its own, since Hebrew does not join.
  Arabic marks are placed from the face's GPOS `mark`/`mkmk` lookups
  (mark-to-base, mark-to-ligature, mark-to-mark, read through go-text's
  parsed tables) on the joined forms `pdf_arabic.go` chose, with each run
  of marks' glyphs in HarfBuzz's order (shadda before its vowel, which the
  text has after it), each ref keeping the character it copies out as. A
  face with no
  mark positioning for the script has each mark centred over its letter.
  The composed glyph copies out as the letter alone, and each mark as a
  blank glyph of its own with no advance, so the glyphs, advances and
  text readers see are unchanged: pdf.js counts any glyph whose text
  holds a nonspacing mark as having no width.
  The report's "Key figures" section (the valid figures, but for one the
  approved answer was decided against, `Computation.Omitted`, and the charts;
  formulas, inputs and failures are the `.json`'s and the Audit's), the
  chart SVGs (named by their content
  digest) and the PDF's vector charts are written from the governed
  analysis. The PDF and the serve page draw or show only the charts the
  run's own list names, never a file a report links to. What this
  guarantees is the arithmetic and that each input is a figure a fetched
  page writes; that the figure means what the claim says (the period, the
  unit, the population) is still the checker's judgement. A token such as
  "61,200" reads as 61200 or 61.2, since nothing in a passage says which
  convention it uses; the checker judges which one the claim means. A run
  of digits that is no valid number in either convention is read as table
  cells run together ("2,866,1182,834,4721" as 2,866,118 and 2,834,472),
  split where a group passes three digits, but only when the split gives
  two or more whole comma-grouped numbers: a typo ("1,000,0001") reads as
  nothing.
- The summarizer gets only the checked decision: approved and blocked
  recommendations, claims by status, gaps and sources; not the analyzer's
  answer prose. The report's `## Answer` section is rendered from the
  approved recommendations in the analyzer's own words, or says none
  passed. When the evidence approved nothing (not when the check did not run
  or had no pages), it then lists up to six supported claims
  (`supportedFacts`), taken in turn from each option, or each criterion when
  no claim names an option. Claims named in a conflict are left out, since
  with nothing approved no side of it is known to hold, and so is a claim
  worded as a blocked statement is. A report that cannot be written falls back to that section,
  not to the prose.

The `agent` package knows how to talk to one model and how to parse what
comes back. It never decides what to ask or in what order.

## Cost and spending caps

A run's estimated cost is priced in the agent and resolved outside it. `cli`
looks the configured endpoint and model up in the provider catalog
(`catalog.Price` on `catalog.Cached`, never the network) and puts the price
on `agent.Config.Pricing`; zero is unknown (a custom endpoint, a model
listed at 0), and every surface then shows no cost rather than $0.00. For
provider claude it is the API's price even on the subscription. The agent
never imports `catalog`. `impl.addUsage` prices each attempt as it is
counted, at the price of the transport that served that attempt
(`pricingFor`): `admittedAttempt` gives each attempt a marker in its
context (`withTransport`), which `claudeCode.run` sets when it sends the
attempt to the API key, so a subscription call that ends after another call
moved the run to the key stays unpriced. `claudeCode.run` checks the cap
again before that fallback request. Each attempt's cost goes to its stage
(`StageStats.CostUSD`). `Spending()` (an optional method, forwarded by the replay
wrappers) reports the total. The UI puts the figure on the `Token` events
it emits per call and on the `Report` event; the Driver stamps it on the
result, and from there on the `.json` and the history.

OpenCode Go has no fixed catalog price. `impl.addUsage` instead reads
the native OpenAI completion or final stream usage retained in the
framework's `Response.RawRepresentation`. `openCodeCost` takes the USD
charge only when the billing source is `balance`, for both the legacy
Go and Console inference endpoints. The per-attempt cost then flows
through the same stage totals and caps. `Spending.CostNote` tells each
surface that Go's cap depends on returned billing fields.

A run made in steps (clarify, plan, run: how serve and `--plan-only` run
it) is one run to the counters: `ui.Run` hands what the earlier steps cost
(`Options.handedCost`, already carried into the Plan stage) to the
assistant's `CarrySpending` before its first call, so the cap, the token
total and the cost start from it. The cost carried is the `CostUSD` those
steps recorded, never their tokens priced again at this step's transport.

The caps (`agent.Budget`: `max_tokens`, `max_cost_usd`, or the run's flags
through `SetBudget`) are enforced before every attempt, a retry's included,
twice: in `callWith`, and in `admittedAttempt` once the model limit has
admitted the attempt, since calls queued behind the one that crossed the
cap all passed the first check. A refused attempt releases its slot as
`limit.Unsent` and returns `ErrBudgetExceeded` without asking the provider,
and `callWith` does not retry it. An attempt's usage is counted before its
slot is released, so the call it admits next sees it. Usage is known only
when a call ends, so the call that crosses the cap finishes. The Driver does
not sequence around the refusals one by one: after the research and after
the follow-ups it checks the cap (`Driver.capped`) and, once reached,
delivers through `partial` what the run gathered, or fails when it gathered
nothing (the checkpoint stays). A cap reached during the fact-check or the
report surfaces as that phase's failure, which already delivers the checked
analysis through `partial`. Only a research run is capped: `NewChat`
connects without the budget.

`Spending.Priced` is the price of the next call's transport
(`pricingNow`), not whether any call was priced: a cost carried from a paid
plan shows and counts toward the cap, and a run on an unpriced model after
it is still unenforced. The cap is compared in micro-dollars (`micros`), so
a sum of call costs that drifts a hair under it still reaches it.

A cost cap that cannot be enforced (`Spending.Unenforced`, or
`Config.costUnenforced` before any call) is said by `ui.Run` as its first
event, an info with code `unpriced-cap`, by the setup as `Setup.CostNote`,
which the start screen and the page show beside the model, and by `cli` on
stderr before a run's first call (`warnUnpricedCap`), except under `--jsonl`
and for runs from the drawn start screen (`markStartScreen`, set by
`startSession` when the screen is not a dumb terminal's plain prompt). The
session's setup takes the runs' caps (`withRunBudget`: the flags over the
config), so the start screen's note follows `--max-cost-usd`. `startSpending`
also emits the carried totals as a `token` event, so a surface that reset
its counters (the page, when a reviewed plan starts) shows them before the
next model call.

## Concurrency and rate limits

How much work a run does is the plan's: its sub-topics, follow-ups, revisits
and fact-check parts. How many of the calls that work makes run at once is a
resource limit, decided apart from it, and never by a model.

`internal/limit` is that limit: an additive-increase, multiplicative-decrease
limiter (`limit.Limiter`) after NVIDIA NeMo Data Designer's, adapted to
drsh's small integer limits. A 429 (or 529) from the resource itself lowers
it by a quarter and opens a burst: the calls in flight at that moment not
yet refused. The burst's other 429s take the limit down to what the
resource took while it refused them: for each refused call of the burst,
the most calls not refused so far that were in flight at one moment of its
life (`Slot.overlap`, `busiest`), admitted before it or after, running or
done, even those answered before the first 429 came back; calls that ran
one after another on one slot count once. Opening a burst moves the
limiter's epoch; trimming it does not. Only a call admitted after the
burst opened can open another; a 429 of a call refused in an earlier burst
is counted and extends the pause, but changes the limit no more. Every
cut, the opening and each trim (`cuts`), makes a search admitted before
it and not yet sent wait for a new admission (`Slot.Sent`). Each 429
holds new admissions for its `Retry-After`; each run of `limit` successes raises it
by one, never back to the level that got the 429 in the same run. Only a
success of a call admitted since the last cut (`Slot.cuts`) counts toward
it: a burst's accepted calls, ending after its trim, made such a run at once
and climbed straight back into the next 429. Recovery is not held at what a
burst took, which would pin a run that met a rate window as it reset. Its
changes reach the run's throttle event (`Options.OnChange`) one at a time,
in the order they were made, outside its lock, so a later decrease is never
shown before an earlier one; a decrease is saved (`Options.Save`,
`Store.Lower`, which keeps the least) at once by the call that made it,
never waiting behind an earlier event, and its event is told only once it
is saved, so no event shows a limit the file does not hold yet. A run has
one per resource, made by the CLI before the first call (`cli.throttle`,
`agent.impl.Throttle`):

- **model**, shared by every phase's calls. `impl.callWith` admits each
  *attempt* (`admittedAttempt`), a retry included, so a retry after a 429
  waits under the lowered limit and its cooldown instead of rejoining the
  burst, and the attempt's silence and ceiling timers start only once it is
  admitted: a queued call is never killed as silent. A 429 under the limit
  is not one of the call's `model_call_retries` and does not double its
  timeout (`tries`): the limit's cooldown is its pause, and the call goes
  back in the queue, up to 8 rate-limited tries (`maxRateLimited`). Counted
  as retries, they ran a call out of attempts while the limit was still
  coming down. Its ceiling is
  `ui.ModelCeiling`: the fact-check's fan-out (`MaxCheckCalls`, 8) at the
  default concurrency or above, the concurrency below it. The fact-check
  still launches its parts at once (`checkAll`); they queue here. A daily
  cap, a 401 or a 5xx is not a 429 and teaches it nothing.
- **search**, shared by every query to the engine (`SearchTools.engineSearch`:
  the lead searches, the sub-agents' queries, the domain check). Its ceiling is
  the run's concurrency. Page reads are not under it: they go to many sites,
  and one site refusing a reader is not the engine's capacity. Only the
  engine's own HTTP 429 lowers it, applied where each response arrives
  (`sawResponse` → `limit.Slot.RateLimited`, with its Retry-After) rather than
  read from the query's final error: that can be a resting pool member's old
  refusal, or hide a fresh 429 behind an HTML fallback or another instance
  that answered. Every request of a query after its first (the instance's
  HTML page, the pool's next instance), whatever the one before it got,
  gives its slot back and waits to be admitted again (`admitRequest`), so
  it goes out under the limit and after any pause as they stand, another
  query's included, and the query's end adds no pause of its own. Each
  request's slot is settled by its own answer: a 2xx is a success the limit
  recovers on once its whole body has been read as an answer (`readAnswer`:
  a JSON object whose `results` are a list, empty or not, with nothing cut
  off or after it, within the read cap, or a results page read whole
  within its 4 MiB cap and parsed; a page cut off by its connection is a
  failed search, and a pool asks its next instance),
  whatever the query ends with; a 2xx whose body times out, is cut short,
  runs past the cap, does not decode, or is `null` or an error envelope is
  a failure. A 429, already applied when its
  headers arrived, ends as `limit.Applied`, changing nothing a second time.
  A query that sends no request (every pool instance resting) ends as
  `limit.Unsent`: it changes nothing, is not counted as a search, is no
  part of a burst's load, and does not make the run a clean one that
  raises the saved limit. The search limiter is `Deferred`: a slot is part
  of the engine's load from the moment its request goes out
  (`Slot.Sent`, in `admitRequest`), not from admission, so a query still
  looking at a pool of resting instances never adds to what a burst's
  refusals say the engine took. A slot a 429 overtook before its request
  went out (a cut since its admission, or a pause running) may not send:
  it ends unsent and the request waits for a new admission, after the
  pause, rather than going out inside it as one of that burst. Once
  admitted, a pool's request goes out only if its instance may still be
  asked (`WithReady`, which checks the instance's rest and marks the slot
  sent as one step under the instance's lock, so a rest set first always
  stops it; the request itself goes out after): one another query benched
  while it waited is
  skipped as a resting one is, and the query keeps its slot, unsent, for
  the next instance; one this query already sent its JSON request to was
  searched, and its refusal is kept rather than counted as a skip, under
  the rest the other query set (not rested again for it). A 429 to an
  instance's HTML page, the last request a query makes to it, rests a
  pool's instance as its headers arrive, before the limiter is told and
  before its body is read, and only then: the end of that answer does not
  rest it again over a newer rest another query set. A JSON request
  benched before it went out is a skip, whatever the rest it found. A SearXNG that
  answers 200 with its upstream engines suspended or behind a CAPTCHA is
  reported as rate-limited, but fewer searches from this run do not lift a
  suspension, and taken as a 429 it held a run's searches at one at a time.

The limiters add no ordering: the Driver still decides what runs and when it
starts; a call it starts may only wait for a slot. The Driver's own semaphore
still bounds sub-agents at the run's concurrency. A limit's changes reach the
run as `Throttle` events (`ui.ThrottleEvent`, one text for both surfaces).

`limit.Store` keeps a lowered limit between runs, in `limits.json` in the
user cache directory: a run makes about twenty model calls, too few to learn
its limit before the run ends. `limit.Open` starts a resource at the least of
its ceiling and its saved entry, saves a decrease the moment it happens (so a
killed run still leaves it), and `Remembered.Close` raises a clean run's
entry by one or removes it once it reaches the configured ceiling. Entries
are keyed by resource, endpoint without credentials and model, or by
harness and model behind a harness, whose endpoint changes every run.

The same calls are measured per stage (`agent.Stage`). The Driver names the
stages and puts each on the context of the calls it makes (`Driver.stage`,
`agent.WithStage`); `callWith` and `engineSearch` record into the one their
context carries, so calls running at once, such as the fact-check's parts,
each land in their own stage. The stages are the `.json`'s and the trace's
`stages`.

## Asking about a finished run

A finished run's `.json` artifact is everything a follow-up question needs:
the report, the claims with their status, and the stored text of every
fetched page. `ask` and the page's follow-up box answer from it alone,
without searching. This is not a pipeline phase and is held to nothing the
pipeline is held to: `agent.Chat` is a conversation whose model is given the
run's overview (`ui.RunOverview`: question, report, claims by status,
sources) and two tools over the pages (`ui.SourceTools`: `search_sources`
ranks pages as search results are ranked, `read_source` returns a page's
passages by `tools.ExcerptFor`). The agent framework runs the tool calls the
model makes until it answers. The conversation is carried as text in each
question, so a retried call leaves no half turn behind and the page can hand
back the conversation it shows; the server keeps none. Answers are not
fact-checked: the prompt tells the model to state as fact only supported
claims, and nothing checks that it did.

The same conversation edits the report. `ui.Editor` holds one
conversation's edit of one run: the proposal not yet saved, made at the
history's head, and the saves and undos it asks for. Its tools
(`edit_report`, `discard_edit`, `save_edit`, `undo_save`) are the only
chat tools that change anything, and they change it through the editor:
the model never names a file. `edit_report` applies find-and-replace edits
to the pending proposal or the report in effect and refuses a link to a
page the run did not read. A save is written by `ui.SaveRevision` under a
lock file beside the run (the terminal and `serve` are separate processes
on one reports directory): the revision's `.md` and `.pdf` first, under
names no other revision has, then `<name>.edits`, whose `head` counts the
saves and undos so a proposal made at another head is refused as stale. A
proposal's digest makes a repeated save one save, while the revision it
became is the one in effect; after an undo the repeat is stale. The run's
own files are never rewritten. A new run is saved in a folder of its own,
`<reports>/<stem>/`, under a stem nothing owns (`ui.claimRunDir`): neither a
folder nor an older run's flat files hold it, and making the folder claims
it, so two saves at once cannot share it and no lock is needed. Its charts,
`.md`, `.pdf` and, last, `.json` are written there, every file keeping the
stem, so the run's name in the reports directory is `<stem>/<stem>.json`
(`ui.RunName`) and every file named from the `.json`'s path (chat log,
edits, revision exports, trace) lands in the folder with no other rule. A
replay is saved flat in `reports/replay` (`Options.Flat`, `ui.claimStem`,
holding the stem's edits lock while it writes), and runs saved before the
folders stay where they are: everything that reads a run takes both. A
checkpoint is written before the stem is chosen, and stays flat. Either way
a rerun of the question never lands on an earlier run, nor a replay on an
earlier replay. An undo deletes the undone revision's exports, which
nothing can put back in effect, and blanks their names in the history. A save or undo
still checks that the `.json` is the run its editor read (its time, question
and report), so an edit of a file something else replaced is refused
(`ui.ErrReplaced`).

The page deletes a finished run through `ui.DeleteRun`, all within the
server's `os.Root`: the files of `runSuffixes`, the revision exports, then its
charts, and the `.json` last, so a delete that fails partway can be asked
again; a run in its folder then takes the folder, once it is empty. A run's
charts in its folder are its own. A run saved flat shares the directory's,
and takes only those no other `.json` there names: for it the delete holds,
before the run's edits lock, the directory's charts lock, which a flat run
being saved holds from its charts to its `.json` (`Options.writeArtifacts`). The page says which run it shows,
by `RunID` or by the listed file's time, and another saved under the name is
refused. `web.Server` marks the delete under way, which holds off a launch,
and `cli.webTalks.delete` refuses while that run's editor is in use and lets
the editor go with the run. A question holds a shared system lock on the run's
`.json` until its answer is saved (`ui.HoldRun`, in `talk.ask`, which the
terminal, `ask` and the page share), as a save, discard or undo does until it
is noted in the conversation (`talk.edit`, `webTalks.edit`), and a delete needs that lock alone. None
of the locks is waited for: a delete that outwaited a save took the revision
just saved. A `--trace` file, written once the `.json` has listed the run, is
written under the edits lock too (`ui.BesideRun`), and not once the run is
gone.

A finished run's report can be written again in another shape (`drsh
reshape`, `/reshape`, the page's form; `ui/reshape.go`). `Driver.Reshape`
makes the pipeline's last call alone, through the `writeReport` a run ends
with, from the analysis, verdicts, pages and notes the `.json` holds, and the
result is saved as a run of its own whose `reshaped_from` names the source.
`ui.CanReshape` is the one rule for which runs have enough: the command, the
terminal and the revision endpoint (which sends the page the form's settings,
or none) all ask it. The knowledge base skips a reshape, whose pages are its
source's, unless that source's report had failed, as it does not index those.
Of several made from one failed run (`kb.Record.Origin`) it indexes one, and
another once that one is deleted.
A run's `.json` says whether it is a replay (`replay`); a replay's reshapes say
the same and stay out of the history. A run of a version before that says
neither: one in a `replay` directory that made no Plan call and is absent from
the history, where every other run is, is taken for a replay. One known not to be
has its reshapes say so.

What a turn did is the editor's to say (`ui.Outcome`: the diff, the note,
the revision in effect), not the model's, whose answer is written before
the save it describes. Each turn begins by reading the edits again, so a
save in another session drops a stale proposal, and the conversation is
reconnected whenever the revision in effect changes, since the report is
in the model's instructions. `agent.Chat.State` puts the pending edit's
diff ahead of each question. The terminal session, `ask` and the page drive
one lifecycle (`cli.talk`); the page's apply and discard buttons, and the
terminal's `/save`, `/discard`, `/undo` and `/diff` (`cli.talk.edit`),
call the same editor methods the tools do with no model call, and add
their note to the last turn so the next question's model is told. The
terminal's `/model` reconnects the conversation on the new model with the
same editor (`session.reconnect`), so an edit pending there stays pending.
The server keeps one editor per run
(`cli.webTalks`), read again when the run's `.json` changes. Its tabs share
that editor, so each question carries the proposal its conversation was
shown, and `ui.Editor.Shown` sets any other aside for the turn: "save it"
in one tab cannot save the edit another tab proposed since.

A run can revisit pages an earlier run saved (`--revisit`). The CLI resolves
each capture ID (full `a1.*` or short hex ID/prefix) through `kb.Base.Show`
and puts only the canonical full `{id, url, run_date}`
on the plan (`ui.Plan.Revisit`, the type `agent.Revisit`). The Driver reads
them first, in `Driver.revisit` (`ui/revisit.go`), through the optional
`agent.Revisiter`: one model-free read per page (`tools.SearchTools.Revisit`,
which always tries `directReader()` first with dial-time SSRF and hop-by-hop
`--domains` redirect checks via `tools.WithRedirectScope`, and falls back to a
configured external scraper with live/uncached options when direct reading
fails with an empty shell, bot challenge, unsupported content type, or site
refusal, validating any reported `FinalURL` against target safety and
`--domains`). It claims the read pages as sources,
with the URL as chosen an alias of the one read, and hands them to
`research` ahead of the sub-topics, whose budget `afterRevisits` reduces.
The recorder keeps each read as a search with `revisit` set, keyed apart
from searches. The player serves it or fails, and the resumer reads again
only what failed for a passing reason.

Each finding names what produced its text (`agent.Finding.Reader`, set where
the text is produced). Only the built-in reader is versioned
(`tools.DirectReader`, `DirectReaderVersion`): a change to the bytes it
returns bumps the version, and `TestDirectReaderOutputIsPinned` holds each
version's goldens in `internal/tools/testdata/direct-<n>`. Version 3 added
the reading of a page whose markup holds no text from its data
(`tools.readPageData`, `internal/tools/structured.go`): its JSON-LD and its
Next.js or Nuxt hydration payload, parsed as data, never run
(`hydration.go`; Nuxt 2's script state is tokenized in `nuxt2.go`). Every
payload string is read with the keys that lead to it, Nuxt 3's devalue
references resolved from the root, so the site's furniture (menus, footer,
cookie banner, interface strings) is left out and a title is told from text:
a reading with only titles is no page. It is tried
only when the markup reading returns `errEmptyScrape`, needs no request of its
own, and marks the page (`ScrapedContent.fromData`) so that
`SearchTools.revisitRead` still asks a configured external scraper first and
keeps the data reading only when that scraper fails. The export takes
a page's saved text, status and reader from one finding (`savedPages`).
`kb show` returns the reader, and `--revisit` carries the saved text's
reader, kind and digest, never the text. A read page is then compared with
it (`compareText`) only when one version of the built-in reader made both,
hashed as the `.json` keeps text (after a JSON round trip).

A run's questions are one conversation, kept in `<name>.chat.jsonl` beside
its `.json`: the terminal session's (`cli/session.go`), `drsh ask`'s and the
serve page's. `cli`'s `talk` appends each turn (`ui.AppendTurnInRoot`), and the
saved ones are handed back to `agent.Chat` as its turns when the run is
opened again. The log is append-only so the run's own files are never
rewritten; an edit kept, dropped or undone without a question is a line with
its note alone (`ui.NoteEditInRoot`), which `ui.LoadTurns` adds to the turn before
it. It is written only when the log has a question, whatever the conversation
it was made in holds (`--fresh`, a tab opened earlier). A conversation with
no turn yet keeps the note for its first question, and one whose write
failed waits for the next question or edit that is saved; the page sends
those with each (`web.Before`) and is told which the log still lacks
(`waiting`). It sends the oldest for saving, so the log has them in the order
they were made, and those that did not fit and the model has yet to be told of
as `later`, which are told and not saved. Each note has an id from its first write (`ui.Note`), which its
line in the log keeps (`notes`). Only the log says whether it has a note: each
write looks for those it is given in the file it writes, holding a lock on it
(`lockChat`), and adds what is missing, so one sent again after a lost reply,
or kept past a log's replacement, is there once. A lock that fails fails the
write. On a disk with no locks the line is written without the notes it lacks,
which keep waiting (`ui.NotesWait`). A line counts as saved only if the file
it went to is still the run's log (`addChatLine`). Each question's line has
the time it was asked, by which past runs are listed (`ui.LastAsked`). One
saved before lines had a time goes by the file's, which the first edit noted
on it writes down. The log is read and written through an `os.Root`, the
server's open one for the page and, for a terminal conversation, the run's
directory as opened when the run was read (`history`), and only when it is a
regular file (`openChat`): a symlink, even one that stays in the directory, is
refused.
A question or edit made once another directory is at that path is refused
(`talk.begin`), as the terminal's editor reads the report's edits by it. The
page's editor (`ui.NewEditorInRoot`) reads and writes the edits, their lock,
the stale check's `.json` and the revisions' exports through the server's
`os.Root`, so a directory put at the path after a request was checked gets
nothing of a save or undo made during it. So is one once another
run was written over the conversation's, and an answer that comes after that is
not saved: each write looks for the run beside the log it holds (`ours`).
`/model` closes the conversation then rather than carry it over, and the page
sends with each question and edit the run it loaded, by the `ui.RunID` that
came with the `.json` (the `X-Drsh-Run` header, `runFile`), so a tab left open
on the old run is refused and told to reload. Each line of the log has its
run's `RunID` too (`run`), and only the lines of the run that is there are read
(`ofRun`), also to date it, as a replacement can leave the log where it was.
`/api/chat`, `/api/report` and `/api/revision` say by the same header which run
they are of, and the page opens a run only when the revision is of the one it
loaded and the conversation is not another's. It waits five seconds for the
conversation (`chatWait`), headers and body. One that failed, was cut short or
did not come in time leaves the report, the audit, Copy and Ask usable, with a
message in the chat panel, unless its header already named another run: then
the page refuses to open the run, as it does for a revision that names another
or none. One that arrived whole has to name the run too.
Lines saved before lines had one are read as the run's that the log goes on
about. The report shown, the Markdown Copy gives and the revision's
number come in that one `/api/revision` response, made from the same `.json` (`ui.MetaMarkdown`, `ui.RevisedMarkdown`): the `.md` files do not say
which run they are of.
That response has the report twice when its text cites sources: `html`, as
`/api/report/{name}` gives it, and `cited`, with its source links, as
`?citations=1` does. Both drop the claim IDs the same way (`dropIDs`), so
they differ by the source links alone: `html` drops every group that `cited`
marks, by the same grammar (`editSources`), a hard line break or bold around a
link included, and leaves one that a run of markup starts or ends in, as `cited`
does. Each source group in `cited` is a `source-group` span, and
the reading view is drawn from it either way: without citations the page takes
out every group, with them those in which its own URL check opens no link. So
the "citations" button switches without a request that could answer with
another revision. With no `cited`, the two are the same and the view is `html`.
The page reads the saved turns from `GET /api/chat/{name}`, and sends back
with each question the latest of those it shows, so two tabs do not mix.
Separately, the file server under `/reports/` refuses names ending in
`.chat.jsonl`. The server reads the reports directory, there and in its
API, as regular files and directories only (`servedFS`): a named pipe,
a socket or a device is missing, and is opened without waiting, so a pipe
never holds a request. Links inside the directory are followed to what they
name; the `os.Root` keeps them from leading out of it.
`ui.Sessions` lists the reports
directory's runs and checkpoints by the question at the head of each file.
It, `web.Server.listRuns` and the knowledge base find a run in its folder
as `<dir>/<dir>.json` (`ui.RunInFolder`, `web.runInFolder`; a folder that
is a link is not taken for one) beside the `.json` files saved straight in
the directory. The page and the API name a run by that path, one level and
validated (`web.isRunName`: the folder named after the file, no `..`, no
hidden or `replay` folder), always read through the `os.Root`; a watched
run's files are `live/<id>/<file>` or `live/<id>/<stem>/<file>`. The
knowledge base also reads a run's folder one level further down
(`<child>/<stem>/<stem>.json`), where a run the Pi extension started is,
each of its runs having a reports directory of its own.

## Providers

`agent.connect` is the one place that knows the provider. It builds the
agents the phases run on and the options a call needs on that provider (its
effort, output limit, and what a streamed call asks for); retries, deadlines, progress and
token usage above it are the same for every provider. `provider: claude`
picks its transport at startup: the Claude Code CLI when it is signed in to a
subscription, else the Messages API through the framework's
`anthropicprovider`. The CLI transport (`claudecode.go`) is a framework
provider that runs `claude -p` once per call with no tools, so a phase is
still one model call. When the subscription reports its usage limit, it
hands that call and every later one to the API agent built beside it.
`Chat` always takes the API, because its tools are Go functions.
`Config.ClaudeAPIOnly`, set when `login` picked Anthropic's API or an
Anthropic-compatible provider rather than the subscription, skips Claude
Code: `claude -p` talks to Anthropic, so it cannot serve a Kimi model.

## Packages

```
cmd/drsh            entrypoint; version is stamped in at link time
internal/
  agent     one LLM phase per method (ResearchDetail / Analyze / FactCheck /
            Summarize / Plan); real search via internal/tools when a
            search engine is configured; Diagnose for `doctor`; Chat for questions about
            a finished run; the providers (OpenAI-compatible, Claude
            through Claude Code or the Messages API)
  auth      auth.json (stored keys, 0600, atomic, each bound to its
            endpoint; "!command" keys; search services' keys as flat
            "service:<name>" entries) and model.json (the selection, and
            the ones before it for /model and the serve page)
  catalog   the provider/model list for login: Catwalk's catalog, a
            snapshot embedded, refreshed and cached when online; the
            configured model's price (Price), which cli reads from the
            cached copy (Cached) without the network
  cli       cobra commands (run / ask / reshape / serve / list / setup / init /
            doctor / login / model / logout / update); setup's sequence of
            steps, its review, checks and the order files are saved in
  config    config resolution (env > login's selection > config dir >
            embedded defaults; stored key > env key) + the config dir's
            .env, read anew by each load, and a fingerprint of those files,
            by which `serve` knows its page is out of date; never the working directory. Also what setup needs from
            it: a draft resolved as a run would, the variables that would
            override it, and config.yaml with only setup's keys changed
  live      the live spool: a --jsonl research run's copy of its events,
            a manifest and the lock that says it is still going, which
            `serve` lists and watches (live_runs); standard library and
            x/sys only
  limit     the AIMD limiter a run puts in front of the model provider and
            the search engine (lowered by 429s), and limits.json, the
            limits 429s taught earlier runs; standard library only
  setup     the Bubble Tea screens behind setup, login and model: the
            providers, then the chosen one's models, then the masked key
            when needed, then the check; the search and scraper steps; the
            review prompt. Returns the choices, saves nothing
  replay    --trace recorder and --replay player: wraps the assistant to
            record, or serve back, the plan and every search result; the
            same recorder saves each run's checkpoint as it goes, and
            Resume serves a checkpoint's finished searches to --resume
  store     append-only JSONL run history
  tools     search engines behind Searcher (SearXNG: JSON or HTML, one or
            many instances, searx.space discovery; Exa; Tavily; Brave) and
            scrapers behind Scraper (Firecrawl, Exa, Tavily) — HTTP clients;
            the --domains list: parsing, scoping and the preflight check
            Env: the variables a run's clients and programs go by (proxy,
            certificates, PATH), kept as they were when its config loaded
  update    `update`: latest release from GitHub, checksum-verified,
            installed over the running binary
  ui        live terminal frame, event sinks (TUI / JSONL), md+pdf+json export;
            the .json read back, with the tools a question reads it by
  web       `serve`: one embedded page, the run's JSONL over SSE with
            Last-Event-ID replay, launch / cancel, the reports directory,
            a finished run's deletion, a run's report rendered without its citations,
            questions about a run, a question's other reports to compare
            (`/api/compare/{name}`), a reviewed plan re-derived, and offline
            knowledge base search/show/check (`/api/kb/*`), and runs other
            programs started, watched read-only from the live spool
            (`/api/live`, `/api/watch`, files as `live/<id>/<file>`); the run, the
            answer, the setup, the plan edit, and the knowledge base queries
            are functions cli injects.
            The page draws the live frame as ui's Renderer does, from the
            same events; docs/surfaces.md is the contract between the two,
            held by TestSurfacesParity and the browser tests in
            web/browser (Playwright, `make web`)
config/     embedded default config.yaml and agent.yaml
integrations/
  pi        the Pi extension (TypeScript, its own package): drives the
            drsh binary over --jsonl, and answers drsh's model calls
            through a local OpenAI-compatible bridge onto Pi's model
```

The frame is clamped to the terminal and repainted in place; on a pipe it
degrades to one log line per event.

The settings a run takes are described once, in `ui.Settings`: each one's
key (the flag it becomes, through `Setting.Flag`), label, choices (the
depth tiers built from `DepthModes`, the sub-topic counts from
`MaxSubTopics`), and whether it is chosen before the plan (`Start`) or can
still change on review (`Review`, with its brief key). Every surface draws
from that list: the terminal start screen's settings row and its `/mode`,
`/topics`, `/sources`, `/follow-ups` commands, the brief's settings row,
keys and hints, and the serve page, which gets the list from `/api/info`
and launches with a `settings` map that `cli.webArgs` turns into the same
flags. Outside the binary, `drsh settings` prints the same list with each
option's flag (`Option.Arg`), and the Pi extension builds its tool
parameters, `/research` flags and settings screen from it. A review change goes through `ui.ApplyToPlan`, from the brief's key
or the page's `/api/plan`, which also returns the budget, so the page keeps
no copy of the tiers or the budget rules. Turning images on there runs the
vision probe through `ui.CheckVision`, as the run's Plan stage: under the
run's caps, from the plan's cost, with the probe added to it. A probe that
failed after spending answers 422 with `{"error", "plan"}`, the plan before
the edit carrying that cost, which the page keeps; a cap reached before
the probe, or a model that cannot be checked, is a plain 400. A cached
verification makes no call, at a cap too. Picking another model
(`/api/model`) saves it and calls no model: the page then asks for the check
its screen needs (`checkPickedModel`), the review's through `/api/plan` or
the start screen's through `/api/vision`, and only with images on there. A
model picked on any other screen, or in a review with images off, is checked
when one of the two next shows with a check due (`checkShownScreen`). A
failed review check and turning images off are one edit, and stop a launch
waiting for it (`editsApplied`). A check that spent answers a
`web.PlanSpent`, and the server appends a `review_cost` event (the plan's
run, by its start time, and the cost after the check) to the stream after
that run. The server keeps that cost and is the one place it is counted:
edits that set something go one at a time, each from the cost the last left
rather than its tab's, and a launch from the review (`reviewed` names the
plan's run) waits for a check still out and takes the cost with it. A check
that waited while a run was launched is refused (409) unspent. Every tab, and
every reload, replays it after the run's own lines, so a tab whose check
finds the vision cached still launches the plan with the probe's cost. A new setting is one entry there,
its flag, and its effect on the run.

## Layering

```
cli → { agent, auth, catalog, config, kb, limit, live, replay, setup, store, ui, update, web }
kb → tools (and modernc.org/sqlite, pure Go)
config → { agent, auth }
setup → { auth, catalog }
replay → agent
store → agent
ui → { agent, compute, tools }
agent → { limit, tools }
tools → limit (and otherwise standalone HTTP clients)
limit → (nothing in this module)
compute → (nothing in this module)
update → (nothing in this module)
live → (nothing in this module)
web → live
```

`auth`, `catalog`, `compute` and `limit` import nothing in this module: `compute` is
the run's arithmetic (numbers as a source writes them, the operations, and
the chart layout both the SVG and the PDF draw), pure and deterministic. Imports go one way only. In particular `tools` must not import `agent`, and
sequencing must not move into `agent`.

`kb` is the knowledge base of saved research: it searches saved runs' `.json` files offline (`drsh kb`),
and `check` lists the saved runs of one question from the head of each
file, never the index (the CLI's `kb.HeadReader` knows the schema). Nothing
it finds goes into a run: the skill and Pi only tell the user. The rest is search,
with an SQLite FTS5 index built from them (`modernc.org/sqlite`: no cgo,
so every target still cross-compiles). The run files stay the evidence: full `a1.*` IDs in `show` read the file
itself and check its digest without touching the index, while short hex IDs
and prefixes resolve through the index to the full `a1.*` ID and then read
and verify the run file the same way. The
index is a file in the user's cache folder, one per reports root (named by
the SHA-256 of its resolved path), brought up to the runs in one `BEGIN
IMMEDIATE` transaction that also holds the listing and the query: files
are matched by digest, never by size or mtime, so an answer is built from
the files as that search read them. A failure of the file (busy past the
timeout, read-only, full, corrupt, a record that is not this schema's)
falls back to an index in memory for that search. The file is created by
the knowledge base only when missing: opening an existing one outside SQLite
would drop the POSIX locks another connection in the process holds.
It knows the sidecar only through a `Record` and a `Decoder` the CLI hands
in, built on `ui.DecodeMeta`, so it stays below `ui` and never imports the
pipeline. It reads files through an `os.Root`, which refuses a path out of the
root. A symlink it sees, even one inside the root, is skipped, and it reads
only a file that `Lstat` saw as a regular file and that the opened
descriptor is: if the entry is swapped after the check, the bytes read are
still the checked file's or nothing.

`web` passes the run's `--jsonl` lines through unparsed, and the page, not
the server, reads the result from the `.json` artifact; the server only
renders that artifact's report Markdown for reading. So `web` needs
nothing from `ui`; a launch is the cli's own `--jsonl` command run
in-process. Nothing in the driver exists
for the page's sake: what the page needs and lacks belongs in the event
stream or the artifact. A watched run is the same stream read from the live
spool's file (`live`), which the cli writes beside stdout: `web` reads it
and the folder its manifest registers, nothing more.

The page is `web/index.html` and the files it loads from `web/static/`, all
embedded in the binary: one stylesheet (`css/page.css`) and plain scripts
(`js/`) the page lists in order, `util.js` first and `main.js`, which opens
the event stream, last. There is no build step and no module system: the
scripts share their top-level names, so a later file uses an earlier one's,
and a statement that runs on load may use only what an earlier file, or its
own, declares. They are served with `no-cache` and an ETag of their content,
so a tab revalidates them on every load and never runs a script older than
the server it talks to.

`integrations/pi` is outside the Go layering altogether: it imports
nothing from this module and knows drsh only through its command line,
the `--jsonl` events, the `.json` artifact and `drsh settings`. Its
bridge (`src/bridge.ts`) is a local endpoint speaking the OpenAI chat
API, so drsh's own OpenAI-compatible provider is what talks to Pi's model;
nothing in `agent` knows Pi exists. A Go test decodes the extension's
event fixtures into `ui.Event` with unknown fields refused, and the
extension's tests run a drsh built from the tree against the bridge.

## Platform split

The terminal UI is unix-only. Platform-split files come in
`//go:build unix` / `//go:build !unix` pairs, such as `term_unix.go` /
`term_other.go`, `input_unix.go` / `input_other.go`. On other platforms the
CLI degrades to headless output.

`unix` is not one platform: the termios ioctl request numbers differ between
Linux and the BSDs, and `x/sys/unix` only defines each family's names on that
family. Those two constants live in `ioctl_linux.go` and `ioctl_bsd.go` so
the shared `input_unix.go` stays family-neutral. Every variant must compile,
which CI checks by cross-compiling all six released targets. A Linux-only
constant under a `unix` tag is invisible to a local `go build`.

## Compatibility constraints

- `store.ResearchResult.UnmarshalJSON` intentionally accepts legacy JSONL
  history schemas. Changing result fields must keep old records loading, and
  both schemas are covered by tests.
- Deprecated flags (`--depth`) and legacy env names (`OPENROUTER_*`) are kept
  on purpose for existing scripts; each carries an inline comment saying why.
- New config keys must work through all three channels: environment,
  `config.yaml`, and the embedded defaults.

## Evidence context and report editing

The tools layer's built-in `direct` reader extracts public HTML without a
service. It validates resolved addresses and redirect targets, retains
headings, table rows and historical corrections, and falls back through the
existing snippet-quality signals on unsupported pages. An explicit `none`
still disables extraction. The Driver gives analysis and the bounded
follow-up call the plan's required facets; it distinguishes snippet evidence
in every phase and distributes a bounded excerpt allowance across sources
(up to 8,000 bytes per source, with a 1,500-byte floor for wide runs).
Publisher, edition, scope and numerical qualifiers are checked as part of
the assertion, rather than inferred from similar document titles. Claims may
carry an optional `qualifier` (such as "over" or "up to"); qualified figures
remain prose evidence and cannot be exact computation inputs or chart points.
Old claims without this field keep their existing behavior.

The checked answer remains program-written: governance is not bypassed by
an unrestricted prose rewrite. It prints the approved recommendations and
conclusions, except a conclusion whose every claim one approved
recommendation also rests on, which would state the same point twice
(`answerUnits`); the `.json` and the Audit keep that conclusion, approved.
Prompts ask for at most three concise conclusions and keep supporting detail
in claims. The opening no longer repeats blocked conclusion prose; the audit retains it, while the explanation
states material limitations in reader terms. The summarizer adds explanatory
substance without repeating the opening or narrating the pipeline.

### Optional report images

`tools.CommonsClient` fetches bounded Commons file metadata and validates
reuse rights and raster bytes using the public-address HTTP client.
`agent.Vision` provides the model's pixel probe and single visual verdict
call through the existing provider, rate limiter and spending counters.
Both run at their own effort (`Effort.Vision`, capped by `--effort` like the
phases) and never at the provider's default unless configured so: a harness
may read a call with no level as thinking off, which makes some models that
can see misread the probe. `VerifyVision` asks a second time, with a new
pattern, only after a misread (`ErrVisionMisread`).
`ui.Driver` chooses candidates and validates paragraph anchors after the
checked report is written. The run's manifest keeps provenance and
digests. The export writer owns local assets, and PDF consumes only
manifest-approved raster bytes. Replay and revisions load those bytes
through the recorded path and hash. Serve checks the same filename and hash
at its image endpoint.
