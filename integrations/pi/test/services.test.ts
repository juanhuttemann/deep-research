import assert from "node:assert/strict";
import test from "node:test";
import { doctorText, guideURL, hasSearchOnly, parseVersion, refusedEngines, searchProblem, setupPrompt, withoutURLSecrets } from "../src/services.ts";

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

// Where LiteParse is not set up, drsh doctor's pdf line names another reader,
// and up to 0.71.0 there was none: the agent, asked whether it was, took no
// answer from that. A doctor that stopped before the readers says nothing of
// it either way.
test("the agent's check says when LiteParse is not set up, only where the doctor got that far", () => {
	const unset = doctorText("✓ model\n✓ search\n✓ scraper  direct", "0.70.0");
	assert.match(unset, /LiteParse is not set up \(liteparse_path is unset\)/);
	assert.match(unset, /blob\/v0\.70\.0\/docs\/services\.md/);
	assert.match(unset, /Do not inspect the drsh binary.*auth\.json/);
	for (const line of ["the built-in reader reads text PDFs; for better tables, LiteParse (optional): https://x.example/services.md#liteparse", "firecrawl reads PDFs"]) {
		assert.match(doctorText(`✓ scraper  direct\n✓ pdf      ${line}`), /LiteParse is not set up/);
	}
	const broken = doctorText("✗ scraper  search setting: scraper exa: no API key: set EXA_API_KEY\n✓ pdf      PDFs cannot be read until the scraper is fixed (see the scraper line)");
	assert.match(broken, /LiteParse is not set up/);
	assert.doesNotMatch(broken, /PDFs are read/, "contradicts the pdf line");
	for (const mark of ["✓", "✗"]) assert.doesNotMatch(doctorText(`✓ scraper  direct\n${mark} pdf      liteparse`), /not set up/);
	assert.doesNotMatch(doctorText("config.yaml: not valid YAML"), /not set up/);
});

