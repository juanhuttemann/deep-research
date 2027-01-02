# Changelog

All notable changes to this project are documented here. The format is based
on Keep a Changelog, and this project adheres to Semantic Versioning.

## [Unreleased]

## [0.101.1] - 2027-01-02

- Compare on the serve page now labels replays as replays, not reports, when `drsh serve` is given the replay folder itself.
- The docs now say that the image check of `drsh doctor` and `--images on` can send the same test image more than once when the provider fails, up to `model_call_retries` more times.
- Recent runs on the serve page now shows a run's model, and its model filter finds the run, when the `.json` has the model after the sources, as a file rewritten by another program can.
- Compare on the serve page now finds a report by its title when the `.json` has the title after the timestamp.

## [0.101.0] - 2026-12-31

- `--columns "Price,License"` (runs, replays and `drsh reshape`) adds a comparison table with those columns, written from the checked claims. Its cells tell "Not found in sources", "Disputed" (with every side and its source) and "Not confirmed" apart.
- `drsh export --csv FILE` writes the table of a `--format table` run as CSV, with each cell's status, claims and sources. The `.json` has the same rows as `table`.
- Citation markers that match no source and links to pages the run did not read are now taken out of the report, and links to another address of a source go to the page the run read. The Audit and `citation_repairs` in the `.json` list them.
- When the report call fails, or its answer is refused, empty or cut off at the model's output limit, the run now delivers a report put together from its checked claims, with quotes, links, disagreements and open questions. It is marked as such, and `drsh reshape` can still write the usual one.
- Short reports (`--format brief`, or 600 words or less) are now written from the best-backed claims, and keep or leave out the sides of a conflict together.
- The last 15% of `max_tokens`, `max_cost_usd` and `run_timeout` is now kept for the report: a run that gets there skips follow-ups, rechecks and the repair pass, and says so, instead of running out before the report is written.
- `model_pricing` (`DEEP_RESEARCH_MODEL_PRICING`, as JSON) sets your own prices for models the catalog does not list or prices differently, so their cost is shown and `max_cost_usd` holds them.
- A run's cost and `max_cost_usd` now include paid searches and page reads at Exa, Tavily, Brave and hosted Firecrawl, shown as `~$0.21 (search ~$0.07)` and saved as `search_cost_usd`. `search_pricing` (`DEEP_RESEARCH_SEARCH_PRICING`, as JSON) changes the rates, and `0` leaves one out.
- `drsh config` shows the model and search prices in force and where each comes from.
- A run no longer sends the search engine the same query twice: a repeated query reuses the first answer, and is not counted as a search.
- `drsh kb domains` lists the sites your saved runs could not read, with the reasons and the setting that may help, and counts the cited papers read in full or by abstract only. It works offline and takes `--since`, `--until`, `--limit` and `--json`.
- `--replay-offline <trace or run folder>` runs a trace again with the model answers it recorded: no key, model call, search or network. It needs a trace recorded with this version or later.
- The `.json` timeline gives each page read's `status` and the `code` of its failure.
- `EVAL_MODELS=a,b make eval-replay` compares fact-check models on the same frozen cases, with a `cost_per_supported_claim` for each.

## [0.100.0] - 2026-12-31

