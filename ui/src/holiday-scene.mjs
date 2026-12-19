// The home page dressed for a holiday (holiday-scene.jsx), behind its
// content: a garland along the top, things falling or going off over the
// page, and what has come down lying along the bottom. Drawn on a canvas in
// square pixels of PIXEL CSS pixels ("pixels" below), stepped STEP_MS at a
// time, like the mark's own steps.
// Christmas: a string of lights over snowfall, snow lying at the bottom.
// New Year: bunting over falling confetti, fireworks while lively,
// confetti on the floor. Spring Festival: two lanterns hanging, fireworks
// and red paper bits while lively, gold glints rising after, red bits on
// the floor.
// Lively: for LIVELY_MS after each show of the mark (holiday-logo.jsx),
// heavy snow, quick lights, fireworks; then it calms to light snow or a few
// bits, lights twinkling now and then, the bunting and lanterns swaying.

export const LIVELY_MS = 6000;
export const STEP_MS = 50;
export const PIXEL = 2;

const between = (rand, low, high) => low + (high - low) * rand();

// The garland's string: arcs between anchors `span` pixels apart, sagging
// `sag` pixels below `top` midway.
export function wireY(x, span, sag, top) {
  return top + Math.round(sag * Math.sin(Math.PI * ((x % span) / span)));
}

// Per holiday: how fast things are made, per second per 100 pixels of width,
// calm and lively, and how fast they fall (negative: rise), pixels per
// second.
const FALLING = {
  christmas: { flake: { calm: 0.7, lively: 7, speed: [[9, 17], [30, 55]] } },
  newyear: { bit: { calm: 0.35, lively: 4, speed: [[7, 12], [22, 40]] } },
  springfestival: {
    bit: { calm: 0.15, lively: 3.5, speed: [[7, 11], [22, 40]] },
    glint: { calm: 0.08, lively: 0, speed: [[-6, -3], [-6, -3]] },
  },
};
const BURSTING = { newyear: true, springfestival: true };

// The floor: snow lying (a height per column), or bits scattered on it.
function floorOf(holiday, width, rand) {
  if (holiday === "christmas") {
    const a = rand() * 6, b = rand() * 6;
    return { snow: Array.from({ length: width }, (_, x) =>
      Math.max(1, Math.round(3 + 2 * Math.sin(x / 13 + a) + 1.5 * Math.sin(x / 5.3 + b)))) };
  }
  return { bits: Array.from({ length: Math.round(width / 5) }, () => ({
    x: Math.floor(rand() * width), y: Math.floor(rand() * 3), flat: rand() < 0.6, color: Math.floor(rand() * 4),
  })) };
}

export function createScene(holiday, width, height, rand = Math.random) {
  const scene = { holiday, width, height, time: 0, things: [], nextBurst: 0, floor: floorOf(holiday, width, rand) };
  // Already falling when the page opens: the calm amount, spread down the page.
  for (const [kind, how] of Object.entries(FALLING[holiday] || {})) {
    const [low, high] = how.speed[0];
    const count = Math.round(how.calm * width / 100 * height / ((Math.abs(low) + Math.abs(high)) / 2));
    for (let made = 0; made < count; made += 1) scene.things.push(make(kind, scene, false, rand, rand() * height));
  }
  return scene;
}

// The same scene for a new size: what is off the page goes, the floor is
// laid again.
export function resizeScene(scene, width, height, rand = Math.random) {
  return { ...scene, width, height, floor: floorOf(scene.holiday, width, rand),
    things: scene.things.filter(thing => thing.x < width && thing.y < height) };
}

function make(kind, scene, lively, rand, y) {
  const how = FALLING[scene.holiday][kind];
  const [low, high] = how.speed[lively ? 1 : 0];
  const speed = between(rand, low, high);
  return {
    kind, x: rand() * scene.width, y: y ?? (speed < 0 ? scene.height : -2), speed,
    size: kind === "flake" && rand() < 0.3 ? 2 : 1, phase: rand() * 6, color: Math.floor(rand() * 4), age: 0,
  };
}

// A rocket from the bottom to a point in the upper part of the page, then
// two rings of sparks there, the inner one in another colour.
function launch(scene, rand) {
  const x = between(rand, 0.1, 0.9) * scene.width;
  const top = between(rand, 0.12, 0.45) * scene.height;
  scene.things.push({ kind: "rocket", x, y: scene.height, top, speed: -scene.height / 0.7, color: Math.floor(rand() * 4), age: 0 });
}
function burst(born, rocket, rand) {
  const turn = rand() * Math.PI;
  for (const [count, low, high, color] of [[28, 38, 48, rocket.color], [14, 16, 22, (rocket.color + 1) % 4]]) {
    for (let at = 0; at < count; at += 1) {
      const angle = turn + (at / count) * Math.PI * 2;
      const speed = between(rand, low, high);
      born.push({ kind: "spark", x: rocket.x, y: rocket.y, vx: Math.cos(angle) * speed, vy: Math.sin(angle) * speed, color, age: 0 });
    }
  }
}

