// app.js: the agent-kanban page. Loads the board view, follows the event stream, and wires
// the board, the drawer, the header, and the cats together. The page never computes
// transitions itself: it upserts card views and applies lane orders from the server.

import { api, request, session, initToken, setToken, knownBoard, setKnownBoard, connectEvents, setUnauthorizedHandler } from './api.js';
import { createBoard } from './board.js';
import { createDrawer } from './drawer.js';
import { LANES, h, icon, kid, toast, popover, closePopover, popoverOpen, popoverEl, watchMotion, clock, ago, elapsed, doingText, fmtTokens } from './ui.js';

const params = new URLSearchParams(location.search);

const store = {
  cards: new Map(),
  lanes: { ready: [], in_flight: [], waiting_on_me: [], review: [], done: [] },
  seq: 0,
  project: '',
  board: '',     // the board's id (contract section 5.1): this tab never switches to another
  settings: { cats: { enabled: true, calm: false, sound: false } },
  cats: [],
  orchestrator: null,
  lastVerify: null,
  server: {},
  ui: {
    openId: null,
    doneOpen: false,
    picking: null,          // { id, option } while a decision answer is being confirmed
    pickup: new Map(),      // card id -> { since, need }: changes here a Codex orchestrator reads on its next turn
    fresh: new Set(),       // cards made with N in this tab, deleted on close if left untouched
  },
};

const $ = (id) => document.getElementById(id);
let board, drawer, stream, cats = null;
// Dev only: the ?mock hooks (mock.js). Null for real users.
let mock = null;
const catSubs = new Set();
const startedFor = new Set();
let emptyBefore = null;

// Some system fonts have no real medium: Windows' static Segoe UI draws 500 as semibold.
// Measure once; where 500 matches 600, medium text uses regular instead (app.css no-medium).
function detectMedium() {
  const probe = (w) => {
    const s = document.createElement('span');
    s.style.cssText = `position:absolute;visibility:hidden;white-space:nowrap;font:${w} 14px var(--font)`;
    s.textContent = 'Stream large exports in 5 MB chunks';
    document.body.append(s);
    const width = s.getBoundingClientRect().width;
    s.remove();
    return width;
  };
  if (Math.abs(probe(500) - probe(600)) < 0.5) document.documentElement.classList.add('no-medium');
}

// Windows 11 also ships a variable Segoe UI with a real medium. Where the system face has none
// and that one loads, card titles use it at 500 (app.css has-title-medium).
async function detectTitleMedium() {
  if (!document.documentElement.classList.contains('no-medium') || !document.fonts) return;
  try {
    const faces = await document.fonts.load('500 14px "Kanban Title"');
    if (faces.length) document.documentElement.classList.add('has-title-medium');
  } catch { /* no variable face: titles keep the system font */ }
}

function emitCats(ev, payload = {}) {
  for (const fn of catSubs) {
    try { fn(ev, payload); } catch (e) { console.error('agent-kanban: cats handler failed', e); }
  }
}

/* ---------------------------------------------------------------- store updates */
const laneOfId = (id) => LANES.find((l) => store.lanes[l].includes(id)) || null;

function upsert(view) {
  if (!view || !view.id) return;
  store.cards.set(view.id, view);
  if (view.lane && store.lanes[view.lane] && !store.lanes[view.lane].includes(view.id)) {
    for (const l of LANES) store.lanes[l] = store.lanes[l].filter((x) => x !== view.id);
    const ids = store.lanes[view.lane];
    ids.splice(Math.max(0, Math.min(view.index ?? ids.length, ids.length)), 0, view.id);
  }
  drawer.update(view);
  board.schedule();
}

function forget(id) {
  store.cards.delete(id);
  for (const l of LANES) store.lanes[l] = store.lanes[l].filter((x) => x !== id);
  store.ui.pickup.delete(id);
  store.ui.fresh.delete(id);
  if (store.ui.picking && store.ui.picking.id === id) store.ui.picking = null;
  drawer.gone(id);
  board.schedule();
}

function applyBoard(b) {
  store.cards.clear();
  for (const l of LANES) {
    store.lanes[l] = (b.lanes[l] || []).map((v) => { store.cards.set(v.id, v); return v.id; });
  }
  store.seq = b.seq || 0;
  store.project = b.project || 'board';
  if (b.board) { store.board = b.board; setKnownBoard(b.board, store.project); }
  store.settings = b.settings || store.settings;
  store.cats = b.cats || [];
  store.orchestrator = b.orchestrator || null;
  store.lastVerify = b.last_verify || null;
  store.server = b.server || {};
  store.seen = Math.max(store.seen || 0, (b.server && b.server.orchestrator_seen) || 0);
  for (const id of store.lanes.in_flight) startedFor.add(id);
  if (drawer.isOpen) {
    const v = store.cards.get(drawer.id);
    if (v) drawer.update(v); else drawer.close({ restoreFocus: false });
  }
  renderHeader();
  board.render();
  updateTitle();
  paintNow();
}

/* ---------------------------------------------------------------- events */
function onEvent(ev) {
  if (ev.seq) {
    if (ev.seq <= store.seq) return;
    store.seq = ev.seq;
  }
  const d = ev.data || {};
  const id = ev.card;
  // git.activity updates server.git before the view lands, so the drawer reads the new numbers.
  if (ev.type === 'git.activity' && id) {
    store.server = { ...store.server, git: { ...(store.server.git || {}), [id]: { branch: d.branch, ahead: d.ahead, files_changed: d.files_changed, merged: d.merged } } };
    drawer.changesMoved(id);
  }
  if (d.view) upsert(d.view);
  notePickup(ev);
  if (d.lanes) for (const [lane, ids] of Object.entries(d.lanes)) if (store.lanes[lane]) store.lanes[lane] = ids.slice();

  switch (ev.type) {
    case 'card.created':
      emitCats('card:created', { id });
      break;
    case 'card.updated':
      if (d.cause === 'blocked') emitCats('badge:blocked', { id });
      // The card agent suggests the draft is ready: the view now carries suggest_ready, which
      // turns "Mark ready" blue on the card and in the drawer; draw the eye to it once.
      if (d.cause === 'suggest' && d.view && d.view.live && d.view.live.suggest_ready) board.nudge(id);
      break;
    case 'card.moved': {
      if (d.from !== d.to) {
        store.ui.pickup.delete(id);
        if (store.ui.picking && store.ui.picking.id === id) store.ui.picking = null;
        // The git summary stays while landed work waits in Review; it goes once the card is done.
        if ((d.from === 'in_flight' || d.from === 'review') && d.to !== 'review' && store.server.git && store.server.git[id]) {
          const git = { ...store.server.git };
          delete git[id];
          store.server = { ...store.server, git };
        }
      }
      emitCats('card:moved', { id, from: d.from, to: d.to, cause: d.cause });
      if (d.cause === 'land') emitCats('card:landed', { id });
      if (d.cause === 'answer' || d.cause === 'reply') emitCats('decision:answered', { id });
      if (d.cause === 'start') agentStarted(id);
      if (d.to !== 'in_flight') startedFor.delete(id);
      break;
    }
    case 'card.deleted':
      forget(id);
      startedFor.delete(id);
      emitCats('card:deleted', { id });
      break;
    case 'agent.started':
      agentStarted(id);
      break;
    case 'agent.stopped':
      drawer.activityMoved(id);
      break;
    case 'agent.note':
      drawer.onNote(id, d.text, ev.at);
      drawer.activityMoved(id);
      emitCats('agent:note', { id });
      break;
    case 'agent.activity': {
      const v = store.cards.get(id);
      if (v && v.live && d.last_activity) v.live.last_activity = d.last_activity;
      if (v && v.live) agentActivity(v, d);
      drawer.activityMoved(id);
      break;
    }
    case 'verify.result':
      store.lastVerify = { card: id, status: d.status, text: d.text, at: ev.at };
      renderHeader();
      emitCats(d.status === 'pass' ? 'verify:passed' : 'verify:failed', { id });
      break;
    case 'worktree.leftovers':
      store.server = { ...store.server, leftovers: d.count || 0, leftover_paths: d.paths || [] };
      renderHeader();
      if (d.count > 0) emitLeftovers();
      break;
    case 'orchestrator.connected':
      store.orchestrator = { connected: true, session: d.session, client: d.client, since: ev.at, heartbeat: ev.at };
      renderHeader();
      drawer.refreshComposer();
      emitCats('orchestrator:connected', {});
      break;
    case 'orchestrator.disconnected':
      store.orchestrator = { ...(store.orchestrator || {}), connected: false };
      renderHeader();
      drawer.refreshComposer();
      emitCats('orchestrator:disconnected', {});
      break;
    case 'chat.message':
    case 'chat.delta':
    case 'chat.state':
      drawer.onChatEvent(ev);
      break;
    case 'settings.updated':
      store.settings = d.settings || store.settings;
      store.cats = d.cats || store.cats;
      applyCatSettings();
      drawer.refreshComposer();
      break;
    case 'cost.updated':
      // v1.1: header cost totals. The card view was already upserted above.
      break;
    case 'server.resync':
      reload();
      return;
    case 'orchestrator.seen':
      if (typeof d.seq === 'number' && d.seq > (store.seen || 0)) { store.seen = d.seq; clearSeen(); }
      return;
    case 'server.hello':
      if (typeof d.seq === 'number' && d.seq < store.seq) { reload(); return; }
      break;
    default:
      break;
  }
  board.schedule();
  afterChange();
  nowOnEvent(ev);
}

