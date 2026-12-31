// The live frame: the stepper, calls, topics, reads, the activity tail,
// the phase views, and the handling of each --jsonl event.
"use strict";

// ---- live frame -------------------------------------------------------------

const PIPELINE = ["Plan", "Research", "Analyze", "Fact-Check", "Summarize"];
// reshaping is whether the run shown only writes a finished run's report
// again (drsh reshape): its one phase is the report's.
let reshaping = false;
function runSteps() { return reshaping ? ["Summarize"] : instantRun ? ["Research", "Answer"] : PIPELINE; }
const loadedAt = Date.now();
let calls = new Map(), phaseDetail = "";
// throttles are the latest limit line of each resource (applyThrottle,
// render.go): what the run sends at once now, held until it changes again.
let throttles = new Map();
// costCapNote is the run's "unpriced-cap" notice, kept above the limit lines
// as the terminal keeps it (throttleLines): the activity starts hidden.
let costCapNote = "";
// cancelArmed is when a first click on "cancel run" stops waiting for the
// second (confirmCancel), 0 when none waits. Declared up here: reset and
// setRunning take it back, and run before the handlers further down exist.
const CANCEL_ARM_MS = 5000;
const COSTLY_TO_CANCEL = new Set(["Analyze", "Fact-Check", "Summarize"]);
let cancelArmed = 0, cancelTimer = 0;
let running = false, startedAt = 0, endedAt = 0, phase = "", finished = false, agents = new Map(), events = 0, thoughts = [], reads = { full: 0, snippet: 0 }, revisited = 0;
// A plan-only run (the first half of Research) ends in the plan review, not
// in an outcome; its plan arrives as the plan event before its done line.
let planning = false, madePlan = null, planStamp = "";
// instantRun is set by an instant plan's plan event: the stepper shows its
// two phases, and nothing says the fact-check decided anything.
let instantRun = false;
// The clarify step (the first launch) ends in its questions, or with none in
// the plan's launch; they arrive as the clarify event before its done line.
// runAsked is the request the run's start event echoes: what the next step
// launches with.
let clarifying = false, asked = null, runAsked = null;
// askedCost is what the clarify step took, handed back with the answers so
// the run of the plan counts it.
let askedCost = null;
// refineCost is what a change that made no plan still took (the cost
// event), kept on the plan it leaves under review so the run counts it.
let refineCost = null;
// refining is a run that changes the plan under review, and refineFrom that
// plan in the tab that asked, back on screen if the change is not made.
let refining = false, refineFrom = null;
// grownNote is what the change said when it grew the plan past its tier
// (ui.GrownNote, sent as an info event with code ui.PlanGrown; the
// planner's progress lines are info events too): shown with the changed plan.
let grownNote = "";
// The plan a change was asked of, for this tab's reload while it is made:
// the run's events carry the new plan only.
function keepDraft(d) {
  try { d ? sessionStorage.setItem("refining-plan", JSON.stringify(d)) : sessionStorage.removeItem("refining-plan"); } catch {}
}
let reviewHeld = false;
function holdReview(on) { reviewHeld = $("discard").disabled = on; drawState(); }
function keptDraft(refine) {
  try { const d = JSON.parse(sessionStorage.getItem("refining-plan")); return d && d.refine === refine ? d.plan : null; } catch { return null; }
}
// ownStep is set by the tab that launched the clarify step, and only that
// tab carries on to the plan when there is nothing to ask: every tab watching
// sees the step end, and each launching the plan would pay for one apiece.
let ownStep = "";
// The plan this tab discarded, by its run's start time, so a reload does not
// bring it back. Per tab and best effort: storage can be unavailable.
function discardedPlan() { try { return sessionStorage.getItem("discarded-plan") || ""; } catch { return ""; } }

