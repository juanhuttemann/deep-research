# Run deep research with local models

drsh works with a local server that speaks the OpenAI API: llama.cpp, vLLM,
LM Studio or Ollama. The model runs on your machine. Web searches still go to
your search service, and drsh still fetches pages from the web.

New to local models? [Run deep research locally with Ollama](ollama.md) goes
through one server step by step. This page covers what all of them share.

## Prerequisites

- `drsh` installed ([Quick install](../README.md#quick-install)).
- One of the servers below, with a model downloaded.
- A search: the default public SearXNG needs no setup, or
  [run your own](services.md).
- A large enough context window. drsh sends page text to the model: in two
  `standard` runs the largest prompts were about 58,000 characters, roughly
  15,000 tokens, before the answer. Start with 32,000 tokens or more.

## Start a server

Use one of these. The ports are each server's usual default; check your
server's documentation if yours differs.

| Server | Start it | Base URL |
| ------ | -------- | -------- |
| llama.cpp | `llama-server -m model.gguf -c 32768 --jinja --port 8080` | `http://localhost:8080/v1` |
| vLLM | `vllm serve <model>` | `http://localhost:8000/v1` |
| LM Studio | `lms load <model> --context-length 32768`, then `lms server start --port 1234`. Set [`concurrency: 1`](#slow-models) in drsh | `http://localhost:1234/v1` |
| Ollama | `OLLAMA_CONTEXT_LENGTH=32768 ollama serve` | `http://localhost:11434/v1` |

The Ollama command is for Linux and macOS. In PowerShell:

```powershell
$env:OLLAMA_CONTEXT_LENGTH='32768'; ollama serve
```

`$env:` lasts for the whole PowerShell session, not one command. In cmd, run
`set OLLAMA_CONTEXT_LENGTH=32768`, then `ollama serve`.

If Ollama is already running, as it usually is on Windows, `ollama serve` fails:
see [Raise the context window](ollama.md#2-raise-the-context-window).

## Point drsh at it

In a terminal:

```sh
drsh setup model
```

For Ollama, choose **Ollama** and pick a model. For the others, choose the
custom endpoint, enter the base URL, press Enter at the key prompt if your
server takes none, and pick a model from the list. Then press Enter on the
review screen to save. `drsh setup search` changes the search.

Or without the menus. The model ID is the one your server lists at `/models`:

```sh
# Ollama
drsh login --provider ollama --model <model>
# the others
echo "" | drsh login --provider custom --base-url http://localhost:8080/v1 --model <model> --key-stdin
# then
drsh doctor
```

These work in PowerShell too. In cmd, leave out the `#` lines and replace
`echo "" |` with `echo. |`: cmd would send the quotes as the key.

The login and `drsh doctor` both check that the server lists the model, without
running it. `drsh doctor` should show `✓ model  localhost lists <model>; whether a
run needs a key was not verified`, and the login ends with the same note. That is
normal for a server that needs no key; one that refuses requests without a key
[shows `✗`](usage.md#the-model-line). With Ollama, llama.cpp,
or a model loaded in LM Studio, a [`context` line](usage.md#the-context-line)
shows the context in use, and warns below 16,384 tokens. With LM Studio it also
warns when parallel calls may share that context: set `concurrency: 1`. After
changing the model or the server's settings, `drsh doctor --only model` checks
these two lines alone, without a search.

## Example

Start with an instant run. It makes one search and one model call, and is
**not fact-checked**:

```sh
drsh --mode instant -p "What is a mixture-of-experts model?"
```

Then try a fact-checked run, one model call at a time:

```sh
drsh --mode quick --concurrency 1 -p "How does quantization affect small language models?"
```

A fact-checked run makes several long model calls. Small models may return
answers drsh cannot use or judge claims poorly, so read the audit
(`drsh audit <report>.json`) before relying on a report.

## Slow models

Give a slow machine more time, in `config.yaml` in the
[config directory](configuration.md):

```yaml
model_call_timeout: 600s   # how long a call may stay silent
run_timeout: 2h
concurrency: 1             # one model call at a time
```

## Common problems

**`doctor` cannot reach the model.** Check the server is running, the port is
right and the base URL ends in `/v1`.

**The model `is not in the model list of` the server.** Check the ID against the
ones the message names. With LM Studio, load the model first if just-in-time
loading is off: it then lists only loaded models. Some proxies, such as LiteLLM,
can serve models they do not list. For those, set the
three variables below instead of logging in: a run uses them without this check.
`drsh doctor` still shows `✗` for the model.

**drsh still uses another provider.** Environment variables win over what
`setup` saved. Unset `OPENAI_BASE_URL`, `OPENAI_MODEL` and `OPENAI_API_KEY`,
also in the config directory's `.env`. For a one-off run you can set them
instead (`OPENAI_API_KEY` must not be empty; any value works for a server
that takes no key):

```sh
OPENAI_BASE_URL=http://localhost:8000/v1 OPENAI_MODEL=<model> OPENAI_API_KEY=none drsh -p "question"
```

In PowerShell:

```powershell
$env:OPENAI_BASE_URL='http://localhost:8000/v1'
$env:OPENAI_MODEL='<model>'
$env:OPENAI_API_KEY='none'
drsh -p "question"
```

`$env:` lasts for the whole PowerShell session, so later runs use this server
too. Close the window, or clear the variables:

```powershell
Remove-Item Env:OPENAI_BASE_URL, Env:OPENAI_MODEL, Env:OPENAI_API_KEY
```

In cmd, use `set "OPENAI_BASE_URL=http://localhost:8000/v1"` and so on, one per
line. These also last until you close the window.

**Context window errors.** Current Ollama refuses a prompt that does not fit:

```
the prompt is longer than the context length currently available to the model; shorten the prompt, adjust the context length in settings, or use a model with a longer context length
```

Raise the server's context size: `OLLAMA_CONTEXT_LENGTH` or `num_ctx` for Ollama
([how, on each system](ollama.md#2-raise-the-context-window)),
`lms load --context-length` for LM Studio, `-c` for llama.cpp
([Start a server](#start-a-server)). `drsh doctor` shows the size in use for
all three.

With these three, drsh reads the loaded model's context before each call and
asks for no more output than fits after the prompt, whose size it estimates
with a margin. If the prompt leaves almost no room for an answer, the call is not sent and the run
stops with "the server's context is too small for this call". With Ollama this
starts once the model is loaded, so the first call may go without it.

When the server refuses a prompt as too
long, drsh asks once more with a smaller output limit or none, and stops if
that is refused too. A refusal sent inside a stream stops at once. The error
gives the context size if the server names it. After raising it, continue with
the `drsh --resume` command the error shows; if it shows none, as when the
plan itself was refused, run the question again.

**Answers that ignore the sources.** Older versions of Ollama, and some other
servers, may cut a long prompt short without an error, so the model never sees
part of the sources. Check the context size as above. If it is large enough, try
a larger model.

**Calls time out.** Raise `model_call_timeout` as above.

**A call sits on "waiting for the model to start" for minutes, then `Engine
protocol predict request failed`.** LM Studio can stop answering after drsh's
parallel calls. Reload the model, then make one call at a time: add
`--concurrency 1` to the run, or set `concurrency: 1` in `config.yaml`. The
likely reason is that parallel calls share one context: finished calls keep
their prompts in it, and a new one waits for room that never comes.

When a local server sends nothing for `model_call_timeout`, drsh asks once more
with double the wait, after its other model calls have ended, and makes one
call at a time for the rest of the run. If that gets nothing either, the call
fails with `the local model server stopped answering`, and later calls are tried
once each until the server answers. With `model_call_retries: 0`, the call fails
without being asked again. If the model is only slow to start, raise
`model_call_timeout`.

A silent call may wait longer while another call of the same step is receiving
its answer, since the server may be taking them in turn. drsh checks again every
`model_call_timeout`, and gives up on the silent call when no other is still
receiving, or after five times `model_call_timeout` in all. The retry above
follows in either case.

**`ask` or follow-up questions fail with a tool error.** These need tool
calls; research runs do not. Use a model that supports them. For vLLM, start
it with `--enable-auto-tool-choice` and the `--tool-call-parser` for your
model ([vLLM's guide](https://docs.vllm.ai/en/latest/features/tool_calling/)).
For llama.cpp, use `--jinja`.

**The server refuses `reasoning_effort`.** drsh drops the level and continues
([Reasoning effort](configuration.md#reasoning-effort)).

**Plans have no thinking in LM Studio.** With a model that can only turn
thinking on or off, drsh sends the `low` and `minimal` levels as off. Set
`reasoning_effort.plan` (and `clarify`, `follow_up`) to `medium` to turn it on.
