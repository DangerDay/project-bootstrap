// ui.js: small DOM, text, and time helpers shared by the page modules. No dependencies.

// Review sits between Waiting on me and Done: landed work waits there until the user looks at
// it (or right away goes to Done when settings.review is off). It never blocks anything.
export const LANES = ['ready', 'in_flight', 'waiting_on_me', 'review', 'done'];
export const LANE_NAMES = { ready: 'Ready', in_flight: 'In flight', waiting_on_me: 'Waiting on me', review: 'Review', done: 'Done' };

// h('div.card', {attrs}, ...children): a tiny element builder. Strings become text nodes,
// null and false are skipped, arrays are flattened.
export function h(sel, attrs, ...kids) {
  const [tag, ...classes] = sel.split('.');
  const el = document.createElement(tag || 'div');
  if (classes.length) el.className = classes.join(' ');
  if (attrs) {
    for (const [k, v] of Object.entries(attrs)) {
      if (v === null || v === undefined || v === false) continue;
      if (k === 'class') el.className = (el.className ? el.className + ' ' : '') + v;
      else if (k === 'html') el.innerHTML = v;
      else if (k === 'text') el.textContent = v;
      else if (k === 'style' && typeof v === 'object') Object.assign(el.style, v);
      else if (k.startsWith('on') && typeof v === 'function') el.addEventListener(k.slice(2), v);
      else if (k === 'dataset') Object.assign(el.dataset, v);
      else el.setAttribute(k, v === true ? '' : String(v));
    }
  }
  append(el, kids);
  return el;
}

function append(el, kids) {
  for (const k of kids) {
    if (k === null || k === undefined || k === false) continue;
    if (Array.isArray(k)) append(el, k);
    else el.append(k instanceof Node ? k : document.createTextNode(String(k)));
  }
}

export const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]));

// Icons: 16px, stroke 1.5, currentColor. Inline so the page needs no assets.
const svg = (d, extra = '') => `<svg viewBox="0 0 16 16" width="16" height="16" aria-hidden="true" focusable="false" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round" ${extra}>${d}</svg>`;
export const icon = {
  more: svg('<circle cx="3.5" cy="8" r=".9" fill="currentColor" stroke="none"/><circle cx="8" cy="8" r=".9" fill="currentColor" stroke="none"/><circle cx="12.5" cy="8" r=".9" fill="currentColor" stroke="none"/>'),
  stop: svg('<rect x="4.5" y="4.5" width="7" height="7" rx="1.2" fill="currentColor" stroke="none"/>'),
  chat: svg('<path d="M3 4.2c0-.66.54-1.2 1.2-1.2h7.6c.66 0 1.2.54 1.2 1.2v5.6c0 .66-.54 1.2-1.2 1.2H7l-2.6 2.2V11h-.2C3.54 11 3 10.46 3 9.8z"/>'),
  close: svg('<path d="M4 4l8 8M12 4l-8 8"/>'),
  plus: svg('<path d="M8 3.5v9M3.5 8h9"/>'),
  chevron: svg('<path d="M6 4l4 4-4 4"/>'),
  check: svg('<path d="M3.5 8.5l3 3 6-7"/>'),
  cross: svg('<path d="M4.5 4.5l7 7M11.5 4.5l-7 7"/>'),
  dash: svg('<path d="M4.5 8h7"/>'),
  send: svg('<path d="M8 13V3.5M4 7.5l4-4 4 4"/>'),
  warn: svg('<path d="M8 2.5l6 10.5H2z"/><path d="M8 6.5v3"/><circle cx="8" cy="11.2" r=".6" fill="currentColor" stroke="none"/>'),
  reopen: svg('<path d="M3.5 8a4.5 4.5 0 1 0 1.4-3.26"/><path d="M3.5 3v2.5H6"/>'),
  activity: svg('<path d="M1.5 8.5h2.8l1.8-4 3 8 1.9-4.5h3.5"/>'),
  worktree: svg('<path d="M2.5 4.5c0-.55.45-1 1-1h2.8l1.5 1.5h4.7c.55 0 1 .45 1 1v5.5c0 .55-.45 1-1 1h-9c-.55 0-1-.45-1-1z"/>'),
  back: svg('<path d="M10 4l-4 4 4 4"/>'),
};

/* ---------------------------------------------------------------- agents */

