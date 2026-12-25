import assert from "node:assert/strict";
import { test } from "node:test";
import { clip, maxAnswerChars, newRunArgs, planRunArgs, refineArgs, resumeArgs } from "../src/args.ts";
import { settings } from "./helpers.ts";

const s = settings();
const run = { question: "-x vs y", values: { topics: "2", "follow-ups": "off" }, domains: ["go.dev"] };

test("each stage's command line", () => {
	const clarify = newRunArgs(s, run, "/r", "clarify");
	assert.deepEqual(clarify, ["--jsonl", "--reports=/r", "--prompt=-x vs y", "--topics=2", "--no-follow-ups=true", "--domains=go.dev", "--clarify-only"]);
	const answers = { questions: [], answers: [{ question: "Which?", answer: "web" }] };
	const plan = newRunArgs(s, { ...run, answers }, "/r", "plan");
	assert.ok(plan.includes("--plan-only"));
	assert.ok(plan.includes(`--answers=${JSON.stringify(answers)}`));
	const full = newRunArgs(s, { ...run, trace: true }, "/r", "run");
	assert.ok(full.includes("--trace") && !full.includes("--plan-only") && !full.includes("--clarify-only"));
});

test("a plan or a checkpoint carries its own settings", () => {
	assert.deepEqual(planRunArgs("/r/plan.json", "/r"), ["--jsonl", "--reports=/r", "--plan=/r/plan.json"]);
	assert.deepEqual(resumeArgs("/r/x.partial.json", "/r"), ["--jsonl", "--reports=/r", "--resume=/r/x.partial.json"]);
});

// drsh keeps a cap on no plan and no checkpoint: a step not given it ran
// uncapped.
test("the spending caps go to every step", () => {
	const caps = { max_tokens: 40000, max_cost_usd: 0.5 };
	const want = ["--max-tokens=40000", "--max-cost-usd=0.5"];
	const given = (args: string[]) => args.filter((a) => a.startsWith("--max-"));
	for (const stage of ["clarify", "plan", "run"] as const) {
		assert.deepEqual(given(newRunArgs(s, { ...run, caps }, "/r", stage)), want, stage);
	}
	assert.deepEqual(given(planRunArgs("/r/plan.json", "/r", false, caps)), want);
	assert.deepEqual(given(refineArgs("/r/plan.json", "/r", "more", caps)), want);
	assert.deepEqual(given(resumeArgs("/r/x.partial.json", "/r", caps)), want);
	// 0 keeps the configured cap, as no flag does.
	assert.deepEqual(given(newRunArgs(s, { ...run, caps: { max_tokens: 0 } }, "/r", "run")), []);
});

test("a setting drsh does not know is refused, not dropped", () => {
	assert.throws(() => newRunArgs(s, { question: "q", values: { colour: "red" } }, "/r", "run"), /unknown setting/);
});

// A typed answer over drsh's bound failed the next stage after every
// question was answered; it is cut, as the terminal cuts one.
test("a typed answer is cut to drsh's bound, by characters", () => {
	assert.equal(clip("  web  "), "web");
	const long = "é".repeat(maxAnswerChars + 20);
	assert.equal([...clip(long)].length, maxAnswerChars);
});

// The pages to revisit go to the plan and the run, never to the questions,
// which drsh refuses them with.
test("revisit goes to the plan and the run, with where to look the IDs up", () => {
	const run = { question: "q", values: {}, revisit: ["a1.x", "a1.y"], kb: "/runs" };
	assert.ok(!newRunArgs([], run, "/r", "clarify").some((a) => a.startsWith("--revisit") || a.startsWith("--kb")));
	for (const stage of ["plan", "run"] as const) {
		const args = newRunArgs([], run, "/r", stage);
		assert.deepEqual(args.filter((a) => a.startsWith("--revisit") || a.startsWith("--kb")), ["--revisit=a1.x", "--revisit=a1.y", "--kb=/runs"]);
	}
});
