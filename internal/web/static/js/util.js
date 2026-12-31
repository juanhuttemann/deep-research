// Escaping, links and formatting every other file draws with.
"use strict";

const $ = id => document.getElementById(id);
// Every string below comes from a model or a web page: it only ever goes in
// through textContent, and only http(s) URLs become links.
function el(tag, cls, text) {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text != null) e.textContent = text;
  return e;
}
// webURL parses an address as new URL does, but throws on an http(s) one with
// no host: the browser's parser reads "http:///go/x" as the site "go", so a
// source an older run saved that way became a link to nowhere.
function webURL(u) {
  if (/^\s*https?:(?!\/\/[^\/\\?#\s])/i.test(u)) throw new TypeError("no host");
  return new URL(u);
}
function link(u, text) {
  let href = null;
  try { const x = webURL(u); if (x.protocol === "http:" || x.protocol === "https:") href = x.href; } catch {}
  if (!href) return el("span", "", text || u);
  const a = el("a", "", text || u);
  a.href = href; a.target = "_blank"; a.rel = "noopener noreferrer"; a.title = href;
  return a;
}
function domain(u) { try { return webURL(u).hostname.replace(/^www\./, ""); } catch { return u; } }
// urlDisplay names a page by host, path and query, as two pages of one site
// can share a title: the address as the run saved it, less the scheme, www.,
// a trailing slash and the fragment. See sourceAddress for two that read the
// same without those.
function urlDisplay(u) {
  let x;
  try { x = webURL(u); } catch { return seen(u); }
  if (!x.host) return seen(u);
  const rest = u.trim().replace(/^[^:]*:\/\/[^/?#]*/, "").replace(/#.*$/s, "").replace(/^([^?]*?)\/+(?=\?|$)/, "$1");
  return x.host.replace(/^www\./, "") + seen(rest);
}
// canonicalURL is the address by which drsh knows a page: two that differ
// only in it, or in http for https, are one source (tools.CanonicalURL, whose rule this repeats;
// testdata/canonical-urls.json holds the two together). The browser's URL
// parser is no help: it also resolves dots and rewrites queries, which Go
// leaves as written.
function canonicalURL(raw) {
  raw = raw.trim();
  const asWritten = raw.replace(/\/+$/, "");
  let u = raw;
  if (raw.startsWith("//")) u = "https:" + raw;
  else if (/^[^\/?#:\s.][^\/?#:\s]*\.[^\/?#:\s]*(?=[\/?#]|$)/.test(raw)) u = "https://" + raw;
  const m = /^([a-z][a-z0-9+.-]*):\/\/([^\/?#]+)([^?#]*)(\?[^#]*)?(#.*)?$/is.exec(u);
  // What Go cannot parse it keeps as written.
  if (!m || /[\x00-\x1f\x7f]/.test(u) || /%(?![0-9a-f]{2})/i.test(m[3] + (m[5] || ""))) return asWritten;
  const scheme = m[1].toLowerCase(), at = m[2].lastIndexOf("@");
  const user = canonicalUser(m[2].slice(0, at + 1)), host = canonicalHost(scheme, m[2].slice(at + 1));
  const web = scheme === "http" && !/:\d+$/.test(host) ? "https" : scheme;
  return user === null || !host ? asWritten : web + "://" + user + host + canonicalPath(m[3]) + (m[4] || "");
}
// Escapes are of bytes, one character each here, as one need not be UTF-8.
const utf8Bytes = s => Array.from(new TextEncoder().encode(s), b => String.fromCharCode(b)).join("");
const unescaped = b => b.replace(/%([0-9a-f]{2})/gi, (_, h) => String.fromCharCode(parseInt(h, 16)));
const escaped = (b, unsafe) => b.replace(unsafe, c => "%" + c.charCodeAt(0).toString(16).toUpperCase().padStart(2, "0"));
// canonicalHost is a host and port, lower case, its non-ASCII letters
// escaped: "bücher.example" and "b%C3%BCcher.example" are one site. "" is
// one Go refuses.
function canonicalHost(scheme, host) {
  const web = /^https?$/.test(scheme), v6 = /^\[([^\[\]%]*)(%25[^\[\]]*)?\](:\d*)?$/.exec(host);
  if (v6) {
    try { new URL("http://[" + v6[1] + "]"); } catch { return ""; }
  } else if (!(web ? /^[^:\[]*(:\d*)?$/ : /^[^\[]*?(:\d*)?$/).test(host) || (host.includes(":") && !/:\d*$/.test(host)) ||
    /[^\w\-.~!$&'()*+,;=:\]<>"%\x80-\uffff]|%(?!25|[89a-f][0-9a-f])/i.test(host)) return "";
  const lower = [...new TextDecoder().decode(Uint8Array.from(unescaped(utf8Bytes(host)), c => c.charCodeAt(0)))]
    .map(c => c === "\u0130" ? "i" : c.toLowerCase()).join("");
  const port = { http: /:80$/, https: /:443$/ }[scheme];
  return escaped(utf8Bytes(port ? lower.replace(port, "") : lower), /[^\w\-.~!$&'()*+,;=:\[\]<>"]/g);
}
// canonicalUser is a user name and password, with the @ after them: "" for
// none, null for what Go refuses.
function canonicalUser(user) {
  if (!user) return "";
  if (/[^\w\-.:~!$&'()*+,;=%@]|%(?![0-9a-f]{2})/i.test(user)) return null;
  const [, name, password = ""] = /^([^:]*)(:.*)?@$/.exec(user);
  const part = s => escaped(unescaped(s), /[^\w\-.~$&+,;=]/g);
  return part(name) + (password && ":" + part(password.slice(1))) + "@";
}
// canonicalPath is a path less its last slashes, escaped as Go writes it: as
// it came when that is valid and nothing was cut, else escaped again.
function canonicalPath(path) {
  const raw = utf8Bytes(path), decoded = unescaped(raw), cut = decoded.replace(/\/+$/, "");
  if (cut === decoded && /^[\w\-.~$&+,\/:;=@!'()*\[\]%]*$/.test(raw)) return raw;
  return escaped(cut, /[^\w\-.~$&+,\/:;=@]/g);
}
// seen marks what cannot be seen in an address (a space, a direction mark)
// by its code point: as a percent escape it would read as one already there.
// The mark's own ⟨ is marked too, so two addresses never come out the same.
function seen(s, hidden = /[\p{C}\p{Z}\p{DI}⟨]/gu) {
  return s.replace(hidden, c => "⟨U+" + c.codePointAt(0).toString(16).toUpperCase().padStart(4, "0") + "⟩");
}
// The terminal's formatCount and formatDuration (render.go, terminal.go).
function fmtNum(n) { return n >= 1e6 ? (n / 1e6).toFixed(1) + "M" : n >= 1000 ? (n / 1000).toFixed(1) + "k" : String(n || 0); }
// fmtCost is an estimated cost as the terminal prints it (ui.FormatCost):
// "~$0.14", "<$0.01" under a cent, "" for a price nobody knows, never $0.00.
function fmtCost(usd) { return !(usd > 0) ? "" : usd < 0.01 ? "<$0.01" : "~$" + usd.toFixed(2); }
// fmtCosts adds the part paid searches and page reads cost, as ui.FormatCosts
// does: "~$0.21 (search ~$0.07)", or "(search only)" when the model has no
// known price.
function fmtCosts(usd, search) {
  const total = fmtCost(usd);
  if (!total || !(search > 0)) return total;
  return total + (searchOnly(usd, search) ? " (search only)" : " (search " + fmtCost(search) + ")");
}
function searchOnly(usd, search) { return search > 0 && usd - search < 0.5e-6; }
function showCost(usd, search) { const c = fmtCosts(usd, search); $("n-cost").textContent = c ? " · " + c : ""; }
function clock(ms) {
  const s = Math.max(0, Math.floor(ms / 1000)), h = Math.floor(s / 3600), m = Math.floor(s % 3600 / 60), ss = String(s % 60).padStart(2, "0");
  return h ? h + ":" + String(m).padStart(2, "0") + ":" + ss : m + ":" + ss;
}

// Short results for scanning; their meaning is visible with the selected evidence.
// These describe the material available to the checker, which may be snippets.
const VERDICT = {
  supported: ["ok", "✓ Supported", "The available source material supports the whole claim within its stated scope."],
  partial: ["warn", "~ Partly supported", "The material supports only part of this claim, or a narrower scope."],
  disputed: ["warn", "≈ Sources disagree", "Applicable sources disagree, and the available material cannot settle this claim."],
  contradicted: ["bad", "✗ Contradicted by sources", "Applicable source material states something incompatible with this claim."],
  insufficient: ["off", "? Not enough evidence", "The available material cannot establish this claim. A missing or unverifiable quote can also cause this result."],
  unsourced: ["off", "∅ No retrieved source", "This claim cites no source that the run retrieved. It could not be checked against source text."],
};
const PROVENANCE = {
  ok: ["ok", "✓ Fetched", "The run retrieved page text. Quotes can be checked against that saved text."],
  degraded: ["warn", "~ Snippet only", "Only the search-result excerpt was available. The full page was not retrieved, so context beyond the excerpt could not be checked."],
  unverified: ["off", "∅ Never fetched", "The run retrieved no text from this source. Its contents could not be checked."],
};
// How much of a paper the run read, shown in place of how its page was
// fetched (coverageTags, internal/ui/papers.go).
const COVERAGE = {
  full_text: ["ok", "✓ Full text", "The run read the paper's text. Quotes can be checked against it."],
  abstract_only: ["warn", "~ Abstract only", "The run read the paper's abstract, not the paper. What the paper says beyond it could not be checked."],
  inaccessible: ["bad", "✗ Not accessible", "The run could read neither the paper nor its abstract. Only the search result's excerpt was available."],
};
const QUOTE = {
  found: ["ok", "✓ Quote found in page text", "The wording matches the saved page text; this alone does not establish the claim."],
  missing: ["bad", "✗ Quote not found in page text", "The wording could not be matched to the saved text, so it cannot verify the claim."],
  snippetFound: ["warn", "~ Quote found in search snippet", "The wording matches only the saved search-result excerpt. The full page was not retrieved."],
  snippetMissing: ["bad", "✗ Quote not found in search snippet", "The wording could not be matched to the saved excerpt. The full page was not retrieved."],
  abstractFound: ["warn", "~ Quote found in abstract", "The wording matches the paper's abstract. The paper itself was not read."],
  abstractMissing: ["bad", "✗ Quote not found in abstract", "The wording could not be matched to the paper's abstract. The paper itself was not read."],
  nopage: ["bad", "∅ No source text to check", "No retrieved source text is available to verify this quote."],
};
// How a page chosen from an earlier run went when the run tried to read it
// again, in drsh's own words (revisitTags, revisitWhy, internal/ui).
const REVISIT = {
  read: ["ok", "✓ Read", ""],
  gone: ["bad", "✗ Gone", ""],
  refused: ["bad", "✗ Refused", ""],
  unreadable: ["bad", "✗ Unreadable", ""],
  out_of_scope: ["off", "∅ Out of scope", "outside the domain list, not read"],
  target_rejected: ["bad", "✗ Target rejected", ""],
  duplicate: ["off", "∅ Duplicate", "chosen twice, read once"],
  budget_skipped: ["off", "∅ Budget skipped", "past the run's page budget, not read"],
  cancelled: ["off", "∅ Cancelled", "stopped"],
};
const OUTCOME = { complete: ["ok", "✓ Complete"], incomplete: ["warn", "Incomplete"], failed: ["bad", "✗ Failed"], cancelled: ["off", "Cancelled"] };
function tag([cls, text]) { return el("span", "tag " + cls, text); }
function verdictInfo(s) { return VERDICT[s] || ["off", "? Not checked", "No recognised fact-check result is recorded for this claim."]; }
// factCheckCounts counts the run's claims by what was concluded of each, in
// drsh's own words and order (FactCheckCounts, internal/ui/tally.go): "" for
// a run that states none, as an instant one.
function factCheckCounts(m) {
  const counts = new Map([...Object.values(VERDICT), verdictInfo()].map(v => [v[1], 0]));
  for (const c of (m.analysis || {}).claims || []) { const l = verdictInfo(c.status)[1]; counts.set(l, counts.get(l) + 1); }
  return [...counts].filter(([, n]) => n).map(([l, n]) => n + " " + l.replace(/^\S+ /, "").toLowerCase()).join(" · ");
}
// pdfPagesNote is a saved run's PDF length, in drsh's own words
// (PDFPagesNote, internal/ui/pages.go): "8 pages, about 10 asked", and why
// it misses the target when that is known; "" for a run with no count.
function pdfPagesNote(m) {
  const n = m && m.pdf_pages;
  if (!n) return "";
  const asked = (m.report_spec || {}).pages;
  return n + (n === 1 ? " page" : " pages") + (asked ? ", about " + asked + " asked" : "") +
    (m.report_cut_off ? " · the report was cut off at the model's output limit" : "") + imagePagesNote(n, asked, m.images);
}
// imagePagesNote is how the run's images moved its PDF off the page target
// (imagePagesNote, internal/ui/pages.go), "" when they did not.
function imagePagesNote(pages, asked, images) {
  if (!asked || !images) return "";
  const used = (images.approved || []).length, planned = images.planned || 0;
  if (pages > asked && used > 0) return " · images take part of the pages asked";
  if (pages < asked && used < planned) return " · room was kept for " + planned + (planned === 1 ? " image, " : " images, ") + used + " used";
  return "";
}
// showPages shows the run's own PDF length; a revision's PDF, laid out
// again, is not the one counted. activeImages overrides with the active
// report's validated image manifest when supplied by the server.
function showPages(m, revised, activeImages) {
  const note = m && !revised ? pdfPagesNote(m) : "";
  $("pdf-pages").textContent = note && "pdf: " + note;
  $("pdf-pages").hidden = !note;
  const images = activeImages !== undefined ? activeImages : (revised ? null : m?.images);
  const status = images ? "Images: " + (images.approved?.length || 0) + " approved" + (images.reason ? "; " + images.reason : "") : "";
  $("image-status").textContent = status || "";
  $("image-status").hidden = !status;
}
function showFactCheck(m) {
  const counts = m ? factCheckCounts(m) : "";
  $("fact-check").textContent = counts && "fact-check: " + counts;
  $("fact-check").hidden = !counts;
}
function verdictTag(s) { return tag(verdictInfo(s)); }
function provenanceInfo(s) { return PROVENANCE[s || "unverified"] || ["off", "? Retrieval unknown", "The run did not record a recognised retrieval status for this source."]; }
// sourceInfo is a saved citation's mark: a paper's says how much of it was
// read.
function sourceInfo(c) { return COVERAGE[c.paper?.coverage] || provenanceInfo(c.status); }
// paperTotals is the papers among cits by how much of each was read, "" for
// none (paperTotals, internal/ui/papers.go).
function paperTotals(cits) {
  const count = k => cits.filter(c => c.paper?.coverage === k).length;
  const parts = [["full_text", "read in full"], ["abstract_only", "abstract only"], ["inaccessible", "not accessible"]]
    .map(([k, says]) => [count(k), says]).filter(([n]) => n).map(([n, says]) => n + " " + says);
  return parts.length ? "Papers: " + parts.join(" · ") : "";
}
// citationDates says when a source was published and updated (citationDates,
// evidence.go). A paper's own line has its date already.
function citationDates(c) {
  const published = c.paper?.published ? "" : c.published || "", modified = c.modified || "";
  return [published && "published " + published, modified && modified !== c.published && "updated " + modified].filter(Boolean).join(", ");
}
// paperLine is a paper's date and identifiers (paperLine, papers.go).
function paperLine(p) {
  return [["", p?.published], ["DOI ", p?.doi], ["arXiv ", p?.arxiv_id], ["PMID ", p?.pmid], ["", p?.pmcid]]
    .filter(([, v]) => v).map(([k, v]) => k + v).join(" · ");
}
