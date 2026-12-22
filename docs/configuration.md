# Configuration

## What `drsh setup` writes

[`drsh setup`](usage.md#setup) is the way to configure a run; the files and
variables below are what it writes, for reading and for scripts. All of them
live in the config directory:

| File | Holds | Written by |
| ---- | ----- | ---------- |
| `auth.json` | API keys: the model provider's, and Exa's, Tavily's, Brave's and hosted Firecrawl's | `setup`, `login` |
| `model.json` | the chosen provider, endpoint and model; no secrets | `setup`, `setup model`, `login`, `model` |
| `config.yaml` | everything else; setup writes `search_engine`, `searxng_url`, `scraper` and `firecrawl_url` and leaves the rest as you wrote it | `setup search`, `setup scraper`, `init` (`init --docker` writes local SearXNG here), you |
| `.env` | environment variables, read when drsh starts; `serve` reads it again for each run and question | you (`init` writes a commented template) |

Environment variables still override all of it: for CI, and for a one-off
run (`OPENAI_MODEL=x drsh -p ...`). `setup` (both interactive review and
scripted `setup search` / `setup scraper`) and `init --docker` warn when an
environment variable or `.env` entry will win over a choice, naming the
variable and where it was set.

## Precedence

Settings resolve in one order, highest first:

1. environment variables
2. the provider and model `drsh login` picked (`model.json`)
3. `config.yaml` in the config directory
4. the defaults embedded in the binary

API keys resolve differently: a key stored by `drsh setup` or `drsh login`
wins, and the environment (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`,
`EXA_API_KEY`, `TAVILY_API_KEY`, `BRAVE_API_KEY`, `FIRECRAWL_API_KEY`) is the fallback, then
`config.yaml`. See [Stored keys](#stored-keys-drsh-login).

The config directory is `$DEEP_RESEARCH_CONFIG_DIR` when set, else
`~/.config/deep-research/` (`%AppData%\deep-research` on Windows,
`~/Library/Application Support/deep-research` on macOS). The `.env` in it
cannot name another one. It is the only place
`config.yaml` and `.env` are read from, so a run behaves the same whatever
folder it starts in. A project's own `config/config.yaml` or `.env` is never
read: most projects' `.env` holds an `OPENAI_API_KEY` of its own, which would
replace yours. When the working directory has either file with deep-research
settings in it (from a release that read them), every run warns and `doctor`
names the file to move.

`drsh setup` writes `config.yaml` there when it saves search settings and
there is none; `drsh init` writes a default `config.yaml` and a `.env`
template. Newly created `.env` files use owner-only permissions (`0600`) on
Unix; existing files are left alone.

## Stored keys (`drsh login`)

`drsh setup` (and `drsh login` and `drsh model`, its model step on its own)
picks a model from one list of every provider's models and stores the key
when the provider needs one; `drsh logout` removes one
([usage](usage.md#login-model-logout)).
Two files, in `$DEEP_RESEARCH_CONFIG_DIR` when set, else
`~/.config/deep-research/`:

- `auth.json` holds the keys, one per provider, each with the endpoint it was
  entered for. It is created `0600` in a `0700` directory and replaced
  atomically. A group- or world-readable file loads with a warning.
- `model.json` holds the selection: provider, transport, endpoint and model;
  and under `recent`, the last ten selections before it, which a session's
  `/model` and the serve page's model menu offer.
  It has no secrets.

A search service's key is stored as its own entry, `service:exa`,
`service:tavily`, `service:brave` or `service:firecrawl`, of type `service`,
with the address it was entered for: Exa's, Tavily's and Brave's APIs, or the
Firecrawl it was typed for.
A hosted Firecrawl key is not sent to a `FIRECRAWL_URL` pointed at another
server. The entries are flat, so a release from before `setup` keeps them
when it rewrites the file; such a release does not know to keep them apart
from model keys, though, and would send one to a model endpoint at the very
same address.

Every key goes only to its own endpoint. A stored key goes to the endpoint it
was entered for: with `OPENAI_BASE_URL` pointed somewhere else for a run, the
OpenRouter key stays home and `OPENAI_API_KEY` applies instead. A key from the
environment or `config.yaml` goes to the endpoint the environment and
`config.yaml` name (OpenRouter when they name none): with DeepSeek picked in
`login`, an `OPENAI_API_KEY` meant for OpenRouter is not sent to DeepSeek, and
`login` asks for DeepSeek's key. The environment still overrides the
selection: `OPENAI_MODEL=x drsh -p ...` is a one-off run on `x`, and
`login` warns when something in the environment overrides what it just saved.

A key that starts with `!` is a command whose output is the key, so the
secret can stay in a password manager or the OS keychain. It has a 10-second
limit, and its output is used for five minutes before it is run again, or
until an edit to the `.env` changes a variable the command would see:

```json
{"openrouter": {"type": "api_key", "key": "!pass show openrouter", "base_url": "https://openrouter.ai/api/v1"}}
```

The provider list is [Catwalk](https://github.com/charmbracelet/catwalk)'s
catalog, the one Crush uses, kept to the providers deep-research has a client
for: OpenAI, OpenRouter and the OpenAI-compatible ones; Anthropic and the
Anthropic-compatible ones (Kimi, MiniMax). Two entries are deep-research's
own: the Claude subscription through Claude Code, which needs no key, and a
custom OpenAI-compatible endpoint (vLLM, LM Studio, llama.cpp), whose models
are read from its `/models`. A copy is built in; `login` refreshes it from
Catwalk when online and caches it under the user cache directory.

Picking Anthropic, Kimi or MiniMax runs on the key alone: Claude Code is used
only for the Claude subscription entry (or `provider: claude` set without
login), so a run never bills the plan when you chose the API.

## Environment variables (CI and one-off overrides)

`drsh setup` covers everything in this section. Each setting also has an
environment variable, read from the shell or the config directory's `.env`,
that wins over what setup saved: the way to configure CI, or to change one run
without touching the saved setup. A variable left set by mistake overrides a
choice made later in setup, which is why `setup` (both interactive review and
scripted `setup search` / `setup scraper`) and `init --docker` list them.

| Env var | Meaning | Default |
| ------- | ------- | ------- |
| `OPENAI_API_KEY` | LLM API key, when `drsh setup` stored none for the endpoint; free at <https://openrouter.ai/keys> | — (required) |
| `OPENAI_BASE_URL` | LLM endpoint (any OpenAI-compatible API) | `https://openrouter.ai/api/v1` |
| `OPENAI_MODEL` | model to use | `openrouter/free` |
| `DEEP_RESEARCH_HARNESS` | the program drsh runs inside, which answers its model calls on its own local endpoint; the Pi extension sets `Pi`. Reports then name the model as `Pi <id> (<provider>)`, the provider being `OPENAI_MODEL`'s first segment, instead of the endpoint's host. Not for drsh run on its own | — |
| `SEARXNG_URL` | SearXNG for web search: one URL, a comma-separated list, `auto` (public instances) or `off` (the model suggests URLs to fetch) | `auto` |
| `FIRECRAWL_URL` | Firecrawl instance for page scraping | — (empty: built-in HTML and PDF reader) |
| `FIRECRAWL_API_KEY` | bearer token for hosted Firecrawl (self-hosted needs none), when `setup` stored none for that address | — |
| `DEEP_RESEARCH_SEARCH_ENGINE` | `searxng`, `exa`, `tavily`, `brave` or `off` (the model suggests URLs to fetch) | `searxng` |
| `DEEP_RESEARCH_SCRAPER` | `direct` (the built-in reader), `firecrawl`, `exa`, `tavily` or `none` | `firecrawl` when `FIRECRAWL_URL` is set, else nothing on Exa and Tavily (their results bring the pages), else `direct`; Brave and SearXNG take `direct` |
| `EXA_API_KEY` | key for [Exa](https://exa.ai), as engine or scraper, when `setup` stored none | — |
| `TAVILY_API_KEY` | key for [Tavily](https://tavily.com), as engine or scraper, when `setup` stored none | — |
| `BRAVE_API_KEY` | key for the [Brave Search API](https://brave.com/search/api/), as engine (it reads no pages), when `setup` stored none | — |

A trailing slash on `FIRECRAWL_URL` is ignored when building API paths.

To run SearXNG and Firecrawl yourself, see [services.md](services.md).

### Built-in page extraction

`scraper: direct` reads public HTML and plain text without a separate
service or API key. It is the default when `scraper` and `firecrawl_url`
are unset; a Firecrawl address still selects Firecrawl. Set
`DEEP_RESEARCH_SCRAPER=direct` to override a saved `scraper: none`.
`none` explicitly keeps search snippets. `setup scraper` offers both.

The reader writes each page as Markdown
([html-to-markdown](https://github.com/JohannesKaufmann/html-to-markdown)):
headings, tables with their header row, nested lists and code blocks as the
page has them, a link as its words without its target, and struck text as
`[Superseded text: …]`. It leaves out navigation, headers, footers, forms,
scripts and hidden elements and reads the page's `main` or `article` when it
has one. It checks public addresses at connection time and on redirects, and
bounds response size and time. It does not execute JavaScript itself (see
`browser_path` below for a local browser that does). A page that
is only a shell for its scripts counts as not read: one with no text, one
that only says it is loading, or one whose only text is headings, links and
buttons around a large block of script data. Before giving up on the last
two, the reader looks for text the page hides only from screen readers
(`aria-hidden`), which is where GitHub shows a file's code. Code read that
way loses its indentation, and only the lines the page itself holds are read
(the first 1,000 on GitHub as of December 2026). A page that still reads as
empty is read from the data it carries for its scripts, when it has any: its
JSON-LD (the headline, description and body of an article, not the site's
or publisher's description) and the page data of Next.js (`__NEXT_DATA__`)
and Nuxt (`__NUXT_DATA__`, `window.__NUXT__`), from which only sentences are
kept, not labels, menus, footers, cookie notices, interface translations
or ids; data that holds only a title is not read as the page. Such a
reading can be thinner than the page a browser shows: on `--revisit` and on
a followed link, a configured Firecrawl, Exa or Tavily reads the page first,
and the data reading is kept only when it fails. Text-based
PDFs (`application/pdf`, or `application/octet-stream` starting with `%PDF-`)
up to 20 MiB are extracted automatically in pure Go (up to 50 pages, 30s
parse timeout, tagged `direct-pdf/1`), with LiteParse taking precedence when
configured (below); scanned, encrypted, malformed, oversized or refused PDFs
and pages keep their snippets, marked as such. Choose
Firecrawl, Exa or Tavily for broader extraction support. Snippet evidence
is explicitly identified to analysis and checking, not represented as a
full page.

### PDFs: built-in fallback and LiteParse

| Key | Default | Env override | Meaning |
| --- | ------- | ------------ | ------- |
| `liteparse_path` | empty (off) | `LITEPARSE_PATH`, `DEEP_RESEARCH_LITEPARSE_PATH` | LiteParse's `lit` command, a name on `PATH` or a full path |
| `liteparse_max_pages` | `50` | `DEEP_RESEARCH_LITEPARSE_MAX_PAGES` | pages of a PDF `lit` reads at most |
| `liteparse_timeout` | `60s` | `DEEP_RESEARCH_LITEPARSE_TIMEOUT` | how long `lit` gets for one PDF before it is stopped; give a unit, as in `90s` |

With `liteparse_path` unset (the default), the built-in reader (`scraper: direct`,
`--revisit`, and the URLs a model names when there is no scraper) extracts text
from public text-based PDFs in pure Go — up to 20 MiB downloaded, 50 pages, and
a 30s parse timeout — tagging them `direct-pdf/1` in the run's `.json`.
Malformed, encrypted, scanned, oversized or timed-out PDFs degrade cleanly to
their search snippets. Under `--domains`, every redirect hop is held to the
domain list.

With `liteparse_path` set, LiteParse takes precedence over the pure-Go
fallback: the built-in reader downloads the PDF (up to 20 MiB) and reads it
with `lit parse - --format markdown --no-ocr` for higher-fidelity table and
multi-column Markdown. It is never detected on its own: an installed `lit`
does nothing until this key names it. A PDF `lit` cannot read in time, or at
all, keeps its snippet, and the run goes on. Pages read this way carry the
reader `liteparse` in the run's `.json`. In `--revisit`, both `liteparse` and
`direct-pdf/1` report `not_comparable` (`reader_unknown`) against saved
captures while static HTML revisits keep `direct/3` diffing. Installing `lit`,
and what its text looks like:
[services.md](services.md#reading-pdfs-with-liteparse-optional).
`drsh doctor` runs `lit --version` when the key is set.

### Script-built pages: a local browser

| Key | Default | Env override | Meaning |
| --- | ------- | ------------ | ------- |
| `browser_path` | empty (off) | `DEEP_RESEARCH_BROWSER_PATH` | a Chromium-family browser (Chrome, Chromium, Edge), a name on `PATH` or a full path |

With `browser_path` set, the built-in reader renders an HTML page whose
markup and page data hold no text with that browser, headless, one browser
with a fresh profile per page. Fetching and rendering share the one page
read time (20s at most). drsh makes every request the page makes itself,
connecting to public addresses only, and hands the browser the answers;
the browser's own background requests go to a proxy that refuses them,
and a browser whose policy turns preloading on is not used. A page is
taken once its scripts' and API calls' answers are in and its text holds
still.
WebSockets, WebRTC and shared and service workers are removed from the
page. Under `--domains` each
navigation and redirect, its frames' included, is held to the list. A
browser whose requests do not reach that proxy (one whose proxy a policy
sets) is found out before the page is requested, and the page keeps its
snippet. A page
answered with an error status keeps its snippet and that status. Pages read this way carry the reader
`browser/1` in the run's `.json`, and `--revisit` reports them
`not_comparable`. A browser that is missing, will not start or never
settles leaves the page to its snippet, with the reason in the run's log.
It is never detected on its own: an installed browser does nothing until
this key names it. When set, `drsh doctor` checks headless startup and
reports the browser's version or the reason it failed on a `browser` line,
with a warning if the search scraper does not use it. Details:
[services.md](services.md#rendering-script-built-pages-with-a-local-browser-optional).

### Hosted search: Exa, Tavily and Brave

`search_engine: exa` or `search_engine: tavily` searches through that service
instead of SearXNG. Each search asks for every result's page text too (Exa
`contents.text`, Tavily `include_raw_content`), so a query is one request and
no scraper is needed: a result that brought its text is labelled `✓ fetched`
and never scraped. A scraper, when one is set, only covers a result that came
back without text.

`scraper: exa` or `scraper: tavily` uses the service's extract endpoint
(`/contents`, `/extract`) as the scraper instead of Firecrawl, behind any
engine, SearXNG included.

The engine is chosen, never inferred from an exported key: with a hosted
engine every query goes to that company, and each one answered spends its
credit. Measured
October 2026: Exa charged a flat $0.007 per search, the ten results' text and
highlights included, and about $0.001 per extracted page; Tavily charges one credit per basic search and one
per five extracted pages. An engine chosen without its key fails at start, and
a rejected key or exhausted credit is reported as `unauthorized` or `quota`
rather than falling back to SearXNG. Like any failed search, it is followed
by URLs the model suggests (see [When search fails](#when-search-fails)),
and the error stands when none of them loads.

`search_engine: brave` searches Brave's own web index. Unlike Exa and
Tavily it answers with titles, URLs and snippets only (with up to five
extra snippets a result on plans that include them), so the scraper reads
the pages as it does behind SearXNG: the one `scraper` names, else Firecrawl
when `firecrawl_url` is set, else the built-in reader; with `scraper: none`
every search result stays a snippet (URLs the model suggests after a failed
search are still read, see [When search fails](#when-search-fails)). There is no
`scraper: brave`. A search scoped to some sites goes through `site:` in the
query, which Brave honours; Brave takes at most 600 characters, so a long
site list is split across several searches, each a request billed on its
own. A refusal by Brave's per-second limit is reported as `rate-limited`
like any engine's 429 (a split search's later part waits a second, and
any pause the run's search limit holds after the 429, and is sent once
more); its monthly quota, which Brave also answers with 429, is
reported as `quota`. Brave's
Search plan, as published in December 2026, bills $5 per 1,000 successful
searches (a refused one is not billed) and gives $5 of credit each month.
Limits depend on the key's plan: one key checked in December 2026, which
Brave's answers named as on its `Free` plan, was allowed one search a second
and 2,000 a month, a limit a run's parallel
searches meet from the start.

### The default model

`openrouter/free` is OpenRouter's free-model router: it costs nothing and
picks an available free model per request, so no pinned `:free` id goes stale
when OpenRouter retires it. Two consequences:

- Runs are not reproducible model-for-model. Every artifact and history
  record names the configured model and provider host (`model`, `provider`)
  and the models the provider reported serving (`served_by`), read from each
  response's `model` field. A loopback host (`localhost`, `127.0.0.1`, `::1`)
  names no provider, so a run against a local proxy records none. Under a
  harness (`harness`, below) the provider is the model's first segment and
  the record adds `harness`.
- Free models are capped per minute and per UTC day, and the daily ceiling
  depends on credits bought. A run is a handful of requests, not tokens:
  the clarifying check, plan, follow-ups, analyze, fact-check and
  summarize — 4–14 with web search, including optional repair and revision
  checking. The clarifying check runs only where someone can answer it (the
  terminal, the serve page) or `--clarify-only` asks for it, and not with
  `clarify: off`. The fact-check
  runs as parallel calls: one per share of six or more claims, at most four,
  and one per four recommendations and conclusions, at most three, so a run
  with many of both spends up to seven requests on it at once. With search
  off, the model suggesting URLs adds up to 2 queries per sub-topic and per
  follow-up; with search on, each search that fails or finds nothing on
  the subject adds one. Worst-case totals are
  quick 26, standard 28 and deep 32 before retries.
  `drsh doctor` prints these worst-case budgets (14 with web
  search) and, for an OpenRouter key, its usage, tier and today's free-model requests (used, limit, left). A per-minute 429 is retried after the `Retry-After`
  it names; the daily cap (`free-models-per-day`) fails at once with a
  message instead of burning the retries on a limit that clears only at
  00:00 UTC.
- The router counts against the same caps as any `:free` model. OpenRouter's
  router guide says each request is forwarded to a free model and names it
  in the response as a `:free` variant (`upstage/solar-pro-3:free`), and its
  limits page applies the caps to `:free` variants: 20 requests a minute,
  and 50 a day — 1000 once at least 10 credits have been bought. That is
  documented behaviour (checked September 2026), not a measured one; the
  `:free` ids in a run's `served_by` and the "free-model requests today"
  line in `doctor` show it for a real key.

Provider errors omit URL userinfo from their messages, including doctor output.

The legacy `OPENROUTER_API_KEY` / `OPENROUTER_BASE_URL` / `OPENROUTER_MODEL`
names are still read as a fallback, so existing `.env` files keep working.

Each of these can also be written in `config.yaml` under the lower-case key
(`openai_base_url`, `openai_model`, `harness`, `searxng_url`, `firecrawl_url`,
`firecrawl_api_key`, `search_engine`, `scraper`, `exa_api_key`,
`tavily_api_key`, `brave_api_key`, `liteparse_path`); the environment variable wins where both are set. Keep
keys in `auth.json` (`drsh setup` puts them there) or `.env`, not in the
config file.

### Claude

`provider: claude` (or `DEEP_RESEARCH_PROVIDER=claude`) runs the model on
Claude instead of the OpenAI-compatible endpoint. The run reaches it one of
two ways, decided when it starts:

1. **Your Claude subscription, through Claude Code.** When `claude` is on
   `PATH` and `claude auth status` reports a claude.ai sign-in, each model
   call runs `claude -p` with no tools, with the phase's prompt as the system
   prompt, and with none of your CLAUDE.md, hooks, MCP servers or plugins
   (`--safe-mode`). The usage counts against the plan's limits; a deep run
   sends every source through the model several times. Anthropic's terms let
   a tool run the unmodified Claude Code binary under the user's own sign-in,
   and do not let it read that sign-in's credentials, so deep-research never
   touches them.
2. **`ANTHROPIC_API_KEY`, through the Messages API**, when Claude Code is
   missing, signed out, or signed in to API billing. An
   `anthropic_base_url` other than `api.anthropic.com` (Kimi, MiniMax, a
   gateway) goes this way too, when no model was chosen in `drsh login` or
   `drsh setup` or when there is a key for it: `claude -p` would drop that
   URL and key and bill the subscription. If
   `claude auth status` fails outright (a timeout, an answer that is not
   its status), the run says so before it uses the key, and `doctor` says
   why.

With both, a run that reaches the subscription's usage limit says so and
continues on the key for the rest of the run. Without a key the limit fails
the call at once, and the error says when it resets.

`ask` and the page's follow-up questions always need the key: they call
deep-research's own tools, which `claude -p` cannot reach.

Opus can think for more than two minutes before the first word of a large
analysis or fact-check. Claude Code shows none of that thinking, so the
status reads "waiting for the model to start". If nothing at all arrives for
the default `model_call_timeout` of `120s`, the call is cut off and retried
with twice the time, and on a subscription the cut-off attempt still counts
against the plan. Set `model_call_timeout: 300s` to avoid that.

| Key | Env var | Default |
| --- | ------- | ------- |
| `provider` | `DEEP_RESEARCH_PROVIDER` | `openai`; `claude` is the other, and anything else is an error |
| `claude_model` | `DEEP_RESEARCH_CLAUDE_MODEL` | `claude-opus-5-5` |
| `anthropic_api_key` | `ANTHROPIC_API_KEY` | — |
| `anthropic_base_url` | `ANTHROPIC_BASE_URL` | `https://api.anthropic.com` |

The model has no `ANTHROPIC_MODEL` name: Claude Code reads that variable,
often set to an alias the API does not know. The `ANTHROPIC_*` variables are
removed from the environment `claude -p` runs in, so a key kept for the
fallback is never what Claude Code bills.

On the API, every phase of a run streams (the clarifying check, plan, URL
suggestions, follow-ups, analysis, fact-check, report) and allows 64000
output tokens with adaptive thinking; questions about a finished run do not
stream and allow 16000. Progress shows on the status line, except during
Research, where the URL suggestions' shows on each topic's row. JSON is
asked for in the prompt only, with either provider: in JSON mode some
endpoints hold a reasoning model's thinking back until the answer is
complete. On `api.anthropic.com` with
Opus 5.5, Opus 5, Sonnet 5.5 or Fable 5.1, a request a safety classifier
declines is answered by another model within the same call (the server-side
fallback beta). If the API refuses the fallback itself (an account with none
configured, or a retired beta), the run sends its requests without it, as
Claude Code does. A refusal that still comes back, from either provider,
fails the phase as "declined" instead of passing on an empty answer. Models
older than the 4.6 generation, such as Haiku 4.5, and compatible endpoints
reject adaptive thinking: the refused request is sent again without it, and
the run says so once and leaves it out from then on.

## `config.yaml` keys

| Key | Default | Meaning |
| --- | ------- | ------- |
| `data_file` | `~/.deep-research/research.jsonl` | append-only run history |
| `model_call_timeout` | `120s` | one attempt at one model call. For the phases of a run, which all stream (the clarifying check, plan, URL suggestions, follow-ups, analysis, fact-check, report) it is how long the model may send nothing: each piece of reasoning or answer restarts it, so a model still working is not cut off. A streamed attempt stops at five times this (10 minutes at the default) however steadily it streams, and is not retried: the same prompt would run as long again |
| `model_call_retries` | `2` | extra attempts for a failed call; each retry doubles that timeout. A rejected key (401) is not retried. A 429 during a research run is not counted here: the call waits for the model limit and tries again, up to 8 times (see [Rate limits](#rate-limits)) |
| `run_timeout` | `30m` | the whole run, including search and scraping. A duration needs its unit (`30m`, `1800s`): a bare number, here or in `model_call_timeout`, is refused, since it would read as nanoseconds, and so is text that is not a duration (`30 min`), which used to fall back to the default without a word |
| `sources_per_topic` | `0` | sources per sub-agent; `0` lets the `--mode` tier decide. The older `max_depth` spelling still works, `DEEP_RESEARCH_MAX_DEPTH` included; `DEEP_RESEARCH_SOURCES_PER_TOPIC` wins when both are set |
| `sub_topics` | `0` | sub-topics per plan; `0` lets the planner choose as few as the question needs, up to the `--mode` tier's count (quick 3, standard 4, deep 6); 1–8 asks for exactly that many in every mode. `--topics` overrides it |
| `follow_ups` | `true` | run the follow-up round between the planned searches and the analysis; `false` skips it (`--no-follow-ups` for one run, `f` in the brief) |
| `report_format` | `standard` | the report's shape: `standard`, `brief` (about 300 words), `detailed` (about 1500 words) or `table` (tables first). `--format` for one run, `t` in the brief. A value that is not one of these fails the load |
| `report_words` | `0` | about this many words for the explanation, the program-written answer not counted; `0` leaves it to the format. At most 6000. `--words` for one run |
| `report_tables` | `auto` | how much of the report is in tables: `auto` (the format's), `none`, `some` or `many`. `--tables` for one run |
| `clarify` | `auto` | before planning, ask up to three questions about what the question leaves open, none for a clear one (`auto`), or never (`off`). Only runs someone can answer ask: the terminal and the serve page. `--clarify` for one run, `/clarify` on the start screen. Another value fails the load |
| `concurrency` | `3` | searches at once, at most: a plan with more sub-topics queues its sub-agents. It is the ceiling and the starting point: a run may be given `1` up to it (`--concurrency`, `/concurrency`, the serve page, the Pi extension's `concurrency`), never more, and a value above it is refused before any call. Below `3` it also caps model calls at once; at `3` or more they go up to 8, the fact-check's parallel calls. Precedence: `--concurrency` (`0` means unset), then the plan's (`--plan`, a checkpoint), then this key (env > `config.yaml` > `3`), always under the ceiling. A replay runs its sub-agents one at a time whatever is set. Both limits adapt to 429s: see [Rate limits](#rate-limits) Formerly `parallelism` (`DEEP_RESEARCH_PARALLELISM`), which is still read; `concurrency` wins when both are set |
| `update_check` | `true` | once a day, in the background, look up the latest release, and say in one line on the start screen and in `drsh serve`'s banner when it is newer than this one; never under `-p`, `--jsonl` or a pipe, never for a source build, and never a prompt. `false` turns off the check and the line (see `update` in [usage](usage.md)) |
| `fullscreen` | `true` | a bare `drsh` takes the terminal's alternate screen: the start screen, its lists, the brief and the live frame draw from the top, and the shell's screen comes back on exit with each run's report printed on it. `false` draws the start screen, lists and brief in place, under what the terminal shows (`--no-fullscreen` for one session, `DEEP_RESEARCH_FULLSCREEN` in the environment); the live frame is on the alternate screen either way. `-p`, `--jsonl` and piped output are not affected (see [A bare `drsh`](usage.md#a-bare-drsh)) |
| `live_runs` | `false` | a research run started with `--jsonl` (the Claude Code skill, the Pi extension, a script) also copies its events to `~/.deep-research/live`, where `drsh serve` finds it and shows it, watch-only. Plan, clarify and refine steps, replays and serve's own runs are not copied. Serve reads it when it starts (`DEEP_RESEARCH_LIVE_RUNS` in the environment; see [Watching runs started elsewhere](usage.md#watching-runs-started-elsewhere)) |
| `pdf_font` | empty | font files the PDF export draws the characters its bundled fonts lack from (a CJK or Arabic font, say), tried in order before the system's fonts. A list in `config.yaml`, or one path; in the environment, `DEEP_RESEARCH_PDF_FONT` takes paths joined by `:` (`;` on Windows). `~` is expanded. Every face of a `.ttc` collection is used, in the collection's order, except that a report's CJK text comes from the face of its region when the collection has one (see [Output and exports](usage.md#output-and-exports)). TrueType and CFF outlines (`.ttf`, `.otf`, `.ttc`): a file or face that cannot be used (missing, CFF2 variable outlines) is reported on stderr when a PDF needs it, and skipped; a collection's other faces are still used. See [Output and exports](usage.md#output-and-exports) |
| `max_tokens` | `0` (no cap) | stop a research run's model calls once it has used this many tokens, as the provider reports them. A provider reports a call's usage when it ends, so the call that crosses the cap finishes and no call starts after it; the run then delivers a report from what it gathered, marked incomplete and naming the cap (a run that has gathered nothing yet fails, and keeps its checkpoint for `--resume`). What earlier steps of the run (clarifying questions, a `--plan-only` plan, the serve page's review) spent counts toward it. `--max-tokens` for one run. Questions asked about a finished run (`ask`, the serve page) are not capped. Text that is not a whole number of 0 or more fails the load (see [Spending caps](usage.md#spending-caps)) |
| `max_cost_usd` | `0` (no cap) | the same cap in US dollars, on the run's estimated cost: input and output tokens at the model's price per million in the provider catalog (the one `drsh setup` lists, as last fetched, else the copy built in). Cached input is priced as input, so the estimate errs high. Calls on the GLM Coding Plan (Z.AI, Zhipu Coding) and on MiniMax with an M Plan key (`sk-cp-…`) are paid by their plans and unpriced. OpenCode Go counts only the balance charges the provider reports. Plan-covered calls and calls with missing billing fields add no cost, so the setup and run warn that the cap depends on reported charges. Calls answered on the Claude Code subscription are paid by its plan and unpriced; those its limit sends to the API key are priced, each by where it went, and none is sent there once the cap is reached. The cost of earlier steps of the run (a plan made in another step) is the one they recorded. A model with no known price (a local or custom endpoint, a model the catalog does not list or lists at 0), or the subscription, cannot be held to it, and the setup and the run say so before any model call; only `max_tokens` stops that run. `--max-cost-usd` for one run. Accepts `1.5` or `$1.5` |
| `liteparse_path` | empty (off) | LiteParse's `lit` command, which takes precedence over the built-in pure-Go PDF parser (see [PDFs: built-in fallback and LiteParse](#pdfs-built-in-fallback-and-liteparse)) |
| `liteparse_max_pages` | `50` | pages of a PDF `lit` reads at most |
| `liteparse_timeout` | `60s` | how long `lit` gets for one PDF; a duration needs its unit, as for `run_timeout` |
| `reasoning_effort.<phase>` | see below | how hard each phase's model reasons: `default`, `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max` |

### Reasoning effort

| To | Set |
| --- | --- |
| cap every pipeline phase for one run | `drsh -p "…" --effort low` (or `/effort`, the serve page, or Pi's `effort` setting) |
| speed up the fact-check for one run | `DEEP_RESEARCH_REASONING_EFFORT_FACT_CHECK=medium drsh -p "…"` |
| make every run's analysis think harder | `reasoning_effort:` / `  analyze: high` in `config.yaml` |
| go back to what the provider does | the phase's value `default` |
| see what a run sent | the `analyze  <model> · effort …` lines: on stderr, in `--jsonl`, and in the `.json` timeline of an interactive or `--jsonl` run |

Thinking is most of a run's time, and the phases need it unequally. The
defaults:

```yaml
reasoning_effort:
  plan: low          # writes the search queries
  clarify: low       # asks what the question leaves open, before the plan
  search: default    # only runs with no search engine, and then it writes the findings
  follow_up: low     # picks up to three follow-up search queries from the findings
  analyze: default   # the claims and conclusions the answer rests on
  fact_check: default
  summarize: default # the report's prose below the Answer section
  answer: default    # an instant run's one call: the answer, from the findings
  chat: medium       # `ask` and the page's follow-up questions
```

`default` sends nothing, so the provider decides, and providers decide
differently: DeepSeek V4.1 Flash on OpenRouter reasons as much as at `high`,
Claude Opus 5.5 defaults to `medium`. That is why analyze and fact-check are
not set to one level for every provider. Each phase is its own key, so a
`config.yaml` that names one phase keeps the others' defaults, and
`DEEP_RESEARCH_REASONING_EFFORT_<PHASE>` (`PLAN`, `CLARIFY`, `SEARCH`,
`FOLLOW_UP`, `ANALYZE`, `FACT_CHECK`, `SUMMARIZE`, `ANSWER`, `CHAT`) overrides
one from the environment. An empty variable changes nothing; write `default`.
The repair pass uses the analyze and fact-check levels.

For a single run, `--effort` (`auto`, `none`, `minimal`, `low`, `medium`,
`high`, `xhigh` or `max`) caps every pipeline phase at that level without
editing `config.yaml`: `auto` keeps each phase's configured
`reasoning_effort`, while any other level caps phases left at `default` or set
higher while leaving lighter phases (such as `plan: low`, `clarify: low` and
`follow_up: low` under `--effort high`) at their lower configured level.
Post-run `chat` stays on `reasoning_effort.chat`.

What a provider does with a level is its own: an OpenAI-compatible endpoint
is sent `reasoning_effort`, Claude `output_config.effort` (and `claude -p
--effort`), and a model without reasoning ignores it. A level the endpoint
refuses with a 400 about reasoning, as Gemini refuses `none`, is asked again
without it, and left out for the rest of the run once that worked; the run
says so. Claude cannot turn thinking off, so it is sent `low` for `none` and
`minimal`. `drsh doctor` does not check effort.

Reasoning counts against the output limit, so every call states one: an
OpenAI-compatible endpoint is sent `max_completion_tokens` of 64000 for a
streamed request (every phase of a run) and 16000 for an unstreamed one (a
question about a finished run, or the fallback for an endpoint that does not
stream), the room a Claude call gets. Left to pick its own, a server may pick
4096, which a reasoning model spends thinking before the report begins.
A refused limit is handled per request:

- A server whose context window cannot hold the prompt and the limit
  refuses with a 400. The call is asked again for the reply tokens the
  error says fit (vLLM's messages say), or without a limit when it does
  not say. Later calls still ask for the full limit, since a shorter
  prompt fits it.
- OpenRouter prices a request at its limit, and refuses one priced above
  the account's per-request budget with a 402 (`weight_exceeds_budget`).
  The call is asked again without the limit. A 402 for credits that ran
  out is reported as before.
- An endpoint that does not know `max_completion_tokens` refuses every
  request carrying it, so it is left out for the rest of the run.

The run says so the first time.

Every `config.yaml` key can also be set from the environment as
`DEEP_RESEARCH_<KEY>` in uppercase — `DEEP_RESEARCH_SOURCES_PER_TOPIC=9`, `DEEP_RESEARCH_CONCURRENCY=6` — and the
environment wins over the file. This is a per-key override channel, so a
stray `DEEP_RESEARCH_*` variable left in a shell changes how runs behave;
`env | grep DEEP_RESEARCH` is the place to look when a config file seems to
be ignored.

## Rate limits

A run sends calls to two services at once: the model provider (up to 8 model
calls at once, during the fact-check) and the search engine (up to
`concurrency` searches). Each has a limit on how many calls it may have in
flight, which starts at its ceiling and lowers itself when the service answers
**429** (too many requests), Anthropic's **529** (overloaded) included:

- The first 429 of a burst multiplies the limit by 0.75, rounded down,
  never below 1. The burst is the calls running at that moment. Its other
  429s then lower the limit to what the service took of it: the most calls
  not refused so far that were in flight at one moment while one of its
  refused calls was, sent before it or after, still running or already
  answered, even before the first 429 came back (8 sent, 6 refused: 2 at
  once), never below 1. Calls that ran one after another count once. Taking a quarter off per burst
  instead needed four bursts, each with its refusals and its pause, to get
  from 8 to 2. Only a call started after a burst's first 429 can start
  another burst; a 429 of a call refused in an earlier burst is counted
  and holds new calls for its pause, but lowers the limit no further. A
  search waiting to send when the limit falls, at a burst's first 429 or
  any later one, waits for a new turn under the lowered limit.
- After a 429, nothing new starts for the provider's `Retry-After`, else 2
  seconds, at most a minute. A retried call waits its turn like any other.
  A call's 429s do not use up its `model_call_retries`: it goes back in the
  queue, up to 8 times. A search that tries again another way (the
  instance's HTML page, the next instance of a pool), after a 429 or any
  other failure, waits its turn the same way first.
- Each run of as many answered calls in a row as the limit raises it by one,
  never back to the level that got the 429 in the same run. Only calls
  started after the last cut count: a burst's accepted calls ending after it
  do not raise the limit straight back into the next 429 (8 sent, 6
  refused: 2, and it grows again only once later calls go through).
- A page a website refuses with 429 while the run reads it does not count: one
  site turning a reader away says nothing about the search engine. Nor does
  OpenRouter's daily cap on free models, which ends the run, nor a SearXNG
  whose own engines (Google, DuckDuckGo…) are suspended or behind a CAPTCHA:
  the search still fails as rate-limited, but fewer searches from drsh do
  not lift it.

Each change is said, on the terminal's live frame and the serve page alike:
`model calls: 6 at once, down from 8 (rate-limited; pausing 2s)`. Under
`--jsonl` it is a `throttle` event (see [usage](usage.md#events)).

A limit lowered by a 429 is kept for the next run, in `limits.json` in the
user cache directory: `~/.cache/deep-research/` on Linux (`$XDG_CACHE_HOME`
when set), `~/Library/Caches/deep-research/` on macOS,
`%LocalAppData%\deep-research\` on Windows. The next run starts there and
says so (`model calls: 2 at once (rate-limited 3 h ago)`); a run that sent
the resource requests and got no 429 raises it by one (one that sent none,
its searches all finding every instance resting, leaves it), and it is removed once it is back at the ceiling. An entry
older than 24 hours is ignored. The file holds one entry per model and per
search engine, keyed by the endpoint without credentials or query (or by the
harness and the model, behind the Pi extension's bridge, whose port changes
every run), and nothing about the question, the plan or the results. Delete
it to start every limit at its ceiling again. There is no setting for it: a
broken or missing file only means starting at the ceiling.

## Agent prompts

Agent prompts are built into the binary, one block per phase, and each
release brings its own. To change one without touching Go code, create
`agent.yaml` in a config directory with `prompts_version: 1` and only the
blocks you change, copied from this release's
[`config/agent.yaml`](../config/agent.yaml): a block left out falls back to
the built-in prompt, so the others keep following releases.
`chat_instructions` is not a phase: it steers `ask` and the page's follow-up
questions, and the report edits asked for there; a copy from before editing
existed lacks the editing guidance, and the tools' own descriptions are then
all the model has to go on. `answerer_instructions` steers an instant run's one call, which
writes the answer from the findings in place of the analysis, the
fact-check and the report; a file from before it existed keeps the
built-in one. `clarifier_instructions` steers the clarifying questions asked
before the plan; a file from before it existed keeps the built-in one. `init` does not write `agent.yaml`; earlier releases did, and an
unedited copy from them keeps later releases' prompts from reaching you:
delete it.

`prompts_version: 1` marks the output schema the parsers expect: a file with
a missing or different version warns on stderr, naming the file, and is
still used, because an older analyzer or fact-check prompt can return JSON
this release cannot read. Move the file aside to use the built-in prompts,
or bring your blocks to this release's output schemas and only then set the
version.

## Research modes

Which mode a run uses is decided by what is configured:

- **Web search** — `searxng_url` set, which it is by default (`auto`), or
  `search_engine` set to `exa`, `tavily` or `brave` (see above).
  Findings come from real web search. A `scraper` setting picks what reads
  the pages of the results a run keeps (within its source budget); without
  one, `firecrawl_url` set too means Firecrawl
  scrapes it for its full text, Exa and Tavily need none (their results
  bring the page), and otherwise the built-in reader extracts HTML, plain text
  and text-based PDFs.
  `scraper: none` reads no search result's page: a result keeps its snippet,
  or on Exa and Tavily the page text it came with; URLs the model suggests
  after a failed search are still read (see
  [When search fails](#when-search-fails)). Unsupported
  or refused pages retain their search snippets. Firecrawl is given 60 seconds per page, and the request gives
  up at 70 whatever `model_call_timeout` says: a page it cannot fetch in
  that time falls back to its search snippet, like any failed scrape. Each source is labelled by how it was obtained: `✓ fetched`,
  `! snippet only` (with the reason: `noservice` when no scraper is
  configured, `empty` when the scraper returned a blank page, or the HTTP
  status), `✗ dropped`.
  - `auto` reads the public instance list from
    [searx.space](https://searx.space/), keeps the reachable, analytics-free
    instances with a search success rate, and tries the best ten in turn.
    The list is only candidates: searx.space's checker is whitelisted by most
    instances' limiters, so an instance proves itself by answering a real
    query, and the one that answered is asked first next time. Public
    instances rarely enable SearXNG's JSON API, so they are read through
    their HTML result page. Successful discovery is cached for the run; a
    failed or cancelled discovery is retried by the next query; queries that
    ask while one discovery runs wait for it rather than starting their own,
    and share its outcome unless it was cancelled. Each query
    has a one-minute deadline across discovery and all instance/JSON/HTML
    attempts (or an earlier caller deadline); each request is still capped
    at 30 seconds.
    When every public instance refuses with a challenge, a block or a limit,
    the run says once what to do instead (a local SearXNG, or Exa/Tavily).
  - A URL, or a comma-separated list of URLs, pins your own instances. JSON is
    asked for first; an instance that refuses it is read through HTML.
  - With more than one instance (`auto`, or a list), one that fails a query
    is not asked again for a while: ten minutes after a challenge, a `403`
    or no answer at its address, two minutes after a rate limit, timeout or
    other error. One that answers with no results and its upstream engines
    down (a suspended or CAPTCHA'd Google, say) does not rest: it answered,
    and the next query asks it again. A query whose every instance is
    resting fails at once instead of waiting through each. A single
    instance never rests. When a whole pool fails, the error counts the
    failures by kind (`all 10 public SearXNG instances failed: 9 challenged, 1 timed out`).
    Once a query finds every instance resting, its sub-agent sends no more
    queries and the follow-up round is skipped, since none of them would ask
    anything. An instance whose answer was all off-topic rests two minutes
    too, and each search's line names the instance that answered
    (`searxng 10 results from baresearch.org`).
  - A search refused, or answered with nothing on the subject, gave the run
    nothing. When those outnumber the searches that gave something, a run
    with fewer than three sources stops before the analysis, and one with
    more is delivered marked incomplete.
  - A search that every instance refuses fails with its reason —
    `rate-limited`, `challenge`, `blocked`, `unreachable` (nothing answers at
    the address), `unauthorized` or `quota` (a hosted engine's key) or
    `unavailable` — on the event and in the error. The model then suggests
    URLs to fetch instead ([When search fails](#when-search-fails)),
    and the error stands when none of them loads. It is never replaced by
    the model inventing findings, and a run whose every search failed stops
    before analysing nothing.
- **No web search** — `searxng_url: off` or `search_engine: off`. The model
  suggests up to three URLs per query, and each is fetched with
  the scraper, or the built-in reader when `scraper` is unset or `none`. A
  page that loads is a source like any search's (`✓ fetched`). A URL whose
  server answers `404` or `410` is dropped: the model misremembered or
  invented it. One that cannot be fetched for another reason (a timeout, a
  challenge, a PDF, no network) is kept as the model described it,
  labelled `~ unverified` and exported with that status, so a run with no
  network beyond the model still answers. When a search leaves such pages,
  the model is asked once for other pages with the same evidence (an open
  copy, or an article reporting it), and those that load are read ahead of
  the unverified ones. A site that refused the reader (`401`, `403`, `429`,
  `451` or a bot check) is named to every later suggestion as one to
  prefer other sites to. When no source was fetched, the fact-check says so: with no
  retrieved page to check an answer against, it runs as a self-consistency
  pass ("Checking self-consistency (no page was retrieved)") and the report
  presents its claims as unverified recollection. When a run holds both
  kinds, every prompt marks each unfetched finding `[never fetched]` and the
  phase line says how many there are.

### When search fails

A configured search that fails (refused, rate-limited, unreachable, out of
credit) or answers with nothing on the subject is followed by one more
model call: the model suggests up to three URLs that would
answer the query, on the run's `--domains` sites when it has some, and
they are fetched as a search's results are, within the same budget and
skipping pages the run already has. The activity log says so, under the
topic (`searxng unreachable · model suggesting URLs to fetch`, then
`model suggested 3 URLs`). Each request lists the pages the model already
suggested in the run: one may be named again when it is among the best for
the topic (it is not fetched again, and its excerpt then covers this topic
too), but most must be pages not on the list, other pages on the same sites
included. Asked for each topic alone, the model suggested the same
best-known page and nothing else for every one, and no topic after the
first added evidence. Only a page that loads is kept; a
URL that does not is shown `✗ dropped`, and nothing the model wrote about
a page is evidence. When none loads, the search counts as failed, as it
did before. The URLs are fetched with the scraper, or the built-in reader
when `scraper` is `none` (a suggested URL has no snippet to fall back on),
in Go: nothing needs installing, `curl` included.
A missing API key is an error that says where to get one. It used to fall
back to a stub assistant with a warning, which produced a complete-looking
run that had researched nothing.

### Public search instances

With `auto`, every query and every result goes through a SearXNG instance run
by a third party you did not pick, and that party's rate limits and retention
apply. Public instances are donated capacity: queries use the same
`Concurrency` bound as any run, carry an honest `User-Agent`, and move to the
next instance on a refusal rather than retrying the one that refused. Set
`searxng_url` to your own instance to keep queries local.

DuckDuckGo is deliberately not a backend. Its HTML endpoints answered every
request from here with a `202` bot challenge and no results (September
2026), and the Go client for it (`duckduckgogo`) fails on that `202` and
pulls in goquery for one selector. A DuckDuckGo backend would need a
challenge-aware transport and should never be the default.

## Scraping trust boundary

In web-search mode the scraper is handed URLs that came from search results —
and in LLM-search mode, from the model — so they are outside input to a
server-side fetcher that runs inside your network. Only `http`/`https`
targets are scraped, and targets that name the fetcher's own host, a private
or link-local address, or the cloud metadata service are refused before any
request is made. A search result with such an address, or with no host at all
(`http:///…`), is left out before the search's pages are chosen: it is not
read, cited or listed, and its snippet is not used.

The built-in reader also validates resolved addresses on each connection
and every redirect target. A public URL it refuses there is reported with a
`blocked` code, and its search snippet, if it has one, is kept. For external services, hostnames are resolved
by the scraper itself, not here, so a name that
resolves into private space is not caught by this check: run a self-hosted
Firecrawl where you would run any other service that fetches arbitrary URLs,
not somewhere it can reach admin interfaces. Likewise, when an external
scraper reads a page (a search result, a URL the model named, or a
`--revisit` fallback), redirect hops happen on the scraper's infrastructure
and cannot be blocked before they are requested. `drsh` validates the final
URL the scraper reports: when that is a private address, or off the
`--domains` list when there is one, the scraped text is discarded. A search
result keeps its snippet, with the code `blocked` or `off_scope`. This relies
on the scraper to report the final URL accurately; a page reported without
one is read as the page asked for.

Built-in PDF parsing runs in-process on the bytes the built-in reader
downloaded under these checks (20 MiB cap, 50 pages, 30s timeout, panic
recovery) and never makes network requests of its own. LiteParse
(`liteparse_path`) is likewise not a fetcher: the built-in reader downloads
the PDF under these checks and hands `lit` the bytes on its standard input,
so `lit` reads untrusted files but never reaches the network on a URL's
behalf. A malformed PDF is stopped by `liteparse_timeout`; `lit` runs with
your user's rights and no memory limit of its own.