function setRunning(on) {
  running = on;
  offline = false;
  $("cancel").hidden = !on;
  if (!on) disarmCancel();
  drawState();
  if (!on && !endedAt) endedAt = Date.now();
}
// preparing is the id of the launch, of this tab or another, that the server
// holds its run slot for while its configuration loads, or "". offline is whether the
// event stream is down.
let preparing = "", offline = false;
// drawState shows what the page is doing, and what can be launched or
// cancelled meanwhile. A launch on its way is cancelled from the top bar: the
// run's own button is on a view not shown yet.
function drawState() {
  const starting = !running && !!(launching || preparing);
  $("cancel-start").hidden = !starting;
  $("new").hidden = running || starting || $("run").hidden;
  for (const b of document.querySelectorAll("#again-btn, #next button")) b.disabled = running || starting;
  for (const b of document.querySelectorAll("[data-launch]")) holdLaunch(b);
  if (starting) setState("starting", true);
  else if (offline) setState("reconnecting…", false);
  else setState(running ? "researching" : "idle", running);
}
// holdLaunch keeps a launch button, a new one too, from a second launch.
function holdLaunch(b) {
  b.dataset.launch = "";
  b.disabled = running || !!launching || !!preparing || (reviewHeld && (b.id === "start" || b.id === "refine-go"));
}
function reset() {
  // The last run's report may still be loading: its files and its fact-check
  // are not this run's.
  loadSeq++;
  // A first click on "cancel run" was for the run before; the stream
  // starting again must not leave this one a click from cancelling.
  disarmCancel();
  agents = new Map(); phase = ""; finished = false; events = 0; startedAt = Date.now(); endedAt = 0; thoughts = []; reads = { full: 0, snippet: 0 }; revisited = 0;
  acts = []; opened = new Set(); phaseAt = new Map(); view = ""; runPlan = null; runPlanSettings = null; stale = new Set();
  calls = new Map(); phaseDetail = ""; drawCalls();
  throttles = new Map(); costCapNote = ""; drawThrottles();
  $("phase-view").hidden = true; $("agents").hidden = $("activity").hidden = false;
  showTitle("", "");
  for (const id of ["question", "n-split", "agents", "sources-check", "log", "thought-log", "n-thought", "files", "exports", "outcome-msg", "outcome-tag", "mode-label", "fact-check", "pdf-pages", "image-status"]) $(id).replaceChildren();
  $("fact-check").hidden = $("pdf-pages").hidden = $("image-status").hidden = true;
  $("sources-check").hidden = $("thinking").hidden = true;
  $("n-sources").textContent = "0"; $("n-tokens").textContent = "0"; showCost(0); $("n-events").textContent = "";
  $("note").hidden = $("scrape-note").hidden = $("status").hidden = $("outcome").hidden = $("audit").hidden = true;
  $("live").hidden = false;
  closeReportTools();
  $("run-meta").hidden = false;
  // The bar already names the app; the frame's title says what the run is doing.
  $("run-title").textContent = "Researching";
  stepper();
  show("run");
}
// stepper is the terminal's phase strip (phaseStrip, render.go): a phase
// the run reached is a button that opens its view, or shuts it when open.
function stepper() {
  const steps = runSteps();
  let cur = steps.findIndex(p => p.toLowerCase() === phase.toLowerCase());
  if (phase === "Report" || finished) cur = steps.length;
  $("stepper").replaceChildren(...steps.flatMap((p, i) => {
    const [cls, mark] = i < cur ? ["done", "✓"] : i === cur ? ["current", "▸"] : ["", "·"];
    const reached = i <= cur;
    const s = el(reached ? "button" : "span", "step " + cls + (view === p ? " open" : ""), mark + " " + p);
    if (reached) {
      s.type = "button"; s.title = view === p ? "Back to the run" : "Show what " + p + " did";
      s.setAttribute("aria-pressed", String(view === p));
      s.onclick = () => openPhase(view === p ? "" : p);
    }
    return i ? [el("span", "step-sep", "─"), s] : [s];
  }));
}
function status(text) {
  // The status row is for the phases after the research, whose single model
  // calls leave the tree still (statusShown, render.go).
  if (!text || phase.toLowerCase() === "research") { $("status").hidden = true; return; }
  // A status is one line. A run recorded by drsh 0.39 or earlier has a
  // thinking model's latest reasoning after a newline; the thinking block
  // holds it whole, so the row keeps the line.
  $("status-now").textContent = text.split("\n")[0];
  $("status").hidden = false;
}
// The fact-check's parallel calls have a row each, in the order drsh names
// them, as in the terminal (callLines, calls.go): on the one status line they
// took turns, and read as one call starting over.
function call(e) {
  if (!e.call || !e.part) return;
  if (!calls.size) status(phaseDetail);
  calls.set(e.part, { ...e.call, since: (Date.parse(e.time) || Date.now()) - (e.call.seconds || 0) * 1000 });
  drawCalls();
}
function callText(c, now) {
  const judged = (c.judged || 0) + " of " + (c.asked || 0) + " judged", t = clock(now - c.since);
  if (c.state === "done") return judged;
  if (c.state === "failed") return "failed, not checked";
  if (c.state === "retrying") return "retrying, attempt " + c.attempt + " of " + c.attempts;
  const text = c.state === "thinking" ? "thinking " + t
    : c.state === "writing" ? "~" + judged
    : c.state === "stalled" ? (c.judged ? "~" + judged + " · " : "") + "no new output " + t
    : "waiting " + t;
  return c.attempt > 1 ? "attempt " + c.attempt + " · " + text : text;
}
const CALL_MARK = { done: "✓", failed: "✗", thinking: "●", writing: "●" };
function drawCalls() {
  $("calls").hidden = !calls.size || finished || !running || !!view;
  if ($("calls").hidden) return;
  $("calls").replaceChildren(...[...calls].flatMap(([part, c]) => [
    el("span", "mk " + c.state, CALL_MARK[c.state] || "○"), el("span", "nm", part), el("span", "st", callText(c, Date.now()))]));
}
// In plan order, follow-ups ("f1", "f2") after, then the conflict round's
// searches ("x1", "x2"): sub-agents report in
// parallel, and in arrival order the rows came out shuffled.
const ROUNDS = [["f", "follow-up searches for the analysis's open questions"], ["x", "searches to settle contradictions"]];
function rank(id) {
  const round = ROUNDS.findIndex(([p]) => id.startsWith(p));
  return round < 0 ? +id || 0 : (round + 1) * 1e6 + (+id.slice(1) || 0);
}
function topicOrder() { return [...agents.keys()].sort((x, y) => rank(x) - rank(y)); }
// A topic's colour and label are its place in the tree, as the terminal's
// hue and topicNumber: the label is the digit key that opens its group.
function hue(id) { const i = topicOrder().indexOf(id); return i < 0 ? "" : "hue" + (i % 6); }
function topicLabel(id) { const i = topicOrder().indexOf(id); return i < 0 ? "" : "#" + (i + 1); }
// node is the tree's row for sub-agent id, made on its first event of any
// kind (node, render.go).
function node(id, name) {
  let a = agents.get(id);
  if (!a) {
    a = { id, row: el("div", "agent"), progress: 0, sources: 0 };
    agents.set(id, a);
    const order = topicOrder(), rows = order.map(k => agents.get(k).row);
    // Unmarked, a later round's rows read as more of the plan, as in the
    // terminal. From the last round back, so the places before it hold.
    for (const [prefix, says] of ROUNDS.toReversed()) {
      const first = order.findIndex(k => k.startsWith(prefix));
      if (first >= 0) rows.splice(first, 0, el("div", "divider", says));
    }
    $("agents").replaceChildren(...rows);
    // A new row moves the ones after it: their colours and numbers follow.
    for (const v of agents.values()) if (v !== a) drawAgent(v);
  }
  if (name) a.sub_name = name;
  return a;
}
function agent(e) {
  const a = node(e.sub_id, e.sub_name);
  if (e.sub_state) a.sub_state = e.sub_state;
  if (e.line) a.line = e.line;
  if (e.progress > a.progress) a.progress = e.progress;
  // Once a topic is done no read of it is in flight (dropReads).
  if (e.sub_state === "done") dropReads(e.sub_id);
  drawAgent(a);
  touch("Research");
}
function drawAgent(a) {
  const st = a.sub_state || "queued";
  a.row.className = "agent " + st;
  const ico = st === "running" ? spin() : el("span", "ico " + st, st === "done" ? "✓" : st === "error" ? "✗" : "·");
  const p = st === "done" ? 100 : a.progress, m = el("span", "meter");
  let label = " " + String(p).padStart(3) + "%";
  if (a.sources) label += " " + String(a.sources).padStart(2) + " " + (a.sources === 1 ? "source " : "sources");
  const [full, empty] = meter(p);
  m.append(el("b", "", full), el("i", "", empty), label);
  a.row.className = "agent " + st + " " + hue(a.id);
  a.row.replaceChildren(ico, el("span", "num", topicLabel(a.id)), el("span", "nm", a.sub_name || "Topic " + a.id), m, el("span", "ln", a.line || ""));
}
// source is one domain of the run's site list, as the check before planning
// found it: read in full, from search snippets only, or not usable.
function source(e) {
  const c = e.check || {};
  const kind = c.status === "ok" ? "done" : c.status === "snippet-only" ? "partial" : "error";
  const row = el("div", "src");
  const line = c.status === "ok" ? (c.pages + (c.pages === 1 ? " page" : " pages") + " found · read " + fmtNum(c.chars) + " characters")
    : c.status + (c.detail ? " — " + c.detail : "");
  row.append(el("span", "ico " + kind, kind === "done" ? "✓" : kind === "partial" ? "~" : "✗"), el("span", "nm", c.domain || e.domain || ""), el("span", "ln", line));
  row.title = c.sample || "";
  $("sources-check").append(row);
  $("sources-check").hidden = false;
  pushAct(e, "", (kind === "error" ? "✗ " : "✓ ") + (c.domain || "") + " " + c.status, { cls: kind === "error" ? "rd" : "ok" });
}
// think adds a piece of a streamed call's reasoning to the thinking block: a
// call's first piece opens its section, headed by the phase it thinks for.
function think(e) {
  // A reader scrolled up to read stays where they are; one at the bottom
  // follows the reasoning as it arrives. Measured before a section is added.
  const box = $("thought-log"), follow = box.scrollHeight - box.scrollTop - box.clientHeight < 24;
  const ph = e.phase || "model", part = e.part || "", sub = e.sub_id || "";
  // Parallel calls (fact-check parts, or research sub-topics) stream
  // interleaved: route by sub_id (which separates same-name topics) and part,
  // not to whichever section came last.
  const key = sub || part;
  let s = key ? thoughts.findLast(t => t.phase === ph && t.sub === sub && t.part === part) : thoughts[thoughts.length - 1];
  if (!s || e.status === "start" || s.phase !== ph || s.sub !== sub || s.part !== part) {
    // An analysis asked again, or a topic's replacement call, is a second call.
    const n = thoughts.filter(t => t.phase === ph && t.sub === sub && t.part === part).length + 1;
    s = { phase: ph, sub, part, text: document.createTextNode("") };
    const body = el("div", "thought-text");
    body.append(s.text);
    box.append(el("div", "thought-head", ph + (part ? " · " + part : "") + (n > 1 ? " · call " + n : "")), body);
    thoughts.push(s);
  }
  s.text.appendData(s.text.length ? e.detail || "" : (e.detail || "").replace(/^\s+/, ""));
  if (follow) box.scrollTop = box.scrollHeight;
  s.words = (s.text.data.match(/\S+/g) || []).length;
  const words = thoughts.reduce((n, t) => n + (t.words || 0), 0);
  $("n-thought").textContent = "· " + ph.toLowerCase() + " · " + fmtNum(words) + (words === 1 ? " word" : " words");
  // A phase's view shows the reasoning in its place.
  $("thinking").hidden = !!view;
}
// Opened, the block starts at the latest reasoning; closed, it could not
// follow.
$("thinking").ontoggle = () => { if ($("thinking").open) $("thought-log").scrollTop = $("thought-log").scrollHeight; };
// scraped counts the pages read in full and the snippets read instead. Only
// snippets, several in, with a scraper set up, means the scraper is not
// answering: said while the run can still be cancelled, not after it has
// checked every claim against a line or two.
function scraped(e) {
  if (e.status === "ok") reads.full++;
  else if (e.status === "degraded" && !e.coverage) reads.snippet++;
  else return;
  const warn = !reads.full && reads.snippet >= 5 && scraperSet();
  $("scrape-note").hidden = !warn;
  $("scrape-note").textContent = warn ? "No page read in full yet: " + reads.snippet + " sources were search snippets only. " +
    setup.pages + " may be down; drsh doctor checks it." : "";
}
// ---- the terminal's activity tail and phase views ----------------------------
// Ported from internal/ui: tail.go (groups), render.go (rows, reads, hues)
// and phaseview.go (phase views). docs/surfaces.md lists each feature with
// the function it mirrors and its data-feature marker here: change both
// surfaces or neither.
const ACT_KEEP = 5000, OPEN_ROWS = 200;
// acts are the tail's rows (activity, render.go): at (ms into the run), sub,
// text, the phase it fell in, and for a page's read its url and status.
let acts = [], opened = new Set(), phaseAt = new Map(), view = "", runPlan = null, drawPending = false;
// stale are the phases whose view changed since it was drawn: an open view
// is rebuilt only when its own phase changed, not for every event (a
// Research view of thousands of rows redrawn per reasoning token).
let stale = new Set();
function touch(p) { stale.add(p || phase); redraw(); }