function agentStarted(id) {
  if (startedFor.has(id)) return;
  startedFor.add(id);
  emitCats('agent:started', { id });
}

function afterChange() {
  updateTitle();
  const empties = LANES.filter((l) => store.lanes[l].length === 0);
  if (emptyBefore) for (const l of empties) if (!emptyBefore.includes(l)) emitCats('lane:empty', { lane: l });
  emptyBefore = empties;
}

function updateTitle() {
  const n = store.lanes.waiting_on_me.length;
  document.title = (n ? `(${n}) ` : '') + (store.project || 'board') + ' · agent-kanban';
}

async function reload() {
  try {
    const b = await api.board();
    applyBoard(b);
    if (stream) stream.reset(b.seq);
  } catch (e) {
    if (e.code !== 'unauthorized') toast(e.message, { kind: 'error' });
  }
}

/* ---------------------------------------------------------------- actions */
const actions = {
  open(id, opts = {}) {
    if (!store.cards.has(id)) return;
    drawer.open(id, opts);
    board.setOpen(id);
    board.reveal(id);
  },
  closed(id, touched, restoreFocus) {
    board.setOpen(null);
    if (store.ui.fresh.has(id)) {
      store.ui.fresh.delete(id);
      const v = store.cards.get(id);
      const blank = v && v.title === 'New card' && !v.goal && !v.why && !(v.done_when || []).length && !(v.scope || []).length;
      if (!touched && blank) {
        api.remove(id).then(() => forget(id), () => {});
        return;
      }
    }
    if (restoreFocus) board.el(id)?.querySelector('.card-open')?.focus({ preventScroll: true });
  },
  // N and the lane's New button open quick add; the drawer would cover it on a narrow screen.
  quickAdd() {
    if (drawer.isOpen) drawer.close({ restoreFocus: false });
    board.openQuickAdd();
  },
  // Quick add: a titled draft and no chat, so no card agent turn and no tokens.
  async addCard(title) {
    try {
      const v = await api.create({ title, draft: true, position: 'bottom' });
      upsert(v);
      board.render();
      board.reveal(v.id);
      $('sr').textContent = `Added ${kid(v.id)} to Ready`;
      return true;
    } catch (e) { fail(e); return false; }
  },
  // Talk it through: a draft opened on its chat. Untitled, it is deleted on close if left blank.
  async newCard(title = '') {
    try {
      const v = await api.create(title ? { title, draft: true, position: 'bottom' } : { draft: true, position: 'bottom' });
      upsert(v);
      if (!title) store.ui.fresh.add(v.id);
      board.render();
      actions.open(v.id, { focus: 'chat' });
    } catch (e) { fail(e); }
  },
  async markReady(id) {
    const v = store.cards.get(id);
    if (!v) return;
    if (!v.goal || !(v.done_when || []).length) {
      actions.open(id, { focus: 'goal' });
      toast('Add a goal and at least one done-when check first.');
      return;
    }
    try {
      actions.willAct(id);
      upsert(await api.ready(id));
      store.ui.fresh.delete(id);
      actions.pickup(id);
    } catch (e) { fail(e); }
  },
  async remove(id) {
    try {
      await api.remove(id);
      forget(id);
      afterChange();
    } catch (e) { fail(e); }
  },
  confirmRemove(anchor, v) {
    const box = h('div.confirm-pop', null,
      h('p', null, `Delete ${kid(v.id)}?`),
      h('p.muted', null, v.lane === 'in_flight' ? 'The orchestrator is told to stop its agent.' : 'The card file is removed. Git history keeps committed versions.'),
      h('div.confirm-row', null,
        h('button.btn.is-danger', { type: 'button', onclick: () => { closePopover(); actions.remove(v.id); } }, 'Delete'),
        h('button.btn', { type: 'button', onclick: () => closePopover() }, 'Cancel')));
    popover(anchor, box);
  },
  async stop(id, then) {
    try {
      actions.willAct(id);
      upsert(await api.stop(id, then));
      actions.pickup(id);
    } catch (e) { fail(e); }
  },
  async answer(id, option, note) {
    try {
      const v = await api.answer(id, option, note);
      store.ui.picking = null;
      upsert(v);
      afterChange();
    } catch (e) { fail(e); }
  },
  // Answers a task waiting on the user; the card moves back to the top of Ready with the reply.
  // Resolves true once it went through, so the drawer can clear its note.
  async reply(id, option, note) {
    try {
      upsert(await api.reply(id, option, note));
      afterChange();
      $('sr').textContent = `Answered ${kid(id)}; it is back in Ready`;
      return true;
    } catch (e) { fail(e); return false; }
  },
  async reopen(id) {
    try {
      const v = await api.reopen(id);
      upsert(v);
      board.render();
      actions.open(v.id);
      toast(`Reopened as ${kid(v.id)} in Ready`);
    } catch (e) { fail(e); }
  },
  // Review: one card or all of them to Done, or one sent back as a new Ready card that opens.
  async reviewed(id) {
    try {
      upsertAll(await api.reviewed(id));
      board.render();
      afterChange();
      $('sr').textContent = `Marked ${kid(id)} reviewed`;
    } catch (e) { fail(e); }
  },
  async reviewAll() {
    const n = store.lanes.review.length;
    if (!n) return;
    try {
      const r = await api.reviewedAll();
      upsertAll(r);
      board.render();
      afterChange();
      const done = r && Array.isArray(r.reviewed) ? r.reviewed.length : n;
      toast(done === 1 ? 'Marked 1 card reviewed' : `Marked ${done} cards reviewed`);
    } catch (e) { fail(e); }
  },
  async sendBack(id, note, ready) {
    try {
      const r = await api.sendBack(id, note, ready);
      upsertAll(r);
      // The new card is the one that came back with reopened_from naming the original.
      const fresh = viewsIn(r).find((v) => v.reopened_from === id && v.id !== id);
      board.render();
      afterChange();
      if (fresh) {
        actions.open(fresh.id);
        toast(`Sent back as ${kid(fresh.id)} in Ready`);
      } else toast(`Sent ${kid(id)} back to Ready`);
    } catch (e) { fail(e); }
  },
  async reorder(id, lane, ids, before, announce) {
    const prev = store.lanes[lane].slice();
    store.lanes[lane] = ids;
    board.render();
    if (announce) $('sr').textContent = announce;
    try {
      const r = await api.move(id, before);
      if (r && r.lane && store.lanes[r.lane]) store.lanes[r.lane] = r.order;
      board.schedule();
    } catch (e) {
      store.lanes[lane] = prev;
      board.render();
      fail(e);
    }
  },
  async setWaitsOn(id, list) {
    const v = store.cards.get(id);
    if (!v) return;
    try {
      upsert(await api.patch(id, { waits_on: list }, { waits_on: v.waits_on || [] }));
    } catch (e) {
      if (e.code === 'stale' && e.card) { upsert(e.card); toast(`${kid(id)} changed elsewhere. Check its waits-on and try again.`); }
      else fail(e);
    }
  },
  waitsOnPicker(anchor, id) { waitsOnPicker(anchor, id); },
  upsert,
  repaint(id) { board.repaint(id); },
  willAct(id) { pickupFloor.set(id, store.seq); },
  // A Codex orchestrator reads changes on its next turn. Remember which change to wait for;
  // the note clears when orchestrator.seen reaches that change's seq.
  pickup(id) {
    const o = store.orchestrator;
    if (!o || !o.connected || o.client !== 'codex') return;
    const recent = lastActionable.get(id);
    const since = pickupFloor.get(id) ?? store.seq;
    store.ui.pickup.set(id, { since, need: recent && recent.seq > since ? recent.seq : 0 });
    clearSeen();
    board.repaint(id);
  },
  copy(text, msg) {
    navigator.clipboard.writeText(text).then(() => toast(msg), () => toast(text));
  },
};

