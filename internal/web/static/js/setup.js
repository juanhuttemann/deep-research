// The views, the start screen's settings chips, model menu and theme, the
// launch, the knowledge base and its staged revisits, and the search scope.
"use strict";

// ---- views ----------------------------------------------------------------

function show(view) {
  $("home").hidden = view !== "home";
  $("brief").hidden = view !== "brief";
  $("clarify").hidden = view !== "clarify";
  $("run").hidden = view !== "run";
  drawState();
  drawCostNote();
  // The start screen opens on the whole list: the Interrupted runs list is
  // drawn only from it, so a search or filter kept from before would leave it stale.
  if (view === "home") { watching = ""; drawWatching(); clearRunQuery(); loadRunFilters(); loadRuns(); loadLive(); loadSetup(); $("q").focus(); }
  checkReviewModel();
}
// watching is the live spool id of the run shown when it is one serve
// watches rather than runs: one a harness started with live_runs on. It is
// shown read-only: no cancel, no questions, no edits.
let watching = "";
const WATCHED = "live/";
// isWatched is whether name is a watched run's file, "live/<id>/<file>".
function isWatched(name) { return !!name && name.startsWith(WATCHED); }
// watchedDir is where a watched run's files are named from, "" for any other.
function watchedDir(name) { return isWatched(name) ? runDir(name) : ""; }
// runDir is the folder a run's files are named from, with its slash: the
// run's own folder ("<stem>/"), a replay's directory, a watched run's
// "live/<id>/" with either; "" for a run saved straight in the reports
// directory.
function runDir(name) { return name ? name.slice(0, name.lastIndexOf("/") + 1) : ""; }
// openableRun is whether path, a run's file in the reports directory as the
// knowledge base names it, is one the page opens: a bare name, or a run in
// its own folder, "<stem>/<stem>.json", as the server's isRunName takes one.
// A harness's folder of runs, one level down, is not.
function openableRun(path) {
  if (!path || path.includes("\\")) return false;
  const parts = path.split("/");
  if (parts.length === 1) return true;
  const [dir, file] = parts;
  return parts.length === 2 && dir !== "" && !dir.startsWith(".") && dir !== "replay" && dir !== "live" && file === dir + ".json";
}
// artifactName is a run's .json, at path p on the machine that saved it, by
// its name in the reports directory: "<stem>/<stem>.json" for one saved in a
// folder of its own, as drsh saves every run but a replay.
function artifactName(p) {
  const parts = p.split(/[\\/]/), base = parts.pop(), dir = parts.pop();
  return dir && dir + ".json" === base ? dir + "/" + base : base;
}
function drawWatching() {
  $("watching").hidden = !watching;
  if (watching) $("setup").hidden = true;
  if (!cancelArmed) $("cancel").textContent = watching ? "stop watching" : "cancel run";
}
// loadLive lists the runs serve can watch, while the start screen is open.
let liveSeq = 0;
async function loadLive() {
  const seq = ++liveSeq;
  let runs = [];
  try { runs = await (await fetch("/api/live")).json() || []; } catch { runs = []; }
  if (seq !== liveSeq) return;
  $("live-wrap").hidden = !runs.length;
  $("live-runs").replaceChildren(...runs.map(r => {
    const a = el("a"); a.href = "#";
    a.append(el("span", "t", r.question || "a run started elsewhere"), el("span", "when", "started " + ago(r.started)));
    a.onclick = async ev => {
      ev.preventDefault();
      const got = await fetch("/api/watch", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ id: r.id }) }).catch(() => null);
      if (!got || !got.ok) $("msg").textContent = got ? (await got.text()).trim() : "Could not watch the run: the server did not answer.";
    };
    const li = el("li", "saved");
    li.append(a);
    return li;
  }));
}
setInterval(() => { if (!$("home").hidden) loadLive(); }, 2000);

