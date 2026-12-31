// The audit: decision, claims, verdicts, citations, stages and the inspector.
"use strict";

function unitText(u) { return u.statement || ("Choose " + u.choose + (u.when ? " when " + u.when : "")); }
function claimName(id) {
  const i = ((meta.analysis || {}).claims || []).findIndex(c => c.id === id);
  return i < 0 ? "Missing claim" : "Claim #" + (i + 1);
}
function auditUnits(a = meta.analysis || {}) {
  return [...(a.conclusions || []).map((u, i) => ["k" + (i + 1), u, "Conclusion"]),
          ...(a.recommendations || []).map((u, i) => ["r" + (i + 1), u, "Recommendation"])];
}
// Keep the checker's wording, but turn internal references into readable,
// operable links. Never insert model text as HTML or guess a missing record.
function auditText(text) {
  const out = document.createDocumentFragment();
  for (const part of String(text).split(/(\b[ckr]\d+(?:\.\d+)?\b)/g)) {
    const c = ((meta.analysis || {}).claims || []).find(c => c.id === part);
    const unit = auditUnits().find(([id]) => id === part);
    if (!c && !unit) { out.append(part); continue; }
    const b = el("button", "audit-ref", c ? claimName(part).toLowerCase() : unit[2].toLowerCase() + " #" + part.slice(1));
    if (c) { b.dataset.claim = part; b.onclick = () => showClaim(part, b); }
    else b.onclick = () => revealUnit(part);
    out.append(b);
  }
  return out;
}
function revealUnit(id) {
  const card = document.getElementById("unit-" + id);
  if (card) { card.focus({ preventScroll: true }); card.scrollIntoView({ block: "center" }); }
}
function claimRow(c, id, failed = false) {
  const b = el("button", "row claim-row"); b.dataset.claim = id;
  const head = el("span", "claim-meta");
  head.append(el("span", "muted", claimName(id)), verdictTag(c && c.status));
  if (failed) head.append(el("span", "claim-failed", "Blocks this statement"));
  b.append(head, el("span", "txt", c ? c.claim : "This statement refers to a claim missing from the saved analysis."),
    el("span", "claim-action", "Inspect evidence →"));
  b.onclick = () => showClaim(id, b);
  return b;
}
// clusterLine says how many sites or owners a claim ("claims") or an approved
// statement ("units") rests on, as drsh counted them: 0 for a claim citing no
// fetched page, and null for a run that saved no count. It is information, not a warning: one authoritative source
// can be enough, and different owners do not prove independence.
function clusterLine(kind, id) {
  const all = (meta.source_clusters || {})[kind];
  const n = (Array.isArray(all) ? all : []).find(x => x && x.id === id);
  if (!n || !Array.isArray(n.clusters)) return null;
  const keys = n.clusters;
  return el("p", "page-note clusters", "Sources: " + (keys.length === 1 ? "all from " + keys[0] : keys.length + " distinct sites or owners"));
}
// strengthLine rates the evidence behind a claim or an approved statement, with
// why (auditWriter.evidenceStrength); null for a run saved without a score.
function strengthLine(kind, id) {
  const all = (meta.evidence_strength || {})[kind];
  const s = (Array.isArray(all) ? all : []).find(x => x && x.id === id);
  if (!s) return null;
  const p = el("p", "page-note strength");
  p.append("Evidence strength: " + s.score + "/100, " + s.band);
  if ((s.reasons || []).length) p.append(" (", auditText(s.reasons.join("; ")), ")");
  return p;
}
// staleLines name, for a claim in a conflict, the side whose source is much
// older (auditWriter.staleness).
function staleLines(id) {
  return (Array.isArray(meta.staleness) ? meta.staleness : []).filter(s => (s.claims || []).includes(id)).map(s =>
    el("p", "page-note stale", "May be outdated: " + domain(s.older.url) + " (published " + s.older.published + ") conflicts with " + domain(s.newer.url) + " (published " + s.newer.published + ")."));
}
function supportingClaims(u, byId) {
  const d = el("details", "basis"), ids = u.claims || [], bad = new Set(u.failed || []);
  const summary = el("summary", "", "Based on " + ids.length + (ids.length === 1 ? " claim" : " claims"));
  if (bad.size) summary.append(el("span", "claim-failed", " · " + bad.size + " failed"));
  d.append(summary);
  const list = el("ul", "list");
  for (const id of ids) {
    const li = el("li"); li.append(claimRow(byId.get(id), id, bad.has(id))); list.append(li);
  }
  d.append(list);
  return d;
}
function stat(v, l) { const c = el("span", "stat"); c.append(el("span", "l", l), el("b", "", String(v))); return c; }
// The Audit's filters: what each choice but "all" keeps of a list, and what
// the list says when that is nothing. A status drsh does not know is neither
// supported nor read in full.
const AUDIT_FILTERS = {
  claims: {
    unconfirmed: [c => c.status !== "supported", "No unconfirmed claims: every claim is supported."],
    supported: [c => c.status === "supported", "No supported claims."],
  },
  srcs: {
    cited: [c => !!c.cited, "No source is cited in the report."],
    unread: [c => c.status !== "ok", "Every source was read in full."],
  },
};
// auditItems is what the rows of a filtered list show, in the rows' order.
function auditItems(list) { return (list === "claims" ? (meta.analysis || {}).claims : meta.citations) || []; }
// wordRanges is where each of words is in text, whatever its case, as sorted
// [start, end] pairs. Overlapping matches are one pair, so that each can be a
// mark. It matches on the text itself: lowering its case can move offsets.
function wordRanges(text, words) {
  const all = words.flatMap(w => [...text.matchAll(wordPattern(w))].map(m => [m.index, m.index + m[0].length]));
  const out = [];
  for (const [from, to] of all.sort((a, b) => a[0] - b[0])) {
    const last = out.at(-1);
    if (last && from < last[1]) last[1] = Math.max(last[1], to);
    else out.push([from, to]);
  }
  return out;
}
function wordPattern(word) { return new RegExp(word.replace(/[\\^$.*+?()[\]{}|]/g, "\\$&"), "giu"); }
// searchedWords are the words typed over a list; only Sources has a search.
function searchedWords(list) { return list === "srcs" ? $("srcs-search").value.split(/\s+/).filter(Boolean) : []; }
// sourceHas is whether every word is in a source's title, address or saved text.
function sourceHas(c, words) {
  if (!words.length) return true;
  const fields = [c.title || "", c.url, (meta.pages || {})[c.url] || ""];
  return words.every(w => { const re = wordPattern(w); return fields.some(f => f.search(re) >= 0); });
}
// filterAudit shows the rows of a list its filter and its search keep. It
// hides the others rather than drawing the list again, so the row open in the
// inspector stays marked and is still there to go back to.
function filterAudit(list) {
  const items = auditItems(list), box = $(list);
  const choice = document.querySelector(`input[name=${list}-filter]:checked`), words = searchedWords(list);
  const filter = AUDIT_FILTERS[list][choice.value];
  const [keep, none] = filter || [() => true, ""];
  let shown = 0;
  items.forEach((c, i) => { const on = keep(c) && sourceHas(c, words); box.children[i].hidden = !on; if (on) shown++; });
  box.querySelector(".no-match")?.remove();
  const says = words.length ? "No source matches “" + words.join(" ") + "”" + (filter ? " (only " + choice.labels[0].textContent + ")" : "") + "." : none;
  if (items.length && !shown) box.append(el("li", "empty no-match", says));
  $("c-" + list).textContent = filter || words.length ? shown + " of " + items.length : shown;
}
// resetFilter shows all of a list again, with no filter or search over an
// empty one.
function resetFilter(list) {
  $(list + "-all").checked = true;
  $(list + "-filter").hidden = !auditItems(list).length;
  if (list === "srcs") { $("srcs-search").value = ""; $("srcs-search").hidden = $("srcs-filter").hidden; }
  filterAudit(list);
}
for (const list of Object.keys(AUDIT_FILTERS)) $(list + "-filter").onchange = () => filterAudit(list);
$("srcs-search").oninput = () => filterAudit("srcs");
$("srcs-search").addEventListener("keydown", ev => {
  if (ev.key !== "Escape") return;
  ev.preventDefault();
  $("srcs-search").value = "";
  filterAudit("srcs");
});
// watched is that the run is a harness's, shown read-only.
function renderAudit(watched) {
  const a = meta.analysis || {};
  $("audit").hidden = false;
  $("interpretation").textContent = a.interpretation || "";
  const units = auditUnits();
  const answer = $("answer"), blocked = $("blocked"), byId = new Map((a.claims || []).map(c => [c.id, c]));
  answer.replaceChildren(); blocked.replaceChildren();
  let passed = 0, failed = 0;
  for (const [id, u, kind] of units) {
    const c = el("div", "card unit" + (u.blocked ? " blocked" : ""));
    c.id = "unit-" + id; c.tabIndex = -1;
    const head = el("div", "unit-kind", kind + " #" + id.slice(1));
    if (u.revises) {
      const original = units.find(([uid]) => uid === u.revises);
      if (original) {
        const b = el("button", "audit-ref", "earlier " + original[2].toLowerCase());
        b.onclick = () => revealUnit(u.revises);
        head.append(" · revised from ", b);
      } else head.append(" · revised; earlier statement unavailable");
    }
    c.append(head, el("div", "", unitText(u)));
    if (u.blocked) {
      const why = el("div", "why"); why.append(el("strong", "", "Why it was blocked: "), auditText(u.blocked)); c.append(why);
    }
    const from = u.blocked ? null : clusterLine("units", id);
    if (from) c.append(from);
    const rated = u.blocked ? null : strengthLine("units", id);
    if (rated) c.append(rated);
    if ((u.claims || []).length) c.append(supportingClaims(u, byId));
    if (u.blocked) { blocked.append(c); failed++; } else { answer.append(c); passed++; }
  }
  if (!passed) answer.append(el("p", "muted", meta.instant ? "Not fact-checked: an instant run answers in one call." : "No statement passed the fact-check."));
  if (!failed) blocked.append(el("p", "muted", "Nothing was blocked."));
  $("c-answer").textContent = passed;
  $("c-blocked").textContent = failed;

  const claims = $("claims"); claims.replaceChildren();
  for (const c of a.claims || []) {
    const b = claimRow(c, c.id);
    const li = el("li"); li.append(b); claims.append(li);
  }
  if (!claims.childElementCount) claims.append(el("li", "empty", meta.error || (meta.instant ? "An instant run states no claims to check." : "The analysis stated no claims.")));
  resetFilter("claims");

  const srcs = $("srcs"); srcs.replaceChildren();
  for (const c of meta.citations || []) {
    const b = el("button", "row"); b.dataset.page = c.url; b.title = c.url;
    const txt = el("span", "txt"); txt.append(c.title || c.url, el("span", "sub addr", [sourceAddress(c.url), c.cited ? "" : "not cited in the report"].filter(Boolean).join(" · ")));
    if (paperLine(c.paper)) txt.append(el("span", "sub addr", paperLine(c.paper)));
    if (citationDates(c)) txt.append(el("span", "sub addr", citationDates(c)));
    b.append(tag(sourceInfo(c)), txt);
    b.onclick = () => showPage(c.url, null, false, b, searchedWords("srcs"));
    const li = el("li"); li.append(b); srcs.append(li);
  }
  resetFilter("srcs");
  $("srcs-papers").textContent = paperTotals(meta.citations || []);
  $("srcs-papers").hidden = !$("srcs-papers").textContent;
  auditRevisits(meta.revisits);
  auditConflicts(meta.conflict_round);
  auditRepairs(meta.citation_repairs);
  auditFigures(a);
  auditSearches(a, watched);
  auditStages(meta.stages);

  const supported = (a.claims || []).filter(c => c.status === "supported").length;
  const fetched = (meta.citations || []).filter(c => c.status === "ok").length;
  // No page read in full means no claim was checked against a page: the
  // stats said "0/22" in passing, and a run made while Firecrawl was down
  // read as a normal one.
  $("src-warn").textContent = sourceWarning(meta.citations || []);
  $("src-warn").hidden = !$("src-warn").textContent;
  $("stats").replaceChildren(
    stat(passed, "passed"),
    stat(failed, "blocked"),
    stat(supported + "/" + (a.claims || []).length, "claims supported"),
    stat(fetched + "/" + (meta.citations || []).length, "sources fetched in full"));
  placeholder();
}
// sourceWarning says what the claims were checked against in a run that read no
// page in full, "" for any other (snippetWarning, audit.go).
function sourceWarning(cits) {
  const n = cits.length, abstracts = cits.filter(c => c.paper?.coverage === "abstract_only").length;
  if (!n || cits.some(c => c.status === "ok")) return "";
  const which = n === 1 ? "the source is" : "all " + n + " sources are";
  if (abstracts === n) return "No paper was read in full: " + which + (n === 1 ? " an abstract, so each claim was checked against it, not the paper." : " abstracts, so each claim was checked against those, not the papers.");
  const says = abstracts ? "No page was read in full: of " + n + " sources, " + abstracts + " abstract only and " + (n - abstracts) + " search snippets or never fetched, so each claim was checked against an abstract or a line or two, not the page."
    : "No page was read in full: " + which + " search snippets or never fetched, so each claim was checked against a line or two, not the page.";
  // A paper is held back by its publisher, as a rule, not by the scraper.
  return says + (cits.some(c => !c.paper) ? " If Firecrawl or another scraper is set up, it did not answer; drsh doctor checks it." : "");
}
// auditRevisits is how each page the reader chose to read again went, in the
// order chosen (auditWriter.revisits). A page read opens its saved text; the
// others have none.
function auditRevisits(revisits) {
  const rs = Array.isArray(revisits) ? revisits.filter(r => r && typeof r === "object") : [];
  $("revisits").replaceChildren(...rs.map(r => {
    const [cls, label, why] = REVISIT[r.outcome] || ["off", "? Outcome unknown", ""], url = r.url || "";
    const saved = r.outcome === "read" ? savedAs(r.read_url || url) : null;
    const row = el(saved == null ? "div" : "button", "row" + (saved == null ? " static" : "")), txt = el("span", "txt", seen(url));
    row.title = url;
    // Full addresses: a page not read is in no list of sources to tell it by.
    for (const line of [r.read_url && "now at " + seen(r.read_url), "earlier run: " + runDay(r.run_date), r.outcome === "read" ? comparedText(r) : why])
      if (line) txt.append(el("span", "sub addr", line));
    row.append(tag([cls, label + (r.code ? " (" + r.code + ")" : "")]), txt);
    if (saved != null) { row.dataset.page = saved; row.onclick = () => showPage(saved, null, false, row); }
    const li = el("li"); li.append(row);
    return li;
  }));
  $("c-revisits").textContent = rs.length || "";
  $("revisits-wrap").hidden = !rs.length;
}
// auditConflicts is what the conflict round searched for each contradicted
// claim and what that came to (auditWriter.conflicts). A page found opens
// its saved text.
function auditConflicts(round) {
  const cs = round && Array.isArray(round.claims) ? round.claims : [], searches = (round && round.searches) || [];
  $("conflicts-skipped").textContent = round && round.skipped ? "Not searched: " + round.skipped + "." : "";
  $("conflicts-skipped").hidden = !(round && round.skipped);
  $("conflicts").replaceChildren(...cs.map(c => {
    const li = el("li"), row = el("div", "row static"), txt = el("span", "txt"), head = el("span", "claim-meta");
    head.append(auditText(c.claim), verdictTag(c.before));
    if (c.after !== c.before) head.append(" → ", verdictTag(c.after));
    txt.append(head);
    if (c.note) txt.append(el("span", "sub", c.note));
    for (const s of searches.filter(s => (c.searches || []).includes(s.id))) {
      txt.append(el("span", "sub", "searched: " + s.query));
      for (const url of s.pages || []) {
        const saved = savedAs(url), page = el(saved == null ? "span" : "button", "sub addr" + (saved == null ? "" : " audit-ref"), seen(url));
        if (saved != null) { page.type = "button"; page.dataset.page = saved; page.onclick = () => showPage(saved, null, false, page); }
        txt.append(page);
      }
      if (!(s.pages || []).length) txt.append(el("span", "sub", "found no page"));
    }
    row.append(txt); li.append(row);
    return li;
  }));
  $("c-conflicts").textContent = cs.length || "";
  $("conflicts-wrap").hidden = !cs.length;
}
// auditRepairs lists the citations taken out of the report for naming none of
// the run's sources, or sent to the page the run read (auditWriter.repairs).
const repairWords = { link: "Link made plain text: ", address: "Link sent to the page the run read: " };
function auditRepairs(list) {
  const rs = Array.isArray(list) ? list : [];
  $("repairs").replaceChildren(...rs.map(r => {
    const li = el("li"), row = el("div", "row static"), txt = el("span", "txt");
    txt.append(el("span", "", (repairWords[r.kind] || "Marker removed: ") + r.text));
    if (r.url) txt.append(el("span", "sub addr", seen(r.url)));
    if (r.to) txt.append(el("span", "sub addr", "→ " + seen(r.to)));
    row.append(txt); li.append(row);
    return li;
  }));
  $("c-repairs").textContent = rs.length || "";
  $("repairs-wrap").hidden = !rs.length;
}
// savedAs is the address the run saved a page's text or citation under,
// null for a page it saved neither of. It can differ from the one asked for
// by a last slash or an escape, which drsh does not record as a redirect.
function savedAs(url) {
  const all = [...Object.keys(meta.pages || {}), ...(meta.citations || []).map(c => c.url)];
  return all.find(u => u === url) ?? all.find(u => canonicalURL(u) === canonicalURL(url)) ?? null;
}
// runDay is a run's day here, as the terminal writes it.
function runDay(iso) {
  const d = new Date(iso || NaN), two = n => String(n).padStart(2, "0");
  return isNaN(d) ? "date unknown" : d.getFullYear() + "-" + two(d.getMonth() + 1) + "-" + two(d.getDate());
}
// comparedText is a read page's text next to the text the earlier run saved,
// in drsh's words (textLine and notCompared, internal/ui/revisit.go): what
// was extracted, never whether the page changed.
function comparedText(r) {
  if (r.text === "same") return "the extracted text matches the saved capture";
  if (r.text === "differs") return "the extracted text differs from the saved capture";
  if (r.text !== "not_comparable") return "";
  const by = n => n.startsWith("direct/") ? "built-in page reader (" + n + ")" : n;
  const which = { reader_unknown: "the built-in page reader", reader_differs: "the same version of the built-in page reader" }[r.text_reason];
  if (!which || !r.reader || !r.saved_reader) return "not compared with the saved capture (" + (r.text_reason || "").replaceAll("_", " ") + ")";
  return "not compared: saved by " + by(r.saved_reader) + ", read now by " + by(r.reader) + "; only two reads by " + which + " are compared";
}
// auditFigures is how each figure in the report's Key figures was worked
// out, what could not be, and what was left out of it: the report gives the figures, the audit the
// arithmetic and its failures (figuresSection, compute.go).
function auditFigures(a) {
  const box = $("figs"), cs = a.computations || [], gone = [];
  box.replaceChildren();
  for (const [i, c] of cs.entries()) {
    const card = el("div", "card unit" + (c.valid ? "" : " blocked"));
    card.append(el("div", "unit-kind", "Figure #" + (i + 1) + (c.label ? " · " + c.label : "")),
      el("div", "", c.valid ? (c.result || "") + (c.unit ? " " + c.unit : "") : "Not computed"));
    if (c.formula) card.append(el("div", "calc", c.formula));
    if ((c.inputs || []).length) { const d = el("div", "calc"); d.append("From ", auditText(c.inputs.join(", "))); card.append(d); }
    if (!c.valid && c.reason) { const w = el("div", "why"); w.append(el("strong", "", "Why: "), auditText(c.reason)); card.append(w); }
    // Computed, and left out of the report's Key figures: the answer was
    // decided against what it rests on (Computation.Omitted).
    if (c.valid && c.omitted) { const w = el("div", "why"); w.append(el("strong", "", "Not in Key figures: "), auditText(c.omitted)); card.append(w); }
    box.append(card);
  }
  for (const ch of a.charts || []) {
    if (!ch.file && ch.reason) gone.push("Chart “" + (ch.title || "untitled") + "” not drawn: " + ch.reason);
    for (const p of ch.points || []) if (p.reason) gone.push("Chart “" + (ch.title || "untitled") + "”, " + (p.label || p.ref) + " left out: " + p.reason);
  }
  for (const g of gone) { const card = el("div", "card unit blocked"), w = el("div", "why"); w.append(auditText(g)); card.append(w); box.append(card); }
  $("c-figs").textContent = cs.length;
  $("figs-wrap").hidden = !cs.length && !gone.length;
}
// auditSearches are the analysis's follow-up queries, which the report no
// longer lists: they were never run. Each can be the next run's question,
// its name first: that says what the search is to settle, the query only
// what to type for it.
function auditSearches(a, watched) {
  const qs = (a.follow_up || []).filter(q => q && q.trim()), names = a.follow_up_names || {};
  $("next").replaceChildren(...qs.map(q => {
    const li = el("li", "row static"), txt = el("span", "txt");
    txt.append(names[q] || q, ...(names[q] ? [el("span", "sub", q)] : []));
    li.append(txt);
    if (watched) return li;
    const question = names[q] ? names[q] + ": " + q : q, b = el("button", "btn sm ghost", "research →");
    b.type = "button";
    b.title = "Put this search and the run's sites on the start screen";
    b.setAttribute("aria-label", "research " + question);
    b.onclick = () => askAgain(question);
    li.append(b);
    return li;
  }));
  drawState();
  $("c-next").textContent = qs.length;
  $("next-wrap").hidden = !qs.length;
}
// auditStages is what each stage of the run took and cost (meta.stages,
// agent.StageStats), with a row of totals. A run saved before stages were
// recorded has none, and the section stays hidden. Reasoning and cached
// tokens are absent where the provider reported none: they read "–", never
// 0, and the totals add only the stages that report them. Time and tokens
// are two tables, as nine columns do not fit the Audit's.
function auditStages(stages) {
  const ss = Array.isArray(stages) ? stages.filter(s => s && typeof s === "object") : [];
  const wrap = $("stages-wrap");
  wrap.hidden = !ss.length; wrap.open = false;
  $("c-stages").textContent = ss.length ? stageDuration(ss.reduce((t, s) => t + num(s.wall_ms), 0)) : "";
  const total = ss.length ? stageTotals(ss) : null;
  stageTable($("stage-time"), STAGE_TIME, ss, total);
  // The estimated cost is a column only where a stage was priced: a model
  // with no known price shows none, never $0.00 (fmtCost).
  const priced = ss.some(s => num(s.cost_usd));
  stageTable($("stage-tokens"), priced ? STAGE_TOKENS.concat([STAGE_COST]) : STAGE_TOKENS, ss, total);
}
// A column is its header and its cell: [text, exact count for the title or
// null, class]. A zero that is only a note (no retry, no wait) is blank.
const tokenCell = k => s => { const v = num(s[k]); return [fmtNum(v), v, k === "wasted_tokens" && v ? "wasted" : ""]; };
const noteCell = (k, fmt = String) => s => { const v = num(s[k]); return [v ? fmt(v) : "", null, ""]; };
const STAGE_TIME = [
  ["time", s => [stageDuration(num(s.wall_ms)), null, ""]],
  ["queued", noteCell("queued_ms", stageDuration)],
  ["calls", s => [String(num(s.model_calls)), null, ""]],
  ["retries", noteCell("retries")],
  ["429s", noteCell("rate_limited")],
  ["searches", noteCell("searches")],
];
const STAGE_TOKENS = [
  ["input", tokenCell("input_tokens")],
  ["output", tokenCell("output_tokens")],
  ["reasoning", s => {
    const r = optional(s.reasoning_tokens), out = "reasoning_output" in s ? s.reasoning_output : num(s.output_tokens);
    return [r === null ? "–" : fmtNum(r) + (out ? " (" + Math.round(r / out * 100) + "%)" : ""), r, ""];
  }],
  ["cached", s => { const c = optional(s.cached_tokens); return [c === null ? "–" : fmtNum(c), c, ""]; }],
  ["wasted", tokenCell("wasted_tokens")],
];
const STAGE_COST = ["cost", s => [fmtCosts(num(s.cost_usd), num(s.search_cost_usd)), null, "cost"]];
function stageTable(table, cols, ss, total) {
  if (!ss.length) { table.replaceChildren(); return; }
  const hr = el("tr");
  hr.append(el("th", "", "stage"), ...cols.map(([h]) => el("th", "n", h)));
  const row = (name, s) => {
    const tr = el("tr");
    tr.append(el("td", "", name));
    for (const [, cell] of cols) {
      const [text, exact, cls] = cell(s), td = el("td", "n" + (cls ? " " + cls : ""), text);
      if (exact != null) td.title = exact.toLocaleString("en-US");
      tr.append(td);
    }
    return tr;
  };
  const head = el("thead"), body = el("tbody"), foot = el("tfoot");
  head.append(hr);
  body.append(...ss.map(s => row(s.name || "", s)));
  foot.append(row("Total", total));
  table.replaceChildren(head, body, foot);
}
// num is a count as the .json has it, 0 for one it leaves out.
function num(v) { return typeof v === "number" && Number.isFinite(v) && v > 0 ? v : 0; }
// optional is a count the provider may not report: null when absent.
function optional(v) { return typeof v === "number" && Number.isFinite(v) && v >= 0 ? v : null; }
// stageTotals sums the stages; reasoning and cached only over those that
// report them, and the reasoning share only over their output.
function stageTotals(ss) {
  const t = { wall_ms: 0, queued_ms: 0, model_calls: 0, retries: 0, rate_limited: 0, searches: 0,
    input_tokens: 0, output_tokens: 0, wasted_tokens: 0, reasoning_tokens: null, cached_tokens: null, reasoning_output: 0, cost_usd: 0, search_cost_usd: 0 };
  for (const s of ss) {
    for (const k of ["wall_ms", "queued_ms", "model_calls", "retries", "rate_limited", "searches", "input_tokens", "output_tokens", "wasted_tokens", "cost_usd", "search_cost_usd"]) t[k] += num(s[k]);
    const r = optional(s.reasoning_tokens), c = optional(s.cached_tokens);
    if (r !== null) { t.reasoning_tokens = (t.reasoning_tokens || 0) + r; t.reasoning_output += num(s.output_tokens); }
    if (c !== null) t.cached_tokens = (t.cached_tokens || 0) + c;
  }
  return t;
}
// stageDuration reads a stage's time: tenths of a second under a minute,
// where most stages fall and clock's whole seconds would say "0:00".
function stageDuration(ms) { return ms < 60000 ? (ms / 1000).toFixed(1) + "s" : clock(ms); }
function placeholder() {
  const v = $("inspector"); v.replaceChildren();
  v.append(el("div", "placeholder", "Open a statement’s supporting claims, then inspect its evidence here. You can also select any claim or source below."));
}
function highlight(attr, value) {
  for (const n of document.querySelectorAll(".row.active, .audit-ref.active")) n.classList.remove("active");
  for (const n of document.querySelectorAll(`[data-${attr}]`)) if (n.dataset[attr] === value) n.classList.add("active");
}
function citation(url) { return (meta.citations || []).find(c => c.url === url) || { url, status: "unverified" }; }
// sourceAddress is the line that tells a source from the run's others: its
// short address, or all of it when another source's would read the same. They
// are compared normalised, as "é" is one character or two and looks the same;
// in full, whatever is not plain ASCII is marked by its code point.
function sourceAddress(url) {
  const short = urlDisplay(url), look = s => s.normalize("NFKC");
  return (meta.citations || []).some(c => c.url !== url && look(urlDisplay(c.url)) === look(short))
    ? seen(url, /[^!-~]/gu) : short;
}
// sourceLink is a source's title, linked, over its address.
function sourceLink(url) {
  const d = el("div");
  d.append(link(url, citation(url).title || domain(url)), el("span", "addr", sourceAddress(url)));
  return d;
}
function sourceLine(url) {
  const d = el("div", "src cited");
  d.append(tag(sourceInfo(citation(url))), sourceLink(url));
  return d;
}
let inspectorOrigin = null;
function inspector(origin) {
  const v = $("inspector");
  // Keep a return path to the exact statement or list row, especially when
  // the narrow layout puts this panel far below the clicked reference.
  if (!v.contains(origin)) inspectorOrigin = origin;
  v.replaceChildren(); v.scrollTop = 0;
  if (inspectorOrigin && inspectorOrigin !== document.body) {
    const back = el("button", "audit-ref back", "← Back to selection"), origin = inspectorOrigin;
    back.onclick = () => {
      // A row its list's filter hides can be neither focused nor scrolled to.
      if (origin.closest("li[hidden]")) resetFilter(origin.closest("ul").id);
      origin.focus({ preventScroll: true }); origin.scrollIntoView({ block: "center" });
    };
    v.append(back);
  }
  requestAnimationFrame(() => {
    v.focus({ preventScroll: true });
    if (matchMedia("(max-width: 960px)").matches) v.scrollIntoView({ block: "start" });
  });
  return v;
}
function showClaim(id, origin = document.activeElement) {
  selected = id; highlight("claim", id);
  const v = inspector(origin);
  const c = ((meta.analysis || {}).claims || []).find(c => c.id === id);
  if (!c) { v.append(el("p", "muted", "This claim is missing from the saved analysis, so its evidence cannot be inspected.")); return; }
  const head = el("div", "src"); head.append(el("span", "muted", claimName(id)), verdictTag(c.status));
  v.append(head, el("p", "lead", c.claim), el("p", "page-note", verdictInfo(c.status)[2]));
  const verdicts = ((meta.fact_check || {}).verdicts || []).map((x, i) => [i, x]).filter(([, x]) => x.id === id);
  // The note is usually the verdict's reason, shown below; it differs when
  // governance overrode the verdict (a quote not found, two verdicts).
  if (c.note && !verdicts.some(([, x]) => x.reason === c.note)) { const note = el("p", "page-note"); note.append(auditText(c.note)); v.append(note); }
  const kv = el("dl", "kv");
  for (const k of ["option", "criterion", "scope", "assertion_strength"]) if (c[k]) kv.append(el("dt", "", k.replace("_", " ")), el("dd", "", c[k]));
  if (kv.childElementCount) v.append(kv);
  if ((c.sources || []).length) { v.append(el("h3", "", "Cited sources")); for (const s of c.sources) v.append(sourceLine(s)); }
  const from = clusterLine("claims", id);
  if (from) v.append(from);
  const rated = strengthLine("claims", id);
  if (rated) v.append(rated);
  v.append(...staleLines(id));
  v.append(el("h3", "", "Checker’s assessment"));
  if (!verdicts.length) v.append(el("p", "muted", "The fact-check returned no verdict for this claim."));
  for (const [i, x] of verdicts) {
    const box = el("div", "verdict");
    box.append(verdictTag(x.status));
    if (x.status !== c.status) box.append(el("p", "", "The final result above supersedes this checker assessment. " + verdictInfo(x.status)[2]));
    if (x.reason) { const reason = el("p"); reason.append(auditText(x.reason)); box.append(reason); }
    if (x.sweep_note) box.append(el("p", "page-note", x.sweep_note));
    v.append(box);
    for (const ps of (meta.passages || []).filter(p => p.verdict === i)) {
      v.append(el("blockquote", "", ps.quote));
      const foot = el("div", "evidence-foot");
      const available = ps.page && (meta.pages || {})[ps.page] != null;
      const snippet = ps.page && citation(ps.page).status === "degraded";
      const abstract = snippet && citation(ps.page).paper?.coverage === "abstract_only";
      const info = !available ? QUOTE.nopage : abstract
        ? (ps.located ? QUOTE.abstractFound : QUOTE.abstractMissing) : snippet
        ? (ps.located ? QUOTE.snippetFound : QUOTE.snippetMissing) : (ps.located ? QUOTE.found : QUOTE.missing);
      foot.append(tag(info));
      if (ps.page) foot.append(sourceLink(ps.page));
      if (available) {
        const b = el("button", "btn sm", abstract ? "view abstract" : snippet ? "view search snippet" : "view saved page text"); b.onclick = () => showPage(ps.page, ps.quote, ps.located);
        foot.append(b);
      }
      v.append(foot, el("p", "page-note", info[2]));
    }
  }
}
// offerRevisit fills box with the toggle that stages the source url of the
// open run for the next one (--revisit), once the server has named its saved
// capture. A source the knowledge base does not have gets none, nor does a
// watched run's.
async function offerRevisit(box, url, title) {
  const run = askRun;
  if (!run || isWatched(run.name)) return;
  const r = await get("/api/kb/capture?run=" + encodeURIComponent(run.name) + "&url=" + encodeURIComponent(url));
  // Another source, or another run, was opened meanwhile.
  if (!box.isConnected || run !== askRun || r.status === 404 || r.status === 501) return;
  const note = el("p", "page-note");
  let ref = null;
  try { ref = JSON.parse(r.body); } catch {}
  if (!ref || !ref.id || ofAnother([r], run.loaded)) {
    note.textContent = !ref || !ref.id ? "This source could not be looked up in the knowledge base, to revisit it in the next run."
      : "The run " + ofAnother([r], run.loaded) + "; reload the page to revisit its sources.";
    box.append(note);
    return;
  }
  const btn = el("button", "btn sm");
  btn.type = "button";
  btn.title = "Read this page again, live, in the next run";
  btn.onclick = () => {
    if (isStaged(ref.id)) unstageRevisit(ref.id);
    else stageRevisit({ id: ref.id, run: run.name, shortId: ref.short_id, url, title });
  };
  box.dataset.revisitId = ref.id;
  box.append(btn, note);
  syncAuditRevisit();
}
// showPage opens a source's saved text with the quote marked in it, or, from
// a searched list, every match of the words, and scrolls to the first mark.
function showPage(url, quote, located, origin = document.activeElement, words = []) {
  highlight("page", url);
  const v = inspector(origin);
  if (quote && selected) {
    const back = el("button", "audit-ref back", "← Back to " + claimName(selected).toLowerCase()), id = selected;
    back.onclick = () => showClaim(id);
    v.append(back);
  }
  const c = citation(url);
  v.append(el("p", "lead", c.title || domain(url)), sourceLine(url), el("p", "page-note", sourceInfo(c)[2]));
  const again = el("div");
  v.append(again);
  offerRevisit(again, url, c.title);
  const text = (meta.pages || {})[url];
  if (text == null) { v.append(el("p", "page-note", "No source text was saved for this URL.")); return; }
  v.append(el("h3", "", c.paper?.coverage === "abstract_only" ? "Saved abstract" : c.status === "degraded" ? "Saved search snippet" : "Saved page text"));
  const pre = el("pre", "page");
  const q = quote ? quote.trim() : "", at = q ? text.indexOf(q) : -1;
  // ponytail: exact-substring highlight only; locate() also matches across
  // markup, entities and line hyphens. Export match spans if this misleads.
  if (q && at < 0) v.append(el("p", "page-note", located
    ? "The check found this quote after normalising markup and whitespace, so its exact position is not highlighted."
    : "This quote was not found in the saved text."));
  let end = 0;
  for (const [from, to] of at < 0 ? wordRanges(text, words) : [[at, at + q.length]]) {
    pre.append(text.slice(end, from), el("mark", "", text.slice(from, to)));
    end = to;
  }
  pre.append(text.slice(end));
  const first = pre.querySelector("mark");
  if (first) requestAnimationFrame(() => first.scrollIntoView({ block: "center" }));
  v.append(pre);
}