// Actionable changes made from this tab (the ones watch reports), by card, with their seq.
const lastActionable = new Map();
// The event seq when an action started, so a pickup only waits for that action's own event.
const pickupFloor = new Map();
const isActionable = (ev) => ev.by === 'ui' && ev.card && (
  (ev.type === 'card.updated' && ev.data && ev.data.cause === 'ready')
  || ev.type === 'stop.requested'
  || (ev.type === 'chat.message' && ev.data && ev.data.message && ev.data.message.to === 'orchestrator' && ev.data.message.role === 'user'));

function notePickup(ev) {
  if (!ev.seq || !isActionable(ev)) return;
  lastActionable.set(ev.card, { seq: ev.seq });
  const p = store.ui.pickup.get(ev.card);
  if (p && !p.need && ev.seq > p.since) p.need = ev.seq;
}

function clearSeen() {
  for (const [id, p] of store.ui.pickup) {
    if (p.need && store.seen >= p.need) { store.ui.pickup.delete(id); board.repaint(id); }
  }
}

// Review endpoints answer with a card view (reviewed: the moved card; send-back: the new one) or
// {reviewed: [ids]}; the page takes every card view it finds, and card.moved and card.created
// events bring the rest.
function viewsIn(r) {
  if (!r || typeof r !== 'object') return [];
  if (Array.isArray(r)) return r.flatMap(viewsIn);
  if (typeof r.id === 'number' && r.lane) return [r];
  return Object.values(r).filter((x) => x && typeof x === 'object').flatMap(viewsIn);
}
function upsertAll(r) {
  for (const v of viewsIn(r)) upsert(v);
  if (r && r.lanes && typeof r.lanes === 'object' && !Array.isArray(r.lanes)) {
    for (const [lane, ids] of Object.entries(r.lanes)) if (store.lanes[lane] && Array.isArray(ids) && ids.every((x) => typeof x === 'number')) store.lanes[lane] = ids.slice();
  }
}

function fail(e) {
  if (e.code === 'unauthorized') return;
  if (e.card) upsert(e.card);
  toast(e.message, { kind: 'error' });
}

function waitsOnPicker(anchor, id) {
  const v = store.cards.get(id);
  if (!v) return;
  const sel = new Set(v.waits_on || []);
  const candidates = [];
  for (const lane of ['ready', 'in_flight', 'waiting_on_me']) {
    for (const cid of store.lanes[lane]) {
      const c = store.cards.get(cid);
      if (c && cid !== id) candidates.push(c);
    }
  }
  const filter = h('input.field-input.pick-filter', { type: 'search', name: 'filter', placeholder: 'Filter cards', 'aria-label': 'Filter cards' });
  const list = h('div.pick-list', { role: 'group', 'aria-label': 'Cards' });
  const draw = () => {
    const q = filter.value.trim().toLowerCase();
    list.replaceChildren(...candidates
      .filter((c) => !q || c.title.toLowerCase().includes(q) || kid(c.id).includes(q))
      .map((c) => {
        const box = h('input', { type: 'checkbox', name: 'waits_on', value: String(c.id), checked: sel.has(c.id) || null });
        box.addEventListener('change', () => {
          if (box.checked) sel.add(c.id); else sel.delete(c.id);
          actions.setWaitsOn(id, [...sel]);
        });
        return h('label.pick-row', null, box, h('span.pick-id', null, kid(c.id)), h('span.pick-title', null, c.title));
      }));
    if (!list.children.length) list.append(h('p.pick-empty', null, 'No matching cards.'));
  };
  filter.addEventListener('input', draw);
  draw();
  popover(anchor, h('div.picker', null, h('p.pop-title', null, `${kid(id)} waits on`), filter, list), { className: 'is-wide' });
}

/* ---------------------------------------------------------------- header */
function renderHeader() {
  $('project').textContent = store.project || 'board';
  const phase = store.server && store.server.status_phase;
  $('phase').textContent = phase || '';
  $('phase').hidden = !phase;

  const o = store.orchestrator;
  const orch = $('hdr-orch');
  const on = !!(o && o.connected);
  orch.classList.toggle('is-on', on);
  orch.replaceChildren(h('span.conn-dot', { 'aria-hidden': 'true' }), on ? (o.client === 'codex' ? 'Codex orchestrator' : 'Orchestrator') : 'No orchestrator');
  orch.title = on ? `${o.client || 'unknown'} session, connected since ${clock(o.since)}` : 'No session holds the orchestrator lease. Ready cards wait until one attaches.';

  const lv = store.lastVerify;
  const ver = $('hdr-verify');
  ver.hidden = !lv;
  if (lv) {
    const ok = lv.status === 'pass';
    ver.className = 'hdr-item ' + (ok ? 'hdr-pass' : 'hdr-fail');
    ver.replaceChildren(h('span.inline-ico', { html: ok ? icon.check : icon.cross }), h('span.hdr-trunc', null, lv.text || lv.status),
      h('span.hdr-short', null, ok ? 'verify' : 'verify failed'), h('span.hdr-age', null, lv.at ? ago(lv.at) : ''));
    ver.title = `Last verify${lv.card ? ' on ' + kid(lv.card) : ''}: ${lv.status}. ${lv.text || ''}`;
  }

  const n = (store.server && store.server.leftovers) || 0;
  const lo = $('hdr-leftovers');
  lo.hidden = !n;
  if (n) {
    lo.replaceChildren(h('span.inline-ico', { html: icon.warn }), String(n), h('span.hdr-long', null, ` leftover worktree${n === 1 ? '' : 's'}`));
    const paths = store.server.leftover_paths || [];
    lo.title = 'Run the worktree sweep. ' + paths.join(', ');
  }
}

function emitLeftovers() {
  const el = $('hdr-leftovers');
  if (el.hidden) return;
  emitCats('worktree:leftover', { count: store.server.leftovers, rect: el.getBoundingClientRect() });
}

let connTimer = 0;
function setConnected(ok) {
  clearTimeout(connTimer);
  if (ok) { $('hdr-conn').hidden = true; return; }
  connTimer = setTimeout(() => { $('hdr-conn').hidden = false; }, 2000);
}

/* ---------------------------------------------------------------- Status panel */
// Wide windows show a Status column right of the lanes (named "now" in the code): a compact
// dashboard on one surface with plan usage, what the orchestrator is doing, the running agents,
// today's counts, and the last hour's activity, one line per row. Narrower windows reach the
// same dashboard as a popover from the header's Status button. It loads from /api/activity,
// then follows the event stream and refetches the counts shortly after anything that moves them.
const nowState = { today: null, orch: null, minutes: [], usage: null, branches: [], failed: false, timer: 0 };
let nowPanel = null;   // the docked column (inside the board, after the lanes)
let nowPop = null;     // the popover's dashboard while it is open

async function loadNow() {
  try {
    // The panel shows no feed, so one recent line is plenty.
    const r = await api.activity(1);
    nowState.today = (r && r.today) || null;
    if (r && r.orchestrator) nowState.orch = r.orchestrator;
    if (r && Array.isArray(r.minutes)) nowState.minutes = r.minutes.slice(-60);
    if (r && 'usage' in r) nowState.usage = r.usage || null;
    if (r && Array.isArray(r.branches)) nowState.branches = r.branches;
    nowState.failed = false;
  } catch (e) {
    // An older server has no /api/activity: drop Today and the last hour, keep the rest.
    if (e.code !== 'unauthorized') nowState.failed = true;
  }
  paintNow();
}
function refetchNow() {
  clearTimeout(nowState.timer);
  nowState.timer = setTimeout(loadNow, 1500);
}

