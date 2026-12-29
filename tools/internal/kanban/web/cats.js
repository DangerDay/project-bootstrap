// cats.js: ANSI-style board cats for agent-kanban.
// One fixed full-viewport canvas (pointer-events:none), sprites authored as text grids,
// baked once per theme to offscreen canvases and drawn at an integer scale with smoothing off.
// No dependencies, no assets. Pure frontend, zero tokens.
//
// createCats({ canvas, board, settings, roster, onRosterChange }) returns
//   { destroy, setEnabled, setCalm, setSound, setTheme, emit }
// plus optional extras used by the demo and tests:
//   setReducedMotion(bool|null), spawn(opts), clear(), stats(), hit(x, y), debug(), roster(),
//   scene(name, { frame }) for staged screenshots (mock and demo only; see 'frozen scenes')

const HINT_KEY = 'kanban.cats.hint';
const MOUSE_KEY = 'kanban.cats.mouse';
const NAMES = ['Miso', 'Pixel', 'Biscuit', 'Toast', 'Nacho', 'Pickle', 'Mochi', 'Waffles', 'Sprout', 'Bean', 'Ziggy', 'Tofu'];
const COAT_NAMES = ['orange', 'gray', 'tuxedo', 'calico', 'black'];
const PERSONALITIES = ['sleepy', 'curious', 'zoomies'];
// Buster was a real tuxedo with a white blaze, a chill cat who always wore a hat. He visits every
// board, never two of him at once: about one arrival in three, in a random hat each visit. He is
// not part of a board's roster.
const BUSTER = { name: 'Buster', coat: 'tuxedo', eyes: 'g', personality: 'sleepy', mark: 'blaze', odds: 0.33 };
// Three more real cats who visit every board the same way, one of each at most, and are not part of
// a board's roster either. own is what each one comes to do; fan is how a cat takes to the laser.
const REGULARS = [
  { name: 'Korben', coat: 'orange', eyes: 'g', personality: 'zoomies', own: 'wheel' },
  { name: 'Z', coat: 'gray', eyes: 'y', personality: 'sleepy', size: 'big', own: 'lap', fan: { speed: 62, reach: 40, wiggle: 1.1, lift: 4 } },
  { name: 'Lucy', coat: 'silver', eyes: 'b', personality: 'curious', size: 'small', own: 'wander', fan: { speed: 105, reach: 20, wiggle: 0.45, lift: 11 } },
];
const CALL_GAP = 3000; // ms between letters before a half-typed name is forgotten
const REGULAR_ODDS = 0.45; // of the arrivals that are not Buster
const KONAMI = ['ArrowUp', 'ArrowUp', 'ArrowDown', 'ArrowDown', 'ArrowLeft', 'ArrowRight', 'ArrowLeft', 'ArrowRight', 'b', 'a'];
const RAINBOW = ['#e5534b', '#e8923a', '#f0c040', '#6ac46a', '#5b8def', '#9b6bdf'];
// the Konami cat's trail: six one-pixel bands from the middle of its body, 60 pixels long
export const RAINBOW_TRAIL = RAINBOW;

// Motion in css px and seconds, shared by the board and the showcase. Leg frames come from the
// distance moved (walk: 1 sprite px a frame, run 3, climb 2), so speeds can change freely
// without paws sliding.
export const MOTION = {
  walk: 20, hurry: 40, run: 75, flee: 85, climb: 28, down: 22,
  walkStep: 1, runStep: 3, climbStep: 2,
  crouch: 0.32, leap: 0.3, cling: 0.4, pull: 0.24, land: 0.22,
  // reach: the highest a jump lifts the hind paws, about three and a half sitting heights
  reach: 120, dropMax: 44, gravity: 1500, terminal: 700,
};

/* ------------------------------------------------------------------ cat art */
// Cats are composed from fill-only parts (head, body, legs, tail). After compositing, one
// outline ring is generated around the whole silhouette, so every pose has a single clean
// edge and parts never show seams. Accessories are composed in before the outline, so a hat
// or scarf always sits on the cat. Every part faces left; right-facing frames are mirrored.
// Fill letters: o fur, s far-side fur, w white fur, 1 2 calico patches (plain fur on other
// coats), 3 4 tabby stripes (patches on calicos), 5 a tabby stripe (plain on calicos),
// c closed-eye line, i inner ear, n nose,
// e eye, K ink. Accessory letters: r R red, y Y yellow, b B blue, u U purple, W white trim,
// g G green, h H brown, p P pink, a A silver, x black, t T straw.

const PART = {};
const part = (name, rows, meta) => { PART[name] = { rows, w: Math.max(...rows.map((r) => r.length)), h: rows.length, ...meta }; };

// Heads are 9 wide; tx,ty is the crown point a hat sits on, nx..nx+nw-1 at row ny the chin,
// bx the column a blaze runs up from the nose (none on the back of the head).
const HEADM = { tx: 4, ty: 2, nx: 1, nw: 7, ny: 6, bx: 4 };
const EARS_F = ['.1.....2.', '.1i...i2.', '113o3o422'];
part('hF', [...EARS_F, 'oKeoooKeo', 'oKeoooKeo', 'oowwnwwoo', '.owwwwwo.'], HEADM);
part('hFblink', [...EARS_F, 'ooooooooo', 'occooocco', 'oowwnwwoo', '.owwwwwo.'], HEADM);
// content: eyes closed in happy arcs, a little blush
part('hFhappy', [...EARS_F, 'oocooocoo', 'ococococo', 'oiwwnwwio', '.owwwwwo.'], HEADM);
// looking up at something overhead
part('hFup', [...EARS_F, 'oKKoooKKo', 'oeeoooeeo', 'oowwnwwoo', '.owwwwwo.'], HEADM);
// one ear flicks sideways
part('hFear', ['.1.......', '.1i...i22', '113o3o422', 'oKeoooKeo', 'oKeoooKeo', 'oowwnwwoo', '.owwwwwo.'], HEADM);
// a big yawn, eyes squeezed shut
part('hFyawn', [...EARS_F, 'ooooooooo', 'occooocco', 'oowKKKwoo', '.owKnKwo.'], HEADM);
// grooming: eyes shut, tongue out to the paw
part('hFlick', [...EARS_F, 'ooooooooo', 'occooocco', 'oowwnwwoo', '.owwnwwo.'], HEADM);
// sulking: ears out flat, heavy lids
part('hFsad', ['.........', '11.....22', '113o3o422', 'occooocco', 'oKeoooKeo', 'oowwnwwoo', '.owwwwwo.'], HEADM);
const EARS_R = ['.1....2..', '.1i..i2..', '1113o3o42'];
part('hR', [...EARS_R, 'oKeooKeoo', 'oKeooKeoo', 'nwwwooooo', '.wwwoooo.'], { ...HEADM, nx: 1, nw: 7, bx: 3 });
part('hRblink', [...EARS_R, 'ooooooooo', 'occoccooo', 'nwwwooooo', '.wwwoooo.'], { ...HEADM, nx: 1, nw: 7, bx: 3 });

// startled: ears flat, eyes wide, mouth open in a hiss
part('hRwide', ['.........', '11....22.', '1113o3o42', 'oeeooeeoo', 'oKeooKeoo', 'Kwwwooooo', '.wwwoooo.'], { ...HEADM, nx: 1, nw: 7, bx: 3 });

// Startle: the Halloween arch. Back up in a hoop, legs stiff on tiptoe, tail bristling straight
// up. The two frames swap the fur spikes and the tail's bristles, so the puff shivers.
part('startleBody', [
  '.....111222.....',
  '...11131132.2...',
  '..111111122222..',
  '.11113111322222.',
  'w111111112222222',
  'ww11.......2222.',
]);
part('startleTail0', ['.4.', '444', '.44', '444', '44.', '444', '.44', '44.', '.4.']);
part('startleTail1', ['4..', '.44', '444', '44.', '444', '.44', '444', '.4.', '44.']);
const startleLegs = limbRows([{ x0: 1, y0: 0, x1: 1, y1: 6, thin: true }, { x0: 3, y0: 0, x1: 4, y1: 6, far: true, thin: true }, { x0: 12, y0: 0, x1: 12, y1: 6, far: true, thin: true }, { x0: 14, y0: 0, x1: 15, y1: 6, thin: true }], 20, 7);

// Sit: chest and front legs on the left, haunch on the right, tail up behind.
part('sitBody', [
  '..wwwoooo....',
  '..wwwo111o...',
  '..wwwo1131o..',
  '..wwoo11311o.',
  '..oosKo11311o',
  '..oosKoooo22o',
  '..oosKooo2242',
  '..oosKooo2242',
  '.wwwswwwo2222',
]);
// tail frames differ only in the tip, so a wag never moves a body pixel
part('sitTail0', ['..44.', '....4', '....4', '....2', '....4', '....4', '....2', '...4.', '442..']);
part('sitTail1', ['....4', '....4', '....4', '....2', '....4', '....4', '....2', '...4.', '442..']);
part('sitTail2', ['.....4', '....4.', '....4', '....2', '....4', '....4', '....2', '...4.', '442..']);
// tail down flat on the floor: sulking, or a sad sit
part('sitTail3', ['.', '.', '.', '.', '.', '.', '.', '.', '4424442']);

// Groom: sitting, near front leg raised to the tongue, then wiping over the face.
part('groomBody', [
  '..wwwoooo....',
  '..wwwo111o...',
  '..wwwo1131o..',
  '..wwoo11311o.',
  '...ssKo11311o',
  '...sKoooo22o.',
  '...sKooo2242.',
  '...sKooo2242.',
  '.wwswwwo2222.',
]);
// lick, lick, lick, then a wipe over the face; 4 frames a second
export const GROOM_SEQ = [0, 1, 0, 1, 0, 1, 2, 2];
const GROOM_PAW = [[[3, 9], [3, 7]], [[3, 9], [4, 8]], [[3, 9], [1, 3]]];
const groomPaw = (f) => { const [[x0, y0], [x1, y1]] = GROOM_PAW[mod(f, 3)]; return strokeRows([{ x0, y0, x1, y1, pw: 2, ph: 2 }], 10, 16); };

// Stretch: a long bow (front low, rear up, tail high), then one hind leg pushed out behind.
part('bowBody', [
  '..............11112',
  '...........1111311222',
  '.........11131113222.',
  '......o1111111122222.',
  '...oooooooooooo222...',
  '.wwwoooooooo.........',
]);
part('bowTail0', ['..44.', '.4..4', '4....', '4....', '44...']);

// Stand: side-on body, four legs (far legs shaded), tail in an S.
part('standBody', [
  '...o1311311o....',
  'ooo11311311o2...',
  'ooo111111oo22...',
  'wwwooooooooo22o.',
  '.wwwoooooooooo..',
]);
part('standTail0', ['...44', '....4', '....2', '...42', '..22.', '22...']);

part('standTail1', ['..44.', '...4.', '....2', '...42', '..22.', '22...']);
part('runTail0', ['.....44', '...224.', '222....']);
part('runTail1', ['.......', '..22444', '22.....']);

// Sleep: curled up, head tucked low at the front, tail wrapped along the bottom over the paws.
part('hS', ['.1.....2.', '.1i...i2.', '113o3o422', 'occooocco', 'oowwnwwoo', '.owwwwwo.'], HEADM);
part('sleepBody', [
  '...11112...',
  '.111311322.',
  '11131132242',
  '11111112222',
  '11111112222',
  'ooooooooooo',
  'ooooooooooo',
  '.ooooooooo.',
]);
// the tail lies in front: from the hip, round the bottom, tip curled up under the chin
part('sleepTail0', ['4..............', '44.......44422.', '.444444444.....']);

// Loaf: paws tucked under, a neat rectangle of cat, tail wrapped along the front.
part('loafBody', [
  '....1111122...',
  '.111311311222.',
  '11111111112222',
  '11111111112222',
  'oooooooooooooo',
  '.wwoooooooooo.',
]);
part('loafTail0', ['..........44', '.4444444442.']);
// Liquid cat: first it slumps, then it is a puddle with a face, then it pulls itself together.
part('slumpBody', [
  '...wwoooo1.....',
  '..wwwoooo11....',
  '.wwwooooo11222.',
  'oooooooooo122222',
  '.oooooooooooooo.',
]);
part('puddle1', [
  '.1.....2...............',
  '.1i...i2............44.',
  '1111111222222222222224.',
  'oKeoooKeoooooooooooooo.',
  'oowwnwwooooooooooooooo.',
  '.oooooooooooooooooooo..',
]);

// Kitten: big head, small round body, short legs, a stubby tail. Kittens stay on the floor.
const KHEAD = { tx: 3, ty: 2, nx: 1, nw: 5, ny: 5 };
part('kh', ['1.....2', '1i...i2', '1131422', 'oKeoKeo', 'oKeoKeo', '.wwnww.'], KHEAD);
part('khblink', ['1.....2', '1i...i2', '1131422', 'ooooooo', 'occocco', '.wwnww.'], KHEAD);
part('khS', ['1.....2', '1i...i2', '1131422', 'occocco', '.wwnww.'], KHEAD);
part('kitSitBody', ['.wwoo..', '.wwooo.', '.ooo22o', '.soo222', 'wwsww22']);
part('kitSitTail0', ['.4', '.4', '4.', '44']);
part('kitBody', ['..113112', '11111122', 'ww111222', '.wwooo2.']);
part('kitTail0', ['.4', '4.', '4.']);
part('kitTail1', ['4.', '.4', '4.']);
part('kitSleepBody', ['..1112..', '.111222.', '11112222', 'oooooooo', '.oooooo.']);
part('kitSleepTail0', ['4.........', '.44444442.']);
// kitten walk: 4 frames, one pixel a frame; diagonal pairs, so a planted paw holds its spot
const KIT_D = [-1, 0, 1, 0], KIT_UP = [0, 0, 0, 1];
function kitLegs(f) {
  return limbRows([{ x: 2, ph: 0 }, { x: 3, ph: 2, far: true }, { x: 7, ph: 2, far: true }, { x: 8, ph: 0 }].map((L) => {
    const ph = mod(f + L.ph, 4);
    return { x0: L.x, y0: 0, x1: L.x + KIT_D[ph], y1: 2 - KIT_UP[ph], far: L.far, thin: true };
  }), 12, 3);
}

// Limbs are 2 px wide strokes from a hip to a paw, so walk and run legs come from numbers,
// not hand-drawn frames. near legs are fur with a white paw; far legs are shaded.
function limbRows(legs, w, h) {
  const g = Array.from({ length: h }, () => Array(w).fill('.'));
  const plot = (x, y, ch) => { if (x >= 0 && y >= 0 && x < w && y < h) g[y][x] = ch; };
  const near = [];
  for (const pass of ['far', 'near']) {
    for (const L of legs) {
      if ((L.far ? 'far' : 'near') !== pass) continue;
      const n = Math.max(1, L.y1 - L.y0);
      for (let y = L.y0; y <= L.y1; y++) {
        const x = L.x0 + Math.round(((L.x1 - L.x0) * (y - L.y0)) / n);
        const paw = y === L.y1, ch = paw ? (L.far ? 's' : 'w') : L.far ? 's' : 'o';
        const wide = L.thin ? (paw ? 2 : 1) : 2, px0 = paw && L.thin ? x - 1 : x;
        for (let i = 0; i < wide; i++) { plot(px0 + i, y, ch); if (!L.far && y > L.y0) near.push([px0 + i, y]); }
      }
    }
  }
  // a near leg gets its own edge where it crosses a far leg, so the two never merge
  const isNear = new Set(near.map(([x, y]) => x + ',' + y));
  for (const [x, y] of near) {
    for (const [dx, dy] of [[-1, 0], [1, 0], [0, 1]]) {
      const X = x + dx, Y = y + dy;
      if (X >= 0 && Y >= 0 && X < w && Y < h && g[Y][X] === 's' && !isNear.has(X + ',' + Y)) g[Y][X] = 'O';
    }
  }
  return g.map((r) => r.join(''));
}
// Sideways limbs for climbing: 1 px strokes from shoulder or hip to a paw block.
// leg: { x0, y0, x1, y1, far, pw, ph } where the paw block's top-left is (x1, y1).
function strokeRows(legs, w, h) {
  const g = Array.from({ length: h }, () => Array(w).fill('.'));
  const near = [];
  const plot = (x, y, ch, n) => { if (x >= 0 && y >= 0 && x < w && y < h) { g[y][x] = ch; if (n) near.push([x, y]); } };
  for (const pass of ['far', 'near']) {
    for (const L of legs) {
      if ((L.far ? 'far' : 'near') !== pass) continue;
      const fur = L.far ? 's' : 'o', paw = L.far ? 's' : 'w';
      const pts = L.kx !== undefined ? [[L.x0, L.y0], [L.kx, L.ky], [L.x1, L.y1]] : [[L.x0, L.y0], [L.x1, L.y1]];
      for (let j = 0; j < pts.length - 1; j++) {
        const [ax, ay] = pts[j], [bx, by] = pts[j + 1], n = Math.max(Math.abs(bx - ax), Math.abs(by - ay), 1);
        for (let i = 0; i < n; i++) plot(ax + Math.round(((bx - ax) * i) / n), ay + Math.round(((by - ay) * i) / n), fur, !L.far && (i > 0 || j > 0));
      }
      for (let y = 0; y < (L.ph || 1); y++) for (let x = 0; x < (L.pw || 2); x++) plot(L.x1 + x, L.y1 + y, paw, !L.far);
    }
  }
  const isNear = new Set(near.map(([x, y]) => x + ',' + y));
  for (const [x, y] of near) {
    for (const [dx, dy] of [[-1, 0], [1, 0], [0, 1], [0, -1]]) {
      const X = x + dx, Y = y + dy;
      if (X >= 0 && Y >= 0 && X < w && Y < h && g[Y][X] === 's' && !isNear.has(X + ',' + Y)) g[Y][X] = 'O';
    }
  }
  return g.map((r) => r.join(''));
}

// Climbing is drawn from behind, like a ladder climb in a platformer: ears and the back of the
// head, four legs splayed, tail hanging. The card is on the cat's left and the left paws grip
// its edge, overlapping it by a pixel. Paw over paw in 4 frames: the body rises 2 px a frame
// and a planted paw's row grows by 2 a frame, so it holds its spot; diagonal pairs alternate.
part('hB', ['.1.....2.', '.11...22.', '113o5oo22', '111ooo222', '11oooooo2', '.oooooo2.', '..ooooo..'], { ...HEADM, ny: 6, bx: null });
part('climbBody', [
  '..15555..',
  '.11oooo2.',
  '.1355552.',
  '11oooooo2',
  'o5555544o',
  'ooooo2222',
  '.ooo2222.',
  '..oo222..',
]);
part('climbTail0', ['.4', '.4', '4.', '4.', '44']);
part('climbTail1', ['4.', '4.', '.4', '.4', '44']);
const CLIMB_ROW = [0, 2, 4, 2], CLIMB_LIFT = [0, 0, 0, 1];
// paw targets [front left, front right, hind left, hind right] for each mode
function climbLegs(f, mode) {
  const at = (bx, by, ph, out) => ({ x: bx + out * CLIMB_LIFT[ph], y: by + CLIMB_ROW[ph] });
  let P;
  if (mode === 'cling') P = [{ x: 0, y: 3 }, { x: 11, y: 4 }, { x: 0, y: 15 }, { x: 11, y: 14 }];
  else if (mode === 'pull') P = [{ x: -1, y: 5 }, { x: 1, y: 5 }, { x: 1, y: 14 }, { x: 11, y: 13 }];
  else P = [at(0, 2, mod(f, 4), 1), at(11, 2, mod(f + 2, 4), -1), at(0, 13, mod(f + 2, 4), 1), at(11, 13, mod(f, 4), -1)];
  return strokeRows([
    { x0: 2, y0: 8, x1: P[0].x, y1: P[0].y, pw: 2, ph: 1 },
    { x0: 9, y0: 8, x1: P[1].x, y1: P[1].y, pw: 2, ph: 1 },
    { x0: 3, y0: 13, x1: P[2].x, y1: P[2].y, pw: 2, ph: 1 },
    { x0: 8, y0: 13, x1: P[3].x, y1: P[3].y, pw: 2, ph: 1 },
  ], 14, 22);
}
// ox, oy shift the whole cat inside a pose
const climbLayers = (f, mode, ox = 0, oy = 0) => [['tail', 'climbTail', 5 + ox, 15 + oy, (f >> 1) & 1], ['part', 'climbBody', 2 + ox, 7 + oy], ['rows', climbLegs(f, mode), ox, oy], ['head', 'hB', 2 + ox, oy]];

// The leap: two side-view stretch frames between the crouch and the cling. The card is on the
// left. Each is anchored like the cling (anchor = front paw + 1 column, + 3 rows), so the
// front paws travel one smooth arc and land exactly where the cling's grip is.
function diagBody(rows, slope, stripes) {
  // a 6-wide band leaning down to the right, one column per 'slope' rows; stripes across it
  return Array.from({ length: rows }, (_, r) => {
    const off = Math.floor(r / slope), band = r === 0 || r === rows - 1 ? '.oooo.' : 'oooooo';
    return '.'.repeat(off) + (stripes.includes(r) ? band.replace(/o/g, '5') : band.replace(/^\.?o/, (m) => m.replace('o', '1')));
  });
}
part('leapBody0', diagBody(9, 1, [3, 6]));
part('leapBody1', diagBody(11, 2, [3, 7]));
part('leapTail0', ['....44', '..44..', '44....']);
part('leapTail1', ['44', '.4', '.4', '4.']);

// Pull-up, three frames; played backwards it is the cat backing over an edge to climb down.
// Every pull frame shares one anchor: the card's top corner (ax column, ay row).
part('pullBody', [
  '..o1311311o..',
  '.oo1111111oo.',
  'oooooooooooo.',
  'wwoooooooooooo',
  '.wwooooooooooo',
  '..........oooo',
  '...........ooo',
  '...........oo.',
]);
// Crouch: low and coiled, for the moment before a jump and the landing after one.
part('crouchTail0', ['.....44', '22222..']);
part('crouchPaws', ['ww...........ww']);