function pushAct(e, sub, text, extra) {
  if (!text) return;
  acts.push({ at: e.time ? Date.parse(e.time) - startedAt : 0, sub: sub || "", text, phase, ...extra });
  if (acts.length > ACT_KEEP) acts.splice(0, acts.length - ACT_KEEP);
  events++;
  touch(phase);
}
// pushRead adds the row of a page being read, named by host and path: two
// pages of one site read as the same page twice.
function pushRead(e) {
  let page = e.domain || "";
  try { const u = webURL(e.url); if (u.host) page = u.host + decodeURIComponent(u.pathname).replace(/\/+$/, ""); } catch {}
  pushAct(e, e.sub_id, page.replace(/[\u0000-\u001f\u007f]/g, ""), { url: e.url });
}
// settleRead turns the row of the page a verify reports on into its dot, in
// place: a row for the read and another for how it went filled the tail
// twice as fast.
function settleRead(e) {
  const a = acts.findLast(a => a.url === e.url && a.sub === (e.sub_id || "") && !a.status);
  if (!a) return false;
  if (["ok", "degraded", "dropped"].includes(e.status)) { a.status = e.status; a.coverage = e.coverage; }
  else if (e.line) { a.url = ""; a.text = e.line; }
  else acts.splice(acts.indexOf(a), 1);
  touch(a.phase);
  return true;
}
// dropReads removes sub's reads still spinning: once its search returned,
// what is left was fetched past the budget and will never be verified.
function dropReads(sub) { acts = acts.filter(a => !(a.sub === (sub || "") && a.url && !a.status)); }
// sourceEvent is applySourceEvent (render.go): a topic's search, read,
// verify and citation move its tree row and its group in the tail.
function sourceEvent(e) {
  if (e.sub_id) {
    const a = node(e.sub_id, e.sub_name);
    if (a.sub_state !== "done" && a.sub_state !== "error") a.sub_state = "running";
    if (e.line) a.line = e.line;
    if (e.type === "citation") a.sources++;
    drawAgent(a);
    touch("Research");
  } else if (e.type === "citation") revisited++;
  if (e.type === "read" && e.url) pushRead(e);
  else if (e.type === "verify" && settleRead(e)) {}
  else {
    if (e.type === "search") dropReads(e.sub_id);
    pushAct(e, e.sub_id, e.line);
  }
}
// footer splits the total as the terminal's footer does, once the
// follow-up or the conflict round has cited anything.
function footer() {
  let f = 0, x = 0;
  for (const [id, a] of agents) {
    if (id.startsWith("f")) f += a.sources;
    else if (id.startsWith("x")) x += a.sources;
  }
  const total = +$("n-sources").textContent || 0;
  $("n-split").textContent = sourceSplit(total, revisited, f, x);
}
// sourceSplit is the terminal's (render.go): the revisits are not the
// plan's searches, and counted in them the planned figure was too high.
function sourceSplit(total, revisited, followUp, conflict) {
  if (!revisited && !followUp && !conflict) return "";
  const parts = [];
  if (revisited) parts.push(revisited + " revisited");
  parts.push(Math.max(total - revisited - followUp - conflict, 0) + " planned");
  if (followUp) parts.push(followUp + " follow-up");
  if (conflict) parts.push(conflict + " conflict");
  return " (" + parts.join(" + ") + ")";
}
function redraw() {
  if (drawPending) return;
  drawPending = true;
  requestAnimationFrame(() => { drawPending = false; drawTail(); drawView(); });
}
// groupActs files each known topic's rows under one header placed where its
// first row fell; the run's own rows stand alone (groupActs, tail.go).
function groupActs() {
  const items = [], at = new Map();
  for (const a of acts) {
    if (!a.sub || !agents.has(a.sub)) { items.push({ act: a }); continue; }
    let i = at.get(a.sub);
    if (i === undefined) { i = items.length; at.set(a.sub, i); items.push({ sub: a.sub, rows: [] }); }
    items[i].rows.push(a);
  }
  return items;
}
function drawTail() {
  $("n-events").textContent = acts.length ? "· " + acts.length : "";
  const box = $("log");
  if (!$("activity").open) return;
  const follow = !reveal && box.scrollHeight - box.scrollTop - box.clientHeight < 24;
  const focused = document.activeElement && document.activeElement.dataset && document.activeElement.dataset.sub;
  box.replaceChildren(...groupActs().flatMap(it => it.sub ? topicGroup(it) : [actRow(it.act)]));
  if (focused) { const h = box.querySelector(`.head[data-sub="${CSS.escape(focused)}"]`); if (h) h.focus({ preventScroll: true }); }
  if (follow) box.scrollTop = box.scrollHeight;
  // A topic just opened shows from its header: following the newest rows
  // scrolled the header it was opened by out of sight.
  const h = reveal && box.querySelector(`.head[data-sub="${CSS.escape(reveal)}"]`);
  if (h) box.scrollTop = h.offsetTop - box.offsetTop;
  reveal = "";
}
function actRow(a, cls) {
  const r = el("div", "act" + (cls ? " " + cls : ""));
  r.append(el("span", "t", clock(a.at)), actText(a));
  return r;
}
// topicGroup is a group's header (topicHead, tail.go): its time, label, a
// mark that says whether it is open, its name in its colour, its row count
// and, while shut, its latest row; open, its rows follow it.
function topicGroup(it) {
  const open = opened.has(it.sub), last = it.rows[it.rows.length - 1], a = agents.get(it.sub);
  const head = el("div", "act head " + hue(it.sub));
  head.dataset.sub = it.sub; head.tabIndex = 0;
  head.setAttribute("role", "button"); head.setAttribute("aria-expanded", String(open));
  head.append(el("span", "t", clock(last.at)), el("span", "num", topicLabel(it.sub)), el("span", "mark", open ? "▿" : "▹"),
    el("span", "nm", a.sub_name || "Topic " + it.sub), el("span", "cnt", String(it.rows.length)));
  if (!open) head.append(actText(last, "latest"));
  head.onclick = () => toggleTopic(it.sub);
  head.onkeydown = ev => { if (ev.key === "Enter" || ev.key === " ") { ev.preventDefault(); toggleTopic(it.sub); } };
  if (!open) return [head];
  const rows = it.rows.slice(-OPEN_ROWS), out = [head];
  if (rows.length < it.rows.length) out.push(el("div", "act earlier", "… " + (it.rows.length - rows.length) + " earlier"));
  return out.concat(rows.map(r => actRow(r, "sub")));
}
let reveal = "";
function toggleTopic(id) {
  if (opened.has(id)) opened.delete(id); else { opened.add(id); reveal = id; }
  // A topic opened with the tail hidden shows it: the click asked to see it.
  $("activity").open = true;
  redraw();
}
// actText is a row's text, a read's behind its spinner or dot, the rest
// told apart as the terminal's styleRow tells them.
function actText(a, cls) {
  const s = el("span", "x" + (cls ? " " + cls : ""));
  if (a.url) {
    const [dot, says] = { ok: ["ok", "read in full"], degraded: ["warn", { abstract_only: "abstract only", inaccessible: "paper not accessible" }[a.coverage] || "search snippet only"], dropped: ["bad", "dropped"] }[a.status] || [];
    let mark = spin();
    if (dot) { mark = el("span", "dot " + dot, "●"); mark.title = says; mark.setAttribute("aria-label", says); }
    s.append(mark, " ", dot === "ok" || dot === "warn" ? link(a.url, a.text) : a.text);
    return s;
  }
  const t = a.text;
  if (a.cls) s.append(el("span", a.cls, t));
  else if (t.startsWith("▸ ")) s.append(el("span", "cy", "▸"), " ", el("b", "", t.slice(2)));
  else if (t.startsWith("! ")) s.append(el("span", "rd", "!"), " ", t.slice(2));
  else if (t.startsWith("Searching: ")) s.append(el("span", "dim", "search"), "  ", t.slice("Searching: ".length));
  else if (a.info || !a.sub || t.startsWith("= ")) s.append(el("span", "dim", t));
  else s.append(t);
  return s;
}
$("activity").ontoggle = () => redraw();

