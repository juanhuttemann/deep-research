// Follow-up questions and the report editor: turns, edits, the diff, undo and copy.
"use strict";

// ---- follow-up questions, answered from the open run's saved sources -----

// The conversation is the page's: each question carries it, so two tabs on
// a run do not mix. The server saves each turn with the run, where the
// terminal keeps its own, and every report loaded starts from what is saved.
// The run is an object, so an answer to a question about the run before is
// recognised by identity and dropped.
let askRun = null, turns = [];
// sentTurns is what a question carries of the conversation: the turns the
// model is given (agent's chatTurnsSent), each text a little over what it is
// cut to there (chatAnswerRunes). A saved conversation has no end, and sent
// whole it would outgrow the request's limit. Of its edits the latest count.
function sentTurns() {
  const cut = s => (s || "").slice(0, 8200);
  return turns.slice(-8).map(t => ({ question: cut(t.question), answer: cut(t.answer), edit: (t.edit || "").slice(-8200) }));
}
// showTurns starts run's conversation from the one saved with it. An edit
// proposed there is only said: its proposal is not this page's to apply.
function showTurns(run, got) {
  // A replay has no conversation. By its name: the server's 400 for one is also
  // its answer for a run's file it cannot read. Any failure on a run may hide
  // a conversation that the next question then goes without.
  if (run.name.startsWith("replay/")) return;
  let saved = null;
  try { saved = JSON.parse(got.body); } catch { saved = null; }
  if (!Array.isArray(saved)) {
    $("ask-msg").textContent = "The earlier questions could not be read.";
    return;
  }
  turns = saved.map(t => ({ question: t.question, answer: t.answer, edit: t.edit || "" }));
  $("chat").replaceChildren(...saved.map(t => {
    const li = el("li"), a = el("div", "prose");
    a.append(inert(t.html));
    li.append(el("div", "q", t.question), a);
    if (t.edit) li.append(editView(run, { note: t.edit }));
    return li;
  }));
}
// noteEdit tells run's conversation what an outcome did to the report with
// no turn of its own, as the server notes it in the saved one. With no turn
// yet it waits for the first, and goes with that question.
function noteEdit(run, o, waiting) {
  if (!o || !o.note) return;
  const last = turns[turns.length - 1];
  if (last) last.edit = [last.edit, o.note].filter(Boolean).join("; ");
  settle(run, waiting, { id: o.noteId, edit: o.note, told: !!last }, false);
}
// sentBefore is the part of run.before that goes with a request: while
// nothing can be saved it has no end, and sent whole it would outgrow the
// request's limit. save is the oldest of it, as the saved conversation has
// edits in the order they were made. tell is what the model is still to be
// told after those: it is not kept waiting for what cannot be saved.
function sentBefore(run) {
  const fits = notes => {
    let room = 50000;
    const over = notes.findIndex(b => (room -= b.edit.length + 80) < 0);
    return over < 0 ? notes : notes.slice(0, over);
  };
  const save = fits(run.before);
  return { save, tell: fits(run.before.slice(save.length).filter(b => !b.told)) };
}
// beforeBody is sentBefore as the server takes it (web.Before).
function beforeBody(run) {
  const { save, tell } = sentBefore(run);
  return [...save, ...tell.map(b => ({ ...b, later: true }))];
}
// settle ends a reply to a request that carried sentBefore(run). own is what
// the request itself did, if anything, and waiting the ids of the notes the
// saved conversation still does not have. One it has that is also told, on a
// turn of this conversation, is done with. The rest is sent again, each by the
// id the server gave it, for it to look up, in the order it was done. cli's
// talk.settle is the same.
function settle(run, waiting, own, told) {
  const { save, tell } = sentBefore(run), sent = new Set([...save, ...tell]), waits = new Set(waiting || []);
  if (own) {
    own.edit = own.edit.slice(0, 8200);
    run.before.push(own); sent.add(own);
  }
  run.before = run.before.flatMap(b => {
    if (!sent.has(b)) return [b];
    const now = { id: b.id, edit: b.edit, told: !!(b.told || told) };
    return now.told && !waits.has(b.id) ? [] : [now];
  });
}
// addTurn adds an answered question, the first with what was done before it,
// in the words the server saves it with (ui.WithBefore).
function addTurn(run, question, got) {
  const { save, tell } = sentBefore(run), before = [...save, ...tell].filter(b => !b.told).map(b => b.edit).join("; "), note = (got.edit && got.edit.note) || "";
  turns.push({ question, answer: got.answer, edit: [before && "before it, " + before, note].filter(Boolean).join("; ") });
  settle(run, got.waiting, note ? { id: got.edit.noteId, edit: note } : null, true);
}
function resetAsk(name) {
  askRun = { name, before: [] }; turns = [];
  $("chat").replaceChildren(); $("ask-msg").textContent = "";
  $("ask-q").disabled = false;
  $("ask-go").disabled = false;
}
function disableAsk() {
  askRun = null; turns = [];
  $("chat").replaceChildren(); $("ask-msg").textContent = "";
  $("ask-q").value = ""; $("ask-q").disabled = true;
  $("ask-go").disabled = true;
}
$("ask-form").onsubmit = async ev => {
  ev.preventDefault();
  const q = $("ask-q").value.trim(), run = askRun;
  // One question at a time: Enter submits even while Ask is disabled, and a
  // second question would go without the answer it follows, which could
  // also arrive after it.
  if (!q || !run || $("ask-go").disabled) return;
  // The question moves into the conversation at once; a failed one comes
  // back to the box, unless a new one is already being typed there.
  $("ask-q").value = "";
  $("ask-go").disabled = true; $("ask-msg").textContent = "";
  const li = el("li"), a = el("div", "prose muted", "Reading the sources…");
  li.append(el("div", "q", q), a);
  $("chat").append(li);
  try {
    const r = await fetch("/api/ask", { method: "POST", headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ run: run.name, loaded: run.loaded, question: q, turns: sentTurns(), before: beforeBody(run), proposal: run.proposal || "" }) });
    if (!r.ok) throw new Error((await r.text()).trim() || "status " + r.status);
    const got = await r.json();
    if (askRun !== run) return;
    // The edit pending in this conversation, the only one its "save it"
    // may save: the run's editor is shared with other tabs.
    run.proposal = pendingOf(got.edit);
    a.className = "prose";
    a.replaceChildren(inert(got.html));
    if (got.error) a.append(el("p", "form-msg", got.error));
    if (got.edit) {
      const d = diffView(got.edit);
      if (d) a.before(d);
      li.append(editView(run, got.edit));
    }
    if (!got.error) addTurn(run, q, got);
    else noteEdit(run, got.edit, got.waiting);
  } catch (err) {
    li.remove();
    if (askRun !== run) return;
    $("ask-msg").textContent = err.message;
    if (!$("ask-q").value) $("ask-q").value = q;
  } finally {
    if (askRun === run) $("ask-go").disabled = false;
  }
};
// diffView is an edit's change as the report reads, above the reply that
// says what it changed, as in the terminal.
function diffView(o) {
  const blocks = o.blocks && o.blocks.length ? o.blocks : (o.diff || []).map(d => ({ op: d.op, text: d.text }));
  if (!blocks.length) return null;
  const box = el("div", "diff");
  for (const b of blocks) {
    if (b.op === "+") {
      const add = el("div", "add prose");
      if (b.html) add.append(inert(b.html)); else add.textContent = b.text;
      box.append(add);
    } else box.append(el("div", b.op === "-" ? "del" : "keep", b.text));
  }
  return box;
}
// editView shows what a turn did to the report under the reply: the note,
// and with an edit pending, the buttons that keep or drop it. They do what
// "save it" and "discard that" ask the model for, through the same editor.
function editView(run, o) {
  const box = el("div", "edit");
  // Under a pending edit, "proposed an edit" says what the buttons do.
  let note = (o.note || "").split("; ").filter(p => p && !(o.pending && /^(proposed an edit|revised the proposed edit)$/.test(p))).join("; ");
  if (note) note = note.charAt(0).toUpperCase() + note.slice(1) + ".";
  if (o.pending) note = (note + " Not saved yet: apply it, discard it, or say what to change.").trim();
  if (note) box.append(el("p", "note", note));
  // Every turn that changed the revision in effect shows it on the report.
  // run.revision is the one shown, not the last one named here. A load still
  // under way may have read one this turn undid, so it is made again.
  if (o.revision !== undefined && askRun === run && (o.revision !== run.revision || run.reloading)) {
    reloadReport(run);
  }
  if (!o.pending) return box;
  const acts = el("div", "acts"), keep = el("button", "btn sm primary", "apply"), drop = el("button", "btn sm ghost", "discard");
  keep.type = drop.type = "button";
  const press = async action => {
    // Not while a question is out, nor a question while this is: the two
    // replies could come back in another order than the server took them,
    // and the later one decides which edit this conversation holds.
    if ($("ask-go").disabled) return;
    keep.disabled = drop.disabled = true;
    $("ask-go").disabled = true;
    try {
      const got = await editAction(run, action, o.proposal);
      if (askRun !== run) return;
      // The note becomes what the button did; the change shown above stays.
      box.replaceWith(editView(run, got));
    } catch (err) {
      if (askRun !== run) return;
      keep.disabled = drop.disabled = false;
      $("ask-msg").textContent = err.message;
    } finally {
      if (askRun === run) $("ask-go").disabled = false;
    }
  };
  keep.onclick = () => press("save");
  drop.onclick = () => press("discard");
  acts.append(keep, drop);
  box.append(acts);
  return box;
}
function pendingOf(o) { return (o && o.pending && o.proposal) || ""; }
async function editAction(run, action, proposal) {
  const r = await fetch("/api/edit", { method: "POST", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ run: run.name, loaded: run.loaded, action, proposal: proposal || "", before: beforeBody(run) }) });
  if (!r.ok) throw new Error((await r.text()).trim() || "status " + r.status);
  const body = await r.json(), got = body.edit || {};
  if (askRun === run) run.proposal = pendingOf(got);
  // The conversation is told what the button did, as it is told what a turn
  // did, so "undo that" after Apply means the save; not when another run was
  // opened meanwhile, whose conversation this is not.
  if (askRun === run) noteEdit(run, got, body.waiting);
  return got;
}
$("undo").onclick = async () => {
  const run = askRun;
  // One edit request at a time, as for apply and discard.
  if (!run || $("ask-go").disabled) return;
  $("undo").disabled = $("ask-go").disabled = true;
  try {
    const got = await editAction(run, "undo");
    if (askRun !== run) return;
    const li = el("li");
    li.append(editView(run, got));
    $("chat").append(li);
  } catch (err) {
    if (askRun === run) $("ask-msg").textContent = err.message;
  } finally {
    $("undo").disabled = false;
    if (askRun === run) $("ask-go").disabled = false;
  }
};
$("ask-q").addEventListener("keydown", ev => {
  if (ev.key === "Enter" && !ev.shiftKey && !ev.isComposing) { ev.preventDefault(); $("ask-form").requestSubmit(); }
});
$("copy").onclick = async () => {
  const b = $("copy");
  try { await navigator.clipboard.writeText(reportMd || ""); b.textContent = "copied"; }
  catch { b.textContent = "could not copy"; }
  setTimeout(() => { b.textContent = "copy report"; }, 2000);
};
