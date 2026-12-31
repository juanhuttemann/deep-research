// The recent runs list, deleting runs, and resuming interrupted ones.
"use strict";

// ---- recent runs ----------------------------------------------------------

function runTitle(name) {
  // The artifact name is the question with every other character a dash and
  // a hash appended: close enough to read, and exact enough to open. A
  // checkpoint adds the run's ID before ".partial.json", and a rerun of the
  // question "-N" after the hash.
  const t = name.split("/").pop().replace(/\.[0-9a-f]+\.partial\.json$/, "").replace(/\.json$/, "").replace(/-[0-9a-f]{32}(-\d+)?$/, "").replace(/-+/g, " ").replace(/(\w) s\b/g, "$1's").trim();
  return t.charAt(0).toUpperCase() + t.slice(1);
}
function ago(iso) {
  const s = (Date.now() - Date.parse(iso)) / 1000;
  if (s < 60) return "just now";
  if (s < 3600) return Math.floor(s / 60) + "m ago";
  if (s < 86400) return Math.floor(s / 3600) + "h ago";
  if (s < 172800) return "yesterday";
  return new Date(iso).toLocaleDateString(undefined, { month: "short", day: "numeric" });
}
const RUN_TEXT = { q: "run-search", model: "run-model" };
const RUN_MENUS = { mode: "run-mode", confidence: "run-confidence" };
// The dates of the period menu's "custom dates", which shows their boxes. Its
// other values are ages, sent as since.
const RUN_DATES = { since: "run-since", until: "run-until" };
const RUN_SWITCHES = { blocked: "run-blocked", incomplete: "run-incomplete" };
// runQuery is the search and filters as /api/runs takes them, "" for the
// full list.
function runQuery() {
  const p = new URLSearchParams();
  for (const [key, id] of Object.entries(RUN_TEXT)) {
    const value = $(id).value.trim();
    if (value) p.set(key, value);
  }
  for (const [key, id] of Object.entries(RUN_MENUS)) if ($(id).value) p.set(key, $(id).value);
  const period = $("run-period").value;
  if (period === "custom") {
    for (const [key, id] of Object.entries(RUN_DATES)) if ($(id).value) p.set(key, $(id).value);
  } else if (period) p.set("since", period);
  for (const [key, id] of Object.entries(RUN_SWITCHES)) if ($(id).getAttribute("aria-pressed") === "true") p.set(key, "true");
  return p.toString();
}
function clearRunQuery() {
  for (const id of Object.values(RUN_TEXT)) $(id).value = "";
  for (const id of [...Object.values(RUN_MENUS), "run-period", ...Object.values(RUN_DATES)]) $(id).value = "";
  $("run-dates").hidden = true;
  for (const id of Object.values(RUN_SWITCHES)) $(id).setAttribute("aria-pressed", "false");
}
// loadRunFilters fills the menus with the values the server filters by, once:
// one it could not get is asked for again on the next return home.
let runFiltersLoaded = false;
async function loadRunFilters() {
  if (runFiltersLoaded) return;
  try {
    const r = await fetch("/api/run-filters");
    if (!r.ok) return;
    const f = await r.json();
    if (runFiltersLoaded) return;
    runFiltersLoaded = true;
    for (const [id, values] of [["run-mode", f.modes], ["run-confidence", f.confidences]]) {
      for (const v of values || []) { const o = el("option", "", v); o.value = v; $(id).append(o); }
    }
  } catch {}
}
// runsSummary is the line over the list: how many finished runs match, those
// the server cut from the list included, and what they used in all, from the
// answer's headers. It is "" when the list already shows every run there is.
// The cost says how many runs it covers when some have no known price.
function runsSummary(headers, shown, query) {
  const total = Number(headers.get("X-Total-Count"));
  if (!total || (!query && shown >= total)) return "";
  const noun = (query ? "matching " : "") + (total === 1 ? "run" : "runs");
  const tokens = Number(headers.get("X-Total-Tokens")), priced = Number(headers.get("X-Priced-Runs"));
  // No tokens is said, as `drsh list --totals` does: only a cost is unknown.
  const parts = [(shown < total ? "Showing " + shown + " of " : "") + total + " " + noun, fmtNum(tokens) + " tokens"];
  const cost = fmtCosts(Number(headers.get("X-Total-Cost-USD")), Number(headers.get("X-Total-Search-Cost-USD")));
  if (cost) parts.push(cost + (priced < total ? " (" + priced + " of " + total + " runs priced)" : ""));
  return parts.join(" · ");
}
function showSummary(text) { $("runs-summary").textContent = text; $("runs-summary").hidden = !text; }
// noRuns is what an empty list says: what was asked for, that the runs there
// are were cut from it (summary, when interrupted ones fill it), or that there
// is nothing yet.
function noRuns(query, summary) {
  if (!query && summary) return "The newest 50 are all interrupted runs. Search or filter to find the finished ones.";
  if (!query) return "No runs yet. Your reports will appear here.";
  const p = new URLSearchParams(query), q = p.get("q"), model = p.get("model");
  p.delete("q");
  p.delete("model");
  if (model) {
    const search = q ? "match “" + q + "” and " : "";
    return "No runs " + search + "use a model matching “" + model + "”" + (p.size ? " with these filters." : ".");
  }
  if (!q) return "No runs match these filters.";
  return "No runs match \u201c" + q + "\u201d" + (p.size ? " with these filters." : ".");
}
// runsSeq numbers the list's loads, and a key typed in the search counts as
// one: an answer for anything but the latest is dropped, so the list never
// shows a search the box no longer says. runsShown is the runQuery the list
// shows, null before the first answer. fullSeq numbers the loads without a
// search or filter alone: the Interrupted runs list is drawn from the latest
// of them even when a search started before it was answered.
let runsSeq = 0, runsShown = null, fullSeq = 0;
// loadRuns lists the past runs, or those holding every word in the search
// box and passing the filters. The server goes over the whole reports
// directory before it cuts the list to 50, as a filter here could not; it
// leaves interrupted runs out of both, so their list is drawn only from the
// full one.
async function loadRuns() {
  const ul = $("runs"), query = runQuery(), seq = ++runsSeq, full = query ? 0 : ++fullSeq;
  try {
    const r = await fetch("/api/runs" + (query ? "?" + query : ""));
    if (r.status === 400) {
      // A filter it refuses, such as dates in the wrong order: it says which.
      const why = (await r.text()).trim();
      if (seq === runsSeq) { runsShown = keepRun = null; showSummary(""); ul.replaceChildren(el("li", "empty", why)); }
      return;
    }
    const all = await r.json();
    if (full && full === fullSeq) drawFull(all);
    if (seq !== runsSeq) return;
    const runs = all.filter(r => !r.interrupted);
    runsShown = query;
    keepRun = null; // its row goes with the list
    ul.replaceChildren();
    const summary = runsSummary(r.headers, runs.length, query);
    showSummary(summary);
    if (!runs.length) { ul.append(el("li", "empty", noRuns(query, summary))); return; }
    for (const r of runs) {
      const a = el("a"); a.href = "/?run=" + encodeURIComponent(r.name);
      // The run's headline when it has one; the file name read back otherwise.
      // The server numbers a question's several runs over the whole
      // directory, as /resume does; the list it sends is cut to 50.
      const note = [ago(r.modified)];
      if (r.number) note.push("run " + r.number);
      if (r.model) note.push(r.model);
      const quality = qualityNote(r);
      if (quality) note.push(quality);
      a.append(el("span", "t", r.title || runTitle(r.name)), el("span", "when", note.join(" · ")));
      const li = el("li", "saved");
      li.append(a);
      // A replay served from its own directory is listed as a run, and kept.
      if (!r.replay) li.append(deleteControl(r.title || runTitle(r.name), async () => {
        $("msg").textContent = await deleteRun(r.name, "written", r.written);
        // As for a checkpoint's discard: a search or filter leaves the full
        // list's parts alone, the box to search with among them.
        if (runQuery()) loadStopped();
        loadRuns();
      }));
      ul.append(li);
    }
  } catch { if (seq === runsSeq) { runsShown = null; showSummary(""); ul.replaceChildren(el("li", "empty", "Could not list the reports directory.")); } }
}
// qualityNote is a finished run's confidence and, when the fact-check blocked
// any, how many of its conclusions and recommendations: "high confidence · 2
// blocked", as /resume's QualityNote says it. Empty where the run's .json
// does not say (instant and older runs).
function qualityNote(r) {
  const parts = [];
  if (r.confidence) parts.push(r.confidence + " confidence");
  if (r.blocked > 0) parts.push(r.blocked + " blocked");
  return parts.join(" · ");
}
// keepRun puts back the delete button of the run asked about, null when none
// is: one question is open at a time, and Esc answers it.
let keepRun = null;
document.addEventListener("keydown", ev => {
  if (ev.key !== "Escape" || !keepRun) return;
  ev.preventDefault(); ev.stopImmediatePropagation();
  keepRun();
}, true);
// deleteControl is a delete button that asks first, in its own place, and
// calls remove once it is told to. title names the run to a screen reader.
function deleteControl(title, remove) {
  const box = el("span", "delete"), ask = el("button", "btn sm ghost", "delete");
  ask.type = "button"; ask.setAttribute("aria-label", "Delete " + title);
  ask.onclick = () => {
    if (keepRun) keepRun();
    const yes = el("button", "btn sm danger", "delete"), no = el("button", "btn sm ghost", "keep");
    yes.type = no.type = "button";
    const close = keepRun = () => {
      const back = box.contains(document.activeElement);
      keepRun = null;
      box.replaceChildren(ask);
      if (back) ask.focus();
    };
    no.onclick = close;
    yes.onclick = async () => {
      yes.disabled = no.disabled = true;
      // Past keeping: Esc is no longer an answer.
      if (keepRun === close) keepRun = null;
      await remove();
      box.replaceChildren(ask);
    };
    box.replaceChildren(el("span", "sure", "Delete this run and its files? This can't be undone."), yes, no);
    no.focus();
  };
  box.append(ask);
  return box;
}
// deleteRun deletes a finished run and returns what went wrong, "" when it is
// gone. which and value say which run the page shows under that name: one
// saved there since is not deleted in its place. Its pages staged to revisit
// go with it.
async function deleteRun(name, which, value) {
  try {
    const r = await fetch("/api/runs/" + encodeURIComponent(name) + (value ? "?" + which + "=" + encodeURIComponent(value) : ""), { method: "DELETE" });
    if (r.ok) { unstageRun(name); return ""; }
    return (await r.text()).trim() || "Could not delete the run (" + r.status + ").";
  } catch { return "Could not delete the run: the server did not answer."; }
}
// drawFull draws what only the full list says: the interrupted runs, and
// whether there is anything to search. No box over a directory with nothing
// in it; checkpoints count, as the 50 listed can all be interrupted runs,
// with finished ones only a search reaches.
function drawFull(all) {
  stoppedRuns(all.filter(r => r.interrupted));
  $("run-search").hidden = $("run-filters").hidden = !all.length;
  // A search hidden with its box would go on filtering out of sight.
  if (!all.length && (Object.values(RUN_TEXT).some(id => $(id).value) || runQuery())) { clearRunQuery(); loadRuns(); }
}
// loadStopped redraws the interrupted runs from a full list while a search
// holds the runs list.
async function loadStopped() {
  const full = ++fullSeq;
  try {
    const all = await (await fetch("/api/runs")).json();
    if (full === fullSeq) drawFull(all);
  } catch {}
}
// The search runs as you type, a moment after the last key, so a word typed
// fast asks the server once.
let runsTimer = 0;
for (const id of Object.values(RUN_TEXT)) {
  $(id).addEventListener("input", () => { runsSeq++; clearTimeout(runsTimer); runsTimer = setTimeout(loadRuns, 150); });
}
// A filter asks at once, taking along a search still waiting on its last key.
function filterRuns() { clearTimeout(runsTimer); loadRuns(); }
for (const id of [...Object.values(RUN_MENUS), ...Object.values(RUN_DATES)]) $(id).onchange = filterRuns;
$("run-period").onchange = () => {
  $("run-dates").hidden = $("run-period").value !== "custom";
  filterRuns();
};
for (const id of Object.values(RUN_SWITCHES)) $(id).onclick = () => {
  $(id).setAttribute("aria-pressed", String($(id).getAttribute("aria-pressed") !== "true"));
  filterRuns();
};
// Enter opens the top match of what the box says, waiting for that search
// when the list still shows an earlier one; Esc clears the search, and
// leaves the box when it is already empty.
$("run-search").addEventListener("keydown", async ev => {
  if (ev.isComposing) return;
  if (ev.key === "Enter") {
    ev.preventDefault();
    const query = runQuery();
    if (runsShown !== query) {
      clearTimeout(runsTimer);
      const load = loadRuns(), mine = runsSeq;
      await load;
      // A key typed or a list loaded while it waited, even one that came
      // back to the same words: the Enter was for a search since replaced.
      // Nor once the start screen is gone, as when a resumed run took it.
      if (runsSeq !== mine || $("home").hidden) return;
    }
    const a = runsShown === query && $("runs").querySelector("a");
    if (a) location.href = a.href;
  } else if (ev.key === "Escape") {
    ev.preventDefault();
    if (!$("run-search").value) { $("run-search").blur(); return; }
    $("run-search").value = "";
    clearTimeout(runsTimer);
    loadRuns();
  }
});
// "/" goes to the search from anywhere on the start screen but a field, the
// research box included: there it is part of a question.
document.addEventListener("keydown", ev => {
  if (ev.key !== "/" || $("home").hidden || $("run-search").hidden || ev.ctrlKey || ev.metaKey || ev.altKey) return;
  const t = ev.target;
  if (t && (t.isContentEditable || /^(input|textarea|select)$/i.test(t.tagName))) return;
  ev.preventDefault();
  $("run-search").focus();
});