// Walk: lateral-sequence gait over 8 frames. A planted paw's offset from its hip grows by one
// each frame while the body advances one pixel, so the paw stays put on the ground.
const WALK_D = [-2, -1, 0, 1, 2, 1, -1, -2];
const WALK_UP = [0, 0, 0, 0, 0, 1, 1, 1];
const WALK_HIPS = [{ x: 4, ph: 2 }, { x: 6, ph: 6, far: true }, { x: 13, ph: 4, far: true }, { x: 15, ph: 0 }];
// Two builds besides the usual one: columns and rows added to (or taken from) the middle of the
// body. The head keeps its size, so a big cat reads as big, not as a close-up.
const BUILD = { big: { c: 4, r: 3 }, small: { c: -2, r: -1 } };
const longer = (s, i) => (i > 1 && BUILD[s.g] ? BUILD[s.g].c : 0); // hind legs move with the rump
const standLegs = (s) => limbRows(WALK_HIPS.map((L, i) => { const x = L.x + longer(s, i); return { x0: x, y0: 0, x1: x + (i === 1 ? 1 : i === 2 ? -1 : 0), y1: 3, far: L.far, thin: true }; }), 28, 4);
const mod = (n, m) => ((Math.floor(n) % m) + m) % m;
function walkLegs(s) {
  return limbRows(WALK_HIPS.map((L, i) => {
    const ph = mod((s.f || 0) + L.ph, 8), d = WALK_D[ph], up = WALK_UP[ph], x = L.x + longer(s, i);
    return { x0: x, y0: 0, x1: x + d, y1: 3 - up, far: L.far, thin: true };
  }), 28, 4);
}
// Run: a 4-frame gallop (stretch, front strike, gather, hind strike). Per frame: body rise
// (negative is up, the two flight phases), tail frame, and the paw [x, y] of each leg
// (near fore, far fore, far hind, near hind) from its hip; y 4 + by is the ground.
const RUN = [
  { by: -1, t: 0, paws: [[-1, 3], [1, 3], [18, 3], [20, 2]] },
  { by: 0, t: 1, paws: [[3, 4], [8, 3], [10, 3], [12, 2]] },
  { by: -1, t: 0, paws: [[7, 3], [8, 3], [9, 3], [11, 3]] },
  { by: 0, t: 1, paws: [[0, 2], [2, 3], [14, 3], [15, 4]] },
];
function runLegs(s) {
  const R = RUN[mod(s.f || 0, 4)];
  return limbRows(WALK_HIPS.map((L, i) => ({ x0: L.x + longer(s, i), y0: 0, x1: R.paws[i][0] + longer(s, i), y1: R.paws[i][1], far: L.far, thin: true })), 28, 5);
}

// Poses: w,h fill box; ax body centre column (the cat's x). layers draw in order and may be a
// function of the spec (f is the frame index). The ground line is the row below the box.
const POSE = {
  sit: { w: 19, h: 16, ax: 7, layers: [['tail', 'sitTail', 12, 7], ['part', 'sitBody', 0, 7], ['head', 'hF', 0, 0]] },
  stand: { w: 20, h: 14, ax: 10, layers: (s) => [['tail', 'standTail', 15, 0], ['legs', standLegs(s), 0, 10], ['part', 'standBody', 3, 5], ['head', 'hR', 0, 0]] },
  walk: {
    w: 20, h: 14, ax: 10,
    layers: (s) => [['tail', 'standTail', 15, 0, (s.f >> 2) & 1], ['legs', walkLegs(s), 0, 10], ['part', 'standBody', 3, 5], ['head', 'hR', 0, 0]],
  },
  crouch: { w: 21, h: 10, ax: 10, layers: [['tail', 'crouchTail', 15, 7], ['part', 'standBody', 3, 5], ['part', 'crouchPaws', 2, 9], ['head', 'hR', 0, 1]] },
  // wall poses: ax is the wall column, ay the row of the grip (for pulls, the card's top edge)
  cling: { w: 14, h: 22, ax: 1, ay: 6, layers: climbLayers(0, 'cling') },
  climb: { w: 14, h: 22, ax: 1, ay: 6, layers: (s) => climbLayers(s.f || 0, 'climb') },
  // takeoff: stretched long and low on the diagonal, hind legs still pushing off
  leap0: {
    w: 22, h: 21, ax: 1, ay: 11,
    layers: [['tail', 'leapTail', 16, 11, 0], ['rows', strokeRows([{ x0: 16, y0: 15, x1: 19, y1: 19, far: true, pw: 2, ph: 1 }, { x0: 15, y0: 15, x1: 17, y1: 20, pw: 2, ph: 1 }, { x0: 6, y0: 9, x1: 1, y1: 9, far: true, pw: 2, ph: 1 }, { x0: 5, y0: 10, x1: 0, y1: 8, pw: 2, ph: 1 }], 22, 21), 0, 0], ['part', 'leapBody0', 5, 7], ['head', 'hR', 2, 2]],
  },
  // reaching: body near upright, front paws out to the card's side, hind legs tucking up
  leap1: {
    w: 17, h: 22, ax: 1, ay: 6,
    layers: [['tail', 'leapTail', 11, 15, 1], ['rows', strokeRows([{ x0: 9, y0: 16, x1: 8, y1: 20, far: true, pw: 2, ph: 1 }, { x0: 10, y0: 16, x1: 11, y1: 19, pw: 2, ph: 1 }, { x0: 4, y0: 8, x1: 1, y1: 4, far: true, pw: 1, ph: 2 }, { x0: 3, y0: 9, x1: 0, y1: 2, pw: 1, ph: 2 }], 16, 22), 0, 0, undefined, true], ['part', 'leapBody1', 3, 6], ['head', 'hR', 4, 0]],
  },
  // over the top: front paws hooked onto the card, head above the edge
  pull0: { w: 16, h: 23, ax: 3, ay: 6, layers: climbLayers(0, 'pull', 1, 0) },
  pull1: {
    w: 20, h: 16, ax: 13, ay: 8,
    layers: [['tail', 'climbTail', 15, 10], ['rows', strokeRows([{ x0: 15, y0: 11, x1: 13, y1: 13, pw: 1, ph: 2 }, { x0: 16, y0: 10, x1: 13, y1: 10, far: true, pw: 1, ph: 2 }], 20, 16), 0, 0], ['part', 'pullBody', 3, 3], ['head', 'hR', 0, 1]],
  },
  pull2: { w: 21, h: 10, ax: 19, layers: [['tail', 'crouchTail', 15, 7], ['part', 'standBody', 3, 5], ['part', 'crouchPaws', 2, 9], ['head', 'hR', 0, 1]] },
  // falling: legs reach for the ground, tail up for balance
  fall: {
    w: 21, h: 16, ax: 10,
    layers: [['tail', 'standTail', 15, 0, 1], ['rows', limbRows([{ x0: 4, y0: 0, x1: 1, y1: 5, thin: true }, { x0: 6, y0: 0, x1: 5, y1: 5, far: true, thin: true }, { x0: 13, y0: 0, x1: 15, y1: 5, far: true, thin: true }, { x0: 15, y0: 0, x1: 18, y1: 5, thin: true }], 24, 6), 0, 10], ['part', 'standBody', 3, 5], ['head', 'hR', 0, 0]],
  },
  startle: {
    w: 21, h: 15, ax: 10,
    layers: (s) => [['tail', 'startleTail', 17, 0, mod(s.f || 0, 2)], ['rows', startleLegs, 3, 8], ['part', 'startleBody', 3, 3], ['rows', mod(s.f || 0, 2) ? ['...o..o..o..'] : ['....o..o..o.'], 5, 2], ['head', 'hR', 0, 5]],
  },
  groom: {
    w: 19, h: 16, ax: 7,
    layers: (s) => [['tail', 'sitTail', 12, 7, 0], ['part', 'groomBody', 0, 7], ['head', 'hF', 0, mod(s.f || 0, 3) === 2 ? 1 : 0], ['rows', groomPaw(s.f || 0), 0, 0, undefined, true]],
  },
  stretch: {
    w: 26, h: 14, ax: 12,
    layers: (s) => (mod(s.f || 0, 2) === 0
      ? [['tail', 'bowTail', 19, 0], ['rows', limbRows([{ x0: 17, y0: 0, x1: 17, y1: 6, far: true, thin: true }, { x0: 19, y0: 0, x1: 20, y1: 6, thin: true }], 24, 7), 0, 7], ['rows', strokeRows([{ x0: 5, y0: 12, x1: 1, y1: 13, far: true }, { x0: 4, y0: 12, x1: 0, y1: 13 }], 24, 14), 0, 0], ['part', 'bowBody', 3, 6], ['head', 'hF', 0, 6]]
      : [['tail', 'standTail', 17, 0, 1], ['rows', limbRows([{ x0: 4, y0: 0, x1: 4, y1: 3, thin: true }, { x0: 6, y0: 0, x1: 7, y1: 3, far: true, thin: true }, { x0: 13, y0: 0, x1: 13, y1: 3, far: true, thin: true }], 24, 4), 0, 10], ['rows', strokeRows([{ x0: 15, y0: 9, kx: 18, ky: 11, x1: 23, y1: 13 }], 26, 14), 0, 0], ['part', 'standBody', 3, 5], ['head', 'hFyawn', 0, 0]]),
  },
  loaf: { w: 15, h: 11, ax: 7, layers: [['part', 'loafBody', 1, 5], ['head', 'hF', 0, 1], ['tail', 'loafTail', 2, 9, 0, true]] },
  puddle: {
    w: 23, h: 11, ax: 8,
    layers: (s) => (mod(s.f || 0, 2) === 0
      ? [['tail', 'crouchTail', 13, 9], ['part', 'slumpBody', 0, 6], ['head', 'hF', 1, 1]]
      : [['part', 'puddle1', 0, 5]]),
  },
  kitSit: { w: 10, h: 10, ax: 3, layers: [['tail', 'kitSitTail', 7, 5], ['part', 'kitSitBody', 0, 5], ['head', 'kh', 0, 0]] },
  kitWalk: { w: 13, h: 9, ax: 6, layers: (s) => [['tail', 'kitTail', 10, 2, mod(s.f || 0, 4) >> 1], ['rows', kitLegs(s.f || 0), 1, 6], ['part', 'kitBody', 3, 3], ['head', 'kh', 0, 0]] },
  kitSleep: { w: 11, h: 8, ax: 5, layers: (s) => [['part', 'kitSleepBody', 3, 3], ['rows', mod(s.f || 0, 2) ? ['...111..'] : [], 3, 2], ['head', 'khS', 0, 1], ['tail', 'kitSleepTail', 0, 6, 0, true]] },
  // f 1 is the in-breath: the back rises one pixel and nothing else moves
  sleep: {
    w: 17, h: 11, ax: 8,
    layers: (s) => [['part', 'sleepBody', 5, 2], ['rows', s.f ? ['....111....'] : [], 5, 1], ['head', 'hS', 0, 3], ['tail', 'sleepTail', 1, 8, 0, true]],
  },
  run: {
    w: 24, h: 14, ax: 11,
    layers: (s) => {
      const R = RUN[mod(s.f || 0, 4)];
      return [['tail', 'runTail', 17, 4 + R.by, R.t], ['legs', runLegs(s), 0, 9 + R.by], ['part', 'standBody', 3, 5 + R.by], ['head', 'hR', 0, R.by]];
    },
  },
};

// poses still waiting for their own art borrow the nearest finished one
const POSE_STANDIN = {};
// where each pose takes the extra columns and rows of a build: after this column and this row.
// ax: how much of the width goes in front of the anchor; hx, hy: how the head moves with it.
// Poses not listed (a leap, mostly) are over too fast to need it.
const FIT = {
  sit: { col: 8, row: 10, ax: 0.5 }, groom: { col: 8, row: 10, ax: 0.5 },
  stand: { col: 9, row: 7, ax: 0.5 }, walk: { col: 9, row: 7, ax: 0.5 }, run: { col: 9, row: 7, ax: 0.5 }, fall: { col: 10, row: 7, ax: 0.5 },
  crouch: { col: 9, row: 6, ax: 0.5 }, pull2: { col: 9, row: 6, ax: 0.5 }, pull1: { col: 8, row: 5, ax: 1 },
  stretch: { col: 11, row: 8, ax: 0.5 }, startle: { col: 10, row: 5, ax: 0.5 },
  sleep: { col: 10, row: 6, ax: 0.5, hy: 1 }, loaf: { col: 8, row: 7, ax: 0.5 },
  cling: { col: 6, row: 11, ax: 0, hx: 0.5 }, climb: { col: 6, row: 11, ax: 0, hx: 0.5 }, pull0: { col: 7, row: 11, ax: 0, hx: 0.5 },
};
// where column (or row) v lands once n of them are added after, or taken out after, at
function spread(v, at, n) {
  if (v < at || (v === at && n < 0)) return [v];
  if (v === at) return Array.from({ length: n + 1 }, (_, i) => v + i);
  return n < 0 && v <= at - n ? [] : [v + n];
}
for (const [p, n] of [['walk', 8], ['run', 4], ['climb', 4], ['sleep', 2]]) POSE[p].frames = n;

// Hats sit on the crown with the last row across the ears; ax is the hat column over the crown.
// The tips lean back (right), away from the face.
const ACC = {
  // witch: tall cone with a bent tip, gold band, brim wider than both ears
  witch: { rows: [
    '........UU.',
    '.......UU..',
    '......uu...',
    '.....uuu...',
    '....uuuu...',
    '....uuuuu..',
    '...uuuuuu..',
    '...yyyyyy..',
    '..uuuuuuuu.',
    'uuuuuuuuuuu',
  ], ax: 5, sink: 0 },
  // santa: red cone flopping over to the back, white fur band across both ears, pompom hanging
  santa: { rows: [
    '...rrrrr.....',
    '..rrrrrrrr...',
    '..rrrrrrrrrr.',
    '.rrrrrrrR.rR.',
    '.rrrrrrrR..R.',
    '.rrrrrrrR.WWW',
    '.rrrrrrrR.WWW',
    'WWWWWWWWW..W.',
    'WWWWWWWWW....',
  ], ax: 4, sink: 0 },
  // party: striped cone with a pompom
  party: { rows: [
    '...r...',
    '..rrr..',
    '...b...',
    '..bbb..',
    '..yyy..',
    '.bbbbb.',
    '.bbbbb.',
    '.yyyyy.',
    'bbbbbbb',
  ], ax: 3, sink: 0 },

  // Buster's wardrobe. He wore hats because he was a chill cat, so he never visits without one.
  // banana: his real one, a yellow hood curving up into a stalk with a brown tip
  banana: { rows: [
    '.........hh',
    '......yyyy.',
    '.....yyyY..',
    '....yyyY...',
    '...yyyY....',
    '..yyyyY....',
    '..yyyyyY...',
    '.yyyyyyyY..',
    'yyyyyyyyyY.',
  ], ax: 4, sink: 0 },
  // strawberry: red hood with seeds, a leafy green top and a stalk
  strawberry: { rows: [
    '....h....',
    '..GgGgG..',
    '.rrGrGrr.',
    'rryrrryrr',
    'rrrrrrrrr',
    'ryrrryrry',
    'rrrrrrrrr',
  ], ax: 4, sink: 0 },
  // frog: green hood with two big eyes on top
  frog: { rows: [
    '.WW...WW.',
    'WKKW.WKKW',
    'gWWgggWWg',
    'ggggggggg',
    'gGgGgGgGg',
  ], ax: 4, sink: 0 },
  // beanie: red knit with a white pompom and a ribbed band
  beanie: { rows: [
    '...WWW...',
    '..WWWWW..',
    '..rrrrr..',
    '.rrRrRrr.',
    'rrrrrrrrr',
    'RrRrRrRrR',
  ], ax: 4, sink: 0 },
  tophat: { rows: [
    '..xxxxx..',
    '..xxxxx..',
    '..xxxxx..',
    '..xxxxx..',
    '..rrrrr..',
    'xxxxxxxxx',
  ], ax: 4, sink: 0 },
  // cowboy: dented crown, dark band, brim curling up at both ends
  cowboy: { rows: [
    '...hhhhh...',
    '..hhhHhhh..',
    '..HHHHHHH..',
    'h.hhhhhhh.h',
    '.hhhhhhhhh.',
  ], ax: 5, sink: 0 },
  crown: { rows: [
    'y...y...y',
    'yy.yyy.yy',
    'yyyyyyyyy',
    'yryybyyry',
    'YYYYYYYYY',
  ], ax: 4, sink: 0 },
  chef: { rows: [
    '..WWWWW..',
    '.WWWWWWW.',
    'WWWWWWWWW',
    '.WWWWWWW.',
    '..WWWWW..',
    '..WWWWW..',
    '.WWWWWWW.',
  ], ax: 4, sink: 0 },
  // propeller beanie: red, yellow and blue panels, a propeller on a stem
  propeller: { rows: [
    '.rr.y.bb.',
    '....y....',
    '..rrybb..',
    '.rrryybb.',
    'rrrryybbb',
  ], ax: 4, sink: 0 },
  // viking: silver helmet, white horns, studded rim
  viking: { rows: [
    'W.......W',
    'WW.....WW',
    '.WWaaaWW.',
    '..aaaaa..',
    '.aaaaaaa.',
    'AyAyAyAyA',
  ], ax: 4, sink: 0 },
  // flower crown: a green vine with pink, yellow and blue flowers
  flowers: { rows: [
    '.p..y..b.',
    'pYpyYybYb',
    'GpGGyGGbG',
  ], ax: 4, sink: 0 },
  beret: { rows: [
    '...r.....',
    '.rrrrrrr.',
    'rrrrrrrrrr',
    '.RRRRRRRR.',
  ], ax: 4, sink: 0 },
  // a baseball cap worn backwards, brim out behind
  cap: { rows: [
    '...r......',
    '..bbbbb...',
    '.bbbbbbb..',
    'bbbbbbbbb.',
    'bbbbbbbbbBB',
  ], ax: 4, sink: 0 },
  hardhat: { rows: [
    '...yyy...',
    '..yyYyy..',
    '.yyyYyyy.',
    '.yyyYyyy.',
    'yyyyyyyyyy',
  ], ax: 4, sink: 0 },
  // wizard: tall blue cone with yellow stars, tip bent back
  wizard: { rows: [
    '.......BB',
    '......BB.',
    '.....bb..',
    '....bbb..',
    '....byb..',
    '...bbbbb.',
    '..bybbbb.',
    '..bbbbyb.',
    '.bbbbbbbb',
    'bbbbbbbbb',
  ], ax: 4, sink: 0 },
  // sun hat: straw with a red ribbon and a pink flower
  sunhat: { rows: [
    '...ttttt...',
    '..ttttttt..',
    '..rrrrrrp..',
    'ttttttttttt',
    '.TTTTTTTTT.',
  ], ax: 5, sink: 0 },
  // graduation cap: the board, the cap under it, a gold tassel hanging off the back
  grad: { rows: [
    '....xx.....',
    '.xxxxxxxx..',
    'xxxxxxxxxxx',
    '..xxxxxxxy.',
    '..xxxxxx.y.',
    '..xxxxxx.y.',
  ], ax: 4, sink: 0 },
  // bunny ears on a pink headband
  bunny: { rows: [
    '.WW...WW..',
    '.WpW..WpW.',
    '.WpW..WpW.',
    '..WpW.WpW.',
    '..WWW.WW..',
    'ppppppppp.',
  ], ax: 4, sink: 0 },
};
// what Buster picks from on each visit; holiday hats join in season
export const BUSTER_HATS = ['banana', 'strawberry', 'frog', 'beanie', 'tophat', 'cowboy', 'crown', 'chef', 'propeller', 'viking', 'flowers', 'beret', 'cap', 'hardhat', 'wizard', 'sunhat', 'grad', 'bunny', 'party'];


const GRIDS = new Map();
// spec: { p: pose, t: tail frame, h: head variant, a: hat, s: scarf, m: marking, g: build }
function frameGrid(spec) {
  const key = `${spec.p}|${spec.f || 0}|${spec.t || 0}|${spec.h || ''}|${spec.a || ''}|${spec.s ? 1 : 0}|${spec.m || ''}|${spec.g || ''}`;
  let f = GRIDS.get(key);
  if (f) return f;
  const P = POSE[spec.p] || POSE[POSE_STANDIN[spec.p]] || POSE.sit, M = 14;
  const layers = typeof P.layers === 'function' ? P.layers(spec) : P.layers;
  const F = BUILD[spec.g] && FIT[spec.p], nc = F ? BUILD[spec.g].c : 0, nr = F ? BUILD[spec.g].r : 0;
  const W = P.w + Math.max(0, nc) + M * 2, H = P.h + Math.max(0, nr) + M * 2;
  const g = Array.from({ length: H }, () => Array(W).fill('.'));
  // ring: the layer gets its own edge where it lies over fur already drawn (a tail in front)
  // stretch: the layer takes the build's extra columns and rows; otherwise it moves as one piece
  const put = (rows, dx, dy, ring, stretch) => {
    const mine = new Set();
    for (let y = 0; y < rows.length; y++) for (let x = 0; x < rows[y].length; x++) {
      const ch = rows[y][x];
      if (ch === '.') continue;
      for (const cy of stretch ? spread(y + dy, F.row, nr) : [y + dy]) for (const cx of stretch ? spread(x + dx, F.col, nc) : [x + dx]) {
        const X = cx + M, Y = cy + M;
        if (X >= 0 && X < W && Y >= 0 && Y < H) { g[Y][X] = ch; mine.add(Y * W + X); }
      }
    }
    if (!ring) return;
    for (const i of mine) {
      const X = i % W, Y = (i - X) / W;
      for (const [ox, oy] of [[-1, 0], [1, 0], [0, -1], [0, 1]]) {
        const x = X + ox, y = Y + oy;
        if (x >= 0 && y >= 0 && x < W && y < H && !mine.has(y * W + x) && g[y][x] !== '.' && g[y][x] !== 'O') g[y][x] = 'O';
      }
    }
  };
  let head = null;
  for (const [kind, name, lx, ly, tv, ring] of layers) {
    let dx = lx, dy = ly;
    if (kind === 'rows') { put(name, dx, dy, ring, !!F); continue; }
    if (kind === 'legs') { put(name, dx, dy + nr, ring); continue; }
    let pn = name;
    if (kind === 'tail') pn = name + (tv !== undefined ? tv : spec.t || 0);
    if (kind === 'head' && spec.h) pn = name + spec.h;
    const pt = PART[pn] || PART[name + '0'] || PART[name];
    // the body stretches, and so does a tail wrapped round it; heads and free tails keep their shape
    const stretch = !!F && (kind === 'part' || (kind === 'tail' && !!ring));
    if (F && kind === 'head') { dx += Math.trunc(nc * (F.hx || 0)); dy += nr * (F.hy || 0); }
    else if (F && !stretch) { if (dx > F.col) dx += nc; if (dy + pt.rows.length - 1 > F.row) dy += nr; }
    put(pt.rows, dx, dy, ring, stretch);
    if (kind === 'head') head = { pt, dx, dy };
    // a blaze: white fur from the nose up between the eyes to the forehead, before anything
    // held over the face
    if (kind === 'head' && spec.m === 'blaze' && pt.bx != null) {
      for (let y = 2; y < pt.h; y++) {
        const X = dx + pt.bx + M, Y = dy + y + M;
        if (!'o12345'.includes(g[Y][X])) break;
        g[Y][X] = 'w';
      }
    }
  }
  // a knitted scarf: two-tone band under the chin, one end hanging behind with a fringe
  if (head && spec.s) {
    const { nx, nw, ny } = head.pt, y = head.dy + ny + 1;
    put([Array.from({ length: nw }, (_, i) => (i % 2 ? 'B' : 'b')).join('')], head.dx + nx, y);
    put(['bB', 'Bb', 'bB', 'W.'].slice(0, Math.max(0, P.h + nr - y - 1)), head.dx + nx + nw - 2, y + 1); // never below the paws
  }
  let hatTop = null;
  if (head && spec.a && ACC[spec.a]) {
    const A = ACC[spec.a];
    hatTop = head.dy + head.pt.ty - A.rows.length + A.sink;
    put(A.rows, head.dx + head.pt.tx - A.ax, hatTop);
  }
  const solid = (x, y) => x >= 0 && y >= 0 && x < W && y < H && g[y][x] !== '.' && g[y][x] !== 'O';
  let x0 = W, y0 = H, x1 = -1, y1 = -1;
  for (let y = 0; y < H; y++) for (let x = 0; x < W; x++) {
    if (g[y][x] === '.' && (solid(x - 1, y) || solid(x + 1, y) || solid(x, y - 1) || solid(x, y + 1))) g[y][x] = 'O';
    if (g[y][x] !== '.') { x0 = Math.min(x0, x); y0 = Math.min(y0, y); x1 = Math.max(x1, x); y1 = Math.max(y1, y); }
  }
  const rows = g.slice(y0, y1 + 1).map((r) => r.slice(x0, x1 + 1));
  // hx,hy: the crown of the head, where hats sit and where z's, hearts and bubbles start
  const ax = P.ax + (F ? Math.trunc(nc * F.ax) : 0), ay = P.ay === undefined ? P.h + nr : P.ay + (F && P.ay > F.row ? nr : 0);
  const hx = head ? head.dx + head.pt.tx + M - x0 : ax + M - x0, hy = hatTop !== null ? hatTop + M - y0 : head ? head.dy + head.pt.ty + M - y0 : 0;
  f = { w: x1 - x0 + 1, h: y1 - y0 + 1, g: rows, ax: ax + M - x0, gy: ay + M - y0, hx, hy };
  GRIDS.set(key, f);
  return f;
}

