// Startup and the event stream: cancelling, the permalink and /api/events.
"use strict";

// One click on "cancel run" during the analysis, the fact-check or the
// summary threw away nearly all of a run: a resume keeps the plan and the
// pages read, and asks every model phase again. There the first click warns
// (CancelWarning in internal/ui says the same in the terminal) and only a
// second within CANCEL_ARM_MS cancels; any other click, or the time running
// out, takes the warning back. Before the analysis one click still cancels.
function disarmCancel() {
  if (!cancelArmed) return;
  cancelArmed = 0;
  clearTimeout(cancelTimer);
  $("cancel").textContent = watching ? "stop watching" : "cancel run";
  $("cancel-warn").hidden = true;
}
// confirmCancel is whether a click on "cancel run" cancels now.
function confirmCancel() {
  // A reshape writes a finished run's report again: no searches and no
  // checkpoint for the warning to speak of, and the terminal's reads no keys.
  if (watching || reshaping || !COSTLY_TO_CANCEL.has(phase) || (cancelArmed && Date.now() < cancelArmed)) return true;
  cancelArmed = Date.now() + CANCEL_ARM_MS;
  clearTimeout(cancelTimer);
  cancelTimer = setTimeout(disarmCancel, CANCEL_ARM_MS);
  $("cancel").textContent = "confirm cancel";
  $("cancel-warn").textContent = "Click again to cancel: a resume keeps the searches, the analysis and fact-check start over.";
  $("cancel-warn").hidden = false;
  return false;
}
document.addEventListener("click", ev => { if (!$("cancel").contains(ev.target)) disarmCancel(); }, true);
$("cancel").onclick = async () => {
  if (!confirmCancel()) return;
  disarmCancel();
  // Only this tab watches by this stream: nothing to stop on the server.
  if (watchPage) { watchStream.close(); location.href = "/"; return; }
  $("cancel").disabled = true;
  const r = await fetch(cancelURL(runAsked && runAsked.launch), { method: "POST" });
  $("cancel").disabled = false;
  if (!r.ok) { $("note").hidden = false; $("note").textContent = (await r.text()).trim(); }
};
$("cancel-start").onclick = cancelLaunch;
$("new").onclick = () => {
  if (permalink || watchPage) { location.href = "/"; return; }
  clearAgain();
  show("home");
};

// permalink is the saved run this page was opened on, null on the main page.
let permalink = new URLSearchParams(location.search).get("run");
// watchPage is the live spool id of the one run this page is of
// (/?watch=<id>), "" on the others: its events are its own stream, which the
// server's other runs never touch.
const watchPage = permalink ? "" : new URLSearchParams(location.search).get("watch") || "";
let watchStream = null;
if (permalink) {
  show("run");
  loadSetup();
  $("live").hidden = true;
  $("run-meta").hidden = true;
  $("run-title").textContent = "Research report";
  showTitle("", runTitle(permalink));
  $("new").hidden = false;
  loadAudit(permalink).then(() => {
    if (!meta) return;
    $("run-meta").hidden = false;
    showTitle(meta.title, meta.question);
    showRunReading(meta.clarifications);
    $("n-sources").textContent = meta.sources || (meta.citations || []).length;
    $("n-tokens").textContent = fmtNum(meta.tokens);
    showCost(meta.cost_usd, meta.search_cost_usd);
    $("mode-label").textContent = meta.instant ? "instant" : (meta.depth || "standard") + " mode";
    if (meta.timestamp) $("elapsed").textContent = new Date(meta.timestamp).toLocaleString();
  });
} else if (watchPage) {
  show("run");
  followWatched();
} else {
  show("home");
  takeAgain();
  followEvents();
}
// followWatched shows the run this page is of, from its first event. The
// stream is closed at its end, or the browser would connect again and draw
// the run over the report being read.
function followWatched() {
  const es = watchStream = new EventSource("/api/events?watch=" + encodeURIComponent(watchPage));
  es.onmessage = m => {
    const e = JSON.parse(m.data);
    handle(e);
    if (e.type === "done") es.close();
  };
  es.onopen = () => { offline = false; drawState(); };
  es.onerror = () => {
    // Refused, not cut off: the browser does not try again.
    if (es.readyState === EventSource.CLOSED) {
      setRunning(false);
      $("run-title").textContent = "Nothing to watch";
      $("note").hidden = false;
      $("note").textContent = "This run cannot be shown: it ended more than a day ago and is no longer kept, or drsh serve was started without live_runs.";
      return;
    }
    offline = true;
    drawState();
  };
}
// followEvents shows the runs as the server says they go.
function followEvents() {
  const es = new EventSource("/api/events");
  es.onmessage = m => handle(JSON.parse(m.data));
  // EventSource reconnects by itself; until it does, a frame that still
  // reads "running" must not look live.
  es.onerror = () => { offline = true; drawState(); };
  // The server tells each connection anew whether a run is being prepared.
  es.onopen = () => { preparing = ""; offline = false; drawState(); };
  es.addEventListener("preparing", m => { preparing = JSON.parse(m.data).launch; drawState(); });
  es.addEventListener("idle", async () => {
    if (!running) return;
    setRunning(false);
    $("note").hidden = false;
    $("note").textContent = "The server restarted, and this run stopped with it.";
    // Its checkpoint survived: offer the newest interrupted run right here.
    try {
      const stopped = (await (await fetch("/api/runs")).json()).filter(r => r.interrupted);
      if (!stopped.length) return;
      const b = el("button", "btn sm primary", "resume");
      holdLaunch(b);
      b.onclick = () => launchOnce(() => resumeRun(stopped[0].name), text => { $("note").textContent = text; });
      $("note").append(" What it searched is saved.", b);
    } catch {}
  });
  es.addEventListener("gap", () => {
    reset(); setRunning(true);
    // The run's start line is among the events not kept, so the clock counts
    // from the first event that was: later than the run began, never earlier.
    startedAt = 0;
    $("note").hidden = false;
    $("note").textContent = "Earlier events of this run were not kept, so the frame starts partway through.";
  });
}