// loadSetup shows the model and the search a run launched now uses. The
// server reads its configuration again when a file of it changes, so this is
// asked again whenever a run starts, the start screen opens or a model is
// picked. A configuration that does not load says why.
let setup = null, setupAsked = 0, setupLatest = null, setupFetch = null, setupError = "";
// startSettings are the form's choices by setting key, drawn from the list
// /api/info serves at the values a run started now takes; the server turns
// each into its flag, as the terminal's /commands do.
const startSettings = {};
// startList is the start settings as served, for their defaults and labels.
let startList = [];
// mainSetting names the setting on the composer's row, the depth; the rest
// are under "settings".
function mainSetting(st) { return st.key === "mode"; }
// impliedBefore holds, while an option that implies others is chosen (the
// instant depth), each implied setting's value before it, as the terminal's
// start screen keeps them: another depth puts back those not changed since.
let impliedBefore = null;
function drawStart() {
  // The settings the chosen depth holds (instant's, at their least) cannot
  // be changed under it: another depth changes them.
  const held = {};
  for (const st of startList) Object.assign(held, (st.choices.find(c => c.value === startSettings[st.key]) || {}).implies || {});
  const control = st => settingControl({ ...st, value: startSettings[st.key] }, "m-", setStart, st.key in held);
  $("start-settings").replaceChildren(...startList.filter(mainSetting).map(control));
  $("more-settings").replaceChildren(...startList.filter(st => !mainSetting(st)).map(control));
}
// setStart takes a choice, and what its option implies for the others
// (the served option's implies): the rule is the server's, not a copy here.
function setStart(k, v) {
  // The value it has already: instant again would put the bundle back over
  // a setting changed since.
  if (startSettings[k] === v) return;
  const st = startList.find(s => s.key === k), opt = st && st.choices.find(c => c.value === v);
  startSettings[k] = v;
  chosen.add(k);
  const excluded = Object.entries(excludedBy(st, v)).filter(([ek, ev]) => startSettings[ek] !== ev);
  for (const [ek, ev] of excluded) { startSettings[ek] = ev; chosen.add(ek); }
  if (excluded.length) drawStart();
  if (opt && opt.implies) {
    const snap = !impliedBefore;
    if (snap) impliedBefore = {};
    for (const [ik, iv] of Object.entries(opt.implies)) {
      if (snap) impliedBefore[ik] = { before: startSettings[ik], set: iv };
      startSettings[ik] = iv;
    }
    drawStart();
  } else if (impliedBefore && st && st.choices.some(c => c.implies)) {
    for (const [ik, s] of Object.entries(impliedBefore)) if (startSettings[ik] === s.set) startSettings[ik] = s.before;
    impliedBefore = null;
    drawStart();
  }
  showChanged();
  if (k === "images") {
    // A pending pick will check this choice when the refresh finishes.
    if (v === "on") {
      if (!uncheckedPick) verifyStartVision();
    } else {
      visionSeq++;
      visionCheck = Promise.resolve(true);
      clearImageError("msg");
    }
  }
}
// imageErrors is the image check's last error in each message line it writes
// to ("msg", "brief-msg"). Left there, it said images had failed beside a
// later check that passed. The line is shared, so only that text is cleared:
// a launch's error or the plan-grown note stays.
const imageErrors = {};
function showImageError(id, text) { $(id).textContent = imageErrors[id] = text; }
function clearImageError(id) {
  if ($(id).textContent === imageErrors[id]) $(id).textContent = "";
}
let visionCheck = Promise.resolve(true), visionSeq = 0;
function verifyStartVision() {
  const seq = ++visionSeq;
  const p = (async () => {
    try {
      const r = await fetch("/api/vision", { method: "POST" });
      if (seq !== visionSeq) return true;
      if (r.ok || r.status === 404 || r.status === 501) { clearImageError("msg"); return true; }
      showImageError("msg", (await r.text()).trim() || "Vision verification failed.");
      const st = startList.find(s => s.key === "images");
      startSettings.images = "off";
      if (st && st.value === "on") chosen.add("images"); else chosen.delete("images");
      drawStart();
      showChanged();
      return false;
    } catch { return true; }
  })();
  visionCheck = p;
  return p;
}
// A pick outside the start screen or an images-on review waits for a screen
// that can decide whether to check it and where to count the spending.
let uncheckedPick = false;
// The brief outlives the plan's launch, so only the visible review can
// charge the check to the plan.
function checkReviewModel() {
  if (uncheckedPick && !$("brief").hidden && brief && !brief.instant && brief.report?.images) {
    return recheckBriefImages();
  }
}
let maxRevisits = 10;
// takeSettings puts the settings as served now in the form. One the reader
// chose stays, unless the server no longer takes it: concurrency past a
// ceiling since lowered would be refused at launch. The rest follow the
// configuration.
const chosen = new Set();
let servedList = "[]";
function takeSettings(list) {
  const served = JSON.stringify(list);
  if (served === servedList) return;
  servedList = served;
  startList = list;
  for (const st of list) {
    const k = st.key;
    // Under an option that implies it, the form holds the implied value, and
    // the reader's is the one that comes back after it.
    const under = impliedBefore && impliedBefore[k];
    if (!takes(st, under ? under.before : startSettings[k])) chosen.delete(k);
    if (under && !chosen.has(k)) under.before = st.value;
    if (under ? !takes(st, startSettings[k]) : !chosen.has(k)) startSettings[k] = st.value;
    offer(st, startSettings[k]);
    if (under) offer(st, under.before);
  }
  drawStart();
  showChanged();
}
// takes and offer are ui.Setting's accepts and withValue, by the bounds the
// setting is served with: a count takes any whole number in them, and one
// that is the value has to be among the choices to show as chosen.
function takes(st, v) {
  if (st.choices.some(c => c.value === v)) return true;
  return !!st.count && /^\d+$/.test(v) && +v >= (st.min || 0) && (!st.max || +v <= st.max);
}
function offer(st, v) {
  if (st.choices.some(c => c.value === v)) return;
  const i = st.choices.findIndex(c => +c.value > +v);
  st.choices.splice(i < 0 ? st.choices.length : i, 0, { value: v, label: v });
}
// fitting is settings as a launch made now may send them: a step that
// follows an earlier one (the plan after the questions, the run after the
// plan) carries that one's values, and one the server no longer takes gives
// way to the configured.
async function fitting(settings) {
  await freshSetup();
  const now = { ...settings };
  for (const st of startList) if (st.key in now && !takes(st, String(now[st.key]))) now[st.key] = st.value;
  return now;
}
async function fittingPlan(plan) {
  if (!plan.concurrency) return plan;
  return { ...plan, concurrency: +(await fitting({ concurrency: plan.concurrency })).concurrency };
}
// freshSetup brings the form up to the configuration a launch would meet, or
// throws why it could not: a launch does not go out on an older one.
async function freshSetup() {
  if (!await unlessCancelled(loadSetup())) throw new Error(setupError || "The server did not answer.");
}
// loadSetup is whether the configuration now is on the page. A later call
// stops the one before it, which is then done when the later one is: settled
// at once, it let a launch waiting on it go out with the settings from before
// both, and left to run, it held that launch after the later one's answer.
function loadSetup() {
  if (setupFetch) setupFetch.abort();
  setupFetch = new AbortController();
  return setupLatest = askSetup(++setupAsked, setupFetch.signal);
}
async function askSetup(ask, stopped) {
  try {
    // A server that never answers must not hold a launch for good. Loading
    // may run key commands, of 10 seconds each.
    const r = await fetch("/api/info", { signal: AbortSignal.any([stopped, AbortSignal.timeout(60000)]) });
    const s = r.ok ? await r.json() : null, err = r.ok ? "" : (await r.text()).trim();
    // An answer overtaken by a later question is of an older configuration.
    if (ask !== setupAsked) return setupLatest;
    if ($("msg").textContent === setupError) $("msg").textContent = "";
    setupError = err;
    if (err) {
      $("msg").textContent = err;
      fillChip("setup-model", "not usable", err);
      $("setup").hidden = !!watching;
      return false;
    }
    if (s.max_revisits > 0) maxRevisits = s.max_revisits;
    takeSettings((s.settings || []).filter(st => st.start));
    drawRevisits();
    served = s;
    drawCaps();
    // Only the winning refresh knows what the start form shows. Publish
    // visionCheck before resolving setup so even a launch that overtook
    // the return home waits for the probe.
    if (uncheckedPick && !$("home").hidden) {
      uncheckedPick = false;
      if (startSettings.images === "on") verifyStartVision();
    }
    if (!s.model) return true;
    fillChip("setup-model", s.model, "Model " + (s.line || s.model));
    markVendor($("setup-model").querySelector(".v"), s.model);
    setup = s;
    fillChip("setup-search", searchChip(s), "Search: " + s.search + "\nPage text: " + s.pages);
    $("setup-search").classList.toggle("chain", s.search.includes(thenEngine));
    $("setup").hidden = !!watching;
    return true;
  } catch { return ask !== setupAsked ? setupLatest : false; }
}
// launching is the launch this page is making, from the press to the server's
// answer. Both the refresh before it and the server's own loading of the
// configuration can wait on a password manager, so all of it can be
// cancelled, and no other launch is made meanwhile: every request to
// /api/run goes through launchOnce and postRun, and every button that makes
// one is marked data-launch. say shows why a launch failed.
let launching = null;
const CANCELLED = "The run was cancelled before it started.";
// follows is a launch that goes on from a step of this tab: another tab's in
// the slot is the server's to refuse, and said.
async function launchOnce(launch, say, follows) {
  if (launching || (!follows && (running || preparing))) return;
  const l = launching = { id: Date.now().toString(36) + Math.random().toString(36).slice(2), cancelled: false, posted: false, stop: null };
  l.stopped = new Promise((_, no) => { l.stop = () => no(new Error(CANCELLED)); });
  l.stopped.catch(() => {});
  drawState();
  l.done = (async () => {
    try { await launch(); } catch (err) { say(String(err.message || err)); }
    launching = null;
    drawState();
  })();
  return l.done;
}
// unlessCancelled is p, or the cancel of the launch that waits for it.
function unlessCancelled(p) { return launching ? Promise.race([p, launching.stopped]) : p; }
// postRun sends a launch. One cancelled before is not sent; one cancelled
// since is the server's to stop, which refuses it if the cancel came first.
async function postRun(body) {
  const l = launching;
  if (l.cancelled) throw new Error(CANCELLED);
  l.posted = true;
  const r = await fetch("/api/run", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ ...body, launch: l.id }) });
  l.posted = false;
  return r;
}
// cancelURL names the launch to cancel, so that no other tab's is.
function cancelURL(id) { return "/api/cancel" + (id ? "?launch=" + encodeURIComponent(id) : ""); }
function askCancel(id) { fetch(cancelURL(id), { method: "POST" }).catch(() => {}); }
function cancelLaunch() {
  const l = launching;
  if (!l) { askCancel(preparing); return; }
  l.cancelled = true;
  if (l.posted) askCancel(l.id); else l.stop();
}
// The model menu is the terminal's /model: the model saved and the ones
// picked before it. Another model may need a key, which the browser never
// takes, so the menu names the command for it.
function showModels(open) {
  $("model-panel").hidden = !open;
  $("setup-model").setAttribute("aria-expanded", String(open));
}
function drawModels(list) {
  const rows = list.models.map(m => {
    const b = el("button", "model-row");
    b.type = "button";
    b.title = m.model;
    b.disabled = !!m.current;
    if (m.current) b.setAttribute("aria-current", "true");
    b.append(el("span", "m", m.model), el("span", "p", m.provider + (m.current ? " · current" : "")));
    b.onclick = () => pickModel(m.id);
    return b;
  });
  if (!rows.length) rows.push(el("p", "", "No model saved yet."));
  if (list.note) rows.push(el("p", "warn", list.note));
  if (running) rows.push(el("p", "", "The run in progress keeps its model; a pick is for the next one."));
  rows.push(el("p", "", "Another model: run drsh model in a terminal."));
  $("model-panel").replaceChildren(...rows);
}
function modelsFailed(text) {
  $("model-panel").querySelector(".err")?.remove();
  $("model-panel").append(el("p", "err", text));
}
$("setup-model").onclick = async () => {
  if (!$("model-panel").hidden) { showModels(false); return; }
  $("model-panel").replaceChildren(el("p", "", "loading…"));
  showModels(true);
  try {
    const r = await fetch("/api/models");
    if (r.ok) drawModels(await r.json());
    else { $("model-panel").replaceChildren(); modelsFailed((await r.text()).trim()); }
  } catch { $("model-panel").replaceChildren(); modelsFailed("The server did not answer."); }
};
// A review can launch before the save and refresh have queued the check.
// Publish the wait at the click, including when the server refuses the pick.
let modelPick = null;
function pickModel(id) {
  return modelPick = saveModel(id);
}
async function saveModel(id) {
  const rows = [...$("model-panel").querySelectorAll(".model-row:not(:disabled)")];
  for (const b of rows) b.disabled = true;
  try {
    const r = await fetch("/api/model", { method: "POST", headers: { "Content-Type": "application/json" }, body: JSON.stringify({ id }) });
    if (!r.ok) throw new Error((await r.text()).trim());
    // From here a launch would run on it, so it is due before the setup shows it.
    uncheckedPick = true;
    const list = await r.json();
    drawModels(list);
    // A note says the pick is not what a run will use: it stays to be read.
    if (!list.note) showModels(false);
    $("setup-model").focus();
    await loadSetup();
    await checkReviewModel();
    if (!$("home").hidden) await visionCheck;
  } catch (e) {
    for (const b of rows) b.disabled = false;
    modelsFailed(e instanceof TypeError ? "The server did not answer." : e.message);
  }
}
// Esc shuts the menu alone, not also the phase view under it.
$("model-menu").addEventListener("keydown", ev => {
  if (ev.key !== "Escape" || $("model-panel").hidden) return;
  ev.preventDefault(); ev.stopPropagation();
  showModels(false);
  $("setup-model").focus();
});
document.addEventListener("click", ev => { if (!ev.composedPath().includes($("model-menu"))) showModels(false); });
// showChanged names, beside the settings button, the settings in the panel
// set away from their defaults and the sites search, so a closed panel
// still says what the run will take.
function showChanged() {
  // The promise above the box is the checked run's; an instant one does
  // not make it.
  const lede = $("lede");
  if (!lede.dataset.checked) lede.dataset.checked = lede.textContent;
  lede.textContent = startSettings.mode === "instant" ? lede.dataset.instant : lede.dataset.checked;
  const parts = startList.filter(st => !mainSetting(st) && startSettings[st.key] !== st.default).map(st => {
    const o = st.choices.find(c => c.value === startSettings[st.key]);
    return [st.label + " ", el("b", "", o ? o.label : startSettings[st.key])];
  });
  for (const c of CAPS) {
    const now = typedCap(c) || served[c.key];
    if (now > 0) parts.push([c.label + " ", el("b", "", c.show(now))]);
  }
  if (onlySites()) parts.push(["", el("b", "", "only these sites")]);
  $("changed").replaceChildren(...parts.flatMap((p, i) => [...(i ? [" · "] : []), ...p]));
}
function showMore(open) {
  $("more-panel").hidden = !open;
  $("more").setAttribute("aria-expanded", String(open));
  $("more").textContent = open ? "settings ▴" : "settings ▾";
}
$("more").onclick = () => showMore($("more-panel").hidden);
// thenEngine is what /api/info's search puts before each fallback engine.
const thenEngine = ", then ";
// searchChip names every engine a run may ask and what reads the pages,
// without their hosts, dropped from each engine of a chain on its own:
// "searxng (localhost:8888)" alone left out Firecrawl, which reads every
// page a claim is checked against. The hosts are in the tooltip. The
// terminal's start screen names it the same way (ui.searchChip).
function searchChip(s) {
  const bare = v => v.split(thenEngine).map(e => e.replace(/ \(.*\)$/, "")).join(thenEngine), search = bare(s.search);
  if (!s.pages || s.pages === "none" || s.pages === "page text included") return search;
  if (s.pages === "snippets only") return search + " · snippets only";
  if (s.pages.startsWith("not usable")) return search + " · pages not usable";
  return search + " + " + bare(s.pages);
}
// scraperSet reports whether the setup names a scraper to read pages with,
// so a run of snippets alone means it is not answering.
function scraperSet() {
  const p = (setup && setup.pages) || "";
  return !!p && !["none", "snippets only", "page text included"].includes(p) && !p.startsWith("not usable");
}
// ---- spending caps ---------------------------------------------------------