// The last hour, one bucket per minute: an activity event counts in the current minute right
// away; the next fetch brings the server's own counts.
function bumpMinute(who) {
  const m = nowState.minutes;
  if (!m.length) return;
  const cur = Math.floor(Date.now() / 60000) * 60000;
  let last = m[m.length - 1];
  if (Date.parse(last.t) < cur) {
    last = { t: new Date(cur).toISOString(), agents: 0, orchestrator: 0 };
    m.push(last);
    if (m.length > 60) m.shift();
  }
  last[who] = (last[who] || 0) + 1;
}

// Events that can move Today's counts. Feed events also say so with data.activity.
const COUNTED = new Set(['card.moved', 'card.created', 'verify.result', 'agent.stopped', 'cost.updated']);

function nowOnEvent(ev) {
  const d = ev.data || {};
  if (ev.type === 'orchestrator.activity') {
    // The event names its fields {state, client, tool, target, since, at}; /api/activity names
    // the same ones last_tool, last_target, and last_at.
    const o = d.orchestrator || d;
    const next = { ...(nowState.orch || {}), ...o };
    if (o.tool !== undefined) next.last_tool = o.tool;
    if (o.target !== undefined) next.last_target = o.target;
    if (o.at) next.last_at = o.at;
    nowState.orch = next;
    if (!o.state || o.state === 'working') bumpMinute('orchestrator');
  } else if (ev.type === 'agent.activity') bumpMinute('agents');
  else if (ev.type === 'usage.updated') nowState.usage = d.usage || d;
  else if (ev.type === 'branches.updated' && Array.isArray(d.branches)) nowState.branches = d.branches;
  else if (ev.type === 'orchestrator.disconnected') nowState.orch = { ...(nowState.orch || {}), state: 'offline' };
  else if (ev.type === 'orchestrator.connected') nowState.orch = { ...(nowState.orch || {}), state: 'idle', client: d.client || (nowState.orch || {}).client, since: ev.at };
  if (d.activity || COUNTED.has(ev.type)) refetchNow();
  paintNow();
}

// agent.activity: fold the agent's current tool and target, its latest message, and its tokens
// so far into the card's live agents. The data is flat, {agent: key, tool, target,
// last_activity, said, said_at, run_tokens}; an agent object also works.
function agentActivity(v, d) {
  const a = d.agent && typeof d.agent === 'object' ? d.agent : d;
  const key = a.key || (typeof d.agent === 'string' ? d.agent : '');
  const list = v.live.agents || [];
  const hit = (key && list.find((x) => x.key === key)) || (list.length === 1 ? list[0] : null);
  if (!hit) return;
  for (const k of ['last_tool', 'last_target', 'tokens', 'last_activity', 'last_seen', 'said', 'said_at', 'run_tokens']) if (a[k] !== undefined) hit[k] = a[k];
  if (a.tool !== undefined) hit.last_tool = a.tool;
  if (a.target !== undefined) hit.last_target = a.target;
  if (d.last_activity) hit.last_activity = d.last_activity;
}

// One row per running agent on an In flight card; a card whose agent the hooks have not
// reported yet shows its dispatch record instead.
function nowAgents() {
  const rows = [];
  for (const id of store.lanes.in_flight) {
    const v = store.cards.get(id);
    if (!v) continue;
    const live = v.live || {};
    const running = (live.agents || []).filter((a) => !a.stopped);
    const list = running.length ? running : v.agent ? [{ model: v.agent.model, label: v.agent.label, started: v.agent.started }] : [];
    for (const a of list) rows.push({ v, a, live });
  }
  return rows;
}

const sinceText = (t) => (ago(t) === 'now' ? 'now' : ago(t) + ' ago');

// An agent on one line: its card id (opens the card), what it is doing, how long it has run,
// and its model. The card title, its latest message, tokens, and last activity are in the
// tooltip; a stale agent's dot turns amber.
function nowAgentRow({ v, a, live }) {
  const act = doingText(a.last_tool, a.last_target) || (live.phase ? live.phase : 'working');
  const last = a.last_activity || live.last_activity || a.last_seen;
  const model = a.model || 'agent';
  // tokens is what the transcript said at the agent's last stop; run_tokens what it says so far.
  const tokens = Math.max(a.tokens || 0, a.run_tokens || 0);
  const facts = [model, tokens ? fmtTokens(tokens) + ' tokens' : '', last ? 'last activity ' + sinceText(last) : ''].filter(Boolean);
  const tip = [`${kid(v.id)}: ${v.title}`, act, a.said ? `“${a.said}”` : '', facts.join(' · ')].filter(Boolean);
  if (live.stale) tip.push('No activity for 10 minutes');
  return h('li', null, h('button.dash-agent', {
    type: 'button', class: live.stale ? 'is-stale' : null, title: tip.join('\n'), dataset: { card: v.id },
    'aria-label': `${kid(v.id)}: ${v.title}. ${model}, ${act}${a.started ? ', running ' + elapsed(a.started) : ''}${live.stale ? ', no activity for 10 minutes' : ''}${tokens ? ', ' + fmtTokens(tokens) + ' tokens' : ''}`,
    onclick: () => actions.open(v.id),
  },
  h('span.dash-id', null, kid(v.id)),
  h('span.dash-act', null, act),
  h('span.dash-time', a.started ? { dataset: { elapsed: a.started } } : null, a.started ? elapsed(a.started) : ''),
  h('span.dash-model', null, h('span.live-dot', { 'aria-hidden': 'true' }), model)));
}

// Plan usage: one line per limit window, the client named at the start of its group, a thin bar
// that turns amber at 70% and red over 90%, and when it resets in local time. A reading over 30
// minutes old shows muted with "as of" in place of the reset. Missing clients and windows drop
// out; with nothing at all the section hides.
const USAGE_STALE = 30 * 60 * 1000;
const hm = (t) => {
  const d = new Date(t), hr = d.getHours();
  return `${hr % 12 || 12}:${String(d.getMinutes()).padStart(2, '0')}${hr < 12 ? 'am' : 'pm'}`;
};
function resetsText(t) {
  const ms = Date.parse(t);
  if (!ms) return '';
  if (ms <= Date.now()) return 'reset ' + hm(ms);
  if (ms - Date.now() > 24 * 3600 * 1000) return 'resets ' + new Date(ms).toLocaleDateString('en-US', { month: 'short', day: 'numeric' });
  return 'resets ' + hm(ms);
}
function usageClients() {
  const u = nowState.usage || {};
  const ok = (w) => w && Number.isFinite(Number(w.used_percent));
  const out = [];
  const c = u.claude;
  if (c) {
    const windows = [['5h', c.five_hour], ['Weekly', c.seven_day]].filter(([, w]) => ok(w)).map(([label, w]) => ({ label, ...w }));
    if (windows.length) out.push({ name: 'Claude', windows, at: c.at });
  }
  const x = u.codex;
  if (x && Array.isArray(x.windows)) {
    const windows = x.windows.filter(ok).map((w) => ({ ...w, label: w.label || (w.window_minutes ? w.window_minutes + 'm' : '') }));
    if (windows.length) out.push({ name: 'Codex', windows, at: x.at, plan: x.plan_type });
  }
  return out;
}
function nowUsage() {
  const clients = usageClients();
  if (!clients.length) return null;
  const rows = [];
  for (const c of clients) {
    const stale = c.at && Date.now() - Date.parse(c.at) > USAGE_STALE;
    c.windows.forEach((w, i) => {
      const pct = Math.max(0, Math.min(100, Number(w.used_percent)));
      const level = stale ? '' : pct > 90 ? 'is-high' : pct >= 70 ? 'is-warn' : '';
      const resets = resetsText(w.resets_at);
      const who = c.name + (c.plan ? ' ' + c.plan : '');
      rows.push(h('div.usage-line', {
        class: [level, stale ? 'is-stale' : ''].filter(Boolean).join(' ') || null,
        title: `${who}, ${w.label} window: ${Math.round(pct)}% used${resets ? ', ' + resets : ''}${stale ? `. Read at ${hm(c.at)}` : ''}`,
      },
      h('span.usage-client', null, i === 0 ? c.name : ''),
      h('span.usage-label', null, w.label),
      h('span.usage-bar', { 'aria-hidden': 'true' }, h('i', { style: { width: pct + '%' } })),
      h('span.usage-pct', null, Math.round(pct) + '%'),
      h('span.usage-reset', null, stale ? 'as of ' + hm(c.at) : resets)));
    });
  }
  return h('section.dash-sec.now-usage', { 'aria-label': 'Plan usage' }, h('h3.dash-label', null, 'Usage'), h('div.usage-grid', null, rows));
}