// What an agent is doing, in words: "Editing src/x.go", "Running npm test". The hooks record a
// tool name and a short target for it (contract section 8, post-tool-use); an MCP tool reads as
// its own name.
const DOING = {
  Read: 'Reading', Edit: 'Editing', MultiEdit: 'Editing', NotebookEdit: 'Editing', apply_patch: 'Editing', Write: 'Writing',
  Bash: 'Running', PowerShell: 'Running', shell: 'Running', local_shell: 'Running', exec_command: 'Running',
  Grep: 'Searching', Glob: 'Searching', WebFetch: 'Fetching', WebSearch: 'Searching the web',
  Agent: 'Starting agent', Task: 'Starting agent', spawn_agent: 'Starting agent', collaborationspawn_agent: 'Starting agent',
  ToolSearch: 'Loading tools',
};
export function doingText(tool, target) {
  if (!tool) return '';
  const parts = String(tool).split('__');
  const verb = DOING[tool] || (parts[0] === 'mcp' && parts.length >= 3 ? parts.slice(2).join(' ').replace(/_/g, ' ') : tool);
  return `${verb} ${target || ''}`.trim();
}

export const fmtTokens = (n) => (n >= 1e6 ? (n / 1e6).toFixed(n >= 1e7 ? 0 : 1) + 'M' : n >= 1e3 ? Math.round(n / 1e3) + 'k' : String(n || 0));

/* ---------------------------------------------------------------- time */

const ms = (iso) => (iso ? Date.parse(iso) : NaN);

// Age for meta rows: "now", "4m", "2h", "3d", "5w".
export function ago(iso, now = Date.now()) {
  const t = ms(iso);
  if (!Number.isFinite(t)) return '';
  const s = Math.max(0, (now - t) / 1000);
  if (s < 60) return 'now';
  if (s < 3600) return Math.floor(s / 60) + 'm';
  if (s < 86400) return Math.floor(s / 3600) + 'h';
  if (s < 86400 * 14) return Math.floor(s / 86400) + 'd';
  return Math.floor(s / (86400 * 7)) + 'w';
}

// Elapsed for agent chips: "42s", "4m12", "1h04".
export function elapsed(iso, now = Date.now()) {
  const t = ms(iso);
  if (!Number.isFinite(t)) return '';
  const s = Math.max(0, Math.floor((now - t) / 1000));
  if (s < 60) return s + 's';
  const m = Math.floor(s / 60);
  if (m < 60) return m + 'm' + String(s % 60).padStart(2, '0');
  return Math.floor(m / 60) + 'h' + String(m % 60).padStart(2, '0');
}

export function clock(iso) {
  const t = ms(iso);
  if (!Number.isFinite(t)) return '';
  return new Date(t).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' });
}

export function fullTime(iso) {
  const t = ms(iso);
  if (!Number.isFinite(t)) return '';
  return new Date(t).toLocaleString([], { dateStyle: 'medium', timeStyle: 'short' });
}

/* ---------------------------------------------------------------- normalization */

// The store's one-line normalization (contract 1.3), so the page compares what the server keeps.
export function normLine(s) {
  return String(s ?? '')
    .replace(/[ \t\f\v]*[\r\n][\s]*/g, ' ')
    .replace(/\t/g, ' ')
    .replace(/[\u0000-\u0008\u000b-\u001f\u007f]/g, '')
    .trim();
}
export const normList = (a) => (a || []).map(normLine).filter(Boolean);
export const normConstraints = (a) => (a || []).map((c) => ({ text: normLine(c.text), source: normLine(c.source) })).filter((c) => c.text);
export const same = (a, b) => JSON.stringify(a ?? null) === JSON.stringify(b ?? null);

/* ---------------------------------------------------------------- motion */

const reduceMq = matchMedia('(prefers-reduced-motion: reduce)');
const forced = new URLSearchParams(location.search).get('motion');
export function reducedMotion() {
  if (forced === 'reduce') return true;
  if (forced === 'full') return false;
  return reduceMq.matches;
}
export function watchMotion(fn) {
  const apply = () => {
    document.documentElement.dataset.motion = reducedMotion() ? 'reduce' : 'full';
    fn && fn(reducedMotion());
  };
  reduceMq.addEventListener('change', apply);
  apply();
}

/* ---------------------------------------------------------------- toast */

let toastHost = null;
export function toast(text, { kind = 'info', ms: dur = 4200 } = {}) {
  toastHost = toastHost || document.getElementById('toasts');
  if (!toastHost) return;
  const el = h('div.toast', { class: 'is-' + kind }, text);
  toastHost.append(el);
  while (toastHost.children.length > 3) toastHost.firstElementChild.remove();
  setTimeout(() => {
    el.classList.add('is-leaving');
    setTimeout(() => el.remove(), 200);
  }, dur);
}

/* ---------------------------------------------------------------- popover */

