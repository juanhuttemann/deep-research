// Renders docs/images/pi-cover.svg and pi-gallery.svg to the PNGs npm and
// pi.dev show, with the Chromium the serve page's browser tests use. Each
// SVG's digest goes into its PNG, so a test can tell one made from another SVG. Run on a machine
// with JetBrains Mono, or the picture is drawn in a fallback font.
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { crc32 } from "node:zlib";

const root = new URL("../../", import.meta.url);
const require = createRequire(new URL("internal/web/browser/", root));
const { chromium } = require("playwright");

const browser = await chromium.launch();
for (const name of ["pi-cover", "pi-gallery"]) {
	const svg = readFileSync(new URL(`docs/images/${name}.svg`, root));
	const [, width, height] = /width="(\d+)" height="(\d+)"/.exec(svg.toString()).map(Number);
	const page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: 2 });
	await page.setContent(`<style>body{margin:0}svg{display:block}</style>${svg}`);
	const png = await page.screenshot();
	await page.close();

	const data = Buffer.from(`tEXtsvg-sha256\0${createHash("sha256").update(svg).digest("hex")}`, "latin1");
	const chunk = Buffer.alloc(data.length + 8);
	chunk.writeUInt32BE(data.length - 4, 0);
	data.copy(chunk, 4);
	chunk.writeUInt32BE(crc32(data), data.length + 4);
	const iend = png.length - 12; // the closing chunk is always these 12 bytes
	writeFileSync(new URL(`docs/images/${name}.png`, root), Buffer.concat([png.subarray(0, iend), chunk, png.subarray(iend)]));
}
await browser.close();
