// api.js: the token, JSON requests, and the live event stream (contract sections 5 and 6).

const TOKEN_KEY = 'agent-kanban-token';
const BOARD_KEY = 'agent-kanban-board';  // the id of the board this tab shows (contract section 5.1)
const HEADER = 'X-Agent-Kanban-Token';

// Event types the page listens for. SSE delivers named events only to named listeners.
export const EVENT_TYPES = [
  'card.created', 'card.updated', 'card.moved', 'card.deleted',
  'agent.started', 'agent.stopped', 'agent.activity', 'agent.note', 'agent.phase', 'agent.stale',
  'verify.result', 'stop.requested', 'git.activity', 'worktree.leftovers',
  'orchestrator.connected', 'orchestrator.disconnected',
  'chat.message', 'chat.delta', 'chat.state', 'cost.updated', 'settings.updated',
  'server.resync', 'server.hello', 'orchestrator.seen', 'orchestrator.activity', 'usage.updated', 'branches.updated',
  'server.ping',
];

export class ApiError extends Error {
  constructor(status, body) {
    const e = (body && body.error) || {};
    super(e.message || `request failed (${status})`);
    this.status = status;
    this.code = e.code || (status === 0 ? 'network' : 'internal');
    this.card = e.card || null;
  }
}

let token = '';
let onUnauthorized = async () => false;