// The orchestrator on one line: working (a slow green pulse), idle, or offline (no session
// holds the lease), then what it did last and how long ago. Its client is in the tooltip.
function nowOrch() {
  const o = nowState.orch || {};
  const conn = store.orchestrator;
  const state = conn && conn.connected === false ? 'offline' : o.state || (conn && conn.connected ? 'idle' : 'offline');
  const client = o.client || (conn && conn.client) || '';
  const act = doingText(o.last_tool, o.last_target);
  const since = Date.parse(o.since) ? `, ${state} since ${hm(o.since)}` : '';
  const tip = state === 'offline' ? 'No session holds the orchestrator lease' : `${client || 'Unknown'} session${since}${act ? '\nLast: ' + act : ''}`;
  return h('section.dash-sec.now-orch', { 'aria-label': `Orchestrator, ${state}${client ? ', ' + client : ''}`, title: tip },
    h('span.now-state', { class: 'is-' + state, 'aria-hidden': 'true' }),
    h('span.now-orch-name', null, 'Orchestrator'),
    h('span.now-orch-state', { class: 'is-' + state }, state),
    h('span.dash-act', null, state === 'offline' ? 'no session' : act || 'waiting for its next turn'),
    o.last_at && state !== 'offline' ? h('span.dash-time', { title: 'Since its last action', dataset: { age: o.last_at } }, ago(o.last_at)) : null);
}

function nowAgentsSec() {
  const agents = nowAgents();
  return h('section.dash-sec', { 'aria-label': 'Agents' },
    h('h3.dash-label', null, 'Agents', h('span.dash-count', null, String(agents.length))),
    agents.length ? h('ul.dash-agents', null, agents.map(nowAgentRow)) : h('p.dash-empty', null, 'No agents running.'));
}

// Branches: one line per branch, each led by a tiny git graph. Every row's graph starts with the
// same main segment in the same column, so down the section they read as one main line with a
// branch forking off per row: a curve up to the branch line, a dot per commit ahead (five at
// most, then "+n"), and "↓n" when main has moved on. Five rows, then "+N more".
const BR_STATE = { in_flight: 'in flight', merged: 'merged', leftover: 'leftover', other: 'other' };
const BR_ROWS = 5;
const BR_W = 80, BR_H = 24;
function branchGraph(b, last) {
  const ahead = Math.max(0, Number(b.ahead) || 0), behind = Math.max(0, Number(b.behind) || 0);
  const mid = BR_H / 2, y = mid + 3.5;
  const chars = (s) => s.length * 6;
  const behindText = behind ? '↓' + behind : '';
  let dots = Math.min(ahead, 5);
  // Fewer dots before the counts collide.
  const plusEnd = (n) => 19 + (n - 1) * 7 + 6 + (ahead > n ? chars('+' + (ahead - n)) : 0);
  while (dots > 1 && behindText && plusEnd(dots) > BR_W - chars(behindText) - 3) dots--;
  const xs = Array.from({ length: Math.max(dots, 1) }, (_, i) => 19 + i * 7);
  const end = xs[xs.length - 1];
  let s = `<line class="br-main" x1="5" y1="0" x2="5" y2="${last ? mid + 6 : BR_H}"/>`
    + `<path class="br-fork" d="M5 ${BR_H - 2} C5 ${mid + 2} 8 ${mid} 13 ${mid}"/>`
    + `<line class="br-line" x1="13" y1="${mid}" x2="${end}" y2="${mid}"/>`;
  s += dots ? xs.map((x) => `<circle class="br-dot" cx="${x}" cy="${mid}" r="2.6"/>`).join('') : `<circle class="br-dot is-empty" cx="19" cy="${mid}" r="2.4"/>`;
  if (ahead > dots) s += `<text class="br-plus" x="${end + 5}" y="${y}">+${ahead - dots}</text>`;
  if (behindText) s += `<text class="br-behind" x="${BR_W - 1}" y="${y}" text-anchor="end">${behindText}</text>`;
  return `<svg viewBox="0 0 ${BR_W} ${BR_H}" width="${BR_W}" height="${BR_H}" aria-hidden="true" focusable="false">${s}</svg>`;
}
function branchRow(b, last) {
  const state = BR_STATE[b.state] ? b.state : 'other';
  const card = Number(b.card) || 0;
  const full = String(b.name || '');
  let short = full.split('/').pop() || full;
  if (card && short.startsWith(`k${card}-`)) short = short.slice(`k${card}-`.length) || short;
  const ahead = Number(b.ahead) || 0, behind = Number(b.behind) || 0;
  const counts = [`${ahead} ahead`, behind ? `${behind} behind main` : ''].filter(Boolean).join(', ');
  const tip = [full, `${BR_STATE[state]}, ${counts}`, b.worktree ? 'Worktree: ' + b.worktree : '', Date.parse(b.last_commit_at) ? 'Last commit ' + sinceText(b.last_commit_at) : ''].filter(Boolean).join('\n');
  const kids = [
    h('span.br-graph', { html: branchGraph(b, last) }),
    h('span.dash-id', null, card ? kid(card) : ''),
    h('span.br-name', null, h('span.br-text', null, short),
      b.worktree ? h('span.br-wt', { html: icon.worktree }) : null),
    h('span.br-state', null, state === 'merged' || state === 'leftover' ? BR_STATE[state] : ''),
    h('span.sr-only', null, `, ${BR_STATE[state]}, ${counts}${b.worktree ? ', in a worktree' : ''}`),
  ];
  const cls = 'is-' + state;
  if (!card) return h('li', null, h('div.br-row', { class: cls, title: tip }, kids));
  return h('li', null, h('button.br-row', { type: 'button', class: cls, title: tip, dataset: { card: 'b' + card }, onclick: () => store.cards.has(card) && actions.open(card) }, kids));
}
function nowBranches() {
  const list = nowState.branches || [];
  if (!list.length) return null;
  const shown = list.slice(0, BR_ROWS), rest = list.slice(BR_ROWS);
  const rows = shown.map((b, i) => branchRow(b, !rest.length && i === shown.length - 1));
  if (rest.length) {
    const names = rest.map((b) => `${b.name} (${BR_STATE[b.state] || 'other'})`);
    rows.push(h('li', null, h('div.br-row.br-more', { title: names.join('\n') },
      h('span.br-graph', { html: `<svg viewBox="0 0 ${BR_W} ${BR_H}" width="${BR_W}" height="${BR_H}" aria-hidden="true" focusable="false"><line class="br-main is-more" x1="5" y1="0" x2="5" y2="${BR_H - 6}"/></svg>` }),
      h('span.br-more-text', null, `+${rest.length} more`),
      h('span.sr-only', null, ': ' + names.join(', ')))));
  }
  return h('section.dash-sec', { 'aria-label': 'Branches' },
    h('h3.dash-label', null, 'Branches', h('span.dash-count', null, String(list.length))),
    h('ul.br-list', null, rows));
}

// Last hour: one thin bar per minute in a short strip, agents below and the orchestrator stacked
// on top, a baseline, and the minute's counts in each bar's tooltip.
function nowSparkline() {
  const m = nowState.minutes;
  if (!m.length) return null;
  const max = Math.max(1, ...m.map((x) => (x.agents || 0) + (x.orchestrator || 0)));
  let sa = 0, so = 0;
  const pct = (n) => (n ? `max(2px, ${(n / max) * 100}%)` : '0');
  const bars = m.map((x) => {
    const a = x.agents || 0, o = x.orchestrator || 0;
    sa += a; so += o;
    return h('span.spark-bar', { title: `${clock(x.t)}: agents ${a}, orchestrator ${o}` },
      h('i.spark-o', { style: { height: pct(o) } }), h('i.spark-a', { style: { height: pct(a) } }));
  });
  return h('div.now-spark', null,
    h('div.spark-head', null, h('h3.dash-label', null, 'Last hour'),
      h('span.spark-key', { 'aria-hidden': 'true' }, h('i.spark-a'), 'agents', h('i.spark-o'), 'orchestrator')),
    h('div.spark', { role: 'img', 'aria-label': `Last hour: ${sa} agent and ${so} orchestrator actions` }, bars));
}