// served is /api/info's last answer: the caps in force where none is typed.
let served = {};
const CAPS = [
  { key: "max_tokens", id: "max-tokens", label: "max tokens", show: String, want: "a whole number of tokens",
    read: v => /^\d+$/.test(v) && Number.isSafeInteger(+v) ? +v : NaN },
  { key: "max_cost_usd", id: "max-cost-usd", label: "max cost", show: fmtCap, want: "an amount in US dollars, such as 0.50",
    read: v => { const n = v.replace(/^\$\s*/, ""); return /^(\d+\.?\d*|\.\d+)$/.test(n) && Number.isFinite(+n) ? +n : NaN; } },
];
// fmtCap is a dollar cap as the terminal prints it (ui.FormatCap).
function fmtCap(usd) { return "$" + (+usd.toFixed(2) === usd ? usd.toFixed(2) : usd); }
// typedCap is the cap in c's box: 0 when empty, NaN when no run can take it.
function typedCap(c) { const v = $(c.id).value.trim(); return v ? c.read(v) : 0; }
// typedCaps is what a launch from the start screen sends, only the caps
// typed; an amount that is none stops the launch.
function typedCaps() {
  for (const c of CAPS) {
    if (!Number.isNaN(typedCap(c))) continue;
    showMore(true);
    $(c.id).focus();
    throw new Error(c.label + " \u201c" + $(c.id).value.trim() + "\u201d: want " + c.want + ", or nothing for the cap in force.");
  }
  return capsOf(Object.fromEntries(CAPS.map(c => [c.key, typedCap(c)])));
}
// capsOf is the caps a request was launched with, for its next step: a plan
// does not carry them, and the run after the review went out without.
function capsOf(req) {
  return Object.fromEntries(CAPS.filter(c => req && req[c.key] > 0).map(c => [c.key, req[c.key]]));
}
function drawCaps() {
  for (const c of CAPS) $(c.id).placeholder = served[c.key] > 0 ? c.show(served[c.key]) : "no cap";
  drawCostNote();
  showChanged();
}
// drawCostNote warns of the dollar cap the screen showing goes by: the boxes'
// on the start screen, else the one its launch was made with. A review
// reloaded has empty boxes, and a model picked there was not warned of
// before its image check.
function drawCostNote() {
  const cap = $("home").hidden ? capsOf(runAsked).max_cost_usd : typedCap(CAPS[1]);
  showCostNote(served.cost_note || (cap > 0 ? served.cost_cap_note : ""));
}
for (const c of CAPS) $(c.id).oninput = drawCaps;
// showCostNote says in full, on each screen that launches a paid call, that
// the cost cap may not stop it, as the terminal's start screen does under its
// chips (costNoteRows).
function showCostNote(note) {
  const text = note ? "! " + note : "";
  for (const p of document.querySelectorAll(".cost-note")) {
    p.hidden = !note;
    // Rewritten on each key typed, a status is read out again on each.
    if (p.textContent !== text) p.textContent = text;
  }
}
function fillChip(id, value, title) {
  $(id).querySelector(".v").textContent = value;
  $(id).title = title;
}
// markVendor sets a model name's path ("vendor/") apart from the name itself,
// for a phone's bar to leave out.
function markVendor(v, model) {
  const at = model.lastIndexOf("/") + 1;
  if (at && at < model.length) v.replaceChildren(el("span", "vendor", model.slice(0, at)), model.slice(at));
}

