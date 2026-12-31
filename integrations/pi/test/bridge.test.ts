import assert from "node:assert/strict";
import { execFile, spawnSync } from "node:child_process";
import { createServer } from "node:http";
import { promisify } from "node:util";
import { existsSync, mkdirSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { join, resolve } from "node:path";
import { test } from "node:test";
import { checkAnswers, maxAnswerChars, maxAnswers, type Answer } from "../src/args.ts";
import { auditArgs, auditClaims, auditSources, auditText, type AuditFilter } from "../src/audit.ts";
import { startBridge } from "../src/bridge.ts";
import { kbArgs, listText, parseList, parseSearch, readKB, searchText, type ListResult, type SearchResult } from "../src/kb.ts";
import { planLines } from "../src/plan.ts";
import { savedReports } from "../src/reshape.ts";
import { runPlain } from "../src/runner.ts";
import type { Setting } from "../src/settings.ts";
import { normalizeContext, type AssistantMessageEvent, type Model } from "@earendil-works/pi-ai";
import { streamSimple as googleStream } from "@earendil-works/pi-ai/api/google-generative-ai";
import { streamSimple } from "@earendil-works/pi-ai/api/openai-completions";
import { streamSimple as responsesStream } from "@earendil-works/pi-ai/api/openai-responses";
import { getBuiltinModel } from "@earendil-works/pi-ai/providers/all";
import { fakeStream, here, model, tempDir, usage, type Call } from "./helpers.ts";

// drsh must run asynchronously: the bridge answering it is in this process,
// and a synchronous exec would block the very loop that serves it.
const exec = async (file: string, args: string[], env: NodeJS.ProcessEnv) =>
	(await promisify(execFile)(file, args, { env, timeout: 60_000 })).stdout;

async function post(url: string, token: string, body: unknown) {
	return fetch(`${url}/chat/completions`, {
		method: "POST",
		headers: { authorization: `Bearer ${token}`, "content-type": "application/json" },
		body: JSON.stringify(body),
	});
}

test("the bridge answers only its own run", async () => {
	const b = await startBridge({ model, stream: fakeStream(() => ({ text: "hi" })) });
	try {
		const r = await fetch(`${b.baseURL}/models`, { headers: { authorization: "Bearer wrong" } });
		assert.equal(r.status, 401);
		const m = await fetch(`${b.baseURL}/models`, { headers: { authorization: `Bearer ${b.token}` } });
		assert.deepEqual(((await m.json()) as { data: { id: string }[] }).data.map((x: { id: string }) => x.id), ["testprov/test-model"]);
		assert.equal(b.env.OPENAI_MODEL, "testprov/test-model");
		assert.equal(b.env.OPENAI_BASE_URL, b.baseURL);
		// Without it drsh's reports said "via 127.0.0.1", the bridge's address.
		assert.equal(b.env.DEEP_RESEARCH_HARNESS, "Pi");
		assert.equal(b.env.DEEP_RESEARCH_UPSTREAM_ENDPOINT, model.baseUrl);
		assert.equal(b.env.DEEP_RESEARCH_UPSTREAM_TRANSPORT, model.api);
		assert.ok(b.baseURL.startsWith("http://127.0.0.1:"));
	} finally {
		await b.close();
	}
});

test("a call is answered whole or streamed, and its usage counted", async () => {
	const calls: Call[] = [];
	const b = await startBridge({ model, stream: fakeStream(() => ({ text: '{"ok":true}', thinking: "let me see" }), calls) });
	try {
		const whole: any = await (await post(b.baseURL, b.token, { messages: [{ role: "user", content: "q" }], response_format: { type: "json_object" } })).json();
		assert.equal(whole.choices[0].message.content, '{"ok":true}');
		assert.equal(whole.choices[0].message.reasoning, "let me see");
		assert.equal(whole.model, "testprov/test-model");
		assert.ok(calls[0].options?.onPayload, "JSON mode reaches the provider payload");

		const r = await post(b.baseURL, b.token, { messages: [{ role: "user", content: "q" }], stream: true, stream_options: { include_usage: true } });
		assert.equal(r.headers.get("content-type"), "text/event-stream");
		const lines = (await r.text()).split("\n\n").filter(Boolean);
		assert.equal(lines.at(-1), "data: [DONE]");
		const chunks = lines.slice(0, -1).map((l) => JSON.parse(l.slice("data: ".length)));
		assert.ok(chunks.some((c) => c.choices[0]?.delta?.reasoning === "let me see"), "reasoning streams as delta.reasoning");
		assert.ok(chunks.at(-1).usage, "usage comes last when asked for");
		assert.equal(b.calls, 2);
		assert.equal(b.usage.totalTokens, 240);
	} finally {
		await b.close();
	}
});

test("a refused call is answered with its status before anything streams", async () => {
	const b = await startBridge({ model, stream: fakeStream(() => ({ error: "429 Too Many Requests" })) });
	try {
		const r = await post(b.baseURL, b.token, { messages: [{ role: "user", content: "q" }], stream: true });
		assert.equal(r.status, 429);
		assert.match(((await r.json()) as { error: { message: string } }).error.message, /Too Many Requests/);
	} finally {
		await b.close();
	}
});

// levelsSent is what Pi's own provider puts in its request for each effort
// drsh sends the bridge, and what the bridge says of it. The payload is
// caught before it is sent, so there is no network.
async function levelsSent(m: Model<any>, stream: (...a: any[]) => AsyncIterable<AssistantMessageEvent>, level: (payload: any) => unknown, session: "high" | "off", efforts: (string | undefined)[]) {
	const sent: unknown[] = [];
	const notes: string[] = [];
	const b = await startBridge({
		model: m,
		session,
		onForced: (n) => notes.push(n),
		stream: (sm, c, o) =>
			stream(sm, normalizeContext(c), {
				...o,
				apiKey: "test",
				onPayload: (p: unknown) => {
					sent.push(level(p));
					throw new Error("caught before sending");
				},
			}),
	});
	try {
		for (const reasoning_effort of efforts) {
			const r = await post(b.baseURL, b.token, { messages: [{ role: "user", content: "q" }], reasoning_effort });
			assert.match(await r.text(), /caught before sending/);
		}
	} finally {
		await b.close();
	}
	return { sent, notes };
}

test("explicit none asks a model that cannot stop thinking for its lowest level, and says so once", async () => {
	const pro = getBuiltinModel("google", "gemini-3.1-pro-preview");
	const google = (p: any) => p.config.thinkingConfig?.thinkingLevel;
	const none = await levelsSent(pro, googleStream, google, "high", [undefined, "none", "none"]);
	assert.deepEqual(none.sent, ["HIGH", "LOW", "LOW"]);
	assert.deepEqual(none.notes, ["effort none asks for low: google/gemini-3.1-pro-preview always thinks"]);
	const omitted = await levelsSent(pro, googleStream, google, "off", [undefined, "low"]);
	assert.deepEqual(omitted, { sent: ["MEDIUM", "LOW"], notes: [] }, "only an explicit none is told of");

	// This provider leaves the effort out when off is not a level it has,
	// which ran the model at its own default.
	const gpt5 = await levelsSent(getBuiltinModel("openai", "gpt-5"), responsesStream, (p) => p.reasoning?.effort, "high", ["none"]);
	assert.deepEqual(gpt5.sent, ["minimal"]);
	assert.match(gpt5.notes[0], /^effort none asks for minimal: openai\/gpt-5 always thinks$/);

	const flash = await levelsSent(getBuiltinModel("google", "gemini-2.5-flash"), googleStream, (p) => p.config.thinkingConfig?.thinkingBudget, "high", ["none"]);
	assert.deepEqual(flash, { sent: [0], notes: [] }, "a model that can stop thinking still does");
});

// drsh is the built binary at the repo root, or DRSH_BIN. These run it
// against the bridge with a scripted model: its openai-go client, JSON mode,
// streaming and tool calls end to end, with no network and no key.
const drsh = process.env.DRSH_BIN || resolve(here, "../../../drsh");
const haveDrsh = existsSync(drsh) && spawnSync(drsh, ["settings"], { env: isolated() }).status === 0;

// isolated is drsh's environment with its own config, history and cache, and
// search turned off: the cache holds the limits 429s taught a run (which a
// test's scripted 429 must not leave for the user's next run), and leaving
// search on "auto" lets Plan's lead search hit public SearXNG instances over
// the network (flaky 429s and slow CI runs).
function isolated(cache = tempDir("drsh-cache-")): NodeJS.ProcessEnv {
	const dir = tempDir("drsh-cfg-");
	return {
		...process.env,
		DEEP_RESEARCH_CONFIG_DIR: dir,
		DEEP_RESEARCH_DATA_FILE: join(dir, "history.jsonl"),
		DEEP_RESEARCH_SEARCH_ENGINE: "off",
		SEARXNG_URL: "off",
		XDG_CACHE_HOME: cache,
		NO_COLOR: "1",
	};
}

const drshTest = haveDrsh ? test : test.skip;

drshTest("Pi sends the session level for default effort and off for explicit none", async (t) => {
	const efforts: string[] = [];
	const server = createServer(async (req, res) => {
		let body = "";
		for await (const part of req) body += part;
		efforts.push(JSON.parse(body).reasoning_effort);
		res.writeHead(200, { "content-type": "text/event-stream" });
		const content = JSON.stringify({ subtopics: [{ name: "Freezing point", query: "water freezing point", terms: ["water"] }] });
		const chunk = { choices: [{ index: 0, delta: { content }, finish_reason: "stop" }] };
		res.end(`data: ${JSON.stringify(chunk)}\n\ndata: [DONE]\n\n`);
	});
	await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
	t.after(() => server.close());
	const research = {
		...model,
		baseUrl: `http://127.0.0.1:${(server.address() as { port: number }).port}/v1`,
		thinkingLevelMap: { off: "none", high: "high" },
	};
	for (const session of ["high", "off", "max"] as const) {
		const b = await startBridge({
			model: research,
			session,
			stream: (m, c, o) => streamSimple(m as Model<"openai-completions">, normalizeContext(c), { ...o, apiKey: "test" }),
		});
		try {
			const args = ["--jsonl", `--reports=${tempDir("drsh-reports-")}`, "--plan-only", "--clarify=off", "--prompt=When does water freeze?"];
			const env = { ...isolated(), ...b.env, DEEP_RESEARCH_REASONING_EFFORT_PLAN: "default" };
			await exec(drsh, args, env);
			await exec(drsh, [...args, "--effort=none"], env);
		} finally {
			await b.close();
		}
	}
	assert.deepEqual(efforts, ["high", "none", "medium", "none", "high", "none"]);
});

drshTest("drsh's clarify and plan calls run on the bridge", async () => {
	const calls: Call[] = [];
	const b = await startBridge({
		model,
		stream: fakeStream((c) => {
			// The clarifier is asked "Question: ..." alone after the date
			// line every call opens with; the planner's prompt is longer.
			const last = c.context.messages.at(-1);
			const text = last?.role === "user" && typeof last.content === "string" ? last.content : "";
			const prompt = text.replace(/^Today's date is [^\n]*\n\n/, "");
			if (prompt.startsWith("Question:")) {
				return { text: JSON.stringify({ questions: [{ text: "Which workload?", options: ["web servers", "CLI tools"] }] }) };
			}
			return { thinking: "two angles", text: JSON.stringify({ subtopics: [{ name: "Benchmarks", query: "go rust benchmarks", terms: ["benchmark"] }] }) };
		}, calls),
	});
	try {
		const reports = tempDir("drsh-reports-");
		const env = { ...isolated(), ...b.env };
		const clarify = await exec(drsh, ["--jsonl", `--reports=${reports}`, "--prompt=Is Go faster than Rust?", "--clarify-only"], env);
		const asked = clarify.split("\n").filter(Boolean).map((l) => JSON.parse(l));
		assert.deepEqual(asked.find((e) => e.type === "clarify").questions.map((q: { text: string }) => q.text), ["Which workload?"]);
		assert.equal(asked.at(-1).status, "complete");

		const cost = asked.find((e) => e.type === "clarify").cost;
		assert.equal(cost?.model_calls, 1, "the clarify event carries the clarifier's call");
		const answers = JSON.stringify({ questions: [], answers: [{ question: "Which workload?", answer: "web servers" }], cost });
		const plan = await exec(drsh, ["--jsonl", `--reports=${reports}`, "--prompt=Is Go faster than Rust?", "--plan-only", `--answers=${answers}`], env);
		const planned = plan.split("\n").filter(Boolean).map((l) => JSON.parse(l));
		const p = planned.find((e) => e.type === "plan").plan;
		assert.deepEqual(p.sub_topics.map((t: { name: string }) => t.name), ["Benchmarks"]);
		assert.equal(p.cost?.model_calls, 2, "the plan carries the clarifier's call and its own");
		// A change at the review adds its call to what the plan carried.
		const file = join(reports, "refine.json");
		writeFileSync(file, JSON.stringify(p));
		const refined = await exec(drsh, ["--jsonl", `--reports=${reports}`, `--plan=${file}`, "--refine=cover memory too"], env);
		const changed = refined.split("\n").filter(Boolean).map((l) => JSON.parse(l)).find((e) => e.type === "plan").plan;
		assert.equal(changed.cost?.model_calls, 3, "the changed plan carries every planning call");
		// A hand-edited count past what JavaScript holds exactly comes back
		// held at 2^53-1, so the plan read here and written back is the one
		// drsh wrote: rounded past int64, drsh refused it.
		writeFileSync(file, JSON.stringify(changed).replace(/"input_tokens":\d+/, '"input_tokens":9223372036854775807'));
		const held = await exec(drsh, ["--jsonl", `--reports=${reports}`, `--plan=${file}`, "--refine=cover startup time too"], env);
		const heldPlan = held.split("\n").filter(Boolean).map((l) => JSON.parse(l)).find((e) => e.type === "plan").plan;
		assert.equal(heldPlan.cost?.input_tokens, Number.MAX_SAFE_INTEGER);
		writeFileSync(file, JSON.stringify(heldPlan));
		const again = await exec(drsh, ["--jsonl", `--reports=${reports}`, `--plan=${file}`, "--refine=cover binary size too"], env);
		assert.ok(again.includes('"type":"plan"'), `drsh refused the plan it wrote: ${again.slice(-300)}`);
		assert.ok(JSON.stringify(calls.at(-1)?.context).includes("web servers"), "the answer reached the planner");
		assert.ok(b.usage.totalTokens > 0);
	} finally {
		await b.close();
	}
});

// webServer is a SearXNG with one result and the Firecrawl that reads it, so
// that a run on the real drsh gathers a page with no network.
async function webServer(): Promise<{ env: Record<string, string>; close(): void }> {
	const url = "https://example.com/tides";
	const server = createServer((req, res) => {
		res.writeHead(200, { "content-type": "application/json" });
		if (req.url === "/v2/scrape") {
			const markdown = `# Tides\n\n${"The Moon's gravity raises two tidal bulges in the ocean each day. ".repeat(20)}`;
			res.end(JSON.stringify({ success: true, data: { markdown, metadata: { title: "Tides", sourceURL: url, statusCode: 200 } } }));
			return;
		}
		res.end(JSON.stringify({ results: [{ title: "Tides", url, content: "The Moon raises the ocean tides", engine: "test" }] }));
	});
	await new Promise<void>((r) => server.listen(0, "127.0.0.1", r));
	const base = `http://127.0.0.1:${(server.address() as { port: number }).port}`;
	return {
		env: { DEEP_RESEARCH_SEARCH_ENGINE: "searxng", SEARXNG_URL: base, DEEP_RESEARCH_SCRAPER: "firecrawl", FIRECRAWL_URL: base },
		close: () => server.close(),
	};
}

// A dollar cap could not stop a run on a Pi model: drsh saw a loopback
// address with no price. Every fake answer costs $0.003.
drshTest("a dollar cap stops a run on a priced Pi model, counting its clarify and plan, and delivers what it gathered", async () => {
	const web = await webServer();
	const calls: Call[] = [];
	const plan = JSON.stringify({ subtopics: [{ name: "Ocean tides", query: "ocean tides moon", terms: ["tides"] }] });
	// The clarifier's call is the first, and has nothing to ask.
	const answer = () => ({ text: calls.length === 1 ? JSON.stringify({ questions: [] }) : plan });
	const b = await startBridge({ model, priced: true, stream: fakeStream(answer, calls) });
	try {
		const reports = tempDir("drsh-reports-");
		const env = { ...isolated(), ...web.env, ...b.env };
		const run = async (cap: string, ...args: string[]) => {
			const out = await promisify(execFile)(drsh, ["--jsonl", `--reports=${reports}`, `--max-cost-usd=${cap}`, ...args], { env, timeout: 60_000 })
				.then((r) => r.stdout, (e) => e.stdout as string);
			return out.trim().split("\n").map((l) => JSON.parse(l));
		};
		const asked = await run("0.007", "--prompt=How do ocean tides work?", "--clarify-only");
		const cost = asked.find((e) => e.type === "clarify").cost;
		assert.equal(cost.cost_usd, 0.003, "the clarifier's cost is Pi's figure");
		const planned = await run("0.007", "--prompt=How do ocean tides work?", "--plan-only", `--answers=${JSON.stringify({ questions: [], answers: [], cost })}`);
		const made = planned.find((e) => e.type === "plan").plan;
		assert.equal(made.cost.cost_usd, 0.006, "the plan carries the clarifier's cost and its own");
		const file = join(reports, "plan.json");
		writeFileSync(file, JSON.stringify(made));

		const events = await run("0.007", `--plan=${file}`);
		assert.ok(![...asked, ...planned, ...events].some((e) => e.code === "unpriced-cap"), "a priced model is not warned about");
		assert.equal(calls.length, 3, "the call that crosses the cap finishes, and none starts after it");
		const done = events.at(-1);
		assert.equal(done.status, "incomplete", JSON.stringify(done));
		const saved = JSON.parse(readFileSync(done.artifacts.find((f: string) => f.endsWith(".json")), "utf8"));
		assert.ok(Math.abs(saved.cost_usd - 0.009) < 1e-9, `cost ${saved.cost_usd}`);
		assert.match(JSON.stringify(saved), /spending cap reached[^"]*max_cost_usd/);
		assert.ok(saved.citations.some((c: { url: string }) => c.url === "https://example.com/tides"), "the page it read is delivered");

		// Spent before the run started: none of its calls is made.
		const over = await run("0.006", `--plan=${file}`);
		assert.equal(calls.length, 3);
		assert.match(JSON.stringify(over), /spending cap reached/);
	} finally {
		await b.close();
		web.close();
	}
});

drshTest("a Pi model with no price is warned about, and its costs are not counted", async () => {
	const plan = JSON.stringify({ subtopics: [{ name: "Ocean tides", query: "ocean tides moon", terms: ["tides"] }] });
	const b = await startBridge({ model, stream: fakeStream(() => ({ text: plan })) });
	try {
		// The bridge's word wins over one left in the user's environment.
		const env = { ...isolated(), DEEP_RESEARCH_HARNESS_COSTS: "true", ...b.env };
		const out = await exec(drsh, ["--jsonl", `--reports=${tempDir("drsh-reports-")}`, "--max-cost-usd=0.001", "--prompt=q", "--clarify=off", "--plan-only"], env);
		const events = out.trim().split("\n").map((l) => JSON.parse(l));
		assert.ok(events.some((e) => e.code === "unpriced-cap"));
		assert.equal(events.find((e) => e.type === "plan").plan.cost.cost_usd, undefined);
	} finally {
		await b.close();
	}
});

drshTest("drsh's concurrency is a setting with no auto, stamped on the plan and held to the configured ceiling", async () => {
	const env = isolated();
	const printed = JSON.parse(spawnSync(drsh, ["settings"], { env, encoding: "utf8" }).stdout) as { settings: Setting[] };
	const p = printed.settings.find((x) => x.key === "concurrency");
	assert.ok(p, "drsh settings emits concurrency");
	assert.equal(p.min, 1);
	assert.equal(p.max, 3, "the default configured concurrency is the ceiling");
	const b = await startBridge({
		model,
		stream: fakeStream(() => ({ text: JSON.stringify({ subtopics: [{ name: "Benchmarks", query: "go rust benchmarks", terms: ["benchmark"] }] }) })),
	});
	try {
		const reports = tempDir("drsh-reports-");
		const run = { ...env, ...b.env };
		const out = await exec(drsh, ["--jsonl", `--reports=${reports}`, "--prompt=q", "--clarify=off", "--plan-only", "--concurrency=1"], run);
		const plan = out.split("\n").filter(Boolean).map((l) => JSON.parse(l)).find((e) => e.type === "plan").plan;
		assert.equal(plan.concurrency, 1);
		const over = await promisify(execFile)(drsh, ["--jsonl", `--reports=${reports}`, "--prompt=q", "--plan-only", "--concurrency=4"], {
			env: run,
			timeout: 60_000,
		}).then((r) => r.stdout, (e) => e.stdout as string);
		const done = JSON.parse(over.trim().split("\n").at(-1)!) as { status: string; detail?: string };
		assert.equal(done.status, "failed");
		assert.match(done.detail ?? "", /--concurrency 4: at most 3, the configured concurrency/);
	} finally {
		await b.close();
	}
});

drshTest("drsh's effort is a setting emitted by drsh settings, stamped on the plan, and validated", async () => {
	const env = isolated();
	const printed = JSON.parse(spawnSync(drsh, ["settings"], { env, encoding: "utf8" }).stdout) as { settings: Setting[] };
	const e = printed.settings.find((x) => x.key === "effort");
	assert.ok(e, "drsh settings emits effort");
	assert.equal(e.default, "auto");
	assert.deepEqual(
		e.choices.map((o) => o.value),
		["auto", "none", "minimal", "low", "medium", "high", "xhigh", "max"],
	);
	const b = await startBridge({
		model,
		stream: fakeStream(() => ({ text: JSON.stringify({ subtopics: [{ name: "Benchmarks", query: "go rust benchmarks", terms: ["benchmark"] }] }) })),
	});
	try {
		const reports = tempDir("drsh-reports-");
		const run = { ...env, ...b.env };
		const out = await exec(drsh, ["--jsonl", `--reports=${reports}`, "--prompt=q", "--clarify=off", "--plan-only", "--effort=low"], run);
		const plan = out.split("\n").filter(Boolean).map((l) => JSON.parse(l)).find((ev) => ev.type === "plan").plan;
		assert.equal(plan.effort, "low");
		const bad = await promisify(execFile)(drsh, ["--jsonl", `--reports=${reports}`, "--prompt=q", "--plan-only", "--effort=turbo"], {
			env: run,
			timeout: 60_000,
		}).then((r) => r.stdout, (err) => err.stdout as string);
		const done = JSON.parse(bad.trim().split("\n").at(-1)!) as { status: string; detail?: string };
		assert.equal(done.status, "failed");
		assert.match(done.detail ?? "", /--effort "turbo" is not an effort level/);
	} finally {
		await b.close();
	}
});

// The bridge's port is new each run, so a limit saved under its address
// would never be found again: two runs on two bridges must share one entry.
drshTest("a 429 through the bridge lowers the model limit once, is said, and the next run on another port starts from it", async () => {
	const cache = tempDir("drsh-cache-");
	let calls = 0;
	const plan = JSON.stringify({ subtopics: [{ name: "Benchmarks", query: "go rust benchmarks", terms: ["benchmark"] }] });
	const run = async (fail: boolean) => {
		const b = await startBridge({
			model,
			stream: fakeStream(() => (fail && calls++ === 0 ? { error: "429 Too Many Requests" } : { text: plan })),
		});
		try {
			const out = await exec(drsh, ["--jsonl", `--reports=${tempDir("drsh-reports-")}`, "--prompt=q", "--clarify=off", "--plan-only"], {
				...isolated(cache),
				...b.env,
			});
			return { port: new URL(b.baseURL).port, events: out.split("\n").filter(Boolean).map((l) => JSON.parse(l)) };
		} finally {
			await b.close();
		}
	};
	const first = await run(true);
	const throttles = first.events.filter((e) => e.type === "throttle");
	assert.equal(throttles.length, 1, "one 429, one decrease");
	assert.deepEqual(throttles[0].throttle, { resource: "model", from: 8, to: 6, reason: "rate-limited", retry_after_ms: 2000 });
	assert.equal(throttles[0].detail, "model calls: 6 at once, down from 8 (rate-limited; pausing 2s)");
	assert.equal(first.events.at(-1).status, "complete", "the call is retried after the cooldown");
	const saved = readFileSync(join(cache, "deep-research", "limits.json"), "utf8");
	assert.doesNotMatch(saved, /127\.0\.0\.1|q"/, "keyed by the harness, and nothing of the question");
	assert.match(saved, /"limit": 6/);

	const second = await run(false);
	assert.notEqual(second.port, first.port);
	const said = second.events.find((e) => e.type === "throttle");
	assert.equal(said?.throttle.reason, "saved");
	assert.match(said?.detail ?? "", /^model calls: 6 at once \(rate-limited \d+ s ago\)$/);
});

drshTest("drsh ask's tool calls run on the bridge", async () => {
	const dir = tempDir("drsh-ask-");
	const run = join(dir, "run.json");
	writeFileSync(
		run,
		JSON.stringify({
			question: "What does it cost?",
			timestamp: new Date().toISOString(),
			depth: "quick",
			report: "It costs $5 [1].",
			citations: [{ title: "Pricing", url: "https://example.com/pricing", status: "ok", cited: true }],
			pages: { "https://example.com/pricing": "The plan costs $5 a month." },
		}),
	);
	let turn = 0;
	const calls: Call[] = [];
	const b = await startBridge({
		model,
		stream: fakeStream((c) => {
			turn++;
			const tool = c.context.tools?.[0];
			if (turn === 1 && tool) {
				return { toolCalls: [{ type: "toolCall", id: "t1", name: tool.name, arguments: {} }] };
			}
			return { text: "The pricing page says $5 a month." };
		}, calls),
	});
	try {
		const out = await exec(drsh, ["ask", run, "-p", "Which source gives the price?"], { ...isolated(), ...b.env });
		assert.match(out, /\$5 a month/);
		assert.ok(calls.length >= 2, "the tool call's result went back for a second turn");
		assert.ok(calls[1].context.messages.some((m) => m.role === "toolResult"), "the second turn carries the tool's result");
	} finally {
		await b.close();
	}
});

// openai-go ends a stream that closes without [DONE] as a success: a provider
// failing mid-answer reached drsh as a complete, cut-off answer.
test("a call that fails mid-stream ends on an error event, not a clean close", async () => {
	const failing = async function* (): AsyncGenerator<AssistantMessageEvent> {
		const partial = { role: "assistant", content: [], api: model.api, provider: model.provider, model: model.id, usage: usage(0, 0), stopReason: "stop", timestamp: 0 } as const;
		yield { type: "start", partial: { ...partial, content: [] } };
		yield { type: "text_delta", contentIndex: 0, delta: "half an ans", partial: { ...partial, content: [] } };
		throw new Error("connection reset by provider");
	};
	const b = await startBridge({ model, stream: failing });
	try {
		const r = await post(b.baseURL, b.token, { messages: [{ role: "user", content: "q" }], stream: true });
		const events = (await r.text()).split("\n\n").filter(Boolean);
		assert.notEqual(events.at(-1), "data: [DONE]");
		assert.match(events.at(-1) ?? "", /"error":\{"message":"connection reset by provider"/);
	} finally {
		await b.close();
	}
});

// The extension holds answers to drsh's --answers bounds (args.ts), so that
// a long typed answer does not fail the next stage after the questions were
// answered. This pins those bounds to what the drsh built here accepts.
drshTest("drsh takes exactly the answers the extension lets through", async () => {
	const b = await startBridge({
		model,
		stream: fakeStream(() => ({ text: JSON.stringify({ subtopics: [{ name: "Benchmarks", query: "go rust benchmarks", terms: ["benchmark"] }] }) })),
	});
	try {
		const reports = tempDir("drsh-reports-");
		const env = { ...isolated(), ...b.env };
		const plan = async (answers: Answer[]) => {
			const args = ["--jsonl", `--reports=${reports}`, "--prompt=q", "--plan-only", `--answers=${JSON.stringify({ questions: [], answers })}`];
			const out = await promisify(execFile)(drsh, args, { env, timeout: 60_000 }).then((r) => r.stdout, (e) => e.stdout as string);
			return JSON.parse(out.trim().split("\n").at(-1)!) as { status: string; detail?: string };
		};
		const one = (i: number, n: number) => ({ question: `Q${i}?`, answer: "a".repeat(n) });
		const most = Array.from({ length: maxAnswers }, (_, i) => one(i, maxAnswerChars));
		assert.doesNotThrow(() => checkAnswers(most));
		assert.equal((await plan(most)).status, "complete", "the most the extension sends is taken");
		const long = [one(0, maxAnswerChars + 1)];
		assert.throws(() => checkAnswers(long));
		assert.match((await plan(long)).detail ?? "", new RegExp(`over ${maxAnswerChars}`), "one character more is refused");
		const many = Array.from({ length: maxAnswers + 1 }, (_, i) => one(i, 1));
		assert.throws(() => checkAnswers(many));
		assert.match((await plan(many)).detail ?? "", new RegExp(`at most ${maxAnswers}`), "one answer more is refused");
	} finally {
		await b.close();
	}
});

test("a call that arrives after the run was stopped reaches the provider stopped", async () => {
	// A signal does not replay its abort to a listener added after it.
	const stopped = new AbortController();
	stopped.abort();
	const calls: Call[] = [];
	const b = await startBridge({ model, stream: fakeStream(() => ({ text: "hi" }), calls), signal: stopped.signal });
	try {
		await (await post(b.baseURL, b.token, { messages: [{ role: "user", content: "q" }] })).text();
		assert.equal(calls[0]?.options?.signal?.aborted, true);
	} finally {
		await b.close();
	}
});

test("a client that stops reading holds the stream back instead of filling memory", async () => {
	const big = "x".repeat(64 * 1024);
	const total = 2000; // 128 MB, were it all queued
	let produced = 0;
	const stream = async function* (m: typeof model, _c: unknown, options?: { signal?: AbortSignal }): AsyncGenerator<AssistantMessageEvent> {
		const msg = { role: "assistant", content: [{ type: "text", text: "" }], api: m.api, provider: m.provider, model: m.id, usage: usage(1, 1), stopReason: "stop", timestamp: Date.now() } as any;
		yield { type: "start", partial: msg };
		for (let i = 0; i < total && !options?.signal?.aborted; i++) {
			produced++;
			yield { type: "text_delta", contentIndex: 0, delta: big, partial: msg };
		}
		yield { type: "done", reason: "stop", message: msg };
	};
	const b = await startBridge({ model, stream: stream as any });
	try {
		const { request } = await import("node:http");
		const url = new URL(`${b.baseURL}/chat/completions`);
		const req = request(url, { method: "POST", headers: { authorization: `Bearer ${b.token}`, "content-type": "application/json" } });
		const res = await new Promise<import("node:http").IncomingMessage>((ok) => {
			req.on("response", ok);
			req.end(JSON.stringify({ messages: [{ role: "user", content: "q" }], stream: true }));
		});
		res.pause(); // the client stops reading
		await new Promise((r) => setTimeout(r, 500));
		assert.ok(produced < total / 2, `the provider was read ${produced} of ${total} events ahead of a client that stopped reading`);
		req.destroy();
		res.destroy();
	} finally {
		await b.close();
	}
});

// Pi's review showed a plan's budgets and not the PDF length asked for.
// drsh itself has to say where the target is on its plan, and that a
// refined plan keeps it. fixtures/plan-pages.jsonl is this plan's output.
drshTest("drsh's plan carries the PDF page target to the review, and so does the plan it refines", async () => {
	const b = await startBridge({
		model,
		stream: fakeStream(() => ({ text: JSON.stringify({ subtopics: [{ name: "Benchmarks", query: "go rust benchmarks", terms: ["benchmark"] }, { name: "Memory use", query: "go rust memory use", terms: ["memory"] }] }) })),
	});
	try {
		const reports = tempDir("drsh-reports-");
		const env = { ...isolated(), ...b.env };
		const planOf = async (...args: string[]) => {
			const out = await exec(drsh, ["--jsonl", `--reports=${reports}`, ...args], env);
			return out.split("\n").filter(Boolean).map((l) => JSON.parse(l)).find((e) => e.type === "plan").plan;
		};
		const asked = ["--prompt=Is Go faster than Rust?", "--clarify=off", "--plan-only"];
		const plan = await planOf(...asked, "--pages=10");
		assert.ok(planLines(plan).includes("  pdf about 10 pages"), planLines(plan).join("\n"));
		const file = join(reports, "plan.json");
		writeFileSync(file, JSON.stringify(plan));
		const refined = await planOf(`--plan=${file}`, "--refine=cover startup time too");
		assert.ok(planLines(refined).includes("  pdf about 10 pages"), planLines(refined).join("\n"));
		const none = await planOf(...asked);
		assert.ok(!planLines(none).some((l) => l.includes("pdf")), planLines(none).join("\n"));
	} finally {
		await b.close();
	}
});

drshTest("an image-enabled plan probes pixels through the Pi bridge before it plans", async () => {
	const calls: Call[] = [];
	const b = await startBridge({ model, stream: fakeStream(() => ({ text: "I can read images." }), calls) });
	try {
		const out = await promisify(execFile)(drsh, [
			"--jsonl", "--prompt=Bridge mechanics", "--plan-only", "--clarify=off", "--images=on",
			`--reports=${tempDir("drsh-reports-")}`,
		], { env: { ...isolated(), ...b.env }, timeout: 60_000 }).then(r => r.stdout, e => e.stdout as string);
		assert.equal(calls.length, 1, "only the vision probe may be sent");
		const message = calls[0].context.messages.at(-1);
		assert.ok(message?.role === "user" && Array.isArray(message.content));
		assert.ok(message.content.some(part => part.type === "image" && part.mimeType === "image/png" && part.data.length > 0));
		const events = out.trim().split("\n").map(line => JSON.parse(line));
		assert.equal(events.at(-1).status, "failed");
		assert.match(events.at(-1).detail, /vision probe/);
		assert.ok(!events.some(e => e.type === "plan"));
	} finally {
		await b.close();
	}
});

// The stand-in takes any flag: only drsh itself shows that the ones the
// extension writes are the ones it reads, and mean what the tool says.
drshTest("drsh narrows a saved-source search by the filters the extension passes", async () => {
	const reports = tempDir("drsh-reports-");
	mkdirSync(join(reports, "run-1"));
	const page = (host: string, status: string, cited: boolean) => ({ url: `https://${host}/fjord`, title: `Fjords at ${host}`, status, cited });
	const citations = [page("ice.example.com", "ok", true), page("docs.ice.example.com", "ok", false), page("snow.example.org", "degraded", true)];
	writeFileSync(
		join(reports, "run-1", "How-do-glaciers.json"),
		JSON.stringify({
			version: "1",
			question: "How do glaciers carve fjords?",
			timestamp: "2026-03-01T10:00:00Z",
			report: "Glaciers carve fjords.",
			citations,
			pages: Object.fromEntries(citations.map((c) => [c.url, "A glacier carves a fjord."])),
		}),
	);
	const env = isolated();
	const search = async (typed: string) => {
		const stdout = await exec(drsh, kbArgs(parseSearch(typed), reports), env);
		const found = readKB<SearchResult>({ stdout, stderr: "", code: 0, aborted: false }, "search");
		return found.results.map((g) => new URL(g.best.url!).host).sort();
	};
	assert.deepEqual(await search("glacier"), ["docs.ice.example.com", "ice.example.com", "snow.example.org"]);
	assert.deepEqual(await search("--domains ice.example.com glacier"), ["docs.ice.example.com", "ice.example.com"]);
	assert.deepEqual(await search("--domains docs.ice.example.com,snow.example.org glacier"), ["docs.ice.example.com", "snow.example.org"]);
	assert.deepEqual(await search("--cited glacier"), ["ice.example.com", "snow.example.org"]);
	assert.deepEqual(await search("--full-text glacier"), ["docs.ice.example.com", "ice.example.com"]);
	assert.deepEqual(await search("--domains ice.example.com --cited --full-text glacier"), ["ice.example.com"]);
});

drshTest("drsh lists and searches a single saved run with --run", async () => {
	const reports = tempDir("drsh-reports-");
	const save = (dir: string, name: string, citations: object[], pages: Record<string, string>) => {
		mkdirSync(join(reports, dir), { recursive: true });
		writeFileSync(
			join(reports, dir, name),
			JSON.stringify({
				version: "1",
				question: "How do glaciers carve fjords?",
				timestamp: "2026-03-01T10:00:00Z",
				report: "Glaciers carve fjords [1].",
				citations,
				pages,
			}),
		);
	};
	const sharedURL = "https://ice.example.com/fjord";
	// A newer run also captured sharedURL without citing it, so a global search
	// could pick another capture; --run keeps the target run's own capture.
	save(
		"run-1",
		"run-1.json",
		[
			{ url: sharedURL, title: "Fjord formation", status: "ok", cited: true },
			{ url: "https://snow.example.org/firn", title: "Firn compaction", status: "ok", cited: false },
		],
		{
			[sharedURL]: "Glaciers carve deep fjords.",
			"https://snow.example.org/firn": "Firn is granular snow.",
		},
	);
	save(
		"my run",
		"my run.json",
		[{ url: sharedURL, title: "Other fjord capture", status: "ok", cited: false }],
		{ [sharedURL]: "Unrelated note." },
	);
	const env = isolated();
	const runSearch = async (typed: string) => {
		const req = parseSearch(typed);
		const stdout = await exec(drsh, kbArgs(req, reports), env);
		const found = readKB<SearchResult>({ stdout, stderr: "", code: 0, aborted: false }, "search");
		return { found, text: searchText(found, undefined, req) };
	};
	const listed = await runSearch(`--run ${join(reports, "run-1")}`);
	assert.deepEqual(
		listed.found.results.map((g) => g.best.url),
		[sharedURL, "https://snow.example.org/firn"],
	);
	assert.match(listed.text, /^Saved sources from .*run-1 \(in citation order/);
	assert.doesNotMatch(listed.text, /partial match/);
	const cited = await runSearch(`--run ${join(reports, "run-1", "run-1.json")} --cited fjord`);
	assert.deepEqual(
		cited.found.results.map((g) => g.best.url),
		[sharedURL],
	);
	assert.match(cited.text, /Saved sources matching "fjord" in .*run-1\.json/);
	const quoted = await runSearch(`--run "${join(reports, "my run")}"`);
	assert.deepEqual(
		quoted.found.results.map((g) => g.best.title),
		["Other fjord capture"],
	);
	const showOut = await exec(drsh, kbArgs({ action: "show", id: quoted.found.results[0].best.id! }, reports), env);
	assert.match(showOut, /Other fjord capture/);

	// A run with >10 captures returns every capture (up to the 100 ceiling) when no limit is given,
	// and discloses truncation when an explicit limit cuts the listing.
	const count = 13;
	const manyCitations = Array.from({ length: count }, (_, i) => ({
		url: `https://ice.example.com/p${i + 1}`,
		title: `Glacier source ${i + 1}`,
		status: "ok",
		cited: true,
	}));
	const manyPages = Object.fromEntries(manyCitations.map((c, i) => [c.url, `Page ${i + 1} text.`]));
	save("many-sources", "many-sources.json", manyCitations, manyPages);
	const allThirteen = await runSearch(`--run ${join(reports, "many-sources")}`);
	assert.equal(allThirteen.found.results.length, count);
	assert.doesNotMatch(allThirteen.text, /limit/);
	assert.match(allThirteen.text, /13\. Glacier source 13/);

	const explicitReq = { action: "search" as const, run: join(reports, "many-sources"), limit: 5 };
	const explicitOut = await exec(drsh, kbArgs(explicitReq, reports), env);
	const explicitFound = readKB<SearchResult>({ stdout: explicitOut, stderr: "", code: 0, aborted: false }, "search");
	assert.equal(explicitFound.results.length, 5);
	assert.match(searchText(explicitFound, undefined, explicitReq), /Reached the 5-source limit; more captures may exist in this run/);
});

drshTest("research_kb latest picks a run drsh accepts", async () => {
	const { default: extension } = await import("../src/index.ts?kb-latest" as string);
	const reports = tempDir("drsh-reports-");
	const save = (dir: string, day: number, more: object = {}) => {
		mkdirSync(join(reports, dir));
		const url = `https://${dir}.example.com/fjord`;
		const run = { version: "1", question: `What of ${dir}?`, timestamp: `2026-03-0${day}T10:00:00Z`, report: "Text [1].", ...more, citations: [{ url, title: `Page of ${dir}`, status: "ok", cited: true }], pages: { [url]: "A glacier carves a fjord." } };
		writeFileSync(join(reports, dir, "r.json"), JSON.stringify(run));
	};
	const tools = new Map<string, any>();
	const nothing = () => {};
	const entries: object[] = [];
	const env: NodeJS.ProcessEnv = { ...isolated(), DRSH_BIN: drsh, DEEP_RESEARCH_PI_RUNS: reports };
	const was = { ...process.env };
	Object.assign(process.env, env);
	try {
		extension({
			getThinkingLevel: () => "high", registerTool: (t: any) => tools.set(t.name, t), on: nothing,
			registerCommand: nothing, registerMessageRenderer: nothing, appendEntry: nothing, sendMessage: nothing,
		});
		const ctx = { hasUI: false, sessionManager: { getBranch: () => entries } };
		const latest = async (more: object = {}) => (await tools.get("research_kb").execute("1", { action: "search", latest: true, ...more }, undefined, undefined, ctx)).content[0].text as string;
		await assert.rejects(latest(), /no finished run to search in/);
		await assert.rejects(latest({ reports: join(reports, "missing") }), /no finished run to search in/);
		// A failed run and the report reshaped from it, which kb list gives as
		// complete, leave nothing to pick.
		save("failed", 4, { error: "the report call failed" });
		save("replacement", 6, { reshaped_from: { run: "failed/r.json", failed: true } });
		const listed = await tools.get("research_kb").execute("1", { action: "list", state: "complete" }, undefined, undefined, ctx);
		assert.match(listed.content[0].text, /What of replacement\?/);
		await assert.rejects(latest(), /no finished run to search in/);
		save("old", 1);
		save("instant", 2, { instant: true, depth: "instant" });
		save("copy", 3, { reshaped_from: { run: "old/r.json" } });
		// Its head reads as a finished run; the search would refuse the file.
		save("cut", 5);
		const cut = join(reports, "cut", "r.json");
		writeFileSync(cut, readFileSync(cut, "utf8").slice(0, -20));
		assert.match(await latest(), /Page of instant/);
		entries.push({ type: "custom", customType: "deep-research-run", data: { question: "q", json: join(reports, "old", "r.json"), status: "complete" } });
		assert.match(await latest(), /Page of old/);
		assert.match(await latest({ query: "glacier" }), /Page of old/);
	} finally {
		for (const k of Object.keys(env)) if (!(k in was)) delete process.env[k];
		Object.assign(process.env, was);
	}
});

drshTest("drsh lists saved runs by the filters and limit the extension passes, at paths that open", async () => {
	const reports = tempDir("drsh-reports-");
	const save = (dir: string, name: string, run: object) => {
		mkdirSync(join(reports, dir));
		writeFileSync(join(reports, dir, name), JSON.stringify(run));
	};
	const done = { version: "1", report: "Glaciers carve fjords.", citations: [] };
	save("run-1", "a.json", {
		...done, question: "How do glaciers carve fjords?", timestamp: "2026-03-01T10:00:00Z",
		model: "vendor/Atlas-2", depth: "deep", confidence: "low", analysis: { conclusions: [{ statement: "All fjords are recent", blocked: "unsupported" }] },
	});
	save("run-2", "b.json", { ...done, question: "Why is ice blue?", timestamp: "2026-03-02T10:00:00Z", error: "the fact-check failed" });
	save("run-3", "c.abc1.partial.json", { version: 1, question: "What is firn?", plan: [{ title: "Snow" }] });
	const env = isolated();
	const list = async (typed: string) => {
		const stdout = await exec(drsh, kbArgs(parseList(typed)!, reports), env);
		return listText(readKB<ListResult>({ stdout, stderr: "", code: 0, aborted: false }, "list"));
	};
	const paths = (text: string) => text.split("\n").map((l) => l.trim()).filter((l) => l.endsWith(".json"));
	const all = paths(await list("list"));
	assert.deepEqual([...all].sort(), [join(reports, "run-1", "a.json"), join(reports, "run-2", "b.json"), join(reports, "run-3", "c.abc1.partial.json")]);
	assert.ok(all.every((p) => existsSync(p)));
	assert.deepEqual(paths(await list("list --state complete")), [join(reports, "run-1", "a.json")]);
	assert.deepEqual(paths(await list("list --state failed")), [join(reports, "run-2", "b.json")]);
	assert.deepEqual(paths(await list("list --state=stopped")), [join(reports, "run-3", "c.abc1.partial.json")]);
	assert.deepEqual(paths(await list('list -q "fjords glaciers" --model TLAs --mode deep --confidence low --blocked')), [join(reports, "run-1", "a.json")]);
	for (const model of ["--model Atlas", "--model=Atlas", '--model "Atlas"', '--model="Atlas"', "--model 'Atlas'", "--model='Atlas'"]) {
		assert.deepEqual(paths(await list(`list ${model}`)), [join(reports, "run-1", "a.json")], model);
	}
	assert.deepEqual(paths(await list("list --model atlas --state stopped")), []);
	assert.deepEqual(paths(await list("list --query glaciers --confidence high")), []);
	assert.deepEqual(paths(await list("list --confidence unknown --state stopped")), [join(reports, "run-3", "c.abc1.partial.json")]);
	assert.match(await list("list --limit 1"), /\(1 of 3\)[\s\S]*2 older not shown/);
});

drshTest("research_kb and /research-kb say when a list's filters match no saved run", async () => {
	const { default: extension } = await import("../src/index.ts?kb-list-filters" as string);
	const reports = tempDir("drsh-reports-");
	mkdirSync(join(reports, "run-1"));
	const file = join(reports, "run-1", "a.json");
	writeFileSync(file, JSON.stringify({ version: "1", question: "How do glaciers carve fjords?", timestamp: "2026-03-01T10:00:00Z", report: "Glaciers carve fjords.", citations: [], depth: "deep", confidence: "low" }));
	const tools = new Map<string, any>();
	const commands = new Map<string, any>();
	const sent: string[] = [];
	const nothing = () => {};
	const env: NodeJS.ProcessEnv = { ...isolated(), DRSH_BIN: drsh, DEEP_RESEARCH_PI_RUNS: reports };
	const was = { ...process.env };
	Object.assign(process.env, env);
	try {
		extension({
			getThinkingLevel: () => "high", registerTool: (t: any) => tools.set(t.name, t), on: nothing,
			registerCommand: (name: string, c: any) => commands.set(name, c), registerMessageRenderer: nothing, appendEntry: nothing,
			sendMessage: (m: { content: string }) => sent.push(m.content),
		});
		const ctx = { hasUI: false, sessionManager: { getBranch: () => [] }, ui: { notify: (text: string) => assert.fail(text) } };
		// Both entry points give the same text.
		const list = async (typed: string, params: object) => {
			const text = (await tools.get("research_kb").execute("1", { action: "list", ...params }, undefined, undefined, ctx)).content[0].text as string;
			await commands.get("research-kb").handler(typed, ctx);
			assert.equal(sent.at(-1), text);
			return text;
		};
		assert.equal(
			await list("list --query glaciers --confidence high", { query: "glaciers", confidence: "high" }),
			`No saved run under ${reports} matches the filters (query "glaciers", confidence high).`,
		);
		assert.ok((await list("list", {})).includes(file));
		rmSync(join(reports, "run-1"), { recursive: true });
		assert.equal(await list("list", {}), `No saved run under ${reports}.`);
	} finally {
		for (const k of Object.keys(env)) if (!(k in was)) delete process.env[k];
		Object.assign(process.env, was);
	}
});

// checkedRun is a finished run saved as drsh saves one, for a reshape.
function checkedRun(over: Record<string, unknown> = {}): string {
	const dir = join(tempDir("drsh-reshape-"), "ice");
	mkdirSync(dir);
	const file = join(dir, "ice.json");
	const url = "https://ice.example/fjord";
	writeFileSync(
		file,
		JSON.stringify({
			version: "1",
			question: "How do glaciers carve fjords?",
			timestamp: "2026-03-01T10:00:00Z",
			depth: "quick",
			confidence: "medium",
			replay: false,
			report_spec: { format: "detailed", words: 900 },
			report: "Glaciers carve fjords.",
			citations: [{ title: "Fjords", url, status: "ok", cited: true }],
			pages: { [url]: "A glacier carves a fjord." },
			analysis: {
				answer: "By erosion.",
				claims: [{ id: "c1", claim: "A glacier carves a fjord.", status: "supported", sources: [url] }],
				conclusions: [{ statement: "Glaciers carve fjords.", claims: ["c1"] }],
			},
			fact_check: { verdicts: [{ id: "c1", claim: "A glacier carves a fjord.", status: "supported" }] },
			...over,
		}),
	);
	return file;
}

drshTest("drsh lists the finished runs a report can be reshaped from, newest first", async () => {
	const root = tempDir("drsh-reports-");
	const save = (name: string, over: Record<string, unknown>) => {
		mkdirSync(join(root, name));
		const file = join(root, name, "run.json");
		writeFileSync(file, readFileSync(checkedRun(over)));
		return file;
	};
	const old = save("a", { title: "Glacial fjords" });
	const late = save("b", { timestamp: "2026-03-02T10:00:00Z", model: "vendor/Atlas-2" });
	save("c", { depth: "instant", instant: true });
	save("d", { error: "the report call failed" });
	const env = isolated();
	const was = { ...process.env };
	Object.assign(process.env, env);
	try {
		const found = await savedReports(drsh, root, new AbortController().signal);
		assert.deepEqual(found.paths, [late, old]);
		assert.deepEqual(found.rows.map((r) => r.replace(/^\S+ \S+ {2}/, "")), [
			"How do glaciers carve fjords? — quick · vendor/Atlas-2 · medium confidence",
			"Glacial fjords — quick · medium confidence",
		]);
		const watch = await savedReports(drsh, root, new AbortController().signal, "watch");
		assert.ok(watch.rows.includes(found.rows[0]));
		assert.ok(watch.rows.includes(found.rows[1]));
		assert.equal(found.note, "");
		assert.match((await savedReports(drsh, join(root, "missing"), new AbortController().signal)).note, /no saved report/);
	} finally {
		for (const k of Object.keys(env)) if (!(k in was)) delete process.env[k];
		Object.assign(process.env, was);
	}
});

drshTest("drsh prints a run's audit offline, with the filters the extension passes", async () => {
	const url = "https://ice.example/fjord";
	const run = checkedRun({
		citations: [
			{ title: "Fjords", url, status: "ok", cited: true },
			{ title: "Moraines", url: "https://ice.example/moraine", status: "snippet", cited: false },
		],
		analysis: {
			answer: "By erosion.",
			claims: [
				{ id: "c1", claim: "A glacier carves a fjord.", status: "supported", sources: [url] },
				{ id: "c2", claim: "Every fjord is a mile deep.", status: "insufficient", sources: [url] },
			],
			conclusions: [{ statement: "Glaciers carve fjords.", claims: ["c1"] }],
			recommendations: [{ choose: "Sound the deepest fjord", claims: ["c2"], blocked: "c2 is not supported" }],
		},
	});
	const audit = async (f: AuditFilter) => auditText(await runPlain(drsh, auditArgs(run, f), { env: isolated() as Record<string, string> }), run);
	const all = await audit({});
	for (const said of [`Fact-check audit of ${run}`, "A glacier carves a fjord.", "Every fjord is a mile deep.", "Sound the deepest fjord", "is not supported", "Fjords", "Moraines"]) {
		assert.ok(all.includes(said), `${said}\n${all}`);
	}
	assert.doesNotMatch(all, /\x1b/);
	assert.match(await audit({ claims: "unconfirmed" }), /CLAIMS \(1 of 2\)/);
	assert.match(await audit({ sources: "unread" }), /SOURCES \(1 of 2\)/);
	for (const claims of auditClaims) for (const sources of auditSources) await audit({ claims, sources });
	const gone = join(tempDir("drsh-audit-"), "gone.json");
	const missing = await runPlain(drsh, auditArgs(gone, {}), { env: isolated() as Record<string, string> });
	assert.throws(() => auditText(missing, gone), /^Error: drsh audit: .*gone\.json/);
});

// The whole of research_reshape on a real drsh: the flags it passes are ones
// drsh reads, the files it names are there, and Pi's model wrote them.
drshTest("research_reshape writes a run's report again on the bridge, in one call", async () => {
	const { default: extension } = await import("../src/index.ts?reshape" as string);
	const tools = new Map<string, any>();
	const handlers = new Map<string, any>();
	const nothing = () => {};
	const env = { ...isolated(), DRSH_BIN: drsh };
	const was = { ...process.env };
	Object.assign(process.env, env);
	try {
		extension({
			getThinkingLevel: () => "high",
			registerTool: (t: any) => tools.set(t.name, t),
			on: (name: string, h: any) => handlers.set(name, h),
			registerCommand: nothing, registerMessageRenderer: nothing, appendEntry: nothing, sendMessage: nothing,
		});
		const calls: Call[] = [];
		const ctx = {
			hasUI: false,
			model,
			ui: { notify: nothing, setStatus: nothing, setWidget: nothing },
			sessionManager: { getBranch: () => [] },
			modelRegistry: { hasConfiguredAuth: () => true, streamSimple: fakeStream(() => ({ text: "Glaciers carve fjords by erosion [1](https://ice.example/fjord)." }), calls) },
		};
		await handlers.get("session_start")({}, ctx);
		const reshape = (p: object) => tools.get("research_reshape").execute("1", p, undefined, undefined, ctx);

		const run = checkedRun();
		const before = readFileSync(run, "utf8");
		const r = await reshape({ run, format: "brief", pages: 2, tables: "none", effort: "low" });
		assert.equal(r.isError, false, r.content[0].text);
		assert.equal(calls.length, 1, "one model call");
		assert.equal(calls[0].options?.reasoning, "low", "explicit effort overrides the session");
		assert.equal(r.usage.totalTokens, 120, "Pi counts it");
		const artifacts: string[] = r.details.outcome.artifacts;
		assert.deepEqual(artifacts.map((p) => p.split(".").at(-1)).sort(), ["json", "md", "pdf"]);
		for (const p of artifacts) assert.ok(existsSync(p) && p !== run, p);
		const saved = JSON.parse(readFileSync(artifacts.find((p) => p.endsWith(".json"))!, "utf8"));
		assert.deepEqual(saved.report_spec, { format: "brief", tables: "none", pages: 2 }, "pages replaced the run's words");
		assert.equal(saved.reshaped_from.run, "ice/ice.json");
		assert.equal(readFileSync(run, "utf8"), before, "the run is unchanged");
		assert.match(r.content[0].text, /by erosion/);

		// A model that cannot stop thinking: the agent is told what it ran at.
		assert.doesNotMatch(r.content[0].text, /always thinks/);
		const forced = await tools.get("research_reshape").execute("1", { run, effort: "none" }, undefined, undefined, { ...ctx, model: { ...model, thinkingLevelMap: { off: null, minimal: null } } });
		assert.equal(calls.pop()?.options?.reasoning, "low");
		const note = "effort none asks for low: testprov/test-model always thinks";
		assert.ok(forced.content[0].text.startsWith(`Tell the user about the model's thinking: ${note}.\n\n`), forced.content[0].text);
		assert.equal(forced.details.effortNote, note);
		// The brief report is the session's last again, for the next step.
		await reshape({ run, format: "brief", pages: 2, tables: "none", effort: "low" });
		calls.pop();

		// Nothing given keeps the run's own shape. Its report is now the last.
		const again = await reshape({ words: 300 });
		assert.equal(calls[1].options?.reasoning, "high", "default effort inherits the Pi session");
		const last = JSON.parse(readFileSync(again.details.outcome.artifacts.find((p: string) => p.endsWith(".json")), "utf8"));
		assert.deepEqual(last.report_spec, { format: "brief", tables: "none", words: 300 });

		// drsh's reason, with no call made.
		calls.length = 0;
		for (const [over, why] of [[{ depth: "instant", instant: true }, /an instant run has no checked findings/], [{ analysis: null }, /this run has no analysis/]] as const) {
			const no = await reshape({ run: checkedRun(over) });
			assert.equal(no.isError, true, no.content[0].text);
			assert.match(no.content[0].text, why);
			assert.equal(no.details.outcome.status, "failed");
		}
		assert.equal(calls.length, 0);
	} finally {
		for (const k of Object.keys(env)) if (!(k in was)) delete process.env[k];
		Object.assign(process.env, was);
	}
});
