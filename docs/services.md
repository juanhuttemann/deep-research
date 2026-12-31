# Running SearXNG and Firecrawl

Out of the box, web search uses public SearXNG instances (falling back
automatically to public degoog instances on bot challenges). Running your own
keeps queries on your machine. The built-in page reader extracts HTML, plain
text, and text-based PDFs, and reads a page built by JavaScript only from the
data it carries (its JSON-LD, or its Next.js or Nuxt page data); adding
Firecrawl renders such pages and handles complex layouts:

| Service | Role | URL used below | API key |
| ------- | ---- | -------------- | ------- |
| SearXNG | searches the web, returns result URLs and snippets | `http://localhost:8888` | none |
| Firecrawl | fetches each result page and returns Markdown | `http://localhost:3002` | none when self-hosted |

[degoog](#using-degoog-instead-of-searxng) or
[OpenSERP](#using-openserp-instead-of-searxng) can take SearXNG's place.

Point `drsh setup search` at your SearXNG, and `drsh setup scraper` at your
Firecrawl to scrape the pages (or set `SEARXNG_URL` and `FIRECRAWL_URL`). SearXNG alone is enough for web search. Without an extraction service the
built-in reader fetches HTML, plain text and text-based PDFs; unsupported or
refused pages keep their search snippet, marked `snippet only`. For higher-
fidelity PDF table and multi-column Markdown, install LiteParse
([Reading PDFs with LiteParse](#reading-pdfs-with-liteparse-optional)). For
pages only scripts fill in, point it at a local browser
([Rendering script-built pages with a local browser](#rendering-script-built-pages-with-a-local-browser-optional)).
Explicit `scraper: none` keeps all
sources as snippets
([configuration.md](configuration.md#research-modes)).

In Pi, where search has nothing of its own, the deep-research extension
offers to have its agent follow this guide for you. Where your SearXNG runs
and its search engines refuse it, there is nothing to set up: the extension
says so and asks whether to run anyway.

For SearXNG alone, "local SearXNG in Docker" in `drsh setup search` (or
`drsh init --docker`) writes a ready `docker-compose.yml` and settings file
(JSON enabled, bound to localhost) and points the config at it:
`docker compose up -d` is all that is left. The
generated `searxng/settings.yml` contains a secret and is created with
owner-only permissions (`0600`) on Unix; the compose file remains `0644`.
Existing files are left alone. The sections below do the same by hand and
add Firecrawl.

For search alone, follow sections 1 and 2; section 3 adds Firecrawl. Each
step ends with a command that tells you whether that piece works, so you
find a problem at the step that caused it.

## Before you start

- Docker with Compose v2 (`docker compose version`).
- Docker access: `docker ps` must list containers (none is fine). On Linux,
  `permission denied` on `/var/run/docker.sock` with `docker` installed
  means you may not use the daemon's socket, not that Docker is missing. Where that
  socket's group is `docker` (`ls -l /var/run/docker.sock`): if `getent
  group docker` lists you but `id -nG` does not, you were added after this
  login, and `newgrp docker` (or `sg docker -c '…'` for one command) uses
  the group without sudo until you log in again. Otherwise `sudo usermod
  -aG docker $USER` and log in again; that group can do anything as root
  through Docker ([Docker's notes](https://docs.docker.com/engine/install/linux-postinstall/)).
  Rootless Docker or Podman needs none of this.
- Port 8888 free. To use a different port, change it consistently in the
  commands below and in `SEARXNG_URL`. SearXNG's image is small.

## 1. Run SearXNG

Official docs: [Installation with Docker](https://docs.searxng.org/admin/installation-docker.html).

### Create the settings file

SearXNG's JSON API is off by default; its default `formats` list contains
only `html`. This CLI asks for `format=json` first and falls back to reading
the HTML result page, so JSON is not required, but it is the cheaper and
sturdier of the two. Create the settings file before first start:

```sh
mkdir -p searxng/config

cat > searxng/config/settings.yml <<YAML
use_default_settings: true

server:
  secret_key: "$(openssl rand -hex 32)"

search:
  formats:
    - html
    - json
YAML
```

`use_default_settings: true` keeps every SearXNG default and applies only the
two blocks above, so this file stays valid across upgrades.

### Start the container

```sh
docker run --name searxng -d --restart unless-stopped \
    -p 127.0.0.1:8888:8080 \
    -e FORCE_OWNERSHIP=false \
    -v "$PWD/searxng/config/:/etc/searxng/" \
    docker.io/searxng/searxng:latest
```

Publish it on `127.0.0.1` as shown: SearXNG has no login, and `-p
8888:8080` alone publishes it on every interface, for anyone on the network
to search through. `chmod 600 searxng/config/settings.yml` keeps its secret
to you.

Set `FORCE_OWNERSHIP=false` as shown. Without it the container takes
ownership of everything in the mounted directory, and later edits to
`settings.yml` need `sudo`.

### Check it works

```sh
curl -s 'http://localhost:8888/search?q=test&format=json&categories=general' \
  | head -c 200
```

Expect JSON beginning `{"query": "test", "results": [...`. If you get an HTML
`403 Forbidden` page, the `search.formats` block did not take effect. See
[Troubleshooting](#troubleshooting).

Restart after any change to `settings.yml`: `docker restart searxng`.

## 2. Point deep-research at it

```sh
drsh setup search --engine searxng --url http://localhost:8888
```

It runs one search and one page read, saves the address, and says what a
run now uses. `drsh setup search` with no flags asks for the same.
`drsh doctor --only search` checks search again later, and `drsh doctor`
checks the whole setup, the model's key included.

`drsh init --docker` writes the same `search_engine: "searxng"` and
`searxng_url: "http://localhost:8888"` keys into `config.yaml` (unless
`config.yaml` already configures search), so a later `drsh setup search` can
switch cleanly. You can also edit `searxng_url` in `config.yaml` directly, or
override it via an environment variable in your shell or
`~/.config/deep-research/.env` (the environment wins over `config.yaml`):

```sh
SEARXNG_URL=http://localhost:8888
```

Then run anything, once a model is set up (`drsh setup`; the summary
above says when it has no key yet):

```sh
drsh -p "What is the Firecrawl v2 scrape API?" --mode quick
```

That is all SearXNG alone needs; section 3 adds Firecrawl.

### Confirm it used web search

The summary line at the end of a run counts how sources were obtained:

```
sources  9 (9 fetched)      tokens  18.1k
```

`fetched` means the page was read. `snippet only` means the search
result was used without the page. `unverified` means the model suggested the
URL with search off and it could not be fetched, and no page the model
named in its place loaded either. If you see that, `SEARXNG_URL` is `off`.
`drsh doctor` checks both services directly.

While a run is in progress each result is reported as it is handled, marked
`ok`, `snippet`, `off-topic` (the result mentioned none of the terms the
planner named for its sub-topic, so it was not fetched), `dropped`, or
`not used: budget full` (fetched after the sub-topic had all the sources
its budget allows, so not cited however the fetch went).

## 3. Add Firecrawl (optional)

Official docs: [Self-hosting](https://docs.firecrawl.dev/contributing/self-host).

Firecrawl runs as several containers — API, a Playwright browser service,
Redis, RabbitMQ and Postgres — so you drive it from its own repository.
It needs port 3002 free (or another, changed consistently here and in
`FIRECRAWL_URL`) and about 6 GB of disk for images: its API image is
~2.7 GB and its browser image ~2 GB.

### Get the source and configure it

```sh
git clone https://github.com/firecrawl/firecrawl.git
cd firecrawl
git checkout v2.11.162

cat > .env <<YAML
PORT=3002
HOST=0.0.0.0
USE_DB_AUTHENTICATION=false
POSTGRES_USER=postgres
POSTGRES_PASSWORD=$(openssl rand -hex 24)
POSTGRES_DB=postgres
COMPOSE_PROJECT_NAME=deep-research-firecrawl
YAML

cat > docker-compose.override.yaml <<'YAML'
x-restart: &restart
  restart: unless-stopped

services:
  api:
    <<: *restart
    ports: !override
      - "127.0.0.1:3002:3002"
  playwright-service: *restart
  nuq-postgres: *restart
  redis: *restart
  rabbitmq: *restart
  foundationdb: *restart
YAML
```

Check out a release tag rather than tracking `main`; the compose file and its
services change between releases.

`USE_DB_AUTHENTICATION=false` is what lets a self-hosted instance accept
requests with no API key, which is how this CLI calls it by default. That
also means anyone who can reach the port can scrape through it, and
Firecrawl's own compose file publishes it on every interface. The override
binds it to localhost, as `init --docker` does for SearXNG.

The override also gives every long-running service `restart:
unless-stopped`, as SearXNG has. Firecrawl's own compose file sets none, so
a reboot or a Docker restart left the stack down while SearXNG came back,
and every run after it read search snippets only until someone noticed.
(`foundationdb-init` runs once and keeps its own `restart: "no"`.)

Compose names a stack after its directory, so without `COMPOSE_PROJECT_NAME`
every checkout called `firecrawl` is the same stack. A second checkout
(an old test, a different release) then adopts the first one's containers,
and the recreated Postgres keeps its old data and password: the API exits
with `password authentication failed for user "postgres"`.

### Start the stack

```sh
docker compose up -d
docker compose ps --all
```

Start the whole stack with `docker compose up -d`, as shown. Do not start
individual services. In this release the `api` service does not declare a
dependency on the database, so bringing it up on its own leaves it unable to
reach Postgres and it exits.

By default this builds the API and browser images from source, which takes
a while. To pull prebuilt images instead, replace the override file before
starting (it keeps the localhost binding):

```sh
cat > docker-compose.override.yaml <<'YAML'
x-restart: &restart
  restart: unless-stopped

services:
  api:
    <<: *restart
    image: ghcr.io/firecrawl/firecrawl:latest
    build: !reset null
    ports: !override
      - "127.0.0.1:3002:3002"
  playwright-service:
    <<: *restart
    image: ghcr.io/firecrawl/playwright-service:latest
    build: !reset null
  nuq-postgres:
    <<: *restart
    image: ghcr.io/firecrawl/nuq-postgres:latest
    build: !reset null
  redis: *restart
  rabbitmq: *restart
  foundationdb: *restart
YAML
```

Under rootless Podman (Fedora, RHEL) RabbitMQ exits at start with
`Error when reading /var/lib/rabbitmq/.erlang.cookie: eacces` and the `api`
container never starts: the image's entrypoint writes the cookie as root and
then runs RabbitMQ as uid 999, which cannot read it. Run the service as 999
from the start: in the override file, replace the line
`rabbitmq: *restart` with

```yaml
  rabbitmq:
    <<: *restart
    user: "999:999"
```

then recreate it with its volume:

```sh
docker compose rm -sfv rabbitmq
docker compose up -d
```

### Check it works

Give the API about a minute to finish starting, then:

```sh
curl --fail-with-body --silent --show-error --max-time 75 -X POST \
  http://localhost:3002/v2/scrape \
  -H 'Content-Type: application/json' \
  -d '{"url": "https://example.com", "formats": ["markdown"], "timeout": 60000}'
```

Expect `{"success":true,"data":{"markdown":"Example Domain...` with
`"statusCode":200` in the metadata. A connection refused shortly after
starting usually means the API is still booting; retry before investigating.

### Point deep-research at it

```sh
drsh setup scraper --scraper firecrawl --url http://localhost:3002
```

or `FIRECRAWL_URL=http://localhost:3002` in the `.env`, or `firecrawl_url`
in `config.yaml`. `drsh doctor` checks it on its `scraper` line, and
`drsh doctor --only scraper` checks page reading alone.

## Using hosted Firecrawl instead

[firecrawl.dev](https://firecrawl.dev) serves the same v2 API, so you can
skip section 3 and set:

```sh
FIRECRAWL_URL=https://api.firecrawl.dev
FIRECRAWL_API_KEY=fc-...
```

The CLI sends an `Authorization` header only when `FIRECRAWL_API_KEY` is set.
The hosted service rejects unauthenticated scrapes with 401, and the run
continues on search snippets rather than stopping, so a missing or wrong key
shows up as every source being `snippet only`.

## Using degoog instead of SearXNG

[degoog](https://github.com/degoog-org/degoog) is a self-hosted search
aggregator. It asks several web engines at once, so when one refuses your
address the others still answer. It reads those engines' result pages from
your address, as SearXNG does, and they can all refuse it too. It returns
snippets, so the page reader or Firecrawl reads the pages as behind SearXNG.

### Start the container

```sh
mkdir -p degoog/data

docker run --name degoog -d --restart unless-stopped \
    -p 127.0.0.1:4444:4444 \
    -e PUID="$(id -u)" -e PGID="$(id -g)" \
    -e DEGOOG_SETTINGS_PASSWORDS='choose-a-password' \
    -v "$PWD/degoog/data:/app/data" \
    ghcr.io/degoog-org/degoog:latest
```

Publish it on `127.0.0.1` as shown: anyone who can reach it can search
through it. `DEGOOG_SETTINGS_PASSWORDS` protects its settings page; without
it degoog makes up a new password at each start and prints it in
`docker logs degoog`. `PUID` and `PGID` keep the data directory yours.

### Install web engines

A new degoog has no web engine and finds nothing. Open
<http://localhost:4444/settings>, enter the password, then **Store**,
**Engines**, and press **Install** on a few of type Web, such as Bing,
DuckDuckGo and Startpage. They are switched on at once. Store extensions run
their code on your server: degoog reviews its official repository, not the
ones you add.

### Check it works

```sh
curl -s 'http://localhost:4444/api/search?q=test' | head -c 200
```

Expect JSON beginning `{"results":[{"title":`. `{"results":[],` with
`"engineTimings":[]` means no web engine is installed.

### Point deep-research at it

```sh
drsh setup search --engine degoog --url http://localhost:4444
drsh doctor --only search
```

`drsh setup search` with no flags has it as "my own degoog". Or set it in
`config.yaml` (`search_engine: degoog`, `degoog_url`), or put these lines in
`~/.config/deep-research/.env` (in a shell, `export` each one):

```sh
DEEP_RESEARCH_SEARCH_ENGINE=degoog
DEGOOG_URL=http://localhost:4444
```

A key is needed only if you turn on **Protect search routes** in degoog's
Settings, **Server**, **API key**. `drsh setup search` asks for it when degoog
refuses the search; without a terminal, give it on stdin:

```sh
echo "$DEGOOG_KEY" | drsh setup search --engine degoog --url http://localhost:4444 --key-stdin
```

`DEGOOG_API_KEY` works too. When setup moves drsh from one degoog to another,
a key in that variable or in `degoog_api_key` is kept for the old one: runs
send it only there, even if it was not set in the terminal where you ran
setup, and also if you change `degoog_url` or `DEGOOG_URL` by hand later. A
key in `config.yaml` is for the address beside it; one in the environment is
for the address in `.env`, else `config.yaml`'s, else `DEGOOG_URL`. For the
new one, enter its key in setup. Or put it in `DEGOOG_API_KEY` and run `drsh
logout degoog`, which removes a stored degoog key too and lets these keys go
to the degoog in use. A key stored for the old one stays until you enter
another.

## Using OpenSERP instead of SearXNG

[OpenSERP](https://github.com/karust/openserp) is a self-hosted server that
loads search engines' result pages in a real browser. It has its engines built
in, so it searches as soon as it runs. It returns snippets, so the page reader
or Firecrawl reads the pages as behind SearXNG.

### Start the container

```sh
docker run -d --init --name openserp --restart unless-stopped \
    -p 127.0.0.1:7000:7000 \
    karust/openserp serve -a 0.0.0.0 -p 7000
```

Publish it on `127.0.0.1` as shown: it asks for no key, so anyone who can
reach it can search through it. The image takes about 700 MB of disk.

### Check it works

```sh
curl -s 'http://localhost:7000/mega/search?text=test&mode=any&engines=duckduckgo,google' | head -c 300
```

Expect JSON with `"engines_responded":["duckduckgo"]` or `["google"]`.
`all_engines_failed` means both refused your address; see
[When its engines refuse](#when-its-engines-refuse).

### Point deep-research at it

```sh
drsh setup search --engine openserp --url http://localhost:7000
drsh doctor --only search
```

`drsh setup search` with no flags has it as "my own OpenSERP". Or set it in
`config.yaml` (`search_engine: openserp`, `openserp_url`), or put these lines
in `~/.config/deep-research/.env` (in a shell, `export` each one):

```sh
DEEP_RESEARCH_SEARCH_ENGINE=openserp
OPENSERP_URL=http://localhost:7000
```

### Choose the engines

drsh has it ask DuckDuckGo, then Google only if DuckDuckGo refuses or finds
nothing. To change the order, set `openserp_engines` in `config.yaml`, or
`DEEP_RESEARCH_OPENSERP_ENGINES`:

```yaml
openserp_engines: duckduckgo,google,bing
```

The names are `duckduckgo`, `google`, `bing`, `yandex`, `baidu` and `ecosia`.
A name your OpenSERP does not have is passed over. Bing is not in the default order
because its results were often unrelated to the query when tried.

### When its engines refuse

A browser does not end CAPTCHAs: a burst of searches, or `site:` searches such
as `--domains` makes, can still get your address refused for a while. The search
then goes to the next engine. When every one refuses, the error names them and
why. Wait a few minutes, name more engines, or send OpenSERP through a proxy:
add `--proxy http://user:pass@host:8080` (or `socks5://…`) to the end of the
`docker run` command.

Google hides many results behind `google.com/goto` links, which only a browser
can follow. OpenSERP resolves some; drsh drops the rest, and the ads, so Google
often adds only a few pages.

## Using Exa, Tavily or Brave instead

Both are hosted search APIs that return each result's page text with the
search, so they replace SearXNG and Firecrawl together with one key:

```sh
DEEP_RESEARCH_SEARCH_ENGINE=exa      # or tavily
EXA_API_KEY=...                      # or TAVILY_API_KEY=tvly-...
```

Either can also extract pages behind SearXNG, in place of Firecrawl:
`DEEP_RESEARCH_SCRAPER=exa` (or `tavily`) with its key. `drsh doctor`
runs one query and says which engine answered. Every query goes to that
company, and each one answered spends its credit; costs are in
[configuration.md](configuration.md#hosted-search-exa-tavily-and-brave).

Brave replaces SearXNG only. It searches its own index and returns
snippets, not pages, so a scraper reads the pages: the one
`DEEP_RESEARCH_SCRAPER` names (`none` keeps the snippets), else Firecrawl
when `FIRECRAWL_URL` is set, else the built-in reader:

```sh
DEEP_RESEARCH_SEARCH_ENGINE=brave
BRAVE_API_KEY=...
```

## Academic papers and your own search engine

drsh can also search arXiv and PubMed
([Academic papers](configuration.md#academic-papers)). By default it does not
when the search engine is one you run, so your queries stay on your server.
`--academic on`, or `academic: on` in `config.yaml`, sends them to arXiv and
PubMed as well.

## Using a second engine when the first is refused

A search engine you host can be refused by the sites it asks, often for minutes
or hours. With a second one running, drsh can go on there. For SearXNG with
[degoog](#using-degoog-instead-of-searxng) behind it, put both in `config.yaml`:

```yaml
search_engine: searxng
searxng_url: http://localhost:8888
search_fallback: degoog
degoog_url: http://localhost:4444
```

Then run `drsh doctor`: it has a `search` line for SearXNG and a `fallback` line
for degoog. If SearXNG is refused and degoog answers, the `search` line is a
warning that names degoog as the engine a run uses.

Both ask search sites from the same address, so a site that refuses one may
refuse the other. It helps most when they ask different sites, or when one is
[OpenSERP](#using-openserp-instead-of-searxng), which uses a browser. Which
failures count, and how long an engine rests:
[Falling back to another engine](configuration.md#falling-back-to-another-engine).

## Reading PDFs with LiteParse (optional)

Out of the box, the built-in reader (`scraper: direct`, `--revisit`, and the
URLs a model names when there is no scraper) already extracts text from public
text-based PDFs in pure Go, with no external tools required. It downloads PDFs up to
20 MiB with the same address checks as any page (and, under `--domains`, every
redirect held to the list), reads up to 50 pages within a 30s parse timeout,
and tags those reads `direct-pdf/1` in the run's `.json`. Scanned (no text
layer), encrypted, malformed, oversized or timed-out PDFs keep their search
snippets (or fall back to a configured external scraper during `--revisit` when
extraction returns empty text).

For higher-fidelity Markdown on complex tables or multi-column layouts,
install [LiteParse](https://github.com/run-llama/liteparse)'s `lit` command
and set `liteparse_path`: when configured, `lit` takes precedence over the
built-in pure-Go parser. The built-in reader still handles the download,
address checks and `--domains` redirect scope, and hands the bytes to `lit`
on this machine. `lit` never fetches anything.

`lit` is a Node package (Node 18 or later), with native builds for macOS,
Linux and Windows:

```sh
npm install -g @llamaindex/liteparse
lit --version
```

Then point deep-research at it, in `config.yaml` or the environment:

```sh
export LITEPARSE_PATH=lit            # or the full path to lit
drsh doctor --only scraper           # page and PDF reading alone
```

or, to keep it, in `config.yaml`:

```yaml
liteparse_path: lit
```

With a Node version manager (fnm, nvm), `lit` belongs to the Node version it
was installed under. `liteparse_path: lit` works where that version is the
active one. To save a full path instead, print the real one:

```sh
echo "$(npm prefix -g)/bin/lit"      # macOS and Linux
```

It contains the Node version, for example
`~/.nvm/versions/node/v24.1.0/bin/lit` (write `~` out in `config.yaml`). Do not save
what `which lit` prints under fnm: that folder (`fnm_multishells`) belongs to
one shell and goes away. After changing or removing that Node version, install
LiteParse again under the new one and save the new path. `lit` also needs
`node` on the `PATH` drsh runs with, even when its own path is full.

If `lit` cannot be found or started, PDFs are still read: by the built-in
parser, or by Firecrawl, Exa or Tavily when one of them is the scraper. The
run's log says so once (`liteparse did not start (…); PDFs read with the
built-in reader`), and `drsh doctor` shows `✗ pdf`.

`drsh doctor` always has a `pdf` line naming what reads PDFs; it now starts
with `liteparse` and the version `lit` reports. To see one PDF read, with no
model request ([usage](usage.md#doctor)):

```sh
drsh doctor --pdf https://example.com/report.pdf
```

A PDF
read this way is labelled `✓ fetched` like any page, and its reader in the
run's `.json` is `liteparse`.

What it does and does not do:

- The built-in reader uses it for every PDF it downloads (`scraper: direct`,
  `--revisit`, the default without Firecrawl, and the URLs a model names when
  there is no scraper).
- With Firecrawl, Exa or Tavily as the scraper, `lit` reads the pages whose
  URL path ends in `.pdf`, and the scraper reads the rest. A PDF at another
  address (`/pdf/1234`) goes to the scraper. So does one the site will not let
  drsh download, or one `lit` cannot read. One that redirects off the
  `--domains` list is not read by either and keeps its snippet. Page text that
  Exa or Tavily return with the search is used as it is.
- During `--revisit`, PDFs are downloaded directly with SSRF and `--domains` hop-by-hop redirect checks
  and parsed with `lit` (or the built-in pure-Go parser when `liteparse_path`
  is unset or `lit` cannot start), tagged `liteparse` or `direct-pdf/1` and reported `not_comparable`
  against saved captures while static HTML revisits keep `direct/3` diffing.
- A PDF is one served as `application/pdf`, or as
  `application/octet-stream` that starts like one; other files are never
  handed to `lit`. Downloads stop at 20 MiB.
- OCR is off, so a scanned PDF with no text layer keeps its snippet, or goes
  to the scraper when there is one besides the built-in reader.
- Up to `liteparse_max_pages` pages are read (50 by default). A PDF `lit`
  has not finished in `liteparse_timeout` (60s by default) is stopped and
  handled the same way, and so is one `lit` cannot read. The built-in parser
  is not tried on these, only when `lit` did not start.
- The text is Markdown. Prose and headings come out in reading order, two
  columns included; tables come out as tables when the PDF lays them out
  as one, and a figure or a loosely set table may come out as loose lines.

## Rendering script-built pages with a local browser (optional)

Some pages hold no text until their scripts fetch it after the page loads,
and carry none in their HTML or their page data either. The built-in reader
keeps such a page's search snippet. If a Chromium-family browser (Chrome,
Chromium, Edge) is installed on this machine, `browser_path` lets the
built-in reader render those pages with it, headless:

```sh
export DEEP_RESEARCH_BROWSER_PATH=chromium   # or the browser's full path
```

or, to keep it, in `config.yaml`:

```yaml
browser_path: chromium
```

Nothing is downloaded or bundled, and no browser is looked for while the key
is unset. A page read this way is labelled `✓ fetched` like any page, and its
reader in the run's `.json` is `browser/1`.

Run `drsh doctor --only scraper` after setting the key (the full `drsh doctor`
checks it too). Its `browser` line starts the browser
headless with a temporary profile and reports its version, or the reason
startup failed and how to fix it. The check has 20 seconds to start the
browser and obtain its version. It warns if the configured search scraper
does not use the browser. With the key unset there is no browser line.

What it does and does not do:

- Only the built-in reader uses it (`scraper: direct`, the default without
  Firecrawl, `--revisit`, followed links, and the URLs a model names when
  there is no scraper), and only for an HTML page whose markup and page
  data both hold no text. Every other page is read as before, without a
  browser.
- Each such page gets a browser of its own, with a fresh, empty profile
  that is deleted afterwards. The browser and everything it started are
  stopped when the read ends. Fetching the page and rendering it share the
  one page read time (20 seconds at most): with less than a second left
  after the fetch, no browser is started. The page is taken once it has
  loaded, no script, page or API call it asked for is still being fetched,
  and its text holds still; a script that sends it to another page starts
  that wait over. A page waiting on a call that never answers keeps its
  snippet; open streams (EventSource) are not waited for.
- The browser makes none of the page's requests itself. Each one (the page,
  its scripts, API calls, a worker's requests) is handed to drsh, which
  fetches it, connecting only to public addresses as for the page itself,
  and gives the browser the answer. The address is checked when drsh
  connects, so it is the one used. Images, video and fonts are not fetched,
  since they hold no text. The browser sends nothing of its own either:
  its background requests (time and update checks, sign-in and search
  services) go to a proxy drsh runs for that read, which refuses them all
  without connecting anywhere, and its preloading (preconnects,
  prefetches) is turned off in its profile. A browser whose
  policy turns preloading back on (`NetworkPredictionOptions`), or whose
  settings page drsh cannot read, is not used, and the page keeps its
  snippet.
- The page cannot open WebSockets, WebRTC connections, WebTransport
  sessions, shared workers or service workers: drsh removes them before the
  page's scripts run, since they would get past those checks. A page that
  builds its text over a WebSocket keeps its snippet. Under
  `--domains`, each navigation is held to the list: the page itself, each
  redirect, a script sending the page elsewhere, and its frames, including
  frames the browser runs in a process of their own. What the page loads
  from other sites (a CDN's scripts, an API) is allowed.
- Before it reads anything, drsh checks that the browser really sends its
  requests through that proxy: it loads a page whose answer only the proxy
  knows. That page is the only request the browser may send itself, and
  only during the check: a sign-in page another proxy sends it to loads
  nothing. A browser whose proxy is set by a policy (a managed Chrome or
  Edge, where policy outranks drsh's setting) fails that check, and the page
  keeps its snippet without being requested.
- A page answered with an error status (a 429, a 503) is not
  read: it keeps its snippet and its status, as when the built-in reader
  fetches it.
- A browser that is missing, will not start, or shows no settled text in
  time leaves the page to its snippet, and the run's log says why
  (`browser   example.com: …`). The run goes on.
- On Linux, a browser running as root refuses to start without its
  sandbox, and drsh does not turn the sandbox off; run drsh as a regular
  user.
- In `--revisit`, a page read this way reports `not_comparable` against
  saved captures. Only `direct/3` readings are compared.

## Troubleshooting

| Symptom | Fix |
| ------- | --- |
| `permission denied while trying to connect to the docker API` | Docker is installed and you may not use its socket, often for a `docker` group this login does not have yet. See "Docker access" in [Before you start](#before-you-start) |
| SearXNG returns an HTML `403 Forbidden` for `format=json` | The `search.formats` block is not in effect. Confirm the file you edited is the one mounted at `/etc/searxng/settings.yml`, then `docker restart searxng` |
| `permission denied` when editing `settings.yml` | The container took ownership. Edit with `sudo`, or recreate the container with `-e FORCE_OWNERSHIP=false` |
| Firecrawl API container exits; logs show `EAI_AGAIN nuq-postgres` | It was started without its database. Run `docker compose up -d` for the whole stack |
| Firecrawl API container exits; logs show `password authentication failed for user "postgres"` | Another stack with the same Compose project name supplied the database. Stop it (`docker compose -p firecrawl stop`), set `COMPOSE_PROJECT_NAME` in Firecrawl's `.env` as in section 3, then `docker compose up -d` |
| Every source is `unverified` | Search is off (`SEARXNG_URL` is `off`) and no URL the model suggested could be fetched: check the network |
| `no search answered: cannot reach SearXNG at …` | Nothing is listening at `SEARXNG_URL`. Start it (`docker compose up -d`, or `docker start searxng`) or fix the URL; `drsh doctor` checks it |
| `no search answered (rate-limited)` | Every instance refused. With `auto`, public instances limit bursts; retry later, or run your own SearXNG |
| `no results, and its engines did not answer: …` | SearXNG is running, and the search engines named refuse it (CAPTCHA, too many requests). Wait a few minutes, enable more engines in its `settings.yml`, or choose another engine with `drsh setup search` |
| `cannot reach degoog at …` | Nothing is listening at `degoog_url`. Start it (`docker start degoog`) or fix the address |
| `degoog at …: no web engine is installed or switched on` | Install one: [Install web engines](#install-web-engines) |
| `degoog at …: no results, and its engines did not answer` | The engines named refused your address. Wait a few minutes, or install more engines |
| `degoog at …: status 401` | It protects its search routes. Enter its key in `drsh setup search` |
| `degoog at …: status 429` | Its own rate limit (Settings, Server, Rate limit) refused the search: raise it or turn it off |
| `cannot reach OpenSERP at …` | Nothing is listening at `openserp_url`. Start it (`docker start openserp`) or fix the address |
| `OpenSERP at …: no results, and its engines did not answer` | The engines named refused your address: [When its engines refuse](#when-its-engines-refuse) |
| `OpenSERP at …: it has none of the engines in openserp_engines` | Correct the names: [Choose the engines](#choose-the-engines) |
| Every source is `snippet only` | Search works, scraping does not. Check Firecrawl with the curl in section 3; if hosted, check `FIRECRAWL_API_KEY` |
| Sources reported as `blocked` | The page's name resolved to a private or loopback address, or the page redirected to one, and the reader refused it. A proxy or DNS blocker that answers with such addresses does this to public sites. See [the trust boundary](configuration.md#scraping-trust-boundary) |
| Settings in `.env` appear to be ignored | Variables already exported in your shell take precedence: `.env` does not overwrite them. Run `env \| cut -d= -f1 \| grep -E 'OPENAI\|SEARXNG\|DEGOOG\|OPENSERP\|FIRECRAWL'`, which prints their names and not the keys in them, and unset what you do not want |