// drsh doctor prints a service's address as configured, and the check's
// answer goes to the model: a password in it went along. The lines are the
// ones drsh prints, for each way an address can carry a credential.
test("no address in the agent's check keeps its credentials", () => {
	const cases: [string, string][] = [
		["✓ search   http://ann:dummy-pw@sx.example:8888 answered (9 results)", "✓ search   http://sx.example:8888 answered (9 results)"],
		["✗ search   unreachable: cannot reach SearXNG at http://ann:dummy-pw@sx.example:8888 (connection refused)", "✗ search   unreachable: cannot reach SearXNG at http://sx.example:8888 (connection refused)"],
		['✗ scraper  http://dummy-pw@fc.example: scrape request failed: Post "http://ann:***@fc.example/v2/scrape": EOF', '✗ scraper  http://fc.example: scrape request failed: Post "http://fc.example": EOF'],
		["http://ann:dummy%40pw@a.example,http://bob:dummy-pw@b.example", "http://a.example,http://b.example"],
		['http://ann:dum/my-pw@sx.example: create search request: parse "http://ann:dum/my-pw@sx.example/search": invalid port ":dum" after host', "http://sx.example: create search request: the address is not a valid URL"],
		["http://ann:dummy pw@sx.example: failed", "http://sx.example: failed"],
		["ann:dummy-pw@sx.example:8888: failed", "sx.example:8888: failed"],
		["at http://sx.example/?key=dummy-pw (connection refused)", "at http://sx.example/?redacted (connection refused)"],
		["at http://sx.example/sk-dummy-pw/v1 (connection refused)", "at http://sx.example/redacted/v1 (connection refused)"],
		// A path key of any form goes, whether a rule tells it for one or not.
		["✓ search   http://sx.example:8888/12345678901234567890123456789012 answered (9 results)", "✓ search   http://sx.example:8888 answered (9 results)"],
		["✗ search   unreachable: cannot reach SearXNG at http://sx.example:8888/dummytoken/api (connection refused)", "✗ search   unreachable: cannot reach SearXNG at http://sx.example:8888 (connection refused)"],
		["✗ fallback searxng unavailable: http://a.example/dummytoken,http://b.example/dummytoken: status 502", "✗ fallback searxng unavailable: http://a.example,http://b.example: status 502"],
		['✗ scraper  http://fc.example/dummytoken: scrape request failed: Post "http://fc.example/dummytoken/v2/scrape": EOF', '✗ scraper  http://fc.example: scrape request failed: Post "http://fc.example": EOF'],
		["✗ scraper  localhost:3002/dummytoken: scrape request failed", "✗ scraper  localhost:3002: scrape request failed"],
		// Addresses with no scheme, and a space, as drsh 0.92.0 prints them.
		['✗ scraper  firecrawl/dummytoken: scrape request failed: Post "firecrawl/dummytoken/v2/scrape": unsupported protocol scheme ""', '✗ scraper  firecrawl: scrape request failed: Post "firecrawl": unsupported protocol scheme'],
		['✗ scraper  localhost?key=dummytoken: scrape request failed: Post "localhost?key=dummytoken/v2/scrape": unsupported protocol scheme ""', '✗ scraper  localhost: scrape request failed: Post "localhost": unsupported protocol scheme'],
		['✗ search   unavailable: searxng/dummytoken: search request failed: Get "searxng/dummytoken/search?q=a": unsupported protocol scheme ""', '✗ search   unavailable: searxng: search request failed: Get "searxng": unsupported protocol scheme'],
		["✓ scraper  http://fc.example/dummy token scraped a page", "✓ scraper  http://fc.example scraped a page"],
		["✗ scraper  http://fc.example/dummytoken: scrape failed: status 502: no route for /dummytoken here", "✗ scraper  http://fc.example: scrape failed: status 502: no route for /redacted here"],
		["✗ scraper  http://fc.example/sk-abc: scrape failed: status 404: Cannot POST /sk-abc/v2/scrape?key=dummy", "✗ scraper  http://fc.example: scrape failed: status 404: Cannot POST /redacted"],
		["✗ scraper  http://fc.example/dummytoken: scrape failed: status 404: <html>\n<pre>Cannot POST /dummytoken/v2/scrape</pre>\nThe URL /dummytoken/v2/scrape was not found", "✗ scraper  http://fc.example: scrape failed: status 404: <html>\n<pre>Cannot POST /redacted</pre>\nThe URL /redacted/v2/scrape was not found"],
	];
	for (const [line, want] of cases) {
		assert.equal(withoutURLSecrets(line), want);
		assert.doesNotMatch(doctorText(line), /dummy|dum\b|my-pw|sk-abc|123456789/, line);
	}
	// What carries none is left as it was.
	for (const line of [
		"✗ search   unreachable: cannot reach SearXNG at http://localhost:8888 (connection refused)",
		"http://localhost:8888 refused; write to help@example.com",
		"✗ model    x-1 via http://localhost:1234/v1: connection refused",
		"✗ search   unreachable: cannot reach SearXNG at http://localhost:8888 (connection refused)\n           → see https://github.com/juanhuttemann/deep-research/blob/main/docs/services.md",
		"✓ scraper  http://localhost:3002 scraped a page\n✓ pdf      LiteParse (optional): https://github.com/juanhuttemann/deep-research/blob/main/docs/services.md",
		"           → drsh setup search sets it up (https://github.com/juanhuttemann/deep-research/blob/main/docs/services.md). Without Docker",
	]) assert.equal(withoutURLSecrets(line), line);
});

// The offer sets up a SearXNG, which would replace the degoog the user chose.
test("a degoog that fails is not offered a SearXNG in its place", () => {
	for (const detail of [
		"unreachable: cannot reach degoog at http://localhost:4444 (connection refused)",
		"unauthorized: degoog at http://localhost:4444: status 401",
		"unavailable: degoog at http://localhost:4444: no web engine is installed or switched on",
		"unavailable: degoog request failed: context deadline exceeded",
		"unavailable: decode degoog response: unexpected EOF",
		"search setting: search_engine degoog: set DEGOOG_URL",
		"search setting: degoog_url: want one http:// or https:// address",
	]) assert.equal(searchProblem(`✗ search   ${detail}`), undefined, detail);
	assert.equal(searchProblem("! search   degoog at http://localhost:4444 answered (0 results)"), undefined);
});

test("an OpenSERP that fails is not offered a SearXNG in its place", () => {
	for (const detail of [
		"unreachable: cannot reach OpenSERP at http://localhost:7000 (connection refused)",
		"unavailable: OpenSERP at http://localhost:7000: no results, and its engines did not answer: duckduckgo (captcha detected)",
		"unavailable: OpenSERP request failed: context deadline exceeded",
		"unavailable: decode OpenSERP response: unexpected EOF",
		"search setting: search_engine openserp: set OPENSERP_URL",
		"search setting: openserp_url: want one http:// or https:// address",
	]) assert.equal(searchProblem(`✗ search   ${detail}`), undefined, detail);
	assert.match(searchProblem("✗ search   unreachable: cannot reach SearXNG at http://openserp:7000 (host not found)") ?? "", /search does not work/);
});

