// board.js: the four lanes, card faces, FLIP moves, and drag reorder within Ready and
// Waiting on me. Status changes are always explicit buttons; drag never changes a lane.

import { LANES, LANE_NAMES, h, esc, icon, ago, elapsed, kid, reducedMotion, menu, popover, closePopover, autosize, normLine, doingText, fmtTokens } from './ui.js';

const DRAGGABLE = new Set(['ready', 'waiting_on_me']);
const DONE_KEY = 'kanban.done';  // localStorage: the user's own open or closed choice for Done
const PHASE_PROGRESS = { '': 0.14, working: 0.38, verifying: 0.7, landing: 0.92 };
const EMPTY_TEXT = {
  ready: 'Nothing queued. Press N to add a card.',
  in_flight: 'No agents working.',
  waiting_on_me: 'Nothing needs you.',
  review: 'Nothing to look over.',
  done: 'Nothing done yet.',
};

// Lane glyphs, one shape per status, drawn in the lane's ink (app.css), so the lanes read at a
// glance by shape as well as by hue. Done's check is cut out in its header bar's fill.
const glyph = (inner) => `<svg viewBox="0 0 14 14" width="14" height="14" aria-hidden="true" focusable="false">${inner}</svg>`;
const RING = '<circle cx="7" cy="7" r="5.25" fill="none" stroke="currentColor" stroke-width="1.5"/>';
const LANE_GLYPH = {
  ready: glyph(RING),
  in_flight: glyph(RING + '<path d="M7 3.75a3.25 3.25 0 0 1 0 6.5z" fill="currentColor"/>'),
  waiting_on_me: glyph(RING + '<circle cx="7" cy="7" r="2.25" fill="currentColor"/>'),
  // Review: Done's check, still in an open ring, landed but not yet looked over.
  review: glyph(RING + '<path d="M4.6 7.2l1.6 1.6 3.2-3.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>'),
  done: glyph('<circle cx="7" cy="7" r="6" fill="currentColor"/><path d="M4.5 7.2l1.7 1.7 3.3-3.6" fill="none" stroke="var(--lane-head-bg, var(--column))" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>'),
};

// v1.1 hooks: cost on cards and the activity feed caret. Both render nothing in v1.
const costText = () => '';
const activityCaret = () => '';