// Today in two short inline lines (the cards, then checks and spend) and the last hour's strip.
function nowToday() {
  if (!nowState.today && nowState.failed) return null;
  const t = nowState.today || {};
  const known = !!nowState.today;
  const num = (x, cls) => h('b', { class: cls || null }, known ? String(x || 0) : '...');
  const stat = (attrs, ...kids) => h('span.dash-stat', attrs, kids);
  const spend = [
    stat(null, num(t.verify_pass, 'is-pass'), ' pass / ', num(t.verify_fail, 'is-fail'), ' fail'),
    stat({ title: 'Tokens today, cached reads included' }, h('b', null, known ? fmtTokens(t.tokens || 0) : '...'), ' tokens'),
  ];
  if (t.usd !== null && t.usd !== undefined) spend.push(stat({ title: 'Card agent cost today' }, h('b', null, '$' + Number(t.usd).toFixed(2)), ' cost'));
  return h('section.dash-sec.now-today', { 'aria-label': 'Today' }, h('h3.dash-label', null, 'Today'),
    h('p.dash-stats', null,
      stat(null, num(t.landed), ' landed'),
      stat(null, h('b', null, String(store.lanes.review.length)), ' in review'),
      stat(null, num(t.reviewed), ' reviewed')),
    h('p.dash-stats', null, spend),
    nowSparkline());
}

const nowSections = () => [nowUsage(), nowOrch(), nowAgentsSec(), nowBranches(), nowToday()].filter(Boolean);

// Repaint both places from the state. Focus on an agent row survives the swap.
let nowQueued = false;
function paintNow() {
  if (nowQueued) return;
  nowQueued = true;
  requestAnimationFrame(() => {
    nowQueued = false;
    const f = document.activeElement;
    const card = f && f.closest && f.closest('.now-dash') && f.dataset.card;
    if (nowPanel && document.documentElement.classList.contains('has-now')) nowPanel.querySelector('.now-dash').replaceChildren(...nowSections());
    if (nowPop && nowPop.isConnected) nowPop.replaceChildren(...nowSections());
    if (card && !document.activeElement.closest('.now-dash')) {
      const again = (f.closest('.pop') ? nowPop : nowPanel)?.querySelector(`[data-card="${card}"]`);
      if (again) again.focus();
    }
  });
}

// The docked column shows only when all five lanes and the panel fit side by side.
function fitNow() {
  const cs = getComputedStyle(document.documentElement);
  const px = (k, d) => parseFloat(cs.getPropertyValue(k)) || d;
  const need = LANES.length * px('--lane-w', 288) + 2 * px('--board-px', 8) + px('--now-gap', 16) + px('--now-w', 340);
  const fits = window.innerWidth > 760 && document.documentElement.clientWidth >= need;
  const was = document.documentElement.classList.contains('has-now');
  document.documentElement.classList.toggle('has-now', fits);
  if (fits && nowPop) closePopover();
  if (fits !== was) { paintNow(); emitCats('layout:changed', {}); }
}

function setupNow() {
  nowPanel = h('aside.now', { 'aria-label': 'Status' },
    h('div.now-head', null, h('span.now-glyph', { html: icon.activity }), h('h2.now-name', null, 'Status')),
    h('div.now-body', null, h('div.now-dash')));
  $('board').append(nowPanel);
  fitNow();
  window.addEventListener('resize', fitNow);
  $('activity-btn').addEventListener('click', (e) => openNowPopover(e.currentTarget));
  // The popover keeps its times fresh; the board's own timers cover the docked column.
  setInterval(() => {
    if (!nowPop || !nowPop.isConnected) return;
    for (const el of nowPop.querySelectorAll('[data-elapsed]')) el.textContent = elapsed(el.dataset.elapsed);
    for (const el of nowPop.querySelectorAll('[data-age]')) el.textContent = ago(el.dataset.age);
  }, 1000);
  // Usage ages on its own: a reading goes stale and a window resets without any event.
  setInterval(() => { if (nowState.usage) paintNow(); }, 60 * 1000);
  loadNow();
}

function openNowPopover(anchor) {
  nowPop = h('div.now-dash.now-pop', { role: 'group', 'aria-label': 'Status' }, nowSections());
  popover(anchor, h('div.now-wrap', null, h('p.pop-title', null, 'Status'), nowPop), { className: 'is-now', onClose: () => { nowPop = null; } });
  loadNow();
}

/* ---------------------------------------------------------------- settings */
function openSettings(anchor) {
  const s = { enabled: true, calm: false, sound: false, ...((store.settings && store.settings.cats) || {}) };
  const row = (key, label, sub, disabled) => {
    const sw = h('button.switch', { type: 'button', role: 'switch', 'aria-checked': String(!!s[key]), disabled: disabled || null, 'aria-label': label });
    sw.addEventListener('click', () => {
      s[key] = !s[key];
      sw.setAttribute('aria-checked', String(s[key]));
      saveCatSettings({ ...s });
      if (key === 'enabled') openSettings(anchor);
    });
    return h('div.set-row', { class: disabled ? 'is-disabled' : null }, h('div.set-text', null, h('span.set-label', null, label), h('span.set-sub', null, sub)), sw);
  };
  const box = h('div.settings', null,
    cardAgentSection(),
    themeSection(),
    reviewSection(),
    h('p.pop-title.set-section', null, 'Cats'),
    row('enabled', 'Show cats', 'Wander the board and react to it'),
    row('calm', 'Calm cats', 'Fewer moves, more naps', !s.enabled),
    row('sound', 'Sound', 'A purr when a cat is petted', !s.enabled),
    h('div.set-foot', null,
      h('p.keys', null, h('kbd', null, 'N'), ' new card ', h('kbd', null, 'Esc'), ' close ', h('kbd', null, 'Alt'), h('kbd', null, '↑↓'), ' reorder')));
  popover(anchor, box, { className: 'is-wide' });
}

/* ---------------------------------------------------------------- theme */
// Dark by default. index.html applies the theme before the first paint (?theme=, else the saved
// choice under THEME_KEY, else dark); this is the Settings side of the same rule. The choice is
// per browser, so it lives in localStorage, and a blocked storage only means it lasts this visit.
const THEME_KEY = 'kanban.theme';
const systemDark = window.matchMedia ? matchMedia('(prefers-color-scheme: dark)') : null;
// The choice on show: the theme in effect, or System when data-theme is off.
const themeChoice = () => document.documentElement.dataset.theme || 'system';
const effectiveTheme = () => document.documentElement.dataset.theme || (systemDark && systemDark.matches ? 'dark' : 'light');

function applyTheme(choice) {
  if (choice === 'system') document.documentElement.removeAttribute('data-theme');
  else document.documentElement.setAttribute('data-theme', choice);
  try { localStorage.setItem(THEME_KEY, choice); } catch { /* blocked storage: the choice lasts this visit */ }
  if (cats) cats.setTheme(effectiveTheme());
}

// The system setting only matters in System mode, where the CSS media query already follows it;
// the cats are drawn per theme, so they follow it here.
if (systemDark) {
  systemDark.addEventListener('change', () => { if (cats && themeChoice() === 'system') cats.setTheme(effectiveTheme()); });
}

function themeSection() {
  const cur = themeChoice();
  const radio = (value, label, hint) => {
    const r = h('input', { type: 'radio', name: 'theme', value, checked: cur === value || null });
    r.addEventListener('change', () => { if (r.checked) applyTheme(value); });
    const text = hint ? h('span.set-text', null, h('span', null, label), h('span.set-sub', null, hint)) : h('span', null, label);
    return h('label.set-radio', { class: hint ? 'has-hint' : null }, r, text);
  };
  return [
    h('p.pop-title.set-section', { id: 'set-theme' }, 'Theme'),
    h('fieldset.set-models', { 'aria-labelledby': 'set-theme' },
      radio('dark', 'Dark', 'Default'),
      radio('light', 'Light'),
      radio('system', 'System', "Follows this computer's setting")),
  ];
}