// ---- theme --------------------------------------------------------------------

// The toggle flips whichever theme is showing, and the choice is kept. The
// icon is the theme a click switches to.
const systemDark = matchMedia("(prefers-color-scheme: dark)");
function darkShown() {
  const t = document.documentElement.dataset.theme;
  return t ? t === "dark" : systemDark.matches;
}
function paintTheme() {
  const dark = darkShown();
  $("theme-sun").style.display = dark ? "" : "none";
  $("theme-moon").style.display = dark ? "none" : "";
  $("theme").setAttribute("aria-label", dark ? "Switch to light theme" : "Switch to dark theme");
  $("theme").title = $("theme").getAttribute("aria-label");
}
$("theme").onclick = () => {
  const next = darkShown() ? "light" : "dark";
  document.documentElement.dataset.theme = next;
  try { localStorage.setItem("theme", next); } catch {}
  paintTheme();
};
systemDark.addEventListener("change", paintTheme);
paintTheme();
function setState(text, live) {
  $("state-text").textContent = text;
  $("state").classList.toggle("live", !!live);
  $("state-mark").className = live ? "spin" : "";
  $("state-mark").textContent = live ? FRAMES[frame] : "·";
}

// The terminal UI's spinner, its frames advanced together on every element
// that shows one. Reduced motion keeps the first frame.
const FRAMES = ["⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"];
let frame = 0;
function spin() { return el("span", "spin", FRAMES[frame]); }
setInterval(() => {
  if (matchMedia("(prefers-reduced-motion: reduce)").matches) return;
  frame = (frame + 1) % FRAMES.length;
  for (const s of document.getElementsByClassName("spin")) s.textContent = FRAMES[frame];
}, 80);
// meter is the terminal's ten-cell progress bar, so rows stay aligned as work
// lands: the filled cells, then the empty ones.
function meter(p) {
  const full = Math.floor(Math.min(Math.max(p, 0), 100) / 10);
  return ["█".repeat(full), "░".repeat(10 - full)];
}