export function createBoard({ root, store, actions, emit }) {
  const els = new Map(); // card id -> li.card
  const lanes = {};      // lane -> { section, body, count, empty }
  let queued = false;
  let drag = null;
  let suppressClick = false;

  /* ---------------------------------------------------------------- skeleton */
  // Quick add: a title and Enter make a draft at the bottom of Ready with no chat turn, so it
  // costs no tokens. It sits pinned under the lane's list, right where the card lands.
  const qaInput = h('textarea.qa-input', {
    rows: 1, name: 'title', maxlength: 200, placeholder: 'Card title', autocomplete: 'off', enterkeyhint: 'enter',
    'aria-label': 'New card title', 'aria-describedby': 'qa-hint',
  });
  const qaTalk = h('button.link-btn.qa-talk', { type: 'button', title: 'Open the card and describe it to the card agent' }, 'Talk it through');
  const quick = h('form.quick-add', { hidden: true, 'aria-label': 'Quick add' }, qaInput,
    h('div.qa-meta', null, h('span.qa-hint', { id: 'qa-hint' }, 'Enter to add', h('span.sr-only', null, ', Escape to close')), qaTalk));
  const fitQuick = autosize(qaInput);

  for (const lane of LANES) {
    const isDone = lane === 'done';
    const count = h('span.lane-count', { 'aria-label': 'cards' }, '0');
    const mark = h('span.lane-glyph', { html: LANE_GLYPH[lane] });
    const head = isDone
      ? h('button.lane-head.lane-toggle', { type: 'button', 'aria-expanded': 'false', 'data-act': 'toggle-done' },
        mark, h('h2.lane-title', { id: 'lane-' + lane }, LANE_NAMES[lane]), count, h('span.lane-chev', { html: icon.chevron }))
      : h('div.lane-head', null,
        mark, h('h2.lane-title', { id: 'lane-' + lane }, LANE_NAMES[lane]), count,
        lane === 'ready' ? h('button.lane-add', { type: 'button', 'data-act': 'new', title: 'New card (N)', 'aria-label': 'New card', 'aria-expanded': 'false' }, h('span', { html: icon.plus }), 'New') : null,
        lane === 'review' ? h('button.lane-add', { type: 'button', 'data-act': 'review-all', title: 'Move every Review card to Done', hidden: true }, 'Mark all reviewed') : null);
    const body = h('ol.lane-body', { 'aria-labelledby': 'lane-' + lane });
    const empty = h('p.lane-empty', { hidden: true }, EMPTY_TEXT[lane]);
    const section = h('section.lane', { 'data-lane': lane, class: isDone ? 'lane-done is-collapsed' : null }, head, body, lane === 'ready' ? quick : null, empty);
    lanes[lane] = { section, body, count, empty, head };
    root.append(section);
  }
  const addBtn = lanes.ready.head.querySelector('.lane-add');
  const reviewAllBtn = lanes.review.head.querySelector('.lane-add');

  /* ---------------------------------------------------------------- faces */
  // Blocked names what it waits on by title, since the board talks in titles, and opens it.
  // The ids ride in the tooltip for matching what an agent or the terminal says.
  function blockedHTML(v) {
    const by = v.blocked_by || [];
    if (!by.length) return '<span class="badge is-blocked">blocked</span>';
    const first = store.cards.get(by[0]);
    const tip = by.map((w) => { const c = store.cards.get(w); return `Waits on ${kid(w)}` + (c ? ': ' + c.title : ''); }).join('\n');
    const more = by.length > 1 ? `<span class="badge-more">+${by.length - 1}</span>` : '';
    return `<button type="button" class="badge is-blocked is-ref" data-act="open-ref" data-ref="${by[0]}" title="${esc(tip)}"`
      + ` aria-label="${esc(tip.replace(/\n/g, '. ') + '. Open ' + kid(by[0]))}">`
      + `<span class="badge-text">after ${esc(first ? first.title : kid(by[0]))}</span>${more}</button>`;
  }

  function badgesHTML(v, { skip = [] } = {}) {
    const out = [];
    for (const b of v.badges || []) {
      if (skip.includes(b)) continue;
      if (b === 'blocked') {
        out.push(blockedHTML(v));
      } else {
        out.push(`<span class="badge is-${esc(b)}">${esc(b)}</span>`);
      }
    }
    return out.join('');
  }

  const gitOf = (v) => (store.server && store.server.git && store.server.git[v.id]) || null;
  // The VERIFY result a landed card carries: on the view, else the live state it kept, else the
  // board's last verify when that one was this card's.
  const verifyOf = (v) => v.verify || (v.live && v.live.verify)
    || (store.lastVerify && store.lastVerify.card === v.id && store.lastVerify.status ? store.lastVerify : null);

  const pickupHTML = (v) => (store.ui.pickup.has(v.id) && store.orchestrator && store.orchestrator.client === 'codex' && store.orchestrator.connected)
    ? '<p class="card-pickup">Codex picks this up on its next turn</p>' : '';

  // The card's id and its age sit in the top-right corner, where the hover tools take their
  // place, so a plain card stays one quiet row instead of a title plus a mostly empty meta line.
  // The id is what agents, the terminal, and the blocked tooltip call the card.
  const cornerHTML = (v, iso, label) => `<span class="card-age"><span class="card-id">${kid(v.id)}</span>`
    + (iso ? `<span class="sep" aria-hidden="true">·</span><span data-age="${esc(iso)}" title="${esc(label)}">${ago(iso)}</span>` : '')
    + '</span>';

  function openBtn(v, extra = '') {
    return `<button type="button" class="card-open" data-act="open" aria-label="${esc(kid(v.id) + ': ' + v.title)}${extra}"><span class="card-title">${esc(v.title)}</span></button>`;
  }

  // A task's question as a pill: how many options wait for a pick in Waiting on me, and
  // "answered" on a Ready card the user answered on the board, until an agent picks it up.
  function askPill(v) {
    if (v.kind !== 'task') return '';
    const n = (v.options || []).length;
    if (v.lane === 'waiting_on_me' && n) return `<span class="badge is-ask" title="Open the card to pick an answer">${n} options</span>`;
    if (v.lane !== 'ready' || !v.reply) return '';
    const opt = v.reply.option ? (v.options || []).find((o) => o.id === v.reply.option) : null;
    const said = [opt ? opt.label : '', v.reply.note ? '“' + v.reply.note + '”' : ''].filter(Boolean).join(' ');
    return `<span class="badge is-answered" title="${esc('You answered: ' + said)}">answered</span>`;
  }

  function readyFace(v) {
    const draft = (v.badges || []).includes('draft');
    const suggest = draft && v.live && v.live.suggest_ready;
    const badges = badgesHTML(v) + askPill(v);
    const cost = costText(v);
    return openBtn(v) + cornerHTML(v, v.created, 'Created')
      + `<div class="card-tools"><button type="button" class="icon-btn" data-act="menu" aria-haspopup="menu" aria-label="More for ${kid(v.id)}">${icon.more}</button></div>`
      + (badges || draft || cost ? '<div class="card-meta">'
        + `<span class="badges">${badges}</span>`
        + (draft ? `<button type="button" class="link-btn${suggest ? ' is-suggested' : ''}" data-act="ready">Mark ready</button>` : '')
        + (cost ? `<span class="meta-end">${cost}</span>` : '')
        + '</div>' : '')
      + pickupHTML(v);
  }

  function chipHTML(v) {
    const live = v.live || {};
    const a = v.agent || {};
    const agentLive = (live.agents || [])[0] || {};
    const model = a.model || agentLive.model || 'agent';
    const started = a.started || agentLive.started || '';
    const phase = live.phase || '';
    const stopping = !!live.stop;
    const stale = !!live.stale;
    const state = stale ? '<span class="chip-phase is-stale">stale</span>'
      : phase ? `<span class="chip-phase${phase === 'verifying' ? ' is-verifying' : ''}">${esc(phase)}</span>` : '';
    const title = stale ? 'No note, hook event, or git change for 10 minutes' : (a.label ? a.label : '');
    return `<span class="chip${stale ? ' is-stale' : ''}${stopping ? ' is-stopping' : ''}" title="${esc(title)}">`
      + `<span class="live-dot" aria-hidden="true"></span><span>${esc(model)}</span>`
      + (started ? `<span class="sep">·</span><span class="t" data-elapsed="${esc(started)}">${elapsed(started)}</span>` : '')
      + (state ? `<span class="sep">·</span>${state}` : '')
      + '</span>';
  }

  // What the hooks saw (contract section 8), none of it a model call. The agent working the card
  // now: the first one not stopped.
  const runningAgent = (v) => ((v.live && v.live.agents) || []).find((a) => !a.stopped) || null;
  const stamp = (t) => Date.parse(t || '') || 0;
  // When the agent last did anything: the event's last_activity or the view's last_seen.
  const seenAt = (a) => (stamp(a.last_activity) > stamp(a.last_seen) ? a.last_activity : a.last_seen) || '';
  // The newest words about the work: the agent's own latest message, or a note it sent.
  function wordsOf(v) {
    const live = v.live || {};
    let best = live.note ? { text: live.note, at: live.note_at, said: false } : null;
    for (const a of live.agents || []) {
      if (a.said && (!best || stamp(a.said_at) > stamp(best.at))) best = { text: a.said, at: a.said_at, said: true };
    }
    return best;
  }
  // Progress git can see and what it cost so far: commits and files on the branch, and tokens.
  function statsHTML(v) {
    const git = gitOf(v) || {};
    const parts = [];
    if (git.ahead) parts.push(`${git.ahead} commit${git.ahead === 1 ? '' : 's'}`);
    if (git.files_changed) parts.push(`${git.files_changed} file${git.files_changed === 1 ? '' : 's'}`);
    const tokens = ((v.live && v.live.agents) || []).reduce((s, a) => s + Math.max(a.tokens || 0, a.run_tokens || 0), 0);
    if (tokens) parts.push(`<span title="Tokens its agent used so far, cached reads included">${fmtTokens(tokens)} tokens</span>`);
    return parts.join('<span class="sep" aria-hidden="true">·</span>');
  }

  function inFlightFace(v) {
    const live = v.live || {};
    const stopping = !!live.stop;
    const progress = PHASE_PROGRESS[live.phase || ''] ?? 0.14;
    const badges = badgesHTML(v, { skip: ['verifying'] }).replace('class="badge is-stopping"',
      `class="badge is-stopping" title="Stop requested, then ${stopping && live.stop.then === 'drop' ? 'drop' : 'back to Ready'}"`)
      // server.git: only a merged branch earns a mark on the face; its counts go on the stats line.
      + (gitOf(v) && gitOf(v).merged ? '<span class="badge is-merged" title="The branch is merged into main">merged</span>' : '');
    const a = runningAgent(v);
    const doing = a ? doingText(a.last_tool, a.last_target) : '';
    const at = a ? seenAt(a) : '';
    const words = wordsOf(v);
    const stats = statsHTML(v);
    return openBtn(v) + cornerHTML(v)
      + '<div class="card-tools">'
      + `<button type="button" class="icon-btn" data-act="chat" aria-label="Message the orchestrator about ${kid(v.id)}" title="Message the orchestrator">${icon.chat}</button>`
      + (stopping ? '' : `<button type="button" class="icon-btn" data-act="stop" aria-haspopup="menu" aria-label="Stop ${kid(v.id)}" title="Stop">${icon.stop}</button>`)
      + '</div>'
      + `<div class="card-agent">${chipHTML(v)}${badges ? `<span class="badges">${badges}</span>` : ''}${activityCaret(v)}</div>`
      + (doing ? `<p class="card-doing" title="${esc(doing)}"><span class="doing-text">${esc(doing)}</span>`
        + (at ? `<span class="sep" aria-hidden="true">·</span><span class="doing-age" data-age="${esc(at)}">${ago(at)}</span>` : '') + '</p>' : '')
      + (words ? `<p class="card-note" data-note="${esc(words.text)}" title="${words.said ? "The agent's latest message" : "The agent's note"}">${esc(words.text)}</p>` : '')
      + (stats ? `<p class="card-stats">${stats}</p>` : '')
      + pickupHTML(v)
      + `<div class="hair${live.stale ? ' is-stale' : ''}${stopping ? ' is-stopping' : ''}" aria-hidden="true"><i style="width:${Math.round(progress * 100)}%"></i></div>`;
  }

  function waitingFace(v) {
    if (v.kind === 'decision') return decisionFace(v);
    const badges = badgesHTML(v) + askPill(v);
    return openBtn(v) + cornerHTML(v, v.updated, 'Waiting since')
      + `<div class="card-tools"><button type="button" class="icon-btn" data-act="menu" aria-haspopup="menu" aria-label="More for ${kid(v.id)}">${icon.more}</button></div>`
      + (v.ask ? `<p class="card-ask">${esc(v.ask)}</p>` : '')
      + (badges ? `<div class="card-meta"><span class="badges">${badges}</span></div>` : '');
  }

  function decisionFace(v) {
    const picking = store.ui.picking && store.ui.picking.id === v.id ? store.ui.picking.option : null;
    const q = v.question && v.question !== v.title ? `<p class="card-ask">${esc(v.question)}</p>` : '';
    const opts = (v.options || []).map((o) => {
      const rec = o.id === v.recommendation;
      const on = picking === o.id;
      return `<button type="button" class="opt${rec ? ' is-rec' : ''}${on ? ' is-on' : ''}" data-act="pick" data-opt="${esc(o.id)}"`
        + ` aria-pressed="${on}" title="${esc((rec ? 'Recommended. ' : '') + (o.consequence || ''))}">`
        + (rec ? '<span class="rec-dot" aria-hidden="true"></span>' : '')
        + `${esc(o.label)}${rec ? '<span class="sr-only"> (recommended)</span>' : ''}</button>`;
    }).join('');
    let confirm = '';
    // With the drawer open on this card the drawer holds the confirm step; the face only marks the pick.
    if (picking && store.ui.openId !== v.id) {
      const o = (v.options || []).find((x) => x.id === picking) || {};
      confirm = '<div class="confirm">'
        + (o.consequence ? `<p class="confirm-cons">${esc(o.consequence)}</p>` : '')
        + '<div class="confirm-row">'
        + `<input class="field-input confirm-note" data-act="note" name="note" type="text" maxlength="2000" placeholder="Note (optional)" aria-label="Note for the orchestrator">`
        + `<button type="button" class="btn is-primary" data-act="answer">Answer</button>`
        + `<button type="button" class="btn" data-act="cancel-pick">Cancel</button>`
        + '</div></div>';
    }
    return openBtn(v, ' (decision)') + cornerHTML(v, v.updated, 'Waiting since')
      + `<div class="card-tools"><button type="button" class="icon-btn" data-act="menu" aria-haspopup="menu" aria-label="More for ${kid(v.id)}">${icon.more}</button></div>`
      + q
      + `<div class="opts" role="group" aria-label="Answer">${opts}</div>`
      + confirm;
  }

  function doneFace(v) {
    const out = v.outcome || '';
    const mark = out === 'landed' ? icon.check : out === 'dropped' ? icon.dash : icon.check;
    let end = '';
    // Done keeps the agent as the record of who did the work (contract 1.2). A 28px row has no
    // room for it beside the title, so it rides in the tooltips; the drawer shows it in full.
    const by = v.kind === 'task' && v.agent && v.agent.model ? ' by ' + v.agent.model : '';
    if (v.kind === 'decision') {
      const opt = v.answer && (v.options || []).find((o) => o.id === v.answer.option);
      if (opt) end += `<span class="row-note" title="Answer">${esc(opt.label)}</span>`;
      if (v.answer && !v.answer.recorded_in) end += '<span class="row-note is-warn" title="The orchestrator has not recorded this decision yet">not recorded</span>';
    } else if (v.landed) {
      const short = v.landed.slice(0, 7);
      const url = commitURL(v.landed);
      end += url
        ? `<a class="sha" href="${esc(url)}" target="_blank" rel="noreferrer noopener" title="Landed ${esc(v.landed + by)}">${esc(short)}</a>`
        : `<button type="button" class="sha" data-act="copy-sha" title="Copy ${esc(v.landed)}${esc(by ? ', landed' + by : '')}">${esc(short)}</button>`;
    } else if (out === 'dropped') {
      end += `<span class="row-note" title="${esc('Dropped' + by)}">dropped</span>`;
    }
    end += costText(v);
    // The id sits beside the outcome mark, so the ids line up down the lane like a list and
    // stay clear of the short commit at the row's end.
    return `<span class="outcome is-${esc(out || 'landed')}" aria-label="${esc(out)}">${mark}</span>`
      + `<span class="row-id" aria-hidden="true">${kid(v.id)}</span>`
      + openBtn(v)
      + `<span class="row-end">${end}</span>`
      + (v.kind === 'task' ? `<button type="button" class="link-btn row-reopen" data-act="reopen" aria-label="Reopen ${kid(v.id)}">Reopen</button>` : '');
  }

  // Review: landed work waiting for a look. One muted line under the title: the short commit,
  // the VERIFY result, and how long ago it landed. A hover tool marks it reviewed.
  function reviewFace(v) {
    const vr = verifyOf(v);
    const bits = [];
    if (v.landed) bits.push(`<span class="sha-text" title="Landed ${esc(v.landed)}">${esc(v.landed.slice(0, 7))}</span>`);
    if (vr) {
      const ok = vr.status === 'pass';
      bits.push(`<span class="verify ${ok ? 'is-pass' : 'is-fail'}" title="${esc('VERIFY ' + vr.status + (vr.text ? ': ' + vr.text : ''))}"><span class="inline-ico">${ok ? icon.check : icon.cross}</span>${ok ? 'pass' : 'fail'}</span>`);
    }
    bits.push(`<span data-age="${esc(v.updated)}" title="Landed">${ago(v.updated)}</span>`);
    return openBtn(v, vr ? `, verify ${vr.status}` : '') + cornerHTML(v)
      + `<div class="card-tools"><button type="button" class="icon-btn" data-act="reviewed" aria-label="Mark ${kid(v.id)} reviewed" title="Looks good">${icon.check}</button></div>`
      + `<div class="review-meta">${bits.join('<span class="sep" aria-hidden="true">·</span>')}</div>`;
  }

  function commitURL(sha) {
    const tpl = store.server && store.server.commit_url;
    return tpl && tpl.includes('{sha}') ? tpl.replace('{sha}', encodeURIComponent(sha)) : '';
  }

  function face(v) {
    switch (v.lane) {
      case 'ready': return readyFace(v);
      case 'in_flight': return inFlightFace(v);
      case 'waiting_on_me': return waitingFace(v);
      case 'review': return reviewFace(v);
      default: return doneFace(v);
    }
  }

  function faceKey(v) {
    const pick = store.ui.picking && store.ui.picking.id === v.id ? store.ui.picking.option : '';
    const codex = store.orchestrator && store.orchestrator.client === 'codex' && store.orchestrator.connected;
    // The blocked badge shows its blocker's title, so a renamed blocker repaints this card too.
    const blockers = (v.blocked_by || []).map((w) => (store.cards.get(w) || {}).title || '').join('\u0001');
    return [v.rev, v.lane, JSON.stringify(v.badges), JSON.stringify(v.blocked_by), blockers, JSON.stringify(v.live), pick, store.ui.openId === v.id,
      store.ui.pickup.has(v.id) && codex, store.server && store.server.commit_url, JSON.stringify(gitOf(v))].join('|');
  }

  function paint(el, v) {
    const key = faceKey(v);
    if (el._key === key) return false;
    const prevNote = el.querySelector('.card-note')?.dataset.note;
    const active = el.contains(document.activeElement) ? document.activeElement : null;
    const restore = active && { act: active.dataset.act, opt: active.dataset.opt, value: active.value };
    el._key = key;
    el.dataset.lane = v.lane;
    el.className = 'card' + (v.lane === 'done' ? ' done-row' : '') + (v.kind === 'decision' ? ' is-decision' : '')
      + (DRAGGABLE.has(v.lane) ? ' is-draggable' : '') + (store.ui.openId === v.id ? ' is-open' : '')
      + ((v.badges || []).includes('draft') ? ' is-draft' : '')
      + (v.lane === 'in_flight' && v.live && v.live.stale ? ' is-stale' : '')
      + (v.lane === 'in_flight' && v.live && v.live.stop ? ' is-stopping' : '');
    el.innerHTML = face(v);
    const note = el.querySelector('.card-note');
    if (note && prevNote !== undefined && prevNote !== note.dataset.note && !reducedMotion()) note.classList.add('is-new');
    if (restore && restore.act) {
      const sel = `[data-act="${restore.act}"]` + (restore.opt ? `[data-opt="${restore.opt}"]` : '');
      const t = el.querySelector(sel);
      if (t) {
        if (restore.value !== undefined && 'value' in t) t.value = restore.value;
        t.focus({ preventScroll: true });
      }
    }
    return true;
  }

  /* ---------------------------------------------------------------- render */
  function schedule() {
    if (queued) return;
    queued = true;
    requestAnimationFrame(() => { queued = false; render(); });
  }

  function render() {
    if (drag && drag.started) { drag.pending = true; return; }
    const before = capture();
    const laneOf = new Map();
    let changed = false;
    for (const lane of LANES) {
      const L = lanes[lane];
      const ids = (store.lanes[lane] || []).filter((id) => store.cards.has(id));
      let prev = null;
      for (const id of ids) {
        laneOf.set(id, lane);
        const v = store.cards.get(id);
        let el = els.get(id);
        const fresh = !el;
        if (fresh) {
          el = h('li.card', { dataset: { id: String(id) } });
          els.set(id, el);
        }
        paint(el, v);
        const want = prev ? prev.nextSibling : L.body.firstChild;
        if (el !== want) { L.body.insertBefore(el, want); changed = true; }
        if (fresh) el._fresh = true;
        prev = el;
      }
      L.count.textContent = String(ids.length);
      L.empty.hidden = ids.length > 0 || (lane === 'done' && !store.ui.doneOpen) || (lane === 'ready' && !quick.hidden);
      L.section.classList.toggle('is-empty', ids.length === 0);
    }
    for (const [id, el] of els) {
      if (!laneOf.has(id)) { el.remove(); els.delete(id); changed = true; }
    }
    alignQuick();
    reviewAllBtn.hidden = !(store.lanes.review || []).length;
    const done = lanes.done;
    done.section.classList.toggle('is-collapsed', !store.ui.doneOpen);
    // Collapsed Done is a narrow rail on wide screens; the working lanes take its width.
    root.classList.toggle('has-done-rail', !store.ui.doneOpen);
    done.head.setAttribute('aria-expanded', String(!!store.ui.doneOpen));
    done.body.hidden = !store.ui.doneOpen;
    play(before);
    if (changed) emit('layout:changed', {});
  }

  /* ---------------------------------------------------------------- FLIP */
  function capture() {
    const m = new Map();
    if (reducedMotion()) return m;
    for (const [id, el] of els) {
      if (!el.isConnected) continue;
      const r = el.getBoundingClientRect();
      if (r.width) m.set(id, { r, lane: el.dataset.lane });
    }
    return m;
  }

  function play(before) {
    if (reducedMotion()) { for (const el of els.values()) el._fresh = false; return; }
    for (const [id, el] of els) {
      if (!el.isConnected || el.closest('[hidden]')) { el._fresh = false; continue; }
      const b = el.getBoundingClientRect();
      if (!b.width) continue;
      const a = before.get(id);
      if (el._fresh) {
        el._fresh = false;
        if (before.size) el.animate([{ opacity: 0, transform: 'translateY(-4px)' }, { opacity: 1, transform: 'none' }], { duration: 180, easing: 'ease-out' });
        continue;
      }
      if (!a) continue;
      const dx = a.r.left - b.left, dy = a.r.top - b.top;
      if (Math.abs(dx) < 1 && Math.abs(dy) < 1) continue;
      if (a.lane !== el.dataset.lane) flyAcross(el, a.r, b);
      else el.animate([{ transform: `translate(${dx}px, ${dy}px)` }, { transform: 'none' }], { duration: 200, easing: 'cubic-bezier(.2,.7,.2,1)' });
    }
  }

  // Lanes scroll on their own and clip, so a card changing lanes flies as a fixed clone.
  function flyAcross(el, from, to) {
    const ghost = el.cloneNode(true);
    ghost.classList.add('is-flying');
    ghost.removeAttribute('data-id');
    Object.assign(ghost.style, { left: to.left + 'px', top: to.top + 'px', width: to.width + 'px', height: to.height + 'px' });
    document.body.append(ghost);
    el.style.visibility = 'hidden';
    const anim = ghost.animate([
      { transform: `translate(${from.left - to.left}px, ${from.top - to.top}px)`, opacity: 0.85 },
      { transform: 'none', opacity: 1 },
    ], { duration: 220, easing: 'cubic-bezier(.2,.7,.2,1)' });
    const end = () => { ghost.remove(); el.style.visibility = ''; };
    anim.onfinish = end;
    anim.oncancel = end;
  }

  /* ---------------------------------------------------------------- clicks */
  root.addEventListener('click', (e) => {
    if (suppressClick) { suppressClick = false; e.stopPropagation(); e.preventDefault(); return; }
    const t = e.target.closest('[data-act]');
    if (!t || !root.contains(t)) return;
    const card = t.closest('.card');
    const id = card ? Number(card.dataset.id) : 0;
    const v = id ? store.cards.get(id) : null;
    switch (t.dataset.act) {
      case 'open': actions.open(id); break;
      // A blocked badge: open what the card waits on (open reveals it in its lane).
      case 'open-ref': actions.open(Number(t.dataset.ref)); break;
      case 'new': actions.quickAdd(); break;
      case 'toggle-done': store.ui.doneOpen = !store.ui.doneOpen; saveDone(store.ui.doneOpen); render(); emit('layout:changed', {}); break;
      case 'ready': actions.markReady(id); break;
      case 'menu': cardMenu(t, v); break;
      case 'stop': stopMenu(t, v, actions); break;
      case 'chat': actions.open(id, { focus: 'chat' }); break;
      case 'pick': store.ui.picking = { id, option: t.dataset.opt }; paint(card, v); card.querySelector('.confirm-note')?.focus(); emit('layout:changed', {}); break;
      case 'cancel-pick': store.ui.picking = null; paint(card, v); emit('layout:changed', {}); break;
      case 'answer': {
        const note = card.querySelector('.confirm-note')?.value || '';
        actions.answer(id, store.ui.picking.option, note);
        break;
      }
      case 'reopen': actions.reopen(id); break;
      case 'reviewed': actions.reviewed(id); break;
      case 'review-all': actions.reviewAll(); break;
      case 'copy-sha': actions.copy(v.landed, 'Copied ' + v.landed.slice(0, 7)); break;
      default: return;
    }
    e.stopPropagation();
  });

  root.addEventListener('keydown', (e) => {
    const t = e.target;
    if (t.classList && t.classList.contains('confirm-note')) {
      const card = t.closest('.card');
      if (e.key === 'Enter') { e.preventDefault(); card.querySelector('[data-act="answer"]').click(); }
      if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); card.querySelector('[data-act="cancel-pick"]').click(); }
      return;
    }
    // Keyboard reorder: Alt+Up and Alt+Down on a focused card in Ready or Waiting on me.
    if (e.altKey && (e.key === 'ArrowUp' || e.key === 'ArrowDown') && t.classList && t.classList.contains('card-open')) {
      const card = t.closest('.card');
      const lane = card.dataset.lane;
      if (!DRAGGABLE.has(lane)) return;
      e.preventDefault();
      const id = Number(card.dataset.id);
      const ids = store.lanes[lane].slice();
      const i = ids.indexOf(id);
      const j = e.key === 'ArrowUp' ? i - 1 : i + 1;
      if (i < 0 || j < 0 || j >= ids.length) return;
      ids.splice(i, 1);
      ids.splice(j, 0, id);
      const before = ids[j + 1] ?? null;
      actions.reorder(id, lane, ids, before, `Moved ${kid(id)} to position ${j + 1} of ${ids.length}`);
      requestAnimationFrame(() => els.get(id)?.querySelector('.card-open')?.focus({ preventScroll: false }));
    }
  });

  /* ---------------------------------------------------------------- Done open or collapsed */
  // Lanes have one fixed width (app.css --lane-w). Done opens as a full lane on its own when the
  // window has room for every lane and is a narrow rail otherwise. A click on Done's header
  // is the user's own choice and wins from then on, kept per browser; blocked storage only
  // means it lasts this visit.
  function savedDone() {
    try {
      const v = localStorage.getItem(DONE_KEY);
      return v === 'open' ? true : v === 'closed' ? false : null;
    } catch { return null; }
  }
  function saveDone(open) {
    try { localStorage.setItem(DONE_KEY, open ? 'open' : 'closed'); } catch { /* blocked storage */ }
  }
  function roomForDone() {
    if (window.innerWidth <= 760) return false;
    const cs = getComputedStyle(document.documentElement);
    const lane = parseFloat(cs.getPropertyValue('--lane-w')) || 288;
    const pad = parseFloat(cs.getPropertyValue('--board-px')) || 0;
    return document.documentElement.clientWidth >= LANES.length * lane + 2 * pad;
  }
  // Sets store.ui.doneOpen from the saved choice or the window; true when it changed.
  function autoDone() {
    const s = savedDone();
    const open = s === null ? roomForDone() : s;
    if (open === !!store.ui.doneOpen) return false;
    store.ui.doneOpen = open;
    return true;
  }
  autoDone();
  window.addEventListener('resize', () => {
    if (savedDone() === null && autoDone()) { render(); emit('layout:changed', {}); }
  });

  /* ---------------------------------------------------------------- quick add */
  // While the row is open, a long Ready list shows whole cards only: it is cut to the newest
  // cards that fit and scrolled to its end, so no clipped stub sits under the lane header. A
  // scroll the user made survives repaints until the cards change. The row sits outside the
  // scrolling list, so it also takes the list's scrollbar as extra margin to line up with it.
  let quickKey = '';
  function alignQuick() {
    const b = lanes.ready.body;
    if (quick.hidden) { b.style.maxHeight = ''; quickKey = ''; return; }
    const keep = b.scrollTop;
    b.style.maxHeight = '';
    const cards = [...b.children];
    let key = '';
    if (cards.length && b.scrollHeight > b.clientHeight + 1) {
      const cs = getComputedStyle(b);
      const gap = parseFloat(cs.rowGap) || 0;
      const tops = [];
      let y = 0;
      for (const c of cards) { tops.push(y); y += c.getBoundingClientRect().height + gap; }
      const total = y - gap + (parseFloat(cs.paddingBottom) || 0);
      let k = tops.findIndex((t) => total - t <= b.clientHeight);
      if (k < 0) k = cards.length - 1;
      b.style.maxHeight = Math.ceil(total - tops[k]) + 'px';
      key = `${cards.length}:${k}:${Math.round(total)}`;
      b.scrollTop = key === quickKey ? keep : tops[k];
    }
    quickKey = key;
    const card = cards[0];
    const edge = card ? lanes.ready.section.getBoundingClientRect().right - card.getBoundingClientRect().right : 0;
    quick.style.marginRight = edge > 0 ? edge + 'px' : '';
  }
  window.addEventListener('resize', alignQuick);
  // A title that wraps makes the row taller and leaves less room for the list.
  qaInput.addEventListener('input', alignQuick);

  function openQuickAdd() {
    if (quick.hidden) {
      quick.hidden = false;
      lanes.ready.section.classList.add('has-quick');
      addBtn.setAttribute('aria-expanded', 'true');
      lanes.ready.empty.hidden = true;
      fitQuick();
      // The list ends at its newest card, right above the row.
      alignQuick();
      if (root.scrollLeft > 0) root.scrollTo({ left: 0, behavior: reducedMotion() ? 'auto' : 'smooth' });
      emit('layout:changed', {});
    }
    qaInput.focus({ preventScroll: true });
  }

  function closeQuickAdd({ focus = true } = {}) {
    if (quick.hidden) return;
    qaInput.value = '';
    quick.hidden = true;
    lanes.ready.section.classList.remove('has-quick');
    addBtn.setAttribute('aria-expanded', 'false');
    render();
    if (focus) addBtn.focus({ preventScroll: true });
    emit('layout:changed', {});
  }

  // Enter adds and keeps focus here, so several cards go in one after another. The field clears
  // at once; a failed add puts the title back unless something new was typed meanwhile.
  function submitQuick() {
    const title = normLine(qaInput.value);
    if (!title) return;
    qaInput.value = '';
    fitQuick();
    actions.addCard(title).then((ok) => {
      if (!ok && !qaInput.value) { qaInput.value = title; fitQuick(); }
    });
  }

  qaInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter' && !e.isComposing) { e.preventDefault(); submitQuick(); }
    else if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); closeQuickAdd(); }
  });
  quick.addEventListener('submit', (e) => { e.preventDefault(); submitQuick(); });
  qaTalk.addEventListener('click', () => {
    const title = normLine(qaInput.value);
    closeQuickAdd({ focus: false });
    actions.newCard(title);
  });
  // Clicking away from an empty row closes it; a typed title stays until Esc.
  quick.addEventListener('focusout', (e) => {
    if (quick.contains(e.relatedTarget)) return;
    setTimeout(() => {
      if (!quick.hidden && !quick.contains(document.activeElement) && !qaInput.value.trim()) closeQuickAdd({ focus: false });
    }, 0);
  });

  function cardMenu(anchor, v) {
    if (!v) return;
    const items = [];
    if (v.kind === 'task' && v.lane !== 'done') items.push({ label: 'Waits on…', onSelect: () => actions.waitsOnPicker(anchor, v.id) });
    items.push({ label: 'Open', onSelect: () => actions.open(v.id) });
    items.push('-');
    items.push({ label: 'Delete', danger: true, keepOpen: true, onSelect: () => confirmDelete(anchor, v) });
    menu(anchor, items);
  }

  function confirmDelete(anchor, v) {
    const box = h('div.confirm-pop', null,
      h('p', null, `Delete ${kid(v.id)}?`),
      h('p.muted', null, v.lane === 'in_flight' ? 'The orchestrator will be told to stop its agent.' : 'The card file is removed. Git history keeps committed versions.'),
      h('div.confirm-row', null,
        h('button.btn.is-danger', { type: 'button', onclick: () => { closePopover(); actions.remove(v.id); } }, 'Delete'),
        h('button.btn', { type: 'button', onclick: () => closePopover() }, 'Cancel')));
    popover(anchor, box);
  }

  /* ---------------------------------------------------------------- drag reorder */
  root.addEventListener('pointerdown', (e) => {
    if (e.button !== 0 || e.pointerType === 'touch') return;
    const card = e.target.closest('.card.is-draggable');
    if (!card || !root.contains(card)) return;
    if (e.target.closest('button:not(.card-open), a, input, textarea, .confirm')) return;
    const id = Number(card.dataset.id);
    drag = { id, card, lane: card.dataset.lane, x0: e.clientX, y0: e.clientY, started: false, pointerId: e.pointerId };
    window.addEventListener('pointermove', onMove);
    window.addEventListener('pointerup', onUp);
    window.addEventListener('pointercancel', onCancel);
    window.addEventListener('keydown', onDragKey, true);
  });

  function startDrag(e) {
    const d = drag;
    const r = d.card.getBoundingClientRect();
    d.started = true;
    d.dx = e.clientX - r.left;
    d.dy = e.clientY - r.top;
    d.origNext = d.card.nextElementSibling;
    d.origIndex = store.lanes[d.lane].indexOf(d.id);
    d.ghost = d.card.cloneNode(true);
    d.ghost.classList.add('is-ghost');
    d.ghost.removeAttribute('data-id');
    Object.assign(d.ghost.style, { width: r.width + 'px', height: r.height + 'px', left: '0px', top: '0px' });
    document.body.append(d.ghost);
    d.card.classList.add('is-placeholder');
    document.documentElement.classList.add('is-dragging');
    d.body = lanes[d.lane].body;
    closePopover();
    moveGhost(e.clientX, e.clientY);
    emit('card:dragstart', { id: d.id });
  }

  function moveGhost(x, y) {
    const d = drag;
    d.ghost.style.transform = `translate(${x - d.dx}px, ${y - d.dy}px) rotate(${reducedMotion() ? 0 : 1}deg)`;
  }

  function onMove(e) {
    const d = drag;
    if (!d) return;
    if (!d.started) {
      if (Math.hypot(e.clientX - d.x0, e.clientY - d.y0) < 4) return;
      startDrag(e);
    }
    d.lastY = e.clientY;
    moveGhost(e.clientX, e.clientY);
    place(e.clientY);
    autoscroll();
  }

  function place(y) {
    const d = drag;
    const sibs = [...d.body.children].filter((c) => c !== d.card);
    let target = null;
    for (const s of sibs) {
      const r = s.getBoundingClientRect();
      if (y < r.top + r.height / 2) { target = s; break; }
    }
    if (target === d.card.nextElementSibling || (target === null && d.card === d.body.lastElementChild)) return;
    const before = capture();
    d.body.insertBefore(d.card, target);
    play(before);
  }

  function autoscroll() {
    const d = drag;
    if (d.raf) return;
    const step = () => {
      d.raf = 0;
      if (!drag || !drag.started) return;
      const r = d.body.getBoundingClientRect();
      const edge = 40;
      let v = 0;
      if (d.lastY < r.top + edge) v = -Math.ceil((r.top + edge - d.lastY) / 4);
      else if (d.lastY > r.bottom - edge) v = Math.ceil((d.lastY - (r.bottom - edge)) / 4);
      if (v) {
        d.body.scrollTop += v;
        place(d.lastY);
        d.raf = requestAnimationFrame(step);
      }
    };
    d.raf = requestAnimationFrame(step);
  }

  function finish(commit) {
    const d = drag;
    window.removeEventListener('pointermove', onMove);
    window.removeEventListener('pointerup', onUp);
    window.removeEventListener('pointercancel', onCancel);
    window.removeEventListener('keydown', onDragKey, true);
    if (!d.started) { drag = null; return; }
    suppressClick = true;
    setTimeout(() => { suppressClick = false; }, 0);
    if (d.raf) cancelAnimationFrame(d.raf);
    if (!commit) d.body.insertBefore(d.card, d.origNext && d.origNext.parentNode === d.body ? d.origNext : null);
    const ids = [...d.body.children].map((c) => Number(c.dataset.id)).filter((x) => store.cards.has(x));
    const to = d.card.getBoundingClientRect();
    const ghost = d.ghost;
    const settle = () => {
      ghost.remove();
      d.card.classList.remove('is-placeholder');
      document.documentElement.classList.remove('is-dragging');
    };
    if (reducedMotion()) settle();
    else {
      const anim = ghost.animate([
        { transform: ghost.style.transform },
        { transform: `translate(${to.left}px, ${to.top}px) rotate(0deg)` },
      ], { duration: 140, easing: 'ease-out' });
      anim.onfinish = settle;
      anim.oncancel = settle;
    }
    drag = null;
    emit('card:dragend', { id: d.id });
    const newIndex = ids.indexOf(d.id);
    if (commit && newIndex !== d.origIndex && newIndex >= 0) {
      const before = ids[newIndex + 1] ?? null;
      actions.reorder(d.id, d.lane, ids, before, null);
    }
    if (d.pending) schedule();
  }

  function onUp() { if (drag) finish(true); }
  function onCancel() { if (drag) finish(false); }
  function onDragKey(e) {
    if (e.key === 'Escape' && drag && drag.started) { e.preventDefault(); e.stopPropagation(); finish(false); }
  }

  /* ---------------------------------------------------------------- timers */
  function tick() {
    const now = Date.now();
    for (const el of root.querySelectorAll('[data-elapsed]')) {
      const t = elapsed(el.dataset.elapsed, now);
      if (el.textContent !== t) el.textContent = t;
    }
  }
  function tickAges() {
    const now = Date.now();
    for (const el of root.querySelectorAll('[data-age]')) {
      const t = ago(el.dataset.age, now);
      if (el.textContent !== t) el.textContent = t;
    }
  }
  setInterval(tick, 1000);
  setInterval(tickAges, 30000);

  /* ---------------------------------------------------------------- cats adapter reads */
  function visibleCards() {
    const out = [];
    for (const lane of LANES) {
      const L = lanes[lane];
      if (L.body.hidden) continue;
      const lr = L.body.getBoundingClientRect();
      for (const el of L.body.children) {
        if (el.classList.contains('is-placeholder')) continue;
        const r = el.getBoundingClientRect();
        if (!r.width || r.top < lr.top - 1 || r.top > lr.bottom - 12) continue;
        out.push({ id: Number(el.dataset.id), lane, el, rect: r });
      }
    }
    return out;
  }
  function laneRects() {
    return LANES.map((lane) => ({ lane, rect: lanes[lane].section.getBoundingClientRect() }));
  }
  function avoidRects() {
    const out = [];
    // The lane head's text and controls, not its whole row, so the gap above a lane's top card
    // stays free for a cat to perch.
    // The Status column (app.js) is no place for a cat: its whole box is avoided.
    for (const el of root.querySelectorAll('button:not(.card-open), a, .chip, .badge, .lane-glyph, .lane-title, .lane-count, .card-pickup, .quick-add, .now')) {
      const r = el.getBoundingClientRect();
      if (r.width) out.push(r);
    }
    for (const el of lanes.waiting_on_me.body.children) out.push(el.getBoundingClientRect());
    // An empty lane's hint text stays readable.
    for (const lane of LANES) {
      const e = lanes[lane].empty;
      if (!e.hidden) { const r = e.getBoundingClientRect(); if (r.width) out.push(r); }
    }
    return out;
  }

  let lastOpen = null;
  function setOpen(id) {
    for (const [cid, el] of els) el.classList.toggle('is-open', cid === id);
    // A decision's face hides its confirm step while the drawer shows it, so repaint both ends.
    for (const cid of new Set([lastOpen, id])) {
      const el = cid && els.get(cid), v = cid && store.cards.get(cid);
      if (el && v) paint(el, v);
    }
    lastOpen = id;
  }

  function reveal(id) {
    const el = els.get(id);
    if (!el) return;
    const behavior = reducedMotion() ? 'auto' : 'smooth';
    // Vertically within its lane.
    const body = el.closest('.lane-body');
    if (body) {
      const r = el.getBoundingClientRect(), b = body.getBoundingClientRect();
      if (r.top < b.top) body.scrollBy({ top: r.top - b.top - 8, behavior });
      else if (r.bottom > b.bottom) body.scrollBy({ top: r.bottom - b.bottom + 8, behavior });
    }
    // Horizontally only when the lane sits under the open drawer or off the left edge, and then
    // to a lane boundary so no lane is left cut in half. offsetWidth ignores the drawer's
    // slide-in transform.
    const lane = el.closest('.lane');
    if (!lane) return;
    const drawer = document.getElementById('drawer');
    const vw = document.documentElement.clientWidth;
    const limit = (drawer && !drawer.hidden ? vw - drawer.offsetWidth : vw) - 16;
    const box = root.getBoundingClientRect();
    const toContent = (x) => x - box.left + root.scrollLeft;
    const l = lane.getBoundingClientRect();
    const laneL = toContent(l.left), laneR = toContent(l.right);
    const room = limit - box.left;
    const cur = root.scrollLeft;
    if (laneR - cur <= room && laneL - cur >= 0) return;
    const starts = [...root.querySelectorAll('.lane')].map((x) => Math.max(0, toContent(x.getBoundingClientRect().left) - 16));
    const target = starts.find((s) => laneR - s <= room && laneL - s >= 0);
    root.scrollTo({ left: target ?? Math.max(0, laneR - room), behavior });
  }

  // The card agent thinks a draft is ready (card.updated cause suggest): after the repaint that
  // turns "Mark ready" blue, draw the eye to it once. Never repeats, so it is no constant motion.
  function nudge(id) {
    requestAnimationFrame(() => requestAnimationFrame(() => {
      const btn = els.get(id)?.querySelector('[data-act="ready"].is-suggested');
      if (!btn || reducedMotion()) return;
      btn.animate([
        { boxShadow: '0 0 0 0 var(--accent-soft)', backgroundColor: 'transparent' },
        { boxShadow: '0 0 0 4px var(--accent-soft)', backgroundColor: 'var(--accent-soft)' },
        { boxShadow: '0 0 0 0 var(--accent-soft)', backgroundColor: 'transparent' },
      ], { duration: 900, iterations: 2, easing: 'ease-in-out' });
    }));
  }

  return {
    render, schedule, setOpen, reveal, nudge, visibleCards, laneRects, avoidRects, openQuickAdd, closeQuickAdd,
    get quickOpen() { return !quick.hidden; },
    el: (id) => els.get(id),
    laneEl: (lane) => lanes[lane].section,
    repaint(id) { const el = els.get(id), v = store.cards.get(id); if (el && v) { el._key = null; paint(el, v); } },
    get dragging() { return !!(drag && drag.started); },
  };
}

export function stopMenu(anchor, v, actions) {
  if (!v) return;
  menu(anchor, [
    { label: 'Stop and put back in Ready', onSelect: () => actions.stop(v.id, 'requeue') },
    { label: 'Stop and drop', danger: true, onSelect: () => actions.stop(v.id, 'drop') },
  ]);
}
