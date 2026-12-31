// A finished run: loading its sidecar, reshape and compare, revisions, the
// report and its charts, and the report/audit view controls.
"use strict";

// ---- audit: the sidecar's decision, claims, verdicts and pages --------------

let meta = null, selected = null, reportMd = null, reportImages = undefined;
// loadSeq numbers the report loads: a load answered after another run was
// opened, or after the report was edited, is dropped rather than shown over
// it.
let loadSeq = 0;
// get fetches one file as text: its body, or null and the status that says
// why not, 0 for a connection that dropped. It never rejects, so each of the
// two loads below fails alone and says so. One not done within ms, when given,
// counts as dropped.
async function get(url, ms) {
  // Kept when the body then cannot be read: it still says whose that was.
  let run = "", replay = false;
  try {
    const r = await fetch(url, ms ? { signal: AbortSignal.timeout(ms) } : {});
    run = r.headers.get("X-Drsh-Run") || "";
    replay = !!r.headers.get("X-Drsh-Replay");
    return { status: r.status, run, replay, body: r.ok ? await r.text() : null };
  } catch { return { status: 0, run, replay, body: null }; }
}
// isRunMeta reports whether v has the shape of a finished run's .json sidecar
// (ui.Meta): a JSON object with a non-empty question, string-typed version/
// depth/report when present, and at least one of a valid RFC3339 timestamp, a
// non-empty report string, or a citations field. Plans, clarifying questions,
// and arbitrary JSON objects fail here before any secondary requests are made.
const RFC3339 = /^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})$/i;
function isRunMeta(v) {
  if (!v || typeof v !== "object" || Array.isArray(v)) return false;
  if (typeof v.question !== "string" || !v.question.trim()) return false;
  if ("version" in v && v.version !== null && typeof v.version !== "string") return false;
  if ("depth" in v && v.depth !== null && typeof v.depth !== "string") return false;
  if ("report" in v && v.report !== null && typeof v.report !== "string") return false;
  if ("citations" in v && v.citations !== null && !Array.isArray(v.citations)) return false;
  let hasTs = false;
  if ("timestamp" in v && v.timestamp !== null) {
    if (typeof v.timestamp !== "string" || !RFC3339.test(v.timestamp) || Number.isNaN(Date.parse(v.timestamp))) return false;
    hasTs = true;
  }
  const hasReport = typeof v.report === "string" && v.report.trim() !== "";
  const hasCitations = "citations" in v;
  return hasTs || hasReport || hasCitations;
}
// chatWait is how long, in milliseconds, a report waits for its conversation,
// which it can be read without: a response that never ends must not keep it.
const chatWait = 5000;
async function loadAudit(name) {
  const seq = ++loadSeq;
  const url = "/reports/" + encodeURIComponent(name);
  closeReportTools();
  const fail = msg => {
    meta = null; reportMd = null; reportImages = undefined;
    disableAsk();
    // Not the last run's report and audit under this run's header.
    $("audit").hidden = true;
    $("exports").replaceChildren(); showFactCheck(null); showPages(null);
    if ($("live").hidden) $("run-meta").hidden = true;
    $("outcome").hidden = false;
    $("outcome-tag").replaceChildren(tag(["bad", "error"]));
    $("outcome-msg").textContent = msg;
  };
  const audit = await get(url);
  if (seq !== loadSeq) return;
  if (audit.body === null) {
    fail("Could not load " + url + (audit.status ? " (" + audit.status + ")" : "") + ".");
    return;
  }
  let parsed = null;
  try { parsed = JSON.parse(audit.body); } catch { parsed = null; }
  if (!isRunMeta(parsed)) {
    fail(name + " is not a finished research run.");
    return;
  }
  // The revision has the report as a document, title, answer and citations.
  // Fetched now, so Copy writes to the clipboard within the click. The .md is
  // only offered as a download: it does not say which run it is of.
  const [hasMd, revision, chat] = await Promise.all([
    fetch("/reports/" + encodeURIComponent(name.replace(/\.json$/, ".md")), { method: "HEAD" }).then(r => r.ok, () => false),
    get("/api/revision/" + encodeURIComponent(name)),
    // A watched run takes no questions: the model that would answer them
    // is serve's, not the one the run used.
    isWatched(name) ? Promise.resolve({ status: 0, run: "", body: null }) : get("/api/chat/" + encodeURIComponent(name), chatWait),
  ]);
  if (seq !== loadSeq) return;
  if (revision.status === 400 || revision.status === 422) {
    fail(name + " is not a finished research run.");
    return;
  }
  // Another run was written over it between the requests: what is of that one
  // would be shown, and its questions sent, as this one's.
  // A conversation that did not come and names no run, as a replay's, which has
  // none, has no questions to mix up: the report is shown without it.
  const other = ofAnother(chat.run || chat.body !== null ? [revision, chat] : [revision], audit.run);
  if (other) {
    fail(name + " " + other + " while it was loading; reload the page.");
    return;
  }
  const rev = revisionIn(revision);
  meta = parsed;
  reportImages = rev && "images" in rev ? rev.images : undefined;
  // Copy gives what the revision's response gives, or nothing: with the report
  // not loaded, the .json's text would be copied from another response, in
  // another form, beside the error that says there is none.
  reportMd = rev ? rev.markdown ?? meta.report : "";
  resetAsk(name);
  // Sent with each question and edit (web.Loaded): the name alone does not
  // tell this run from another written over it.
  askRun.loaded = audit.run;
  askRun.hasMd = hasMd; askRun.revision = rev ? rev.revision || 0 : 0;
  showTurns(askRun, chat);
  showRevision(rev);
  exports(name, hasMd, rev, seq);
  showFactCheck(meta);
  showPages(meta, rev && rev.revision, reportImages);
  // An empty one is a complete run whose summarizer wrote nothing. A failure
  // is said in the report's place, not passed off as that.
  if (rev) renderReport(rev.html || "", rev.cited);
  else renderReport("", "", "Could not load the report" + (revision.status ? " (" + revision.status + ")" : "") + ". Audit still shows what the fact-check decided.");
  renderAudit(isWatched(name));
  // The run's own events name neither its headline nor its question.
  if (reshaping) { showTitle(meta.title, meta.question); showRunReading(meta.clarifications); }
  // A watched run's report is read here, never changed: its folder is the
  // harness's.
  $("ask-card").hidden = isWatched(name);
  if (isWatched(name)) return;
  $("again-btn").hidden = false;
  offerReshape(rev);
  if (!audit.replay) offerDelete(name, meta.title || meta.question, audit.run);
  offerCompare(name, seq);
}
// ---- reshape and compare --------------------------------------------------

