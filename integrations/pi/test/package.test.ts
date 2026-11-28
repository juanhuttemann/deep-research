import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { test } from "node:test";

// Pi's "Extension Updates" notice reads the installed package's
// CHANGELOG.md and shows the sections whose `## [x.y.z]` heading is newer
// than the version it last recorded. The package once shipped none, and
// Pi said nothing about any of its releases. Pi does not export its
// parser, so this uses the heading pattern from its utils/changelog.js.
const root = new URL("../", import.meta.url);
const pkg = JSON.parse(readFileSync(new URL("package.json", root), "utf8"));
const versionHeading = /^##\s+\[?(\d+)\.(\d+)\.(\d+)\]?/;

test("the published package includes its changelog", () => {
	assert.ok(pkg.files.includes("CHANGELOG.md"), `files: ${pkg.files.join(", ")}`);
});

test("the changelog's newest section is the package's version, in a heading Pi parses", () => {
	const changelog = readFileSync(new URL("CHANGELOG.md", root), "utf8");
	const first = changelog.split("\n").find((line) => versionHeading.test(line));
	assert.ok(first, "no `## [x.y.z]` heading in CHANGELOG.md");
	const [, major, minor, patch] = first.match(versionHeading) ?? [];
	assert.equal(`${major}.${minor}.${patch}`, pkg.version, `newest heading: ${first}`);
});
