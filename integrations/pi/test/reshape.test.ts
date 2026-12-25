import assert from "node:assert/strict";
import { mkdirSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { test } from "node:test";
import { completions } from "../src/settings.ts";
import { checkShape, parseReshapeArgs, reshapeArgs, reshapeSettings, runShape, shapeChanges, withShape } from "../src/reshape.ts";
import { settings, tempDir } from "./helpers.ts";

const shape = reshapeSettings(settings());

test("a reshape takes the shape settings and the effort, in drsh's order", () => {
	assert.deepEqual(shape.map((s) => s.key), ["format", "words", "pages", "tables", "effort"]);
	// A drsh without a length in pages does not offer it.
	assert.deepEqual(reshapeSettings(settings().filter((s) => s.key !== "pages")).map((s) => s.key), ["format", "words", "tables", "effort"]);
});

test("the command line holds only what was given, and the run after --", () => {
	assert.deepEqual(reshapeArgs(shape, "/r/run.json", {}), ["reshape", "--jsonl", "--", "/r/run.json"]);
	assert.deepEqual(reshapeArgs(shape, "-r.json", { tables: "none", format: "brief", words: "450", effort: "high" }), [
		"reshape", "--jsonl", "--format=brief", "--words=450", "--tables=none", "--effort=high", "--", "-r.json",
	]);
});

test("/research-reshape reads its flags around a path that may hold spaces", () => {
	const parse = (s: string) => parseReshapeArgs(shape, s);
	assert.deepEqual(parse(""), { values: {}, run: undefined });
	assert.deepEqual(parse("--format brief --words=400"), { values: { format: "brief", words: "400" }, run: undefined });
	assert.deepEqual(parse("/my runs/a.json --pages 10"), { values: { pages: "10" }, run: "/my runs/a.json" });
	assert.deepEqual(parse('--tables none "/my runs/a.json" --effort low'), { values: { tables: "none", effort: "low" }, run: "/my runs/a.json" });
	assert.deepEqual(parse("--words auto --pages 5"), { values: { words: "0", pages: "5" }, run: undefined });
	assert.throws(() => parse("--words 300 --pages 5"), /one length asked two ways/);
	assert.throws(() => parse("--mode deep"), /unknown option --mode.*Usage: \/research-reshape/);
	assert.throws(() => parse("--format"), /--format needs a value/);
	assert.throws(() => parse("--format --words 300"), /format: "--words" is not one of/);
	assert.throws(() => parse("--pages 21"), /must be between 0 and 20/);
	assert.doesNotThrow(() => checkShape({ words: "0", pages: "5" }));
});

test("its completions leave out a run's sites and caps", () => {
	assert.deepEqual(completions(shape, "--", false).map((c) => c.label), ["--format", "--words", "--pages", "--tables", "--effort"]);
});

test("the picker starts on the run's shape and passes on only what changed", async () => {
	const dir = tempDir("pi-dr-shape-");
	mkdirSync(dir, { recursive: true });
	const file = join(dir, "run.json");
	const saved = (o: object) => writeFileSync(file, JSON.stringify({ depth: "quick", analysis: {}, pages: { u: "t" }, ...o }));
	saved({ report_spec: { format: "brief", pages: 10 } });
	const own = await runShape(shape, file);
	assert.deepEqual(own, { format: "brief", words: "0", pages: "10", tables: "auto" });
	const words = shape.find((s) => s.key === "words")!;
	assert.deepEqual(shapeChanges(own!, withShape(own!, words, "300")), { words: "300", pages: "0" });
	assert.deepEqual(shapeChanges(own!, withShape(own!, words, "0")), {});
	// Runs drsh refuses, and no run at all: nothing to pick.
	for (const o of [{ instant: true }, { analysis: null }, { pages: {} }]) {
		saved(o);
		assert.equal(await runShape(shape, file), undefined, JSON.stringify(o));
	}
	assert.equal(await runShape(shape, join(dir, "gone.json")), undefined);
});