// shape is the reshape form's choices by setting key.
let shape = {};
function closeReportTools() {
  compareSeq = null;
  for (const id of ["again-btn", "reshape-btn", "compare-btn", "reshape", "compare-pick", "compare"]) $(id).hidden = true;
  for (const id of ["reshape-btn", "compare-btn"]) $(id).setAttribute("aria-expanded", "false");
  $("reshape-msg").textContent = $("delete-msg").textContent = "";
  $("delete-run").hidden = true; $("delete-run").replaceChildren();
  keepRun = null;
}
// offerDelete puts the delete button by the open report's other tools.
function offerDelete(name, title, loaded) {
  const control = deleteControl(title, async () => {
    $("delete-msg").textContent = "";
    const wrong = await deleteRun(name, "loaded", loaded);
    // Another run was opened or started here meanwhile.
    if (!control.isConnected) return;
    $("delete-msg").textContent = wrong;
    if (wrong) return;
    // Replaced: Back would open a run that is gone.
    if (permalink) location.replace("/"); else show("home");
  });
  $("delete-run").hidden = false;
  $("delete-run").replaceChildren(control);
}
function toggleTool(btn, panel) {
  const open = $(panel).hidden;
  $(panel).hidden = !open;
  $(btn).setAttribute("aria-expanded", String(open));
}
// offerReshape draws the form from the settings the server sends with a
// report that can be written again, at the values it was written with. It
// sends none with one that cannot be.
function offerReshape(rev) {
  const list = (rev && rev.reshape) || [];
  shape = Object.fromEntries(list.map(st => [st.key, st.value]));
  const draw = () => $("reshape-settings").replaceChildren(...list.map(st => settingControl({ ...st, value: shape[st.key] }, "r-", (k, v) => {
    const excluded = excludedBy(st, v);
    shape[k] = v;
    if (Object.keys(excluded).some(ek => shape[ek] !== excluded[ek])) { Object.assign(shape, excluded); draw(); }
  })));
  draw();
  $("reshape-btn").hidden = !list.length;
}
$("reshape-btn").onclick = () => toggleTool("reshape-btn", "reshape");
$("reshape").onsubmit = ev => {
  ev.preventDefault();
  const run = askRun;
  if (!run) return;
  $("reshape-msg").textContent = "";
  launchOnce(async () => {
    const r = await postRun({ reshape: run.name, settings: shape });
    if (!r.ok) throw new Error((await r.text()).trim() || "status " + r.status);
    // A saved run's own page follows no events: it becomes the main one
    // where it stands. Loading that instead could take longer than the one
    // call, and the run be over, or another begun, when it arrived.
    if (permalink) {
      permalink = null;
      window.history.pushState(null, "", "/");
      window.addEventListener("popstate", () => location.reload());
      followEvents();
    }
  }, text => { $("reshape-msg").textContent = text; });
};

