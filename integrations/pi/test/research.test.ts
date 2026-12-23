import assert from "node:assert/strict";
import { existsSync, mkdirSync, readFileSync, symlinkSync, utimesSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { progressLines, type ResearchDetails } from "../src/render.ts";
import { research, stoppedRows, stoppedRuns, type Hooks, type Request } from "../src/research.ts";
import { runJsonl } from "../src/runner.ts";
import { fakeDrsh, plain, settings, tempDir } from "./helpers.ts";

function call(req: Request, hooks: Partial<Hooks>, env: Record<string, string> = {}, signal?: AbortSignal) {
	const reports = tempDir("pi-dr-");
	const log = join(reports, "args.log");
	const updates: ResearchDetails[] = [];
	const run = research({
		bin: fakeDrsh,
		settings: settings(),
		env: { ...env, FAKE_LOG: log },
		signal,
		reports,
		model: "testprov/test-model",
		req,
		hooks: { update: (d) => updates.push(structuredClone(d)), ...hooks },
	});
	const argv = () =>
		existsSync(log)
			? readFileSync(log, "utf8")
					.trim()
					.split("\n")
					.map((l) => JSON.parse(l) as string[])
			: [];
	return { run, argv, updates, reports };
}

const ask = { kind: "new" as const, run: { question: "Is Go faster?", values: { topics: "2" } }, review: false };
type NewRequest = Extract<Request, { kind: "new" }>;
const fresh = (): NewRequest => structuredClone(ask);

test("with no one to ask, the questions go back to the model and nothing is searched", async () => {
	const c = call(fresh(), {});
	const r = await c.run;
	assert.equal(r.isError, false);
	assert.match(r.text, /Which workload\? \(for example: web servers \/ CLI tools\)/);
	assert.match(r.text, /answers set to/);
	assert.deepEqual(c.argv().map((a) => a.includes("--clarify-only")), [true], "only the clarify stage ran");	// Pi redraws a finished call from its details: a clock left there spun.
	assert.equal(r.details.started, undefined, "the handed-back questions kept a running clock");
});

// The first two calls of a run said nothing until they were done. The clock
// in the view is the stage's, in its header: the call's own is left out, as
// in every phase.
test("the questions and the plan show the model's progress while they are made", async () => {
	const c = call({ ...fresh(), review: true }, { ask: async () => [], review: async () => "stop" });
	await c.run;
	const shown = (stage: string) =>
		new Set(c.updates.filter((d) => d.stage === stage && d.started).map((d) => progressLines(d, plain, d.started! + 12_000).slice(0, 2).join("\n")));
	for (const [stage, label, count] of [
		["clarify", "checking the question", "1 question so far"],
		["plan", "planning", "1 sub-topic so far"],
	]) {
		const views = [...shown(stage)];
		for (const now of ["waiting for the model to start (0s)", "thinking", count]) {
			assert.ok(views.some((v) => / · 0:12\n/.test(v) && v.endsWith(`  ${label} — ${now}`)), `${stage} never showed ${now}: ${JSON.stringify(views)}`);
		}
	}
});

test("answers asked in Pi reach the run, and the run's report comes back", async () => {
	const c = call(fresh(), { ask: async (qs) => qs.map((q) => ({ question: q.text, answer: "web servers" })) });
	const r = await c.run;
	assert.equal(r.isError, false);
	assert.equal(r.details.outcome?.status, "complete");
	assert.match(r.text, /Confidence: medium/);
	assert.match(r.text, /Rust is faster \[1\]/);
	const runArgs = c.argv()[1];
	assert.ok(runArgs.some((a) => a.startsWith("--answers=") && a.includes("web servers")));
	// The questions' cost goes back with the answers, for the run to count.
	const sent = JSON.parse(runArgs.find((a) => a.startsWith("--answers="))!.slice("--answers=".length));
	assert.deepEqual([sent.cost?.model_calls, sent.cost?.input_tokens], [1, 900]);
	assert.ok(runArgs.includes("--topics=2"));
	assert.equal(r.record?.json, join(c.reports, "run", "run.json"));
	assert.ok(c.updates.some((d) => d.state?.subagents.length === 2), "progress reached the view");
});

test("a reviewed plan is what runs", async () => {
	const c = call(
		{ ...fresh(), review: true },
		{
			ask: async () => [],
			review: async (plan) => ({ ...(plan as object), sub_topics: [{ id: "1", name: "Edited" }] }),
		},
		{ FAKE_QUESTIONS: "none" },
	);
	const r = await c.run;
	assert.equal(r.details.outcome?.status, "complete");
	const last = c.argv().at(-1) ?? [];
	const planArg = last.find((a) => a.startsWith("--plan="));
	assert.ok(planArg, `the run took the plan file: ${last}`);
	assert.match(readFileSync(planArg.slice("--plan=".length), "utf8"), /Edited/);
	assert.ok(!last.some((a) => a.startsWith("--prompt=")), "a plan carries its question");
	// A clear question asks nothing, but its check was paid for: the plan
	// step is handed its cost with no answers, so the plan carries it on.
	const planned = c.argv().find((a) => a.includes("--plan-only")) ?? [];
	const sent = planned.find((a) => a.startsWith("--answers="));
	assert.ok(sent, `the plan step got no answers: ${planned}`);
	assert.deepEqual(JSON.parse(sent.slice("--answers=".length)), { questions: [], answers: [], cost: JSON.parse(readFileSync(new URL("./fixtures/clarify-none.jsonl", import.meta.url), "utf8").split("\n")[0]).cost });
});

// Stopped at the step into the run, before drsh's first checkpoint, a run
// whose plan had been approved and edited recorded neither a checkpoint nor
// a request: /research-resume said nothing was left, and the edits were
// only in plan.json.
test("a run stopped before its first checkpoint keeps the approved plan to run again", async () => {
	const abort = new AbortController();
	const edited = (plan: unknown) => ({ ...(plan as object), sub_topics: [{ id: "1", name: "Edited" }] });
	const c = call(
		{ ...fresh(), review: true },
		{ ask: async () => [], review: async (plan) => edited(plan), update: (d) => void (d.stage === "run" && abort.abort()) },
		{ FAKE_QUESTIONS: "none" },
		abort.signal,
	);
	const r = await c.run;
	assert.equal(r.details.outcome?.status, "cancelled");
	assert.equal(r.record?.checkpoint, undefined);
	const request = r.record?.request;
	assert.deepEqual((request?.plan as { sub_topics?: unknown })?.sub_topics, [{ id: "1", name: "Edited" }], JSON.stringify(r.record));
	// Run again, it is run as approved: no questions, no plan, no review.
	const again = call({ kind: "new", run: request!, review: true }, {
		ask: async () => assert.fail("asked again"),
		review: async () => assert.fail("reviewed again"),
	});
	assert.equal((await again.run).details.outcome?.status, "complete");
	const argv = again.argv();
	assert.equal(argv.length, 1, JSON.stringify(argv));
	const planArg = argv[0].find((a) => a.startsWith("--plan="));
	assert.ok(planArg, JSON.stringify(argv[0]));
	assert.match(readFileSync(planArg.slice("--plan=".length), "utf8"), /Edited/);
});

// A run drsh finished whose report was not written is a failure, but one
// that searched to the end: run again, it would search it all again.
test("a finished run whose report was not written is not offered to run again", async () => {
	const r = await call(fresh(), { ask: async () => [] }, { FAKE_QUESTIONS: "none", FAKE_NO_REPORT: "1" }).run;
	assert.equal(r.details.outcome?.status, "failed");
	assert.equal(r.record?.request, undefined, JSON.stringify(r.record));
});

// An instant plan was offered for editing, and drsh rebuilt it from the
// question: the edit the user approved did nothing.
test("an instant plan is not offered for review", async () => {
	const c = call({ ...fresh(), review: true }, { ask: async () => [], review: async () => assert.fail("an instant plan was reviewed") }, {
		FAKE_QUESTIONS: "none",
		FAKE_INSTANT: "1",
	});
	assert.equal((await c.run).details.outcome?.status, "complete");
	const last = c.argv().at(-1) ?? [];
	const planArg = last.find((a) => a.startsWith("--plan="));
	assert.ok(planArg, JSON.stringify(last));
	assert.equal(JSON.parse(readFileSync(planArg.slice("--plan=".length), "utf8")).instant, true, "not the plan drsh made");
});

test("dismissing the questions or the plan stops before anything is spent", async () => {
	const q = await call(fresh(), { ask: async () => "stop" }).run;
	assert.equal(q.details.outcome?.status, "cancelled");
	const p = call({ ...fresh(), review: true }, { ask: async () => [], review: async () => "stop" }, { FAKE_QUESTIONS: "none" });
	assert.equal((await p.run).details.outcome?.status, "cancelled");
	assert.equal(p.argv().filter((a) => !a.includes("--clarify-only") && !a.includes("--plan-only")).length, 0);
});

test("Esc ends the run as a cancellation with a checkpoint to resume", async () => {
	const abort = new AbortController();
	const c = call(fresh(), { ask: async () => [] }, { FAKE_QUESTIONS: "none", FAKE_HANG: "1" }, abort.signal);
	setTimeout(() => abort.abort(), 300);
	const r = await c.run;
	assert.equal(r.details.outcome?.status, "cancelled");
	assert.match(r.text, /Checkpoint: .*run\.abc\.partial\.json/);
	assert.equal(r.isError, false);
});

// stopOnPhase is the hooks of a run stopped (Esc) once it reports its first
// phase, which the fake writes after its checkpoint: no guess at timing.
function stopOnPhase(abort: AbortController): Partial<Hooks> {
	return {
		ask: async () => [],
		update: (d) => {
			if (d.state?.phase) abort.abort();
		},
	};
}

// On Windows a stopped child is killed outright, so drsh never writes the
// done line that names its checkpoint, and Esc left nothing to resume.
test("a run stopped with no done line still offers the checkpoint it saved", async () => {
	const abort = new AbortController();
	const c = call(fresh(), stopOnPhase(abort), { FAKE_QUESTIONS: "none", FAKE_HANG: "kill" }, abort.signal);
	const r = await c.run;
	assert.equal(r.details.outcome?.status, "cancelled");
	assert.equal(r.isError, false);
	const cp = join(c.reports, "run.def.partial.json");
	assert.equal(r.details.outcome?.checkpoint, cp);
	assert.equal(r.record?.checkpoint, cp);
	assert.match(r.text, /Checkpoint: .*run\.def\.partial\.json.*resume/);
});

test("a resumed run stopped with no done line offers the checkpoint it resumed", async () => {
	const dir = tempDir("pi-dr-cp-");
	const cp = join(dir, "old.abc.partial.json");
	writeFileSync(cp, JSON.stringify({ question: "q", plan: [{ name: "Benchmarks" }] }));
	const abort = new AbortController();
	const c = call({ kind: "resume", checkpoint: cp }, stopOnPhase(abort), { FAKE_HANG: "kill" }, abort.signal);
	const r = await c.run;
	assert.equal(r.details.outcome?.status, "cancelled");
	assert.equal(r.details.outcome?.checkpoint, cp);
});

test("a checkpoint cut off mid-write, or with no plan, is not offered", async () => {
	for (const hang of ["torn", "empty"]) {
		const abort = new AbortController();
		const c = call(fresh(), stopOnPhase(abort), { FAKE_QUESTIONS: "none", FAKE_HANG: hang }, abort.signal);
		const r = await c.run;
		assert.equal(r.details.outcome?.status, "cancelled", hang);
		assert.equal(r.details.outcome?.checkpoint, undefined, hang);
		assert.doesNotMatch(r.text, /Checkpoint:/, hang);
	}
});

test("a run killed with no done line is a failure that says so", async () => {
	const r = await call(fresh(), { ask: async () => [] }, { FAKE_QUESTIONS: "none", FAKE_RUN: "killed" }).run;
	assert.equal(r.isError, true);
	assert.match(r.text, /without a done line.*panic: something broke/s);
});

test("an incomplete run keeps its report, reason and checkpoint", async () => {
	const r = await call(fresh(), { ask: async () => [] }, { FAKE_QUESTIONS: "none", FAKE_RUN: "incomplete.jsonl" }).run;
	assert.equal(r.isError, false);
	assert.match(r.text, /incomplete; say so/);
	assert.match(r.text, /about ten minutes/);
	assert.match(r.text, /Rust is faster/);
});

// drsh saves the answers of a run whose plan step failed and names the file
// in the done event: the run is still a failure, with drsh's reason.
test("a run whose plan was refused after the answers fails with drsh's reason", async () => {
	const r = await call(fresh(), { ask: async () => [] }, { FAKE_QUESTIONS: "none", FAKE_RUN: "unplanned.jsonl" }).run;
	assert.equal(r.details.outcome?.status, "failed");
	assert.match(r.text, /spending cap reached/);
});

test("resume runs the checkpoint alone", async () => {
	const c = call({ kind: "resume", checkpoint: "/r/x.partial.json" }, {});
	await c.run;
	const [only] = c.argv();
	assert.ok(only.includes("--resume=/r/x.partial.json"));
	assert.ok(!only.some((a) => a.startsWith("--prompt=")));
});

test("the runner does not start a run already cancelled", async () => {
	const abort = new AbortController();
	abort.abort();
	const r = await runJsonl(fakeDrsh, [], { signal: abort.signal });
	assert.equal(r.aborted, true);
	assert.equal(r.done, undefined);
});

// The view kept a running clock while the user answered the questions or
// reviewed the plan, as if the model were still working.
test("while the user answers or reviews, the view's clock is stopped, and each stage restarts it", async () => {
	let c: ReturnType<typeof call>;
	const seen: Array<[string, number | undefined]> = [];
	const last = () => c.updates.at(-1)!;
	c = call(
		{ ...fresh(), review: true },
		{
			ask: async (qs) => {
				seen.push(["ask", last().started]);
				return qs.map((q) => ({ question: q.text, answer: "web servers" }));
			},
			review: async (plan) => {
				seen.push(["review", last().started]);
				return plan;
			},
		},
	);
	await c.run;
	assert.deepEqual(seen, [
		["ask", undefined],
		["review", undefined],
	]);
	const started = (stage: string) => c.updates.find((u) => u.stage === stage && u.started !== undefined)?.started;
	for (const stage of ["clarify", "plan", "run"]) assert.ok(started(stage), `the ${stage} stage had no clock`);
});

// A resumed run was named by its checkpoint's path: its card read "deep
// research resume" and a path it wrapped, and the run was recorded as
// "resume …" where /research-resume and research_ask list it.
test("a resumed run goes by its checkpoint's question", async () => {
	const dir = tempDir("pi-dr-title-");
	const cp = join(dir, "old.abc.partial.json");
	writeFileSync(cp, JSON.stringify({ question: "How do work-stealing schedulers balance tasks?", plan: [{ name: "Queues" }] }));
	const r = await call({ kind: "resume", checkpoint: cp }, {}).run;
	assert.equal(r.details.question, "How do work-stealing schedulers balance tasks?");
	assert.equal(r.record?.question, "How do work-stealing schedulers balance tasks?");
	// One it cannot read is still named, by its path.
	const lost = await call({ kind: "resume", checkpoint: "/r/gone.partial.json" }, {}).run;
	assert.equal(lost.details.question, "resume /r/gone.partial.json");
});

test("a plan refined at its review runs as changed; a change that fails leaves it as it was", async () => {
	for (const [mode, want] of [[undefined, undefined], ["fail", /gave no changed plan/], ["old", /drsh update/]] as const) {
		let failed: string | undefined;
		const c = call(
			{ ...fresh(), review: true },
			{
				ask: async () => [],
				review: async (plan, refine) => {
					const r = await refine(plan, "Memory use");
					if ("failed" in r) failed = r.failed;
					return "plan" in r ? r.plan : (r.kept ?? plan);
				},
			},
			{ FAKE_QUESTIONS: "none", ...(mode ? { FAKE_REFINE: mode } : {}) },
		);
		const r = await c.run;
		assert.equal(r.details.outcome?.status, "complete");
		if (want) assert.match(failed ?? "", want);
		else assert.equal(failed, undefined);
		const ran = JSON.parse(readFileSync(join(c.reports, "plan.json"), "utf8"));
		assert.deepEqual(ran.sub_topics.map((t: { name: string }) => t.name), want ? ["Benchmarks"] : ["Benchmarks", "Memory use"]);
		// A change that failed after its call was billed: the plan that runs
		// carries what it took.
		if (mode === "fail") assert.equal(ran.cost?.model_calls, 3, JSON.stringify(ran));
		assert.ok(c.argv().some((a) => a.includes("--refine=Memory use")));
	}
});

// Only the session's last run could be resumed: a checkpoint left by another
// session, or before a newer run, had to be found by hand.
test("stopped runs are found in the runs folder, newest first, bad files passed over", async () => {
	const root = tempDir("pi-dr-stopped-");
	const plan = [{ name: "Benchmarks" }];
	const save = (dir: string, name: string, body: string, at: number) => {
		mkdirSync(join(root, dir), { recursive: true });
		const path = join(root, dir, name);
		writeFileSync(path, body);
		utimesSync(path, at, at);
		return path;
	};
	const old = save("a", "a.1.partial.json", JSON.stringify({ question: "older", plan }), 1000);
	const late = save("b", "b.1.partial.json", JSON.stringify({ question: "newer", plan }), 2000);
	// The lock file drsh leaves beside a stopped run does not hide it.
	save("b", ".b.1.partial.json.lock", "", 2000);
	save("c", "torn.partial.json", '{"question": "to', 3000);
	save("c", "noplan.partial.json", JSON.stringify({ question: "q", plan: [] }), 3000);
	save("c", "noquestion.partial.json", JSON.stringify({ plan }), 3000);
	save("c", "null.partial.json", "null", 3000);
	save("c", "run.json", JSON.stringify({ question: "finished", plan }), 3000);
	save("d/deeper", "x.partial.json", JSON.stringify({ question: "too deep", plan }), 3000);
	save(".", "root.partial.json", JSON.stringify({ question: "not in a folder", plan }), 3000);
	mkdirSync(join(root, "c", "folder.partial.json"));
	if (process.platform !== "win32") symlinkSync(old, join(root, "c", "link.partial.json"));
	assert.deepEqual(await stoppedRuns(root), [
		{ path: late, question: "newer", saved: 2_000_000 },
		{ path: old, question: "older", saved: 1_000_000 },
	]);
	assert.deepEqual(await stoppedRuns(join(root, "missing")), []);
	assert.deepEqual(await stoppedRuns(root, AbortSignal.abort()), []);
});

test("a stopped run's row is its local time and question on one line, no two alike", () => {
	const saved = new Date(2026, 0, 2, 3, 4).getTime();
	const run = (question: string) => ({ path: "p", question, saved });
	assert.deepEqual(stoppedRows([run("Is Go\n\x1b faster?"), run("Is Go faster?"), run("Is Rust?")]), [
		"2026-01-02 03:04  Is Go faster?",
		"2026-01-02 03:04 (2)  Is Go faster?",
		"2026-01-02 03:04  Is Rust?",
	]);
});
