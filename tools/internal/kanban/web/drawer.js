// drawer.js: card detail in a right drawer. Fields on the left autosave as stale-checked edits
// (contract 3.2); the chat on the right talks to the card agent, or to the orchestrator for an
// In flight card. Below the fields, what the card's agents did (the hooks' activity log); on a
// landed card, the agent's report and the files its landing changed, each one readable.

import { h, icon, kid, LANE_NAMES, autosize, normLine, normList, normConstraints, same, toast, markdown, clock, elapsed, fullTime, menu, popover, closePopover, reducedMotion, doingText, fmtTokens } from './ui.js';
import { api } from './api.js';
import { stopMenu } from './board.js';

const NULLABLE = new Set(['ask', 'branch', 'recommendation']);
const LIST = new Set(['done_when', 'scope', 'start_here']);
const START_HERE_MAX = 6;
// Think harder sends this as the user's turn, on the orchestrator's model.
const THINK_TEXT = 'Think harder about this.';
const MOD = /Mac|iPhone|iPad/.test(navigator.platform || '') ? 'Cmd' : 'Ctrl';

// A start-here pointer, "src/cli.js:42 parseArgs(): add the --version case here", reads best
// with its path (and a symbol right after it) in mono and the instruction as plain text.
function pointerParts(text) {
  const s = String(text || '');
  const m = /^\S+/.exec(s);
  if (!m || !/[/\\]|\.[A-Za-z0-9]{1,8}(?::\d+(?:-\d+)?)?:?$|:\d+:?$/.test(m[0])) return ['', s];
  let head = m[0];
  const sym = /^\s+[A-Za-z_$][\w$.#]*(?:\(\))?(?=:(?:\s|$))/.exec(s.slice(head.length));
  if (sym) head += sym[0];
  return [head, s.slice(head.length)];
}
const pointerView = (text) => {
  const [head, rest] = pointerParts(text);
  return [head ? h('code.ptr', null, head) : null, rest];
};

function normFor(key, v) {
  if (key === 'constraints') return normConstraints(v);
  if (LIST.has(key)) return normList(v);
  return normLine(v);
}
// Compare as the server would: nullable fields treat null and "" alike.
const cmp = (key, v) => (NULLABLE.has(key) ? (v ?? '') : v ?? (key === 'constraints' || LIST.has(key) ? [] : ''));
const eq = (key, a, b) => same(cmp(key, a), cmp(key, b));
// Done and Review cards are read-only: Review holds landed work waiting for a look.
const readOnly = (v) => v.lane === 'done' || v.lane === 'review';
// Review still takes chat: the card agent answers questions about what landed and drafts a Send
// back note. Done takes none.
const chatOff = (v) => v.lane === 'done';
const STATUS_NAME = { A: 'added', M: 'modified', D: 'deleted', R: 'renamed' };
const isDoc = (path) => /\.(md|markdown)$/i.test(path || '');
// A path reads as its folder, quiet, then its name.
const pathView = (p) => {
  const i = String(p).lastIndexOf('/');
  return i < 0 ? [p] : [h('span.file-dir', null, p.slice(0, i + 1)), p.slice(i + 1)];
};
// Lines of activity shown before "Show earlier": fewer while the agent works, so the card's own
// fields stay in reach under them.
const ACT_SHOWN = 40;
const ACT_SHOWN_LIVE = 15;
const DIFF_MAX = 4000;

export function createDrawer({ el, store, actions, emit }) {
  let id = null;
  let shape = '';                 // lane|kind the fields were built for
  const F = new Map();            // key -> field controller for the open card
  const states = new Map();       // card id -> Map(key -> field state); survives close and reopen
  const busy = new Set();
  const again = new Set();
  const timers = new Map();
  const staleTries = new Map();
  const touchedCards = new Set();
  let chat = { msgs: [], notes: [], state: 'idle', error: '', session: null };
  let sending = false;
  let saveFade = 0;
  // The lane the chat was last drawn for, so a card that moves lanes while open redraws it.
  let chatLane = { card: null, lane: '' };
  // Kept for the open card across rebuilds (the read-only view rebuilds on every update): what
  // its agents did, what its landing changed, and a changed file open in the left pane.
  let acts = null;
  let changes = null;
  let viewer = null;
  function resetExtras(cardId) {
    if (acts) clearTimeout(acts.timer);
    acts = { card: cardId, items: null, loading: false, timer: 0, earlier: false, open: false, reportOpen: false };
    changes = { card: null, data: null, error: '', loading: false };
    viewer = null;
  }
  resetExtras(null);

  /* ---------------------------------------------------------------- skeleton */
  const idEl = h('span.dr-id', { id: 'dr-id' });
  const laneEl = h('span.dr-lane');
  const badgesEl = h('span.badges');
  const saveEl = h('span.dr-save', { 'aria-live': 'polite' });
  const actsEl = h('div.dr-acts');
  const closeBtn = h('button.icon-btn', { type: 'button', 'aria-label': 'Close', title: 'Close (Esc)', html: icon.close, onclick: () => close() });
  const agentEl = h('span.dr-agent');
  // The card's title in the header, shown once the big title scrolls out of view (is-titled).
  const ttlEl = h('span.dr-title', { id: 'dr-ttl' });
  const head = h('div.dr-head', null, idEl, ttlEl, laneEl, badgesEl, agentEl, h('span.dr-spacer'), saveEl, actsEl, closeBtn);
  const fieldsEl = h('div.dr-fields');
  const chatTitle = h('span.chat-title');
  const chatSub = h('span.chat-sub');
  const logEl = h('div.chat-log', { role: 'log', 'aria-live': 'polite', 'aria-label': 'Chat' });
  const ta = h('textarea.composer-input', { rows: 1, name: 'message', 'aria-label': 'Message' });
  const sendBtn = h('button.send-btn', { type: 'submit', 'aria-label': 'Send', title: 'Send (Enter)', html: icon.send });
  const form = h('form.composer', null, ta, sendBtn);
  const hintEl = h('p.chat-hint', { hidden: true });
  const chatEl = h('section.dr-chat', { 'aria-label': 'Chat' }, h('div.chat-head', null, chatTitle, chatSub), logEl, h('div.composer-wrap', null, form, hintEl));
  const bodyEl = h('div.dr-body', null, fieldsEl, chatEl);
  el.setAttribute('aria-labelledby', 'dr-id dr-ttl');
  el.tabIndex = -1;
  el.append(head, bodyEl);
  // Watches whichever big title the fields were built with. Whatever scrolls (the fields column
  // on desktop, the whole body on phones) clips it, so a viewport observer sees it leave.
  const titleWatch = typeof IntersectionObserver === 'function' ? new IntersectionObserver((entries) => {
    for (const e of entries) el.classList.toggle('is-titled', !el.hidden && e.intersectionRatio < 0.5);
  }, { threshold: [0, 0.5, 1] }) : null;
  function watchTitle() {
    el.classList.remove('is-titled');
    if (!titleWatch) return;
    titleWatch.disconnect();
    const t = fieldsEl.querySelector('[data-key="title"], .ro-title');
    if (t) titleWatch.observe(t);
  }
  const fitComposer = autosize(ta);
  // The header chip's elapsed time ticks like the card faces.
  setInterval(() => { for (const t of head.querySelectorAll("[data-elapsed]")) t.textContent = elapsed(t.dataset.elapsed); }, 1000);

  // Ctrl+Enter (Cmd+Enter on a Mac) sends this one message on the orchestrator's model.
  ta.addEventListener('keydown', (e) => {
    if (e.key !== 'Enter' || e.shiftKey || e.isComposing) return;
    e.preventDefault();
    if ((e.ctrlKey || e.metaKey) && canThink(store.cards.get(id))) send(ta.value, { harder: true });
    else form.requestSubmit();
  });
  ta.addEventListener('input', () => { sendBtn.disabled = !ta.value.trim() || sending; });
  form.addEventListener('submit', (e) => { e.preventDefault(); send(ta.value); });

  /* ---------------------------------------------------------------- open, close */
  function open(cardId, { focus } = {}) {
    const v = store.cards.get(cardId);
    if (!v) return;
    const switching = id !== cardId;
    if (switching && id !== null) {
      saveNow(id);
      emit('card:closed', { id });
    }
    id = cardId;
    store.ui.openId = id;
    if (switching) {
      shape = '';
      clearTimeout(saveFade);
      saveEl.textContent = '';
      saveEl.classList.remove('is-warn');
      chat = { msgs: [], notes: [], state: 'idle', error: '', session: null };
      chatLane = { card: cardId, lane: v.lane };
      ta.value = '';
      fitComposer();
      logEl.replaceChildren();
      resetExtras(cardId);
      if (v.kind === 'task') loadActivity(cardId);
    }
    render(v);
    const wasHidden = el.hidden;
    el.hidden = false;
    document.documentElement.classList.add('has-drawer');
    fitComposer();
    for (const t of fieldsEl.querySelectorAll('textarea')) if (t.fit) t.fit();
    if (wasHidden) requestAnimationFrame(() => el.classList.add('is-open'));
    if (switching) loadChat(cardId);
    if (focus === 'chat' && !ta.disabled) setTimeout(() => ta.focus(), wasHidden ? 60 : 0);
    else if (focus === 'goal') setTimeout(() => fieldsEl.querySelector('[data-key="goal"] .field-input')?.focus(), 60);
    else if (wasHidden) setTimeout(() => el.focus({ preventScroll: true }), 60);
    if (switching) emit('card:opened', { id });
    emit('layout:changed', {});
  }

  function close({ restoreFocus = true } = {}) {
    if (id === null) return;
    const closing = id;
    saveNow(closing);
    el.classList.remove('is-open');
    el.hidden = true;
    document.documentElement.classList.remove('has-drawer');
    id = null;
    store.ui.openId = null;
    emit('card:closed', { id: closing });
    emit('layout:changed', {});
    actions.closed(closing, touchedCards.has(closing) || hasDirty(closing), restoreFocus);
  }

  /* ---------------------------------------------------------------- render */
  function render(v) {
    idEl.textContent = kid(v.id);
    ttlEl.textContent = v.title;
    laneEl.textContent = LANE_NAMES[v.lane] || v.lane;
    badgesEl.innerHTML = (v.badges || []).map((b) => `<span class="badge is-${b}">${b}</span>`).join('');
    renderAgentChip(v);
    renderActs(v);
    const nextShape = v.lane + '|' + v.kind + '|' + (v.answer ? 'a' : '') + '|' + (readOnly(v) ? 'ro' : 'rw');
    if (nextShape !== shape) { shape = nextShape; build(v); watchTitle(); } else refresh(v);
    renderComposer(v);
    // A card that moved lanes while open (In flight to Review) gets the chat its new lane
    // takes: its empty text, its addressee, its composer.
    if (chatLane.card === v.id && chatLane.lane !== v.lane) {
      chatLane = { card: v.id, lane: v.lane };
      renderChat();
    }
  }

  // In flight: the agent's model and elapsed time ride in the header line beside the phase
  // badge, so the task title can lead the panel.
  function renderAgentChip(v) {
    const a = v.agent || {};
    const live = v.live || {};
    if (v.lane !== 'in_flight' || !a.model) { agentEl.replaceChildren(); return; }
    agentEl.replaceChildren(h('span.chip', { class: live.stale ? 'is-stale' : null, title: [a.label, a.client].filter(Boolean).join(' · ') },
      h('span.live-dot', { 'aria-hidden': 'true' }), a.model,
      a.started ? [h('span.sep', null, '·'), h('span.t', { dataset: { elapsed: a.started } }, elapsed(a.started))] : null,
      live.stale ? [h('span.sep', null, '·'), h('span.chip-phase.is-stale', null, 'stale')] : null));
  }

  function renderActs(v) {
    // Every update rebuilds these buttons; one that had focus keeps it.
    const had = [...actsEl.children].indexOf(document.activeElement);
    queueMicrotask(() => { if (had >= 0 && !el.contains(document.activeElement)) actsEl.children[had]?.focus({ preventScroll: true }); });
    actsEl.replaceChildren();
    const draft = (v.badges || []).includes('draft');
    if (v.lane === 'ready' && draft) {
      const sug = v.live && v.live.suggest_ready;
      actsEl.append(h('button.btn', { type: 'button', class: sug ? 'is-primary' : null, title: sug ? 'The card agent thinks this is ready' : null, onclick: () => actions.markReady(v.id) }, 'Mark ready'));
    }
    if (v.lane === 'in_flight') {
      const stopping = v.live && v.live.stop;
      const b = h('button.btn', { type: 'button', disabled: stopping ? true : null, 'aria-haspopup': 'menu' }, h('span.btn-ico', { html: icon.stop }), stopping ? 'Stopping' : 'Stop');
      b.addEventListener('click', () => stopMenu(b, store.cards.get(v.id), actions));
      actsEl.append(b);
    }
    if (v.lane === 'review') {
      // Looks good moves it to Done; Send back opens a short note and makes a new Ready card.
      actsEl.append(
        h('button.btn.is-primary', { type: 'button', title: 'Mark reviewed and move to Done', onclick: () => actions.reviewed(v.id) }, h('span.btn-ico', { html: icon.check }), 'Looks good'),
        sendBackButton(v));
      return;
    }
    if (v.lane === 'done') {
      if (v.kind === 'task') actsEl.append(h('button.btn', { type: 'button', onclick: () => actions.reopen(v.id) }, h('span.btn-ico', { html: icon.reopen }), 'Reopen'));
      return;
    }
    const more = h('button.icon-btn', { type: 'button', 'aria-haspopup': 'menu', 'aria-label': 'More', html: icon.more });
    more.addEventListener('click', () => {
      const cur = store.cards.get(v.id);
      const items = [];
      if (cur.lane === 'in_flight') items.push({ label: 'Edit branch', onSelect: editBranch });
      if (cur.kind === 'task') items.push({ label: 'Waits on…', onSelect: () => actions.waitsOnPicker(more, cur.id) });
      items.push({ label: 'Delete', danger: true, onSelect: () => actions.confirmRemove(more, cur) });
      menu(more, items);
    });
    actsEl.append(more);
  }

  // Build the field controllers for the card's lane and kind.
  function build(v) {
    F.clear();
    branchEd = null;
    fieldsEl.replaceChildren();
    const ro = readOnly(v);
    if (v.kind === 'decision') return buildDecision(v, ro);
    if (ro) return buildReadOnly(v);
    // The title leads the panel: no visible label, the largest text in the drawer.
    add(textField('title', 'Title', v, { big: true, max: 200, hideLabel: true, placeholder: 'Card title' }));
    // In flight: the run status sits right under the title instead of a table at the bottom,
    // and what the agent is doing right under that.
    const live = v.lane === 'in_flight';
    if (live) fieldsEl.append(runStrip(v), reportBlock(v), activityBlock(v));
    if (v.reopened_from) fieldsEl.append(h('p.dr-note', null, `Reopened from ${kid(v.reopened_from)}`));
    if (v.lane === 'waiting_on_me') {
      add(textField('ask', 'Waiting on you for', v, { placeholder: 'What the orchestrator needs from you' }));
      fieldsEl.append(replyBlock(v));
    } else if (v.reply) fieldsEl.append(answeredBlock(v));
    add(textField('why', 'Why', v, { placeholder: 'One line on why this matters' }));
    add(textField('goal', 'Goal', v, { placeholder: 'What is true when this is done' }));
    add(listField('done_when', 'Done when', v, { placeholder: 'A check that proves it', addLabel: 'Add check' }));
    add(constraintsField(v));
    add(listField('scope', 'Scope', v, { mono: true, placeholder: 'path/or/area', addLabel: 'Add path' }));
    add(listField('start_here', 'Start here', v, { pointer: true, max: START_HERE_MAX, placeholder: 'file:line and what to do there', addLabel: 'Add a starting point' }));
    fieldsEl.append(waitsBlock(v));
    // Empty optional lists collapse into one quiet row of adders; a list with items gets its
    // labeled block (syncOptional keeps the two in step).
    fieldsEl.append(adderRow(v));
    // Outside In flight the branch stays an editable field in a small label:value grid; In flight
    // shows it read-only in the run strip under the title, editable from the More menu.
    const props = h('div.props');
    if (v.lane !== 'in_flight' && (v.lane !== 'ready' || v.branch)) add(lineField('branch', 'Branch', v, { placeholder: 'none', spellcheck: false }), props);
    if (props.children.length) fieldsEl.append(props);
    // Elsewhere (a card sent back to Ready, or waiting on you) what an earlier agent did is
    // history: its report and a folded log at the end.
    if (!live) fieldsEl.append(reportBlock(v), activityBlock(v));
    syncOptional();
  }

  let adders = null;
  let addersRow = null;
  function adderRow(v) {
    const mk = (key, label, onClick) => {
      const b = h('button.adder', { type: 'button', dataset: { for: key } }, h('span', { html: icon.plus }), label);
      b.addEventListener('click', onClick);
      return b;
    };
    adders = {
      done_when: mk('done_when', 'Check', () => F.get('done_when').addItem()),
      constraints: mk('constraints', 'Constraint', () => F.get('constraints').addItem()),
      scope: mk('scope', 'Scope', () => F.get('scope').addItem()),
      start_here: mk('start_here', 'Start here', () => F.get('start_here').addItem()),
      waits: mk('waits', 'Waits on', (e) => actions.waitsOnPicker(e.currentTarget, v.id)),
    };
    addersRow = h('div.adders', { role: 'group', 'aria-label': 'Add details' }, Object.values(adders));
    return addersRow;
  }

  // A list field shows when it has items (or an unresolved conflict); otherwise its adder does.
  function syncOptional() {
    if (!adders || !addersRow || !addersRow.isConnected) return;
    let any = false;
    for (const key of ['done_when', 'constraints', 'scope', 'start_here']) {
      const f = F.get(key);
      if (!f) continue;
      const has = f.count() > 0 || !!stateOf(id, key).conflict;
      f.root.hidden = !has;
      adders[key].hidden = has;
      if (!has) any = true;
    }
    const w = fieldsEl.querySelector('.waits-block');
    const hasW = !!(w && w.querySelector('.ref-list'));
    if (w) w.hidden = !hasW;
    adders.waits.hidden = hasW;
    if (!hasW) any = true;
    addersRow.hidden = !any;
  }

  function add(f, parent = fieldsEl) {
    F.set(f.key, f);
    parent.append(f.root);
    const st = stateOf(id, f.key);
    if (st.base === undefined || (!st.dirty && !st.conflict)) {
      st.base = f.server(store.cards.get(id));
      st.value = st.base;
      f.write(st.base);
    } else {
      f.write(st.value);
      if (st.conflict) f.paintConflict();
    }
  }

  function refresh(v) {
    if (readOnly(v) || (v.kind === 'decision' && v.answer)) { build(v); watchTitle(); return; }
    for (const [key, f] of F) {
      const st = stateOf(v.id, key);
      const cur = f.server(v);
      if (st.dirty || st.conflict) {
        const ours = normFor(key, st.value);
        const mine = st.inflight !== undefined && eq(key, cur, st.inflight);
        if (!st.conflict && !eq(key, cur, st.base) && !mine && !eq(key, cur, ours)) {
          st.conflict = { theirs: cur };
          f.paintConflict();
        }
      } else if (!eq(key, cur, st.base)) {
        st.base = cur;
        st.value = cur;
        f.write(cur);
        f.flash();
      }
    }
    syncRun(v);
    const waits = fieldsEl.querySelector('.waits-block');
    if (waits) waits.replaceWith(waitsBlock(v));
    const dec = fieldsEl.querySelector('.dec-options');
    if (dec) dec.replaceWith(decisionOptions(v));
    // The reply block keeps what the user is typing; it rebuilds only when the question's options
    // change under it.
    const rep = fieldsEl.querySelector('.reply-block');
    if (rep && rep.dataset.opts !== optsKey(v)) {
      const typed = rep.querySelector('.reply-note');
      const next = replyBlock(v, typed ? typed.value : '');
      const had = typed && document.activeElement === typed;
      rep.replaceWith(next);
      if (had) next.querySelector('.reply-note').focus();
    }
    syncOptional();
  }

  /* ---------------------------------------------------------------- field state */
  function stateOf(cardId, key) {
    let m = states.get(cardId);
    if (!m) { m = new Map(); states.set(cardId, m); }
    let st = m.get(key);
    if (!st) { st = { base: undefined, value: undefined, dirty: false, conflict: null, inflight: undefined, error: '' }; m.set(key, st); }
    return st;
  }
  function hasDirty(cardId) {
    const m = states.get(cardId);
    return !!m && [...m.values()].some((s) => s.dirty || s.conflict);
  }

  function changed(key) {
    const f = F.get(key);
    if (f && f.count) queueMicrotask(syncOptional);
    const st = stateOf(id, key);
    st.value = f.read();
    st.dirty = !eq(key, normFor(key, st.value), st.base);
    if (st.error) { st.error = ''; f.paintError(''); }
    scheduleSave(id, 800);
  }

  function scheduleSave(cardId, ms) {
    clearTimeout(timers.get(cardId));
    timers.set(cardId, setTimeout(() => save(cardId), ms));
  }
  function saveNow(cardId) {
    clearTimeout(timers.get(cardId));
    save(cardId);
  }

  async function save(cardId) {
    if (busy.has(cardId)) { again.add(cardId); return; }
    const m = states.get(cardId);
    if (!m) return;
    const set = {}, base = {};
    for (const [key, st] of m) {
      if (!st.dirty || st.conflict || st.error) continue;
      set[key] = normFor(key, st.value);
      base[key] = st.base ?? (NULLABLE.has(key) ? null : st.base);
    }
    const keys = Object.keys(set);
    if (!keys.length) return;
    busy.add(cardId);
    for (const k of keys) m.get(k).inflight = set[k];
    status(cardId, 'Saving…');
    try {
      const view = await api.patch(cardId, set, base);
      for (const k of keys) {
        const st = m.get(k);
        st.inflight = undefined;
        st.base = view[k];
        st.dirty = !eq(k, normFor(k, st.value), view[k]);
      }
      staleTries.delete(cardId);
      touchedCards.add(cardId);
      actions.upsert(view);
      status(cardId, 'Saved', true);
    } catch (err) {
      for (const k of keys) m.get(k).inflight = undefined;
      if (err.code === 'stale' && err.card) {
        let conflicts = 0;
        for (const k of keys) {
          const st = m.get(k);
          const cur = err.card[k];
          if (eq(k, cur, base[k])) continue;
          if (eq(k, cur, set[k])) { st.base = cur; st.dirty = !eq(k, normFor(k, st.value), cur); continue; }
          st.conflict = { theirs: cur };
          conflicts++;
        }
        actions.upsert(err.card);
        if (cardId === id) for (const k of keys) if (m.get(k).conflict) F.get(k)?.paintConflict();
        status(cardId, conflicts ? 'Changed elsewhere' : 'Saving…');
        const tries = (staleTries.get(cardId) || 0) + 1;
        staleTries.set(cardId, tries);
        if (!conflicts && tries < 3) again.add(cardId);
      } else if (err.code === 'invalid' || err.code === 'bad_request') {
        for (const k of keys) m.get(k).error = err.message;
        if (cardId === id) for (const k of keys) F.get(k)?.paintError(err.message);
        status(cardId, 'Not saved');
      } else {
        status(cardId, 'Not saved');
        toast(err.message, { kind: 'error' });
      }
    } finally {
      busy.delete(cardId);
      if (again.has(cardId)) { again.delete(cardId); scheduleSave(cardId, 50); }
    }
  }

  function status(cardId, text, fade) {
    if (cardId !== id) return;
    saveEl.textContent = text;
    saveEl.classList.toggle('is-warn', text === 'Changed elsewhere' || text === 'Not saved');
    clearTimeout(saveFade);
    if (fade) saveFade = setTimeout(() => { saveEl.textContent = ''; }, 1600);
  }

  function resolve(key, choice) {
    const st = stateOf(id, key);
    const f = F.get(key);
    if (!st.conflict) return;
    const theirs = st.conflict.theirs;
    st.conflict = null;
    st.base = theirs;
    if (choice === 'theirs') {
      st.value = theirs;
      st.dirty = false;
      f.write(theirs);
    } else {
      st.dirty = !eq(key, normFor(key, st.value), theirs);
      scheduleSave(id, 0);
    }
    f.paintConflict();
    status(id, '');
    // A settled branch conflict puts the run strip's read-only branch line back (once a kept
    // value saves), and focus leaves the buttons that just went for the More button.
    if (key === 'branch' && branchEd) {
      if (!el.contains(document.activeElement)) actsEl.querySelector('[aria-label="More"]')?.focus();
      syncRun(store.cards.get(id));
    }
  }

  /* ---------------------------------------------------------------- field builders */
  function shell(key, label, control, { forId, hideLabel, action } = {}) {
    const conflict = h('div.conflict', { hidden: true, role: 'alert' });
    const error = h('p.field-error', { hidden: true });
    const labelEl = h(forId ? 'label.field-label' : 'span.field-label', { for: forId || null, class: hideLabel ? 'sr-only' : null }, label);
    // List fields carry their add action as a small + beside the label.
    const head = action ? h('div.field-head', null, labelEl, action) : labelEl;
    const root = h('div.field', { dataset: { key } }, head, control, conflict, error);
    return { root, conflict, error };
  }

  const addIcon = (label) => h('button.icon-btn.field-add', { type: 'button', 'aria-label': label, title: label, html: icon.plus });
  const emptyNote = () => h('p.field-empty', null, 'None');

  function controller(key, parts, { read, write, server }) {
    const f = {
      key,
      root: parts.root,
      read,
      write,
      server: server || ((v) => v[key]),
      flash() {
        if (reducedMotion()) return;
        parts.root.classList.remove('is-filled');
        void parts.root.offsetWidth;
        parts.root.classList.add('is-filled');
      },
      paintError(msg) { parts.error.hidden = !msg; parts.error.textContent = msg || ''; },
      paintConflict() {
        const st = stateOf(id, key);
        parts.root.classList.toggle('has-conflict', !!st.conflict);
        if (!st.conflict) { parts.conflict.hidden = true; parts.conflict.replaceChildren(); return; }
        const t = st.conflict.theirs;
        const shown = Array.isArray(t) ? (t.length ? t.map((x) => (typeof x === 'object' ? x.text : x)).join(' · ') : 'empty') : (t || 'empty');
        parts.conflict.hidden = false;
        parts.conflict.replaceChildren(
          h('p.conflict-text', null, h('strong', null, 'Changed while you were editing. '), 'Now: ', h('span.conflict-theirs', null, '“' + shown + '”')),
          h('div.conflict-acts', null,
            h('button.btn.is-small', { type: 'button', onclick: () => resolve(key, 'mine') }, 'Keep mine'),
            h('button.btn.is-small', { type: 'button', onclick: () => resolve(key, 'theirs') }, 'Use theirs')));
      },
    };
    return f;
  }

  function lineField(key, label, v, { big, mono, max = 2000, placeholder, spellcheck, hideLabel } = {}) {
    const fid = 'f-' + key;
    const input = h('input.field-input', { id: fid, type: 'text', maxlength: max, placeholder, class: [big ? 'is-big' : '', mono ? 'is-mono' : ''].join(' ').trim() || null, autocomplete: 'off', spellcheck: mono || spellcheck === false ? 'false' : null });
    const parts = shell(key, label, input, { forId: fid, hideLabel });
    input.addEventListener('input', () => changed(key));
    input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); input.blur(); } });
    input.addEventListener('blur', () => { if (stateOf(id, key).dirty) scheduleSave(id, 0); });
    return controller(key, parts, { read: () => input.value, write: (x) => { input.value = x ?? ''; } });
  }

  function textField(key, label, v, { placeholder, big, max = 2000, hideLabel } = {}) {
    const fid = 'f-' + key;
    const input = h('textarea.field-input', { id: fid, rows: 1, maxlength: max, placeholder, class: big ? 'is-big' : null });
    const fit = autosize(input);
    const parts = shell(key, label, input, { forId: fid, hideLabel });
    input.addEventListener('input', () => changed(key));
    // Strings are one line in the store; Enter finishes the field instead of adding a line.
    input.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); input.blur(); } });
    input.addEventListener('blur', () => { if (stateOf(id, key).dirty) scheduleSave(id, 0); });
    return controller(key, parts, { read: () => input.value, write: (x) => { input.value = x ?? ''; fit(); } });
  }

  // An editable checklist: Enter adds the next item, Backspace on an empty item removes it.
  // pointer: items show as start-here pointers (path in mono) except while being edited.
  function listField(key, label, v, { mono, placeholder, addLabel, pointer, max = 50 }) {
    const list = h('ul.list-edit', { class: mono ? 'is-mono' : pointer ? 'is-pointers' : null });
    const addBtn = addIcon(addLabel);
    const parts = shell(key, label, h('div', null, list, emptyNote()), { action: addBtn });
    const full = () => list.children.length >= max;
    const syncMax = () => { addBtn.hidden = full(); };
    const item = (text, focus) => {
      const t = h('textarea.list-input', { rows: 1, name: key, maxlength: 2000, placeholder, 'aria-label': label + ' item', spellcheck: mono ? 'false' : null });
      t.value = text || '';
      const fit = autosize(t);
      const rm = h('button.icon-btn.is-tiny', { type: 'button', 'aria-label': 'Remove', title: 'Remove', html: icon.close });
      // The textarea stays the control for focus and screen readers; the view only paints it.
      let view = null;
      if (pointer) {
        view = h('div.list-view', { 'aria-hidden': 'true' });
        const paint = () => {
          if (t.value.trim()) view.replaceChildren(...pointerView(t.value).filter(Boolean));
          else view.replaceChildren(h('span.list-view-ph', null, placeholder));
        };
        paint();
        t.addEventListener('input', paint);
        t.addEventListener('focus', fit);
        view.addEventListener('mousedown', (e) => {
          e.preventDefault();
          t.focus();
          t.setSelectionRange(t.value.length, t.value.length);
        });
      }
      const li = h('li.list-item', { class: pointer ? 'has-view' : null }, h('span.list-mark', { 'aria-hidden': 'true' }), t, view, rm);
      t.addEventListener('input', () => changed(key));
      t.addEventListener('keydown', (e) => {
        if (e.key === 'Enter' && !e.shiftKey) {
          e.preventDefault();
          if (full()) { t.blur(); return; }
          const n = item('', false);
          li.after(n);
          syncMax();
          n.querySelector('textarea').focus();
        } else if (e.key === 'Backspace' && !t.value && list.children.length > 1) {
          e.preventDefault();
          const prev = li.previousElementSibling || li.nextElementSibling;
          li.remove();
          syncMax();
          changed(key);
          const pt = prev && prev.querySelector('textarea');
          if (pt) { pt.focus(); pt.setSelectionRange(pt.value.length, pt.value.length); }
        }
      });
      t.addEventListener('blur', () => { if (stateOf(id, key).dirty) scheduleSave(id, 0); });
      rm.addEventListener('click', () => { li.remove(); syncMax(); changed(key); });
      requestAnimationFrame(fit);
      if (focus) setTimeout(() => t.focus(), 0);
      return li;
    };
    const append = () => { if (full()) return; list.append(item('', true)); syncMax(); };
    addBtn.addEventListener('click', append);
    const ctl = controller(key, parts, {
      read: () => [...list.querySelectorAll('textarea')].map((t) => t.value),
      write: (arr) => { list.replaceChildren(...(arr || []).map((x) => item(x))); syncMax(); },
    });
    ctl.count = () => list.children.length;
    ctl.addItem = () => { append(); syncOptional(); };
    return ctl;
  }

  function constraintsField(v) {
    const key = 'constraints';
    const list = h('ul.list-edit.is-constraints');
    const addBtn = addIcon('Add constraint');
    const parts = shell(key, 'Constraints', h('div', null, list, emptyNote()), { action: addBtn });
    const item = (c, focus) => {
      const t = h('textarea.list-input', { rows: 1, name: 'constraint', maxlength: 2000, placeholder: 'A rule this task must keep', 'aria-label': 'Constraint' });
      t.value = (c && c.text) || '';
      const src = h('input.src-input', { type: 'text', name: 'source', maxlength: 2000, placeholder: 'source', 'aria-label': 'Source', spellcheck: 'false' });
      src.value = (c && c.source) || '';
      const fit = autosize(t);
      const rm = h('button.icon-btn.is-tiny', { type: 'button', 'aria-label': 'Remove', title: 'Remove', html: icon.close });
      const li = h('li.list-item', null, h('span.list-mark', { 'aria-hidden': 'true' }), h('div.cons-pair', null, t, src), rm);
      for (const x of [t, src]) {
        x.addEventListener('input', () => changed(key));
        x.addEventListener('blur', () => { if (stateOf(id, key).dirty) scheduleSave(id, 0); });
      }
      t.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.shiftKey) { e.preventDefault(); src.focus(); } });
      src.addEventListener('keydown', (e) => { if (e.key === 'Enter') { e.preventDefault(); const n = item(null, false); li.after(n); n.querySelector('textarea').focus(); } });
      rm.addEventListener('click', () => { li.remove(); changed(key); });
      requestAnimationFrame(fit);
      if (focus) setTimeout(() => t.focus(), 0);
      return li;
    };
    addBtn.addEventListener('click', () => list.append(item(null, true)));
    const ctl = controller(key, parts, {
      read: () => [...list.children].map((li) => ({ text: li.querySelector('textarea').value, source: li.querySelector('input').value })),
      write: (arr) => { list.replaceChildren(...(arr || []).map((c) => item(c))); },
    });
    ctl.count = () => list.children.length;
    ctl.addItem = () => { list.append(item(null, true)); syncOptional(); };
    return ctl;
  }

  // waits_on saves at once through the picker, so it has no draft state of its own.
  function waitsBlock(v) {
    const chips = (v.waits_on || []).map((w) => {
      const other = store.cards.get(w);
      const blocked = (v.blocked_by || []).includes(w);
      return h('span.ref-chip', { class: blocked ? 'is-blocked' : null, title: blocked ? 'Not done yet' : 'Done' },
        h('button.ref-open', { type: 'button', onclick: () => other && actions.open(w) }, kid(w), other ? h('span.ref-title', null, other.title) : null),
        h('button.icon-btn.is-tiny', { type: 'button', 'aria-label': `Stop waiting on ${kid(w)}`, html: icon.close, onclick: () => actions.setWaitsOn(v.id, (v.waits_on || []).filter((x) => x !== w)) }));
    });
    const addBtn = addIcon('Add a card this waits on');
    addBtn.addEventListener('click', () => actions.waitsOnPicker(addBtn, v.id));
    return h('div.field.waits-block', null, h('div.field-head', null, h('span.field-label', null, 'Waits on'), addBtn),
      chips.length ? h('div.ref-list', null, chips) : emptyNote());
  }

  // In flight run status under the title: the last verify, what git shows for the branch
  // (server.git), the branch, and any stop or stale state on one calm line. The latest note gets
  // a second line only while the chat is not already showing it. The agent's label rides in the
  // header chip's tooltip.
  function runStrip(v) {
    const live = v.live || {};
    const items = [];
    if (live.verify && live.verify.status) {
      const ok = live.verify.status === 'pass';
      items.push(h('span', { class: ok ? 'is-pass' : 'is-fail', title: 'Last verify' }, h('span.inline-ico', { html: ok ? icon.check : icon.cross }), live.verify.text || live.verify.status));
    }
    const git = store.server && store.server.git && store.server.git[v.id];
    if (git) {
      if (git.ahead) items.push(h('span', null, `${git.ahead} commit${git.ahead === 1 ? '' : 's'} ahead`));
      if (git.files_changed) items.push(h('span', { title: 'Files changed' }, `${git.files_changed} file${git.files_changed === 1 ? '' : 's'}`));
      if (git.merged) items.push(h('span.is-pass', null, 'merged'));
    }
    if (live.stop) items.push(h('span.is-warn-text', null, live.stop.then === 'drop' ? 'Stop requested, then drop' : 'Stop requested, then back to Ready'));
    if (live.stale) items.push(h('span.is-warn-text', { title: 'No note, hook event, or git change for 10 minutes' }, 'No activity for 10 minutes'));
    const line = [];
    items.forEach((it, i) => { if (i) line.push(h('span.sep', { 'aria-hidden': 'true' }, '·')); line.push(it); });
    const inChat = !!live.note && chat.notes.some((n) => n.text === live.note);
    // The branch gets its own quiet line, so a long name never leaves a dangling separator. Its
    // slot is always there (empty hides it), so Edit branch has a place to put the field.
    return h('div.run-strip', { role: 'group', 'aria-label': 'Run status' },
      line.length ? h('p.run-line', null, line) : null,
      h('div.run-branch', { title: v.branch ? 'Branch' : null }, v.branch || null),
      live.note && !inChat ? h('p.run-note', null, live.note, live.note_at ? h('span.note-time', null, clock(live.note_at)) : null) : null);
  }
  // While the branch is being edited its field stays put, focused or not, and only the lines
  // around it are replaced; the field goes once it has nothing left to save or settle.
  function syncRun(v) {
    const s = fieldsEl.querySelector('.run-strip');
    if (!s || !v || v.lane !== 'in_flight') return;
    if (branchEd && branchSettled()) { F.delete('branch'); branchEd = null; }
    const next = runStrip(v);
    const slot = branchEd && s.querySelector('.run-branch');
    if (!slot) { s.replaceWith(next); return; }
    const kids = [...next.children];
    const at = kids.findIndex((k) => k.classList.contains('run-branch'));
    for (const k of [...s.children]) if (k !== slot) k.remove();
    slot.before(...kids.slice(0, at));
    slot.after(...kids.slice(at + 1));
  }

  // Edit branch (the More menu on an In flight card): the run strip's branch line becomes the
  // same branch field the other lanes show, saved through the same stale-checked edit (contract
  // 3.2). Enter or leaving the field saves; Esc puts the saved branch back.
  let branchEd = null;
  function branchSettled() {
    const st = stateOf(id, 'branch');
    const input = branchEd && branchEd.root.querySelector('input');
    return !(input && input === document.activeElement) && !st.dirty && !st.conflict && !st.error && st.inflight === undefined;
  }
  function editBranch() {
    const v = store.cards.get(id);
    const slot = fieldsEl.querySelector('.run-strip .run-branch');
    if (!v || v.lane !== 'in_flight' || !slot) return;
    if (!branchEd) {
      branchEd = lineField('branch', 'Branch', v, { placeholder: 'Branch name', spellcheck: false, hideLabel: true });
      slot.replaceChildren();
      slot.removeAttribute('title');
      add(branchEd, slot);
      const input = branchEd.root.querySelector('input');
      // Enter (the field's own handler blurs it) and Esc hand focus back to the More button.
      input.addEventListener('keydown', (e) => {
        if (e.key !== 'Escape' && e.key !== 'Enter') return;
        e.preventDefault();
        const st = stateOf(id, 'branch');
        if (e.key === 'Escape' && !st.conflict && st.inflight === undefined) {
          st.value = st.base;
          st.dirty = false;
          st.error = '';
          branchEd.write(st.base);
          branchEd.paintError('');
        }
        input.blur();
        actsEl.querySelector('[aria-label="More"]')?.focus();
      });
      // Let the blur's save start first, so an edited branch keeps its field until it lands.
      input.addEventListener('blur', () => setTimeout(() => syncRun(store.cards.get(id)), 0));
    }
    const input = branchEd.root.querySelector('input');
    input.focus();
    input.select();
  }

  function buildReadOnly(v) {
    // A changed file opened from the list takes the whole pane until Back.
    if (viewer && viewer.card === v.id) { fieldsEl.append(viewerBlock(v)); return; }
    const block = h('div.ro-block');
    const row = (label, content) => content ? block.append(h('div.field', null, h('span.field-label', null, label), content)) : null;
    const outcome = v.outcome === 'landed'
      ? h('p.ro-outcome.is-pass', null, h('span.inline-ico', { html: icon.check }), 'Landed ', v.landed ? h('code', null, v.landed.slice(0, 12)) : null)
      : h('p.ro-outcome', null, h('span.inline-ico', { html: icon.dash }), 'Dropped');
    const review = v.lane === 'review';
    // What landed leads: the commit and its checks, what the agent said it did, then the files
    // themselves, one click from their diff. The card's fields follow as the brief it worked to.
    block.append(h('h2.ro-title', null, v.title), review ? landedBlock(v) : outcome, reportBlock(v), filesBlock(v));
    if (v.kind === 'task' && v.reply) block.append(answeredBlock(v));
    row('Why', v.why ? h('p.ro-text', null, v.why) : null);
    row('Goal', v.goal ? h('p.ro-text', null, v.goal) : null);
    row('Done when', (v.done_when || []).length ? h('ul.ro-list', null, v.done_when.map((x) => h('li', null, x))) : null);
    row('Constraints', (v.constraints || []).length ? h('ul.ro-list', null, v.constraints.map((c) => h('li', null, c.text, c.source ? h('span.muted', null, ' (' + c.source + ')') : null))) : null);
    row('Scope', (v.scope || []).length ? h('ul.ro-list.is-mono', null, v.scope.map((x) => h('li', null, x))) : null);
    row('Start here', (v.start_here || []).length ? h('ul.ro-list', null, v.start_here.map((x) => h('li', null, pointerView(x)))) : null);
    // A Review card shows its branch and agent in the landed block above.
    if (!review) row('Branch', v.branch ? h('p.ro-text', null, v.branch) : null);
    const a = v.agent;
    if (!review) {
      row('Done by', a && (a.model || a.label) ? h('p.ro-text', null, [a.model, a.client].filter(Boolean).join(' · '),
        a.label ? h('span.ro-label', null, a.label) : null) : null);
    }
    block.append(activityBlock(v));
    if (v.reopened_from) block.append(h('p.dr-note', null, `Reopened from ${kid(v.reopened_from)}`));
    block.append(h('p.dr-note', null, 'Updated ' + fullTime(v.updated)));
    fieldsEl.append(block);
  }

  /* ---------------------------------------------------------------- what the agents did */
  // The hooks keep a log per card (contract section 8): each tool step, the agent's messages, its
  // final report, and its stop. Fetched when the card opens and shortly after its agent reports;
  // none of it is a model call.
  async function loadActivity(cardId) {
    if (!acts || acts.card !== cardId) return;
    acts.loading = true;
    try {
      const r = await api.cardActivity(cardId);
      if (acts.card !== cardId) return;
      acts.items = Array.isArray(r && r.items) ? r.items : [];
    } catch {
      // A server without the log (older binary) or a card it never saw: the sections stay hidden.
      if (acts.card !== cardId) return;
      acts.items = acts.items || [];
    }
    acts.loading = false;
    if (cardId === id) paintExtras();
  }
  // At most one refetch per second and a half, however often the agent reports.
  function activityMoved(cardId) {
    if (cardId !== id || !acts || acts.card !== cardId || acts.timer) return;
    acts.timer = setTimeout(() => { acts.timer = 0; loadActivity(cardId); }, 1500);
  }

  async function loadChanges(cardId) {
    changes = { card: cardId, data: changes.card === cardId ? changes.data : null, error: '', loading: true };
    try {
      const r = await api.changes(cardId);
      if (changes.card !== cardId) return;
      changes.data = r && Array.isArray(r.files) ? r : null;
    } catch (err) {
      if (changes.card !== cardId) return;
      // No landed commit (409) or a server without the route (404) lists nothing; git failing
      // (503) says so.
      changes.error = err.status === 503 ? err.message : '';
    }
    changes.loading = false;
    if (cardId === id) paintExtras();
  }
  // A landing's git summary arrives after the card moves; refetch so the list uses its range.
  function changesMoved(cardId) {
    if (cardId === id && changes.card === cardId && !changes.loading) loadChanges(cardId);
  }

  // The blocks rebuild in place from what was fetched, wherever the current view put them.
  function paintExtras() {
    const v = store.cards.get(id);
    if (!v) return;
    for (const [cls, make] of [['report-block', reportBlock], ['files-block', filesBlock], ['act-block', activityBlock]]) {
      const old = fieldsEl.querySelector('.' + cls);
      if (old) swap(old, make(v));
    }
  }
  // Swap a rebuilt block in, keeping focus on the same control when one in it had it: a refetch
  // lands while the user tabs through the files or the log.
  function swap(old, next) {
    const sel = 'button, a[href], summary, [tabindex="0"]';
    const f = document.activeElement;
    const i = f && old.contains(f) ? [...old.querySelectorAll(sel)].indexOf(f) : -1;
    old.replaceWith(next);
    if (i >= 0) [...next.querySelectorAll(sel)][i]?.focus({ preventScroll: true });
  }

  const newestReport = (cardId) => (acts.card === cardId && acts.items ? [...acts.items].reverse().find((x) => x.kind === 'report' && x.text) : null);

  // The agent's final message, as it wrote it: what it did and how it checked. A long one clamps
  // to a few paragraphs with Show all.
  function reportBlock(v) {
    const r = v.kind === 'task' ? newestReport(v.id) : null;
    const wrap = h('div.field.report-block');
    if (!r) { wrap.hidden = true; return wrap; }
    const body = h('div.md.report-body', { class: acts.reportOpen ? 'is-open' : null, html: markdown(r.text, { doc: true }) });
    const more = h('button.link-btn.report-more', { type: 'button', hidden: true, 'aria-expanded': String(acts.reportOpen) }, acts.reportOpen ? 'Show less' : 'Show all');
    more.addEventListener('click', () => {
      acts.reportOpen = !acts.reportOpen;
      const next = reportBlock(store.cards.get(id) || v);
      wrap.replaceWith(next);
      next.querySelector('.report-more')?.focus({ preventScroll: true });
    });
    wrap.append(h('div.field-head', null, h('span.field-label', null, "Agent's report"), r.at ? h('span.field-meta', { title: fullTime(r.at) }, clock(r.at)) : null), body, more);
    requestAnimationFrame(() => {
      const long = body.scrollHeight > body.clientHeight + 2;
      more.hidden = !acts.reportOpen && !long;
      body.classList.toggle('is-clamped', !acts.reportOpen && long);
    });
    return wrap;
  }

  // What the landing changed, one row per file; a row opens the file's diff, or a document as it
  // now reads.
  function filesBlock(v) {
    const wrap = h('div.field.files-block');
    if (!v.landed || v.kind !== 'task') { wrap.hidden = true; return wrap; }
    if (changes.card !== v.id) loadChanges(v.id);
    const label = h('span.field-label', null, 'Changed files');
    if (changes.error) { wrap.append(label, h('p.dr-note', null, changes.error)); return wrap; }
    const data = changes.card === v.id ? changes.data : null;
    const files = data ? data.files || [] : [];
    if (!files.length) { wrap.hidden = true; return wrap; }
    const rows = files.map((f) => {
      const st = STATUS_NAME[f.status] ? f.status : 'M';
      return h('li', null, h('button.file-row', {
        type: 'button', title: f.old_path ? `${f.old_path} → ${f.path}` : f.path, dataset: { path: f.path },
        'aria-label': `${f.path}, ${STATUS_NAME[st]}${f.binary ? ', binary' : `, ${f.added || 0} added, ${f.deleted || 0} removed`}`,
        onclick: () => openViewer(v, f),
      },
      h('span.file-st', { class: 'is-' + st, 'aria-hidden': 'true' }, st),
      h('span.file-path', null, pathView(f.path)),
      h('span.file-n', { 'aria-hidden': 'true' }, f.binary ? 'binary' : [
        f.added ? h('span.is-add', null, '+' + f.added) : null,
        f.deleted ? h('span.is-del', null, '−' + f.deleted) : null])));
    });
    wrap.append(h('div.field-head', null, label, h('span.field-meta', null, String(files.length))), h('ul.file-list', null, rows));
    if (data.truncated) wrap.append(h('p.dr-note', null, `Showing the first ${files.length} files.`));
    return wrap;
  }

  // The log as lines, oldest first: the agent's own words as text, its tool steps quieter with a
  // run of the same step folded into "×n", and each stop. Reports show on their own above.
  function actRows(items) {
    const rows = [];
    for (const it of items) {
      const last = rows[rows.length - 1];
      if (it.kind === 'tool') {
        const text = doingText(it.tool, it.target);
        if (!text) continue;
        if (last && last.kind === 'tool' && last.text === text) { last.n++; last.at = it.at; continue; }
        rows.push({ kind: 'tool', text, at: it.at, n: 1 });
      } else if (it.kind === 'said' && it.text) {
        rows.push({ kind: 'said', text: it.text, at: it.at });
      } else if (it.kind === 'stopped') {
        rows.push({ kind: 'stopped', text: 'Finished' + (it.tokens ? ` · ${fmtTokens(it.tokens)} tokens` : ''), at: it.at });
      }
    }
    return rows;
  }

  // In flight the log is open under the run strip, newest at the bottom; anywhere else it is
  // history, folded into "What the agent did".
  function activityBlock(v) {
    const wrap = h('div.act-block');
    const rows = v.kind === 'task' && acts.card === v.id && acts.items ? actRows(acts.items) : [];
    if (!rows.length) { wrap.hidden = true; return wrap; }
    const live = v.lane === 'in_flight';
    const skip = acts.earlier ? 0 : Math.max(0, rows.length - (live ? ACT_SHOWN_LIVE : ACT_SHOWN));
    const earlier = skip ? h('button.link-btn.act-earlier', { type: 'button', onclick: () => { acts.earlier = true; paintExtras(); } }, `Show ${skip} earlier`) : null;
    const list = h('ol.act-list', { 'aria-label': 'What the agent did, oldest first' }, rows.slice(skip).map((r) => h('li.act-row', { class: 'is-' + r.kind },
      h('span.act-text', null, r.text, r.n > 1 ? h('span.act-n', null, ' ×' + r.n) : null),
      h('time.act-time', { datetime: r.at, title: fullTime(r.at) }, clock(r.at)))));
    if (live) {
      wrap.append(h('div.field', null, h('div.field-head', null, h('span.field-label', null, 'Activity')), earlier, list));
      return wrap;
    }
    const det = h('details.act-details', { open: acts.open || null },
      h('summary', null, h('span.field-label', null, 'What the agent did'), h('span.field-meta', null, `${rows.length} step${rows.length === 1 ? '' : 's'}`)),
      earlier, list);
    det.addEventListener('toggle', () => { acts.open = det.open; });
    wrap.append(det);
    return wrap;
  }

  /* ---------------------------------------------------------------- a changed file */
  // A changed file fills the left pane: a document reads as rendered markdown, anything else as
  // its diff, and the toggle switches. Back returns to the card where it was.
  function openViewer(v, f) {
    const fileOk = f.status !== 'D' && !f.binary;
    viewer = { card: v.id, f, mode: isDoc(f.path) && fileOk ? 'file' : 'diff', data: {}, error: '', loading: '', scroll: fieldsEl.scrollTop };
    build(v);
    watchTitle();
    fieldsEl.scrollTop = 0;
    fieldsEl.querySelector('.viewer-back')?.focus({ preventScroll: true });
    loadViewer();
  }
  function closeViewer() {
    const was = viewer;
    viewer = null;
    const v = store.cards.get(id);
    if (!v || !was) return;
    build(v);
    watchTitle();
    fieldsEl.scrollTop = was.scroll;
    [...fieldsEl.querySelectorAll('.file-row')].find((b) => b.dataset.path === was.f.path)?.focus({ preventScroll: true });
  }
  async function loadViewer() {
    const vw = viewer;
    if (!vw || vw.data[vw.mode] || vw.loading === vw.mode) return;
    const mode = vw.mode;
    vw.loading = mode;
    try {
      vw.data[mode] = (await api.changedFile(vw.card, vw.f.path, mode)) || { text: '' };
    } catch (err) {
      vw.error = err.message;
    }
    vw.loading = '';
    if (viewer === vw) paintViewer();
  }
  function paintViewer() {
    const old = fieldsEl.querySelector('.viewer');
    const v = store.cards.get(id);
    if (old && v) swap(old, viewerBlock(v));
  }

  function viewerBlock(v) {
    const vw = viewer;
    const f = vw.f;
    const doc = isDoc(f.path);
    const fileOk = f.status !== 'D' && !f.binary;
    const back = h('button.link-btn.viewer-back', { type: 'button', onclick: closeViewer }, h('span.inline-ico', { html: icon.back }), 'Changed files');
    const seg = h('div.seg.viewer-seg', { role: 'radiogroup', 'aria-label': 'Show' },
      [['diff', 'Diff'], ['file', doc ? 'Document' : 'File']].map(([mode, label]) => h('button.seg-btn', {
        type: 'button', role: 'radio', 'aria-checked': String(vw.mode === mode), disabled: mode === 'file' && !fileOk ? true : null,
        title: mode === 'file' && !fileOk ? (f.binary ? 'A binary file' : 'Deleted by this change') : null,
        onclick: () => { if (vw.mode === mode) return; vw.mode = mode; vw.error = ''; paintViewer(); loadViewer(); },
      }, label)));
    const d = vw.data[vw.mode];
    let body;
    if (vw.error) body = h('p.dr-note.is-warn-text', null, vw.error);
    else if (!d) body = h('p.dr-note', null, 'Loading…');
    else if (d.binary || f.binary) body = h('p.dr-note', null, 'A binary file; nothing to show here.');
    else if (vw.mode === 'file') body = doc ? h('div.md.doc', { html: markdown(d.text, { doc: true }) }) : h('pre.file-text', null, d.text);
    else body = diffView(d.text);
    const counts = f.binary ? [] : [f.added ? h('span.is-add', null, '+' + f.added) : null, f.deleted ? h('span.is-del', null, '−' + f.deleted) : null];
    return h('div.viewer', null,
      h('div.viewer-head', null, back, h('span.dr-spacer'), seg),
      h('h2.viewer-path', null, f.old_path ? [h('span.file-dir', null, f.old_path + ' → '), f.path] : pathView(f.path)),
      h('p.viewer-meta', null, h('span', null, STATUS_NAME[f.status] || 'modified'), counts),
      body,
      d && d.truncated ? h('p.dr-note', null, 'Cut at 512 KB.') : null);
  }

  // A unified diff, one line each, added and removed lines tinted. Each file's git header is
  // left out (the path is above) except whether it was added or deleted. A very long diff stops
  // at DIFF_MAX lines.
  function diffView(text) {
    const lines = String(text || '').split('\n');
    if (lines.length && lines[lines.length - 1] === '') lines.pop();
    const shown = [];
    let head = false;
    for (const l of lines) {
      if (l.startsWith('diff --git ')) { head = true; continue; }
      if (head && !l.startsWith('@@')) {
        if (/^(new file mode|deleted file mode|Binary files)/.test(l)) shown.push(['is-meta', l]);
        continue;
      }
      head = false;
      shown.push([l.startsWith('@@') ? 'is-hunk' : l[0] === '+' ? 'is-add' : l[0] === '-' ? 'is-del' : l[0] === '\\' ? 'is-meta' : '', l]);
    }
    if (!shown.length) return h('p.dr-note', null, 'No line changes.');
    // The body is as wide as the longest line or the pane, so every line's tint spans the scroll.
    const pre = h('pre.diff', { tabindex: 0, 'aria-label': 'Diff' },
      h('span.diff-body', null, shown.slice(0, DIFF_MAX).map(([cls, l]) => h('span.diff-line', { class: cls || null }, l || ' '))));
    return h('div.diff-wrap', null, pre, shown.length > DIFF_MAX ? h('p.dr-note', null, `Showing the first ${DIFF_MAX} lines of ${shown.length}.`) : null);
  }

  // What landed, for a Review card: the commit, its branch, what git saw on it, the VERIFY
  // result, and who did the work. The git summary and VERIFY show when the server still has them.
  function landedBlock(v) {
    const dl = h('dl.landed', { 'aria-label': 'What landed' });
    const item = (label, ...value) => dl.append(h('dt', null, label), h('dd', null, ...value));
    if (v.landed) {
      const tpl = store.server && store.server.commit_url;
      const short = v.landed.slice(0, 12);
      item('Commit', tpl && tpl.includes('{sha}')
        ? h('a.sha', { href: tpl.replace('{sha}', encodeURIComponent(v.landed)), target: '_blank', rel: 'noreferrer noopener', title: v.landed }, short)
        : h('button.sha', { type: 'button', title: 'Copy ' + v.landed, 'aria-label': 'Copy commit ' + v.landed, onclick: () => actions.copy(v.landed, 'Copied ' + v.landed.slice(0, 7)) }, short));
    }
    if (v.branch) item('Branch', v.branch);
    const git = store.server && store.server.git && store.server.git[v.id];
    if (git && (git.ahead || git.files_changed)) {
      item('Changes', [git.ahead ? `${git.ahead} commit${git.ahead === 1 ? '' : 's'}` : '', git.files_changed ? `${git.files_changed} file${git.files_changed === 1 ? '' : 's'}` : ''].filter(Boolean).join(' · '));
    }
    const lv = store.lastVerify;
    const vr = v.verify || (v.live && v.live.verify) || (lv && lv.card === v.id ? lv : null);
    if (vr && vr.status) {
      const ok = vr.status === 'pass';
      item('Verify', h('span.verify', { class: ok ? 'is-pass' : 'is-fail' }, h('span.inline-ico', { html: ok ? icon.check : icon.cross }), ok ? 'pass' : 'fail'),
        vr.text ? h('span.verify-text', null, vr.text) : null);
    }
    const a = v.agent;
    if (a && (a.model || a.label)) item('Agent', [a.model, a.client].filter(Boolean).join(' · ') || a.label, a.model && a.label ? h('span.ro-label', null, a.label) : null);
    return dl;
  }

  // Send back: an optional note becomes the new Ready card's why; Ready to work skips the draft.
  // Enter sends, Esc closes (the popover's own handling).
  function sendBackButton(v) {
    const b = h('button.btn', { type: 'button', 'aria-haspopup': 'dialog', title: 'Make a new Ready card from this one' }, h('span.btn-ico', { html: icon.reopen }), 'Send back');
    b.addEventListener('click', () => openSendBack(b, v));
    return b;
  }
  // prefill: a note the card agent drafted in the Review chat, still the user's to edit.
  function openSendBack(anchor, v, prefill = '') {
    const note = h('textarea.field-input', { rows: 2, name: 'note', maxlength: 2000, placeholder: 'What needs another pass (optional)', 'aria-label': 'Note for the new card, optional' });
    note.value = prefill;
    const fit = autosize(note);
    const ready = h('input', { type: 'checkbox', name: 'ready' });
    const send = h('button.btn.is-primary', { type: 'submit' }, 'Send');
    const form = h('form.sendback', { 'aria-label': `Send ${kid(v.id)} back` },
      h('p.pop-title', null, `Send ${kid(v.id)} back to Ready`),
      note,
      h('label.set-radio.has-hint', null, ready, h('span.set-text', null, h('span', null, 'Ready to work'), h('span.set-sub', null, 'Off, it starts as a draft'))),
      h('div.confirm-row', null, h('button.btn', { type: 'button', onclick: () => closePopover() }, 'Cancel'), send));
    note.addEventListener('keydown', (e) => { if (e.key === 'Enter' && !e.shiftKey && !e.isComposing) { e.preventDefault(); form.requestSubmit(); } });
    form.addEventListener('submit', (e) => {
      e.preventDefault();
      const text = normLine(note.value);
      closePopover();
      actions.sendBack(v.id, text, ready.checked);
    });
    const pop = popover(anchor, form, { className: 'is-wide' });
    // A drafted note is longer than the empty field: size it, then keep the popover on screen.
    if (prefill) { fit(); pop.place(); note.setSelectionRange(note.value.length, note.value.length); }
  }

  function buildDecision(v, ro) {
    const answered = !!v.answer;
    if (ro || answered) {
      const block = h('div.ro-block');
      block.append(h('h2.ro-title', null, v.title));
      if (v.why) block.append(h('div.field', null, h('span.field-label', null, 'Why'), h('p.ro-text', null, v.why)));
      block.append(h('div.field', null, h('span.field-label', null, 'Question'), h('p.ro-text', null, v.question)));
      fieldsEl.append(block);
    } else {
      add(textField('title', 'Title', v, { big: true, max: 200, hideLabel: true, placeholder: 'Decision title' }));
      add(textField('why', 'Why', v, { placeholder: 'Context for the decision' }));
      add(textField('question', 'Question', v));
    }
    fieldsEl.append(decisionOptions(v));
  }

  function decisionOptions(v) {
    const answered = v.answer;
    const picking = store.ui.picking && store.ui.picking.id === v.id ? store.ui.picking.option : null;
    const rows = (v.options || []).map((o) => {
      const rec = o.id === v.recommendation;
      const chosen = answered && answered.option === o.id;
      const inner = [
        h('span.opt-head', null, h('span.opt-label', null, o.label), rec ? h('span.tag', null, 'recommended') : null, chosen ? h('span.tag.is-pass', null, 'chosen') : null),
        o.consequence ? h('span.opt-cons', null, o.consequence) : null,
      ];
      if (answered || readOnly(v)) return h('li.opt-row', { class: chosen ? 'is-chosen' : null }, h('div.opt-pick.is-static', null, inner));
      return h('li.opt-row', { class: picking === o.id ? 'is-on' : null },
        h('button.opt-pick', { type: 'button', 'aria-pressed': String(picking === o.id), onclick: () => { store.ui.picking = { id: v.id, option: o.id }; actions.repaint(v.id); refresh(store.cards.get(v.id)); fieldsEl.querySelector('.dec-note')?.focus(); } }, inner));
    });
    const block = h('div.field.dec-options', null, h('span.field-label', null, answered ? 'Answer' : 'Pick an answer'), h('ul.opt-list', null, rows));
    if (picking && !answered) {
      const note = h('input.field-input.dec-note', { type: 'text', name: 'note', maxlength: 2000, placeholder: 'Note (optional)', 'aria-label': 'Note' });
      const send = () => actions.answer(v.id, picking, note.value);
      note.addEventListener('keydown', (e) => {
        if (e.key === 'Enter') { e.preventDefault(); send(); }
        if (e.key === 'Escape') { e.preventDefault(); e.stopPropagation(); store.ui.picking = null; actions.repaint(v.id); refresh(store.cards.get(v.id)); }
      });
      block.append(h('div.confirm-row', null, note,
        h('button.btn.is-primary', { type: 'button', onclick: send }, 'Answer'),
        h('button.btn', { type: 'button', onclick: () => { store.ui.picking = null; actions.repaint(v.id); refresh(store.cards.get(v.id)); } }, 'Cancel')));
    }
    if (answered) {
      const meta = [];
      if (answered.note) meta.push(h('p.ro-text', null, '“' + answered.note + '”'));
      meta.push(h('p.dr-note', null, 'Answered ' + fullTime(answered.answered) + ' · ',
        answered.recorded_in ? ['recorded in ', h('code', null, answered.recorded_in)] : h('span.is-warn-text', null, 'not recorded yet')));
      block.append(...meta);
    }
    return block;
  }

  // A task waiting on the user answers on the board: its options as buttons, shown as a
  // decision's are, and always a one-line reply. Picking an option marks it (again unmarks it);
  // Send, or Enter in the reply, answers with the pick, the note, or both, and the card goes back
  // to the top of Ready.
  let replyPick = null; // { id, option }
  const optsKey = (v) => JSON.stringify([v.options || [], v.recommendation || null]);
  function replyBlock(v, typed = '') {
    const opts = v.options || [];
    const pick = replyPick && replyPick.id === v.id && opts.some((o) => o.id === replyPick.option) ? replyPick.option : null;
    const rebuild = () => {
      const cur = fieldsEl.querySelector('.reply-block');
      if (!cur) return;
      const next = replyBlock(store.cards.get(v.id) || v, cur.querySelector('.reply-note').value);
      cur.replaceWith(next);
      next.querySelector('.reply-note').focus();
    };
    const rows = opts.map((o) => {
      const rec = o.id === v.recommendation;
      return h('li.opt-row', { class: pick === o.id ? 'is-on' : null },
        h('button.opt-pick', { type: 'button', 'aria-pressed': String(pick === o.id), onclick: () => { replyPick = pick === o.id ? null : { id: v.id, option: o.id }; rebuild(); } },
          h('span.opt-head', null, h('span.opt-label', null, o.label), rec ? h('span.tag', null, 'recommended') : null),
          o.consequence ? h('span.opt-cons', null, o.consequence) : null));
    });
    const note = h('input.field-input.reply-note', {
      type: 'text', name: 'reply', maxlength: 2000, value: typed, 'aria-label': opts.length ? 'Note' : 'Reply',
      placeholder: opts.length ? (pick ? 'Note (optional)' : 'Or answer in your own words') : 'Your answer',
    });
    const sendBtn = h('button.btn.is-primary', { type: 'button' }, 'Send');
    const sync = () => { sendBtn.disabled = !pick && !note.value.trim(); };
    const send = async () => {
      const text = note.value.trim();
      if (!pick && !text) { note.focus(); return; }
      sendBtn.disabled = true;
      if (await actions.reply(v.id, pick, text)) replyPick = null;
      else sync();
    };
    note.addEventListener('input', sync);
    note.addEventListener('keydown', (e) => {
      if (e.key === 'Enter') { e.preventDefault(); send(); }
      if (e.key === 'Escape' && pick) { e.preventDefault(); e.stopPropagation(); replyPick = null; rebuild(); }
    });
    sendBtn.addEventListener('click', send);
    sync();
    return h('div.field.reply-block', { dataset: { opts: optsKey(v) } },
      h('span.field-label', null, opts.length ? 'Pick an answer' : 'Your answer'),
      opts.length ? h('ul.opt-list', null, rows) : null,
      h('div.confirm-row', null, note, sendBtn));
  }

  // What the user answered, on the card from then on: the question, the chosen option, the note.
  function answeredBlock(v) {
    const r = v.reply;
    const opt = r.option ? (v.options || []).find((o) => o.id === r.option) : null;
    return h('div.field.answered-block', null,
      h('span.field-label', null, 'You answered'),
      v.ask ? h('p.ro-text.muted', null, v.ask) : null,
      opt ? h('div.opt-pick.is-static.is-answer', null, h('span.opt-head', null, h('span.opt-label', null, opt.label), h('span.tag.is-pass', null, 'chosen')),
        opt.consequence ? h('span.opt-cons', null, opt.consequence) : null) : null,
      r.note ? h('p.ro-text', null, '“' + r.note + '”') : null,
      h('p.dr-note', null, 'Answered ' + fullTime(r.answered)));
  }

  /* ---------------------------------------------------------------- chat */
  async function loadChat(cardId) {
    try {
      const r = await api.chat(cardId);
      if (cardId !== id) return;
      const known = new Map(chat.msgs.map((m) => [m.id, m]));
      for (const m of r.messages || []) known.set(m.id, m);
      chat.msgs = [...known.values()].sort((a, b) => String(a.at).localeCompare(String(b.at)));
      chat.state = r.state || 'idle';
      chat.session = r.session || null;
      // The orchestrator answers an In flight message with a note (contract 14). Show the latest
      // note inline when it came after the last message to the orchestrator.
      const v = store.cards.get(cardId);
      const lastAsk = chat.msgs.filter((m) => m.to === 'orchestrator' && m.role === 'user').pop();
      if (v && v.lane === 'in_flight' && v.live && v.live.note && lastAsk && String(v.live.note_at) > String(lastAsk.at)
        && !chat.notes.some((n) => n.text === v.live.note)) {
        chat.notes.push({ text: v.live.note, at: v.live.note_at });
      }
      renderChat();
      renderComposer(store.cards.get(cardId));
      syncRun(store.cards.get(cardId));
    } catch (err) {
      if (cardId === id && err.code !== 'unauthorized') { chat.error = err.message; renderChat(); }
    }
  }

  function renderComposer(v) {
    if (!v) return;
    const toOrch = v.lane === 'in_flight';
    const review = v.lane === 'review';
    const ro = chatOff(v);
    chatTitle.textContent = toOrch ? 'Orchestrator' : 'Card agent';
    const s = chat.session;
    chatSub.textContent = toOrch || ro ? '' : review ? 'reads the changes, never edits' : s ? [s.client, s.model].filter(Boolean).join(' · ') : 'read-only project access';
    // Done cards take no messages: no composer, one line on how to keep going.
    form.hidden = ro;
    ta.disabled = ro;
    ta.placeholder = toOrch ? `Message the orchestrator about ${kid(v.id)}`
      : review ? 'Ask about this work'
        : (v.badges || []).includes('draft') ? 'Describe the task, or ask for a change'
          : 'Ask the card agent';
    sendBtn.disabled = ro || !ta.value.trim() || sending;
    sendBtn.title = canThink(v) ? `Send (Enter). ${MOD}+Enter thinks harder.` : 'Send (Enter)';
    let hint = '';
    const o = store.orchestrator;
    if (review) hint = 'Want changes? Say what, and it drafts a Send back note.';
    else if (ro) hint = v.kind === 'task' ? 'Done cards are read-only. Reopen to keep going.' : 'Done cards are read-only.';
    else if (toOrch) {
      if (!o || !o.connected) hint = 'No orchestrator is connected. It reads this when one attaches.';
      else if (o.client === 'codex') hint = 'Codex picks this up on its next turn.';
      else hint = 'The orchestrator relays this to the agent.';
    }
    hintEl.hidden = !hint;
    hintEl.textContent = hint;
  }

  // Think harder needs a card agent chat whose usual model is not already the orchestrator's.
  function canThink(v) {
    if (!v || v.lane === 'in_flight' || chatOff(v)) return false;
    const m = ((store.settings && store.settings.card_agent) || {}).model;
    return !!m && m !== 'orchestrator';
  }

  // A user line sent with model "orchestrator" asked for a think-harder turn; the reply after it
  // came from the orchestrator's model.
  const askedHarder = (m) => m.role === 'user' && m.model === 'orchestrator';

  function thinkHarder() {
    send(THINK_TEXT, { harder: true, fromComposer: false });
  }

  function renderChat() {
    const v = store.cards.get(id);
    const items = [...chat.msgs.map((m) => ({ at: m.at, m })), ...chat.notes.map((n) => ({ at: n.at, note: n }))]
      .sort((a, b) => String(a.at).localeCompare(String(b.at)));
    // Think harder rides on the newest reply when it is the last word and came from the usual model.
    const spoken = chat.msgs.filter((m) => m.role !== 'system');
    const last = spoken[spoken.length - 1];
    const offer = !!last && last.role === 'assistant' && last.to === 'card-agent' && !last.streaming
      && chat.state !== 'running' && !sending && canThink(v) && !askedHarder(spoken[spoken.length - 2] || {});
    const out = [];
    let lastTo = null;
    let harder = false;
    for (const it of items) {
      if (it.note) { out.push(h('div.msg.is-note', null, h('span.note-label', null, 'note'), it.note.text)); continue; }
      const m = it.m;
      if (m.role !== 'system' && lastTo !== null && m.to !== lastTo) out.push(h('div.msg-divider', null, m.to === 'orchestrator' ? 'To the orchestrator' : 'Card agent'));
      if (m.role !== 'system') lastTo = m.to;
      out.push(msgEl(m, { harder: m.role === 'assistant' && harder, offer: offer && m === last }));
      if (m.role === 'user') harder = askedHarder(m);
      else if (m.role === 'assistant') harder = false;
    }
    if (!items.length && v) {
      out.push(h('div.chat-empty', null, v.lane === 'in_flight'
        ? 'Messages here go to the orchestrator, which relays them to the agent, redirects it, or stops it.'
        : v.lane === 'review' ? "Ask about what landed. The card agent reads the changed files and the agent's report. It never edits code."
        : readOnly(v) ? 'No conversation on this card.'
          : v.kind === 'decision' ? 'Ask the card agent about these options. It reads the project and never edits code.'
            : v.lane === 'waiting_on_me' ? 'Ask the card agent about this card. It reads the project and never edits code.'
              : 'Describe what this card should do. The card agent reads the project, asks what it needs, and fills in the fields on the left. It never edits code.'));
    }
    if (chat.state === 'running' && !chat.msgs.some((m) => m.streaming)) {
      out.push(h('div.msg.is-agent.is-typing', { 'aria-label': harder ? 'Thinking harder' : 'Replying' }, h('span.typing', null, h('i'), h('i'), h('i')),
        harder ? h('span.typing-label', { 'aria-hidden': 'true' }, 'Thinking harder') : null));
    }
    if (chat.state === 'error' || chat.error) out.push(h('div.msg.is-system.is-error', null, chat.error || 'The card agent stopped with an error.'));
    const atBottom = logEl.scrollHeight - logEl.scrollTop - logEl.clientHeight < 40;
    logEl.replaceChildren(...out);
    if (atBottom || sending) logEl.scrollTop = logEl.scrollHeight;
  }

  // The server keeps the card-patch and send-back blocks off a stored reply; a reply still
  // streaming may show one, so the page hides them too.
  function stripPatch(text) {
    return String(text || '').replace(/```(?:card-patch|send-back)[\s\S]*?(```|$)/g, '').trimEnd();
  }

  // harder: the reply came from the orchestrator's model, so it carries a small label naming it.
  // offer: the newest reply from the usual model, which carries the Think harder link.
  function msgEl(m, { harder = false, offer = false } = {}) {
    if (m.role === 'user') return h('div.msg.is-user', { title: clock(m.at) }, h('div.bubble', null, m.text));
    if (m.role === 'system') return h('div.msg.is-system', null, m.text);
    const body = h('div.msg-body', { html: markdown(stripPatch(m.text)) });
    const el2 = h('div.msg.is-agent', { title: clock(m.at), class: m.streaming ? 'is-streaming' : null }, body);
    const p = m.patch;
    if (p && ((p.applied || []).length || (p.rejected || []).length)) {
      const lines = [];
      if ((p.applied || []).length) lines.push(h('p.patch-line', null, h('span.inline-ico', { html: icon.check }), 'Updated ' + p.applied.map(fieldName).join(', ')));
      for (const r of p.rejected || []) lines.push(h('p.patch-line.is-rejected', null, `Not applied: ${fieldName(r.field)} (${r.reason})`));
      el2.append(...lines);
    }
    // A review reply that drafted a Send back note shows the note and offers it, prefilled and
    // still editable; nothing is sent until the user does.
    const cur = store.cards.get(id);
    if (m.send_back && !m.streaming && cur && cur.lane === 'review') {
      el2.append(h('blockquote.sendback-note', null, m.send_back),
        h('p.msg-foot', null, h('button.link-btn.sendback-btn', {
          type: 'button', 'aria-haspopup': 'dialog', title: 'Opens Send back with this note filled in',
          onclick: (e) => openSendBack(e.currentTarget, store.cards.get(id), m.send_back),
        }, h('span.inline-ico', { html: icon.reopen }), 'Send back with this note')));
    }
    if (harder && !m.streaming) el2.append(h('p.msg-foot', null, 'Thought harder' + (m.model ? ' · ' + m.model : '')));
    else if (offer) {
      el2.append(h('p.msg-foot', null, h('button.link-btn.think-btn', {
        type: 'button', title: "Ask again on the orchestrator's model", onclick: thinkHarder,
      }, h('span.inline-ico', { html: icon.reopen }), 'Think harder')));
    }
    return el2;
  }

  const fieldName = (k) => ({ done_when: 'done when', waits_on: 'waits on', start_here: 'start here', ready: 'ready' }[k] || k);

  // harder: run this turn on the orchestrator's model. fromComposer false sends without touching
  // what is typed (the Think harder link).
  async function send(raw, { harder = false, fromComposer = true } = {}) {
    const text = String(raw || '').trim();
    const v = store.cards.get(id);
    if (!text || sending || !v || chatOff(v)) return;
    const cardId = id;
    const model = harder && canThink(v) ? 'orchestrator' : undefined;
    sending = true;
    sendBtn.disabled = true;
    renderChat();
    try {
      if (v.lane === 'in_flight') actions.willAct(cardId);
      const r = await api.say(cardId, text, model);
      if (cardId === id) {
        if (fromComposer) { ta.value = ''; fitComposer(); }
        if (r && r.id && !chat.msgs.some((m) => m.id === r.id)) {
          const m = { id: r.id, at: new Date().toISOString(), to: v.lane === 'in_flight' ? 'orchestrator' : 'card-agent', role: 'user', text };
          if (model) m.model = model;
          chat.msgs.push(m);
        }
        renderChat();
      }
      touchedCards.add(cardId);
      if (v.lane === 'in_flight') actions.pickup(cardId);
    } catch (err) {
      if (err.code === 'busy') toast('The card agent is still replying. Send again when it finishes.');
      else toast(err.message, { kind: 'error' });
    } finally {
      sending = false;
      sendBtn.disabled = !ta.value.trim();
      // A failed send brings the Think harder link back.
      if (cardId === id) renderChat();
    }
  }

  function onChatEvent(ev) {
    const d = ev.data || {};
    const cardId = ev.card ?? d.card;
    if (cardId !== id) return;
    if (ev.type === 'chat.message' && d.message) {
      const m = d.message;
      const i = chat.msgs.findIndex((x) => x.id === m.id);
      if (i >= 0) chat.msgs[i] = m; else chat.msgs.push(m);
      if (m.role === 'assistant' && chat.state === 'running') chat.state = 'idle';
      renderChat();
    } else if (ev.type === 'chat.delta') {
      let m = chat.msgs.find((x) => x.id === d.id);
      if (!m) { m = { id: d.id, at: new Date().toISOString(), to: 'card-agent', role: 'assistant', text: '', streaming: true }; chat.msgs.push(m); }
      if (!m.streaming) return;
      m.text += d.text || '';
      renderChat();
    } else if (ev.type === 'chat.state') {
      chat.state = d.state;
      chat.error = d.state === 'error' ? (d.error || 'The card agent stopped with an error.') : '';
      if (d.state !== 'running') for (const m of chat.msgs) m.streaming = false;
      renderChat();
      // The first turn creates the card agent session; fetch it once for the chat subtitle.
      if (d.state === 'idle' && !chat.session) loadChat(id);
    }
  }

  function onNote(cardId, text, at) {
    if (cardId !== id || !text) return;
    const v = store.cards.get(id);
    if (!v || v.lane !== 'in_flight') return;
    if (chat.notes.length && chat.notes[chat.notes.length - 1].text === text) return;
    chat.notes.push({ text, at: at || new Date().toISOString() });
    renderChat();
    syncRun(v);
  }

  return {
    open,
    close,
    get id() { return id; },
    get isOpen() { return id !== null; },
    update(v) { if (v && v.id === id) render(v); },
    gone(cardId) { if (cardId === id) close({ restoreFocus: false }); states.delete(cardId); },
    onChatEvent,
    onNote,
    // The open card's agent reported (activity, a note, a stop), or its landing's git summary
    // arrived: refetch what the drawer shows of them.
    activityMoved,
    changesMoved,
    // Orchestrator and settings changes: the composer hint and the Think harder offer follow them.
    refreshComposer() { if (id !== null) { renderComposer(store.cards.get(id)); renderChat(); } },
    rect() { return id === null ? null : el.getBoundingClientRect(); },
  };
}