// Which client and model answer card chats (board.json settings.card_agent). Model "fast" is the
// default the server picks per client (shown as Default), "orchestrator" the lease holder's
// model, anything else a name passed to the client as is.
const modelKind = (m) => (m === 'fast' ? 'fast' : !m || m === 'orchestrator' ? 'orchestrator' : 'custom');

function cardAgentSection() {
  const ca = { client: 'auto', model: 'orchestrator', ...((store.settings && store.settings.card_agent) || {}) };
  const choices = [['auto', 'Auto'], ['claude', 'Claude'], ['codex', 'Codex']];
  const seg = h('div.seg', { role: 'radiogroup', 'aria-label': 'Card agent client' },
    choices.map(([value, label]) => {
      const b = h('button.seg-btn', { type: 'button', role: 'radio', 'aria-checked': String(ca.client === value) }, label);
      b.addEventListener('click', () => {
        for (const x of seg.children) x.setAttribute('aria-checked', String(x === b));
        saveCardAgent({ client: value });
      });
      return b;
    }));
  const kind = modelKind(ca.model);
  const name = h('input.field-input.set-model', {
    type: 'text', name: 'card_agent_model_name', maxlength: 200, spellcheck: 'false', autocomplete: 'off',
    placeholder: 'Model name', 'aria-label': 'Custom model name',
  });
  name.value = kind === 'custom' ? ca.model : '';
  const radios = {};
  // hint: a muted second line under the label, which the radio stays level with the first line of.
  const radio = (value, label, extra, hint) => {
    const r = h('input', { type: 'radio', name: 'card_agent_model', value, checked: kind === value || null });
    radios[value] = r;
    r.addEventListener('change', () => {
      if (value !== 'custom') saveCardAgent({ model: value });
      else if (name.value.trim()) commit();
      else name.focus();
    });
    const text = hint ? h('span.set-text', null, h('span', null, label), h('span.set-sub', null, hint)) : h('span', null, label);
    return h('label.set-radio', { class: hint ? 'has-hint' : null }, r, text, extra);
  };
  // Typing a name picks Custom and saves it; leaving the field empty falls back to the saved
  // choice. Only focusing the field (tabbing past it) changes nothing.
  let t = 0;
  const commit = () => {
    clearTimeout(t);
    const v = name.value.trim();
    if (v && radios.custom.checked) saveCardAgent({ model: v });
  };
  name.addEventListener('input', () => { radios.custom.checked = true; clearTimeout(t); t = setTimeout(commit, 700); });
  name.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); commit(); } });
  name.addEventListener('blur', () => {
    commit();
    if (radios.custom.checked && !name.value.trim()) {
      const saved = ((store.settings && store.settings.card_agent) || {}).model;
      if (modelKind(saved) === 'custom') name.value = saved;
      else radios[modelKind(saved)].checked = true;
    }
  });
  return h('div.set-group', null,
    h('p.pop-title', null, 'Card agent'),
    h('p.set-sub', null, 'Answers card chats with read-only access to the project.'),
    seg,
    h('fieldset.set-models', null,
      h('legend', null, 'Model'),
      radio('fast', 'Default', null, 'Sonnet on Claude, gpt-6-luna on Codex'),
      radio('orchestrator', 'Same as orchestrator'),
      radio('custom', 'Custom', name),
      h('p.set-sub', null, "Think harder on a reply asks the orchestrator's model.")));
}

async function saveCardAgent(change) {
  const prev = store.settings;
  const cur = { client: 'auto', model: 'orchestrator', ...((prev && prev.card_agent) || {}) };
  const next = { ...cur, ...change };
  if (next.client === cur.client && next.model === cur.model) return;
  store.settings = { ...prev, card_agent: next };
  try {
    const r = await api.settings({ settings: store.settings });
    if (r && r.settings) store.settings = r.settings;
  } catch (e) {
    store.settings = prev;
    fail(e);
  }
}

// settings.review (default on): landed cards wait in Review until marked; off, they go straight
// to Done. The server applies it; the page only shows and saves the switch.
function reviewSection() {
  const on = !store.settings || store.settings.review !== false;
  const sw = h('button.switch', { type: 'button', role: 'switch', 'aria-checked': String(on), 'aria-label': 'Review finished work' });
  sw.addEventListener('click', () => {
    const next = sw.getAttribute('aria-checked') !== 'true';
    sw.setAttribute('aria-checked', String(next));
    saveReview(next, sw);
  });
  return [
    h('p.pop-title.set-section', null, 'Review'),
    h('div.set-row', null, h('div.set-text', null, h('span.set-label', null, 'Review finished work'), h('span.set-sub', null, 'Landed cards wait in Review until you mark them')), sw),
  ];
}

async function saveReview(on, sw) {
  const prev = store.settings;
  store.settings = { ...store.settings, review: on };
  try {
    const r = await api.settings({ settings: store.settings });
    if (r && r.settings) store.settings = r.settings;
  } catch (e) {
    store.settings = prev;
    sw.setAttribute('aria-checked', String(!on));
    fail(e);
  }
}

async function saveCatSettings(catsSettings) {
  const prev = store.settings;
  store.settings = { ...store.settings, cats: catsSettings };
  applyCatSettings();
  try {
    const r = await api.settings({ settings: store.settings });
    if (r && r.settings) store.settings = r.settings;
  } catch (e) {
    store.settings = prev;
    applyCatSettings();
    fail(e);
  }
}

function applyCatSettings() {
  if (!cats) return;
  const s = (store.settings && store.settings.cats) || {};
  cats.setEnabled(s.enabled !== false);
  cats.setCalm(!!s.calm);
  cats.setSound(!!s.sound);
}

let rosterTimer = 0;
// Named project cats live in board.json, so write only when the roster really changed; a
// rewrite of the same names would churn a committed file.
const rosterKey = (r) => JSON.stringify((r || []).map((c) => [c.name, c.coat, c.personality]));
function saveRoster(roster) {
  clearTimeout(rosterTimer);
  rosterTimer = setTimeout(() => {
    if (rosterKey(roster) === rosterKey(store.cats)) return;
    store.cats = roster;
    api.settings({ cats: roster }).catch(() => {});
  }, 600);
}

/* ---------------------------------------------------------------- cats */
const adapter = {
  getCards: () => board.visibleCards(),
  getLanes: () => board.laneRects(),
  getAvoidRects: () => {
    const out = [$('top').getBoundingClientRect(), ...board.avoidRects()];
    const d = drawer.rect();
    if (d) out.push(d);
    const p = popoverEl();
    if (p) out.push(p.getBoundingClientRect());
    for (const t of $('toasts').children) out.push(t.getBoundingClientRect());
    return out;
  },
  subscribe(fn) { catSubs.add(fn); return () => catSubs.delete(fn); },
};

async function startCats() {
  const canvas = $('cats');
  let mod;
  try { mod = await import('./cats.js'); } catch { return; } // the board works without cats
  try {
    cats = mod.createCats({
      canvas,
      board: adapter,
      settings: { enabled: true, calm: false, sound: false, ...((store.settings && store.settings.cats) || {}) },
      roster: store.cats || [],
      onRosterChange: saveRoster,
    });
  } catch (e) {
    console.error('agent-kanban: cats failed to start', e);
    cats = null;
    return;
  }
  if (params.get('motion') === 'reduce' && cats.setReducedMotion) cats.setReducedMotion(true);
  // Dev only: a mock preset can stage a fixed cat scene (catscene, catframe).
  if (mock && mock.onCats) mock.onCats(cats);
  // The theme in effect: data-theme from index.html or Settings, else the system's (System mode).
  cats.setTheme(effectiveTheme());
  if (store.orchestrator && !store.orchestrator.connected) emitCats('orchestrator:disconnected', {});
  if ((store.server && store.server.leftovers) > 0) setTimeout(emitLeftovers, 1500);
  for (const l of LANES) if (!store.lanes[l].length) emitCats('lane:empty', { lane: l });
}

