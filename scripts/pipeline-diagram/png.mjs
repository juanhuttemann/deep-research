// Renders the pictures that need a PNG, with the Chromium the serve page's
// browser tests use: docs/images/pi-cover.svg and pi-gallery.svg, the PNGs
// npm and pi.dev show; site/og.svg, the landing page's link preview; and
// site/favicon.svg, as apple-touch-icon.png and favicon.ico. Each SVG's
// digest goes into its PNG (and into the PNGs inside the .ico), so a test
// can tell one made from another SVG. Run on a machine with JetBrains Mono,
// or the pictures are drawn in a fallback font; the site's pictures load
// Geist from site/fonts.
import { createHash } from "node:crypto";
import { readFileSync, writeFileSync } from "node:fs";
import { createRequire } from "node:module";
import { crc32 } from "node:zlib";

const root = new URL("../../", import.meta.url);
const require = createRequire(new URL("internal/web/browser/", root));
const { chromium } = require("playwright");

// stamp puts the SVG's digest into a tEXt chunk before the PNG's IEND.
function stamp(png, svg) {
	const data = Buffer.from(`tEXtsvg-sha256\0${createHash("sha256").update(svg).digest("hex")}`, "latin1");
	const chunk = Buffer.alloc(data.length + 8);
	chunk.writeUInt32BE(data.length - 4, 0);
	data.copy(chunk, 4);
	chunk.writeUInt32BE(crc32(data), data.length + 4);
	const iend = png.length - 12; // the closing chunk is always these 12 bytes
	return Buffer.concat([png.subarray(0, iend), chunk, png.subarray(iend)]);
}

// render draws an SVG file from its own URL, so relative font URLs in it
// resolve: at scale× its size, or scaled to size×size pixels.
async function render(browser, path, { size, scale = 1, inline = false } = {}) {
	const url = new URL(path, root);
	const svg = readFileSync(url);
	const [, width, height] = /width="(\d+)" height="(\d+)"/.exec(svg.toString()).map(Number);
	const page = await browser.newPage({ viewport: { width, height }, deviceScaleFactor: size ? size / width : scale });
	// The Pi pictures have always been drawn inline in a page; keep that, so
	// redrawing them gives the same pixels.
	if (inline) await page.setContent(`<style>body{margin:0}svg{display:block}</style>${svg}`);
	else await page.goto(url.href);
	await page.evaluate(() => document.fonts.ready);
	// A favicon's rounded corners stay transparent.
	const png = await page.screenshot({ omitBackground: Boolean(size) });
	await page.close();
	return stamp(png, svg);
}

// ico packs PNGs into a .ico; every browser and Google read PNG entries.
function ico(images) {
	const head = Buffer.alloc(6 + 16 * images.length);
	head.writeUInt16LE(1, 2);
	head.writeUInt16LE(images.length, 4);
	let offset = head.length;
	images.forEach(({ size, png }, i) => {
		const e = 6 + 16 * i;
		head.writeUInt8(size, e);
		head.writeUInt8(size, e + 1);
		head.writeUInt16LE(1, e + 4);
		head.writeUInt16LE(32, e + 6);
		head.writeUInt32LE(png.length, e + 8);
		head.writeUInt32LE(offset, e + 12);
		offset += png.length;
	});
	return Buffer.concat([head, ...images.map((i) => i.png)]);
}

const browser = await chromium.launch();
for (const name of ["pi-cover", "pi-gallery"]) {
	writeFileSync(new URL(`docs/images/${name}.png`, root), await render(browser, `docs/images/${name}.svg`, { scale: 2, inline: true }));
}
writeFileSync(new URL("site/og.png", root), await render(browser, "site/og.svg"));
writeFileSync(new URL("site/apple-touch-icon.png", root), await render(browser, "site/favicon.svg", { size: 180 }));
const sizes = [32, 48];
const pngs = [];
for (const size of sizes) pngs.push({ size, png: await render(browser, "site/favicon.svg", { size }) });
writeFileSync(new URL("site/favicon.ico", root), ico(pngs));
await browser.close();
