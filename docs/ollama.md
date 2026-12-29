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

The default search uses public SearXNG servers (falling back to public degoog
servers) run by third parties, so they see your queries. If you
[run your own SearXNG](services.md), queries go to your server first, but it
still asks search engines on the web. A hosted page reader, such as Firecrawl's,
also sees the address of each page.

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
| `qwen3.5:4b`, with `--effort none` | worked, 89 seconds | completed in 19 minutes, but **none of its 10 claims were supported** |
| `llama3.2:3b` | worked, 51 seconds | completed in 9 minutes, but **nothing was checked**: its verdicts came back in a form drsh cannot read |

This is one run of each, on the two questions below, not a benchmark. A larger
model should do better if your machine can run it, but we have not tested one.

## 2. Raise the context window

drsh sends the model long excerpts of web pages. Ollama's default context can
be as small as 4,096 tokens. Current Ollama refuses a prompt that does not fit,
and the run stops, quoting Ollama's error:

```
the prompt is longer than the context length currently available to the model; shorten the prompt, adjust the context length in settings, or use a model with a longer context length
```

Older versions may cut the prompt short instead, without an error. Give Ollama
a larger context in one of these ways.

### On Linux or macOS

```sh
OLLAMA_CONTEXT_LENGTH=32768 ollama serve
```

