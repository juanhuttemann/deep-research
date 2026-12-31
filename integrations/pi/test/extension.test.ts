import assert from "node:assert/strict";
import { chmodSync, existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, symlinkSync, utimesSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { basename, dirname, join, relative, resolve } from "node:path";
import { test } from "node:test";
import { Agent, type AgentTool } from "@earendil-works/pi-agent-core";
import { createAssistantMessageEventStream } from "@earendil-works/pi-ai";
import { getKeybindings, visibleWidth } from "@earendil-works/pi-tui";
import { initTheme, type Theme } from "@earendil-works/pi-coding-agent";
import { capList } from "../src/caps.ts";
import type { SettingsMenu } from "../src/menu.ts";
import { outcomeLines, type ResearchDetails } from "../src/render.ts";
import { implied, step, valueLabel } from "../src/settings.ts";
import { events, fakeDrsh, fakeStream, fixture, here, model, plain, serve, settings, type Call, tempDir } from "./helpers.ts";

// The extension's state across calls, through a stand-in for Pi's API: the
// tools and commands it registers, the session entries it appends, and a
// context with no UI, on drsh's own model, so no bridge is needed.

type Tool = { name: string; parameters: { properties: Record<string, unknown> }; execute: (...a: unknown[]) => Promise<any>; renderResult?: (...a: unknown[]) => { render(width: number): string[] } };
type Handler = (event: unknown, ctx: unknown) => Promise<void>;
type Renderer = (message: unknown, options: unknown, theme: unknown) => { render(width: number): string[] } | undefined;

function fakePi() {
	const tools = new Map<string, Tool>();
	const commands = new Map<string, { handler: (args: string, ctx: unknown) => Promise<void> }>();
	const handlers = new Map<string, Handler>();
	const notes: string[] = [];
	const renderers = new Map<string, Renderer>();
	const entries = [{ type: "custom", customType: "deep-research-model", data: { kind: "drsh" } }];
	// prompts: what the extension sent the agent as the user's message.
	const prompts: { text: string; deliverAs?: string }[] = [];
	const pi = {
		getThinkingLevel: () => "high",
		registerTool: (t: Tool) => tools.set(t.name, t),
		registerCommand: (name: string, c: { handler: (args: string, ctx: unknown) => Promise<void> }) => commands.set(name, c),
		on: (name: string, h: Handler) => handlers.set(name, h),
		appendEntry: (customType: string, data: unknown) => entries.push({ type: "custom", customType, data: data as { kind: "drsh" } }),
		sendMessage: (_message: unknown, _options?: unknown) => {},
		sendUserMessage: (text: string, options?: { deliverAs?: string }) => void prompts.push({ text, deliverAs: options?.deliverAs }),
		registerMessageRenderer: (type: string, r: Renderer) => renderers.set(type, r),
	};
	const ctx = {
		hasUI: false,
		ui: { notify: (m: string) => notes.push(m), setStatus: () => {}, setWidget: () => {} },
		sessionManager: { getBranch: () => entries },
		modelRegistry: {},
		isIdle: () => true,
	};
	return { pi, ctx, tools, commands, handlers, notes, renderers, prompts };
}

// load imports the extension with DRSH_BIN set, which it reads when loaded.
async function load(bin: string, o: { searchCheckMs?: number } = {}) {
	const f = fakePi();
	const was = process.env.DRSH_BIN;
	process.env.DRSH_BIN = bin;
	try {
		const { default: deepResearch } = await import(`../src/index.ts?bin=${encodeURIComponent(bin)}`);
		deepResearch(f.pi, o);
	} finally {
		if (was === undefined) delete process.env.DRSH_BIN;
		else process.env.DRSH_BIN = was;
	}
	await f.handlers.get("session_start")?.({}, f.ctx);
	return f;
}

function withEnv<T>(env: Record<string, string>, f: () => Promise<T>): Promise<T> {
	const was = Object.fromEntries(Object.keys(env).map((k) => [k, process.env[k]]));
	Object.assign(process.env, env);
	return f().finally(() => {
		for (const [k, v] of Object.entries(was)) {
			if (v === undefined) delete process.env[k];
			else process.env[k] = v;
		}
	});
}

// drsh installed after the session started was found by /research and
// /research-doctor, but the agent kept the stand-in tool until it called
// it once and was told to call again.
test("drsh installed mid-session replaces the stand-in wherever it is first found", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-bin-"));
	const bin = join(dir, "drsh");
	try {
		const f = await load(bin);
		assert.deepEqual(Object.keys(f.tools.get("deep_research")?.parameters.properties ?? {}), ["question"], "the stand-in");
		assert.equal(f.tools.has("research_ask"), false);
		// A wrapper, not a copy: the fake reads its fixtures beside itself.
		writeFileSync(bin, `#!/bin/sh\nexec "${process.execPath}" "${fakeDrsh}" "$@"\n`);
		chmodSync(bin, 0o755);
		await f.commands.get("research-doctor")?.handler("", f.ctx);
		assert.ok("topics" in (f.tools.get("deep_research")?.parameters.properties ?? {}), "the real tool, with drsh's settings");
		assert.ok(f.tools.has("research_ask"));
		const g = await load(bin);
		assert.ok("topics" in (g.tools.get("deep_research")?.parameters.properties ?? {}), "and at the next session's start");
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A run stopped after a finished one became the session's last run, and
// research_ask with no run path said no run had happened.
test("research_ask still reads the last run with a report after a later run is stopped", async () => {
	const runs = mkdtempSync(join(tmpdir(), "pi-dr-runs-"));
	const log = join(runs, "args.log");
	writeFileSync(log, "");
	try {
		await withEnv({ DEEP_RESEARCH_PI_RUNS: runs, FAKE_LOG: log, FAKE_RUN_STEM: "run-2" }, async () => {
			const f = await load(fakeDrsh);
			const research = f.tools.get("deep_research");
			assert.ok(research);
			const done = await research.execute("1", { question: "Is Go faster?", answers: [] }, undefined, undefined, f.ctx);
			assert.equal(done.details.outcome.status, "complete");
			const first = done.details.outcome.artifacts.find((p: string) => p.endsWith("run-2.json"));
			assert.ok(first, "the completed run published its suffixed JSON artifact");
			assert.match(done.content[0].text, /Confidence: medium\./);
			const abort = new AbortController();
			setTimeout(() => abort.abort(), 300);
			const stopped = await withEnv({ FAKE_HANG: "1" }, () =>
				research.execute("2", { question: "Is Rust faster?", answers: [] }, abort.signal, undefined, f.ctx),
			);
			assert.equal(stopped.details.outcome.status, "cancelled");
			const r = await f.tools.get("research_ask")?.execute("3", { question: "Which benchmark?" }, undefined, undefined, f.ctx);
			assert.equal(r.details.run, first);
			assert.ok(readFileSync(log, "utf8").includes(JSON.stringify(["ask", first, "-p", "Which benchmark?"])));
		});
	} finally {
		rmSync(runs, { recursive: true, force: true });
	}
});

// Pi's /tree moves to another branch of the session and says so with
// session_tree, not session_start: the report, run and model of the branch
// left behind stayed in force, and research_ask read a report the branch
// now in effect never had.
test("research_ask follows the branch /tree moves to", async () => {
	const runs = mkdtempSync(join(tmpdir(), "pi-dr-tree-"));
	try {
		await withEnv({ DEEP_RESEARCH_PI_RUNS: runs }, async () => {
			const f = await load(fakeDrsh);
			const done = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?", answers: [] }, undefined, undefined, f.ctx);
			assert.equal(done.details.outcome.status, "complete");
			const all = f.ctx.sessionManager.getBranch();
			const before = all.slice(0, 1);
			f.ctx.sessionManager.getBranch = () => before;
			await f.handlers.get("session_tree")?.({ type: "session_tree" }, f.ctx);
			await assert.rejects(
				f.tools.get("research_ask")!.execute("2", { question: "Which benchmark?" }, undefined, undefined, f.ctx),
				/no research run in this session has written a report yet/,
			);
			f.ctx.sessionManager.getBranch = () => all;
			await f.handlers.get("session_tree")?.({ type: "session_tree" }, f.ctx);
			const r = await f.tools.get("research_ask")!.execute("3", { question: "Which benchmark?" }, undefined, undefined, f.ctx);
			assert.ok(String(r.details.run).endsWith("run.json"), JSON.stringify(r.details));
		});
	} finally {
		rmSync(runs, { recursive: true, force: true });
	}
});

// /research took its run slot only after its prompts, so a second /research
// typed while the first waited on its question also passed the check; the
// first to end freed the slot while the other went on, past /research-stop.
test("a /research waiting on its prompts holds off a second one", async () => {
	const f = await load(fakeDrsh);
	let answer: (v: string | undefined) => void = () => {};
	const ctx = {
		...f.ctx,
		hasUI: true,
		ui: { ...f.ctx.ui, input: () => new Promise<string | undefined>((r) => (answer = r)) },
	};
	const research = f.commands.get("research")!.handler;
	const stop = f.commands.get("research-stop")!.handler;
	const first = research("", ctx);
	await new Promise((r) => setImmediate(r));
	await research("", ctx);
	assert.ok(f.notes.some((n) => /already going/.test(n)), `second /research was not held off: ${JSON.stringify(f.notes)}`);
	await stop("", ctx);
	answer(undefined);
	await first;
	f.notes.length = 0;
	await stop("", ctx);
	assert.ok(f.notes.some((n) => /No research run is going/.test(n)), "the slot was not freed when the first ended");
});

// research_ask stopped with Esc read as a failure with no reason at all:
// "drsh ask failed: ".
test("a cancelled research_ask says it was cancelled", async () => {
	const f = await load(fakeDrsh);
	const abort = new AbortController();
	abort.abort();
	await assert.rejects(
		f.tools.get("research_ask")!.execute("1", { question: "Which benchmark?", run: "/r/run.json" }, abort.signal, undefined, f.ctx),
		/research_ask was cancelled/,
	);
});

// On the settings screen with depth at instant, ←/→ on a row instant holds
// dropped its "(held by the depth)" and showed the held value as if chosen:
// the press was kept as a choice that the depth overrode for this run and
// that would take effect unseen once the depth changed. Enter on the row
// did the same through its option list.
test("a row the depth holds is not changed by the arrows or Enter, and the screen says why", async () => {
	const f = await load(fakeDrsh);
	const plain = { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t } as unknown as Theme;
	const [up, down, right, left, enter, esc] = ["\x1b[A", "\x1b[B", "\x1b[C", "\x1b[D", "\r", "\x1b"];
	// The presses of → that take depth from its default to instant. The
	// first ↓ goes to the question row, the second to depth.
	const mode = settings().find((x) => x.key === "mode")!;
	const values = mode.choices.map((o) => o.value);
	const toInstant = (values.indexOf("instant") - values.indexOf(mode.value) + values.length) % values.length;
	// The keys pressed on the screen; "snap" takes a copy of it there.
	const snap = "snap";
	const keys = [down, down, ...Array(toInstant).fill(right), down, right, left, snap, enter, snap, up, right, down, right, snap, esc];
	const screens: string[][] = [];
	let selects = 0;
	const ctx = {
		...f.ctx,
		hasUI: true,
		mode: "tui",
		ui: {
			...f.ctx.ui,
			input: async () => "a question",
			select: async () => {
				selects++;
				return undefined;
			},
			custom: <T>(factory: (tui: unknown, theme: Theme, kb: unknown, done: (r: T) => void) => SettingsMenu) =>
				new Promise<T>((resolve) => {
					const menu = factory(undefined, plain, getKeybindings(), resolve);
					for (const k of keys.splice(0)) {
						if (k === snap) screens.push(menu.render(100).map((l) => l.trim()));
						else menu.handleInput(k);
					}
				}),
		},
	};
	await f.commands.get("research")!.handler("", ctx);
	const row = (screen: string[], label: string) => screen.find((l) => l.replace(/^→ /, "").startsWith(label)) ?? "";
	const [arrows, entered, after] = screens;
	assert.match(row(arrows, "depth:"), /instant/, arrows.join("\n"));
	const topics = settings().find((x) => x.key === "topics")!;
	const label = (v: string) => `sub-topics: ${valueLabel(topics, v)}`;
	assert.equal(row(arrows, "sub-topics:").replace(/^→ /, ""), label(implied(settings(), { mode: "instant" }).topics), "the arrows moved a held row");
	// Why, under the last option, not as a notice above the screen.
	const why = /holds every option at its least: pick another depth to change sub-topics/;
	for (const screen of [arrows, entered]) {
		const at = screen.findIndex((l) => why.test(l));
		assert.ok(at > screen.findIndex((l) => l.includes("clarify:")), screen.join("\n"));
	}
	assert.equal(selects, 0, "Enter on a held row opened its option list");
	assert.deepEqual(f.notes, [], "the reason went to a notice");
	// Off instant, the row is free and shows the configured value, not a
	// press made while it was held, and the reason is gone.
	assert.doesNotMatch(row(after, "depth:"), /instant/, after.join("\n"));
	assert.equal(row(after, "sub-topics:").replace(/^→ /, ""), label(step(topics, topics.value, 1)), "a press made while held came into force");
	assert.ok(!after.some((l) => why.test(l)), after.join("\n"));
});

// Pi's RPC mode has dialogs (hasUI) but draws no custom component: its
// custom() answers undefined, and /research read .kind off that.
test("/research outside the terminal falls back to the plain settings select", async () => {
	const f = await load(fakeDrsh);
	const titles: string[] = [];
	const ctx = {
		...f.ctx,
		hasUI: true,
		mode: "rpc",
		ui: {
			...f.ctx.ui,
			input: async () => "a question",
			custom: async () => undefined,
			select: async (title: string) => {
				titles.push(title);
				return undefined;
			},
		},
	};
	await f.commands.get("research")!.handler("", ctx);
	assert.deepEqual(titles, ["deep-research settings"]);
});

// The tool call's view ticks for its spinner, and kept ticking while the plan
// waited on the user's review: the same still view sent ten times a second.
test("a tool call sends no ticks while the plan waits on the user", async () => {
	const f = await withEnv({ FAKE_QUESTIONS: "none" }, () => load(fakeDrsh));
	let updates = 0;
	let during = -1;
	const ctx = {
		...f.ctx,
		hasUI: true,
		ui: {
			...f.ctx.ui,
			theme: { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t },
			setWidget: () => {},
			select: async (title: string) => {
				if (title === "deep-research settings") return "▶ Start";
				const before = updates;
				await new Promise((r) => setTimeout(r, 600));
				during = updates - before;
				return "▶ Run this plan";
			},
		},
	};
	const tool = f.tools.get("deep_research")!;
	await withEnv({ FAKE_QUESTIONS: "none" }, () =>
		tool.execute("id", { question: "q", review_plan: true }, undefined, () => updates++, ctx),
	);
	assert.equal(during, 0, `${during} updates while the review was open`);
	assert.ok(updates > 0, "the run itself sent no updates");
});

// Pi runs one submitted command at a time, and /research awaited its whole
// run: /research-stop typed during it waited behind the run and never
// stopped it. The handler now returns once the run has started.
test("/research returns once its run starts, so /research-stop can end it", async () => {
	await withEnv({ FAKE_HANG: "1", FAKE_QUESTIONS: "none" }, async () => {
		const f = await load(fakeDrsh);
		const sent: string[] = [];
		f.pi.sendMessage = (m: unknown) => void sent.push((m as { content: string }).content);
		let running = false;
		const ctx = {
			...f.ctx,
			hasUI: true,
			ui: {
				...f.ctx.ui,
				theme: { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t },
				setWidget: (_k: string, lines?: string[]) => {
					if (lines?.some((l) => l.includes("Research"))) running = true;
				},
				input: async () => "a question",
				select: async (title: string, options: string[]) => (title === "Review the plan" ? options[0] : "▶ Start"),
			},
		};
		const stop = f.commands.get("research-stop")!.handler;
		const handled = f.commands.get("research")!.handler("", ctx);
		try {
			let timer: NodeJS.Timeout | undefined;
			const late = new Promise((r) => (timer = setTimeout(() => r("still waiting"), 3000)));
			const first = await Promise.race([handled.then(() => "returned"), late]);
			clearTimeout(timer);
			assert.notEqual(first, "still waiting", "/research held the command slot for the run");
			const deadline = Date.now() + 3000;
			while (!running && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
			assert.ok(running, "the run never started");
			await stop("", ctx);
			while (!sent.length && Date.now() < deadline + 3000) await new Promise((r) => setTimeout(r, 20));
			assert.match(sent[0] ?? "", /cancelled/, `the run did not end as cancelled: ${JSON.stringify(sent)}`);
		} finally {
			// A failure must not leave the hanging drsh holding the test open.
			await stop("", ctx);
			await handled;
		}
		f.notes.length = 0;
		await f.commands.get("research-stop")!.handler("", ctx);
		assert.ok(f.notes.some((n) => /No research run is going/.test(n)), "the run's slot was not freed when it ended");
	});
});

// A stopped run kept a checkpoint, but only the agent could continue it,
// through deep_research's resume: the user had no command for it.
test("/research-resume continues the last stopped run from its checkpoint", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-resume-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_HANG: "1", FAKE_QUESTIONS: "none", FAKE_LOG: log }, async () => {
			const f = await load(fakeDrsh);
			const sent: string[] = [];
			f.pi.sendMessage = (m: unknown) => void sent.push((m as { content: string }).content);
			const ctx = {
				...f.ctx,
				hasUI: true,
				ui: {
					...f.ctx.ui,
					theme: { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t },
					setWidget: (key: string, lines?: string[]) => void (key === "deep-research" && (widget = lines?.join("\n") ?? "")),
					input: async () => "a question",
					select: async (title: string, options: string[]) => (title === "Review the plan" ? options[0] : "▶ Start"),
				},
			};
			let widget = "";
			const stop = f.commands.get("research-stop")!.handler;
			const resume = f.commands.get("research-resume")!.handler;
			await resume("", ctx);
			assert.ok(f.notes.some((n) => /No research run in this session yet/.test(n)), JSON.stringify(f.notes));
			// Each run hangs until stopped. Wait for its phase on the view: the
			// fake takes SIGINT only from then, and a stop before it (on a
			// slow runner) killed it with no checkpoint saved.
			const runs = () => (existsSync(log) ? readFileSync(log, "utf8").trim().split("\n").map((l) => JSON.parse(l) as string[]) : []);
			const started = async (n: number) => {
				const deadline = Date.now() + 10000;
				const ran = () => runs().filter((a) => !a.includes("--plan-only") && !a.includes("--clarify-only")).length;
				while ((ran() < n || !widget.includes("Research")) && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
			};
			const ended = async (n: number) => {
				const deadline = Date.now() + 10000;
				while (sent.length < n && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
			};
			try {
				await f.commands.get("research")!.handler("", ctx);
				await started(1);
				await stop("", ctx);
				await ended(1);
				assert.match(sent[0] ?? "", /\/research-resume/, "the cancelled run did not say how to resume");
				await resume("", ctx);
				await started(2);
				const last = runs().at(-1) ?? [];
				const checkpoint = /Checkpoint: (\S+?)\.? /.exec(sent[0])?.[1];
				assert.ok(checkpoint && last.includes(`--resume=${checkpoint}`), `resumed with ${JSON.stringify(last)}, want --resume=${checkpoint}`);
			} finally {
				await stop("", ctx);
				await ended(2);
			}
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// With nothing of its own to resume, a session said so and left the user to
// find the checkpoint's path outside Pi.
test("/research-resume lists stopped runs when the session has none to resume", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-resume-pick-"));
	const log = join(dir, "args.log");
	const runs = join(dir, "runs");
	const save = (name: string, question: string, at: number) => {
		mkdirSync(join(runs, name), { recursive: true });
		const path = join(runs, name, "run.abc.partial.json");
		writeFileSync(path, JSON.stringify({ question, plan: [{ name: "Benchmarks" }] }));
		utimesSync(path, at, at);
		return path;
	};
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: runs }, async () => {
			const f = await load(fakeDrsh);
			let sent = 0;
			f.pi.sendMessage = () => void sent++;
			let choose: (options: string[]) => string | undefined = () => undefined;
			const { ctx, seen } = uiCtx(f, (title, options) => (title === "Stopped research runs" ? choose(options) : undefined));
			const resume = f.commands.get("research-resume")!.handler;
			const resumed = () => logged(log).flatMap((a) => a.filter((x) => x.startsWith("--resume=")));
			const ended = async (n: number) => {
				const deadline = Date.now() + 10000;
				while (sent < n && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
				assert.equal(sent, n, "the resumed run did not end");
			};

			await resume("", ctx);
			assert.ok(f.notes.some((n) => n.includes(`No research run in this session yet, and no stopped runs were found in ${runs}; /research-resume <checkpoint path>`)), JSON.stringify(f.notes));
			assert.deepEqual(seen.titles, [], "an empty list was shown");

			const old = save("a", "Is Go faster?", 1000);
			save("b", "Is Rust faster?", 2000);
			await resume("", ctx);
			assert.deepEqual(seen.options.get("Stopped research runs")?.[0].map((o) => o.replace(/^\S+ \S+ {2}/, "")), ["Is Rust faster?", "Is Go faster?"]);
			assert.deepEqual(resumed(), [], "closing the list still resumed");

			choose = (options) => options[1];
			await resume("", ctx);
			await ended(1);
			assert.deepEqual(resumed(), [`--resume=${old}`]);

			// That run completed, so the session's last run has nothing left:
			// the list is back.
			await resume("", ctx);
			await ended(2);
			assert.equal(seen.options.get("Stopped research runs")?.length, 3);

			// A path given is resumed with no list.
			await resume(old, ctx);
			await ended(3);
			assert.equal(seen.options.get("Stopped research runs")?.length, 3);
			assert.deepEqual(resumed(), Array(3).fill(`--resume=${old}`));
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A run stopped by a session switch ended after the new session started and
// was recorded there, as the run /research-resume would pick.
test("a run that ends after the session changed is not the new session's to resume", async () => {
	await withEnv({ FAKE_HANG: "1", FAKE_QUESTIONS: "none" }, async () => {
		const f = await load(fakeDrsh);
		let ended = false;
		f.pi.sendMessage = () => void (ended = true);
		let running = false;
		const ctx = {
			...f.ctx,
			hasUI: true,
			ui: {
				...f.ctx.ui,
				theme: { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t },
				setWidget: (_k: string, lines?: string[]) => void (running ||= !!lines?.some((l) => l.includes("Research"))),
				input: async () => "a question",
				select: async (title: string, options: string[]) => (title === "Review the plan" ? options[0] : "▶ Start"),
			},
		};
		await f.commands.get("research")!.handler("", ctx);
		const deadline = Date.now() + 5000;
		while (!running && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
		await f.handlers.get("session_start")?.({}, f.ctx);
		await f.commands.get("research-stop")!.handler("", ctx);
		while (!ended && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
		await new Promise((r) => setTimeout(r, 50));
		f.notes.length = 0;
		await f.commands.get("research-resume")!.handler("", ctx);
		assert.ok(f.notes.some((n) => /No research run in this session yet/.test(n)), JSON.stringify(f.notes));
	});
});

// Stopped while planning, a run kept no checkpoint and recorded nothing:
// /research-resume said no run had happened, and typed while the stop was
// still winding down it was refused as "already going". Nothing had been
// spent, so it asks the question again; and it waits for the stop.
test("/research-resume after a stop while planning asks the same question again", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-replan-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_HANG_PLAN: "1", FAKE_QUESTIONS: "none", FAKE_LOG: log }, async () => {
			const f = await load(fakeDrsh);
			const sent: string[] = [];
			f.pi.sendMessage = (m: unknown) => void sent.push((m as { content: string }).content);
			const ctx = {
				...f.ctx,
				hasUI: true,
				ui: {
					...f.ctx.ui,
					theme: { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t },
					setWidget: (key: string, lines?: string[]) => void (key === "deep-research" && (widget = lines?.join("\n") ?? "")),
					input: async () => "how fast is it",
					select: async () => "▶ Start",
				},
			};
			const plans = () =>
				existsSync(log)
					? readFileSync(log, "utf8").trim().split("\n").map((l) => JSON.parse(l) as string[]).filter((a) => a.includes("--plan-only"))
					: [];
			let widget = "";
			const until = async (ok: () => boolean) => {
				const deadline = Date.now() + 10000;
				while (!ok() && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
			};
			const stop = f.commands.get("research-stop")!.handler;
			try {
				await f.commands.get("research")!.handler("--topics 3", ctx);
				// Planning's phase on the view: the fake takes SIGINT from then.
				await until(() => plans().length === 1 && widget.includes("Plan"));
				// The stop and the resume at once: the resume waits for the stop.
				await stop("", ctx);
				await f.commands.get("research-resume")!.handler("", ctx);
				assert.ok(!f.notes.some((n) => /already going|No research run/.test(n)), JSON.stringify(f.notes));
				assert.match(sent[0] ?? "", /stopped while planning/);
				await until(() => plans().length === 2);
				const [first, again] = plans();
				assert.deepEqual(again.filter((a) => !a.startsWith("--reports=")), first.filter((a) => !a.startsWith("--reports=")), "not the same question and settings");
				assert.ok(again.includes("--topics=3"), JSON.stringify(again));
			} finally {
				await stop("", ctx);
				await until(() => sent.length === 2);
			}
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The run's message was drawn as its text: the model's instructions and the
// whole report, which the agent then said again. It is drawn as the run's
// card, the text left for the model.
test("a /research run's message is drawn as its card, not the text the model reads", async () => {
	const f = await load(fakeDrsh);
	const render = f.renderers.get("deep-research");
	assert.ok(render, "no renderer for the run's message");
	const theme = { fg: (_c: string, t: string) => t, bg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t };
	const details = {
		question: "Which is faster?",
		stage: "done",
		outcome: { status: "cancelled", detail: "the plan was declined; web research did not start", artifacts: [] },
		usage: { tokens: 2300, cost: 0 },
	};
	const message = { customType: "deep-research", content: "How to report it:\n- Answer from this report", details };
	const hint = (_k: string, d: string) => `ctrl+o ${d}`;
	const shown = render(message, { expanded: false, outputPad: 1, keyHint: hint, keyText: () => "ctrl+o" }, theme)!
		.render(100)
		.map((l) => l.trim())
		.join("\n");
	assert.match(shown, /deep research Which is faster\?/);
	assert.match(shown, /web research did not start/);
	assert.match(shown, /used 2\.3K tokens$/m, "a zero cost is not shown as $0.0000");
	assert.match(shown, /ctrl\+o to expand/);
	assert.doesNotMatch(shown, /How to report it/);
	assert.equal(render({ ...message, details: undefined }, { expanded: false }, theme), undefined, "no details: Pi's own drawing");
});

// uiCtx is a terminal-less context with Pi's dialogs (as RPC mode has):
// select answers through pick, the editor through edit, and the view above
// the editor is kept in widget.
function uiCtx(f: Awaited<ReturnType<typeof load>>, pick: (title: string, options: string[]) => string | undefined, edit?: () => string | undefined) {
	const seen = { widget: "", plan: [] as string[], titles: [] as string[], options: new Map<string, string[][]>() };
	// Loosely typed: a test swaps in its own dialogs (custom, input).
	const ctx: { ui: Record<string, any>; [k: string]: any } = {
		...f.ctx,
		hasUI: true,
		ui: {
			...f.ctx.ui,
			theme: { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t },
			setWidget: (key: string, lines?: string[]) => {
				if (key === "deep-research") seen.widget = lines?.join("\n") ?? "";
				if (key === "deep-research-plan" && lines) seen.plan.push(lines.join("\n"));
			},
			input: async () => "a question",
			editor: async () => edit?.(),
			select: async (title: string, options: string[]) => {
				seen.titles.push(title);
				seen.options.set(title, [...(seen.options.get(title) ?? []), options]);
				return pick(title, options);
			},
		},
	};
	return { ctx, seen };
}

// readOnly is a drsh call that spends and changes nothing: its settings,
// the doctor the local-search offer reads, and its version, which picks
// the guide and the check handed to the agent.
const readOnly = (a: string[]) => a[0] === "settings" || a[0] === "doctor" || a[0] === "--version" || a[0] === "kb";

const logged = (log: string) => (existsSync(log) ? readFileSync(log, "utf8").trim().split("\n").filter(Boolean).map((l) => JSON.parse(l) as string[]) : []);

async function deleting(run: (o: {
	x: Awaited<ReturnType<typeof load>>;
	folder: string;
	report: string;
	checkpoint: string;
	calls: () => string[][];
}) => Promise<void>) {
	const root = tempDir("pi-delete-");
	const log = join(root, "args.log");
	const folder = join(root, "saved run");
	const report = join(folder, "saved run.json");
	const checkpoint = join(folder, "stopped.partial.json");
	mkdirSync(folder);
	writeFileSync(report, JSON.stringify({ question: "Tides", report: "text", instant: true, citations: [] }));
	writeFileSync(checkpoint, JSON.stringify({ question: "Clouds", plan: [{ topic: "types" }] }));
	await withEnv({ DEEP_RESEARCH_PI_RUNS: root, FAKE_LOG: log }, async () => {
		const x = await load(fakeDrsh);
		await run({ x, folder, report, checkpoint, calls: () => logged(log).filter((a) => a[0] === "delete") });
	});
}

test("/research-delete filters both kinds of run and requires confirmation", async () => {
	await deleting(async ({ x, report, checkpoint, calls }) => {
		const { ctx } = uiCtx(x, () => undefined);
		const command = x.commands.get("research-delete")!.handler;
		let confirm = false;
		ctx.ui.confirm = async (title: string, path: string) => {
			assert.match(title, /checkpoint/);
			assert.equal(JSON.parse(path), checkpoint);
			return confirm;
		};
		await command("", ctx);
		assert.deepEqual(calls(), []);
		ctx.mode = "tui";
		ctx.ui.custom = (factory: any) => new Promise((done) => {
			const menu = factory(undefined, plain, getKeybindings(), done);
			assert.match(menu.render(80).join("\n"), /Report .*Tides/);
			assert.match(menu.render(80).join("\n"), /Checkpoint .*Clouds/);
			for (const key of "clouds") menu.handleInput(key);
			assert.doesNotMatch(menu.render(80).join("\n"), /Tides/);
			menu.handleInput("\r");
		});
		await command("", ctx);
		assert.deepEqual(calls(), []);
		assert.ok(existsSync(checkpoint));
		confirm = true;
		await command("", ctx);
		assert.deepEqual(calls(), [["delete", "--yes", "--", checkpoint]]);
		assert.ok(!existsSync(checkpoint) && existsSync(report));
	});
});

test("/research-delete resolves only a finished report by folder and forgets it on session restore", async () => {
	await deleting(async ({ x, folder, report, checkpoint, calls }) => {
		const { ctx } = uiCtx(x, () => undefined);
		ctx.ui.confirm = async () => true;
		const command = x.commands.get("research-delete")!.handler;
		x.pi.appendEntry("deep-research-run", { json: report, reports: folder, status: "complete" });
		await x.handlers.get("session_tree")!({}, ctx);
		await command(`"${folder}"`, ctx);
		assert.deepEqual(calls(), [["delete", "--yes", "--", report]]);
		assert.ok(!existsSync(report) && existsSync(checkpoint));
		await command(folder, ctx);
		await command("wrong.txt", ctx);
		await command(checkpoint, x.ctx);
		assert.equal(calls().length, 1);
		const ask = () => x.tools.get("research_ask")!.execute("1", { question: "Why?" }, undefined, undefined, ctx);
		await assert.rejects(ask, /no research run in this session/);
		await x.handlers.get("session_start")!({}, ctx);
		await assert.rejects(ask, /no research run in this session/);
		await x.commands.get("research-reshape")!.handler("", ctx);
		assert.match(x.notes.at(-1)!, /no saved report/);
	});
});

test("/research-delete preserves a locked checkpoint and clears only the matching pointer on success", async () => {
	await deleting(async ({ x, report, checkpoint, calls }) => {
		const { ctx } = uiCtx(x, () => undefined);
		ctx.ui.confirm = async () => true;
		const command = x.commands.get("research-delete")!.handler;
		x.pi.appendEntry("deep-research-run", { json: report, status: "complete" });
		x.pi.appendEntry("deep-research-run", { checkpoint, status: "cancelled" });
		await x.handlers.get("session_tree")!({}, ctx);
		const before = x.ctx.sessionManager.getBranch().length;
		await withEnv({ FAKE_LOCKED: "1" }, () => command(checkpoint, ctx));
		assert.match(x.notes.at(-1)!, /in use by an active run/);
		assert.ok(existsSync(checkpoint));
		assert.equal(x.ctx.sessionManager.getBranch().length, before);
		await command(`'${checkpoint}'`, ctx);
		assert.deepEqual(calls(), Array(2).fill(["delete", "--yes", "--", checkpoint]));
		const resume = () => x.commands.get("research-resume")!.handler("", ctx);
		await resume();
		assert.match(x.notes.at(-1)!, /No research run in this session yet/);
		await x.handlers.get("session_tree")!({}, ctx);
		await resume();
		assert.match(x.notes.at(-1)!, /No research run in this session yet/);
		const asked = await x.tools.get("research_ask")!.execute("1", { question: "Why?" }, undefined, undefined, ctx);
		assert.equal(asked.details.run, report);
		await command(report, ctx);
		assert.deepEqual(calls().at(-1), ["delete", "--yes", "--", report]);
	});
});

// Asked in chat, a research ran on the agent's wording of the question,
// with a guessed author added, and on settings the user never saw: the
// planner went to the wrong project, and the run spent its requests before
// the user could see its plan. /research showed both; the tool call
// neither. Now it confirms the question and settings, the agent's choices
// marked, and reviews the plan, as /research does.
test("a tool call with the UI confirms the agent's question and settings, and reviews the plan", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-confirm-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			let screens = 0;
			const { ctx, seen } = uiCtx(
				f,
				(title, options) => {
					if (title === "Review the plan") return options[0];
					// The question row first, then Start.
					return screens++ === 0 ? options.find((o) => o.startsWith("question:")) : "▶ Start";
				},
				() => "Is Go faster than Rust\nfor web servers?",
			);
			const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster, per its author X?", mode: "standard" }, undefined, undefined, ctx);
			const first = seen.options.get("deep-research settings")?.[0] ?? [];
			assert.ok(first.includes("question: Is Go faster, per its author X?"), first.join("\n"));
			assert.ok(first.some((o) => /^depth: .*· agent$/.test(o)), `the agent's depth was not marked: ${first.join("\n")}`);
			assert.ok(!first.some((o) => /^sub-topics: .*· agent/.test(o)), "a default was marked as the agent's");
			assert.ok(first.includes("model: drsh's configured model"), `the model was not shown, or marked as the agent's: ${first.join("\n")}`);
			assert.ok(seen.titles.includes("Review the plan"), `the plan was not reviewed: ${seen.titles.join(", ")}`);
			assert.equal(r.details.outcome.status, "complete");
			// As typed: a constraint on a line of its own stays one.
			const asked = "Is Go faster than Rust\nfor web servers?";
			assert.ok(r.content[0].text.startsWith(`The user changed the question to: ${asked}`), r.content[0].text.slice(0, 200));
			const plans = logged(log).filter((a) => a.includes("--plan-only"));
			assert.ok(plans.length === 1 && plans[0].includes(`--prompt=${asked}`), `planned with ${JSON.stringify(plans)}`);
			assert.ok(plans[0].includes("--mode=standard"), `the agent's depth did not reach drsh: ${JSON.stringify(plans[0])}`);
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// In the terminal a tool call's run was drawn above the editor, right on
// Pi's working loader: two spinners one over the other, one saying the
// stage and the other only "Working", and the footer said the stage a
// third time. The run goes in the call's own row now, with no spinner of
// its own, and Pi's loader names the stage until the call ends.
test("a tool call's run in the terminal is drawn in its row, its stage on Pi's working loader", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-row-"));
	try {
		await withEnv({ FAKE_QUESTIONS: "none", DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const plain = { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t } as unknown as Theme;
			const working: Array<string | undefined> = [];
			const statuses: Array<string | undefined> = [];
			const { ctx } = uiCtx(f, (_title, options) => options[0]);
			ctx.mode = "tui";
			ctx.ui = {
				...ctx.ui,
				setWorkingMessage: (m?: string) => working.push(m),
				setStatus: (key: string, text?: string) => key === "deep-research" && statuses.push(text),
				setWidget: () => {},
				// Enter on each list: Start, then the plan's first option.
				custom: (<T>(factory: (tui: unknown, theme: Theme, kb: unknown, done: (r: T) => void) => { handleInput?(d: string): void }) =>
					new Promise<T>((resolve) => factory(undefined, plain, getKeybindings(), resolve).handleInput?.("\r"))) as never,
			};
			const rows: ResearchDetails[] = [];
			const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, undefined, (u: { details: ResearchDetails }) => rows.push(structuredClone(u.details)), ctx);
			assert.equal(r.details.outcome.status, "complete", r.content[0].text.slice(0, 300));
			assert.deepEqual(statuses, [], "the footer named the stage");
			assert.ok(working.includes("Researching · Planning"), JSON.stringify(working));
			assert.equal(working.at(-1), undefined, "Pi's loader kept the run's stage after the call");
			const live = rows.find((d) => d.started !== undefined && !d.outcome);
			assert.ok(live, "the row was not drawn while the run went");
			const row = f.tools.get("deep_research")!.renderResult!({ content: [], details: live }, { expanded: false }, plain, { args: {} }).render(100);
			assert.doesNotMatch(row[0], /[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]/, `the row had a spinner of its own: ${row[0]}`);
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A deep_research call a Code Mode script made has no row of its own: Pi
// draws nested calls in their caller's row, which shows none of their
// progress. Drawn in its row alone, such a run showed nothing but its stage.
test("a nested tool call's run in the terminal keeps its view above the editor", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-nested-"));
	try {
		await withEnv({ FAKE_QUESTIONS: "none", DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const plain = { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t } as unknown as Theme;
			const runAs = async (id: string, parent?: string, ended = false) => {
				const f = await load(fakeDrsh);
				const widgets: string[] = [];
				const working: Array<string | undefined> = [];
				const { ctx } = uiCtx(f, (_title, options) => options[0]);
				ctx.mode = "tui";
				ctx.ui = {
					...ctx.ui,
					setWorkingMessage: (m?: string) => working.push(m),
					setWidget: (key: string, content: unknown) => content !== undefined && widgets.push(key),
					custom: (<T>(factory: (tui: unknown, theme: Theme, kb: unknown, done: (r: T) => void) => { handleInput?(d: string): void }) =>
						new Promise<T>((resolve) => factory(undefined, plain, getKeybindings(), resolve).handleInput?.("\r"))) as never,
				};
				await f.handlers.get("tool_call")!({ type: "tool_call", toolCallId: id, toolName: "deep_research", input: {}, ...(parent ? { parentToolCallId: parent } : {}) }, ctx);
				// A call blocked after the event ends without running: its id goes.
				if (ended) await f.handlers.get("tool_execution_end")!({ type: "tool_execution_end", toolCallId: id, toolName: "deep_research", isError: true }, ctx);
				const rows: ResearchDetails[] = [];
				const r = await f.tools.get("deep_research")!.execute(id, { question: "Is Go faster?" }, undefined, (u: { details: ResearchDetails }) => rows.push(structuredClone(u.details)), ctx);
				assert.equal(r.details.outcome.status, "complete", r.content[0].text.slice(0, 300));
				return { f, widgets, working, rows };
			};
			const nested = await runAs("p1/1", "p1");
			assert.ok(nested.widgets.includes("deep-research"), `a nested call's run was not drawn above the editor: ${nested.widgets.join(", ")}`);
			assert.deepEqual(nested.working, [], "a nested call's run took Pi's working line");
			const reused = await runAs("p2/1", "p2", true);
			assert.ok(!reused.widgets.includes("deep-research"), "an ended nested call's id was kept");
			const own = await runAs("c1");
			assert.ok(!own.widgets.includes("deep-research"), "a call with its own row was drawn above the editor");
			// Long progress lines stay one line each in the row.
			const live = own.rows.find((d) => d.state && !d.outcome)!;
			live.state!.errors = ["a long error ".repeat(20)];
			const row = own.f.tools.get("deep_research")!.renderResult!({ content: [], details: live }, { expanded: false }, plain, { args: {} }).render(40);
			assert.ok(row.some((l) => l.includes("a long error")), row.join("\n"));
			assert.ok(row.every((l) => visibleWidth(l) <= 40) && row.length <= 3, row.join("\n"));
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// registry is Pi's model registry with one model it has a sign-in for
// (signed/m) and one it only knows (nosign/m).
function registry() {
	const models = [
		{ provider: "signed", id: "m", api: "openai-completions" },
		{ provider: "nosign", id: "m", api: "openai-completions" },
	];
	return {
		find: (provider: string, id: string) => models.find((m) => m.provider === provider && m.id === id),
		hasConfiguredAuth: (m: { provider: string }) => m.provider === "signed",
		getAvailable: () => models.filter((m) => m.provider === "signed"),
	};
}

// The agent named a model of a provider Pi has no sign-in for: Pi's
// registry knew it, so the run started, and failed in drsh's first call
// with the bridge's 502, reported as the clarifier failing.
test("a tool call naming a model Pi has no sign-in for is refused before anything runs", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-nosign-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const { ctx, seen } = uiCtx(f, () => "▶ Start");
			ctx.modelRegistry = registry();
			await assert.rejects(
				f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?", model: "nosign/m" }, undefined, undefined, ctx),
				/no sign-in for nosign.*leave model unset/,
			);
			assert.deepEqual(seen.titles, [], "the start screen opened for a run that cannot go");
			assert.deepEqual(logged(log).filter((a) => !readOnly(a)), [], "drsh ran");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The start screen did not show the model the agent named: a run on a
// model the user never chose went on with nothing to say which.
test("the start screen shows the agent's model, and the user can put it back to their default", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-model-"));
	try {
		await withEnv({ FAKE_QUESTIONS: "none", DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			let screens = 0;
			const { ctx, seen } = uiCtx(f, (title, options) => {
				if (title === "Review the plan") return options[0];
				if (title === "Model for this run") return options.find((o) => o.startsWith("default:"));
				return screens++ === 0 ? options.find((o) => o.startsWith("model:")) : "▶ Start";
			});
			ctx.modelRegistry = registry();
			const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?", model: "signed/m" }, undefined, undefined, ctx);
			const [first, second] = seen.options.get("deep-research settings") ?? [];
			assert.ok(first.includes("model: signed/m · agent"), first.join("\n"));
			assert.deepEqual(seen.options.get("Model for this run")?.[0], ["default: drsh's configured model (/research-model)", "signed/m"]);
			assert.ok(second.includes("model: drsh's configured model"), second.join("\n"));
			assert.equal(r.details.outcome.status, "complete");
			assert.equal(r.details.model, "drsh's configured model");
			assert.match(r.content[0].text, /^The user changed the model to: their default/);
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A run the user stopped read to the agent as a failure to work around,
// and it called deep_research again.
test("a tool call closed at the settings screen runs nothing and tells the agent not to retry", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-declined-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const { ctx } = uiCtx(f, () => undefined);
			const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, undefined, undefined, ctx);
			assert.equal(r.isError, false);
			assert.equal(r.details.outcome.status, "cancelled");
			assert.match(r.content[0].text, /Nothing was spent.*do not start or resume it again unless they ask/s);
			assert.deepEqual(logged(log).filter((a) => !readOnly(a)), [], "drsh ran for a declined run");
			// Nothing ran, so there is nothing to resume.
			await f.commands.get("research-resume")!.handler("", ctx);
			assert.ok(f.notes.some((n) => /No research run in this session yet/.test(n)), JSON.stringify(f.notes));
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A tool call's run was not the one /research-stop knew: it said no run
// was going while the agent's went on, and a /research started beside it
// fought it for the dialogs and the view above the editor.
test("/research and the tool share one run slot, and /research-stop ends a tool call's run", async () => {
	await withEnv({ FAKE_HANG: "1", FAKE_QUESTIONS: "none" }, async () => {
		const f = await load(fakeDrsh);
		const { ctx, seen } = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start"));
		const tool = f.tools.get("deep_research")!;
		const first = tool.execute("1", { question: "Is Go faster?" }, undefined, undefined, ctx);
		const deadline = Date.now() + 10000;
		while (!seen.widget.includes("Research") && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
		assert.ok(seen.widget.includes("Research"), "the tool call's run drew no view above the editor");
		await f.commands.get("research")!.handler("another", ctx);
		assert.ok(f.notes.some((n) => /already going/.test(n)), `/research was not held off: ${JSON.stringify(f.notes)}`);
		const second = await tool.execute("2", { question: "Is Rust faster?" }, undefined, undefined, ctx);
		assert.equal(second.isError, false);
		assert.match(second.content[0].text, /already going.*Do not call deep_research again/s);
		await f.commands.get("research-stop")!.handler("", ctx);
		const r = await first;
		assert.equal(r.details.outcome.status, "cancelled");
		assert.equal(seen.widget, "", "the view outlived the run");
		f.notes.length = 0;
		await f.commands.get("research-stop")!.handler("", ctx);
		assert.ok(f.notes.some((n) => /No research run is going/.test(n)), "the slot was not freed when the run ended");
	});
});

// review_plan false is the user asking to skip the review: the call still
// confirms the settings, and searches without showing the plan.
test("a tool call with review_plan false skips only the plan review", async () => {
	await withEnv({ FAKE_QUESTIONS: "none" }, async () => {
		const f = await load(fakeDrsh);
		const { ctx, seen } = uiCtx(f, () => "▶ Start");
		const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?", review_plan: false }, undefined, undefined, ctx);
		assert.equal(r.details.outcome.status, "complete");
		assert.deepEqual(seen.titles, ["deep-research settings"]);
	});
});

// The agent's answers to the clarifying questions of its question were kept
// when the user changed the question on the start screen: the run skipped
// the questions for a subject nobody had been asked about.
test("a question changed on the start screen is asked its own clarifying questions", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-reask-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			let screens = 0;
			const { ctx } = uiCtx(
				f,
				(title, options) => (title === "Review the plan" ? options[0] : screens++ === 0 ? options[1] : "▶ Start"),
				() => "Is Zig faster?",
			);
			const answers = [{ question: "Which workload?", answer: "web servers" }];
			const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?", answers }, undefined, undefined, ctx);
			assert.equal(r.details.outcome.status, "complete");
			const clarified = logged(log).filter((a) => a.includes("--clarify-only"));
			assert.ok(clarified.length === 1 && clarified[0].includes("--prompt=Is Zig faster?"), JSON.stringify(logged(log)));
			assert.ok(!logged(log).some((a) => a.some((x) => x.includes("web servers"))), "the old answers reached drsh");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The sites the agent kept a run to were not on the start screen: a user
// who corrected the question to another project still had the run kept to
// the first one's sites, and could not see it.
test("the start screen shows the agent's sites, and emptying them lifts the restriction", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-sites-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			let screens = 0;
			const { ctx, seen } = uiCtx(
				f,
				(title, options) => (title === "Review the plan" ? options[0] : screens++ === 0 ? options.find((o) => o.startsWith("sites:")) : "▶ Start"),
				() => "",
			);
			const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?", domains: ["go.dev"] }, undefined, undefined, ctx);
			const [first, second] = seen.options.get("deep-research settings") ?? [];
			assert.ok(first.includes("sites: go.dev"), first.join("\n"));
			assert.ok(second.includes("sites: any (restriction removed)"), second.join("\n"));
			assert.ok(!logged(log).some((a) => a.some((x) => x.includes("go.dev"))), JSON.stringify(logged(log)));
			assert.match(r.content[0].text, /^The user removed the site restriction\./);
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A setting the user stepped away from the agent's value and back still
// read "· agent", as if they had not chosen it.
test("a setting the user touched loses the agent's mark", async () => {
	const f = await load(fakeDrsh);
	const plain = { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t } as unknown as Theme;
	const [down, right, left, esc] = ["\x1b[B", "\x1b[C", "\x1b[D", "\x1b"];
	const screens: string[][] = [];
	const ctx = {
		...uiCtx(f, () => undefined).ctx,
		mode: "tui",
	};
	ctx.ui = {
		...ctx.ui,
		custom: (<T>(factory: (tui: unknown, theme: Theme, kb: unknown, done: (r: T) => void) => SettingsMenu) =>
			new Promise<T>((resolve) => {
				const menu = factory(undefined, plain, getKeybindings(), resolve);
				screens.push(menu.render(100).map((l) => l.trim()));
				for (const k of [down, down, right, left]) menu.handleInput(k);
				screens.push(menu.render(100).map((l) => l.trim()));
				menu.handleInput(esc);
			})) as never,
	};
	await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?", mode: "standard" }, undefined, undefined, ctx);
	const depth = (screen: string[]) => screen.find((l) => l.replace(/^→ /, "").startsWith("depth:")) ?? "";
	assert.match(depth(screens[0]), /standard · agent$/, screens[0].join("\n"));
	assert.match(depth(screens[1]), /standard$/, screens[1].join("\n"));
	assert.doesNotMatch(depth(screens[1]), /agent/);
});

// A run confirmed on a model other than the default, stopped and resumed,
// went on on the default: another provider or price tier than the user
// confirmed.
test("a resumed run goes on the model it was confirmed on", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-resume-model-"));
	try {
		await withEnv({ FAKE_QUESTIONS: "none", DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const ctx = { ...f.ctx, modelRegistry: registry() };
			const tool = f.tools.get("deep_research")!;
			const abort = new AbortController();
			// The fake takes SIGINT once it reports its phase: stopped
			// before, it ends with no checkpoint.
			const onUpdate = (u: { details?: { state?: { phase?: string } } }) => void (u.details?.state?.phase && abort.abort());
			const stopped = await withEnv({ FAKE_HANG: "1" }, () => tool.execute("1", { question: "Is Go faster?", model: "signed/m" }, abort.signal, onUpdate, ctx));
			assert.equal(stopped.details.outcome.status, "cancelled");
			assert.equal(stopped.details.model, "signed/m");
			const checkpoint = /Checkpoint: (\S+?)\.? /.exec(stopped.content[0].text)?.[1] ?? /(\S+\.partial\.json)/.exec(stopped.content[0].text)?.[1];
			assert.ok(checkpoint, stopped.content[0].text);
			// Typed relative to Pi's working directory, the same checkpoint;
			// stopped again, then resumed from where that stop saved.
			const abort2 = new AbortController();
			const onUpdate2 = (u: { details?: { state?: { phase?: string } } }) => void (u.details?.state?.phase && abort2.abort());
			const relativeResume = await withEnv({ FAKE_HANG: "1" }, () =>
				tool.execute("2", { resume: relative(process.cwd(), checkpoint) }, abort2.signal, onUpdate2, ctx),
			);
			assert.equal(relativeResume.details.model, "signed/m", "a relative path to the checkpoint went on the default");
			const resumed = await tool.execute("3", { resume: relativeResume.details.outcome.checkpoint }, undefined, undefined, ctx);
			assert.equal(resumed.details.outcome.status, "complete");
			assert.equal(resumed.details.model, "signed/m", "the resume went on the default");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The resume's model was looked up on the session's last run only: a
// checkpoint of an earlier run went on the default. And a picked model Pi
// had since lost the sign-in for failed every resume, with nothing to pick
// in its place.
test("an earlier run's checkpoint resumes on its model, and one Pi can no longer use on the default, said", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-resume-older-"));
	try {
		await withEnv({ FAKE_QUESTIONS: "none", DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const reg = registry();
			const ctx = { ...f.ctx, modelRegistry: reg };
			const tool = f.tools.get("deep_research")!;
			const abort = new AbortController();
			const onUpdate = (u: { details?: { state?: { phase?: string } } }) => void (u.details?.state?.phase && abort.abort());
			const stopped = await withEnv({ FAKE_HANG: "1" }, () => tool.execute("1", { question: "Is Go faster?", model: "signed/m" }, abort.signal, onUpdate, ctx));
			const checkpoint = stopped.details.outcome.checkpoint;
			assert.ok(checkpoint, JSON.stringify(stopped.details.outcome));
			const later = await tool.execute("2", { question: "Is Rust faster?" }, undefined, undefined, ctx);
			assert.equal(later.details.outcome.status, "complete");
			const older = await withEnv({ FAKE_HANG: "1" }, () => {
				const a = new AbortController();
				const u = (x: { details?: { state?: { phase?: string } } }) => void (x.details?.state?.phase && a.abort());
				return tool.execute("3", { resume: checkpoint }, a.signal, u, ctx);
			});
			assert.equal(older.details.model, "signed/m", "an earlier run's checkpoint went on the default");
			// With a UI, a model named with a resume would move the run unseen:
			// a resume has no start screen.
			const { ctx: ui } = uiCtx(f, () => undefined);
			await assert.rejects(
				tool.execute("4", { resume: older.details.outcome.checkpoint, model: "signed/m" }, undefined, undefined, { ...ui, modelRegistry: reg }),
				/resume takes no other parameter/,
			);
			// Through a symlink to its directory, the same checkpoint.
			const link = join(dir, "link");
			symlinkSync(dirname(older.details.outcome.checkpoint), link);
			const viaLink = join(link, basename(older.details.outcome.checkpoint));
			const linked = await withEnv({ FAKE_HANG: "1" }, () => {
				const a = new AbortController();
				const u = (x: { details?: { state?: { phase?: string } } }) => void (x.details?.state?.phase && a.abort());
				return tool.execute("4b", { resume: viaLink }, a.signal, u, ctx);
			});
			assert.equal(linked.details.model, "signed/m", "a checkpoint reached through a symlink went on the default");
			reg.hasConfiguredAuth = () => false;
			// With a UI the user is asked before the default stands in: it
			// can be another provider or price tier.
			const titles: string[] = [];
			const { ctx: asking } = uiCtx(f, (title) => {
				titles.push(title);
				return "Don't resume";
			});
			const declinedResume = await tool.execute("4c", { resume: linked.details.outcome.checkpoint }, undefined, undefined, { ...asking, modelRegistry: reg });
			assert.equal(declinedResume.details.outcome.status, "cancelled");
			assert.doesNotMatch(declinedResume.content[0].text, /this resume used/, "a resume that never went named a model it used");
			assert.ok(titles.some((t) => /^The run was on signed\/m, which it cannot resume on/.test(t)), JSON.stringify(titles));
			// Headless, the fallback is said in the result: nobody to ask.
			const r = await tool.execute("5", { resume: linked.details.outcome.checkpoint }, undefined, undefined, ctx);
			assert.equal(r.details.model, "drsh's configured model");
			assert.match(r.content[0].text, /^The run was on signed\/m, which it cannot resume on .*this resume used drsh's configured model in its place\./);
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A resume has no start screen: a picked model that passed the sign-in
// check but failed every call (a key the provider rejects) was used for
// every /research-resume, and no /research-model choice could replace it.
test("/research-resume asks whether to resume on the run's picked model or the default", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-resume-ask-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const ctx = { ...f.ctx, modelRegistry: registry() };
			const abort = new AbortController();
			const onUpdate = (u: { details?: { state?: { phase?: string } } }) => void (u.details?.state?.phase && abort.abort());
			await withEnv({ FAKE_HANG: "1" }, () => f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?", model: "signed/m" }, abort.signal, onUpdate, ctx));
			const asked: string[][] = [];
			const { ctx: ui } = uiCtx(f, (title, options) => {
				if (title !== "Model to resume on") return undefined;
				asked.push(options);
				return undefined;
			});
			await f.commands.get("research-resume")!.handler("", { ...ui, modelRegistry: registry() });
			assert.deepEqual(asked, [["signed/m (picked for this run)", "default: drsh's configured model"]]);
			assert.ok(!logged(log).some((a) => a.some((x) => x.startsWith("--resume="))), "closing the choice still resumed");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// offerRun is a tool call with the UI whose dialogs answer from answers by
// title prefix, the start screen with Start and the plan with its first
// option, under env; it returns the call's result, the titles asked, the
// notices, the prompts handed to the agent and drsh's calls in order.
// o.pi runs the session on Pi's model (the fake's default is drsh's own),
// o.args are the call's other arguments, o.signal its stop.
async function offerRun(
	env: Record<string, string>,
	answers: Record<string, string> = {},
	calls = 1,
	o: { searchCheckMs?: number; versionCheckMs?: number; pi?: boolean; args?: Record<string, unknown>; signal?: AbortSignal } = {},
) {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-offer-"));
	const log = join(dir, "args.log");
	try {
		// Runs one level down: "Don't ask again" is saved beside them.
		return await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: join(dir, "runs"), ...env }, async () => {
			const f = await load(fakeDrsh, o);
			// Pi's models, signed in, for the session's or one the call names.
			Object.assign(f.ctx, { model: { provider: "p", id: "m" }, modelRegistry: { find: (provider: string, id: string) => ({ provider, id }), hasConfiguredAuth: () => true } });
			if (o.pi) {
				// No model entry to restore drsh's own: the session is on Pi's.
				f.ctx.sessionManager.getBranch = () => [];
				await f.handlers.get("session_start")?.({}, f.ctx);
			}
			const widgets: string[] = [];
			const { ctx, seen } = uiCtx(f, (title, options) => {
				const a = Object.entries(answers).find(([k]) => title.startsWith(k));
				if (a) return a[1];
				return title === "Review the plan" ? options[0] : "▶ Start";
			});
			// A tool call runs mid-turn.
			ctx.isIdle = () => false;
			// Every widget drawn above the editor, in order; "" is cleared.
			const draw = ctx.ui.setWidget;
			ctx.ui.setWidget = (key: string, lines?: string[]) => {
				if (key === "deep-research") widgets.push(Array.isArray(lines) ? lines.join("\n") : lines ? "(component)" : "");
				draw(key, lines);
			};
			const results = [];
			for (let i = 0; i < calls; i++) results.push(await f.tools.get("deep_research")!.execute(String(i), { question: "Is Go faster?", ...o.args }, o.signal, undefined, ctx));
			return { results, titles: seen.titles, notes: f.notes, prompts: f.prompts, drsh: logged(log), widgets };
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
}

const isCall = (...want: string[]) => (a: string[]) => want.every((w, i) => a[i] === w);

const accepted = { "Web search has nothing": "Set up local search" };

// The setup asked for the full doctor, which failed on drsh's own model
// key; on Pi's model a run needs none, and an agent went through Pi's
// credentials for one. Runs on Pi's model are told so, the session's or
// one the call named.
test("on Pi's model, the local-search setup says drsh needs no key of its own", async () => {
	for (const o of [{ pi: true }, { args: { model: "p/m" } }]) {
		const { prompts } = await offerRun({ FAKE_SEARCH: "public" }, accepted, 1, o);
		assert.equal(prompts.length, 1, JSON.stringify(o));
		assert.match(prompts[0].text, /Runs here use Pi's model.*no API key or model of its own/s, JSON.stringify(o));
		assert.match(prompts[0].text, /doctor --only search/);
	}
});

// A version the handoff cannot read (none, no release, or no answer in
// time) gets main's guide and the full doctor, which every drsh has: a
// build of an older checkout prints no release and lacks --only.
test("a drsh whose release is unknown is handed the full doctor and main's guide", async () => {
	const cases: [Record<string, string>, RegExp][] = [
		[{ FAKE_VERSION: "fail" }, /blob\/main\//],
		[{ FAKE_VERSION: "dev" }, /blob\/main\//],
		[{ FAKE_VERSION: "0.41.0" }, /blob\/v0\.41\.0\//],
		[{ FAKE_VERSION: "hang" }, /blob\/main\//],
		// One that ignores the stop is not waited for past the deadline.
		[{ FAKE_VERSION: "stuck" }, /blob\/main\//],
	];
	for (const [env, guide] of cases) {
		const started = Date.now();
		const { prompts } = await offerRun({ FAKE_SEARCH: "public", ...env }, accepted, 1, { versionCheckMs: 200 });
		assert.ok(Date.now() - started < 5000, `${JSON.stringify(env)} took ${Date.now() - started}ms`);
		assert.equal(prompts.length, 1, JSON.stringify(env));
		assert.match(prompts[0].text, guide, JSON.stringify(env));
		assert.match(prompts[0].text, /doctor`, whose search line is the one this setup is for/, JSON.stringify(env));
		assert.doesNotMatch(prompts[0].text, /--only/, JSON.stringify(env));
	}
});

// Stopped while the version was read, the setup was handed over anyway,
// and the agent set search up for a run the user had stopped.
test("a call stopped while the handoff reads drsh's version hands nothing over", async () => {
	const stop = new AbortController();
	// Stopped once the probe has started, as the fake's log shows (offerRun
	// sets FAKE_LOG), not after a fixed wait a slow machine could outrun.
	const poll = setInterval(() => {
		const log = process.env.FAKE_LOG;
		if (log && logged(log).some(isCall("--version"))) {
			clearInterval(poll);
			stop.abort();
		}
	}, 20);
	const started = Date.now();
	// Stuck: the stop ends the wait, not the probe.
	let out: Awaited<ReturnType<typeof offerRun>>;
	try {
		out = await offerRun({ FAKE_SEARCH: "public", FAKE_VERSION: "stuck" }, accepted, 1, { signal: stop.signal });
	} finally {
		clearInterval(poll);
	}
	const { prompts, results, drsh } = out;
	assert.ok(drsh.some(isCall("--version")), `the probe did not start: ${JSON.stringify(drsh)}`);
	assert.ok(Date.now() - started < 5000, `took ${Date.now() - started}ms`);
	assert.equal(prompts.length, 0, JSON.stringify(prompts));
	assert.equal(results[0].details.outcome.status, "cancelled");
	assert.doesNotMatch(results[0].content[0].text, /set up local web search first/);
});

// In a session, an agent with no web search of its own worked out Docker by
// hand, and did it badly. Offered before the run, once a session, "Not
// now" first; accepted, the setup is the agent's, pointed at the guide,
// and the run waits.
test("a run with no search of its own is offered local search, handed to the agent with the guide, and held", async () => {
	const { results, titles, prompts, drsh } = await offerRun({ FAKE_SEARCH: "public" }, { "Web search has nothing": "Set up local search" }, 2);
	const offer = titles.filter((t) => t.startsWith("Web search has nothing"));
	assert.equal(offer.length, 1, `offered ${offer.length} times in a session: ${titles.join(" | ")}`);
	assert.match(offer[0], /public SearXNG instances/);
	assert.equal(results[0].details.outcome.status, "cancelled");
	assert.match(results[0].content[0].text, /set up local web search first.*call deep_research again/s);
	assert.equal(prompts.length, 1, JSON.stringify(prompts));
	// Steered: read right after the result, before the agent goes on.
	assert.equal(prompts[0].deliverAs, "steer");
	// The guide of the drsh installed, and the search check alone: the full
	// doctor failed on drsh's own model key, which a run from Pi does not
	// use, and an agent went through Pi's credentials for one.
	assert.ok(prompts[0].text.includes("github.com/juanhuttemann/deep-research/blob/v0.42.0/docs/services.md"), prompts[0].text);
	// The drsh Pi runs, which need not be the one on PATH.
	assert.ok(prompts[0].text.includes(`${fakeDrsh} doctor --only search`), prompts[0].text);
	assert.match(prompts[0].text, /Do not read, print or copy credentials/);
	// The fake session runs on drsh's own model, whose key is the user's:
	// not told it needs none (services.test.ts has Pi's model).
	assert.doesNotMatch(prompts[0].text, /Pi's model/);
	assert.match(prompts[0].text, /Search needs SearXNG.*Firecrawl.*don't install it.*sudo.*call deep_research again with the same arguments/s);
	// Held: nothing planned before the setup; the next call runs.
	assert.equal(drsh.filter((a) => a.includes("--plan-only")).length, 1, JSON.stringify(drsh));
	assert.equal(results[1].details.outcome.status, "complete");
});

test("Don't ask again holds across sessions; Not now runs as it was", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-offer-never-"));
	try {
		const runs = join(dir, "runs");
		const never = await offerRun({ FAKE_SEARCH: "public", DEEP_RESEARCH_PI_RUNS: runs }, { "Web search has nothing": "Don't ask again" });
		assert.equal(never.prompts.length, 0);
		assert.equal(never.results[0].details.outcome.status, "complete");
		assert.ok(existsSync(join(dir, "no-search-offer")));
		// A new session, the same machine: not asked, and no doctor run for it.
		const next = await offerRun({ FAKE_SEARCH: "public", DEEP_RESEARCH_PI_RUNS: runs });
		assert.ok(!next.titles.some((t) => t.startsWith("Web search")), next.titles.join(" | "));
		assert.ok(!next.drsh.some(isCall("doctor")), JSON.stringify(next.drsh));
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
	const later = await offerRun({ FAKE_SEARCH: "public" }, { "Web search has nothing": "Not now" });
	assert.equal(later.prompts.length, 0);
	assert.equal(later.results[0].details.outcome.status, "complete");
});

test("search off or failing is offered too; search that answers is not", async () => {
	for (const [which, why] of [["off", /search is off/], ["broken", /search does not work \(unreachable/]] as const) {
		const { titles } = await offerRun({ FAKE_SEARCH: which }, { "Web search has nothing": "Not now" });
		assert.ok(titles.some((t) => t.startsWith("Web search has nothing") && why.test(t)), `${which}: ${titles.join(" | ")}`);
	}
	const { titles, prompts, results, drsh } = await offerRun({ FAKE_SEARCH: "ok" });
	assert.ok(!titles.some((t) => t.startsWith("Web search")), titles.join(" | "));
	assert.deepEqual(drsh.filter((a) => a[0] === "doctor"), [["doctor", "--only", "search"]]);
	assert.equal(prompts.length, 0);
	assert.equal(results[0].details.outcome.status, "complete");
});

// A SearXNG that was up with its engines refusing it was offered a SearXNG.
// The user is asked whether to run, and Esc or Enter alone starts nothing.
const refusedTitle = "Your SearXNG is running, but its search engines are refusing it right now";
const doctors = (drsh: string[][]) => drsh.filter((a) => a[0] === "doctor").length;

test("engines refusing a running SearXNG: the prompt says so, sets nothing up, and cancelling starts no run", async () => {
	for (const pick of ["Cancel the run", undefined, "Change the search engine"]) {
		const { titles, notes, results, prompts, drsh } = await offerRun({ FAKE_SEARCH: "refused" }, { [refusedTitle]: pick as string }, 2);
		// Asked again by the next run: the refusal passes.
		const asked = titles.filter((t) => t.startsWith(refusedTitle));
		assert.equal(asked.length, 2, `${pick}: ${titles.join(" | ")}`);
		assert.equal(asked[0], `${refusedTitle}: engine a (CAPTCHA), engine b (Suspended: too many requests).\nA run now would have little or no web search. Waiting a few minutes may help.`);
		assert.equal(titles.length, 2, titles.join(" | "));
		assert.equal(doctors(drsh), 2);
		assert.ok(drsh.every(readOnly), JSON.stringify(drsh));
		assert.equal(prompts.length, 0);
		assert.equal(results[0].details.outcome.status, "cancelled");
		assert.match(results[0].content[0].text, pick === "Change the search engine" ? /changing the search engine.*drsh setup search/ : /search engines are refusing it/);
		assert.equal(notes.some((n) => n.includes("in a terminal: drsh setup search")), pick === "Change the search engine", notes.join(" | "));
	}
});

test("Run anyway goes on, and is not asked again that session", async () => {
	const { titles, results, drsh } = await offerRun({ FAKE_SEARCH: "refused" }, { [refusedTitle]: "Run anyway" }, 2);
	assert.equal(titles.filter((t) => t.startsWith(refusedTitle)).length, 1, titles.join(" | "));
	assert.equal(doctors(drsh), 1);
	for (const r of results) assert.equal(r.details.outcome.status, "complete");
});

test("Don't ask again for the setup offer silences the refused prompt and its check", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-refused-never-"));
	try {
		const runs = join(dir, "runs");
		await offerRun({ FAKE_SEARCH: "broken", DEEP_RESEARCH_PI_RUNS: runs }, { "Web search has nothing": "Don't ask again" });
		const next = await offerRun({ FAKE_SEARCH: "refused", DEEP_RESEARCH_PI_RUNS: runs });
		assert.ok(!next.titles.some((t) => t.startsWith(refusedTitle)), next.titles.join(" | "));
		assert.equal(doctors(next.drsh), 0);
		assert.equal(next.results[0].details.outcome.status, "complete");
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

test("engines refusing: /research cancelled starts nothing, and /research-doctor explains without asking", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-refused-cmd-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_SEARCH: "refused", FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: join(dir, "runs") }, async () => {
			const f = await load(fakeDrsh);
			const { ctx, seen } = uiCtx(f, (title, options) => (title.startsWith(refusedTitle) ? options[0] : "▶ Start"));
			await f.commands.get("research")!.handler("Is Go faster?", ctx);
			assert.equal(seen.titles.length, 1, seen.titles.join(" | "));
			assert.ok(logged(log).every(readOnly), JSON.stringify(logged(log)));
			await f.commands.get("research-doctor")!.handler("", ctx);
			assert.equal(seen.titles.length, 1, seen.titles.join(" | "));
			assert.ok(f.notes.some((n) => n.startsWith(`${refusedTitle}: engine a (CAPTCHA)`) && /Wait a few minutes.*settings\.yml.*drsh setup search/s.test(n)), f.notes.join(" | "));
			assert.equal(f.prompts.length, 0);
			// The doctor asked nothing, so the next run still does.
			await f.commands.get("research")!.handler("Is Go faster?", ctx);
			assert.equal(seen.titles.filter((t) => t.startsWith(refusedTitle)).length, 2, seen.titles.join(" | "));
			assert.ok(logged(log).every(readOnly), JSON.stringify(logged(log)));
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The command's message goes to the model with the conversation: a drsh up to
// 0.92.0 prints a SearXNG's address as configured, and its password went along.
test("/research-doctor's message and offer keep no credentials from the doctor's lines", async () => {
	const line = "✗ search   unreachable: cannot reach SearXNG at http://ann:dummy-pw@sx.example:8888/dummytoken/?key=dummy (connection refused)";
	await withEnv({ FAKE_SEARCH: "broken", FAKE_SEARCH_LINE: line }, async () => {
		const f = await load(fakeDrsh);
		const sent: string[] = [];
		f.pi.sendMessage = (m: unknown) => void sent.push((m as { content: string }).content);
		const { ctx, seen } = uiCtx(f, () => "Not now");
		await f.commands.get("research-doctor")!.handler("", ctx);
		assert.equal(sent.length, 1);
		assert.match(sent[0], /cannot reach SearXNG at http:\/\/sx\.example:8888 \(connection refused\)/);
		assert.match(seen.titles[0], /sx\.example:8888/);
		assert.doesNotMatch([...sent, ...seen.titles, ...f.notes].join("\n"), /dummy|ann:/);
	});
});

// Where discovery leaves one public instance, its line reads as the user's own
// SearXNG refused: /research-doctor said theirs was running and dropped the
// offer. drsh settings says whose it is; a drsh that does not, keeps the offer.
test("a lone public instance refused by its engines keeps the doctor's setup offer", async () => {
	const line = "✗ search   unavailable: https://searx.example: no results, and its engines did not answer: engine a (CAPTCHA)";
	for (const env of [{ FAKE_SEARCH: "public" }, { FAKE_SEARCH: "refused", FAKE_SOURCE: "none" }] as Record<string, string>[]) {
		await withEnv({ ...env, FAKE_SEARCH_LINE: line }, async () => {
			const f = await load(fakeDrsh);
			const { ctx, seen } = uiCtx(f, () => "Not now");
			await f.commands.get("research-doctor")!.handler("", ctx);
			assert.equal(seen.titles.length, 1, JSON.stringify(env));
			assert.match(seen.titles[0], /^Web search has nothing of its own here: search does not work \(unavailable: https:\/\/searx\.example/);
			assert.deepEqual(seen.options.get(seen.titles[0]), [["Not now", "Set up local search", "Don't ask again"]]);
			assert.ok(!f.notes.some((n) => n.startsWith(refusedTitle)), f.notes.join(" | "));
		});
	}
});

// A degoog's refused engines are worded as a SearXNG's are, and neither the
// SearXNG explanation (it has no settings.yml) nor the setup offer is for it:
// the doctor's own line has its next step.
test("a degoog refused by its engines is neither called a SearXNG nor offered one", async () => {
	const line = "✗ search   unavailable: degoog at http://localhost:4444: no results, and its engines did not answer: engine a (blocked)";
	await withEnv({ FAKE_SEARCH: "degoog", FAKE_SEARCH_LINE: line }, async () => {
		const f = await load(fakeDrsh);
		const { ctx, seen } = uiCtx(f, () => "Not now");
		await f.commands.get("research-doctor")!.handler("", ctx);
		assert.deepEqual(seen.titles, []);
		assert.ok(!f.notes.some((n) => n.startsWith(refusedTitle)), f.notes.join(" | "));
	});
});

// With public instances, the offer waited on a full drsh doctor (its query
// walking public instances, then the model and scraper checks) for up to a
// minute, with only the footer saying anything. Where drsh's configuration
// already says (search off, public instances), it is offered at once; a
// hosted engine is the user's choice, and its check would spend credit.
test("the offer is decided from drsh's configuration: no doctor for off, public, hosted, or a drsh too old to say", async () => {
	for (const [env, offered] of [
		[{ FAKE_SEARCH: "public" }, true],
		[{ FAKE_SEARCH: "off" }, true],
		[{ FAKE_SEARCH: "hosted" }, false],
		[{ FAKE_SEARCH: "degoog" }, false],
		[{ FAKE_SEARCH: "openserp" }, false],
		[{ FAKE_SEARCH: "invalid" }, false],
		[{ FAKE_SEARCH: "public", FAKE_SOURCE: "none" }, false],
	] as const) {
		const { titles, drsh, results } = await offerRun({ ...env }, { "Web search has nothing": "Not now" });
		assert.equal(titles.some((t) => t.startsWith("Web search has nothing")), offered, `${JSON.stringify(env)}: ${titles.join(" | ")}`);
		assert.ok(!drsh.some((a) => a[0] === "doctor"), `${JSON.stringify(env)}: ${JSON.stringify(drsh)}`);
		assert.equal(results[0].details.outcome.status, "complete");
	}
});

// Public instances with a search_fallback behind them: a run goes on at that
// engine when they refuse, so a SearXNG is offered only where it fails too. A
// hosted one is neither checked, which costs its credit, nor in need of it.
test("public instances with a fallback that answers get no offer, and one that fails does", async () => {
	const answers = "! search   https://searx.example answered (9 results) — a public instance: every query goes to a third party you did not pick";
	const refused = "! search   challenge: all 10 SearXNG instances failed; a run searches with degoog instead";
	const works = "✓ fallback degoog at http://localhost:4444 answered (9 results)";
	const fails = "! fallback degoog unreachable: cannot reach degoog at http://localhost:4444 (connection refused)";
	for (const [fallback, line, offered, checks] of [
		["degoog", `${answers}\n${works}`, false, 1],
		["degoog", `${refused}\n${works}`, false, 1],
		["degoog", `${answers}\n${fails}`, true, 1],
		["exa", answers, false, 0],
	] as const) {
		const { titles, drsh, results } = await offerRun({ FAKE_SEARCH: "public", FAKE_FALLBACK: fallback, FAKE_SEARCH_LINE: line }, { "Web search has nothing": "Not now" });
		assert.equal(titles.some((t) => t.startsWith("Web search has nothing")), offered, `${fallback} ${line}: ${titles.join(" | ")}`);
		assert.equal(doctors(drsh), checks, JSON.stringify(drsh));
		assert.equal(results[0].details.outcome.status, "complete");
	}
	// Search off asks no fallback, and a SearXNG of the user's own is still
	// checked: its engines refusing is not covered by a degoog that fails.
	const off = await offerRun({ FAKE_SEARCH: "off", FAKE_SEARCH_LINE: works }, { "Web search has nothing": "Not now" });
	assert.ok(off.titles.some((t) => t.startsWith("Web search has nothing")), off.titles.join(" | "));
	const own = await offerRun({ FAKE_SEARCH: "refused", FAKE_FALLBACK: "degoog" }, { [refusedTitle]: "Run anyway" });
	assert.ok(own.titles.some((t) => t.startsWith(refusedTitle)), own.titles.join(" | "));
});

// A configured SearXNG may be stopped: its search alone is checked, and
// the check shows above the editor with its clock while it runs.
test("a configured SearXNG gets a search-only check, shown while it runs and cleared after", async () => {
	const { titles, drsh, widgets } = await offerRun({ FAKE_SEARCH: "broken", FAKE_DOCTOR_MS: "1300" }, { "Web search has nothing": "Not now" });
	const doctors = drsh.filter((a) => a[0] === "doctor");
	assert.deepEqual(doctors, [["doctor", "--only", "search"]]);
	assert.ok(titles.some((t) => t.startsWith("Web search has nothing")), titles.join(" | "));
	const checking = widgets.filter((w) => w.startsWith("Checking that your SearXNG answers"));
	assert.ok(checking.some((w) => w.endsWith("0s")) && checking.some((w) => w.endsWith("1s")), `the clock did not tick: ${JSON.stringify(widgets)}`);
	// Cleared before the offer opened and the run's own view drew.
	assert.equal(widgets[widgets.indexOf(checking.at(-1)!) + 1], "", JSON.stringify(widgets));
});

// In the terminal the check is Pi's loader: from /research nothing else
// could stop it, as Pi runs the next command only once this one returns.
// Esc skips the check, and the run goes on to its settings screen.
test("in the terminal the search check is a loader Esc skips, and the run goes on", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-offer-esc-"));
	const log = join(dir, "args.log");
	try {
		const pidFile = join(dir, "doctor.pid");
		await withEnv({ FAKE_SEARCH: "broken", FAKE_DOCTOR_MS: "5000", FAKE_QUESTIONS: "none", FAKE_LOG: log, FAKE_PIDFILE: pidFile, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			let loader = "";
			let settingsShown = false;
			const ctx = {
				...f.ctx,
				hasUI: true,
				mode: "tui",
				ui: {
					...f.ctx.ui,
					theme: { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t },
					input: async () => "a question",
					select: async (title: string) => (title.startsWith("Web search") ? assert.fail("offered after a skipped check") : undefined),
					custom: <T>(factory: (tui: unknown, theme: unknown, kb: unknown, done: (r: T) => void) => { render(w: number): string[]; handleInput?(d: string): void; dispose?(): void }) =>
						new Promise<T>((resolve) => {
							const c = factory({ requestRender: () => {} }, ctx.ui.theme, getKeybindings(), (r) => {
								c.dispose?.();
								resolve(r);
							});
							const text = c.render(120).join("\n");
							if (text.includes("Checking that your SearXNG answers")) {
								loader = text;
								// Esc once the check is running, not on a guess at when.
								const esc = setInterval(() => {
									if (!existsSync(pidFile)) return;
									clearInterval(esc);
									c.handleInput?.("\x1b");
								}, 10);
							} else {
								settingsShown = true;
								c.dispose?.();
								resolve(undefined as T);
							}
						}),
				},
			};
			const started = Date.now();
			await f.commands.get("research")!.handler("", ctx);
			assert.match(loader, /esc skips the check/, loader);
			assert.ok(Date.now() - started < 3000, `Esc did not skip the check: ${Date.now() - started}ms`);
			assert.ok(settingsShown, "the run did not go on to its settings screen");
			assert.deepEqual(logged(log).filter((a) => a[0] === "doctor"), [["doctor", "--only", "search"]]);
			// Skipped is stopped: the check's process does not run on.
			const pid = Number(readFileSync(pidFile, "utf8"));
			const alive = () => {
				try {
					process.kill(pid, 0);
					return true;
				} catch {
					return false;
				}
			};
			for (let i = 0; i < 100 && alive(); i++) await new Promise((r) => setTimeout(r, 20));
			assert.ok(!alive(), "the skipped check's drsh kept running");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

test("a search check that runs past its limit offers nothing, says so, and the run goes on", async () => {
	const { titles, notes, results, widgets } = await offerRun({ FAKE_SEARCH: "broken", FAKE_DOCTOR_MS: "3000" }, {}, 1, { searchCheckMs: 300 });
	assert.ok(!titles.some((t) => t.startsWith("Web search")), titles.join(" | "));
	assert.ok(notes.some((n) => /search check took over/.test(n)), notes.join(" | "));
	assert.equal(results[0].details.outcome.status, "complete");
	assert.ok(widgets.includes(""), JSON.stringify(widgets));
});

// /research is typed with the agent idle: the setup is sent as a new
// message, and ends on running the research asked for.
test("accepted from /research, the agent sets search up and then runs the question", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-offer-cmd-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_SEARCH: "public", FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const { ctx } = uiCtx(f, (title) => (title.startsWith("Web search has nothing") ? "Set up local search" : "▶ Start"));
			await f.commands.get("research")!.handler("--topics 3 --domains go.dev Is Go faster?", ctx);
			assert.equal(f.prompts.length, 1);
			assert.equal(f.prompts[0].deliverAs, undefined);
			// The options typed go with the question: the run made after is the one asked.
			const call = f.prompts[0].text.match(/Then call deep_research with these arguments: (.*)$/)?.[1];
			assert.deepEqual(JSON.parse(call ?? "null"), { question: "Is Go faster?", topics: 3, domains: ["go.dev"] });
			assert.ok(logged(log).every(readOnly), JSON.stringify(logged(log)));
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The doctor offers from what it found, each time: one doctor run, then
// the question.
test("the doctor offers from its own search line, and hands the setup over", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-offer-doc-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_SEARCH: "public", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const { ctx } = uiCtx(f, (title) => (title.startsWith("Web search has nothing") ? "Set up local search" : undefined));
			await f.commands.get("research-doctor")!.handler("", ctx);
			assert.equal(f.prompts.length, 1);
			assert.doesNotMatch(f.prompts[0].text, /deep_research/);
			assert.equal(logged(log).filter((a) => a[0] === "doctor").length, 1, JSON.stringify(logged(log)));
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// Asked whether LiteParse was set up, the agent had nothing to call: it
// ran strings on the drsh binary and printed drsh's saved keys. It gets the
// doctor's check and the guide, and only that: the offer to set search up
// stays the command's.
test("research_doctor reports the check and the guide, and offers nothing", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-doctor-tool-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_SEARCH: "public", FAKE_LOG: log, FAKE_VERSION: "0.70.0", DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const { ctx, seen } = uiCtx(f, () => "Set up local search");
			const check = async () => (await f.tools.get("research_doctor")!.execute("1", {}, undefined, undefined, ctx)).content[0].text as string;
			const text = await check();
			assert.match(text, /^drsh doctor: ready\n\n✓ model\n! search/);
			assert.match(text, /✓ pdf {6}the built-in reader/);
			assert.match(text, /LiteParse is not set up/);
			assert.match(await withEnv({ FAKE_PDF: "" }, check), /LiteParse is not set up/, "a drsh with no pdf line");
			assert.match(text, /blob\/v0\.70\.0\/docs\/services\.md/);
			const set = await withEnv({ FAKE_PDF: "liteparse 2.22.0 reads PDFs" }, check);
			assert.match(set, /✓ pdf {6}liteparse 2\.22\.0 reads PDFs/);
			assert.doesNotMatch(set, /not set up/);
			assert.match(await withEnv({ FAKE_SEARCH: "broken" }, check), /something is broken[\s\S]*✗ search/);
			assert.deepEqual(seen.titles, [], "nothing is asked");
			assert.deepEqual(f.prompts, [], "nothing is handed over");
			assert.ok(logged(log).every(readOnly), JSON.stringify(logged(log)));
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The address of a SearXNG behind a password carries it, and the tool's
// answer goes to the model.
test("research_doctor keeps the credentials in a service's address from the model", async () => {
	const f = await load(fakeDrsh);
	for (const [line, want] of [
		["✓ search   http://ann:dummy-pw@sx.example:8888 answered (9 results)", "✓ search   http://sx.example:8888 answered (9 results)"],
		["✗ search   unreachable: cannot reach SearXNG at http://ann:dummy-pw@sx.example:8888 (connection refused)", "✗ search   unreachable: cannot reach SearXNG at http://sx.example:8888 (connection refused)"],
	]) {
		const r = await withEnv({ FAKE_SEARCH_LINE: line }, () => f.tools.get("research_doctor")!.execute("1", {}, undefined, undefined, f.ctx));
		assert.ok(r.content[0].text.includes(want), r.content[0].text);
		assert.doesNotMatch(JSON.stringify(r), /dummy-pw|ann:/);
	}
});

// In a shell drsh doctor checks drsh's own model, not Pi's: its failure
// there is what sent an agent looking for keys. A model Pi cannot use is
// said, with the guide still given.
test("research_doctor checks the model runs use, and still gives the guide where it cannot", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-doctor-model-"));
	const bin = join(dir, "drsh");
	try {
		writeFileSync(bin, `#!/bin/sh\n[ "$1" = doctor ] && echo "base $OPENAI_BASE_URL"\nexec "${process.execPath}" "${fakeDrsh}" "$@"\n`);
		chmodSync(bin, 0o755);
		const f = await load(bin);
		f.ctx.sessionManager.getBranch().length = 0;
		await f.handlers.get("session_start")?.({}, f.ctx);
		const run = (signedIn: boolean) =>
			f.tools.get("research_doctor")!.execute("1", {}, undefined, undefined, { ...f.ctx, model, modelRegistry: { hasConfiguredAuth: () => signedIn } });
		assert.match((await run(true)).content[0].text, /base http:\/\/127\.0\.0\.1:\d+/);
		const out = (await run(false)).content[0].text;
		assert.match(out, /The check could not run: Pi has no sign-in for testprov/);
		assert.match(out, /docs\/services\.md/);
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

test("a stopped research_doctor ends its check", async () => {
	const f = await load(fakeDrsh);
	const abort = new AbortController();
	setTimeout(() => abort.abort(), 500);
	const started = Date.now();
	await withEnv({ FAKE_DOCTOR_MS: "8000" }, () => assert.rejects(f.tools.get("research_doctor")!.execute("1", {}, abort.signal, undefined, f.ctx), /cancelled/));
	assert.ok(Date.now() - started < 6000, `took ${Date.now() - started}ms`);
});

// With no drsh it says how to install it and offers nothing: installing is
// the command's and a run's to offer. Installed since, it brings in the
// real tools, as every other way of finding drsh does.
test("research_doctor with no drsh says so, and finds one installed later", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-doctor-none-"));
	const bin = join(dir, "drsh");
	try {
		const f = await load(bin);
		const { ctx, seen } = uiCtx(f, () => undefined);
		const check = async () => (await f.tools.get("research_doctor")!.execute("1", {}, undefined, undefined, ctx)).content[0].text as string;
		assert.match(await check(), /drsh was not found[\s\S]*install\.sh/);
		assert.deepEqual(seen.titles, [], "nothing is asked");
		writeFileSync(bin, `#!/bin/sh\nexec "${process.execPath}" "${fakeDrsh}" "$@"\n`);
		chmodSync(bin, 0o755);
		assert.match(await check(), /drsh doctor: ready/);
		assert.ok("topics" in (f.tools.get("deep_research")?.parameters.properties ?? {}), "the real tool, with drsh's settings");
		// Gone again mid-session: said, not thrown.
		rmSync(bin);
		assert.match(await check(), /The check could not run: drsh was not found/);
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The rule that keeps an agent off credentials was in the search setup's
// request alone, which an ordinary question about the setup never sees.
test("the agent is told to answer setup questions from research_doctor, and to leave credentials alone", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-setup-rule-"));
	try {
		for (const bin of [fakeDrsh, join(dir, "no-drsh")]) {
			const f = await load(bin);
			assert.ok(f.tools.has("research_doctor"), "the tool it names is there");
			const rules = (f.tools.get("deep_research") as unknown as { promptGuidelines: string[] }).promptGuidelines;
			const rule = rules.find((g) => g.includes("research_doctor")) ?? "";
			assert.match(rule, /LiteParse/, bin);
			assert.match(rule, /Do not inspect the drsh binary/, bin);
			assert.match(rule, /never read, print or copy credentials \(auth\.json, \.env/, bin);
		}
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

test("nothing is asked headless", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-offer-headless-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_SEARCH: "public", FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, undefined, undefined, f.ctx);
			assert.ok(!logged(log).some((a) => a[0] === "doctor"), JSON.stringify(logged(log)));
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The per-run model list took no signal: a run stopped while it was open
// waited on the user, and the session's research slot stayed taken.
test("a stop closes the start screen's model list in the terminal", async () => {
	const f = await load(fakeDrsh);
	const plain = { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t } as unknown as Theme;
	const { ctx: base } = uiCtx(f, () => undefined);
	const ctx = { ...base, mode: "tui", modelRegistry: registry() };
	const abort = new AbortController();
	let listOpen = false;
	let calls = 0;
	ctx.ui = {
		...ctx.ui,
		custom: (<T>(factory: (tui: unknown, theme: Theme, kb: unknown, done: (r: T) => void) => { handleInput?(d: string): void }) =>
			new Promise<T>((resolve) => {
				const c = factory(undefined, plain, getKeybindings(), resolve);
				if (calls++ === 0) {
					// Down to the model's row, the last.
					const at = () => (c as unknown as { render(w: number): string[] }).render(100).some((l) => l.trim().startsWith("→ model:"));
					for (let i = 0; i < 20 && !at(); i++) c.handleInput?.("\x1b[B");
					c.handleInput?.("\r");
					return;
				}
				listOpen = c.constructor.name === "FilterMenu";
				setTimeout(() => abort.abort(), 50);
			})) as never,
	};
	let timer: NodeJS.Timeout | undefined;
	const stuck = new Promise((_, reject) => (timer = setTimeout(() => reject(new Error("the call did not end with the model list open")), 3000)));
	const r = await Promise.race([f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, abort.signal, undefined, ctx), stuck]).finally(() =>
		clearTimeout(timer),
	);
	assert.ok(listOpen, "the model list never opened");
	assert.equal(r.details.outcome.status, "cancelled");
	f.notes.length = 0;
	await f.commands.get("research-stop")!.handler("", ctx);
	assert.ok(f.notes.some((n) => /No research run is going/.test(n)), "the slot was still taken");
});

// Pi's editor takes no signal: a run stopped while the question's editor
// was open stopped waiting on it, and the editor stayed on the screen,
// holding the keys, after the run had freed its slot.
test("a stop closes the question's editor in the terminal", async () => {
	const f = await load(fakeDrsh);
	const plain = { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t } as unknown as Theme;
	let editorOpen = false;
	let closed: unknown = "open";
	const abort = new AbortController();
	const ctx = { ...uiCtx(f, () => undefined).ctx, mode: "tui" };
	let calls = 0;
	ctx.ui = {
		...ctx.ui,
		custom: (<T>(factory: (tui: unknown, theme: Theme, kb: unknown, done: (r: T) => void) => { handleInput?(d: string): void }) =>
			new Promise<T>((resolve) => {
				if (calls++ === 0) {
					const menu = factory(undefined, plain, getKeybindings(), resolve) as SettingsMenu;
					menu.handleInput("\x1b[B");
					menu.handleInput("\r");
					return;
				}
				// The editor: Pi's own component, on a stand-in terminal. It
				// draws in Pi's theme, which Pi sets up at its start.
				initTheme(undefined, false);
				const tui = { requestRender() {}, terminal: { rows: 40, columns: 100 } };
				editorOpen = true;
				factory(tui, plain, getKeybindings(), (r) => {
					closed = r;
					editorOpen = false;
					resolve(r);
				});
				abort.abort();
			})) as never,
	};
	const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, abort.signal, undefined, ctx);
	assert.equal(editorOpen, false, "the editor stayed open");
	assert.equal(closed, undefined);
	assert.equal(r.details.outcome.status, "cancelled");
	assert.match(r.content[0].text, /stopped at the settings screen/);
});

// Stopped at its prompts, a /research freed the slot a moment later than
// the stop: a run asked for in that moment waited on the run before it,
// settled long since, and was refused as "already going".
test("a run asked for right after /research is stopped at its prompts starts", async () => {
	const f = await load(fakeDrsh);
	const { ctx } = uiCtx(f, () => undefined);
	ctx.ui = {
		...ctx.ui,
		input: (_t: string, _p?: string, o?: { signal?: AbortSignal }) =>
			new Promise<string | undefined>((r) => o?.signal?.addEventListener("abort", () => setTimeout(() => r(undefined), 50), { once: true })),
	};
	const first = f.commands.get("research")!.handler("", ctx);
	await new Promise((r) => setImmediate(r));
	// The agent asks while /research waits on its question: refused.
	const busy = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, undefined, undefined, ctx);
	assert.match(busy.content[0].text, /already going/);
	await f.commands.get("research-stop")!.handler("", ctx);
	const next = await f.tools.get("deep_research")!.execute("2", { question: "Is Go faster?" }, undefined, undefined, ctx);
	await first;
	assert.doesNotMatch(next.content[0].text, /already going/, next.content[0].text);
	assert.equal(next.details.outcome.status, "cancelled", "it reached its own settings screen, which was closed");
});

// Esc on a tool call's run, the tool's own signal, ends it as /research-stop
// does: the slot is freed and /research-resume picks up its checkpoint.
test("Esc on a tool call's run frees the slot and leaves it to /research-resume", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-esc-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_HANG: "1", FAKE_QUESTIONS: "none", FAKE_LOG: log }, async () => {
			const f = await load(fakeDrsh);
			const sent: string[] = [];
			f.pi.sendMessage = (m: unknown) => void sent.push((m as { content: string }).content);
			const { ctx, seen } = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start"));
			const esc = new AbortController();
			const running = f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, esc.signal, undefined, ctx);
			const until = async (ok: () => boolean) => {
				const deadline = Date.now() + 10000;
				while (!ok() && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
			};
			await until(() => seen.widget.includes("Research"));
			esc.abort();
			const r = await running;
			assert.equal(r.details.outcome.status, "cancelled");
			const checkpoint = r.details.outcome.checkpoint;
			assert.ok(checkpoint, JSON.stringify(r.details.outcome));
			const stop = f.commands.get("research-stop")!.handler;
			try {
				await f.commands.get("research-resume")!.handler("", ctx);
				await until(() => logged(log).some((a) => a.includes(`--resume=${checkpoint}`)) && seen.widget.includes("Research"));
				assert.ok(logged(log).some((a) => a.includes(`--resume=${checkpoint}`)), JSON.stringify(logged(log)));
			} finally {
				await stop("", ctx);
				await until(() => sent.length > 0);
			}
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A plan the user declined in a tool call searched nothing, and the agent
// was told so, and not to start it again.
test("a tool call whose plan is declined searches nothing", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-noplan-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const { ctx } = uiCtx(f, (title) => (title === "Review the plan" ? "Cancel" : "▶ Start"));
			const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, undefined, undefined, ctx);
			assert.equal(r.details.outcome.status, "cancelled");
			assert.match(r.content[0].text, /plan was declined.*Web research did not start.*do not start or resume it again/s);
			const searched = logged(log).filter((a) => !readOnly(a) && !a.includes("--plan-only") && !a.includes("--clarify-only"));
			assert.deepEqual(searched, [], "a declined plan ran drsh's search");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// Dismissed clarifying questions in a tool call read to the agent as a
// failure, and it asked again; nothing may be searched for them either.
test("a tool call whose clarifying questions are dismissed searches nothing", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-noclarify-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const { ctx, seen } = uiCtx(f, (title) => (title === "deep-research settings" ? "▶ Start" : undefined));
			const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, undefined, undefined, ctx);
			assert.ok(seen.titles.length > 1, "no clarifying question was put to the user");
			assert.equal(r.details.outcome.status, "cancelled");
			assert.match(r.content[0].text, /clarifying questions were dismissed.*do not start or resume it again/s);
			const searched = logged(log).filter((a) => !readOnly(a) && !a.includes("--clarify-only"));
			assert.deepEqual(searched, [], "dismissed questions went on to plan or search");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A dialog that failed (an RPC client gone) must not keep the slot: every
// later research would be refused as "already going".
test("a tool call whose start screen fails frees the slot", async () => {
	const f = await load(fakeDrsh);
	const { ctx } = uiCtx(f, () => undefined);
	const select = ctx.ui.select;
	ctx.ui.select = async () => {
		throw new Error("the dialog went away");
	};
	await assert.rejects(f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, undefined, undefined, ctx), /the dialog went away/);
	ctx.ui.select = select;
	const r = await f.tools.get("deep_research")!.execute("2", { question: "Is Go faster?" }, undefined, undefined, ctx);
	assert.doesNotMatch(r.content[0].text, /already going/, r.content[0].text);
});

// Where a tool call's progress goes: in the terminal only in the call's
// row (above the editor it sat on Pi's working loader); in RPC both, its
// client drawing the row; with no UI only the row, there being no editor.
test("a tool call's progress goes above the editor, the call's row, or both, by mode", async () => {
	const plain = { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t } as unknown as Theme;
	const runIn = async (mode: "tui" | "rpc" | "none") => {
		const f = await load(fakeDrsh);
		const { ctx, seen } = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start"));
		let widgets = 0;
		const setWidget = ctx.ui.setWidget;
		ctx.ui.setWidget = (key: string, lines?: unknown) => {
			if (key === "deep-research" && lines !== undefined) widgets++;
			return setWidget(key, typeof lines === "function" ? ["drawn"] : lines);
		};
		if (mode === "tui") {
			ctx.mode = "tui";
			// Enter on the first line: Start, then Run this plan.
			ctx.ui.custom = <T>(factory: (tui: unknown, theme: Theme, kb: unknown, done: (r: T) => void) => { handleInput(d: string): void }) =>
				new Promise<T>((resolve) => factory(undefined, plain, getKeybindings(), resolve).handleInput("\r"));
		}
		if (mode === "none") ctx.hasUI = false;
		let rows = 0;
		const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, undefined, () => rows++, ctx);
		assert.equal(r.details.outcome.status, "complete", `${mode}: ${r.content[0].text.slice(0, 200)}`);
		return { rows, widgets, seen };
	};
	await withEnv({ FAKE_QUESTIONS: "none" }, async () => {
		const tui = await runIn("tui");
		assert.ok(tui.widgets === 0 && tui.rows > 0, `tui: ${tui.widgets} widgets, ${tui.rows} row updates`);
		const rpc = await runIn("rpc");
		assert.ok(rpc.widgets > 0 && rpc.rows > 0, `rpc: ${rpc.widgets} widgets, ${rpc.rows} row updates`);
		const none = await runIn("none");
		assert.ok(none.widgets === 0 && none.rows > 0, `no UI: ${none.widgets} widgets, ${none.rows} row updates`);
	});
});

// A resumed call's row is headed by "deep research resume" and the
// checkpoint's path: the result under it now names the question.
test("a resumed tool call's result names the question it went on with", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-resumed-"));
	try {
		const cp = join(dir, "old.abc.partial.json");
		writeFileSync(cp, JSON.stringify({ question: "How do work-stealing schedulers balance tasks?", plan: [{ name: "Queues" }] }));
		await withEnv({ DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const tool = f.tools.get("deep_research") as Tool & { renderResult: (...a: unknown[]) => { render(w: number): string[] } };
			const r = await tool.execute("1", { resume: cp }, undefined, undefined, f.ctx);
			assert.equal(r.details.outcome.status, "complete");
			const plain = { fg: (_c: string, t: string) => t, bold: (t: string) => t, italic: (t: string) => t, inverse: (t: string) => t };
			const lines = tool.renderResult(r, { expanded: false, isPartial: false }, plain, { args: { resume: cp } }).render(120).map((l) => l.trim());
			assert.equal(lines[0], "How do work-stealing schedulers balance tasks?", lines.join("\n"));
			// A new run's row already names its question: not again.
			const fresh = tool.renderResult(r, { expanded: false, isPartial: false }, plain, { args: { question: "q" } }).render(120).map((l) => l.trim());
			assert.notEqual(fresh[0], "How do work-stealing schedulers balance tasks?");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// loadMissing loads the extension with no DRSH_BIN, in a home and PATH of
// its own, so no drsh is found, its installer served from base; ctx asks
// through select.
async function loadMissing(home: string, base: string, select: (title: string, options: string[], o?: { signal?: AbortSignal }) => Promise<string | undefined>) {
	const f = fakePi();
	const was = process.env.DRSH_BIN;
	delete process.env.DRSH_BIN;
	try {
		const { default: deepResearch } = await import(`../src/index.ts?missing=${encodeURIComponent(home)}`);
		deepResearch(f.pi, { installerBase: base });
	} finally {
		if (was !== undefined) process.env.DRSH_BIN = was;
	}
	const ctx = { ...f.ctx, hasUI: true, ui: { ...f.ctx.ui, select } };
	await withEnv({ HOME: home, PATH: home }, () => f.handlers.get("session_start")!({}, ctx));
	return { ...f, ctx };
}

// installScript is an installer that puts the test double in
// ~/.local/bin, off PATH, as drsh's installer does on many systems.
const installScript = [
	'mkdir -p "$HOME/.local/bin"',
	`printf '#!/bin/sh\\nexec "%s" "%s" "$@"\\n' '${process.execPath}' '${fakeDrsh}' > "$HOME/.local/bin/drsh"`,
	'chmod +x "$HOME/.local/bin/drsh"',
	"echo '  ✓ installed drsh 9.9.9 to ~/.local/bin'",
].join("\n");

// missingDrsh runs f with a home and PATH where no drsh is, and drsh's
// installer served as script (404 when undefined).
async function missingDrsh(script: string | undefined, f: (home: string, base: string) => Promise<void>): Promise<void> {
	const home = mkdtempSync(join(tmpdir(), "pi-dr-home-"));
	const { base, server } = await serve(script);
	try {
		await withEnv({ HOME: home, PATH: [home, "/bin", "/usr/bin"].join(":"), SHELL: "/bin/bash" }, () => f(home, base));
	} finally {
		server.close();
		rmSync(home, { recursive: true, force: true });
	}
}

const unixUser = process.platform === "win32" || process.getuid?.() === 0;

// The gallery's install command installs the extension only, and the first
// run ended on an error with drsh's install command, where most users
// stopped. /research now offers to run that installer. "Not now" is first,
// so Enter alone does not run a script from the network.
test("with no drsh, /research offers its installer, and declining says how to install it", { skip: unixUser }, async () => {
	await missingDrsh(installScript, async (home, base) => {
		const asked: { title: string; options: string[] }[] = [];
		const f = await loadMissing(home, base, async (title, options) => (asked.push({ title, options }), "Not now"));
		await f.commands.get("research")!.handler("Is Go faster?", f.ctx);
		assert.equal(asked.length, 1);
		assert.deepEqual(asked[0].options, ["Not now", "Install drsh and add it to PATH", "Install drsh"]);
		assert.match(asked[0].title, /into \S+\.local\/bin/);
		assert.match(asked[0].title, /not on your PATH/);
		assert.match(asked[0].title, /curl -fsSL \S+\/install\.sh \| bash/);
		assert.match(f.notes.at(-1) ?? "", /drsh was not found[\s\S]*install\.sh/);
		assert.equal(existsSync(join(home, ".local", "bin", "drsh")), false);
	});
});

// Accepted, the installer runs and puts drsh off Pi's PATH; the extension
// finds it there, and the real tools replace the stand-in.
test("with no drsh, accepting the offer installs it and loads the real tools", { skip: unixUser }, async () => {
	await missingDrsh(installScript, async (home, base) => {
		const f = await loadMissing(home, base, async () => "Install drsh");
		assert.deepEqual(Object.keys(f.tools.get("deep_research")?.parameters.properties ?? {}), ["question"], "the stand-in");
		await f.commands.get("research-doctor")!.handler("", f.ctx);
		assert.ok(f.notes.includes("drsh: installed drsh 9.9.9 to ~/.local/bin"), f.notes.join("\n"));
		assert.ok("topics" in (f.tools.get("deep_research")?.parameters.properties ?? {}), "the real tool, with drsh's settings");
	});
});

// The first call of a session with no drsh installed it, then failed with
// "drsh is available now; call deep_research again": a turn spent, and the
// agent took the call for a ping. It runs the question it was given, through
// the start screen, and the stand-in carries the real tool's rules.
test("with no drsh, the agent's call installs it and runs the question it was given", { skip: unixUser }, async () => {
	await missingDrsh(installScript, async (home, base) => {
		const titles: string[] = [];
		const f = await loadMissing(home, base, async (title, options) => {
			titles.push(title);
			if (title.startsWith("deep-research runs drsh")) return "Install drsh";
			return options.find((o) => o === "▶ Start" || o === "▶ Run this plan");
		});
		const standIn = f.tools.get("deep_research")!;
		const rules = (standIn as { promptGuidelines?: string[] }).promptGuidelines ?? [];
		assert.ok(rules.some((g) => g.startsWith("Pass the question as the user asked it")), "the stand-in has the real tool's rules");
		const ctx = { ...f.ctx, ui: { ...f.ctx.ui, theme: { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t } } };
		const r = await withEnv({ FAKE_QUESTIONS: "none", DEEP_RESEARCH_PI_RUNS: home }, () => standIn.execute("1", { question: "Is Go faster?" }, undefined, undefined, ctx));
		assert.equal(r.details.outcome.status, "complete", JSON.stringify(r.content));
		assert.equal(r.details.question, "Is Go faster?");
		assert.ok(titles.some((t) => t.startsWith("deep-research runs drsh")), titles.join(" | "));
		assert.ok("topics" in (f.tools.get("deep_research")?.parameters.properties ?? {}), "the real tool from then on");
	});
	// The start screen still decides: closed, nothing is planned.
	await missingDrsh(installScript, async (home, base) => {
		const log = join(home, "args.log");
		const f = await loadMissing(home, base, async (title) => (title.startsWith("deep-research runs drsh") ? "Install drsh" : undefined));
		const ctx = { ...f.ctx, ui: { ...f.ctx.ui, theme: { fg: (_c: string, t: string) => t, bold: (t: string) => t, inverse: (t: string) => t } } };
		const r = await withEnv({ FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: home }, () => f.tools.get("deep_research")!.execute("1", { question: "Is Go faster?" }, undefined, undefined, ctx));
		assert.equal(r.details.outcome.status, "cancelled");
		assert.ok(logged(log).every(readOnly), JSON.stringify(logged(log)));
	});
});

// drsh installed from Pi ran from Pi and from no terminal: ~/.local/bin was
// off PATH, and the installer's note saying so was dropped. Asked to add it,
// the installer is told to; either way its PATH lines are shown.
test("with no drsh, installing it and adding it to PATH tells the installer and shows what it did", { skip: unixUser }, async () => {
	const script = [
		installScript,
		'if [ "$DEEP_RESEARCH_MODIFY_PATH" = 1 ]; then echo "  ✓ added ~/.local/bin to your PATH in ~/.bashrc"; echo "  ! open a new terminal to run drsh there" >&2;',
		'else echo "  ! ~/.local/bin is not on your PATH. Add it with:" >&2; fi',
	].join("\n");
	await missingDrsh(script, async (home, base) => {
		const f = await loadMissing(home, base, async () => "Install drsh and add it to PATH");
		await f.commands.get("research-doctor")!.handler("", f.ctx);
		assert.ok(
			f.notes.includes("drsh: installed drsh 9.9.9 to ~/.local/bin\nadded ~/.local/bin to your PATH in ~/.bashrc\nopen a new terminal to run drsh there"),
			f.notes.join("\n---\n"),
		);
	});
	// Not picked, it is not added, even where Pi's own environment asks.
	await missingDrsh(script, async (home, base) => {
		const f = await loadMissing(home, base, async () => "Install drsh");
		await withEnv({ DEEP_RESEARCH_MODIFY_PATH: "1" }, () => f.commands.get("research-doctor")!.handler("", f.ctx));
		assert.ok(f.notes.includes("drsh: installed drsh 9.9.9 to ~/.local/bin\n~/.local/bin is not on your PATH. Add it with:"), f.notes.join("\n---\n"));
	});
});

// /research, the doctor and the agent's call finding drsh missing at once
// showed an offer each, and could run two installers over each other.
test("callers finding drsh missing at once share one offer and one install", { skip: unixUser }, async () => {
	await missingDrsh(installScript, async (home, base) => {
		let asked = 0;
		// The install offer alone: the agent's call goes on to its start
		// screen once drsh is in, and closing it ends the call.
		const f = await loadMissing(home, base, async (title) => {
			if (!title.startsWith("deep-research runs drsh")) return undefined;
			asked++;
			await new Promise((r) => setTimeout(r, 50));
			return "Install drsh";
		});
		await Promise.all([
			f.commands.get("research-doctor")!.handler("", f.ctx),
			f.tools.get("deep_research")!.execute("1", { question: "q" }, undefined, undefined, f.ctx).catch((e: Error) => e),
		]);
		assert.equal(asked, 1);
		assert.ok("topics" in (f.tools.get("deep_research")?.parameters.properties ?? {}));
	});
});

// One caller stopping took the offer, or the install, away from another
// still waiting on it; and stopped first, a caller still waited on the
// other's install.
test("a caller stopped while another waits on the same offer leaves it to that one", { skip: unixUser }, async () => {
	await missingDrsh(installScript, async (home, base) => {
		const agent = new AbortController();
		let answer!: (v: string) => void;
		let opened!: () => void;
		const open = new Promise<void>((r) => (opened = r));
		let asked = 0;
		const f = await loadMissing(home, base, (_t, _o, o) => {
			asked++;
			opened();
			return new Promise((r) => {
				answer = r;
				o?.signal?.addEventListener("abort", () => r(undefined as unknown as string));
			});
		});
		const call = f.tools.get("deep_research")!.execute("1", { question: "q" }, agent.signal, undefined, f.ctx);
		await open;
		const doctor = f.commands.get("research-doctor")!.handler("", f.ctx);
		await new Promise((r) => setTimeout(r, 20)); // the doctor joins the offer
		agent.abort();
		await assert.rejects(call, /drsh was not found/, "the stopped call ends without waiting for the install");
		answer("Install drsh");
		await doctor;
		assert.ok(existsSync(join(home, ".local", "bin", "drsh")), "the doctor's wait kept the install going");
		assert.equal(asked, 1, "one offer for both");
	});
});

// The agent's call stopped while the offer was open went on to install
// once the offer was answered.
test("a call stopped while the offer is open installs nothing", { skip: unixUser }, async () => {
	await missingDrsh(installScript, async (home, base) => {
		const abort = new AbortController();
		const f = await loadMissing(home, base, async () => {
			abort.abort();
			return "Install drsh";
		});
		await assert.rejects(f.tools.get("deep_research")!.execute("1", { question: "q" }, abort.signal, undefined, f.ctx), /drsh was not found/);
		assert.equal(existsSync(join(home, ".local", "bin", "drsh")), false);
	});
});

test("an installer that cannot be downloaded is reported, with how to install by hand", { skip: unixUser }, async () => {
	await missingDrsh(undefined, async (home, base) => {
		const f = await loadMissing(home, base, async () => "Install drsh");
		await f.commands.get("research")!.handler("Is Go faster?", f.ctx);
		assert.match(f.notes.at(-1) ?? "", /drsh's installer did not run: could not download[\s\S]*install\.sh/);
	});
});

// The installer runs in a process group of its own, which Pi's exit does
// not end: a session shut down mid-install left it running.
test("shutting the session down stops an install under way", { skip: unixUser }, async () => {
	await missingDrsh("sleep 30\n", async (home, base) => {
		const f = await loadMissing(home, base, async () => "Install drsh");
		const started = Date.now();
		const doctor = f.commands.get("research-doctor")!.handler("", f.ctx);
		await new Promise((r) => setTimeout(r, 300));
		await f.handlers.get("session_shutdown")!({}, f.ctx);
		await doctor;
		assert.ok(Date.now() - started < 5_000, `took ${Date.now() - started}ms`);
		assert.match(f.notes.at(-1) ?? "", /drsh was not found/);
	});
});

// The knowledge base is files only: its tool is there from the start, whatever
// drsh's settings, and needs no model bridge.
test("research_kb is registered at load and reads drsh kb's output", async () => {
	const f = await load(fakeDrsh);
	const tool = f.tools.get("research_kb");
	assert.ok(tool);
	// check lists related runs when there is no exact match: the copy must not say it finds only the same question.
	assert.match((tool as unknown as { description: string }).description, /action check says whether this same question was researched before[^.]*when it was not, it lists past runs worded differently/);
	assert.match(JSON.stringify(tool.parameters), /check: earlier runs of this same question, or related runs worded differently when there are none/);
	const r = await tool.execute("1", { action: "search", query: "glacier valley", reports: "/saved" }, undefined, undefined, f.ctx);
	assert.match(r.content[0].text, /Fjord formation/);
	assert.match(r.content[0].text, /under \/saved/);
	const shown = await tool.execute("2", { action: "show", id: "a1.x" }, undefined, undefined, f.ctx);
	assert.match(shown.content[0].text, /checker's verdict on c1/);
	await assert.rejects(tool.execute("3", { action: "show" }, undefined, undefined, f.ctx), /needs the id/);
});

test("research_kb is there even where drsh is missing, and says how to install it", async () => {
	const f = await load(join(tmpdir(), "no-such-drsh"));
	await assert.rejects(f.tools.get("research_kb")!.execute("1", { action: "search", query: "x" }, undefined, undefined, f.ctx), /drsh was not found[\s\S]*install\.sh/);
});

test("a cancelled research_kb says it was cancelled", async () => {
	const f = await load(fakeDrsh);
	await withEnv({ FAKE_KB: "hang" }, async () => {
		const abort = new AbortController();
		const call = f.tools.get("research_kb")!.execute("1", { action: "search", query: "x" }, abort.signal, undefined, f.ctx);
		setTimeout(() => abort.abort(), 200);
		await assert.rejects(call, /research_kb was cancelled/);
	});
});

test("/research-kb on a drsh without the command asks for drsh update", async () => {
	const f = await load(fakeDrsh);
	await withEnv({ FAKE_KB: "old" }, () => f.commands.get("research-kb")!.handler("glacier", f.ctx));
	assert.ok(f.notes.some((n) => /drsh update/.test(n)), f.notes.join("\n"));
});

// sent is what /research-kb put in the conversation.
function captureSent(f: Awaited<ReturnType<typeof load>>): string[] {
	const sent: string[] = [];
	(f.pi as { sendMessage: (m: { content: string }) => void }).sendMessage = (m) => void sent.push(m.content);
	return sent;
}

test("/research-kb shows a search, a capture, and a failure as a notice", async () => {
	const f = await load(fakeDrsh);
	const sent = captureSent(f);
	const run = f.commands.get("research-kb")!.handler;
	await run("glacier valley", f.ctx);
	await run("show a1.x", f.ctx);
	assert.match(sent[0], /1\. Fjord formation/);
	assert.match(sent[1], /checker's verdict on c1: supported/);
	await withEnv({ FAKE_KB: "stale" }, () => run("show a1.x", f.ctx));
	await withEnv({ FAKE_KB: "partial" }, () => run("glacier", f.ctx));
	await withEnv({ FAKE_KB: "mistyped" }, () => run("show a1.x", f.ctx));
	await run("", f.ctx);
	assert.equal(sent.length, 2, "a failure is a notice, not a message");
	assert.ok(f.notes.some((n) => /stale_capture.*Search again/.test(n)), f.notes.join("\n"));
	assert.equal(f.notes.filter((n) => /incomplete answer/.test(n)).length, 2, f.notes.join("\n"));
	assert.ok(f.notes.some((n) => /^Usage: \/research-kb/.test(n)), f.notes.join("\n"));
});

test("research_kb and /research-kb list the saved runs of any session", async () => {
	const root = tempDir("kb-list-");
	const other = tempDir("kb-list-other-");
	const save = (dir: string, name: string, run: object) => {
		mkdirSync(join(dir, name));
		writeFileSync(join(dir, name, run && "plan" in run ? "r.partial.json" : "r.json"), JSON.stringify(run));
	};
	save(root, "a", { question: "How do fjords form?", title: "Fjords", timestamp: "2026-03-01T10:00:00Z", report: "x", depth: "deep", confidence: "high" });
	save(root, "b", { question: "Why is ice blue?", timestamp: "2026-03-02T10:00:00Z", report: "x", error: "the fact-check failed" });
	save(root, "c", { question: "What is firn?", timestamp: "2026-03-03T10:00:00Z", plan: [] });
	save(other, "d", { question: "What is a moraine?", timestamp: "2026-03-04T10:00:00Z", report: "x" });
	const log = join(tempDir("kb-list-log-"), "log");
	const f = await load(fakeDrsh);
	const sent = captureSent(f);
	const tool = f.tools.get("research_kb")!;
	const list = async (more: object = {}) => (await tool.execute("1", { action: "list", ...more }, undefined, undefined, f.ctx)).content[0].text;
	const run = f.commands.get("research-kb")!.handler;
	await withEnv({ DEEP_RESEARCH_PI_RUNS: root, FAKE_LOG: log }, async () => {
		const all = await list();
		assert.ok(all.indexOf("What is firn?") < all.indexOf("Why is ice blue?") && all.indexOf("Why is ice blue?") < all.indexOf("Fjords"), all);
		assert.ok(all.includes(`- Fjords\n  2026-03-01 · complete · deep · high confidence\n  ${join(root, "a", "r.json")}`), all);
		assert.ok(all.includes(join(root, "c", "r.partial.json")), all);
		assert.match(await list({ limit: 1 }), /\(1 of 3\)[\s\S]*2 older not shown/);
		const failed = await list({ state: "failed" });
		assert.ok(failed.includes("Why is ice blue?") && !failed.includes("Fjords"), failed);
		const elsewhere = await list({ reports: other });
		assert.ok(elsewhere.includes(join(other, "d", "r.json")) && !elsewhere.includes("Fjords"), elsewhere);

		await run("list", f.ctx);
		assert.equal(sent[0], all);
		await run("list --state stopped --limit 5", f.ctx);
		assert.ok(sent[1].includes("What is firn?") && !sent[1].includes("Fjords"), sent[1]);
		await run("-- list", f.ctx);
		assert.deepEqual(logged(log).filter((a) => a[0] === "kb").at(-1), ["kb", "search", `--reports=${root}`, "--json", "--", "list"]);
		await run("list --state done", f.ctx);
		assert.match(f.notes.at(-1) ?? "", /--state needs one of/);
		assert.equal(sent.length, 3);
		const filters = { query: "ice blue", model: "Atlas", mode: "deep", confidence: "low", blocked: true };
		for (const key of Object.keys(filters)) assert.ok(key in tool.parameters.properties);
		const args = ["kb", "list", `--reports=${root}`, "--json", "--query=ice blue", "--model=Atlas", "--mode=deep", "--confidence=low", "--blocked", "--limit=20"];
		await list(filters);
		assert.deepEqual(logged(log).at(-1), args);
		await run("list -q ice blue --model Atlas --mode deep --confidence low --blocked", f.ctx);
		assert.deepEqual(logged(log).at(-1), args);
		for (const model of ["--model Atlas", "--model=Atlas", '--model "Atlas"', '--model="Atlas"', "--model 'Atlas'", "--model='Atlas'"]) {
			await run(`list -q "ice blue" ${model} --mode deep --confidence low --blocked`, f.ctx);
			assert.deepEqual(logged(log).at(-1), args, model);
		}
		await run('list --model "Atlas 2" --mode deep', f.ctx);
		assert.deepEqual(logged(log).at(-1), ["kb", "list", `--reports=${root}`, "--json", "--model=Atlas 2", "--mode=deep", "--limit=20"]);
		const calls = logged(log).length;
		await run('list --model "Atlas --mode deep', f.ctx);
		assert.equal(f.notes.at(-1), "--model needs a closing quote");
		for (const invalid of ["-q --blocked", '--query " "', "--model", "--mode slow", "--confidence unsure", "--blocked=maybe", "--blocked="]) {
			await run(`list ${invalid}`, f.ctx);
			assert.match(f.notes.at(-1) ?? "", /needs/);
		}
		assert.equal(logged(log).length, calls);
		await withEnv({ FAKE_KB: "oldlist" }, async () => {
			await assert.rejects(list(filters), /drsh update.*0\.78\.0/);
			await assert.rejects(list({ model: "Atlas" }), /model.*drsh update/);
			await run("list --model Atlas", f.ctx);
			assert.match(f.notes.at(-1) ?? "", /model.*drsh update/);
			await run("list --blocked", f.ctx);
			assert.match(f.notes.at(-1) ?? "", /drsh update.*0\.78\.0/);
			assert.equal(await list(), all);
			await run("list", f.ctx);
			assert.equal(sent.at(-1), all);
		});
		for (const mode of ["old", "nolist"]) {
			await withEnv({ FAKE_KB: mode }, async () => {
				await assert.rejects(list(), /drsh update.*0\.76\.0/);
				await run("list", f.ctx);
				assert.match(f.notes.at(-1) ?? "", /drsh update.*0\.76\.0/);
			});
		}
	});
});

test("research_kb and /research-kb narrow a search with drsh's filters", async () => {
	const log = join(tempDir("kb-filter-"), "log");
	const f = await load(fakeDrsh);
	const sent = captureSent(f);
	const tool = f.tools.get("research_kb")!;
	const props = (tool.parameters as unknown as { properties: Record<string, { type: string }>; required: string[] });
	assert.deepEqual([props.properties.domains.type, props.properties.cited.type, props.properties.full_text.type], ["array", "boolean", "boolean"]);
	assert.deepEqual(props.required, ["action"]);
	const run = f.commands.get("research-kb")!.handler;
	const search = (more: object) => tool.execute("1", { action: "search", query: "glacier", reports: "/saved", ...more }, undefined, undefined, f.ctx);
	await withEnv({ FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: "/saved" }, async () => {
		await search({ domains: ["ice.example"], cited: true, full_text: true });
		await search({});
		await run("--cited --domains ice.example glacier", f.ctx);
		assert.deepEqual(logged(log).filter((a) => a[0] === "kb"), [
			["kb", "search", "--reports=/saved", "--json", "--domains=ice.example", "--cited", "--full-text", "--", "glacier"],
			["kb", "search", "--reports=/saved", "--json", "--", "glacier"],
			["kb", "search", "--reports=/saved", "--json", "--domains=ice.example", "--cited", "--", "glacier"],
		]);
		assert.equal(sent.length, 1);
		// A bad option is a notice, and nothing is searched.
		await run("--citd glacier", f.ctx);
		assert.match(f.notes.at(-1) ?? "", /unknown option --citd/);
		assert.equal(logged(log).filter((a) => a[0] === "kb").length, 3);
	});
	await withEnv({ FAKE_KB: "none" }, async () => {
		assert.match((await search({ cited: true })).content[0].text, /that is cited in its run's report\. A search without the filters/);
	});
	await withEnv({ FAKE_KB: "unfiltered" }, async () => {
		await assert.rejects(search({ full_text: true }), /drsh update.*0\.75\.0/);
		await run("--cited glacier", f.ctx);
		assert.match(f.notes.at(-1) ?? "", /drsh update.*0\.75\.0/);
		assert.match((await search({})).content[0].text, /Fjord formation/, "an older drsh still searches without filters");
	});
	await withEnv({ FAKE_KB: "oldrun" }, async () => {
		await assert.rejects(tool.execute("1", { action: "search", run: "/saved/run-1" }, undefined, undefined, f.ctx), /drsh update.*0\.86\.0/);
		await run("--run /saved/run-1", f.ctx);
		assert.match(f.notes.at(-1) ?? "", /drsh update.*0\.86\.0/);
	});
	assert.equal(sent.length, 1);
});

test("--latest searches the session's last finished run, else the newest saved one", async () => {
	const root = tempDir("kb-latest-");
	const other = tempDir("kb-latest-other-");
	const log = join(tempDir("kb-latest-log-"), "log");
	const save = (dir: string, name: string, day: number, more: object = {}) => {
		const path = join(dir, name, "r.json");
		mkdirSync(join(dir, name));
		writeFileSync(path, JSON.stringify({ question: `Q ${name}?`, timestamp: `2026-03-0${day}T10:00:00Z`, report: "x", ...more }));
		return path;
	};
	const f = await load(fakeDrsh);
	const sent = captureSent(f);
	const tool = f.tools.get("research_kb")!;
	const latest = (more: object = {}) => tool.execute("1", { action: "search", latest: true, ...more }, undefined, undefined, f.ctx);
	const cmd = f.commands.get("research-kb")!.handler;
	const searches = () => logged(log).filter((a) => a[0] === "kb" && a[1] === "search");
	const picked = () => searches().at(-1)?.find((a) => a.startsWith("--run="))?.slice("--run=".length);
	const record = (json: string, more: object = {}) => f.pi.appendEntry("deep-research-run", { question: "q", json, status: "complete", ...more });
	await withEnv({ FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: root }, async () => {
		// Nothing to search: said on both surfaces, with no search made.
		save(root, "failed", 8, { error: "the fact-check failed" });
		await assert.rejects(latest(), /no finished run to search in /);
		await cmd("--latest glacier", f.ctx);
		assert.match(f.notes.at(-1) ?? "", /no finished run to search in /);
		await withEnv({ FAKE_KB_UNREAD: "1" }, () => assert.rejects(latest(), /1 saved file could not be read/));
		await assert.rejects(latest({ run: root }), /either latest or run, not both/);
		await cmd(`--latest --run ${root}`, f.ctx);
		assert.match(f.notes.at(-1) ?? "", /either --latest or --run, not both/);
		assert.deepEqual(searches(), []);
		assert.equal(sent.length, 0);

		// No session run: the newest complete one saved, instant or not.
		const old = save(root, "old", 1);
		const older = save(root, "older", 2);
		const newest = save(root, "newest", 5, { instant: true, depth: "instant" });
		assert.match((await latest()).content[0].text, /^Saved sources from .*newest.r\.json \(in citation order/);
		await cmd("--latest --domains ice.example --cited --full-text fjord", f.ctx);
		assert.deepEqual(searches(), [
			["kb", "search", `--reports=${root}`, "--json", `--run=${newest}`, "--limit=100"],
			["kb", "search", `--reports=${root}`, "--json", `--run=${newest}`, "--domains=ice.example", "--cited", "--full-text", "--", "fjord"],
		]);
		assert.equal(sent.length, 1);

		// The session's last run wins over a newer saved one; a reshaped
		// report, a failed run and one outside the folder do not hide it.
		const elsewhere = save(other, "elsewhere", 1);
		const elsewhereNewer = save(other, "newer", 3);
		record(old);
		record(older);
		record(newest, { reshaped: true });
		record(join(root, "failed", "r.json"), { status: "failed" });
		record(elsewhere);
		await latest();
		assert.equal(picked(), older);
		// In another folder, only a session run inside it counts.
		await latest({ reports: other });
		assert.equal(picked(), elsewhere);
		rmSync(elsewhere);
		await latest({ reports: other });
		assert.equal(picked(), elsewhereNewer);
		// Gone or cut short, the session's run before it is next, then the
		// saved list.
		writeFileSync(older, '{"question":"Q');
		await latest();
		assert.equal(picked(), old);
		rmSync(older);
		rmSync(old);
		await latest();
		assert.equal(picked(), newest);
	});
});

test("--latest finds the session's run through a linked runs folder", { skip: process.platform === "win32" }, async () => {
	const real = tempDir("kb-latest-real-");
	const link = join(tempDir("kb-latest-link-"), "runs");
	symlinkSync(real, link);
	const log = join(tempDir("kb-latest-log-"), "log");
	mkdirSync(join(real, "a"));
	writeFileSync(join(real, "a", "r.json"), JSON.stringify({ question: "q", report: "x" }));
	const f = await load(fakeDrsh);
	f.pi.appendEntry("deep-research-run", { question: "q", json: join(real, "a", "r.json"), status: "complete" });
	await withEnv({ FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: link }, async () => {
		await f.tools.get("research_kb")!.execute("1", { action: "search", latest: true }, undefined, undefined, f.ctx);
	});
	const calls = logged(log).filter((a) => a[0] === "kb");
	assert.deepEqual(calls, [["kb", "search", `--reports=${link}`, "--json", `--run=${join(link, "a", "r.json")}`, "--limit=100"]]);
});

test("research_kb and /research-kb list or search a single run with --run", async () => {
	const dir = tempDir("kb-run-");
	const log = join(dir, "log");
	const f = await load(fakeDrsh);
	const sent = captureSent(f);
	const tool = f.tools.get("research_kb")!;
	const props = (tool.parameters as unknown as { properties: Record<string, { type: string }> });
	assert.equal(props.properties.run.type, "string");
	const runCmd = f.commands.get("research-kb")!.handler;
	await withEnv({ FAKE_LOG: log, FAKE_QUESTIONS: "none", DEEP_RESEARCH_PI_RUNS: dir }, async () => {
		const listed = await tool.execute("1", { action: "search", run: `${dir}/run-1` }, undefined, undefined, f.ctx);
		assert.match(listed.content[0].text, new RegExp(`^Saved sources from ${dir.replace(/[.*+?^${}()|[\]\\]/g, "\\$&")}/run-1 \\(in citation order`));
		assert.doesNotMatch(listed.content[0].text, /partial match/);
		assert.match(listed.content[0].text, /id: r1\b/);
		// Refs from a --run listing work with show and deep_research revisit.
		const shown = await tool.execute("2", { action: "show", id: "r1" }, undefined, undefined, f.ctx);
		assert.match(shown.content[0].text, /checker's verdict on c1/);
		const seenRows: string[][] = [];
		const { ctx } = uiCtx(f, (title, options) => {
			if (title === "deep-research settings") seenRows.push(options);
			return title === "Review the plan" ? options[0] : "▶ Start";
		});
		const reread = await f.tools.get("deep_research")!.execute("2b", { question: "q", revisit: ["r1"] }, undefined, undefined, ctx);
		assert.equal(reread.details.outcome.status, "complete");
		const captureId = JSON.parse(readFileSync(fixture("kb-search.json"), "utf8")).results[0].best.id as string;
		assert.ok(logged(log).some((a) => a.includes("--plan-only") && a.includes(`--revisit=${captureId}`)));
		// Empty-query --run listing also offers its shown pages on the start screen (coverage 1).
		await tool.execute("2c", { action: "search", run: `${dir}/run-1` }, undefined, undefined, f.ctx);
		await f.tools.get("deep_research")!.execute("2d", { question: "q2" }, undefined, undefined, ctx);
		assert.ok(seenRows.at(-1)?.some((o) => /^revisit: 0 selected of 2$/.test(o)), JSON.stringify(seenRows.at(-1)));
		await tool.execute("3", { action: "search", run: `${dir}/run-1/How-do-glaciers.json`, query: "fjord", domains: ["ice.example"], cited: true, full_text: true, limit: 5 }, undefined, undefined, f.ctx);
		await tool.execute("3b", { action: "search", run: `${dir}/run-1`, limit: 5 }, undefined, undefined, f.ctx);
		await runCmd(`--run "${dir}/my run/How-do-glaciers.json"`, f.ctx);
		await runCmd(`--run=${dir}/run-1 --cited glacier`, f.ctx);
		assert.deepEqual(logged(log).filter((a) => a[0] === "kb" && a[1] === "search"), [
			["kb", "search", `--reports=${dir}`, "--json", `--run=${dir}/run-1`, "--limit=100"],
			["kb", "search", `--reports=${dir}`, "--json", `--run=${dir}/run-1`, "--limit=100"],
			["kb", "search", `--reports=${dir}`, "--json", `--run=${dir}/run-1/How-do-glaciers.json`, "--limit=5", "--domains=ice.example", "--cited", "--full-text", "--", "fjord"],
			["kb", "search", `--reports=${dir}`, "--json", `--run=${dir}/run-1`, "--limit=5"],
			["kb", "search", `--reports=${dir}`, "--json", `--run=${dir}/my run/How-do-glaciers.json`, "--limit=100"],
			["kb", "search", `--reports=${dir}`, "--json", `--run=${dir}/run-1`, "--cited", "--", "glacier"],
		]);
		assert.equal(sent.length, 2);
		assert.match(sent[0], /^Saved sources from .*my run\/How-do-glaciers\.json/);
		assert.match(sent[1], /^Saved sources matching "glacier valley erodes" in .*run-1/);
		// Missing both query and run still fails cleanly on both surfaces.
		await assert.rejects(tool.execute("4", { action: "search" }, undefined, undefined, f.ctx), /search needs a query or run/);
		await assert.rejects(tool.execute("5", { action: "search", run: "   " }, undefined, undefined, f.ctx), /run needs a run folder or \.json path/);
		await runCmd("--cited", f.ctx);
		assert.match(f.notes.at(-1) ?? "", /needs words to look for/);
	});
});

// Nothing told the agent to look at the saved runs, so it started a run on
// a question already researched under other words. The tool tells it to
// search them first, and to ask before running again. Its stand-in does
// not: with no drsh the search fails, and the agent reported that as no
// earlier run and never reached the offer to install.
test("the agent is told to search the saved runs before a new run", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-guide-"));
	try {
		const told = async (bin: string) => {
			const f = await load(bin);
			assert.ok(f.tools.has("research_kb"), "the tool it names is there");
			return f.tools.get("deep_research") as unknown as { description: string; promptGuidelines: string[] };
		};
		const tool = await told(fakeDrsh);
		const rule = tool.promptGuidelines.find((g) => g.startsWith("Before a new deep_research run")) ?? "";
		assert.match(rule, /research_kb with action search/);
		// Search reads finished runs' sources: a stopped run is check's.
		assert.match(rule, /If it finds none[\s\S]*action check/);
		assert.match(rule, /ask whether to use it or research afresh, before calling deep_research/);
		assert.match(rule, /a lookup that fails: go on to deep_research/);
		// Narrower runs whose pages overlap made the agent stop and ask.
		assert.match(rule, /covers the question only when it researched this question, however worded; a narrower run whose saved pages overlap does not/);
		assert.match(rule, /only loosely related pages or narrower runs, or a lookup that fails: go on to deep_research without asking/);
		assert.match(tool.description, /search the saved runs with research_kb, unless the user asked for a fresh one/);
		const standIn = await told(join(dir, "no-drsh"));
		assert.ok(standIn.promptGuidelines.length > 0);
		assert.ok(![standIn.description, ...standIn.promptGuidelines].some((t) => /Before a new/.test(t)), "the stand-in has nothing to search with");
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The agent ran a one-fact lookup as a whole checked run: the rules said to
// leave the depth unset unless the user asked, and the tool said it was not
// for quick lookups. They now say how to size a run, that going lighter is
// the agent's call and heavier the user's, and the stand-in gets the same.
test("the agent is told to size the run, instant for a single fact", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-size-"));
	try {
		const told = async (bin: string) => (await load(bin)).tools.get("deep_research") as unknown as { description: string; promptGuidelines: string[] };
		const tool = await told(fakeDrsh);
		assert.ok(tool.promptGuidelines.some((g) => g.startsWith("Use deep_research when") && /look up a single fact on the web \(mode instant\)/.test(g)), "a web lookup is the tool's too");
		const rule = tool.promptGuidelines.find((g) => g.startsWith("Size the run with mode")) ?? "";
		assert.match(rule, /single fact, figure, date, version, definition or what\/where is → instant/);
		assert.match(rule, /short sourced answer on one point from a few pages → quick/);
		assert.match(rule, /a comparison of options, or any question that needs several angles weighed → leave mode unset/);
		assert.match(rule, /deep only when the user asks for thoroughness/);
		assert.match(rule, /lighter than the default is yours to pick; a heavier one only when the user asks/);
		assert.match(rule, /user's own choice of depth or setting always wins/);
		assert.ok(tool.promptGuidelines.some((g) => /instant run is not fact-checked: when you answer from one, say so/.test(g)));
		assert.match(tool.description, /For a quick lookup use mode instant; a full run takes minutes/);
		assert.doesNotMatch(tool.description, /not as a quick lookup/);
		const standIn = await told(join(dir, "no-drsh"));
		assert.ok(standIn.promptGuidelines.includes(rule), "the stand-in sizes runs the same way");
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// Asked for a PDF report, the agent said deep_research wrote only Markdown
// and stopped to ask for a converter: the files a run writes were named
// only in its result. Both the tool and its stand-in name them up front.
test("the agent is told a run writes .md, .pdf and .json artifacts", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-files-"));
	try {
		const told = async (bin: string) => (await load(bin)).tools.get("deep_research") as unknown as { description: string; promptGuidelines: string[] };
		const files = /writes the report as \.md, \.pdf and \.json and returns their paths in Artifacts:/;
		const tool = await told(fakeDrsh);
		assert.match(tool.description, files);
		const rule = tool.promptGuidelines.find((g) => g.startsWith("A finished run writes its report as .md, .pdf and .json")) ?? "";
		assert.match(rule, /lists their paths under Artifacts:/);
		assert.match(rule, /do not tell them it writes only Markdown, ask which converter to use, or convert the \.md yourself/);
		const standIn = await told(join(dir, "no-drsh"));
		assert.deepEqual(Object.keys((standIn as unknown as { parameters: { properties: object } }).parameters.properties), ["question"], "the stand-in");
		assert.match(standIn.description, files);
		assert.ok(standIn.promptGuidelines.includes(rule), "the stand-in names the files the same way");
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A question asked again was planned and run with no word of the runs
// already saved of it. The plan review now says so while the user decides,
// through edits too, from one check; a question never asked says nothing,
// and a check that could not be made says that, not "none". An instant
// plan has no review and no check.
test("the plan review says when the question was researched before", async () => {
	const fjords = JSON.parse(readFileSync(fixture("kb-check.json"), "utf8")).question as string;
	const earlier = /Researched before: 1 earlier run of this question[\s\S]*2026-03-01 · complete · run-1\/How-do-glaciers\.json/;
	const cases: { env: Record<string, string>; want: RegExp | null; edits?: number; checks?: number; within?: number }[] = [
		{ env: { FAKE_PLAN_QUESTION: fjords }, want: earlier, edits: 2 },
		{ env: {}, want: null },
		{ env: { FAKE_PLAN_QUESTION: fjords, FAKE_KB: "old" }, want: /Could not check for earlier runs of this question: this drsh has no kb command/ },
		{ env: { FAKE_PLAN_QUESTION: fjords, FAKE_KB: "stubborn" }, want: /Could not check for earlier runs of this question: it took too long/, within: 4500 },
		{ env: { FAKE_PLAN_QUESTION: fjords, FAKE_INSTANT: "1" }, want: null, checks: 0 },
	];
	for (const c of cases) {
		const dir = mkdtempSync(join(tmpdir(), "pi-dr-check-"));
		const log = join(dir, "args.log");
		try {
			await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir, ...c.env }, async () => {
				const f = await load(fakeDrsh);
				let edits = c.edits ?? 0;
				const atReview: string[] = [];
				const { ctx, seen } = uiCtx(
					f,
					(title, options) => {
						if (title !== "Review the plan") return "▶ Start";
						// What the user sees while deciding, not after.
						atReview.push(seen.plan.at(-1) ?? "");
						return edits-- > 0 ? "Edit sub-topics" : options[0];
					},
					() => "Benchmarks\nMemory use",
				);
				const began = Date.now();
				const r = await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "standard" }, undefined, undefined, ctx);
				assert.equal(r.details.outcome.status, "complete");
				if (c.within) assert.ok(Date.now() - began < c.within, `the review waited ${Date.now() - began} ms on the check`);
				for (const shown of atReview) {
					if (c.want) assert.match(shown, c.want);
					else assert.ok(!/Researched before|Could not check/.test(shown), shown);
				}
				assert.equal(atReview.length, c.checks === 0 ? 0 : (c.edits ?? 0) + 1, `reviews: ${atReview.length}`);
				const checks = logged(log).filter((a) => a[0] === "kb");
				assert.equal(checks.length, c.checks ?? 1, JSON.stringify(checks));
				if (checks.length) assert.deepEqual(checks[0].slice(0, 4), ["kb", "check", `--reports=${dir}`, "--json"]);
				// Advice only: nothing of it reaches the run.
				const runArgs = logged(log).filter((a) => a.some((x) => x.startsWith("--plan=")));
				assert.ok(runArgs.length === 1 && !runArgs[0].includes("kb"), JSON.stringify(runArgs));
				const planFile = runArgs[0].find((x) => x.startsWith("--plan="))!.slice("--plan=".length);
				assert.ok(!/Researched before|How-do-glaciers/.test(readFileSync(planFile, "utf8")), "the check reached the plan");
			});
		} finally {
			rmSync(dir, { recursive: true, force: true });
		}
	}
});

// A stop while the plan review waits on its check for earlier runs ends
// the run then, not when the check gives up or drsh exits: the check is
// advice, and drsh here ignores the stop.
test("stopping a run while its earlier-runs check runs stops it at once", async () => {
	const fjords = JSON.parse(readFileSync(fixture("kb-check.json"), "utf8")).question as string;
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-check-stop-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir, FAKE_PLAN_QUESTION: fjords, FAKE_KB: "stubborn" }, async () => {
			const f = await load(fakeDrsh);
			const { ctx } = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start"));
			const abort = new AbortController();
			const running = f.tools.get("deep_research")!.execute("1", { question: "q", mode: "standard" }, abort.signal, undefined, ctx);
			// Stop once the check has started.
			const began = Date.now();
			while (!logged(log).some((a) => a[0] === "kb-stubborn")) {
				if (Date.now() - began > 5000) assert.fail("the check never started");
				await new Promise((r) => setTimeout(r, 20));
			}
			const stoppedAt = Date.now();
			abort.abort();
			const r = await running;
			assert.ok(Date.now() - stoppedAt < 1500, `the stop took ${Date.now() - stoppedAt} ms`);
			assert.equal(r.details.outcome?.status, "cancelled", JSON.stringify(r.details.outcome));
			assert.ok(!logged(log).some((a) => a.some((x) => x.startsWith("--plan="))), "the run went on after the stop");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The agent chose pages from earlier runs to read again. They are read
// only with the user's say-so: the start screen names each page, the user
// can drop any, the plan review lists what is left, and the run and its
// plan carry only those. With no UI there is nobody to approve them.
test("pages to revisit are approved on the start screen and carried to the run", async () => {
	const id = JSON.parse(readFileSync(fixture("kb-show.json"), "utf8")).capture.id as string;
	for (const keep of [true, false]) {
		const dir = mkdtempSync(join(tmpdir(), "pi-dr-revisit-"));
		const log = join(dir, "args.log");
		try {
			await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
				const f = await load(fakeDrsh);
				let screens = 0;
				const { ctx, seen } = uiCtx(
					f,
					(title, options) => {
						if (title === "Review the plan") return options[0];
						if (title.startsWith("Pages to read again")) return options.find((o) => o.includes("[x]")) ?? "Done";
						// The first screen opens the revisit row when the user
						// drops the page, then Start.
						if (!keep && screens++ === 0) return options.find((o) => o.startsWith("revisit:"));
						return "▶ Start";
					},
					() => "",
				);
				const r = await f.tools.get("deep_research")!.execute("1", { question: "q", revisit: [id] }, undefined, undefined, ctx);
				assert.equal(r.details.outcome.status, "complete");
				const first = seen.options.get("deep-research settings")?.[0] ?? [];
				assert.ok(first.includes("revisit: 1 page: https://ice.example/fjord · agent"), first.join("\n"));
				const planned = logged(log).find((a) => a.includes("--plan-only"))!;
				const runs = logged(log).filter((a) => a.some((x) => x.startsWith("--plan=")));
				if (keep) {
					assert.ok(planned.includes(`--revisit=${id}`) && planned.includes(`--kb=${dir}`), JSON.stringify(planned));
					assert.match(seen.plan.join("\n"), /revisits 1 page first: https:\/\/ice\.example\/fjord/);
					const plan = JSON.parse(readFileSync(runs[0].find((x) => x.startsWith("--plan="))!.slice("--plan=".length), "utf8"));
					assert.equal(plan.revisit?.[0]?.id, id);
				} else {
					assert.ok(!planned.some((a) => a.startsWith("--revisit")), JSON.stringify(planned));
					// Passed by its full id, it has no short name: the note says
					// the id, not a name the agent never saw.
					assert.ok(r.content[0].text.includes(`The user chose not to revisit: ${id}\n`), r.content[0].text.slice(0, 600));
				}
			});
		} finally {
			rmSync(dir, { recursive: true, force: true });
		}
	}
});

// Two pages that differ only in a query are told apart by their exact URL;
// the user drops one, with sites given (which moves the row), and the run
// and the agent hear exactly which.
test("dropping one of two pages to revisit keeps the other", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-revisit-two-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			let screens = 0;
			let listed: string[] = [];
			const { ctx, seen } = uiCtx(f, (title, options) => {
				if (title === "Review the plan") return options[0];
				if (title.startsWith("Pages to read again")) {
					if (!listed.length) listed = options;
					return options[0].includes("[x]") ? options[0] : "Done";
				}
				return screens++ === 0 ? options.find((o) => o.startsWith("revisit:")) : "▶ Start";
			});
			const r = await f.tools.get("deep_research")!.execute("1", { question: "q", revisit: ["a1.one", "a1.two"], domains: ["ice.example"] }, undefined, undefined, ctx);
			assert.equal(r.details.outcome.status, "complete");
			assert.deepEqual(listed, ["1. [x] https://ice.example/fjord?v=a1.one", "2. [x] https://ice.example/fjord?v=a1.two", "Done"]);
			const first = seen.options.get("deep-research settings")?.[0] ?? [];
			// After Start and the question: the sites, then the pages.
			assert.equal(first[2], "sites: ice.example");
			assert.ok(first[3].startsWith("revisit: 2 pages"), first[3]);
			const planned = logged(log).find((a) => a.includes("--plan-only"))!;
			assert.deepEqual(planned.filter((a) => a.startsWith("--revisit")), ["--revisit=a1.two"]);
			assert.match(r.content[0].text, /The user chose not to revisit: a1\.one\n/);
			// The approved plan runs as it is: no page is looked up again (the
			// earlier-runs check before the review is kb check, not show).
			const after = logged(log).slice(logged(log).findIndex((a) => a.includes("--plan-only")) + 1);
			assert.ok(!after.some((a) => a[0] === "kb" && a[1] === "show"), JSON.stringify(after));
			assert.ok(after.some((a) => a.some((x) => x.startsWith("--plan="))) && !after.some((a) => a.some((x) => x.startsWith("--revisit"))), JSON.stringify(after));
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// drsh refuses an instant run that revisits pages; Start says so and the
// screen stays, where the depth or the pages can change.
test("Start refuses instant with pages to revisit", async () => {
	await withEnv({ FAKE_QUESTIONS: "none" }, async () => {
		const f = await load(fakeDrsh);
		let starts = 0;
		const notes: string[] = [];
		const { ctx } = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : starts++ < 1 ? "▶ Start" : undefined));
		ctx.ui.notify = (m: string) => void notes.push(m);
		const r = await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "instant", revisit: ["a1.one"] }, undefined, undefined, ctx);
		assert.ok(notes.some((n) => /instant run reads no page again/.test(n)), notes.join("\n"));
		assert.equal(r.details.outcome.status, "cancelled");
	});
});

// A stop while the pages are looked up ends the call at once, as a run the
// user stopped: drsh here ignores the stop.
test("stopping while the pages to revisit are looked up declines the run", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-revisit-stop-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, FAKE_KB: "stubborn", DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const { ctx, seen } = uiCtx(f, () => "▶ Start");
			const abort = new AbortController();
			const running = f.tools.get("deep_research")!.execute("1", { question: "q", revisit: ["a1.one"] }, abort.signal, undefined, ctx);
			const began = Date.now();
			while (!logged(log).some((a) => a[0] === "kb-stubborn")) {
				if (Date.now() - began > 5000) assert.fail("the lookup never started");
				await new Promise((r) => setTimeout(r, 20));
			}
			const at = Date.now();
			abort.abort();
			const r = await running;
			assert.ok(Date.now() - at < 1500, `the stop took ${Date.now() - at} ms`);
			assert.equal(r.details.outcome.status, "cancelled");
			assert.match(r.content[0].text, /Nothing was spent/);
			assert.ok(!seen.titles.includes("deep-research settings"));
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

test("revisit is refused with no UI, and an ID that does not resolve fails before the start screen", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-revisit-headless-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log }, async () => {
			const f = await load(fakeDrsh);
			await assert.rejects(f.tools.get("deep_research")!.execute("1", { question: "q", revisit: ["a1.x"] }, undefined, undefined, f.ctx), /approve the pages on Pi's start screen/);
			// Loading the extension reads drsh's settings; the call runs nothing.
			assert.deepEqual(logged(log).filter((a) => a[0] !== "settings" && a[0] !== "--version"), [], "drsh ran for a call refused before anything");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
	await withEnv({ FAKE_QUESTIONS: "none" }, async () => {
		const f = await load(fakeDrsh);
		const { ctx, seen } = uiCtx(f, () => "▶ Start");
		await assert.rejects(f.tools.get("deep_research")!.execute("1", { question: "q", revisit: ["bad.id"] }, undefined, undefined, ctx), /not_found/);
		assert.ok(!seen.titles.includes("deep-research settings"));
	});
	await withEnv({ FAKE_QUESTIONS: "none", FAKE_KB: "old" }, async () => {
		const f = await load(fakeDrsh);
		const { ctx, seen } = uiCtx(f, () => "▶ Start");
		await assert.rejects(f.tools.get("deep_research")!.execute("1", { question: "q", revisit: ["a1.x"] }, undefined, undefined, ctx), /drsh update/);
		assert.ok(!seen.titles.includes("deep-research settings"), "the start screen opened for pages that did not resolve");
	});
});

// The agent passes the short name a search gave; the run is asked for the
// page by its capture ID.
test("revisit takes the short ids research_kb search gives", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-refs-"));
	const log = join(dir, "args.log");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const found = await f.tools.get("research_kb")!.execute("1", { action: "search", query: "glacier" }, undefined, undefined, f.ctx);
			assert.match(found.content[0].text, /id: r1\b/);
			const { ctx } = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start"));
			const r = await f.tools.get("deep_research")!.execute("2", { question: "q", revisit: ["r1"] }, undefined, undefined, ctx);
			assert.equal(r.details.outcome.status, "complete");
			const id = JSON.parse(readFileSync(fixture("kb-search.json"), "utf8")).results[0].best.id as string;
			const planned = logged(log).find((a) => a.includes("--plan-only"))!;
			assert.ok(planned.includes(`--revisit=${id}`), JSON.stringify(planned));
			const before = logged(log).length;
			await assert.rejects(f.tools.get("deep_research")!.execute("3", { question: "q", revisit: ["r7"] }, undefined, undefined, ctx), /search again/);
			await assert.rejects(f.tools.get("research_kb")!.execute("4", { action: "show", id: "r7" }, undefined, undefined, f.ctx), /search again/);
			await f.commands.get("research-kb")!.handler("show r7", f.ctx);
			assert.match(f.notes.at(-1) ?? "", /search again/);
			assert.equal(logged(log).length, before, "drsh ran for a name no search gave");
			// show takes the name, and drsh gets the capture's id.
			await f.tools.get("research_kb")!.execute("5", { action: "show", id: "r1" }, undefined, undefined, f.ctx);
			assert.equal(logged(log).at(-1)!.at(-1), id);
			// A dropped page is named as the agent passed it.
			const drop = uiCtx(f, (title, options) => {
				if (title === "Review the plan") return options[0];
				if (title.startsWith("Pages to read again")) return options.find((o) => o.includes("[x]")) ?? "Done";
				return options.find((o) => o.startsWith("revisit: 1")) ?? "▶ Start";
			});
			const dropped = await f.tools.get("deep_research")!.execute("6", { question: "q", revisit: ["r1"] }, undefined, undefined, drop.ctx);
			assert.match(dropped.content[0].text, /The user chose not to revisit: r1\n/);
			// A reload starts the extension over and keeps the conversation,
			// where r1 still stands; the next capture is not r1.
			await f.handlers.get("session_tree")?.({ type: "session_tree" }, f.ctx);
			await f.tools.get("research_kb")!.execute("7", { action: "show", id: "r1" }, undefined, undefined, f.ctx);
			assert.equal(logged(log).at(-1)!.at(-1), id);
			// Another branch, with no search, never gave it.
			f.ctx.sessionManager.getBranch = () => [];
			await f.handlers.get("session_tree")?.({ type: "session_tree" }, f.ctx);
			await assert.rejects(f.tools.get("research_kb")!.execute("8", { action: "show", id: "r1" }, undefined, undefined, f.ctx), /search again/);
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// A search that ends after /tree moved to another branch would name its
// captures on that branch, where the conversation never had it.
test("a search finishing on another branch gives no names there", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-refs-branch-"));
	try {
		await withEnv({ DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const searching = f.tools.get("research_kb")!.execute("1", { action: "search", query: "glacier" }, undefined, undefined, f.ctx);
			const other: typeof f.ctx.sessionManager extends { getBranch: () => infer T } ? T : never = [];
			f.ctx.sessionManager.getBranch = () => other;
			await f.handlers.get("session_tree")?.({ type: "session_tree" }, f.ctx);
			await assert.rejects(searching, /another branch/);
			await assert.rejects(f.tools.get("research_kb")!.execute("2", { action: "show", id: "r1" }, undefined, undefined, f.ctx), /search again/);
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// An agent asked to revisit what it had just found often left the pages off
// its call, and the start screen had no way to put them back. It now offers
// the last search's pages, none ticked; what the user ticks is looked up,
// read from where the search found it, and named to the agent.
// saveAsk saves the /research-confirm setting under dir/config, as the
// extension keeps it in the config folder, and returns that folder.
function saveAsk(dir: string, ask: string): string {
	const config = join(dir, "config");
	mkdirSync(join(config, "deep-research-pi"), { recursive: true });
	writeFileSync(join(config, "deep-research-pi", "ask-first.json"), JSON.stringify({ ask_first: ask }));
	return config;
}

// o.ask is the /research-confirm setting saved before the session starts,
// in a config folder of the test's own.
async function offering(env: Record<string, string>, run: (f: Awaited<ReturnType<typeof load>>, log: string, dir: string) => Promise<void>, o: { ask?: string } = {}) {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-offer-"));
	const log = join(dir, "args.log");
	const config: Record<string, string> = o.ask ? { XDG_CONFIG_HOME: saveAsk(dir, o.ask) } : {};
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: dir, ...config, ...env }, async () => {
			const f = await load(fakeDrsh);
			await f.handlers.get("message_start")!({ message: { role: "user" } }, f.ctx);
			await run(f, log, dir);
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
}
const kbSearch = (f: Awaited<ReturnType<typeof load>>, more: object = {}) => f.tools.get("research_kb")!.execute("s", { action: "search", query: "glacier", ...more }, undefined, undefined, f.ctx);

test("/research revisits pages from /research-kb and capture IDs through plan review and the result card", async () => {
	await offering({}, async (f, log, dir) => {
		await f.commands.get("research-kb")!.handler("glacier valley", f.ctx);
		const hits = JSON.parse(readFileSync(fixture("kb-search.json"), "utf8")).results;
		const ids = [hits[0].best.id, "a1.other", hits[1].best.id];
		const { ctx, seen } = uiCtx(f, (_title, options) => options[0]);
		const sent: unknown[] = [];
		f.pi.sendMessage = (m) => void sent.push(m);
		await f.commands.get("research")!.handler("--revisit r1,a1.other --revisit=r2 What changed?", ctx);
		await until(() => sent.length > 0);
		assert.ok(!seen.titles.includes("deep-research settings"));
		assert.match(seen.plan.join("\n"), /revisits 3 pages first/);
		const calls = logged(log);
		const plan = calls.find((a) => a.includes("--plan-only"))!;
		assert.deepEqual(plan.filter((a) => a.startsWith("--revisit=")), ids.map((id) => `--revisit=${id}`));
		assert.ok(plan.includes(`--kb=${dir}`));
		assert.deepEqual(calls.filter((a) => a[1] === "show").map((a) => a.at(-1)), ids);
		assert.ok(calls.some((a) => a.some((x) => x.startsWith("--plan="))));
		const render = f.renderers.get("deep-research")!;
		const theme = { ...ctx.ui.theme, bg: (_c: string, t: string) => t };
		const card = (expanded: boolean) => render(sent[0], { expanded, keyHint: () => "" }, theme)!.render(100).join("\n");
		assert.match(card(false), /Revisit: 3 pages approved, 3 read/);
		assert.match(card(true), /ice\.example\/fjord: read/);
	});
});

test("/research rejects invalid revisits before any research step", async () => {
	await offering({}, async (f, log) => {
		const { ctx } = uiCtx(f, (_title, options) => options[0]);
		for (const [args, error] of [
			["--revisit r99 q", /r99.*session/],
			["--revisit a1.one,bad q", /no capture bad/],
			["--revisit a1.one --mode instant q", /--revisit.*instant/],
			["--revisit a,b,c,d,e,f,g,h,i,j --revisit k q", /at most 10/],
		] as const) {
			await f.commands.get("research")!.handler(args, ctx);
			assert.match(f.notes.at(-1)!, error);
			assert.ok(logged(log).every(readOnly));
		}
	});
});

test("/research keeps resolved revisits when handing local search setup to the agent", async () => {
	await offering({ FAKE_SEARCH: "public" }, async (f) => {
		await kbSearch(f);
		const { ctx } = uiCtx(f, (title) => title.startsWith("Web search has nothing") ? "Set up local search" : "▶ Start");
		await f.commands.get("research")!.handler("--revisit r1 q", ctx);
		const call = f.prompts[0].text.match(/Then call deep_research with these arguments: (.*)$/)?.[1];
		const id = JSON.parse(readFileSync(fixture("kb-search.json"), "utf8")).results[0].best.id;
		assert.deepEqual(JSON.parse(call!), { question: "q", revisit: [id] });
	});
});
const userSays = (f: Awaited<ReturnType<typeof load>>, content = "") => f.handlers.get("message_start")!({ message: { role: "user", content } }, f.ctx);
const research = (f: Awaited<ReturnType<typeof load>>, ctx: unknown, more: object = {}) => f.tools.get("deep_research")!.execute("r", { question: "q", ...more }, undefined, undefined, ctx);
const revisitRows = (seen: { options: Map<string, string[][]> }) => (seen.options.get("deep-research settings") ?? []).flat().filter((o) => o.startsWith("revisit:"));
function startFresh(title: string, options: string[]): string {
	if (title === "deep-research settings") return "▶ Start";
	if (title === "No saved pages selected") return "Start without rereading";
	return options[0];
}

test("the start screen offers the last search's pages the agent left off", async () => {
	await offering({}, async (f, log, dir) => {
		await kbSearch(f);
		await userSays(f);
		let opened = false;
		const { ctx, seen } = uiCtx(f, (title, options) => {
			if (title === "Review the plan") return options[0];
			if (title.startsWith("Pages to read again")) return options.find((o) => o.includes("[ ]")) ?? "Done";
			if (!opened) {
				opened = true;
				return options.find((o) => o.startsWith("revisit:"));
			}
			return "▶ Start";
		});
		const r = await research(f, ctx);
		const best = JSON.parse(readFileSync(fixture("kb-search.json"), "utf8")).results[0].best as { id: string; url: string };
		assert.match(revisitRows(seen)[0], /^revisit: 0 selected of \d+ found by "glacier"$/);
		const planned = logged(log).find((a) => a.includes("--plan-only"))!;
		assert.ok(planned.includes(`--revisit=${best.id}`) && planned.includes(`--kb=${dir}`), JSON.stringify(planned));
		assert.ok(logged(log).some((a) => a[1] === "show" && a.at(-1) === best.id), "an added page was not looked up");
		assert.ok(r.content[0].text.includes(`The user added pages to revisit: r1 (${best.url})`), r.content[0].text.slice(0, 400));
		// Started: the offer is used up.
		const again = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start"));
		await research(f, again.ctx);
		assert.deepEqual(revisitRows(again.seen), []);
	});
});

// A page drsh's search listed for holding part of the query's words was offered on the start screen as
// "found by" the search, on a question never researched before, after the
// agent had judged the search unrelated. Only a page holding every word is.
test("the start screen offers only the searched pages that hold every word of the search", async () => {
	await offering({}, async (f) => {
		await kbSearch(f);
		await userSays(f);
		const searched = JSON.parse(readFileSync(fixture("kb-search.json"), "utf8")).results.map((g: { best: { url: string; match: { coverage: number } } }) => g.best);
		const whole = searched.filter((b: { match: { coverage: number } }) => b.match.coverage >= 1).map((b: { url: string }) => b.url);
		const half = searched.filter((b: { match: { coverage: number } }) => b.match.coverage < 1).map((b: { url: string }) => b.url);
		assert.ok(whole.length && half.length, "the fixture needs both");
		let opened = false;
		const picked: string[] = [];
		const { ctx, seen } = uiCtx(f, (title, options) => {
			if (title === "Review the plan") return options[0];
			if (title.startsWith("Pages to read again")) {
				picked.push(...options);
				return "Done";
			}
			if (!opened) {
				opened = true;
				return options.find((o) => o.startsWith("revisit:"));
			}
			return startFresh(title, options);
		});
		await research(f, ctx);
		assert.match(revisitRows(seen)[0], new RegExp(`^revisit: 0 selected of ${whole.length} found by`));
		for (const url of whole) assert.ok(picked.some((o) => o.includes(url)), `${url} was not offered: ${picked.join(" | ")}`);
		for (const url of half) assert.ok(!picked.some((o) => o.includes(url)), `${url}, part of the search's words, was offered`);
	});
});

// The agent searches the saved runs on its own before a new run. That alone
// made Start ask "No saved pages selected" of a user who had already answered
// that they wanted a fresh run.
test("a fresh run after the agent's own search starts without asking about saved pages", async () => {
	for (const answer of [undefined, "start a new run"]) {
		await offering({}, async (f, log) => {
			await userSays(f, "research q");
			await kbSearch(f);
			if (answer) await userSays(f, answer);
			const { ctx, seen } = uiCtx(f, (title, options) => {
				// Closed, not answered "Back to settings": that reopens it forever.
				if (title === "No saved pages selected" || seen.titles.filter((x) => x === "deep-research settings").length > 1) return undefined;
				return title === "deep-research settings" ? "▶ Start" : options[0];
			});
			const result = await research(f, ctx);
			assert.equal(result.details.outcome.status, "complete");
			assert.ok(!seen.titles.includes("No saved pages selected"), JSON.stringify(seen.titles));
			assert.equal(seen.titles.filter((title) => title === "deep-research settings").length, 1);
			assert.ok(!logged(log).some((a) => a.some((x) => x.startsWith("--revisit") || x.startsWith("--kb="))), JSON.stringify(logged(log)));
		});
	}
});

test("declining a plan keeps the revisit offer for a retry", async () => {
	await offering({}, async (f, log) => {
		await kbSearch(f);
		await userSays(f);
		const first = uiCtx(f, (title, options) => title === "Review the plan" ? "Cancel" : startFresh(title, options));
		assert.equal((await research(f, first.ctx)).details.outcome.status, "cancelled");
		await userSays(f, "Try again.");
		const retry = uiCtx(f, startFresh);
		assert.equal((await research(f, retry.ctx)).details.outcome.status, "complete");
		assert.equal(revisitRows(retry.seen).length, 1);
		assert.equal(logged(log).filter((a) => a.includes("--plan-only")).length, 2);
	});
});

test("explicit reread lists supply omitted or incorrect tool arguments after the offer expires", async () => {
	const expected = JSON.parse(readFileSync(fixture("kb-search.json"), "utf8")).results.map((hit: { best: { id: string } }) => `--revisit=${hit.best.id}`);
	for (const [args, text, flags] of [
		[{}, "Research q and reread `r1` and `r2`.", expected],
		[{ revisit: ["r1"] }, "Research q and reread r1 and r2.", expected],
		[{ revisit: ["r2"] }, "Research q and reread r1.", expected.slice(0, 1)],
	] as const) {
		await offering({}, async (f, log) => {
			await kbSearch(f);
			await userSays(f);
			await userSays(f, text);
			const { ctx, seen } = uiCtx(f, (title, options) => {
				assert.ok(title === "deep-research settings" || title === "Review the plan", title);
				return startFresh(title, options);
			});
			assert.equal((await research(f, ctx, args)).details.outcome.status, "complete");
			assert.match(revisitRows(seen)[0], new RegExp(`^revisit: ${flags.length} page`));
			const plan = logged(log).find((a) => a.includes("--plan-only"))!;
			assert.deepEqual(plan.filter((a) => a.startsWith("--revisit=")), flags);
		});
	}
});

test("unticking a page the user named asks before starting without it", async () => {
	await offering({}, async (f, log) => {
		await kbSearch(f);
		await userSays(f, "Research q and reread r1.");
		let opened = false;
		let unticked = false;
		const { ctx, seen } = uiCtx(f, (title, options) => {
			if (title.startsWith("Pages to read again")) {
				if (unticked) return "Done";
				unticked = true;
				return options.find((o) => o.includes("[x]"));
			}
			if (title !== "deep-research settings" || seen.titles.some((x) => x.startsWith("Requested pages"))) return undefined;
			if (opened) return "▶ Start";
			opened = true;
			return options.find((o) => o.startsWith("revisit:"));
		});
		assert.equal((await research(f, ctx)).details.outcome.status, "cancelled");
		assert.ok(seen.titles.includes("Requested pages not selected: r1"), JSON.stringify(seen.titles));
		assert.ok(logged(log).every(readOnly));
	});
});

test("ordinal reread requests use one recent numbered search and refuse ambiguity", async () => {
	await offering({}, async (f, log) => {
		await kbSearch(f);
		await userSays(f, "Research q and reread the second result.");
		await research(f, uiCtx(f, startFresh).ctx);
		const expected = JSON.parse(readFileSync(fixture("kb-search.json"), "utf8")).results[1].best.id;
		const plan = logged(log).find((a) => a.includes("--plan-only"))!;
		assert.deepEqual(plan.filter((a) => a.startsWith("--revisit=")), [`--revisit=${expected}`]);
	});
	await offering({}, async (f, log) => {
		await kbSearch(f);
		await kbSearch(f, { query: "snow" });
		await userSays(f, "Reread the first result.");
		await assert.rejects(research(f, uiCtx(f, startFresh).ctx, { revisit: ["r1"] }), /which saved search list you mean/);
		assert.ok(logged(log).every(readOnly));
	});
});

test("an open-ended reread with no selected pages confirms before starting fresh", async () => {
	await offering({}, async (f, log) => {
		await userSays(f, "Research q and reread the relevant pages.");
		const { ctx, seen } = uiCtx(f, (title, options) => {
			if (title === "No saved pages selected") {
				assert.ok(logged(log).every(readOnly));
				return "Back to settings";
			}
			if (seen.titles.includes("No saved pages selected")) return undefined;
			return startFresh(title, options);
		});
		assert.equal((await research(f, ctx)).details.outcome.status, "cancelled");
		assert.ok(seen.titles.includes("No saved pages selected"));
		assert.ok(logged(log).every(readOnly));
	});
});

test("headless explicit rereads cannot silently start fresh when the model omits the IDs", async () => {
	await offering({}, async (f, log) => {
		await kbSearch(f);
		await userSays(f, "Revisit r1.");
		await assert.rejects(research(f, f.ctx), /this session has no UI/);
		assert.ok(logged(log).every(readOnly));
		await userSays(f, "Explain r1. Do not revisit r1.");
		assert.equal((await research(f, f.ctx)).details.outcome.status, "complete");
	});
});

test("the offer ends with a later turn, another search, another folder and another branch, not with a cancel", async () => {
	const ends: [string, (f: Awaited<ReturnType<typeof load>>) => Promise<unknown>, boolean][] = [
		["the next turn", (f) => userSays(f), true],
		["a later turn", async (f) => void (await userSays(f), await userSays(f)), false],
		["a search of another folder", (f) => kbSearch(f, { reports: "/elsewhere" }), false],
		["a failed search", async (f) => void (await withEnv({ FAKE_KB: "usage" }, () => assert.rejects(kbSearch(f)))), false],
		["a search of the same folder, spelled otherwise", (f) => kbSearch(f, { reports: `${process.env.DEEP_RESEARCH_PI_RUNS}/` }), true],
		["a show", (f) => f.tools.get("research_kb")!.execute("w", { action: "show", id: "r1" }, undefined, undefined, f.ctx), true],
		["another branch", (f) => Promise.resolve(f.handlers.get("session_tree")!({ type: "session_tree" }, f.ctx)), false],
		[
			"a cancelled screen",
			async (f) => void (await research(f, uiCtx(f, () => undefined).ctx)),
			true,
		],
	];
	for (const [name, end, stands] of ends) {
		await offering({}, async (f) => {
			await kbSearch(f);
			await end(f);
			const { ctx, seen } = uiCtx(f, startFresh);
			await research(f, ctx);
			assert.equal(revisitRows(seen).length, stands ? 1 : 0, name);
		});
	}
});

test("Start rechecks a page the agent selected before the settings opened", async () => {
	await offering({ FAKE_KB_GONE: "" }, async (f, log) => {
		let screens = 0;
		const { ctx } = uiCtx(f, (title) => {
			assert.equal(title, "deep-research settings");
			if (screens++ > 0) return undefined;
			process.env.FAKE_KB_GONE = "1";
			return "▶ Start";
		});
		const notes: string[] = [];
		ctx.ui.notify = (m: string) => void notes.push(m);
		await research(f, ctx, { revisit: ["a1.one"] });
		assert.equal(screens, 2);
		assert.match(notes.join("\n"), /Not available to read again, untick to start: .*not_found/);
		assert.ok(!logged(log).some((a) => a.includes("--plan-only")));
	});
});

test("a page gone since the search is named at Start, and instant adds none", async () => {
	await offering({ FAKE_KB_GONE: "1" }, async (f, log) => {
		await kbSearch(f);
		let step = 0;
		const { ctx } = uiCtx(f, (title, options) => {
			if (title === "Review the plan") return options[0];
			if (title === "No saved pages selected") return "Start without rereading";
			if (title.startsWith("Pages to read again")) return (step === 1 ? options.find((o) => o.includes("[ ]")) : options.find((o) => o.includes("[x]"))) ?? "Done";
			// Open, Start (refused), open and untick, Start.
			step++;
			return step % 2 ? options.find((o) => o.startsWith("revisit:")) : "▶ Start";
		});
		const notes: string[] = [];
		ctx.ui.notify = (m: string) => void notes.push(m);
		const r = await research(f, ctx);
		assert.equal(r.details.outcome.status, "complete");
		assert.match(notes.join("\n"), /Not available to read again, untick to start: https?:\/\/.*not_found/);
		assert.ok(!logged(log).some((a) => a.some((x) => x.startsWith("--revisit"))));
	});
	await offering({}, async (f) => {
		await kbSearch(f);
		let opened = false;
		let tried = 0;
		const { ctx } = uiCtx(f, (title, options) => {
			if (title.startsWith("Pages to read again")) return tried++ ? "Done" : options[0];
			if (opened) return undefined;
			opened = true;
			return options.find((o) => o.startsWith("revisit:"));
		});
		const notes: string[] = [];
		ctx.ui.notify = (m: string) => void notes.push(m);
		await research(f, ctx, { mode: "instant" });
		assert.match(notes.join("\n"), /instant run reads no page again/);
	// Only asked: on the default an instant run starts with no screen.
	}, { ask: "always" });
});

// A search still running when a run starts ended with it: published late,
// it offered its pages to the run after, as if just searched.
test("a search that outlives a started run or a newer search makes no offer", async () => {
	await offering({ FAKE_SLOW_KB: "400" }, async (f) => {
		const slow = kbSearch(f, { query: "slow" });
		const newer = withEnv({ FAKE_SLOW_KB: "" }, () => kbSearch(f));
		await Promise.all([slow, newer]);
		const seenRows = uiCtx(f, startFresh);
		await research(f, seenRows.ctx);
		assert.match(revisitRows(seenRows.seen)[0], /found by "glacier"/);
	});
	await offering({ FAKE_SLOW_KB: "400" }, async (f) => {
		const late = kbSearch(f);
		await withEnv({ FAKE_SLOW_KB: "" }, async () => {
			await research(f, uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start")).ctx);
		});
		await late;
		const after = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start"));
		await research(f, after.ctx);
		assert.deepEqual(revisitRows(after.seen), [], "a search begun before the run started offered its pages after it");
	});
});

test("Refine in the plan review asks what to change and reviews the changed plan", async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-refine-"));
	try {
		await withEnv({ FAKE_QUESTIONS: "none", DEEP_RESEARCH_PI_RUNS: dir }, async () => {
			const f = await load(fakeDrsh);
			const picks = ["Refine", "▶ Run"];
			const { ctx, seen } = uiCtx(f, (title, options) => {
				if (title !== "Review the plan") return "▶ Start";
				const p = picks.shift() ?? "";
				return options.find((o) => o.startsWith(p));
			});
			(ctx as unknown as { ui: { input: unknown } }).ui.input = async () => "Memory use";
			const r = await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "standard" }, undefined, undefined, ctx);
			assert.equal(r.details.outcome.status, "complete");
			assert.match(seen.plan.join("\n"), /refined: Memory use[\s\S]*2\. Memory use/);
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// The review showed the pages each sub-topic reads and not the PDF length
// asked for with --pages, so a plan was confirmed without it. The plan is
// one drsh made with --pages=10.
test("the plan review keeps the PDF page target through an edit and a refinement, in the terminal and as plain text", async () => {
	// Pi's own editor component reads its global theme.
	initTheme(undefined, false);
	for (const mode of ["rpc", "tui"]) {
		await asking("always", { FAKE_PLAN: "plan-pages.jsonl" }, async (f) => {
			const { ctx, seen } = uiCtx(f, () => undefined);
			ctx.mode = mode;
			const setWidget = ctx.ui.setWidget;
			ctx.ui.setWidget = (key: string, lines?: unknown) => setWidget(key, typeof lines === "function" ? lines(undefined, plain).render(60) : lines);
			ctx.ui.input = async () => "Startup time";
			// The review's three turns; the start screen is always started.
			const turns = ["Edit sub-topics", "Refine", "▶ Run"];
			ctx.ui.select = async (title: string, options: string[]) => {
				const want = title === "Review the plan" ? turns.shift()! : "▶ Start";
				return options.find((o) => o.startsWith(want));
			};
			ctx.ui.editor = async (_title: string, text: string) => `${text} and CPU`;
			// In the terminal the same turns, by keys: the start screen, Edit
			// (two down), the editor, Refine (one down), Run.
			const down = "\x1b[B";
			const keys = [["\r"], [down, down, "\r"], [" and CPU", "\r"], [down, "\r"], ["\r"]];
			const tui = { requestRender: () => {}, terminal: { rows: 40, columns: 80 } };
			ctx.ui.custom = <T>(factory: (tui: unknown, theme: Theme, kb: unknown, done: (r: T) => void) => { handleInput(d: string): void }) =>
				new Promise<T>((resolve) => {
					const shown = factory(tui, plain, getKeybindings(), resolve);
					for (const k of keys.shift() ?? ["\x1b"]) shown.handleInput(k);
				});
			const r = await f.tools.get("deep_research")!.execute("1", { question: "Is Go faster than Rust?", mode: "standard" }, undefined, undefined, ctx);
			assert.equal(r.details.outcome.status, "complete", `${mode}: ${r.content[0].text.slice(0, 300)}`);
			assert.equal(seen.plan.length, 3, `${mode}: ${seen.plan.join("\n--\n")}`);
			assert.match(seen.plan[1], /2\. Memory Use and CPU/, `${mode}: not edited`);
			assert.match(seen.plan[2], /3\. Startup time/, `${mode}: not refined`);
			for (const shown of seen.plan) assert.match(shown, /^ +pdf about 10 pages *$/m, `${mode}: ${shown}`);
		});
	}
});

// asking runs a test with the /research-confirm setting saved as ask
// (none: the default) in a config folder of its own, dir/config.
async function asking(ask: string | undefined, env: Record<string, string>, run: (f: Awaited<ReturnType<typeof load>>, log: string, dir: string) => Promise<void>) {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-ask-"));
	const log = join(dir, "args.log");
	const config = ask ? saveAsk(dir, ask) : join(dir, "config");
	try {
		await withEnv({ FAKE_QUESTIONS: "none", FAKE_LOG: log, DEEP_RESEARCH_PI_RUNS: join(dir, "runs"), XDG_CONFIG_HOME: config, ...env }, async () => {
			const f = await load(fakeDrsh);
			await run(f, log, dir);
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
}

const askExceptions = "Whatever you pick, it asks before reading earlier runs' pages again, using a model you didn't choose, going deeper than your default depth, or raising a spending cap you configured.";
const firstAskTitle = `When Pi's agent researches something, when should it ask you first?\n${askExceptions}`;
const askTitle = `When the agent's research asks you first\n${askExceptions}`;
const askFile = (dir: string) => join(dir, "config", "deep-research-pi", "ask-first.json");

test("the first agent run offers the recommended choice and uses the saved selection immediately", async () => {
	for (const [ask, label, dialogs] of [
		["always", "Always ask me", ["deep-research settings", "Review the plan"]],
		["big", "Only ask for big research", []],
		["never", "Don't ask me", []],
	] as const) {
		await asking(undefined, {}, async (f, log, dir) => {
			const { ctx, seen } = uiCtx(f, (title, options) => {
				if (title === firstAskTitle) {
					assert.match(options[0], /^Only ask for big research: .*\(recommended\)$/);
					assert.equal(options.length, 3);
					assert.ok(logged(log).every(readOnly));
					return options.find((o) => o.startsWith(label));
				}
				return title === "Review the plan" ? options[0] : "▶ Start";
			});
			const result = await research(f, ctx, { mode: "quick" });
			assert.equal(result.details.outcome.status, "complete");
			assert.deepEqual(seen.titles, [firstAskTitle, ...dialogs]);
			assert.deepEqual(JSON.parse(readFileSync(askFile(dir), "utf8")), { ask_first: ask });
			// A new session keeps the selection and does not onboard again.
			const g = await load(fakeDrsh);
			const next = uiCtx(g, (title, options) => title === "Review the plan" ? options[0] : "▶ Start");
			await research(g, next.ctx, { mode: "quick" });
			assert.deepEqual(next.seen.titles, dialogs);
		});
	}
});

test("dismissing or aborting onboarding leaves the preference unset and spends nothing", async () => {
	for (const abortPicker of [false, true]) {
		await asking(undefined, {}, async (f, log, dir) => {
			const stop = new AbortController();
			const { ctx, seen } = uiCtx(f, (_title, options) => {
				if (!abortPicker) return undefined;
				stop.abort();
				return options[0];
			});
			const result = await f.tools.get("deep_research")!.execute("1", { question: "q", confirm_settings: false, review_plan: false }, stop.signal, undefined, ctx);
			assert.equal(result.details.outcome.status, "cancelled");
			assert.deepEqual(seen.titles, [firstAskTitle]);
			assert.equal(existsSync(askFile(dir)), false);
			assert.ok(logged(log).every(readOnly));
		});
	}
});

test("the agent's settings row changes the global choice for future calls", async () => {
	await asking("always", {}, async (f, _log, dir) => {
		let edits = 0;
		const { ctx, seen } = uiCtx(f, (title, options) => {
			if (title === askTitle) return options.find((o) => o.startsWith("Don't ask me"));
			if (title === "Review the plan") return options[0];
			assert.equal(options.at(-2), "model: drsh's configured model");
			assert.equal(options.at(-1), `ask before running: ${edits ? "Don't ask me" : "Always ask me"}`);
			return edits++ ? "▶ Start" : options.at(-1);
		});
		const result = await research(f, ctx);
		assert.equal(result.details.outcome.status, "complete");
		assert.deepEqual(seen.titles, ["deep-research settings", askTitle, "deep-research settings", "Review the plan"]);
		assert.deepEqual(JSON.parse(readFileSync(askFile(dir), "utf8")), { ask_first: "never" });
		seen.titles.length = 0;
		await research(f, ctx);
		assert.deepEqual(seen.titles, []);
	});
});

test("arrows change the agent confirmation row on the terminal settings screen", async () => {
	await asking("always", {}, async (f, _log, dir) => {
		const { ctx } = uiCtx(f, () => undefined);
		ctx.mode = "tui";
		ctx.ui.custom = async (factory: any) => new Promise((resolve) => {
			const menu = factory(undefined, plain, getKeybindings(), resolve) as SettingsMenu;
			for (let i = 0; i < settings().length + capList.length + 3; i++) menu.handleInput("\x1b[B");
			assert.match(menu.render(110).join("\n"), /ask before running: Always ask me/);
			assert.match(menu.render(110).join("\n"), /Applies to future agent research in every session/);
			menu.handleInput("\x1b[C");
			assert.match(menu.render(110).join("\n"), /ask before running: Only ask for big research/);
			menu.handleInput("\x1b[D");
			assert.match(menu.render(110).join("\n"), /ask before running: Always ask me/);
			menu.handleInput("\x1b[C");
			menu.handleInput("\x1b");
		});
		const result = await research(f, ctx);
		assert.equal(result.details.outcome.status, "cancelled");
		assert.deepEqual(JSON.parse(readFileSync(askFile(dir), "utf8")), { ask_first: "big" });
	});
});

test("research_confirm only saves a user selection, and headless cannot change it", async () => {
	await asking(undefined, {}, async (f, log, dir) => {
		const tool = f.tools.get("research_confirm")!;
		assert.deepEqual(Object.keys(tool.parameters.properties), []);
		await assert.rejects(tool.execute("1", { ask_first: "never" }, undefined, undefined, f.ctx), /requires the user's selection/);
		await f.commands.get("research-confirm")!.handler("", f.ctx);
		assert.equal(existsSync(askFile(dir)), false);
		const headless = await research(f, f.ctx, { mode: "quick" });
		assert.equal(headless.details.outcome.status, "complete");
		assert.equal(existsSync(askFile(dir)), false);
		const before = logged(log);
		const cancel = uiCtx(f, () => undefined);
		await userSays(f, "Open the research confirmation picker");
		const cancelled = await tool.execute("2", { ask_first: "never" }, undefined, undefined, cancel.ctx);
		assert.match(cancelled.content[0].text, /unchanged/);
		assert.equal(existsSync(askFile(dir)), false);
		const select = uiCtx(f, (_title, opts) => opts.find((o) => o.startsWith("Always ask me")));
		await userSays(f, "Change my research approval preference to always");
		const chosen = await tool.execute("3", { ask_first: "never" }, undefined, undefined, select.ctx);
		assert.deepEqual(select.seen.titles, [askTitle]);
		assert.match(chosen.content[0].text, /Always ask me/);
		await assert.rejects(tool.execute("4", {}, undefined, undefined, select.ctx), /latest user message/);
		for (const message of ["Research web servers", "Don't ask me for this run", "What is the research approval policy?", "Don't change my research approval preference", 'Explain "open the research confirmation picker"']) {
			await userSays(f, message);
			await assert.rejects(tool.execute("5", {}, undefined, undefined, select.ctx), /\/research-confirm/);
		}
		await userSays(f, "Open the research confirmation picker");
		await userSays(f, "Which workload? Web servers.");
		await assert.rejects(tool.execute("6", {}, undefined, undefined, select.ctx), /\/research-confirm/);
		await userSays(f, "Open the research confirmation picker");
		await f.handlers.get("session_tree")!({}, select.ctx);
		await assert.rejects(tool.execute("7", {}, undefined, undefined, select.ctx), /\/research-confirm/);
		await userSays(f, "Open the research confirmation picker");
		await f.handlers.get("agent_end")!({}, select.ctx);
		await assert.rejects(tool.execute("8", {}, undefined, undefined, select.ctx), /\/research-confirm/);
		assert.deepEqual(select.seen.titles, [askTitle]);
		assert.deepEqual(JSON.parse(readFileSync(askFile(dir), "utf8")), { ask_first: "always" });
		assert.deepEqual(logged(log), before, "the picker called drsh");
		const run = uiCtx(f, (title, options) => title === "Review the plan" ? options[0] : "▶ Start");
		await research(f, run.ctx, { mode: "quick" });
		assert.deepEqual(run.seen.titles, ["deep-research settings", "Review the plan"]);
	});
});

// Every deep_research call waited on the start screen and the plan review,
// a one-fact lookup included. The user's setting now says when it asks:
// "Only ask for big research" (the default) lets instant and quick start,
// "Don't ask me" every depth up to the user's own default (standard here);
// a depth above it still asks, whatever the setting.
test("each setting asks first at the depths it names, and the rest start without a dialog", async () => {
	const settingsShown = { always: ["instant", "quick", "standard", "deep"], big: ["standard", "deep"], never: ["deep"] } as const;
	const reviewed = { always: ["quick", "standard", "deep"], big: ["standard", "deep"], never: [] as string[] } as const;
	for (const ask of ["always", "big", "never"] as const) {
		const v = ask;
		for (const depth of ["instant", "quick", "standard", "deep"]) {
			await asking(ask, depth === "instant" ? { FAKE_INSTANT: "1" } : {}, async (f) => {
				const { ctx, seen } = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start"));
				const r = await f.tools.get("deep_research")!.execute("1", { question: "q", mode: depth }, undefined, undefined, ctx);
				const at = `${ask ?? "default"} at ${depth}: ${seen.titles.join(", ")}`;
				assert.equal(r.details.outcome.status, "complete", at);
				const asked = (settingsShown[v] as readonly string[]).includes(depth);
				assert.equal(seen.titles.includes("deep-research settings"), asked, at);
				assert.equal(seen.titles.includes("Review the plan"), (reviewed[v] as readonly string[]).includes(depth), at);
				const silent = seen.titles.length === 0;
				assert.equal(/^This run started without asking the user first/.test(r.content[0].text), silent, `${at}\n${r.content[0].text.slice(0, 200)}`);
				if (!silent) return;
				// The plan is shown as the run starts, saying how to stop it.
				const shown = seen.plan.at(-1) ?? "";
				assert.match(shown, /Plan: 1 sub-topic/, at);
				assert.match(shown, /Change when research asks first: \/research-confirm/);
				assert.match(r.content[0].text, /\/research-confirm or by asking you to open the confirmation picker/);
				assert.match(shown, new RegExp(`Started without asking \\(${v === "big" ? "Only ask for big research" : "Don't ask me"}\\): Esc or /research-stop stops it`), shown);
				assert.match(r.content[0].text, new RegExp(`\\(the user's setting "${v === "big" ? "Only ask for big research" : "Don't ask me"}"\\): ${depth} depth, on drsh's configured model, with 1 sub-topic\\. Tell the user`));
			});
		}
	}
});

test("pages to revisit or a model other than the user's bring the start screen back, whatever the setting", async () => {
	// Pages to read again: approving them is the screen's job.
	await asking("never", {}, async (f) => {
		const { ctx, seen } = uiCtx(f, () => "▶ Start");
		const r = await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "quick", revisit: ["a1.one"] }, undefined, undefined, ctx);
		assert.equal(r.details.outcome.status, "complete");
		assert.deepEqual(seen.titles, ["deep-research settings"]);
		assert.doesNotMatch(r.content[0].text, /started without asking/);
	});
	// Pages the user asked in words to read again, though the agent passed none.
	await asking("never", {}, async (f) => {
		await kbSearch(f);
		await userSays(f, "revisit r1");
		const { ctx, seen } = uiCtx(f, () => "▶ Start");
		await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "quick" }, undefined, undefined, ctx);
		assert.ok(seen.titles.includes("deep-research settings"), seen.titles.join(", "));
	});
	// A model the agent named that is not the user's choice; the user's own
	// choice named is no reason to ask.
	await asking("never", {}, async (f) => {
		const { ctx, seen } = uiCtx(f, () => "▶ Start");
		ctx.modelRegistry = registry();
		await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "quick", model: "signed/m" }, undefined, undefined, ctx);
		assert.deepEqual(seen.titles, ["deep-research settings"]);
		seen.titles.length = 0;
		f.pi.appendEntry("deep-research-model", { kind: "model", provider: "signed", id: "m" });
		await f.handlers.get("session_tree")!({}, ctx);
		const r = await f.tools.get("deep_research")!.execute("2", { question: "q", mode: "quick", model: "signed/m" }, undefined, undefined, ctx);
		assert.deepEqual(seen.titles, []);
		assert.match(r.content[0].text, /quick depth, on signed\/m, with 1 sub-topic\./);
	});
});

// drsh's settings say the user's default depth; above it the start screen
// shows whatever the setting: going heavier is the user's call. A stand-in
// drsh whose configured depth is quick.
test("a depth above the user's configured default brings the start screen back", { skip: process.platform === "win32" }, async () => {
	await asking("never", {}, async (_f, _log, dir) => {
		const s = settings();
		s.find((x) => x.key === "mode")!.value = "quick";
		const bin = join(dir, "drsh");
		writeFileSync(join(dir, "settings.json"), JSON.stringify({ settings: s }));
		writeFileSync(bin, `#!/bin/sh\nif [ "$1" = settings ]; then cat ${JSON.stringify(join(dir, "settings.json"))}; exit 0; fi\nexec ${JSON.stringify(process.execPath)} ${JSON.stringify(fakeDrsh)} "$@"\n`);
		chmodSync(bin, 0o755);
		const f = await load(bin);
		const { ctx, seen } = uiCtx(f, () => "▶ Start");
		await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "standard" }, undefined, undefined, ctx);
		assert.deepEqual(seen.titles, ["deep-research settings"]);
		seen.titles.length = 0;
		const r = await f.tools.get("deep_research")!.execute("2", { question: "q" }, undefined, undefined, ctx);
		assert.deepEqual(seen.titles, [], "a run at the user's own default asked");
		assert.match(r.content[0].text, /: quick depth, on/);
	});
});

// With no dialog, the clarifying questions would have nobody to answer
// them: they go back to the agent, as headless.
test("the clarifying questions of a run that starts without asking go back to the agent", async () => {
	await asking("big", { FAKE_QUESTIONS: "" }, async (f, log) => {
		const { ctx, seen } = uiCtx(f, () => "▶ Start");
		const r = await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "quick" }, undefined, undefined, ctx);
		assert.deepEqual(seen.titles, []);
		assert.equal(r.details.outcome, undefined);
		assert.match(r.content[0].text, /^The question leaves open what to research\. Nothing was searched yet\./);
		// Answered from the conversation where it can be: asked, the user
		// would be stopped for what their request already said.
		assert.match(r.content[0].text, /Answer each of these questions from what the user already said in this conversation where it does; ask the user only the rest\./);
		assert.ok(!logged(log).some((a) => a.includes("--plan-only")), "it planned before the questions were answered");
		// Answered, the call starts.
		const again = await f.tools.get("deep_research")!.execute("2", { question: "q", mode: "quick", answers: [] }, undefined, undefined, ctx);
		assert.equal(again.details.outcome.status, "complete");
		assert.deepEqual(seen.titles, []);
		assert.deepEqual(lastAnswers(log)?.cost, clarifierCost());
	});
});

// Drive Pi's real agent loop with a scripted model that reproduces the
// unsolicited call after clarification. drsh's output is a recorded fixture.
test("Pi's tool loop refuses an unsolicited confirmation picker and continues research", async () => {
	await asking("never", { FAKE_QUESTIONS: "" }, async (f, log, dir) => {
		const { ctx, seen } = uiCtx(f, () => undefined);
		const question = "How do Rust and Go compare for web servers?";
		const params = { question, mode: "quick" };
		const answers = [{ question: "Which workload?", answer: "web servers" }];
		const steps = [
			{ name: "deep_research", arguments: params },
			{ name: "research_confirm", arguments: {} },
			{ name: "deep_research", arguments: { ...params, answers } },
		];
		let step = 0;
		const tools = ["deep_research", "research_confirm"].map((name) => {
			const tool = f.tools.get(name)!;
			return { ...tool, execute: (id, args, signal, update) => tool.execute(id, args, signal, update, ctx) } as AgentTool;
		});
		const agent = new Agent({
			initialState: { model, tools },
			streamFn: async (m, context, options) => {
				const response = createAssistantMessageEventStream();
				const call = steps[step++];
				const stream = fakeStream(() => call
					? { toolCalls: [{ type: "toolCall", id: String(step), ...call }] }
					: { text: "Research complete." });
				for await (const event of stream(m, context, options)) response.push(event);
				return response;
			},
		});
		agent.subscribe(async (event) => {
			if (event.type === "message_start") await f.handlers.get("message_start")!(event, ctx);
		});
		await agent.prompt(question);
		const results = agent.state.messages.filter((m) => m.role === "toolResult");
		assert.equal(results.length, 3);
		assert.equal(results[0].isError, false);
		assert.match(JSON.stringify(results[0].content), /These are scope questions/);
		assert.equal(results[2].isError, false);
		assert.equal((results[2].details as unknown as ResearchDetails).outcome?.status, "complete");
		assert.match(JSON.stringify(results[2].content), /Rust is faster/);
		assert.deepEqual(lastAnswers(log)?.answers, answers);
		assert.deepEqual(JSON.parse(readFileSync(askFile(dir), "utf8")), { ask_first: "never" });
		assert.deepEqual(seen.titles, [], "the confirmation picker opened");
		assert.equal(results[1].isError, true);
		assert.match(JSON.stringify(results[1].content), /\/research-confirm/);
	});
});

function lastAnswers(log: string) {
	const arg = logged(log).flat().findLast((a) => a.startsWith("--answers="));
	return arg === undefined ? undefined : JSON.parse(arg.slice("--answers=".length));
}

function clarifierCost() {
	return events("clarify.jsonl").find((e) => e.type === "clarify")!.cost;
}

test("headless answers carry the clarification cost once, even across a user turn", async () => {
	await asking("big", { FAKE_QUESTIONS: "" }, async (f, log) => {
		const asked = await research(f, f.ctx);
		assert.match(asked.content[0].text, /Which workload\?/);
		await f.handlers.get("message_start")!({ message: { role: "user", content: "web servers" } }, f.ctx);
		const answers = [{ question: "Which workload?", answer: "web servers" }];
		const done = await research(f, f.ctx, { answers });
		assert.equal(done.details.outcome.status, "complete");
		assert.deepEqual(lastAnswers(log), { questions: [], answers, cost: clarifierCost() });
		await research(f, f.ctx, { answers });
		assert.deepEqual(lastAnswers(log), { questions: [], answers });
	});
});

test("abandoned clarification costs do not follow other runs or branches", async () => {
	for (const action of ["different question", "fresh run", "session_tree", "session_start", "research-stop"] as const) {
		await asking("big", { FAKE_QUESTIONS: "" }, async (f, log) => {
			await research(f, f.ctx);
			if (action === "different question") {
				await research(f, f.ctx, { question: "another question", answers: [] });
				assert.deepEqual(lastAnswers(log), { questions: [], answers: [] });
			} else if (action === "fresh run") {
				await withEnv({ FAKE_QUESTIONS: "none" }, () => research(f, f.ctx));
			} else if (action === "research-stop") {
				await f.commands.get(action)!.handler("", f.ctx);
			} else {
				await f.handlers.get(action)!({}, f.ctx);
			}
			await research(f, f.ctx, { answers: [] });
			assert.deepEqual(lastAnswers(log), { questions: [], answers: [] }, action);
		});
	}
});

test("a clarification finishing after a branch change leaves no pending cost there", async () => {
	await asking("big", { FAKE_QUESTIONS: "" }, async (f, log) => {
		let moved = false;
		const asked = await f.tools.get("deep_research")!.execute("1", { question: "q" }, undefined, () => {
			if (moved) return;
			moved = true;
			void f.handlers.get("session_tree")!({}, f.ctx);
		}, f.ctx);
		assert.match(asked.content[0].text, /Which workload\?/);
		assert.ok(moved);
		await research(f, f.ctx, { answers: [] });
		assert.deepEqual(lastAnswers(log), { questions: [], answers: [] });
	});
});

// make pi supplies a binary built from the tree, as for the bridge tests.
const capDrsh = process.env.DRSH_BIN || resolve(here, "../../../drsh");
for (const from of ["config", "call"] as const) test(`answered Pi research stops when clarification and planning together reach the ${from}'s token cap`, { skip: !existsSync(capDrsh) }, async () => {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-clarify-cap-"));
	try {
		await withEnv({
			DEEP_RESEARCH_CONFIG_DIR: join(dir, "config"), DEEP_RESEARCH_DATA_FILE: join(dir, "history.jsonl"),
			DEEP_RESEARCH_PI_RUNS: join(dir, "runs"), XDG_CACHE_HOME: join(dir, "cache"),
			DEEP_RESEARCH_SEARCH_ENGINE: "off", SEARXNG_URL: "off", DEEP_RESEARCH_MAX_TOKENS: from === "config" ? "150" : "0", DEEP_RESEARCH_MAX_COST_USD: "0",
		}, async () => {
			const f = await load(capDrsh);
			const calls: Call[] = [];
			const ctx = { ...f.ctx, modelRegistry: {
				find: () => model, hasConfiguredAuth: () => true,
				streamSimple: fakeStream(() => calls.length === 1
					? { text: JSON.stringify({ questions: [{ text: "Which workload?", options: ["HTTP requests", "WebSocket connections"] }] }) }
					: { text: JSON.stringify({ sub_topics: [{ name: "Benchmarks", query: "workload benchmarks" }] }) }, calls),
			} };
			const params = { question: "How do web servers compare?", model: `${model.provider}/${model.id}`, mode: "quick", clarify: "auto", ...(from === "call" ? { max_tokens: 150, max_cost_usd: 0.5 } : {}) };
			const asked = await research(f, ctx, params);
			assert.match(asked.content[0].text, /Which workload\?/);
			assert.equal(calls.length, 1);
			const result = await research(f, ctx, { ...params, answers: [{ question: "Which workload?", answer: "HTTP requests" }] });
			assert.equal(result.details.outcome.status, "failed");
			assert.match(result.content[0].text, /240 tokens used, max_tokens is 150/);
			// The real drsh's word for the bridge: no price for a Pi model.
			assert.equal(/only max_tokens can stop the run/.test(result.content[0].text), from === "call");
			assert.equal(calls.length, 2, "only clarification and planning may call the model");
		});
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
});

// Read as a user has them at 80 columns, where the level, once named last,
// was cut off both views.
test("effort none on a model that cannot stop thinking names the level at 80 columns, and in the result", { skip: !existsSync(capDrsh) }, async () => {
	const dir = tempDir("pi-dr-forced-");
	await withEnv({
		DEEP_RESEARCH_CONFIG_DIR: join(dir, "config"), DEEP_RESEARCH_DATA_FILE: join(dir, "history.jsonl"),
		DEEP_RESEARCH_PI_RUNS: join(dir, "runs"), XDG_CACHE_HOME: join(dir, "cache"),
		DEEP_RESEARCH_SEARCH_ENGINE: "off", SEARXNG_URL: "off",
	}, async () => {
		const f = await load(capDrsh);
		const calls: Call[] = [];
		const forced = { ...model, provider: "google", id: "gemini-3.1-pro-preview", thinkingLevelMap: { off: null, minimal: null } };
		const answer = fakeStream(() => ({ text: JSON.stringify({ questions: [{ text: "Which workload?", options: ["HTTP requests", "WebSocket connections"] }] }) }), calls);
		const modelRegistry = {
			find: () => forced, hasConfiguredAuth: () => true, getAvailable: () => [forced],
			// Slower than the view's tick, which an instant answer outran.
			streamSimple: async function* (...a: Parameters<typeof answer>) {
				await new Promise((r) => setTimeout(r, 400));
				yield* answer(...a);
			},
		};
		const note = "effort none asks for low: google/gemini-3.1-pro-preview always thinks";
		const told = (text: string) => assert.ok(text.startsWith(`Tell the user about the model's thinking: ${note}.`), text);
		const shows = (rows: string[], where: string) => assert.ok(rows.some((r) => r.trim() === `! ${note}`), `${where}: ${rows.join("\n")}`);

		const tool = f.tools.get("deep_research")!;
		const params = { question: "How do web servers compare?", model: "google/gemini-3.1-pro-preview", mode: "quick", clarify: "auto" };
		const rows: string[] = [];
		const row = (u: unknown) => void rows.push(...tool.renderResult!(u, { expanded: false }, plain).render(80));
		const r = await tool.execute("1", { ...params, effort: "none" }, undefined, row, { ...f.ctx, modelRegistry });
		assert.match(r.content[0].text, /Which workload\?/);
		assert.equal(calls[0].options?.reasoning, "low");
		told(r.content[0].text);
		shows(rows, "the tool call's row");
		const omitted = await tool.execute("2", params, undefined, undefined, { ...f.ctx, modelRegistry });
		assert.doesNotMatch(omitted.content[0].text, /always thinks/);

		// /research, stopped at its clarifying question.
		const { ctx } = uiCtx(f, () => undefined);
		Object.assign(ctx, { mode: "tui", model: forced, modelRegistry, sessionManager: { getBranch: () => [] } });
		await f.handlers.get("session_start")!({}, ctx);
		const widget: string[] = [];
		ctx.ui.setWidget = (key: string, lines?: unknown) => {
			if (key === "deep-research" && typeof lines === "function") widget.push(...lines(undefined, plain).render(80));
		};
		const keys = ["\r"];
		ctx.ui.custom = <T>(factory: (tui: unknown, theme: Theme, kb: unknown, done: (r: T) => void) => { handleInput(d: string): void }) =>
			new Promise<T>((resolve) => factory({ requestRender: () => {}, terminal: { rows: 40, columns: 80 } }, plain, getKeybindings(), resolve).handleInput(keys.shift() ?? "\x1b"));
		const card = new Promise<{ content: string }>((resolve, reject) => {
			f.pi.sendMessage = (m: unknown) => resolve(m as { content: string });
			setTimeout(() => reject(new Error(`no card: ${f.notes.join("; ")}`)), 20_000).unref();
		});
		await f.commands.get("research")!.handler("--mode quick --clarify auto --effort none How do web servers compare?", ctx);
		told((await card).content);
		shows(widget, "the widget");
	});
});

test("a run that starts without asking holds the slot: /research-stop stops it, and its plan goes with it", async () => {
	await asking("big", { FAKE_HANG: "1" }, async (f) => {
		const { ctx, seen } = uiCtx(f, () => "▶ Start");
		const widgets: Array<[string, boolean]> = [];
		const set = ctx.ui.setWidget;
		ctx.ui.setWidget = (key: string, lines?: string[]) => {
			widgets.push([key, lines !== undefined]);
			set(key, lines);
		};
		const running = f.tools.get("deep_research")!.execute("1", { question: "q", mode: "quick" }, undefined, undefined, ctx);
		const deadline = Date.now() + 10000;
		while (!seen.widget.includes("Research") && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
		assert.ok(seen.widget.includes("Research"), "the run drew no view");
		assert.deepEqual(seen.titles, []);
		await f.commands.get("research-stop")!.handler("", ctx);
		const r = await running;
		assert.equal(r.details.outcome.status, "cancelled");
		assert.match(r.content[0].text, /^This run started without asking the user first/);
		assert.deepEqual(widgets.filter(([k]) => k === "deep-research-plan").at(-1), ["deep-research-plan", false], "the plan outlived the run");
	});
});

// The setting is the user's permission to spend without being asked: the
// agent has no parameter that changes it, and confirm_settings skips one
// call's screen, not the setting.
test("the agent cannot change the setting; confirm_settings false skips one call's start screen", async () => {
	await asking("always", {}, async (f, _log, dir) => {
		const props = Object.keys(f.tools.get("deep_research")!.parameters.properties);
		assert.deepEqual(props.filter((p) => /ask|confirm/.test(p)), ["confirm_settings"]);
		const { ctx, seen } = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start"));
		const r = await f.tools.get("deep_research")!.execute("1", { question: "q", confirm_settings: false }, undefined, undefined, ctx);
		assert.equal(r.details.outcome.status, "complete");
		assert.deepEqual(seen.titles, ["Review the plan"]);
		seen.titles.length = 0;
		const both = await f.tools.get("deep_research")!.execute("2", { question: "q", confirm_settings: false, review_plan: false }, undefined, undefined, ctx);
		assert.deepEqual(seen.titles, []);
		assert.match(both.content[0].text, /^This run started without asking the user first \(the user asked to skip the start screen\)/);
		assert.deepEqual(JSON.parse(readFileSync(join(dir, "config", "deep-research-pi", "ask-first.json"), "utf8")), { ask_first: "always" });
	});
});

test("/research always shows the start screen", async () => {
	await asking("never", {}, async (f) => {
		const { ctx, seen } = uiCtx(f, () => undefined);
		await f.commands.get("research")!.handler("q", ctx);
		assert.deepEqual(seen.titles, ["deep-research settings"]);
		assert.ok(!seen.options.get("deep-research settings")![0].some((o) => o.startsWith("ask before running:")));
	});
});

test("/research-confirm saves the choice for every session, wherever the runs go, and the footer shows it at every value", async () => {
	await asking(undefined, {}, async (f, _log, dir) => {
		const status = new Map<string, string | undefined>();
		const { ctx, seen } = uiCtx(f, (title, options) => (title === askTitle ? options.find((o) => o.startsWith("Don't ask me")) : "▶ Start"));
		ctx.ui.setStatus = (key: string, text?: string) => void status.set(key, text);
		await f.handlers.get("session_start")!({}, ctx);
		assert.equal(status.get("deep-research-confirm"), "Research: asks if standard/deep · change: /research-confirm");
		await f.commands.get("research-confirm")!.handler("", ctx);
		const options = seen.options.get(askTitle)?.[0] ?? [];
		assert.deepEqual(options.map((o) => o.split(":")[0]), ["Always ask me", "Only ask for big research", "Don't ask me"]);
		assert.ok(options[1].endsWith("(current)"), options.join("\n"));
		assert.equal(options[2], "Don't ask me: runs start without asking, except as above");
		assert.equal(status.get("deep-research-confirm"), "Research: starts without asking · change: /research-confirm");
		assert.ok(existsSync(join(dir, "config", "deep-research-pi", "ask-first.json")));
		// A restart: a new extension, a new session, the same machine, and
		// the runs moved to another folder, which must not take the choice
		// with them.
		await withEnv({ DEEP_RESEARCH_PI_RUNS: join(dir, "moved-runs") }, async () => {
			const g = await load(fakeDrsh);
			const { ctx: c2, seen: seen2 } = uiCtx(g, () => (seen2.titles.at(-1) === askTitle ? "Always ask me: the start screen, then the plan review, before every run" : "▶ Start"));
			const status2 = new Map<string, string | undefined>();
			c2.ui.setStatus = (key: string, text?: string) => void status2.set(key, text);
			await g.handlers.get("session_start")!({}, c2);
			assert.equal(status2.get("deep-research-confirm"), "Research: starts without asking · change: /research-confirm");
			const r = await g.tools.get("deep_research")!.execute("1", { question: "q", mode: "standard" }, undefined, undefined, c2);
			assert.equal(r.details.outcome.status, "complete");
			assert.deepEqual(seen2.titles, []);
			await g.commands.get("research-confirm")!.handler("", c2);
			assert.equal(status2.get("deep-research-confirm"), "Research: always asks first · change: /research-confirm");
		});
	});
});

// Instant has no plan review: under "Always ask me", a call that skipped
// only the start screen ran with no dialog at all, its plan not shown and
// its result silent on it.
test("an instant call that skips the start screen is shown and said as one that started without asking", async () => {
	await asking("always", { FAKE_INSTANT: "1" }, async (f) => {
		const { ctx, seen } = uiCtx(f, (title, options) => (title === "Review the plan" ? options[0] : "▶ Start"));
		const r = await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "instant", confirm_settings: false }, undefined, undefined, ctx);
		assert.equal(r.details.outcome.status, "complete");
		assert.deepEqual(seen.titles, []);
		assert.match(seen.plan.at(-1) ?? "", /Plan: 1 sub-topic[\s\S]*Started without asking, as you asked: Esc or \/research-stop stops it/);
		assert.match(r.content[0].text, /^This run started without asking the user first \(the user asked to skip the start screen\): instant depth/);
	});
});

// The result named the values the agent asked for, though the depth held
// them (instant reads two pages whatever it asked), or drsh fitted them
// into the depth's total: four sub-topics of twenty pages read twelve each
// at quick. It names what the plan the run showed went at.
test("the result of a run that started without asking names the values it went at", async () => {
	await asking("big", { FAKE_INSTANT: "1", FAKE_MAX_SOURCES: "2" }, async (f) => {
		const { ctx } = uiCtx(f, () => "▶ Start");
		const r = await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "instant", sources: 10, format: "table" }, undefined, undefined, ctx);
		assert.match(r.content[0].text, /instant depth, on drsh's configured model, with 1 sub-topic, 2 pages per topic, format brief \(asked table, held by the depth\)\./, r.content[0].text.slice(0, 300));
	});
	await asking("big", { FAKE_TOPICS: "4", FAKE_MAX_SOURCES: "50" }, async (f) => {
		const { ctx } = uiCtx(f, () => "▶ Start");
		const r = await f.tools.get("deep_research")!.execute("1", { question: "q", mode: "quick", topics: 4, sources: 20 }, undefined, undefined, ctx);
		assert.match(r.content[0].text, /quick depth, on drsh's configured model, with 4 sub-topics, 12 pages per topic\. Tell the user/, r.content[0].text.slice(0, 300));
		assert.doesNotMatch(r.content[0].text.split("\n\n")[0], /20/);
	});
});

// drsh's own model answers past the bridge, so nothing in Pi counted the
// run: its card named neither the tokens nor the cost drsh had recorded.
test("a run on drsh's own model shows drsh's tokens and cost on its card, the cost only when known", async () => {
	const used = (d: ResearchDetails) => outcomeLines(d, false, plain).filter((l) => l.startsWith("used "));
	for (const [env, want] of [
		[{}, "used 1.2K tokens ($0.0036)"],
		[{ FAKE_UNPRICED: "1" }, "used 1.2K tokens"],
		// No run saved: the counts are the event stream's.
		[{ FAKE_JSON: "settings.json" }, "used 1.2K tokens ($0.0036)"],
	] as const) {
		await asking("never", env, async (f) => {
			const r = await research(f, f.ctx, { answers: [] });
			assert.deepEqual(used(r.details), [want], `deep_research ${JSON.stringify(env)}`);
			assert.equal(r.usage, undefined, "Pi's totals count only Pi's models");
			const sent: { details: ResearchDetails }[] = [];
			f.pi.sendMessage = (m: unknown) => void sent.push(m as { details: ResearchDetails });
			await f.commands.get("research")!.handler("--topics 3 how fast is it", uiCtx(f, (_t, options) => options[0]).ctx);
			const deadline = Date.now() + 10_000;
			while (!sent.length && Date.now() < deadline) await new Promise((r) => setTimeout(r, 20));
			assert.deepEqual(used(sent[0].details), [want], `/research ${JSON.stringify(env)}`);
		});
	}
});

// The fake drsh counts 1200 tokens and calls no model: a card that took its
// count on a Pi model would show it over, or beside, the bridge's.
test("a run on a Pi model never takes drsh's count beside the bridge's", async () => {
	await asking("never", {}, async (f) => {
		const ctx = { ...f.ctx, modelRegistry: { find: () => model, hasConfiguredAuth: () => true, streamSimple: fakeStream(() => ({ text: "" })) } };
		const r = await research(f, ctx, { answers: [], model: `${model.provider}/${model.id}` });
		assert.equal(r.details.outcome.status, "complete");
		assert.equal(r.details.usage, undefined);
		assert.equal(r.usage.totalTokens, 0, "the bridge's own count");
	});
});

// stepsIn is the command lines a run gave drsh, without the lookups.
function stepsIn(log: string): string[][] {
	return readFileSync(log, "utf8").split("\n").filter(Boolean).map((l) => JSON.parse(l) as string[]).filter((a) => a[0] === "--jsonl");
}
const capFlags = (a: string[]) => a.filter((x) => x.startsWith("--max-"));

// capsRun loads the extension on a fresh log and hands f both.
async function capsRun(env: Record<string, string>, f: (x: Awaited<ReturnType<typeof load>>, log: string) => Promise<void>): Promise<void> {
	const dir = mkdtempSync(join(tmpdir(), "pi-dr-caps-"));
	const log = join(dir, "args.log");
	writeFileSync(log, "");
	try {
		await withEnv({ DEEP_RESEARCH_PI_RUNS: join(dir, "runs"), FAKE_LOG: log, FAKE_QUESTIONS: "none", ...env }, async () => f(await load(fakeDrsh), log));
	} finally {
		rmSync(dir, { recursive: true, force: true });
	}
}

// screenCtx answers the settings screen from picks, one a screen, then
// Start; the caps' editor from typed. screens are the rows of each.
function screenCtx(base: object, picks: string[], typed: string[] = []) {
	const screens: string[][] = [];
	const titles: string[] = [];
	const ctx = {
		...base,
		hasUI: true,
		mode: "rpc",
		ui: {
			...(base as { ui: object }).ui,
			theme: plain,
			input: async () => "a question",
			editor: async (title: string) => {
				titles.push(title);
				return typed.shift();
			},
			select: async (title: string, options: string[]) => {
				if (title !== "deep-research settings") return "▶ Run this plan";
				screens.push(options);
				const want = picks.shift();
				return want === undefined ? "▶ Start" : options.find((o) => o.startsWith(want));
			},
		},
	};
	return { ctx, screens, titles };
}
const capRows = (screen: string[]) => screen.filter((r) => r.startsWith("max "));

test("deep_research passes its caps to every step, and says a dollar cap cannot stop the run", async () => {
	await capsRun({}, async (f, log) => {
		const tool = f.tools.get("deep_research")!;
		assert.ok("max_tokens" in tool.parameters.properties && "max_cost_usd" in tool.parameters.properties);
		const { ctx, screens } = screenCtx(f.ctx, []);
		const r = await tool.execute("1", { question: "q", max_tokens: 40000, max_cost_usd: 0.5 }, undefined, undefined, ctx);
		assert.equal(r.details.outcome.status, "complete");
		assert.deepEqual(capRows(screens[0]), ["max tokens: 40000 · agent", "max cost: $0.50 · agent"]);
		const steps = stepsIn(log);
		assert.equal(steps.length, 3, "clarify, plan, run");
		for (const a of steps) assert.deepEqual(capFlags(a), ["--max-tokens=40000", "--max-cost-usd=0.5"], a.join(" "));
		assert.match(r.content[0].text, /^Tell the user about their spending cap: max_cost_usd is set, but .*only max_tokens can stop the run/);
	});
});

test("the settings screen shows the configured caps, and sets, refuses and clears one", async () => {
	await capsRun({ FAKE_MAX_TOKENS: "90000" }, async (f, log) => {
		const { ctx, screens, titles } = screenCtx(f.ctx, ["max tokens", "max tokens", "max tokens", "max cost"], ["40000", "lots", "", "$0.50"]);
		await f.tools.get("deep_research")!.execute("1", { question: "q" }, undefined, undefined, ctx);
		assert.deepEqual(screens.map((x) => capRows(x)[0]), [
			"max tokens: 90000 (configured)",
			"max tokens: 40000",
			"max tokens: 40000",
			"max tokens: 90000 (configured)",
			"max tokens: 90000 (configured)",
		]);
		assert.match(titles[0], /empty or 0: the configured 90000/);
		assert.ok(f.notes.some((n) => /"lots" is not a whole number of tokens.*nothing was changed/.test(n)), f.notes.join("\n"));
		assert.equal(capRows(screens[4])[1], "max cost: $0.50");
		for (const a of stepsIn(log)) assert.deepEqual(capFlags(a), ["--max-cost-usd=0.5"]);
	});
});

test("a drsh that does not print its caps has them shown as configured", async () => {
	await capsRun({ FAKE_CAPS: "none" }, async (f) => {
		const { ctx, screens } = screenCtx(f.ctx, []);
		await f.tools.get("deep_research")!.execute("1", { question: "q" }, undefined, undefined, ctx);
		assert.deepEqual(capRows(screens[0]), ["max tokens: as configured", "max cost: as configured"]);
	});
});

test("the settings screen says a dollar cap cannot stop the run only where it cannot, and why", async () => {
	const priced = { ...model, cost: { ...model.cost, input: 1, output: 2 } };
	const note = " · cannot stop a run on this model";
	for (const [env, m, want, help] of [
		[{}, model, note, /no known price/],
		[{}, priced, "", /deliver what it gathered: Enter to change it$/m],
		[{ FAKE_HARNESS_COSTS: "none" }, priced, note, /drsh update/],
		[{ FAKE_HARNESS_COSTS: "none" }, model, note, /no known price/],
	] as const) {
		await capsRun({ FAKE_MAX_COST: "2", ...env }, async (f) => {
			const { ctx, screens } = screenCtx(f.ctx, []);
			const reg = { find: () => m, hasConfiguredAuth: () => true, streamSimple: fakeStream(() => ({ text: "x" })) };
			const what = `${JSON.stringify(env)}, input at ${m.cost.input}`;
			const r = await f.tools.get("deep_research")!.execute("1", { question: "q", model: "testprov/test-model", max_cost_usd: 2 }, undefined, undefined, { ...ctx, modelRegistry: reg });
			assert.equal(capRows(screens[0])[1], `max cost: $2.00 · agent${want}`, what);
			// The bridge tells drsh the same thing the screen told the user.
			assert.equal(/^Tell the user about their spending cap/.test(r.content[0].text), m === model, what);

			// Why, in the row's help, which only the terminal's menu shows.
			let screen = "";
			const ui = {
				...ctx.ui,
				custom: <T>(factory: (tui: unknown, theme: Theme, kb: unknown, done: (r: T) => void) => SettingsMenu) =>
					new Promise<T>((resolve) => {
						const menu = factory(undefined, plain, getKeybindings(), resolve);
						const at = () => menu.render(400).some((l) => l.trim().startsWith("→ max cost:"));
						for (let i = 0; i < 30 && !at(); i++) menu.handleInput("\x1b[B");
						screen = menu.render(400).map((l) => l.trim()).join("\n");
						menu.handleInput("\x1b");
					}),
			};
			await f.tools.get("deep_research")!.execute("2", { question: "q", model: "testprov/test-model", max_cost_usd: 2 }, undefined, undefined, { ...ctx, mode: "tui", ui, modelRegistry: reg });
			assert.match(screen, help, what);
		});
	}
});

test("caps typed with /research skip the settings screen and reach every step", async () => {
	await capsRun({}, async (f, log) => {
		const { ctx, screens } = screenCtx(f.ctx, []);
		const sent = new Promise<void>((r) => (f.pi.sendMessage = () => r()));
		await f.commands.get("research")!.handler("--max-tokens 40000 --max-cost-usd 0.50 why do tides differ?", ctx);
		await sent;
		assert.equal(screens.length, 0);
		const steps = stepsIn(log);
		assert.equal(steps.length, 3);
		for (const a of steps) assert.deepEqual(capFlags(a), ["--max-tokens=40000", "--max-cost-usd=0.5"]);
	});
});

// The agent could spend past a limit the user had set, unasked.
test("an agent's cap above the configured one opens the settings screen, confirm_settings false or not", async () => {
	await capsRun({ FAKE_MAX_TOKENS: "50000" }, async (f) => {
		const tool = f.tools.get("deep_research")!;
		const above = screenCtx(f.ctx, []);
		await tool.execute("1", { question: "q", mode: "quick", max_tokens: 60000, confirm_settings: false }, undefined, undefined, above.ctx);
		assert.equal(above.screens.length, 1, "above it: asked");
		const under = screenCtx(f.ctx, []);
		const r = await tool.execute("2", { question: "q", mode: "quick", max_tokens: 40000 }, undefined, undefined, under.ctx);
		assert.equal(under.screens.length, 0, "under it: started");
		assert.match(r.content[0].text, /started without asking[^\n]*max tokens 40000/);
	});
});

// A checkpoint carries no caps: resumed without them, a capped run went on
// with none.
test("a resumed run keeps the caps it was started with, and takes none of its own", async () => {
	await capsRun({}, async (f, log) => {
		const tool = f.tools.get("deep_research")!;
		const abort = new AbortController();
		const onUpdate = (u: { details: ResearchDetails }) => {
			if (u.details.state?.phase === "Research") abort.abort();
		};
		const stopped = await withEnv({ FAKE_HANG: "1" }, () => tool.execute("1", { question: "q", answers: [], max_tokens: 40000 }, abort.signal, onUpdate, f.ctx));
		const { checkpoint } = stopped.details.outcome;
		assert.ok(checkpoint, JSON.stringify(stopped.details.outcome));
		await assert.rejects(tool.execute("2", { resume: checkpoint, max_tokens: 5 }, undefined, undefined, f.ctx), /leave max_tokens and max_cost_usd unset/);
		await tool.execute("3", { resume: checkpoint }, undefined, undefined, f.ctx);
		assert.deepEqual(capFlags(stepsIn(log).at(-1)!), ["--max-tokens=40000"]);
		// One this session did not run has only the configured caps.
		await tool.execute("4", { resume: "/elsewhere/x.partial.json" }, undefined, undefined, f.ctx);
		assert.deepEqual(capFlags(stepsIn(log).at(-1)!), []);
	});
});

// reshapeable is a finished run in dir, with what a reshape needs.
function reshapeable(dir: string, spec: object = {}): string {
	mkdirSync(join(dir, "ice"), { recursive: true });
	const file = join(dir, "ice", "ice.json");
	const run = JSON.parse(readFileSync(fixture("run.json"), "utf8"));
	writeFileSync(file, JSON.stringify({ ...run, report: "text", report_spec: spec, pages: { "https://ice.example/": "text" } }));
	return file;
}

// reshapes runs f in a folder of its own, with the calls drsh got.
async function reshapes(f: (o: { dir: string; calls: () => string[][]; x: Awaited<ReturnType<typeof load>>; sent: { m: any; o: any }[] }) => Promise<void>, env: Record<string, string> = {}) {
	const dir = tempDir("pi-dr-reshape-");
	const log = join(dir, "args.log");
	await withEnv({ DEEP_RESEARCH_PI_RUNS: dir, FAKE_LOG: log, ...env }, async () => {
		const x = await load(fakeDrsh);
		const sent: { m: any; o: any }[] = [];
		x.pi.sendMessage = (m: unknown, o?: unknown) => void sent.push({ m, o });
		await f({ dir, calls: () => logged(log).filter((a) => a[0] === "reshape"), x, sent });
	});
}

const until = async (ok: () => boolean) => {
	for (let i = 0; i < 500 && !ok(); i++) await new Promise((r) => setTimeout(r, 10));
	assert.ok(ok(), "timed out");
};

test("finished run folders supply the saved question and shape to reshape and the artifact to ask", async () => {
	await reshapes(async ({ dir, calls, x, sent }) => {
		const file = reshapeable(dir, { words: 450 });
		const question = JSON.parse(readFileSync(file, "utf8")).question;
		const folder = dirname(file);
		for (const run of [folder, folder + "/"]) {
			const { ctx, seen } = uiCtx(x, (_title, options) => options.find((o) => o.endsWith(" · now")));
			const count = sent.length;
			await x.commands.get("research-reshape")!.handler(run, ctx);
			await until(() => sent.length > count);
			assert.ok([...seen.options.values()][1][0].includes("450 · now"));
			assert.equal(sent.at(-1)!.m.details.question, question);
			assert.equal(calls().at(-1)!.at(-1), file);

			const reshaped = await x.tools.get("research_reshape")!.execute("1", { run, format: "brief" }, undefined, undefined, x.ctx);
			assert.equal(reshaped.details.question, question);
			assert.equal(calls().at(-1)!.at(-1), file);
			const asked = await x.tools.get("research_ask")!.execute("2", { run, question: "Why?" }, undefined, undefined, x.ctx);
			assert.ok(asked.content[0].text.includes(`answer to Why? from ${file}`));
		}
	});
});

test("reshape and ask require the folder's own regular JSON file", async () => {
	await reshapes(async ({ dir, calls, x }) => {
		const run = join(dir, "missing");
		mkdirSync(run);
		const { ctx } = uiCtx(x, () => assert.fail("unexpected picker"));
		for (const missing of [true, false]) {
			if (!missing) mkdirSync(join(run, "missing.json"));
			await x.commands.get("research-reshape")!.handler(run, ctx);
			assert.match(x.notes.at(-1)!, /regular run file .*missing.json/);
			for (const tool of ["research_reshape", "research_ask"]) {
				await assert.rejects(x.tools.get(tool)!.execute("1", { run, question: "Why?" }, undefined, undefined, x.ctx), /regular run file .*missing.json/);
			}
		}
		assert.equal(calls().length, 0);
	});
});

test("research_reshape writes the last report again, and the new one is the last", async () => {
	await reshapes(async ({ calls, x }) => {
		const tool = x.tools.get("research_reshape")!;
		assert.deepEqual(Object.keys(tool.parameters.properties), ["run", "format", "words", "pages", "tables", "effort", "model"]);
		await assert.rejects(tool.execute("0", {}, undefined, undefined, x.ctx), /no research run in this session has written a report yet/);
		const done = await x.tools.get("deep_research")!.execute("1", { question: "Is Go faster?", answers: [] }, undefined, undefined, x.ctx);
		const first = done.details.outcome.artifacts.find((p: string) => p.endsWith("run.json"));
		await assert.rejects(tool.execute("2", { words: 300, pages: 5 }, undefined, undefined, x.ctx), /one length asked two ways/);
		assert.equal(calls().length, 0);

		const r = await tool.execute("3", { format: "brief", tables: "none" }, undefined, undefined, x.ctx);
		assert.deepEqual(calls(), [["reshape", "--jsonl", "--format=brief", "--tables=none", "--", first]]);
		assert.equal(r.isError, false);
		const text: string = r.content[0].text;
		assert.match(text, /^Report reshape complete/);
		assert.match(text, /Nothing was searched or fact-checked again/);
		assert.match(text, /Artifacts: .*run-2\.md, .*run-2\.pdf, .*run-2\.json/);
		assert.doesNotMatch(text, /End with this sentence/);
		assert.deepEqual(r.details.usage, { tokens: 1200, cost: 0.0036 }, "on drsh's own model, what drsh counted");
		const second = r.details.outcome.artifacts.find((p: string) => p.endsWith(".json"));
		const asked = async () => (await x.tools.get("research_ask")!.execute("4", { question: "q" }, undefined, undefined, x.ctx)).details.run;
		assert.equal(await asked(), second);
		// And after a restart, from the session's entries.
		await x.handlers.get("session_start")?.({}, x.ctx);
		assert.equal(await asked(), second);
	});
});

test("a reshape that fails or is stopped leaves the last report, and says why", async () => {
	await reshapes(async ({ x }) => {
		const done = await x.tools.get("deep_research")!.execute("1", { question: "Is Go faster?", answers: [] }, undefined, undefined, x.ctx);
		const first = done.details.outcome.artifacts.find((p: string) => p.endsWith("run.json"));
		const reshape = (mode: string, signal?: AbortSignal) =>
			withEnv({ FAKE_RESHAPE: mode }, () => x.tools.get("research_reshape")!.execute("2", { format: "brief" }, signal, undefined, x.ctx));
		const refused = await reshape("refused");
		assert.equal(refused.isError, true);
		assert.match(refused.content[0].text, /an instant run has no checked findings/);
		assert.match(refused.content[0].text, /No new report was written/);
		const old = await reshape("old");
		assert.equal(old.isError, true);
		assert.match(old.content[0].text, /run `drsh update`/);
		const stop = new AbortController();
		setTimeout(() => stop.abort(), 300);
		const stopped = await reshape("hang", stop.signal);
		assert.equal(stopped.details.outcome.status, "cancelled");
		assert.equal(stopped.isError, false);
		assert.doesNotMatch(stopped.content[0].text, /checkpoint/);
		const r = await x.tools.get("research_ask")!.execute("3", { question: "q" }, undefined, undefined, x.ctx);
		assert.equal(r.details.run, first);
		// An incomplete run's report was still written.
		const part = await reshape("incomplete");
		assert.equal(part.isError, false);
		assert.match(part.content[0].text, /The report is incomplete/);
	});
});

for (const reopened of [false, true]) test(`a stopped run is still resumed after an earlier one is reshaped${reopened ? ", in the session reopened" : ""}`, async () => {
	await reshapes(async ({ dir, x }) => {
		const stop = new AbortController();
		setTimeout(() => stop.abort(), 300);
		const stopped = await withEnv({ FAKE_HANG: "1" }, () => x.tools.get("deep_research")!.execute("1", { question: "Is Rust faster?", answers: [] }, stop.signal, undefined, x.ctx));
		const checkpoint = stopped.details.outcome.checkpoint;
		assert.ok(checkpoint);
		await x.tools.get("research_reshape")!.execute("2", { run: reshapeable(dir) }, undefined, undefined, x.ctx);
		if (reopened) await x.handlers.get("session_start")?.({}, x.ctx);
		const resumed = () => logged(join(dir, "args.log")).filter((a) => a.includes(`--resume=${checkpoint}`)).length;
		const { ctx } = uiCtx(x, () => undefined);
		await x.commands.get("research-resume")!.handler("", ctx);
		await until(() => resumed() === 1);
	});
});

test("with the UI, research_reshape asks only about a model that is not the user's", async () => {
	await reshapes(async ({ dir, calls, x }) => {
		const run = reshapeable(dir);
		let answer = 1;
		const { ctx, seen } = uiCtx(x, (_t, options) => options[answer]);
		ctx.modelRegistry = { find: () => model, hasConfiguredAuth: () => true, streamSimple: fakeStream(() => ({ text: "x" })) };
		const reshape = (p: object) => x.tools.get("research_reshape")!.execute("1", { run, ...p }, undefined, undefined, ctx);
		const no = await reshape({ model: "testprov/test-model" });
		assert.match(seen.titles[0], /on testprov\/test-model, not your research model \(drsh's configured model\)/);
		assert.equal(no.details.outcome.status, "cancelled");
		assert.equal(calls().length, 0);
		answer = 0;
		const yes = await reshape({ model: "testprov/test-model" });
		assert.equal(yes.details.model, "testprov/test-model");
		assert.ok(yes.usage, "Pi counts a call on its own model");
		await reshape({});
		assert.equal(seen.titles.length, 2, "the user's own model is not asked about");
		assert.equal(calls().length, 2);
	});
});

test("/research-reshape takes flags, holds the slot, and ends on a card with no agent turn", async () => {
	await reshapes(async ({ dir, calls, x, sent }) => {
		const run = reshapeable(dir);
		const { ctx, seen } = uiCtx(x, () => undefined);
		const command = (args: string) => x.commands.get("research-reshape")!.handler(args, ctx);
		await command("--mode deep");
		assert.match(x.notes.at(-1)!, /unknown option --mode/);
		assert.equal(calls().length, 0);

		await command(`${run} --format table --effort low`);
		await until(() => sent.length === 1);
		assert.deepEqual(calls(), [["reshape", "--jsonl", "--format=table", "--effort=low", "--", run]]);
		assert.equal(seen.titles.length, 0, "flags are the user's choice: nothing is asked");
		assert.equal(sent[0].m.customType, "deep-research");
		assert.equal(sent[0].m.details.outcome.status, "complete");
		assert.deepEqual(sent[0].o, { triggerTurn: false });
		const asked = await x.tools.get("research_ask")!.execute("1", { question: "q" }, undefined, undefined, ctx);
		assert.ok(asked.details.run.endsWith("ice-2.json"), asked.details.run);

		await withEnv({ FAKE_RESHAPE: "hang" }, async () => {
			await command("--format brief");
			const busy = await x.tools.get("research_reshape")!.execute("2", {}, undefined, undefined, ctx);
			assert.match(busy.content[0].text, /already going/);
			await until(() => calls().length === 2);
			await until(() => /Summarize/.test(seen.widget));
			await x.commands.get("research-stop")!.handler("", ctx);
			await until(() => sent.length === 2);
		});
		assert.equal(sent[1].m.details.outcome.status, "cancelled");
		assert.equal(seen.widget, "", "the live view is cleared");
	});
});

// A new session had no report of its own, and left the user to find an
// earlier run's .json outside Pi.
test("/research-reshape lists the finished reports of earlier sessions when the session has none", async () => {
	await reshapes(async ({ dir, calls, x, sent }) => {
		const list = "Finished research reports";
		const save = (name: string, o: object) => {
			mkdirSync(join(dir, name));
			const file = join(dir, name, "run.json");
			writeFileSync(file, JSON.stringify({ question: name, report: "text", analysis: {}, pages: { u: "t" }, ...o }));
			return file;
		};
		let choose: (options: string[]) => string | undefined = () => undefined;
		const { ctx, seen } = uiCtx(x, (title, options) => (title.startsWith(list) ? choose(options) : options.find((o) => o.endsWith(" · now"))));
		const command = (args: string) => x.commands.get("research-reshape")!.handler(args, ctx);

		save("instant", { instant: true, depth: "instant" });
		save("unanalyzed", { analysis: null });
		save("pageless", { pages: {} });
		save("failed", { error: "no report" });
		await command("");
		assert.deepEqual(seen.titles, [], "an empty list was shown");
		assert.ok(x.notes.at(-1)!.includes(`No research run in this session has written a report yet; no saved report that can be reshaped was found in ${dir}. Usage: /research-reshape`), x.notes.at(-1));
		await withEnv({ FAKE_KB_UNREAD: "2" }, () => command(""));
		assert.match(x.notes.at(-1)!, /2 saved files could not be read/);

		const old = save("old", { title: "Go and Rust", timestamp: "2026-03-01T10:00:00Z", depth: "quick", confidence: "medium" });
		save("new", { timestamp: "2026-03-02T10:00:00Z" });
		await command("--format brief");
		assert.deepEqual(seen.options.get(list)?.[0].map((o) => o.replace(/^\S+ \S+ {2}/, "")), ["new", "Go and Rust — quick · medium confidence"]);
		assert.equal(calls().length, 0, "closing the list still reshaped");
		await withEnv({ FAKE_KB_OLDER: "5" }, () => command(""));
		assert.match(seen.titles.at(-1)!, /^Finished research reports \(only the newest \d+ were checked, older ones need a path\)$/);

		// With flags the report picked is reshaped with them, nothing else asked.
		choose = (options) => options[1];
		const asked = seen.titles.length;
		await command("--format brief");
		await until(() => sent.length === 1);
		assert.deepEqual(calls(), [["reshape", "--jsonl", "--format=brief", "--", old]]);
		assert.equal(seen.titles.length, asked + 1);

		// The session has a report now: it is the one reshaped, with no list.
		await command("--format table");
		await until(() => sent.length === 2);
		assert.match(calls()[1].at(-1)!, /run-2\.json$/);
		assert.equal(seen.titles.length, asked + 1);
	});
});

test("/research-reshape asks for the shape of the saved report picked", async () => {
	await reshapes(async ({ dir, calls, x, sent }) => {
		const run = reshapeable(dir);
		const { ctx, seen } = uiCtx(x, (title, options) => (title.startsWith("Finished") ? options[0] : (options.find((o) => /^brief\b/.test(o)) ?? options.find((o) => o.endsWith(" · now")))));
		await x.commands.get("research-reshape")!.handler("", ctx);
		await until(() => sent.length === 1);
		assert.equal(seen.titles.length, 5, "the list, then the four parts");
		assert.deepEqual(calls(), [["reshape", "--jsonl", "--format=brief", "--", run]]);
	});
});

test("/research-reshape on a drsh that cannot list reports asks for drsh update", async () => {
	await reshapes(async ({ dir, calls, x }) => {
		reshapeable(dir);
		const { ctx, seen } = uiCtx(x, () => undefined);
		for (const mode of ["nolist", "old"]) {
			await withEnv({ FAKE_KB: mode }, () => x.commands.get("research-reshape")!.handler("", ctx));
			assert.match(x.notes.at(-1)!, /has written a report yet; picking a saved report needs `drsh update` \(0\.76\.0 or newer\)\. Usage:/);
		}
		await withEnv({ FAKE_KB: "stale" }, () => x.commands.get("research-reshape")!.handler("", ctx));
		assert.match(x.notes.at(-1)!, /could not be listed: .*Usage:/);
		assert.deepEqual([seen.titles.length, calls().length], [0, 0]);
	});
});

test("/research-reshape with no flags picks each part, starting on the run's own", async () => {
	await reshapes(async ({ dir, calls, x, sent }) => {
		const run = reshapeable(dir, { format: "detailed", words: 450 });
		const picks: Record<string, string> = { pages: "10" };
		const { ctx, seen } = uiCtx(x, (title, options) => {
			const key = /· (\w+):/.exec(title)![1];
			return options.find((o) => o.split(" ")[0] === picks[key]) ?? options.find((o) => o.endsWith(" · now"));
		});
		const command = () => x.commands.get("research-reshape")!.handler(run, ctx);
		await command();
		await until(() => sent.length === 1);
		assert.deepEqual(seen.titles.map((t) => /· (\w+):/.exec(t)![1]), ["format", "words", "pages", "tables"]);
		assert.ok([...seen.options.values()][1][0].includes("450 · now"), "a length not among the choices is shown");
		assert.deepEqual(calls()[0], ["reshape", "--jsonl", "--words=0", "--pages=10", "--", run]);
		// Closed, nothing runs.
		ctx.ui.select = async () => undefined;
		await command();
		assert.equal(calls().length, 1);
		// A run drsh refuses is not asked about: drsh says why.
		writeFileSync(run, JSON.stringify({ question: "q", depth: "instant", instant: true }));
		ctx.ui.select = async () => assert.fail("asked for a shape");
		await withEnv({ FAKE_RESHAPE: "refused" }, async () => {
			await command();
			await until(() => sent.length === 2);
		});
		assert.match(sent[1].m.details.outcome.detail, /instant run/);
	});
});