// askAgain fills the start screen in with question and the open run's sites,
// and starts nothing: "run again" with the run's own question, a further
// search in the Audit with itself. A saved run's own page follows no events,
// so it hands them to the main page.
function askAgain(question) {
  const run = { question, domains: meta.domains || [] };
  if (!permalink) { show("home"); fillAgain(run); return; }
  try { sessionStorage.setItem("run-again", JSON.stringify(run)); } catch {}
  location.href = "/";
}
$("again-btn").onclick = () => askAgain(meta.question);

function reportURL(name) { return "/reports/" + name.split("/").map(encodeURIComponent).join("/"); }
function compareLabel(r) {
  return r.label + (r.model ? " · " + r.model : "");
}
// Both sides start with the open report, then follow the picker.
let comparable = [];
// The server orders exact matches first, including replays.
async function offerCompare(name, seq) {
  const r = await get("/api/compare/" + encodeURIComponent(name));
  if (seq !== loadSeq) return;
  let runs = [];
  try { runs = JSON.parse(r.body) || []; } catch {}
  // Either side can be any of them: two replays are compared with each other
  // as well as with the report they came from.
  comparable = [{ name, question: meta.question, model: meta.model, label: "this report" }, ...runs.map(o => ({
    ...o, label: (o.replay ? "replay" : "report") + (o.number ? " " + o.number : "") + " · " + ago(o.modified)
  }))];
  for (const id of ["compare-left", "compare-right"]) $(id).replaceChildren(...comparable.map(o => {
    const op = el("option", "", compareLabel(o) + " · " + o.question);
    op.value = o.name;
    return op;
  }));
  $("compare-list").replaceChildren(...comparable.slice(1).map(o => {
    const b = el("button"), li = el("li");
    li.dataset.search = [o.question, o.title, o.model, o.label].join(" ").toLowerCase();
    b.type = "button";
    b.append(el("span", "t", compareLabel(o) + " · " + o.question));
    b.onclick = () => { $("compare-left").value = name; $("compare-right").value = o.name; showCompare(); };
    li.append(b);
    return li;
  }));
  $("compare-btn").hidden = !runs.length;
}
function filterComparisons() {
  const words = $("compare-search").value.toLowerCase().trim().split(/\s+/);
  let matched = false;
  for (const li of $("compare-list").children) {
    li.hidden = !words.every(word => li.dataset.search.includes(word));
    if (!li.hidden) matched = true;
  }
  $("compare-empty").hidden = matched;
}
$("compare-search").oninput = filterComparisons;
$("compare-btn").onclick = () => {
  toggleTool("compare-btn", "compare-pick");
  if (!$("compare-pick").hidden) {
    $("compare-search").value = "";
    filterComparisons();
  }
};
$("compare-left").onchange = $("compare-right").onchange = () => showCompare();
$("compare-close").onclick = () => { compareSeq = null; $("compare").hidden = true; $("audit").hidden = false; };
$("compare-cite").onclick = () => { toggleCitations(); showCompare(); };
async function showCompare() {
  const seq = loadSeq, picked = ["compare-left", "compare-right"].map(id => comparable.find(o => o.name === $(id).value));
  $("compare-msg").textContent = "";
  $("compare-facts").replaceChildren(); $("compare-reports").replaceChildren();
  if ($("compare").hidden) $("compare-cite").hidden = true;
  $("compare-cite").setAttribute("aria-pressed", String(citing));
  $("compare-pick").hidden = $("reshape").hidden = $("audit").hidden = true;
  $("compare-btn").setAttribute("aria-expanded", "false"); $("reshape-btn").setAttribute("aria-expanded", "false");
  $("compare").hidden = false;
  const pick = compareSeq = {};
  const sides = await Promise.all(picked.map(o => compareSide(o.name, o.label, citing)));
  if (seq !== loadSeq || pick !== compareSeq) return;
  if (sides.includes(null)) { $("compare-cite").hidden = true; $("compare-msg").textContent = "Could not load " + picked[sides.indexOf(null)].name + "."; return; }
  // As in the Audit, the estimated cost is a column only where a run was priced.
  const priced = sides.some(s => num(s.run.cost_usd));
  const cols = COMPARED.filter(([k]) => k !== "cost" || priced);
  const head = el("tr"), thead = el("thead"), body = el("tbody");
  head.append(...["", ...cols.map(([k]) => k)].map(k => el("th", "", k)));
  thead.append(head);
  for (const s of sides) {
    const tr = el("tr");
    tr.append(el("th", "", s.label), ...cols.map(([, f]) => el("td", "", f(s.run))));
    body.append(tr);
  }
  $("compare-facts").replaceChildren(thead, body);
  $("compare-cite").hidden = !sides.some(s => s.html);
  $("compare-reports").replaceChildren(...sides.map(s => {
    const a = el("article", "card prose");
    a.append(el("p", "compare-name", s.label), el("p", "compare-question", s.run.question));
    if (s.html) a.append(inert(s.html, s.run, s.dir)); else a.append(el("p", "muted", "This run has no report."));
    return a;
  }));
}
// compareSeq is the comparison asked for last: an answer for another is dropped.
let compareSeq = null;
async function compareSide(name, label, citations = citing) {
  const query = citations ? "?citations=1" : "";
  const [saved, report] = await Promise.all([get(reportURL(name)), get("/api/report/" + encodeURIComponent(name) + query)]);
  let run = null;
  try { run = JSON.parse(saved.body); } catch {}
  // 404 is a run with no report; anything else is a report not loaded.
  if (!isRunMeta(run) || (report.body === null && report.status !== 404)) return null;
  return { label, run, html: report.body, dir: runDir(name) };
}
// COMPARED is what the comparison says of each run above its report.
const COMPARED = [
  ["model", m => m.model || "–"],
  ["date", m => m.timestamp ? kbDate(m.timestamp) : "–"],
  ["format", m => {
    if (m.instant) return "instant";
    const s = m.report_spec || {};
    return [s.format || "standard", s.words ? s.words + " words" : "", s.pages ? s.pages + (s.pages === 1 ? " page" : " pages") : "", s.tables ? "tables: " + s.tables : ""].filter(Boolean).join(", ");
  }],
  ["confidence", m => m.confidence || "–"],
  ["blocked", m => m.instant || !m.analysis ? "–" : auditUnits(m.analysis).filter(([, u]) => u.blocked).length],
  ["claims supported", m => {
    const cs = (m.analysis || {}).claims || [];
    return cs.filter(c => c.status === "supported").length + "/" + cs.length;
  }],
  ["sources", m => String(m.sources || (m.citations || []).length)],
  ["tokens", m => fmtNum(m.tokens)],
  ["cost", m => fmtCosts(num(m.cost_usd), num(m.search_cost_usd)) || "–"],
  ["time", m => m.stages && m.stages.length ? clock(m.stages.reduce((t, s) => t + (s.wall_ms || 0), 0)) : "–"],
];
// ofAnother is what is wrong when the responses (get) are not all of the run
// named run, by the server's X-Drsh-Run, "" when they are. One that does not
// say counts: the server could not read the run, or saw it replaced meanwhile.
function ofAnother(responses, run) {
  const not = responses.filter(r => r.run !== run);
  return !not.length ? "" : not.some(r => r.run) ? "was replaced by another run" : "was replaced or could not be read again";
}
// revisionIn is the run's report in effect and which revision it is, by
// /api/revision's response, null when the server cannot say (the original's
// files are offered then).
function revisionIn(r) {
  try { return r.body === null ? null : JSON.parse(r.body); } catch { return null; }
}
// showRevision says when the report shown is a saved edit, with the undo.
function showRevision(rev) {
  const n = rev ? rev.revision || 0 : 0;
  $("revised").hidden = !n;
  if (!n) return;
  $("revised-msg").textContent = "Revision " + n + ", edited in conversation" + (rev.saved ? " " + ago(rev.saved) : "") +
    ". The audit is the original run's fact-check; the edits were not checked.";
}
// reloadReport shows the report in effect again after an edit was saved or
// undone, keeping the conversation.
async function reloadReport(run) {
  const seq = ++loadSeq, name = run.name;
  run.reloading = true;
  const revision = await get("/api/revision/" + encodeURIComponent(name));
  // A later load has taken over, and ends it.
  if (seq !== loadSeq) return;
  run.reloading = false;
  const other = ofAnother([revision], run.loaded);
  if (other) {
    $("ask-msg").textContent = "The report " + other + "; reload the page.";
    return;
  }
  const rev = revisionIn(revision);
  // What is shown and what Copy gives stay as they are, together.
  if (!rev) {
    $("ask-msg").textContent = "The report could not be loaded again; reload the page.";
    return;
  }
  reportMd = rev.markdown ?? "";
  reportImages = "images" in rev ? rev.images : undefined;
  // Another tab may have saved or undone since: it is this one that is shown.
  run.revision = rev.revision || 0;
  showRevision(rev);
  showPages(meta, run.revision, reportImages);
  exports(name, run.hasMd, rev, seq);
  renderReport(rev.html || "", rev.cited);
}
// The server renders the report's and the answers' Markdown; it is still
// model and web text, so it is parsed inert, images go (a remote one is a
// beacon), and every link is rebuilt through link()'s http(s)-only rule.
// The one image kept is a chart this run drew: its name is in the run's own
// list (meta.analysis.charts), and it is rebuilt as a fresh <img> on the
// reports directory, nothing of the original's attributes kept but its alt.
// run and dir are the run the text is of and the folder its files are in;
// by default the loaded run's, as a run's or replay's charts are beside it.
function inert(html, run = meta, dir = runDir(askRun && askRun.name)) {
  const t = document.createElement("template");
  t.innerHTML = html;
  const charts = drawnCharts(run);
  const images = approvedImages(run);
  for (const img of t.content.querySelectorAll("img")) {
    const src = img.getAttribute("src") || "";
    const key = images.has(src) ? src : decodeImageSrc(src);
    if (!charts.has(src) && !images.has(key)) { img.remove(); continue; }
    const chart = document.createElement("img");
    chart.className = "chart";
    chart.alt = img.getAttribute("alt") || "";
    // Fetched by its full name, as its run's .json is: a watched run's
    // folder is reached through it alone.
    chart.src = "/reports/" + encodeURIComponent(dir + (charts.has(src) ? src : key));
    img.replaceWith(chart);
  }
  for (const a of t.content.querySelectorAll("a")) {
    // The label keeps its markup ("**Qwen**"); only the link is rebuilt.
    const l = link(a.getAttribute("href"), "");
    l.replaceChildren(...a.childNodes);
    a.replaceWith(l);
  }
  return t.content;
}
function decodeImageSrc(src) {
  try { return src.split("/").map(decodeURIComponent).join("/"); } catch { return src; }
}
function approvedImages(run) {
  return new Set((run?.images?.approved || []).filter(im =>
    im?.verdict === "approved" && /^[a-f0-9]{64}$/.test(im.sha256) &&
    typeof im.file === "string" && /^[^/\\:]+\.assets\/image-[a-f0-9]{64}\.png$/.test(im.file) &&
    im.file.endsWith("/image-" + im.sha256 + ".png")).map(im => im.file));
}
// drawnCharts are the file names of the charts the run drew.
function drawnCharts(run) {
  const charts = ((run && run.analysis) || {}).charts || [];
  return new Set(charts.map(c => c && c.file).filter(f => typeof f === "string" && /^chart-[0-9a-f]{16}\.svg$/.test(f)));
}
// citing is whether the reading view shows the report's source links, kept
// for every report opened in this browser. shownReport is the report's two
// renderings, cited "" when the server has no other than the plain one, and
// toggles whether citing shows links that are not shown without. The view is
// drawn from cited either way: the plain one can have claim IDs left in, and
// source groups with a line break or emphasis. Both came with one revision, so
// switching asks the server for nothing.
let citing = false, shownReport = { html: "", cited: "", toggles: false, error: "" };
try { citing = localStorage.getItem("citations") === "1"; } catch {}
// shownBody is the report to show, with its source links or without.
function shownBody(links = citing) {
  const run = reportImages !== undefined && meta ? { ...meta, images: reportImages } : meta;
  return shownReport.cited ? citedBody(shownReport.cited, links, run) : inert(shownReport.html, run);
}
function fillReport() {
  $("cite").setAttribute("aria-pressed", String(citing));
  $("compare-cite").setAttribute("aria-pressed", String(citing));
  const body = shownBody();
  if (shownReport.toggles && !citing && !hasLabel(body)) body.append(el("p", "muted", "This report has only citations. Turn on citations to see them."));
  if (shownReport.error) body.append(el("p", "muted", shownReport.error));
  $("report").replaceChildren(body);
}
function toggleCitations() {
  citing = !citing;
  try { localStorage.setItem("citations", citing ? "1" : "0"); } catch {}
  fillReport();
}
// citedBody is the cited report without the source groups, marked by the
// server: all of them, or with links those in which none opens, as inert() has
// made plain text of such links.
function citedBody(html, links, run) {
  const body = inert(html, run);
  for (const g of body.querySelectorAll(".source-group")) if (!links || ![...g.querySelectorAll("a")].some(hasLabel)) g.remove();
  return body;
}
// hasLabel is whether a link, or a report, has anything to see: text, or a
// chart, the one image inert() keeps.
function hasLabel(a) { return !!a.textContent.trim() || !!a.querySelector("img"); }
// linksShown are the links a reader can see and open, address and label:
// inert() turns one that is not http(s) into plain text.
function linksShown(body) {
  return [...body.querySelectorAll("a")].filter(hasLabel).map(a => a.href + "\n" + a.textContent.trim()).join("\n");
}
function renderReport(html, cited, error) {
  shownReport = { html, cited: cited || "", toggles: false, error: error || "" };
  const toggles = shownReport.toggles = linksShown(shownBody(true)) !== linksShown(shownBody(false));
  // A report with nothing to read, nor links to show, leaves the audit alone.
  $("view-bar").hidden = !hasLabel(shownBody()) && !toggles && !error;
  fillReport();
  showView();
}
function showView() {
  const report = $("v-report").checked && !$("view-bar").hidden;
  $("report").hidden = !report;
  $("audit-body").hidden = report;
  $("cite").hidden = !report || !shownReport.toggles;
}

// ---- controls -------------------------------------------------------------

for (const r of document.querySelectorAll("input[name=view]")) r.onchange = showView;
$("cite").onclick = toggleCitations;
