// The plan review and the clarifying questions.
"use strict";

// ---- plan review ----------------------------------------------------------

// Sources per sub-topic for each tier, and the whole-run cap: ui.DepthModes
// and maxRunSources. Shown only; the run derives the budget again.
let brief = null;

function showBrief(plan) {
  brief = structuredClone(plan);
  // What the plan's review spent, said in the stream before it was shown.
  brief.cost = laterCost(brief.cost, reviewCost);
  lastPlanSettings = null;
  // The planner wrote each query and its terms for the name it gave. A
  // renamed sub-topic drops both, as the CLI brief does, unless its query
  // was typed here; an edited query drops the terms written for the old one.
  for (const t of brief.sub_topics) { t.planned = t.name; t.plannedQuery = t.query || ""; t.query = t.plannedQuery; }
  showQuestion($("brief-question"), brief.question, brief.asked);
  const sites = brief.domains || [];
  $("brief-domains").textContent = sites.length ? "Only on: " + sites.join(", ") : "";
  $("brief-domains").hidden = !sites.length;
  showReading();
  showBriefRevisits();
  showBriefPrior();
  $("review-settings").replaceChildren();
  $("brief-msg").textContent = "";
  showBriefPages();
  renderTopics();
  show("brief");
}
// showBriefPages shows the plan's page target after the budgets, as
// PagesTargetNote does in the terminal brief: shown, not offered.
function showBriefPages() {
  const n = (brief.report || {}).pages || 0;
  $("brief-pages").textContent = n ? "· pdf about " + n + (n === 1 ? " page" : " pages") : "";
  $("brief-pages").hidden = !n;
}
// showBriefRevisits lists the pages the plan revisits before its searches,
// matching Renderer.revisitRow in the terminal brief.
function showBriefRevisits() {
  const list = (brief && brief.revisit) || [];
  const box = $("brief-revisits");
  if (!list.length) { box.textContent = ""; box.hidden = true; return; }
  const sites = [];
  for (const v of list) {
    let page = domain(v.url || "");
    try { const u = webURL(v.url); if (u.host) page = u.host + u.pathname.replace(/\/+$/, ""); } catch {}
    if (page && !sites.includes(page)) sites.push(page);
  }
  const n = list.length;
  box.textContent = "Revisits " + n + (n === 1 ? " page: " : " pages: ") + sites.join(", ");
  box.hidden = false;
}
// priorSeq numbers the plan reviews' checks: an answer for a review since
// replaced is dropped.
let priorSeq = 0;
// showBriefPrior names an earlier run of the plan's question or, with none,
// the closest related one, as the terminal brief's PriorRunNote does. It
// does not hold the review: the plan is reviewed as before. An instant plan
// has no hint, as the terminal draws no brief for one; nor does a page
// whose server has no knowledge base.
async function showBriefPrior() {
  const box = $("brief-prior"), seq = ++priorSeq;
  box.replaceChildren(); box.hidden = true;
  if (!brief || brief.instant) return;
  try {
    const r = await fetch("/api/kb/check?limit=5&q=" + encodeURIComponent(brief.question));
    if (!r.ok) return;
    const data = await r.json();
    if (seq !== priorSeq || !brief) return;
    const exact = (data.runs || [])[0], run = exact || (data.related || [])[0];
    if (!run) return;
    box.append(priorRunNote(run, !exact, exact ? data.total : 0));
    // A finished run of the reports directory's own opens as the past runs
    // open one; the plan is discarded first, as its button does.
    if (run.state !== "stopped" && openableRun(run.path)) {
      const open = el("button", "btn sm ghost", "open");
      open.type = "button";
      open.onclick = () => { $("discard").click(); location.href = "/?run=" + encodeURIComponent(run.path); };
      box.append(" ", open);
    }
    box.hidden = false;
  } catch {}
}
// priorRunNote is the hint's words, PriorRunNote's in the terminal:
// "Researched before, yesterday · medium confidence · 2 blocked".
function priorRunNote(run, related, total) {
  const when = run.run_date ? ago(run.run_date) : "earlier";
  let head = "Researched before, " + when;
  if (total > 1) head = "Researched " + total + " times before, last " + when;
  if (related) head = "A related question was researched " + when + ": " + (run.title || run.question || "").replace(/\s+/g, " ").trim();
  const parts = [head];
  if (run.state === "stopped") parts.push("stopped");
  else {
    const model = run.model?.trim();
    if (model) parts.push(model);
    const q = qualityNote(run);
    if (q) parts.push(q);
  }
  return parts.join(" · ");
}
// A corrected question shows each run of words the planner changed after
// the words as typed: the fix titles the report, so it is seen here before
// it does. A hyphen joins two typed words into one ("Best-selling"), so the
// two are lined up by their longest common run of words, not by position.
function showQuestion(h, question, asked) {
  if (!asked) { h.textContent = question; return; }
  const now = question.split(/\s+/), was = asked.split(/\s+/);
  const lcs = was.map(() => Array(now.length + 1).fill(0)).concat([Array(now.length + 1).fill(0)]);
  for (let i = was.length - 1; i >= 0; i--)
    for (let j = now.length - 1; j >= 0; j--)
      lcs[i][j] = was[i] === now[j] ? lcs[i + 1][j + 1] + 1 : Math.max(lcs[i + 1][j], lcs[i][j + 1]);
  const out = [], del = [], ins = [];
  const flush = () => {
    if (del.length) out.push(el("del", "", del.join(" ")));
    if (ins.length) out.push(el("ins", "", ins.join(" ")));
    del.length = ins.length = 0;
  };
  let i = 0, j = 0;
  while (i < was.length || j < now.length) {
    if (i < was.length && j < now.length && was[i] === now[j]) { flush(); out.push(now[j]); i++; j++; }
    else if (j >= now.length || (i < was.length && lcs[i + 1][j] >= lcs[i][j + 1])) del.push(was[i++]);
    else ins.push(now[j++]);
  }
  flush();
  h.replaceChildren(...out.flatMap((n, k) => k ? [" ", n] : [n]));
}
// refreshPlan has the server re-derive the plan under review, applying the
// review setting key when given, as the terminal brief's keys apply it: the
// budget and the settings' controls come back worked out where the run
// works them out, so the page keeps no copy of the tiers or the budget.
// Edits run one after another, each sent from what the last one returned:
// sent at once, two quick choices (deep, then follow-ups off) were both made
// on the plan before either, and the second undid the first. Start research
// waits for them (planEdits).
let planEdits = Promise.resolve(), lastPlanSettings = null;
const unansweredEdit = "The server did not answer. The change was not applied.";
function refreshPlan(key, value) {
  planEdits = planEdits.then(async () => {
    const was = brief;
    const ok = await applyPlanEdit(key, value);
    if (!key || brief !== was) return ok;
    if (ok === null) {
      showRefusal(unansweredEdit, false);
      drawReviewSettings();
    } else if (ok && $("brief-msg").textContent === unansweredEdit) {
      $("brief-msg").textContent = "";
    }
    return ok;
  });
  return planEdits;
}
// recheckBriefImages checks the plan's images against a model just picked,
// and turns them off when it cannot see them. Both are one edit: as two, a
// launch waiting for the check went out between them, with images on. The
// pick stays unchecked until its turn comes: a plan discarded before that
// leaves the check to the start screen.
let imagesRefused = "";
function recheckBriefImages() {
  planEdits = planEdits.then(async () => {
    const was = brief;
    if (!uncheckedPick || !was || was.instant || !was.report?.images) return;
    uncheckedPick = false;
    const got = await askReviewImages(was);
    if (got?.refused) await refuseImages(was, got.refused, got.image);
  });
  return planEdits;
}
// showRefusal says in the review why an edit or a check was refused. image is
// that the image check refused it, not that the edit was of images: one of a
// plan with no named sub-topic is refused before any check.
function showRefusal(msg, image) {
  if (image) showImageError("brief-msg", msg); else $("brief-msg").textContent = msg;
}
// refuseImages turns the images of the plan under review off, for the reason
// its check failed; image is showRefusal's.
async function refuseImages(was, msg, image) {
  // Off here first: the server refuses any edit of a plan whose topics
  // are blank for now, and images then stayed on, unchecked.
  was.report = { ...was.report, images: false };
  reviewValues.images = "off";
  if (lastPlanSettings) lastPlanSettings = lastPlanSettings.map(st => st.key === "images" ? { ...st, value: "off" } : st);
  drawReviewSettings();
  await applyPlanEdit("images", "off");
  if (brief === was) showRefusal(imagesRefused = msg, image);
}
// askImages has the server check that the model now reads images, for a
// launch made from plan: why it does not, or "", whether the check itself
// said so (image), and what plan has cost with the check, made under caps. A
// pass it has cached costs nothing.
async function askImages(plan, caps = reviewCaps) {
  const r = await fetch("/api/plan", { method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ plan, key: "images", value: "on", run: planStamp, ...caps }) });
  if (!r.ok) {
    const failed = await planFailure(r);
    return { refused: failed.message || "The image check failed.", image: failed.image, cost: failed.cost };
  }
  return { refused: "", cost: (await r.json()).cost || null };
}
// askReviewImages is askImages for was, the plan under review: its cost takes
// the check's, and a pass clears an earlier check's error. null is that the
// review ended meanwhile. The check goes without the plan's sub-topics: a list
// the server refuses (all blank, or too many) read as a model that cannot see.
// It reads no plan without one, so the question stands in.
async function askReviewImages(was) {
  const plan = { ...editedPlan(), sub_topics: [{ name: was.question }] };
  let got;
  try { got = await askImages(plan); } catch { got = { refused: "The server did not answer.", image: true, cost: null }; }
  if (brief !== was) return null;
  if (got.cost) setReviewCost(got.cost);
  if (!got.refused) clearImageError("brief-msg");
  return got;
}
// checkAnswersImages makes the review's image check for a new plan of
// changed answers c: that plan's own check failed the run, and the plan
// under review and the answers were lost with it. Why the model was refused,
// or "". It is an edit of the plan under review, which pays for it, so a
// launch from there waits for it too. The check outlives a cancelled launch,
// so it shows the reason itself, and a launch asked for with images on while
// it was out is refused with it: that one went on without images, unsaid.
function checkAnswersImages(c) {
  const wanted = !!brief?.report?.images;
  const checked = planEdits.then(async () => {
    const was = brief;
    if (!was || !was.report?.images) return wanted && c.refused || "";
    uncheckedPick = false;
    const got = await askReviewImages(was);
    if (!got) return "";
    c.cost = laterCost(c.cost, got.cost);
    if (!got.refused) return "";
    refuseAnswersImages(c, got.refused);
    await refuseImages(was, got.refused, got.image);
    return c.refused;
  });
  planEdits = checked;
  return checked;
}
// checkFirstImages is checkAnswersImages for the first questions, which no
// plan is under review for: the check's cost goes with theirs. It is made
// whether or not a model was picked here: one picked in another tab or a
// terminal, or before a reload, failed the plan's own check and lost the
// answers.
function checkFirstImages(c) {
  const on = () => c.req.settings?.images === "on", wanted = on();
  if (!wanted && !c.checked) return "";
  return c.checked = Promise.resolve(c.checked).then(async () => {
    if (!on()) return wanted && c.refused || "";
    uncheckedPick = false;
    const { mode, effort } = c.req.settings;
    // The server reads no plan without a sub-topic: the question stands in.
    const plan = { question: c.req.question, depth: { key: mode || "" }, effort: effort || "",
      sub_topics: [{ name: c.req.question }], cost: c.cost };
    let got;
    try { got = await askImages(plan, capsOf(c.req)); } catch { got = { refused: "The server did not answer.", cost: null }; }
    c.cost = laterCost(c.cost, got.cost);
    if (!got.refused) return "";
    // These questions go on without images, but the start screen's may be
    // on: discarded to, it makes its own check of the model.
    uncheckedPick = true;
    return refuseAnswersImages(c, got.refused);
  });
}
// refuseAnswersImages turns images off for the plan the questions c will
// make, and says there why: msg is the check's reason.
function refuseAnswersImages(c, msg) {
  c.req = { ...c.req, settings: { ...c.req.settings, images: "off" } };
  c.refused = msg.replace(/\.$/, "") + ". Images are now off for this plan: make it without them, or turn them on again in its review.";
  if (clarifyFor === c) $("clarify-msg").textContent = c.refused;
  return c.refused;
}
// editsApplied waits, for a launch from the review, until the edits made
// before it are in the plan. A picked model that fails the check meanwhile
// stops the launch: images went off without the reader seeing why.
async function editsApplied() {
  imagesRefused = "";
  if (modelPick) await unlessCancelled(modelPick);
  await unlessCancelled(planEdits);
  if (imagesRefused) throw new Error(imagesRefused);
}
// reviewCost is what the review of the plan made at planStamp has spent so
// far, from the stream's review_cost events.
let reviewCost = null;
// laterCost is the later of two costs of one plan: each step and check only
// adds to it, so the one with more attempts (calls for an older one), then
// more tokens. An answer to an edit sent before another tab's check carries
// the cost from before it, and taken as it came it undid that check's.
function laterCost(a, b) {
  if (!a || !b) return a || b || null;
  const n = c => [c.attempts || c.model_calls || 0, (c.input_tokens || 0) + (c.output_tokens || 0)];
  const [x, y] = [n(a), n(b)];
  return y[0] > x[0] || y[0] === x[0] && y[1] > x[1] ? b : a;
}
// setReviewCost is the plan under review's cost as a check left it.
function setReviewCost(cost) {
  brief.cost = laterCost(brief.cost, cost);
}
// planFailure reads an /api/plan refusal: plain text, or, for a check that
// failed after spending (the image check's probe), JSON with the error and
// the plan carrying that cost, which the run still counts. image is that the
// image check refused it, which any setting's edit makes while images are on.
async function planFailure(r) {
  const image = r.headers.has("X-Drsh-Image-Check");
  if ((r.headers.get("Content-Type") || "").startsWith("application/json")) {
    try {
      const b = await r.json();
      return { message: String(b.error || "").trim(), cost: b.plan?.cost || null, image };
    } catch {}
  }
  return { message: (await r.text()).trim(), cost: null, image };
}
function drawReviewSettings() {
  // An instant plan is every option at its least: only the depth changes.
  if (lastPlanSettings) $("review-settings").replaceChildren(...lastPlanSettings.map(st => settingControl(st, "b-", refreshPlan, brief.instant && st.key !== "mode")));
}
// applyPlanEdit is whether the server took the edit, or null when it did
// not answer.
async function applyPlanEdit(key, value) {
  const was = brief;
  if (!was) return false;
  try {
    const r = await fetch("/api/plan", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ plan: editedPlan(), key: key || "", value: value || "", run: planStamp, ...reviewCaps }) });
    if (!r.ok) {
      const failed = await planFailure(r);
      if (brief === was && failed.cost) setReviewCost(failed.cost);
      showRefusal(failed.message, failed.image);
      drawReviewSettings();
      return false;
    }
    const p = await r.json();
    if (brief !== was) return false;
    // Images turned off, or a check passed: every edit with a key makes one
    // while images are on, and an instant plan has none.
    if (key === "images" || key && p.report?.images && !p.instant) clearImageError("brief-msg");
    // Into or out of the instant depth the server returns the plan's new
    // topics (the question alone) and settings: taken whole, or the run
    // launched the old topics at the instant tier, checked.
    const turned = !!p.instant !== !!brief.instant;
    brief.depth = p.depth; brief.pinned_per_topic = p.pinned_per_topic || 0; brief.no_follow_ups = !!p.no_follow_ups;
    brief.report = p.report || {}; brief.instant = !!p.instant; brief.before = p.before || null;
    showBriefPages();
    // Its concurrency too: instant holds it at 1 and leaving puts the
    // previous one back. Kept from before, a brief switched to instant
    // launched its plan at 2 or 3.
    brief.concurrency = p.concurrency || 0;
    brief.effort = p.effort || "";
    brief.resolve_conflicts = p.resolve_conflicts || "";
    brief.academic = p.academic || "";
    // The image check's probe is planning the run pays for: its cost comes
    // back on the plan, and the run counts it once.
    setReviewCost(p.cost || null);
    if (turned) {
      // The topics as edited here, with what the page knows of each edit
      // (a typed search, the planner's name and search), are kept while
      // instant is chosen and are the ones put back: rebuilt from the
      // server's copy, a typed search was lost to the next rename.
      const kept = !p.instant && brief.keptTopics;
      if (p.instant) brief.keptTopics = brief.sub_topics;
      brief.sub_topics = kept || p.sub_topics.map(t => ({ ...t, planned: t.name, plannedQuery: t.query || "", query: t.query || "" }));
      if (!p.instant) brief.keptTopics = null;
      renderTopics();
      showReading();
    }
    const n = brief.sub_topics.length;
    // The scope is the planner's reading of the question, the reason for
    // the count, as the terminal brief shows it.
    $("brief-budget").textContent = n + (n === 1 ? " sub-topic" : " sub-topics") + (p.scope ? " · " + p.scope + " question" : "") +
      " · up to " + p.per_topic + " sources each";
    reviewValues = Object.fromEntries(p.settings.map(st => [st.key, st.value]));
    lastPlanSettings = p.settings;
    drawReviewSettings();
    return true;
  } catch { return null; }
}
// settingControl draws one setting from the list the server serves
// (ui.Settings, the terminal's list too): a segmented choice for a few
// values, a list for more. onchange is given its key and the value chosen.
// excludedBy is what choosing v for the setting st sets on another: words
// and pages are two ways to ask for one length, and a positive one puts the
// other at auto (ui.Setting.Excludes), as the terminal does.
function excludedBy(st, v) {
  return st && st.excludes && /^\d+$/.test(v) && +v > 0 ? { [st.excludes]: "0" } : {};
}
function settingControl(st, prefix, onchange, disabled) {
  if (st.choices.length > 4) {
    const sel = document.createElement("select");
    sel.disabled = !!disabled;
    for (const o of st.choices) {
      const op = el("option", "", o.label);
      op.value = o.value; op.selected = o.value === st.value;
      sel.append(op);
    }
    sel.onchange = () => onchange(st.key, sel.value);
    const f = el("label", "field", st.label);
    f.title = st.help;
    f.append(sel);
    return f;
  }
  const seg = el("span", "segmented");
  seg.setAttribute("role", "radiogroup");
  seg.setAttribute("aria-label", st.label);
  for (const o of st.choices) {
    const inp = document.createElement("input");
    inp.type = "radio"; inp.name = prefix + st.key; inp.id = prefix + st.key + "-" + o.value;
    inp.value = o.value; inp.checked = o.value === st.value; inp.disabled = !!disabled;
    inp.onchange = () => onchange(st.key, o.value);
    const lab = el("label", "", o.label);
    lab.htmlFor = inp.id;
    if (o.note) lab.append(el("small", "", o.note));
    seg.append(inp, lab);
  }
  const g = el("span", "group");
  g.title = st.help;
  g.append(el("span", "k", st.label), seg);
  return g;
}
function renamed(t) { return t.planned !== undefined && t.name.trim() !== t.planned; }
function topicMeta(t, meta) {
  const r = renamed(t) && !t.queryEdited;
  meta.className = "topic-meta" + (r ? " renamed" : "");
  meta.textContent = r ? "Renamed: the planner's search was for the old name" : t.notes || "";
  meta.hidden = !meta.textContent;
}
function renderTopics() {
  const n = brief.sub_topics.length, held = !!brief.instant;
  // An instant plan searches the question alone: its topic is not edited.
  $("add-topic").hidden = $("refine-form").hidden = held;
  $("topics").replaceChildren(...brief.sub_topics.map((t, i) => {
    const li = el("li", "topic"), body = el("div"), meta = el("div");
    const name = el("input", "topic-name");
    name.value = t.name; name.maxLength = 200; name.readOnly = held;
    name.setAttribute("aria-label", "Sub-topic " + (i + 1));
    const row = el("label", "topic-query"), query = el("input");
    query.value = t.query || ""; query.maxLength = 200; query.readOnly = held;
    query.placeholder = "the question + this name";
    query.setAttribute("aria-label", "Search for sub-topic " + (i + 1));
    row.append(el("span", "k", "searches"), query);
    name.oninput = () => {
      t.name = name.value;
      // An untouched planner query follows the name: dropped on a rename,
      // back when the name is.
      if (!t.queryEdited && t.planned !== undefined) query.value = t.query = renamed(t) ? "" : t.plannedQuery;
      topicMeta(t, meta);
    };
    query.oninput = () => { t.query = query.value; t.queryEdited = true; topicMeta(t, meta); };
    topicMeta(t, meta);
    body.append(name, meta, row);
    const rm = el("button", "icon-btn", "✕");
    rm.type = "button"; rm.title = "Remove"; rm.setAttribute("aria-label", "Remove sub-topic " + (i + 1));
    // A plan with no sub-topics has nothing to research.
    rm.disabled = n < 2 || held;
    rm.onclick = () => { brief.sub_topics.splice(i, 1); renderTopics(); };
    li.append(el("span", "num", String(i + 1)), body, rm);
    return li;
  }));
  refreshPlan();
}
function editedPlan() {
  return {
    question: brief.question,
    asked: brief.asked || "",
    // The planner's headline titles the report the reviewed plan runs to.
    title: brief.title || "",
    depth: { key: brief.depth.key },
    instant: !!brief.instant,
    // The plan instant replaced, put back when another depth is chosen.
    before: brief.instant ? brief.before : null,
    pinned_per_topic: brief.pinned_per_topic || 0,
    // The run's chosen concurrency goes on with the plan it reviewed: left
    // out, the run of it took the configured value.
    concurrency: brief.concurrency || 0,
    // The run's chosen reasoning effort cap goes on with the plan too.
    effort: brief.effort || "",
    resolve_conflicts: brief.resolve_conflicts || "",
    academic: brief.academic || "",
    scope: brief.scope || "",
    domains: brief.domains || [],
    // The round's setting is the plan's, as in the CLI brief's f key; left
    // out, an edited plan ran the round the reader turned off.
    no_follow_ups: !!brief.no_follow_ups,
    // The report's shape is the plan's too, the brief's t key on the page.
    report: brief.report || {},
    // The reading the plan was made for, and what was asked to get it.
    questions: brief.questions || [],
    clarifications: brief.clarifications || [],
    // The pages a plan revisits are carried from the plan under review so an
    // edited plan sent back keeps every chosen page.
    revisit: brief.revisit || [],
    // The planning the plan took so far, for the run of it to count.
    cost: brief.cost || null,
    sub_topics: brief.sub_topics.filter(t => t.name.trim()).map(t => {
      const name = t.name.trim(), query = (t.query || "").trim(), notes = t.notes || "";
      // A topic keeps the planner's mark for papers however it is reworded.
      const papers = t.papers ? { papers: true } : {};
      // The planner's terms judge results for the planner's query, so they
      // go only with it, under its name.
      if (t.planned !== undefined && name === t.planned && query === t.plannedQuery) return { name, notes, query, terms: t.terms, ...papers };
      // No query searches the question with the name, as the run does for
      // any sub-topic without one.
      return query ? { name, notes, query, ...papers } : { name, notes, ...papers };
    }),
  };
}
$("add-topic").onsubmit = ev => {
  ev.preventDefault();
  const name = $("new-topic").value.trim(), query = $("new-query").value.trim();
  if (!name) return;
  brief.sub_topics.push({ name, notes: "added by you", query, queryEdited: !!query });
  $("new-topic").value = $("new-query").value = "";
  renderTopics();
};
$("refine-form").onsubmit = ev => {
  ev.preventDefault();
  const refine = $("refine-text").value.trim();
  if (!refine || !brief || brief.instant || refineFrom || launching || running || preparing) return;
  // Held before the wait, or a second press launched the change twice; an
  // edit made just before is part of the plan changed.
  refineFrom = brief;
  // Nor is the plan started or discarded while it is on its way: both were
  // sent, and whichever the server read first had the run.
  // Held until the change's run is on screen, which is after the answer.
  holdReview(true);
  $("brief-msg").textContent = "";
  launchOnce(async () => {
    await editsApplied();
    const plan = editedPlan();
    if (!plan.sub_topics.length) throw new Error("Keep at least one named sub-topic.");
    if (plan.report?.images) {
      const { refused, image, cost } = await askImages(plan);
      if (cost && brief === refineFrom) setReviewCost(cost);
      // Shown here as well as by the launch, which knows only the text.
      if (refused) { showRefusal(refused, image); throw new Error(refused); }
      // What the check spent goes with the plan the change is made from.
      plan.cost = laterCost(plan.cost, cost);
    }
    keepDraft({ refine, plan });
    const r = await postRun({ plan: await fittingPlan(plan), plan_only: true, refine, reviewed: planStamp, ...reviewCaps });
    if (!r.ok) throw new Error((await r.text()).trim());
  }, failed => { refineFrom = null; keepDraft(null); holdReview(false); $("brief-msg").textContent = failed; });
};
$("discard").onclick = () => {
  try { sessionStorage.setItem("discarded-plan", planStamp); } catch {}
  // A failed change's draft goes with it: another tab's change in the same
  // words, cancelled, brought the discarded plan back on a reload.
  keepDraft(null);
  clearAgain(planAsked && planAsked.question);
  brief = null; show("home");
};
$("start").onclick = () => launchOnce(async () => {
  if (!brief || refineFrom) return;
  // Nor is the plan changed or discarded while its run is on the way.
  holdReview(true);
  $("brief-msg").textContent = "";
  try {
    // A choice made just before is applied first, or the run took the plan
    // from before it.
    await editsApplied();
    const plan = editedPlan();
    if (!plan.sub_topics.length) throw new Error("Keep at least one named sub-topic.");
    const r = await postRun({ plan: await fittingPlan(plan), reviewed: planStamp, ...reviewCaps });
    if (!r.ok) throw new Error((await r.text()).trim());
    clearRevisits();
  } finally { holdReview(false); }
}, text => { $("brief-msg").textContent = text; });