$("launch").onsubmit = ev => {
  ev.preventDefault();
  launchOnce(launchQuestion, text => { $("msg").textContent = text; });
};
async function launchQuestion() {
  $("msg").textContent = "";
  if (stagedRevisits.length && startSettings.mode === "instant") {
    $("msg").textContent = "An instant run reads no page again: it is not fact-checked, and a revisited page is evidence to check; pick another depth, or clear staged revisits.";
    return;
  }
  const caps = typedCaps();
  // The configuration may have changed since the page was loaded.
  await freshSetup();
  if (startSettings.images === "on" && !await unlessCancelled(visionCheck)) return;
  const body = {
    question: $("q").value.trim(),
    settings: startSettings,
    domains: onlySites() ? $("domains").value.split(/[\s,]+/).filter(Boolean) : [],
    // The questions first, then the plan for review; Start research in the
    // review runs it. With clarify off the step asks nothing and moves on.
    // An instant run has neither: it is launched as it is.
    clarify_only: startSettings.mode !== "instant",
    ...caps,
  };
  if (stagedRevisits.length) body.revisit = stagedRevisits.map(r => r.id);
  if (!body.question) return;
  if (onlySites() && !body.domains.length) { $("msg").textContent = "Add at least one site, or search the web."; showMore(true); $("domains").focus(); return; }
  // A list "run again" filled in is that run's, not the last one typed.
  if (!sitesFilled()) try { localStorage.setItem("sites", $("domains").value); } catch {}
  if (body.clarify_only) ownStep = launching.id;
  const r = await postRun(body);
  if (!r.ok) { ownStep = ""; $("msg").textContent = (await r.text()).trim(); }
}

// ---- knowledge base & revisit staging ------------------------------------

// The staged pages are kept for this tab: a saved run's own page, whose Audit
// stages them too, and the start screen are separate loads.
function keptRevisits() {
  try {
    const kept = JSON.parse(sessionStorage.getItem("staged-revisits"));
    // One staged by an earlier version was kept without its run.
    return Array.isArray(kept) ? kept.filter(r => r && typeof r.id === "string" && r.id).map(r => ({ ...r, run: r.run || runOfCapture(r.id) })) : [];
  } catch { return []; }
}
// runOfCapture is the run a full capture ID names, its path in base64url
// after the scheme (captureID, internal/kb/id.go), "" for any other ID.
function runOfCapture(id) {
  const [scheme, path, , url] = id.split(".");
  if (scheme !== "a1" || !path || !url) return "";
  try {
    const raw = atob(path.replace(/-/g, "+").replace(/_/g, "/"));
    return new TextDecoder().decode(Uint8Array.from(raw, c => c.charCodeAt(0)));
  } catch { return ""; }
}
let stagedRevisits = keptRevisits(), kbMode = "sources", kbSeq = 0, kbShowSeq = 0;

function isStaged(id) { return !!id && stagedRevisits.some(r => r.id === id); }
function stageRevisit(item) {
  if (!item || !item.id || isStaged(item.id)) return true;
  if (stagedRevisits.length >= maxRevisits) {
    setKBStatus("At most " + maxRevisits + " pages can be staged to revisit.", true);
    return false;
  }
  stagedRevisits.push({ id: item.id, run: item.run || "", shortId: item.shortId || item.id, url: item.url || "", title: item.title || item.url || item.shortId || item.id });
  revisitsChanged();
  return true;
}
// revisitsChanged keeps the staged pages and redraws all that shows them.
function revisitsChanged() {
  try { sessionStorage.setItem("staged-revisits", JSON.stringify(stagedRevisits)); } catch {}
  drawRevisits();
}
function drawRevisits() {
  renderRevisitChips();
  syncKBStageButtons();
  syncAuditRevisit();
}
// A page the browser kept whole and shows again on Back has the list from
// before it was left.
addEventListener("pageshow", ev => { if (ev.persisted) { stagedRevisits = keptRevisits(); drawRevisits(); } });
function unstageRevisit(id) {
  stagedRevisits = stagedRevisits.filter(r => r.id !== id);
  revisitsChanged();
}
// unstageRun unstages the pages saved by the run just deleted: there is no
// copy of them left to revisit.
function unstageRun(run) {
  if (!stagedRevisits.some(r => r.run === run)) return;
  stagedRevisits = stagedRevisits.filter(r => r.run !== run);
  revisitsChanged();
}
function clearRevisits() {
  if (!stagedRevisits.length) return;
  stagedRevisits = [];
  revisitsChanged();
}
function renderRevisitChips() {
  const box = $("revisit-chips");
  $("kb-btn").textContent = "knowledge base" +
    (stagedRevisits.length ? " (" + stagedRevisits.length + ")" : "") +
    ($("kb-panel").hidden ? " ▾" : " ▴");
  if (!stagedRevisits.length) { box.replaceChildren(); box.hidden = true; return; }
  box.hidden = false;
  const chips = stagedRevisits.map(r => {
    const chip = el("span", "kb-chip");
    const host = r.url ? domain(r.url) : "";
    const lbl = el("span", "chip-lbl", host ? host + " · " + r.title : r.title);
    lbl.title = (r.url || r.title) + " (" + r.shortId + ")";
    const rm = el("button", "", "✕");
    rm.type = "button";
    rm.setAttribute("aria-label", "Remove revisit " + r.title);
    rm.onclick = () => unstageRevisit(r.id);
    chip.append(lbl, rm);
    return chip;
  });
  const clear = el("button", "btn sm ghost", "clear");
  clear.type = "button";
  clear.onclick = clearRevisits;
  box.replaceChildren(el("span", "k", "revisit " + stagedRevisits.length + "/" + maxRevisits), ...chips, clear);
}
function syncKBStageButtons() {
  const full = stagedRevisits.length >= maxRevisits;
  for (const cb of $("kb-results").querySelectorAll("input[type=checkbox][data-id]")) {
    const on = isStaged(cb.dataset.id);
    cb.checked = on;
    cb.disabled = !on && full;
  }
  const btn = $("kb-preview").querySelector("[data-stage-id]");
  if (btn) {
    const on = isStaged(btn.dataset.stageId);
    btn.textContent = on ? "staged for revisit ✓" : "stage for revisit";
    btn.className = "btn sm" + (on ? " primary" : "");
    btn.disabled = !on && full;
  }
}
// syncAuditRevisit shows whether the source open in the Audit's inspector is
// staged (offerRevisit), and why it cannot be when the list is full.
function syncAuditRevisit() {
  const box = $("inspector").querySelector("[data-revisit-id]");
  if (!box) return;
  const btn = box.querySelector("button"), on = isStaged(box.dataset.revisitId);
  const full = !on && stagedRevisits.length >= maxRevisits;
  btn.textContent = "revisit in next run" + (on ? " ✓" : "");
  btn.className = "btn sm" + (on ? " primary" : "");
  btn.setAttribute("aria-pressed", String(on));
  btn.disabled = full;
  box.querySelector(".page-note").textContent = full
    ? "At most " + maxRevisits + " pages can be staged to revisit; unstage another first."
    : on ? "Staged on the start screen: the next run reads this page again." : "";
}
function setKBStatus(text, err) {
  $("kb-status").textContent = text || "";
  $("kb-status").className = "kb-status" + (err ? " err" : "");
}
function showKB(open) {
  $("kb-panel").hidden = !open;
  $("kb-btn").setAttribute("aria-expanded", String(open));
  renderRevisitChips();
  if (open) $("kb-q").focus();
}
renderRevisitChips();
$("kb-btn").onclick = () => showKB($("kb-panel").hidden);

