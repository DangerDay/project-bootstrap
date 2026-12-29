// Plays cats.js on a stub page with a fixed clock and a seeded Math.random, so a minute of board
// time takes a moment and every run is the same. Usage: node cats_test.mjs <path to cats.js>
import assert from 'node:assert/strict';
import fs from 'node:fs';

let now = 0, frames = [], timers = [], listeners = {};
let seed = 1;
Math.random = () => { seed = (seed * 48271) % 2147483647; return seed / 2147483647; };
const put = (k, v) => Object.defineProperty(globalThis, k, { value: v, configurable: true, writable: true });
const noop = () => {};
const context = () => new Proxy({}, { get: (t, k) => (k in t ? t[k] : k === 'measureText' ? () => ({ width: 30 }) : noop), set: (t, k, v) => { t[k] = v; return true; } });
const element = () => ({ width: 0, height: 0, style: {}, dataset: {}, setAttribute: noop, getContext: context });
// capture listeners run before the others, as they do on a page
const listen = { addEventListener: (k, f, capture) => { const l = (listeners[k] ||= []); if (capture) l.unshift(f); else l.push(f); }, removeEventListener: noop };
put('performance', { now: () => now });
put('requestAnimationFrame', (f) => { frames.push(f); return frames.length; });
put('cancelAnimationFrame', noop);
put('setTimeout', (f, ms) => timers.push({ f, at: now + ms }));
put('clearTimeout', (id) => { if (timers[id - 1]) timers[id - 1].f = null; });
put('localStorage', { getItem: () => '1', setItem: noop });
put('window', { devicePixelRatio: 1, innerHeight: 900, ...listen });
put('document', { hidden: false, body: {}, documentElement: { clientWidth: 1200, style: {}, dataset: { theme: 'light' }, ...listen }, createElement: element, createRange: () => ({}), ...listen });

const src = fs.readFileSync(process.argv[2], 'utf8');
const { createCats, catKit } = await import('data:text/javascript;base64,' + Buffer.from(src).toString('base64'));

// The page's own keyboard shortcuts, taken from app.js as they are.
const app = fs.readFileSync(new URL('../app.js', import.meta.url), 'utf8');
const onKeySrc = app.match(/^function onKey\(e\) \{\r?\n[\s\S]*?^\}/m)[0];
const pageKeys = (actions) => new Function('actions', '$', 'popoverOpen', 'board', 'drawer', 'store', onKeySrc + '\nreturn onKey;')(
  actions, () => ({ hidden: true }), () => false, {}, {}, { ui: {} });

const rect = (left, top, right, bottom) => ({ left, top, right, bottom, width: right - left, height: bottom - top });
const LANES = ['ready', 'in_flight', 'waiting_on_me', 'done'];
const lanes = LANES.map((lane, i) => ({ lane, rect: rect(12 + i * 296, 60, 12 + i * 296 + 284, 890) }));
const card = (id, lane, top) => { const l = lanes[LANES.indexOf(lane)].rect; return { id, lane, rect: rect(l.left + 8, top, l.right - 8, top + 110) }; };
const CARDS = [card('r1', 'ready', 110), card('f1', 'in_flight', 110), card('f2', 'in_flight', 230), card('w1', 'waiting_on_me', 110), card('d1', 'done', 110)];