If Ollama already runs in the background, a second server cannot start on the
same port. Set `OLLAMA_CONTEXT_LENGTH` for the running one and restart it
([Ollama's FAQ](https://docs.ollama.com/faq) says how on each system).

With the Ollama app on macOS, open its **Settings** and move **Context length**
to `32k` instead. The app restarts its server by itself. Once you have moved the
slider, its value wins over the variable.

### On Windows

Ollama usually runs already, from its icon in the taskbar, so `ollama serve`
fails. Open the Ollama app's **Settings** and move **Context length** to `32k`.
The app restarts its server by itself.

Or from PowerShell, with an environment variable:

```powershell
[Environment]::SetEnvironmentVariable('OLLAMA_CONTEXT_LENGTH','32768','User')
```

In cmd, use `setx OLLAMA_CONTEXT_LENGTH 32768`. Then quit Ollama from its
taskbar icon and start it again from the Start menu.

Once you have moved the slider in the app, its value wins over the variable.

### For one model only

This works on every system, needs no restart and leaves other models as they
are. Put this in a file named `Modelfile`:

```
FROM qwen3.5:4b
PARAMETER num_ctx 32768
```

Then, in the same folder:

```sh
ollama create qwen3.5:4b-32k -f Modelfile
```

Use `qwen3.5:4b-32k` instead of `qwen3.5:4b` from here on: the original keeps
its smaller context. The new model's `num_ctx` wins over the app's setting and
the variable.

### Check it

Load the model once, then look under `CONTEXT`, which should read `32768`:

```sh
ollama run qwen3.5:4b "hi"
ollama ps
```

If you made a model with a `Modelfile`, load that one instead:

```sh
ollama run qwen3.5:4b-32k "hi"
ollama ps
```

`drsh doctor` ([step 5](#5-check-the-setup)) shows the size in use too, and
warns when it is too small.

## 3. Point drsh at Ollama

```sh
drsh setup model
```

1. Choose **Ollama**. Typing `ollama` finds it. It needs no key.
2. Pick `qwen3.5:4b` from the list of models you have pulled, or
   `qwen3.5:4b-32k` if you made it in step 2.
3. On the review screen, press Enter to check and save. Nothing is saved before
   this.

drsh then prints `saved` with the path of each file it wrote.

Or do the same in one command:

```sh
drsh login --provider ollama --model qwen3.5:4b
```

With the model made in step 2:

```sh
drsh login --provider ollama --model qwen3.5:4b-32k
```

Either way drsh first checks that Ollama has the model. If not, nothing is
saved, and the menus let you pick another. The check uses no tokens and does not
load the model.

If Ollama listens on another host or port, add
`--base-url http://<host>:<port>/v1` to that command, or choose **Custom
endpoint** in the menus and enter the address.

After saving, a note says that whether a run needs a key was not verified. That
is normal for an Ollama of your own, which needs none.

If Ollama sits behind a proxy that wants a key, a login without one fails and
says so, even where the proxy lets anyone list the models. To give the key:

- at `http://localhost:11434/v1`, run `drsh login --new-key` and choose
  **Ollama**. It asks for the key.
- at another address, add `--base-url` and `--key-stdin` to the command above
  and pipe the key in, or choose **Custom endpoint** in the menus.

## 4. Choose a search

The default public search needs no setup, so you can skip this step for a first
try. Public servers often refuse automated queries, though. For regular use, run
your own SearXNG in Docker:

```sh
drsh setup search
```

1. Choose **local SearXNG in Docker**.
2. On the review screen, press Enter to check and save. The first time, the
   search line says SearXNG is not running yet, which is expected.
3. drsh prints a `docker compose … up -d` command. **Run it now**, before the
   next step. It starts SearXNG, and Docker restarts it from then on.

The page reader needs no setup: the built-in one is the default.

## 5. Check the setup

```sh
drsh doctor
```

Look for these lines:

```
✓ model    localhost lists qwen3.5:4b; whether a run needs a key was not verified
✓ context  32768 tokens in Ollama
✓ scraper  direct scraped a page
```

The `model` line shows `✗` if Ollama no longer has the model. It does not run
the model. Ollama itself needs no key, so its note about one is expected; if a
proxy in front of Ollama refuses requests without a key, the line shows `✗` and
says so.

The `context` line loads the model, which can take up to a minute. If it starts
with `!`, the context is too small for a fact-checked run: do what the line
under it says, then run `drsh doctor --only model`, which checks these first two
lines alone. If there is no `context` line,
Ollama did not load the model within a minute, did not say its context, or the
model is one of Ollama's cloud models. After a slow load, running it again
can show it.

With your own SearXNG there is also `✓ search   http://localhost:8888
answered`. If it says `unreachable`, SearXNG is not running: go back to step 4
and run the `docker compose` command. It may need a few seconds to start.

With public search, the line starts with `!`, a warning, when a server answers,
and with `✗` when they all refuse.

## 6. Ask a first question

Start with an instant answer. It makes one search and usually one model call,
and is **not fact-checked**:

```sh
drsh --mode instant --effort none -p "What is a mixture-of-experts model?"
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
drsh --mode quick --effort none -p "How does quantization affect small language models?"
```

On a terminal, drsh shows its plan first. Press Enter to start. It then
searches, analyzes, checks the claims and writes the report. The end of our
`qwen3.5:4b` run looked like this:

```
RESEARCH COMPLETE                                             18:59
sources     9 (6 fetched, 3 snippet only)      tokens  73.9k
confidence  low
fact-check  1 partly supported · 9 not enough evidence
```

The run finished, but the report says only that the sources do not support a
firm answer. The model read relevant pages, then backed several claims with
quotes that are not in them, so drsh did not accept those claims. A model this
small is better kept for instant answers.

Read the audit before relying on a report. It shows each claim, its verdict and
the quote behind it:

```sh
drsh audit reports/<run>/<run>.json
```

## Common problems

**`doctor` cannot reach the model.** Check that Ollama is running and that the
address ends in `/v1`.

**drsh says the model `is not in the model list of localhost`.** The name is
wrong, or the model was removed. The message names up to five models Ollama has.
Pull the one you want ([step 1](#1-pull-a-model)), or pick another with
`drsh model`.

**The model list shows `connection refused`.** Ollama is not running. Start it
and choose Ollama again.

**Setup says `no models installed in Ollama`.** Pull one
([step 1](#1-pull-a-model)), then choose Ollama again.

**`ollama serve` says the address is already in use**, or on Windows `Only one
usage of each socket address`. Ollama is already running. Restart that one with
the larger context ([step 2](#2-raise-the-context-window)).

**A step sits on "thinking" for minutes.** Add `--effort none`. Without it,
a model that thinks can spend many minutes on one step without a GPU.

**The report has no supported claims.** `drsh audit` shows `0/0 claims
supported` when the model could not return its analysis in the form drsh needs,
or `0/4` when no claim passed the check. Ignore the report, whatever its
confidence says, and use another model.

**Searches are refused.** Public search servers often refuse automated queries.
[Use your own](#4-choose-a-search).

**The run stops with "the server's context is too small for this call"**, or
"the prompt is longer than the context length currently available to the
model". Raise it ([step 2](#2-raise-the-context-window)), then continue with the
`drsh --resume` command the error shows. If it shows none, run the question
again.

**The answer ignores the sources.** With current Ollama this is not the context:
a prompt that does not fit is refused with the error above. Try a larger model.
An older Ollama may cut the prompt short without an error: update it, or check
`CONTEXT` in `ollama ps`.

Timeouts, follow-up questions and settings that override `setup` are covered in
[Run deep research with local models](local-models.md#common-problems).