// Interrupted runs left a checkpoint: Resume continues one without searching
// again what it searched; Discard gives that work up.
async function resumeRun(name) {
  const r = await postRun({ resume: name, ...typedCaps() });
  if (!r.ok) throw new Error((await r.text()).trim());
}
function stoppedRuns(list) {
  $("stopped-wrap").hidden = !list.length;
  $("stopped").replaceChildren(...list.map(r => {
    const li = el("li", "stopped");
    const resume = el("button", "btn sm primary", "resume"), drop = el("button", "btn sm ghost", "discard");
    holdLaunch(resume);
    resume.onclick = () => launchOnce(() => resumeRun(r.name), text => { $("msg").textContent = text; });
    drop.onclick = async () => {
      const res = await fetch("/api/runs/" + encodeURIComponent(r.name), { method: "DELETE" });
      if (!res.ok) $("msg").textContent = (await res.text()).trim();
      // A full list asked after the delete: one asked before it, answered
      // after, may still hold the checkpoint, and is older, so not drawn. A
      // search's or filter's answer leaves this list alone, so it gets one
      // of its own.
      if (runQuery()) loadStopped(); else loadRuns();
    };
    li.append(el("span", "t", runTitle(r.name)), el("span", "when", "stopped " + ago(r.modified)), resume, drop);
    return li;
  }));
}