// ---- clarifying questions ------------------------------------------------

// planAsked is the request the plan under review was made from, and
// reviewValues the review settings' values as /api/plan last worked them
// out: a plan made again for new answers keeps what the review chose.
let planAsked = null, reviewValues = {};
// reviewCaps are the caps the plan under review was launched with: its image
// check, a change to it and its run go out under them.
let reviewCaps = {};
// clarifyFor is the request the questions on screen will plan, and whether
// they were opened from the review.
let clarifyFor = null;

// cost is the planning done so far, carried into the plan the answers make:
// the questions' own, or the reviewed plan's when they are answered again,
// whose planning was spent all the same.
function showQuestions(req, qs, prior, review, cost) {
  clarifyFor = { req, qs, review, cost: cost || null };
  $("clarify-question").textContent = req.question;
  $("clarify-lede").textContent = review
    ? "A new reading is a new plan: the sub-topics are planned again, and edits to them are replaced."
    : "The answers decide what is researched. Skip one to leave it to the research.";
  $("clarify-back").textContent = review ? "back to the plan" : "discard";
  $("questions").replaceChildren(...qs.map((q, i) => questionField(q, i, prior)));
  $("clarify-msg").textContent = "";
  show("clarify");
}
// questionField is one question's readings, then a reading of one's own and
// skip. It opens on the answer given before, else on the likeliest reading,
// as the terminal's picker does.
function questionField(q, i, prior) {
  const box = el("div", "question"), text = el("div", "q-text", q.text), name = "q-" + i;
  text.id = name + "-text";
  box.setAttribute("role", "radiogroup");
  box.setAttribute("aria-labelledby", text.id);
  box.append(text);
  const before = prior ? prior.find(c => c.question === q.text) : undefined;
  const at = !prior ? 0 : before ? q.options.indexOf(before.answer) : -1;
  const choice = (value, checked, ...label) => {
    const l = el("label"), r = el("input");
    r.type = "radio"; r.name = name; r.value = value; r.checked = checked;
    l.append(r, ...label);
    box.append(l);
    return r;
  };
  q.options.forEach((o, j) => choice(String(j), j === at, o));
  const own = el("input");
  own.type = "text"; own.maxLength = 300; own.placeholder = "another reading…";
  own.setAttribute("aria-label", "Another reading");
  const ownRadio = choice("own", !!before && at < 0, own);
  if (before && at < 0) own.value = before.answer;
  own.oninput = () => { ownRadio.checked = true; };
  choice("skip", !!prior && !before, el("span", "muted", "skip: leave it to the research"));
  return box;
}
// answersFor is the answers the form holds: a skipped question, or one of
// one's own left empty, has none.
function answersFor(qs) {
  const out = [];
  qs.forEach((q, i) => {
    const r = $("questions").querySelector(`input[name="q-${i}"]:checked`);
    if (!r || r.value === "skip") return;
    const answer = r.value === "own" ? r.closest("label").querySelector("input[type=text]").value.trim() : q.options[+r.value];
    if (answer) out.push({ question: q.text, answer });
  });
  return out;
}
$("clarify-form").onsubmit = ev => {
  ev.preventDefault();
  const c = clarifyFor;
  if (!c) return;
  // What was asked of the plan still holds for the new answers.
  const asked = c.review && brief ? (brief.clarifications || []).filter(a => !a.question) : [];
  const answers = { questions: c.qs, answers: [...answersFor(c.qs), ...asked], cost: c.cost };
  $("clarify-msg").textContent = "";
  launchOnce(() => launchPlan(c.req, answers, $("clarify-msg")), () => {}); // it says its own
};
$("clarify-back").onclick = () => {
  const review = clarifyFor && clarifyFor.review, req = clarifyFor && clarifyFor.req;
  clarifyFor = null;
  if (review && brief) { show("brief"); return; }
  try { sessionStorage.setItem("discarded-plan", planStamp); } catch {}
  clearAgain(req && req.question);
  show("home");
};
// launchPlan makes the plan for req's question and settings and the reading
// answers gives. handoff is the launch made the moment the clarify step
// ends, which may find its slot still held (launchAfter).
async function launchPlan(req, answers, msg, handoff) {
  const from = clarifyFor;
  const imagesOn = () => from.review ? brief?.report?.images : req.settings?.images === "on";
  let text = "", settings;
  try {
    do {
      if (!handoff) {
        // A pick still being saved is the model the plan would run on.
        if (modelPick) await unlessCancelled(modelPick);
        const refused = await unlessCancelled(from.review ? checkAnswersImages(from) : checkFirstImages(from));
        if (clarifyFor !== from) return;
        if (refused) throw new Error(refused);
        answers.cost = from.cost;
      }
      settings = await fitting(req.settings || {});
      // Left for the review or the start screen while it waited.
      if (!handoff && clarifyFor !== from) return;
      // A model picked during either wait is checked before the plan goes out.
    } while (!handoff && uncheckedPick && imagesOn());
    const body = { question: req.question, settings, domains: req.domains || [], plan_only: true, answers, ...capsOf(req) };
    if (req.revisit && req.revisit.length) body.revisit = req.revisit;
    // What a review or an image check of the questions spent goes with the
    // answers.
    if (!handoff && (from.review || from.checked)) body.reviewed = planStamp;
    const r = handoff ? await launchAfter(body) : await postRun(body);
    if (r.ok) return;
    text = (await r.text()).trim();
  } catch (err) { text = String(err.message || err); }
  if (msg) { msg.textContent = text; return; }
  show("home"); $("msg").textContent = text;
}
// launchAfter launches the step that follows a run: the run's done line
// reaches the page a moment before the server lets go of its slot, so a
// launch made on it can be refused as one too many for a while.
async function launchAfter(body) {
  for (let i = 0; ; i++) {
    const r = await postRun(body);
    if (r.status !== 409 || i >= 20) return r;
    await new Promise(res => setTimeout(res, 100));
  }
}
// showReading shows, under the question, the reading the plan was made for,
// and a way to answer again.
function showReading() {
  const qs = brief.questions || [], cs = brief.clarifications || [];
  const p = $("brief-reading");
  const answers = cs.filter(c => c.question);
  p.hidden = !qs.length && !cs.length;
  if (p.hidden) { p.replaceChildren(); return; }
  if (!qs.length) { p.replaceChildren(...readingNodes(cs)); return; }
  const change = el("button", "btn sm ghost", "change answers");
  change.type = "button";
  // New answers plan again, which an instant plan does not do (the brief's
  // c key is held too): another depth first, and the plan instant replaced
  // is kept to put back.
  change.disabled = !!brief.instant;
  change.title = brief.instant ? "Instant holds every option at its least: pick another depth to change the answers" : "";
  // A setting chosen just before is worked out first, or the new plan took
  // the one from before it, as Start research waits for it.
  change.onclick = async () => { await planEdits; if (brief && !brief.instant) showQuestions(reviewAsked(), qs, cs, true, brief.cost); };
  p.replaceChildren(...(answers.length ? [] : [el("span", "k", "read as "), "the research's guess: no question answered", ...(cs.length ? [" · "] : [])]), ...readingNodes(cs), change);
}
// readingNodes are the answers, each after the question it answers: the
// answers alone said "US · 2020s" without saying to what.
function readingNodes(cs) {
  // The changes asked of the plan, which have no question, follow.
  return cs.flatMap((c, i) => [i ? " · " : c.question ? el("span", "k", "read as ") : "", el("span", "k", (c.question || "refined") + " "), el("b", "", c.answer)]);
}
// showRunReading puts the reading under the run's question, as the
// terminal's live frame and the report carry it past the brief.
function showRunReading(cs) {
  const p = $("run-reading");
  p.hidden = !(cs && cs.length);
  p.replaceChildren(...(p.hidden ? [] : readingNodes(cs)));
}
// reviewAsked is the plan's request with what the review chose over it: its
// settings, its sites, and its pinned budget, which a depth chosen in the
// review clears (ui.ApplyToPlan). The pages to revisit were chosen for the
// question, not the reading, so new answers keep them (Options.replan).
function reviewAsked() {
  const req = planAsked || { question: brief.asked || brief.question, settings: {} };
  const settings = { ...(req.settings || {}), ...(brief.effort ? { effort: brief.effort } : {}),
    ...(brief.resolve_conflicts ? { "resolve-conflicts": brief.resolve_conflicts } : {}),
    ...(brief.academic ? { academic: brief.academic } : {}), ...reviewValues, sources: String(brief.pinned_per_topic || 0) };
  return { question: req.question, settings, domains: brief.domains || [], revisit: (brief.revisit || []).map(r => r.id), ...reviewCaps };
}