for (const r of document.querySelectorAll("input[name=kb-mode]")) {
  r.onchange = () => {
    kbMode = r.value;
    $("kb-q").placeholder = kbMode === "check" ? "check a question against past runs…" : "search saved sources…";
    $("kb-go").textContent = kbMode === "check" ? "check" : "search";
    $("kb-filters").hidden = kbMode === "check";
    if (kbMode === "check" && !$("kb-q").value.trim() && $("q").value.trim()) $("kb-q").value = $("q").value.trim();
    refreshKB();
  };
}
// kbLatest says whether saved sources are only the latest run's, which can be
// listed with no search terms.
function kbLatest() { return kbMode === "sources" && $("kb-latest").getAttribute("aria-pressed") === "true"; }
// refreshKB asks again after the mode or a filter changed. With nothing to
// ask, the list goes back to its hint: what it held answered something else.
function refreshKB() {
  if ($("kb-q").value.trim() || kbLatest()) { runKBQuery(); return; }
  kbSeq++; // an answer still on its way is of the old mode or filters
  setKBStatus("");
  $("kb-preview").hidden = true;
  $("kb-body").classList.remove("split");
  $("kb-results").replaceChildren(el("li", "empty", kbMode === "check"
    ? "Check whether a question (or a related one) was researched before."
    : "Search saved sources offline, inspect fact-check verdicts, and stage pages to revisit in your next run."));
}
const KB_SWITCHES = { cited: "kb-cited", full_text: "kb-full-text" };
for (const id of [...Object.values(KB_SWITCHES), "kb-latest"]) $(id).onclick = () => {
  $(id).setAttribute("aria-pressed", String($(id).getAttribute("aria-pressed") !== "true"));
  refreshKB();
};
// On change (Enter, or leaving the box) and not as it is typed: half a site's
// name is refused.
$("kb-domains").onchange = refreshKB;
// The run dates, as Recent runs' menu has them: "custom dates" shows its boxes,
// and the other values are ages, sent as since.
const KB_DATES = { since: "kb-since", until: "kb-until" };
for (const id of Object.values(KB_DATES)) $(id).onchange = refreshKB;
$("kb-period").onchange = () => {
  $("kb-dates").hidden = $("kb-period").value !== "custom";
  refreshKB();
};
// kbFilters is the filters in use as /api/kb/search takes them.
function kbFilters() {
  const p = new URLSearchParams(), sites = $("kb-domains").value.trim();
  if (sites) p.set("domains", sites);
  for (const [key, id] of Object.entries(KB_SWITCHES)) if ($(id).getAttribute("aria-pressed") === "true") p.set(key, "true");
  const period = $("kb-period").value;
  if (period === "custom") {
    for (const [key, id] of Object.entries(KB_DATES)) if ($(id).value) p.set(key, $(id).value);
  } else if (period) p.set("since", period);
  return p;
}
// kbFilterNote names filters, " (only ice.example, cited)", "" for none:
// without it an empty answer reads as nothing saved.
function kbFilterNote(filters) {
  const on = [];
  if (filters.has("domains")) on.push(filters.get("domains").split(/[\s,]+/).filter(Boolean).join(", "));
  for (const [key, id] of Object.entries(KB_SWITCHES)) if (filters.has(key)) on.push($(id).textContent);
  const since = filters.get("since"), until = filters.get("until");
  const age = [...$("kb-period").options].find(o => o.value && o.value === since);
  const dates = age ? age.textContent : [since && "from " + since, until && "to " + until].filter(Boolean).join(" ");
  if (dates) on.push(dates);
  return on.length ? " (only " + on.join(", ") + ")" : "";
}
$("kb-form").onsubmit = ev => { ev.preventDefault(); runKBQuery(); };

function kbDate(iso) { return iso ? String(iso).slice(0, 10) : "date unknown"; }
function kbSourceSummary(h) {
  const parts = [];
  if (h.status) parts.push(h.status);
  if (h.cited === true) parts.push("cited");
  else if (h.cited === false) parts.push("retrieved");
  if (h.text_kind === "page_text") parts.push("page text");
  else if (h.text_kind === "search_snippet") parts.push("snippet only");
  else parts.push("no text");
  if (h.run && h.run.fact_checked === false) parts.push("not fact-checked");
  return parts.join(" · ");
}

async function runKBQuery() {
  const q = $("kb-q").value.trim(), latest = kbLatest();
  if (!q && !latest) { setKBStatus(kbMode === "check" ? "Enter a question to check." : "Enter search terms.", true); return; }
  const seq = ++kbSeq;
  setKBStatus(kbMode === "check" ? "Checking past runs…" : "Searching knowledge base…");
  $("kb-preview").hidden = true;
  $("kb-body").classList.remove("split");
  try {
    const filters = kbMode === "check" ? new URLSearchParams() : kbFilters();
    const params = new URLSearchParams({ limit: latest ? "100" : "20", q, ...Object.fromEntries(filters) });
    if (latest) params.set("latest", "true");
    const r = await fetch((kbMode === "check" ? "/api/kb/check?" : "/api/kb/search?") + params);
    if (seq !== kbSeq) return;
    if (!r.ok) { setKBStatus((await r.text()).trim() || "status " + r.status, true); $("kb-results").replaceChildren(); return; }
    const data = await r.json();
    if (seq !== kbSeq) return;
    if (kbMode === "check") renderKBCheck(data);
    else renderKBSearch(data, filters, latest);
  } catch (err) {
    if (seq === kbSeq) setKBStatus(String(err.message || err), true);
  }
}

