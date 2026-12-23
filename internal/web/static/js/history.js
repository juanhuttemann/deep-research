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
// runsSeq numbers the list's loads, and a key typed in the search counts as
// one: an answer for anything but the latest is dropped, so the list never
// shows a search the box no longer says. runsShown is the search the list
// shows, null before the first answer. fullSeq numbers the loads without a
// search alone: the Interrupted runs list is drawn from the latest of them
// even when a search started before it was answered.
let runsSeq = 0, runsShown = null, fullSeq = 0;
// loadRuns lists the past runs, or those holding every word in the search
// box. The server searches the whole reports directory before it cuts the
// list to 50, as a filter here could not; it leaves interrupted runs out of
// a search, so their list is drawn only from the full one.
async function loadRuns() {
  const ul = $("runs"), q = $("run-search").value.trim(), seq = ++runsSeq, full = q ? 0 : ++fullSeq;
  try {
    const all = await (await fetch("/api/runs" + (q ? "?q=" + encodeURIComponent(q) : ""))).json();
    if (full && full === fullSeq) drawFull(all);
    if (seq !== runsSeq) return;
    const runs = all.filter(r => !r.interrupted);
    runsShown = q;
    keepRun = null; // its row goes with the list
    ul.replaceChildren();
    if (!runs.length) { ul.append(el("li", "empty", q ? "No runs match \u201c" + q + "\u201d." : "No runs yet. Your reports will appear here.")); return; }
    for (const r of runs) {
      const a = el("a"); a.href = "/?run=" + encodeURIComponent(r.name);
      // The run's headline when it has one; the file name read back otherwise.
      // The server numbers a question's several runs over the whole
      // directory, as /resume does; the list it sends is cut to 50.
      const quality = qualityNote(r);
      a.append(el("span", "t", r.title || runTitle(r.name)), el("span", "when", ago(r.modified) + (r.number ? " · run " + r.number : "") + (quality ? " · " + quality : "")));
      const li = el("li", "saved");
      li.append(a);
      // A replay served from its own directory is listed as a run, and kept.
      if (!r.replay) li.append(deleteControl(r.title || runTitle(r.name), async () => {
        $("msg").textContent = await deleteRun(r.name, "written", r.written);
        // As for a checkpoint's discard: a search leaves the full list's
        // parts alone, the box to search with among them.
        if ($("run-search").value.trim()) loadStopped();
        loadRuns();
      }));
      ul.append(li);
    }
  } catch { if (seq === runsSeq) { runsShown = null; ul.replaceChildren(el("li", "empty", "Could not list the reports directory.")); } }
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
// saved there since is not deleted in its place.
async function deleteRun(name, which, value) {
  try {
    const r = await fetch("/api/runs/" + encodeURIComponent(name) + (value ? "?" + which + "=" + encodeURIComponent(value) : ""), { method: "DELETE" });
    return r.ok ? "" : (await r.text()).trim() || "Could not delete the run (" + r.status + ").";
  } catch { return "Could not delete the run: the server did not answer."; }
}
// drawFull draws what only the full list says: the interrupted runs, and
// whether there is anything to search. No box over a directory with nothing
// in it; checkpoints count, as the 50 listed can all be interrupted runs,
// with finished ones only a search reaches.
function drawFull(all) {
  stoppedRuns(all.filter(r => r.interrupted));
  $("run-search").hidden = !all.length;
  // A search hidden with its box would go on filtering out of sight.
  if (!all.length && $("run-search").value) { $("run-search").value = ""; loadRuns(); }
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
$("run-search").addEventListener("input", () => { runsSeq++; clearTimeout(runsTimer); runsTimer = setTimeout(loadRuns, 150); });
// Enter opens the top match of what the box says, waiting for that search
// when the list still shows an earlier one; Esc clears the search, and
// leaves the box when it is already empty.
$("run-search").addEventListener("keydown", async ev => {
  if (ev.isComposing) return;
  if (ev.key === "Enter") {
    ev.preventDefault();
    const q = $("run-search").value.trim();
    if (runsShown !== q) {
      clearTimeout(runsTimer);
      const load = loadRuns(), mine = runsSeq;
      await load;
      // A key typed or a list loaded while it waited, even one that came
      // back to the same words: the Enter was for a search since replaced.
      // Nor once the start screen is gone, as when a resumed run took it.
      if (runsSeq !== mine || $("home").hidden) return;
    }
    const a = runsShown === q && $("runs").querySelector("a");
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
      // search's answer leaves this list alone, so it gets one of its own.
      if ($("run-search").value.trim()) loadStopped(); else loadRuns();
    };
    li.append(el("span", "t", runTitle(r.name)), el("span", "when", "stopped " + ago(r.modified)), resume, drop);
    return li;
  }));
}