// The launcher opens /#token=<t>. Move it to sessionStorage and out of the address bar. A tab
// opened that way is for whatever board serves it, so it forgets the board it showed before.
export function initToken() {
  const m = /(?:^|[#&])token=([^&]+)/.exec(location.hash);
  if (m) {
    token = decodeURIComponent(m[1]);
    try { sessionStorage.setItem(TOKEN_KEY, token); sessionStorage.removeItem(BOARD_KEY); } catch { /* storage blocked: keep it in memory */ }
    history.replaceState(null, '', location.pathname + location.search);
  } else {
    try { token = sessionStorage.getItem(TOKEN_KEY) || ''; } catch { token = ''; }
  }
  return token;
}
export const hasToken = () => !!token;
// A token from /api/session replaces this tab's, here and in sessionStorage, so F5 keeps it.
export function setToken(t) {
  token = t || '';
  try { sessionStorage.setItem(TOKEN_KEY, token); } catch { /* storage blocked: keep it in memory */ }
}
// The board this tab showed, {id, project}, kept across F5 so a reload does not pick up another
// project's board that took this port; null for a new tab.
export function knownBoard() {
  try {
    const v = JSON.parse(sessionStorage.getItem(BOARD_KEY) || 'null');
    return v && v.id ? v : null;
  } catch { return null; }
}
export function setKnownBoard(id, project) {
  if (!id) return;
  try { sessionStorage.setItem(BOARD_KEY, JSON.stringify({ id, project: project || '' })); } catch { /* storage blocked: the check lasts this visit */ }
}
// fn(err, where, again) resolves true once the page holds a fresh token; again is set when a
// request already retried with one and still got a 401.
export function setUnauthorizedHandler(fn) { onUnauthorized = fn; }

// One JSON request. A 401 asks the page to renew the token and then retries once; a 401 that
// raced a renewal another request already made just retries. quiet leaves a 401 to the caller.
export async function request(method, path, body, { retried = false, quiet = false } = {}) {
  const used = token;
  const opts = { method, headers: { [HEADER]: token } };
  if (body !== undefined) {
    opts.headers['Content-Type'] = 'application/json';
    opts.body = JSON.stringify(body);
  }
  let res;
  try {
    res = await fetch(path, opts);
  } catch {
    throw new ApiError(0, { error: { code: 'network', message: 'The board server is not answering.' } });
  }
  if (res.status === 204) return null;
  let data = null;
  try { data = await res.json(); } catch { data = null; }
  if (!res.ok) {
    const err = new ApiError(res.status, data);
    if (res.status === 401 && !quiet) {
      const where = `401 on ${path.split('?')[0]}`;
      if (!retried && token && used !== token) return request(method, path, body, { retried: true });
      if (!retried && (await onUnauthorized(err, where, false))) return request(method, path, body, { retried: true });
      if (retried) onUnauthorized(err, where, true);
    }
    throw err;
  }
  return data;
}

// The token this tab should use, straight from the server: no token needed, and the server
// answers same-origin requests only. Resolves {token, pid, instance, board, project}; a refusal
// is a 403.
export async function session() {
  let res;
  try {
    res = await fetch('/api/session', { cache: 'no-store', headers: { Accept: 'application/json' } });
  } catch {
    throw new ApiError(0, { error: { code: 'network', message: 'The board server is not answering.' } });
  }
  let data = null;
  try { data = await res.json(); } catch { data = null; }
  if (!res.ok) throw new ApiError(res.status, data);
  return data;
}

export const api = {
  board: () => request('GET', '/api/board'),
  health: () => request('GET', '/api/health'),
  card: (id) => request('GET', `/api/cards/${id}`),
  create: (body) => request('POST', '/api/cards', body),
  patch: (id, set, base) => request('PATCH', `/api/cards/${id}`, { set, base }),
  ready: (id) => request('POST', `/api/cards/${id}/ready`, {}),
  remove: (id) => request('DELETE', `/api/cards/${id}`),
  move: (id, before) => request('POST', `/api/cards/${id}/move`, { before }),
  stop: (id, then) => request('POST', `/api/cards/${id}/stop`, { then }),
  reopen: (id) => request('POST', `/api/cards/${id}/reopen`, {}),
  // Review: mark one or every landed card reviewed (to Done), or send one back as a new Ready
  // card carrying the note as its why (a draft unless ready).
  reviewed: (id) => request('POST', `/api/cards/${id}/reviewed`, {}),
  reviewedAll: () => request('POST', '/api/review/reviewed-all', {}),
  sendBack: (id, note, ready) => request('POST', `/api/cards/${id}/send-back`, note ? { note, ready: !!ready } : { ready: !!ready }),
  answer: (id, option, note) => request('POST', `/api/cards/${id}/answer`, note ? { option, note } : { option }),
  // A task waiting on the user: an option, a one-line note, or both. It goes back to Ready.
  reply: (id, option, note) => request('POST', `/api/cards/${id}/reply`, { ...(option ? { option } : {}), ...(note ? { note } : {}) }),
  chat: (id) => request('GET', `/api/cards/${id}/chat`),
  // model "orchestrator" runs this one card agent turn on the orchestrator's model (think harder).
  say: (id, text, model) => request('POST', `/api/cards/${id}/chat`, model ? { text, model } : { text }),
  settings: (body) => request('PATCH', '/api/settings', body),
  // The Status panel: today's counts, the orchestrator, the last hour, and plan usage (plus the
  // recent lines {at, kind, card, title, text}, newest first, which the panel no longer shows).
  activity: (limit = 40) => request('GET', `/api/activity?limit=${limit}`),
  // What the hooks saw a card's agents do, {items}, the newest limit lines oldest first: tool
  // steps, their messages, the final report, and each stop. No model call makes any of it.
  cardActivity: (id, limit = 200) => request('GET', `/api/cards/${id}/activity?limit=${limit}`),
  // What a landed card's commit changed, {base, tip, files, truncated}, then one changed file as
  // its diff or its content at the landed commit, {path, view, text, truncated, binary}.
  changes: (id) => request('GET', `/api/cards/${id}/changes`),
  changedFile: (id, path, view) => request('GET', `/api/cards/${id}/changes/file?path=${encodeURIComponent(path)}&view=${view}`),
};

// The live stream, one EventSource at a time. EventSource cannot set headers, so the token rides
// as ?token= (contract 5.1). The browser resends Last-Event-ID on its own reconnects; after a
// hard failure the stream is rebuilt with after=<last seq> so nothing is missed.
//
// When the stream drops, health decides what happened. A 401 or 403, a server.hello or health
// from another pid or instance, or no answer for about ten seconds: onLost(reason), and the
// stream holds until the page either reset()s it (it found the current token at /api/session)
// or close()s it (its gate). Only the current EventSource may report anything; a superseded one
// is closed on sight, so a dead stream never stays open counting this tab as connected.
//
// Each EventSource has its own random id (?stream=). The server pings it as server.ping about
// every 15 s and the current stream answers with GET /api/health?stream=<id>; a stream that stops
// answering (a leaked one) is closed by the server and stops counting as a tab.
const DEV = /[?&](mock|debug)\b/.test(location.search);
const streamId = () => {
  const b = new Uint8Array(12);
  crypto.getRandomValues(b);
  return 's' + Array.from(b, (x) => x.toString(16).padStart(2, '0')).join('');
};
export function connectEvents({ after, server, onEvent, onOpen, onDown, onLost }) {
  let es = null;
  let lastSeq = after || 0;
  let timer = 0;
  let probeTimer = 0;
  let misses = 0;
  // The server this stream belongs to: from /api/session when the page has it, else the first
  // server.hello.
  let ident = { pid: (server && server.pid) || 0, instance: (server && server.instance) || '' };
  let closed = false;                     // close(): for good
  let held = false;                       // lost: waiting for reset() or close()

  const stop = () => {
    clearTimeout(timer);
    clearTimeout(probeTimer);
    timer = probeTimer = 0;
    if (es) { es.close(); es = null; }
  };
  const lose = (reason) => {
    if (closed || held) return;
    held = true;
    stop();
    onLost && onLost(reason);
  };
  // Which part of the server's identity moved, if any: the instance id, else the pid.
  const moved = (x) => {
    if (!x) return '';
    if (ident.instance && x.instance && x.instance !== ident.instance) return 'instance';
    if (ident.pid && x.pid && x.pid !== ident.pid) return 'pid';
    return '';
  };
  const learn = (x) => {
    if (x && x.pid) ident.pid = x.pid;
    if (x && x.instance) ident.instance = x.instance;
  };

  const open = () => {
    timer = 0;
    if (closed || held) return;
    if (es) {
      if (DEV) console.warn('agent-kanban: the stream was asked to open while one is open; kept the open one');
      return;
    }
    const sid = streamId();
    const src = new EventSource(`/api/events?token=${encodeURIComponent(token)}&after=${lastSeq}&stream=${sid}`);
    es = src;
    src.onopen = () => {
      if (src !== es) { src.close(); return; }
      misses = 0;
      onOpen && onOpen();
    };
    src.onerror = () => {
      // Close rather than let the browser retry every few seconds; the health probe decides when
      // to reopen, which keeps a stopped server from flooding the console with refused requests.
      src.close();
      if (src !== es) return;
      es = null;
      if (closed || held) return;
      onDown && onDown(true);
      probe(1000);
    };
    for (const type of EVENT_TYPES) {
      src.addEventListener(type, (m) => {
        if (src !== es) { src.close(); return; }
        let ev;
        try { ev = JSON.parse(m.data); } catch { return; }
        // Logged events carry the whole log line; ephemeral ones carry only their data.
        if (!ev || typeof ev !== 'object') return;
        if (!ev.type) ev = { type, data: ev };
        // The heartbeat is the stream's own business: answer it, and only on this stream.
        if (type === 'server.ping') {
          if (ev.data && ev.data.stream && ev.data.stream !== sid) return;
          request('GET', `/api/health?stream=${sid}`, undefined, { quiet: true }).then((h) => {
            if (src !== es) return;
            const what = moved(h);
            if (what) lose(`new server ${what} on /api/health`);
          }, (err) => {
            if (src !== es) return;
            if (err.status === 401 || err.status === 403) lose(`${err.status} answering server.ping`);
          });
          return;
        }
        if (type === 'server.hello' && ev.data) {
          const what = moved(ev.data);
          if (what) { lose(`new server ${what} in server.hello`); return; }
          learn(ev.data);
        }
        if (m.lastEventId) {
          const n = Number(m.lastEventId);
          if (Number.isFinite(n)) lastSeq = Math.max(lastSeq, n);
        }
        onEvent(ev);
      });
    }
  };

  // Ask health while the stream is down: about 1, 2, 3, 4 s apart, so a stopped server is found
  // within about ten seconds and a brief blip recovers on its own.
  const probe = (delay) => {
    if (closed || held || probeTimer) return;
    probeTimer = setTimeout(async () => {
      probeTimer = 0;
      if (closed || held || es) { misses = 0; return; }
      try {
        const h = await request('GET', '/api/health', undefined, { quiet: true });
        if (closed || held) return;
        const what = moved(h);
        if (what) { lose(`new server ${what} on /api/health`); return; }
        learn(h);
        misses = 0;
        if (!es && !timer) timer = setTimeout(open, 250);
      } catch (err) {
        if (closed || held) return;
        if (err.status === 401 || err.status === 403) { lose(`stream dropped, then ${err.status} on /api/health`); return; }
        misses += 1;
        if (misses >= 4) { lose('stream dropped, no answer from /api/health'); return; }
        probe(1000 * (misses + 1));
      }
    }, delay);
  };

  open();
  return {
    close() { closed = true; stop(); },
    seen(seq) { if (seq > lastSeq) lastSeq = seq; },
    // Reopen from seq: after a resync, or once the page holds the current token (server is its
    // {pid, instance} from /api/session). Whatever was open or pending is dropped first.
    reset(seq, server) {
      if (closed) return;
      stop();
      held = false;
      misses = 0;
      if (typeof seq === 'number') lastSeq = seq;
      if (server) ident = { pid: server.pid || 0, instance: server.instance || '' };
      open();
    },
    // Whether an EventSource is open or connecting right now (for tests and the dev console).
    get live() { return !!es; },
  };
}