function renderKBSearch(data, filters, latest) {
  const results = data.results || [];
  const list = $("kb-results");
  list.replaceChildren();
  if (!results.length) {
    setKBStatus("");
    list.append(el("li", "empty", "No saved sources" + (latest ? " in the latest run" : "") +
      (data.query ? " match \u201c" + data.query + "\u201d" : "") + kbFilterNote(filters) + "."));
    return;
  }
  setKBStatus(results.length + (results.length === 1 ? " saved source" : " saved sources") +
    (data.unread ? " · " + data.unread + " unreadable file(s)" : ""));
  const full = stagedRevisits.length >= maxRevisits;
  for (const g of results) {
    const h = g.best || {};
    const li = el("li", "kb-item");
    const id = h.id || "";
    const shortId = h.short_id || id;
    const cb = document.createElement("input");
    cb.type = "checkbox";
    cb.dataset.id = id;
    cb.checked = isStaged(id);
    cb.disabled = !id || (!cb.checked && full);
    cb.setAttribute("aria-label", "Stage " + (h.title || h.url || shortId) + " for revisit");
    cb.onchange = () => {
      if (cb.checked) {
        if (!stageRevisit({ id, run: h.run?.path, shortId, url: h.url || "", title: h.title || h.url || shortId })) cb.checked = false;
      } else unstageRevisit(id);
    };
    const hit = el("button", "kb-hit");
    hit.type = "button";
    hit.dataset.hitId = id;
    const title = h.title || h.url || "(untitled)";
    const metaParts = [h.url ? domain(h.url) : "", kbDate(h.run && h.run.run_date), kbSourceSummary(h), shortId];
    if (g.captures_total > 1) metaParts.push("+" + (g.captures_total - 1) + " capture" + (g.captures_total === 2 ? "" : "s"));
    hit.append(el("span", "kb-title", title), el("span", "kb-meta", metaParts.filter(Boolean).join(" · ")));
    // A list asked for no terms, so its zero coverage says nothing.
    if (data.query && h.match?.coverage < 1) {
      const missing = h.match.missing?.length ? " · missing: " + h.match.missing.join(", ") : "";
      hit.append(el("span", "kb-meta", "partial match · " + Math.round(h.match.coverage * 100) + "% of query terms" + missing));
    }
    if (h.excerpt) hit.append(el("span", "kb-excerpt", h.excerpt.replace(/\s+/g, " ").trim()));
    hit.onclick = () => {
      if (!id) { setKBStatus("This source has no capture ID to inspect.", true); return; }
      inspectKBCapture(id, g.other_captures || []);
    };
    li.append(cb, hit);
    list.append(li);
  }
}

function renderKBCheck(data) {
  const list = $("kb-results");
  list.replaceChildren();
  const runs = data.runs || [], related = data.related || [];
  if (!runs.length && !related.length) {
    setKBStatus("");
    list.append(el("li", "empty", "No earlier or related runs found for \u201c" + (data.question || "") + "\u201d."));
    return;
  }
  const parts = [];
  if (data.total) parts.push(data.total + " exact match" + (data.total === 1 ? "" : "es"));
  if (related.length) parts.push(related.length + " related");
  setKBStatus(parts.join(" · "));
  const appendRun = r => {
    const li = el("li", "kb-run-row");
    const label = r.title || r.question || r.path;
    const canOpen = r.state === "complete" && openableRun(r.path);
    if (canOpen) {
      const a = el("a", "", label);
      a.href = "/?run=" + encodeURIComponent(r.path);
      li.append(a);
    } else li.append(el("span", "kb-title", label));
    const meta = [kbDate(r.run_date), r.state, r.depth, r.model?.trim(), qualityNote(r), r.path];
    li.append(el("span", "kb-meta", meta.filter(Boolean).join(" · ")));
    list.append(li);
  };
  if (runs.length) {
    list.append(el("li", "kb-check-group", "Exact matches (" + (data.total || runs.length) + ")"));
    for (const r of runs) appendRun(r);
  }
  if (related.length) {
    list.append(el("li", "kb-check-group", "Related past runs (" + related.length + ")"));
    for (const r of related) appendRun(r);
  }
}

async function inspectKBCapture(id, others) {
  for (const li of $("kb-results").querySelectorAll(".kb-item")) {
    const hit = li.querySelector("[data-hit-id]");
    li.classList.toggle("active", !!hit && hit.dataset.hitId === id);
  }
  const seq = ++kbShowSeq;
  const box = $("kb-preview");
  box.hidden = false;
  $("kb-body").classList.add("split");
  box.replaceChildren(el("div", "kb-meta", "Loading capture…"));
  try {
    const r = await fetch("/api/kb/show?id=" + encodeURIComponent(id));
    if (seq !== kbShowSeq) return;
    if (!r.ok) { box.replaceChildren(el("div", "kb-status err", (await r.text()).trim() || "status " + r.status)); return; }
    const data = await r.json();
    if (seq !== kbShowSeq) return;
    renderKBPreview(data.capture, others);
  } catch (err) {
    if (seq === kbShowSeq) box.replaceChildren(el("div", "kb-status err", String(err.message || err)));
  }
}