const COAT = {
  orange: { o: '#e8923a', s: '#c97a2e', w: '#f8dfb4', c: '#7d3f12', 1: '#e8923a', 2: '#e8923a', 3: '#c4671d', 4: '#c4671d', 5: '#c4671d' },
  gray: { o: '#9ca4b3', s: '#7d8697', w: '#eef0f4', c: '#3f4552', 1: '#9ca4b3', 2: '#9ca4b3', 3: '#737c8d', 4: '#737c8d', 5: '#737c8d' },
  silver: { o: '#ccd1da', s: '#a7aebb', w: '#fbfcfe', c: '#4a5060', 1: '#ccd1da', 2: '#ccd1da', 3: '#adb4c1', 4: '#adb4c1', 5: '#adb4c1' }, // Lucy's own; never picked for others
  tuxedo: { o: '#3e434f', s: '#2c3039', w: '#f4f1ea', c: '#8a92a2', 1: '#3e434f', 2: '#3e434f', 3: '#3e434f', 4: '#3e434f', 5: '#3e434f', dark: true },
  calico: { o: '#f6f1e8', s: '#d9d2c5', w: '#f6f1e8', c: '#4a3f38', 1: '#e8923a', 2: '#4a423d', 3: '#e8923a', 4: '#4a423d', 5: '#f6f1e8' },
  black: { o: '#3e434f', s: '#2c3039', w: '#3e434f', c: '#8a92a2', 1: '#3e434f', 2: '#3e434f', 3: '#3e434f', 4: '#3e434f', 5: '#3e434f', dark: true },
};
const EYE = { g: '#8fcf5f', y: '#f2bf45', b: '#86b9f2' };
const INK = { r: '#e0534a', R: '#b23a33', y: '#f2c14e', b: '#5b8def', B: '#3f6fcf', u: '#8a5bd0', U: '#6a3fb0', W: '#f7f7f5', i: '#e9a3b4', n: '#e57f97',
  Y: '#d9a520', g: '#62b85a', G: '#3f8a3c', h: '#8a5a34', H: '#5e3b20', p: '#f29bb5', P: '#d9668a', a: '#c3c9d3', A: '#8c94a2', x: '#2a2c34', t: '#ecd49c', T: '#c9a76a' };
const LINE = { light: { O: '#2a2c33', K: '#22242a', rim: '#2a2c33' }, dark: { O: '#0c0d10', K: '#0c0d10', rim: '#8e97a6' } };

// Paints one frame at k device pixels per sprite pixel. Returns the canvas plus its anchor:
// ax (body centre column, already mirrored when flipped) and gy (ground row).
const luma = (hex) => { const n = parseInt(hex.slice(1), 16); return (0.2126 * (n >> 16) + 0.7152 * ((n >> 8) & 255) + 0.0722 * (n & 255)) / 255; };
function paintFrame(spec, coat, eye, flip, theme, k) {
  const f = frameGrid(spec), C = COAT[coat] || COAT.orange, L = LINE[theme] || LINE.light;
  const fill = (ch) => (ch === 'e' ? EYE[eye] || EYE.g : C[ch] || INK[ch] || null);
  // in dark mode the outline turns into a light rim wherever it borders dark fur, so black
  // cats and dark calico patches keep their silhouette against a dark board
  const darkAt = (x, y) => {
    const ch = y >= 0 && y < f.h ? f.g[y][x] : undefined;
    if (ch && 'rRyYuUbBWgGhHpPaAxtT'.includes(ch)) return true; // accessories always separate from a dark board
    const c = ch && '.OK'.indexOf(ch) < 0 ? fill(ch) : null;
    return !!c && luma(c) < 0.3;
  };
  const cv = document.createElement('canvas');
  cv.width = f.w * k; cv.height = f.h * k;
  const x = cv.getContext('2d');
  for (let yy = 0; yy < f.h; yy++) for (let xx = 0; xx < f.w; xx++) {
    const ch = f.g[yy][xx];
    if (ch === '.') continue;
    let col;
    if (ch === 'O') col = L.rim !== L.O && (darkAt(xx - 1, yy) || darkAt(xx + 1, yy) || darkAt(xx, yy - 1) || darkAt(xx, yy + 1)) ? L.rim : L.O;
    else col = ch === 'K' ? L.K : fill(ch);
    if (!col) continue;
    x.fillStyle = col;
    x.fillRect((flip ? f.w - 1 - xx : xx) * k, yy * k, k, k);
  }
  return { cv, w: f.w, h: f.h, ax: flip ? f.w - 1 - f.ax : f.ax, gy: f.gy, hx: flip ? f.w - 1 - f.hx : f.hx, hy: f.hy };
}

/* effects art: same outline treatment as the cats */
const FXART = {
  z: ['zzzzz', '...z.', '..z..', '.z...', 'zzzzz'],
  zs: ['zzzz', '..z.', '.z..', 'zzzz'],
  heart: ['.hh.hh.', 'hWhhhhh', 'hhhhhhh', '.hhhhh.', '..hhh..', '...h...'],
  bang: ['rr', 'rr', 'rr', 'rr', '..', 'rr'],
  spark: ['..y..', '..y..', 'yyWyy', '..y..', '..y..'],
  note: ['..qqq', '..q.q', '..q..', 'qqq..', 'qqq..'],
  mouse: ['.......pp...', '.....mmmpm..', '..mmmmmmmKmm', 'MMmmmmmmmmmp', '....M...M...'],
  dust: ['.dd.', 'dddd', '.dd.'],
  boxFront: ['dddddddddddddddddddddd', 'cccccccccccccccccccccc', 'ccccccccccDDcccccccccc', 'ccccccccccDDcccccccccc', 'cccccccccccccccccccccc', 'cccccccccccccccccccccc', 'cccccccccccccccccccccc'],
  boxBack: ['dd....................dd', 'ddd..................ddd', '.dddddddddddddddddddddd.'],
};
// A running wheel on a low stand, side on: a ring with tread marks every 30 degrees. The four
// frames turn it by a quarter of a mark each. r: outer radius, foot: the stand under it, lift: how
// high the paws run above the floor, all in sprite pixels.
const WHEEL = { r: 18, foot: 2, lift: 5, marks: 12, frames: 4 };
function wheelRows(f) {
  const n = WHEEL.r * 2, mid = WHEEL.r - 0.5, arc = (Math.PI * 2) / WHEEL.marks;
  const g = Array.from({ length: n + WHEEL.foot }, () => Array(n).fill('.'));
  for (let y = 0; y < n; y++) for (let x = 0; x < n; x++) {
    const d = Math.hypot(x - mid, y - mid);
    if (d > WHEEL.r || d < WHEEL.r - 3) continue;
    // facing left the ground passes to the right, so the bottom of the ring does too
    const a = Math.atan2(y - mid, x - mid) + (f / WHEEL.frames) * arc + Math.PI * 2;
    g[y][x] = d > WHEEL.r - 1.2 ? 'M' : (a % arc) / arc < 0.3 ? 'D' : 'c';
  }
  for (let y = n - 2; y < n + WHEEL.foot; y++) for (let x = 0; x < n; x++) if (g[y][x] === '.' && Math.abs(x - mid) < 8 + (y - n) * 2) g[y][x] = 'M';
  return g.map((row) => row.join(''));
}
for (let f = 0; f < WHEEL.frames; f++) FXART['wheel' + f] = wheelRows(f);
const FXPAL = { q: '#8a5bd0', d: '#c9ced6', z: '#5b8def', h: '#ee8fa8', W: '#ffffff', r: '#e0534a', y: '#f2c14e', m: '#b8bec9', M: '#8f97a5', p: '#e9a3b4', c: '#c89b5f', d: '#a97b45', D: '#8a6236' };
function paintFx(name, theme, k, flip) {
  const rows = FXART[name], L = LINE[theme] || LINE.light;
  const w = rows[0].length + 2, h = rows.length + 2;
  const at = (x, y) => (x >= 1 && y >= 1 && x <= w - 2 && y <= h - 2 ? rows[y - 1][x - 1] : '.');
  const cv = document.createElement('canvas');
  cv.width = w * k; cv.height = h * k;
  const c = cv.getContext('2d');
  for (let y = 0; y < h; y++) for (let x = 0; x < w; x++) {
    let ch = at(x, y), col = null;
    if (ch === '.') { if (name !== 'dust' && (at(x - 1, y) !== '.' || at(x + 1, y) !== '.' || at(x, y - 1) !== '.' || at(x, y + 1) !== '.')) col = L.O; } // dust is a soft puff, no edge
    else col = ch === 'K' ? L.K : FXPAL[ch];
    if (!col) continue;
    c.fillStyle = col;
    c.fillRect((flip ? w - 1 - x : x) * k, y * k, k, k);
  }
  return { cv, w, h };
}

// Particle paths shared by the board and the showcase: glyph, offset in sprite pixels from the
// spawn point at age t seconds, and opacity. Motion steps in whole pixels, like the sprites.
export function fxPath(kind, t, life) {
  const fade = Math.max(0, Math.min(1, (life - t) / 0.6, t / 0.15));
  if (kind === 'zzz') { const s = Math.floor(t / 0.5); return { name: s < 2 ? 'zs' : 'z', x: s >> 1, y: -2 * s, a: fade }; }
  if (kind === 'heart') { const s = Math.floor(t / 0.2); return { name: 'heart', x: [0, 1, 1, 0, -1, -1][s % 6], y: -2 * s, a: fade }; }
  if (kind === 'note') { const s = Math.floor(t / 0.25); return { name: 'note', x: [0, 1, 0, -1][s % 4], y: -2 * s, a: fade }; }
  return { name: kind, x: 0, y: 0, a: fade };
}

// Sprite kit for the showcase and tests: same art and painter the board uses.
export function catKit({ theme = 'light', k = 2 } = {}) {
  const cache = new Map();
  return {
    frame(spec, coat = 'orange', eye = 'g', flip = false) {
      const key = JSON.stringify(spec) + coat + eye + (flip ? 1 : 0);
      let s = cache.get(key);
      if (!s) { s = paintFrame(spec, coat, eye, flip, theme, k); cache.set(key, s); }
      return s;
    },
    fx(name, flip = false) {
      const key = 'fx:' + name + (flip ? 1 : 0);
      let s = cache.get(key);
      if (!s) { s = paintFx(name, theme, k, flip); cache.set(key, s); }
      return s;
    },
    coats: Object.keys(COAT),
  };
}

/* ------------------------------------------------------------------ helpers */
const clamp = (v, a, b) => (v < a ? a : v > b ? b : v);
const rand = (a, b) => a + Math.random() * (b - a);
const pick = (arr) => arr[(Math.random() * arr.length) | 0];
const sign = (v) => (v < 0 ? -1 : 1);
const lsGet = (k) => { try { return localStorage.getItem(k); } catch { return null; } };
const lsSet = (k, v) => { try { localStorage.setItem(k, v); } catch { /* storage blocked */ } };
const isEditable = (t) => !!t && (t.isContentEditable || /^(INPUT|TEXTAREA|SELECT)$/.test(t.tagName));
const union = (a, b) => {
  if (!a) return b;
  if (!b) return a;
  const x = Math.min(a.x, b.x), y = Math.min(a.y, b.y);
  return { x, y, w: Math.max(a.x + a.w, b.x + b.w) - x, h: Math.max(a.y + a.h, b.y + b.h) - y };
};
const overlaps = (a, b) => a.x < b.x + b.w && a.x + a.w > b.x && a.y < b.y + b.h && a.y + a.h > b.y;
const hits = (r, list) => list.some((q) => r.left < q.right && r.right > q.left && r.top < q.bottom && r.bottom > q.top);

// Holiday hats: only the last week of October (witch) and December 19 to 25 (santa).
export function holidayHat(date) {
  const m = date.getMonth(), d = date.getDate();
  if (m === 9 && d >= 25) return 'witch';
  if (m === 11 && d >= 19 && d <= 25) return 'santa';
  return null;
}

