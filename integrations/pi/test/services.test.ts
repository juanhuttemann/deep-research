import assert from "node:assert/strict";
import test from "node:test";
import { guideURL, hasSearchOnly, parseVersion, setupPrompt } from "../src/services.ts";

test("parseVersion reads a release, and nothing from a build of the tree", () => {
	assert.equal(parseVersion("drsh version 0.42.0\n"), "0.42.0");
	assert.equal(parseVersion("drsh version v0.41.1"), "0.41.1");
	assert.equal(parseVersion("drsh version dev"), undefined);
	assert.equal(parseVersion("drsh version v0.42.0-3-gabc1234-dirty"), undefined);
	assert.equal(parseVersion("something else"), undefined);
});

test("the guide is the installed release's, main for a build of the tree", () => {
	assert.match(guideURL("0.42.0"), /\/blob\/v0\.42\.0\/docs\/services\.md$/);
	assert.match(guideURL(undefined), /\/blob\/main\/docs\/services\.md$/);
});

// A build of any checkout prints no release, an older one's included.
test("doctor --only search is taken to be there from release 0.42.0 only", () => {
	assert.equal(hasSearchOnly("0.41.9"), false);
	assert.equal(hasSearchOnly("0.42.0"), true);
	assert.equal(hasSearchOnly("1.0.0"), true);
	assert.equal(hasSearchOnly(undefined), false);
});

// The full doctor failed on drsh's own model key, which a run from Pi does
// not use; an agent read Pi's auth.json into the conversation for one.
test("the setup asks for the search check alone, and keeps the agent off credentials", () => {
	const p = setupPrompt("/x/drsh", { version: "0.42.0", searchOnly: true, piModel: true }, "Then go on.");
	assert.match(p, /`\/x\/drsh setup search --engine searxng --url <its address>`/);
	assert.match(p, /`\/x\/drsh doctor --only search`: it must print `✓ search` with that SearXNG's address/);
	assert.match(p, /Runs here use Pi's model.*no API key or model of its own/);
	assert.match(p, /Do not read, print or copy credentials \(Pi's auth\.json/);
	assert.match(p, /getent group docker.*sg docker -c/);
	assert.match(p, /Ask me before anything that needs sudo/);
	assert.ok(p.endsWith("Then go on."), p);
});

test("an older drsh gets the full doctor, read for its search line", () => {
	const p = setupPrompt("/x/drsh", { version: "0.41.0", searchOnly: false, piModel: true });
	assert.match(p, /`\/x\/drsh doctor`, whose search line is the one this setup is for/);
	assert.doesNotMatch(p, /--only/);
	assert.match(p, /blob\/v0\.41\.0\//);
});

// With drsh's own model chosen (/research-model), its key is the user's
// to set: the prompt does not say drsh needs none.
test("runs on drsh's own model are not told drsh needs no key", () => {
	const p = setupPrompt("/x/drsh", { searchOnly: true, piModel: false });
	assert.doesNotMatch(p, /Pi's model/);
	assert.match(p, /Do not read, print or copy credentials/);
});