// One floating panel at a time, anchored under (or above) an element. Closes on outside
// pointerdown, Esc, scroll of the anchor's container, or when another opens.
let current = null;
export function popover(anchor, content, { align = 'end', onClose, className = '' } = {}) {
  closePopover();
  const el = h('div.pop', { role: 'dialog', class: className || null }, content);
  document.body.append(el);
  const place = () => {
    const r = anchor.getBoundingClientRect();
    const w = el.offsetWidth, ht = el.offsetHeight;
    const vw = document.documentElement.clientWidth, vh = innerHeight;
    let x = align === 'end' ? r.right - w : r.left;
    x = Math.max(8, Math.min(x, vw - w - 8));
    let y = r.bottom + 6;
    if (y + ht > vh - 8) y = Math.max(8, r.top - ht - 6);
    el.style.left = x + 'px';
    el.style.top = y + 'px';
  };
  place();
  const onDown = (e) => { if (!el.contains(e.target) && !anchor.contains(e.target)) closePopover(); };
  const onKey = (e) => { if (e.key === 'Escape') { e.stopPropagation(); closePopover(); anchor.focus({ preventScroll: true }); } };
  const onScroll = (e) => { if (!el.contains(e.target)) closePopover(); };
  setTimeout(() => document.addEventListener('pointerdown', onDown, true), 0);
  document.addEventListener('keydown', onKey, true);
  document.addEventListener('scroll', onScroll, true);
  window.addEventListener('resize', closePopover);
  anchor.setAttribute('aria-expanded', 'true');
  current = {
    el,
    anchor,
    place,
    close() {
      document.removeEventListener('pointerdown', onDown, true);
      document.removeEventListener('keydown', onKey, true);
      document.removeEventListener('scroll', onScroll, true);
      window.removeEventListener('resize', closePopover);
      anchor.setAttribute('aria-expanded', 'false');
      el.remove();
      onClose && onClose();
    },
  };
  const first = el.querySelector('button:not([disabled]), input, textarea');
  if (first) first.focus({ preventScroll: true });
  return current;
}
export function closePopover() {
  const c = current;
  current = null;
  if (c) c.close();
}
export const popoverOpen = () => !!current;
export const popoverEl = () => (current ? current.el : null);

// A menu: a list of {label, onSelect, danger, disabled, hint} items inside a popover.
export function menu(anchor, items, opts) {
  const list = h('div.menu', { role: 'menu' },
    items.map((it) => it === '-' ? h('div.menu-sep', { role: 'separator' }) : h('button.menu-item', {
      type: 'button',
      role: 'menuitem',
      class: it.danger ? 'is-danger' : null,
      disabled: it.disabled || null,
      onclick: (e) => { e.stopPropagation(); if (it.keepOpen) it.onSelect(e); else { closePopover(); it.onSelect(e); } },
    }, h('span', null, it.label), it.hint ? h('span.menu-hint', null, it.hint) : null)));
  list.addEventListener('keydown', (e) => {
    const btns = [...list.querySelectorAll('.menu-item:not([disabled])')];
    const i = btns.indexOf(document.activeElement);
    if (e.key === 'ArrowDown') { e.preventDefault(); btns[(i + 1) % btns.length]?.focus(); }
    if (e.key === 'ArrowUp') { e.preventDefault(); btns[(i - 1 + btns.length) % btns.length]?.focus(); }
  });
  return popover(anchor, list, opts);
}

/* ---------------------------------------------------------------- textarea autosize */

export function autosize(ta) {
  // Measuring a hidden textarea gives 0; leave it at its natural height until it shows.
  // scrollHeight leaves out the border, which border-box sizing counts in the height.
  const fit = () => {
    ta.style.height = 'auto';
    const sh = ta.scrollHeight;
    if (!sh) return;
    ta.style.height = sh + (ta.offsetHeight - ta.clientHeight) + 'px';
    ta.style.overflowY = ta.scrollHeight > ta.clientHeight + 1 ? 'auto' : 'hidden';
  };
  ta.addEventListener('input', fit);
  ta.fit = fit;
  requestAnimationFrame(fit);
  return fit;
}

/* ---------------------------------------------------------------- minimal markdown */

