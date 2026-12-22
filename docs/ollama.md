# Run deep research locally with Ollama

[Ollama](https://ollama.com) runs a language model on your own machine. This
guide connects drsh to it, from pulling a model to a first report. For
llama.cpp, vLLM or LM Studio, see
[Run deep research with local models](local-models.md).

## What stays local and what doesn't

| Stays on your machine | Leaves your machine |
| --------------------- | ------------------- |
| The model, and every prompt drsh sends it | Search queries, sent to the search service you choose |
| Your saved reports and run history | Requests for the pages drsh reads, sent to those websites |

The default search uses public SearXNG servers run by third parties, so they
see your queries. If you [run your own SearXNG](services.md), queries go to
your server first, but it still asks search engines on the web. A hosted page
reader, such as Firecrawl's, also sees the address of each page.

Use a model you have pulled. Ollama's cloud models do not run on your machine.

## Prerequisites

- `drsh` installed ([Quick install](../README.md#quick-install)).
- Ollama installed ([download](https://ollama.com/download)).
- Enough memory for the model and a 32,000-token context. In our test
  `qwen3.5:4b` took 4.2 GB with that context, and `llama3.2:3b` 6 GB.
- For your own search (recommended in step 4): Docker with Compose v2, and port
  8888 free. `docker ps` must work without an error
  ([details](services.md#before-you-start)).

## 1. Pull a model

```sh
ollama pull qwen3.5:4b
```

We tried two small models in December 2026, on one computer with no GPU in
use:

| Model | Instant answer | Fact-checked `quick` run |
| ----- | -------------- | ------------------------ |
| `qwen3.5:4b`, with `--effort none` | worked, 28 seconds | completed in 10 minutes: 3 of 4 claims supported |
| `llama3.2:3b` | worked, 47 seconds | **not usable**: it returned no claims, so nothing was checked |

This is one run of each, not a benchmark. The `llama3.2:3b` run also had poor
search results, because public search refused most of its queries. A larger
model should do better if your machine can run it, but we have not tested one.

## 2. Raise the context window

drsh sends the model long excerpts of web pages. Ollama's default context can
be as small as 4,096 tokens, and a prompt that does not fit is cut short, so
start the server with more:

```sh
OLLAMA_CONTEXT_LENGTH=32768 ollama serve
```

If Ollama already runs in the background, a second server cannot start on the
same port. Set `OLLAMA_CONTEXT_LENGTH` for the running one and restart it
([Ollama's FAQ](https://docs.ollama.com/faq) says how on each system).

Once the model has answered something, `ollama ps` shows the size in use under
`CONTEXT`.

## 3. Point drsh at Ollama

```sh
drsh setup model
```

1. Choose **Custom endpoint**. Typing `custom` finds it.
2. Enter `http://localhost:11434/v1`.
3. Press Enter at the key prompt. Ollama needs no key.
4. Pick `qwen3.5:4b` from the list.
5. On the review screen, press Enter to check and save. Nothing is saved before
   this.

drsh then prints `saved` with the path of each file it wrote.

Or do the same in one command:

```sh
echo "" | drsh login --provider custom --base-url http://localhost:11434/v1 --model qwen3.5:4b --key-stdin
```

## 4. Choose a search

The default public search needs no setup, so you can skip this step for a first
try. Public servers often refuse automated queries, though. For regular use, run
your own SearXNG in Docker:

```sh
drsh setup search
```

1. Choose **local SearXNG in Docker**.
2. On the review screen, press Enter to check and save.
3. The first time, the search check fails with `connection refused`, because
   SearXNG is not running yet. Press `s` to save anyway.
4. drsh prints a `docker compose … up -d` command. **Run it now**, before the
   next step. It starts SearXNG, and Docker restarts it from then on.

The page reader needs no setup: the built-in one is the default.

## 5. Check the setup

```sh
drsh doctor
```

Look for these lines:

```
✓ model    qwen3.5:4b via localhost answers (key from auth.json)
✓ scraper  direct scraped a page
```

With your own SearXNG there is also `✓ search   http://localhost:8888
answered`. If it says `unreachable`, SearXNG is not running: go back to step 4
and run the `docker compose` command. It may need a few seconds to start.

With public search, the line starts with `!`, a warning, when a server answers,
and with `✗` when they all refuse.

## 6. Ask a first question

Start with an instant answer. It makes one search and usually one model call,
and is **not fact-checked**:

```sh
drsh --mode instant --effort none -p "What is a heat pump?"
```

`--effort none` turns off the model's thinking, which is slow without a GPU.

The report prints in the terminal with its confidence shown as `unchecked`, and
is saved under `reports/`.

## 7. Run a fact-checked question

A fact-checked run makes several long model calls. Give each one more time, in
`config.yaml` in the [config directory](configuration.md):

```yaml
model_call_timeout: 600s   # how long a call may stay silent
run_timeout: 2h
concurrency: 1             # one model call at a time
```

Then:

```sh
drsh --mode quick --effort none -p "How do heat pumps work in cold climates?"
```

On a terminal, drsh shows its plan first. Press Enter to start. It then
searches, analyzes, checks the claims and writes the report. The end of our
`qwen3.5:4b` run looked like this:

```
RESEARCH COMPLETE                                             10:04
sources     7 (5 fetched, 2 snippet only)      tokens  47.9k
confidence  high
fact-check  3 supported · 1 not enough evidence
```

The answer itself was weak. It recommended a heat pump for New York homes,
which nobody asked about, although the claims behind it had quotes from the
pages. Confidence is the model's own rating, so do not take `high` from a small
model at its word.

Read the audit before relying on a report. It shows each claim, its verdict and
the quote behind it:

```sh
drsh audit reports/<run>/<run>.json
```

## Common problems

**`doctor` cannot reach the model.** Check that Ollama is running and that the
address ends in `/v1`.

**`ollama serve` says the address is already in use.** Ollama is already
running. Restart that one with the larger context
([step 2](#2-raise-the-context-window)).

**A step sits on "thinking" for minutes.** Add `--effort none`. Without it,
`qwen3.5:4b` spent 12 minutes choosing follow-up searches before we stopped it.

**The report has no checked claims.** `drsh audit` shows `0/0 claims
supported`. The model could not return its analysis in the form drsh needs.
Ignore the report, whatever its confidence says, and use another model.

**Searches are refused.** Public search servers often refuse automated queries.
[Use your own](#4-choose-a-search).

**The answer ignores the sources.** The context may be too small. Check
`CONTEXT` in `ollama ps`.

Timeouts, follow-up questions and settings that override `setup` are covered in
[Run deep research with local models](local-models.md#common-problems).
