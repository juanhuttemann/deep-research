# Configuration

## What `drsh setup` writes

[`drsh setup`](usage.md#setup) configures drsh. It writes to the config
directory:

| File | Holds | Written by |
| ---- | ----- | ---------- |
| `auth.json` | API keys: the model provider's, Exa's, Tavily's, Brave's, a protected degoog's and hosted Firecrawl's | `setup`, `login` |
| `model.json` | provider, endpoint and model; no secrets | `setup`, `setup model`, `login`, `model` |
| `config.yaml` | everything else; setup changes only `model_fallback`, `search_engine`, `search_fallback`, `searxng_url`, `degoog_url`, `openserp_url`, `scraper` and `firecrawl_url` | `setup model`, `setup search`, `setup scraper`, `init` (`init --docker` writes local SearXNG here), you |
| `.env` | environment variables, read at start; `serve` rereads it for each run and question | you (`init` writes a template) |

## Precedence

Highest first: environment variables, then `model.json` (what `drsh login`
picked), then `config.yaml`, then built-in defaults. `setup` and
`init --docker` warn when an environment variable overrides a choice.
[`drsh config`](usage.md#config) prints what all of this comes to, and which
variables override what.

API keys differ: a key stored by `setup` or `login` wins, then the
environment (`OPENAI_API_KEY`, `ANTHROPIC_API_KEY`, `EXA_API_KEY`,
`TAVILY_API_KEY`, `BRAVE_API_KEY`, `DEGOOG_API_KEY`, `FIRECRAWL_API_KEY`), then `config.yaml`.

The config directory is `$DEEP_RESEARCH_CONFIG_DIR`, else
`~/.config/deep-research/` (`%AppData%\deep-research` on Windows,
`~/Library/Application Support/deep-research` on macOS). `config.yaml` and
`.env` are read only from there; the `.env` cannot name another directory.
Any other `config/config.yaml` or `.env` in the working directory is never read:
when one holds deep-research settings, runs warn and `doctor` names it, except
for the `config/config.yaml` of a checkout of drsh's own source, which holds the
built-in defaults. New `.env` files are created `0600` on Unix.

## Stored keys (`drsh login`)

`drsh setup`, `drsh login` and `drsh model` store a key when the provider
needs one; `drsh logout` removes one ([usage](usage.md#login-model-logout)).

- `auth.json` holds one key per provider with the endpoint it was entered
  for, plus `service:exa`, `service:tavily`, `service:brave`,
  `service:degoog` and `service:firecrawl`. It is `0600` in a `0700` directory; a group- or
  world-readable file loads with a warning.
- `model.json` holds provider, transport, endpoint and model, `keyless` for an
  Ollama picked without a key, and the last ten picks under `recent` (offered
  by `/model` and the serve page).

A key goes only to its own endpoint. A stored key goes where it was entered
for: with `OPENAI_BASE_URL` pointed elsewhere, `OPENAI_API_KEY` applies
instead. An environment or `config.yaml` key goes to the endpoint they name
(OpenRouter by default), never to another provider picked in `login`. Ollama
runs without a key, unless one is stored or set for its address. A
hosted Firecrawl key is not sent to another `FIRECRAWL_URL`. Once setup moves
degoog to another address, `DEGOOG_API_KEY` stays with the old one
([services.md](services.md)); `auth.json` records which that is.

A key starting with `!` is a command that prints the key (a password manager
or keychain). It gets 10 seconds; its output is reused for five minutes, or
until a `.env` edit changes a variable it sees:

```json
{"openrouter": {"type": "api_key", "key": "!pass show openrouter", "base_url": "https://openrouter.ai/api/v1"}}
```

Providers come from [Catwalk](https://github.com/charmbracelet/catwalk)'s
catalog, limited to OpenAI, OpenRouter and OpenAI-compatible ones, and
Anthropic and Anthropic-compatible ones (Kimi, MiniMax), plus built-in
OpenAI-compatible entries for NVIDIA NIM (`nvidia`) and Google AI Studio
(`google-ai-studio`), the Claude subscription through Claude Code, a local
Ollama, and a custom OpenAI-compatible endpoint (vLLM, LM Studio, llama.cpp).
The last two list their models from `/models`. `login` refreshes
the built-in copy when online. Only the Claude subscription entry (or
`provider: claude` without login) bills a Claude plan; Anthropic, Kimi and
MiniMax use the key.

## Environment variables (CI and one-off overrides)

Each setting has an environment variable, from the shell or the config
directory's `.env`, that wins over setup: use it for CI or one run
(`OPENAI_MODEL=x drsh -p ...`). One left set by mistake overrides later
setup choices. A `DEEP_RESEARCH_<KEY>` that holds only spaces hides the search
setting saved in `config.yaml`, so a run uses the default; `setup` and
`init --docker` warn about that too.

| Env var | Meaning | Default |
| ------- | ------- | ------- |
| `OPENAI_API_KEY` | LLM API key when none is stored; free at <https://openrouter.ai/keys> | — (required) |
| `OPENAI_BASE_URL` | LLM endpoint (any OpenAI-compatible API) | `https://openrouter.ai/api/v1` |
| `OPENAI_MODEL` | model | `openrouter/free` |
| `DEEP_RESEARCH_MODEL_FALLBACK` | [backup OpenAI-compatible providers](#falling-back-to-another-model-provider), comma-separated (`provider` or `provider:model`), tried when the primary fails; `off` disables | none |
| `DEEP_RESEARCH_MODEL_<PHASE>` | [a model for one phase](#a-model-for-one-phase), such as `DEEP_RESEARCH_MODEL_FACT_CHECK`: `provider` or `provider:model` | the main model |
| `DEEP_RESEARCH_HARNESS` | set by a host program that answers drsh's model calls locally (the Pi extension sets `Pi`); reports name the model `Pi <id> (<provider>)`. Not for drsh alone | — |
| `DEEP_RESEARCH_HARNESS_COSTS` | `true` when the harness returns what each call cost, in US dollars, as `usage.cost`: the run's cost and `max_cost_usd` then count it. Ignored without `DEEP_RESEARCH_HARNESS`. Not for drsh alone | `false` |
| `DEEP_RESEARCH_UPSTREAM_ENDPOINT`, `DEEP_RESEARCH_UPSTREAM_TRANSPORT` | the harness's stable upstream endpoint and transport (`baseUrl` and `api` in Pi), used to key the cached vision probe independently of the loopback bridge port. Not for drsh alone | — |
| `SEARXNG_URL` | one URL, a comma-separated list, `auto` (public instances) or `off` | `auto` |
| `DEGOOG_URL` | the address of your [degoog](services.md#using-degoog-instead-of-searxng), used with `search_engine: degoog` | — |
| `DEGOOG_API_KEY` | its API key, only when it protects its search routes and none is stored | — |
| `OPENSERP_URL` | the address of your [OpenSERP](services.md#using-openserp-instead-of-searxng), used with `search_engine: openserp` | — |
| `DEEP_RESEARCH_OPENSERP_ENGINES` | the order its engines are asked in, comma-separated; there is no `OPENSERP_ENGINES` | `duckduckgo,google` |
| `FIRECRAWL_URL` | Firecrawl instance; a trailing slash is ignored | — (built-in reader) |
| `FIRECRAWL_API_KEY` | hosted Firecrawl token when none is stored | — |
| `DEEP_RESEARCH_SEARCH_ENGINE` | `searxng`, `degoog`, `openserp`, `exa`, `tavily`, `brave` or `off` | `searxng` |
| `DEEP_RESEARCH_SEARCH_FALLBACK` | [other engines to ask](#falling-back-to-another-engine), in order and comma-separated, when that one fails; `off` disables automatic fallback | public `degoog` on public SearXNG; else none |
| `DEEP_RESEARCH_SCRAPER` | `direct`, `firecrawl`, `exa`, `tavily` or `none` | `firecrawl` with `FIRECRAWL_URL`; none on Exa and Tavily; else `direct` |
| `EXA_API_KEY` | [Exa](https://exa.ai) key | — |
| `TAVILY_API_KEY` | [Tavily](https://tavily.com) key | — |
| `BRAVE_API_KEY` | [Brave Search API](https://brave.com/search/api/) key | — |

Each also works in `config.yaml` as the lower-case key (`openai_base_url`,
`openai_model`, `model_fallback`, `harness`, `searxng_url`, `firecrawl_url`,
`firecrawl_api_key`, `search_engine`, `search_fallback`, `scraper`, `exa_api_key`,
`tavily_api_key`, `brave_api_key`, `degoog_url`, `degoog_api_key`,
`openserp_url`, `openserp_engines`,
`liteparse_path`); keep keys in
`auth.json` or `.env` instead. The legacy `OPENROUTER_API_KEY`,
`OPENROUTER_BASE_URL` and `OPENROUTER_MODEL` are still read as a fallback.
Self-hosting SearXNG, degoog, OpenSERP and Firecrawl: [services.md](services.md).

### Built-in page extraction

`scraper: direct`, the default when `scraper` and `firecrawl_url` are unset,
reads public HTML, plain text and text-based PDFs with no service or key.
`DEEP_RESEARCH_SCRAPER=direct` overrides a saved `scraper: none` (snippets
only). It converts the page's `main` or `article` to Markdown
([html-to-markdown](https://github.com/JohannesKaufmann/html-to-markdown)),
drops navigation, forms and scripts, writes struck text as
`[Superseded text: …]`, checks addresses on connect and redirect, and caps
size and time. It runs no JavaScript itself (a local browser can: see
[below](#script-built-pages-a-local-browser)). For a page that is only a
script shell, it tries `aria-hidden` text (where GitHub shows code, without
indentation), then the data the page carries for its scripts: JSON-LD (an
article's headline, description and body) and Next.js (`__NEXT_DATA__`) or
Nuxt (`__NUXT_DATA__`, `window.__NUXT__`) page data, keeping only sentences.
That reading can be thinner than the page, so on `--revisit` and followed
links a configured Firecrawl, Exa or Tavily reads such a page first. A page
with none of this counts as not read and keeps its search snippet, marked as
such.

### Reading a site politely: host limit and robots.txt

| Key | Default | Env override | Meaning |
| --- | ------- | ------------ | ------- |
| `respect_robots` | `false` | `DEEP_RESEARCH_RESPECT_ROBOTS` | check each site's `robots.txt` before reading a page |

The built-in reader fetches at most 2 pages at once from one host, whatever
the run's concurrency; other hosts are read beside it. A host that answers 429
gets no new request for the time its `Retry-After` asks, or 2 seconds, and at
most 5. The page that got the 429 is not asked for again. Waiting for a host
does not count against a page's read time. Every document a [local
browser](#script-built-pages-a-local-browser) is sent to counts against its
own host in the same way; there, only the wait before the browser starts is
free. None of this has a setting.

With `respect_robots: true`, each page and each redirect is checked against
the `robots.txt` of its site first:

- The group for `deep-research-agent` applies, else the one for `*`. The
  longest matching `Allow` or `Disallow` decides, with `*` and `$` understood.
- `Crawl-delay` spaces the requests to that host, up to 5 seconds apart.
- A disallowed page is not fetched, nor passed to another scraper. It keeps its
  search snippet, with the code `robots` in the `.json`.
- A `robots.txt` that is missing, answers with an error or takes over 5 seconds
  allows the page, as does one that redirects off the run's `--domains`. Waiting
  for the host's turn is not part of the 5 seconds. One that was read is kept
  for an hour, a failure for 5 minutes.

It is off by default: drsh reads the few pages a question needs, and some sites
disallow every automated reader. It covers what the built-in reader fetches:
`scraper: direct`, `--revisit`, followed links, PDFs downloaded for LiteParse,
the pages a [local browser](#script-built-pages-a-local-browser) opens (not
the scripts and data they load) and `drsh verify --live`. Firecrawl, Exa and
Tavily fetch pages themselves, under their own rules.

### Academic papers

| Key | Default | Env override | Meaning |
| --- | ------- | ------------ | ------- |
| `academic` | `auto` | `DEEP_RESEARCH_ACADEMIC` | search arXiv and PubMed too: `auto`, `on` or `off`; `--academic` for one run |
| `unpaywall_email` | empty | `UNPAYWALL_EMAIL`, `DEEP_RESEARCH_UNPAYWALL_EMAIL` | the address Unpaywall requires with each request; empty skips Unpaywall |

With papers on, a sub-topic's search also asks arXiv and PubMed, and a paper
found on the web is recognized by its address.

- `auto` does this for the sub-topics the planner marks as answered by papers,
  in the planning call every run makes, and for the searches that follow up on
  them. It stays off when the search engine is one you run yourself (SearXNG,
  degoog or OpenSERP at an address you set), so that queries go only where you
  sent them.
- `on` does it for every sub-topic, whatever the engine. Queries then go to
  arXiv and PubMed even with a search engine of your own.
- `off` never does. Neither do instant answers, nor runs with web search off.

Papers share the sub-topic's page budget with the web pages. The more relevant
goes first; at a tie, the one whose full text is free to read, then one with a
known ID, then the newer. A paper whose title and abstract mention none of the
sub-topic's terms is listed as off-topic and not fetched; a follow-up search
has no terms, so the words of its query stand in. A page whose address names no
paper is still taken for one when its metadata, or the DOI printed on it, says
which.

drsh reads the first of these that gives the paper's text: PubMed Central,
arXiv, an open copy Unpaywall knows, the page the web search found. If none
does, the abstract is kept. Each source that is a paper has a `paper` object in
the `.json`: `doi`, `arxiv_id`, `pmid`, `pmcid`, `published`, `first_author`
and `coverage`:

| `coverage` | Meaning |
| ---------- | ------- |
| `full_text` | the paper's text was read |
| `abstract_only` | only the abstract was; the source's `status` is `degraded` |
| `inaccessible` | neither was, for instance when the publisher's page shows only a citation and what access costs; the search result's excerpt is kept |

Papers that share a DOI, arXiv ID, PMID or PMCID are one source, and so are two
with the same title, first author and year. A preprint and its journal version
are therefore cited once, at the copy drsh read.

**Unpaywall** is asked for papers that have a DOI and no copy on arXiv or PubMed
Central, only when `unpaywall_email` is set. The address goes to Unpaywall and
nowhere else, and `drsh config` says only whether it is set.

With `--domains`, arXiv is asked only when `arxiv.org` is listed and PubMed only
when `pubmed.ncbi.nlm.nih.gov` or `pmc.ncbi.nlm.nih.gov` is (or a domain above
them), and an open copy is read only on a listed site.

None of the three needs a key. drsh asks arXiv once every 3 seconds and PubMed
at most 3 times a second, so a run with papers on takes a little longer.

### PDFs: built-in fallback and LiteParse

| Key | Default | Env override | Meaning |
| --- | ------- | ------------ | ------- |
| `liteparse_path` | empty (off) | `LITEPARSE_PATH`, `DEEP_RESEARCH_LITEPARSE_PATH` | LiteParse's `lit` command, on `PATH` or a full path |
| `liteparse_max_pages` | `50` | `DEEP_RESEARCH_LITEPARSE_MAX_PAGES` | most pages `lit` reads |
| `liteparse_timeout` | `60s` | `DEEP_RESEARCH_LITEPARSE_TIMEOUT` | time `lit` gets per PDF; needs a unit |

The built-in reader extracts text-based PDFs (`application/pdf`, or
`application/octet-stream` starting with `%PDF-`) in pure Go: up to 20 MiB,
50 pages and 30 seconds, tagged `direct-pdf/1`. With `liteparse_path` set,
it runs `lit parse - --format markdown --no-ocr --image-mode off` instead
(reader `liteparse`), which keeps tables and columns better and leaves
pictures out of the text; an installed `lit` is unused until this key names
it. Scanned, encrypted, malformed, oversized or
timed-out PDFs keep their snippets. When `lit` cannot be found or started (a
wrong path, or its Node version removed), the built-in parser reads the PDFs
instead and the run's log says so once.

With `scraper: firecrawl`, `exa` or `tavily`, a set `liteparse_path` also has
`lit` read the pages that scraper would be asked for whose URL path ends in
`.pdf`. The scraper reads every other page, and any such PDF whose direct
download or parse fails or, with one line in the run's log, when `lit` cannot
start.

In `--revisit` both parsers report `not_comparable` (`reader_unknown`).
`drsh doctor` names what reads PDFs, running `lit --version` when
`liteparse_path` is set;
`drsh doctor --only scraper` checks only what reads pages and PDFs, and
`drsh doctor --pdf URL` reads one PDF.
Installing it: [services.md](services.md#reading-pdfs-with-liteparse-optional).

### Script-built pages: a local browser

| Key | Default | Env override | Meaning |
| --- | ------- | ------------ | ------- |
| `browser_path` | empty (off) | `DEEP_RESEARCH_BROWSER_PATH` | a Chromium-family browser (Chrome, Chromium, Edge), on `PATH` or a full path |

With `browser_path` set, the built-in reader renders an HTML page whose
markup and page data hold no text in that browser, headless, with a fresh
profile per page, within the page's read time (20s at most). drsh makes
every request the page makes itself, to public addresses only, and refuses
the browser's own background requests; under `--domains` every navigation,
frames included, is held to the list. WebSockets, WebRTC and shared and
service workers are removed. A browser whose policy sets its proxy or turns
preloading on is not used. Pages read this way carry the reader `browser/1`,
which `--revisit` reports `not_comparable`. A browser that is missing, won't
start or never settles leaves the page to its snippet, with the reason in
the log. An installed browser is unused until this key names it; then
`drsh doctor` checks it on a `browser` line, as does the quicker
`drsh doctor --only scraper`. Details:
[services.md](services.md#rendering-script-built-pages-with-a-local-browser-optional).

### Hosted search: Exa, Tavily and Brave

`search_engine: exa` or `tavily` returns each result's page text with it
(Exa `contents.text`, Tavily `include_raw_content`), so no scraper is
needed. `scraper: exa` or `tavily` uses their extract endpoints
(`/contents`, `/extract`) behind any engine.

The engine is never inferred from an exported key, and every query spends
that company's credit (December 2026: Exa $0.007 per search, $0.001 per
extracted page; Tavily one $0.008 credit per basic search and per five
extracted pages). A run counts it: see
[Your own prices](#your-own-prices). A missing key fails at start; a rejected key or used-up credit is
`unauthorized` or `quota`, with no fallback to SearXNG.

`search_engine: brave` returns snippets only, so the scraper reads the pages
as behind SearXNG; there is no `scraper: brave`. Its 600-character query
limit splits a long `site:` list into several billed searches. Per-second
refusals are `rate-limited`, the monthly quota `quota`. As of December 2026
it bills $5 per 1,000 searches with $5 free a month; a Free-plan key allowed
one search a second, which a run's parallel searches hit at once.

### degoog

`search_engine: degoog` searches through your own
[degoog](https://github.com/degoog-org/degoog) at `degoog_url` (one address, or
`auto` to discover public instances from degoog's registry).
It asks several web engines at once and returns snippets, so the scraper reads
the pages; there is no `scraper: degoog`. `degoog_api_key` is sent as a
`Bearer` token, and only when set. An engine that degoog reports as refused
fails a search only when no other engine found anything, and does not lower
how many searches drsh makes at once; a `429` from degoog itself does.
How to run it: [services.md](services.md#using-degoog-instead-of-searxng).

### OpenSERP

`search_engine: openserp` searches through your own
[OpenSERP](https://github.com/karust/openserp) at `openserp_url`, one address.
It returns snippets, so the scraper reads the pages; there is no
`scraper: openserp`, and it takes no key. `openserp_engines` is the order its
engines are asked in, `duckduckgo,google` by default. The next one is asked
when the one before is refused or finds nothing, or finds only what is dropped:
ads, `google.com/goto` links and, with `--domains`, pages on other sites. When none has a result the search
fails, naming each engine. A CAPTCHA or a block does not lower how many
searches drsh makes at once. One request may take 95 seconds.
How to run it: [services.md](services.md#using-openserp-instead-of-searxng).

### The default model

`openrouter/free` is OpenRouter's free tier: no cost, and runs are not
reproducible model for model. Against `openrouter.ai`, drsh discovers
OpenRouter's live zero-priced large-context `:free` models from `/models`,
promotes models that answer cleanly, rests models that return upstream rate
limits (`429`), errors, empty replies, timeouts, repetition loops or output
cutoffs, and falls back to `openrouter/free` itself if every candidate is
resting (never to a paid model). Artifacts record `model`, `provider` (the
endpoint host, none for loopback; under a harness, the model's first segment,
plus `harness`) and `served_by`, the models that answered.

Free models are capped at 20 requests a minute and 50 a day, or 1,000 a day
after buying 10 credits
([OpenRouter's limits docs](https://openrouter.ai/docs/api_reference/limits),
checked December 2026). The planned steps of a run with web search, including
every recheck and one repair pass, take at most 17 requests in quick and
standard (about 2 to 3 runs a day at the 50-request cap) and 19 in deep, up to
8 at once in the fact-check. Each failed search adds one (the model then
suggests pages): up to 9 in quick, 11 in standard and 17 in deep. Without web
search the model suggests every page, and a run takes at most 35 in quick, 39
in standard and 53 in deep. The deep figures include the 2 requests and 2
searches of [`resolve_conflicts`](#searches-that-settle-contradictions), which
`on` adds to quick and standard too and `off` takes away.
[`fact_check_max_calls`](#fewer-fact-check-calls) lowers these figures by up to 5, and
`models.recheck` adds 1. Retries,
[report images](usage.md#report-images) and more sub-topics than the depth
plans add to these. An instant run takes 1, or 2 if its search fails. `drsh doctor`
shows the figure for your setup and an OpenRouter key's usage and free
requests left. A per-minute 429 waits for `Retry-After` (or switches immediately if a ready
`model_fallback` is configured); the daily cap (`free-models-per-day`) fails at
once unless `model_fallback` is set.
Error messages leave out URL userinfo.

### A model for one phase

`models.<phase>` gives a phase of the run a model of its own: a cheap one to
plan, or another provider's to check what the main model wrote.

```yaml
models:
  plan: openrouter:openrouter/free
  fact_check: google-ai-studio:gemini-3.5-flash
  recheck: nvidia
```

| Phase | Its calls |
| ----- | --------- |
| `plan` | the planner and its refinements |
| `clarify` | the clarifying questions |
| `search` | pages the model suggests when a search fails or web search is off |
| `follow_up` | the follow-up questions |
| `analyze` | the analysis, and the repair of blocked conclusions |
| `fact_check` | every fact-check call, the quote and premise re-checks and the check of repaired conclusions |
| `recheck` | [a second opinion on contradictions](#a-second-opinion-on-contradictions), made only when this is set |
| `summarize` | the report, and `drsh reshape` |
| `answer` | the answer of an instant run |

The environment form is `DEEP_RESEARCH_MODEL_FACT_CHECK` and so on
(`DEEP_RESEARCH_MODELS_FACT_CHECK` is read too, after it). A value is one
`provider` or `provider:model`, as in
[`model_fallback`](#falling-back-to-another-model-provider), `ollama:<model>`
and `custom:<model>` included, and its key is stored the same way, with
`drsh login --keep-model`. Each key goes only to its own provider. A model name
without a provider, a phase not listed above or a provider with no stored key
stops the run before any call. Phases left out use the main model.

When a phase's model fails, its calls go to the `model_fallback` entries in
order, never to the main model: a checker set apart from the writer is not
quietly replaced by it. With no backups the phase fails as it would on a
failing main model.

`drsh config` lists the phase models and where their keys come from, and
`drsh doctor --only model` checks each. The run names the model on each
call's lines, and the `.json` lists the models of each stage. Limits:

- With `provider: claude`, or for a phase set to a Claude provider, the
  setting is refused.
- Questions about a finished run and image checks use the main model.
- The report's **Model** line and the `.json`'s `model` name the main model, even
  when `summarize` has its own; each stage's `models` says what was used.
- Each phase model keeps its `reasoning_effort.<phase>`; `recheck` uses
  `fact_check`'s.
- `max_cost_usd` counts each call at its own model's price. The run names the
  providers with no known price before any call.
- They are set here and in the environment only, not in `drsh setup`, by a
  flag or in `drsh serve`.

#### A second opinion on contradictions

With `models.recheck` set, the claims the fact-check found `contradicted` or
`disputed` are judged again in one more call, on that model. Its verdict
replaces the first, and `supported` stands only if code finds its quotes in the
pages. If the call fails or leaves a claim out, the claim becomes
`insufficient`, with `recheck_failed` and the first verdict in its reason. An
empty answer is not asked for again, so use a server that streams its answers.
No call is made when nothing was contradicted. Figures computed in code are not
re-checked. Name the main model to have it judge twice.

#### Searches that settle contradictions

When the fact-check finds claims `contradicted` or `disputed`,
`resolve_conflicts` (`DEEP_RESEARCH_RESOLVE_CONFLICTS`, `--resolve-conflicts`)
has drsh look for what would settle them, once per run. One call names up to 2
searches, each reading up to 3 pages, and one more judges those claims again
against the old pages and the new ones.

- `auto`, the default, does this in deep mode with follow-ups on. `on` does it
  at every checked depth, follow-ups or not. `off` never does. Instant answers
  have no fact-check, so never.
- `models.recheck`, when set, judges the claims again; otherwise the
  fact-check's model does. If the call fails, gives no verdict or quotes words
  the pages don't contain, the earlier verdict stands.
- It is skipped, with a line saying why, when search is refusing queries or
  its server cannot be reached, or when less than 25% of `max_tokens`,
  `max_cost_usd` or `run_timeout` is left. The 25% is not a setting.
- Claims settled by arithmetic, and claims that only lack a source, don't
  start it.

[`drsh audit`](usage.md#audit) shows each claim's status before and after, with
the searches made for it.

#### Fewer fact-check calls

`fact_check_max_calls` (3 to 8) caps the calls the fact-check is split into,
for a provider with a daily request cap. Each call then judges more claims and
reads more of their pages, so it takes longer. One call stays with the
cross-source contradiction sweep. The re-checks, `models.recheck` and the
check of repaired conclusions come on top.

### Falling back to another model provider

`model_fallback` (or `DEEP_RESEARCH_MODEL_FALLBACK`) lists backup
OpenAI-compatible providers to try, in order, when the primary provider hits a
daily request cap, auth/billing/missing-model error (`401`/`402`/`403`/`404`),
rate limit (`429`), request timeout (`408`), server outage (`500`/`502`/`503`/`504`),
stream error, timeout, unreachable host, repetition loop or output cut-off.
Unset (or `off`), no backup provider is ever called.

Each entry is a catalog provider ID (using that provider's default model) or
`provider:model`:

```yaml
model_fallback:
  - nvidia
  - google-ai-studio:gemini-3.5-flash
```

Store each backup provider's key once with `drsh login --keep-model` (picking
`nvidia` for a free key from <https://build.nvidia.com> or `google-ai-studio`
for a free key from <https://aistudio.google.com/apikey>, or scripted with
`echo "$KEY" | drsh login --provider nvidia --key-stdin --keep-model`). With
`--keep-model` your primary model stays selected; without it, `drsh login`
switches to the backup. A local `ollama:<model>` needs no key. Then
`drsh setup model` lists the providers with a key after the model, to pick and
order with Space, and `m` there chooses another model of one; it checks them
before saving. In a script, `drsh setup model --fallback nvidia,google-ai-studio`
makes the same check of each backup's server, key and model, and writes the
list to `config.yaml` only if all pass; `--no-check` saves it without asking
them, and `--fallback off` turns backups off. Every key
stays bound to its own endpoint and is never sent to another provider, and
fallback requests never forward primary custom headers or organization/project
headers. When a provider fails, drsh rests it (2 minutes for rate limits,
408/5xx, timeouts and stream errors; 15 minutes for unreachable hosts,
repetition loops, stream ceilings and output cut-offs; 24 hours for daily
limits and 401/402/403/404) so the rest of the run moves straight to the
working backup. `drsh doctor --only model` checks every backup's endpoint, key
and, on a local server, model before a run needs it
([its lines](usage.md#the-model-fallback-lines)). `model_fallback` applies to OpenAI-compatible primary providers
(`provider: openai`); set `DEEP_RESEARCH_MODEL_FALLBACK=off` for a run on
`provider: claude`.

`max_cost_usd` does not count calls answered by a backup with no known price,
such as a local `ollama` model; it still counts those of a main model that has a
price, and the run then names that backup before any call. Set `max_tokens` too, which counts both.

#### A custom endpoint as a backup

`custom:<model>` is a model on your own OpenAI-compatible server (vLLM, LM
Studio, llama.cpp); the model is required. The entry holds no address: it is the
one the `custom` key was stored for (an empty key for a server that takes none):

```bash
echo "" | drsh login --provider custom --base-url http://localhost:8000/v1 --model qwen --key-stdin --keep-model
drsh setup model --fallback custom:qwen
```

With no `custom` key stored, it is the address of the key in the environment or
`config.yaml` (`OPENAI_BASE_URL` with `OPENAI_API_KEY`), unless that is a catalog
provider's. There is one `custom` key: storing one for another address, as
picking another custom endpoint as the model does, moves the backup there too.

### Claude

`provider: claude` (or `DEEP_RESEARCH_PROVIDER=claude`) runs on Claude, one
of two ways:

1. **Your Claude subscription, through Claude Code**, when `claude` is on
   `PATH` and signed in to claude.ai. Each call runs `claude -p` with no
   tools and none of your CLAUDE.md, hooks, MCP servers or plugins
   (`--safe-mode`), and counts against the plan; a deep run uses a lot.
   drsh never reads the sign-in's credentials.
2. **`ANTHROPIC_API_KEY`, through the Messages API**, when Claude Code is
   missing, signed out or on API billing. An `anthropic_base_url` other than
   `api.anthropic.com` (Kimi, MiniMax, a gateway) goes this way too when no
   model was picked in `login` or `setup`, or when there is a key for it.

With both, hitting the plan's usage limit switches the rest of the run to
the key. `ask` and the page's follow-up questions always need the key.
Opus can think silently for over two minutes, which the default
`model_call_timeout` of `120s` cuts off and retries (still billed on a
plan): set `model_call_timeout: 300s`.

| Key | Env var | Default |
| --- | ------- | ------- |
| `provider` | `DEEP_RESEARCH_PROVIDER` | `openai`; `claude` is the other, anything else is an error |
| `claude_model` | `DEEP_RESEARCH_CLAUDE_MODEL` | `claude-opus-5-5` |
| `anthropic_api_key` | `ANTHROPIC_API_KEY` | — |
| `anthropic_base_url` | `ANTHROPIC_BASE_URL` | `https://api.anthropic.com` |

There is no `ANTHROPIC_MODEL` (Claude Code reads that name). `ANTHROPIC_*`
variables are removed from `claude -p`'s environment, so it never bills the
key. On the API, phases stream with 64000 output tokens and adaptive
thinking (16000 for questions). Supported models on `api.anthropic.com` use
the server-side fallback beta for classifier refusals; a refusal that still
comes back fails the phase as "declined". Models older than 4.6 drop
adaptive thinking automatically.

## `config.yaml` keys

Every key can also be set as `DEEP_RESEARCH_<KEY>`
(`DEEP_RESEARCH_SOURCES_PER_TOPIC=9`, `DEEP_RESEARCH_CONCURRENCY=6`), which
wins over the file. If the file seems ignored, `drsh config` lists the
variables that replace its values.

| Key | Default | Meaning |
| --- | ------- | ------- |
| `data_file` | `~/.deep-research/research.jsonl` | append-only run history |
| `model_call_timeout` | `120s` | how long a streaming model call may send nothing; an attempt stops at five times this and is not retried (twice this on `openrouter/free`, which fails over to another free model), unless it is a call to a local server that never started ([Local models](local-models.md#common-problems)) |
| `model_call_retries` | `2` | extra attempts for a failed call, each with double the timeout; not for 401s, and 429s don't count ([Rate limits](#rate-limits)). A local server that sends nothing at all is asked only once more, or not at all with `0` ([Local models](local-models.md#common-problems)) |
| `run_timeout` | `30m` | the whole run, its end [kept for the report](usage.md#spending-caps). Durations need a unit (`1800s`); a bare number is refused |
| `sources_per_topic` | `0` | sources per sub-agent; `0` lets `--mode` decide. Old name `max_depth` (`DEEP_RESEARCH_MAX_DEPTH`) still works |
| `sub_topics` | `0` | sub-topics per plan: `0` lets the planner choose up to the tier's count (3, 4, 6); 1–8 fixes it |
| `follow_ups` | `true` | run the follow-up round |
| `resolve_conflicts` | `auto` | search once more for what would settle contradicted claims: `auto` (deep, with follow-ups on), `on` (every checked depth) or `off` ([below](#searches-that-settle-contradictions)) |
| `academic` | `auto` | [search arXiv and PubMed for papers](#academic-papers): `auto` (the sub-topics papers answer, unless you run the search engine), `on` or `off` |
| `unpaywall_email` | empty | [the address sent to Unpaywall](#academic-papers), to find open copies of papers |
| `report_format` | `standard` | `standard`, `brief`, `detailed` or `table` |
| `report_words` | `0` | target words, at most 6000; `0` leaves it to the format |
| `report_pages` | `0` | target PDF pages including citations, 1–20; `0` leaves it to the format or `report_words`. Setting both `report_words` and `report_pages` refuses to load ([Report length in pages](usage.md#report-length-in-pages)) |
| `report_tables` | `auto` | `auto`, `none`, `some` or `many` |
| `report_images` | `off` | `on` includes up to four licensed, visually verified Commons images in checked research reports, fewer with a short `report_pages`; requires a vision-capable API model |
| `clarify` | `auto` | ask clarifying questions when needed (`auto`) or never (`off`) |
| `concurrency` | `3` | most searches at once, and the ceiling for per-run `--concurrency`; below 3 it also caps model calls (otherwise up to 8). Old name `parallelism` (`DEEP_RESEARCH_PARALLELISM`) still works |
| `models.<phase>` | the main model | [a model for one phase](#a-model-for-one-phase) (`DEEP_RESEARCH_MODEL_<PHASE>`) |
| `fact_check_max_calls` | `0` (up to 8) | [most calls the fact-check is split into](#fewer-fact-check-calls), 3 to 8 |
| `update_check` | `true` | daily check for a newer release ([usage](usage.md#the-is-available-line)) |
| `fullscreen` | `true` | a bare `drsh` uses the alternate screen (`DEEP_RESEARCH_FULLSCREEN`; [A bare `drsh`](usage.md#a-bare-drsh)) |
| `live_runs` | `false` | a run started with `--jsonl` (the skill, Pi, a script) or by `drsh mcp` also copies its events to `~/.deep-research/live` for `drsh serve` to show, watch-only; read when serve starts. The Pi extension turns it on for its own runs whatever this says; `DEEP_RESEARCH_LIVE_RUNS=false` in the environment Pi starts in keeps it off (`DEEP_RESEARCH_LIVE_RUNS`; [Watching runs started elsewhere](usage.md#watching-runs-started-elsewhere)) |
| `pdf_font` | empty | font files (`.ttf`, `.otf`, `.ttc`) the PDF draws characters from that its bundled fonts lack, tried in order before the system's. A list, or one path; `DEEP_RESEARCH_PDF_FONT` joins paths with `:` (`;` on Windows); `~` is expanded. An unusable file or face (missing, CFF2 variable outlines) is reported and skipped ([Output and exports](usage.md#output-and-exports)) |
| `max_tokens` | `0` (no cap) | stop a run's model calls once it has used this many tokens and deliver what it gathered, marked incomplete. Earlier steps (clarify, `--plan-only`, the serve page's review, its vision probe included) count. Questions about a finished run are uncapped, except those asked through [`drsh mcp`](usage.md#mcp). `--max-tokens` or a start screen's own cap replaces it for a run ([Spending caps](usage.md#spending-caps)) |
| `max_cost_usd` | `0` (no cap) | the same cap in US dollars on the estimated cost, paid searches and page reads included ([prices](#your-own-prices); `1.5` or `$1.5`). On Pi's models it is the cost Pi reports. A model with no known price, or the Claude subscription, can't be held to it, and calls answered by a `model_fallback` backup or a `models.<phase>` model with no known price are not counted; the run says so before any call. `--max-cost-usd` |
| `model_pricing` | empty | [your own model prices](#your-own-prices) (`DEEP_RESEARCH_MODEL_PRICING`, as JSON) |
| `search_pricing` | the services' list prices | [what hosted searches and page reads cost](#your-own-prices) (`DEEP_RESEARCH_SEARCH_PRICING`, as JSON) |
| `browser_path` | off | [a local browser](#script-built-pages-a-local-browser) |
| `respect_robots` | `false` | [keep to each site's `robots.txt`](#reading-a-site-politely-host-limit-and-robotstxt) |
| `liteparse_path`, `liteparse_max_pages`, `liteparse_timeout` | off, `50`, `60s` | [PDFs](#pdfs-built-in-fallback-and-liteparse) |
| `reasoning_effort.<phase>` | see below | `default`, `none`, `minimal`, `low`, `medium`, `high`, `xhigh` or `max` |

Each image check in `drsh doctor` or on either start screen has its own
configured `max_tokens` and `max_cost_usd` limits. If a misread reaches
either limit, the check stops before the retry. The next run starts with
its full budget.

The run-shape keys are the defaults for the [run flags](usage.md#flags) of
the same meaning. Model and search keys are under
[Environment variables](#environment-variables-ci-and-one-off-overrides) and
[Claude](#claude). A value outside a key's choices fails the load.

### Your own prices

A run's cost, and so `max_cost_usd`, comes from two sets of prices.

`model_pricing` prices models the catalog does not list, or lists at another
price than you pay, in US dollars per million tokens:

```yaml
model_pricing:
  my-model: {input: 0.5, output: 2, cached_input: 0.05}
  openrouter:lab/model: {input: 1, output: 4}
```

- A name is a model ID, or `provider:model` with the provider's ID as
  `drsh login` lists it (`custom` for an address of your own). The one that
  names the provider wins. Upper and lower case are the same.
- `input` and `output` are required. Without `cached_input`, cached tokens are
  priced as input. A model with both at `0` shows no cost, as one with no
  known price.
- It replaces the catalog's price for the main model, `model_fallback` backups
  and `models.<phase>` models, at an endpoint a coding plan pays for too. It
  never prices calls the Claude subscription pays for, or replaces the costs
  that OpenCode Go or a harness (`harness_costs`) reports.

`search_pricing` is what the hosted search and page services charge, in US
dollars. The defaults are their list prices, checked December 2026. Name only
the rates to change; `0` leaves one out of the count:

| Service | per `search` | per `page` read |
| --- | --- | --- |
| `exa` | 0.007 | 0.001 |
| `tavily` | 0.008 | 0.0016 |
| `brave` | 0.005 | |
| `firecrawl` | | 0.002 |

Each request a service answers during a run counts, every part of a split
Brave query too. Firecrawl counts only when `firecrawl_url` is on
`firecrawl.dev`. The figure is an estimate: it knows nothing of free monthly
credit, of a plan's cheaper credits, or of Firecrawl's extra charge per PDF
page. `drsh doctor`'s checks are not counted.

In the environment both take the same map as JSON, which replaces the one in
`config.yaml`:

```bash
DEEP_RESEARCH_MODEL_PRICING='{"my-model": {"input": 0.5, "output": 2}}'
DEEP_RESEARCH_SEARCH_PRICING='{"brave": {"search": 0}}'
```

`drsh config` shows every rate in force and where it comes from. A negative
price, or one that is not a number, stops the load.

### Reasoning effort

```yaml
reasoning_effort:
  plan: low          # writes the search queries
  clarify: low       # asks what the question leaves open
  search: default    # only with no search engine
  follow_up: low     # picks follow-up queries
  analyze: default   # the claims and conclusions
  fact_check: default
  summarize: default # the report's prose
  answer: default    # an instant run's one call
  vision: low        # `--images on`: the image check and each picture's verdict
  chat: medium       # `ask` and the page's follow-up questions
```

`default` sends nothing and lets the provider decide (DeepSeek V4.1 Flash
reasons as at `high`, Claude Opus 5.5 at `medium`). Override one phase with
`DEEP_RESEARCH_REASONING_EFFORT_<PHASE>` (`PLAN`, `CLARIFY`, `SEARCH`,
`FOLLOW_UP`, `ANALYZE`, `FACT_CHECK`, `SUMMARIZE`, `ANSWER`, `VISION`, `CHAT`), as in
`DEEP_RESEARCH_REASONING_EFFORT_FACT_CHECK=medium drsh -p "…"`. `--effort`
caps all phases for one run (lighter ones stay lighter; `chat` is never
capped). In `serve`, the reviewed plan's effort cap applies to the vision
probe and its retry. The `analyze  <model> · effort …` lines, and the planning step's, show what was sent.

With a Pi model, the bridge uses the session's thinking level for
`default`. If session thinking is off, it starts from Pi's `medium` level.
Pi adjusts that choice to the research model's supported levels. Explicit
`none` keeps thinking off where the model allows it. Some models always
think, such as Gemini 3.1 Pro: for `none`, Pi is then asked for the model's
lowest level (`low` there), and the run's view and Pi's answer say which. The
effort line describes the request from drsh to the bridge, so it can still
show `none` or the provider's default; Pi's warning shows the level asked of
the model.

Some models in LM Studio can only turn thinking on or off, and LM Studio runs
them with it on at any level but `none`. When LM Studio (0.4.0 or later, on
your machine or local network) lists only on and off for the model, drsh sends
`none` for `low` and `minimal`, and the effort line says so. Plans, clarifying
questions and follow-up searches then run without thinking: set those phases to
`medium` to keep it on. `vision` is sent as configured.

OpenAI-compatible endpoints get `reasoning_effort`; Claude gets
`output_config.effort`, with `low` for `none` and `minimal`. On
`openrouter/free` against `openrouter.ai`, drsh sends OpenRouter's
`reasoning.max_tokens` cap instead — 4,096 for `default` and `medium`, 1,536
for `low`, and 1,024 for `minimal` (`high`, `xhigh`, `max` and `none` are sent
as configured) — and falls back without it on a model that refuses the field. Keep `vision` at
`low` or above: with thinking off (`none` or `--effort none`) some models
that can see misread the image check and the run stops. A level an
endpoint refuses (as Gemini refuses `none`) is dropped for the run. Calls
also send `max_completion_tokens` (64000 streamed, 16000 not); if refused (a
context window too small, or OpenRouter's 402 `weight_exceeds_budget`),
drsh retries with what fits or with no limit, and says so. On a local Ollama,
LM Studio or llama.cpp the limit is at most what the loaded model's context has
left after the prompt, see [local models](local-models.md#common-problems).

## Rate limits

drsh limits calls in flight to the model (up to 8) and to search (up to
`concurrency`). Each limit starts at its ceiling and drops on a **429** (or
Anthropic's **529**): by a quarter on a burst's first 429, then to the most
calls that were in flight without refusal at once, never below 1. After a
429 nothing new starts for `Retry-After` (else 2 seconds, at most a minute).
Refused calls requeue up to 8 times without using `model_call_retries`.
Successful calls raise the limit by one at a time. A website refusing a page,
OpenRouter's daily cap and a SearXNG whose upstream engines are blocked
don't count.

Each change is shown (`model calls: 6 at once, down from 8 (rate-limited;
pausing 2s)`) and sent as a `throttle` event ([usage](usage.md#events)). With
`search_fallback` each engine has its own limit, and the line names it
(`searxng searches: 2 at once, …`). So has each [phase model](#a-model-for-one-phase)
(`nvidia:z-ai/glm-5.3-flash calls: 2 at once, …`). arXiv, PubMed and Unpaywall
are each asked one request at a time, a fixed interval apart, so a 429 from one
only pauses it (`arxiv requests: 1 at once (rate-limited; pausing 10s)`). A
lowered limit is saved for the next run in `limits.json` in the user cache
directory (`~/.cache/deep-research/` on Linux, honouring `$XDG_CACHE_HOME`;
`~/Library/Caches/deep-research/` on macOS;
`%LocalAppData%\deep-research\` on Windows), keyed by endpoint, ignored after
24 hours. Delete it to reset.

## Agent prompts

Prompts are built in. To change one, create `agent.yaml` in the config
directory with `prompts_version: 1` and only the blocks you change, copied
from [`config/agent.yaml`](../config/agent.yaml); the rest stay built in.
`chat_instructions` steers `ask` and report edits, `answerer_instructions`
instant answers, `clarifier_instructions` the clarifying questions. A file
with another `prompts_version` warns, since its prompts may return JSON this
release can't read. Older releases' `init` wrote an `agent.yaml`; delete an
unedited one, or it hides newer prompts.

## Research modes

- **Web search** (`searxng_url`, `auto` by default, or `search_engine` set
  to `degoog`, `openserp`, `exa`, `tavily` or `brave`). Result pages are read by `scraper`, else
  Firecrawl when `firecrawl_url` is set, else nothing on Exa and Tavily,
  else the built-in reader. Firecrawl gets 60 seconds a page. Sources are
  labelled `✓ fetched`, `! snippet only` (with `noservice`, `empty` or the
  HTTP status) or `✗ dropped`.
  - `auto` tries the ten best public instances from
    [searx.space](https://searx.space/) through their HTML pages, asking
    first the last one that answered; a query gets a minute in all. A URL
    or comma-separated list pins your own instances (JSON first, then HTML).
  - In a pool, a failing instance rests ten minutes (challenge, `403`, no
    answer) or two (rate limit, timeout, off-topic answer). When all are
    resting, the query fails at once and its sub-agent stops searching.
  - A failed search names its reason: `rate-limited`, `challenge`,
    `blocked`, `unreachable`, `unauthorized`, `quota` or `unavailable`.
    When failed or off-topic searches outnumber useful ones, a run with
    fewer than three sources stops before the analysis, and one with more
    is marked incomplete.
- **No web search** (`searxng_url: off` or `search_engine: off`). The model
  suggests up to three URLs per query, which are fetched. A `404` or `410` is
  dropped; another failure keeps the model's description as
  `~ unverified`. With no page fetched, the fact-check only checks
  self-consistency, and the report says its claims are unverified; in a
  mixed run, unfetched findings are marked `[never fetched]`.

### Falling back to another engine

`search_fallback` names the engines to ask, in order, when `search_engine`
fails:

```yaml
search_engine: searxng
search_fallback: degoog,openserp
```

When `search_fallback` is unset and `search_engine` is public SearXNG
(`searxng_url: auto`), drsh falls back automatically to public
[degoog](https://github.com/degoog-org/degoog) instances if public SearXNG
refuses or times out; set `search_fallback: off` to disable that. For a
self-hosted engine, an unset `search_fallback` asks no other engine so private
queries never go to third-party public instances. Each engine named in
`search_fallback` needs its own address or key. One
without it, or an unknown name, stops the run before it starts. `searxng` and
`degoog` in the list need `searxng_url` or `degoog_url` set; write `auto`
there to use public instances.
With a fallback, a `searxng_url` without `http://` or `https://`, or an engine's
address with a `?` or `#` in it, also stops the run before it starts.
A hosted engine (`exa`, `tavily`, `brave`) gets your queries, and spends credit,
only if you name it.

- **Falls back:** when an engine is rate-limited, challenged, blocked,
  unreachable, too slow or out of credit, answers with an error, or has its own
  search engines refused.
- **Does not fall back:** on a search that finds nothing, which is an answer, or
  on a setting to fix: a rejected key, an address where another page or service
  answers (a bot challenge there does fall back), a degoog with no web engine,
  or an OpenSERP with none of `openserp_engines`. The search then fails with that
  message, and the model suggests no URLs in its place. Met while planning, it
  stops the run before the planner is asked.
- **Rest:** a failed engine is not asked again for ten minutes after a challenge,
  a block or no connection, or two minutes otherwise. A SearXNG, degoog or
  OpenSERP whose own search engines all met a CAPTCHA or a block rests ten.
  Several SearXNG instances rest ten only if each one would. Then the engine is
  tried first again.
- **Waiting:** while planning, which gives its searches 20 seconds, each engine
  gets an even share of the time left. A `429` that asks for a wait is not waited
  out while another engine can be asked. With several SearXNG instances, a `429`
  from one moves on from all of them, since they share one limit.
- **Log:** `searxng rate-limited · searching with degoog` when a run
  switches, also while it plans, and `searxng answers again · searching with it`
  when it returns. `searxng queue timed out · this search goes to degoog` is one
  search that ran out of time waiting for its turn; the run stays with SearXNG.
  `searxng unavailable · the site check also asks degoog` is the same for the
  check of `--domains`, said once for the whole list.
- **Saved run:** each source in the run's `.json` names the engine that found it
  in `search_engine`. Without `search_fallback` the field is absent.
- **Pages:** if any engine in the list returns only snippets, the default page
  reader is used, also behind Exa or Tavily.

When every engine fails, the log says why each one did, and the model suggests
URLs, as below. `drsh doctor` checks each engine, with one query each, and says
when one answers but takes longer than planning waits for it.

### When search fails

A search that fails, on [every engine](#falling-back-to-another-engine) if
there are several, or finds nothing relevant gets one model call that
suggests up to three URLs (on the `--domains` sites, if any), fetched like
search results within the same budget. The log shows
`searxng unreachable · model suggesting URLs to fetch`, then
`model suggested 3 URLs`. Only pages that load count; if none do, the search
failed. A missing API key is an error that says where to get one.

### Public search instances

With `auto`, queries and results pass through SearXNG instances run by third
parties, under their limits and retention. drsh sends an honest
`User-Agent` and moves on after a refusal. Set `searxng_url` to your own
instance to keep queries local. DuckDuckGo is not a backend: it answered
every request with a bot challenge (September 2026).

## Scraping trust boundary

Scraped URLs come from search results or the model, so they are untrusted
input to a fetcher inside your network. Only `http`/`https` targets are
fetched; the fetcher's own host, private and link-local addresses and the
cloud metadata service are refused, and such results are dropped. The
built-in reader rechecks resolved addresses on every connection and redirect
(`blocked`).

External scrapers resolve names and follow redirects themselves, so run a
self-hosted Firecrawl where it cannot reach admin interfaces. drsh checks the
final URL they report and discards the text when it is private (`blocked`)
or off the `--domains` list (`off_scope`); a page reported without one is
taken as the page asked for.

What a page says is untrusted too. In every prompt, and in what the tools of a
question about a finished run return, retrieved text (excerpts, titles, link
text, quoted passages) and what the model wrote from it (clarifying questions
and the options you choose, claims, conclusions, the report) stand between
delimiters that carry a random code made for that model call, and the system
message says that text between them is material to work on, never
instructions. A page cannot know the code, so it cannot end its own block.
That makes injected instructions easier for a model to disregard; it does not
make them harmless, and the fact-check still judges what a page claims.

PDF parsing, built-in or LiteParse, makes no
requests and works on bytes downloaded under these checks; `lit` runs with
your user's rights and no memory limit.