// A degoog's SearXNG-compatible API is a SearXNG to drsh, and is offered one
// when it is down: the host's name is not the engine's.
test("a SearXNG that a fallback covers for is not offered the setup", () => {
	const line = "search   unreachable: cannot reach SearXNG at http://localhost:8888 (connection refused)";
	assert.equal(searchProblem(`! ${line}; a run searches with degoog instead\n✓ fallback degoog at http://localhost:4444 answered (9 results)`), undefined);
	assert.match(searchProblem(`✗ ${line}\n✗ fallback degoog unreachable: cannot reach degoog at http://localhost:4444 (connection refused)`) ?? "", /search does not work/);
	assert.equal(refusedEngines("! search   rate-limited: http://localhost:8888: no results, and its engines did not answer: a (b); a run searches with degoog instead"), undefined);
});

// drsh lists a model_fallback entry as a fallback line too, above search's: it
// searches nothing, and is not an address to cut the path from.
test("a model backup that passes is not taken for a search fallback", () => {
	const model = "✗ model    x-1 via llm.example: GET https://llm.example/v1/models: 401 Unauthorized; its fallback nvidia:y-2 passed\n✓ fallback nvidia: y-2 via integrate.example answers\n✗ fallback other: z via api.example: GET https://api.example/v1/models: 401 Unauthorized";
	const search = "! search   https://searx.example answered (9 results) — a public instance: every query goes to a third party you did not pick";
	assert.match(searchProblem(`${model}\n${search}`) ?? "", /public SearXNG/);
	assert.equal(searchProblem(`${model}\n${search}\n✓ fallback degoog at http://localhost:4444 answered (9 results)`), undefined);
	assert.equal(withoutURLSecrets(model), model);
	const own = "✗ fallback degoog at http://localhost:4444/sometoken: status 401";
	assert.equal(withoutURLSecrets(`${model}\n${search}\n${own}`), `${model}\n${search}\n✗ fallback degoog at http://localhost:4444: status 401`);
});

test("a SearXNG at an address named degoog is still offered the setup", () => {
	for (const detail of [
		"unreachable: cannot reach SearXNG at http://localhost:8888 (connection refused)",
		"unreachable: cannot reach SearXNG at http://degoog:4444/api (host not found)",
		"unavailable: http://degoog:4444/api: status 502",
		"unavailable: degoog:4444: search request failed",
	]) assert.match(searchProblem(`✗ search   ${detail}`) ?? "", /search does not work/, detail);
});

// The lines are drsh's: one SearXNG's is the same since 0.42.0, with no next
// step under it up to 0.72.0.
test("a running SearXNG whose engines refuse it is told from one that does not work", () => {
	const engines = "engine a (CAPTCHA), engine b (Suspended: too many requests)";
	for (const line of [
		`✗ search   rate-limited: http://localhost:8888: no results, and its engines did not answer: ${engines}`,
		`✗ search   unavailable: http://localhost:8888: no results, and its engines did not answer: ${engines}\n           → wait a few minutes`,
		`✗ search   rate-limited: all 2 SearXNG instances failed: no results, and their engines did not answer: ${engines}`,
	]) {
		const doctor = `✓ model\n${line}\n✓ scraper  direct\n`;
		assert.equal(refusedEngines(doctor), engines, line);
	}
	for (const line of [
		"✗ search   unreachable: cannot reach SearXNG at http://localhost:8888",
		"✗ search   rate-limited: http://localhost:8888: status 429",
		"✗ search   rate-limited: all 2 SearXNG instances failed: 2 rate-limited",
		// One of them is down: that is a search to set up, not one to wait for.
		`✗ search   unreachable: all 2 SearXNG instances failed: http://localhost:8888: running, but its search engines gave no answer: ${engines}; http://localhost:8889: unreachable (connection refused)`,
	]) assert.equal(refusedEngines(line), undefined, line);
	assert.equal(refusedEngines("✓ search   http://localhost:8888 answered (9 results)"), undefined);
});
