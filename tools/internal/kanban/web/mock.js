// mock.js: dev-only fake of the board server, so the page runs before the real one exists.
// Enabled by ?mock on the page URL. Never embedded in the binary (see embed.go).
//
// It replaces fetch for /api/ and EventSource with in-memory versions that follow the
// contract: card views (3.4), stale-checked edits (3.2), transitions (3.1), events (6), and a
// scripted card agent that streams replies and applies card-patch edits (10).
//
// Query flags (all dev only):
//   sim=0          no background simulation, for steady screenshots
//   seed=N         deterministic randomness (ids, shas, delays)
//   preset=NAME    stage an exact state: board, faces, drawer, newcard, decision, narrow, quickadd,
//                  think (a card agent chat after a think-harder turn), review (a Review card's
//                  drawer, the one whose VERIFY failed), status (the Status panel with a cost;
//                  on a window too narrow for the column, its popover opens; now still works),
//                  limit (status with Claude at 92% of its 5h window and a stale Codex reading),
//                  reviewdoc (a Review card with its landed docs/api.md open as a document),
//                  ask (a task waiting on a choice, its options and reply box open), replied (a
//                  Ready task the user answered on the board)
//   catscene=NAME  stage a fixed cat scene (nap, walk, climb, mixed) through cats.scene()
//   catframe=N     the animation frame that scene freezes on
//   cathat=NAME    an optional hat for the scene's cats (witch, santa, party)
//   cats=0, theme=light|dark, motion=reduce are read by the page itself
//   tab=stale|none start this tab with an old token or none (the page renews it at /api/session)
// Console: window.__mock has controls (note, phase, verify, land, start, externalEdit, restart,
// rotate, refuse, stop, up, ...).

import { fixtures } from './mock-fixtures.js';

let TOKEN = 'mock'; // changes on restart() like a real server start, and on rotate() alone
let PID = 4242;
let INSTANCE = 'mock-1';
let BOARD = 'mockboard0000001';  // the board's id; other() swaps in another project's board
const EVENT_DELAY = 140; // the real server tails events.jsonl every 250 ms
const LANES = ['ready', 'in_flight', 'waiting_on_me', 'review', 'done'];
const sources = new Set();

const nowISO = () => new Date().toISOString();
const wholeISO = () => nowISO().replace(/\.\d{3}Z$/, 'Z');
const clone = (x) => JSON.parse(JSON.stringify(x));
const sleep = (ms) => new Promise((r) => setTimeout(r, ms));

function normLine(s) {
  return String(s ?? '').replace(/\s*[\r\n]+\s*/g, ' ').replace(/\t/g, ' ').replace(/[\u0000-\u001f\u007f]/g, '').trim();
}
function normValue(key, v) {
  if (v === null || v === undefined) return v;
  if (key === 'constraints') return v.map((c) => ({ text: normLine(c.text), source: normLine(c.source) })).filter((c) => c.text);
  if (key === 'waits_on') return v.map(Number);
  if (Array.isArray(v)) return v.map(normLine).filter(Boolean);
  return normLine(v);
}
function rev(card) {
  // FNV-1a over the canonical JSON, two lanes for 16 hex characters.
  const s = JSON.stringify(card, null, 2) + '\n';
  let a = 0x811c9dc5, b = 0x01000193 ^ 0x5bd1e995;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    a = Math.imul(a ^ c, 0x01000193) >>> 0;
    b = Math.imul(b ^ c, 0x5bd1e995) >>> 0;
  }
  return a.toString(16).padStart(8, '0') + b.toString(16).padStart(8, '0');
}

class MockError extends Error {
  constructor(status, code, message, card) { super(message); this.status = status; this.code = code; this.card = card; }
}