// openPhase shows a phase's view in place of the tree and the tail, or the
// run again for "" (clickStripLocked and ClosePhase, phaseview.go).
function openPhase(p) {
  view = p;
  $("phase-view").hidden = !p;
  // The view holds the phase's reasoning too.
  $("agents").hidden = $("activity").hidden = $("thinking").hidden = !!p;
  drawCalls();
  if (!p) $("thinking").hidden = !thoughts.length;
  $("pv-body").replaceChildren();
  pvFollow = p.toLowerCase() === phase.toLowerCase() && running;
  stepper();
  drawView(true);
  if (!p) return;
  if (!pvFollow) $("pv-body").scrollTop = 0;
}
let pvFollow = false;
$("pv-close").onclick = () => openPhase("");
function drawView(force) {
  if (!view) return;
  // The title's "running" clock moves only with phases, which touch().
  if (!force && !stale.has(view) && !stale.has("")) { stale.clear(); return; }
  stale.clear();
  const at = phaseAt.get(view), next = nextPhaseAt(view);
  $("pv-title").replaceChildren(el("b", "", view),
    el("span", "dim", at === undefined ? "" : "started " + clock(at) + (next !== undefined ? " · took " + clock(next - at) : " · running")));
  const box = $("pv-body"), follow = pvFollow || box.scrollHeight - box.scrollTop - box.clientHeight < 24;
  const rows = view === "Plan" ? planView() : view === "Research" ? researchView() : phaseRows();
  rows.push(...reasoningView());
  if (!rows.length) rows.push(el("div", "dim-row", "nothing recorded for this phase yet"));
  box.replaceChildren(...rows);
  if (follow && view.toLowerCase() === phase.toLowerCase() && running) box.scrollTop = box.scrollHeight;
  pvFollow = false;
}
// nextPhaseAt is when the phase after p started, which ended it (phaseEnd).
function nextPhaseAt(p) {
  const steps = runSteps(), i = steps.indexOf(p);
  if (i >= 0 && i + 1 < steps.length && phaseAt.has(steps[i + 1])) return phaseAt.get(steps[i + 1]);
  // A run that ended, cancelled and failed ones too, ended its last phase.
  if (!running && endedAt && startedAt && p.toLowerCase() === phase.toLowerCase()) return endedAt - startedAt;
  return undefined;
}
function pvRow(...parts) { const r = el("div", "act"); r.append(...parts); return r; }
function labelled(label, text) { return pvRow(el("span", "lab", label), el("span", "x", text)); }
// phaseRows are the run's own rows from the view's phase (phaseRows).
function phaseRows() {
  return acts.filter(a => a.phase === view && (!a.sub || !agents.has(a.sub))).map(a => actRow(a));
}
// planView is the plan the run follows: its reading, settings and sites,
// then each sub-topic in its colour with its notes, search and terms.
// runPlanSettings is the server's reading of the run's plan: its review
// settings and budget, fetched once when the plan arrives.
let runPlanSettings = null;
async function loadPlanSettings(p) {
  runPlanSettings = null;
  try {
    const r = await fetch("/api/plan", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ plan: p, key: "", value: "" }) });
    if (!r.ok || runPlan !== p) return;
    const got = await r.json();
    if (runPlan === p && Array.isArray(got.settings)) { runPlanSettings = got; touch("Plan"); }
  } catch {}
}
function planView() {
  const p = runPlan;
  if (!p) return phaseRows();
  const out = [];
  for (const c of p.clarifications || []) out.push(c.question ? labelled("read as", c.question + " " + c.answer) : labelled("refined", c.answer));
  // The review settings as the server draws them (ReviewSettings, the
  // terminal's briefSettingsRow), then the budget.
  const perTopic = (runPlanSettings && runPlanSettings.per_topic) ||
    Math.max(Math.floor((p.max_sources || 0) / Math.max((p.sub_topics || []).length, 1)), 1);
  const set = runPlanSettings ? runPlanSettings.settings.flatMap(st => {
    const o = st.choices.find(c => c.value === st.value);
    return [el("span", "dim", st.label + " "), (o ? o.label : st.value) + "   "];
  }) : [el("span", "dim", "depth "), (p.instant ? "instant" : (p.depth || {}).key || "standard") + "   "];
  const row = el("div", "act"), x = el("span", "x");
  x.append(...set, el("span", "dim", "max sources "), String(p.max_sources || 0) + "   ", el("span", "dim", "per sub-agent "), String(perTopic));
  row.append(x);
  out.push(row);
  if ((p.domains || []).length) out.push(labelled("only from", p.domains.join(", ")));
  const n = (p.sub_topics || []).length;
  out.push(el("div", "gap"), pvRow(el("span", "cy", n + (n === 1 ? " sub-topic" : " sub-topics") + (p.scope ? " · " + p.scope + " question" : ""))));
  (p.sub_topics || []).forEach((t, i) => {
    const head = pvRow(el("span", "hn", "#" + (i + 1)), el("span", "nm", t.name));
    head.classList.add("hue" + (i % 6));
    out.push(el("div", "gap"), head);
    if (t.notes) out.push(pvRow(el("span", "x ind", t.notes)));
    if (t.query) out.push(labelled("search", t.query));
    if ((t.terms || []).length) out.push(labelled("terms", t.terms.join(" · ")));
  });
  return out;
}
// researchView is the research's own rows, then every topic's rows under
// its name, all of them (researchView).
function researchView() {
  const out = phaseRows();
  for (const id of topicOrder()) {
    const a = agents.get(id), st = a.sub_state || "queued";
    const head = pvRow(el("span", "hn", topicLabel(id)),
      st === "running" ? spin() : el("span", "ico " + st, st === "done" ? "✓" : st === "error" ? "✗" : "·"),
      el("span", "nm", a.sub_name || "Topic " + id), el("span", "dim", a.sources + (a.sources === 1 ? " source" : " sources")));
    head.classList.add(hue(id));
    out.push(el("div", "gap"), head, ...acts.filter(r => r.sub === id).map(r => actRow(r)));
  }
  return out;
}
// reasoningView is the phase's calls' reasoning, whole, each call under its
// part's name when the phase ran several.
function reasoningView() {
  const ts = thoughts.filter(t => t.phase === view);
  if (!ts.length) return [];
  const out = [el("div", "gap"), pvRow(el("span", "cy", "reasoning"))];
  for (const t of ts) {
    if (t.part) out.push(el("div", "gap"), pvRow(el("b", "", t.part)));
    out.push(el("div", "reason", t.text.data));
  }
  return out;
}
// The terminal's keys: a digit opens or shuts that topic's group, a shows
// or hides the tail, and Esc shuts a phase's view before anything else.
// Never while typing, and only on the live frame.
document.addEventListener("keydown", ev => {
  if ($("run").hidden || $("live").hidden || ev.ctrlKey || ev.metaKey || ev.altKey) return;
  const t = ev.target;
  if (t && (t.isContentEditable || /^(input|textarea|select)$/i.test(t.tagName))) return;
  if (ev.key === "Escape" && view) { ev.preventDefault(); openPhase(""); return; }
  if (view) return;
  if (ev.key === "a") { $("activity").open = !$("activity").open; return; }
  if (/^[1-9]$/.test(ev.key)) {
    const id = topicOrder()[+ev.key - 1];
    if (id) toggleTopic(id);
  }
});
// showTitle heads the run with the planner's headline and the question under
// it, or with the question alone when the run has no headline (ReportTitle).
function showTitle(title, question) {
  const q = (question || "").replace(/\s+/g, " ").trim(), t = (title || "").replace(/\s+/g, " ").trim();
  const titled = !!t && t.toLowerCase() !== q.toLowerCase();
  $("question").textContent = titled ? t : q;
  $("question").classList.toggle("titled", titled);
  $("question-sub").textContent = titled ? q : "";
  $("question-sub").hidden = !titled;
}
// throttle keeps a change of the run's limits under the tree, in drsh's own
// words (agent.Throttle.Text), and adds it to the phase's rows: a lowered
// limit slows the run, and unsaid it read as a run that had stalled.
function throttle(e) {
  if (!e.throttle || !e.detail) return;
  throttles.set(e.throttle.resource, e.detail);
  drawThrottles();
  pushAct(e, "", e.detail, { info: true });
}
function drawThrottles() {
  const lines = ["model", "search", "papers"].filter(r => throttles.has(r)).map(r => el("div", "throttle", "⇣ " + throttles.get(r)));
  if (costCapNote) lines.unshift(el("div", "throttle cost-cap", "! " + costCapNote));
  $("throttles").replaceChildren(...lines);
  $("throttles").hidden = !lines.length;
}
function handle(e) {
  if (!startedAt && e.time) startedAt = Date.parse(e.time) || Date.now();
  // Running totals ride on more than token and citation events: the final
  // count is on the report event, and reading only those two left the frame
  // at the analysis's 21k while the run's report said 89k.
  if (e.sources) $("n-sources").textContent = e.sources;
  if (e.tokens) $("n-tokens").textContent = fmtNum(e.tokens);
  if (e.cost_usd) showCost(e.cost_usd, e.search_cost_usd);
  if (e.sources || e.type === "citation") footer();
  switch (e.type) {
  case "start":
    // Its preparing is over, which the stream says only after these lines: a
    // step done by then had its next one refused.
    preparing = "";
    watching = e.watch || "";
    reset(); setRunning(true); drawWatching(); loadSetup();
    planning = !!e.plan_only; madePlan = null; planStamp = e.time; instantRun = false; reshaping = !!e.reshape;
    clarifying = !!e.clarify_only; asked = null; askedCost = null; refineCost = null; reviewCost = null; grownNote = ""; runAsked = e; drawCostNote();
    refining = planning && !!e.refine;
    holdReview(false);
    if (!refining) { refineFrom = null; keepDraft(null); }
    if (planning) $("run-title").textContent = refining ? "Changing the plan" : "Planning";
    if (reshaping) $("run-title").textContent = "Reshaping the report";
    if (clarifying) { $("run-title").textContent = "Checking the question"; status("Checking what the question leaves open…"); }
    startedAt = Date.parse(e.time) || Date.now();
    // A run launched from an edited plan names its question in the plan
    // event, which follows.
    showTitle("", e.question || (e.resume || e.reshape ? runTitle(e.resume || e.reshape) : ""));
    showRunReading([]);
    $("mode-label").textContent = reshaping ? "" : (e.mode || "standard") + " mode";
    phase = reshaping ? "" : "Plan"; stepper();
    // The model's own status replaces this once the plan call streams.
    if (planning) status(refining ? "Changing the plan: " + e.refine : "Planning the sub-topics…");
    // The sites are checked before anything else: no model call until then.
    if (e.domains && e.domains.length) status("Checking " + e.domains.length + (e.domains.length === 1 ? " site…" : " sites…"));
    break;
  case "source": source(e); break;
  case "clarify": if (clarifying) { asked = e.questions || []; askedCost = e.cost || null; } break;
  case "cost": if (refining) refineCost = e.cost || null; break;
  case "plan":
    if (planning) madePlan = e.plan;
    instantRun = !!e.plan.instant; runPlan = e.plan; stepper(); loadPlanSettings(e.plan); touch("Plan");
    showTitle(e.plan.title, e.plan.question);
    showRunReading(e.plan.clarifications);
    $("mode-label").textContent = e.plan.instant ? "instant" : e.plan.depth.key + " mode";
    break;
  case "phase":
    phase = e.phase; phaseDetail = e.detail || "";
    calls = new Map(); drawCalls();
    // The research starts again for the follow-up round; it is still the
    // research, timed from its first start (phaseLog).
    if (!phaseAt.has(e.phase)) phaseAt.set(e.phase, e.time ? Date.parse(e.time) - startedAt : 0);
    stepper();
    // A phase without a detail clears the last one: "Checking 3 sites…" stayed
    // up through the whole of Research.
    status(e.detail || "");
    // The reasoning after the first line is the status row's, not the log's.
    pushAct(e, "", e.detail ? "▸ " + e.detail.split("\n")[0] : "");
    break;
  case "info":
    if (refining && e.code === "plan-grown") grownNote = e.detail || "";
    if (e.code === "unpriced-cap") { costCapNote = e.detail || ""; drawThrottles(); }
    if (e.transient) { if (!calls.size) status(e.detail); } else pushAct(e, e.sub_id, e.detail, { info: true });
    break;
  case "subagent": agent(e); break;
  case "call": call(e); break;
  case "throttle": throttle(e); break;
  case "thinking": think(e); touch(e.phase); break;
  // A citation has no row: its read's green dot already says it was kept.
  case "citation": sourceEvent(e); footer(); break;
  case "search": case "read": sourceEvent(e); break;
  case "verify": scraped(e); sourceEvent(e); break;
  case "error":
    if (e.sub_id) { const a = node(e.sub_id, e.sub_name); a.line = e.detail; drawAgent(a); }
    pushAct(e, e.sub_id, "! " + e.detail);
    break;
  case "done": done(e); break;
  // What the review of the plan this run made has spent (its image check),
  // from whichever tab checked: the server puts it after the run, so a
  // reload or another tab, whose check finds the model cached and spends
  // nothing, still launches the plan with it.
  case "review_cost":
    if (e.plan === planStamp) {
      reviewCost = laterCost(reviewCost, e.cost);
      if (brief) brief.cost = laterCost(brief.cost, e.cost);
    }
    break;
  }
}
setInterval(() => {
  if ($("run").hidden || !startedAt || permalink) return;
  $("elapsed").textContent = clock((running ? Date.now() : endedAt || Date.now()) - startedAt);
  if (calls.size) drawCalls();
}, 500);

