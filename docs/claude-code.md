# Deep research in Claude Code with drsh

The drsh plugin adds an [Agent Skill](../skills/deep-research/SKILL.md) to
Claude Code. Ask a research question and Claude runs `drsh`, waits for it and
reports the fact-checked answer with its sources. The run uses the model and
search you set up in drsh, so it spends your drsh provider's requests on top
of what the Claude Code session itself uses.

## Prerequisites

- [Claude Code](https://claude.com/claude-code).
- The `drsh` binary on your `PATH` ([install it](../README.md#quick-install)).
  The plugin does not ship it.
- A model and search set up with `drsh setup`. Run it yourself in a terminal:
  it is interactive, and your API key should not go into a chat.

## Set up

1. Set drsh up and check it:

   ```sh
   drsh setup
   drsh doctor
   ```

   `doctor` checks the model, search and page reader. Fix any `✗` line before
   going on.

2. In Claude Code, install the plugin:

   ```
   /plugin install deep-research --marketplace juanhuttemann/deep-research
   ```

   Before Claude Code 2.1.275, use two commands:

   ```
   /plugin marketplace add juanhuttemann/deep-research
   /plugin install deep-research@deep-research
   ```

To use your Claude subscription as drsh's model too, see
[Claude](configuration.md#claude). Those runs count against your plan.

## Example

Ask Claude:

```
Use deep research: did DeepSeek train its R1 reasoning model for under 6 million dollars?
```

The skill then:

1. looks through earlier runs for one that covers the question, and asks
   before using it or starting another;
2. runs `drsh doctor`;
3. starts the run in the background (`drsh -p "…" --jsonl`) and waits, which
   takes minutes;
4. answers from the report, with its citations, its confidence and the claims
   the fact-check did not confirm.

Completed runs are kept in `~/.deep-research/runs`. Ask a follow-up question
and Claude can answer it from the pages that run already read, with
`drsh ask`. Those answers are not fact-checked.

You can steer the run in your request: ask for a quick or deep run, for
certain sites only, for a comparison table, or to see the plan before it
searches.

## Watch a run in the browser

Add this to `config.yaml` in the [config directory](configuration.md):

```yaml
live_runs: true
```

Then run `drsh serve`. Runs Claude starts show up on the page, watch-only
([details](usage.md#watching-runs-started-elsewhere)).

## Common problems

**Claude says drsh is not installed.** Claude Code's shell does not find it.
Check `drsh --version` in a new terminal. The Linux and macOS installer puts
it in `~/.local/bin` and says how to add that to your `PATH` if it is missing.
Restart Claude Code afterwards.

**The skill reports a missing or rejected key.** Run `drsh setup` in your own
terminal, then ask again.

**Searches are refused or come back thin.** The default public SearXNG
instances often rate-limit. [Run your own](services.md) or pick a hosted
search with `drsh setup search`.

**The run takes a long time.** That is normal for research. Ask for a quick
run for a narrow question.

**An unknown command or flag.** The skill needs a recent drsh. Run
`drsh update`.

## Other agents

Codex, Cursor, Gemini CLI, OpenCode and other agents that read Agent Skills
can use the same skill:

```sh
npx skills add juanhuttemann/deep-research
```

Or copy `skills/deep-research/` into the agent's skills directory. Pi has a
[native extension](../integrations/pi/README.md).