// mulberry32: a tiny seeded generator so ?seed= gives the same ids and shas every load.
function seeded(seed) {
  let a = seed >>> 0;
  return () => {
    a = (a + 0x6d2b79f5) >>> 0;
    let t = a;
    t = Math.imul(t ^ (t >>> 15), t | 1);
    t ^= t + Math.imul(t ^ (t >>> 7), t | 61);
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

export function installMock({ sim = true, seed = null, preset = null, catscene = null, catframe = null, cathat = null } = {}) {
  const rnd = seed !== null && seed !== '' && Number.isFinite(Number(seed)) ? seeded(Number(seed)) : Math.random;
  const f = fixtures();
  stagePresetData(f, preset);
  const db = {
    seq: f.seq,
    next_id: f.next_id,
    cards: new Map(f.cards.map((c) => [c.id, c])),
    lanes: clone(f.lanes),
    live: new Map(Object.entries(f.live).map(([k, v]) => [Number(k), v])),
    agents: new Map(Object.entries(f.agents)), // live.json's top-level agents map, keyed client:agent_id
    acts: new Map(Object.entries(f.acts || {}).map(([k, v]) => [Number(k), v])), // runtime/activity per card
    changes: clone(f.changes || {}), // what each landed card's commit changed
    files: f.files || {},            // "<card>:<path>" -> {file, diff} for the files worth reading
    chats: new Map(Object.entries(f.chats).map(([k, v]) => [Number(k), { state: 'idle', ...clone(v) }])),
    settings: f.settings,
    cats: f.cats,
    orchestrator: f.orchestrator,
    last_verify: f.last_verify,
    leftovers: f.leftovers,
    git: clone(f.git || {}),   // server.git: per card {branch, ahead, files_changed, merged}
    activity: clone(f.activity || []), // GET /api/activity's recent lines, newest first
    usd: f.usd ?? null,
    orch: clone(f.orch_activity || null),
    usage: clone(f.usage || null),
    branches: clone(f.branches || []),
    minutes: clone(f.minutes || []),
    seen: f.seq,               // server.orchestrator_seen: the last seq the orchestrator handled
    log: [],
    msgSeq: 100,
    pace: 70, // ms between streamed chunks; raise it from the console to watch a reply stream
  };

  // ?tab=stale starts this tab with an old token (F5 after a restart); ?tab=none with no token
  // at all (a bookmark). Either way the page should find the current one at /api/session.
  const tab = new URLSearchParams(location.search).get('tab');
  try {
    if (tab === 'none') sessionStorage.removeItem('agent-kanban-token');
    else sessionStorage.setItem('agent-kanban-token', tab === 'stale' ? 'mock-stale' : TOKEN);
  } catch { /* memory only */ }

  /* ---------------------------------------------------------------- views */
  const laneOf = (id) => LANES.find((l) => db.lanes[l].includes(id)) || null;
  const satisfied = (w) => {
    const c = db.cards.get(w);
    return !c || ((laneOf(w) === 'done' || laneOf(w) === 'review') && c.outcome !== 'dropped');
  };
  function view(id) {
    const c = db.cards.get(id);
    if (!c) return null;
    const lane = laneOf(id);
    const l = db.live.get(id) || {};
    const blocked_by = c.kind === 'task' ? (c.waits_on || []).filter((w) => !satisfied(w)) : [];
    const badges = [];
    if ((c.badges || []).includes('draft')) badges.push('draft');
    if (blocked_by.length && lane !== 'done' && lane !== 'review') badges.push('blocked');
    if (lane === 'in_flight' && l.phase === 'verifying') badges.push('verifying');
    if (lane === 'in_flight' && l.stop) badges.push('stopping');
    // A card view lists the agents mapped to it that started no earlier than 10 minutes before
    // its agent.started (contract 1.4); live card entries carry no agents of their own.
    const since = c.agent && c.agent.started ? Date.parse(c.agent.started) - 10 * 60 * 1000 : Infinity;
    const agents = [...db.agents.entries()]
      .filter(([, a]) => a.card === id && Date.parse(a.started) >= since)
      .map(([key, a]) => ({
        key, label: a.label, agent_type: a.agent_type, model: a.model, started: a.started, stopped: a.stopped, last_seen: a.last_seen,
        last_tool: a.last_tool || '', last_target: a.last_target || '', tokens: a.tokens || 0,
        said: a.said || '', said_at: a.said_at || '', run_tokens: a.run_tokens || 0,
      }));
    return {
      ...clone(c),
      badges,
      lane,
      index: db.lanes[lane].indexOf(id),
      rev: rev(c),
      blocked_by,
      live: {
        phase: lane === 'in_flight' ? l.phase || '' : '',
        note: lane === 'in_flight' ? l.note || '' : '',
        note_at: lane === 'in_flight' ? l.note_at || '' : '',
        verify: lane === 'in_flight' || lane === 'review' ? l.verify || null : null,
        last_activity: l.last_activity || '',
        stale: lane === 'in_flight' && !!l.stale,
        stop: lane === 'in_flight' ? l.stop || null : null,
        suggest_ready: lane === 'ready' && !!l.suggest_ready,
        agents,
      },
    };
  }
  function boardView() {
    const lanes = {};
    for (const l of LANES) lanes[l] = db.lanes[l].map(view);
    return {
      schema: 3,
      seq: db.seq,
      project: db.project || f.project,
      root: f.root,
      board: BOARD,
      lanes,
      settings: clone(db.settings),
      cats: clone(db.cats),
      orchestrator: clone(db.orchestrator),
      last_verify: clone(db.last_verify),
      unmapped_agents: 0,
      server: {
        tabs: sources.size, status_phase: f.status_phase, leftovers: db.leftovers.count, leftover_paths: db.leftovers.paths.slice(0, 20),
        cost: null, commit_url: f.commit_url, git: clone(db.git), orchestrator_seen: db.seen,
      },
    };
  }
  const lanesData = (...ls) => Object.fromEntries([...new Set(ls)].filter(Boolean).map((l) => [l, db.lanes[l].slice()]));

  /* ---------------------------------------------------------------- events */
  function emit(type, card, data, by = 'server') {
    const line = { seq: ++db.seq, at: nowISO(), type, by };
    if (card) line.card = card;
    line.data = data;
    db.log.push(line);
    if (db.log.length > 2000) db.log.shift();
    setTimeout(() => { for (const s of sources) s._deliver(type, JSON.stringify(line), String(line.seq)); }, EVENT_DELAY);
    return line;
  }
  function ephemeral(type, data) {
    setTimeout(() => { for (const s of sources) s._deliver(type, JSON.stringify(data), ''); }, EVENT_DELAY / 2);
  }
  const touch = (c) => { c.updated = wholeISO(); };
  // A feed line for the Status panel. Events that make one carry it as data.activity.
  const VERBS = { started: 'started', landed: 'landed', reviewed: 'reviewed', sendback: 'sent back', verify: 'verify', answered: 'answered', decision: 'asks a decision', dropped: 'dropped', requeued: 'back to Ready', agent_stopped: 'agent stopped' };
  function act(kind, id, detail) {
    const c = db.cards.get(id) || {};
    const text = `k${id} ${VERBS[kind]}` + (detail ? ' ' + detail : kind === 'agent_stopped' ? '' : ': ' + (c.title || ''));
    const item = { at: nowISO(), kind, card: id, title: c.title || '', text };
    db.activity.unshift(item);
    db.activity.length = Math.min(db.activity.length, 200);
    return item;
  }
  // The last hour's buckets: an activity counts in the current minute.
  function bumpMinute(who) {
    const cur = Math.floor(Date.now() / 60000) * 60000;
    let last = db.minutes[db.minutes.length - 1];
    if (!last || Date.parse(last.t) < cur) {
      last = { t: new Date(cur).toISOString().replace(/\.\d{3}Z$/, 'Z'), agents: 0, orchestrator: 0 };
      db.minutes.push(last);
      while (db.minutes.length > 60) db.minutes.shift();
    }
    last[who] += 1;
  }
  function activityView(limit = 40) {
    const midnight = new Date(); midnight.setHours(0, 0, 0, 0);
    const today = db.activity.filter((a) => Date.parse(a.at) >= midnight.getTime());
    const n = (k) => today.filter((a) => a.kind === k).length;
    const tokens = 1250000 + [...db.agents.values()].reduce((s, a) => s + (a.tokens || 0), 0);
    return {
      recent: clone(db.activity.slice(0, limit)),
      today: {
        landed: n('landed'), reviewed: n('reviewed'), in_review: db.lanes.review.length,
        verify_pass: today.filter((a) => a.kind === 'verify' && / pass/.test(a.text)).length,
        verify_fail: today.filter((a) => a.kind === 'verify' && / fail/.test(a.text)).length,
        tokens, usd: db.usd,
      },
      orchestrator: db.orchestrator && db.orchestrator.connected ? clone(db.orch) : { ...clone(db.orch || {}), state: 'offline' },
      minutes: clone(db.minutes),
      usage: clone(db.usage),
      branches: clone(db.branches.slice(0, 12)),
    };
  }
  let seenTimer = 0;
  function markSeen() {
    db.seen = db.seq;
    ephemeral('orchestrator.seen', { session: db.orchestrator.session, seq: db.seen });
  }
  function scheduleSeen() {
    if (!db.orchestrator || !db.orchestrator.connected) return;
    clearTimeout(seenTimer);
    seenTimer = setTimeout(markSeen, db.orchestrator.client === 'codex' ? 12000 : 3500);
  }
  const liveOf = (id) => { let l = db.live.get(id); if (!l) { l = {}; db.live.set(id, l); } return l; };
  // runtime/activity/NNNN.jsonl: one line per tool step, message, report, and stop.
  function logAct(id, entry) {
    let list = db.acts.get(id);
    if (!list) { list = []; db.acts.set(id, list); }
    list.push({ at: nowISO(), ...entry });
    if (list.length > 400) list.splice(0, list.length - 400);
  }
  // SubagentStop: the hook marks the card's running agents stopped, logs the agent's last message
  // as its report (report: the text, when it lands), and reads its tokens from the transcript.
  function stopAgents(id, report) {
    for (const [key, a] of db.agents) {
      if (a.card !== id || a.stopped) continue;
      a.stopped = nowISO();
      a.tokens = Math.max(a.tokens || 0, a.run_tokens || 0);
      if (report) logAct(id, { agent: key, kind: 'report', text: report });
      logAct(id, { agent: key, kind: 'stopped', tokens: a.tokens });
      emit('agent.stopped', id, { view: view(id), agent: { key, ...a }, activity: act('agent_stopped', id) }, 'hook');
    }
  }

  function moveCard(id, to, where = 'bottom') {
    const from = laneOf(id);
    db.lanes[from] = db.lanes[from].filter((x) => x !== id);
    if (where === 'top') db.lanes[to].unshift(id); else db.lanes[to].push(id);
    if (from === 'in_flight' && to !== 'in_flight') {
      const l = db.live.get(id) || {};
      const keep = {};
      if (l.suggest_ready) keep.suggest_ready = l.suggest_ready;
      if (to === 'review' && l.verify) keep.verify = l.verify;
      db.live.set(id, keep);
    }
    if (from === 'review' && to !== 'review') db.live.delete(id);
    return from;
  }
  function blockedDependents(changedId, before) {
    for (const [id, c] of db.cards) {
      if (c.kind !== 'task' || !(c.waits_on || []).includes(changedId)) continue;
      const was = before.get(id);
      const now = view(id).badges.includes('blocked');
      if (was !== now) emit('card.updated', id, { view: view(id), fields: ['badges'], cause: now ? 'blocked' : 'unblocked' });
    }
  }
  const blockedSnapshot = () => new Map([...db.cards.keys()].map((id) => [id, view(id).badges.includes('blocked')]));
  function prune() {
    while (db.lanes.done.length > 50) {
      const id = db.lanes.done.pop();
      const c = db.cards.get(id);
      db.cards.delete(id);
      db.live.delete(id);
      db.chats.delete(id);
      emit('card.deleted', id, { lanes: lanesData('done'), from: 'done', title: c.title, cause: 'prune' });
    }
  }

  /* ---------------------------------------------------------------- operations (also used by the sim) */
  const ops = {
    create(body, by = 'ui') {
      const id = db.next_id++;
      const draft = body.draft !== false;
      const c = {
        schema: 4, id, kind: 'task', title: normLine(body.title) || 'New card', badges: draft ? ['draft'] : [],
        why: normLine(body.why), goal: normLine(body.goal), done_when: normValue('done_when', body.done_when || []),
        constraints: normValue('constraints', body.constraints || []), scope: normValue('scope', body.scope || []),
        start_here: normValue('start_here', body.start_here || []), waits_on: (body.waits_on || []).map(Number), ask: null,
        options: [], recommendation: null, reply: null, agent: null, branch: null, landed: null, outcome: null,
        reopened_from: null, cost: { tokens: 0, usd: null }, created: wholeISO(), updated: wholeISO(),
      };
      if (!draft && (!c.goal || !c.done_when.length)) throw new MockError(422, 'invalid', 'a card leaving draft needs a goal and at least one done-when');
      db.cards.set(id, c);
      if (body.position === 'top') db.lanes.ready.unshift(id); else db.lanes.ready.push(id);
      emit('card.created', id, { view: view(id), lanes: lanesData('ready'), cause: 'add' }, by);
      if (body.chat) ops.say(id, body.chat);
      return view(id);
    },
    patch(id, body, by = 'ui') {
      const c = db.cards.get(id);
      if (!c) throw new MockError(404, 'not_found', `no card k${id}`);
      const { set, base } = body || {};
      if (!set || typeof set !== 'object') throw new MockError(400, 'bad_request', 'missing set');
      const lane = laneOf(id);
      if (lane === 'done') throw new MockError(422, 'invalid', `k${id} is in done; done cards are read-only`);
      const allowed = c.kind === 'decision' ? ['title', 'why', 'question', 'options', 'recommendation'] : ['title', 'why', 'goal', 'done_when', 'constraints', 'scope', 'start_here', 'waits_on', 'branch', 'ask', 'options', 'recommendation'];
      for (const k of Object.keys(set)) if (!allowed.includes(k)) throw new MockError(400, 'bad_request', `unknown key ${k}`);
      if (base) {
        for (const k of Object.keys(set)) {
          if (!(k in base)) throw new MockError(400, 'bad_request', `base is missing ${k}`);
          const cur = JSON.stringify(normValue(k, c[k]) ?? null);
          const was = JSON.stringify(normValue(k, base[k]) ?? null);
          if (cur !== was && !(cur === '""' && was === 'null') && !(cur === 'null' && was === '""')) {
            throw new MockError(409, 'stale', `k${id} changed since you loaded it`, view(id));
          }
        }
      }
      const next = {};
      for (const [k, v] of Object.entries(set)) {
        let nv = normValue(k, v);
        if (['ask', 'branch', 'recommendation'].includes(k) && nv === '') nv = null;
        if (k === 'title' && !nv) throw new MockError(422, 'invalid', 'title is required');
        if (k === 'title' && nv.length > 200) throw new MockError(422, 'invalid', 'title is longer than 200 characters');
        if (k === 'start_here' && nv.length > 6) throw new MockError(422, 'invalid', 'start_here holds at most 6 pointers');
        if (k === 'waits_on') {
          if (nv.includes(id)) throw new MockError(422, 'invalid', 'a card cannot wait on itself');
          for (const w of nv) if (!db.cards.has(w)) throw new MockError(422, 'invalid', `no card k${w}`);
        }
        next[k] = nv;
      }
      const before = blockedSnapshot();
      const fields = Object.keys(next).filter((k) => JSON.stringify(c[k]) !== JSON.stringify(next[k]));
      Object.assign(c, next);
      if (fields.length) {
        touch(c);
        emit('card.updated', id, { view: view(id), fields, cause: 'edit' }, by);
        if (fields.includes('waits_on')) blockedDependents(id, before);
      }
      return view(id);
    },
    ready(id) {
      const c = db.cards.get(id);
      if (!c) throw new MockError(404, 'not_found', `no card k${id}`);
      if (laneOf(id) !== 'ready' || !c.badges.includes('draft')) throw new MockError(422, 'invalid', `k${id} is not a draft in ready`);
      if (!c.goal || !c.done_when.length) throw new MockError(422, 'invalid', `k${id} needs a goal and at least one done-when before it is ready`);
      c.badges = [];
      touch(c);
      const l = db.live.get(id);
      if (l) delete l.suggest_ready;
      emit('card.updated', id, { view: view(id), fields: ['badges'], cause: 'ready' }, 'ui');
      scheduleSeen();
      return view(id);
    },
    remove(id, by = 'ui') {
      const c = db.cards.get(id);
      if (!c) throw new MockError(404, 'not_found', `no card k${id}`);
      const from = laneOf(id);
      const before = blockedSnapshot();
      db.lanes[from] = db.lanes[from].filter((x) => x !== id);
      db.cards.delete(id);
      db.live.delete(id);
      db.chats.delete(id);
      for (const o of db.cards.values()) if (o.waits_on && o.waits_on.includes(id)) o.waits_on = o.waits_on.filter((x) => x !== id);
      emit('card.deleted', id, { lanes: lanesData(from), from, title: c.title, cause: 'delete' }, by);
      blockedDependents(id, before);
    },
    move(id, before) {
      const lane = laneOf(id);
      if (!lane) throw new MockError(404, 'not_found', `no card k${id}`);
      if (lane !== 'ready' && lane !== 'waiting_on_me') throw new MockError(422, 'invalid', `k${id} is in ${lane}; only ready and waiting_on_me reorder`);
      const ids = db.lanes[lane].filter((x) => x !== id);
      if (before === null || before === undefined) ids.push(id);
      else {
        const i = ids.indexOf(Number(before));
        if (i < 0) throw new MockError(422, 'invalid', `k${before} is not in ${lane}`);
        ids.splice(i, 0, id);
      }
      db.lanes[lane] = ids;
      emit('card.moved', id, { view: view(id), lanes: lanesData(lane), from: lane, to: lane, cause: 'reorder' }, 'ui');
      return { lane, order: ids.slice() };
    },
    stop(id, then) {
      if (laneOf(id) !== 'in_flight') throw new MockError(422, 'invalid', `k${id} is not in flight`);
      if (then !== 'requeue' && then !== 'drop') throw new MockError(400, 'bad_request', 'then must be requeue or drop');
      liveOf(id).stop = { then, requested: nowISO() };
      emit('stop.requested', id, { view: view(id), then }, 'ui');
      scheduleSeen();
      if (sim) setTimeout(() => ops.orchestratorStops(id), 6000);
      return view(id);
    },
    orchestratorStops(id) {
      const l = db.live.get(id);
      if (!l || !l.stop || laneOf(id) !== 'in_flight') return;
      const then = l.stop.then;
      const c = db.cards.get(id);
      const before = blockedSnapshot();
      stopAgents(id);
      if (then === 'drop') {
        moveCard(id, 'done', 'top');
        c.outcome = 'dropped'; // drop keeps agent as the record of who tried
      } else {
        moveCard(id, 'ready', 'top');
        c.agent = null; // only requeue clears it
      }
      touch(c);
      emit('card.moved', id, { view: view(id), lanes: lanesData('in_flight', then === 'drop' ? 'done' : 'ready'), from: 'in_flight', to: then === 'drop' ? 'done' : 'ready', cause: then, activity: act(then === 'drop' ? 'dropped' : 'requeued', id) }, 'cli');
      blockedDependents(id, before);
      prune();
    },
    reopen(id) {
      const old = db.cards.get(id);
      if (!old || laneOf(id) !== 'done' || old.kind !== 'task') throw new MockError(422, 'invalid', `k${id} cannot be reopened`);
      const nid = db.next_id++;
      const c = {
        ...clone(old), id: nid, badges: ['draft'], waits_on: [], ask: null, options: [], recommendation: null, reply: null, agent: null, branch: null, landed: null,
        outcome: null, reopened_from: id, cost: { tokens: 0, usd: null }, created: wholeISO(), updated: wholeISO(),
      };
      db.cards.set(nid, c);
      db.lanes.ready.unshift(nid);
      emit('card.created', nid, { view: view(nid), lanes: lanesData('ready'), cause: 'reopen' }, 'ui');
      return view(nid);
    },
    // Review: one card or every card to the top of Done, or one sent back as a new Ready card.
    reviewed(id, by = 'ui') {
      if (!db.cards.has(id)) throw new MockError(404, 'not_found', `no card k${id}`);
      if (laneOf(id) !== 'review') throw new MockError(422, 'invalid', `k${id} is in ${laneOf(id)}; only review cards are marked reviewed`);
      moveCard(id, 'done', 'top');
      delete db.git[id];
      touch(db.cards.get(id));
      emit('card.moved', id, { view: view(id), lanes: lanesData('review', 'done'), from: 'review', to: 'done', cause: 'reviewed', activity: act('reviewed', id) }, by);
      prune();
      return view(id);
    },
    reviewedAll() {
      const ids = db.lanes.review.slice();
      // Bottom first, so the cards keep their order at the top of Done.
      for (const id of ids.slice().reverse()) ops.reviewed(id);
      return { reviewed: ids };
    },
    sendBack(id, note, ready) {
      const old = db.cards.get(id);
      if (!old || laneOf(id) !== 'review' || old.kind !== 'task') throw new MockError(422, 'invalid', `k${id} is not a review card`);
      // The note is optional; without one the new card keeps the original's why.
      const why = normLine(note) || old.why;
      if (ready && (!old.goal || !(old.done_when || []).length)) throw new MockError(422, 'invalid', 'a card leaving draft needs a goal and at least one done-when');
      const nid = db.next_id++;
      const c = {
        ...clone(old), id: nid, why, badges: ready ? [] : ['draft'], waits_on: [], ask: null, options: [], recommendation: null, reply: null, agent: null, branch: null, landed: null,
        outcome: null, reopened_from: id, cost: { tokens: 0, usd: null }, created: wholeISO(), updated: wholeISO(),
      };
      db.cards.set(nid, c);
      db.lanes.ready.unshift(nid);
      moveCard(id, 'done', 'top');
      delete db.git[id];
      touch(old);
      emit('card.moved', id, { view: view(id), lanes: lanesData('review', 'done'), from: 'review', to: 'done', cause: 'sendback', activity: act('sendback', id) }, 'ui');
      emit('card.created', nid, { view: view(nid), lanes: lanesData('ready'), cause: 'sendback' }, 'ui');
      scheduleSeen();
      prune();
      return view(nid);
    },
    answer(id, option, note) {
      const c = db.cards.get(id);
      if (!c || c.kind !== 'decision' || laneOf(id) !== 'waiting_on_me' || c.answer) throw new MockError(422, 'invalid', `k${id} is not an open decision`);
      if (!c.options.some((o) => o.id === option)) throw new MockError(422, 'invalid', `no option ${option}`);
      const before = blockedSnapshot();
      c.answer = { option, note: normLine(note), answered: wholeISO(), recorded_in: null };
      c.outcome = 'answered';
      touch(c);
      moveCard(id, 'done', 'top');
      emit('card.moved', id, { view: view(id), lanes: lanesData('waiting_on_me', 'done'), from: 'waiting_on_me', to: 'done', cause: 'answer', answer: c.answer, activity: act('answered', id) }, 'ui');
      scheduleSeen();
      blockedDependents(id, before);
      prune();
      return view(id);
    },
    // A task waiting on the user, answered with an option, a one-line note, or both: back to the
    // top of Ready with the reply, its agent and live state cleared, its question kept.
    reply(id, option, note) {
      const c = db.cards.get(id);
      if (!c || c.kind !== 'task' || laneOf(id) !== 'waiting_on_me') throw new MockError(422, 'invalid', `k${id} is not a task waiting on you`);
      if (note != null && /[\r\n]/.test(String(note))) throw new MockError(400, 'bad_request', 'note is one line');
      const text = normLine(note);
      if (!option && !text) throw new MockError(400, 'bad_request', 'send option, note, or both');
      const opt = option ? (c.options || []).find((o) => o.id === String(option).toLowerCase()) : null;
      if (option && !opt) throw new MockError(400, 'bad_request', `k${id} has no option ${option}`);
      c.reply = { option: opt ? opt.id : null, note: text, answered: wholeISO() };
      c.agent = null;
      touch(c);
      moveCard(id, 'ready', 'top');
      db.live.delete(id);
      emit('card.moved', id, {
        view: view(id), lanes: lanesData('waiting_on_me', 'ready'), from: 'waiting_on_me', to: 'ready', cause: 'reply',
        reply: { option: c.reply.option, label: opt ? opt.label : '', note: text }, activity: Object.assign(act('answered', id), { text: `k${id} answered: ${opt ? opt.label : text}` }),
      }, 'ui');
      scheduleSeen();
      return view(id);
    },
    // model "orchestrator" runs this one turn on the orchestrator's model (think harder).
    say(id, text, model) {
      const c = db.cards.get(id);
      if (!c) throw new MockError(404, 'not_found', `no card k${id}`);
      if (model !== undefined && model !== null && model !== 'orchestrator') throw new MockError(400, 'bad_request', 'model is "orchestrator" or omitted');
      const ch = db.chats.get(id) || { session: null, state: 'idle', messages: [] };
      db.chats.set(id, ch);
      const toOrch = laneOf(id) === 'in_flight';
      if (!toOrch && ch.state === 'running') throw new MockError(409, 'busy', 'the card agent is still replying');
      const strong = !toOrch && model === 'orchestrator';
      const m = { id: 'm' + ++db.msgSeq, at: nowISO(), to: toOrch ? 'orchestrator' : 'card-agent', role: 'user', text: String(text).slice(0, 4000), patch: null };
      if (strong) m.model = 'orchestrator';
      ch.messages.push(m);
      emit('chat.message', id, { message: m }, 'ui');
      if (toOrch) {
        scheduleSeen();
        setTimeout(() => ops.note(id, 'orchestrator: relayed to the agent'), db.orchestrator.client === 'codex' ? 12500 : 4000);
      }
      else setTimeout(() => agentTurn(id, m.text, strong), 300);
      return { id: m.id };
    },
    settings(body) {
      if (body.settings) db.settings = clone(body.settings);
      if (body.cats) db.cats = clone(body.cats).slice(0, 3);
      emit('settings.updated', 0, { settings: clone(db.settings), cats: clone(db.cats) }, 'ui');
      return { settings: clone(db.settings), cats: clone(db.cats) };
    },

    // Orchestrator and agent side, driven by the sim and window.__mock.
    note(id, text, verify) {
      if (!db.cards.has(id)) return;
      const l = liveOf(id);
      l.note = text;
      l.note_at = nowISO();
      l.last_activity = l.note_at;
      const wasStale = l.stale;
      l.stale = false;
      if (verify) {
        l.verify = { status: verify, text, at: l.note_at };
        db.last_verify = { card: id, status: verify, text, at: l.note_at };
        emit('verify.result', id, { view: view(id), status: verify, text, activity: act('verify', id, verify + ': ' + text) }, 'cli');
      } else {
        emit('agent.note', id, { view: view(id), text }, 'cli');
      }
      if (wasStale) emit('agent.stale', id, { view: view(id), stale: false, last_activity: l.last_activity }, 'server');
    },
    phase(id, phase) {
      const l = liveOf(id);
      l.phase = phase;
      l.last_activity = nowISO();
      emit('agent.phase', id, { view: view(id), phase }, 'cli');
    },
    stale(id, on = true) {
      const l = liveOf(id);
      l.stale = on;
      emit('agent.stale', id, { view: view(id), stale: on, last_activity: l.last_activity || '' }, 'server');
    },
    start(id, model = 'sonnet') {
      const c = db.cards.get(id);
      if (!c || laneOf(id) !== 'ready') return;
      const slug = c.title.toLowerCase().replace(/[^a-z0-9]+/g, '-').split('-').filter(Boolean).slice(0, 4).join('-').slice(0, 24);
      c.agent = { label: `k${id}-${slug}-${model.replace(/[^a-z0-9]+/g, '-')}`, model, client: 'claude', started: wholeISO() };
      c.branch = `agent/k${id}-${slug}`;
      touch(c);
      moveCard(id, 'in_flight');
      db.live.set(id, { phase: 'working', note: '', last_activity: nowISO() });
      emit('card.moved', id, { view: view(id), lanes: lanesData('ready', 'in_flight'), from: 'ready', to: 'in_flight', cause: 'start', activity: act('started', id) }, 'cli');
      // The client's SubagentStart hook reports the agent a moment after dispatch.
      setTimeout(() => {
        const agentId = Math.floor(rnd() * 0xffffffff).toString(16).padStart(8, '0');
        const entry = { client: 'claude', agent_id: agentId, session: 'mock-session', label: c.agent.label, agent_type: 'general-purpose', model, card: id, started: nowISO(), last_seen: nowISO(), stopped: null, run_tokens: 0, said: '', said_at: '' };
        db.agents.set('claude:' + agentId, entry);
        emit('agent.started', id, { view: view(id), agent: { key: 'claude:' + agentId, ...entry } }, 'hook');
      }, 1200);
    },
    gitActivity(id, change) {
      const g = { branch: (db.cards.get(id) || {}).branch || '', ahead: 0, files_changed: 0, merged: false, ...(db.git[id] || {}), ...change };
      db.git[id] = g;
      liveOf(id).last_activity = nowISO();
      emit('git.activity', id, { view: view(id), ...g }, 'server');
    },
    land(id, sha) {
      const c = db.cards.get(id);
      if (!c || laneOf(id) !== 'in_flight') return;
      const before = blockedSnapshot();
      c.landed = sha || Array.from({ length: 40 }, () => '0123456789abcdef'[(rnd() * 16) | 0]).join('');
      c.outcome = 'landed'; // agent stays: Done keeps the record of who did the work
      const g = db.git[id] || {};
      db.changes[id] = {
        base: '0'.repeat(40), tip: c.landed, truncated: false,
        files: ((c.scope && c.scope.length ? c.scope : ['internal/'])).map((s, i) => ({ path: /\.\w+$/.test(s) ? s : s.replace(/\/?$/, '/') + (i ? 'helpers.go' : 'main.go'), status: 'M', added: 12 + 7 * i, deleted: 3 + i, binary: false })),
      };
      stopAgents(id, `Done: ${c.goal || c.title}\n\n- ${g.ahead || 1} commit${(g.ahead || 1) === 1 ? '' : 's'} on \`${c.branch || 'its branch'}\`\n- Checked against every done-when line.\n\nVERIFY: pass go test ./... ok`);
      touch(c);
      // settings.review (default on): landed work waits at the top of Review with its git summary.
      const to = db.settings.review === false ? 'done' : 'review';
      moveCard(id, to, 'top');
      if (to === 'done') delete db.git[id];
      emit('card.moved', id, { view: view(id), lanes: lanesData('in_flight', to), from: 'in_flight', to, cause: 'land', commit: c.landed, activity: act('landed', id) }, 'cli');
      // The real server follows a landing into Review with what it brought into main.
      if (to === 'review' && db.git[id]) {
        db.git[id] = { ...db.git[id], merged: true };
        emit('git.activity', id, { view: view(id), ...db.git[id] }, 'server');
      }
      blockedDependents(id, before);
      prune();
    },
    externalEdit(id, set, { silent = false } = {}) {
      const c = db.cards.get(id);
      if (!c) return;
      for (const [k, v] of Object.entries(set)) c[k] = normValue(k, v);
      touch(c);
      // silent: change the file without an event yet, like a CLI edit the tailer has not read.
      if (!silent) emit('card.updated', id, { view: view(id), fields: Object.keys(set), cause: 'edit' }, 'cli');
      return view(id);
    },
    orchestrator(connected, client = 'claude') {
      if (connected) {
        db.orchestrator = { connected: true, session: 'mock-' + client, client, since: nowISO(), heartbeat: nowISO() };
        emit('orchestrator.connected', 0, { session: db.orchestrator.session, client }, 'hook');
      } else {
        db.orchestrator = { ...db.orchestrator, connected: false };
        emit('orchestrator.disconnected', 0, { session: db.orchestrator.session, reason: 'released' }, 'hook');
      }
    },
    leftovers(count) {
      db.leftovers = { count, paths: Array.from({ length: count }, (_, i) => `../tidepool-worktrees/k${15 - i}-leftover`) };
      emit('worktree.leftovers', 0, { count, paths: db.leftovers.paths }, 'server');
    },
  };

  /* ---------------------------------------------------------------- scripted card agent */
  // The default model ("fast", sonnet on Claude) answers; a think-harder turn answers on the
  // orchestrator's model and takes longer.
  const FAST_MODEL = 'sonnet';
  const STRONG_MODEL = 'opus 5.5';
  async function agentTurn(id, userText, strong = false) {
    const ch = db.chats.get(id);
    const c = db.cards.get(id);
    if (!c) return;
    ch.state = 'running';
    // The session keeps naming the usual model; a think-harder turn names its own on the reply.
    ch.session = { client: 'claude', ...(ch.session || {}), model: FAST_MODEL };
    ephemeral('chat.state', { card: id, state: 'running' });
    const base = clone(c);
    // Review: the card agent answers about what landed and never patches; a change it drafts as
    // a send-back block, which the server lifts off the stored reply into send_back.
    const review = laneOf(id) === 'review';
    const { text, patch, send_back } = review ? reviewReply(id, c, userText) : strong ? deeper(c) : shape(c, userText);
    await sleep(strong ? 1800 : 900);
    const mid = 'm' + ++db.msgSeq;
    const words = text.split(/(\s+)/);
    for (let i = 0; i < words.length; i += 6) {
      ephemeral('chat.delta', { card: id, id: mid, text: words.slice(i, i + 6).join('') });
      await sleep(db.pace);
    }
    // Apply the patch as a stale-checked edit against the card as it was when the turn began.
    const applied = [], rejected = [];
    const inReady = laneOf(id) === 'ready' && c.kind === 'task';
    const set = {};
    for (const [k, v] of Object.entries(patch)) {
      if (k === 'ready') continue;
      if (!inReady) { rejected.push({ field: k, reason: 'the card is not in ready' }); continue; }
      if (JSON.stringify(c[k]) !== JSON.stringify(base[k])) { rejected.push({ field: k, reason: 'changed while the agent was replying' }); continue; }
      set[k] = normValue(k, v);
      applied.push(k);
    }
    const suggest = patch.ready && inReady && c.badges.includes('draft') && !liveOf(id).suggest_ready;
    if (patch.ready && inReady && c.badges.includes('draft')) applied.push('ready');
    const fields = Object.keys(set).filter((k) => JSON.stringify(c[k]) !== JSON.stringify(set[k]));
    Object.assign(c, set);
    if (fields.length) touch(c);
    // The runner strips card-patch and send-back blocks from the stored text; streamed deltas may
    // still carry one.
    const shown = text.replace(/```(?:card-patch|send-back)[\s\S]*?```/g, '').trim();
    const m = { id: mid, at: nowISO(), to: 'card-agent', role: 'assistant', text: shown, patch: review ? null : { applied, rejected }, model: strong ? STRONG_MODEL : FAST_MODEL };
    if (send_back) m.send_back = send_back;
    ch.messages.push(m);
    ch.state = 'idle';
    emit('chat.message', id, { message: m }, 'card-agent');
    if (fields.length) emit('card.updated', id, { view: view(id), fields, cause: 'patch' }, 'card-agent');
    // ready: true never marks the card ready; it sets live suggest_ready (cause suggest).
    if (suggest) {
      liveOf(id).suggest_ready = true;
      emit('card.updated', id, { view: view(id), fields: [], cause: 'suggest' }, 'card-agent');
    }
    ephemeral('chat.state', { card: id, state: 'idle' });
  }

  function shape(c, said) {
    const s = normLine(said);
    const fresh = c.title === 'New card' && !c.goal;
    if (fresh) {
      const ask = s.replace(/^(we need|i want|please|can you|let's|lets)\s+(to\s+)?/i, '').replace(/^(a|an|the)\s+/i, '');
      const [head, ...rest] = ask.split(/\s+(?=(?:so|because|since)\s)/i);
      let title = /^(add|fix|make|remove|show|support|allow|update|rename|move|split|drop)\b/i.test(head) ? head : 'Add ' + head;
      if (title.length > 60) title = title.slice(0, 60).replace(/\s+\S*$/, '');
      const why = rest.length ? sentence(rest.join(' ').replace(/^(so|because|since)\s+/i, '')).replace(/[.!?]*$/, '.') : 'Asked for in the card chat.';
      const goal = /csv/i.test(s)
        ? `tidepool export --format csv writes the ${/ledger/i.test(s) ? 'billing ledger' : 'data'} with the same columns as the table view.`
        : sentence(head).replace(/[.!?]*$/, '.');
      return {
        text: `Here is a first shape for this card. I looked at the layout under \`internal/\` to pick the scope.\n\n- **Goal:** ${goal}\n- **Done when:** a test covers it, and \`go test ./...\` passes\n\nWhat would make you confident it works? I can add a more specific check.`,
        patch: { title: sentence(title), why, goal, done_when: ['A test covers the new behavior', 'go test ./... passes'], scope: ['internal/export/'] },
      };
    }
    const check = sentence(s).replace(/[.!?]*$/, '');
    return {
      text: `Added that as a check: "${check}". I think the card is ready; mark it when you agree.\n\n\`\`\`card-patch\n{"done_when": [...], "ready": true}\n\`\`\``,
      patch: { done_when: [...(c.done_when || []), check], ready: true },
    };
  }
  const sentence = (s) => (s ? s[0].toUpperCase() + s.slice(1) : s);

  // A Review turn: a change request comes back as a drafted Send back note; anything else is
  // answered from the agent's report and the changed files.
  function reviewReply(id, c, said) {
    const s = normLine(said);
    const files = ((db.changes[id] || {}).files || []).map((x) => '`' + x.path + '`');
    if (/\b(change|redo|instead|should|more|less|add|remove|rewrite|fix|missing|wrong|too|make|key)\b/i.test(s)) {
      const note = sentence(s.replace(/^(ok|okay|yes|so|please|can you|could you)[,.]?\s+/i, '')).replace(/[.!?]*$/, '.');
      return {
        text: `That needs another pass, so I drafted the note for the new card. Send it back when it reads right.\n\n\`\`\`send-back\n${note}\n\`\`\``,
        patch: {}, send_back: note,
      };
    }
    const rep = [...(db.acts.get(id) || [])].reverse().find((x) => x.kind === 'report');
    const first = rep ? normLine(rep.text.split('\n\n')[0]) : '';
    return {
      text: `${first || 'It landed as described on the card.'} It changed ${files.length ? files.slice(0, 3).join(', ') + (files.length > 3 ? `, and ${files.length - 3} more` : '') : 'the files listed on the left'}.`,
      patch: {},
    };
  }

  // A think-harder reply: it reads further, sharpens a check, and leaves start-here pointers.
  function deeper(c) {
    const area = ((c.scope && c.scope[0]) || 'internal/export/').replace(/\/?$/, '/');
    const check = 'Dates are UTC even where the table view shows local time';
    const pointers = [
      `${area}writer.go:31 NewWriter(): add the csv case to the format switch`,
      `${area}stream.go:12 chunkWriter: reuse it so CSV streams like JSON`,
    ];
    return {
      text: `I read further this time. Two things the first pass missed:\n\n- \`${area}stream.go\` already streams JSON in chunks, so CSV can reuse \`chunkWriter\` instead of building the file in memory.\n- The table view formats dates in local time, so "same columns" needs an explicit UTC rule.\n\nI added the UTC rule as a check and left two start-here pointers so the agent does not go hunting.`,
      patch: {
        done_when: [...new Set([...(c.done_when || []), check])],
        start_here: [...new Set([...(c.start_here || []), ...pointers])].slice(0, 6),
      },
    };
  }

  /* ---------------------------------------------------------------- fetch */
  const realFetch = window.fetch.bind(window);
  window.fetch = async (input, init = {}) => {
    const url = new URL(typeof input === 'string' ? input : input.url, location.href);
    if (!url.pathname.startsWith('/api/')) return realFetch(input, init);
    if (db.down) throw new TypeError('Failed to fetch');
    const method = (init.method || 'GET').toUpperCase();
    const headers = new Headers(init.headers || {});
    let body;
    try { body = init.body ? JSON.parse(init.body) : undefined; } catch { return json(400, { error: { code: 'bad_request', message: 'malformed JSON' } }); }
    await sleep(40 + rnd() * 60);
    // The session needs no token; the real server answers same-origin requests only.
    if (url.pathname === '/api/session' && method === 'GET') {
      if (db.refuse) return json(403, { error: { code: 'forbidden', message: 'this tab is not allowed a session' } });
      return json(200, { token: TOKEN, pid: PID, instance: INSTANCE, board: BOARD, project: db.project || f.project });
    }
    if (headers.get('X-Agent-Kanban-Token') !== TOKEN) return json(401, { error: { code: 'unauthorized', message: 'missing or wrong token' } });
    const pinged = url.pathname === '/api/health' && url.searchParams.get('stream');
    if (pinged) for (const src of sources) if (src.sid === pinged) src.answered = Date.now();
    try {
      return route(method, url.pathname, body, url.searchParams);
    } catch (e) {
      if (e instanceof MockError) return json(e.status, { error: { code: e.code, message: e.message, ...(e.card ? { card: e.card } : {}) } });
      console.error(e);
      return json(500, { error: { code: 'internal', message: String(e.message || e) } });
    }
  };
  const json = (status, data) => (status === 204 ? new Response(null, { status }) : new Response(JSON.stringify(data), { status, headers: { 'Content-Type': 'application/json' } }));

  // A landed card's changes: its fixture, else what land() recorded.
  function changesOf(id) {
    const c = db.cards.get(id);
    if (!c || !c.landed) throw new MockError(409, 'not_landed', `k${id} has no landed commit`);
    return db.changes[id] || { base: c.landed + '^', tip: c.landed, truncated: false, files: [{ path: 'docs/status.md', status: 'M', added: 3, deleted: 1, binary: false }] };
  }
  // One changed file as its diff or its content at the landed commit; files the fixtures leave
  // out get a made-up hunk of the right size.
  function changedFile(id, path, mode) {
    const f = (changesOf(id).files || []).find((x) => x.path === path);
    if (!f) throw new MockError(404, 'not_found', `${path} is not a changed file of k${id}`);
    if (mode !== 'diff' && mode !== 'file') throw new MockError(400, 'bad_request', 'view is diff or file');
    if (mode === 'file' && f.status === 'D') throw new MockError(404, 'not_found', `${path} was deleted`);
    if (f.binary) return { path, view: mode, text: '', truncated: false, binary: true };
    const known = db.files[`${id}:${path}`] || {};
    const go = /\.go$/.test(path);
    const line = (i) => (go ? `\tif err := step${i}(ctx); err != nil {` : `Line ${i} of ${path}.`);
    const file = known.file || Array.from({ length: Math.max(12, f.added + 6) }, (_, i) => line(i + 1)).join('\n');
    if (mode === 'file') return { path, view: mode, text: file, truncated: false, binary: false };
    const from = f.old_path || path;
    const lines = known.diff ? [known.diff] : [
      `diff --git a/${from} b/${path}`,
      f.status === 'A' ? 'new file mode 100644' : f.status === 'D' ? 'deleted file mode 100644' : `index 3f2a1c0..9b8e7d6 100644`,
      `--- ${f.status === 'A' ? '/dev/null' : 'a/' + from}`,
      `+++ ${f.status === 'D' ? '/dev/null' : 'b/' + path}`,
      `@@ -${f.status === 'A' ? 0 : 12},${f.deleted + (f.status === 'A' ? 0 : 3)} +${f.status === 'D' ? 0 : 12},${f.added + (f.status === 'D' ? 0 : 3)} @@`,
      ...(f.status === 'A' || f.status === 'D' ? [] : [' ' + line(11), ' ' + line(12), ' ' + line(13)]),
      ...Array.from({ length: Math.min(f.deleted, 40) }, (_, i) => '-' + line(100 + i)),
      ...(f.status === 'A' && known.file ? known.file.split('\n') : Array.from({ length: Math.min(f.added, 60) }, (_, i) => line(200 + i))).map((l) => '+' + l),
    ];
    return { path, view: mode, text: lines.join('\n'), truncated: false, binary: false };
  }

  function route(method, path, body, query) {
    if (method === 'GET' && path === '/api/health') return json(200, { ok: true, pid: PID, instance: INSTANCE, port: Number(location.port) || 80, version: 'agent-kanban mock', tabs: sources.size });
    if (method === 'GET' && path === '/api/board') return json(200, boardView());
    if (method === 'GET' && path === '/api/activity') return json(200, activityView(40));
    if (method === 'POST' && path === '/api/cards') return json(201, ops.create(body || {}));
    if (method === 'PATCH' && path === '/api/settings') return json(200, ops.settings(body || {}));
    if (method === 'POST' && path === '/api/shutdown') return json(202, {});
    if (method === 'POST' && path === '/api/review/reviewed-all') return json(200, ops.reviewedAll());
    const m = /^\/api\/cards\/(\d+)(?:\/([a-z-]+(?:\/[a-z-]+)?))?$/.exec(path);
    if (m) {
      const id = Number(m[1]);
      const sub = m[2] || '';
      if (!db.cards.has(id)) throw new MockError(404, 'not_found', `no card k${id}`);
      if (!sub && method === 'GET') return json(200, view(id));
      if (!sub && method === 'PATCH') return json(200, ops.patch(id, body));
      if (!sub && method === 'DELETE') { ops.remove(id); return json(204); }
      if (sub === 'ready' && method === 'POST') return json(200, ops.ready(id));
      if (sub === 'move' && method === 'POST') return json(200, ops.move(id, body && body.before));
      if (sub === 'stop' && method === 'POST') return json(200, ops.stop(id, body && body.then));
      if (sub === 'reopen' && method === 'POST') return json(201, ops.reopen(id));
      if (sub === 'reviewed' && method === 'POST') return json(200, ops.reviewed(id));
      if (sub === 'send-back' && method === 'POST') return json(201, ops.sendBack(id, body && body.note, body && body.ready));
      if (sub === 'answer' && method === 'POST') return json(200, ops.answer(id, body && body.option, body && body.note));
      if (sub === 'reply' && method === 'POST') return json(200, ops.reply(id, body && body.option, body && body.note));
      if (sub === 'chat' && method === 'GET') {
        const ch = db.chats.get(id);
        return json(200, { session: ch ? ch.session : null, state: ch ? ch.state : 'idle', messages: ch ? clone(ch.messages) : [] });
      }
      if (sub === 'chat' && method === 'POST') return json(202, ops.say(id, body && body.text, body && body.model));
      if (sub === 'activity' && method === 'GET') {
        const limit = Math.max(1, Math.min(500, Number(query.get('limit')) || 200));
        const items = (db.acts.get(id) || []).slice().sort((a, b) => Date.parse(a.at) - Date.parse(b.at));
        return json(200, { items: clone(items.slice(-limit)) });
      }
      if (sub === 'changes' && method === 'GET') return json(200, clone(changesOf(id)));
      if (sub === 'changes/file' && method === 'GET') return json(200, changedFile(id, query.get('path') || '', query.get('view') || 'diff'));
    }
    throw new MockError(404, 'not_found', `no route ${method} ${path}`);
  }

  /* ---------------------------------------------------------------- EventSource */
  class MockEventSource extends EventTarget {
    constructor(url) {
      super();
      this.url = url;
      this.readyState = 0;
      this.onopen = null;
      this.onerror = null;
      this.onmessage = null;
      if (db.down) { setTimeout(() => { this.readyState = 0; this._fire('error'); }, 30); return; }
      const u = new URL(url, location.href);
      if (u.searchParams.get('token') !== TOKEN) {
        setTimeout(() => { this.readyState = 2; this._fire('error'); }, 30);
        return;
      }
      // A stream id the server already closed for silence gets a 204: no retries, ever.
      this.sid = u.searchParams.get('stream') || '';
      this.answered = Date.now();
      if (this.sid && deadStreams.has(this.sid)) {
        setTimeout(() => { this.readyState = 2; this._fire('error'); }, 30);
        return;
      }
      const after = Number(u.searchParams.get('after') || 0);
      sources.add(this);
      setTimeout(() => {
        if (this.readyState === 2) return;
        this.readyState = 1;
        this._fire('open');
        this._deliver('server.hello', JSON.stringify({ seq: db.seq, pid: PID, instance: INSTANCE, ...(this.sid ? { stream: this.sid } : {}) }), '');
        for (const line of db.log) if (line.seq > after) this._deliver(line.type, JSON.stringify(line), String(line.seq));
      }, 30);
    }
    _fire(type) {
      const ev = new Event(type);
      const h = this['on' + type];
      if (typeof h === 'function') h.call(this, ev);
      this.dispatchEvent(ev);
    }
    _deliver(type, data, id) {
      if (this.readyState !== 1) return;
      this.dispatchEvent(new MessageEvent(type, { data, lastEventId: id }));
    }
    close() { this.readyState = 2; sources.delete(this); }
  }
  // The heartbeat: every interval each stream with an id gets server.ping, and one silent for
  // two and a half intervals (37.5 s at the real 15 s) is closed and stops counting as a tab.
  const deadStreams = new Set();
  let pingMs = 15000;
  let pingTimer = 0;
  function heartbeat() {
    for (const src of [...sources]) {
      if (!src.sid || src.readyState !== 1) continue;
      if (Date.now() - src.answered > 2.5 * pingMs) {
        deadStreams.add(src.sid);
        src.readyState = 2;
        sources.delete(src);
        src._fire('error');
        continue;
      }
      src._deliver('server.ping', JSON.stringify({ stream: src.sid }), '');
    }
  }
  const runPings = () => { clearInterval(pingTimer); pingTimer = setInterval(heartbeat, pingMs); };
  runPings();
  MockEventSource.CONNECTING = 0;
  MockEventSource.OPEN = 1;
  MockEventSource.CLOSED = 2;
  window.EventSource = MockEventSource;

  /* ---------------------------------------------------------------- background simulation */
  const NOTES = {
    21: ['updating call sites (17 of 22)', 'updating call sites (22 of 22)', 'go vet clean; running session tests', 'session tests pass against Postgres 16'],
    22: ['e2e: 31 of 48 suites pass', 'e2e: 48 of 48 pass', 'memory peaked at 141 MB on a 3 GB export'],
    26: ['key derived from event id; writing the receiver test'],
  };
  function tickSim() {
    const flying = db.lanes.in_flight.filter((id) => !(db.live.get(id) || {}).stale && !(db.live.get(id) || {}).stop);
    if (!flying.length) return;
    const id = flying[(rnd() * flying.length) | 0];
    const list = NOTES[id] || ['still working', 'reading the tests', 'one more pass on the edge cases'];
    const l = liveOf(id);
    l.n = (l.n || 0) + 1;
    const text = list[(l.n - 1) % list.length];
    if (l.phase === 'working' && l.n >= 3) ops.phase(id, 'verifying');
    else if (l.phase === 'verifying' && l.n >= 5) { ops.note(id, 'go test ./... ok', 'pass'); ops.phase(id, 'landing'); }
    else if (l.phase === 'landing') {
      ops.land(id);
      const next = db.lanes.ready.find((r) => { const v = view(r); return !v.badges.includes('draft') && !v.badges.includes('blocked'); });
      if (next) setTimeout(() => ops.start(next, ['sonnet', 'haiku', 'opus 5.5'][next % 3]), 2500);
    } else {
      ops.note(id, text);
      const g = db.git[id] || {};
      ops.gitActivity(id, { ahead: (g.ahead || 0) + 1, files_changed: (g.files_changed || 0) + 1 + ((rnd() * 3) | 0) });
    }
  }
  // Running agents report their current tool, target, and tokens (agent.activity).
  const TOOLS = {
    21: [['Edit', 'internal/session/store.go'], ['Bash', 'go test ./internal/session/...'], ['Read', 'internal/session/pgx.go'], ['Edit', 'cmd/tidepool/serve.go']],
    22: [['Bash', 'go test ./internal/export/...'], ['Edit', 'internal/export/writer.go'], ['Read', 'internal/export/upload.go']],
    23: [['Read', 'internal/middleware/auth.go'], ['Grep', 'SessionFrom']],
    26: [['Edit', 'internal/webhook/send.go'], ['Bash', 'go test ./internal/webhook/...'], ['Edit', 'internal/webhook/key.go']],
  };
  // What a running agent says between steps, as its transcript would have it.
  const SAID = {
    21: ['Moved five of the eight call sites; the session tests are next.', 'All call sites are on pgx. Running the session tests against Postgres 16.', 'Session tests pass. Running go vet and the full suite.'],
    22: ['Multipart parts are 5 MB now; checking memory on the 3 GB fixture again.', 'Peak memory is 141 MB. Running the full export suite.'],
    26: ['The key is the event id hashed with the endpoint, so retries reuse it.', 'Writing the receiver test that checks the key on a retry.'],
  };
  function tickActivity() {
    const running = [...db.agents.entries()].filter(([, a]) => !a.stopped && laneOf(a.card) === 'in_flight' && !(db.live.get(a.card) || {}).stale);
    if (!running.length) return;
    const [key, a] = running[(rnd() * running.length) | 0];
    const list = TOOLS[a.card] || [['Read', 'README.md'], ['Edit', 'internal/'], ['Bash', 'go test ./...']];
    a.n = ((a.n || 0) + 1) % list.length;
    [a.last_tool, a.last_target] = list[a.n];
    // tokens is read once the agent stops; while it runs the hook keeps run_tokens current.
    a.run_tokens = (a.run_tokens || 0) + 2000 + Math.round(rnd() * 9000);
    a.last_seen = nowISO();
    logAct(a.card, { agent: key, kind: 'tool', tool: a.last_tool, target: a.last_target });
    // Now and then the agent says what it is doing, which the hook reads off its transcript.
    const lines = SAID[a.card] || ['Reading the tests before changing anything.', 'That part works; checking the edge cases now.'];
    if (rnd() < 0.3) {
      a.m = ((a.m ?? -1) + 1) % lines.length;
      a.said = lines[a.m];
      a.said_at = nowISO();
      logAct(a.card, { agent: key, kind: 'said', text: a.said });
    }
    liveOf(a.card).last_activity = a.last_seen;
    bumpMinute('agents');
    // Now and then a commit lands on an in-flight branch.
    const ib = db.branches.filter((b) => b.state === 'in_flight');
    if (ib.length && rnd() < 0.3) setBranches(() => { const b = ib[(rnd() * ib.length) | 0]; b.ahead += 1; b.last_commit_at = nowISO(); });
    // The server's shape: flat, no view, tool and target rather than last_tool and last_target,
    // and the agent's newest words and tokens so far always present.
    emit('agent.activity', a.card, {
      agent: key, tool: a.last_tool, target: a.last_target, last_activity: a.last_seen,
      said: a.said || '', said_at: a.said_at || '', run_tokens: a.run_tokens,
    }, 'hook');
  }
  const ORCH_TOOLS = [['Bash', 'git merge agent/k39-webhook-jitter'], ['Bash', 'agent-kanban watch'], ['Agent', 'k25-rename-config-loader-sonnet'], ['Read', 'AGENTS.md'], ['Bash', 'go test ./...'], ['Edit', 'docs/status.md']];
  function tickOrch() {
    if (!db.orchestrator || !db.orchestrator.connected) return;
    const o = db.orch || (db.orch = { client: db.orchestrator.client, since: db.orchestrator.since });
    if (o.state === 'working' && rnd() < 0.4) { o.state = 'idle'; o.since = nowISO(); }
    else {
      if (o.state !== 'working') o.since = nowISO();
      o.state = 'working';
      [o.last_tool, o.last_target] = ORCH_TOOLS[(rnd() * ORCH_TOOLS.length) | 0];
      o.last_at = nowISO();
      bumpMinute('orchestrator');
      // Its work uses up the Claude 5h window a little at a time.
      const fh = db.usage && db.usage.claude && db.usage.claude.five_hour;
      if (fh && rnd() < 0.35) setUsage((u) => { u.claude.five_hour.used_percent = Math.min(100, fh.used_percent + 1); u.claude.at = nowISO(); });
    }
    // The server's event shape: tool, target, and at, where /api/activity says last_tool,
    // last_target, and last_at.
    emit('orchestrator.activity', 0, { state: o.state, client: o.client, tool: o.last_tool, target: o.last_target, since: o.since, at: o.last_at }, 'hook');
  }
  // usage.updated carries the whole usage object, as GET /api/activity's usage does.
  function setUsage(fn) {
    if (typeof fn === 'function') { if (db.usage) fn(db.usage); } else db.usage = clone(fn);
    emit('usage.updated', 0, { usage: clone(db.usage) }, 'hook');
  }
  // branches.updated carries the whole list, as GET /api/activity's branches does.
  function setBranches(fn) {
    if (typeof fn === 'function') fn(db.branches); else db.branches = clone(fn || []);
    emit('branches.updated', 0, { branches: clone(db.branches.slice(0, 12)) });
  }
  let simTimer = 0, actTimer = 0, orchTimer = 0;
  const runOrch = () => { orchTimer = setTimeout(() => { tickOrch(); runOrch(); }, 4000 + rnd() * 4000); };
  const runSim = () => { simTimer = setTimeout(() => { tickSim(); runSim(); }, 5000 + rnd() * 3000); };
  const runActivity = () => { actTimer = setTimeout(() => { tickActivity(); runActivity(); }, 2500 + rnd() * 2000); };
  if (sim) { runSim(); runActivity(); runOrch(); }

  window.__mock = {
    db,
    view,
    ...ops,
    pause() { clearTimeout(simTimer); clearTimeout(actTimer); clearTimeout(orchTimer); },
    resume() { clearTimeout(simTimer); clearTimeout(actTimer); clearTimeout(orchTimer); runSim(); runActivity(); runOrch(); },
    orch: tickOrch,
    // usage(obj) replaces the plan usage (null hides the row); usage(fn) edits it in place.
    usage: setUsage,
    // branches(list) replaces the branch list ([] hides the section); branches(fn) edits it.
    branches: setBranches,
    activity: tickActivity,
    sources: () => sources.size,
    // A server restart: new token, pid, and instance, every stream dropped. The page should
    // find the new token at /api/session and carry on without a gate.
    restart() {
      TOKEN = 'mock-' + Date.now().toString(16);
      PID += 1;
      INSTANCE = 'mock-' + PID;
      for (const s of [...sources]) { s.readyState = 2; sources.delete(s); s._fire('error'); }
    },
    // A new server process that kept the token: the stream drops and comes back, and its
    // server.hello (and health) name another pid and instance.
    reinstance() {
      PID += 1;
      INSTANCE = 'mock-' + PID;
      for (const s of [...sources]) { s.readyState = 2; sources.delete(s); s._fire('error'); }
    },
    // Heartbeats: ping() sends one now; heartbeat(ms) changes the interval (the real one is 15 s).
    ping: heartbeat,
    heartbeat(ms) { pingMs = Math.max(200, Number(ms) || 15000); runPings(); },
    // The token changes under a live server (same pid, streams stay up): the next request is a 401.
    rotate() { TOKEN = 'mock-' + Date.now().toString(16) + 'r'; },
    // refuse() makes /api/session answer 403 (refuse(false) undoes it): the page should gate.
    refuse(on = true) { db.refuse = !!on; },
    // The server comes back after stop(), as a new process on the same port.
    up() { db.down = false; TOKEN = 'mock-' + Date.now().toString(16); PID += 1; INSTANCE = 'mock-' + PID; },
    // Another project's board comes up on this port (other(false): this tab's own board again),
    // as a restart: the page should gate rather than switch projects, and recover on other(false).
    other(on = true) {
      BOARD = on ? 'mockboard0000002' : 'mockboard0000001';
      db.project = on ? 'other-project' : '';
      TOKEN = 'mock-' + Date.now().toString(16);
      PID += 1;
      INSTANCE = 'mock-' + PID;
      for (const s of [...sources]) { s.readyState = 2; sources.delete(s); s._fire('error'); }
    },
    // A dropped stream that comes back, like a network blip; the page resumes from its last seq.
    // The orchestrator handles everything so far (orchestrator.seen at the current seq).
    seen() { clearTimeout(seenTimer); markSeen(); },
    // The server stopped (or came back on another port): every request and stream fails to connect.
    stop() {
      db.down = true;
      for (const s of [...sources]) { s.readyState = 0; sources.delete(s); s._fire('error'); }
    },
    blip() {
      for (const s of [...sources]) { s.readyState = 2; sources.delete(s); s._fire('error'); }
    },
    // A card agent turn that streams part of its reply and then holds, for a steady mid-stream state.
    holdStream(id, text, chunks) {
      const ch = db.chats.get(id);
      if (ch) ch.state = 'running';
      ephemeral('chat.state', { card: id, state: 'running' });
      const mid = 'm' + ++db.msgSeq;
      const words = text.split(/(\s+)/);
      let i = 0;
      const step = () => {
        if (i >= chunks * 6 || i >= words.length) return;
        ephemeral('chat.delta', { card: id, id: mid, text: words.slice(i, i + 6).join('') });
        i += 6;
        setTimeout(step, 60);
      };
      setTimeout(step, 200);
    },
  };
  window.__mock.afterLoad = (app) => stagePresetUI(app, preset, window.__mock);
  // A fixed cat scene for screenshots (catscene=nap|walk|climb|mixed, catframe=N, cathat=witch|
  // santa|party), through the cats' own scene API. It freezes the cats and re-applies after
  // every layout change, so it holds once the preset's drawer and lane reveal settle.
  window.__mock.onCats = (cats) => {
    if (!catscene || !cats || typeof cats.scene !== 'function') return;
    const frame = Number.isFinite(Number(catframe)) ? Number(catframe) : 0;
    cats.scene(catscene, { frame, hat: cathat || undefined });
  };
  return window.__mock;
}

/* ---------------------------------------------------------------- presets */
// Each preset is data (applied to the fixtures before the page loads) plus a few UI steps run
// through the page's own actions once the board is up. Nothing here ships in the binary.

const FACES = [43, 28, 31, 32, 27, 21, 22, 23, 26, 20, 24, 42, 39, 38, 19, 15, 18];

function stagePresetData(f, preset) {
  const MIN = 60 * 1000;
  const isoMs = (ago) => new Date(Date.now() - ago).toISOString();
  const iso = (ago) => isoMs(ago).replace(/\.\d{3}Z$/, 'Z');
  // The Status panel (status, or its old name now); limit is the same with Claude near its 5h
  // limit, the weekly window in amber, and a Codex reading 45 minutes old.
  if (preset === 'status' || preset === 'now' || preset === 'limit') f.usd = 4.18;
  if (preset === 'limit') {
    f.usage.claude.five_hour.used_percent = 92;
    f.usage.claude.seven_day.used_percent = 76;
    f.usage.codex.at = isoMs(45 * MIN);
  }
  if (preset === 'faces') {
    const keep = new Set(FACES);
    f.cards = f.cards.filter((c) => keep.has(c.id));
    for (const l of Object.keys(f.lanes)) f.lanes[l] = f.lanes[l].filter((id) => keep.has(id));
  }
  if (preset === 'newcard') {
    f.cards.push({
      schema: 4, id: 44, kind: 'task', title: 'Add CSV export for the billing ledger', badges: ['draft'],
      why: 'Finance reconciles the ledger in Excel every month and retypes it today.', goal: '', done_when: [], constraints: [], scope: [],
      start_here: [], waits_on: [], ask: null, options: [], recommendation: null, reply: null, agent: null, branch: null, landed: null, outcome: null, reopened_from: null,
      cost: { tokens: 0, usd: null }, created: iso(2 * MIN), updated: iso(60 * 1000),
    });
    f.lanes.ready.push(44);
    f.next_id = 45;
    f.chats[44] = {
      session: { client: 'claude', model: 'sonnet' },
      messages: [
        { id: 'm1', at: isoMs(2 * MIN), to: 'card-agent', role: 'user', text: 'We need a CSV export for the billing ledger so finance can reconcile it in Excel.', patch: null },
        {
          id: 'm2', at: isoMs(100 * 1000), to: 'card-agent', role: 'assistant', model: 'sonnet',
          text: 'I set a title and a why. Before I write the goal: should the CSV match the table view, and does finance need totals?',
          patch: { applied: ['title', 'why'], rejected: [] },
        },
        { id: 'm3', at: isoMs(20 * 1000), to: 'card-agent', role: 'user', text: 'Same columns as the table view. No totals.', patch: null },
      ],
    };
  }
  if (preset === 'think') {
    // Card k31 after a think-harder turn: a fast reply, the ask, the deeper reply with its model
    // label, then a follow-up whose fast reply offers Think harder again.
    const c = f.cards.find((x) => x.id === 31);
    c.done_when = [...c.done_when, 'Dates are UTC even where the table view shows local time', 'Archived rows are skipped'];
    c.start_here = [...c.start_here, 'internal/export/stream.go:12 chunkWriter: reuse it so CSV streams like JSON'];
    const chat = f.chats[31];
    chat.messages = chat.messages.slice(2);
    chat.messages.push(
      { id: 'm5', at: isoMs(3 * MIN), to: 'card-agent', role: 'user', model: 'orchestrator', text: 'Think harder about this.', patch: null },
      {
        id: 'm6', at: isoMs(150 * 1000), to: 'card-agent', role: 'assistant', model: 'opus 5.5',
        text: 'I read further this time. Two things the first pass missed:\n\n- `internal/export/stream.go` already streams JSON in chunks, so CSV can reuse `chunkWriter` instead of building the file in memory.\n- The table view formats dates in local time, so "same columns" needs an explicit UTC rule.\n\nI added the UTC rule as a check and a start-here pointer at `chunkWriter`.',
        patch: { applied: ['done_when', 'start_here'], rejected: [] },
      },
      { id: 'm7', at: isoMs(40 * 1000), to: 'card-agent', role: 'user', text: 'Skip archived rows too.', patch: null },
      {
        id: 'm8', at: isoMs(30 * 1000), to: 'card-agent', role: 'assistant', model: 'sonnet',
        text: 'Added a check for it. Still ready from my side.', patch: { applied: ['done_when'], rejected: [] },
      },
    );
  }
}

function stagePresetUI(app, preset, mock) {
  const { store, actions, board } = app;
  const later = (ms, fn) => setTimeout(fn, ms);
  switch (preset) {
    case 'board':
      // One card mid-update: a fresh note arriving on an In flight card.
      later(400, () => mock.note(21, 'updating call sites (17 of 22)'));
      break;
    case 'faces':
      // One of every face, a little larger for a close look.
      document.documentElement.style.zoom = '1.25';
      store.ui.doneOpen = true;
      board.render();
      break;
    case 'drawer':
    case 'narrow':
      actions.open(22);
      break;
    case 'newcard':
      actions.open(44, { focus: 'chat' });
      later(300, () => mock.holdStream(44,
        'Then the goal is clear: `tidepool export --format csv` writes the billing ledger with the same columns as the table view. For done when, I would add a golden-file test and a check that dates are UTC.',
        4));
      break;
    case 'decision':
      store.ui.picking = { id: 24, option: 'a' };
      actions.open(24);
      break;
    case 'ask':
      actions.open(20);
      break;
    case 'replied':
      actions.open(43);
      break;
    case 'quickadd': {
      // Quick add open after one card went in, with the next title half typed.
      actions.quickAdd();
      actions.addCard('Add a --version flag to the CLI').then(() => {
        const input = document.querySelector('.qa-input');
        if (!input) return;
        input.value = 'Print the build date in --version';
        input.dispatchEvent(new Event('input'));
        input.focus();
      });
      break;
    }
    case 'think':
      actions.open(31, { focus: 'chat' });
      break;
    case 'status':
    case 'now':
    case 'limit':
      later(300, () => { if (!document.documentElement.classList.contains('has-now')) document.getElementById('activity-btn').click(); });
      break;
    case 'review':
      // A Review card's drawer: the one whose VERIFY failed, with a chat that drafted a Send back
      // note.
      actions.open(38);
      break;
    case 'reviewdoc':
      // A docs card in Review with its landed docs/api.md open as a document.
      actions.open(37);
      later(500, () => document.querySelector('.files-block .file-row')?.click());
      break;
    default:
      break;
  }
}