function done(e) {
  finished = e.status === "complete" || e.status === "incomplete";
  endedAt = Date.parse(e.time) || Date.now();
  setRunning(false);
  // Stop watching leaves the run going elsewhere: nothing here ended.
  if (watching && e.status === "left") { show("home"); return; }
  // Opened by askAgain on a saved run's page: a plan or questions left
  // from before would cover the question filled in. A reload opens them.
  if (again && endedAt < loadedAt) { show("home"); return; }
  if (planning) reviewCaps = capsOf(runAsked);
  // A made plan is a step, not a result: a reload while it waits for review
  // opens the review again, unless this tab discarded it.
  if (planning && e.status === "complete" && madePlan) {
    if (planStamp === discardedPlan()) { show("home"); return; }
    // A change to the plan was launched from the plan, not from the
    // question: what the plan was asked with stays.
    if (refining) { refineFrom = null; keepDraft(null); $("refine-text").value = ""; } else planAsked = runAsked;
    showBrief(madePlan);
    if (refining && grownNote) $("brief-msg").textContent = grownNote;
    return;
  }
  // A change that failed or was cancelled leaves the plan it was asked of,
  // as it stood here: to the run view, the plan under review was lost.
  const draft = refining && !refineFrom && planStamp !== discardedPlan() ? keptDraft(runAsked.refine) : null;
  if (refining && (refineFrom || draft)) {
    if (refineFrom) { brief = refineFrom; refineFrom = null; show("brief"); }
    else { showBrief(draft); $("refine-text").value = runAsked.refine; }
    // The change was billed though it made no plan: the plan carries it on.
    if (refineCost) brief.cost = laterCost(brief.cost, refineCost);
    $("brief-msg").textContent = e.status === "cancelled" ? "Cancelled; the plan is as it was." : "Could not change the plan (" + (e.detail || e.status) + "); it is as it was.";
    return;
  }
  if (clarifying && e.status === "complete" && asked) {
    if (planStamp === discardedPlan()) { show("home"); return; }
    if (asked.length) { showQuestions(runAsked, asked, null, false, askedCost); return; }
    // Nothing to ask: the plan is made straight away, by the tab that asked
    // for the check, and neither by another tab nor by a reload.
    if (ownStep && ownStep === runAsked.launch) {
      ownStep = "";
      const req = runAsked, cost = askedCost;
      // The step can end before the answer to its own launch is read.
      Promise.resolve(launching && launching.done).then(() => launchOnce(() => launchPlan(req, { questions: [], answers: [], cost }, null, true), () => {}, true));
      return;
    }
    show("home"); return;
  }
  // A run that ended before this page opened is history: it is in Recent
  // runs, and the page opens on the start screen rather than on it. A page of
  // one watched run is there to show it, ended or not.
  if (endedAt < loadedAt && !watchPage) { show("home"); return; }
  stepper(); status(""); drawCalls(); touch("");
  $("run-title").textContent = (reshaping ? "Reshape " : "Research ") + (e.status || "ended");
  $("outcome").hidden = false;
  $("outcome-tag").replaceChildren(tag(OUTCOME[e.status] || ["off", e.status]));
  const msg = $("outcome-msg");
  msg.replaceChildren();
  if (e.detail) {
    // The tag already says the run failed; the CLI's prefix only repeats it.
    const d = e.detail.replace(/^research failed: /, "");
    msg.append(el("span", "", d.charAt(0).toUpperCase() + d.slice(1)));
  }
  else if (e.status === "complete" && instantRun) msg.append(el("strong", "", "The answer is ready."), " It was written in one pass and not fact-checked.");
  else if (e.status === "complete" && reshaping) msg.append(el("strong", "", "The rewritten report is ready."), " The one it came from is in Recent runs.");
  else if (e.status === "complete") msg.append(el("strong", "", "The report is ready."), " Audit shows what the fact-check decided.");
  // The downloads go in the header, from loadAudit; this box keeps the link
  // back to the run.
  for (const p of e.artifacts || []) {
    // Every artifact is written straight into the reports directory, which
    // is what /reports/ serves.
    // A watched run's are in its own folder, which serve names by its id.
    const name = (watching ? WATCHED + watching + "/" : "") + artifactName(p);
    if (!name.endsWith(".json") || name.endsWith(".trace.json")) continue;
    const perma = el("a", "btn sm", "permalink"); perma.href = "/?run=" + encodeURIComponent(name);
    $("files").append(perma);
    loadAudit(name);
  }
}