/* ---------------------------------------------------------------- reconnect */
// A 401 on any request, or a server.hello or health from another pid or instance, means this
// tab's token or server is out of date. Rather than give up, the page asks /api/session for the
// current token (no token needed there, same origin only), then refetches the board, reopens
// the stream from the board's seq, and says so in a toast. The gate shows only when the session
// is refused or the server does not answer, or after three reconnects within a minute, so a
// fault that keeps coming back stops instead of looping.
const heals = [];       // when this tab last renewed its token, for the three-a-minute limit
let healing = null;     // the reconnect in flight; everything that asks shares it
let booted = false;     // the board loaded once; before that, boot carries on by itself

async function renewToken(reason, failKind) {
  const now = Date.now();
  while (heals.length && now - heals[0] > 60000) heals.shift();
  if (heals.length >= 3) { showGate('loop', `${reason}; ${heals.length} reconnects in the last minute`); return null; }
  let s;
  try {
    s = await session();
  } catch (e) {
    if (e.status === 0) showGate('stopped', `${reason}, no answer from /api/session`);
    else showGate(failKind || (e.status === 403 ? 'refused' : 'restarted'), `${reason}, ${e.status} on /api/session${e.status === 403 ? ' (session refused)' : ''}`);
    return null;
  }
  if (!s || !s.token) { showGate(failKind || 'restarted', `${reason}, /api/session sent no token`); return null; }
  // Another project's board took this port while this tab's was down: keep the tab on its own
  // board rather than switch projects under the user, and keep its old token.
  if (otherBoard(s)) { showGate('elsewhere', `${reason}; ${s.project || 'another project'}'s board answers on this port now`); return null; }
  heals.push(now);
  setToken(s.token);
  return s;
}

// The board this tab is for, if it knows one, and whether session s is some other board's.
function wantedBoard() {
  if (store.board) return { id: store.board, project: store.project };
  return knownBoard();
}
function otherBoard(s) {
  const want = wantedBoard();
  return !!(want && s && s.board && s.board !== want.id);
}

function heal(reason) {
  if (healing) return healing;
  healing = (async () => {
    const s = await renewToken(reason);
    if (!s) return false;
    if (!booted) return true;  // boot's own request retries with the new token
    let b;
    try {
      b = await request('GET', '/api/board', undefined, { quiet: true });
    } catch (e) {
      showGate(e.status === 401 ? 'refused' : e.status === 0 ? 'stopped' : 'restarted', `${reason}, then ${e.status || 'no answer'} on /api/board with the new token`);
      return false;
    }
    $('gate').hidden = true;
    applyBoard(b);
    afterChange();
    if (stream) stream.reset(b.seq, s); else stream = openStream(b.seq, s);
    loadNow();
    toast('Reconnected to the board server');
    return true;
  })().finally(() => { healing = null; });
  return healing;
}

const openStream = (seq, server) => connectEvents({
  after: seq, server, onEvent, onOpen: () => setConnected(true), onDown: () => setConnected(false), onLost: (why) => { heal(why); },
});

/* ---------------------------------------------------------------- gate */
// kind: missing (no token and no session), stopped (no answer), restarted (no current token),
// refused (the server turned this tab away), loop (too many reconnects), elsewhere (another
// project's board took this port). The small line under the text names what happened, so a
// report can quote it. A stopped server, or another board, is asked again every five seconds,
// and the page picks up by itself once its own board answers.
const GATE_TITLE = {
  missing: 'Open the board from your project.',
  stopped: 'The board server stopped.',
  restarted: 'The board server restarted.',
  refused: 'The board server did not accept this tab.',
  loop: 'The board keeps losing its connection.',
  elsewhere: "Another project's board is at this address now.",
};
let gateTimer = 0;
function showGate(kind, detail = '') {
  if (stream) { stream.close(); stream = null; }
  clearTimeout(connTimer);
  clearTimeout(gateTimer);
  $('hdr-conn').hidden = true;
  $('gate').hidden = false;
  $('gate-title').textContent = GATE_TITLE[kind] || GATE_TITLE.restarted;
  const was = (wantedBoard() || {}).project;
  $('gate-text').replaceChildren(...(kind === 'stopped'
    ? ['Start it with ', h('code', null, 'agent-kanban up'), '; this page reconnects when it answers.']
    : kind === 'elsewhere'
      ? [`This tab showed ${was || 'another project'}. Run `, h('code', null, 'agent-kanban up'), ' in that project to open its board.']
      : ['Reopen it with ', h('code', null, 'agent-kanban up'), '.']));
  $('gate-detail').textContent = detail;
  $('gate-detail').hidden = !detail;
  if (kind === 'stopped' || kind === 'elsewhere') gateTimer = setTimeout(retryGate, 5000);
}
async function retryGate() {
  if ($('gate').hidden) return;
  let s;
  try { s = await session(); } catch { gateTimer = setTimeout(retryGate, 5000); return; }
  // Still another project's board: wait for this tab's own to come back here.
  if (otherBoard(s)) { gateTimer = setTimeout(retryGate, 5000); return; }
  // It answers again: a page that never loaded starts over; a loaded one reconnects.
  if (!booted) { location.reload(); return; }
  heal('the server answered again');
}

/* ---------------------------------------------------------------- keyboard */
function onKey(e) {
  if (e.defaultPrevented) return;
  const t = e.target;
  const typing = t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName));
  if (e.key === 'Escape') {
    if (popoverOpen() || board.dragging) return;
    if (store.ui.picking && !drawer.isOpen) {
      const id = store.ui.picking.id;
      store.ui.picking = null;
      board.repaint(id);
      return;
    }
    if (drawer.isOpen) { e.preventDefault(); drawer.close(); }
    return;
  }
  if (typing || e.metaKey || e.ctrlKey || e.altKey) return;
  if (!$('gate').hidden) return;
  if (e.key === 'n' || e.key === 'N') { e.preventDefault(); actions.quickAdd(); }
}

/* ---------------------------------------------------------------- boot */
async function main() {
  // Dev only: ?mock swaps the server for an in-page fake (mock.js is not embedded). Its optional
  // afterLoad hook stages a preset state through the same actions a click would use.
  if (params.has('mock')) {
    try {
      const m = await import('./mock.js');
      mock = m.installMock({
        sim: params.get('sim') !== '0', seed: params.get('seed'), preset: params.get('preset'),
        catscene: params.get('catscene'), catframe: params.get('catframe'), cathat: params.get('cathat'),
      });
    } catch (e) {
      console.warn('agent-kanban: ?mock needs the dev files next to the page', e);
    }
  }
  watchMotion();
  detectMedium();
  detectTitleMedium();
  const token = initToken();
  // A 401 renews the token through /api/session; a 401 on the retry with a fresh one gates.
  setUnauthorizedHandler((err, where, again) => {
    if (again) { showGate('refused', `${where} again with a fresh token`); return false; }
    return heal(where);
  });

  board = createBoard({ root: $('board'), store, actions, emit: emitCats });
  drawer = createDrawer({ el: $('drawer'), store, actions, emit: emitCats });
  $('settings-btn').addEventListener('click', (e) => openSettings(e.currentTarget));
  setupNow();
  // Skip link: move focus to the board itself rather than only scrolling to it.
  $('skip').addEventListener('click', (e) => { e.preventDefault(); $('board').focus(); });
  document.addEventListener('keydown', onKey);

  // No token in the address or this tab (a bookmark, a new tab): the server hands one over.
  if (!token && !(await renewToken('no token in this tab', 'missing'))) return;
  let b;
  try {
    b = await api.board();
  } catch (e) {
    // A 401 already went through the reconnect and gated if it failed.
    if (e.status !== 401 && $('gate').hidden) showGate(e.status === 0 ? 'stopped' : 'restarted', `${e.status || 'no answer'} on /api/board`);
    return;
  }
  booted = true;
  applyBoard(b);
  afterChange();
  document.documentElement.classList.add('is-ready');
  stream = openStream(b.seq);
  if (params.get('cats') !== '0') startCats();
  setInterval(renderHeader, 30000);
  if (mock && mock.afterLoad) mock.afterLoad({ store, actions, board, drawer });
}

main();