const SPARK_LIFE = 1.1;

export function stepScene(scene, seconds, lively, rand = Math.random) {
  scene.time += seconds;
  const { width, height } = scene;
  for (const [kind, how] of Object.entries(FALLING[scene.holiday] || {})) {
    let due = (lively ? how.lively : how.calm) * width / 100 * seconds;
    while (due >= 1 || rand() < due) { scene.things.push(make(kind, scene, lively, rand)); due -= 1; }
  }
  if (lively && BURSTING[scene.holiday] && scene.time >= scene.nextBurst) {
    launch(scene, rand);
    scene.nextBurst = scene.time + between(rand, 0.3, 0.6);
  }
  const kept = [];
  const born = [];
  for (const thing of scene.things) {
    thing.age += seconds;
    if (thing.kind === "rocket") {
      thing.y += thing.speed * seconds;
      if (thing.y <= thing.top) { burst(born, thing, rand); continue; }
    } else if (thing.kind === "spark") {
      thing.x += thing.vx * seconds;
      thing.vy += 14 * seconds;
      thing.y += thing.vy * seconds;
      if (thing.age > SPARK_LIFE) continue;
    } else {
      thing.y += thing.speed * seconds;
      thing.x += Math.sin(scene.time * 1.4 + thing.phase) * 4 * seconds;
    }
    if (thing.y > height + 2 || thing.y < -4 || thing.x < -4 || thing.x > width + 4) continue;
    kept.push(thing);
  }
  scene.things = kept.concat(born);
  return scene;
}

// The colours, for the theme's paper.
export function palette(dark) {
  return dark ? {
    snow: "#ffffff", pile: "#e8eef5", pileEdge: "#c5d3e0", wire: "#3f7d4e", string: "#8f9194", lanternString: "#c0392b",
    lights: ["#ff5a4e", "#f2c14e", "#4fc07e", "#6d9cf0"], bits: ["#ff5a4e", "#f2c14e", "#3cc7b6", "#6d9cf0"],
    reds: ["#ff5a4e", "#d4302c", "#ff7a6e", "#c0392b"], fireworks: { newyear: ["#f2c14e", "#ff5a4e", "#3cc7b6", "#ffffff"], springfestival: ["#ff5a4e", "#f2c14e", "#ff7a6e", "#ffd36e"] },
    red: "#d4302c", darkRed: "#9e1f1b", gold: "#f2c14e", glint: "#ffd36e",
  } : {
    snow: "#9fb4cc", pile: "#e6eef6", pileEdge: "#c3d2e2", wire: "#2f5d3a", string: "#8a8c8e", lanternString: "#9e1f1b",
    lights: ["#d9342b", "#e3a51f", "#2f8f5b", "#3567c9"], bits: ["#d9342b", "#e3a51f", "#1f9e8f", "#3567c9"],
    reds: ["#d9342b", "#b8261f", "#e8574d", "#9e1f1b"], fireworks: { newyear: ["#e3a51f", "#d9342b", "#1f9e8f", "#3567c9"], springfestival: ["#d9342b", "#e3a51f", "#e8574d", "#c98a12"] },
    red: "#d4302c", darkRed: "#9e1f1b", gold: "#e3a51f", glint: "#e3a51f",
  };
}

// A lantern, 14 cells wide: cap, gold rims, red body with dark ribs, tassel.
// Four hang from the top: big ones near the edges, small ones further in
// and lower.
const LANTERNS = [[0.09, 2, 0], [0.23, 1, 10], [0.77, 1, 10], [0.91, 2, 0]];
const LANTERN = `
.....DDDD.....
....GGGGGG....
..RRRRRRRRRR..
.RRDRRRRRRDRR.
RRRDRRRRRRDRRR
RRRDRRGGRRDRRR
RRRDRRGGRRDRRR
RRRDRRRRRRDRRR
.RRDRRRRRRDRR.
..RRRRRRRRRR..
....GGGGGG....
.....DDDD.....
......GG......
.....G..G.....
.....G..G.....`.trim().split("\n");

// How far a swaying thing leans now, in pixels: still when still, a slow
// sway when calm, quick when lively.
function lean(scene, mode, offset, period) {
  if (mode === "still") return 0;
  const steps = [0, 1, 1, 0, -1, -1];
  const step = Math.floor(scene.time / (mode === "lively" ? period / 4 : period) + offset);
  return steps[((step % steps.length) + steps.length) % steps.length];
}