// Chat replies: paragraphs, bullet and numbered lists, fenced code, inline code, bold. doc: a
// whole document (a landed .md file, an agent's report) also gets headings, quotes, rules,
// tables, links, and soft-wrapped lines. Everything is escaped first; nothing from the text
// becomes markup on its own.
export function markdown(text, { doc = false } = {}) {
  if (doc) return markdownDoc(String(text || '').replace(/\r\n?/g, '\n').split('\n'));
  const out = [];
  const blocks = String(text || '').replace(/\r\n/g, '\n').split(/```/);
  blocks.forEach((b, i) => {
    if (i % 2 === 1) {
      const body = b.replace(/^[^\n]*\n/, '');
      out.push('<pre><code>' + esc(body.replace(/\n$/, '')) + '</code></pre>');
      return;
    }
    for (const para of b.split(/\n{2,}/)) {
      const lines = para.split('\n').filter((l) => l.trim());
      if (!lines.length) continue;
      if (lines.every((l) => /^\s*[-*]\s+/.test(l))) {
        out.push('<ul>' + lines.map((l) => '<li>' + inline(l.replace(/^\s*[-*]\s+/, '')) + '</li>').join('') + '</ul>');
      } else if (lines.every((l) => /^\s*\d+[.)]\s+/.test(l))) {
        out.push('<ol>' + lines.map((l) => '<li>' + inline(l.replace(/^\s*\d+[.)]\s+/, '')) + '</li>').join('') + '</ol>');
      } else {
        out.push('<p>' + lines.map(inline).join('<br>') + '</p>');
      }
    }
  });
  return out.join('');
}
function inline(s, doc = false) {
  const out = esc(s)
    .replace(/`([^`]+)`/g, '<code>$1</code>')
    .replace(/\*\*([^*]+)\*\*/g, '<strong>$1</strong>');
  if (!doc) return out;
  // Web links open in a new tab; a link to a path inside the project keeps only its text.
  return out
    .replace(/(^|[\s(])\*([^*\s][^*]*?)\*(?=[\s).,;:!?]|$)/g, '$1<em>$2</em>')
    .replace(/\[([^\]]+)\]\((https?:\/\/[^\s)]+)\)/g, '<a href="$2" target="_blank" rel="noreferrer noopener">$1</a>')
    .replace(/\[([^\]]+)\]\([^\s)]+\)/g, '$1');
}

const LIST_ITEM = /^(\s*)([-*+]|\d+[.)])\s+(.*)$/;
const TABLE_SEP = /^\s*\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$/;
const cells = (l) => l.trim().replace(/^\|/, '').replace(/\|$/, '').split('|').map((c) => c.trim());

// Line by line, as a document reads: a heading, rule, quote, table, or list ends the paragraph
// before it, and a paragraph's lines join with spaces. A document's # heading renders one level
// down, since the drawer already has a title.
function markdownDoc(lines) {
  const out = [];
  let i = 0;
  while (i < lines.length) {
    const line = lines[i];
    let m;
    if (/^\s*```/.test(line)) {
      const body = [];
      i++;
      while (i < lines.length && !/^\s*```/.test(lines[i])) body.push(lines[i++]);
      i++;
      out.push('<pre><code>' + esc(body.join('\n')) + '</code></pre>');
    } else if (!line.trim()) {
      i++;
    } else if ((m = /^(#{1,6})\s+(.*?)\s*#*\s*$/.exec(line))) {
      const n = Math.min(6, m[1].length + 1);
      out.push(`<h${n}>${inline(m[2], true)}</h${n}>`);
      i++;
    } else if (/^\s*([-*_])(\s*\1){2,}\s*$/.test(line)) {
      out.push('<hr>');
      i++;
    } else if (/^\s*>/.test(line)) {
      const q = [];
      while (i < lines.length && /^\s*>/.test(lines[i])) q.push(lines[i++].replace(/^\s*>\s?/, ''));
      out.push('<blockquote>' + markdownDoc(q) + '</blockquote>');
    } else if (/^\s*\|/.test(line) && i + 1 < lines.length && TABLE_SEP.test(lines[i + 1])) {
      const head = cells(line);
      const rows = [];
      i += 2;
      while (i < lines.length && /^\s*\|/.test(lines[i])) rows.push(cells(lines[i++]));
      out.push('<div class="md-table"><table><thead><tr>' + head.map((c) => '<th>' + inline(c, true) + '</th>').join('') + '</tr></thead><tbody>'
        + rows.map((r) => '<tr>' + head.map((_, j) => '<td>' + inline(r[j] || '', true) + '</td>').join('') + '</tr>').join('')
        + '</tbody></table></div>');
    } else if (LIST_ITEM.test(line)) {
      const tag = /^\s*\d/.test(line) ? 'ol' : 'ul';
      const items = [];
      while (i < lines.length && lines[i].trim()) {
        const lm = LIST_ITEM.exec(lines[i]);
        if (lm) items.push({ nested: lm[1].replace(/\t/g, '  ').length >= 2, text: lm[3] });
        else if (items.length && /^\s/.test(lines[i])) items[items.length - 1].text += ' ' + lines[i].trim();
        else break;
        i++;
      }
      out.push(`<${tag}>` + items.map((it) => `<li${it.nested ? ' class="is-nested"' : ''}>${inline(it.text, true)}</li>`).join('') + `</${tag}>`);
    } else {
      const para = [line.trim()];
      i++;
      while (i < lines.length && lines[i].trim() && !/^\s*(```|#{1,6}\s|>|\|)/.test(lines[i]) && !LIST_ITEM.test(lines[i])) para.push(lines[i++].trim());
      out.push('<p>' + inline(para.join(' '), true) + '</p>');
    }
  }
  return out.join('');
}

export const kid = (id) => 'k' + id;