/* ------------------------------------------------------------------ module */
export function createCats({ canvas, board, settings = {}, roster = [], onRosterChange, now } = {}) {
  const ctx = canvas.getContext('2d');
  canvas.setAttribute('aria-hidden', 'true');
  const clock = now || (() => new Date());
  const mq = window.matchMedia ? window.matchMedia('(prefers-reduced-motion: reduce)') : { matches: false };

  // holidayHats: 'auto' (one visit in four, in season) or 'force' (always, in season); demo only
  const S = { enabled: settings.enabled !== false, calm: !!settings.calm, sound: !!settings.sound, reduced: settings.reducedMotion ?? null, hats: settings.holidayHats === 'force' ? 'force' : 'auto' };
  const R = (roster || []).map((r) => ({
    name: String(r.name || pick(NAMES)),
    coat: COAT_NAMES.includes(r.coat) ? r.coat : pick(COAT_NAMES),
    personality: PERSONALITIES.includes(r.personality) ? r.personality : pick(PERSONALITIES),
  }));

  const G = { dpr: 1, k: 2, px: 2, theme: 'light' };
  const SZ = {}; // cat measurements in css px, from the art (setMetrics)
  const W = { vw: 0, vh: 0, cards: [], cardMap: new Map(), lanes: [], laneMap: new Map(), avoid: [], content: [], groundY: 0, ground: null, gaps: [] };
  const cats = [];
  const parts = [];
  const ghosts = [];
  const ptr = { x: -999, y: -999, t: 0, inside: false };
  const sim = { t: 0, spawnIn: 20, lastForced: -999, hintDone: !!lsGet(HINT_KEY), landed: 0, noSpawnUntil: 0 };
  const E = { box: null, mouse: null, rainbow: null, wheel: null, laser: { on: false, x: 0, y: 0 } };
  const cost = { buf: new Float32Array(240), i: 0, n: 0, slowFor: 0, throttle: false, frames: 0 };

  let offline = false, dragging = null, openId = null, lastCreated = null, lastWorked = null;
  let nextId = 1, running = false, rafId = 0, idleId = 0, lastTs = 0, skip = false, accum = 0;
  let hoverCat = null, holdStart = 0, holdAnchor = { x: 0, y: 0 }, prevCursor = null, cursorSet = false;
  let refreshQueued = false, forceFull = true, unsub = null, hiddenAt = 0;
  let shiftDown = false, konamiI = 0, typed = '', typedAt = 0, clicks = [], audio = null, destroyed = false;
  let sceneReq = null; // a frozen staged scene (mock and demo only)
  const afterRefresh = [];
  const still = () => S.calm || (S.reduced === null ? !!mq.matches : S.reduced);

  /* ---------------------------------------------------------------- sprites */
  const sprites = new Map();
  function sprite(spec, coat, eye, flip) {
    const key = `${spec.p}|${spec.f || 0}|${spec.t || 0}|${spec.h || ''}|${spec.a || ''}|${spec.s ? 1 : 0}|${spec.m || ''}|${spec.g || ''}|${coat}|${eye}|${flip ? 1 : 0}`;
    let s = sprites.get(key);
    if (!s) { s = paintFrame(spec, coat, eye, flip, G.theme, G.k); sprites.set(key, s); }
    return s;
  }
  function fxSprite(name, flip) {
    const key = 'fx|' + name + (flip ? 1 : 0);
    let s = sprites.get(key);
    if (!s) { s = paintFx(name, G.theme, G.k, flip); sprites.set(key, s); }
    return s;
  }
  const BUBBLE = { light: { bg: '#ffffff', fg: '#1a1d23', bd: '#2b2d33' }, dark: { bg: '#1c2027', fg: '#e6e8ec', bd: '#8b93a1' } };

  function setMetrics() {
    const dpr = window.devicePixelRatio || 1;
    G.dpr = dpr;
    G.k = Math.max(2, Math.round(2 * dpr));
    G.px = G.k / dpr;
    const px = G.px, sit = frameGrid({ p: 'sit' }), stand = frameGrid({ p: 'stand' }), nap = frameGrid({ p: 'sleep' }), cl = frameGrid({ p: 'climb' });
    SZ.h = sit.gy * px; // sitting height above the surface, ears included
    // room a hat adds above a sitting cat: the tallest one
    SZ.hat = Math.max(...Object.keys(ACC).map((a) => frameGrid({ p: 'sit', a }).gy - sit.gy)) * px;
    SZ.low = (nap.gy + 2) * px; // curled up, plus a little air
    SZ.w = stand.w * px;
    SZ.half = (stand.w / 2) * px;
    SZ.corner = 8.5 * px; // a perched cat's body centre, in from the card's side
    SZ.climbW = (cl.w - cl.ax) * px; // how far a climbing cat reaches out from the edge
    SZ.below = (cl.h - 1 - cl.gy) * px; // climbing: from the grip row down to the hind paws' bottom
    const l0 = frameGrid({ p: 'leap0' });
    SZ.leapBelow = (l0.h - 1 - l0.gy) * px; // takeoff: from the leap's anchor down to the hind paws
    SZ.base = 7 * px; // standing beside a card's side before the jump
    // a perched cat's box around its body centre: curled or crouched, either facing, tallest hat
    let l = 0, h = 0;
    for (const spec of Object.keys(ACC).flatMap((a) => [{ p: 'sleep', a, s: 1 }, { p: 'crouch', a, s: 1 }])) {
      const f = frameGrid(spec);
      l = Math.max(l, f.ax + 0.5, f.w - f.ax - 0.5); h = Math.max(h, f.gy);
    }
    SZ.perch = { l: l * px, r: l * px, h: h * px };
  }
  const snap = (v) => Math.round(v * G.dpr) / G.dpr;
  const grid = (v, step = 1) => Math.round(v / (G.px * step)) * G.px * step;

  function resizeCanvas(vw, vh) {
    setMetrics();
    W.vw = vw; W.vh = vh;
    canvas.width = Math.round(vw * G.dpr);
    canvas.height = Math.round(vh * G.dpr);
    ctx.setTransform(G.dpr, 0, 0, G.dpr, 0, 0);
    ctx.imageSmoothingEnabled = false;
    sprites.clear();
    forceFull = true;
  }
  function setThemeInternal(t) {
    G.theme = t === 'dark' ? 'dark' : 'light';
    sprites.clear();
    textW.clear();
    forceFull = true;
  }

  /* ---------------------------------------------------------------- world cache (layout reads happen here only) */
  const rectOf = (r) => ({ left: r.left, top: r.top, right: r.right, bottom: r.bottom, width: r.width, height: r.height });
  function scheduleRefresh() {
    if (refreshQueued || destroyed) return;
    refreshQueued = true;
    requestAnimationFrame(refresh);
  }
  function refresh() {
    refreshQueued = false;
    if (destroyed) return;
    const vw = document.documentElement.clientWidth, vh = window.innerHeight;
    if (vw !== W.vw || vh !== W.vh || (window.devicePixelRatio || 1) !== G.dpr) resizeCanvas(vw, vh);
    const raw = board.getCards() || [];
    W.cards = raw.map((c) => ({ id: c.id, lane: c.lane, rect: rectOf(c.rect || c.el.getBoundingClientRect()), vis: false }));
    W.cardMap = new Map(W.cards.map((c) => [c.id, c]));
    W.lanes = (board.getLanes() || []).map((l) => ({ lane: l.lane, rect: rectOf(l.rect) }));
    W.laneMap = new Map(W.lanes.map((l) => [l.lane, l]));
    W.avoid = (board.getAvoidRects() || []).map(rectOf);
    // each card's content box (its rect less its padding): a cat at rest never overlaps one
    W.content = raw.map((c, i) => {
      const r = W.cards[i].rect;
      if (!c.el) return { id: c.id, left: r.left, top: r.top, right: r.right, bottom: r.bottom };
      const cs = getComputedStyle(c.el), p = (k) => parseFloat(cs[k]) || 0;
      return { id: c.id, left: r.left + p('paddingLeft'), top: r.top + p('paddingTop'), right: r.right - p('paddingRight'), bottom: r.bottom - p('paddingBottom') };
    });
    // card text is never covered either, even when the adapter does not list it
    raw.forEach((c, i) => { if (c.el && c.lane !== 'waiting_on_me') textRects(c.el, W.cards[i].rect, vh, W.avoid); });
    buildWorld();
    reseatAll();
    forceFull = true; // the page moved under the canvas: repaint it whole once
    if (sceneReq) applyScene();
    const fns = afterRefresh.splice(0);
    for (const f of fns) f();
  }
  const textRange = document.createRange();
  function textRects(el, r, vh, out) {
    if (r.bottom < 0 || r.top > vh || r.width <= 0) return;
    const walk = document.createTreeWalker(el, NodeFilter.SHOW_TEXT);
    for (let n = walk.nextNode(); n; n = walk.nextNode()) {
      if (!n.nodeValue.trim()) continue;
      textRange.selectNodeContents(n);
      for (const q of textRange.getClientRects()) {
        if (q.width > 0 && q.height > 4) out.push({ left: q.left, top: q.top + 2, right: q.right, bottom: q.bottom - 2, width: q.width, height: q.height - 4 });
      }
    }
  }
  // allowed body-centre intervals on a horizontal line at y for something h tall
  function freeSpans(y, x1, x2, h, half = SZ.half) {
    let out = [[x1, x2]];
    const top = y - h, M = 2;
    for (const r of W.avoid.concat(W.content)) {
      if (r.bottom <= top - M || r.top >= y + M) continue;
      const bl = r.left - M - half, br = r.right + M + half;
      const next = [];
      for (const s of out) {
        if (br <= s[0] || bl >= s[1]) next.push(s);
        else { if (bl > s[0]) next.push([s[0], bl]); if (br < s[1]) next.push([br, s[1]]); }
      }
      out = next;
      if (!out.length) break;
    }
    return out.filter((s) => s[1] - s[0] >= 4);
  }
  function buildWorld() {
    const lb = W.lanes.length ? Math.max(...W.lanes.map((l) => l.rect.bottom)) : W.vh;
    W.groundY = Math.round(Math.min(W.vh - 4, lb - 2));
    const spans = freeSpans(W.groundY, -SZ.w - 30, W.vw + SZ.w + 30, SZ.h + SZ.hat);
    W.ground = { key: 'ground', kind: 'ground', y: W.groundY, spans, pick: spans.map((s) => [Math.max(s[0], SZ.half + 4), Math.min(s[1], W.vw - SZ.half - 4)]).filter((s) => s[1] - s[0] >= 4) };
    for (const c of W.cards) {
      const lane = W.laneMap.get(c.lane), r = c.rect;
      c.vis = !!lane && r.width > 0 && r.height > 0 && r.top >= lane.rect.top + 24 && r.top < lane.rect.bottom - 20 && r.top > 30 && r.top < W.vh - 40 && r.left >= lane.rect.left - 2 && r.right <= lane.rect.right + 2;
    }
    W.gaps = [];
    const ls = [...W.lanes].sort((a, b) => a.rect.left - b.rect.left);
    for (let i = 0; i < ls.length - 1; i++) W.gaps.push((ls[i].rect.right + ls[i + 1].rect.left) / 2);
    if (ls.length) W.gaps.push(ls[0].rect.left - 10, ls[ls.length - 1].rect.right + 10);
  }
  const onGround = (x) => W.ground.spans.some((s) => x >= s[0] - 1 && x <= s[1] + 1);
  function groundX(x) {
    let best = x, bd = Infinity;
    for (const s of W.ground.pick) { const v = clamp(x, s[0], s[1]); if (Math.abs(v - x) < bd) { bd = Math.abs(v - x); best = v; } }
    return best;
  }
  function groundSpot(near, range) {
    const P = W.ground.pick;
    if (!P.length) return null;
    if (near === undefined) { const s = pick(P); return rand(s[0], s[1]); }
    return groundX(near + rand(-range, range));
  }
  // a reachable perch at a card's top corner, or null. Climbing happens along the card's side.
  // far: when the lane's cards end too high to jump to, the way up is the lane's own edge (via)
  function corner(card, side, anyReach, far) {
    if (!card || !card.vis || card.lane === 'waiting_on_me') return null;
    const r = card.rect, px = G.px, edge = side > 0 ? r.right : r.left, y = r.top, P = SZ.perch;
    const others = W.content.filter((b) => b.id !== card.id);
    const box = (x) => ({ left: x - P.l, right: x + P.r, top: y - P.h, bottom: y - 1 });
    const clear = (b) => b.left >= 0 && b.right <= W.vw && !hits(b, W.avoid) && !hits(b, others);
    const pullX = edge - side * SZ.corner; // where the pull-up leaves it
    let x = pullX;
    if (!clear(box(x))) {
      // shift out over the card's side padding until the body clears the content above
      const above = others.filter((b) => b.bottom > y - P.h && b.top < y && b.right > r.left && b.left < r.right);
      if (!above.length) return null;
      x = side > 0 ? Math.max(pullX, Math.max(...above.map((b) => b.right)) + P.l + 1) : Math.min(pullX, Math.min(...above.map((b) => b.left)) - P.r - 1);
      // a perch keeps its body centre over the card; no further out than that
      if ((side > 0 ? x > edge : x < edge) || !clear(box(x))) return null;
    }
    // the climb is brief, so it may graze the edge of a panel; the perch itself may not
    const high = !anyReach && W.groundY - stackBottom(card.lane) > MOTION.reach;
    const L = high && far ? W.laneMap.get(card.lane).rect : null, via = L ? (side > 0 ? L.right : L.left) : null, foot = via ?? edge;
    const g = 6, strip = { left: (side > 0 ? edge - px : foot - SZ.climbW) + g, right: (side > 0 ? foot + SZ.climbW : edge + px) - g, top: y - 9 * px - SZ.hat + g, bottom: W.groundY - g };
    if (strip.left < 0 || strip.right > W.vw || hits(strip, W.avoid)) return null;
    // the stack must start within a jump of the floor; the cat never hangs on blank lane
    if (high && via === null) return null;
    // stand beside the card's side to jump; if that spot is taken, jump from just under the card
    const base = [foot + side * SZ.base, foot - side * SZ.base, foot - side * 2 * SZ.base].find(onGround);
    if (base === undefined) return null;
    return { card, side, x, y, edge, base, pullX, lane: card.lane, via };
  }
  function cornerOf(card, prefer, far) {
    const sides = prefer ? [prefer, -prefer] : Math.random() < 0.5 ? [1, -1] : [-1, 1];
    for (const s of sides) { const k = corner(card, s, false, far); if (k) return k; }
    return null;
  }
  // bottom of the lane's lowest visible card: a jump from the floor grabs its side if it can
  function stackBottom(lane) {
    let b = -Infinity;
    for (const c of W.cards) if (c.vis && c.lane === lane) b = Math.max(b, c.rect.bottom);
    return b;
  }

  /* ---------------------------------------------------------------- cat creation */
  const SPEEDS = { sleepy: 0.85, curious: 1.1, zoomies: 1.15 };
  const walkSpeed = (c) => MOTION.walk * (c.kitten ? 1.25 : SPEEDS[c.pers] || 1);
  function makeCat(o) {
    let hat = o.hat || null;
    if (hat === 'holiday') hat = holidayHat(clock());
    if (!hat && !o.staged) { const h = holidayHat(clock()); if (h && (S.hats === 'force' || Math.random() < 0.25)) hat = h; }
    return {
      id: nextId++, name: o.name || null, coat: o.coat, eyes: o.eyes || (o.coat === 'black' || o.coat === 'calico' || Math.random() < 0.25 ? 'y' : 'g'),
      pers: o.pers, kitten: !!o.kitten, variant: o.variant || null, leader: o.leader || null,
      x: 0, y: 0, dir: -1, mode: 'floor', surf: 'ground', perch: null, wall: null,
      st: 'idle', t: 0, anim: 0, alpha: 1, a: {}, plan: [], then: null, step: null,
      life: o.life || rand(180, 600), scarf: false, hat, mark: o.mark || null, buster: !!o.buster,
      size: o.size || null, own: o.own || null, fan: o.fan || null, fresh: !!o.own,
      bang: 0, bubble: null, hoverT: 0, zt: 1, hearts: 0, blinkIn: rand(2, 5), blinkT: 0, earIn: rand(6, 12), earT: 0,
      wag: 0, wagT: 0, wagRate: 0, ox: 0, oy: 0, sq: 0, vis: true, rect: { x: 0, y: 0, w: 0, h: 0 },
      spec: { p: 'sit' }, flip: false, dx: 0, dy: 0,
    };
  }

  /* ---------------------------------------------------------------- routes */
  // A route is a list of steps. Cats reach a card one way only: walk beside it, crouch, jump to
  // its side, hold, climb paw over paw, pull up at the top corner. They leave by backing over the
  // same corner, climbing down, and dropping the last short bit to the floor.
  function place(c) {
    if (c.mode === 'wall' && c.wall) return { kind: 'wall', ...c.wall, y: c.y };
    if (c.perch) return { kind: 'card', k: c.perch };
    return { kind: 'ground', x: c.x };
  }
  function route(c, dest) {
    const steps = [], px = G.px;
    let at = place(c);
    if (at.kind === 'card') {
      if (dest.corner && dest.corner.card.id === at.k.card.id && dest.corner.side === at.k.side) return steps;
      if (Math.abs(c.x - at.k.pullX) > 0.5) steps.push({ k: 'walk', x: at.k.pullX });
      steps.push({ k: 'face', dir: -at.k.side }, { k: 'over', corner: at.k });
      at = { kind: 'wall', edge: at.k.edge, side: at.k.side, lane: at.k.lane, y: at.k.y, via: at.k.via };
    }
    if (at.kind === 'wall') {
      const K = dest.corner;
      if (K && K.lane === at.lane && K.side === at.side) { steps.push({ k: 'climb', y: K.y }, { k: 'pull', corner: K }); settleOn(steps, K); return steps; }
      const letGo = W.groundY - SZ.below - Math.min(MOTION.dropMax, 14 * px);
      if (at.y < letGo) steps.push({ k: 'climb', y: letGo, edge: at.via ?? undefined });
      steps.push({ k: 'drop' }, { k: 'land' });
      at = { kind: 'ground', x: (at.via ?? at.edge) + at.side * SZ.base };
    }
    if (dest.ground !== undefined) { steps.push({ k: 'walk', x: groundX(dest.ground) }); return steps; }
    const K = dest.corner;
    if (!K) return steps;
    steps.push({ k: 'walk', x: K.base }, { k: 'face', dir: (K.via ?? K.edge) < K.base ? -1 : 1 }, { k: 'crouch' }); // face the card's side
    if (K.via != null) {
      // up the lane's edge, then across to the card's side once level with it
      steps.push({ k: 'leap', edge: K.via, side: K.side, lane: K.lane, via: K.via, y: W.groundY - SZ.below - 20 * px }, { k: 'cling' });
      steps.push({ k: 'climb', y: Math.min(W.groundY - SZ.below - 20 * px, K.card.rect.bottom - 6 * px) }, { k: 'climb', y: K.y, edge: K.edge }, { k: 'pull', corner: K });
      settleOn(steps, K);
      return steps;
    }
    // the grab lands on the lowest card: hind paws level with its bottom edge, front paws on its side
    const grip = Math.min(W.groundY - SZ.below - 6 * px, stackBottom(K.lane) - SZ.below);
    steps.push({ k: 'leap', edge: K.edge, side: K.side, lane: K.lane, y: Math.max(K.y, grip) }, { k: 'cling' });
    steps.push({ k: 'climb', y: K.y }, { k: 'pull', corner: K });
    settleOn(steps, K);
    return steps;
  }
  // the perch may sit further out than where the pull-up ends; edge along, then turn inward
  function settleOn(steps, K) {
    if (Math.abs(K.x - K.pullX) > 0.5) steps.push({ k: 'walk', x: K.x }, { k: 'face', dir: -K.side });
  }
  // go somewhere, then call then(c). In still mode the cat fades out and appears there.
  function go(c, dest, then, speed) {
    c.then = then || null;
    c.speed = speed || walkSpeed(c);
    c.step = null;
    if (still()) { c.plan = [{ k: 'tele', dest }]; return true; }
    const steps = route(c, dest);
    if (!steps) return false;
    c.plan = steps;
    if (!steps.length) arrive(c);
    else { steps[0].init = true; steps[0].t = 0; startStep(c, steps[0]); }
    return true;
  }
  function arrive(c) {
    c.plan = []; c.step = null;
    const f = c.then;
    c.then = null;
    if (f) f(c);
  }
  function setFloor(c, surf, x, y) { c.mode = 'floor'; c.surf = surf; c.wall = null; c.x = x; c.y = y; c.ox = 0; c.oy = 0; }

  // advances the first step; returns true while a route is running
  function runPlan(c, dt) {
    const s = c.plan[0];
    if (!s) return false;
    const px = G.px, M = MOTION;
    if (!s.init) { s.init = true; s.t = 0; startStep(c, s); }
    s.t += dt;
    let done = false;
    switch (s.k) {
      case 'walk': {
        const sp = s.speed || c.speed, dx = s.x - c.x;
        if (Math.abs(dx) > 0.5) c.dir = sign(dx);
        if (Math.abs(dx) <= sp * dt) { c.x = s.x; done = true; } else c.x += sign(dx) * sp * dt;
        c.gait = sp >= 60 ? 'run' : 'walk';
        // running kicks up little puffs behind the hind paws
        if (c.gait === 'run' && !still()) { c.dustIn = (c.dustIn || 0) - dt; if (c.dustIn <= 0) { c.dustIn = 0.16; fx('dust', c.x - c.dir * SZ.half, c.y - 2 * G.px, { life: 0.45, still: false }); } }
        break;
      }
      case 'face': c.dir = s.dir; done = true; break;
      case 'crouch': done = s.t >= M.crouch; break;
      case 'land': done = s.t >= M.land; break;
      case 'cling': done = s.t >= M.cling; break;
      case 'wait': done = s.t >= s.d; break;
      case 'leap': {
        // the front paws lead: straight across, rising fast then slowing into the grab
        const u = Math.min(1, s.t / s.d);
        s.u = u;
        c.x = s.x0 + (s.x1 - s.x0) * u;
        c.y = s.y0 + (s.y1 - s.y0) * (1 - (1 - u) * (1 - u));
        if (u >= 1) { c.mode = 'wall'; c.wall = { edge: s.edge, side: s.side, lane: s.lane, via: s.via }; c.x = s.x1; c.y = s.y1; done = true; }
        break;
      }
      case 'climb': {
        const up = s.y < c.y, sp = up ? M.climb : M.down, dy = s.y - c.y;
        if (s.edge !== undefined && c.wall) { // sidle over to another edge on the way
          const dx = s.edge - c.wall.edge;
          c.wall.edge += sign(dx) * Math.min(Math.abs(dx), sp * dt);
          c.x = c.wall.edge + c.wall.side * px / 2;
        }
        if (Math.abs(dy) <= sp * dt) { c.y = s.y; done = true; } else c.y += sign(dy) * sp * dt;
        break;
      }
      case 'pull': case 'over': {
        s.phase = Math.min(2, Math.floor(s.t / M.pull));
        if (s.t >= M.pull * 3) {
          const K = s.corner;
          if (s.k === 'pull') { setFloor(c, 'card:' + K.card.id, K.pullX, K.y); c.perch = K; c.dir = -K.side; }
          else { c.mode = 'wall'; c.perch = null; c.wall = { edge: K.edge, side: K.side, lane: K.lane, via: K.via }; c.x = K.edge + K.side * px / 2; c.y = K.y; c.dir = -K.side; }
          done = true;
        }
        break;
      }
      case 'drop': case 'hop': {
        s.vy = Math.min(M.terminal, s.vy + M.gravity * dt);
        c.y += s.vy * dt;
        if (s.vx) { const before = c.x; c.x += s.vx * dt; if (Math.abs(c.x - s.x0) >= s.reach) { c.x = s.x0 + sign(s.vx) * s.reach; s.vx = 0; } if (before === c.x) s.vx = 0; }
        if (c.y >= W.groundY) { setFloor(c, 'ground', groundX(c.x), W.groundY); c.perch = null; done = true; }
        break;
      }
      case 'tele': {
        const T = s;
        if (!T.moved) {
          c.alpha = Math.max(0, 1 - T.t / 0.15);
          if (T.t >= 0.15) {
            T.moved = true; T.t = 0;
            const K = T.dest.corner;
            c.perch = null;
            if (K) { setFloor(c, 'card:' + K.card.id, K.x, K.y); c.perch = K; c.dir = -K.side; }
            else setFloor(c, 'ground', groundX(T.dest.ground !== undefined ? T.dest.ground : c.x), W.groundY);
          }
        } else { c.alpha = Math.min(1, T.t / 0.15); if (T.t >= 0.15) { c.alpha = 1; done = true; } }
        break;
      }
      default: done = true;
    }
    if (done) {
      c.plan.shift();
      if (!c.plan.length) arrive(c);
      else { const n = c.plan[0]; if (!n.init) { n.init = true; n.t = 0; startStep(c, n); } } // no in-between frame
    }
    return true;
  }
  function startStep(c, s) {
    const px = G.px;
    if (s.k === 'leap') {
      // takeoff from the crouch's front paws with the hind paws still on the floor; land on the grip
      const y0 = c.y - SZ.leapBelow, y1 = s.y;
      Object.assign(s, { x0: c.x + c.dir * 8.5 * px, y0, x1: s.edge + s.side * px / 2, y1, d: clamp(0.26 + (y0 - y1) / 500, 0.3, 0.55) });
      c.mode = 'air';
    } else if (s.k === 'drop') {
      // let go: the body swings out to land on its feet beside the wall
      const w = c.wall || { edge: c.x, side: 1 };
      Object.assign(s, { vy: 0, vx: 0 });
      c.x = w.edge + w.side * SZ.base; c.y = c.y + SZ.below; c.mode = 'air'; c.wall = null;
    } else if (s.k === 'over' || s.k === 'pull') {
      const K = s.corner;
      c.x = K.edge + K.side * px / 2; c.y = K.y; c.dir = -K.side; c.mode = 'wall';
      if (s.k === 'pull') c.wall = { edge: K.edge, side: K.side, lane: K.lane, via: K.via };
      c.perch = null;
    }
  }

  /* ---------------------------------------------------------------- effects and bubbles */
  function fx(kind, x, y, o) { parts.push({ kind, x, y, t: 0, life: 1, dir: 1, ...o }); }
  const textW = new Map();
  const mctx = document.createElement('canvas').getContext('2d');
  const BFONT = '600 11px ui-monospace, "Cascadia Mono", Menlo, monospace';
  function bubbleW(text) {
    let w = textW.get(text);
    if (w === undefined) { mctx.font = BFONT; w = Math.ceil(mctx.measureText(text).width) + 14; textW.set(text, w); }
    return w;
  }
  const say = (c, text, dur = 1.6) => { c.bubble = { text, t: dur, dur }; };
  // the crown of the head in css px, from the current frame
  function headPos(c) {
    const f = sprite(c.spec, c.coat, c.eyes, c.flip), px = G.px;
    const left = c.dx - (f.ax + 0.5) * px, top = c.dy - f.gy * px;
    return { x: left + (f.hx + 0.5) * px, y: top + f.hy * px, fwd: c.flip ? 1 : -1 };
  }
  function sparkBurst(x, y, n = 6) {
    if (still()) { for (let i = 0; i < 3; i++) fx('spark', x + (i - 1) * 14, y - 4 - (i === 1 ? 8 : 0), { life: 1.2, still: true }); return; }
    for (let i = 0; i < n; i++) fx('spark', x, y, { life: 0.8, a: (i / n) * Math.PI * 2 + rand(-0.2, 0.2) });
  }
  function confetti(x, y) {
    const cols = ['#e5534b', '#f0c040', '#5b8def', '#6ac46a', '#ee8fa8'];
    for (let i = 0; i < (still() ? 10 : 28); i++) fx('confetti', x, y, { life: 2, vx: rand(-60, 60), vy: rand(-110, -30), col: pick(cols), still: still() });
  }

  /* ---------------------------------------------------------------- audio (off by default) */
  function ensureAudio() {
    if (!S.sound) return null;
    try {
      if (!audio) audio = new (window.AudioContext || window.webkitAudioContext)();
      if (audio.state === 'suspended') audio.resume();
      return audio;
    } catch { return null; }
  }
  let lastPurr = 0;
  function purr() {
    const a = ensureAudio();
    if (!a || a.currentTime - lastPurr < 1.1) return;
    lastPurr = a.currentTime;
    const len = a.sampleRate * 1.3, buf = a.createBuffer(1, len, a.sampleRate), ch = buf.getChannelData(0);
    for (let i = 0; i < len; i++) ch[i] = Math.random() * 2 - 1;
    const src = a.createBufferSource(); src.buffer = buf;
    const lp = a.createBiquadFilter(); lp.type = 'lowpass'; lp.frequency.value = 220;
    const g = a.createGain(); g.gain.value = 0;
    const lfo = a.createOscillator(); lfo.frequency.value = 24;
    const lg = a.createGain(); lg.gain.value = 0.12;
    lfo.connect(lg); lg.connect(g.gain);
    const env = a.createGain(); env.gain.setValueAtTime(0, a.currentTime); env.gain.linearRampToValueAtTime(0.5, a.currentTime + 0.1); env.gain.linearRampToValueAtTime(0, a.currentTime + 1.3);
    src.connect(lp); lp.connect(g); g.connect(env); env.connect(a.destination);
    src.start(); lfo.start(); lfo.stop(a.currentTime + 1.3);
  }
  function meow() {
    const a = ensureAudio();
    if (!a) return;
    const o = a.createOscillator(), g = a.createGain(), f = a.createBiquadFilter();
    o.type = 'sawtooth'; f.type = 'bandpass'; f.frequency.value = 1400;
    const t = a.currentTime;
    o.frequency.setValueAtTime(520, t); o.frequency.linearRampToValueAtTime(860, t + 0.12); o.frequency.linearRampToValueAtTime(480, t + 0.4);
    g.gain.setValueAtTime(0, t); g.gain.linearRampToValueAtTime(0.12, t + 0.05); g.gain.linearRampToValueAtTime(0, t + 0.42);
    o.connect(f); f.connect(g); g.connect(a.destination); o.start(t); o.stop(t + 0.45);
  }

  /* ---------------------------------------------------------------- states */
  const busyStates = ['startle', 'leave', 'fade', 'enter'];
  const awake = (c) => !c.plan.length && ['idle', 'sit', 'groom', 'stretch', 'sulk', 'act'].includes(c.st) && c.mode === 'floor' && !c.perch;
  const onFloor = (c) => c.mode === 'floor' && !c.perch;
  function setState(c, st, a) {
    c.st = st; c.t = 0; c.a = a || {};
    c.ox = 0; c.oy = 0; c.wagRate = 0;
    switch (st) {
      case 'idle': c.a.roll = c.fresh ? 0 : c.a.roll ?? rand(4, 10); // a regular gets straight to it
        c.a.pause = rand(0.6, 1.8); break;
      case 'sit': c.a.dur = c.a.dur ?? rand(6, 14); break;
      case 'groom': c.a.dur = c.a.dur ?? rand(4, 7); break;
      case 'stretch': c.a.dur = still() ? 1.2 : 2.4; break;
      case 'sleep': {
        const wk = [0, 6].includes(clock().getDay());
        c.a.dur = c.a.dur ?? rand(60, 240) * (c.pers === 'sleepy' ? 1.4 : 1) * (wk ? 1.4 : 1) * (c.kitten ? 0.4 : 1);
        c.zt = 0.8; break;
      }
      case 'lap': c.a.dur = c.a.dur ?? rand(14, 24); c.a.purrIn = 0; break;
      case 'startle': c.bang = 0.9; break;
      case 'sulk': c.a.dur = c.a.dur ?? 2.2; break;
      case 'act': c.a = { pose: { p: 'sit' }, dur: 1, anim: 'none', ...c.a }; if (c.a.face !== undefined) faceX(c, c.a.face); break;
      case 'petted': c.hearts = 0; c.a.lastIn = 0; break;
      case 'chase': c.a.kind = c.a.kind || 'cursor'; c.a.replan = 0; c.a.crouch = 0; break;
      default: break;
    }
  }
  const faceX = (c, x) => { if (Math.abs(x - c.x) > 3) c.dir = x < c.x ? -1 : 1; };
  function interruptible(c) { return awake(c) || (c.st === 'idle' && c.plan.length && c.mode === 'floor' && !c.perch && c.plan.every((s) => s.k === 'walk')); }
  function nearest(x, y, filter) {
    let best = null, bd = Infinity;
    for (const c of cats) {
      if (!interruptible(c) || (filter && !filter(c))) continue;
      const d = Math.hypot(c.x - x, c.y - y);
      if (d < bd) { bd = d; best = c; }
    }
    return best;
  }
  const cardCenter = (id) => { const k = W.cardMap.get(id); return k ? { x: (k.rect.left + k.rect.right) / 2, y: (k.rect.top + k.rect.bottom) / 2 } : null; };
  const perchedOn = (id) => cats.filter((c) => c.perch && c.perch.card.id === id);
  const targeted = (id) => cats.some((c) => (c.perch && c.perch.card.id === id) || (c.target === id));
  function cardAt(x, y) {
    for (const k of W.cards) if (k.vis && x >= k.rect.left && x <= k.rect.right && y >= k.rect.top && y <= k.rect.bottom) return k;
    return null;
  }

  // a card nobody is reading, moving, or already lying on
  function nappable(k) {
    const hovered = cardAt(ptr.x, ptr.y);
    return k.vis && k.lane !== 'waiting_on_me' && k.id !== dragging && k.id !== openId && !(hovered && hovered.id === k.id) && !targeted(k.id);
  }
  // naps: Done is the favourite, then Ready, then In flight; never Waiting on me
  function napChoices() {
    const out = [];
    for (const k of W.cards) {
      if (!nappable(k)) continue;
      const K = cornerOf(k);
      if (!K) continue;
      out.push({ K, score: (k.lane === 'done' ? 3 : k.lane === 'ready' ? 2 : 1) + rand(0, 1.3) });
    }
    return out.sort((a, b) => b.score - a.score).slice(0, 3);
  }
  function napOn(c, K, then) {
    c.target = K.card.id;
    setState(c, 'idle', { roll: Infinity });
    const ok = go(c, { corner: K }, (cc) => {
      cc.target = null;
      if (!cc.perch || cc.perch.card.id !== K.card.id) { setState(cc, 'idle'); return; }
      // turn around twice, low, then curl up
      if (then) then(cc); else setState(cc, 'act', { pose: { p: 'crouch' }, dur: still() ? 0.6 : 1.4, anim: 'turn', then: (c3) => setState(c3, 'sleep') });
    });
    if (!ok) { c.target = null; setState(c, 'idle'); }
    return ok;
  }
  // the lap cat: onto the card being worked on, the one an agent touched last if it can be reached
  function lapNap(c) {
    const ks = W.cards.filter((k) => k.lane === 'in_flight' && nappable(k)).map((k) => ({ k, r: k.id === lastWorked ? 1 : Math.random() })).sort((a, b) => b.r - a.r);
    for (const { k } of ks) {
      const K = cornerOf(k, undefined, true);
      if (K) return napOn(c, K, (cc) => setState(cc, 'act', { pose: { p: 'crouch' }, dur: still() ? 0.6 : 1.4, anim: 'turn', then: (c3) => setState(c3, 'lap') }));
    }
    return false;
  }
  // the thing a regular visitor comes for; false when the board has no room for it right now
  function ownThing(c) {
    if (offline) return false;
    if (c.own === 'wheel') return startWheel(c);
    if (c.own === 'lap') return lapNap(c);
    return false;
  }
  function floorNap(c) {
    const lanes = W.lanes.filter((l) => l.lane !== 'waiting_on_me');
    if (!lanes.length) return false;
    const L = lanes.find((l) => l.lane === 'done') && Math.random() < 0.5 ? lanes.find((l) => l.lane === 'done') : pick(lanes);
    const x = groundX(rand(L.rect.left + SZ.half, L.rect.right - SZ.half));
    if (!onGround(x)) return false;
    setState(c, 'idle', { roll: Infinity });
    go(c, { ground: x }, (cc) => setState(cc, 'act', { pose: { p: 'crouch' }, dur: still() ? 0.6 : 1.4, anim: 'turn', then: (c3) => setState(c3, 'sleep') }));
    return true;
  }
  function pickNap(c) {
    const ch = napChoices();
    if (!ch.length) return floorNap(c);
    const tot = ch.reduce((a, e) => a + e.score, 0);
    let r = Math.random() * tot, choice = ch[0];
    for (const e of ch) { r -= e.score; if (r <= 0) { choice = e; break; } }
    return napOn(c, choice.K);
  }
  function wanderTo(c) {
    const x = groundSpot(c.x, 260);
    if (x === null) return;
    if (Math.abs(x - c.x) < 30) return;
    // the orange cat sometimes walks right into the edge of the floor
    if (c.coat === 'orange' && !c.kitten && Math.random() < 0.15) {
      const sp = W.ground.pick.find((s) => c.x >= s[0] - 1 && c.x <= s[1] + 1);
      if (sp) { go(c, { ground: c.dir < 0 ? sp[0] : sp[1] }, (cc) => setState(cc, 'act', { pose: { p: 'sit', h: 'blink' }, dur: 1.1, anim: 'bonk' })); return; }
    }
    go(c, { ground: x }, (cc) => { cc.a.pause = rand(0.8, 2.2); });
  }
  function decide(c) {
    if (c.perch) {
      // perched without a nap: look around a little, then climb down
      return go(c, { ground: c.perch.base }, (cc) => setState(cc, 'idle')) || setState(c, 'sit');
    }
    // first thing on a visit, then every so often
    if (c.fresh) { c.fresh = false; if (ownThing(c)) return undefined; }
    const hr = clock().getHours(), night = hr >= 22 || hr < 5, weekend = [0, 6].includes(clock().getDay());
    const w = { sit: 30, groom: 15, stretch: 10, nap: 22, walk: 23 };
    if (c.pers === 'sleepy') { w.nap *= 2; w.sit *= 1.2; }
    if (weekend) w.nap *= 1.5;
    if (c.pers === 'zoomies') w.zoom = 18;
    if (night) w.zoom = (w.zoom || 0) + 12;
    if (hr === 6 && !c.kitten) w.yawn = 25;
    if (c.pers === 'curious' && lastCreated && W.cardMap.get(lastCreated)) w.visit = 20;
    if (chaseOk() && (c.pers === 'curious' || Math.random() < 0.3)) w.chase = 4;
    if (c.variant === 'liquid') w.pour = 18;
    if (c.own === 'wheel' || c.own === 'lap') w.own = 45;
    if (c.own === 'wander') { w.walk = 90; w.nap = 8; }
    if (offline) w.nap = 0;
    if (c.kitten) { w.nap = 0; w.groom = 5; }
    const keys = Object.keys(w).filter((k) => w[k] > 0);
    let r = Math.random() * keys.reduce((a, k) => a + w[k], 0), choice = 'walk';
    for (const k of keys) { r -= w[k]; if (r <= 0) { choice = k; break; } }
    switch (choice) {
      case 'sit': return setState(c, 'sit');
      case 'groom': return setState(c, 'groom');
      case 'stretch': return setState(c, 'stretch');
      case 'yawn': return setState(c, 'act', { pose: { p: 'sit', h: 'yawn' }, dur: 1.6, then: (cc) => setState(cc, 'sit') });
      case 'own': if (!ownThing(c)) setState(c, 'sit'); return undefined;
      case 'nap': if (!pickNap(c)) setState(c, 'sit'); return undefined;
      case 'zoom': {
        const x = groundSpot();
        if (x === null) return setState(c, 'sit');
        setState(c, 'idle');
        return go(c, { ground: x }, (cc) => setState(cc, 'act', { pose: { p: 'sit' }, dur: 0.8, then: (c3) => setState(c3, 'idle') }), MOTION.run);
      }
      case 'visit': {
        const k = W.cardMap.get(lastCreated), K = cornerOf(k);
        if (!K) return setState(c, 'sit');
        return napOn(c, K, (cc) => setState(cc, 'act', { pose: { p: 'crouch' }, dur: 2, anim: 'sniff', then: (c3) => setState(c3, 'idle', { roll: 2 }) }));
      }
      case 'chase': return setState(c, 'chase', { kind: 'cursor', dur: rand(2, 3) });
      case 'pour': {
        const x = groundSpot(c.x, 120);
        return setState(c, 'pour', { to: x === null ? c.x : x });
      }
      default: setState(c, 'idle', { roll: rand(4, 9) }); return wanderTo(c);
    }
  }
  function chaseOk() {
    if (still() || !ptr.inside) return false;
    const since = performance.now() - ptr.t;
    if (since < 250 || since > 2500) return false;
    for (const l of W.lanes) if (ptr.x >= l.rect.left && ptr.x <= l.rect.right && ptr.y >= l.rect.top && ptr.y <= l.rect.bottom) return true;
    return false;
  }

  /* ---------------------------------------------------------------- cat update */
  function updateCat(c, dt, stillNow) {
    c.t += dt;
    if (!stillNow) c.anim += dt;
    if (c.bang > 0) c.bang -= dt;
    if (c.bubble) { c.bubble.t -= dt; if (c.bubble.t <= 0) c.bubble = null; }
    c.hoverT = hoverCat === c ? c.hoverT + dt : 0;
    // blinks and ear twitches run on their own clocks, apart from the tail
    c.blinkIn -= dt; if (c.blinkIn <= 0) { c.blinkT = 0.14; c.blinkIn = rand(2.5, 5.5); if (Math.random() < 0.2) c.blinkIn = 0.3; }
    if (c.blinkT > 0) c.blinkT -= dt;
    c.earIn -= dt; if (c.earIn <= 0) { c.earT = 0.3; c.earIn = rand(7, 14); }
    if (c.earT > 0) c.earT -= dt;
    // tail: calm wag (0,1,2,1) when content, quicker flick when watching something
    if (c.wagRate > 0 || Math.floor(c.wagT) % 4 !== 0) c.wagT += dt * (c.wagRate || 2.2); // a wag always settles back on frame 0
    if (c.st === 'fade') { c.alpha = Math.max(0, 1 - c.t / 0.4); if (c.t >= 0.4) c.dead = true; return; }
    if (c.alpha < 1 && !(c.plan[0] && c.plan[0].k === 'tele')) c.alpha = Math.min(1, c.alpha + dt / 0.15);
    // lifetime (naps extend it)
    if (c.st !== 'sleep' && c.st !== 'leave' && c.st !== 'loaf' && c.st !== 'box' && c.st !== 'lap' && c.st !== 'wheel') {
      c.life -= dt;
      if (c.life <= 0 && awake(c)) { leave(c); return; }
    }
    if (runPlan(c, dt)) return;
    const fn = UPD[c.st];
    if (fn) fn(c, dt, stillNow);
  }

  function leave(c) {
    c.leader = null;
    setState(c, 'leave');
    if (still()) { c.plan = []; setState(c, 'fade'); return; }
    const tx = c.x < W.vw / 2 ? -SZ.w - 10 : W.vw + SZ.w + 10;
    c.speed = MOTION.hurry;
    const steps = route(c, { ground: c.x });
    if (!steps) { setState(c, 'fade'); return; }
    steps.push({ k: 'walk', x: tx });
    c.plan = steps; c.then = (cc) => { cc.dead = true; };
  }

  // startled: a puffed pop with a red !, then off the card and straight down to the floor
  function startleCat(c, cause) {
    if (c.st === 'startle' || c.st === 'leave' || c.st === 'fade') return;
    c.target = null; c.petting = false; c.then = null; c.plan = [];
    c.a = {}; c.scared = true;
    setState(c, 'startle', { cause });
    if (still()) c.bang = 1.0;
  }
  // turn to the open side and hop just past the card's edge, then drop
  function hopOff(c) {
    const K = c.perch;
    c.perch = null;
    c.dir = K.side;
    c.plan = [{ k: 'hop', init: true, t: 0, vx: K.side * 70, vy: -55, x0: c.x, reach: Math.abs(K.edge + K.side * SZ.base - c.x) }, { k: 'land' }];
    c.mode = 'air';
  }
  function afterStartle(c) {
    if (still()) {
      c.perch = null; c.mode = 'floor';
      setFloor(c, 'ground', groundX(c.x), W.groundY);
      return flee(c);
    }
    if (c.perch) { hopOff(c); c.then = (cc) => flee(cc); return undefined; }
    if (c.mode === 'wall') { c.plan = [{ k: 'drop' }, { k: 'land' }]; c.then = (cc) => flee(cc); return undefined; }
    return flee(c);
  }
  function flee(c) {
    const away = -c.dir;
    let x = null, bd = Infinity;
    for (const g of W.gaps) {
      const v = groundX(g), d = Math.abs(v - c.x);
      if (d < 70) continue;
      if (d < bd) { bd = d; x = v; }
    }
    if (x === null) x = groundSpot(c.x, 300);
    setState(c, 'idle', { roll: Infinity });
    c.fleeing = true;
    go(c, { ground: x }, (cc) => { cc.fleeing = false; cc.scared = false; setState(cc, 'sulk'); cc.dir = away; }, MOTION.flee);
  }

  function reseatAll() {
    if (E.wheel) {
      E.wheel.y = W.groundY;
      if (!wheelSpans().some((s) => E.wheel.x >= s[0] - 1 && E.wheel.x <= s[1] + 1)) dropWheel(); // a card needs the room
    }
    for (const c of cats) {
      if (c.perch) {
        const k = W.cardMap.get(c.perch.card.id);
        if (!k || !k.vis || k.lane !== c.perch.lane) { startleCat(c, 'moved'); continue; }
        const K = corner(k, c.perch.side, false, c.perch.via != null) || { ...c.perch, card: k, y: k.rect.top, x: (c.perch.side > 0 ? k.rect.right : k.rect.left) - c.perch.side * SZ.corner, edge: c.perch.side > 0 ? k.rect.right : k.rect.left };
        c.perch = K;
        if (!c.plan.length) { c.x = K.x; c.y = K.y; }
        continue;
      }
      if (c.mode === 'wall' && c.wall) {
        const lane = W.laneMap.get(c.wall.lane);
        if (!lane) { c.plan = [{ k: 'drop' }, { k: 'land' }]; c.then = (cc) => setState(cc, 'idle'); continue; }
        const card = W.cards.find((k) => k.lane === c.wall.lane && k.vis);
        // on the lane's own edge: let go if the lane moved, otherwise carry on
        if (c.wall.via != null) { if (Math.abs((c.wall.side > 0 ? lane.rect.right : lane.rect.left) - c.wall.via) > 1) { c.plan = [{ k: 'drop' }, { k: 'land' }]; c.then = (cc) => setState(cc, 'idle'); continue; } }
        else if (card) { c.wall.edge = c.wall.side > 0 ? card.rect.right : card.rect.left; c.x = c.wall.edge + c.wall.side * G.px / 2; }
        for (const s of c.plan) if (s.corner) { const k = W.cardMap.get(s.corner.card.id); if (!k || !k.vis) { c.plan = [{ k: 'drop' }, { k: 'land' }]; c.then = (cc) => setState(cc, 'idle'); break; } }
        continue;
      }
      if (c.mode === 'floor' && c.surf === 'ground') {
        c.y = W.groundY;
        if (!c.plan.length && !onGround(c.x) && c.st !== 'enter' && c.st !== 'leave') { const x = groundX(c.x); if (still()) c.x = x; else go(c, { ground: x }, null, MOTION.hurry); }
      }
    }
    if (E.box) E.box.y = W.groundY;
    if (E.mouse) E.mouse.y = W.groundY;
  }

  function petAsleep(c, dt, stillNow) {
    if (!c.petting) return;
    c.hearts -= dt;
    if (c.hearts <= 0) { c.hearts = 0.55; const h = headPos(c); fx('heart', h.x, h.y, { life: 1.3, still: stillNow, dir: h.fwd }); purr(); }
    if (hoverCat !== c) c.petting = false;
  }

  /* per-state updates */
  const UPD = {
    idle(c, dt) {
      if (c.kitten && c.leader) { setState(c, 'follow'); return; }
      if (c.a.pause > 0) { c.a.pause -= dt; return; }
      c.a.roll -= dt;
      if (c.a.roll <= 0) { decide(c); return; }
      if (c.perch) { if (c.t > 1) decide(c); return; }
      wanderTo(c);
      if (!c.plan.length) c.a.pause = 1;
    },
    sit(c) {
      if (c.t >= c.a.dur) return setState(c, 'idle');
      const near = ptr.inside && Math.hypot(ptr.x - c.x, ptr.y - (c.y - 14)) < 120;
      c.wagRate = c.a.flick || near ? 4 : c.t % 9 < 3 ? 2.2 : 0;
      if (c.a.look !== undefined) faceX(c, c.a.look);
      else if (ptr.inside && performance.now() - ptr.t < 4000 && Math.hypot(ptr.x - c.x, ptr.y - c.y) < 220) faceX(c, ptr.x);
      return undefined;
    },
    groom(c) { if (c.t >= c.a.dur) setState(c, 'idle'); },
    stretch(c) { if (c.t >= c.a.dur) { setState(c, 'idle'); c.a.pause = 0.3; } },
    sleep(c, dt, stillNow) {
      if (!stillNow) {
        c.zt -= dt;
        if (c.zt <= 0) { c.zt = 1.9; const h = headPos(c); fx('zzz', h.x, h.y, { life: 3.4, dir: h.fwd }); }
      }
      petAsleep(c, dt, stillNow);
      if (c.a.dur !== Infinity && c.t >= c.a.dur) {
        if (c.perch) setState(c, 'act', { pose: { p: 'crouch', h: 'blink' }, dur: 0.8, then: (cc) => setState(cc, 'idle') });
        else setState(c, 'stretch');
      }
    },
    startle(c, dt, stillNow) {
      c.oy = !stillNow && c.t < 0.15 ? -2 * G.px : 0; // the puff pops up a hair
      if (c.t >= (stillNow ? 1.0 : 0.45)) { c.oy = 0; afterStartle(c); }
    },
    sulk(c) { if (c.t >= c.a.dur) setState(c, 'idle'); },
    act(c, dt, stillNow) {
      const A = c.a, u = Math.min(1, c.t / A.dur);
      c.ox = 0; c.oy = 0;
      if (!stillNow) {
        if (A.anim === 'bounce') c.oy = -Math.round(Math.abs(Math.sin(u * Math.PI * (A.n || 1))) * (A.lift || 8)) * G.px;
        else if (A.anim === 'spin') { c.oy = -Math.round(Math.sin(u * Math.PI) * 10) * G.px; c.dir = Math.floor(c.t * 6) % 2 ? 1 : -1; }
        else if (A.anim === 'bonk') c.ox = u < 0.2 ? c.dir * G.px * (u < 0.1 ? 1 : 0) : 0;
        else if (A.anim === 'sniff') c.oy = Math.floor(c.t * 5) % 2 ? G.px : 0;
        else if (A.anim === 'turn') c.dir = u < 0.33 ? c.dir : u < 0.66 ? -(A.d0 || (A.d0 = c.dir)) : A.d0;
      }
      if (c.t >= A.dur) { c.ox = 0; c.oy = 0; if (A.then) A.then(c); else setState(c, 'idle'); }
    },
    petted(c, dt, stillNow) {
      c.hearts -= dt;
      c.wagRate = 2.2;
      c.ox = !stillNow && Math.floor(c.t * 9) % 2 ? G.px / 2 : 0; // the purr, as a one-pixel shiver
      if (c.hearts <= 0) { c.hearts = 0.5; const h = headPos(c); fx('heart', h.x, h.y, { life: 1.3, still: stillNow, dir: h.fwd }); purr(); }
      const r = c.rect;
      const inside = hoverCat === c && ptr.x >= r.x - 8 && ptr.x <= r.x + r.w + 8 && ptr.y >= r.y - 8 && ptr.y <= r.y + r.h + 8;
      if (inside) c.a.lastIn = c.t;
      if (c.t - c.a.lastIn > 0.5) setState(c, 'sit', { dur: 2.5 });
    },
    chase(c, dt) {
      const k = c.a.kind;
      let tgt = null;
      if (k === 'laser') tgt = E.laser.on ? E.laser : null;
      else if (k === 'mouse') tgt = E.mouse && !E.mouse.gone ? E.mouse : null;
      else tgt = c.t < (c.a.dur || 3) && ptr.inside ? ptr : null;
      if (!tgt || !onFloor(c)) { if (offline && c.fan) gutterSleep(c); else setState(c, 'sit', { dur: 1.2 }); return; }
      const fan = k === 'laser' ? c.fan : null, reach = fan ? fan.reach : 24;
      faceX(c, tgt.x);
      if (c.a.crouch > 0) {
        c.a.crouch -= dt;
        c.ox = Math.floor(c.t * 10) % 2 ? G.px : 0;
        if (c.a.crouch <= 0) {
          c.ox = 0;
          setState(c, 'act', { kind: k, pose: { p: 'run', f: 0 }, dur: 0.35, anim: 'bounce', n: 1, lift: fan ? fan.lift : 8, then: (cc) => { if (k === 'mouse') batMouse(); if (cc.size === 'big') for (const s of [-1, 1]) fx('dust', cc.x + s * SZ.half, cc.y - 2 * G.px, { life: 0.45 }); setState(cc, 'chase', { kind: k, dur: 1.5 }); } });
        }
        return;
      }
      const d = Math.abs(tgt.x - c.x);
      if (d < (k === 'cursor' ? 60 : reach + 6)) {
        if (k === 'cursor') { setState(c, 'sit', { dur: 1, look: tgt.x }); return; }
        c.a.crouch = fan ? fan.wiggle : 0.8; return;
      }
      c.a.replan -= dt;
      if (c.a.replan <= 0 && !c.plan.length) { c.a.replan = 0.4; go(c, { ground: tgt.x + (tgt.x < c.x ? reach : -reach) }, null, k === 'cursor' ? MOTION.hurry : fan ? fan.speed : MOTION.run); }
    },
    loaf() {},
    // settled on a card: a loaf with slow blinks, purring, then curled up for a real nap
    lap(c, dt, stillNow) {
      petAsleep(c, dt, stillNow);
      c.a.purrIn -= dt;
      if (c.a.purrIn <= 0) { c.a.purrIn = rand(6, 9); say(c, 'purr', 1.6); purr(); }
      if (c.t >= c.a.dur) setState(c, 'sleep');
    },
    wheel(c, dt, stillNow) {
      const b = E.wheel;
      if (!b || b.cat !== c || stillNow) { exitWheel(c); return; }
      b.run += dt;
      const sp = MOTION.run * 1.3 * clamp(Math.min(b.run / 1.2, (b.life - b.run) / 1.6), 0.2, 1); // up to speed, and down again
      b.dist += sp * dt;
      c.gait = sp >= 45 ? 'run' : 'walk';
      c.oy = -WHEEL.lift * G.px;
      if (b.run >= b.life) exitWheel(c);
    },
    // liquid cat: slump, slide along the floor as a puddle, pull back together
    pour(c, dt, stillNow) {
      if (stillNow) { setState(c, 'sit'); return; }
      if (c.t > 0.5 && c.t < 2.1) { const dx = c.a.to - c.x; if (Math.abs(dx) > 1) { c.dir = sign(dx); c.x += sign(dx) * Math.min(Math.abs(dx), 28 * dt); } }
      if (c.t >= 2.5) setState(c, 'idle', { roll: rand(3, 6) });
    },
    box(c) {
      const b = E.box;
      if (!b || b.cat !== c) { exitBox(c); return; }
      faceX(c, ptr.x);
      if (b.t > b.life) exitBox(c);
    },
    follow(c, dt) {
      const L = cats.find((x) => x.id === c.leader);
      if (!L || L.st === 'leave' || L.dead) { c.leader = null; setState(c, 'idle'); return; }
      c.a.replan = (c.a.replan || 0) - dt;
      if (c.a.replan > 0 || c.plan.length) return;
      c.a.replan = 0.6;
      // the kitten stays on the floor: under a climbing or napping adult it waits, then naps
      const lx = L.perch ? L.perch.base : L.mode === 'wall' && L.wall ? L.wall.edge + L.wall.side * SZ.base : L.x;
      const tx = groundX(lx + (c.x < lx ? -1 : 1) * 40);
      if (Math.abs(c.x - tx) > 30) { go(c, { ground: tx }, (cc) => { cc.dir = sign(lx - cc.x); }, walkSpeed(c) + 6); return; }
      if (L.st === 'sleep' || L.perch) { if (c.t > 6) setState(c, 'sleep', { dur: rand(25, 70), follow: true }); }
      else if (L.st === 'sit' && Math.random() < 0.02) setState(c, 'sit', { dur: rand(3, 6) });
    },
  };

  function exitBox(c) {
    const b = E.box;
    if (b && b.cat === c) { E.box = null; ghosts.push(b._b); }
    c.inBox = false;
    setFloor(c, 'ground', groundX(c.x), W.groundY);
    setState(c, 'act', { pose: { p: 'crouch' }, dur: 0.3, anim: 'bounce', n: 1 });
  }

  /* the wheel: it turns up where there is room, the cat walks over, runs, and it goes again */
  const wheelSpans = () => { const half = (WHEEL.r + 1) * G.px; return freeSpans(W.groundY, half + 4, W.vw - half - 4, (WHEEL.r * 2 + WHEEL.foot + 1) * G.px, half); };
  function startWheel(c) {
    if (still() || E.wheel) return false;
    const spans = wheelSpans(), want = c.x + rand(-320, 320);
    if (!spans.length) return false;
    const x = spans.map((s) => clamp(want, s[0], s[1])).sort((a, b) => Math.abs(a - want) - Math.abs(b - want))[0];
    const b = { x, y: W.groundY, t: 0, run: 0, dist: 0, life: rand(12, 22), cat: c, out: 0, right: false };
    E.wheel = b;
    setState(c, 'idle', { roll: Infinity, wheel: true });
    const side = c.x < x ? -1 : 1;
    go(c, { ground: x + side * (WHEEL.r + 6) * G.px }, (cc) => {
      faceX(cc, x);
      cc.plan = [{ k: 'crouch' }, { k: 'wait', d: 0.2 }];
      cc.then = (c3) => {
        if (E.wheel !== b || b.cat !== c3) { setState(c3, 'idle'); return; }
        setFloor(c3, 'ground', b.x, W.groundY);
        setState(c3, 'wheel');
        c3.oy = -WHEEL.lift * G.px; b.right = c3.dir > 0;
      };
    }, MOTION.hurry);
    startLoop();
    return true;
  }
  function exitWheel(c) {
    if (E.wheel && E.wheel.cat === c) E.wheel.cat = null;
    setFloor(c, 'ground', groundX(c.x), W.groundY);
    setState(c, 'act', { pose: { p: 'crouch' }, dur: 0.3, anim: 'bounce', n: 1, then: (cc) => setState(cc, 'act', { pose: { p: 'sit', h: 'happy' }, dur: 1.4 }) });
  }
  // let go of the wheel, whoever is on it or on the way to it
  function dropWheel() {
    const b = E.wheel, c = b && b.cat;
    if (!c) return;
    b.cat = null;
    if (c.st === 'wheel') exitWheel(c);
    else if (c.a.wheel) { c.plan = []; c.then = null; setState(c, 'idle'); }
  }
  function updateWheel(dt) {
    const b = E.wheel, c = b.cat;
    b.t += dt;
    // the cat was called away before or during the run
    if (c && (c.dead || !cats.includes(c) || (c.st !== 'wheel' && !c.a.wheel))) b.cat = null;
    if (!b.cat) { b.out += dt; if (b.out >= 0.5) { ghosts.push(b._b); E.wheel = null; } }
  }

  /* ---------------------------------------------------------------- spawning */
  function enterFromSide(c) {
    const P = W.ground.pick;
    if (!P.length) return false;
    if (still()) {
      setFloor(c, 'ground', groundSpot(), W.groundY); c.alpha = 0;
      setState(c, 'sit', { dur: 4 });
      return true;
    }
    const fromLeft = Math.random() < 0.5;
    const sg = fromLeft ? P[0] : P[P.length - 1];
    const tx = fromLeft ? rand(sg[0], Math.min(sg[1], sg[0] + 240)) : rand(Math.max(sg[0], sg[1] - 240), sg[1]);
    setFloor(c, 'ground', fromLeft ? -SZ.w : W.vw + SZ.w, W.groundY);
    c.dir = fromLeft ? 1 : -1;
    setState(c, 'enter');
    c.speed = MOTION.hurry * 0.8;
    c.plan = [{ k: 'walk', x: tx }];
    c.then = (cc) => setState(cc, 'idle', { roll: rand(2, 5) });
    return true;
  }
  // Buster's hat for this visit: in a holiday season, often the holiday one
  function busterHat() {
    const h = holidayHat(clock());
    return h && (S.hats === 'force' || Math.random() < 0.5) ? h : pick(BUSTER_HATS);
  }
  function spawnCat(o = {}) {
    const adults = cats.filter((c) => !c.kitten).length;
    if (!o.kitten && adults >= 3 && !o.force) return null;
    if (o.kitten && cats.some((c) => c.kitten)) return null;
    if (!W.ground || !W.ground.pick.length) return null;
    const busterOut = cats.some((c) => c.buster);
    if (o.buster && busterOut) return null;
    const buster = !!o.buster || (!o.kitten && !o.coat && !o.guest && !o.name && !o.regular && !busterOut && Math.random() < BUSTER.odds);
    const missing = REGULARS.filter((q) => !cats.some((c) => c.own && c.name === q.name));
    if (o.regular && !missing.some((q) => q.name === o.regular)) return null;
    const drops = !buster && !o.kitten && !o.coat && !o.guest && !o.name && missing.length && Math.random() < REGULAR_ODDS;
    const regular = o.regular ? missing.find((q) => q.name === o.regular) : drops ? pick(missing) : null;
    let id = buster ? BUSTER : regular;
    if (!id && !o.kitten && !o.coat && !o.guest) {
      const out = new Set(cats.filter((c) => c.name).map((c) => c.name));
      const avail = R.filter((r) => !out.has(r.name));
      if (avail.length && Math.random() < 0.85) id = pick(avail);
      else if (R.length < 2) {
        const used = new Set(R.map((r) => r.name));
        const free = NAMES.filter((n) => !used.has(n));
        id = { name: pick(free.length ? free : NAMES), coat: pick(COAT_NAMES), personality: pick(PERSONALITIES) };
        R.push(id);
        if (onRosterChange) onRosterChange(R.map((r) => ({ ...r })));
      }
    }
    const coatPick = () => { const r = Math.random() * 100; return r < 28 ? 'orange' : r < 56 ? 'gray' : r < 71 ? 'tuxedo' : r < 86 ? 'calico' : 'black'; };
    const c = makeCat({
      name: o.name || (id && id.name) || null,
      coat: o.coat || (id && id.coat) || (o.kitten ? pick(['orange', 'gray', 'black', 'calico']) : coatPick()),
      pers: o.personality || (id && id.personality) || pick(PERSONALITIES),
      kitten: o.kitten, variant: buster || regular ? null : o.variant || (!id && !o.kitten && !o.coat ? (Math.random() < 0.05 ? 'loaf' : Math.random() < 0.07 ? 'liquid' : null) : null),
      leader: o.leader, life: o.kitten ? rand(120, 300) : undefined, hat: o.hat || (buster ? busterHat() : undefined),
      eyes: id ? id.eyes : undefined, mark: buster ? BUSTER.mark : null, buster,
      ...(regular ? { size: regular.size, own: regular.own, fan: regular.fan } : null),
    });
    cats.push(c);
    if (c.variant === 'loaf') {
      setFloor(c, 'ground', groundSpot(), W.groundY); c.alpha = 0; setState(c, 'loaf');
    } else if (o.kitten) {
      const L = cats.find((x) => x.id === o.leader);
      setFloor(c, 'ground', groundX(L ? L.x - 50 : groundSpot()), W.groundY); c.alpha = 0; setState(c, 'follow');
    } else if (!enterFromSide(c)) { cats.pop(); return null; }
    if (!sim.hintDone && !o.silent) {
      sim.hintDone = true; lsSet(HINT_KEY, '1');
      say(c, 'A cat wandered in. Pet it.', 6);
    } else if (id && id.name && !o.silent) say(c, id.name, 2.4);
    if (!o.kitten && !o.noKitten && !cats.some((x) => x.kitten) && Math.random() < 0.18 && !c.variant) spawnCat({ kitten: true, leader: c.id, silent: true });
    if (offline && !o.kitten) gutterSleep(c);
    startLoop();
    return c;
  }
  function forcedSpawn() {
    if (sim.t - sim.lastForced < 90 || !S.enabled) return null;
    const c = spawnCat({});
    if (c) sim.lastForced = sim.t;
    return c;
  }
  function spawnLogic(dt) {
    if (!S.enabled) return;
    sim.spawnIn -= dt;
    if (sim.spawnIn > 0) return;
    sim.spawnIn = rand(45, 120);
    if (offline || performance.now() < sim.noSpawnUntil) return;
    if (cats.filter((c) => !c.kitten).length >= 3) return;
    if (!sim.hintDone || Math.random() < 0.4) spawnCat();
    if (cats.length && E.mouse === null && lsGet(MOUSE_KEY) !== clock().toDateString() && Math.random() < 0.25) dropMouse();
  }

  /* ---------------------------------------------------------------- specials */
  function dropMouse(force) {
    const x = groundSpot();
    if (x === null || E.mouse) return;
    if (!force) lsSet(MOUSE_KEY, clock().toDateString());
    E.mouse = { x, y: W.groundY, life: 45, t: 0, gone: false, dir: -1, hops: 0, vx: 0 };
    const c = nearest(x, W.groundY, onFloor);
    if (c) setState(c, 'chase', { kind: 'mouse' });
    startLoop();
  }
  function batMouse() { const m = E.mouse; if (m) { m.hops = 6; m.vx = Math.random() < 0.5 ? 60 : -60; } }
  function toggleBox() {
    if (E.box) { const c = E.box.cat; if (c) exitBox(c); else { ghosts.push(E.box._b); E.box = null; } return; }
    const bx = groundSpot();
    if (bx === null) return;
    let c = nearest(bx, W.groundY, onFloor) || cats.find((x) => interruptible(x) && onFloor(x));
    if (!c) c = spawnCat({ silent: true });
    if (!c) return;
    const box = { x: bx, y: W.groundY, t: 0, life: 25, cat: null };
    E.box = box;
    const join = (cc) => { box.cat = cc; cc.inBox = true; setFloor(cc, 'ground', bx, W.groundY); setState(cc, 'box'); };
    setState(c, 'idle', { roll: Infinity });
    if (!go(c, { ground: bx + (c.x < bx ? -26 : 26) }, (cc) => { if (still()) return join(cc); faceX(cc, bx); cc.plan = [{ k: 'crouch' }, { k: 'wait', d: 0.25 }]; cc.then = join; return undefined; })) join(c);
    startLoop();
  }
  function startRainbow() {
    if (E.rainbow) return;
    E.rainbow = { x: still() ? W.vw / 2 : -SZ.w - 4, y: W.groundY, t: 0 };
    startLoop();
  }
  function chorus() {
    const list = cats.filter((c) => interruptible(c));
    const words = ['meow', 'mrrp', 'mew', 'mrow'];
    list.forEach((c, i) => {
      c.plan = [];
      setState(c, 'act', { pose: { p: 'sit', h: 'yawn' }, dur: 3, anim: 'none' });
      setTimeout(() => { if (!destroyed && cats.includes(c)) { say(c, pick(words), 1.1); const h = headPos(c); fx('note', h.x, h.y, { life: 1.4, still: still(), dir: h.fwd }); meow(); } }, i * 260);
      setTimeout(() => { if (!destroyed && cats.includes(c) && c.st === 'act') { say(c, pick(words), 1.1); meow(); } }, 1500 + i * 220);
    });
  }
  function gutterSleep(c) {
    let x = null, bd = Infinity;
    for (const g of W.gaps) { const v = groundX(g), d = Math.abs(v - c.x); if (d < bd) { bd = d; x = v; } }
    if (x === null) x = c.x;
    c.gutter = true;
    setState(c, 'idle', { roll: Infinity });
    go(c, { ground: x }, (cc) => setState(cc, 'act', { pose: { p: 'sit', h: 'yawn' }, dur: 1.5, then: (c3) => setState(c3, 'sleep', { dur: Infinity }) }), MOTION.walk);
  }

  /* ---------------------------------------------------------------- events */
  function whenFresh(fn) { afterRefresh.push(fn); scheduleRefresh(); }
  function sitBelow(c, x, opts) {
    setState(c, 'idle', { roll: Infinity });
    go(c, { ground: x }, (cc) => setState(cc, 'sit', { ...opts }), MOTION.hurry);
  }
  const H = {
    'card:created'({ id }) {
      lastCreated = id;
      whenFresh(() => {
        const k = W.cardMap.get(id), c = k && nearest((k.rect.left + k.rect.right) / 2, k.rect.top, onFloor);
        if (!k || !c) return;
        const K = cornerOf(k, c.x > (k.rect.left + k.rect.right) / 2 ? 1 : -1);
        if (K) napOn(c, K, (cc) => setState(cc, 'act', { pose: { p: 'crouch' }, dur: 2, anim: 'sniff', then: (c3) => setState(c3, 'idle', { roll: rand(2, 6) }) }));
        else sitBelow(c, (k.rect.left + k.rect.right) / 2, { dur: 3, up: true, look: (k.rect.left + k.rect.right) / 2 });
      });
    },
    'card:moved'({ id }) {
      const sl = perchedOn(id);
      for (const c of sl) startleCat(c, 'moved');
      for (const c of cats) if (c.target === id) { c.target = null; startleCat(c, 'moved'); }
      const k = cardCenter(id);
      if (k && !sl.length) {
        const c = nearest(k.x, k.y, (cc) => cc.st === 'idle' || cc.st === 'sit');
        if (c && !still()) { c.plan = []; setState(c, 'act', { pose: { p: 'sit' }, dur: 0.9, face: k.x }); }
      }
    },
    'card:dragstart'({ id }) {
      dragging = id;
      for (const c of perchedOn(id)) startleCat(c, 'drag');
      const k = cardCenter(id);
      if (!k) return;
      let n = 0;
      for (const c of cats) {
        if (n >= 2 || !awake(c) || c.st === 'sulk') continue;
        if (Math.hypot(c.x - k.x, c.y - k.y) < 360) { setState(c, 'act', { pose: { p: 'sit', h: 'up' }, dur: 8, watch: true, face: k.x }); n++; }
      }
    },
    'card:dragend'() {
      dragging = null;
      for (const c of cats) if (c.st === 'act' && c.a.watch) setState(c, 'idle');
    },
    'card:opened'({ id }) {
      openId = id;
      for (const c of perchedOn(id)) if (c.st === 'sleep' || c.st === 'lap') setState(c, 'idle');
    },
    'card:closed'() { openId = null; },
    'card:deleted'({ id }) { for (const c of perchedOn(id)) startleCat(c, 'moved'); },
    'agent:started'({ id }) {
      lastWorked = id;
      const c = nearest(W.vw / 2, W.groundY, onFloor) || cats.find((x) => interruptible(x));
      if (!c) { forcedSpawn(); return; }
      c.scarf = id || true;
      c.plan = [];
      setState(c, 'act', { pose: { p: 'sit', h: 'happy' }, dur: 0.6, anim: 'bounce', n: 1 });
    },
    'agent:note'({ id }) {
      lastWorked = id;
      const k = cardCenter(id);
      if (!k) return;
      const c = nearest(k.x, k.y);
      if (c) { c.plan = []; setState(c, 'act', { pose: { p: 'sit', h: 'ear' }, dur: 1.2, face: k.x }); }
    },
    'verify:passed'(p) {
      const k = p && p.id ? cardCenter(p.id) : null;
      const c = k ? nearest(k.x, k.y) : nearest(W.vw / 2, W.vh / 2);
      if (!c) return;
      c.plan = [];
      setState(c, 'act', { pose: { p: 'sit', h: 'happy' }, dur: 1.1, anim: 'bounce', n: 2 });
      const h = headPos(c); sparkBurst(h.x, h.y - 6);
    },
    'verify:failed'(p) {
      const k = p && p.id ? cardCenter(p.id) : null;
      const c = k ? nearest(k.x, k.y) : nearest(W.vw / 2, W.vh / 2);
      if (!c) return;
      c.plan = [];
      c.bang = 1.0;
      setState(c, 'act', { pose: { p: 'startle', f: 0 }, dur: 0.7, then: (cc) => setState(cc, 'sit', { dur: 3.5, sad: true }) });
    },
    'card:landed'({ id }) {
      sim.landed++;
      whenFresh(() => {
        let c = nearest(W.vw / 2, W.groundY, onFloor) || cats.find((x) => interruptible(x));
        if (!c) c = forcedSpawn();
        if (!c) return;
        if (sim.landed % 10 === 0) { c.hat = 'party'; confetti(c.x, c.y - SZ.h); }
        for (const x of cats) if (x.scarf === id) x.scarf = false;
        const nap = (cc) => { const K = cornerOf(W.cardMap.get(id)); if (!K || !napOn(cc, K)) setState(cc, 'idle'); };
        const victory = (cc) => {
          setState(cc, 'act', { pose: { p: 'sit', h: 'happy' }, dur: 1.3, anim: 'spin', then: nap });
          const h = headPos(cc); sparkBurst(h.x, h.y - 6, 8);
        };
        if (c.st === 'enter') c.then = victory; else { c.plan = []; victory(c); }
      });
    },
    'decision:answered'() {
      const c = nearest(W.vw / 2, W.vh / 2);
      if (!c) return;
      c.plan = [];
      setState(c, 'act', { pose: { p: 'sit', h: 'blink' }, dur: 1.4, then: (cc) => setState(cc, 'stretch') });
    },
    'badge:blocked'({ id }) {
      const k = cardCenter(id);
      if (!k) return;
      const c = nearest(k.x, k.y, onFloor);
      if (c) sitBelow(c, k.x + 30, { dur: 8, sad: true, look: k.x });
    },
    'worktree:leftover'(p) {
      const r = p && p.rect;
      const x = r ? (r.left + r.right) / 2 : W.vw - 220;
      const c = nearest(x, W.groundY, onFloor);
      if (c) sitBelow(c, x, { dur: 25, flick: true, up: true, look: x });
    },
    'orchestrator:disconnected'() {
      offline = true;
      for (const c of cats) if (interruptible(c) && onFloor(c)) gutterSleep(c);
    },
    'orchestrator:connected'() {
      offline = false;
      for (const c of cats) if (c.gutter) { c.gutter = false; c.plan = []; setState(c, 'act', { pose: { p: 'sit', h: 'ear' }, dur: 0.9, anim: 'bounce', n: 1 }); }
    },
    'lane:empty'({ lane }) {
      if (lane === 'waiting_on_me') return;
      whenFresh(() => {
        const L = W.laneMap.get(lane);
        if (!L) return;
        const x = groundX((L.rect.left + L.rect.right) / 2);
        const c = nearest(x, W.groundY, onFloor);
        if (!c) return;
        setState(c, 'idle', { roll: Infinity });
        go(c, { ground: x }, (cc) => {
          cc.plan = still() ? [] : [{ k: 'crouch' }, { k: 'wait', d: 0.2 }];
          cc.then = (c3) => setState(c3, 'sleep', { dur: 60, lane });
          if (still()) setState(cc, 'sleep', { dur: 60, lane });
        });
      });
    },
    'layout:changed'() { scheduleRefresh(); },
  };
  function emit(ev, payload) {
    if (destroyed) return;
    if (sceneReq) { if (ev === 'layout:changed') scheduleRefresh(); return; } // a staged scene stays exactly as staged
    const h = H[ev];
    if (!h || !S.enabled) { if (ev === 'layout:changed') scheduleRefresh(); return; }
    try { h(payload || {}); } catch (e) { console.error('cats: handler failed', ev, e); }
    startLoop();
  }

  /* ---------------------------------------------------------------- pointer, keyboard */
  const inRect = (c, x, y, m = 4) => x >= c.rect.x - m && x <= c.rect.x + c.rect.w + m && y >= c.rect.y - m && y <= c.rect.y + c.rect.h + m;
  function hitCat(x, y) {
    for (let i = cats.length - 1; i >= 0; i--) { const c = cats[i]; if (c.vis && c.alpha > 0.3 && c.rect.w && inRect(c, x, y)) return c; }
    return null;
  }
  function inGutter(x, y) {
    if (!W.lanes.length) return false;
    const ls = [...W.lanes].sort((a, b) => a.rect.left - b.rect.left);
    const top = Math.min(...ls.map((l) => l.rect.top)), bot = Math.max(...ls.map((l) => l.rect.bottom));
    if (y < top - 4 || y > bot + 30) return false;
    if (y > bot - 2) return true;
    if (x < ls[0].rect.left + 4 || x > ls[ls.length - 1].rect.right - 4) return true;
    for (let i = 0; i < ls.length - 1; i++) if (x >= ls[i].rect.right - 6 && x <= ls[i + 1].rect.left + 6) return true;
    return false;
  }
  function updateLaser() {
    const on = shiftDown && ptr.inside && !still() && inGutter(ptr.x, ptr.y);
    E.laser.on = on; E.laser.x = ptr.x; E.laser.y = ptr.y;
    if (on) startLoop();
  }
  // everyone up and about on the floor goes for the dot; the two who love it drop anything for it
  function chaseLaser() {
    for (const c of cats) {
      if (c.dead) continue;
      if (c.fan) rushLaser(c);
      else if (interruptible(c) && onFloor(c) && c.st !== 'chase' && c.a.kind !== 'laser') setState(c, 'chase', { kind: 'laser' });
    }
  }
  function rushLaser(c) {
    if (busyStates.includes(c.st) && c.st !== 'enter') return;
    if (c.scared) return;
    const s = c.plan[0];
    if (c.a.kind === 'laser') {
      // on the way: follow the dot as it moves
      if (c.st === 'chase' && s && s.k === 'walk') s.x = groundX(E.laser.x + (E.laser.x < c.x ? c.fan.reach : -c.fan.reach));
      return;
    }
    if (c.mode === 'air' || (s && s.k === 'over')) return; // paws first, then the dot
    if (c.inBox) exitBox(c);
    c.target = null; c.petting = false; c.gutter = false; c.then = null; c.plan = [];
    setState(c, 'chase', { kind: 'laser' });
    if (c.perch) hopOff(c);
    else if (c.mode === 'wall') c.plan = [{ k: 'drop' }, { k: 'land' }];
  }
  function setCursorHint(on) {
    const st = document.documentElement.style;
    if (on && !cursorSet) { prevCursor = st.cursor; st.cursor = 'pointer'; cursorSet = true; }
    else if (!on && cursorSet) { st.cursor = prevCursor || ''; cursorSet = false; }
  }
  function onMove(e) {
    ptr.x = e.clientX; ptr.y = e.clientY; ptr.t = performance.now(); ptr.inside = true;
    // Shift as the pointer reports it: a Shift released in another window (Win+Shift+S hands the
    // keyup to the snipping overlay) never reaches onKeyUp, and must not leave the laser on.
    shiftDown = !!e.shiftKey;
    const h = hitCat(ptr.x, ptr.y);
    if (h !== hoverCat) { hoverCat = h; holdStart = ptr.t; holdAnchor = { x: ptr.x, y: ptr.y }; }
    else if (Math.hypot(ptr.x - holdAnchor.x, ptr.y - holdAnchor.y) > 6) { holdStart = ptr.t; holdAnchor = { x: ptr.x, y: ptr.y }; }
    setCursorHint(!!h);
    updateLaser();
    if (h || cats.length) startLoop();
  }
  function onLeave() { ptr.inside = false; hoverCat = null; setCursorHint(false); E.laser.on = false; }
  function onDown(e) {
    if (e.button !== 0 || sceneReq) return;
    const c = hitCat(e.clientX, e.clientY);
    if (!c) return;
    ensureAudio();
    const t = performance.now();
    clicks = clicks.filter((x) => t - x.t < 2600);
    clicks.push({ t, c });
    const mine = clicks.filter((x) => x.c === c && t - x.t < 1000);
    say(c, pick(['mrrp', '!', '♥']), 1.1);
    if (clicks.length >= 5) { clicks = []; chorus(); return; }
    if (mine.length >= 3 && interruptible(c) && onFloor(c)) {
      const stamp = t;
      setTimeout(() => {
        if (destroyed || !cats.includes(c) || !interruptible(c) || (clicks.length && clicks[clicks.length - 1].t > stamp + 5)) return;
        const x = groundSpot();
        if (x !== null) { setState(c, 'idle', { roll: Infinity }); go(c, { ground: x }, (cc) => setState(cc, 'sulk', { dur: 1.5 }), MOTION.run); }
      }, 450);
    }
    startLoop();
  }
  function onKeyDown(e) {
    if (isEditable(e.target)) return;
    if (e.key === 'Shift') { shiftDown = true; updateLaser(); }
    if (e.key === '?') toggleBox();
    const k = e.key.length === 1 ? e.key.toLowerCase() : e.key;
    if (k === KONAMI[konamiI]) { konamiI++; if (konamiI === KONAMI.length) { konamiI = 0; startRainbow(); } }
    else konamiI = k === KONAMI[0] ? 1 : 0;
    // typing a visitor's name calls him or her
    if (e.ctrlKey || e.metaKey || e.altKey || e.repeat || k === 'Shift') return;
    const t = performance.now();
    typed = k.length === 1 ? ((t - typedAt > CALL_GAP ? '' : typed) + k).slice(-12) : '';
    typedAt = t;
    const who = [BUSTER, ...REGULARS].find((q) => typed.endsWith(q.name.toLowerCase()));
    if (!who) return;
    typed = '';
    // The last letter belongs to the name: the page skips its own shortcut on a handled key.
    if (summon(who)) e.preventDefault();
  }
  // A visitor called by name walks in or, already here, answers to it. Buster wears his banana hat
  // for it. False when nobody can come.
  function summon(who) {
    if (!S.enabled) return false;
    const buster = who === BUSTER;
    const c = cats.find((q) => !q.dead && (buster ? q.buster : q.own && q.name === who.name));
    if (!c) return !!spawnCat(buster ? { buster, hat: 'banana', force: true } : { regular: who.name, force: true });
    if (buster) c.hat = 'banana';
    say(c, who.name, 2.4);
    startLoop();
    return true;
  }
  function onKeyUp(e) { if (e.key === 'Shift') { shiftDown = false; updateLaser(); } }
  function onBlur() { shiftDown = false; E.laser.on = false; }
  function startPet(c) {
    if (c.st === 'sleep' || c.st === 'loaf' || c.st === 'box' || c.st === 'lap') { c.petting = true; c.hearts = 0; return; }
    if (c.perch) return;
    if (awake(c) && c.st !== 'act') { c.plan = []; setState(c, 'petted'); }
  }

  /* ---------------------------------------------------------------- pose selection */
  // frame spec for the current moment; leg frames come from position, so paws never slide
  function poseOf(c, stillNow) {
    const spec = basePose(c, stillNow);
    // a frightened cat keeps its ears flat and eyes wide until it has fled
    if (c.scared && !spec.h && ['run', 'walk', 'fall', 'crouch', 'startle', 'stand'].includes(spec.p)) spec.h = 'wide';
    return spec;
  }
  function basePose(c, stillNow) {
    const s = c.plan[0], px = G.px, fwd = c.dir < 0 ? -1 : 1;
    const wagFrame = () => [0, 1, 2, 1][Math.floor(c.wagT) % 4];
    if (c.kitten) return kittenPose(c, s, stillNow);
    if (s && s.init) {
      switch (s.k) {
        case 'walk': {
          if (stillNow) return { p: 'stand' };
          const g = Math.round(c.x / px) * fwd;
          return c.gait === 'run' ? { p: 'run', f: (((Math.floor(g / MOTION.runStep)) % 4) + 4) % 4 } : { p: 'walk', f: ((g % 8) + 8) % 8 };
        }
        case 'crouch': case 'land': return { p: 'crouch' };
        case 'cling': return { p: 'cling' };
        case 'leap': return { p: (s.u || 0) < 0.5 ? 'leap0' : 'leap1' };
        case 'climb': return { p: 'climb', f: (((Math.round(-c.y / (px * MOTION.climbStep))) % 4) + 4) % 4 };
        case 'pull': return { p: 'pull' + (s.phase || 0) };
        case 'over': return { p: 'pull' + (2 - (s.phase || 0)) };
        case 'drop': case 'hop': return { p: 'fall' };
        case 'wait': return { p: 'crouch' };
        case 'tele': return c.perch ? { p: 'sleep' } : { p: 'sit' };
        default: break;
      }
    }
    if (c.mode === 'wall') return { p: 'cling' };
    if (c.mode === 'air') return { p: 'fall' };
    const head = () => (c.blinkT > 0 && !stillNow ? 'blink' : c.earT > 0 && !stillNow ? 'ear' : undefined);
    switch (c.st) {
      case 'sit': {
        const a = c.a;
        if (a.sad) return { p: 'sit', h: 'sad', t: 3 };
        let h = head();
        if (!h && (a.up || (ptr.inside && ptr.y < c.y - SZ.h - 40 && Math.abs(ptr.x - c.x) < 200))) h = 'up';
        return { p: 'sit', h, t: stillNow ? 0 : wagFrame() };
      }
      case 'idle': case 'enter': case 'leave': return c.perch ? { p: 'crouch', h: c.blinkT > 0 ? 'blink' : undefined } : { p: 'stand', h: c.blinkT > 0 ? 'blink' : undefined };
      case 'groom': { const f = stillNow ? 0 : GROOM_SEQ[Math.floor(c.anim * 4) % GROOM_SEQ.length]; return { p: 'groom', f, h: f === 2 ? 'blink' : 'lick' }; }
      case 'stretch': return stillNow ? { p: 'stretch', f: 0 } : { p: c.t < 0.4 || c.t > c.a.dur - 0.3 ? 'stand' : 'stretch', f: c.t < c.a.dur / 2 ? 0 : 1 };
      case 'sleep': return { p: 'sleep', f: stillNow ? 0 : Math.floor(c.anim / 1.6) % 2 };
      case 'startle': return { p: 'startle', f: stillNow ? 0 : Math.floor(c.anim * 10) % 2 };
      case 'sulk': return { p: 'sit', h: 'sad', t: 3 };
      case 'petted': return { p: 'sit', h: 'happy', t: wagFrame() };
      case 'act': return c.a.pose || { p: 'sit' };
      case 'lap': return { p: 'loaf', h: !stillNow && c.t % 4.5 > 3.1 ? 'blink' : undefined }; // slow blinks
      case 'wheel': { const g = (E.wheel ? E.wheel.dist : 0) / px; return c.gait === 'run' ? { p: 'run', f: mod(g / MOTION.runStep, 4) } : { p: 'walk', f: mod(g, 8) }; }
      case 'loaf': return { p: 'loaf', h: c.blinkT > 0 ? 'blink' : undefined };
      case 'pour': return { p: 'puddle', f: c.t > 0.5 && c.t < 2.1 ? 1 : 0 };
      case 'box': return { p: 'sit', h: head() };
      case 'chase': return c.a.crouch > 0 ? { p: 'crouch' } : { p: 'sit', h: 'up' };
      case 'follow': return { p: 'sit', h: head() };
      default: return { p: 'sit' };
    }
  }
  function kittenPose(c, s, stillNow) {
    if (s && s.k === 'walk' && !stillNow) { const g = Math.round(c.x / G.px) * (c.dir < 0 ? -1 : 1); return { p: 'kitWalk', f: ((g % 4) + 4) % 4 }; }
    if (c.st === 'sleep') return { p: 'kitSleep', f: stillNow ? 0 : Math.floor(c.anim / 1.4) % 2 };
    return { p: 'kitSit', h: c.blinkT > 0 && !stillNow ? 'blink' : undefined };
  }

  /* ---------------------------------------------------------------- render */
  function catDraw(c) {
    // where the frame goes: snapped to whole sprite pixels (climbs to 2), which keeps the art crisp
    // and keeps a planted paw exactly still between frames
    const px = G.px, s = c.plan[0];
    const climbing = s && s.init && s.k === 'climb';
    c.dx = grid(c.x) + c.ox;
    c.dy = (climbing ? grid(c.y, MOTION.climbStep) : grid(c.y)) + c.oy;
    const f = sprite(c.spec, c.coat, c.eyes, c.flip);
    return { f, left: snap(c.dx - (f.ax + 0.5) * px), top: snap(c.dy - f.gy * px) };
  }
  function catBounds(c) {
    const { f, left, top } = catDraw(c), px = G.px, w = f.w * px, h = f.h * px;
    let b = { x: left - 2 * px, y: top - 14 * px, w: w + 4 * px, h: h + 16 * px };
    const top2 = top - 4;
    if (c.bubble) { const bw = bubbleW(c.bubble.text); b = union(b, { x: left + w / 2 - bw / 2 - 6, y: top2 - 34, w: bw + 12, h: 36 }); }
    if (hoverCat === c && c.name && c.hoverT > 0.35) { const bw = bubbleW(c.name); b = union(b, { x: left + w / 2 - bw / 2 - 6, y: top2 - 34, w: bw + 12, h: 36 }); }
    if (c.inBox && E.box) b = union(b, boxBounds(E.box));
    return b;
  }
  function catSig(c) {
    return `${Math.round(c.dx * G.dpr)}|${Math.round(c.dy * G.dpr)}|${c.spec.p}|${c.spec.f || 0}|${c.spec.t || 0}|${c.spec.h || ''}|${c.flip ? 1 : 0}|${(c.alpha * 10) | 0}|${c.scarf ? 1 : 0}${c.hat || ''}${c.spec.m || ''}|${c.bang > 0 ? (Math.floor(c.bang * 14) % 2) : 2}|${c.bubble ? c.bubble.text : ''}|${hoverCat === c && c.hoverT > 0.35 ? 1 : 0}`;
  }
  function drawBubble(text, cx, bottomY, alpha) {
    const P = BUBBLE[G.theme], w = bubbleW(text), h = 20;
    const x = clamp(cx - w / 2, 4, W.vw - w - 4), y = bottomY - h - 6;
    ctx.globalAlpha = alpha;
    ctx.fillStyle = P.bg; ctx.strokeStyle = P.bd; ctx.lineWidth = 1;
    ctx.beginPath(); ctx.roundRect(x + 0.5, y + 0.5, w - 1, h - 1, 6); ctx.fill(); ctx.stroke();
    ctx.beginPath(); ctx.moveTo(cx - 4, y + h - 0.5); ctx.lineTo(cx, y + h + 5); ctx.lineTo(cx + 4, y + h - 0.5); ctx.closePath(); ctx.fill();
    ctx.beginPath(); ctx.moveTo(cx - 4, y + h - 0.5); ctx.lineTo(cx, y + h + 5); ctx.lineTo(cx + 4, y + h - 0.5); ctx.stroke();
    ctx.fillStyle = P.fg; ctx.font = BFONT; ctx.textBaseline = 'middle'; ctx.textAlign = 'center';
    ctx.fillText(text, x + w / 2, y + h / 2 + 0.5);
  }
  function blitFx(name, x, y, alpha, flip) {
    const s = fxSprite(name, flip);
    if (alpha !== undefined) ctx.globalAlpha = alpha;
    ctx.drawImage(s.cv, snap(x), snap(y), s.cv.width / G.dpr, s.cv.height / G.dpr);
  }
  const boxBounds = (b) => { const s = fxSprite('boxFront'), w = s.w * G.px, h = s.h * G.px; return { x: b.x - w / 2 - 2, y: b.y - h - 6 * G.px, w: w + 4, h: h + 6 * G.px + 4 }; };
  function drawBox(b, part) {
    const px = G.px, f = fxSprite('boxFront'), bk = fxSprite('boxBack');
    const left = b.x - (f.w * px) / 2;
    if (part !== 'front') ctx.drawImage(bk.cv, snap(left - px), snap(b.y - (f.h + bk.h - 1) * px), bk.cv.width / G.dpr, bk.cv.height / G.dpr);
    if (part !== 'back') ctx.drawImage(f.cv, snap(left), snap(b.y - f.h * px + px), f.cv.width / G.dpr, f.cv.height / G.dpr);
  }
  // the ring turns with the paws: same distance, same direction
  const wheelFrame = (b) => mod((b.dist / G.px / WHEEL.r) * (WHEEL.marks / (Math.PI * 2)) * WHEEL.frames, WHEEL.frames);
  const wheelAlpha = (b) => clamp(Math.min(b.t / 0.4, 1 - b.out / 0.5), 0, 1);
  function drawWheel(b) {
    const s = fxSprite('wheel' + wheelFrame(b), b.right), px = G.px;
    ctx.globalAlpha = wheelAlpha(b);
    ctx.drawImage(s.cv, snap(b.x - (s.w * px) / 2), snap(b.y - (s.h - 1) * px), s.cv.width / G.dpr, s.cv.height / G.dpr);
    ctx.globalAlpha = 1;
  }
  function drawCat(c) {
    const { f, left, top } = catDraw(c), px = G.px;
    if (c.inBox && E.box) { ctx.globalAlpha = 1; drawBox(E.box, 'back'); }
    ctx.globalAlpha = c.alpha;
    ctx.drawImage(f.cv, left, top, f.cv.width / G.dpr, f.cv.height / G.dpr);
    if (c.inBox && E.box) { ctx.globalAlpha = 1; drawBox(E.box, 'front'); }
    const hx = left + (f.hx + 0.5) * px, hy = top + f.hy * px;
    if (c.st === 'sleep' && still()) { blitFx('zs', hx + 4, hy - 16, 0.9); blitFx('z', hx + 12, hy - 30, 0.6); }
    if (c.bang > 0 && (still() || Math.floor(c.bang * 14) % 2 === 0 || c.bang > 0.6)) blitFx('bang', hx - 2 * px, hy - 10 * px, 1);
    ctx.globalAlpha = 1;
    const by = top - 4;
    if (c.bubble) drawBubble(c.bubble.text, left + (f.w * px) / 2, by, clamp(c.bubble.t / 0.3, 0, 1));
    else if (hoverCat === c && c.name && c.hoverT > 0.35) drawBubble(c.name, left + (f.w * px) / 2, by, 1);
  }

  function partPos(p) {
    const mt = p.still || still() ? 0 : p.t, px = G.px;
    if (p.kind === 'zzz' || p.kind === 'heart' || p.kind === 'note') {
      const q = fxPath(p.kind, mt, p.life), g = fxSprite(q.name);
      const x = p.x + p.dir * (2 + q.x) * px, y = p.y + (q.y - 2) * px - g.h * px;
      return { x: p.dir < 0 ? x - g.w * px : x, y, name: q.name, a: p.still ? 1 : q.a };
    }
    if (p.kind === 'spark') return p.still ? { x: p.x, y: p.y, name: 'spark' } : { x: p.x + Math.cos(p.a) * mt * 52, y: p.y + Math.sin(p.a) * mt * 52, name: 'spark' };
    if (p.kind === 'confetti') return { x: p.x + p.vx * mt, y: p.y + p.vy * mt + 140 * mt * mt };
    if (p.kind === 'dust') return { x: p.x - 3 * G.px, y: p.y - 3 * G.px - Math.floor(mt / 0.15) * G.px, name: 'dust' };
    return { x: p.x, y: p.y };
  }
  const partAlpha = (p) => clamp((p.life - p.t) / Math.min(0.5, p.life), 0, 1);
  function partSig(p) { const a = partPos(p); return `${Math.round(a.x * G.dpr)}|${Math.round(a.y * G.dpr)}|${a.name || ''}|${(partAlpha(p) * 8) | 0}`; }
  function partBounds(p) { const a = partPos(p); return { x: a.x - 4, y: a.y - 4, w: 30, h: 26 }; }
  function drawPart(p) {
    const a = partPos(p);
    ctx.globalAlpha = a.a !== undefined ? Math.min(a.a, partAlpha(p)) : partAlpha(p);
    if (p.kind === 'confetti') { ctx.fillStyle = p.col; ctx.fillRect(snap(a.x), snap(a.y), G.px * 1.5, G.px * 1.5); }
    else blitFx(a.name || p.kind, a.x, a.y);
    ctx.globalAlpha = 1;
  }

  function entities() {
    const out = [];
    if (E.box && !E.box.cat) out.push({ k: 'box', o: E.box, z: 0 });
    if (E.wheel) out.push({ k: 'wheel', o: E.wheel, z: 0 });
    if (E.mouse && !E.mouse.gone) out.push({ k: 'mouse', o: E.mouse, z: 1 });
    for (const c of cats) if (c.vis) out.push({ k: 'cat', o: c, z: 2 + c.y / 100000 });
    if (E.rainbow) out.push({ k: 'rainbow', o: E.rainbow, z: 3 });
    for (const p of parts) out.push({ k: 'part', o: p, z: 4 });
    if (E.laser.on) out.push({ k: 'laser', o: E.laser, z: 5 });
    return out.sort((a, b) => a.z - b.z);
  }
  function sigOf(e) {
    const o = e.o;
    switch (e.k) {
      case 'cat': return catSig(o);
      case 'part': return partSig(o);
      case 'box': return `${Math.round(o.x)}|${Math.round(o.y)}`;
      case 'mouse': return `${Math.round(o.x * G.dpr)}|${Math.round(o.y)}|${o.dir}|${(o.life < 3 ? (o.life * 4) | 0 : 9)}`;
      case 'wheel': return `${Math.round(o.x)}|${Math.round(o.y)}|${wheelFrame(o)}|${o.right ? 1 : 0}|${(wheelAlpha(o) * 10) | 0}`;
      case 'rainbow': return `${Math.round(o.x * G.dpr)}|${(o.t * 12) | 0}`;
      default: return `${Math.round(o.x)}|${Math.round(o.y)}|${(performance.now() / 60) | 0}`;
    }
  }
  function boundsOf(e) {
    const o = e.o, px = G.px;
    switch (e.k) {
      case 'cat': return catBounds(o);
      case 'part': return partBounds(o);
      case 'box': return boxBounds(o);
      case 'mouse': return { x: o.x - 8 * px, y: o.y - 8 * px, w: 16 * px, h: 10 * px };
      case 'wheel': { const w = (WHEEL.r * 2 + 4) * px, h = (WHEEL.r * 2 + WHEEL.foot + 3) * px; return { x: o.x - w / 2, y: o.y - h, w, h: h + 2 * px }; }
      case 'rainbow': return { x: o.x - 160, y: o.y - SZ.h - 10, w: 160 + SZ.w + 20, h: SZ.h + 16 };
      default: return { x: o.x - 14, y: o.y - 14, w: 28, h: 28 };
    }
  }
  function drawEnt(e) {
    const o = e.o, px = G.px;
    switch (e.k) {
      case 'cat': drawCat(o); break;
      case 'part': drawPart(o); break;
      case 'box': drawBox(o); break;
      case 'wheel': drawWheel(o); break;
      case 'mouse': { const s = fxSprite('mouse', o.dir > 0); ctx.globalAlpha = o.life < 3 ? Math.max(0, o.life / 3) : 1; ctx.drawImage(s.cv, snap(o.x - (s.w * px) / 2), snap(o.y - (s.h - 1) * px), s.cv.width / G.dpr, s.cv.height / G.dpr); ctx.globalAlpha = 1; break; }
      case 'rainbow': {
        const f = still() ? 0 : mod(Math.round(o.x / px) / MOTION.runStep, 4);
        const s = sprite({ p: 'run', f }, 'orange', 'g', true);
        const left = grid(o.x) - (s.ax + 0.5) * px, top = grid(o.y) - s.gy * px;
        if (!still()) for (let i = 0; i < RAINBOW_TRAIL.length; i++) { ctx.fillStyle = RAINBOW_TRAIL[i]; ctx.fillRect(snap(left + (s.ax - 66) * px), snap(top + (6 + i) * px), 60 * px, px); }
        ctx.drawImage(s.cv, snap(left), snap(top), s.cv.width / G.dpr, s.cv.height / G.dpr);
        break;
      }
      default: {
        const jx = Math.sin(performance.now() / 17) * 1.4, jy = Math.cos(performance.now() / 23) * 1.4;
        ctx.fillStyle = 'rgba(255,59,48,0.25)'; ctx.beginPath(); ctx.arc(o.x + jx, o.y + jy, 8, 0, 7); ctx.fill();
        ctx.fillStyle = '#ff3b30'; ctx.beginPath(); ctx.arc(o.x + jx, o.y + jy, 3.2, 0, 7); ctx.fill();
      }
    }
  }
  function render() {
    const ents = entities();
    let bb = null;
    if (forceFull) { bb = { x: 0, y: 0, w: W.vw, h: W.vh }; for (const e of ents) e.o._sig = null; forceFull = false; }
    for (const e of ents) {
      const o = e.o, s = sigOf(e), nb = boundsOf(e);
      o._nb = nb;
      if (s !== o._sig) { o._sig = s; bb = union(bb, o._b); bb = union(bb, nb); }
    }
    for (const g of ghosts) if (g) bb = union(bb, g);
    ghosts.length = 0;
    if (!bb) return;
    const pad = 2, r = { x: Math.floor(bb.x) - pad, y: Math.floor(bb.y) - pad, w: Math.ceil(bb.w) + pad * 2, h: Math.ceil(bb.h) + pad * 2 };
    ctx.save();
    ctx.beginPath(); ctx.rect(r.x, r.y, r.w, r.h); ctx.clip();
    ctx.clearRect(r.x, r.y, r.w, r.h);
    for (const e of ents) if (overlaps(e.o._nb, r)) drawEnt(e);
    ctx.restore();
    for (const e of ents) e.o._b = e.o._nb;
  }

  /* ---------------------------------------------------------------- simulation step */
  function step(dt) {
    const stillNow = still();
    if (sceneReq) { for (const c of cats) { const { f, left, top } = catDraw(c); c.rect.x = left; c.rect.y = top; c.rect.w = f.w * G.px; c.rect.h = f.h * G.px; } return; }
    sim.t += dt;
    spawnLogic(dt);
    for (const c of cats) {
      if (c.dead) continue;
      updateCat(c, dt, stillNow);
      if (c.dead) continue;
      c.flip = c.dir > 0;
      const spec = poseOf(c, stillNow);
      if (c.hat) spec.a = c.hat;
      if (c.scarf) spec.s = 1;
      if (c.mark) spec.m = c.mark;
      if (c.size) spec.g = c.size;
      c.spec = spec;
      const { f, left, top } = catDraw(c);
      c.rect.x = left; c.rect.y = top; c.rect.w = f.w * G.px; c.rect.h = f.h * G.px;
    }
    for (let i = cats.length - 1; i >= 0; i--) {
      const c = cats[i];
      if (!c.dead) continue;
      ghosts.push(c._b);
      if (E.box && E.box.cat === c) { ghosts.push(E.box._b); E.box = null; }
      cats.splice(i, 1);
      if (hoverCat === c) { hoverCat = null; setCursorHint(false); }
    }
    for (const c of cats) if (c.kitten && c.leader && !cats.some((x) => x.id === c.leader)) { c.leader = null; if (c.st === 'follow') setState(c, 'idle'); }
    for (let i = parts.length - 1; i >= 0; i--) { const p = parts[i]; p.t += dt; if (p.t >= p.life) { ghosts.push(p._b); parts.splice(i, 1); } }
    if (hoverCat && ptr.inside && performance.now() - holdStart >= 700 && !hoverCat.petting && hoverCat.st !== 'petted') startPet(hoverCat);
    if (E.mouse) {
      const m = E.mouse; m.life -= dt; m.t += dt;
      if (m.hops > 0) { m.x = clamp(m.x + m.vx * dt, 20, W.vw - 20); m.dir = sign(m.vx || 1); m.hops -= dt * 3; if (m.hops <= 0) m.vx = 0; }
      if (m.life <= 0) { m.gone = true; ghosts.push(m._b); E.mouse = null; }
    }
    if (E.box) E.box.t += dt;
    if (E.wheel) updateWheel(dt);
    if (E.rainbow) {
      const r = E.rainbow; r.t += dt;
      if (stillNow) { if (r.t > 1.4) { ghosts.push(r._b); E.rainbow = null; } }
      else { r.x += MOTION.run * 2.5 * dt; if (r.x > W.vw + 180) { ghosts.push(r._b); E.rainbow = null; } else if (Math.floor(r.t * 20) % 3 === 0) fx('spark', r.x - 14, r.y - SZ.h * 0.6, { life: 0.5, a: rand(0, 6.28) }); }
    }
    if (E.laser.on && !stillNow) chaseLaser();
    if (stillNow && E.laser.on) E.laser.on = false;
  }
  const busy = () => cats.length > 0 || parts.length > 0 || E.mouse || E.box || E.wheel || E.rainbow || E.laser.on;

  /* ---------------------------------------------------------------- loop */
  function tick(ts) {
    rafId = 0;
    if (!running || destroyed || document.hidden) return;
    const t0 = performance.now();
    let dt = lastTs ? (ts - lastTs) / 1000 : 0.016;
    lastTs = ts;
    dt = Math.min(dt, 0.1);
    if (cost.throttle) { skip = !skip; if (skip) { accum += dt; schedule(); return; } dt += accum; accum = 0; }
    step(dt);
    render();
    const ms = performance.now() - t0;
    cost.buf[cost.i] = ms; cost.i = (cost.i + 1) % cost.buf.length; cost.n = Math.min(cost.n + 1, cost.buf.length); cost.frames++;
    cost.slowFor = ms > 12 ? cost.slowFor + dt : Math.max(0, cost.slowFor - dt);
    if (cost.slowFor > 2) cost.throttle = true;
    else if (cost.throttle && cost.slowFor === 0) cost.throttle = false;
    schedule();
  }
  function idleTick() {
    idleId = 0;
    if (!running || destroyed || document.hidden) return;
    step(0.25);
    render();
    schedule();
  }
  function schedule() {
    if (!running || destroyed || document.hidden || rafId || idleId) return;
    if (busy()) rafId = requestAnimationFrame(tick);
    else { lastTs = 0; idleId = setTimeout(idleTick, 250); }
  }
  function startLoop() {
    if (!running || destroyed || document.hidden) return;
    if (idleId) { clearTimeout(idleId); idleId = 0; }
    if (!rafId && busy()) rafId = requestAnimationFrame(tick);
    else if (!rafId && !idleId) schedule();
  }
  function stopLoop() {
    if (rafId) cancelAnimationFrame(rafId);
    if (idleId) clearTimeout(idleId);
    rafId = 0; idleId = 0; lastTs = 0;
  }
  function onVisibility() {
    if (document.hidden) { hiddenAt = performance.now(); stopLoop(); return; }
    if (performance.now() - hiddenAt > 10000 && !sceneReq) clearAll(); // a staged scene holds
    sim.noSpawnUntil = performance.now() + 5000;
    lastTs = 0;
    scheduleRefresh();
    startLoop();
  }
  function clearAll() {
    cats.length = 0; parts.length = 0; E.box = null; E.mouse = null; E.rainbow = null; E.wheel = null; E.laser.on = false;
    hoverCat = null; setCursorHint(false); clicks = [];
    ctx.clearRect(0, 0, W.vw, W.vh);
    forceFull = true;
  }
  // still mode switched on mid-move: finish every route at once
  function settleAll() {
    for (const c of cats) {
      if (!c.plan.length && c.mode === 'floor') continue;
      const dest = c.plan.slice().reverse().find((s) => s.corner || s.k === 'walk');
      const K = dest && dest.k === 'pull' ? dest.corner : null;
      c.plan = []; c.perch = null;
      if (K) { setFloor(c, 'card:' + K.card.id, K.x, K.y); c.perch = K; c.dir = -K.side; }
      else setFloor(c, 'ground', groundX(dest && dest.k === 'walk' ? dest.x : c.x), W.groundY);
      if (c.then) arrive(c);
      if (c.st === 'leave') setState(c, 'fade');
    }
  }

  /* ---------------------------------------------------------------- wiring */
  const ro = typeof ResizeObserver === 'function' ? new ResizeObserver(scheduleRefresh) : null;
  const mo = typeof MutationObserver === 'function' ? new MutationObserver(scheduleRefresh) : null;
  const onScroll = () => scheduleRefresh();
  const onMq = () => { if (still()) settleAll(); };
  if (ro) ro.observe(document.documentElement);
  if (mo) mo.observe(document.body, { childList: true, subtree: true, attributes: true, attributeFilter: ['class', 'style', 'hidden', 'open', 'data-lane'] });
  window.addEventListener('resize', scheduleRefresh);
  document.addEventListener('scroll', onScroll, { capture: true, passive: true });
  document.addEventListener('pointermove', onMove, { passive: true });
  document.addEventListener('pointerdown', onDown, { passive: true });
  document.documentElement.addEventListener('pointerleave', onLeave);
  // capture: a name's last letter has to be claimed before the page's shortcuts see it
  document.addEventListener('keydown', onKeyDown, true);
  document.addEventListener('keyup', onKeyUp);
  window.addEventListener('blur', onBlur);
  document.addEventListener('visibilitychange', onVisibility);
  if (mq.addEventListener) mq.addEventListener('change', onMq);
  unsub = board.subscribe((ev, p) => emit(ev, p));

  const initTheme = (document.documentElement.dataset.theme === 'dark' || (!document.documentElement.dataset.theme && window.matchMedia && matchMedia('(prefers-color-scheme: dark)').matches)) ? 'dark' : 'light';
  setMetrics();
  setThemeInternal(initTheme);
  refresh();
  running = S.enabled;
  startLoop();
  schedule();

  /* ---------------------------------------------------------------- frozen scenes */
  // Staged, deterministic cats for screenshots: exact cats in exact poses, the simulation
  // paused. frame picks the animation moment: legs and climb paws step one frame per n,
  // breath, tail and blinks run on slower counts, z's sit where they would be at n tenths of
  // a second. Only the mock and the demo call this; real boards never do.
  const SCENES = ['nap', 'walk', 'climb', 'mixed'];
  function stageCat(coat, eyes, o = {}) {
    const c = makeCat({ coat, eyes, pers: 'sleepy', staged: true, ...o });
    c.alpha = 1; c.st = 'staged'; c.plan = [];
    cats.push(c);
    return c;
  }
  const sceneLanes = () => ['done', 'ready', 'in_flight'].map((l) => W.laneMap.get(l)).filter(Boolean);
  const laneCards = (lane) => W.cards.filter((k) => k.vis && k.lane === lane).sort((a, b) => a.rect.top - b.rect.top);
  function stageNap(coat, eyes, n, skip) {
    for (const L of sceneLanes()) {
      if (skip && skip.includes(L.lane)) continue;
      const top = laneCards(L.lane)[0];
      const K = top && (corner(top, 1, true) || corner(top, -1, true));
      if (!K) continue;
      const c = stageCat(coat, eyes);
      setFloor(c, 'card:' + K.card.id, K.x, K.y); c.perch = K; c.dir = -K.side;
      c.spec = { p: 'sleep', f: Math.floor(n / 16) % 2 };
      // z's alive at n tenths of a second, one every 1.9 s, each living 3.4 s
      const t = n / 10, h = headOf(c);
      for (let k = Math.floor(t / 1.9); k >= 0 && t - k * 1.9 < 3.4; k--) fx('zzz', h.x, h.y, { life: 3.4, dir: h.fwd, t: t - k * 1.9 });
      return { c, lane: L.lane };
    }
    return null;
  }
  // how much of a lane is on screen; staged floor cats go where they can be seen (narrow layouts)
  const shown = (L) => Math.max(0, Math.min(L.rect.right, W.vw) - Math.max(L.rect.left, 0));
  function floorLaneFor(prefer, not) {
    const ok = (L) => L && L.lane !== 'waiting_on_me' && L.lane !== not && shown(L) >= 140;
    const first = prefer.map((l) => W.laneMap.get(l)).find(ok);
    return (first || W.lanes.filter(ok).sort((a, b) => shown(b) - shown(a))[0] || W.lanes[0] || {}).lane;
  }
  const floorLanePick = (nap) => floorLaneFor(['ready', 'in_flight', 'done'], nap ? nap.lane : null);
  function stageFloor(lane, coat, eyes, spec, dx = 0) {
    const L = W.laneMap.get(lane) || W.lanes[0];
    if (!L) return null;
    const c = stageCat(coat, eyes);
    const mid = (Math.max(L.rect.left, 0) + Math.min(L.rect.right, W.vw)) / 2;
    setFloor(c, 'ground', groundX(mid + dx), W.groundY);
    c.spec = spec;
    return c;
  }
  function stageClimb(coat, eyes, n) {
    // the busiest lane, a card in the middle of its stack, whichever side has room
    const lanes = sceneLanes().sort((a, b) => laneCards(b.lane).length - laneCards(a.lane).length);
    for (const L of lanes) {
      const ks = laneCards(L.lane);
      const k = ks[Math.floor(ks.length / 2)];
      if (!k) continue;
      for (const side of [1, -1]) {
        const edge = side > 0 ? k.rect.right : k.rect.left, px = G.px;
        const strip = { left: side > 0 ? edge - px : edge - SZ.climbW, right: side > 0 ? edge + SZ.climbW : edge + px, top: k.rect.top - 10 * px, bottom: k.rect.bottom };
        if (strip.left < 0 || strip.right > W.vw || hits(strip, W.avoid)) continue;
        const c = stageCat(coat, eyes);
        // grip on the card's side, rising two pixels a frame as on the board
        const span = Math.max(2, Math.floor((k.rect.height - 6 * px) / (2 * px)));
        const y = grid(k.rect.top + k.rect.height - 4 * px, MOTION.climbStep) - (n % span) * 2 * px;
        c.mode = 'wall'; c.wall = { edge, side, lane: L.lane }; c.x = edge + side * px / 2; c.y = y; c.dir = -side;
        c.spec = { p: 'climb', f: mod(Math.round(-y / (px * MOTION.climbStep)), 4) };
        c.plan = [{ k: 'climb', init: true, t: 0, y }];
        return c;
      }
    }
    return null;
  }
  const headOf = (c) => { c.flip = c.dir > 0; catDraw(c); return headPos(c); };
  function applyScene() {
    const R = sceneReq;
    cats.length = 0; parts.length = 0;
    E.box = null; E.mouse = null; E.rainbow = null; E.wheel = null; E.laser.on = false;
    hoverCat = null; setCursorHint(false);
    const n = R.frame;
    const sit = (t0 = 0) => ({ p: 'sit', t: [0, 1, 2, 1][(Math.floor(n / 4) + t0) % 4], h: n % 40 === 20 ? 'blink' : undefined });
    if (R.name === 'nap') stageNap('orange', 'g', n);
    else if (R.name === 'walk') {
      const c = stageFloor(floorLaneFor(['in_flight', 'ready', 'done']), 'gray', 'g', { p: 'walk', f: n % 8 }, 40);
      if (c) { c.x = groundX(c.x - n * G.px); c.dir = -1; }
    } else if (R.name === 'climb') stageClimb('tuxedo', 'g', n);
    else if (R.name === 'mixed') {
      const nap = stageNap('calico', 'y', n);
      const floorLane = floorLanePick(nap); // never the Waiting on me lane
      const a = stageFloor(floorLane, 'black', 'y', sit(0), -20);
      if (a) { a.dir = 1; const k = stageFloor(floorLane, 'orange', 'g', { p: 'kitSit', h: n % 50 === 30 ? 'blink' : undefined }, 28); if (k) { k.kitten = true; k.dir = -1; } }
    }
    for (const c of cats) {
      c.flip = c.dir > 0;
      if (c.hat) c.spec.a = c.hat;
      if (R.hat) { c.hat = R.hat; c.spec.a = R.hat; }
    }
    forceFull = true;
    startLoop();
  }
  function scene(name, o = {}) {
    if (!SCENES.includes(name)) return false;
    if (!S.enabled) { S.enabled = true; running = true; }
    sceneReq = { name, frame: Math.max(0, Math.floor(Number(o.frame) || 0)), hat: ACC[o.hat] ? o.hat : null };
    whenFresh(() => {});
    return true;
  }

  /* ---------------------------------------------------------------- public api */
  return {
    destroy() {
      destroyed = true;
      stopLoop();
      if (ro) ro.disconnect();
      if (mo) mo.disconnect();
      window.removeEventListener('resize', scheduleRefresh);
      document.removeEventListener('scroll', onScroll, true);
      document.removeEventListener('pointermove', onMove);
      document.removeEventListener('pointerdown', onDown);
      document.documentElement.removeEventListener('pointerleave', onLeave);
      document.removeEventListener('keydown', onKeyDown, true);
      document.removeEventListener('keyup', onKeyUp);
      window.removeEventListener('blur', onBlur);
      document.removeEventListener('visibilitychange', onVisibility);
      if (mq.removeEventListener) mq.removeEventListener('change', onMq);
      if (unsub) unsub();
      setCursorHint(false);
      cats.length = 0; parts.length = 0;
      ctx.clearRect(0, 0, canvas.width, canvas.height);
      if (audio) { try { audio.close(); } catch { /* already closed */ } }
    },
    setEnabled(b) {
      b = !!b;
      if (b === S.enabled) return;
      S.enabled = b;
      if (b) { running = true; sim.spawnIn = 20; scheduleRefresh(); startLoop(); }
      else {
        for (const c of cats) if (!c.dead) leave(c);
        E.box = null; E.mouse = null; E.laser.on = false; sim.spawnIn = 20;
        if (E.wheel) E.wheel.cat = null;
        setTimeout(() => { if (!S.enabled) { clearAll(); running = false; stopLoop(); } }, 6000);
      }
    },
    setCalm(b) { S.calm = !!b; if (still()) settleAll(); startLoop(); },
    setReducedMotion(b) { S.reduced = b === null || b === undefined ? null : !!b; if (still()) settleAll(); startLoop(); },
    setSound(b) { S.sound = !!b; if (b) ensureAudio(); },
    setTheme(t) { setThemeInternal(t); startLoop(); render(); },
    emit,
    spawn(o = {}) { if (!S.enabled) { S.enabled = true; running = true; } const c = spawnCat({ force: true, ...o }); startLoop(); return c ? c.id : null; },
    clear() { clearAll(); },
    setHolidayHats(mode) { S.hats = mode === 'force' ? 'force' : 'auto'; },
    scene,
    unfreeze() { sceneReq = null; clearAll(); },
    trigger(name, arg) {
      if (!S.enabled) return false;
      switch (name) {
        case 'nap': {
          const k = arg ? W.cardMap.get(arg) : null, K = k ? cornerOf(k) : (napChoices()[0] || {}).K;
          if (!K) return false;
          if (cats.some((x) => x.target === K.card.id || (x.perch && x.perch.card.id === K.card.id))) return true;
          const c = nearest(K.x, K.y) || cats.find((x) => x.st === 'enter' && !x.kitten) || spawnCat({ silent: true });
          if (!c) return false;
          if (c.st === 'enter') { c.then = (cc) => napOn(cc, K); return true; }
          return napOn(c, K);
        }
        case 'mouse': dropMouse(true); return true;
        case 'chorus': chorus(); return true;
        case 'rainbow': startRainbow(); return true;
        case 'box': toggleBox(); return true;
        case 'party': for (const c of cats) c.hat = 'party'; confetti(W.vw / 2, W.vh / 2); startLoop(); return true;
        case 'wake': for (const c of cats) if (c.st === 'sleep') { c.gutter = false; setState(c, c.perch ? 'idle' : 'stretch'); } return true;
        default: return false;
      }
    },
    stats() {
      const a = Array.from(cost.buf.subarray(0, cost.n)).sort((x, y) => x - y);
      const avg = a.length ? a.reduce((s, v) => s + v, 0) / a.length : 0;
      return { frames: cost.frames, samples: a.length, avgMs: +avg.toFixed(4), p95Ms: a.length ? +a[Math.floor(a.length * 0.95)].toFixed(4) : 0, maxMs: a.length ? +a[a.length - 1].toFixed(4) : 0, throttled: cost.throttle };
    },
    hit(x, y) { const c = hitCat(x, y); return c ? c.id : null; },
    roster() { return R.map((r) => ({ ...r })); },
    debug() {
      return {
        cats: cats.map((c) => ({ id: c.id, name: c.name, coat: c.coat, pers: c.pers, kitten: c.kitten, variant: c.variant, st: c.st, mode: c.mode, pose: c.spec.p, f: c.spec.f || 0, step: c.plan[0] ? c.plan[0].k : null, x: Math.round(c.x), y: Math.round(c.y), card: c.perch ? c.perch.card.id : null, hat: c.hat, scarf: !!c.scarf, buster: c.buster, size: c.size, rect: { ...c.rect } })),
        ground: W.groundY, still: still(), offline, wheel: E.wheel ? { x: Math.round(E.wheel.x), dist: E.wheel.dist, riding: !!E.wheel.cat && E.wheel.cat.st === 'wheel' } : null,
        corners: W.cards.filter((k) => k.vis).map((k) => [k.id, corner(k, -1) ? 'L' : '-', corner(k, 1) ? 'R' : '-'].join('')),
        // cats at rest whose sprite box overlaps a card's content box or an avoid rect (should be none)
        restClash: cats.filter((c) => !c.plan.length && c.mode === 'floor' && ['sleep', 'lap', 'sit', 'idle', 'act', 'sulk', 'groom'].includes(c.st)).filter((c) => { const b = { left: c.rect.x + G.px, top: c.rect.y + G.px, right: c.rect.x + c.rect.w - G.px, bottom: c.rect.y + c.rect.h - G.px }; return hits(b, W.avoid) || hits(b, W.content.filter((q) => !c.perch || q.id !== c.perch.card.id)); }).map((c) => c.id),
      };
    },
  };
}

/* Dev helper: draw every pose onto a canvas for visual review (used by the demo). */
export function renderSpriteSheet(canvas, { theme = 'light', scale = 4, coat = 'orange' } = {}) {
  const x = canvas.getContext('2d');
  x.clearRect(0, 0, canvas.width, canvas.height);
  x.imageSmoothingEnabled = false;
  let cx = 6, cy = 6, rowH = 0;
  for (const p of Object.keys(POSE)) {
    for (let f = 0; f < (POSE[p].frames || 1); f++) {
      const s = paintFrame({ p, f }, coat, 'g', false, theme, scale);
      if (cx + s.cv.width + 6 > canvas.width) { cx = 6; cy += rowH + 8; rowH = 0; }
      x.drawImage(s.cv, cx, cy);
      cx += s.cv.width + 8; rowH = Math.max(rowH, s.cv.height);
    }
  }
  return coat;
}