function start(s, opts = {}) {
  seed = s; frames = []; timers = []; listeners = {};
  const saved = [], added = [];
  document.addEventListener('keydown', pageKeys({ quickAdd: () => added.push(now) })); // before the cats, as in app.js
  const cats = createCats({
    canvas: element(), roster: [{ name: 'Miso', coat: 'black', personality: 'curious' }, { name: 'Bean', coat: 'calico', personality: 'curious' }],
    board: { getCards: () => CARDS, getLanes: () => lanes, getAvoidRects: () => [rect(0, 0, 1200, 50)], subscribe: () => noop },
    settings: opts, now: () => new Date(2026, 5, 10, 12, 0), onRosterChange: (r) => saved.push(r),
  });
  const run = (seconds, until) => {
    for (let i = 0; i < seconds * 30; i++) {
      now += 1000 / 30;
      for (const t of timers) if (t.f && t.at <= now) { const f = t.f; t.f = null; f(); }
      const due = frames; frames = [];
      for (const f of due) f(now);
      const d = cats.debug();
      if (until && until(d)) return d;
    }
    return until ? null : cats.debug();
  };
  const send = (k, e) => { for (const f of listeners[k] || []) f(e); };
  const press = (key, o = {}) => {
    const e = { key, target: null, defaultPrevented: false, preventDefault() { this.defaultPrevented = true; }, ...o };
    send('keydown', e);
    return e;
  };
  const type = (text, o) => { for (const ch of text) { now += 100; press(ch, o); } };
  return { cats, run, send, saved, press, type, added };
}
const by = (d, name) => d.cats.find((c) => c.name === name);
const only = (B, name) => { assert.ok(B.cats.spawn({ regular: name, noKitten: true }), name + ' arrives'); };

