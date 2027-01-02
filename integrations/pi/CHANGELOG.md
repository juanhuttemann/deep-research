# Changelog

Changes to the Pi extension, `@juanhuttemann/pi-deep-research`. Pi shows
the sections newer than the version you had in its "Extension Updates"
notice when a session starts. Versions before 0.3.0 are listed under
"Pi extension" in the repository's
[CHANGELOG](https://github.com/juanhuttemann/deep-research/blob/main/CHANGELOG.md).

## [Unreleased]

## [0.37.2] - 2027-01-02

### Fixed

- The README now says that `/research` opens the settings screen only without flags, whatever you chose in `/research-confirm`.

## [0.37.1] - 2026-12-31

### Changed

- With a drsh that prices them, a run's cost and its dollar cap include paid searches and page reads.

### Fixed

- The expanded result card shows how each revisited page went even when its address is very long.
- `/research-kb list --model` accepts a quoted name, with or without spaces, instead of searching for the quotes too.

## [0.37.0] - 2026-12-31

### Added

- With a `drsh` that has the setting, the settings screen offers "papers", which searches arXiv and PubMed beside the web.

## [0.36.2] - 2026-12-31

### Changed

- Simplified the README cover diagram (`pi-cover.png`) to four stages with a focal fact-check gate and a cleaner knowledge base loop.
- Updated the package description and README opening to lead with the Pi research workflow, moving the `drsh` introduction under Install.
- Removed per-feature `drsh` minimum version callouts from the README, keeping a single `drsh update` note under Install.

## [0.36.1] - 2026-12-31

### Changed

- Updated package metadata (`description`, `keywords`, and `homepage` pointing to `https://drsh.app/docs/pi/`) and refreshed the README title, summary, and compatibility section.

### Fixed

- Fixed three command table rows in the README where unescaped `|` characters split table columns on `pi.dev`.

## [0.36.0] - 2026-12-30

### Added

- With a `drsh` that has the setting, the settings screen offers "resolve conflicts", and a run marks the searches it makes for contradicted claims and counts them apart.

## [0.35.4] - 2026-12-30

### Fixed

- Listing saved runs with filters that match none now says so and names the filters, instead of saying there are no saved runs.
- `/research-watch` on a saved report with `drsh` older than 0.80.0 no longer opens a browser tab that stops working at once; it says which version it needs.

## [0.35.3] - 2026-12-30

### Changed

- The README's screenshot of a run shows the estimated cost and the `/research-watch` line.

### Fixed

- `none` effort on a model that cannot turn thinking off, such as Gemini 3.1 Pro, now always asks for its lowest level, and the run's view and Pi's answer say which. Some providers were left at the model's default level.
- A revisited page still shows which reader read it when the run saved it at `https://` and it was picked at `http://`, or the other way round.

## [0.35.2] - 2026-12-30

### Fixed

- A dollar cap (`max_cost_usd`) now stops a run on one of Pi's models when Pi knows its price, counting the clarifying questions and the plan. It needs a `drsh` newer than 0.94.0; models with no price or paid by a subscription still get the warning, and the settings screen says why.

## [0.35.1] - 2026-12-29

### Fixed

- `/research-doctor` still offers to set up search when only a `model_fallback` backup, which newer `drsh` versions list as a `fallback` line, passes its check.

## [0.35.0] - 2026-12-29

### Added

- `/research-kb --latest [query]`, and `latest` on `research_kb`, list or search the sources of the session's last finished run, or of the newest saved one, without a path.

### Fixed

- `/research-doctor` no longer puts a password or key from the SearXNG or Firecrawl address in the conversation, which goes to the model, with any `drsh` version.

## [0.34.1] - 2026-12-28

- Locating `drsh` after installation now honours `DEEP_RESEARCH_BIN_DIR` when running as root or on Termux, matching `install.sh`.

## [0.34.0] - 2026-12-28

### Added

- `/research-audit` and the `research_audit` tool show a finished run's fact-check offline: verdicts, quotes, sources, and what was blocked and why. Filter with `--claims` and `--sources`, and pick a saved report when the session has none.

### Fixed

- When a run's analysis lists no claims, Pi no longer counts a statement as supported if its quote is missing or was not found in the page it cites. It is shown as insufficient, with the reason.

## [0.33.0] - 2026-12-27

- List or search all captures from a single finished run in `research_kb` (`action: "search"`, `run`) and `/research-kb --run <run-folder | run.json> [query]` with drsh 0.86.0 or newer.

## [0.32.0] - 2026-12-27

- Use `/research-delete` to pick a finished run or stopped checkpoint, or give its path. Pi asks you to confirm before deleting it.

## [0.31.1] - 2026-12-27

- `research_kb` and `/research-kb` now label partial matches with their coverage and list missing terms when provided by drsh.

### Changed

- The README's Use section explains how to set a PDF page target, enable report images and find the confirmation setting for runs Pi starts.

## [0.31.0] - 2026-12-27

- Pi shows each run's recorded model in knowledge base lists and checks, plan review and the `/research-reshape` and `/research-watch` report pickers.

## [0.30.0] - 2026-12-27

### Added

- In Pi, `/research-watch`, `/research-reshape`, `research_reshape` and `research_ask` now accept a finished run folder as well as its `.json` path.

## [0.29.0] - 2026-12-26

### Added

- Use `/research --revisit` with repeated flags or comma-separated session references and capture IDs. Expand the result card to see how each page was read.
- Filter saved runs by model name with `/research-kb list --model` or the `model` parameter of `research_kb` with `action: "list"`.

### Changed

- The README now explains the PDF page count and optional image summary on the result card.

## [0.28.0] - 2026-12-26

### Added

- Open a finished report with `/research-watch run.json` or pick one in a fresh session. When live events expire, `/research-watch` opens the session's saved report.
- Filter saved runs by title or question, mode, confidence and blocked conclusions or recommendations in `research_kb` and `/research-kb list` with drsh 0.78.0 or newer.

## [0.27.3] - 2026-12-26

### Fixed

- Research at `default` effort now uses the session's thinking level, or `medium` if session thinking is off, adjusted to the research model's supported levels. Explicit `none` still turns thinking off.

## [0.27.2] - 2026-12-26

### Changed

- Package releases now publish with npm provenance attestations via GitHub Actions trusted publishing.

## [0.27.1] - 2026-12-25

### Fixed

- A result whose PDF missed its page target because of images says so: `images take part of the pages asked`, or `room was kept for 3 images, 1 used`.
- The plan review shows the PDF length asked for with `--pages` (`pdf about 10 pages`), on its own line under the budgets.

## [0.27.0] - 2026-12-25

### Added

- `/research-kb list` (`--state`, `--limit`) and Pi's `research_kb` list the saved
  runs of every session, with each one's file to ask about, reshape or resume.
  Needs drsh 0.76.0 or newer.
- `/research-reshape` without a path lists the finished reports of earlier
  sessions to pick from when the session has none of its own. Needs drsh 0.76.0
  or newer.

## [0.26.0] - 2026-12-25

### Added

- Rewrite finished reports in another format, length, or table amount in one call via chat or `/research-reshape` (`--format`, `--words`, `--pages`, `--tables`, `--effort`). The new report is saved beside the run for follow-ups; requires drsh 0.56.0+ (0.66.0+ for `--pages`).
- Filter saved-run searches by domain, cited status, and saved full text using `--domains`, `--cited`, and `--full-text` in `/research-kb` or `research_kb`. Requires drsh 0.75.0+.
- `/research-watch` opens the research run in the browser: its live progress,
  then its report and audit. It works at any moment of a run once its search
  has started, and on the session's last run for a day after it ended. The
  run's view in Pi names the command, then the page's address. The page stays
  up until the Pi session ends or `/research-watch stop`. Needs drsh 0.77.0 or
  newer.

### Changed

- `/research-kb` treats leading `--` arguments as flags; prefix literal `--` search terms with `--` (for example, `/research-kb -- --race`).
- The README's settings screenshot shows the max tokens and max cost rows.
- Each run's question and progress events are now also kept in
  `~/.deep-research/live`, for `/research-watch`, until a later run deletes
  those that ended over a day ago. Start Pi with `DEEP_RESEARCH_LIVE_RUNS=false`
  to turn that and the command off.

## [0.25.0] - 2026-12-24

### Added

- A run's spending caps can be seen and set from Pi: "max tokens" and "max
  cost" on the settings screen, `--max-tokens` and `--max-cost-usd` on
  `/research`, and `max_tokens` and `max_cost_usd` when you ask the agent for a
  cap. They cover the questions, the plan and the run, and a run resumed in the
  same session keeps them. An agent's cap above the one you configured shows the
  settings screen first.
- Pi says when a dollar cap cannot stop a run: drsh does not know the price of
  Pi's models, so only max tokens can stop a run on one. The settings screen, the
  run's view and the agent's result say so.

## [0.24.0] - 2026-12-24

### Added

- With drsh searching through your own OpenSERP, Pi does not offer to set up a
  SearXNG in its place. `/research-doctor` says what to do when it does not
  answer.
- When your SearXNG fails, or drsh uses public SearXNG instances, and a
  `search_fallback` answers, Pi starts the run without asking and does not offer
  to set up a SearXNG. With public instances first, this needs a drsh that lists
  `search_fallback` in `drsh settings`.

## [0.23.0] - 2026-12-23

### Added

- With drsh searching through your own degoog, Pi does not offer to set up a
  SearXNG in its place. `/research-doctor` says what to do when the degoog
  does not answer.

### Fixed

- When your SearXNG is running but its search engines refuse it (CAPTCHA, too
  many requests), Pi no longer offers to set up a SearXNG. It names the
  engines and asks whether to cancel the run, run anyway or change the search
  engine. `/research-doctor` explains it and says what to do. "Don't ask
  again", chosen for the setup offer, silences this question too.

## [0.22.0] - 2026-12-23

### Added

- A run's result tells Pi's agent what read its pages ("Pages read by:
  firecrawl 13, liteparse 1; 2 kept as search snippets."), and names the
  reader of each page read again from an earlier run.
- A run's live view shows the estimated cost beside the tokens when drsh knows
  the model's price.
- `/research-resume` with nothing to resume in the session (a new one, or its
  last run finished) lists the stopped runs saved by any session, newest
  first, for you to pick one. It used to ask for the checkpoint's path.

### Fixed

- A run on drsh's own configured model shows the tokens it used on its card,
  with the estimated cost when drsh knows the model's price. It showed neither.
- A page read again no longer says "reader unknown" when its readers are
  known. With the next drsh it names both; with an older one it says they are
  not both known to be the built-in page reader.
- `research_doctor` still says when LiteParse is not set up with the next
  drsh, whose check always shows what reads PDFs.

## [0.21.0] - 2026-12-22

### Added

- Ask Pi how deep research is set up ("is LiteParse set up for PDFs?", "why
  does search fail?"): a new `research_doctor` tool lets it run the same
  check as `/research-doctor` and points it at the guide for your drsh
  version. It only reports; `/research-doctor` still offers to set up search.
  Credentials in a service's address (`http://user:password@host`) are taken
  out of what it tells Pi.
- The README says how to have PDFs read with LiteParse.

### Changed

- Pi's agent is told not to inspect the drsh binary to answer setup
  questions, and never to read or print credentials (`auth.json`, `.env`, API
  keys in config files). This makes a key ending up in the conversation less
  likely; it cannot rule it out.

## [0.20.1] - 2026-12-22

### Changed

- The package description and README open with what drsh is: a free,
  open-source deep research CLI that checks claims against the pages it read.
- The README's screenshots show the current screens, with a new example
  question, and the plan's "Refine…" box suggests a new example.

## [0.20.0] - 2026-12-22

### Added

- An `images` setting adds optional licensed Wikimedia Commons illustrations
  to checked reports (`images` tool parameter, `/research --images on`, and
  the settings screen; off by default). Requires a vision-capable research
  model that passes drsh's pixel-input probe; results show approved image
  captions, credits and local asset paths.
- A pages setting asks drsh for a PDF of about N pages, citations
  included: the `pages` parameter of the research tool, `/research
  --pages 10` and a row on the settings screen. Choosing pages there
  puts words at auto, and words put pages back. Needs a drsh with
  `--pages`.
- The result says how many pages the run's PDF has, with the target
  beside it, and when the provider cut the report off at its output
  limit.

### Changed

- The package's homepage on npm and pi.dev is drsh's site, <https://drsh.app>.
- The installer is downloaded from, and shown as, `https://drsh.app/install.sh`
  and `install.ps1`, which serve the same scripts as the repository.

### Fixed

- Asked to research something and open the PDF report, the agent no
  longer says the research tool writes only Markdown and asks which
  converter to use: the tool now tells it, before a run, that each
  finished run saves the report as `.md`, `.pdf` and `.json` and lists
  their paths. This holds before drsh is installed too.
- The agent no longer stops to ask whether to reuse saved pages when the
  only earlier runs it finds are narrower than the question: it asks only
  when an earlier run researched this same question, and otherwise starts
  the run.

## [0.19.3] - 2026-12-21

### Security

- The extension's development dependencies moved past the `semver`
  advisory `npm audit` reported. The published package never included it:
  Pi itself provides it when the extension runs.

## [0.19.2] - 2026-12-21

### Fixed

- The footer says whether the agent's research starts or asks first:
  "always asks first", "asks if standard/deep" or "starts without asking",
  followed by "change: /research-confirm". The confirmation picker lists
  what is asked about whatever you pick: reading earlier runs' pages
  again, a model you didn't choose, or a depth above your default.

## [0.19.1] - 2026-12-21

### Fixed

- Pi opens the research approval picker from chat only for an explicit
  preference-change request. Research scope questions continue through
  the conversation, and the footer names the current approval policy.

- A run continued with answers to clarifying questions returned to Pi's
  agent counts the clarifier's spending in its totals and spending caps,
  both with no UI and when it started without asking.

## [0.19.0] - 2026-12-21

### Added

- The first interactive agent research call asks when research should ask
  first, with "Only ask for big research" recommended. Your choice is saved
  and the run continues under it. The agent's settings screen has an
  editable global confirmation row. When asked in chat, Pi can open the
  same confirmation picker with `research_confirm`; only your selection
  changes the setting. The footer, unattended plan and tool result name
  `/research-confirm` so it is easy to find the choice again.

## [0.18.0] - 2026-12-20

### Added

- `/research-confirm` picks when a run the agent starts asks you first:
  "Always ask me", "Only ask for big research" or "Don't ask me". The
  choice holds for every session, Pi's footer shows it unless it is
  "Always ask me", and the agent cannot change it. A run that starts
  without asking shows its plan above the editor, stops with Esc or
  `/research-stop`, and sends its clarifying questions to the agent. The
  settings screen still comes first for pages to read again, a model the
  agent named that is not your choice, or a depth above your default.
  `/research` always shows it. The agent can skip the settings screen for
  one run when you ask (`confirm_settings: false`).

### Changed

- **New default: "Only ask for big research".** Instant and quick runs
  the agent starts no longer show the settings screen or the plan review:
  they just start. Standard and deep runs still ask first. Pick "Always
  ask me" with `/research-confirm` to keep the old behaviour.
- When a run's clarifying questions go back to the agent (a run with no UI,
  or one that started without asking), the agent answers those your request
  already answers and asks you only the rest.
- The agent sizes a research run to the request instead of leaving the
  depth at your default: a single fact, date, version or definition runs
  `instant`, a short sourced answer `quick`, and a question with several
  sides your default. It may go lighter than your default on its own, but
  heavier only when you ask, and your own choice always wins. It says an
  instant answer is not fact-checked when it answers from one. With drsh
  newer than 0.62.0, the depth's description also says what a run does
  at each depth.
- A run's events and its `.json` file now carry an optional `cost_usd`, the
  estimated cost of the run in US dollars, when drsh knows the model's price
  (drsh's `max_tokens` and `max_cost_usd` caps rest on it). It is absent for a
  model with no known price. The extension accepts it and does not show it
  yet.

## [0.17.0] - 2026-12-16

### Added

- The earlier and related runs research_kb check lists, and the earlier
  runs under the plan, now give each run's confidence and how many of its
  conclusions and recommendations the fact-check blocked ("medium
  confidence · 2 blocked"), as drsh shows them, when the run's file says
  (drsh 0.58.0 or newer).

### Fixed

- With a drsh newer than 0.60.2, the agent is no longer told a computed
  figure as a fact when the report left it out of its Key figures because
  the run's answer was decided against it. It is named as left out, with
  the reason.

## [0.16.0] - 2026-12-14

### Added

- With a drsh newer than 0.57.0, the agent is told when every source of an
  approved conclusion or recommendation comes from one site or owner, so it
  can say so. It is information, not a fault in the answer.

### Fixed

- `research_kb` (`action: "check"`) no longer tells the agent that a reworded
  question is found only by `action: "search"` right above the related past
  runs it lists, and its description now says `check` lists runs worded
  differently when there is no run of the same question.
- A number setting given a value it does not take (in `/research` flags or
  the tool's parameters) now says what it takes, as drsh does: "must be at
  least 0", "must be between 1 and 3" or "is not a whole number". It no
  longer lists only the common values, as if `--sources 7` would be refused.

## [0.15.3] - 2026-12-14

### Changed

- With a drsh newer than 0.56.0, `research_ask` continues the run's saved
  conversation: it is answered with the earlier questions about that run in
  view, and the question is saved with them, where the terminal and the serve
  page show it.

## [0.15.2] - 2026-12-13

### Fixed

- A finished run no longer lists a statement as not established when the
  report already gives the part of it the sources support.

## [0.15.1] - 2026-12-11

### Security

- The extension's development dependencies moved past the `cross-spawn`
  and `minimatch` advisories `npm audit` reported. The published package
  never included them: Pi itself provides them when the extension runs.

## [0.15.0] - 2026-12-11

### Fixed

- The settings screen offered to read again any page the agent's last
  saved-research search listed, as "found by" it: a page holding only half
  the search's words, about another subject, showed on a question never
  researched before. It offers a page that holds every word; the rest when
  the user asks to read pages again, or when the agent names one.

### Changed

- A run the agent starts is drawn in its tool call's row, and Pi's working
  line names its stage (`Researching · Planning`). It was drawn above the
  editor, right on Pi's own loader: two spinners, one naming the stage and
  one only "Working", with the stage in the footer a third time. A
  `/research` run, which goes in the background, keeps its view above the
  editor, and so does a call another tool made (a Code Mode script's),
  which Pi gives no row of its own.
- Start on the settings screen is a button, set apart from the settings
  and filled while the cursor is on it, and the question under it is bold,
  with a blank line before the settings: both read as one more setting.
- A long row on the settings screen (the question, the pages to revisit)
  wraps under its own text, not back to the screen's edge.
- The plan review the same: "Run this plan" is a button, set apart from
  Refine, Edit and Cancel, and the plan above it wraps each line under its
  own text, the sub-topics bold, a blank line between the settings, the
  reading and the sub-topics. Where a label leaves its text too little
  room (a narrow terminal), the row wraps at the full width instead.

## [0.14.1] - 2026-12-08

### Changed

- The model is told that a gap a run could not close is not proof that
  something does not exist, and to report it as unknown.

## [0.14.0] - 2026-12-08

### Added

- `research_kb` (`action: "check"`) now lists related/paraphrased past runs
  with their verbatim questions when `drsh kb check` finds no exact match
  (plan review remains exact-only; older drsh binaries without `related`
  continue to work unchanged).

## [0.13.0] - 2026-12-05

### Added

- An `effort` parameter and settings row (`auto`, `none`, `minimal`, `low`,
  `medium`, `high`, `xhigh`, `max`): caps each pipeline phase's reasoning
  effort for a research run while keeping lighter phases at their configured
  level. Needs a drsh with `--effort`; an older one has no such setting.

## [0.12.0] - 2026-12-04

### Added

- A reviewed research's report counts the planning done before it: the
  clarifying questions' cost goes back to drsh with the answers, and the
  plan carries its own, so the run's Plan stage has every planning call,
  a refinement that failed after it was billed included.

- A `concurrency` parameter and settings row: how many searches a research
  runs at once, from 1 up to the user's configured `concurrency` (an agent
  can lower it, never raise it); below 3 it also limits model calls. The
  live view shows, in drsh's words, when drsh slows down because the model
  or the search engine answered 429 ("⇣ model calls: 6 at once, down from
  8"). Needs drsh with rate limits; an older one has no such setting or
  line.

## [0.11.1] - 2026-12-03

### Fixed

- Reports of a research run said the model ran `via 127.0.0.1`, the
  extension's local bridge. The bridge now tells drsh it runs inside Pi,
  and the report reads `Pi <id> (<provider>)`, e.g.
  `Pi vendor/model (openrouter)`. Needs a drsh with the `harness` key;
  an older one ignores it.

## [0.11.0] - 2026-12-01

### Changed

- Pi's result card shows supported claims first and breaks down insufficient
  claims by cause. Expand the card for all claims and the saved reason
  beneath each unconfirmed claim.

## [0.10.0] - 2026-12-01

### Added

- "Refine…" in the plan review: say in words what to change, and the plan is
  made again for it. Needs drsh 0.46.

### Fixed

- The plan review shows the answers given to the clarifying questions. An
  answer typed under "Other…" left no sign of having been taken.

### Changed

- The image in pi.dev's package list is one that can be read at its size: the
  stages of a run. The README keeps the diagram.
- The cover shows that a plan can be refined, and the README's screens are
  taken again: the plan review with Refine…, and the settings with the
  question and the model.

## [0.9.0] - 2026-12-01

### Changed

- The fact-check's parallel calls have a row each in the live view, with
  what each judges and how far it is. They shared one line and took it in
  turn several times a second, which read as one call starting over. Needs
  drsh 0.45; an older one keeps the single line.

## [0.8.2] - 2026-12-01

### Fixed

- A fresh run starts when you press Start. When the agent had searched
  the saved runs first, that search alone made Start stop at "No saved pages
  selected", even after you had asked for a new run. It asks only when you
  asked for pages to be read again and selected none, or left out one you
  named.

## [0.8.1] - 2026-11-30

### Changed

- The package's description and the README's opening say what the extension
  is for, and the README is a third as long.

### Fixed

- The agent is told to search the saved runs (`research_kb`, offline)
  before a new `deep_research` run, then to check for the same question,
  and to ask when an earlier run already covers it, unless you asked for a
  fresh run. Nothing told it to, so it could start a run on a question
  already researched.
- `research_kb` and the plan review no longer count files that are not runs
  as ones that could not be read, with a drsh that tells them apart. A
  search that finds nothing says how many files could not be read.

## [0.8.0] - 2026-11-30

### Added

- `research_kb` and `/research-kb` search the sources earlier
  runs saved, offline, through `drsh kb` (drsh 0.44.0 or newer): each
  page with its run and run date, whether that run cited it, what text was
  kept, and on `show` the fact-check's quotes with their verdicts and claim
  statuses. They need no model and work before drsh's settings load. A
  drsh without the command is asked to `drsh update`.
- The plan review says when the question was researched before: the
  earlier runs of the same question (ignoring case and spacing) under the
  extension's runs, newest first, each complete, failed or stopped, from
  `drsh kb check`. It is advice: the run still searches afresh, and
  nothing of the earlier runs reaches it. A check that cannot be made
  (an old drsh, past three seconds) says so instead of saying nothing.
  `research_kb` and `/research-kb` take `check` too.
- `deep_research` takes `revisit`: the ids of pages from earlier runs
  (`research_kb` search) to read again, live, before the search (drsh's
  `--revisit`). The start screen names each page on a `revisit` row, where
  the user unticks any, and Start approves the rest. The plan review lists
  them, and the result says how each went and whether its extracted text
  matches the saved capture. Refused with no UI, where nobody can approve
  the pages; an id that does not resolve fails before the start screen.
- The start screen offers the pages of the last `research_kb` search (under
  your last message or the one before it), none ticked, to read again: in
  live runs an agent asked to revisit what it had just found left the
  pages off about half its calls, and the screen could not put them back.
  The list is ticked rather than edited. A finished run's result says
  how many pages were approved and read, none included.
- `research_kb` search names each capture `r1`, `r2`, … for the
  conversation, and `show` and `revisit` (of this extension's runs) take
  the names. drsh's capture ids are a few
  hundred characters of base64 each, which an agent had to copy whole
  from one turn's search into the next turn's call.

### Changed

- The package has a cover picture of how a run goes in Pi; the live run's
  screenshot is under "Ask Pi" in the README.

### Fixed

- Keep recent saved-page offers when planning fails or the plan is declined.
  Explicit reread lists such as `revisit r1 and r3` set the initial
  selection, including names from older searches. Start asks before
  proceeding with any requested page unselected. With no
  UI, an explicit reread request is refused before a fresh run can start.
  Ordinal requests use one recent numbered list and ask for IDs if the
  list or result is unclear. Open-ended requests with zero selected
  require approval before starting fresh.
- When an eligible saved-page search is offered and no page is selected,
  Start asks for an explicit choice before beginning a fresh run.
- Start checks every selected revisit capture again. If one disappeared
  while the settings were open, the user can untick it and continue.

## [0.7.1] - 2026-11-29

### Changed

- The local-search request handed to the agent asks it to check search
  alone (`drsh doctor --only search`, for `✓ search` with the SearXNG's
  address), says that runs on Pi's model need no key of drsh's, and tells
  it not to read or copy credentials. It asked for the full `drsh doctor`,
  which fails on drsh's own model key, one runs on Pi's model do not use,
  and sent the agent after a key it did not need. A drsh that names no
  release of 0.42.0 or later is checked by the full doctor's search line.
  The request names the setup command and how to use a `docker` group
  added since login without sudo, and the guide is the installed drsh's
  release.
- The agent's first `deep_research` call where drsh was missing, once you
  accept the install, runs the question it was given, through the start screen; it
  failed with "call deep_research again", which cost a turn. Before drsh is
  installed the tool carries the same rules as after, among them passing
  the question as the user asked it.

## [0.7.0] - 2026-11-29

### Changed

- Where drsh's folder (`~/.local/bin`) is not on your `PATH`, the install
  offer has "Install drsh and add it to PATH", which has drsh's installer
  add it to your shell's startup file, so `drsh` runs from a new terminal
  too. After installing, what the installer said about `PATH` is shown;
  before, only what it installed was, and a terminal then could not find
  `drsh`.

## [0.6.1] - 2026-11-29

### Changed

- The local-search offer shows at once where search is off or uses public
  instances: it is read from drsh's configuration (`drsh settings`), where
  a full `drsh doctor` held the run for up to a minute with only the footer
  saying anything. A SearXNG you configured gets one search alone (`drsh
  doctor --only search`, up to 15s), shown as a spinner that Esc skips;
  skipped or timed out, nothing is offered and the run goes on. Before a
  run, a hosted engine is neither checked nor offered. Needs drsh 0.42.0
  or later; with an older one, only `/research-doctor` offers it.

## [0.6.0] - 2026-11-29

### Added

- Where `drsh doctor` says web search has nothing of its own (search off,
  public instances, a search that does not answer), the first run of a
  session offers to set up a local SearXNG in Docker or Podman, or start
  the one you have. Accepted, the agent does it, pointed at
  deep-research's setup guide (docs/services.md), and the run waits, to be
  called again once `drsh doctor` says search answers. "Not now" is the
  default, "Don't ask again" stops it before runs, and `/research-doctor`
  offers it each time.

### Changed

- The settings screen shows the model that answers the run on its last
  row, marked `· agent` when the agent named one, and Enter picks another
  of Pi's models, or your default, for that run. The agent could name a
  model you never saw. `/research-resume` of a run on a picked model asks
  whether to resume on it or your default; the agent's resume goes on it,
  and with Pi's UI takes no `model` (headless, a `model` given still
  applies). For one Pi can no longer use, you are asked
  before the run resumes on your default; headless, the result says so. A run on your default resumes on your default as it is
  then.
- A model Pi has no sign-in for is refused before anything runs: named by
  the agent, the call fails at once and tells it to leave `model` unset;
  chosen with `/research-model`, the run says to pick another. Pi knows
  every provider's models, so the run started and failed in its first
  call with a 502 from the extension's bridge, reported as the clarifying
  questions failing.

## [0.5.0] - 2026-11-28

### Changed

- With drsh not installed, `/research`, `/research-doctor` and the agent's
  first `deep_research` call offer to run drsh's installer, naming its
  command and where drsh goes, "Not now" first. `/research` and the doctor
  go on once it is installed; the agent is told to call again. The
  gallery's install command installs the extension only, and the first run
  stopped on an error with drsh's install command.
- `/research-doctor` checks for drsh before the model, so it offers the
  install with no model selected.
- A drsh its installer put in `~/.local/bin` (`%LOCALAPPDATA%\deep-research`
  on Windows) is found when that directory is not on Pi's `PATH`.

## [0.4.0] - 2026-11-28

### Changed

- A research the agent starts goes as `/research` does when Pi has a UI.
  The settings screen opens first, with the question as the agent worded
  it, which you can change, and the settings the agent chose marked
  `· agent`; then you review the plan (`review_plan: false` skips it when
  you ask). The run shows above the prompt with its stage in the footer.
  `/research-stop` ends it, and one run goes at a time across both. Asked
  in chat, a run went on the agent's wording and settings with no plan to
  check, and could spend its requests on a project the agent had guessed.
- The `/research` settings screen shows the question on its first row,
  and Enter changes it.
- The agent is told, of a run you cancelled or one refused because another
  is going, not to start it again unless you ask.

### Fixed

- A resumed run's card was titled "resume" and the checkpoint's path; it
  is titled by the run's question, read from the checkpoint, and the agent's
  resumed call names it under its row.
- The card said "1 sources, 0 cited" for a report that cites its source
  only in its citation list: drsh counts a source as cited when the report
  links to it, and a report with no links says nothing either way. The
  cited count is left out then, as drsh's own export does, and one source
  reads "1 source".

## [0.3.3] - 2026-11-28

### Fixed

- The package ships this changelog, so Pi's "Extension Updates" notice
  lists what changed in each release. It had none, and Pi said nothing
  about an update. The notice starts with the next release after this one,
  since Pi treats this version as the first one it has seen.

## [0.3.2] - 2026-11-28

### Fixed

- A run's card, and the text the agent gets, listed every blocked
  recommendation and conclusion in the `.json`, including the originals an
  approved revision had replaced in the report. They now name only what the
  report names as not established, as drsh picks it.

## [0.3.1] - 2026-11-28

### Changed

- `/research-model` filters its list as you type, keeping the models whose
  name holds every word typed, as drsh's own picker does. The list of every
  model Pi knows ran to hundreds of rows, read ten at a time with the
  arrows.

### Fixed

- A sub-agent's row in the live view ran past a narrow terminal and
  wrapped, its search continuing mid-word on a line of its own. The view's
  rows are now cut to the terminal's width.

## [0.3.0] - 2026-11-28

### Changed

- A `/research` run's result is drawn as a card (status, confidence, the
  claims the fact-check did not confirm, the tokens used, the run's folder)
  instead of the text sent to the model, which showed the model's
  instructions and the whole report before the agent said it again. Ctrl+O
  expands the card.
- The settings screen says what the setting under the cursor does; the plan
  review shows the depth, pages per topic, follow-ups and each sub-topic's
  search, and refuses an edit past drsh's sub-topic limit before the run
  instead of after it.
- The live view shows what the model is doing under the phase, marks
  follow-up sub-topics, folds finished sub-agents into one line once the
  search is over, shows the fact-check's tally, and counts searches only
  once the run starts. Pi's footer names the stage in one case
  (`research: Fact-checking`), and the agent names the run's folder once
  instead of every full path.

### Fixed

- The run's card and the agent counted the fact-check's raw verdicts, so a
  run whose claims were made insufficient after the check counted them
  supported beside the conclusions those claims had failed. They now count
  each claim as the run concluded it, under `claims:`.
- During the fact-check the live view still showed the analysis's last line
  with a second clock; a phase change now clears it, and the repair pass's
  call reads as revising.
- After a standard run the agent offered a deep run as the one that
  "includes a fact-check step", though the run had been checked. It now
  offers a broader run, a checked one after an instant run, and none after
  a deep one.
- A run stopped at its plan said "Nothing more was spent" beside the tokens
  the planning used; it now says web research did not start. A zero cost is
  no longer shown as `$0.0000`.
