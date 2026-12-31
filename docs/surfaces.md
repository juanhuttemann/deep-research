# Surfaces: the terminal and the serve page

drsh has two live views of a run: the terminal UI (`internal/ui`, the
`Renderer`) and the page `drsh serve` serves (`internal/web/index.html`, with its
scripts in `internal/web/static/js`).
They see the same events: the page receives the `--jsonl` stream the
renderer is driven by. So anything the terminal shows of a run, the page can
show too, and it does.

The two used to drift apart. The terminal gained topic groups, colours and
phase views, and the page went on showing a flat log, because nothing told
whoever changed one surface to change the other. This file is that rule,
and the table below is what the tests hold the two surfaces to.

## The rule

A change to what one surface shows of a run changes the other in the same
commit, and updates this table when it adds, renames or removes a feature.
This covers the live frame, the labels and colours, and the report's
heading. When the change cannot be the same on both, add it under
[Deliberate differences](#deliberate-differences) with the reason.

Run settings follow their own rule, which is older: one entry in
`ui.Settings`, drawn by every surface (see `AGENTS.md`).

## Features

`ID` is the feature's name in three places:
- this table;
- a `data-feature` attribute on the page element that holds the feature;
- a `[id]` tag in a test name in `internal/web/browser/parity.spec.js`.

`Terminal` names the Go functions (`Type.Method` or plain functions in
`internal/ui`) that draw the feature in the terminal. `Page` names the
JavaScript functions in `internal/web/static/js` that draw it on the page.

| ID | What it shows | Terminal | Page |
|---|---|---|---|
| `topic-groups` | The activity tail files each topic's rows under one header. The header sits where the topic's first row fell and shows the latest row's time, the topic's number, ▹/▿, its name, its row count and, while shut, its latest row. A click or the topic's digit (1–9) opens it to its rows, with "… N earlier" when there are more. The run's own rows stand alone. | `Renderer.groupActs`, `Renderer.topicHead`, `Renderer.topicRows`, `Renderer.OpenTopic`, `Renderer.Click`, `frameKey` | `groupActs`, `topicGroup`, `toggleTopic` |
| `topic-colours` | Each topic has a colour by its place in the tree, the same in the tree, the tail and the plan and research views. | `agentHues`, `Renderer.hue` | `hue` (CSS `--h0`…`--h5`) |
| `topic-labels` | A topic is labelled by its place in the tree ("#1" on the page, the digit key in the terminal). Follow-up topics come after a divider. | `Renderer.topicNumber`, `isFollowUp` | `topicLabel`, `node` |
| `conflict-searches` | The conflict round's searches, made during the fact-check for its contradicted and disputed claims, are topics after the follow-ups under a divider of their own, "searches to settle contradictions", and the source total counts their pages apart ("+ Z conflict"). | `Renderer.runLines`, `Renderer.roundTotal`, `isConflict`, `sourceSplit` | `node`, `rank`, `footer`, `sourceSplit` |
| `activity-toggle` | The activity tail starts hidden; `a` shows or hides it. | `Renderer.ToggleActivity` | `#activity` (details), key handler |
| `phase-nav` | A phase the run has reached is clickable on the phase strip. The click opens that phase's view in place of the tree and tail, and clicking it again closes the view. The open phase is underlined. Esc closes a view before it does anything else. | `Renderer.phaseStrip`, `Renderer.clickStripLocked`, `Renderer.ClosePhase` | `stepper`, `openPhase` |
| `phase-views` | What a phase did, under a title that says when it started and how long it took ("· running" while it runs). Plan shows the reading, the settings, the sites and each sub-topic in its colour with its notes, search and terms. Research shows every topic with its state, sources and rows. Every other phase shows its own rows. All of them end with the phase's reasoning, each call under its part's name. A view of the running phase follows new rows. | `Renderer.viewTitle`, `Renderer.phaseEnd`, `Renderer.viewContent`, `Renderer.planView`, `Renderer.researchView`, `Renderer.phaseRows`, `Renderer.reasoningView` | `drawView`, `nextPhaseAt`, `planView`, `researchView`, `phaseRows`, `reasoningView` |
| `read-rows` | A page's read is one row, named by host and path. It spins while the page is fetched, then shows a green, yellow or red dot (read in full, snippet only, dropped). Read and snippet rows link to the page. A page fetched past the topic's budget settles as a text row with no dot or link, naming its fetch's outcome and "not used: budget full" (`unused`). Reads still in flight when the topic's next search starts, or when the topic finishes, are removed. | `Renderer.pushRead`, `Renderer.settleRead`, `Renderer.dropReads`, `Renderer.activityText`, `Renderer.dot` | `pushRead`, `settleRead`, `dropReads`, `actText` |
| `row-styles` | Rows are told apart by kind: a phase starting is a cyan ▸ and bold text; an error a red "!"; a search a dim "search" label and its query; the run's notes, a filter's counts and "= already cited" rows are dim. | `Renderer.styleRow` | `actText` |
| `tree-lines` | A topic's tree row shows what it is doing now: its latest search, read, verify or streamed URL-suggestion progress line, or the detail of its error. | `Renderer.applySourceEvent`, `Renderer.applySubAgent`, `Renderer.apply` | `sourceEvent`, `agent`, `node` |
| `source-split` | The source total says how many came from revisited pages and the follow-up round: "N sources (R revisited + X planned + Y follow-up + Z conflict)", each part shown when there are any. | `Renderer.footerLines`, `Renderer.followUpTotal`, `sourceSplit` | `footer`, `sourceSplit` |
| `status-row` | The status row (the model being asked, its first line of reasoning) shows only outside the research, whose tree already moves. Before the run, the clarifying check and the planning show theirs (waiting, thinking and its clock, the questions or sub-topics so far): the terminal beside its spinner, the page on this row. | `Renderer.statusShown`, `callProgress` | `status` |
| `fact-check-calls` | While the fact-check runs as several calls at once, each has a row, in an order that does not change: ○ waiting (yellow when stalled or retrying), ● thinking or writing, ✓ done, ✗ failed; its name ("claims c1-c6", "recommendations r1-r2, conclusion k1"); and its attempt, clock or count. The status row then shows the phase's detail. The rows go when a phase event follows. A run recorded without `call` events keeps the status line. | `Renderer.applyCall`, `Renderer.callLines`, `callText` | `call`, `drawCalls`, `callText` |
| `throttle` | When the run's limit on model calls, searches or paper API requests at once changes (lowered by a 429, recovered, or started below its ceiling from a limit an earlier run learned), the latest line of each resource stays under the tree, dim and marked ⇣, model calls first, in drsh's own words ("model calls: 6 at once, down from 8 (rate-limited; pausing 2s)"), and the line is a row of its phase. With `search_fallback` a search limit names its engine ("searxng searches: 2 at once, …"), a paper API's names the API ("arxiv requests: 1 at once (rate-limited; pausing 10s)"), and the limit of a `models.<phase>` model names that model. A run with no change shows none. | `ThrottleEvent`, `Renderer.applyThrottle`, `Renderer.throttleLines` | `throttle`, `drawThrottles` |
| `search-switch` | With `search_fallback`, a run that goes on at another search engine says so once ("searxng rate-limited · searching with degoog"), and once more when the first is back ("searxng answers again · searching with it"). One search that ran out of time in an engine's queue says where it went ("searxng queue timed out · this search goes to degoog"), and the check of `--domains` says so once for its list ("searxng unavailable · the site check also asks degoog"); the run has not moved. A switch in the research is a row of the topic whose search made it. One made while planning is a row of the run's own, from when it happened, and the research does not repeat it. | `wireSwitch`, `Renderer.applyInfo` | `handle` (`info`), `pushAct` |
| `counts` | Counts read as 12.3k and 1.2M; times as m:ss, and h:mm:ss past an hour. The run's estimated cost follows its tokens, live and once it is done (a saved run's too): "42.3k tokens · ~$0.14", "<$0.01" under a cent, nothing at all when the model's price is unknown, never $0.00. Paid searches and page reads are in the total and named after it: "~$0.21 (search ~$0.07)", or "~$0.07 (search only)" when the model's price is unknown. | `formatCount`, `formatDuration`, `FormatCost`, `FormatCosts`, `Renderer.footerLines`, `Renderer.reportLines` | `fmtNum`, `clock`, `fmtCost`, `fmtCosts`, `showCost` |
| `cost-note` | When `max_cost_usd` is set for a model with no fixed price, or with a backup that has none, the reader is warned before any model call. The start screen shows the warning in yellow under its chips, and the page says the same sentence in yellow under the question box's buttons, there as soon as a cap is typed, and above the buttons of the clarifying questions and of the plan's review. Those two go by the cap they were launched with. The run's first event keeps the same warning in yellow above the limit lines under the tree. OpenCode Go explains that the cap counts reported balance charges and that missing billing fields leave cost unknown. Other unpriced models say only `max_tokens` can stop their own calls, and that the cap counts only paid searches and page reads when the run can make them. A priced model with an unpriced `model_fallback` backup says that the cap does not count the calls that backup, named by provider, answers, and the same of a `models.<phase>` model with no price. It is a row of the Plan phase too. Nothing shows otherwise. | `Renderer.costNoteRows`, `Renderer.applyInfo`, `Renderer.costLines` | `showCostNote`, `drawThrottles` |
| `search-chip` | The setup beside the title names every search engine a run may ask, in order, and what reads the pages, without their hosts: "searxng, then exa, then openserp + direct". A chain with fallbacks is never cut: where it does not fit, the terminal gives it rows of its own under the title and the page wraps it. The page has the hosts in the chip's tooltip and leaves the chip out of a window 900px wide or less. | `searchChip`, `Renderer.startHeading` | `searchChip` |
| `spending-caps` | The start screen names the spending caps the next run takes, a typed one over the one in force: "max tokens 40000", "max cost $0.50". With none it names nothing. The terminal sets them with `/max-tokens` and `/max-cost-usd` and names them in the settings row after the sites, on a row of their own where they do not fit beside them; the page takes them in two boxes under "settings", whose placeholders are the caps in force, and names them beside that button. | `capLabels`, `FormatCap`, `Renderer.startSettingsRows` | `#caps`, `drawCaps`, `showChanged`, `fmtCap` |
| `report-title` | A run is headed by the planner's short title, with the question under it in smaller type. A run with no title (instant, older runs, a planner that gave none) is headed by its question alone. | `ReportTitle`, `writeTitle`, `Renderer.reportLines` | `showTitle` |
| `fact-check-counts` | A finished run says how many of its claims ended with each status, in the Audit's words and order: "fact-check 18 supported · 2 partly supported · 1 contradicted by sources". Statuses no claim has are left out, and a run that states no claims (instant) shows nothing. A saved run opened later shows them too. | `FactCheckCounts`, `FactCheckLine`, `Renderer.reportLines` | `factCheckCounts`, `showFactCheck` |
| `pdf-pages` | A finished run says how many pages its PDF has and, when the report was written to a page target (`--pages`), the target: "pdf 8 pages, about 10 asked". It adds the reasons the program knows for missing the target, and no other: "· the report was cut off at the model's output limit"; over the target with images in the report, "· images take part of the pages asked"; under it with fewer images than it kept room for, "· room was kept for 3 images, 1 used". A saved run opened later shows it too. A run saved before the count was kept shows none, and neither does a report edited in conversation, whose PDF is laid out again. | `PDFPagesNote`, `MetaPagesNote`, `Renderer.reportLines` | `pdfPagesNote`, `showPages` |
| `report-images` | A report with images enabled shows the number approved and any omission reason. The page renders approved local images while the terminal shows their captions and asset paths. | `Renderer.reportLines`, `WithReportImages` | `#image-status`, `approvedImages` |
| `brief-pages` | The plan's review shows its page target (`--pages`) with the budgets: "pdf about 10 pages" (in the terminal on a row of its own under the settings row, which a narrow terminal clips). It is shown, not a control: words, pages and tables are chosen with the question. A plan with no target, an instant one included, shows none. | `PagesTargetNote`, `Renderer.briefPagesRows` | `showBriefPages` |
| `refine-plan` | The plan's review takes a change in words, and shows the plan made again for it, with "refined" and the change under the question. One that fails or is cancelled leaves the plan as it was, with the reason. An instant plan takes none. | `Options.refined`, `Options.refineBrief`, `readRefinement`, `Renderer.readingRows` | `#refine-form`, `handle` and `done` (`refining`), `readingNodes` |
| `refine-grown` | A change to the plan that adds sub-topics past the number its tier plans says so in the review, with the new count, the tier's and the max sources before and after; a plan left at a size it already had says nothing. | `GrownNote`, `Options.refineBrief` | `#brief-msg`, `handle` (`info` with code `plan-grown`, `grownNote`) and `done` |
| `run-numbers` | The past runs (`/resume` in the terminal, the start screen's list on the page) number the runs of one question when there are several: 1 for `<name>.json`, N for a rerun's `<name>-N.json`, after the time ("· run 2"). A question run once, and a stopped run, are not numbered. | `Sessions`, `numberRuns` | `loadRuns` (the number from `/api/runs`, counted by the server over the whole directory) |
| `evidence-strength` | The Audit rates the evidence behind each claim and each approved statement from 0 to 100, with its band (strong, moderate, weak) and what the score is made of. A blocked statement has none, nor has a run saved without scores. The report leaves it out. | `auditWriter.evidenceStrength` | `strengthLine` |
| `run-quality` | The past runs (`/resume` in the terminal, the start screen's list on the page) say each finished run's confidence and, when the fact-check blocked any, how many of its conclusions and recommendations ("· high confidence · 2 blocked"), after the time and number. A run whose `.json` says neither (an instant or older run) and a stopped run say nothing of it. | `Sessions`, `QualityIn`, `QualityNote`, `SessionNote` | `loadRuns`, `qualityNote` (the server's `runQuality` behind `/api/runs`, read for the runs sent) |
| `run-search` | The past runs can be searched: typing keeps the runs holding every word typed, any case, searched over every run in the reports directory, not only those listed. Enter opens a run of those kept, and a search that keeps none says so ("nothing matches" in the terminal, "No runs match "…"" on the page). | `matching`, `Renderer.RenderPick` | `loadRuns` (the server's `searchRuns` behind `/api/runs?q=`) |
| `active-checkpoints` | A checkpoint whose run is still active (in this process or another) is omitted from the stopped/resumable runs list and cannot be resumed or discarded while locked; once the active run ends or exits, the checkpoint returns as stopped and resumable. | `Sessions` | `stoppedRuns`, `loadRuns` (the server's `listRuns`, `launch`, `discard` behind `/api/runs`, `/api/run`, `DELETE /api/runs/{name}`) |
| `run-validation` | Only valid finished runs (`.json` with a non-empty question and a timestamp, report string, or citations) and resumable checkpoints (`.partial.json` with a non-empty question and non-empty plan) appear in `/resume` and Recent/Interrupted runs; helper JSON files (plans, clarifying questions, answers, arbitrary JSON) are omitted and rejected on direct load without rendering an empty audit or enabling Ask. | `Sessions`, `DecodeMeta` | `loadRuns`, `loadAudit`, `isRunMeta` |
| `chat-history` | A finished run opens with the questions asked about it so far, wherever they were asked: each question, its answer and a note of what it did to the report. The past runs date and order a run by its last question when that is newer than the run. An earlier edit's diff is on neither. | `LoadTurns`, `PrintOutcomeNote`, `Sessions` | `showTurns`, `editView`, `#chat` (the turns from `/api/chat/{name}`) |
| `reshape` | A finished report can be written again in another format, length or table amount, in one model call; the choices start on the report's own and the new report opens when it is written. A run that cannot be reshaped says so in the terminal and has no button on the page. | `CanReshape`, `ShapeSettings`, `Reshape` | `offerReshape`, `#reshape` (the settings from `/api/revision/{name}`) |
| `prior-run` | The plan's review names an earlier run of the plan's question, the newest, with its time, how many runs there are, and its recorded model, confidence and blocked count ("Researched before, yesterday · vendor/Atlas-2 · medium confidence · 2 blocked"). For a checkpoint it shows "stopped" and omits the model. With none, it names the closest related run with its title. It does not hold the review. An instant plan, which the terminal reviews in no brief, names none. | `PriorRunNote`, `Ago`, `Renderer.SetPriorNote`, `Renderer.briefFoot` | `showBriefPrior`, `priorRunNote` (the runs from `/api/kb/check`) |
| `cancel-confirm` | During Analyze, Fact-Check and Summarize, cancelling takes a second press: the first Esc (terminal) or click on "cancel run" (page) shows a warning that a resume keeps only the searches, and the second within 5 seconds cancels. Any other key or click, or the 5 seconds passing, takes the warning back. Before the analysis one cancels at once, and so does a reshape's; Ctrl-C always does. The terminal wraps the warning to its width. | `Driver.applyKey`, `Driver.confirmCancel`, `CancelWarning`, `Renderer.WarnCancel`, `Renderer.footerLines` | `confirmCancel`, `disarmCancel`, `#cancel-warn` |
| `brief-revisits` | The plan's review lists the pages the plan revisits before its searches (`--revisit`), with the count and each page's host and path. A plan made again for changed answers keeps them. | `Renderer.revisitRow`, `Options.replan` | `showBriefRevisits`, `editedPlan`, `reviewAsked` |

## Deliberate differences

- **Setting help.** The terminal shows `ui.Settings` help under each setting
  picker's title (`Renderer.pickHelpLines`). The page shows the same text as
  a tooltip on its setting controls (`settingControl`, tested in
  `setup.spec.js`). The terminal's start screen and brief keep their compact
  setting summaries.

- **The cancel warning's words.** The terminal's says "press esc again",
  the page's "click again", each naming its own second action. A replay,
  which saves no checkpoint, warns that the analysis will be lost; the page
  runs no replays, so it always speaks of a resume.

- **Watching a run started elsewhere.** With `live_runs` on, the page can
  show a run another program started (`watch.go` in `internal/web`), with
  its own start line and the same live frame and finished view. It is
  read-only: "stop watching" in Cancel's place, no questions, edits,
  reshape, compare or delete, and a "watching" tag in the setup line's
  place. `/?watch=<id>` is a page of one such run, on its own event stream.
  The terminal shows only the runs it starts, so these controls have
  no counterpart and no `data-feature` marker; `watch.spec.js` tests them.

- **Keys and clicks.** The terminal opens a topic with its digit and a phase
  with a click on the strip. The page takes both (digits and `a` are ignored
  while typing in a field). The terminal's scroll keys are the page's
  scrollbars.
- **How much is kept.** Both keep the run's last 5,000 activity rows. An open
  topic on the page lists up to 200 of them, where the terminal shows as many
  as fit on screen.
- **Calls in a short frame.** A terminal with no room for a row per call
  shows one that counts those running and names the one silent longest
  (`Renderer.callSummary`). The page scrolls.
- **The name of the call before the run.** The terminal's spinner names the
  step ("Planning research"), so its status leaves out the call's own name,
  which the page's row keeps ("planning — thinking · 0:12").
- **A switch of search engine while planning.** The terminal plans and
  researches in one run, whose activity has the row. The page plans in a step
  of its own, and the row is in that step's activity: the run of the reviewed
  plan starts with a new activity, and with the first engine again.
- **Thinking.** The page also has a whole-run "thinking" block with every
  call's reasoning, which the terminal shows only inside phase views. A phase
  view on the page hides that block, because the view shows the same text.
- **Web-only notices.** The site check before planning, the "snippets only"
  warning when the scraper seems down, and the notices for a reconnect, a
  server restart or lost early events have no terminal counterpart. The
  terminal is the process running the run, so it has none of those failures.
  Nor has it the page's "starting", shown with a Cancel while a launch waits
  for its configuration: the terminal loads its own before it asks for the
  question.
- **The audit.** The page's Audit view is part of the open report;
  the terminal's is printed text, from `drsh audit <run.json>` or `/audit`
  (`ui.AuditText`), after the run. Both number claims "Claim #1",
  conclusions "Conclusion #1" and recommendations "Recommendation #1", and
  the terminal's report names claims in words (`names.go`), as the page's
  reading view does. Where the page links a reference to the claim or
  statement it names, the terminal writes the number. The page's evidence
  inspector, which shows one claim at a time with the saved page text and
  the quote marked in it, is the terminal's Claims section, every claim at
  once with each quote and whether it was found, but not the page text. The
  page filters its Claims and its Sources (`filterAudit`: unconfirmed or
  supported, cited or not read in full), and `drsh audit` does the same with
  `--claims` and `--sources` (`claimFilters` and `sourceFilters`,
  `audit_filter.go`). `/audit` takes no filter: it always prints the whole
  audit, and `drsh audit` is the one to narrow. Only the page searches its
  Sources by words in their title, address or saved text (`sourceHas`) and
  marks them in the source opened: the terminal's audit does not print the
  saved text, and `drsh kb search --run` searches one run's.
  `audit.spec.js` tests the page's. The
  page's Figures (how each key figure was worked out) are not in the
  terminal's audit, nor is its Time and tokens (`auditStages`, what each
  stage took and cost, its estimated dollars included, from the `.json`'s
  `stages`): the audit is about
  what the run concluded, and the page's section is a closed extra for
  slow or costly runs. In the terminal, `drsh list` gives a run's total
  duration and the `.json` the stages themselves.
- **Checking a run again.** `drsh verify` (`ui.VerifyRun`, `VerifyText`) looks
  for a finished run's quotes in its saved text, or with `--live` in the pages
  as they read now. It is a command for scripts and records, whose output is a
  receipt, and the page has no control for it. The page's Audit shows whether
  the run itself found each quote.
- **Source concentration.** Both audits say how many distinct sites or
  owners an approved statement or a claim rests on (`clusterLine`,
  `auditWriter.clusters`, from the `.json`'s `source_clusters`). The `.md`
  and `.pdf` leave it out. `audit.spec.js` tests the page's.
- **Assertion strength, dates and stale conflicts.** Both audits show how
  firmly a claim's quotes assert it (`assertion_strength`), when each source
  was published and updated (`citationDates` on both), which side of a conflict
  rests on a much older source (`auditWriter.staleness`, `staleLines`, from the
  `.json`'s `staleness`), and why a contradiction whose figures overlap was set
  aside (`sweep_note`). `audit.spec.js` tests the page's.
- **Revisited pages.** Both audits list how each page chosen with
  `--revisit` went, in the same words (`auditWriter.revisits`,
  `auditRevisits`, from the `.json`'s `revisits`), and neither has the
  section for a run that chose none. On the page, one that was read opens its
  saved text in the inspector; the terminal has no inspector.
  `audit.spec.js` tests the page's.
- **Papers.** Both audits mark an academic paper's source with how much of it
  was read ("✓ Full text", "~ Abstract only", "✗ Not accessible") in place of
  how its page was fetched, with its date and identifiers under it, and total
  them above the list (`coverageTags`, `paperLine`, `paperTotals`, and
  `COVERAGE` and the functions of the same names in `util.js`, from the
  `.json`'s `paper`). `audit.spec.js` tests the page's.
- **Conflict follow-ups.** Both audits list, for each claim the conflict
  round was for, its status before and after, the searches made for it with
  the pages they found, and why it was not searched or judged again
  (`auditWriter.conflicts`, `auditConflicts`, from the `.json`'s
  `conflict_round`). On the page a page found opens its saved text in the
  inspector. `audit.spec.js` tests the page's.
- **Citation repairs.** Both audits list the markers and links taken out of
  the report for citing none of the run's sources, and the links sent to the
  page the run read, in the same words
  (`auditWriter.repairs`, `auditRepairs`, from the `.json`'s
  `citation_repairs`), and neither has the section when there were none.
  `audit.spec.js` tests the page's.
- **Citations.** Neither surface gives a citation a row of its own. The
  read's green dot already says the page was kept.
- **Source links in the report.** The page's reading view and Compare leave
  them out until their "citations" button shows them. The terminal has no such
  switch: it prints the report once, as its Markdown has it, every link with
  its address. `citations.spec.js` and `compare.spec.js` test the page's.
- **What a run search reads.** `/resume` matches each run's question and
  its time and number, and lists stopped runs among the rest. The page's
  search matches the headline the list shows, the question and the file
  name, and leaves the interrupted runs' list as it is, as its runs are not
  part of Recent runs.
- **Filtering the past runs.** The page has filters beside its run search:
  model, depth, confidence, date, blocked and incomplete (`runQuery`, the server's
  `filterRuns` behind `/api/runs`). Recent runs shows the recorded model
  in each row when present. The model filter matches any part of that name
  in any case. `/resume` has no filters. Typing there already matches the
  confidence and blocked count each row says, and `drsh list` has all six
  as flags (its `--since` and `--until` are the date). A line over the page's
  list counts the matching runs, those past the 50 listed included, with their
  tokens and estimated cost (`runsSummary`, the server's `setRunTotals`), as
  `drsh list --totals` does; `/resume` lists every run and totals nothing.
  `filters.spec.js` tests the page.
- **Opening the earlier run the plan's review names.** The terminal says how
  after the hint: in the session "Esc, then /resume to open it" (or "to
  continue it" for a stopped run), and from `drsh -p` the `drsh ask` or
  `drsh --resume` command with the run's path. A run below the reports
  directory, which `/resume` does not list, gets no such words in the session.
  The page has an "open" button instead, for a finished run of the reports
  directory's own, which discards the plan and opens the run. A stopped run
  gets no button there, since its list of interrupted runs resumes it.
- **Deleting a finished run.** The page deletes one from Recent runs or from
  its report, after asking in place (`deleteControl`), and discards a stopped
  run's checkpoint. In the terminal both are a command, `drsh delete <file>`,
  which asks on a line of its own; the session and its `/resume` list have no
  control for it. The command also deletes a replay, which the page only
  reads: there the user names the exact file. `delete.spec.js` tests the
  page's.
- **Run search keys.** In the terminal the arrows pick the run Enter opens,
  and Esc leaves the picker. The page has no highlighted row: Enter opens
  the top match, Esc clears the search and, with it already empty, leaves
  the box, and `/` puts the cursor in the box.
- **Switching the model.** The terminal's `/model` and the menu on the
  page's model name list the same saved models (`savedModels`) and save a
  pick the same way. `/model` also opens every provider's models; the page
  names `drsh model` for that, since a new provider needs a key and the
  browser never takes one. This is setup, not a run's view, so it has no row
  in the table; `setup.spec.js` tests it.
- **A reshape while it is written.** It is one call with no tree or tail, so
  the terminal shows the spinner planning has. The page shows its run frame
  with the one phase, Summarize.
- **Comparing reports.** The page's compare shows any two finished reports
  side by side, each with its question, and its "citations" button switches
  inline source links in sync with the reading view. The terminal has no room for two columns of prose, and its
  scrollback keeps both reports; `compare.spec.js` tests the page's.
- **Running a question again.** The page's "run again", on a finished run,
  fills the start screen with that run's question and sites. The terminal has
  question recall instead: Up and Down at `research ▸` bring back the earlier
  questions. "research →" beside each of the Audit's further searches does
  the same with that search as the question; `/audit` in the terminal prints
  them as text to copy. A run being watched has neither button.
  `again.spec.js` tests the page's.
- **Staging an audited source to revisit.** A source open in the page's
  Audit inspector has "revisit in next run" (`offerRevisit`), which stages
  its saved capture as the Knowledge Base drawer does. The terminal's audit
  is text with no inspector; there `/kb` finds and stages the page. A run
  being watched has no button. `revisit.spec.js` tests the page's.
- **Checking a question against past runs.** The page's Knowledge Base
  drawer has a "prior runs" mode (`/api/kb/check`) beside its saved-sources
  search. The terminal's `/kb` searches saved sources only: there the
  check is `drsh kb check`, and the brief names an earlier run of the
  question already (`prior-run`). `/kb` is for staging pages to read again,
  which the check does not do.
- **Filtering saved sources.** The page's Knowledge Base drawer narrows its
  sources by site, cited, full text and run date (`kbFilters`), and to the latest
  run's (`kbLatest`). The terminal's `/kb`
  has only one run's sources (`/kb --latest`, or the open report's) and its
  picker's filter over the pages found; there the filters are
  `drsh kb search`'s flags. `kb.spec.js` tests the page's.
- **Update notice.** A newer release is named on the terminal's start
  screen (`ui.UpdateNote`) and in `drsh serve`'s banner, never on the page.
  The terminal that launched serve already says it, and the page is about
  runs, not about the binary serving it.

## Tests

- `TestSurfacesParity` (`internal/ui/surfaces_test.go`) reads this table. It
  fails when:
  - a feature's ID has no `data-feature` marker on the page;
  - the page has a marker the table does not list;
  - a feature has no tagged test in `parity.spec.js`;
  - a Go function the table names no longer exists in `internal/ui`.

  It checks structure only: a marker can sit on dead code. What a feature
  does is checked by the browser test.
- `make web` runs `internal/web/browser/parity.spec.js` in Chromium,
  hermetically. The page's requests are answered from
  `testdata/run.jsonl`, a recorded run's events. `make verify` runs it, and
  skips it when Node or Playwright's Chromium is missing. CI's "Browser
  tests" job always runs it.
- The terminal's side is tested in `internal/ui` (`tail_test.go`,
  `phaseview_test.go`, `render_test.go`, `screen_test.go`).