const tests = {
  'the named visitors turn up by themselves, one of each, and are never saved'() {
    const seen = new Set();
    for (let s = 1; s <= 12; s++) {
      const B = start(s * 7919);
      B.run(400, (d) => {
        const names = d.cats.filter((c) => c.name).map((c) => c.name);
        assert.equal(new Set(names).size, names.length, 'no cat is here twice: ' + names);
        names.forEach((n) => seen.add(n));
        return false;
      });
      assert.deepEqual(B.cats.roster().map((r) => r.name), ['Miso', 'Bean']);
      assert.equal(B.saved.length, 0);
    }
    for (const n of ['Buster', 'Korben', 'Z', 'Lucy']) assert.ok(seen.has(n), n + ' never came: ' + [...seen]);
  },
  'asking twice does not bring a second one'() {
    const B = start(5);
    only(B, 'Lucy');
    assert.equal(B.cats.spawn({ regular: 'Lucy' }), null);
  },
  'typing a name brings that cat, and typing it again does not bring a second one'() {
    for (const name of ['Buster', 'Korben', 'Z', 'Lucy']) {
      for (const text of [name.toLowerCase(), name.toUpperCase()]) {
        const B = start(3);
        B.type(text);
        const here = () => B.cats.debug().cats.filter((c) => c.name === name).length;
        assert.equal(here(), 1, text + ' brings ' + name);
        B.type(text);
        assert.equal(here(), 1, text + ' again');
        assert.equal(B.added.length, 0, text + ' leaves the add-card box shut');
      }
    }
  },
  'a name still counts after other letters, and brings a cat to a full board'() {
    const B = start(3);
    B.type('buster'); B.type('z'); B.type('lucy');
    B.type('kkorben');
    assert.ok(by(B.cats.debug(), 'Korben'));
    assert.equal(B.added.length, 0);
  },
  'n still opens the add-card box whenever it does not finish a name'() {
    const B = start(3);
    B.type('n');
    assert.equal(B.added.length, 1, 'by itself');
    B.type('N');
    assert.equal(B.added.length, 2, 'as a capital');
    B.type('korbn');
    assert.equal(B.added.length, 3, 'after a near miss');
    B.type('korbe'); now += 5000; B.type('n');
    assert.equal(B.added.length, 4, 'long after a half-typed name');
    B.type('korben');
    assert.equal(B.added.length, 4, 'but not at the end of the name');
    B.type('n');
    assert.equal(B.added.length, 5, 'and again right after it');
  },
  'with the cats off, n is only the shortcut'() {
    const B = start(3);
    B.cats.setEnabled(false);
    B.type('korben');
    assert.equal(B.added.length, 1);
    assert.equal(by(B.cats.debug(), 'Korben'), undefined);
  },
  'undo, a held key and typing in a text box call nobody'() {
    const B = start(3);
    B.press('z', { ctrlKey: true }); B.press('z', { metaKey: true }); B.press('z', { repeat: true });
    B.type('lucy', { target: { tagName: 'INPUT' } });
    assert.equal(B.cats.debug().cats.length, 0);
  },
  'Z is bigger than Lucy in every pose, on the same floor line'() {
    const kit = catKit({ k: 1 });
    for (const p of ['sit', 'stand', 'walk', 'run', 'crouch', 'loaf', 'sleep']) {
      const z = kit.frame({ p, g: 'big' }, 'gray', 'y'), usual = kit.frame({ p }, 'gray', 'y'), lucy = kit.frame({ p, g: 'small' }, 'silver', 'b');
      assert.ok(z.w > usual.w && usual.w > lucy.w, `${p} widths ${z.w} ${usual.w} ${lucy.w}`);
      assert.ok(z.h > lucy.h, `${p} heights ${z.h} ${lucy.h}`);
      assert.equal(z.h - z.gy, usual.h - usual.gy, p + ' stands on the floor line');
      assert.equal(lucy.h - lucy.gy, usual.h - usual.gy, p + ' stands on the floor line');
    }
  },
  'Korben walks over to a wheel, runs on it, and it goes away again'() {
    const B = start(11);
    only(B, 'Korben');
    const near = B.run(40, (d) => d.wheel && !d.wheel.riding);
    assert.ok(near, 'a wheel turns up before he is on it');
    const on = B.run(40, (d) => d.wheel && d.wheel.riding && d.wheel.dist > 300);
    assert.ok(on, 'he runs');
    assert.equal(by(on, 'Korben').pose, 'run');
    assert.ok(Math.abs(by(on, 'Korben').x - on.wheel.x) <= 1, 'in the middle of it');
    const off = B.run(40, (d) => !d.wheel);
    assert.ok(off, 'the wheel goes');
    assert.notEqual(by(off, 'Korben').st, 'wheel');
  },
  'Z climbs onto the card being worked on, loafs, then naps'() {
    const B = start(23);
    B.cats.emit('agent:note', { id: 'f1' });
    only(B, 'Z');
    const lap = B.run(90, (d) => by(d, 'Z').st === 'lap');
    assert.ok(lap, 'he settles');
    assert.equal(by(lap, 'Z').card, 'f1');
    assert.equal(by(lap, 'Z').pose, 'loaf');
    assert.deepEqual(lap.restClash, [], 'and covers no card content');
    const nap = B.run(40, (d) => by(d, 'Z').st === 'sleep');
    assert.equal(by(nap, 'Z').card, 'f1');
    assert.deepEqual(nap.restClash, []);
  },
  'both gray cats drop everything for the laser, Lucy faster'() {
    const speed = {};
    for (const name of ['Z', 'Lucy']) {
      const B = start(31);
      only(B, name);
      if (name === 'Z') assert.ok(B.run(90, (d) => by(d, 'Z').st === 'lap'));
      else B.run(12);
      const from = by(B.cats.debug(), name).x, x = from > 600 ? 4 : 1190; // the outer gutter on the far side
      B.send('keydown', { key: 'Shift', target: null });
      B.send('pointermove', { clientX: x, clientY: 600, shiftKey: true });
      const run = B.run(8, (d) => by(d, name).st === 'chase' && by(d, name).pose === 'run');
      assert.ok(run, name + ' runs for it');
      const later = B.run(1);
      speed[name] = Math.abs(by(later, name).x - by(run, name).x);
      assert.ok(B.run(25, (d) => Math.abs(by(d, name).x - x) < 80), name + ' gets there');
      B.send('keyup', { key: 'Shift' });
      B.run(6);
      assert.notEqual(by(B.cats.debug(), name).st, 'chase');
    }
    assert.ok(speed.Lucy > speed.Z * 1.3, JSON.stringify(speed));
  },
  'with reduced motion there is no wheel, and Z still finds his card'() {
    const B = start(41, { reducedMotion: true });
    only(B, 'Korben'); only(B, 'Z');
    const lap = B.run(60, (d) => { assert.equal(d.wheel, null); return by(d, 'Z').st === 'lap'; });
    assert.ok(lap);
  },
};

let failed = 0;
for (const [name, fn] of Object.entries(tests)) {
  try { fn(); console.log('ok   ' + name); } catch (e) { failed++; console.log('FAIL ' + name + '\n' + e.stack); }
}
process.exitCode = failed ? 1 : 0;