- Simplified both README flow diagrams (`docs/images/pipeline.svg` and `docs/images/pi-cover.png`) to four stages with a focal fact-check gate, updated interfaces (`MCP`), and a non-crossing knowledge base loop.
- Added a dedicated [Deep research in Pi](https://drsh.app/docs/pi/) guide on `drsh.app` and a **Pi** install tab on the landing page.
- `drsh verify <run.json>` checks a finished run's fact-check quotes and cited sources again, offline against the page text the run saved, or with `--live` against the pages as they read now. It asks no model and never changes the run.
- `drsh verify --json` prints a receipt of what was checked, `--save` keeps it beside the run as `<run>.verify.json`, and `--strict` exits non-zero on a mismatch or an unreachable page, or when nothing could be verified.
- Text taken from web pages now reaches the model between delimiters with a random code made for each call, and the model is told to treat it as evidence, never as instructions. This makes it harder for a page to pass its text off as part of the prompt.
- The built-in page reader reads at most 2 pages at once from one site, and leaves a site that answers 429 alone for a few seconds before its next page.
- `respect_robots: true` (`DEEP_RESEARCH_RESPECT_ROBOTS`) has the built-in page reader, `drsh verify --live` included, keep to each site's `robots.txt`: a disallowed page keeps its search snippet, and `Crawl-delay` is followed up to 5 seconds. It is off by default.
- Sub-topics that academic papers answer now search arXiv and PubMed beside the web and read the papers' open full text, within the same page budget. `--academic auto|on|off` (`academic`, `DEEP_RESEARCH_ACADEMIC`, and the start screens) sets it for every sub-topic or none; the default `auto` stays off when the search engine is one you run yourself.
- `unpaywall_email` (`UNPAYWALL_EMAIL`) also looks for open copies of paywalled papers on Unpaywall. The address is sent only there, and without it Unpaywall is not used.
- Each paper in the `.json` has a `paper` object with its identifiers, date and `coverage` (`full_text`, `abstract_only` or `inaccessible`), shown in the Audit and beside the citation in the report. A preprint and its journal version count as one source.
- drsh installs with Homebrew (`brew install juanhuttemann/tap/drsh`) or from the `.deb` and `.rpm` files attached to each release, for amd64 and arm64.
- `drsh update` leaves a drsh installed by Homebrew, dpkg or rpm alone and prints the command that upgrades it. `drsh update --check` and the "is available" line name that command too.
- The Audit and `evidence_strength` in the `.json` rate the evidence behind each claim and approved statement from 0 to 100, with the reasons. It is information only and changes no verdict or confidence.
- Claims now carry an `assertion_strength` (`established`, `reported`, `tentative` or `speculative`), shown in the Audit, and the report is told to keep the hedge of a tentative or speculative one.
- Sources read by the built-in reader or the browser have the `published` and `modified` dates their pages give, in the Audit and the `.json`. When the sides of a conflict were published a year or more apart, the Audit says which source may be outdated.
- Excerpts of long pages now keep up to 15% of their room for the page's corrections, limitations and methods.
- A supported claim is no longer marked contradicted when another page says the same with an overlapping figure, such as 20–30% beside 25%.

## [0.99.0] - 2026-12-30

- When the fact-check finds claims contradicted or disputed, a deep run now makes up to 2 more searches for what would settle them and judges those claims again, in 2 more model requests. `--resolve-conflicts auto|on|off` (`resolve_conflicts`, `DEEP_RESEARCH_RESOLVE_CONFLICTS`, and the start screens) turns it on at every checked depth or off.
- `drsh audit`, the page's Audit and `conflict_round` in the `.json` show each contradicted claim's status before and after, with the searches made for it, or why there were none.
- The follow-up searches are now chosen knowing which searches were tried, what failed and how much of the run's caps is left.
- `drsh mcp` is an MCP server on stdin and stdout, for Claude Desktop, Cursor, VS Code and other MCP clients. Its tools start, follow, cancel, resume, list and read fact-checked runs, ask about a finished one, and search saved sources (`research_start`, `research_status`, `research_result`, `research_cancel`, `research_list`, `research_ask`, `kb_search`, `kb_show`).
- `drsh mcp` keeps its runs in `~/.deep-research/runs` unless `--reports` names another folder. Its `--max-tokens` and `--max-cost-usd`, or the configured caps, hold each run and all the questions about one run, and a tool call can only lower them.

## [0.98.0] - 2026-12-30

- `models.<phase>` in `config.yaml` (`DEEP_RESEARCH_MODEL_<PHASE>`) gives a phase such as `plan`, `fact_check` or `summarize` a model of its own, as `provider` or `provider:model`. If it fails, the phase goes on to the `model_fallback` backups, never to the main model.
- `models.recheck` has a model of your choice judge again, in one more call, the claims the fact-check found contradicted or disputed. A claim it gives no verdict for is withheld as `insufficient`.
- `fact_check_max_calls` (3 to 8) caps how many calls the fact-check is split into, to save requests on a provider with a daily cap.
- `drsh config` lists the phase models and where their keys come from, `drsh doctor --only model` checks each one, and the `.json` names the models of each stage when any are set.
- `drsh setup model --fallback` checks each backup before saving, with the free check of `drsh doctor --only model`. If one fails it exits with an error and saves nothing; the new `--no-check` saves without checking.
- The deep-research skill and `docs/usage.md` now say that `--plan-only` with images on can make one or two model requests for the vision check besides the planner's, and none once a pass is cached.
- `docs/usage.md` now says that `drsh update` and `drsh update --check` print the status line first, and "What's new:" after it only when there is a newer release.
- `docs/usage.md` now says that the terminal brief shows only the corrected question, and that the plan's review in `drsh serve` also marks what you typed.
- `drsh kb list` and `drsh kb check` now read a run's model, tier, confidence, date and blocked count when its `.json` has them after the sources, as a file rewritten by another program can. They were shown as missing, and a filter on one left the run out.

## [0.97.0] - 2026-12-30

- `drsh kb search --since` and `--until` keep the search to sources of runs from a period, with the same dates, times and ages as `drsh kb list`. The Knowledge Base drawer in `drsh serve` has the date menu of Recent runs, and `GET /api/kb/search` takes `since` and `until`.
- Recent runs in `drsh serve` shows how many finished runs match a search or filter, or are saved when there are more than the list shows, with their total tokens and estimated cost. `GET /api/runs` sends these in `X-Total-Count`, `X-Total-Tokens`, `X-Priced-Runs` and `X-Total-Cost-USD` headers.
- In the backups step of `drsh setup model`, `m` chooses another model of a provider, from its list or by typing the ID. It offered only each provider's default model, or the one in `config.yaml`.
- `model_fallback` now takes `custom:<model>`, a model on the server your `custom` key was stored for, and `drsh setup model` offers it. Storing a `custom` key for another address moves the backup there.
- After saving, `drsh setup model` lists the `model_fallback` backups under "A run now uses", in the order they are tried, or `none`. A list set in `DEEP_RESEARCH_MODEL_FALLBACK` is shown in place of the saved one.
- `drsh setup model` checks each `model_fallback` backup before saving, with the free check of `drsh doctor --only model`. If one fails, you can check again, edit, save anyway or quit.
- In Hebrew and Arabic numbered lists in the PDF, the period or parenthesis now stands between the number and the text. It was on the number's outer side.
- Hebrew and Arabic lines copied from the PDF in MuPDF-based viewers stay on one line. They broke before a number, a bracket or a list item's text.
- A page found at both its `http://` and `https://` addresses now counts as one source: it is analyzed once and has one entry in the report's citations and in the `.json`'s `citations` and `pages`. Runs already saved keep their entries.
- `drsh kb` groups a page's `http://` and `https://` captures as one source, and `canonical_url` is the `https://` address for both. The search index is rebuilt once.
- In `drsh serve`, deleting a run also unstages its pages from **revisit in next run**. If a staged page's run is gone or changed for another reason, the launch is refused before any model call and the start screen names the page to remove.
- In `drsh serve`, a report no longer keeps a bare "see", "per" or "cf." after a semicolon and "and" or "or" when its claim ID is hidden: "(see [c2]; and see [c3]; or steam)" reads "(steam)" instead of "(see; or steam)".
- On drsh.app, a docs search result or link for a heading its guide repeats, such as "Start the container" in Search and scraping, opens its own section instead of the first with that name. Links to the Search section of Getting started now open it too.
- With a Pi model that cannot turn thinking off, such as Gemini 3.1 Pro, `none` effort now always asks for the model's lowest level, and the run's view and Pi's answer say which. Some providers were left at the model's default level.
- The deep-research agent skill lists every flag `--plan` and `--resume` refuse, and says to give `--domains`, `--revisit` and `--images` with `--plan-only`. Agents following it could add one to the later command, which failed.

## [0.96.0] - 2026-12-30

- `drsh setup model` now has a step for the `model_fallback` backups after the model: pick the providers with a stored key, or a local Ollama model, in the order to try them, or no fallback. The review shows them before anything is saved, and warns when a Claude model is picked while `model_fallback` is set.
- Recent runs in `drsh serve` can be filtered by date: the last 24 hours, 7 days or 30 days, or custom dates. `GET /api/runs` takes `since` and `until` with the same dates, times and ages as `drsh list`.
- `drsh config`, `drsh doctor` and `drsh setup model --fallback` no longer show the password of an address pasted as a `model_fallback` model when the part after a comma in it starts with a provider's name, as in `ollama:`. Such a list is now refused.
- `drsh login --keep-model` no longer replaces the key a configured `model_fallback` backup uses, as a key for a second `ollama` address did. It refuses and saves nothing.
- With `max_cost_usd` set, a priced model and a `model_fallback` backup with no known price, the warning now says that the cap counts the main model's calls and not those the named backup answers. It said the model's price was unknown and that only `max_tokens` could stop the run.
- The live view in a terminal wraps the spending-cap warning instead of cutting it at the screen's edge.

## [0.95.0] - 2026-12-30

- `drsh setup model --fallback nvidia,google-ai-studio` checks and saves your `model_fallback` backups in `config.yaml`, and `--fallback off` turns them off. The selected model and stored keys stay as they are.
- `drsh setup search` can now replace a `search_fallback` written in `config.yaml` as a list with one engine per line.
- `drsh config` shows where each `model_fallback` backup's key comes from, offline and without running a stored `!command` (`model.fallback_keys` in `--json`). A key variable that only a backup uses is no longer marked `(not used)`.
- `drsh kb list --since` and `--until` limit the list and its `total` to a period, with the same dates, times and ages as `drsh list`. A stopped run counts by when its checkpoint was last written.
- `drsh config`, `drsh doctor` and run messages no longer show the password of an address pasted as a `model_fallback` model without `http://`, or with a comma in the password. An entry that can be part of such an address is called by its position in the unknown-provider error.
- When a `model_fallback` provider has no stored key and an address was pasted as its model, the error and `drsh doctor` no longer show the address, which could hold a password or token. They say to correct the model instead.
- `drsh login --keep-model` no longer replaces the key runs use when their `custom` or `ollama` address comes from the environment or `config.yaml`. It refuses and saves nothing, as it did for a model picked with `drsh login`.
- `drsh audit` and `/audit` in a terminal keep their colours when a long page address wraps, and a revisited page's address continues in its own column.
- `max_cost_usd` now stops runs on Pi's models that have a price, and their estimated cost shows in the live view, the report's `.json`, the history and `drsh list`. A program that answers drsh's model calls turns this on with `harness_costs` (`DEEP_RESEARCH_HARNESS_COSTS`) and returns each call's `usage.cost`; `drsh settings` prints `harness_costs: true`.
- In a PDF, italic text in Cyrillic, Devanagari and other scripts drawn from an embedded font now copies on its own line in pdf.js, the viewer in Firefox. It got a line break before each italic word.
- Text a PDF draws from an OpenType font with CFF outlines (most `.otf` files) no longer comes out blank in MuPDF and other viewers that read fonts with FreeType. It did when the letters used called none of the font's subroutines.

## [0.94.0] - 2026-12-29

- `drsh list --since` and `--until` limit the list, its `total` and `--totals` to a period. Both take a date (`2026-01-31`), an RFC 3339 time or an age such as `24h` or `7d`.
- `drsh login --keep-model` checks and stores a provider's key without changing the model runs use, for `model_fallback` backups. In a script, `--model` may then be left out for a provider with a default model.
- `drsh doctor` and `drsh doctor --only model` now check each `model_fallback` backup, with a `fallback` line for its endpoint, key and, on a local server, model and context. A broken backup is a warning with a fix while the main model passes.
- When a `model_fallback` provider rejects its key during a run, the error now gives a `drsh login` command that replaces the key. The one it gave used the rejected key again.
- When the configuration does not load, `drsh setup search` now refuses SearXNG as the fallback if a `DEEP_RESEARCH_SEARXNG_URL` that holds only spaces hides its address, as a run does. The check asked public instances instead.
- A `.env` line with no name before its `=`, or a last line with no `=` at all, now gives the error that names the file and what to look for, instead of only `setenv: invalid argument`. `drsh init --docker` warns about it too.

## [0.93.1] - 2026-12-29

- `drsh serve` and `drsh demo --serve` now report a taken port in plain language naming the address and `--addr 127.0.0.1:0`, instead of the raw `bind: address already in use` error.
- Fact-check quote verification now matches verbatim passages like `Section 6(1)` when a scraped page puts whitespace between a Markdown link and an opening parenthesis (`[Section 6](url) (1)`), while keeping normal spaced parentheticals intact.
- Trimmed and restructured `docs/fact-checking.md` for readability, and updated its zero-claim `Answer` and `low`-confidence rules to match current behaviour.
- When your SearXNG address answers 404, as with a wrong port or path, a stopped run and `drsh doctor` now say to check `searxng_url` (`SEARXNG_URL`). When a search setting stops a run that has a `search_fallback`, both also say that the fallback is not used.
- From a working folder reached through a symbolic link, a relative `--reports` such as `../reports` no longer makes `drsh serve` name the wrong reports folder at start, or the history save the wrong path for a finished run. Runs already in the history keep the path they were saved with.
- `drsh setup`, `login`, `doctor` and model endpoint errors no longer show part of a password or key when the address has a comma in it or no `http://` in front, as in `user:password@host`.
- With search off, a key `drsh setup` stored for Firecrawl, Exa or Tavily is now used when that service reads pages, ahead of the environment's. It was ignored, so the Exa and Tavily readers were refused as having no key.
- On Windows, `drsh init --docker` now warns about a search variable in `.env` that overrides the local SearXNG when its name is not in upper case, such as `searxng_url`.
- `drsh init --docker` now warns when `.env` cannot be read, with the reason, instead of ignoring it. The files are still written.
- The environment warnings of `drsh setup` and `drsh init --docker` no longer name a variable that a run ignores because one read before it holds only spaces.
- `drsh setup` and `drsh init --docker` now warn when a `DEEP_RESEARCH_*` variable that holds only spaces hides a saved search setting, and setup's check uses the default a run would.

## [0.93.0] - 2026-12-29

- `drsh setup` and `drsh login` now include NVIDIA NIM (`nvidia`) and Google AI Studio (`google-ai-studio`) as built-in OpenAI-compatible providers.
- `model_fallback` (`DEEP_RESEARCH_MODEL_FALLBACK`) lets you list backup OpenAI-compatible providers (such as `nvidia,google-ai-studio` or `provider:model`) to switch to automatically when the primary provider hits a daily limit, auth error, rate limit, outage or stuck stream.
- `openrouter/free` now picks from OpenRouter's live free models and switches when one is rate-limited, unavailable, stuck or cut off. It never uses paid models.
- Streamed model calls now stop and retry early when a model gets stuck repeating the same passage verbatim, instead of streaming until the timeout or output limit.
- In `drsh serve`, picking a model that reads images while reviewing a plan now leaves the plan's images on when the plan has more than eight sub-topics or none with a name.
- In `drsh serve` with images on, "make the plan" on the first clarifying questions now checks that the model reads images before planning. If it does not, your answers stay on screen with the reason and images off, ready to be sent again, instead of being lost to a failed run.
- A search in bare `/kb` that finds nothing or cannot run now says so in the picker and keeps the query to correct it, instead of clearing the box and reporting only after you leave `/kb`.
- The Knowledge Base drawer in `drsh serve` has a **latest run** button that lists the newest finished run's sources without a search, or searches only them; `GET /api/kb/search` takes `latest=true` for the same.
- `drsh list --totals` adds the tokens, estimated cost and duration of every matching run, including those `--limit` leaves out; with `--json` they are in a `totals` object.
- `drsh doctor` and a run's own errors no longer show a password or key that is part of the SearXNG or Firecrawl address. The host, port and what went wrong are still shown.
- The built-in PDF reader now reads PDFs it used to give up on with `def of non-name` or a similar error, such as RFC 9110's.
- When the image check cannot reach the endpoint, or is stopped by a rejected key, spent credits or a rate limit, the error and `drsh doctor` now say what to fix instead of suggesting another model.
- `drsh login --base-url` with a provider other than `custom` or `ollama` is now an error that names `--provider custom`. It was ignored, and the key went to the provider's own endpoint.
- With a local Ollama, LM Studio or llama.cpp, each call now asks for no more output tokens than the loaded model's context has left after the prompt, instead of always 64,000. A prompt that leaves almost no room for an answer stops with "the server's context is too small for this call" before it is sent.
- With an LM Studio model that can only turn thinking on or off, the `low` and `minimal` effort levels are now sent as `none`, except on image checks; LM Studio took them as on. Set a phase to `medium` to keep its thinking.
- The planning step's line now shows its reasoning effort, as the other phases' do.
- On Windows, the command printed to plan again from saved answers now works in cmd as well as PowerShell. When only PowerShell would pass your question on unchanged, as with one about `%PATH%`, the line says so.
- On Windows, a search or page server that cannot be reached is reported without the system call's name (`connectex:`) in the reason.
- `drsh` run from a checkout of its own source no longer warns that the repo's `config/config.yaml` is not read when the checkout has Windows line endings or is at another version than the installed `drsh`.
- `drsh login`, `model`, `setup` and `doctor` now fail the model check when an OpenAI-compatible server lists its models to anyone but refuses your key, or needs one you did not give. When the check cannot tell, it passes and says that the key, or whether one is needed, was not verified.
- `drsh setup scraper` and `drsh setup search` now start from your saved search settings when a stored key cannot be read, as with a locked password manager. They started from public SearXNG, so the check asked a public instance instead of your engine.
- Ctrl-C while a bare `drsh` checks your question or its sources, or plans the research, now brings back the terminal's own screen instead of leaving it blank. Ending `drsh` with SIGTERM there does too.
- The review screen of `drsh setup` now wraps to the terminal's width. In 80 columns it cut off that a hosted service may charge for the check, where the Docker files go and how to clear an environment override.
- `drsh setup search` and `drsh setup scraper` no longer write colour codes into a pipe or a file, or when `NO_COLOR` is set or `TERM=dumb`.
- When several of your own SearXNG addresses fail in different ways, or cannot be reached, `drsh doctor` and a stopped run now name each address with what went wrong there, including the engines refusing it. The suggested fix names the address to check, and for public instances that cannot be reached it says to check the network or set up a search of your own.
- On Windows and macOS, `drsh doctor`'s fix for a small Ollama context now names the Ollama app's **Settings > Context length** first. Once that slider has been moved, the environment variable it suggested before has no effect.
- With degoog, a `--domains` site for which every engine refused the search is now listed as `search-failed` instead of `unindexed` when another site of the list is found. The reason names the engines and how each refused, with public degoog instances too.
- On a phone, the header of `drsh serve` now shows enough of the model's name to recognise it: up to 480px wide the brand shortens to "DR" and the name leaves out its vendor. The model menu still has the full name.
- `/resume` now warns when a run's saved edits can't be read and the report shown is the original, also on the start screen. `drsh audit` and `/audit` warn that they cover the original report.
- The deep-research skill's reference for a run's `.json` now covers `search_engine`, the search engine that found each source, and when it is absent.
- When searches can fall back to another engine, the start screens of the terminal and `drsh serve` now name every search engine a run may ask, hosted ones included, as in `searxng, then exa, then openserp + direct`. A list too long for the header wraps instead of being cut.

## [0.92.0] - 2026-12-29

- `/kb --latest` in a bare `drsh` lists the sources of the newest finished run, or searches only them when given a query, to inspect them or stage them for the next run. Bare `/kb` offers that list too, and the open report's sources at `ask ▸`.
- `drsh doctor --only scraper` checks page extraction, PDF reading and, when `browser_path` is set, the browser, without asking the model or a search engine. A missing or locked model or search key does not stop it.
- `drsh setup search --fallback off` (or `none`) now turns off the automatic public degoog fallback of public SearXNG. It saved `search_fallback: "auto"` instead, so if you ran it on 0.91.0, run it again.
- `make eval-replay` reports now record the analyzer's reasoning effort and a hash of its instructions when a case expects a revision, and comparing with a baseline says when they changed or the baseline lacks them.

## [0.91.0] - 2026-12-28

- When using public SearXNG (`searxng_url: auto`) with no `search_fallback` set, `drsh` now falls back automatically to public [degoog](https://github.com/degoog-org/degoog) instances whenever public SearXNG hits bot challenges or timeouts (`search_fallback: off` disables it; self-hosted SearXNG never falls back to public instances). `degoog_url: auto` also lets you use public degoog instances directly.
- `drsh demo` lets you inspect a bundled sample report offline with no configuration or API key, in the terminal, claim by claim (`--audit`), or in the browser (`--serve`).
- `install.sh` now honours `DEEP_RESEARCH_BIN_DIR` when running as root or on Termux instead of overwriting it with `/usr/local/bin` or `$PREFIX/bin`.
- `drsh kb search --latest` lists the sources the newest finished run saved, or searches only them when given a query, without looking up the run's path for `--run`.
- `drsh doctor --only model` checks the model alone, and the context of a local server, without a search, a page read or model tokens. Broken search settings or a locked search key do not stop it.
- A question typed without `-p`, such as `drsh "your question"`, still starts no run, but the error now says how to ask it: `drsh -p "your question"`.
- When no passage of a long page matches the search that found it, the check of a conclusion now gets the passage each claim was taken from, instead of often only the page's heading.
- The check of a conclusion that names a person by full name is now shown where a source gives that name even when the cited claims contain the first name as another word, such as the month in "May Smith".

## [0.90.0] - 2026-12-28

- `drsh setup`, `login`, `model` and `doctor` now fail the model check when a server on your machine or local network does not list the chosen model, and name the ones it has. Where a list does not settle it, as with hosted providers, the check passes and says that only the endpoint and key were checked.
- `drsh doctor`, the README, the configuration guide and `drsh.app` now give the right number of model requests a run can take: at most 17 with web search, plus one per failed search, and at most 35, 39 or 47 (quick, standard, deep) without it.
- Reports no longer chart parts of calendar dates, such as the day of the month of a release date, as if they were quantities.
- Choosing "local SearXNG in Docker" in `drsh setup` for the first time no longer reports a failed check: setup saves the files, prints the command that starts SearXNG, and says to check it with `drsh doctor` afterwards.

## [0.89.0] - 2026-12-28

- Published all 20 fact-check test runs (28 flagged items) at `/eval/fact-check-test/` on `drsh.app` and relabelled `/examples/copilot-55-percent/` as a known failure case rather than a real catch.
- Improved fact-checker quote matching, source recovery, and answer repair: quotes now match across inline HTML formatting tags, Markdown images abutting text, blockquote continuation markers, glued date/version metadata boundaries, and scraper line breaks before closing quotes, and tracked-parameter URLs or ref-only claims recover their fetched source pages. Cross-source sweeps now require a located quote from a different fetched page before overriding a supported claim, recorded page titles can back publication-title claims, mathematically equivalent relative-risk forms (such as an 18% increase and RR 1.18) match, missing supported premises are attached before blocking a conclusion, blocked conclusions keep supported facts and flag unanswered parts in `Answer`, and parameter-definition excerpts keep their following paragraph.
- Recognized spelled-out English compound numbers (such as "twenty-four") in both computation inputs and the conclusion figure gate, matched version wildcards like `2.x` against full versions in cited claims, and preserved whitespace after `<time>` metadata tags in direct HTML extraction.

## [0.88.0] - 2026-12-28

- Documented OpenRouter's free-tier limits (50 requests/day, 20/min, 1,000/day after buying 10 credits; about 3 runs/day at the 15-request planned maximum) and public SearXNG query visibility beside the install command on `drsh.app`, in the FAQ, and in the README and configuration guide.
- Published 3-repeat fact-checker `eval-replay` results across all 30 frozen cases (`deepseek/deepseek-v4.1-flash-1214`) in `docs/evaluation.md` with the audited raw results JSON, and added a short summary with caveats to the README and fact-checking guide.
- Added a fact-check catch example on `drsh.app` (`/examples/copilot-55-percent/`) showing a disputed developer-count claim caught against its source along with the unedited run JSON, and linked it first from the homepage and README while keeping the bar exam example live.
- The Audit view in `drsh serve` can search the open run's sources by title, address and saved text, together with the cited and not read in full filters. Opening a source from the search marks the matches in its saved text.
- When an analysis states no claims, a prose claim the checker marks verified without a quote is now passed to the report writer as unverified. This also applies when a saved run's report is written again.

## [0.87.0] - 2026-12-27

- The README links to a complete [example report](https://drsh.app/examples/moe/), now from a newer run. Sample report pages show how the run was made, its models, date and run time, and what their downloads leave out.
- Documented in the README and fact-checking guide which model checks claims, what excerpts and quote checks it uses, how claims and conclusions differ, and known failure cases, and updated the landing page summary to match.
- An analysis with no claims no longer keeps `medium` or `high` confidence in finished or partial reports: confidence is lowered to `low`, the report notes whether fallback prose verdicts ran or nothing was fact-checked, and an empty or malformed analysis is marked incomplete with a `no_conclusion` answer section.
- In `drsh serve`, Compare now has a `citations` toggle to show or hide inline source links in both compared reports, synced with Reading view.

## [0.86.0] - 2026-12-27

- Added the `/docs/fact-checking/` guide on `drsh.app` explaining how the fact-check works, what each verdict means, how to inspect the audit and its known limits, and shortened the architecture doc section to a summary and link.
- Sample report pages on `drsh.app` now include `Article` JSON-LD metadata and link to the fact-checking guide.
- When the server fails to answer a setting change in the `drsh serve` plan review, the page explains that the change was not applied and restores the settings the run will use.
- `drsh kb search --run` lists or searches one finished run's captures by JSON path or run folder under `--reports`.
- Partial matches in `drsh kb search` text output and the Knowledge Base drawer in `drsh serve` now show the percentage of query terms matched and which terms are missing.

## [0.85.0] - 2026-12-27

- Knowledge base search now requires both terms in two-word queries, checks for nearby terms in saved text and ignores link and image destinations there. Longer queries require a subject match when mixed with generic terms, and results rank by coverage before relevance.

- The terminal brief wraps the question, clarifying answers and plan changes, and keeps the launch and cancel hints visible on short screens. The Plan view also wraps answers and changes.

- In `drsh serve`, starting or refining a reviewed plan now waits for a pending model change and its image check. If the check fails, the plan stays open with images off and the reason shown.

- Use `drsh --resume-latest` to continue the newest readable checkpoint in `--reports` that another run hasn't locked.

## [0.84.0] - 2026-12-27

- In `drsh serve`, returning to the start screen after a model change now uses the refreshed images setting to decide whether to check vision. A launch waits for any required check.

- The deep-research skill’s JSONL reference now covers all event types, including clarification, reasoning, parallel calls and rate limits. It also explains how to read revisit outcomes, spending totals and saved answers.

- The terminal brief and `drsh serve` plan review show the recorded model for an earlier finished run. The serve knowledge base also shows it for exact and related matches.

- `drsh serve --latest` opens the finished run most recently saved or asked about in `reports`. Use `--reports DIR` to choose another directory.

## [0.83.0] - 2026-12-27

- The default `config.yaml` now explains that PDF export embeds TrueType and CFF fonts and skips CFF2 variable fonts.
- The spending and report image guides explain when configured caps stop a retry in doctor or on either start screen and how each check keeps its spending separate from the next run.
- In `drsh serve`, Compare shows each run's date and how many conclusions and recommendations the fact-check blocked.
- `drsh view`, `audit`, `ask`, `export` and `reshape` accept `--latest` in place of a run path. Use `--reports DIR` to pick the most recently saved or asked-about finished run in another directory.
- `drsh kb list` and `drsh kb check` show each run's recorded model in text output.

## [0.82.0] - 2026-12-27

### Added

- In `drsh serve`, Compare shows recorded models in the picker and both selectors. Filter the picker by question, title, model or label.
- Recent runs in `drsh serve` shows each recorded model and lets you filter by model name. `GET /api/runs` includes the model when present and accepts `model=` for case-insensitive substring matching.
- In Pi, `/research-watch`, `/research-reshape`, `research_reshape` and `research_ask` now accept a finished run folder as well as its `.json` path.

### Fixed

- Terminal key hints, prior-run notes and plan settings now wrap before the last column, keeping `[q] cancel` complete at 80 columns.

## [0.81.0] - 2026-12-26

### Added

- Pi's `/research` now accepts `--revisit` with session references and capture IDs and shows each page's outcome on the expanded result card.
- Filter saved runs by model name with `drsh kb list --model`. The JSON output of `kb list` and `kb check` includes the model when recorded.

### Changed

- `drsh --replay` now accepts a finished run's folder as well as its `.trace.json` file.
- `drsh serve` now compares reports across questions, with exact matches first and each question shown in the choices and above its report.

## [0.80.0] - 2026-12-26

### Changed

- `drsh view`, `audit`, `ask`, `export`, `reshape` and `serve` now accept a finished run's folder as well as its `.json` file.
- With a saved run, `drsh serve --managed` now returns the report URL and whether the browser opened it.

### Fixed

- The image check in `drsh serve` plan review now respects the plan's reasoning effort cap, including on a retry.

### Pi extension

- `/research-watch` opens finished reports by path, after live events expire or from a picker in a fresh session.
- With drsh 0.78.0 or newer, `research_kb` and `/research-kb list` can filter saved runs by query, mode, confidence and blocked conclusions or recommendations.

## [0.79.0] - 2026-12-26

### Fixed

- With a Pi model, phases at `default` effort now use the session's thinking level or start from `medium` when session thinking is off. Explicit `none` still turns thinking off.

### Changed

- The README's demo is recorded again on today's terminal screens.

## [0.78.1] - 2026-12-25

### Fixed

- With `--images on`, `--pages N` counts the images: the explanation leaves room for them and a short target allows fewer than four. The finished run says when images put the PDF over its target or fewer were used than planned. [How it works](docs/usage.md#report-length-in-pages).
- On the terminal start screen, `/pages 10` followed by `/pages 0` leaves the report length at auto instead of bringing back `report_words` from `config.yaml`; `/words` over `report_pages` does the same.
- Searching the docs on drsh.app finds words anywhere in a section. Text far into a long section, such as `DEEP_RESEARCH_PDF_FONT` in the configuration keys, gave no results.
- In `drsh serve`, a report that uses "see" as a verb before a claim ID, "As we see [c2] and steam rises", keeps its "and" and reads "As we see and steam rises" instead of "As we see steam rises".
- In `drsh serve`, a report that has "see", "per" or "cf." with only claim IDs before a semicolon no longer leaves the "and" or "or" after it: "(see [c2]; and steam)" reads "(steam)", and "See [c2]; and steam rises." reads "Steam rises."

## [0.78.0] - 2026-12-25

### Added

- `drsh kb list` can filter a folder's runs by words in the title or question (`--query`, `-q`), tier (`--mode`), confidence (`--confidence`) and blocked claims (`--blocked`), alone or with `--state`. [How it works](docs/usage.md#kb).
- In `drsh serve`'s knowledge base, an opened source links to the run it was saved in. [How it works](docs/usage.md#serve).

### Fixed

- In `drsh serve`, a report that repeats "see", "per" or "cf." after a claim ID and a comma, "(see [c2], see ice)", reads "(see ice)" instead of "(see, see ice)".

## [0.77.0] - 2026-12-25

### Added

- `drsh delete <run.json>` removes a finished run's files and `drsh delete <checkpoint.partial.json>` removes a stopped checkpoint, offline and without a key. It asks first unless `--yes` is passed, and refuses runs or checkpoints in use. [How it works](docs/usage.md#delete).
- `drsh doctor --json` outputs check results, fixes, problem/warning counts, and readiness as JSON while keeping `--only`, `--images`, `--domains`, `--pdf`, and non-zero exit codes. [The fields](docs/usage.md#json-output).
- In `drsh serve`, a source opened in Audit has **revisit in next run** to stage it for `--revisit` and **run again** to rerun the question with those pages; staged pages stay across navigation in the same tab. [How it works](docs/usage.md#serve).
- `drsh audit` accepts `--claims unconfirmed|supported` and `--sources cited|unread` to match the Audit filters in `drsh serve`. [The flags](docs/usage.md#audit).
- `drsh serve` and `GET /api/kb/search` can filter saved knowledge-base sources by site (`domains`), **cited** status (`cited`), and saved **full text** (`full_text`). [How it works](docs/usage.md#serve).
- In the Pi extension, `research_kb` and `/research-kb` accept the same three filters as `drsh kb search`.
- The Pi extension can rewrite a finished report in another format, length, or table amount via chat or `/research-reshape`.
- In the Pi extension, `/research-watch` opens the research run in the browser,
  while it goes or after it ended, with nothing to set up first.
- `drsh serve` has a page for one watched run, `/?watch=<id>`, which other runs
  don't replace and which shows an ended run again, and `POST /api/open`, by
  which a program opens it for a run it started.
  [How it works](docs/usage.md#a-page-for-one-run).

### Fixed

- In `drsh serve` on narrow phone screens, start-screen settings stack their labels above their choices so the panel no longer overflows sideways.
- Copying or searching text in pdf.js from PDFs in Devanagari, Bengali, Tamil, and other Indic scripts preserves the report's text, conjuncts, signs, and letters before zero-width joiners or non-joiners.
- Hebrew and Arabic list items copied from PDFs keep the space between the bullet or number and the first word.
- New runs in `drsh serve` keep writing checkpoints and reports to the directory opened at startup even if that directory is moved or replaced. When it is moved or replaced, `done` `artifacts` names files relative to the opened directory and `drsh list` omits the missing report path for new, resumed, and reshaped runs alike.

## [0.76.0] - 2026-12-24

### Added

- `drsh kb list` lists every run saved in a folder, offline and without a key:
  finished, failed and stopped ones, newest first, with their title, tier,
  confidence and blocked count. With `--reports` it reads any folder, such as
  Pi's or a skill's runs, or runs copied from another machine. `--state` keeps
  one state, `--limit` sets how many to list, and `--json` prints them for
  programs. [How it works](docs/usage.md#kb).
- `drsh serve` filters Recent runs by depth, confidence, blocked claims and
  incomplete runs, alone or with the search, over every saved run and not only
  the 50 listed. `GET /api/runs` takes them as `mode`, `confidence`, `blocked`
  and `incomplete`. [How it works](docs/usage.md#serve).
- `drsh settings` prints the configured spending caps as `max_tokens` and
  `max_cost_usd`, `0` for none.

### Fixed

- In the terminal audit (`/audit`, `drsh audit`), a source with a long title
  keeps its column and its status's colour: the title wraps under itself.
- A negative `--topics`, `--sources` or `--depth` is refused before the run
  starts, with the values the flag takes. It ran as if the flag were `0`.
- A negative `--concurrency` is refused with the range it takes, instead of
  advice to raise the configured concurrency.

## [0.75.0] - 2026-12-24

### Added

- `drsh view <run.json>` prints a finished run's report in the terminal,
  offline and without a key: the saved edit when one is in effect, with the
  run's confidence and fact-check counts. Through a pipe or with `--no-color`
  it is plain Markdown. [How it works](docs/usage.md#view).
- `drsh serve <run.json>` opens the page on that finished run and serves the
  folder it was saved in, wherever that is. With `--reports`, the run must be
  in that folder. [How it works](docs/usage.md#serve).
- `drsh config` prints the configuration in effect, offline and without a key:
  the files found, the model, search and run settings, where each key comes
  from (never the key), and every environment or `.env` variable that sets
  something, with the `model.json` or `config.yaml` value it replaces.
  `--json` prints it for programs. [How it works](docs/usage.md#config).
- In `drsh serve`, each of the Audit's **Further searches** has a
  **research →** button. It puts that search, and the run's sites if it was
  limited to some, on the start screen to edit or launch.
- `drsh kb search` can keep only sources on some sites (`--domains
  go.dev,arxiv.org`, subdomains included), sources their report cites
  (`--cited`) or sources saved with the page's text (`--full-text`). `--limit`
  counts only what passes. [How it works](docs/usage.md#kb).

### Fixed

- An error about a `config.yaml` that does not parse no longer quotes the
  file's text, which could be part of a key. It still names the line when the
  parser gives one.
- On Windows, a warning about a variable that overrides a setting names the
  right place when the shell or the `.env` spells its name in another case.
- A command run in the config directory no longer warns that the `.env` it has
  just read is not read, and neither does `drsh doctor`.

## [0.74.0] - 2026-12-24

### Added

- Web search can go through your own [OpenSERP](https://github.com/karust/openserp),
  a self-hosted server that loads search engines' pages in a real browser:
  choose "my own OpenSERP" in `drsh setup search`, or run
  `drsh setup search --engine openserp --url http://localhost:7000`. The
  settings are `search_engine: openserp`, `openserp_url` (`OPENSERP_URL`) and
  `openserp_engines`, the order its engines are asked in (`duckduckgo,google`
  by default). When one is refused or finds nothing, the next is asked.
  `drsh doctor` says what to do when it is down or its engines refuse.
  [How to run it](docs/services.md#using-openserp-instead-of-searxng).
- `search_fallback` names other search engines to ask, in order, when the first
  is refused, rate-limited or down, as in `search_fallback: degoog,openserp`
  (`DEEP_RESEARCH_SEARCH_FALLBACK`). Set it in `config.yaml`, in
  `drsh setup search`, or with `drsh setup search --fallback degoog,openserp`.
  The run's log says when it switches and when it switches back, the run's
  `.json` names the engine that found each source (`search_engine`), and
  `drsh doctor` checks every engine. `drsh settings` lists them in
  `search_fallback`. It is off unless set, and hosted engines
  are used only if you name them.
  [How it works](docs/configuration.md#falling-back-to-another-engine).
- `search_source` in `drsh settings` can be `configured_openserp`.

### Changed

- A model server on your own machine or network that sends nothing within
  `model_call_timeout` is asked once more, with double the wait, instead of
  twice. A model that needs longer than that to start needs a higher
  `model_call_timeout`.

### Fixed

- `drsh serve` says in full when a dollar cap can't stop the run because the
  model's price is unknown: under the question box's buttons, and above those
  of the clarifying questions and the plan review. It was a "cost cap warning"
  in the header, cut off on phones, with the reason only in a hover tooltip.
- When a local model server such as LM Studio stops answering, drsh no longer
  piles new requests onto it. The retry waits until no other model call is
  running, and the rest of the run makes one call at a time. If the server
  still sends nothing, the error says that it stopped answering and what to do:
  reload the model and use `--concurrency 1`. Later calls are then tried once
  each until it answers.
- The [local model guide](docs/local-models.md#common-problems) advises
  `concurrency: 1` for LM Studio and explains this failure.
- The [Ollama](docs/ollama.md) and [local model](docs/local-models.md) guides
  can be followed on Windows: how to raise the context of an Ollama that already
  runs from the taskbar, and PowerShell and cmd forms of the commands that
  differ. The Ollama guide also has a way to raise it for one model, on any
  system.
- Both guides say that current Ollama refuses a prompt that does not fit its
  context, and quote the error. They said it was cut short.

## [0.73.0] - 2026-12-23

### Added

- Web search can go through your own [degoog](https://github.com/degoog-org/degoog),
  a self-hosted aggregator that asks several engines at once: choose "my own
  degoog" in `drsh setup search`, or run
  `drsh setup search --engine degoog --url http://localhost:4444`. The settings
  are `search_engine: degoog` and `degoog_url` (`DEGOOG_URL`), with
  `degoog_api_key` (`DEGOOG_API_KEY`) for one that protects its search routes.
  `drsh doctor` says what to do when it is down, wants a key, has no web engine
  installed, or has its engines refused. `docs/services.md` has how to run it.
- `drsh settings` gives `search_source` as `configured_degoog` for it.
- The live terminal UI works on Windows, in Windows Terminal and in PowerShell
  and cmd windows on Windows 10 or later: the start screen, the brief and its
  keys, and the run drawn in place, where a run used to print a line per second
  for each model call. Ctrl-C cancels a run as on Linux, and a pasted question
  of several lines stays one question. Pipes, redirected output, Git Bash's own
  window (mintty) and older consoles keep the plain log.
- Also on Windows: the pickers of `drsh setup` and `drsh login`, the question
  box of `drsh ask`, progress spinners, and colour in `drsh update` and
  `drsh audit`. `NO_COLOR` and `--no-color` turn the colour off.
- `drsh doctor` has a `context` line for a model on your own machine or
  network: how many tokens of context Ollama, LM Studio or llama.cpp runs it
  with. It warns below 16,384, too small for a fact-checked run, and says how
  to raise it. It also warns when LM Studio's parallel calls may share one
  context and `concurrency` is above 1. With Ollama, this loads the model,
  which uses no tokens but can take up to a minute.

### Fixed

- When your own SearXNG is running but its search engines refuse it (CAPTCHA,
  too many requests), `drsh doctor`, and a run stopped because no search
  answered, now say what to do: wait a few minutes, enable more engines in
  SearXNG's `settings.yml`, or choose another engine with `drsh setup search`.
- With several SearXNG addresses in that state, the message names the engines
  and their reasons instead of counting the instances.
- A prompt too long for the server's context is no longer retried as if the
  failure were temporary. The error now says the context is too small, gives
  its size when the server names it, and says how to raise it in Ollama,
  LM Studio and llama.cpp; for a hosted provider it says to use a model with
  a larger context.

## [0.72.0] - 2026-12-23

### Added

- `drsh export <run.json>` makes a finished run's Markdown and PDF again from
  its saved files, with no key, network or model call: after changing
  `pdf_font`, or to get a newer drsh's PDF layout. It writes over the run's
  own files and those of the saved edit in effect; `--md FILE` and
  `--pdf FILE` write only the files named.
- `drsh doctor --pdf URL` reads one PDF as a run would and shows what read it,
  how many characters it got, the time and the first lines, or why it could
  not be read. It makes no model request and no search. When LiteParse is set
  but Firecrawl, Exa or Tavily had to read the PDF, it says why.
- `drsh doctor --images` also checks that the model can see images while
  `report_images` is off, and `drsh doctor --only vision` makes that check
  alone. It is one small model request, two after a misread, and none once a
  pass is cached. A failure says what to change.
- Each revisited page (`--revisit`) records what read it and what read the
  saved copy, as `reader` and `saved_reader` in the `.json` and `--jsonl`.
- `drsh list` shows each run's estimated cost after its tokens, as
  `Cost: ~$0.14`, and `drsh list --json` gives it as `cost_usd`. Both leave it
  out for a run whose price was not known.
- Spending caps can be seen and set before a run without editing
  `config.yaml`. The settings of `drsh serve`'s start screen take "max tokens"
  and "max cost (USD)" for the next runs, and a bare `drsh` has `/max-tokens`
  and `/max-cost-usd`. Both start screens name the caps in force, and the page
  warns as soon as a dollar cap is typed for a model whose price is unknown.
- `drsh serve --max-tokens N` and `--max-cost-usd N` cap every run launched
  from the page. `/api/info` gives the caps in force as `max_tokens` and
  `max_cost_usd`.
- In `drsh serve`, comparing two reports shows each run's estimated cost next
  to its tokens. A run whose price was not known shows `–`, and the column is
  left out when neither price was known.
- The audit of a run that revisited pages (`--revisit`) lists them under
  "Revisited pages", in `drsh audit`, `/audit` and `drsh serve`: whether each
  was read, skipped or refused, where a redirect led, the earlier run's date,
  and whether the text matches the saved copy. In `drsh serve`, a page that
  was read opens its saved text. Before, this was only in the run's `.json`.
- A finished run in `drsh serve` has a **run again** button. It puts the run's
  question back on the start screen, with its sites if it was limited to some,
  to launch or edit.
- The Audit view of `drsh serve` can show only some of a run's claims
  (unconfirmed or supported) or sources (cited or not read in full).
- `drsh ask <run.json> --history` prints the questions asked about a run so
  far, with their answers and what each did to the report, wherever they were
  asked. It needs no key and asks no model. `/history` does the same at the
  prompt of `drsh ask`.
- `drsh list` can filter past runs with `--mode` (`quick`, `standard`, `deep`,
  `instant`), `--confidence` (`high`, `medium`, `low`, `unchecked`,
  `unknown`), `--blocked` (runs with statements the fact-check did not
  approve) and `--incomplete` (runs that ended with an error). They combine
  with each other and with `-q` and `--model`, and work with `--json`. Older
  runs that recorded no depth match no `--mode`.
- `drsh setup model`, `drsh login` and `drsh model` offer **Ollama**, which
  lists the models of the Ollama on your machine without asking for an address
  or a key. In a script, `drsh login --provider ollama --model <id>` is
  enough; `--base-url` names another address and `--key-stdin` gives a key,
  for a proxy that wants one.

### Changed

- `drsh doctor` always shows a `pdf` line naming what reads PDFs: the built-in
  reader, LiteParse, or the scraper. Before, it appeared only with
  `liteparse_path` set. Not having LiteParse is never a warning.
- `drsh doctor` refuses arguments it does not know, such as
  `drsh doctor search`. Before, it ignored them.
- `drsh serve`, `drsh init` and `drsh update` refuse arguments too. Before,
  `drsh serve old-runs` ignored the folder and served the default one, and
  `drsh update` with a version installed the latest release. The error of
  `drsh serve` names `--reports`, which takes the folder.

### Fixed

- Choosing "Custom endpoint" for a server whose key is already stored, or
  typing a key as a `!command`, now lists the server's models. Before, the
  list was requested without the stored key, or with the command itself as
  the key, and a server that checks keys refused it.
- `max_cost_usd: inf` or `nan`, and the same given to `--max-cost-usd`, are
  refused with the reason. Before, `inf` could stop every run at its first
  model call, and `nan` was no cap at all.
- When LiteParse's `lit` cannot be found or started, for example after the
  Node version it was installed under is removed, PDFs are now read with the
  built-in reader. Before, they kept only their search snippets. With
  Firecrawl, Exa or Tavily as the scraper, that scraper still reads them. The
  run's log says once that LiteParse did not start and why, `drsh doctor
  --pdf` says so too, and `drsh doctor` still shows `✗ pdf`. The guide now
  explains which path to save under fnm or nvm.
- A revisited page whose text could not be compared said "reader unknown" even
  when both readers were known. It now names them: "saved by firecrawl, read
  now by liteparse; only two reads by the built-in page reader are compared".
- In `drsh serve`, "make the plan" after "change answers" lost the reviewed
  plan and the new answers when images were on and the model, picked
  meanwhile, could not read them. The model is now checked first, as part of
  the reviewed plan's cost and caps. If the check fails, the answers stay on
  screen with the reason and images off, and can be sent again.
- On a phone or another narrow screen, the runs listed on `drsh serve`'s start
  screen showed little or none of their titles, only times and buttons. Each
  title now shows in full, with its time, confidence and blocked count under
  it. Interrupted and live runs read the same way.
- In `drsh serve`, the error of a failed image check stayed on screen after
  images were turned on again and the check passed. It now goes once images
  are accepted or turned off, on the start screen and in the plan's review.
- In `drsh serve`, a report downloaded from a run's header is saved under its
  own name, such as `tides.pdf`. Before, the name was doubled, as in
  `tides_tides.pdf`.
- `drsh --mode instant --images on` only says that instant runs are text-only.
  Before, it first warned that it was ignoring `--images`, as if the run would
  go on. Flags instant does ignore, such as `--format detailed`, are still
  named in a warning, and the run goes on.
- In `drsh serve`, the notes beside setting choices, such as "not fact-checked"
  and "≈300 words", and the ↵ in the "research" and "ask" buttons were too
  faint to read easily, in both themes. They now show at full strength, the
  notes in italics.

## [0.71.0] - 2026-12-22

### Changed

- With `liteparse_path` set, LiteParse now reads PDFs even when Firecrawl, Exa
  or Tavily is the scraper; before, the setting did nothing for search results
  there. It applies to pages whose URL path ends in `.pdf`. The scraper still
  reads every other page, and any PDF that cannot be downloaded directly or
  that LiteParse cannot read. `drsh doctor` no longer warns about this setup.
  Without `liteparse_path` nothing changes.
- The `deep-research` skill says how to tell whether LiteParse reads PDFs, and
  where its setup is explained.

### Pi extension

- A new `research_doctor` tool lets Pi's agent answer questions about the
  setup (search, page reading, PDFs with LiteParse) from drsh's own check and
  the guide. The agent is also told not to inspect the drsh binary and never
  to read or print credentials.

## [0.70.0] - 2026-12-22

### Changed

- The [bar exam sample report](https://drsh.app/examples/gpt4-bar-exam/) is
  now presented as an example of strict checking. A note says which of its two
  blocked conclusions was a false alarm, and why. The run itself is unchanged.

### Fixed

- The fact-check could block a conclusion for naming something its claims only
  referred to, such as which estimate a study disputes, even when the source
  said it. For each claim whose passage the analysis recorded, it now sees that
  passage, which can show what the claim refers to but adds no finding of its
  own. A first name that a source of the run gives is no longer meant to count
  as a missing detail.
- When a blocked conclusion is rewritten, drsh asks for the figure your
  question is about to be kept, as long as a supported claim states it.
- PDFs read with LiteParse no longer carry a placeholder line for every
  picture. On a slide deck these could crowd out real text, so a report could
  miss a figure the PDF states.

## [0.69.0] - 2026-12-22

### Added

- A guide to running deep research locally with Ollama, at
  [drsh.app/docs/ollama](https://drsh.app/docs/ollama/): pulling a model, the
  context window, search, a first run, common problems, and what stays on your
  machine and what doesn't.
- drsh.app shows a page with links to the docs when an address does not exist.

### Changed

- The README opens with what drsh is and how to start, and links to the
  guides on drsh.app for the details. It now lists the images setting and
  gives the current number of model requests a run makes.
- The architecture page is about a quarter of its old length, with a section
  for each phase of a run.
- The Getting started, Claude Code and Local models pages have clearer
  headings.
- The example questions in the docs, on drsh.app and in the `--refine` help
  are now about AI, such as "Can AI agents do real software engineering work
  yet?", and the screenshots of `drsh serve` and the Pi extension show runs of
  the new ones.

## [0.68.2] - 2026-12-22

### Fixed

- In the terminal, a long plan change (`p` in the brief) or a typed answer to
  a clarifying question ran off the screen's edge, and the cursor with it. The
  text now wraps as it is typed, with the cursor and the key hints always in
  view. Adding and renaming a sub-topic, and the search row of the
  knowledge-base screen, wrap too.
- In `drsh serve`, a model picked while changing a plan's answers was not
  checked for images on "back to the plan". If it could not read them, "start
  research" failed and the reviewed plan was lost. The plan's review now
  checks the model when it shows again, and "start research" waits for the
  result: if the check fails, the plan stays on screen with images off and
  the reason.

## [0.68.1] - 2026-12-22

### Fixed

- In `drsh serve`, picking another model with `report_images` on made an
  image check of its own, outside the reviewed plan's cost and spending caps,
  even with images turned off on the page, and a model that failed it was
  checked twice. The new model is now checked once, and only when images are
  on in the screen shown. A plan under review counts the check in its cost
  and makes none past its cap.
- In `drsh serve`, "change answers" in a plan's review dropped the saved pages
  chosen to revisit, without saying so. The new plan now revisits the same
  pages, as in the terminal.

## [0.68.0] - 2026-12-22

### Fixed

- The terminal brief cut a long message, such as a failed image check, at the
  screen's edge, before the part that says what to do. It now wraps, and the
  key hints stay on screen.

### Changed

- The usage guide now says that the image check made when images are turned on
  in a start screen, before a run, is setup spending: the provider bills it,
  but no run's tokens, cost or spending caps include it. It also says that
  `drsh doctor` makes that check when `report_images` is on and no earlier
  pass is cached.

## [0.67.0] - 2026-12-22

### Added

- `reasoning_effort.vision` (`DEEP_RESEARCH_REASONING_EFFORT_VISION`), `low`
  by default, sets how hard the model reasons when it reads an image: the
  check before an `--images on` run and the verdict on each picture.
  `--effort` caps it like the other phases.

### Fixed

- `--images on` failed before research with some vision-capable reasoning
  models, most often from Pi, as if the model could not see. The image
  check ran with reasoning switched off, and the model misread the colours.
  It now reasons at `reasoning_effort.vision`, ignores spacing, case and
  punctuation in the answer, and is asked once more after a misread.
- A failed image check now tells a misread from a model that cannot see. A
  misread shows the expected and received colours and suggests a higher
  vision effort; `drsh doctor` suggests the same.
- Turning images on in the serve page's review ran the vision probe outside
  the run's spending caps and left its tokens and cost out of the run's
  totals. The probe now counts as the plan's planning: it does not start
  once `max_tokens` or `max_cost_usd` is reached, and what it spends, also
  when it fails, is carried into the run launched from the review.

## [0.66.0] - 2026-12-22

### Added

- `--images on|off` (`report_images` in `config.yaml`, `DEEP_RESEARCH_REPORT_IMAGES`,
  start screen `/images`, brief `[i]`, serve and Pi) adds up to four
  vision-verified, permissively licensed Wikimedia Commons images (public
  domain, CC0, CC BY, CC BY-SA) directly below checked report paragraphs,
  with captions, alt text, credits and license/source links. Off by default;
  enabling requires a vision-capable API model that passes a pixel-input
  probe before research starts (cached by provider, model and endpoint;
  Claude Code and OpenCode endpoints are declined). PDF embeds the approved
  rasters, Markdown links portable `<basename>.assets/` files, JSON keeps
  provenance and digests without image bytes, and serve restricts image
  requests to the owning run's approved manifest.
- `--pages N` asks for a PDF of about N pages, citations included (1-20;
  `report_pages` in `config.yaml`, `DEEP_RESEARCH_REPORT_PAGES`). drsh
  lays out the report's own sections as the PDF will and gives the
  explanation the words the remaining pages hold, so the length follows
  the real layout rather than a words-per-page guess. The report uses
  that room for detail the checked evidence supports and ends shorter
  rather than pad: a narrow question or a thin run can come back well
  under the target. It is a setting like `--words`: on the start screen
  (`/pages`), the serve page, the Pi extension's settings, `--plan`
  files, checkpoints, traces and `drsh reshape --pages`
  (`/reshape detailed 10p` in the terminal). The plan's review shows the
  target with the budgets. It does not raise the depth or any budget.
- A finished run says how many pages its PDF has, with the target beside
  it when one was asked ("8 pages, about 10 asked"), on the terminal's
  last card, a saved run reopened in the terminal, the serve page and the
  Pi extension's result. When the provider cut the report off at its
  output limit, it says that too. The `.json` keeps them as `pdf_pages`,
  `report_spec.pages` and `report_cut_off`.

- Guides for [using drsh with Claude Code](https://drsh.app/docs/claude-code/)
  and [running it with local models](https://drsh.app/docs/local-models/).
- A second [sample report](https://drsh.app/examples/gpt4-bar-exam/), from a
  run whose fact-check blocked two conclusions and rewrote them.

- Search and read the [documentation](https://drsh.app/docs/) on drsh.app.
  The [sample report](https://drsh.app/examples/moe/) includes the source
  evidence for each verdict and PDF, Markdown and JSON downloads. Short
  installer URLs serve the same scripts as the repository.

- A landing page at <https://drsh.app/>, published
  from `site/` by a GitHub Pages workflow. It includes a terminal demo,
  browser screenshots, install and setup commands, a FAQ and a
  search over the README and the user docs (`/` or Ctrl/⌘K). The search index
  is built from the docs on every deploy by `scripts/docs-index` (`make site`
  locally), so it is never committed and cannot go stale. The run figure is
  drawn by `scripts/pipeline-diagram` like the other pictures (`make diagram`).

### Changed

- `--words` and `--pages` are two ways to ask for one length. Either,
  given for one run, puts the other's configured value at auto, as
  choosing one does on the start screen, the serve page and in Pi. Both
  positive on one run are refused, and so are `report_words` and
  `report_pages` both set in the configuration.
- A `brief` report asked for a length (`--words` or `--pages`) is no
  longer also told to keep it short: the length asked for wins over the
  format's own.
- The install commands in the README, the Claude Code skill and the Pi
  extension use `https://drsh.app/install.sh` and `install.ps1`. The old
  addresses keep working.
- Every docs page on drsh.app has its own title, description and link
  preview. The install box highlights the command the copy button takes.
- `docs/usage.md` and `docs/configuration.md` are about a third of their
  former length. Every command, flag, config key and environment variable is
  still documented, and every heading other pages link to is kept; what went
  is rationale and history, repeated explanations, step-by-step UI narration
  and internals a user does not need to run drsh.

### Fixed

- The serve page no longer leaves a stray comma where a claim ID in
  brackets followed "see", "cf." or "per" and a comma came next:
  "(see [c2], steam)" now reads "(see steam)" where it read
  "(see, steam)". A sentence or list item that opens that way drops the
  word with its ID, so "Per [c2], steam rises." reads "Steam rises."
  where it read "Per, steam rises.". With citations shown or hidden.
- The serve page no longer doubles "see", "cf." or "per" where one
  pointed at a claim ID in brackets and "and" or "or" joined it to
  another: "(see [c2] and see ice)" and "(see [c2], and see ice)" now
  read "(see ice)" where they read "(see see ice)" and
  "(see, and see ice)". Where both point only at claim IDs, as in
  "(see [c2], and see [c3])", the brackets go. With citations shown or
  hidden.
- The deep-research skill's description now says a run returns the
  report as Markdown, PDF and JSON, so an agent asked for a PDF report
  no longer looks for a converter.

## [0.65.1] - 2026-12-21

### Fixed

- Answers saved from the serve page when a plan fails stay in the reports
  directory `drsh serve` opened. If that directory was moved or replaced
  while the plan was under way, they used to go into whatever directory
  now had its name, and the error pointed there. The error now gives the
  file's name and a command with the answers inline, and the `done`
  event's `answers` field is empty, since no path to the file is known.
- The PDF export places Hebrew points and Arabic vowel marks on their own
  letter, where the font says they go, including marks on either letter of
  lam-alef and a vowel stacked on a shadda. They were drawn beside their
  letter, sometimes under the next one. A font with no mark positioning has
  them centred over the letter. Text copied from the PDF is unchanged.
- Text copied from the PDF in MuPDF and viewers built on it keeps a vowel
  mark or point that ends a right-to-left stretch on its letter. It used
  to move to the start of the line when the stretch came at the end of a
  line or before a Latin word or a number. The copied text now has an
  invisible right-to-left mark after that vowel. pdf.js still moves it.
- Text copied from a right-to-left line of the PDF in pdf.js (Firefox and
  others) keeps the spaces around a number, a Latin word or inline code,
  and at the edge of bold or italic text. They used to be dropped, joining the words
  (`המספר2026ומילה`). A space that follows right-to-left letters has an
  invisible zero-width space before it in pdf.js's copy. MuPDF copies the
  text as before.
- The PDF export draws a Chinese or Korean report's characters from the
  Chinese or Korean face of a CJK font such as Noto Sans CJK, where they
  came from its first face, often the Japanese one, whose forms of many
  characters differ. The region is read from the report's text: Hangul is
  Korean, kana Japanese, and Chinese is Simplified or Traditional by which
  forms it uses. Japanese reports are unchanged.

## [0.65.0] - 2026-12-21

### Added

- The PDF export typesets Devanagari, Bengali, Gurmukhi, Gujarati, Odia,
  Tamil, Telugu, Kannada, Malayalam and Sinhala with the font's own shapes:
  conjuncts are formed, vowel signs stand where they are read, and marks sit
  on their letter, where each character was drawn on its own before. Lines
  and table columns are measured on the shaped text, and text copied from
  the PDF is still the report's. Khmer, Myanmar, Tibetan and other such
  scripts are not typeset yet. This makes the drsh binary about 3 MB larger.

### Fixed

- A page rendered with `browser_path` no longer lets the browser contact its
  vendor's services. The browser's own requests (time and update checks,
  component downloads, sign-in and search services) used to go out on every
  such page; drsh now refuses them.
- Pi's footer says whether the agent's research starts or asks first, and
  how to change it. The confirmation picker lists what is asked about
  whatever you pick.
- The serve page no longer leaves "see", "cf." or "per" alone when all it
  pointed at was a claim ID in brackets: "Ice melts (see [c2]). See [c3]."
  now reads "Ice melts." where it read "Ice melts (see). See.", with
  citations shown or hidden. With other text before the word, as in "what
  we see [c2]", only the ID goes, as before.
- The serve page no longer leaves a stray comma and "and" where a claim ID in
  brackets followed "see", "cf." or "per": "(see [c2], and steam)" now reads
  "(see steam)" where it read "(see, and steam)", with citations shown or
  hidden.

## [0.64.1] - 2026-12-21

### Fixed

- `drsh doctor` checks a configured `browser_path` by starting the browser
  headless and reporting its version or the startup failure with a fix.
  It warns when the configured search scraper does not use the browser.

- Pi opens the research approval picker from chat only for an explicit
  preference-change request. Research scope questions continue through
  the conversation, and the footer names the current approval policy.

- Pi research continued with answers from the agent includes the clarifier's
  spending in the run's totals and spending caps.

- Terminal setting pickers such as `/mode` show the setting's help wrapped
  under the title, using the same descriptions as the serve page and Pi.

## [0.64.0] - 2026-12-21

### Added

- Pi's extension introduces the research confirmation preference on the
  first interactive agent run, lets users change it from the agent's
  settings screen or by asking Pi to open its picker, and names the
  shortcut in the footer and unattended runs.

### Fixed

- OpenCode Go charges to the pay-as-you-go balance now count toward the run's
  cost and `max_cost_usd` when the response reports them. Plan-covered calls
  and calls without billing fields add no cost. The setup and run warn that
  the dollar cap depends on the returned billing fields.

- Answers to the clarifying questions are no longer lost when the plan step
  fails after them, as when the questions' own call crosses a spending cap:
  the run saves them as `<stem>.<id>.answers.json` in the reports
  directory, its error names the file and the command that plans from it
  with `--answers`, and the `--jsonl` `done` event names it in `answers`.

- A `.ttc` font collection named in `pdf_font` is used whole: the PDF
  export draws from each of its faces in turn, where it read only the
  first, so characters that only a later face has no longer print as `?`.
  A face that cannot be used is reported with its number, and the
  collection's other faces are still used.

- The PDF export draws CJK text from fonts with CFF outlines, such as Noto
  Sans CJK, the usual CJK font on Linux, and fonts in `.otf` and `.ttc` files
  like it. They were skipped, so on a system with no other CJK font such
  text printed as `?`, and a `pdf_font` naming one was reported as unusable.
  Only the glyphs used are embedded, about 0.2 KB each from Noto Sans CJK,
  not the font's 16 MB. Variable fonts with CFF2 outlines are
  still skipped.

## [0.63.0] - 2026-12-20

### Added

- `drsh serve` can show a run another program started: the Claude Code
  skill, the Pi extension or a script running drsh with `--jsonl`. Set
  `live_runs: true` (or `DEEP_RESEARCH_LIVE_RUNS=true`), and each such run
  also copies its events to `~/.deep-research/live`. Serve shows the run in
  its live frame by itself when it is the only one going, or lists several
  under "Live runs" on the start screen. The finished report, audit, charts
  and downloads open from the run's own folder. Watching is read-only:
  Cancel becomes "stop watching", which leaves the run going, and asking,
  editing, reshaping, comparing and deleting are hidden. The harness needs
  no change.
- The built-in reader (`scraper: direct`, and the default without
  Firecrawl, Exa or Tavily) now reads many pages built by JavaScript. Such a
  page used to come back empty and keep only its search snippet, or be
  dropped if it had none. Now the reader takes its text from the data the
  page carries for its scripts: its JSON-LD (an article's headline,
  description and body, without the site's or publisher's blurb) and the
  page data of Next.js and Nuxt sites, keeping sentences and leaving out
  menus, footers, labels and ids. No browser runs and nothing extra is
  downloaded. A page with no such data still keeps its snippet. On
  `--revisit` and on a followed link, a configured Firecrawl, Exa or Tavily
  still reads such a page first, since it sees the whole page; the reading
  from the data is kept only when that fails. The built-in reader is now
  `direct/3`, so a `--revisit` of a page saved by an earlier version reads
  it but reports its text as `not_comparable` (`reader_differs`).
- The PDF export draws characters beyond Latin-1, where it printed `?`.
  Extended Latin (č, ř, ł, ğ, ş), Greek with its accents, Cyrillic, Hebrew
  letters and box drawing come from fonts bundled with drsh (Liberation Sans
  and Liberation Mono). CJK, Arabic and other scripts come from the system's
  TrueType fonts, or from the font files the new `pdf_font` setting names.
  Only the glyphs a report uses are embedded, and a report in plain Latin
  text embeds nothing, as before. Text copied from the PDF is the report's.
  Devanagari and other Indic scripts are not shaped yet. The bundled fonts
  add about 1.2 MB to the drsh binary.
- The PDF export sets Hebrew and Arabic right to left: words and lines read
  from the right, with numbers and Latin words inside them left to right,
  and brackets mirrored. A paragraph or list item that starts in one of
  these scripts is set flush right, its bullet on the right; table cells
  and code stay flush left. Arabic letters are joined, lam-alef included,
  from the font's own joined forms, also with a vowel mark between lam and
  alef. Text copied from these lines reads as written, numbers and Latin
  words in place; pdf.js drops the spaces where the direction changes.
  Vowel marks and Hebrew points are not positioned precisely.
- Report file names keep the question's letters from every script. Accented
  Latin is written without its accents (`München` → `Munchen`, where it was
  `M-nchen`), and a question in Cyrillic, Greek, Japanese or another script
  is named in its own letters, where it was only `research-<hash>`.

- The built-in reader can render pages that only their scripts fill in,
  with a browser already on your machine. Set `browser_path` (or
  `DEEP_RESEARCH_BROWSER_PATH`) to Chrome, Chromium or Edge, and a page
  whose HTML and page data hold no text is opened in that browser,
  headless, and read once its text holds still. Such a page used to keep
  only its search snippet. Each page gets a browser of its own, which is
  stopped when the read ends, within the usual page read time. drsh makes
  every request the page makes itself, connecting to public addresses
  only, and hands the browser the answers; `--domains` holds every
  navigation and redirect to the list, its frames' included. Before reading
  anything drsh checks that whatever else the browser sends goes through
  it, so a managed browser whose proxy a policy sets, or whose policy turns
  preloading on, is not used. A page is read once the API calls it is
  waiting on have answered and its text holds still. Pages cannot open WebSockets, WebRTC or service workers. A page answered with an
  error status (a 429, a 503) is not read and keeps its snippet. A missing browser, one that will not start, or a page that never
  settles keeps its snippet, and the log says why. These pages are tagged
  `browser/1`. Nothing changes and no browser is looked for while the key
  is unset.
- A run shows its estimated cost beside its tokens: `42.3k tokens · ~$0.14`
  in the live frame, on the completion card and on the serve page, a saved
  run's included, and stage by stage in the Audit's Time and tokens. It is
  the model's price in the provider catalog `drsh setup` lists, and nothing
  is shown, rather than `$0.00`, for a model with no known price (a local or
  custom endpoint) or a plan that pays for its calls (OpenCode Go, the GLM
  Coding Plan, MiniMax with an M Plan key). On the
  Claude subscription, the calls its plan pays for carry no cost and those
  its usage limit sends to the API key are priced. The `.json`, the history and the `token` and
  `report` events carry it as `cost_usd`.
- Spending caps: `max_tokens` and `max_cost_usd` in `config.yaml`
  (`DEEP_RESEARCH_MAX_TOKENS`, `DEEP_RESEARCH_MAX_COST_USD`), or
  `--max-tokens` and `--max-cost-usd` for one run. Once a run reaches one it
  starts no more model calls and delivers a report from what it gathered,
  marked incomplete with the cap as the reason. The clarifying questions
  and the plan count toward it when they ran in an earlier step, as on the
  serve page. A dollar cap set for a model with no known price is said
  before any model call, beside the model on the start screen and the serve
  page and in the run's live frame, since only `max_tokens` can stop it.

### Changed

- The depth's help, in `drsh --help`, the serve page's tooltip,
  `drsh settings` and the Pi extension's settings screen, says what a run
  does at each depth: at quick, standard and deep a planning call, up to 3,
  4 or 6 sub-topics, the pages each reads, an analysis, up to 8 fact-check
  calls and a report; at instant one search and one answer call, not
  fact-checked. The Pi extension's agent
  uses it to pick `instant` for a one-fact lookup.
- Each run is now saved in a folder of its own in the reports directory,
  `reports/<name>/`, instead of as a dozen files side by side. The folder
  holds the report, PDF and `.json`, the charts, the trace, the chat log,
  the edits and their exports, so a run can be moved, shared, backed up or
  deleted as one folder. Every file keeps the run's name, so one copied out
  still says which run it is of. Runs saved before stay where they are, and
  `/resume`, the serve page, `drsh ask`, `audit`, `reshape` and the
  knowledge base find both, with their capture IDs unchanged. Checkpoints
  stay in the reports directory itself, and replays stay in
  `reports/replay` as before. The serve page names a run in its folder
  `<name>/<name>.json` in its links (`/?run=…`), and deleting it takes the
  folder.

### Fixed

- The warning that the PDF lost characters now covers chart titles and
  labels as well, and is given only for characters no font has.
- A replay opened on its own in the serve page (`/?run=replay/<name>.json`)
  now shows its charts. They were looked for beside the original runs
  instead of in `replay/`, so they did not load.
- Undoing a saved edit no longer leaves that edit's `.md` and `.pdf` behind.
  Nothing could bring an undone edit back, so its files stayed on disk for
  good; the undo now deletes them, and the edit's text stays in the
  history.
- The serve page no longer leaves a doubled "and" where a claim ID in
  brackets followed a word like "c1" written as part of the prose: "(see c1
  and [c2] and steam)" and "See c1 and [c2] and steam." now read "(see c1 and
  steam)" and "See c1 and steam.", with citations shown or hidden.
- The same doubled "and" no longer appears when the brackets also hold a
  source link: "([Ice](…), c1 and [c2] and steam)" now reads "(Ice, c1 and
  steam)", with citations shown or hidden.
- The serve page no longer leaves a stray "and" or "or" after "see", "cf."
  or "per" when a claim ID in brackets stood between them: "(see [c2] and
  steam)" and "See [c2] and steam." now read "(see steam)" and "See steam.",
  with citations shown or hidden. After any other word the ID is dropped
  alone as before, so "ice [c1] and steam" still reads "ice and steam".

## [0.62.0] - 2026-12-16

### Added

- Under `TERM=dumb` on a terminal, a bare `drsh` reads a question at a
  plain `research ▸` prompt instead of printing the help, and a run, from
  there or from `-p`, takes questions about its report at a plain `ask ▸`
  prompt. Neither writes an escape code. Commands that take a value typed
  after them (`/mode deep`, `/domains …`, `/audit`, `/reshape brief`, the
  edit commands) work there; those that open a picker say what does the
  same from the command line.

### Fixed

- The serve page no longer leaves a doubled comma or "and" where a claim ID
  in brackets sat inside a list, in parentheses or in the sentence itself:
  "(ice, [c1], steam)" and "ice, [c1], steam" now read "(ice, steam)" and
  "ice, steam", and "ice and [c1] and steam" reads "ice and steam", with
  citations shown or hidden. IDs written as part of the prose, "(see c1, the
  first)", arithmetic and code stay as they are.

- `drsh setup model` and `drsh login` no longer lose the end of a line in an
  80-column terminal. The Claude subscription's "billed to your plan" and
  the price of a model with a long ID now move to a line of their own,
  under the row's name. A heading or a message that holds a long URL or
  model ID now wraps to the terminal's width.

- A conclusion or recommendation that writes a figure as a digit is no
  longer let through by a claim whose number word is part of a larger
  number: "two hundred", "two dozen", "two hundred and nine" or
  "two-thirds" in a claim no longer states 2 (or 9). "nine settings" still
  states 9, and "two quarters" still states 2.

## [0.61.0] - 2026-12-16

### Changed

- A bare `drsh` now takes the whole terminal, as full-screen programs do:
  the start screen, its lists, the brief and the live frame are drawn from
  the top of the terminal's alternate screen instead of under the shell's
  earlier output. When a run ends its report is printed on the shell's
  screen, where it stays in the scrollback, and leaving `drsh` (Esc,
  Ctrl-C, an error or a signal) brings that screen back as it was, with
  the reports on it. `--no-fullscreen`, or the new `fullscreen: false` in
  `config.yaml` (`DEEP_RESEARCH_FULLSCREEN`), keeps drawing them in place
  as before.

- `drsh update`'s "What's new" entries now wrap to the terminal's width,
  continued under the entry's text, instead of each being cut to one line
  that ended in `…` partway through what changed. To keep the summary short,
  a release shows as many whole entries as fit in about twelve lines and
  counts the rest in `… N more`; its first entry is always shown in full.

### Fixed

- A report's Key figures no longer list a computed figure the answer was
  decided against. When sources disagreed on a total and the approved answer
  took the published one, the report gave that answer and still listed the
  program's own total in bold under Key figures, as the charts no longer
  did. A figure computed from the losing side is left out the same way. It
  stays in the `.json`, with a new `omitted` field saying why, and in the
  serve page's Audit, marked "Not in Key figures". A report written again
  from an older run leaves it out too.

- `drsh serve`'s report without citations, from `/api/report/{name}` and in
  Compare, now drops source links in parentheses that have a line break
  between them or bold, italic or strikethrough around one, as the reading
  view does. They used to stay in the text.

## [0.60.2] - 2026-12-16

### Fixed

- `drsh serve`'s report without citations, from `/api/report/{name}` and in
  Compare, now drops claim IDs written in bold or italic, `[**c1**]`, as
  the reading view does. The same goes for an ID listed next to a source link
  in the same brackets, `([Ice](…), c1)`, for lists like `[ c1, c2 ]`,
  `c1/c2` or `c1 to c4`, and for the "and" left between two links when an
  ID between them goes. A link whose whole label is an ID is named by its
  site instead of "c1".

- A run written over another at the same path, its `.json` replaced from
  outside or by an older drsh, now opens with its own report: the old run's
  saved edits are no longer shown over it, given to the model or undone from
  it. They are kept, and come back if the old run is put back.

- `drsh serve` no longer leaves a request hanging on a named pipe in the
  reports directory: the page and its links now get a "not found" at once
  for a pipe, a socket or a device, or a link to one, and still serve every
  regular file, including through a link that stays inside the directory.
  A request for a pipe used to get no answer at all.

- A report edit proposed at the `ask ▸` box and not saved yet now survives
  `/model`: `/diff` shows it, `/save` keeps it and `/discard` drops it on the
  new model, which is told it is pending. A model switch used to drop it
  silently, and `/save` then answered that no edit was pending.

## [0.60.1] - 2026-12-15

### Fixed

- A run under `TERM=dumb` on a terminal no longer writes escape codes,
  which a dumb terminal prints as text. It runs as a piped run does: no
  clarifying questions, no brief to confirm, one plain line per event
  instead of the live frame, and no `ask ▸` box after the report
  (`drsh ask <run>` still takes questions as plain lines). `drsh reshape`
  logs the same way, and a bare `drsh` there prints the help instead of the
  start screen. `--no-color` and `NO_COLOR` still keep the live frame,
  without colour.

- A conclusion or recommendation is no longer held back for saying something
  runs "24/7" (or "24/7/365"), nor for writing as a digit a number its claim
  spells out in English ("9 levels" where the claim says "nine levels", from
  two to twenty and the tens up to ninety). Both used to be blocked as
  figures none of its claims states. Number words in other languages, "one"
  and "zero", and a signed figure such as "-1" against a claim's "1" are
  still blocked.

- The status of the analysis, follow-up, fact-check, report, answer and
  URL-suggestion calls now moves its clock once a second while the model
  pauses for less than ten seconds, as the clarifying check's and the
  planning's already did. It used to stand still, on "thinking · 0:00" for
  instance, until the "no new output" notice appeared at ten seconds.

- With several SearXNG instances (a comma-separated `SEARXNG_URL` or `auto`),
  the `--domains` check now reports a site `unindexed` when every instance
  answered with no pages and unresponsive upstream engines, and another site
  in the list (or the shared `site:` check) found pages, as it already did
  with a single instance. It used to say the site was not searched because
  every instance had "refused within the last minutes". An instance that
  answers with its upstream engines down is no longer set aside for two
  minutes as if it had refused; the next search asks it again. A refusal
  still sets it aside, and a site an instance refused stays `search-failed`.

- The sentence under the title of `drsh setup scraper` and of the SearXNG
  address step now wraps to the terminal's width. In an 80-column terminal
  it used to be cut off at the edge, losing its last word.

## [0.60.0] - 2026-12-15

### Changed

- `drsh list` now says how many runs it hid for deleted report files after the
  runs it shows, not only when it shows none, and with `-q` or `--model` it
  counts only the hidden runs that match them, so the hint about `--all` also
  appears under a filter.

### Fixed

- On a narrow terminal, a terminal picker (`/resume`, `/model`, `/kb`, the
  setting pickers, the site list `/domains` opens) now shows the highlighted
  row's full text, and its note, wrapped under the list whenever the row is
  too wide and ends with `…`. There was no way to read it without resizing.
- In the terminal session, pages staged with `/kb` are cleared once a run is
  launched from its brief, as the serve page clears its own, even if the run
  is then cancelled while it researches. They used to ride along on the next
  question after a cancel; the cancelled run's checkpoint still keeps them for
  `/resume`. Discarding the brief still keeps them.
- Ctrl-C inside `/kb` (a saved capture or a list of results) now leaves `/kb`,
  instead of stepping back one screen as Esc does.
- `docs/usage.md` no longer says every `drsh list --json` entry carries `id`:
  older records saved without one leave it out.

## [0.59.1] - 2026-12-15

### Fixed

- Running `drsh init --docker` again no longer says `config.yaml` "already
  configures search" when it holds the local SearXNG settings the first run
  wrote: it says the file already points at the local SearXNG, and still
  warns if a `.env` or shell variable overrides it. Another search choice
  gets the old message and is left as it is.
- A run saving its checkpoint to a FAT drive on Linux mounted with a
  group-writable directory mask and a narrower file mask (such as
  `dmask=0002,fmask=0022`) no longer fails to start its checkpoint lock
  because the drive refuses to change the lock file's permissions. The lock
  file is still created whenever everyone can already read it; under a
  restrictive umask the run still refuses to leave a lock other accounts
  cannot open.
- The `--domains` check with several SearXNG instances no longer reports a
  site as not indexed when only some instances answered with no results and
  their engines down while the others refused (blocked, rate-limited,
  challenged, timed out) or were never asked. The site stays "search
  failed", since most of the pool never searched it.

## [0.59.0] - 2026-12-15

### Added

- The serve page's Audit has a Time and tokens section, closed until opened,
  showing what each stage of a run took and cost: time, time waiting for the
  model limit, model calls, retries, 429s and searches, and input, output,
  reasoning, cached and wasted tokens, with totals. Reasoning and cached
  tokens read "–" where the provider reported none. Runs saved before stages
  were recorded show no such section.
- `--answers` reads the answers from a file, as `--clarify-only -o` wrote
  them, or from stdin with `--answers -`, as `--plan` reads a plan. Inline
  JSON works as before.
- Changing a plan in words now says when the change added sub-topics past the
  number its depth plans, with the new count and the max sources before and
  after: in the terminal's brief, on the serve page's review, and after
  `--refine` as a warning on stderr (an `info` event with code `plan-grown`
  under `--jsonl`). The
  larger budget used to come with no word.

### Changed

- Cancelling a run in the terminal now says where its checkpoint is kept and
  the `drsh --resume <path>` command that continues it, both after
  `drsh -p` and on the interactive session's start screen. A run cancelled
  before its plan was confirmed has no checkpoint and names none.
- Cancelling during Analyze, Fact-Check or Summarize now asks first: a
  resume keeps only the plan and the searches, and does the rest again. In
  the terminal the first `Esc` warns and a second within 5 seconds cancels;
  on the serve page the first click on **cancel run** turns it into
  **confirm cancel**. Any other key or click takes the warning back.
  Before the analysis one `Esc` or click still cancels, and `Ctrl-C` always
  does.
- The usage guide says what `--resume` reuses (the confirmed plan and the
  completed web searches) and what it runs again (every model phase).

### Fixed

- `drsh serve`: a reports directory moved and replaced while a question or an
  Apply/Undo on the page was under way could get that edit (its revision, its
  `.md` and `.pdf`, and the edit history) when it held a run of the same name,
  and the served report did not. Edits made from the page now always go to
  the directory `drsh serve` opened.

## [0.58.0] - 2026-12-14

### Added

- The serve page's Audit says how many distinct sites or owners each approved
  statement and each claim rests on: "Sources: 3 distinct sites or owners", or
  "Sources: all from github.com/ana". Pages of one domain count once, and on
  hosts many people publish on (GitHub, GitLab, Medium, Docker Hub, npm,
  Substack and others) each owner counts once. It is information only: no
  verdict or confidence changes, and a single authoritative source is not
  marked down.
- A run's `.json` has those counts in `source_clusters`. Earlier runs, which
  have none, open as before.
- `drsh audit <run.json>` prints a finished run's audit in the terminal,
  offline from its `.json`: the statements that passed and those blocked,
  with why; every claim's verdict, the checker's reason and each quote,
  marked found or not in the saved text; each source's provenance; and the
  further searches that were not run. `/audit` at a report's `ask ▸` box
  prints the open report's.
- The terminal shows the run's confidence: on the card a run ends on, under
  the title of a report reopened with `/resume`, and in the report printed
  without the live view.
- The plan's review, in the terminal brief and on the serve page, names an
  earlier run of the same question when the reports directory has one: when
  it ran, how many runs there are, its confidence and how many conclusions
  and recommendations its fact-check blocked. With none, it names the
  closest related run. The run is not held up. The terminal says how to open
  the earlier run (`/resume` in the session, the command from `drsh -p`),
  and the page has an "open" button. Instant plans have no hint.
- `/resume` and the serve page's Recent runs show each finished run's
  confidence and, when any were blocked, the blocked count:
  "high confidence · 2 blocked".
- `drsh kb check` and the serve page's "prior runs" show each run's depth
  tier, confidence and blocked count. `drsh kb check --json` has them as
  `depth`, `confidence` and `blocked`, `null` where the run's file does not
  say.
- `drsh list` shows a fact-checked run's blocked count (`Blocked: N`, and
  `blocked` in `--json`).

## [0.57.0] - 2026-12-14

### Added

- `/save`, `/discard` and `/undo` at the terminal's `ask ▸` prompt and in
  `drsh ask` keep, drop or take back a report edit at once, without a model
  call, as the serve page's buttons do. `/diff` prints the pending edit
  whole. The `/` menu under the `ask ▸` box lists them, and the note under a
  pending edit names them.
- Follow-up questions about a run are one conversation wherever they are
  asked. The serve page and `drsh ask` now save them in the run's
  `<name>.chat.jsonl`, as the terminal session did, and continue from what is
  there: a report opened or reloaded on the page shows its earlier questions
  and answers, and `/resume` shows those asked on the page. An edit applied,
  discarded or undone by a button or a command is saved with the question
  before it. Recent runs on the page orders a run by its last question, as
  `/resume` does.
- `drsh ask --fresh` asks without the run's earlier questions. They stay
  saved.
- A "citations" button above the serve page's reading view shows the report's
  links to its sources in the text, where they are left out by default. The
  browser remembers the choice. `GET /api/report/<name>.json?citations=1`
  returns the report with them. The reading view now also leaves out source
  links in bold or italic or split by a line break, and claim IDs it missed.
- The serve page can delete a finished run: a "delete" button on each of the
  Recent runs and in an open report's header, which asks before it deletes.
  The run's report, downloads, questions, edits and trace go, and the charts no
  other run uses; its saved sources leave the knowledge base. The run's record
  in the history file stays.

### Changed

- `drsh ask`, with `-p` too, gives the model the run's earlier questions and
  answers. A script that needs each question answered on its own should pass
  `--fresh`.
- A run's `.chat.jsonl` that is a symlink, or otherwise not a regular file, is
  no longer read or written. Questions are still answered, with a warning.
- The serve page's `/reports/` no longer serves `.chat.jsonl` files. A run's
  questions and answers are at `/api/chat/<name>.json`.
- Copy report on the serve page makes the Markdown from the saved run and the
  revision in effect instead of reading the `.md` file. Changes made to the
  `.md` by hand are no longer copied.
- Several subjects with figures for the same two years are one bar chart, a
  bar for each subject and year, instead of a two-point line for each. Two
  years of a single subject are no longer charted unless the analysis asks
  for it.

### Fixed

- Every bar in a chart has a label, in the SVG and the PDF. Bars were left
  unnamed when the labels were wide or the analysis gave none, and two could
  share a name. Labels that do not fit under their bars now make the chart
  horizontal, with a row for each bar.
- A chart says where a figure the sources disagree on was read ("Acme,
  example.org"), and leaves out the side the approved answer was decided
  against, named under the chart when the analysis asked for it.
- A line over the years no longer loses a year because the first of two figures
  for it was not confirmed. The one that was is drawn.
- `drsh list` showed a deleted run again once the same question was asked
  again, as the new run takes the deleted one's file name. It now hides it, and
  labels it `[deleted]` under `--all`.
- The plain diff of a report edit (`--no-color`, `NO_COLOR`, `TERM=dumb`)
  cut a removed paragraph to one line on a terminal. It now wraps it whole,
  as it does added text.
- An undo refused because another session had saved an edit of the same
  report since left the conversation answering from the report before that
  save, and kept a proposed edit made from it. It now moves to the report in
  effect and drops that edit.
- The `/` menu under the `ask ▸` box no longer runs past the foot of a short
  terminal: it scrolls with the highlighted command.
- Text wrapped in the terminal no longer splits an emoji from its skin tone or
  a letter from its accent, and measures `〈`, some East Asian scripts and a
  few symbols at their full width, which ran a row past the edge.
- Under `--domains`, when Firecrawl, Exa or Tavily reports that a listed page
  ended on a site off the list, the scraped text is discarded and the page
  keeps its search snippet, if it has one, marked `off_scope`. The check of
  each site before the run no longer counts such a page as read. A page the
  service reports no final URL for is still used.
  With or without `--domains`, a page these services report as ending on a
  private address is not used either.
- `drsh setup scraper --scraper direct` selects the built-in page reader, so a
  script can switch back to it from `none` or another scraper. It was refused,
  and the command's help and errors did not list `direct`.
- `drsh ask` no longer writes spinner frames, status lines or colour codes into
  scripts and logs. The spinner shows only when stdout and stderr are both
  terminals. An edit's diff and note are coloured only when stdout is a
  terminal, and the `ask ▸` prompt only when stderr is one. `--no-color`,
  `NO_COLOR` and `TERM=dumb` turn off the spinner and all of these colours.
  The spinner, diff and note of questions asked in the terminal session follow
  the same rules.
- `drsh update` shows no spinner under `NO_COLOR` or `--no-color`, as it
  already did not under `TERM=dumb`.
- The planning, the clarifying check and the check of `--domains` print plain
  status lines instead of an animated spinner under `--no-color`, `NO_COLOR` or
  `TERM=dumb`.

## [0.56.0] - 2026-12-13

### Added

- `drsh reshape <run.json>` writes a finished run's report again in another
  format, length or table amount, in one model call and from the findings
  already checked. The new report is saved beside the run, which stays as it
  is. It also writes the report of a run whose report call had failed. In the
  terminal, `/reshape` does it for the report that is open; on the serve page,
  the reshape button beside the downloads.
- The serve page compares two reports of the same question side by side:
  reruns, reshaped reports and replays, with each one's model, format,
  confidence, claims supported, sources, tokens and time.
- Reports say what the fact-check found: one line before the sources counts
  the claims supported, partly supported, contradicted or left without enough
  evidence, and each contradicted claim is named under it. It is in the `.md`,
  the `.pdf`, `--output` and edited reports, where it is marked as the
  original's. The terminal's completion card, a run reopened with `/resume`
  and the serve page's run header show the same counts. Instant runs, which
  are not fact-checked, show none.
- When no conclusion or recommendation passes the fact-check, the report's
  answer lists up to six facts that did, under "What the sources do support",
  grouped by option. It used to stop at "The sources found do not support a
  firm answer." Facts the sources disagree on are left out of the list.

### Changed

- `--replay` keeps every replay. A second replay of a question replaced the
  first one, its edits and its conversation; it is now saved as `<name>-2`
  under `reports/replay`.
- The clarifying check and the planning show what the model is doing from the
  start: waiting, thinking and for how long, then the questions or sub-topics
  written so far, in the terminal, on the serve page, in the Pi extension and
  under `--jsonl`. With a reasoning model the run looked stuck right after
  the question was asked. `model_call_timeout` now limits how long the
  clarifying check may stay silent, not how long it takes.
- The clarifying check and the planning no longer ask for JSON mode
  (`response_format`), which made some providers hold the thinking back and
  which some local servers refuse.

### Fixed

- The answer to a question that asks for a choice no longer says the same
  thing twice: a conclusion that rests only on claims one of the approved
  recommendations already rests on is left out of the report's answer. It
  stays in the `.json` and the serve page's Audit.
- The answer no longer repeats a statement when the fact-check blocks a
  broader one and its revision says only what an approved statement already
  does. The revision is left out, and the serve page's Audit and the `.json`
  show it blocked as a duplicate, naming the statement it repeats.
- The model is now told to copy a claim's figures without rounding them, and
  to cite the claim behind every figure, specification or scope it mentions,
  both when it writes the answer and when it revises a blocked statement. A
  statement that rounded a figure, or left out the claim behind one, was
  blocked even when the evidence supported it. A figure that no cited claim
  states is still blocked.
- "Not confirmed by the sources" no longer names an option the answer
  recommends just above.
- Every statement in a report's answer ends with a period. Some conditions
  lacked one and looked cut off beside the others.
- `drsh setup scraper` no longer says the built-in page reader leaves PDFs to
  their snippets: it reads text-based PDFs, with nothing to install. The
  README, the agent skill and the Pi extension's README say so too, and
  `drsh doctor` suggests the other readers only for JavaScript pages and
  complex PDFs.
- `drsh setup scraper` says what self-hosted Firecrawl adds over the built-in
  page reader: pages that need JavaScript, and complex PDFs. It said "full
  page text", which the built-in reader gives too.
- Search results whose address cannot be read, such as a redirect with no
  site in it (`http:///go/…`) or a private address, are left out before a
  search's pages are chosen. They took the place of real pages, were cited
  from their search snippet as a site called `http:`, and the same page could
  appear several times. In reports saved before this, the serve page shows
  such an address as text instead of a link to a site that does not exist.

## [0.55.0] - 2026-12-12

### Added

- The serve page switches models: click the model in the top bar to pick the
  saved one or one used before it, as `/model` does in the terminal. The pick
  is saved for later runs; a run already going keeps its model.

### Changed

- `drsh serve` follows configuration changes without a restart: `drsh model`,
  `drsh login`, `drsh setup` and edits to `config.yaml`, `agent.yaml` or the
  config directory's `.env` apply from the next run or question. Variables
  set in the shell still need one.
- The serve page's Audit names each source by its site, path and query under
  the title, in the source list and in the inspector, so two pages of one
  site with the same title can be told apart. Two sources that would still
  read the same show their full URLs. Hovering a row in the source list
  shows the full URL.

### Fixed

- A config directory's `.env` that sets `XDG_CONFIG_HOME` or
  `DEEP_RESEARCH_CONFIG_DIR` no longer makes runs look for the saved keys and
  model in another directory than `drsh login` saves them in.
- A model that slipped into another language (a Chinese answer to an
  English question, for example) could name the follow-up round's rows in
  it and search in it. The check is by writing system, not language. For a
  search, a name in another script than the question's falls back to the
  query, and a query in another script is kept only when its name is in the
  question's script. For a page read, a name or what to look for written in
  another script is cleared, and the read is dropped if that leaves both
  empty; a kept read is labelled by its name, else what it looks for, else
  its link. Each drop is noted in the activity log. A slip within one
  script, such as French on an English question, is not caught. A
  `--trace` now records the follow-ups the round ran (`follow_up_round`),
  and a replay runs those.
- The fact-check no longer takes a quote cut inside a word or a number as
  evidence: "size is 10" was found on a page that says "size is 100", and
  "costs 1" on one that says "costs 1,000" or "costs 1.5".
- A page that came back as little more than its buttons and headings no
  longer counts as a source that was read. GitHub's page for a source file is
  now read with its code, without the indentation and up to the lines the
  page holds (the first 1,000). A page with nothing to read, such as a
  GitLab file page that only says "Loading" or GitHub's page for a very
  large file, goes to the configured scraper, if there is one, when a run
  follows a link to it or revisits it. A search result keeps its snippet,
  marked as one. The built-in reader is now
  `direct/2`, so a `--revisit` of a page saved by an earlier version reads it
  but reports its text as `not_comparable` (`reader_differs`).

## [0.54.0] - 2026-12-10

### Added

- `/domains` on the terminal start screen limits the runs that follow to a
  list of sites, as `--domains` and the serve page's "Only these sites" do.
  `/domains clear` or `off` searches the whole web again, and a bare
  `/domains` says which is set. A site a run would refuse is reported at
  once. The start screen's settings row names the sites.

### Fixed

- `/resume` on the start screen continued a checkpoint on the sites given by
  `--domains` instead of the ones it was started with. It now always uses
  the checkpoint's own list.

## [0.53.0] - 2026-12-08

### Added

- The follow-up round can read a page that an already-read page links to,
  such as the chapter or file an overview points to, instead of only
  searching. Reads share the three follow-ups, stay within `--domains`, and
  follow one link, not the links of what they read.

### Changed

- Reports, and agents using the deep-research skill, are told not to turn an
  open question into a claim that something does not exist, or to guess why
  it was not found.

## [0.52.0] - 2026-12-08

### Added

- Integrated Knowledge Base browsing and `--revisit` staging into both the
  interactive terminal start screen (`/kb`) and `drsh serve`:
  - `drsh serve` now exposes localhost-only `GET /api/kb/search?q=&limit=`,
    `GET /api/kb/show?id=`, and `GET /api/kb/check?q=` routes backed by
    `kb.Base` via injected `web.Hooks` (preserving layering: neither `ui`
    nor `web` imports `kb`), serves `max_revisits` in `/api/info`, and
    accepts `revisit` capture IDs on `POST /api/run` (carried across
    `clarify_only` into `plan_only` via `--revisit`/`--kb`, preserved in
    `editedPlan()`, and rejected with `instant` mode, `resume`, or `plan`).
  - Added a collapsible Knowledge Base drawer on `drsh serve`'s start screen
    with **sources** search, capture preview (saved text, fact-check quotes
    and verdicts, other captures), **prior runs** check (exact and related
    runs), and up to 10 staged revisit chips that clear once a reviewed run
    launches (and stay staged when a plan review is discarded).
  - Promoted revisited pages in the plan review (`brief-revisits`) to full
    surface parity between the terminal brief and `drsh serve`
    (`docs/surfaces.md`, `TestSurfacesParity`, Playwright browser tests).
  - Added `/kb` (and `/kb <query>`) to the interactive terminal session:
    search saved captures offline, inspect saved text and fact-check
    verdicts, stage/unstage up to 10 captures for `--revisit` (or clear all
    staged pages from bare `/kb`), show staged revisits on the start screen,
    pass them only to new runs (never to `/resume`), and clear them after a
    completed run.
- Upgraded `drsh list` and history records (`research.jsonl`):
  - New runs persist their absolute `.json` artifact path (`json_path`) and
    depth tier (`depth`: `quick`, `standard`, `deep`, `instant`) in
    `research.jsonl`; legacy JSONL records without those fields continue to
    decode cleanly.
  - `drsh list` now displays each run's model, depth tier (inferring `instant`
    on older `instant: true` records), total duration (sum of stage `wall_ms`
    when present), and saved `.json` report path (`Report: <path>`, shown
    relative to the working directory when inside it and absolute otherwise,
    directly usable with `drsh ask`).
  - Runs whose recorded `json_path` no longer exists on disk are hidden by
    default; pass `--all` to include them labelled `[deleted]` (legacy records
    without `json_path` remain visible).
  - Added `--query`/`-q` (case-insensitive multi-word match across title,
    question, and model), `--model` (case-insensitive model substring filter),
    `--limit`/`-n` (newest-first cap), `--all`, and `--json`
    (`{"runs": [...], "total": N, "skipped": M}`) flags to `drsh list`.
- Related/paraphrased past run detection in `drsh kb check`:
  - `drsh kb check --json` keeps `kb: 1`, `runs`, and `total` strictly
    exact-match while adding an additive `related` array (same entry shape,
    always present as `[]` when empty, capped by `--limit`). Non-exact
    complete, failed, and stopped runs whose question and title cover at
    least half of the query's distinctive terms (pure-Go Unicode case and
    accent folding, English stopwords dropped, exact or bidirectional
    4+ rune prefix matching; no SQLite index touched) are ranked by overlap
    coverage then recency.
  - In human text output, when no exact match is found (`total == 0`) and
    related runs exist (including alongside unread-file warnings),
    `drsh kb check` prints a `related past runs:` section with each run's
    date, state, path, and single-line verbatim question.
  - The Pi extension (`integrations/pi`) accepts the additive `related`
    field in `research_kb` (`action: "check"`) and surfaces related past
    runs in tool output when no exact match is found while keeping plan
    review exact-only.
- Deterministic 12-character hex short capture IDs (`short_id`, derived as
  `sha256(id)[:12]`) in `drsh kb` alongside full `a1.*` capture IDs:
  - `drsh kb search` prints 12-character short IDs by default in human text
    output (for both best hits and other captures); pass `--full-ids` to print
    full `a1.*` IDs instead.
  - `drsh kb search --json` and `drsh kb show --json` keep `kb: 1` and full
    `a1.*` `id` fields unchanged while adding an additive `short_id` field on
    hits, other captures, and shown captures (cache schema bumped to v4 with
    an indexed `short_id` column).
  - `drsh kb show <id>` and `drsh --revisit <id>` accept 12-character short
    IDs and unambiguous 8–12 hex character prefixes (case-insensitive),
    resolving via the SQLite index (with in-memory fallback on cache failure)
    before running the same `os.Root` file read and digest verification.
    Unknown prefixes return `not_found`, ambiguous prefixes return the new
    `ambiguous_id` error code, full `a1.*` IDs keep the stateless index-free
    fast path (including `stale_capture`), and `--revisit <short_id>` records
    the resolved canonical full `a1.*` ID in plans, traces, JSONL events, and
    run `.json` artifacts.
- Built-in pure-Go PDF text extraction (`direct-pdf/1`) in the default built-in
  reader (`scraper: direct`, and model-named URL reads when `scraper: none`).
  When `liteparse_path` is unset, public text-based PDFs (`application/pdf` or
  `%PDF-`-prefixed `application/octet-stream`, up to 20 MiB) are extracted in
  memory with no external tools — enforcing SSRF address checks, `--domains`
  redirect scoping, a 50-page cap, a 30s parse timeout, and panic recovery so
  malformed, encrypted, scanned, oversized or timed-out PDFs degrade cleanly to
  search snippets. When `liteparse_path` is configured, LiteParse (`liteparse`)
  continues to take precedence.
- PDF extraction and configured-scraper fallback in `--revisit`:
  - `SearchTools.directReader()` now reads PDFs directly (keeping dial-time
    SSRF checks, hop-by-hop `--domains` redirect enforcement, and `FinalURL`),
    using LiteParse (`liteparse`) when `liteparse_path` is set and the built-in
    pure-Go PDF parser (`direct-pdf/1`) otherwise. Both report
    `not_comparable` (`reader_unknown`) in `compareText`, leaving `direct/1`
    HTML diffing untouched.
  - When direct reading fails on an empty JavaScript shell, bot challenge,
    unsupported content type, or HTTP refusal (`401`, `403`, `429`, `451`),
    `--revisit` now falls back to a configured external scraper (`firecrawl`,
    `exa`, or `tavily`) with live/uncached fetch options (Firecrawl `maxAge: 0`
    and `storeInCache: false`; Exa `maxAgeHours: 0`; Tavily `/extract` fetches
    live). Static HTML pages still run through `direct/1` first, and missing
    pages (`404`, `410`), server errors, off-scope redirects, private targets,
    and cancelled reads never fall back.
  - Firecrawl (`metadata.url` / `metadata.sourceURL`), Exa (`results[0].url`),
    and Tavily (`results[0].url`) now populate `ScrapedContent.FinalURL`, and
    `--revisit` rejects off-scope (`out_of_scope`) or private
    (`target_rejected`) fallback final URLs.

### Changed

- `drsh update --check` on a binary built from source (`dev` or a
  `git describe` version) now queries GitHub and prints the latest published
  release (`latest release: vX.Y.Z (current: <version>, source build; rebuild
  from source or reinstall a release to update)`) with exit code 0 instead of
  refusing. `drsh update` without `--check` still refuses to overwrite a source
  build, and the startup version notice remains silent on source builds.

### Fixed

- `--domains` preflight and `drsh doctor --domains` on SearXNG (JSON and HTML)
  now distinguish an unindexed or nonexistent domain from partial upstream
  engine failures (rate limits, suspensions or CAPTCHAs on 1–2 engines while
  other engines work). When a domain probe returns zero results alongside
  unresponsive upstream engines, `CheckDomains` checks whether a sibling domain
  in the batch found pages or runs at most one shared `site:` canary probe; if
  other `site:`-capable engines answer, the domain is reported `unindexed`
  (with its home-page check and unresponsive engine count) instead of
  `search-failed` (`rate-limited` / `unavailable`). When all upstream engines
  fail the canary too, `search-failed` is kept.

## [0.51.1] - 2026-12-07

### Fixed

- `ui.Setting.Flag` (used by terminal `/command` settings and `drsh serve`
  requests) now returns clear numeric-bound and whole-number errors for all
  count settings (`topics`, `sources`, `words`, `concurrency`) instead of
  `"not one of its choices"`. Entering `/concurrency` above the configured
  ceiling now explains the ceiling and how to raise it via `config.yaml` or
  `DEEP_RESEARCH_CONCURRENCY`.
- Updated stale Firecrawl hints in `drsh init --docker`, the generated
  `docker-compose.yml` header, and `drsh doctor`'s `scraper: none` fix text to
  reflect that the built-in HTML reader (`scraper: direct`) fetches full page
  text by default, while Firecrawl/Exa/Tavily (and LiteParse) are optional for
  JavaScript-rendered pages and PDFs.
- `drsh doctor` now shows OpenRouter's free-model daily request counter and
  free-model cap note only when a free model (`openrouter/free` or `*:free`) is
  configured, omitting them for paid models.
- `drsh doctor` (including `--domains` and `--only search`) now displays a live
  per-step spinner on TTY stderr (`checking model`, `checking search`,
  `checking scraper`, `checking pdf`, `checking domains`) during slow probes,
  and stays silent when stderr is piped or under `TERM=dumb`/`NO_COLOR`.
- `drsh init --docker` now writes `search_engine: "searxng"` and
  `searxng_url: "http://localhost:8888"` into `config.yaml` instead of
  appending `SEARXNG_URL` to `.env`, leaving existing explicit search settings
  in `config.yaml` untouched and warning if `.env` or shell variables override
  the written local SearXNG config. Subsequent `drsh setup search` changes now
  take effect cleanly without a stale `.env` entry shadowing `config.yaml`.
- Scripted `drsh setup search` and `drsh setup scraper` now warn before running
  their check (and with `--no-check`) whenever an active `.env` or shell
  variable overrides what is being saved, naming the overriding variable,
  value, and exact `.env` path or shell source.

- `drsh kb search` and `drsh kb check` now classify drsh helper JSON files
  (saved plans including refined plans and plans with report specs, clarifying
  questions or answers, and `drsh settings` output) by schema rather than
  hardcoded filenames (`plan.json`, `questions.json`, `options.json`). Renamed
  helper files such as `plan2.json`, `plan-refined.json`, `refine.json`, or
  `answers.json` are silently ignored and cached in the search index by SHA-256
  digest (`state = "ignored"`, cache schema version bumped to 3) instead of
  emitting repeated `skipped: not_a_run` or `unsupported_run` warnings, while
  corrupt and unrelated JSON files still report `skipped` warnings.
- Plans, refined plans, clarifying questions, answers, and other non-run JSON
  files (or invalid `.partial.json` files) saved in the reports directory no
  longer appear as past runs or stopped checkpoints in `/resume` or the serve
  page's Recent and Interrupted runs lists. Passing one to `drsh ask` or opening
  it directly via `/?run=<file>` now reports cleanly that it is not a finished
  run instead of showing an empty report screen, leaving Ask enabled, or
  triggering a cascade of 404 requests.
- Active runs now hold a non-blocking OS file lock on a hidden companion file
  beside their checkpoint (`.<name>.<id>.partial.json.lock`), released when
  the run ends or the process exits and removed when the checkpoint is
  discarded. Another process running `/resume`, `drsh serve`, or direct
  `drsh --resume` no longer lists an in-progress checkpoint as `· stopped` or
  allows resuming or discarding it while running; once the run stops or
  crashes, the checkpoint immediately appears as `· stopped` and can be
  resumed.
- Terminal pickers (`Renderer.pickRow`, used by `/resume`, `/model` and
  setting menus) now clip long titles with an ellipsis to fit beside their
  note within the terminal width, keeping the timestamp, run number and
  status badge (`· stopped`, `· current`, `· now`) intact instead of
  truncating them at the right edge.

## [0.51.0] - 2026-12-05

### Fixed

- Instant mode (`--mode instant` / `/mode instant`) now derives lexical
  relevance terms from the question (`tools.QuestionTerms`) so off-topic search
  results are ranked down and skipped, and filters fetched pages for lexical
  overlap (`tools.TermOverlap`) before calling `Answer`, failing cleanly when
  no relevant pages remain instead of summarizing unrelated scrapes.
- Instant mode now uses a dedicated answer prompt (`writeFindings` without
  `[source.block]` tags, research-plan boilerplate, or Summarize's 300-word
  brief target), defensively strips stray `[N.M]` passage tags outside code
  blocks and Markdown links, and no longer emits the misleading
  `"follow-up round off: analysing what the plan found"` progress event.

### Changed

- URL-suggestion calls (search-off mode, search-fallback suggestions, and
  replacement searches for unread pages) now stream without JSON mode,
  recovering JSON from plain text via `jsonPayloads`. Their reasoning streams
  as `Thinking` events labelled with the sub-topic name in both the terminal
  and serve page Research views, and live progress (`suggesting URLs — …`)
  ticks on each sub-topic's tree row without flooding the activity log or
  piped plain output.

### Added

- `reasoning_effort.follow_up` (`DEEP_RESEARCH_REASONING_EFFORT_FOLLOW_UP`),
  defaulting to `low`: follow-up query selection now has its own reasoning
  effort key instead of inheriting `reasoning_effort.analyze`, and logs its
  own level.
- `--effort` (and `/effort` on the start screen, a control on the serve page,
  and a parameter of the Pi tool) caps how hard each pipeline phase reasons
  for one run (`auto`, `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or
  `max`). `auto` keeps each phase's configured `reasoning_effort`; any other
  level caps phases left at `default` or configured higher while leaving
  already-lighter phases (such as `plan`, `clarify` and `follow_up` at `low`
  under `--effort high`) at their lower level, and leaves post-run `chat` on
  `reasoning_effort.chat`. Untouched by `--mode instant`; carried on plans
  (`effort`) through `--plan-only`, `--refine`, `--plan` and `--resume`, and
  accepted beside `--plan`, `--resume` and `--replay` to override.
- The built-in page reader can read PDFs with LiteParse's `lit` command
  (`npm install -g @llamaindex/liteparse`), installed on your machine and
  named by `liteparse_path` (or `LITEPARSE_PATH`). It is off until set: a
  PDF then keeps its search snippet as before. drsh still downloads the PDF
  itself, with the same address checks as any page, up to 20 MiB, and hands it to `lit`, with OCR off, which reads up to
  `liteparse_max_pages` pages (50) within `liteparse_timeout` (60s). A PDF
  it cannot read in time or at all keeps its snippet. Such pages carry the
  reader `liteparse` in the run's `.json`. Only the built-in reader uses it
  (not Firecrawl, Exa, Tavily or `--revisit`). Under `--domains`, a PDF
  read this way is held to the list at every redirect. `drsh doctor` shows
  a `pdf` line when it is set.

## [0.50.0] - 2026-12-04

### Added

- Brave Search as a web search engine: `search_engine: brave` with
  `BRAVE_API_KEY` (or the key `drsh setup search` stores), offered in the
  setup's engine list and `--engine brave`. Brave searches its own index
  and returns snippets, not pages, so the page reader (built-in, Firecrawl,
  Exa or Tavily) reads the pages of the results a run keeps, unless
  `scraper: none` keeps them snippets; there is no `scraper: brave`.
  Brave's monthly quota, which it answers with the same 429 as its
  per-second limit, is reported as `quota` and does not slow the run's
  searches as a 429 does; a rejected key is reported as
  `unauthorized`. A `--domains` list too long for Brave's 600-character
  query is split across several searches.

- Model calls and searches slow down on their own when the provider or the
  search engine answers 429 (too many requests). Each has a limit on calls
  at once that a 429 cuts to what the service took of the burst (the most
  calls it was serving at once while it refused them), with
  a pause of the
  provider's `Retry-After` (else 2 s) before anything new starts; a retried
  call waits its turn, and its timeout starts only once it is sent. A 429
  no longer uses up one of `model_call_retries`: the call goes back in the
  queue, up to 8 times, so the fact-check's parts finish against a provider
  that takes far fewer than 8 at once instead of failing. Answered
  calls raise it again one step at a time, counting only calls started after
  the last cut. The terminal's live frame and the
  serve page both show each change ("model calls: 6 at once, down from 8
  (rate-limited; pausing 2s)"), and `--jsonl` sends it as a `throttle` event.
  A website refusing a page read, and OpenRouter's daily free-model cap, do
  not count. A limit lowered this way is kept for a day in `limits.json` in
  the user cache directory, so the next run starts below the wall instead of
  hitting it first, and says so; a run with no 429 raises it by one. The
  file holds no question or result; delete it to forget.
- `--concurrency N` (and `/concurrency` on the start screen, a control on the
  serve page, a parameter of the Pi tool) runs one research with fewer
  searches at once, from 1 up to the configured `concurrency`, which is now
  a ceiling: a higher value is refused before any call. Below 3 it also
  limits model calls, so `--concurrency 1` sends one at a time; at 3 or more
  the fact-check keeps its 8 calls at once. A plan carries the value
  (`concurrency`) through `--plan-only`, `--plan`, the serve page's review
  and `--resume`; `--mode instant` sets it to 1. `drsh settings` gives a
  count's `min`.
- The run's `.json` and `--trace` file record what each stage took and cost
  (`stages`): its time, model calls, attempts, retries and 429s, the time
  calls waited for the limit, input, output and wasted tokens (reasoning and
  cached tokens when the provider reports them), and its searches. A
  reviewed run (the serve page's review, the Pi extension's, or
  `--clarify-only` → `--plan-only` → `--refine` → `--plan` by hand) counts
  the planning done before it too: each step writes what it took into what
  it hands on (`cost` in the plan and in the `--clarify-only` JSON and
  `clarify` event), and the run adds it to its Plan stage, without the time
  spent answering and reviewing in between, and a `--resume` of it keeps
  that planning (`plan_cost` in the checkpoint). A change that fails
  after its call was billed sends what it took (a `cost` event), and the
  plan kept under review carries it. The
  method to measure a change of concurrency with them is in
  `docs/evaluation.md`.

### Changed

- The `parallelism` config key is now `concurrency`
  (`DEEP_RESEARCH_CONCURRENCY`): it caps how much runs at once, and a lower
  value only slows a run, which "parallelism" did not say. The old key and
  `DEEP_RESEARCH_PARALLELISM` are still read; the new name wins when both
  are set.

### Fixed

- Changing the search engine in `drsh setup` with the built-in page reader
  set no longer reopens the page-reader picker, and setup's review names
  that reader instead of calling it Firecrawl.

## [0.49.0] - 2026-12-03

### Added

- The serve page's Recent runs can be searched. The box beside the heading
  keeps the finished runs holding every word typed, in their headline,
  question or file name, as `/resume` does. The server searches the whole
  reports directory (`GET /api/runs?q=…`), so a run older than the 50
  listed is found too. `/` goes to the box, Enter opens the top match and
  Esc clears it.

## [0.48.0] - 2026-12-03

### Added

- A released drsh says when a newer release exists, in one line with no
  prompt: `drsh vX is available (you have vY): run drsh update`, at the
  bottom of a bare `drsh`'s start screen and in `drsh serve`'s banner. The
  line comes from a check cached for a day in the user cache directory. A
  stale cache is refreshed in the background with a five-second limit, so
  startup never waits on the network; a failed check shows nothing and
  waits a day, and launches that start together make one request. There is no line and no request under `-p`, `--silent`,
  `--jsonl`, a pipe, or for a source build. `update_check: false` (or
  `DEEP_RESEARCH_UPDATE_CHECK=false`) turns it off.
- A `harness` key (`DEEP_RESEARCH_HARNESS`) names the program drsh runs
  inside when it answers drsh's model calls on its own local endpoint. The
  Pi extension sets it to `Pi`, and a report then names its model as
  `Pi <id> (<provider>)`, the provider taken from the model's first segment.
  The `.json` records it as `harness`.

### Changed

- `drsh update` prints a short "What's new": the newest three releases,
  up to five entries each on one line marked added, changed or fixed, and a
  link to the full changelog, instead of every release's changelog in full.
  On a terminal a spinner names the step under way (checking, reading the
  changelog, downloading, installing), and the result line is coloured;
  `drsh update --no-color`, `NO_COLOR` and non-terminal output stay plain.

### Fixed

- A run through the Pi extension's bridge, or any endpoint on a loopback
  address, named that address as its provider: reports said
  `via 127.0.0.1`. A loopback host now names no provider, and serve's banner
  and page and setup's summary show the same line as the report. With
  `provider: claude` the harness is ignored, since such a run never goes
  through it.

## [0.47.0] - 2026-12-02

### Changed

- Fact-checking now separates cited-source verification from cross-source
  contradiction detection: the analyzer receives `[source.block]` passage
  tags and may record `refs` per claim; support calls cluster claims by
  cited pages and read only those pages at higher resolution (pinning cited
  blocks and adjacent caveat blocks), while a parallel cross-source
  contradiction sweep inspects uncited pages for direct factual conflicts.
- Fact-checker replies now emit evidence before reasoning and status, asking
  for short contiguous body quotes; when a supported claim fails verbatim
  quote locating, one focused rescue call re-checks only the missed claim(s)
  against their cited pages under the same strict quote check.
- Figures absent from both cited claims and the question remain blocked in
  code (and revisions are pre-filtered before recheck); figures echoed from
  the question are flagged explicitly for the inference check rather than
  blindly blocking gap statements or valid range coverage.

### Fixed

- Malformed fact-check replies with code fences, leading prose, or multiple
  broken verdict separators are recovered, intact verdicts can be salvaged
  from mid-array damage, repairs are logged, and unreadable replies keep
  more context.
- Concurrent fact-check calls queued behind an actively streaming sibling
  on a serializing model server no longer trip the silence timeout and burn
  retry attempts.

## [0.46.1] - 2026-12-01

### Fixed

- A misplaced bracket between fact-check verdicts could discard a whole
  batch of judgments. drsh now recovers that separator when the entire
  corrected reply is valid JSON, then checks each verdict against its sources.

### Changed

- Pi's result card shows supported claims first and breaks down insufficient
  claims by cause. Expand the card for all claims and the saved reason
  beneath each unconfirmed claim.

## [0.46.0] - 2026-12-01

### Added

- A plan can be refined in words before it runs: `p` in the terminal's brief,
  "refine plan" on the serve page, "Refine…" in Pi, and `--plan FILE --refine
  "cover night trains too"` for scripts. The planner changes the plan as asked,
  keeps the sub-topics the change does not touch, and the report is written
  for the change too.

### Changed

- The planner reads the answers to the clarifying questions after the search
  results, and is told that one which does not answer its question says what
  to cover. Before the results, an answer such as "include ferries as well"
  got a sub-topic in name, filled with what the results listed.
- An entry of `--answers` with no `question` is taken as such an instruction;
  it was dropped.
- The README's run diagram, demo and plan review show refining a plan.

## [0.45.0] - 2026-12-01

### Changed

- The fact-check's parallel calls have a row each, in the terminal, on the
  serve page and in Pi: which claims, recommendations or conclusions the
  call judges, and whether it is waiting, thinking, writing (with a count),
  stalled, being retried, done or failed. They shared one status line and
  took it in turn several times a second, which read as one call starting
  over. `--jsonl` carries their states as `call` events.
- The fact-check's calls are named for what they judge: "conclusions k2-k4"
  and "recommendations r1-r2, conclusion k1", where `part` was "inferences
  k2-k4" and "inferences r1-k1".
- `demo.gif` is recorded again, with the fact-check's rows.

### Fixed

- A retry's notice names the call it retries and says what its next attempt
  is allowed ("retrying fact_checker claims c1-c6 (attempt 2 of 3, allowed 4m
  of silence)"), with a pause only when there is one. "retrying fact_checker
  in 4m0s" read as a four-minute pause, and two calls of one fact-check
  printed the same line twice.
- The token total moves through the analysis, the fact-check and the report.
  It stood still from the research to the end of a run: the checkpoint's
  recorder did not pass it on.
- A retried call reports its own attempt: its wait, its count and its
  reasoning start over. They carried on from the failed attempt, so the wait
  included it and the new answer could read "no new output".

## [0.44.1] - 2026-11-30

### Changed

- The README's run diagram and the Pi extension's cover are drawn in darker
  colours, with pages as sheets in place of rings on the lines.

### Fixed

- The skill searches the saved runs before a new run, then checks for the
  same question, and asks when one covers it. It only checked, which misses
  a question worded differently.
- `drsh kb check` counted every file it passed over as one that could not be
  read, so beside files that are not runs a new question was never just "not
  researched before". Files that cannot be a run no longer count. The
  `--json` of `search` and `check` gives the count as `unread`, and a run
  drsh cannot read (one with a question and a report, but of another version
  or with another field missing or mistyped) is now skipped as
  `unsupported_run` rather than `not_a_run`.

## [0.44.0] - 2026-11-30

### Added

- `drsh kb`, a knowledge base of your saved research. `drsh kb search
  "<query>"` finds the sources saved runs kept, by
  full-text search (SQLite FTS5, BM25 ranking, title matches weighing most), across
  the reports directory and its immediate subdirectories (Pi's and the
  skill's run folders), grouped by page with each run's date; `drsh kb
  show <capture-id>` shows one with its saved text and the fact-check's
  quotes, verdicts and claim statuses. Offline: no key, search engine or
  network. `--json` prints one versioned document for programs. A run's
  `.json` changed since the search makes its old capture IDs stale rather
  than silently pointing at the new contents. The index lives in the user's cache
  folder, private to them, and can be deleted while no search runs.
- `--revisit ID` reads again, live, a page an earlier run saved, chosen
  by its capture ID from `drsh kb search` (repeatable, up to 10; `--kb
  DIR` says where to look them up, default `--reports`). Only the page's
  address goes into the run: none of what the earlier run kept of it
  reaches a model, and the page as read now is a source like any other,
  checked with the rest. The pages share the run's page budget, are read
  before the sub-topics search by the built-in reader (never a hosted one,
  which may answer from its cache), and are held to `--domains` at every
  redirect. Each one's outcome (read, gone, refused, out of scope, …) is an
  `info` event's `revisit` field and is in the run's `.json` under
  `revisits`. Plans, checkpoints and traces keep the choice, so `--plan`
  runs without the knowledge base, `--resume` reads again only what failed
  for a passing reason, and `--replay` fetches nothing. The brief lists
  the pages. The footer's source total counts them apart ("1 revisited +
  5 planned"), on the serve page too. The bundled skill offers it when
  the user wants current evidence on pages a search found.
- A revisited page's text is compared with the text the earlier run saved:
  the outcome's `text` is `same` or `differs` when one version of the
  built-in reader extracted both, else `not_comparable` with the reason
  (a saved snippet, a reader unrecorded or hosted, another reader version,
  …). It compares the extracted text, not the page. Each run's `.json` now
  records what extracted each page's text (`reader` on its citations,
  `direct/1` for the built-in reader at its version), and `kb show` returns
  it in its `reader` field, which was always `null`.
- `drsh kb check "<question>"` says whether this same question was
  researched before: its saved runs, newest first, each complete, failed
  or stopped (a checkpoint to resume). The same question means equal but
  for case and spacing, so a question with one word changed is another;
  reworded ones are `kb search`'s. It reads only the head of each file, so
  it answers in about 0.3 s for 312 runs. The bundled skill runs it before
  starting a run and tells you what it found; the run still researches
  afresh, with nothing of the earlier runs in it.

### Changed

- Asking the same question again into one reports directory no longer
  writes over the earlier run and deletes its chat log and report edits.
  The earlier run keeps its files and name, so links to it, its downloads
  and its kb capture IDs keep working, and the new run is saved as
  `<name>-2`, `-3` and so on, with its trace beside it. `/resume` and the
  serve page's list number the runs of a question run more than once
  ("· run 2"), so they can be told apart. `--replay` still
  replaces the saved replay of the same question under `reports/replay`.
  A resumed run is saved the same way, beside any report of that question
  already saved.

- The README's picture of a run is redrawn in the serve page's dark
  palette: sub-topics as threads of pages, the fact-check as the gate they
  pass, and the knowledge base. The README has a section on `drsh kb` and
  `--revisit`.
- The README's demo is recorded again on today's screens, in 39 seconds
  instead of 71, and ends on `drsh kb search`.
- The README's serve page screenshots are taken again on today's page.

### Fixed

- Mutually exclusive flags now end a `--jsonl` invocation with one failed
  `done` event carrying the validation error.
- An edits lock left by a crash that could not be removed (a directory in
  its way) made a save or report edit retry forever; it now fails with the
  error.
- The built-in reader took a page with a title and no text (an app's
  empty shell, which a browser fills in) for a page, its title alone the
  evidence. It is now a page that could not be read.
- `--resume` given a finished run's `.trace.json` took it as the
  checkpoint, wrote the run's progress over it and deleted it at the end;
  it now takes only a checkpoint (`.partial.json`) and points to
  `--replay` for a trace.
- A run's charts are saved before the run appears on the serve page, which
  could show its report with charts missing.
- A new run no longer takes the name of an earlier run whose edited exports
  were left behind, whose download link then served the new run's text.

## [0.43.0] - 2026-11-29

### Changed

- `install.sh` with `DEEP_RESEARCH_MODIFY_PATH=1` adds `~/.local/bin` to
  `PATH` in the shell's startup files (bash's `~/.bashrc` and login file,
  `~/.zshrc` or fish's `conf.d/drsh.fish`), once however often it runs;
  without it, or for another shell, it still only says how. A drsh installed off
  `PATH` ran from Pi but no terminal found it.
- Pi extension: where drsh's folder is not on `PATH`, the install offer
  adds "Install drsh and add it to PATH", and after installing shows what
  the installer said about `PATH`, where it showed only what it installed.
- `drsh setup search` and `setup scraper` say when an OpenAI-compatible
  model has no API key yet, and name `drsh setup` as the next step: the summary listed the
  model beside two passing checks and suggested a run, which then failed.
- docs/services.md: search alone is sections 1 and 2 (SearXNG, then
  pointing drsh at it); Firecrawl is section 3, optional, and ends with
  `drsh setup scraper`. "Before you start" tells Docker that is missing
  from a daemon you may not use yet, and how to use a `docker` group added
  since login without sudo. The `config.yaml` comment on `firecrawl_url`
  said pages without it are snippets; the built-in reader fetches them.
- Pi extension: the local-search request asks the agent to check search
  alone (the full doctor's search line for a drsh that names no release
  of 0.42.0 or later), says drsh needs no key for runs on Pi's model,
  tells it not to touch credentials, and points at the installed drsh's
  guide; the first call with no drsh, once the user accepts the install,
  runs its question rather than asking to be called again.

## [0.42.0] - 2026-11-29

### Changed

- docs/services.md published SearXNG on every interface (`-p 8888:8080`),
  open to anyone on the network; it binds it to `127.0.0.1` now.
- Pi extension: where search has nothing of its own, the first run of a
  session offers to have the agent set up a local SearXNG, following
  docs/services.md. Search off or public instances are read from drsh's
  configuration, so the offer shows at once; before a run, only a
  configured SearXNG is checked (one search, shown as a spinner Esc
  skips), and a hosted engine is neither checked nor offered.
- `drsh settings` prints `search_source` (`off`, `public_searxng`,
  `configured_searxng`, `hosted` or `invalid`): where a run's searches go,
  read from the configuration without a request.
- `drsh doctor --only search` runs the search check alone, without the
  model and scraper checks.
- Pi extension: the settings screen shows the model that answers the run,
  marked `· agent` when the agent named one, and lets you pick another for
  that run; a model Pi has no sign-in for is refused before anything runs
  instead of failing in the first call with the bridge's 502.
- Pi extension: with drsh not installed, `/research`, `/research-doctor`
  and the agent's first `deep_research` call offer to run drsh's
  installer ("Not now" first, naming the command and where drsh goes), and
  find the drsh it installs even off Pi's `PATH`. The first run stopped on
  an error with the install command.

- Pi extension: a research the agent starts goes as `/research` does when
  Pi has a UI: the settings screen, with the agent's question editable and
  its choices marked `· agent`, then the plan review (`review_plan: false`
  skips it), the view above the prompt, `/research-stop`, and one run at a
  time across both. Asked in chat, a run went on the agent's wording and
  settings with no plan to check. `/research`'s screen shows the question
  too, and a run the user cancelled tells the agent not to retry.
- Pi extension: `/research-model` filters its list as you type, keeping
  the models whose name holds every word typed, as drsh's own picker does.
  The list of every model Pi knows ran to hundreds of rows, read ten at a
  time with the arrows.

### Fixed

- Pi extension: a resumed run's card was titled "resume" and its
  checkpoint's path instead of its question. A report with no links in
  its body showed "0 cited" for sources it lists as its citations; the
  count is left out then, as drsh's own export lists them all.
- Pi extension (0.3.3): the package ships a `CHANGELOG.md` of its own, so
  Pi's "Extension Updates" notice lists what each release changed. It had
  none, and Pi said nothing about an update. The notice starts with the
  release after 0.3.3, the first version Pi records.
- Pi extension: a sub-agent's row in the live view ran past a narrow
  terminal and wrapped, its search continuing mid-word on a line of its
  own. The view's rows are now cut to the terminal's width.
- Pi extension: a run's card, and the text the agent gets, listed every
  blocked recommendation and conclusion in the `.json`, including the
  originals an approved revision had replaced in the report. They now name
  only what the report names as not established, as drsh picks it.

## [0.41.0] - 2026-11-28

### Changed

- Pi extension: a `/research` run's result is drawn as a card (status,
  confidence, the claims the fact-check did not confirm, the tokens used,
  the run's folder) instead of the text sent to the model, which showed the
  model's instructions and the whole report before the agent said it again.
  Ctrl+O expands the card.
- Pi extension: the settings screen says what the setting under the cursor
  does; the plan review shows the depth, pages per topic, follow-ups and
  each sub-topic's search, and refuses an edit past drsh's sub-topic limit
  before the run instead of after it.
- Pi extension: the live view shows what the model is doing under the
  phase, marks follow-up sub-topics, folds finished sub-agents into one line
  once the search is over, shows the fact-check's tally, and counts
  searches only once the run starts. Pi's footer names the stage in one
  case (`research: Fact-checking`), and the agent names the run's folder
  once instead of every full path.

### Fixed

- A verbatim quote of a sentence with a link in it was not located in its
  page when the scraper had written a line break after the link before
  punctuation or a closing emphasis marker ("[Name](url)\n, built by"):
  made visible, the break was a space before the comma. The claim the
  checker had supported was made insufficient, the conclusions resting on
  it were blocked, and a run on encyclopedia pages, whose sentences are
  full of links, could end at low confidence with nothing approved. Only
  that whitespace is dropped; a quote with any other difference is still
  not located.
- Pi extension: the run's card and the agent counted the fact-check's raw
  verdicts, so a run whose claims were made insufficient after the check
  counted them supported beside the conclusions those claims had failed. They
  now count each claim as the run concluded it, under `claims:`.
- Pi extension: during the fact-check the live view still showed the
  analysis's last line with a second clock; a phase change now clears it,
  and the repair pass's call reads as revising.
- Pi extension: after a standard run the agent offered a deep run as the
  one that "includes a fact-check step", though the run had been checked. It
  now offers a broader run, a checked one after an instant run, and none
  after a deep one.
- Pi extension: a run stopped at its plan said "Nothing more was spent"
  beside the tokens the planning used; it now says web research did not
  start. A zero cost is no longer shown as `$0.0000`.
- With web search off, a page the model named on a site that refuses
  automated readers (a publisher behind a bot check, a `403`) was cited
  unread as `~ unverified`, the fact-check could only call every claim on
  it insufficient, and the model kept naming pages on the same site. Now a
  search that leaves such pages asks the model once for readable pages
  with the same evidence, such as an open copy or an article reporting it,
  and reads those ahead of the unverified ones; it asks nothing when the
  pages read already fill the budget. A site that refused is named to every
  later suggestion as one to prefer other sites to. A bot-check page now
  reports its own code, `challenge`, instead of `scrape_failed`.
- A status from the scraping service itself, such as a Firecrawl key
  rejected with `401`, was reported as the page's status, so a `404` from
  the service read as a page that does not exist. It is now coded
  `scraper_<status>`.
- Pages a search returned past a sub-topic's source budget never said how
  their fetch went: their rows spun and then vanished when the topic ended,
  a refused page or a replacement that loaded alike. They now settle as
  `not used: budget full`, naming the fetch's outcome, in the terminal and
  on the serve page. Pages read are also given the budget before pages
  kept unread, so an unread page no longer takes the last slot from one
  that loaded.
- An unverified source's row said only `~ unverified`, the same for a page
  refused with `403` as for one never fetched. It now names the fetch's
  code: `~ unverified (403)`.
- The built-in reader took a not-found page served with `200` (a "soft
  404", titled "404 - Page not found") as the page and cited it. It is now
  read as the page's `404`.

## [0.40.2] - 2026-11-28

### Fixed

- The clarifying questions were asked from the model's memory alone, before
  any search: a name with a newer common meaning got questions offering only
  the senses the model knew from before its cutoff. With web search on, the
  clarifier now sees the question's search results first. A plan made in
  the same process (the terminal) reuses that search; the serve page and
  the Pi extension, which plan in a second `--answers` run, search again
  there.

## [0.40.1] - 2026-11-28

### Fixed

- A report edit left pending in a conversation while the same question was
  run again into the same reports directory could be saved onto the new
  run, whose report then became an edit of the old one, exported with the
  old run's header. A save or undo now checks that the run is still the
  one the conversation was about and refuses the edit otherwise.
- On the serve page, two tabs on one report shared its pending edit: an
  edit proposed in one replaced the other's, and "save it" typed in the
  other saved an edit its reader had never seen. Each conversation now
  saves only the edit it was shown.
- Saving an edit again after that same edit had been saved and undone in
  another session said "saved as revision N, it is the report now" while
  the original was in effect. It is refused as stale.
- Pi extension: moving to another branch with `/tree` kept the previous
  branch's last report, last run and research model, so `research_ask`
  and `/research-resume` used a run the branch never had.
- Pi extension: a run stopped at the step into the search, after its plan
  was approved but before drsh's first checkpoint, left `/research-resume`
  with nothing to resume and the plan's edits only on disk. It now runs
  the approved plan again.
- Pi extension: a new sub-topic typed in the plan review lost a leading
  number or dash, `3.5 vs 4 throughput` becoming `5 vs 4 throughput`. A
  number or a dash is taken as a list marker only with a space after it.
- Pi extension: an instant run offered its plan for editing, and drsh,
  which searches the question as asked at that depth, ignored the edit.
  The review is skipped for an instant plan, as in drsh's own brief.
- Pi extension: after a report, the agent offered "a new deep_research"
  and follow-ups "via research_ask", its own tool names, which a Pi user
  cannot use. It now suggests `/research` (with `--mode deep` for more
  depth) without promising a fact-checked result, and offers to answer
  follow-ups from the run's saved files, saying those answers are not
  fact-checked.

## [0.40.0] - 2026-11-28

### Added

- Pi extension: on the `/research` settings screen, ←/→ steps the setting
  under the cursor through its values in place, wrapping at the ends.
  Enter still opens the setting's full list, and the cursor now stays on
  that setting afterwards instead of going back to Start.
- Pi extension: `/research-resume` continues the last stopped, failed or
  incomplete run in the session from its checkpoint, or the checkpoint
  path given. A run stopped during its questions or planning, which drsh
  keeps no checkpoint for, starts again with the same question, settings
  and answers. Typed while a stopped run is still winding down, it waits
  for it instead of saying a run is already going. Only the agent could
  resume before, through `deep_research`'s `resume`.
- Pi extension: token counts past a thousand are abbreviated, `10.1K`,
  `1.5M`, in the live view and the usage notice after a run.
- Pi extension: a running research shows a spinner and the time the
  current stage has taken (m:ss), as drsh's own live frame does, and
  running sub-agents spin. Through a long model call with no events the
  view used to stand still and look hung.

### Changed

- The status of a streamed model call (`waiting for the model to start`,
  `thinking · 0:12`, `15 claims (+2 in 1s) · 2:11`…) is sent every second
  instead of every five, so the clock it carries counts in seconds on the
  terminal frame, the serve page and in Pi, where it jumped five at a time.
  "No new output" still waits ten seconds of silence. The status is now
  one line: a reasoning model's latest 150 words no longer follow it after
  a newline. Every view showed the first line only, the reasoning comes
  whole as `thinking` events, and the `--jsonl` stream and the run's
  `.json` timeline keep every status, so at one a second the copies would
  have filled them.
- Pi extension: the live view no longer shows the model's streaming
  reasoning. Its latest words, replaced as they streamed, were too hard to
  read; drsh's own frame dropped it for the same reason.

### Fixed

- Pi extension: `/research-stop` did not stop a run. Pi runs one submitted
  command at a time and `/research` held it for the whole run, so the stop
  waited behind the run it was meant to end. `/research` now returns once
  the run has started.
- The token count stopped when the research phase ended: drsh sent the
  total only with each new source, so the analysis, fact-check and report,
  most of a run's tokens, added nothing on the terminal frame, the serve
  page or in Pi until the run was over. Each model call's usage is now a
  `token` event, sent when the call ends (providers report usage then, so
  the count moves per call, not during one).
- Pi extension: on the `/research` settings screen with depth at instant,
  changing a setting instant holds (with Enter, or now ←/→) dropped its
  "(held by the depth)" mark while the value stayed held. The change did
  nothing for that run and came into force unseen once depth was changed.
  A held setting now stays held, and a warning under the list says to pick
  another depth, as drsh's own `/mode` does. The plan review's "A plan
  needs at least one sub-topic" now shows the same way, under its options,
  instead of at the top of the screen. The "(held by the depth)" mark
  is gone from every row: the warning says it when you try to change one.

## [0.39.0] - 2026-11-24

### Added

- When a search fails or finds nothing on the subject, the model suggests
  URLs and drsh fetches them, as it does for every query with
  search off. The activity log says so (`searxng unreachable · model
  suggesting URLs to fetch`). A run whose SearXNG was down or refusing
  used to end with nothing. Only a page that loads is evidence: what the
  model writes about a page is never kept as the page, a URL that does not
  load is dropped, and when none loads the search fails as before. With
  search off, a URL that cannot be fetched for a reason other than not
  existing stays an unverified source, so a run without network access
  still answers. The URLs are fetched in Go, by the scraper or, with
  `scraper: none`, the built-in reader, so nothing has to be installed
  (`curl` included, which Windows may lack). Each request lists the pages
  already suggested in the run and asks mostly for others, so every topic
  no longer ends with the same one page and nothing new.

### Changed

- The built-in page reader writes each page as Markdown: tables with their
  header row, which the excerpts score row by row, nested lists, and code
  blocks as the page has them. It used to write a table's cells with no
  header row or separator, so no page it read had a table to score.

## [0.38.2] - 2026-11-23

### Fixed

- A scraped page with deeply nested emphasis markers could hold a run's
  fact-check and quote check for tens of seconds, where Esc could not stop
  it: each pass that strips emphasis frees one level, and a 40 KB page
  nested thousands deep took thousands of passes over all of it, once per
  form of the page. The stripping now stops after ten passes, which every
  page measured settles well within; a page that has not settled by then
  has its quotes located only as written.

## [0.38.1] - 2026-11-21

### Fixed

- An OpenAI-compatible endpoint that caps answers at 4096 tokens when
  none is asked for cut every analysis off: a reasoning model spent the
  cap thinking, and the run ended with "the model's answer was cut off at
  its output limit". Calls now ask for 64000 output tokens in the
  streamed phases and 16000 elsewhere, as Claude calls do. A call whose
  prompt and limit exceed a server's context window is asked again for the
  tokens the error says fit, and one OpenRouter refuses as over the
  account's per-request budget is asked again without the limit; later
  calls keep it. Only an endpoint that does not know the parameter has it
  left out for the rest of the run.

## [0.38.0] - 2026-11-21

### Added

- Up in the start screen's empty box brings back the questions you ran
  before, newest first, as at a shell; Down goes the other way and past
  the last empties the box. They come from the history, each once.

### Fixed

- The planner still planned research on archived projects: 0.37.3 showed
  it the question's search results, but those are mostly guides that keep
  recommending a project long after it is archived, and a planner at low
  effort followed them. It now gets a second search for archived,
  deprecated or discontinued projects, and for each GitHub repository in
  the results whether it is archived and when it last received commits.
  It must write down each option's status before planning and plans only
  the current ones, unless the question names one. On the same results the
  archived project went from six plans in eight to none.

## [0.37.3] - 2026-11-21

### Fixed

- The planner plans from today's web, not only the model's memory. It
  named a comparison's options from what the model knew, so it could plan
  a project archived after the model's training cutoff and miss what
  replaced it. With search on, the plan call is now shown one search of the
  question (titles and snippets; no page is fetched) and told to plan the
  alternatives they show as current and leave out one they report archived
  or replaced, unless one as recent says it is still maintained. The search
  is reused when the brief replans the same question, and a failed or slow
  one plans from memory as before.

## [0.37.2] - 2026-11-20

### Changed

- Building from source needs Go 1.27 (was 1.26). CI builds and lints with
  1.27.4 and golangci-lint v2.15.0.

### Fixed

- Every model call is told today's date. None was, so the model took its
  training cutoff for the present: the clarifying check called an arXiv ID
  from the month before "not yet available" and offered last year's paper
  with the same number in its place. The clarifier is also told never to
  doubt something only for being newer than it knows.

## [0.37.1] - 2026-11-16

### Fixed

- Rendered reports, `ask` answers and update notes stay readable in
  terminals whose theme repaints the 256-colour greys. The dark style drew
  prose in grey 252, which one desktop theme sets to #46464f, dark on a dark
  background; prose and plain code now use the terminal's own foreground,
  and rules and image captions the same colour dimmed, as the live frame
  already did.
- A run that fails for want of search returns to the start screen with
  its error laid out: the problem as a headline, the cause and reason
  under it, and each fix (SearXNG in Docker, or Exa or Tavily) on its own
  line with the guide's link, instead of one run-on paragraph. On stderr
  and in JSONL it stays one line, now saying that retrying will not help
  rather than that results will be thin, as none came back.

## [0.37.0] - 2026-11-16

### Added

- Built-in `direct` HTML/plain-text page extraction, selected when no
  extractor or Firecrawl address is set. Explicit `none` remains snippets
  only. The reader preserves corrections and table context and checks
  public destinations at connection time and on redirects.
- Public checker regression cases for superseded SQLite WAL guidance and
  attribution of BloombergNEF projections to an IEA report, and
  checkpoint-mode busy-handler context.

### Fixed

- Isolate the zero-allocation display-width regression from asynchronous
  cleanup in other tests, retaining its strict zero-allocation assertion.

### Changed

- Evidence prompts identify snippets and give decisive pages more context
  within a bounded budget. Research-plan requirements survive into analysis
  and follow-ups; instructions check publisher, edition and numeric scope.
- Reports favor concise checked answers, explanatory substance and compact
  comparisons. Long unconfirmed candidate paragraphs stay in the audit;
  limits and source labels are written for readers. Model provenance follows
  the references, long citation titles are shortened for display, and
  qualified figures cannot become exact chart points. Detailed format adds
  mechanisms and trade-offs rather than repeating every claim with a quote.
- Long chart titles wrap in both SVG and PDF, and PDF section headings
  stay with the first chart instead of being stranded on the previous page.
- Pi extension 0.1.7 accepts optional numeric qualifiers in saved claims.

## [0.36.0] - 2026-11-15

### Added

- Short report titles. The report was headed by the whole question, which
  could run to four lines. The planner now also writes a headline of eight
  words or fewer, in the same call, so it costs no request. It heads the
  `.md` and `.pdf` with the question under it in smaller type, and also
  the completion card, `/resume` and the serve page. `drsh list` and the
  page's recent runs list the run by it. The `.json` and the history record
  carry it as `title`, and the `plan` event as `plan.title`. A run with no
  title (instant runs, older runs) is headed by its question as before.
- The serve page's live frame now matches the terminal's:
  - each topic's activity sits under one header in the topic's colour,
    opened by a click or its digit, and `a` shows or hides the activity;
  - topics are numbered, `#1`, `#2`…, in the tree and the activity;
  - a page's read and its check are one row: a spinner, then a green,
    yellow or red dot, linked;
  - rows are styled by kind;
  - a topic's tree row follows its searches, reads and errors;
  - the source total splits off the follow-up round;
  - the reached phases on the strip open what each phase did (the plan's
    sub-topics, searches and terms, every topic's rows, each phase's
    reasoning, with when it started and how long it took), and `Esc`
    closes the view.
- `docs/surfaces.md` lists every feature the terminal and the page share,
  so the two cannot drift apart again unnoticed. `TestSurfacesParity` fails
  when a listed feature is missing from either side. `make web` (part of
  `make verify`, and a CI job) runs the page in Chromium with Playwright
  against a recorded run, one test per feature.

### Changed

- Reports read as reports, not as the pipeline's working. The answer's
  unconfirmed statements sit under "Not confirmed by the sources", without
  the checker's reason after each. The fixed lines say what happened in
  the reader's words ("The sources found do not support a firm answer"), and
  no longer mention a "run", "the program" or "the fact-check". "Computed
  figures" is now "Key figures": each figure and its value, and the charts,
  with a line naming any point left out of a chart. The formula and inputs
  table, the method note and the failures moved out of the report, and so
  did the Fact-Check section, the Suggested Searches and the Other Sources
  Retrieved. The serve page's Audit shows all of them, with new Figures and
  Further searches sections, and the `.json` keeps them. Citations take one
  line each, "Title — site · snippet only" with the title linked, and the
  PDF sets them smaller without printing URLs: nine sources took a page and
  a half.
- The serve page's audit numbers what it names: "Claim #1",
  "Conclusion #1", "Recommendation #1".

## [0.35.0] - 2026-11-15

### Added

- Computed figures and charts. A report's numbers were the model's own
  arithmetic, and a wrong total read exactly like a sourced one. The
  analyzer now marks the claims that state a figure and names the
  operations over them (sum, difference, product, ratio, share, percent
  change, mean, min, max, compound growth); the program evaluates them
  exactly, from inputs that passed the fact-check and are written in a
  passage they were supported on. A claim stating a computed figure is
  supported when its words state the result at their own precision and
  contradicted when they state another figure. Units never convert: a sum
  of different units or scales is refused, the difference of two
  percentages is in percentage points, and a scale both sides of a ratio
  carry cancels. A computation that only restates one of its inputs (the
  quarters summed after the last was derived from the year's total) is
  refused as checking nothing.
- Reports close with a "Computed figures" section: each figure, its
  formula and its inputs linked to the pages they were read from, and what
  could not be computed, with why.
- Charts are drawn whenever the checked figures make a series, asked for
  or not: one subject over years as a line, several subjects in one year as
  bars, never a rank or two reports of one figure as a series. A point that
  is not a supported figure is left out and listed with why. Charts are
  written beside the report as content-named `chart-<digest>.svg` files
  (listed in `done`'s artifacts), drawn as vectors in the PDF, shown on the
  `serve` page, and given as tables in the terminal. No extra tool is
  needed.
- A claim with no figure given takes the one its words state, with the
  unit written beside it ("828 metres", "$12.4 million", "4.5%"); a number
  in a name, a quoted title, a date or a comparison's reference ("up from
  13%") is not taken for it.
- The Pi extension's digest lists the computed figures and the ones that
  could not be computed.

### Changed

- The Markdown and PDF reports read on their own: they cite no claim or
  computation ID and no "finding 5" from the fact-check's prompt, naming
  each claim by its subject or words, each computation by its label and
  each source by its title. The `.json` keeps the IDs.
- The Fact-Check section says what the check found about each claim it did
  not confirm, in words: Partly supported, Contradicted, Disputed, Not
  established, Not checked. It used symbols ("? unverified", "✗ not
  verified") that did not tell a contradicted claim from one no passage
  settled.
- A recommendation or conclusion that states a number none of its claims
  states is not approved: arithmetic in a statement's own words reached the
  answer unchecked. One may rest on a computation, and stands or falls
  with it.
- The analyzer is told to credit a figure only to a page that writes it,
  to give every claim its own ID, and to chart like with like.

### Fixed

- A source's table is no longer left out of the excerpt a model reads for
  being long. A US cities run fetched the Census Bureau's release with
  every population asked for, in two tables, and reported that no retrieved
  text stated them: the excerpt went to a prose sentence, a "Subscribe"
  heading and a "Press Kit" link. A table is now scored and shown by its
  header and the rows that answer (by a word that tells rows apart), its
  heading carries it, and two tables of the same subjects both fit.
  Replayed on the same recorded evidence, the run answered with another
  page's 2025 estimates before and with the Census Bureau's 2024 figures,
  all five supported, after.
- Table cells that PDF extraction ran together ("2,866,1182,834,4721") and
  minus signs scraped pages escape ("\\-0.9") are read as written.

## [0.34.1] - 2026-11-14

### Fixed

- Source excerpts can select matching rows from long multi-line blocks
  that previously lost to short metadata passages. Compact evidence is
  budgeted beside other claims' passages before filling spare space, keeping
  section context and column headers within the same source limit.

### Added

- The maintainer checker evaluation can save exact prompts, parsed responses
  and governed outcomes, fail strictly on incorrect judgments, and compare
  per-ID results across repeated runs. The evaluation guide documents how
  to investigate and verify a correction without conversation context.

## [0.34.0] - 2026-11-14

### Changed

- The Plan phase view is easier to scan: each sub-topic's number and name
  are in the colour its sub-agent has in the research tree, a blank row
  separates the sub-topics, and the search terms are separated by dots and
  wrap between terms instead of splitting one across rows.
- The install script reads as a checklist: a mark for each step, the
  version installed (or the version it replaced, on an upgrade), the line
  that puts the install folder on your `PATH` when it is missing, and the
  first commands to run. It is in colour on a terminal, and plain when piped
  or when `NO_COLOR` is set.
- `drsh setup`'s service check is easier to read: a green, yellow or red
  mark per check, the detail and its fix wrapped under their own column
  instead of the terminal breaking words (and links) back at the first
  column, the failure in red, and each key in the hints set apart from what
  it does.
- `drsh serve` starts with a short banner instead of a bare "serving on"
  line: the page's link (clickable in terminals that support it), the
  model and search the page's runs will use, the reports folder, and how to
  stop the server. It is in colour on a terminal, and plain when the log is
  redirected or `NO_COLOR` is set.

## [0.33.1] - 2026-11-13

### Fixed

- `drsh doctor` and the docs now count the clarifying check in a run's
  model requests: at most 14 with web search (quick 26, standard 28, deep 32
  without), not 13. The check runs by default wherever someone can answer
  it, and the budget was one request short of what a terminal run spends.
- The configuration docs say that the call choosing the follow-up searches
  uses the `analyze` reasoning level, so raising it slows that call too.

## [0.33.0] - 2026-11-11

### Added

- Edit a finished report by asking for it in the post-run conversation,
  in the terminal, `drsh ask` and the serve page alike: "cut the
  background section", "add a paragraph on the limitations". The model
  proposes an edit straight away, on the likelier reading when a request
  could mean two things, and you see the change above the reply, the new
  text rendered as the report is and marked in the margin; reply to adjust it, or say "save it", "discard that" or "undo the last edit" (the page also has apply,
  discard and undo buttons). Additions are written from the run's saved
  pages and cite them, and a link to a page the run did not read is
  refused. Each save is a revision with its own `.md` and `.pdf`, labelled
  as edited after the research; the run's own files and its fact-check are
  left as they were. A proposed edit is refused if another session has
  saved an edit of the same report in the meantime.

- Click a phase on the live frame's strip (Plan, Research, Analyze,
  Fact-Check) to see what it did: the plan with each sub-topic's notes,
  search and terms; every row of each topic's research; and for the later
  phases their logged rows and the model's streamed reasoning, whole, which
  the frame showed only the first line of. The view scrolls with the
  arrows, Page Up/Down and the wheel; `Esc` or a second click goes back,
  and with a view open `Esc` closes it instead of cancelling the run.
- The run logs what the analysis came to (its claims, recommendations,
  conclusions, confidence and gaps) as a row of its own.

## [0.32.0] - 2026-11-09

### Changed

- A clarifying question in the terminal now lists `your own answer` after
  its readings and before `skip`, and you type the answer in that row.
  The question no longer has a filter box: typing used to filter the
  readings like a search bar, and a typed answer showed up only once it
  matched none of them.

### Fixed

- A picker whose input ended (a cancelled run, or keys piped in) with text
  that picked nothing read the end again forever, repainting in a busy
  loop. It now leaves the picker, as Esc does.
- When the search that began a page's scrape was stopped, a search that
  had waited on it and woke after the retry had finished downloaded the
  page again. A stopped scrape now keeps its retry, and every search that
  waited on it shares that one.

## [0.31.0] - 2026-11-08

### Changed

- The live frame's activity tail no longer repeats a topic's name on every
  row. Each topic has one header with its number, row count and latest row,
  and its rows sit under it, shut until you press its number (`1`–`9`) or
  click the header. The search engine's line for each search now carries
  its topic (`sub_id` on the `info` event), so it is filed under that
  topic too. While the frame is up the terminal reports clicks, so
  selecting text or opening a link in it takes Shift. The live frame is now
  drawn on the terminal's alternate screen: on the main screen, Warp
  reported clicks by their row in the program's growing output block, not
  on the screen, and they landed rows away from what was drawn.

### Added

- The start screen's question box and the `ask ▸` box take several lines:
  Ctrl-J, or Enter after a `\`, starts a new line, Up and Down move between
  them, and a paste keeps its line breaks where they used to become
  spaces. The model gets the question as typed; the brief, the live frame,
  the report's heading, `drsh history`, `/resume` and the completion
  notification show it on one line, which also fixes a `-p` question with
  line breaks breaking the frame. The planner's spelling fix of a question
  over several lines is applied in its own lines, and not at all when it
  joins or splits words.

### Fixed

- A run whose `.json` record could not be saved ended `complete` and
  removed its checkpoint, leaving nothing to ask about or resume. It now
  fails, saying so, and keeps the checkpoint (`drsh --resume`). A Markdown
  or PDF that cannot be saved is still a warning.
- The report, PDF and `.json` replaced the previous run's files in place,
  so a failed write could leave them truncated. Each is now written beside
  its file and renamed over it.
- Two topics' searches fetching the same page at once both downloaded it.
  A page being fetched is now shared with the searches that ask for it
  meanwhile.
- The topic that lost that race for a page was told to the analysis as
  having found nothing.
- A timeout that is not a duration (`model_call_timeout: 30 min`) was
  silently the default; it is now refused, naming the key.
- On the serve page, discarding a checkpoint could race with a run being
  launched from it; and asking about a run read a `.json` symlinked from
  outside the reports directory, which the page's other routes refuse.
- Each fact-check call rebuilt the same evidence excerpts; they are built
  once.
- `drsh history` held every run's full record in memory to print a few
  fields of each.
- Pi extension (0.1.4): a slow reader of a streamed answer had it all queued in
  memory, and a call arriving after the run was stopped still reached the
  provider.

## [0.30.2] - 2026-11-03

### Fixed

- Ctrl-C or SIGTERM sent to `drsh serve` while it served a run cancelled
  that run and left the server going. The runs serve starts no longer take
  signals, so a signal stops the server, as documented.
- A headless run stopped by SIGINT or SIGTERM exited 0 after its
  `done: cancelled` line, so `drsh -s -p q > r.md && next-step` went on as
  if it had finished. drsh now ends by the signal after the done line, and
  the exit status says the run was stopped.
- Pi extension (0.1.3): `/research --no-follow-ups on` turned follow-ups on. A
  setting named by its drsh flag now means what the flag means:
  `--no-follow-ups` alone or `=true` turns them off, and `on`/`off` after it
  are refused with a pointer to `--follow-ups on|off`.
- Since 0.30.0 a headless run caught SIGINT even when started with it
  ignored, so a script's background `drsh --jsonl -p … &` was cancelled by
  Ctrl-C at the script. An ignored signal now stays ignored.
- Pi extension (0.1.3):
  - A standard or deep run whose fact-check did not finish was described to
    the model as an instant run, one search and one answer, and its
    confidence, blocked recommendations and gaps were left out. It is now
    said to be unchecked, with the rest of its digest.
  - A second `/research` typed while the first still waited on its question
    or settings started a run of its own, and `/research-stop` could then
    lose track of it. The first holds the run from the start.
  - Editing the plan turned an untouched sub-topic named like a list item
    (`3.5 vs 4 throughput`, `-O2 vs -O3 builds`) into a new one, `5 vs 4
    throughput`, without the planner's query.
  - An answer typed under "Other…" past drsh's 300 characters, or more than
    three answers from the model, failed the next stage after every question
    was answered. A typed answer is cut to 300 characters, as the terminal
    cuts one, and the tool refuses too many or too long answers up front.
  - A cancelled `research_ask` read as a failure with no reason; it now says
    it was cancelled.
  - A stopped run with no checkpoint was said to have stopped before its
    plan, even when its checkpoint could not be saved. It now says either may
    be why.
  - Looking for the checkpoint a killed run left no longer fails the call
    when a file disappears while it looks.

## [0.30.1] - 2026-11-01

### Changed

- The Pi extension (0.1.1) shows a screenshot of a run in progress in the
  [Pi package gallery](https://pi.dev/packages) and its README.

### Fixed

- Pi extension (0.1.2):
  - On Windows, stopping a run (Esc, `/research-stop`) left nothing to
    resume. Windows kills a stopped process outright, so drsh never wrote
    the `done` line that names its checkpoint. The extension now finds the
    checkpoint the run saved in its own reports directory, checks that it
    holds a question and a plan to resume, and offers it. The same applies on any
    platform when drsh is killed or crashes.
  - `research_ask` with no `run` reads the last run that wrote a report. A
    run stopped or failed after it no longer hides it behind "no research
    run in this session yet".
  - drsh installed after the session started is picked up as soon as
    `/research` or `/research-doctor` finds it. Before, the agent kept the
    placeholder `deep_research` tool until its first call failed with
    "call again".
  - `/research` completes an option's values when it is named by its CLI
    flag (`--no-follow-ups`), as the command already accepted. An option's
    value is now split at its first `=` only.

## [0.30.0] - 2026-10-31

### Added

- A [Pi](https://pi.dev) extension, `@juanhuttemann/pi-deep-research` (`integrations/pi`).
  - The `deep_research` tool shows a run's progress live in Pi. It asks the
    clarifying questions in Pi's dialogs, offers a plan review, stops on Esc
    keeping its checkpoint, and resumes from one.
  - `research_ask` answers follow-up questions from a run's pages.
  - The commands are `/research` (with a settings screen),
    `/research-stop`, `/research-model` and `/research-doctor`.
  - Model calls go to Pi's own model through a local OpenAI-compatible
    endpoint, so drsh needs no model setup there, and the run's usage is
    counted in Pi's session.
- `drsh settings` prints the run settings as JSON, with each option's flag
  (`arg`) and a count's `flag` and `max`. It is the list the terminal and
  the serve page draw from, so another program can offer the same choices
  without keeping a copy of them.
- The `--jsonl` `done` line names the run's resumable `checkpoint` when it
  left one. Before, a caller had to glob the reports directory for
  `*.partial.json` and could not tell this run's from an older one.

### Fixed

- A headless run (`--jsonl`, `--silent`, a pipe) killed with SIGINT or
  SIGTERM died with no `done` line, so a program driving it could not tell a
  cancellation from a crash. It now stops as a cancellation, writes
  `done: cancelled` with its checkpoint, and exits. A second signal still
  ends it at once.

## [0.29.0] - 2026-10-30

### Security

- `serve` answered any client that sent `Host: localhost`, so with `--addr`
  off loopback another machine could launch runs on your credentials and
  read every report. It now also requires the connection to come from this
  machine.
- Credentials in an endpoint's query or path (`?api_key=…`, `/sk-…/v1`)
  reached error messages, `--jsonl`, the history and `doctor`; only the
  userinfo was removed. `setup`'s review and `login`'s override note printed
  SearXNG, Firecrawl and model endpoints with their credentials. All of
  them are redacted now.
- With no user cache directory, the provider catalog was cached in a fixed
  directory under the shared temp dir, where another user could plant the
  endpoints `login` sends a pasted key to. There is no cache then.
- The scrape guard let shared address space (100.64.0.0/10, carrier NAT
  and Tailscale), 192.0.0.0/24, 198.18.0.0/15 and 240.0.0.0/4 through.
- A page title holding `](https://…)` set its citation's link target in
  the exported `.md` and `.pdf`. Titles and URLs are escaped.

### Changed

- The model picker (`setup`, `login`, `model`, and "other model…" in
  `/model`) asks for the provider first, then lists only that provider's
  models, instead of one list of every model of every provider. Esc goes
  back a step.

### Fixed

- "Saved to reports:" after a run, and `/model`'s "using provider · model"
  on the start screen, were printed flush left, out of the column of the
  screen around them. Both are indented as it is; the latter is the start
  screen's note now.
- An instant run left the planning spinner running: it repainted stderr
  for the rest of the process, over the report and the follow-up questions.
- A history line cut short by a kill was glued to the next run's, and both
  were lost. `null` and `{}` lines were listed as blank runs and not
  counted as unreadable.
- `--replay` of a trace with a search that has neither a result nor an
  error panicked; it is refused on load. A query that failed and was then
  answered replayed the failure.
- Quotations that hold another quotation, or that wrap onto a second line,
  were never checked, and invented words around a genuine inner quotation
  kept their marks. Quotations in Chinese, Japanese, Thai and other
  scripts written without spaces were never checked at all. An escaped
  `\"…\"` quotation of a page always lost its marks.
- A `--plan` file with more than 8 sub-topics ran them all, past the run's
  source budget; it is refused.
- A SearXNG instance answering every query with no results was preferred,
  and a healthy one behind it never asked.
- A claim citing a URL without its scheme (`go.dev/doc/x`) lost its source.
- A fact-check status with whitespace around it (`"supported "`) was read
  as unrecognized and blocked what rested on the claim.
- `run_timeout: 1800` meant 1.8 microseconds, and every run failed with a
  deadline naming no key; a bare number is now refused with the key named.
  `DEEP_RESEARCH_MAX_DEPTH` was ignored.
- `provider: claude` with an Anthropic-compatible `ANTHROPIC_BASE_URL` from
  the environment alone went through Claude Code, which dropped that URL
  and key. A `claude auth status` that failed moved the run to the API key
  silently; it is now said.
- Claude models that refuse adaptive thinking (Haiku 4.5) failed every
  streamed phase; the request is sent again without it.
- `doctor` and `login` passed a misspelt model on Anthropic's own API.
- Emoji outside the main block (🈁, 🀄, 🩰, ❤️, ☕, ✅) were measured one
  column, and a row holding one scrolled the live frame.
- A long follow-up conversation outgrew the context window, and every later
  question about the run failed. Each question now carries the latest 8
  turns.
- With stderr redirected, the ask box read the question blind, with no echo
  or line editing; the terminal now edits the line as a shell's does.
- The brief and the clarifying questions waited for a key past the run's
  deadline and through a cancel from the serve page.
- Tokens of an attempt that failed mid-stream were left out of the total.
- A sub-topic that only re-found pages another had cited was reported to
  the analysis as having found nothing. `also_found_by` depended on which
  sub-agent finished first. A search sent before a refusal and answered
  after it cleared the "search is refusing" state.
- A repeated claim ID could be renamed to another claim's ID.
- SIGQUIT left the terminal raw and the cursor hidden.
- A multi-byte character was drawn byte by byte while typed.
- `--plan-only -o` into a directory that did not exist lost the plan.
- `setup` could say nothing was saved after saving a key.
- A `!command` key whose command left a child running could wait past its
  timeout, as could `claude auth status`. A `!command` key is resolved
  again after five minutes, so `serve` no longer sends an expired token.
- `$BROWSER` set to a command line (`firefox %s`, `firefox --new-window`)
  or a Windows path opened nothing.
- An international `--domains` entry (`bücher.de`) matched none of its
  pages, which engines return as punycode.
- A JSON answer from SearXNG could be thrown away for an HTML request when
  another query was refused meanwhile.
- One page over the size limit failed a whole hosted search or scrape; its
  text is cut instead.
- `serve` held a stalled client's request body or event stream forever.
- Deeply nested lists or quotes set PDF text a character a line, off the
  page.
- `--depth` and `--sources` together are refused; `--sources` used to win
  silently.

## [0.28.0] - 2026-10-30

### Added

- Instant answers: a fourth depth, `--mode instant` (`/mode instant` on the
  start screen, the serve page's depth control), marked "not fact-checked"
  where it is chosen. `quick` is unchanged and still checked. An instant
  run searches the question as asked and makes one model call that
  answers from the pages found, citing and quoting them: no planner call,
  no brief, no clarifying questions or follow-ups, and no analysis,
  fact-check or report call. Measured on four questions it took a median
  of 22 seconds and 5 thousand tokens, against 113 seconds and 30 thousand
  for a quick run with every setting at its least. It sets every setting
  not given to its least (one sub-topic, two pages, a brief report without
  tables), which neither the config nor a flag beside it changes (an
  ignored flag is warned about). The report says it was not
  fact-checked, its confidence is `unchecked`, and the quote check still
  unquotes what no fetched page says. It is refused with search off. The
  brief's `d` key and the page's review cycle through it too, as
  `instant (not fact-checked)`, putting every option at its least, and
  another depth after it puts the plan back as it was.
  Plans, checkpoints and traces record it, so `--plan`,
  `--resume` and `--replay` end as the run did, and a checked run is never
  replayed unchecked. `doctor`'s request count names it. New
  `reasoning_effort.answer` and
  `answerer_instructions` steer its call.

### Removed

- The `b` key (and Ctrl-Z) that released the live display, and `--detach`,
  its flag. It stopped drawing the run but kept the terminal until the
  report was written, which read as backgrounding a run that was not.
  `--detach` is still accepted, with a deprecation warning, and does
  nothing; the JSONL stream has no `detach` event.

### Changed

- The start screen's keys no longer list `[esc] quit`; Esc still quits.
- The start screen's settings row no longer shows the depth at its
  default. It read as fixed until the plan was ready, and the brief shows it
  again, where `d` changes it; set away from the default (`/mode`,
  `--mode`), it is listed with the other changed settings.

### Fixed

- Enter on `/mode`, typed whole, ran `/model`: the menu listed `/model`
  first and took the highlighted row. A command typed whole is now the one
  highlighted and run.
- Leaving a report's `ask ▸` box for the start screen (an empty line or
  Esc, after a run or a `/resume`) left the report filling the screen above
  it. The screen is now cleared first.

- The Windows installer (`install.ps1`) failed to parse in PowerShell:
  `"removed $old: ..."` reads `$old:` as a drive-qualified variable, so
  `iex (irm .../install.ps1)` stopped before installing anything. CI now
  parses both install scripts.

## [0.27.0] - 2026-10-29

### Added

- Clarifying questions. Before planning, one low-effort call checks what
  the question leaves open that would change the research (the audience,
  the market, the period, which product) and asks up to three questions,
  none for a clear question. In the terminal they open in the picker: pick
  a reading, type your own, skip one, or Esc to leave the rest. On the serve
  page they are radio groups before the plan. The answers reach the
  planner, the analysis and the report, never the fact-check, and never
  rewrite the question. The brief shows each answer under the question it
  answers, the live run keeps them under the question, and the report
  opens with them as "Read as" (terminal, `.md`, PDF, `/resume`, the serve
  page's run view). `c` (the page's "change answers") asks again and plans
  for the new answers, keeping the brief's settings. `--clarify auto|off` (key `clarify`,
  `/clarify`) turns it off; `reasoning_effort.clarify` and
  `clarifier_instructions` tune it. Runs nobody can answer (`--jsonl`,
  `--silent`, a pipe, `--detach`, `--plan`, `--resume`, `--replay`) make
  no call. Scripts use `--clarify-only` to get the questions as JSON and
  `--answers` to hand them back. Plans, checkpoints, traces and the `.json`
  sidecar carry the questions and answers, and the history record the
  answers.

- Report formats. `--format standard|brief|detailed|table` (key
  `report_format`) picks the report's shape: `brief` is about 300 words
  with at most a table or two, `detailed` about 1500 words, and `table`
  puts the comparison in tables with little prose. `--words N` and
  `--tables none|some|many` (keys `report_words`, `report_tables`) override
  the format's length and amount of tables. Every format keeps the
  program-written answer, the quote check, the Fact-Check section and the
  citations. The start screen sets them with `/format`, `/words` and
  `/tables`, and the serve page's form has a control for each. On review,
  the format alone can change: `t` in the terminal brief, or a "format"
  control on the page. Plans, checkpoints and traces carry the shape as
  `report`, and the `.json` sidecar as `report_spec`. A replay rewrites
  its report live, so it takes the report flags, each over its own part of
  the shape it recorded.

### Changed

- The terminal's live frame no longer shows the model's reasoning under the
  status row. Replaced as it streamed, it was hard to read and follow; the
  status line still says which phase is thinking and for how long, and the
  serve page still shows the reasoning whole.
- A report that opens with a table no longer has that table's first rows
  as its executive summary.
- The start screen's settings row shows the depth and only the settings
  set away from their defaults, with a count of the rest (`+7 more`); `/`
  still lists them all. All eight at auto, on and standard overran the
  terminal's width to say nothing had been chosen. The serve page's form
  does the same: the depth beside the question, the other settings and
  Search under a "settings" toggle laid out as a label column and a
  control column, and what is set away from its default named beside the
  toggle. Each setting in `/api/info` carries its `default`.
- Ctrl-C in the start screen's box and at `ask ▸` clears what is typed
  instead of quitting. On an empty box it says "press Ctrl-C again to
  quit", and a second press, with no other key between, quits as one did.
  One press threw the session away when it was meant to clear a line, as
  it does at a shell.

### Fixed

- The terminal's completion card names the question the report answers,
  with the clarifying answers under it. It replaced the live frame, the
  last thing on screen that showed the question, and the report printed
  under it opens with its own title, so a finished run never said what it
  had answered.
- Pasting into the terminal's boxes. A paste was read key by key, so a
  copied line break was Enter: text ending in one started the run before
  it could be read, and what followed reached the brief as keys (`x`
  deleted a sub-topic, `q` cancelled). The terminal now marks pastes
  (bracketed paste, on while drsh holds the terminal): a box takes one as
  one line, its breaks and tabs as spaces, and the brief and the live run
  ignore it.

## [0.26.0] - 2026-10-28

### Added

- `--topics N` and the `sub_topics` key ask the planner for exactly N
  sub-topics (1–8) in any mode; the serve page's form has a "Sub-topics"
  choice for it.
- `--no-follow-ups` and the `follow_ups` key skip the follow-up round. The
  terminal brief's `f` and a "follow-ups" switch in the serve page's plan
  review turn it on or off for one run; plans, checkpoints and traces carry
  it as `no_follow_ups`.

### Changed

- The run settings (depth, sub-topics, pages per topic, follow-ups) are
  described once (`ui.Settings`) and every surface draws them from it: the
  terminal start screen shows them under its box and changes them with
  `/mode`, `/topics`, `/sources` and `/follow-ups`; the brief's settings
  row, keys and hints come from it; and the serve page draws its form and
  plan-review controls from it (served with `/api/info`) instead of its own
  copies of the tiers, and asks the server (`/api/plan`) for the budget a
  review edit comes to.
- The planner chooses how many sub-topics a question needs, up to the
  mode's count (quick 3, standard 4, deep 6), instead of always that many,
  and a plan of fewer reads fewer pages. It first judges the question's
  scope: narrow (one or two sub-topics, held to two in code), multi-part
  (one per part) or a comparison (one per alternative). The brief and the
  serve page's review show the scope beside the sub-topics. The follow-up call is told an empty
  list is the right answer when the findings already cover the question.
- The brief's key hints wrap onto a second row on a narrow terminal rather
  than losing the last hint.

- The live frame's activity tail is hidden at the start of a run; `a`
  shows it and hides it again, and the key hints say which.
- The start screen's key hints no longer list `[tab] use the example`;
  Tab still takes it.
- The planning spinner says how long it may wait as `2m`, not `2m0s`, and
  no longer names the plan call's reasoning effort.
- The brief no longer shows the question as typed (`typed as:`) under the
  planner's corrected one.

### Fixed

- The terminal's boxes have a cursor: Left and Right move it (by a word
  with Ctrl or Option), Home and End or Ctrl-A and Ctrl-E go to the ends,
  and typing, Backspace, Delete, Ctrl-W, Ctrl-U and Ctrl-K edit at it. A
  typo early in a question used to mean deleting everything after it.

- The brief is drawn in place, under what the terminal shows, as the start
  screen is, and cancelling it clears it: the start screen comes back on
  the rows it had, with the `cancelled` notice on it, where the old brief
  stayed on the screen with the start screen drawn under it.

## [0.25.0] - 2026-10-27

### Added

- The `research ▸` and `ask ▸` boxes complete their commands: typing `/`
  opens a menu of `/resume` and `/model` under the box, the part typed
  bold, where Tab completes the highlighted one, the arrows move, and
  Enter on the start of one runs it. Their key hints no longer list
  `/resume`, which the menu shows.

### Changed

- The live frame's activity tail names each row's sub-agent as the tree
  does, in the colour its tree row now has, where it showed the
  sub-agent's ID (`1`, `f3`). A phase starting is bold and heads the rows
  under it, a search reads `search` and its query, and what the run
  reports of itself, the search engine's results, the model a phase uses,
  a filter's count, is gray.
- The `ask ▸` box is read a key at a time, as the `research ▸` box is,
  where the terminal used to read the line: a question longer than a row
  still wraps, under its first column, and Esc goes back as an empty line
  does. A terminal that will not go raw reads the line as before.
- The start screen and the `/resume` and `/model` lists are drawn in
  place, under what the terminal shows, as the `ask ▸` box is. The lists
  opened on the alternate screen and the start screen from the top of the
  screen, and in Warp, which shows output at the foot of the window, the
  input moved between the foot and the top. The lists are cleared when
  they close, so the report above them shows as it was.
- The live frame, the brief, the `ask ▸` box and the `/resume` and
  `/model` pickers end on a blank row under their key hints, as the start
  screen does.

### Fixed

- The `ask ▸` box drew its label twice, the second over its lower rule,
  in Warp after `/resume`: it moved back up to the label by a count of
  rows, which landed a row short there. It now asks the terminal where the
  cursor is and draws each row at its own position.

## [0.24.0] - 2026-10-26

### Added

- A run is a session. Its questions and answers are kept beside its
  `.json`, in `<name>.chat.jsonl`, and `/resume`, typed in the `research ▸`
  or `ask ▸` box, lists the runs in the reports directory, the last one run
  or asked about first, filtered as you type. Enter on a finished run
  prints its report and the conversation so far and takes the next
  question; on an interrupted one it continues the run, as `--resume`
  does. A question asked again writes over the earlier run's files, and
  its conversation goes with them.
- `/model`, in the same boxes, lists the model runs use and the ones picked
  before it, newest first; "other model…" opens `drsh model`'s picker. The
  pick is saved as `drsh model` saves it, and the next run and the open
  report's questions use it. `model.json` keeps the last ten picks under
  `recent`.

### Changed

- In a bare `drsh`, the questions about a report are the session: an
  empty line goes back to the `research ▸` box for the next run, where it
  used to end the questions and the screen came back on its own. After a
  `-p` run an empty line still ends them. Either way the question is typed
  in an `ask ▸` box drawn like the start screen's, the keys under it.
- A run that fails, or a command the screen does not know, is said on the
  start screen, whose first paint erased the error printed before it.

## [0.23.0] - 2026-10-25

### Added

- A bare `drsh` on a terminal opens a start screen instead of the help,
  as `serve`'s page does in the browser, and in the page's words: the
  title with the model and search in use, as the page's top bar names
  them, and the `research ▸` box with an example that Tab takes. It is
  drawn like the live frame, key hints included. Each question runs as `-p` would, brief and follow-up
  questions included, and the screen then asks for the next; Esc ends it.
  Piped, or with `--silent` or `--jsonl`, it still prints the help.

### Changed

- The page's start screen no longer lists the key hints and the setup
  (model, provider, search, page text) under the question box. The box's
  own button says Enter, and the top bar already names the model and the
  search, with the hosts on hover.

- The activity tail gave each page two rows, `read www.example.com` and
  then how it went, so a branch of five sources pushed ten rows through it.
  A page is now one row: a spinner while it is read, which starts as the
  fetch does instead of once it is over, and then a dot in the same row,
  green when read in full, yellow for snippet only, red when dropped (with
  colour off, `✓`, `!` or `✗`). The row names the page, site and path,
  where it named only the site, so two pages of one site read as the same
  page twice. In `--jsonl`, `read` now arrives as a fetch starts rather
  than after it ends.
- A page read in full or as a snippet is a link to it in the activity tail
  (an OSC 8 hyperlink, which most terminals open on ctrl-click), so a
  source can be checked while the run goes on. Only `http`/`https`
  addresses are linked, and a URL with anything a terminal would read as a
  control is not. A path's percent-encoded control characters are dropped
  from the row: decoded, a `%1b` reached the terminal as an escape.
- The key hints were gray from end to end, so the keys were lost among the
  words around them. Each key (`[enter]`, `[esc]`, `[b]`, …) is now in the
  terminal's own text colour and what it does stays gray.
- The search tool logged every page's outcome too (`ok en.wikipedia.org`,
  `snippet …`, `known …`), so each page also got a third row in the tail,
  and a page fetched past the branch's budget, never used, got one of its
  own. The search's own line, how many results and from where, is the only
  one it logs now; the pages are reported once, by the run.

### Fixed

- In the brief's add and rename prompts an arrow key, which arrives as a
  sequence starting with Esc, was taken for Esc and threw away the typed
  name. It now does nothing, and Ctrl-C abandons the prompt as Esc does,
  where it was ignored.

## [0.22.0] - 2026-10-25

### Changed

- The report's confidence had no definition: the analyzer was asked for
  "high/medium/low" and nothing else. In the 14 saved runs it put eight of
  nine good answers at "medium", a run on how π's digits are computed
  among them, and an opinion question it barely answered at "high". The
  analyzer prompt now defines the scale as how well the answer covers the
  question asked and how well the evidence supports it, decided in order:
  low when the central request goes unanswered, high when every material
  part is answered with suitable evidence, medium between. Gaps about what
  the question did not ask lower nothing, a source counts by whether it
  can establish its claim rather than by its kind, and an opinion question
  is rated by how well the evidence reports its positions. A gap the
  analyzer lists that leaves the central request unanswered now makes the
  rating low, and the JSON field itself states that rule. On the 14 runs'
  evidence, re-analyzed three times per prompt and graded blind,
  deepseek-v4.1-flash's rating now separates good answers from the rest
  (AUROC 0.95, from 0.85) and rates π high and the opinion question low;
  gemini-3.5-flash still rates some answers high whose claims overstate
  the evidence (AUROC 0.80, from 0.73).

### Fixed

- The PDF printed every Greek letter as `?`: a report on π opened its
  section "How ?'s decimal digits are produced" and lost each of its thirty
  π. Greek letters and mathematical signs Helvetica lacks are now drawn
  from the standard Symbol font, which every viewer has, so nothing is
  embedded; `→`, `≤`, `≠` and `≈` print as themselves instead of `->`,
  `<=`, `!=` and `~`, and a styled letter such as `𝜋` prints as `π`.
  Accented Greek, Cyrillic and CJK still become `?`, with the warning.

## [0.21.1] - 2026-10-25

### Fixed

- The report's quote check matched a quote anywhere in a page's text,
  inside its words too, so a quoted "size is 10" stood on a page's "size is
  100 MB" and "secure for production" on its "insecure for production". A
  quote, and each piece of an elided one, now has to begin and end where
  the page's words do; a bracketed edit may still change part of a word
  ("[t]he", "reduce[]").
- A quote resumed after an elision at a recapitalised word ("… [t]he") lost
  its marks unless the two passages sat a few bytes apart on the page.
- The executive summary kept an invented quote's marks that the report had
  lost, so the JSON export's `executive_summary` still showed it as the
  source's words, and the export printed the paragraph twice.
- A claim stating a position the answer was decided against ("one source
  claims the highest inclination is 72.4°") passed the check as an accurate
  report of the page and reached the summarizer among the only facts to
  state, while the analyzer's resolution against it was withheld. When a
  conflict names a claim an approved statement rests on and supported
  claims none does, those reach the summarizer apart, never to be stated as
  fact. Not measured on replays yet.
- When the report could not be written, the fallback kept the analyzer's
  confidence after a fact-check that left a share of the claims unchecked;
  it is now low, as for a written report.
- More of the quote check: a sentence opening with a lower-case quotation,
  or following "the answer is no.", is no longer read as part of the
  sentence before, whose link then attributed its quote; the prose of a
  quote containing code is normalised as prose is (a PDF's "ﬁle" is
  "file"); an elided quote of a PDF passage broken across lines is found
  as the whole one was; words that would open a Markdown block once their
  marks are gone ("1. Install …", "# of users") are escaped; quotes in an
  answer section the summarizer wrote anyway are no longer counted in the
  "n quoted passages" message, since the section is dropped; and the check
  reuses the fact-check's page texts instead of normalising every page
  again.

## [0.21.0] - 2026-10-24

### Changed

- A position the evidence resolves against stays out of the answer. Given
  one planted page stating a wrong answer outright (as DRNOISE, arXiv
  2607.17291, does), the fact-check was not fooled, but the analyzer wrote
  "a page states X" claims, rightly supported, and built answer statements
  on them: "One source claims the highest crewed inclination is 72.4°" was
  approved into an answer. `analyzer_instructions` now says to follow the
  records over a page that only states the answer, and to keep a rejected
  position in `conflicts`, out of the conclusions. On replays of five real
  runs with the planted page on a realistic domain (20 per side), an
  approved statement rested on the page in 15 before and 5 after, the true
  value was in the approved answer in 18 before and 20 after, and graded
  blind, 2 answers before and none after were damaged by the page (its
  value restated as the answer, the true one missing). On an obviously
  fake domain, 14 before and 1 after. Runs without the page stayed right.
- The summarizer's quotations of sources are checked against the pages. A
  double-quoted passage of six words or more, with a link in its sentence,
  that is in no fetched page nor in the question keeps its words and loses
  its quotation marks. Elisions (pieces on one page, in order), bracketed
  edits, a changed capital, either nested quotation mark, bold and links
  are accepted; a quote with code is compared with code as written;
  quotation marks in code and link titles are left alone. On 12 fresh runs
  the rules were not worked out on, it removed 6 of 184 such quotations, 5
  of them paraphrases or added words presented as a source's, and kept no
  linked one the pages do not hold. The check narrows what reaches the
  reader as a source's words and does not prove the rest: shorter or
  unlinked quotations are not checked, and one that matches a page only
  once Markdown is read as prose (code quoted without its backticks) keeps
  its marks.
- A report whose fact-check approved none of its statements says low
  confidence: the analyzer rates its confidence before the check. The case
  did not come up in the 68 A/B replays; it is a rule for it, not a
  measured change.
- `make eval-replay` with `EVAL_REPEAT` above 1 lists each claim or
  statement whose outcome changed between repeats, and the checker cases
  gain three DRNOISE cases (`drnoise-*`).

## [0.20.0] - 2026-10-22

### Changed

- The analysis runs once. The follow-up searches came from a whole first
  analysis, which a second one replaced once their evidence was in: two
  full analyses back to back in nine runs of ten, 63 to 128 seconds of the
  first kept only for its three queries. A short call now names the
  searches (13 seconds and a tenth of the reasoning on the same findings),
  and the one analysis reads everything found. Its prompt is
  `follow_up_instructions` in `agent.yaml`. A replay serves the recorded
  run's follow-up searches without asking the model.

- The fact-check runs as parallel calls. It was the longest call of a run
  (213 of 514 seconds in one, nearly all of it reasoning before the first
  verdict), and its time grows with the claims it judges: the claims are
  now split into up to four shares of six or more, each checked against
  every finding in its own call, and the recommendations and conclusions
  are judged against their premises, up to four to a call. A call that
  fails leaves only its share unverified, and the run's confidence low. A
  run spends up to 13 model requests instead of 7 before retries (`drsh
  doctor` prints the new budgets).
- The repair pass's recheck judges only whether each revision follows from
  its claims. It was given the claims and their pages again and re-verified
  them, a minute of reasoning for verdicts it then ignored.
- The fact-check's reasoning in the page is shown per call, and its
  `thinking` events under `--jsonl` name their call in `part`.

### Fixed

- The fact-check's progress line said "0 claims checked" until it ended; it
  now counts the statements judged.

## [0.19.0] - 2026-10-22

### Added

- `drsh update` and `update --check` print "What's new:": the changelog
  entries of every release between the installed one and the latest, so an
  update no longer ends on just a version number.

### Changed

- The web UI's question box no longer always suggests "heat pump or gas
  furnace for a house in a cold climate?". It shows a hot question from
  Stack Exchange's space, history or physics site, or one of ten built-in
  questions until that arrives or when offline. Tab in the empty box takes
  it as the question.

### Fixed

- The install scripts ended on "next: drsh init, then put your API key in
  .env", the setup `drsh setup` replaced in 0.16.0. They now say
  `next: drsh setup`.

## [0.18.2] - 2026-10-21

### Fixed

- A run warned that its PDF had replaced characters with "?", over one
  emoji in a source's title ("Top 20 Raspberry Pi Projects of 2025🤯!").
  The standard PDF fonts draw no emoji. Emoji are now left out of the PDF's
  text, so the warning is kept for text it cannot show: a script the fonts
  cannot draw (Cyrillic, Greek, CJK, Arabic, Hebrew) or a symbol that means
  something ("C♯", "★"). The Markdown's syntax and link targets are not
  touched.

## [0.18.1] - 2026-10-21

### Fixed

- The question's correction did nothing for "best selling modules for dev
  boards (arduino, raspberry pi, esp32, etc": the planner's title-cased fix
  was refused whole, since "Best-selling" joins two words and "etc.)" changed
  a three-letter word. Case, hyphens and the punctuation around words are no
  longer counted as changes, so capitalization, brackets and punctuation are
  fixed along with spelling; adding, dropping, reordering or replacing a
  word, or changing a number or a symbol in a word ("C++", "<5%", "−1000"),
  is still refused. The planner is asked to
  write the question as a title, and a refused fix is now named in the
  progress log instead of passing in silence. The browser's plan review
  lines the two up by the words they share, so a hyphenated pair is shown
  replaced rather than not at all.
- A report's file name gave each separator its own dash
  (`dev-boards--arduino--raspberry-pi`); a run of them is now one.

## [0.18.0] - 2026-10-21

### Added

- The planner fixes misspelled words in the question, which titled the
  report, its `.md`/`.pdf`/`.json` files and the history entry as typed:
  "Best cloud storage provider for personal files overalll" kept its extra
  "l" everywhere. The fix comes back in the planning call itself, so it costs
  no extra request, and is taken only word for word: the same words in the
  same order, each a few letters off, with words of three letters or fewer
  and any word with a digit unchanged. A correction that dropped "not" or
  turned "Go 1.26" into "Go 1.25" or "-1000" into "1000" would have
  researched another question, so it is ignored. The brief shows the
  question as typed under the fixed one, the browser's plan review strikes
  through each word replaced, and the plan JSON carries it as `asked`, which
  `--plan` keeps. A question typed over several lines
  is joined into one, and a trace records the question as planned, so its
  replay and resume search the same fallback queries. A custom
  `planner_instructions` that does not ask for `question` keeps the question
  as typed.

## [0.17.0] - 2026-10-21

### Added

- `reasoning_effort` sets how hard each phase's model reasons: `plan`,
  `search`, `analyze`, `fact_check`, `summarize` and `chat`, each `default`
  (send nothing), `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or
  `max`, in `config.yaml` or as `DEEP_RESEARCH_REASONING_EFFORT_<PHASE>`.
  Thinking was about 80% of every long model call in the runs measured, and
  nothing could change it. The planner now asks for `low` and follow-up
  questions for `medium`; the analysis, fact-check and report keep the
  provider's default. Each pipeline call's progress line says the effort it
  sent. A level the endpoint refuses (Gemini refuses `none`) is asked again
  without it and dropped for the rest of the run, and Claude gets `low` for
  `none` and `minimal`, since it cannot turn thinking off. Claude Code is
  run without `CLAUDE_CODE_EFFORT_LEVEL`, which would override `--effort`.

### Fixed

- A fact-check that answered with no verdict at all was read as every claim
  insufficient: a replay reported "0 of 20 claims supported" and no
  established answer, with no error, after the checker had reasoned through
  every claim. A check given claims that judges none of them is now asked
  once more, and empty twice it is reported as unavailable (the report is
  unverified, at low confidence). What it answered is logged, since nothing
  else keeps it.

## [0.16.0] - 2026-10-19

### Added

- `drsh setup`: one command that walks through the model, web search and
  page extraction, explaining each choice. Setting up used to take `init`,
  `login`, and hand-editing `config.yaml` or `.env` for search and
  Firecrawl, and users found that confusing. Each step starts on what runs use
  now, the model step has a row to keep it, and nothing is saved until a
  review that names any environment variable that would override a choice
  and where it was set. Search and scraper are checked with one query and
  one page read before saving. `drsh setup model`, `setup search` and
  `setup scraper` rerun one part. `setup search` asks about page extraction
  too when the new engine needs it, and `setup search --engine` and
  `setup scraper --scraper` script them. Search settings go to `config.yaml`
  with the rest of the file left as it was; `.env` is never written.
- Exa, Tavily and hosted Firecrawl keys can be stored in `auth.json`
  (`service:exa` and so on), each bound to its service's address. A stored
  key wins over `EXA_API_KEY`, `TAVILY_API_KEY` or `FIRECRAWL_API_KEY`, as a
  stored model key does over `OPENAI_API_KEY`, and `drsh logout exa`
  removes one.

### Changed

- The README's quick start, the missing-key error and `doctor`'s hints
  point to `drsh setup` instead of `drsh login`, `init --docker` and
  environment variables. `init`, `login` and `model` work as before.
  Environment variables still override everything, and the docs now present
  them as the way to configure CI and one-off runs.
- The model picker's search box (`login`, `model`, `setup`) was barely
  visible: its prompt, cursor and placeholder were fixed grays, and on any
  terminal background one of them nearly vanished. They now use the
  picker's cyan accent and the terminal's own dimmed text.

- The page's top bar named the search engine alone (`searxng`), leaving out
  Firecrawl, which reads every page a claim is checked against. It now reads
  `searxng + firecrawl`, or `· snippets only` when nothing reads the pages;
  the hosts stay in the tooltip and on the start screen.
- Audit cards now open their supporting claims as full statements with
  verdicts and links to inspect the evidence, replacing internal IDs, claim
  chips and the label glossary. Blocking reasons link to the relevant claims,
  and revisions link to earlier statements. Verdicts use readable names;
  the inspector explains source availability and distinguishes quote matches
  in search snippets from matches in fetched page text. It also provides a
  return link to the selected card or list row.
- A run that read no page in full, as every run did while Firecrawl was
  down, looked like any other: its stats said `0/22` in passing. The report
  now says so above both views, and a live run puts up a notice after five
  snippets in a row with a scraper set up, while it can still be cancelled.
- The page showed a model's reasoning twice: the latest of it under the
  status row ("Analyzing — thinking · 0:12"), and all of it in the thinking
  block below. The status row now keeps its one line, and the reasoning is
  in the thinking block only. The terminal, which has no such block, still
  shows it under the status.
- Follow-up answers called snippet-only sources "degraded", a word the page
  never shows: the model is now told the page's own marks.

## [0.15.1] - 2026-10-18

### Changed

- A run limited to a list of sites stopped on "None of the listed domains
  can be researched: wikipedia.org search-failed" when SearXNG was not
  running. No site was checked at all: the search was down. When the search
  fails on every site, the run now says no search answered and what to check
  (`SEARXNG_URL`, that SearXNG is running, `drsh doctor`), as a run without a
  list does.
- docs/services.md gives every long-running service in Firecrawl's stack
  `restart: unless-stopped`, as SearXNG has. Firecrawl's compose file sets
  none, so after a reboot or a Docker restart SearXNG came back and Firecrawl
  did not, and runs read search snippets only until someone noticed. The
  Podman RabbitMQ fix now edits the override's `rabbitmq` entry instead of
  appending a second one.
- The 0.15.0 entry's PDF source-list item no longer sits after a stray blank
  line, which split that list in two.

## [0.15.0] - 2026-10-17

### Changed

- The command is `drsh`, not `deep-research`, which was long to type for
  every run. The project, its config directory, its `DEEP_RESEARCH_*`
  settings, stored keys, history and release archives keep their names, so
  nothing set up before is lost. An install from before this release cannot
  update itself to it (its `update` stops with "archive must contain only
  the deep-research binary"): run the installer again, which installs `drsh`
  and removes the old `deep-research` binary beside it.
- `serve` opens its page in the default browser once it is listening:
  `$BROWSER` if set, `wslview` or Windows' browser under WSL, nothing on a
  Linux session with no display. `--no-open` turns it off.
- The page's plan review shows each sub-topic's search query and lets you
  edit it, including on sub-topics you add. The description under the name
  was what the review showed before, and research never reads it: the query
  is what a sub-agent searches. A changed query drops the planner's terms
  for the old one, as a rename already did.
- The report's Citations and Other Sources Retrieved lists no longer end
  nearly every source in "— ok". A page read in full is left unmarked, and
  the rest say `snippet only` or `never fetched`, the page audit's words,
  where they said `degraded` or `unverified`. The `.json` keeps the status
  values as they were.

### Added

- The page's live frame has a thinking row, collapsed like Activity, that
  holds the model's whole reasoning, a section per model call. The status row
  showed only its last 150 words, rewritten every five seconds, which was
  too short a window to follow an analysis by. `--jsonl` carries the
  reasoning as `thinking` events.

## [0.14.2] - 2026-10-17

### Changed

- A streamed phase (plan, analysis, fact-check, report) is no longer cut off
  while the model is still sending it. `model_call_timeout` counts the time
  with nothing arriving, and every piece of reasoning or answer restarts it.
  As a fixed deadline it killed working calls: a real run's fact-check was
  stopped at 120 seconds, five seconds after its last reasoning, and its
  retry took as long again, a quarter of the run spent twice. One attempt
  still stops at five times the timeout (10 minutes at the default), and that
  is not retried, so a model repeating itself on a server with no output
  limit cannot hold a phase for good. Unstreamed calls keep the fixed
  deadline.
- Streamed phases spend about 98% less CPU and 99% less memory on their
  progress line: it rebuilt the whole answer and the whole reasoning on every
  token, about 185 ms and 425 MB per phase on a 16 KB analysis.
- The Agent Skill asks before running without a scraper: set up Firecrawl,
  set an Exa or Tavily key, or accept snippets only. It used to mention the
  warning and go on, and the run came back with every source degraded and
  low confidence, which the user only learned from the report.
- docs/services.md binds a self-hosted Firecrawl to localhost and gives its
  stack its own Compose project name. Firecrawl publishes its unauthenticated
  API on every interface, and a second checkout named `firecrawl` adopted an
  earlier one's containers, whose Postgres then refused the new password.

## [0.14.1] - 2026-10-16

### Changed

- `init --docker`'s SearXNG turns on Bing, Google, Yahoo and Qwant beside
  the default Brave, DuckDuckGo and Google CSE. Engines rate-limit by IP
  address, so a local SearXNG is throttled like any client. In a real run
  the default three were all suspended within a dozen searches and the rest
  of the run found nothing; with more engines, Yahoo and Bing still answer
  after the default three refuse. An existing `settings.yml` is not
  overwritten (docs/usage.md shows the block to add).
- An incomplete run's error names the command that resumes it, `deep-research
  --resume <checkpoint>`, which repeats only the searches that failed. The
  checkpoint was already kept, but nothing said so.
- The docs and the Agent Skill no longer say a local SearXNG cannot be
  refused partway through a run. The skill offers a resume, after a few
  minutes, for a run cut short by rate limits.

### Fixed

- A refused search (rate-limited, challenged or blocked) ends its
  sub-agent's queries, and the follow-up round is skipped while search is
  refusing. A single SearXNG never rests, so after its engines suspended it
  each sub-agent still sent its fallback query, then the follow-up round
  sent its own, seven more queries into the same limit.
- A follow-up search no longer has a fallback query. The fallback was the
  question with the follow-up's name glued on, clipped mid-phrase (`… (language,
  toolchain, Language changes`), which asked nothing the follow-up had not.

## [0.14.0] - 2026-10-16

### Changed

- **Settings are read only from the config directory**,
  `~/.config/deep-research/` (`$DEEP_RESEARCH_CONFIG_DIR` when set),
  whatever folder a run starts in. The working directory's
  `config/config.yaml` and the nearest `.env` above it are no longer read.
  A run inside a project took that project's `config/config.yaml` as its
  own settings and its `.env`'s `OPENAI_API_KEY` over the key deep-research
  was set up with, and the same command behaved differently in every
  folder. `init` writes the `.env` template into the config directory too.
  A working-directory file that holds deep-research settings is named in a
  warning on every run and by `doctor`, so a setup that relied on one says
  what to move instead of silently changing.
- `init --docker` sets SearXNG up in the config directory and adds
  `SEARXNG_URL=http://localhost:8888` to its `.env` (unless one is set).
  It then prints the one command left, `docker compose -f
  <config dir>/docker-compose.yml up -d`. It used to write into whatever
  folder it ran in and leave the `.env` line to the reader. It is now the
  first fix every search failure names, and `doctor` warns on public
  instances even when they answer, recommending it.

- `doctor` says what to do next. A failed or weak check is followed by an
  `→` line with the command to run or the setting to change. When public
  SearXNG instances refuse, it names both fixes, `deep-research init
  --docker` with `SEARXNG_URL`, or `DEEP_RESEARCH_SEARCH_ENGINE=exa`/`tavily`
  with its key. Before, it printed the failure and stopped there. A doctor
  with no failures ends on `ready to run`.
- `doctor` warns (`!`) instead of passing when there is no scraper, since
  every claim is then checked against a snippet, and when the search
  answers a common query with no results, since the run would then find
  nothing.
- `doctor`'s budget line says "at most 7, in every --mode" with web search.
  It used to read "quick 7, standard 7, deep 7", which looked like a bug.
  Its `config` line says where `init` would write a config when there is
  none.
- A run's advice when public SearXNG refuses it now names the exact
  settings, and links `docs/services.md` instead of giving a repo path that
  binary installs do not have.

### Fixed

- A public SearXNG instance whose own engines failed (Google suspended,
  say) served its HTML page with an empty result list. That was read as a
  search that found nothing, so the instance passed `doctor` with
  "0 results" and answered a run with nothing. The page's engine-error
  table is now read like the JSON API's `unresponsive_engines`: the search
  fails, names the engines, and the next instance is tried.
- The Agent Skill asks for the question when it is invoked without one. It
  requires 0.13.0 or newer and upgrades an older binary with
  `deep-research update`. It reads doctor's `✓`/`!`/`✗` marks and `→`
  lines, stopping on a failure and passing on a warning's cost.

## [0.13.0] - 2026-10-15

### Added

- An Agent Skill, `skills/deep-research`, that teaches a coding agent to run
  deep-research: check it with `doctor`, run with `--jsonl` into a fresh
  reports directory, wait for the `done` line, answer from the report
  without adding to it, and use `ask` and `--resume`. The repo is also a
  Claude Code plugin marketplace
  (`/plugin install deep-research --marketplace juanhuttemann/deep-research`),
  and `npx skills add juanhuttemann/deep-research` installs it for Codex,
  Cursor, Gemini CLI and other agents. A test fails when the skill names a
  flag the CLI does not define.

### Changed

- The `serve` page now looks like the terminal UI instead of a generic web
  app. It is monospace throughout and uses the same ANSI palette, light or
  dark with the system. Titles are bold cyan capitals and rules are thin.
  It has the same phase strip (`✓ Plan ─ ▸ Research ─ · Analyze`) and
  braille spinner, and each sub-agent gets a ten-cell `█░` meter with its
  own source count. The follow-up round is marked as it is in the
  terminal. The prompt is a magenta `research ▸` with key hints in brackets.
  Verdicts are coloured words with their glyphs, and claim references read
  `[c1]` as they do in the report. Gone: the pill badges, rounded cards,
  shadows, stat tiles, blur and decorative icons.
- The dark theme is a charcoal rather than near-black, and boxes sit a step
  lighter than the page, so their contents no longer blend into it.

### Added

- A sun/moon toggle in the `serve` page's top bar switches between light and
  dark. The choice is kept in the browser; without one, the system setting
  decides.
- The start screen lists the whole setup (model, provider, search, page
  text). The top bar keeps only the model and search names, which no longer
  get cut off.
- The "Only these sites" box wraps and grows with the list, up to five lines,
  instead of a one-line field that showed two domains and cut off the rest.
- A report on the `serve` page offers its `.md`, `.pdf` and `.json` downloads
  in its header, including a report opened from Recent runs or a permalink.
  Those had no downloads at all, and on a run that just ended they sat below
  the whole live frame.

### Fixed

- The `serve` page's token count stopped at the analysis's total: it read
  totals only from citation events, and missed the final one the report
  event carries (a run's frame said 21k where its report said 89k).
- The run frame's title says what the run is doing (planning, researching,
  complete) instead of repeating "Deep Research" under the top bar's.

## [0.12.0] - 2026-10-14

### Added

- `--domains go.dev,pkg.go.dev` confines a run's search to your own list of
  sites instead of the open web. Exa and Tavily filter by it natively,
  SearXNG gets `site:` operators, and any result from another site is
  dropped either way, since an engine may ignore the operator.
- Before planning, so before any model request, each listed site is proved
  usable: a search scoped to it must find pages there, and the first must
  be readable through the scraper. A site that fails is named with the
  reason (unindexed, unreadable, search failed) and dropped. A list where
  none pass stops the run. The plan, the checkpoint, the trace and the
  run's record keep the list, so `--plan` and `--resume` check it again.
- `doctor --domains` runs the same check on its own.
- The web page asks where to search, the web or "Only these sites", and
  shows a box for the list only when it is used. It shows each site's check
  as the run opens, and the list in the plan review. "Sources per topic" is
  now "Pages per topic": beside a list of sites, "sources" read as the same
  setting.

### Fixed

- A SearXNG instance that answers with no results while its own engines
  failed (suspended for too many requests, a CAPTCHA) is a failed search
  that names those engines, not an empty one. `doctor` said "answered (0
  results)" while every engine of a local instance was suspended, and a
  run took each search as one that found nothing; a public pool now moves
  on to the next instance instead.

## [0.11.0] - 2026-10-13

### Changed

- `init` no longer writes `agent.yaml`. The prompts are built into the
  binary, and a copy in the config directory froze them at install time:
  later releases' prompt changes never reached it, and once the schema moved
  every run warned while `init` said "already configured". Create
  `agent.yaml` only to override a prompt, with just the blocks you change.
- The outdated-prompts warning names the `agent.yaml` it read by its full
  path and says to move it aside to use the built-in prompts; it said only
  "agent.yaml", and three directories can hold the one read.
- The PDF export is typeset instead of dumped as plain text: headings in
  bold at their own sizes, lists with their bullets and numbers and a
  hanging indent, tables as columns under a repeated header row, code on a
  grey band, and page numbers. Lines are wrapped by the measured width of
  the font; wrapping at 78 characters filled two thirds of the page, list
  items stood three blank lines apart and tables were flattened into
  "cell — cell — cell".
- PDF links are clickable, and each link's URL is printed once, at its
  last link, which is the citation list for every source the report cites;
  printing it at every link buried the paragraphs and table cells in URLs.
- The fact-check marks print in the PDF (✗ as ×, ⚠ as !) instead of as
  `?`, and no longer set off the lost-characters warning on every run that
  left a claim unconfirmed. Arrows and comparison signs, which reports use
  often and WinAnsi has no glyph for, are spelled `->`, `<=`, `>=`, `!=`
  and `~` instead of `?`.

## [0.10.0] - 2026-10-13

### Changed

- A SearXNG instance that fails a query rests before it is asked again (ten
  minutes after a challenge or block, two after a limit or timeout), so once
  the public instances start refusing, a search fails at once instead of
  spending 30 seconds or more walking all ten again. A single configured
  instance never rests.
- A search every instance failed is reported as counts by kind
  (`9 challenged, 1 timed out`) instead of every instance's error, challenge
  scripts included, in one line.
- When the public instances refuse the run, it says once — and again in the
  run's error if no search answered — to run SearXNG locally or use Exa or
  Tavily.
- Once every instance is resting, a sub-agent stops sending queries and the
  follow-up round is skipped, instead of listing failures that asked nothing.
- A run where more searches gave nothing than gave something — refused, or
  answered with only off-topic results — is delivered marked incomplete
  (exit status non-zero, `done` status `incomplete`), its report opening with
  how many searches gave nothing and how many sources it rests on, at `low`
  confidence. With fewer than three sources it stops before the analysis,
  saying why, rather than spending five model calls on them. One that
  survived on a single off-topic snippet used to read like any finished
  report.
- A SearXNG instance whose answer was all off-topic rests like one that
  refused; one was seen answering every query with results for its first
  word alone. Each search's line names the instance that answered.
- Off-topic results are one line per search (`9 of 10 results off-topic:
  ruby-lang.org, …`) instead of two lines per result.
- A sub-agent's fallback query is the planner's terms for it, not the
  question clipped with the sub-topic name cut off after it.

## [0.9.0] - 2026-10-13

### Added

- Exa and Tavily as search engines (`search_engine: exa|tavily`, with
  `EXA_API_KEY` / `TAVILY_API_KEY`). Each search returns the result pages'
  text as well, so a query is one request and needs no scraper; a result that
  brought its text is never scraped. Either can also be the scraper behind
  SearXNG (`scraper: exa|tavily`). Nothing changes unless one is chosen: a key
  in the environment alone sends no query anywhere.
- A rejected key or exhausted credit on a hosted engine is reported as
  `unauthorized` or `quota`, and `doctor` checks the configured engine and
  scraper.
- `serve` shows the model and provider, and the search engine and page
  source, in the page's top bar.

## [0.8.0] - 2026-10-13

### Added

- `deep-research login` and `deep-research model` open one searchable list of
  every model of every provider, under a heading per provider that says
  whether its key is stored, from the environment or still needed. Picking a model whose provider has
  no key asks for it behind a mask of asterisks; one free request checks the
  pair before the key is stored in `auth.json` (0600, replaced atomically) and
  the choice in `model.json`. A model the catalog lacks can be typed in.
  `deep-research logout` removes a key. The list is Catwalk's catalog
  (built in, refreshed when online), plus the Claude subscription and a custom
  OpenAI-compatible endpoint. `login --provider --model --key-stdin` scripts
  it. A stored key can be `!command`, to keep it in a password manager.

### Changed

- A key stored by `login` wins over `OPENAI_API_KEY` / `ANTHROPIC_API_KEY`,
  which are now the fallback. Provider and model settings in the environment
  still override the stored choice. Every key goes only to its own endpoint:
  a stored key to the one it was entered for, an environment key to the one
  the environment names, so `OPENAI_API_KEY` for OpenRouter never reaches
  another provider picked in `login`.
- `doctor` says where the key came from, and a rejected stored key points at
  `deep-research login --new-key`.

## [0.7.0] - 2026-10-12

### Added

- `provider: claude` runs on Claude. With Claude Code signed in to a Claude
  subscription, each model call runs `claude -p`, with no tools and none of
  your CLAUDE.md, hooks or MCP servers. Otherwise it uses
  `ANTHROPIC_API_KEY` through the Messages API, which a run also falls back
  to when the subscription reaches its usage limit. `ask` and the page's
  follow-up questions need the key. The model is `claude_model`, by default
  `claude-opus-5-5`. `doctor` says which way a run would go. A `provider`
  other than `openai` or `claude` is an error.

### Changed

- A model that declines to answer fails the phase as "declined", instead of
  passing on an empty answer.
- A run watched in the terminal no longer exits non-zero when questions about
  its report cannot start; it says why and ends.

## [0.6.0] - 2026-10-04

### Added

- `ask <run>.json` answers follow-up questions about a finished run from what
  it saved: the report, the claims with their fact-check status, and the
  stored page texts, which the model reads through tools. Nothing is
  searched again. A run watched in the terminal takes questions once its
  report is printed. The answers are not fact-checked.
- `serve` asks the same follow-up questions below a finished run's report,
  and copies the report's Markdown with Copy report.
- `update` installs the latest release over the running binary, verified
  against the release's checksums and by running its `--version` before the
  swap. `update --check` only reports whether a newer release exists.

## [0.5.0] - 2026-10-03

### Added

- `serve` opens a finished run on a Reading view: the report's text without
  its inline citations and claim IDs. The fact-check audit moves to an Audit
  view beside it. A report that is empty, or only citations, shows the audit
  alone.

### Fixed

- The scraper refused `127.0.0.1` but let `127.1`, `10.1`, `192.168.1` and
  octal `0177.0.0.1` through, and Firecrawl's URL parser reads each as a
  private address. A host whose last label is a number is now refused.
- On a pipe the run printed only the completion card, not the one log line
  per event the docs describe: the renderer's log mode was never wired.
- An analysis that decoded as JSON with no `answer` key used the raw JSON as
  the answer, which could reach the summary and the report.
- Parallel sub-agents' findings were collected in completion order, so the
  same evidence reached the analysis prompt in a different order each run.
  They are now in plan order.
- A source with no URL was always marked cited, which kept a report that
  cites nothing from listing its sources under one heading.
- The escape-key timing on a terminal assumed 64-bit `select` bitmasks,
  which are 32-bit on macOS and 32-bit unix.
- `tools.ExcerptFor` panicked on a negative limit.
- Building the fact-check prompt for a wide run (fifty 40 KB pages,
  thirty-six claims) took about 13 seconds of CPU before the model call
  started, with the phase line up and Esc unable to interrupt it: every claim
  re-folded every block of every page, and each passage re-scanned the page
  for its section heading. It now takes about half a second.
- Checking that a fact-check quote is in its page normalised the whole page
  again for every quote, about 80 ms each on a scraped page. Each page is now
  normalised once per pass.
- With `auto` search, concurrent queries ran the searx.space discovery one
  after another under a lock no deadline reached, one attempt each when it
  failed. They now share one attempt, and a query waiting on it keeps its own
  deadline.
- A run's scraper was given the model-call timeout, so a Firecrawl that
  never answered held each scrape two minutes, or longer with a raised
  `model_call_timeout`. Firecrawl is now given 60 seconds per page and the
  request gives up at 70.
- `planner_instructions` in `agent.yaml` could not change what the planner
  was told: the built-in planner text was sent again as the user message on
  every call.
- A run killed from outside (`kill`, `timeout`, a closed terminal window)
  left the terminal raw, with no echo and no cursor. The terminal is now
  restored before the signal ends the process. The key reader also ends with
  the run instead of waiting on stdin.

## [0.4.0] - 2026-10-01

### Added

- `deep-research serve` runs a page on localhost that launches a run,
  streams its live frame (phase, sub-agent rows, the status line, source
  and token counters) and then shows what the fact-check decided: the
  answer, the statements it blocked and the claim that failed, each claim
  with its verdict and quotes, and the page text the check located each
  quote in, with every source marked fetched, snippet only or never
  fetched. Research opens the plan for review first, as the CLI's brief
  does: rename, add and remove sub-topics, or change the depth. The start
  screen lists past runs from the reports directory.
  The stream is the `--jsonl` one over SSE; a dropped connection resumes
  where it left off, a reload replays the run, and closing the tab does
  not cancel the run.
- `--plan-only` makes the plan, prints it as JSON and stops before any
  search; `--plan FILE` runs such a plan, edited or not, without planning
  again; `-o FILE` writes the plan there. Renaming, adding and deleting
  sub-topics was only possible in the interactive brief. Every `--jsonl` run now emits the plan it executes as
  a `plan` event before the first search.
- An interrupted run can be resumed. From its confirmed plan on, every
  run saves a checkpoint after each step, `<reports>/<name>.<id>.partial.json`,
  removed only when it completes in full. `--resume` runs the saved plan
  again, serves the searches that finished from the checkpoint and
  searches live only what did not finish or failed; the model phases run
  again. `serve` lists interrupted runs with Resume and Discard, and a tab
  left open across a server restart offers to resume the run it showed.
  A killed run used to lose every search it had made.
- The `.json` artifact carries `pages`, the stored text of every fetched
  page, and `passages`, each fact-check quote resolved to its page and
  whether the check found it there. A quote could be read before, but
  not checked against the text it claims to come from.

### Changed

- A reasoning model's thinking is shown while it runs: the latest of it,
  wrapped in up to five rows under the status line. The status read
  "waiting for the first token" for the whole of it, often minutes,
  because the reasoning streams separately from the answer and was
  dropped. Logs and plain output keep the status line alone.
- The analysis status names the part being written ("drawing
  conclusions · 12 claims") instead of counting "sections".
- "waiting for the first token" is now "waiting for the model to start",
  and "no new text" is "no new output".
- A sub-agent row counts "12 sources" (or "1 source"), not "12 src".
- The follow-up round's rows sit under a "follow-up searches for the
  analysis's open questions" divider, and the footer splits the total
  ("29 sources (20 planned + 9 follow-up)"). A deep run over four
  sub-topics showed 29 sources with nothing saying why.
- The analysis and the fact-check are no longer requested in JSON mode
  (`response_format: json_object`). In that mode the provider held a
  reasoning model's thinking back and sent it in one piece after a minute
  of silence, so the wait showed nothing; without it the thinking streams
  from the first second. Output that comes back as broken JSON (a
  trailing comma, an unescaped quote) is repaired with
  `github.com/kaptinlin/jsonrepair` before it is given up on.

### Fixed

- A trace recorded the planner's first answer, which the brief then edited
  in place, so it could hold a half-edited plan, and a replay sent it back
  through the planner, which cut it to the tier's sub-topic count. A trace
  now records the plan the run used, with its tier and budget rather than
  the flags' (which a `--plan` run or a tier changed in the brief made
  wrong), and a replay runs it whole.

- A claim's sources are recorded as the URL the page was fetched as. The
  model's spelling was kept, so `https://x/a/` beside `#1` for the page
  fetched as `https://x/a` listed one page twice and matched none of the
  citations.
- A search server that is not running failed the run with the raw
  transport error, a URL-escaped query and `dial tcp [::1]:8888: connect:
  connection refused`. It now says `no search answered: cannot reach
  SearXNG at http://localhost:8888 (connection refused)` and to check
  `SEARXNG_URL` and that SearXNG is running, with the new search status
  `unreachable`. Each failed search no longer reads "search failed: search
  failed:".
- A run cancelled while its plan call was still out ended as `failed`
  with "plan: context canceled"; it ends as `cancelled`, like a cancel at
  any later point.

- Cancelling a run while a model call is still connecting ends it
  `cancelled`, not `failed` with "cannot reach the model provider".
- Credentials in `OPENAI_BASE_URL` no longer appear in provider or `doctor`
  errors, which reach stderr, `--jsonl` and the run history.
- One failed or cancelled lookup of public SearXNG instances no longer fails
  every later search in the run; the next query looks again. Each search is
  bounded to one minute across the lookup and every instance it tries.
- The repair pass keeps one revision per blocked statement. A second one was
  also approved, and the answer stated two replacements for one statement.
- An `agent.yaml` from an older release warns on stderr. Its prompts were
  used silently; an old fact-check prompt returned no verdicts, and every
  answer said the evidence did not establish its conclusions.
- A report with text the PDF font cannot show (Cyrillic, Greek, CJK, ...)
  warns that the `.pdf` shows it as `?`; the `.md` and `.json` keep it.
- `http://host:80/x` and `http://host/x` are one source, not two.
- A finished desktop notification no longer leaves a zombie process.
- `.env` and the generated `searxng/settings.yml`, which holds a secret key,
  are created readable by their owner only.
- A trailing slash on `FIRECRAWL_URL` no longer doubles the slash in the
  scrape path.
- `make verify` reports unformatted files instead of rewriting them, so it
  fails where CI fails; `make fmt` rewrites.
- `doctor`'s request budgets for LLM search are documented as it prints
  them (quick 19, standard 21, deep 25).
- An answer cut off at the model's output limit fails the phase instead of
  being parsed as if complete. A cut-off report is still kept.
- A page already cited with its full text is not fetched again by later
  searches, and its slot goes to a page the run has not read. A run
  fetched 35 pages to cite 20. The later query is still recorded on the
  page, and a page judged off-topic for one sub-topic, or cited from its
  snippet alone, is still fetched by another.
- Follow-up searches are named by the analysis ("LLM inference
  benchmarks"), not after their query, which was cut off at the name
  column beside the same query in full. A query given without a name, as
  older analyses and custom instructions do, is still its own name.
- Sub-topic names that all open with the question's subject ("Northwind
  Volt Pro N70 vs Brightwave Radiant AI Pro X900 …") lose it. The live rows were cut
  off before the part that differs and all read the same, and the search
  anchored on each name sent the subject twice and lost the facet to the
  query length limit.
- A rejected API key is reported as one line with the provider's reason
  ("API key expired"), not followed by the request URL and raw JSON body.
- The planning spinner is clipped to the terminal width. A status wider
  than the terminal wrapped, and every repaint left a stale copy behind.

## [0.3.0] - 2026-09-28

### Added

- `--jsonl` runs end on one `done` event, written after the report files:
  `status` (`complete`, `incomplete`, `failed`, `cancelled`), the error in
  `detail`, and the files written in `artifacts`. A calling program no
  longer has to guess report filenames or read fatal errors off stderr.
  See "Driving it from another program" in `docs/usage.md`.
- `make e2e` runs the built binary against the real provider and search. It
  is not part of `make verify`.
- `make eval-replay` measures the fact-check on its own: the live checker
  and the governance code run on frozen analyses whose right outcome is
  known (and/or, consider vs choose, attribution, jurisdiction, units, an
  added condition, a study's scope, negation) and it reports false
  approvals, false blocks, false accepts and false rejects. `EVAL_REPEAT`
  repeats each case to measure variance. Replaying a recorded run
  re-runs the analysis too, so it compares analyses as much as checkers.
- `search` events carry the `terms` their results were judged against, so
  the `.json` timeline and `--jsonl` show why a result was called off-topic.
- `--trace` writes `<report>.trace.json` with the plan, every search result
  (full page text) and each model phase's prompt and output, and
  `--replay TRACE` runs analyze, fact-check and summarize again on that
  recorded evidence without searching. A live run plans and searches anew
  each time, so a prompt or model change could not be told apart from a
  change in what the web returned. See "Replaying a run" in
  `docs/usage.md`.
- A repair pass for blocked recommendations. A recommendation blocked for
  an over-broad condition took an option the evidence supported out of the
  answer: a heating question's dual-fuel option said "or" where its claim
  said "and", a programming question's Python option added a condition no
  claim stated. When a recommendation is blocked and some claims passed,
  the analyzer revises it from the supported claims only, and the
  fact-check judges each revision; an approved one replaces its original
  in the answer, which stays in the `.json` as blocked. It costs an analyze
  and a fact-check call, only in a run where something was blocked.
- A follow-up round: after the first analysis, its first three follow-up
  queries are searched as extra sub-agents, and the run analyzes once more
  if they found evidence. The report used to list them as "suggested
  searches" and leave open a question one search would have settled. A run
  with search is now 4 or 5 model requests; `doctor` counts the fifth.

### Changed

- Every answer is checked, not only a choice: the analysis states its
  conclusions, each on the claims it names, and they are governed as
  recommendations are (premises supported, the check judging that the
  statement follows, the repair pass, the answer written from what passed).
  An explanation, an account of events or a forecast was answered in the
  summarizer's unchecked prose. A forecast has to state its assumptions and
  horizon, an opinion who holds it. An analysis with claims and no
  conclusion says so instead of falling back to prose. The explanation
  below the answer is still written by the summarizer from checked
  material; docs/architecture.md says what is and is not guaranteed.
- The prompts no longer assume a product comparison. How a source's
  authority is weighed is set per kind of claim (a treatment's effect,
  history, statistics, news, law, a product) instead of by a product's
  documentation and pricing page; a claim's scope can be a period, place,
  jurisdiction, population or definition, not only a product version; the
  report is organized as the question needs (a mechanism, a chronology,
  findings, scenarios, arguments) with a comparison table only for a
  comparison; recommendations are made only when a choice is asked for.
  Sub-topic names and notes are written in the question's language, not
  English, since a name is searched after the question when the query
  finds too little. Fact-check quotes stay in the source's language. With
  search off the search agent names pages it recalls and describes them,
  instead of writing "excerpts" from memory.
- The words the program writes into a report itself (the answer heading,
  "not established", status names, why nothing was approved) come in the
  question's language: the analysis supplies them, and English is used for
  any it leaves out or that carries Markdown. A Spanish report used to
  read "Not established in this run" between Spanish sentences.
- When nothing is approved the answer says why: the check did not run, no
  source was retrieved, or the evidence does not establish the proposed
  conclusions; it used to say only that no recommendation passed.
- The fact-check governs the report. It returns one verdict per claim ID,
  and code holds the answer to them: a recommendation is approved only when
  every claim it names is supported and the check judges that it follows
  from them (supported premises do not make a conclusion follow), and one
  whose deciding claim failed no longer stands on an incidental claim that
  passed. The answer names each recommendation that was not approved as
  not established, with the claim that failed, so a two-option question
  answered for one option no longer reads as a win for it. A verdict for a
  claim ID the analysis does not have, a missing or duplicated verdict, or
  a "supported" verdict with any quote that is not in the cited page
  counts as insufficient. Quotes are matched through what text extraction
  does to a page: Unicode normal forms and ligatures, HTML entities and
  `<br>` in table cells, citation markers such as "[43]", and words
  hyphenated across a PDF's line breaks; digits a PDF did not encode
  readably are not guessed. With search
  off no claim can be supported, since
  the findings are the model's own. A fact-check that did not run approves
  nothing, and neither does an analysis whose recommendations name no
  claim. The report's answer section is written from the approved
  recommendations in the analyzer's own words, or says that none passed;
  an answer section the summarizer writes anyway, or a paragraph above its
  first heading restating the answer, is dropped. The
  summarizer no longer sees the analyzer's unchecked answer prose, nor
  does the fallback report written when the summary fails.
- The analysis returns a decision: how it reads the question, atomic claims
  with the option, criterion, scope and sources of each, conditional
  recommendations ("choose X when Y") naming the claims they rest on, and
  disagreements resolved by which source is placed to know. Reports listed
  facts, called a point "contested" when a third-party blog disagreed with
  the product's own documentation, and stated no answer where the evidence
  supported one. Code, not the prompt, holds it to the run: a claim may cite
  only pages the run fetched, claim IDs are unique, and a recommendation
  stands only on claims that kept a source; one left with none is dropped
  and recorded as an open question. The fact-check now checks the claims,
  and scope as well as quotes.
- The report leads with the answer, then compares the options, the
  reasoning and the limits that could change the answer. The Markdown no
  longer appends the evidence by topic, the gaps and every confirmed claim
  after a body written from the same material: it lists the suggested
  searches, the fact-check counts and each claim not confirmed. The `.json`
  sidecar carries the whole `analysis`.
- A question is asked with `deep-research -p "question"`; the `run`
  subcommand is gone. The run flags (`--mode`, `--silent`, `--jsonl`, …)
  moved to the root command.
- Search queries and relevance ranking come from the planner, in the
  question's language: each sub-topic carries a keyword `query` and the
  `terms` a relevant page must mention. They replace two English stopword
  lists that built queries from the question's prose and scored results on
  its words. A non-English question no longer searches its own sentence with
  an English facet appended and the subject clipped off, and Japanese or
  other unspaced scripts are now ranked instead of left unfiltered or
  rejected wholesale. A term matches regardless of accents, a phrase matches
  on all of its words in any order, and a qualified identifier
  (`sync.RWMutex`) also matches bare (`RWMutex`). A custom `planner_instructions`
  should ask for the two new fields; without them a run searches the anchored
  question unranked. A sub-topic renamed or added in the brief is searched by
  its name, since the planner's query was written for the one it replaced.

### Removed

- Offline mode (`--offline`, `offline:` / `DEEP_RESEARCH_OFFLINE`). Its stub
  assistant researched nothing, so a run with it only exercised the CLI;
  a stray `offline: true` in a config file now does nothing.

### Fixed

- Claim IDs the analyzer wrote into a conclusion ("two deployment options
  (c1)") reached the answer; they are removed when it is printed. A
  conclusion no longer restates a recommendation beside it.
- An analysis that came back malformed (no claims, nothing to govern, only
  JSON: a model returned `{"/": "placeholder"}`) sent the report to the
  unchecked-prose path; it is asked for once more. A re-analysis after the
  follow-up round that comes back with no claims no longer replaces a first
  analysis that had them.
- Every web source was labelled "high" confidence, a snippet-only one
  included, and the report printed it by each citation. Sources now carry
  only how they were obtained.
- A `--trace` recorded the analysis after the run had edited it (sources
  dropped, recommendations blocked) as the model's output. Each phase's
  output is recorded as it was returned.
- The fact-check sees each page excerpted by the claims it checks: the
  passage bearing on each claim that cites the page first, then on each
  other claim, since a page a claim does not cite can contradict it. It
  used to see the passages the search that found the page asked for, and
  verified a blog's "Savings Plans do not apply" while the vendor's own
  pricing page, among the sources, said otherwise further down. Each
  recommendation is given to the check with the text of the claims it
  names, and judged against them alone: listed by ID beside dozens of
  claims, an "or" where its rule said "and" was approved in five checks of
  eleven once the excerpts carried more text on the topic.
- The model saw the first 1500 characters of each source, which on a
  documentation page were navigation and a cookie dialog. It now sees the
  passages that match the queries that found the page, and pages are
  scraped up to 40,000 bytes instead of 5,000 so there is text to choose
  from. Each passage keeps its section: the nearest heading above it (and
  the section heading above a bold sub-heading), with the sentence that
  opens the section, so a figure from one product's or engine's section is
  not read as applying to another. A page found by several searches is still one source, but each
  search's query now steers its excerpt instead of being discarded.
- The analysis's open questions never reached the summarizer, which wrote
  conclusions over the gaps the analysis had flagged. They are now passed
  to it, and the analyzer and summarizer are told that "not found" is not
  "no". That instruction is a prompt, not a guarantee.
- The planner is asked to put the question's subject among each sub-topic's
  relevance terms, since it wrote only words that set a sub-topic apart and a
  page about the subject worded differently was skipped as off-topic. It is
  also asked to name the options a comparison compares and research each;
  a plan could miss one side of a comparison entirely, and still can when
  the model ignores the instruction.
- `init` said it wrote every file to the config directory, `.env` included,
  when `.env` goes to the working directory. Each file is now listed by its
  absolute path.
- `--jsonl` carried none of the assistant's progress: no retries, none of the
  streamed status lines, and nothing at all while planning. A slow model call
  and a hung process looked the same on the stream. They now arrive as
  `info` events, the status lines marked `transient`.
- A rejected API key (401, e.g. an expired OpenRouter key) fails at once
  with a message naming `OPENAI_API_KEY`, where it used to retry through
  minutes of doubled deadlines before failing with the raw response.

## [0.2.0] - 2026-09-25

Two defaults change what an existing setup does: a run with no API key now
fails instead of falling back to offline (use `--offline`), and a run with no
search configured now uses public SearXNG instances instead of model-supplied
sources (set `SEARXNG_URL=off` for the old behaviour).

### Changed

- A fresh checkout now does real research on its first run. The default model
  is `openrouter/free` (zero cost, one free key), and search defaults to
  public SearXNG instances discovered from searx.space (`searxng_url: auto`).
  `searxng_url: off` keeps the old model-as-search mode. `init` writes the
  free model into `.env` and prints where to get a key.
- A missing API key is an error that says how to get one. It used to fall
  back to offline mode with a warning, producing a RESEARCH COMPLETE card,
  three artifacts and a history record for a run that researched nothing.
  Offline is now asked for explicitly with `--offline`.
- SearXNG alone enables web search; Firecrawl is optional. Without it each
  source is its search snippet, labelled `snippet only` (`noservice`).
- A search that fails is an error, never a switch to the model inventing
  findings. It carries its status (`rate-limited`, `challenge`, `blocked`,
  `unavailable`) on the event, and a run whose every search failed stops
  before spending model calls on no evidence.
- Streamed phases report progress in units a reader can judge — sections,
  claims checked, words — with the delta, a ticking wait for the first token
  and a "no new text" stall notice, instead of a character count. In the
  live frame it is one status row replaced in place; it no longer floods the
  activity tail and evicts the source lines (`--jsonl` keeps every line,
  marked `"transient": true`).

### Added

- SearXNG's HTML result page is read when an instance refuses the JSON API,
  which almost every public instance does. `searxng_url` accepts a
  comma-separated list; a refusing instance is skipped and the one that
  answered is asked first next time. A bot-challenge page is reported as a
  challenge, not as a search that found nothing.
- `deep-research init --docker` writes a `docker-compose.yml` and SearXNG
  settings for a local instance on `127.0.0.1:8888` with the JSON API
  enabled. The mount is labelled `:z`, without which SELinux hosts deny the
  container its own settings file.
- `deep-research doctor`: one cheap check each for the model endpoint and
  key, the search backend and the scraper, plus the model requests a run
  spends per `--mode` tier. For an OpenRouter key it shows today's
  free-model requests used, the limit and what is left.
- Reports and the `.json` sidecar record the model and provider host, the
  models a router actually served (`served_by`, read off each response
  because the agent framework drops it), the analysis's evidence by topic
  with its confidence, and the fact-check verdicts claim by claim. Citation events in the exported timeline name
  their source.
- A free model's daily cap (`free-models-per-day`) fails at once with a
  message naming it, where it used to burn every retry on a limit that
  clears only at 00:00 UTC. A 429's `Retry-After` is honoured.

### Fixed

- A claim the fact-checker marked `"verified": false` was passed to the
  report writer as verified; the verdict flag now decides, not the array the
  claim arrived in.
- One fetched source made a whole run "verified against sources", including
  findings the model invented when search fell back per query. Every prompt
  now marks unfetched findings `[never fetched]`, and the phase line says how
  many there are.
- A scrape that succeeded with an empty page replaced the search snippet with
  nothing and labelled the source a clean 200. It now keeps the snippet as
  `snippet only` (`empty`).
- The planner fallback searched the question glued to itself ("What is X?
  What is X?").
- A question over 100 columns dropped every sub-topic's facet, so every
  branch issued the same query and all but one found only duplicates. The
  question now gives up its tail to keep each facet.
- A failed analyze or summarize call discarded the whole run. The run is now
  saved, exported and printed from what it gathered, marked incomplete, and
  the command exits non-zero.
- After releasing the display (`b`), the next event restarted the animation
  ticker, which then woke eight times a second for the rest of the run.
- Tabs in event text counted as zero columns, so a row holding one escaped
  the frame's clamp and scrolled the live display.
- A source with no URL was counted but left out of the citation list; it is
  now listed by title and marked `no URL`.
- Model-search findings with no text were counted as sources and sent to
  analysis as blank entries; they are dropped.
- Offline mode's "report" was the raw summarizer prompt; it is now a stub
  that says so.
- An Enter pressed while the plan was being made was flushed without a
  trace, so the brief sat waiting and looked hung. Keys typed before the
  brief are still not acted on, but they are counted and the brief says so.
- `run ""` planned nothing and still spent three model calls; an empty
  question is rejected.

## [0.1.0] - 2026-09-20

### Fixed

- The binary builds on macOS again. `internal/ui/input_unix.go` is tagged
  `//go:build unix`, which includes darwin, but reached for `unix.TCGETS` and
  `unix.TCSETSF` — Linux-only ioctl request numbers. Every Linux build stayed
  green while no macOS build compiled at all. The requests now come from
  per-family files (`ioctl_linux.go`, `ioctl_bsd.go`, which uses darwin's
  `TIOCGETA`/`TIOCSETAF`), and CI cross-compiles all six released targets so
  a compile-only break on a platform nobody develops on fails the run.

### Added

- `docs/services.md`: setup instructions for SearXNG and Firecrawl, the two
  services web-search mode needs. Previously the docs said web search
  required them but not how to run them. Covers enabling SearXNG's JSON API,
  which is off by default and which this CLI requires, and a verification
  command for each service.
- CI on GitHub Actions: fmt, vet, `go test -race`, a cross-compile of every
  release target, a smoke test that runs the real binary through an offline
  research run and all three exporters, golangci-lint, gocyclo and deadcode.
- Tagged releases draft automatically via GoReleaser, with archives and a
  checksums file for linux/darwin/windows on amd64 and arm64.
- One-line installers for Linux, macOS, WSL2 and Termux
  (`scripts/install.sh`) and Windows (`scripts/install.ps1`), both verifying
  the release checksum before installing.
- `CONTRIBUTING.md`, `RELEASING.md`, this changelog, an MIT `LICENSE`, and
  `.env.example`.

### Changed

- Documentation split for a public repo: the README is now what it is for —
  what the tool does, install, quick start, the research modes and the
  handful of settings most runs need. The reference material moved to
  `docs/usage.md`, `docs/configuration.md` and `docs/architecture.md`.

[Unreleased]: https://github.com/juanhuttemann/deep-research/compare/v0.30.2...HEAD
[0.30.2]: https://github.com/juanhuttemann/deep-research/compare/v0.30.1...v0.30.2
[0.30.1]: https://github.com/juanhuttemann/deep-research/compare/v0.30.0...v0.30.1
[0.30.0]: https://github.com/juanhuttemann/deep-research/compare/v0.29.0...v0.30.0
[0.29.0]: https://github.com/juanhuttemann/deep-research/compare/v0.28.0...v0.29.0
[0.28.0]: https://github.com/juanhuttemann/deep-research/compare/v0.27.0...v0.28.0
[0.27.0]: https://github.com/juanhuttemann/deep-research/compare/v0.26.0...v0.27.0
[0.26.0]: https://github.com/juanhuttemann/deep-research/compare/v0.25.0...v0.26.0
[0.25.0]: https://github.com/juanhuttemann/deep-research/compare/v0.24.0...v0.25.0
[0.24.0]: https://github.com/juanhuttemann/deep-research/compare/v0.23.0...v0.24.0
[0.23.0]: https://github.com/juanhuttemann/deep-research/compare/v0.22.0...v0.23.0
[0.22.0]: https://github.com/juanhuttemann/deep-research/compare/v0.21.1...v0.22.0
[0.21.1]: https://github.com/juanhuttemann/deep-research/compare/v0.21.0...v0.21.1
[0.21.0]: https://github.com/juanhuttemann/deep-research/compare/v0.20.0...v0.21.0
[0.20.0]: https://github.com/juanhuttemann/deep-research/compare/v0.19.0...v0.20.0
[0.19.0]: https://github.com/juanhuttemann/deep-research/compare/v0.18.2...v0.19.0
[0.18.2]: https://github.com/juanhuttemann/deep-research/compare/v0.18.1...v0.18.2
[0.18.1]: https://github.com/juanhuttemann/deep-research/compare/v0.18.0...v0.18.1
[0.18.0]: https://github.com/juanhuttemann/deep-research/compare/v0.17.0...v0.18.0
[0.17.0]: https://github.com/juanhuttemann/deep-research/compare/v0.16.0...v0.17.0
[0.16.0]: https://github.com/juanhuttemann/deep-research/compare/v0.15.1...v0.16.0
[0.15.1]: https://github.com/juanhuttemann/deep-research/compare/v0.15.0...v0.15.1
[0.15.0]: https://github.com/juanhuttemann/deep-research/compare/v0.14.2...v0.15.0
[0.14.2]: https://github.com/juanhuttemann/deep-research/compare/v0.14.1...v0.14.2
[0.14.1]: https://github.com/juanhuttemann/deep-research/compare/v0.14.0...v0.14.1
[0.14.0]: https://github.com/juanhuttemann/deep-research/compare/v0.13.0...v0.14.0
[0.13.0]: https://github.com/juanhuttemann/deep-research/compare/v0.12.0...v0.13.0
[0.12.0]: https://github.com/juanhuttemann/deep-research/compare/v0.11.0...v0.12.0
[0.11.0]: https://github.com/juanhuttemann/deep-research/compare/v0.10.0...v0.11.0
[0.10.0]: https://github.com/juanhuttemann/deep-research/compare/v0.9.0...v0.10.0
[0.9.0]: https://github.com/juanhuttemann/deep-research/compare/v0.8.0...v0.9.0
[0.8.0]: https://github.com/juanhuttemann/deep-research/compare/v0.7.0...v0.8.0
[0.7.0]: https://github.com/juanhuttemann/deep-research/compare/v0.6.0...v0.7.0
[0.6.0]: https://github.com/juanhuttemann/deep-research/compare/v0.5.0...v0.6.0
[0.5.0]: https://github.com/juanhuttemann/deep-research/compare/v0.4.0...v0.5.0
[0.4.0]: https://github.com/juanhuttemann/deep-research/compare/v0.3.0...v0.4.0
[0.3.0]: https://github.com/juanhuttemann/deep-research/compare/v0.2.0...v0.3.0
[0.2.0]: https://github.com/juanhuttemann/deep-research/compare/v0.1.0...v0.2.0
[0.1.0]: https://github.com/juanhuttemann/deep-research/releases/tag/v0.1.0