function renderKBPreview(c, others) {
  const box = $("kb-preview");
  box.replaceChildren();
  if (!c) { box.append(el("div", "kb-meta", "Capture unavailable.")); return; }
  const head = el("div", "kb-prev-head");
  const title = c.title || c.url || c.short_id || c.id;
  head.append(el("span", "kb-title", title));
  const stageBtn = el("button", "btn sm" + (isStaged(c.id) ? " primary" : ""), isStaged(c.id) ? "staged for revisit ✓" : "stage for revisit");
  stageBtn.type = "button";
  stageBtn.dataset.stageId = c.id;
  stageBtn.disabled = !isStaged(c.id) && stagedRevisits.length >= maxRevisits;
  stageBtn.onclick = () => {
    if (isStaged(c.id)) unstageRevisit(c.id);
    else stageRevisit({ id: c.id, run: c.run?.path, shortId: c.short_id || c.id, url: c.url, title });
  };
  const closeBtn = el("button", "btn sm ghost", "close");
  closeBtn.type = "button";
  closeBtn.onclick = () => { box.hidden = true; $("kb-body").classList.remove("split"); };
  head.append(stageBtn, closeBtn);
  box.append(head);
  if (c.url) box.append(link(c.url, c.url));
  box.append(el("div", "kb-meta", [
    "id " + (c.short_id || c.id),
    kbDate(c.run && c.run.run_date),
    kbSourceSummary(c),
  ].filter(Boolean).join(" · ")));
  const run = c.run || {};
  // Sources are saved from finished runs only, so the path alone says whether
  // the page opens this one.
  if (openableRun(run.path)) {
    const line = el("div", "kb-meta", "Run: "), label = run.title || run.question || run.path;
    const a = el("a", "", label);
    a.href = "/?run=" + encodeURIComponent(run.path);
    line.append(a, label === run.path ? "" : " (" + run.path + ")");
    box.append(line);
  } else if (run.question) box.append(el("div", "kb-meta", "Run: " + run.question + (run.path ? " (" + run.path + ")" : "")));

  box.append(el("div", "kb-section-lbl", "Fact-check quotes & verdicts"));
  if (!c.passages_available) {
    box.append(el("div", "kb-meta", "This run predates linking fact-check quotes to sources."));
  } else if (!(c.passages || []).length) {
    box.append(el("div", "kb-meta", "The fact-check quoted nothing from this source."));
  } else {
    for (const p of c.passages) {
      const row = el("div", "kb-passage");
      row.append(el("div", "kb-quote", "\u201c" + p.quote + "\u201d"));
      const details = el("div", "kb-meta");
      if (p.verdict) {
        details.append(verdictTag(p.verdict.status), " " + p.verdict.id + " · ");
      }
      details.append(p.located ? "quote found in saved text" : "quote not found in saved text");
      row.append(details);
      if (p.claim && p.claim.claim) {
        row.append(el("div", "kb-meta", "Claim: " + p.claim.claim + (p.claim.status ? " (concluded: " + p.claim.status + ")" : "")));
      }
      box.append(row);
    }
  }

  if (c.text) {
    const label = c.text_kind === "page_text" ? "Saved page text"
      : c.text_kind === "search_snippet" ? "Saved search snippet"
      : "Saved text";
    box.append(el("div", "kb-section-lbl", label), el("div", "kb-text", c.text));
  } else {
    box.append(el("div", "kb-meta", "No text was saved for this source."));
  }

  if (others && others.length) {
    box.append(el("div", "kb-section-lbl", "Other captures of this page"));
    for (const o of others) {
      const row = el("div", "kb-prev-head");
      const open = el("button", "btn sm ghost", (o.short_id || o.id) + " · " + kbDate(o.run_date));
      open.type = "button";
      open.onclick = () => inspectKBCapture(o.id, others);
      row.append(open, el("span", "kb-meta", o.path || ""));
      box.append(row);
    }
  }
}
// Where to search: the sites box shows only when it is used, so an empty one
// is never a question to answer. The last list typed is kept for next time.
function onlySites() { return $("s-sites").checked; }
function showScope() {
  $("domains").hidden = $("domains-note").hidden = !onlySites();
}
for (const r of document.querySelectorAll("input[name=scope]")) {
  r.onchange = () => { showScope(); showChanged(); if (onlySites()) $("domains").focus(); };
}
try { $("domains").value = localStorage.getItem("sites") || ""; } catch {}
// Enter launches, as it did when the list was a one-line field.
$("domains").addEventListener("keydown", ev => {
  if (ev.key === "Enter" && !ev.shiftKey && !ev.isComposing) { ev.preventDefault(); $("launch").requestSubmit(); }
});
showScope();
// again is what askAgain filled in: the question and the sites (null for a
// run of the whole web) as the boxes hold them, and own, the list the sites
// took the place of. null when nothing was.
let again = null;
function sitesFilled() { return !!again && again.sites !== null && $("domains").value === again.sites; }
function pickScope(sites) {
  $(sites ? "s-sites" : "s-web").checked = true;
  showScope(); showChanged();
}
// fillAgain puts the question and sites askAgain took in the start form. The other
// settings stay as they are there.
function fillAgain(run) {
  if (sitesFilled()) $("domains").value = again.own;
  const own = $("domains").value, sites = run.domains.length > 0;
  $("q").value = run.question;
  if (sites) $("domains").value = run.domains.join(", ");
  again = { question: $("q").value, sites: sites ? $("domains").value : null, own };
  pickScope(sites);
  $("q").focus();
}
// clearAgain takes back what fillAgain filled in, unless the question was
// changed since: then it is the reader's, and stays as a typed one does.
// asked is the question of the plan being discarded, which can be another
// tab's; the filled one is kept then.
function clearAgain(asked) {
  if (!again || $("q").value !== again.question || (asked && asked.trim() !== again.question.trim())) return;
  $("q").value = "";
  if (sitesFilled()) $("domains").value = again.own;
  again = null;
  pickScope(false);
}
// takeAgain fills the form from a saved run's own page, once: a reload opens
// an empty form.
function takeAgain() {
  let run = null;
  try { run = JSON.parse(sessionStorage.getItem("run-again")); sessionStorage.removeItem("run-again"); } catch {}
  if (run) fillAgain(run);
}
// The example question is a real one: a hot question on a Stack Exchange
// site, whose titles come HTML-escaped. Until it arrives, or when it
// cannot, it is one of these, so a stalled request never leaves Tab nothing.
const examples = [
  "how close are we to a room-temperature superconductor?",
  "is there life in the oceans of Europa or Enceladus?",
  "how did the Antikythera mechanism work?",
  "could a light sail reach Proxima Centauri within a lifetime?",
  "what killed the dinosaurs: the asteroid or the Deccan Traps?",
  "how do octopuses think with most of their neurons in their arms?",
  "when could a quantum computer break RSA-2048?",
  "what is inside a neutron star?",
  "how did Polynesian navigators find islands without instruments?",
  "can de-extinction bring back the woolly mammoth?",
];
const pick = list => list[Math.floor(Math.random() * list.length)];
$("q").placeholder = pick(examples);
fetch("https://api.stackexchange.com/2.3/questions?order=desc&sort=hot&pagesize=30&site=" + pick(["space", "history", "physics"]))
  .then(r => r.json())
  .then(d => { $("q").placeholder = new DOMParser().parseFromString(pick(d.items).title, "text/html").body.textContent; })
  .catch(() => {});
$("q").addEventListener("keydown", ev => {
  if (ev.key === "Enter" && !ev.shiftKey && !ev.isComposing) { ev.preventDefault(); $("launch").requestSubmit(); }
  // Tab takes the example, as a shell completes a command. Once something
  // is typed, Tab moves focus as usual, so the box never traps it.
  if (ev.key === "Tab" && !ev.shiftKey && !ev.isComposing && !$("q").value && $("q").placeholder) { ev.preventDefault(); $("q").value = $("q").placeholder; }
});