// Draws the scene. mode: still (no motion: everything lit, nothing
// falling), calm or lively. px: device pixels per scene pixel.
export function drawScene(ctx, scene, px, colors, mode) {
  const { width, height, holiday } = scene;
  ctx.clearRect(0, 0, width * px, height * px);
  const fill = (color, x, y, w = 1, h = 1, alpha = 1) => {
    ctx.globalAlpha = alpha;
    ctx.fillStyle = color;
    ctx.fillRect(Math.round(x) * px, Math.round(y) * px, w * px, h * px);
  };
  // The floor.
  if (scene.floor.snow) {
    scene.floor.snow.forEach((rise, x) => {
      fill(colors.pile, x, height - rise, 1, rise);
      fill(colors.pileEdge, x, height - rise, 1, 1);
    });
  } else {
    const shades = holiday === "springfestival" ? colors.reds : colors.bits;
    for (const bit of scene.floor.bits) fill(shades[bit.color], bit.x, height - 2 - bit.y, bit.flat ? 2 : 1, bit.flat ? 1 : 2);
  }
  // What falls, rises and bursts.
  if (mode !== "still") {
    for (const thing of scene.things) {
      if (thing.kind === "flake") fill(colors.snow, thing.x, thing.y, thing.size, thing.size, thing.size === 2 ? 0.85 : 1);
      else if (thing.kind === "bit") {
        const flat = Math.floor(thing.age / 0.25 + thing.phase) % 2 === 0;
        const shades = holiday === "springfestival" ? colors.reds : colors.bits;
        fill(shades[thing.color], thing.x, thing.y, flat ? 2 : 1, flat ? 1 : 2);
      } else if (thing.kind === "glint") {
        if (Math.floor(thing.age / 0.4 + thing.phase) % 3 !== 0) fill(colors.glint, thing.x, thing.y, 1, 1, 0.8);
      } else if (thing.kind === "rocket") {
        const shade = colors.fireworks[holiday][thing.color];
        fill(shade, thing.x, thing.y);
        fill(shade, thing.x, thing.y + 2, 1, 1, 0.5);
      } else if (thing.kind === "spark") {
        const shade = colors.fireworks[holiday][thing.color];
        const alpha = thing.age < 0.5 ? 1 : thing.age < 0.8 ? 0.6 : 0.3;
        const big = thing.age < 0.3 ? 2 : 1;
        fill(shade, thing.x - thing.vx * 0.06, thing.y - thing.vy * 0.06, 1, 1, alpha * 0.45);
        fill(shade, thing.x, thing.y, big, big, alpha);
      }
    }
  }
  // The garland, in front of what falls.
  if (holiday === "christmas") {
    for (let x = 0; x < width; x += 1) fill(colors.wire, x, wireY(x, 80, 9, 2));
    for (let x = 8, at = 0; x < width - 2; x += 16, at += 1) {
      const y = wireY(x, 80, 9, 2) + 1;
      const lit = mode === "still" ? true : mode === "lively"
        ? (at + Math.floor(scene.time / 0.15)) % 3 !== 0
        : (scene.time + at * 0.37) % (2.5 + (at * 7 % 5) * 0.6) > 0.35;
      const shade = colors.lights[at % 4];
      fill(colors.wire, x, y, 2, 1);
      if (lit) fill(shade, x - 1, y, 4, 5, 0.18);
      fill(shade, x, y + 1, 2, 3, lit ? 1 : 0.35);
    }
  } else if (holiday === "newyear") {
    for (let x = 0; x < width; x += 1) fill(colors.string, x, wireY(x, 70, 6, 2));
    const rows = [7, 7, 5, 5, 3, 3, 1];
    for (let x = 6, at = 0; x < width - 4; x += 10, at += 1) {
      const y = wireY(x, 70, 6, 2) + 1;
      const tip = lean(scene, mode, at % 2 ? 0 : 3, 0.8);
      rows.forEach((wide, row) => fill(colors.bits[at % 4], x - (wide - 1) / 2 + (row >= 4 ? tip : 0), y + row, wide, 1));
    }
  } else if (holiday === "springfestival") {
    LANTERNS.forEach(([share, cell, drop], at) => {
      const x = Math.round(width * share) - 7 * cell;
      const top = 8 + drop;
      fill(colors.lanternString, x + 7 * cell, 0, 1, top);
      const tilt = lean(scene, mode, at * 2, 1.2);
      LANTERN.forEach((line, row) => [...line].forEach((mark, col) => {
        if (mark === ".") return;
        const shade = mark === "R" ? colors.red : mark === "D" ? colors.darkRed : colors.gold;
        fill(shade, x + (col + (row >= 6 ? tilt : 0)) * cell, top + row * cell, cell, cell);
      }));
    });
  }
  ctx.globalAlpha = 1;
}