// exports offers the run's files in its header, on a run that just ended and
// on one opened later alike: below the live frame they sat out of sight, and
// a run opened from Recent runs had none. Only files that exist are offered:
// the PDF is skipped when it could not be typeset.
//
// A saved edit has its own files: its .md and .pdf are offered, never the
// original's in their place, and one that could not be written is not
// offered at all. The .json is the original run's audit either way.
async function exports(name, hasMd, rev, seq) {
  const stem = name.replace(/\.json$/, "");
  const edited = rev && rev.revision > 0;
  // An edit's files are named bare, in the folder of the run they are of.
  const dir = runDir(name);
  const files = { md: edited ? dir + rev.md : hasMd && stem + ".md", pdf: edited ? dir + rev.pdf : stem + ".pdf", json: name };
  const url = f => "/reports/" + encodeURIComponent(f);
  const pdf = !!files.pdf && await fetch(url(files.pdf), { method: "HEAD" }).then(r => r.ok, () => false);
  if (seq !== loadSeq) return;
  const links = [["md", !!files.md], ["pdf", pdf], ["json", true]].filter(([, ok]) => ok).map(([ext]) => {
    const a = el("a", "btn sm", ext); a.href = url(files[ext]);
    // The name alone: a browser saves "<stem>/<stem>.pdf" as "<stem>_<stem>.pdf".
    if (ext !== "json") a.download = files[ext].split("/").pop();
    return a;
  });
  $("exports").replaceChildren(el("span", "k", "download"), ...links);
}
