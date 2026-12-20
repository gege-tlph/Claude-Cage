// The holiday egg (holiday-logo.jsx): on Christmas Eve and Christmas Day,
// on New Year's Eve and New Year's Day, and on the Spring Festival's eve and
// first day, the home page's crab wears the holiday's hat, breaks out of its
// cage for the day and the greeting's quip is a holiday one; the home page
// is dressed for the holiday (holiday-scene.jsx) and the whole interface
// takes the holiday's colours (HOLIDAY_COLORS). The sidebar's mark stays as
// it is. Every other day nothing of it shows.
// Days follow this computer's local date.
import { mix } from "./appearance-state.mjs";

// The Spring Festival's first day (正月初一) by year, month and day, from
// the published calendar; the eve (除夕) is the day before. The Chinese
// calendar in Intl is a day off for some years (2027, 2030), so it is not
// used. After the last year here the Spring Festival shows nothing.
export const SPRING_FESTIVAL = {
  2027: [2, 6], 2028: [1, 26], 2029: [2, 13], 2030: [2, 3], 2031: [1, 23],
  2032: [2, 11], 2033: [1, 31], 2034: [2, 19], 2035: [2, 8], 2036: [1, 28],
  2037: [2, 15], 2038: [2, 4], 2039: [1, 24], 2040: [2, 12],
};

// The holiday on a date: christmas, newyear, springfestival, or "" for an
// ordinary day.
export function holidayOn(date) {
  const month = date.getMonth() + 1, day = date.getDate();
  if (month === 12 && (day === 24 || day === 25)) return "christmas";
  if ((month === 12 && day === 31) || (month === 1 && day === 1)) return "newyear";
  const first = SPRING_FESTIVAL[date.getFullYear()];
  if (first) {
    const start = new Date(date.getFullYear(), first[0] - 1, first[1] - 1);
    const end = new Date(date.getFullYear(), first[0] - 1, first[1] + 1);
    if (date >= start && date < end) return "springfestival";
  }
  return "";
}

const HOLIDAYS = ["christmas", "newyear", "springfestival"];

// A holiday named in the page address (?holiday=christmas), for a look on
// an ordinary day; only the development server reads it.
export function holidayPreview(search) {
  const asked = new URLSearchParams(search).get("holiday");
  return HOLIDAYS.includes(asked) ? asked : "";
}

// Today's holiday, if any; the development server also takes one from the
// page address (holidayPreview).
export function todaysHoliday() {
  const preview = import.meta.env?.DEV && typeof location !== "undefined" && holidayPreview(location.search);
  return preview || holidayOn(new Date());
}

// The interface's colours on a holiday (appearance.jsx), over the chosen
// theme: the accent (links, focus, selected text) in the holiday's colour,
// and every surface tinted with its second colour: the page, panels, fields
// and terminals lightly (holidayTheme), the sidebar, selected rows and hover
// a little more (holidayVariables).
// Christmas red and pine, New Year gold and night blue, Spring Festival red
// and gold; each readable on its theme's paper.
export const HOLIDAY_COLORS = {
  christmas: { light: { accent: "#c62f2a", tint: "#2f8f5b" }, dark: { accent: "#ff7065", tint: "#3fae72" } },
  newyear: { light: { accent: "#8c6100", tint: "#2b4a8a" }, dark: { accent: "#f2c14e", tint: "#6d8fe0" } },
  springfestival: { light: { accent: "#c8102e", tint: "#d99a1c" }, dark: { accent: "#ff5a5f", tint: "#e0a526" } },
};
const hex = value => typeof value === "string" && /^#[0-9a-f]{6}$/i.test(value);
const luminance = color => {
  const [r, g, b] = [1, 3, 5].map(at => parseInt(color.slice(at, at + 2), 16) / 255)
    .map(v => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
  return r * 0.2126 + g * 0.7152 + b * 0.0722;
};
const bright = color => luminance(color) > 0.4;
const contrast = (one, other) => {
  const [low, high] = [luminance(one), luminance(other)].sort((a, b) => a - b);
  return (high + 0.05) / (low + 0.05);
};
// The theme with its surfaces tinted, so that all that is worked out from
// them (appearance-state.mjs themeVariables, terminalTheme) goes along; the
// theme itself on an ordinary day. Only for showing: settings edit and save
// the theme as chosen.
const SURFACES = ["sidebar", "toolbar", "chrome", "chromeDark", "input"];
const TERMINAL_SURFACES = ["background", "cursorAccent"];
export function holidayTheme(theme, holiday, variant) {
  const dark = variant === "dark";
  const tint = HOLIDAY_COLORS[holiday]?.[dark ? "dark" : "light"].tint;
  if (!tint || !theme) return theme;
  const wash = color => (hex(color) ? mix(color, tint, dark ? 0.06 : 0.05) : color);
  const washed = (colors, keys) => Object.fromEntries(Object.entries(colors || {})
    .map(([key, color]) => [key, keys.includes(key) ? wash(color) : color]));
  return { ...theme, surface: wash(theme.surface),
    colors: washed(theme.colors, SURFACES), terminal: washed(theme.terminal, TERMINAL_SURFACES) };
}

// The variables to change, given those of the tinted theme (holidayTheme);
// none on an ordinary day.
export function holidayVariables(variables, holiday, variant) {
  const colors = HOLIDAY_COLORS[holiday]?.[variant === "dark" ? "dark" : "light"];
  if (!colors) return {};
  const { accent, tint } = colors;
  const dark = variant === "dark";
  const paper = hex(variables["--paper"]) ? variables["--paper"] : dark ? "#1e1e1e" : "#ffffff";
  const changed = {
    "--accent": accent,
    "--focus": accent,
    "--link": accent,
    "--accent-ink": bright(accent) ? "#111111" : "#ffffff",
    "--selection": mix(paper, accent, 0.28),
    "--selected": mix(paper, tint, dark ? 0.2 : 0.14),
    "--hover": mix(paper, tint, dark ? 0.1 : 0.07),
  };
  if (hex(variables["--sidebar"])) changed["--sidebar"] = mix(variables["--sidebar"], tint, dark ? 0.04 : 0.03);
  // The status bar (holiday.css) takes the sidebar's colour, so the title
  // bar, the sidebar and the bar make one frame around the page; its own
  // colour, tinted alike, where its text would not read on the sidebar's (a
  // custom theme with a dark sidebar beside a light page). Used on a holiday
  // only, so an ordinary day does not have to put it back.
  const { "--toolbar": toolbar, "--toolbar-ink": ink } = variables;
  const side = changed["--sidebar"];
  if (side && hex(toolbar) && hex(ink)) {
    changed["--holiday-bar"] = contrast(ink, side) >= 3 ? side : mix(toolbar, tint, dark ? 0.04 : 0.03);
  }
  return changed;
}

// The quips for each holiday, in place of the everyday ones
// (home-greeting.jsx LINES), with the same exemption from "names and states
// only".
export const HOLIDAY_LINES = {
  christmas: [
    "圣诞特赦：小螃蟹放风一天",
    "笼门没锁，圣诞老人干的",
    "今年的 bug 都打包寄给圣诞老人了",
    "小螃蟹戴好帽子，横着去过节了",
    "平安夜，愿你的代码平平安安",
    "圣诞老人也在排队等编译",
  ],
  newyear: [
    "新年大赦：小螃蟹出笼一天",
    "新的一年，bug 少一点，头发多一点",
    "旧年的 TODO，就留在旧年吧",
    "跨年请远离生产环境",
    "新年第一个 commit，写点好的",
    "小螃蟹出去看烟花了，笼子替它值班",
  ],
  springfestival: [
    "新春特赦：小螃蟹出笼拜年",
    "小螃蟹给你发红包了，里面装的是 bug",
    "恭喜发财，编译通过",
    "今年的 bug 留给年兽吧",
    "过年不加班，代码也回家过年",
    "财神螃蟹到，横着走进来",
  ],
};
// Quips true on one day only: month and day.
const LINE_DAYS = {
  "平安夜，愿你的代码平平安安": [12, 24],
  "新年第一个 commit，写点好的": [1, 1],
};
// The quips to choose from on a date; none on an ordinary day.
export function holidayLines(holiday, date) {
  return (HOLIDAY_LINES[holiday] || []).filter(line => {
    const day = LINE_DAYS[line];
    return !day || (date.getMonth() + 1 === day[0] && date.getDate() === day[1]);
  });
}

// How long the escape lasts, once a session, after the crab's wave
// (crab-motion.mjs HELLO_MS), and then the snow or the fireworks
// (holiday.css plays them). The escape: the crab looks left and right,
// rattles the cage twice, knocks its right bar flying, dashes out sideways
// and hops down beside it, then looks back. Once out, the crab stands 50
// units right of where it was and 14 down, on the cage's floor, and the
// cage, one bar short, 40 units left, so the two stay about centred where
// the mark was; the flakes and bursts below are placed for that scene.
export const ESCAPE_MS = 3600;
export const SHOW_MS = { christmas: 7000, newyear: 3200, springfestival: 3200 };

// Pixel art as rows of characters, one per cell: each letter a part
// (holiday.css colours them), "." empty. Returns [x, y, width, height, part]
// rectangles in units of the mark's grid, a run of one part per rectangle,
// the art's top left at x, y.
const PARTS = {
  R: "red", D: "dark", G: "gold", O: "ochre", W: "fur", S: "shade",
  P: "pine", Q: "pine-dark", B: "bark", T: "teal",
};
export function sprite(art, cell, x, y) {
  const rects = [];
  art.trim().split("\n").forEach((row, line) => {
    for (let at = 0; at < row.length;) {
      const part = row[at];
      let end = at + 1;
      while (row[end] === part) end += 1;
      if (part !== ".") rects.push([x + at * cell, y + line * cell, (end - at) * cell, cell, PARTS[part]]);
      at = end;
    }
  });
  return rects;
}

// What the crab wears (hat) and holds (held), moving with the crab, the
// held one with its right claw too. Each hat is oversized and pulled down
// to just above the eyes, its band lower on the left: the Santa hat's tip
// bends over to the right and hangs down that side, its pompom by the
// band's right end; the party hat sits on the head's top-left corner,
// leaning left; the God of Wealth's hat covers the head's top, a coin on its
// front and its wings out either side. In the cage the hat is pressed: the
// band as worn, the rest squashed under the cage's roof. On the Spring
// Festival the crab also holds up a red envelope in its right claw.
const RED_ENVELOPE = sprite(`
DDDD
RDDR
RRRR
RGGR
RGGR
RRRR`, 3.5, 76, 36);
export const WEAR = {
  christmas: {
    hat: sprite(`
............RRRRR....
..........RRRRRRRR...
.........RRRRRRRRRR..
........RRRRRDDDDRR..
.......RRRRRRRDDDRRR.
......RRRRRRRRRDDDRR.
.....RRRRRRRRRRRRDWWW
....RRRRRRRRRRRRRRWWW
...RRRRRRRRRRRWWWWWWS
..RRRRRWWWWWWWWWWWSWS
.WWWWWWWWWWWWSSSSS...
WWWWWWWWWWW..........
WWWWW................`, 3.5, 15.5, -5),
    pressed: sprite(`
............RRRRRRR...
.........RRRRRDDDDRR..
.......RRRRRRRRRDDRWW.
....RRRRRRRRRRRRWWWWWW
..RRRRWWWWWWWWWWWWWWW.
WWWWWWWWWWWWWSSSSSS...
WWWWWWWWWWWW..........
WW....................`, 3.5, 15.5, 12.5),
  },
  newyear: {
    hat: sprite(`
.GG........
GGG........
.GG........
..RR.......
..RRG......
..GGG......
..GGGR.....
..GRRRR....
..RRRRGG...
..RRGGGGG..
..GGGGGGRR.
..GGGRRRRRR
..GRRRRRR..
..RRRRR....
..RR.......`, 3.5, 8.5, -12),
    pressed: sprite(`
.GG......
..RG.....
.GGGR....
.GRRRGG..
.RGGGGRR.
GGGRRRRRR
GRRRRRR..
RRRRR....
RR.......`, 3.5, 15.5, 9),
  },
  springfestival: {
    hat: sprite(`
.........GGG..........
.........RRRRRR.......
.....RRRRGGGRRRR......
.....RRRRGDGRRRR....G.
.....RRRRGGGRRRRR.GGGG
GG...RRRRRRRRRGGGGGGGG
GGGG.GGGGGGGGGGGGG..G.
GG..GGGGGGGGDDDDDD....
....DDDDDDDDD.........`, 3.5, 8.5, 5.5),
    pressed: sprite(`
.........GGG..........
......RRRRGGRRRR......
.....RRRRGDGRRRR...GGG
.....RRRRRGRRRRGGGGGGG
GGGG.RGGGGGGGGGGGG..G.
GG..GGGGGGGGDDDDDD....
....DDDDDDDDD.........`, 3.5, 8.5, 12.5),
    held: RED_ENVELOPE,
  },
};

// Snow lying on the cage's roof: a band over the frame's top edge and a
// few drifts on it.
export const SNOW_CAP = [
  [5, 6, 90, 5],
  [12, 3, 18, 3],
  [44, 2, 14, 4],
  [70, 4, 14, 2],
];

// Snowflakes: where each starts (x, y in units, above the mark), its size
// and when it starts to fall (seconds into the show). They drift a unit or
// two side to side as they fall (holiday.css).
export const FLAKES = [
  [-30, -20, 4, 0.0], [-8, -34, 3, 1.4], [14, -12, 4, 0.6], [32, -28, 3, 2.2], [52, -18, 4, 0.2],
  [70, -38, 3, 1.0], [88, -14, 4, 2.6], [106, -26, 3, 0.4], [124, -16, 4, 1.8], [-18, -40, 3, 3.0],
  [44, -36, 3, 3.4], [96, -30, 4, 3.2], [140, -22, 3, 0.8], [4, -30, 4, 2.0], [116, -40, 3, 2.8],
];

// Fireworks over the scene: each burst's centre and when it goes off
// (seconds into the show); its colour per holiday, red and gold only for
// the Spring Festival.
export const BURSTS = [
  { x: 2, y: -30, at: 0 },
  { x: 96, y: -46, at: 0.35 },
  { x: 142, y: -18, at: 0.7 },
  { x: 46, y: -52, at: 1.15 },
  { x: 120, y: -58, at: 1.5 },
  { x: -26, y: -8, at: 1.85 },
];
export const BURST_COLORS = {
  newyear: ["gold", "red", "teal", "teal", "gold", "red"],
  springfestival: ["red", "gold", "red", "gold", "red", "gold"],
};

// A burst in pixel frames: the spark, then rings of 4, 8 and 8 sparks
// further out, each `cell` units square, centred on x, y.
export function burstFrames(x, y, cell = 5) {
  const at = (dx, dy) => ({ x: x + dx - cell / 2, y: y + dy - cell / 2, width: cell, height: cell });
  const ring = (near, far) => [
    at(0, -far), at(far, 0), at(0, far), at(-far, 0),
    ...(near ? [at(near, -near), at(near, near), at(-near, near), at(-near, -near)] : []),
  ];
  return [[at(0, 0)], ring(0, 10), ring(12, 17), ring(16, 23)];
}

// The dust where the bar breaks off: a puff of cells around its middle on
// the side the crab pushes.
export const DUST = [[74, 30, 4, 4], [80, 40, 5, 5], [76, 52, 4, 4], [84, 58, 3, 3], [86, 34, 3, 3]];

// Beside the cage once the crab is out, standing on the floor (y 89, the
// cage's bottom edge; holiday.mjs ESCAPE_MS for where the two stand): left
// of the cage the holiday's piece, right of the crab its smaller one.
// Christmas: a tree with a star and baubles; two presents. New Year: the
// coming year in gold figures; two balloons on strings. Spring Festival:
// 福 upside down on a red diamond (the luck that has "arrived"); a gold
// ingot.
const TREE = sprite(`
....G....
...GGG...
....P....
...PPQ...
..PRPPQ..
...PPQ...
..PPPGQ..
.PPRPPPQ.
..PPPPQ..
.PGPPPRQ.
PPPPRPPPQ
....B....
....B....`, 4, -88, 37);
const PRESENTS = sprite(`
.G.G.......
..G........
RRGRRD.....
RRGRRD.PRPP
GGGGGG.RRRR
RRGRRD.PRPP
RRGRRD.PRPP`, 3.5, 143, 64.5);
const BALLOONS = [
  ...sprite(`
.RRR.......
RWRRR......
RRRRR.GGG..
RRRRRGWGGG.
.RRR.GGGGG.
..D..GGGGG.
......GGG..
.......O...`, 3.5, 141, 20),
  [148.6, 41, 1.2, 48, "dark"],
  [166.1, 48, 1.2, 41, "dark"],
];
// 福 from a 12-pixel bitmap font, turned upside down onto a diamond of 23
// cells with a dark edge.
const FU = `
.#..#######
..#........
####.#####.
...#.#...#.
..#..#####.
..##.......
.##.#######
#.#.#..#..#
..#.#######
..#.#..#..#
..#.#######
..#.#.....#`.trim().split("\n").reverse().map(row => [...row].reverse().join(""));
const FU_DIAMOND = sprite(Array.from({ length: 23 }, (_, row) => Array.from({ length: 23 }, (_, col) => {
  const edge = Math.abs(row - 11) + Math.abs(col - 11);
  if (edge > 11) return ".";
  if (edge === 11) return "D";
  return FU[row - 5]?.[col - 6] === "#" ? "G" : "R";
}).join("")).join("\n"), 2, -92, 38);
const INGOT = sprite(`
G.......G
GG.GGG.GG
GOGGGGGOG
.GGGGGGG.
..OOOOO..`, 3, 144, 74);

// Figures three cells wide and five high, for the year.
const FIGURES = {
  0: ["###", "#.#", "#.#", "#.#", "###"], 1: [".#.", "##.", ".#.", ".#.", "###"],
  2: ["###", "..#", "###", "#..", "###"], 3: ["###", "..#", "###", "..#", "###"],
  4: ["#.#", "#.#", "###", "..#", "..#"], 5: ["###", "#..", "###", "..#", "###"],
  6: ["###", "#..", "###", "#.#", "###"], 7: ["###", "..#", ".#.", ".#.", ".#."],
  8: ["###", "#.#", "###", "#.#", "###"], 9: ["###", "#.#", "###", "..#", "###"],
};
// The year in gold figures a cell apart, each with a dark red shadow a cell
// below and right; its right edge at x, its top at y.
export function yearFigures(year, cell, right, y) {
  const digits = String(year).split("");
  const width = digits.length * 4;
  const rows = Array.from({ length: 6 }, () => Array(width).fill("."));
  digits.forEach((digit, at) => FIGURES[digit].forEach((line, row) => [...line].forEach((mark, col) => {
    if (mark !== "#") return;
    rows[row][at * 4 + col] = "G";
    if (rows[row + 1][at * 4 + col + 1] === ".") rows[row + 1][at * 4 + col + 1] = "D";
  })));
  return sprite(rows.map(row => row.join("")).join("\n"), cell, right - width * cell, y);
}
// The year a New Year's Eve or Day welcomes.
export const comingYear = date => date.getFullYear() + (date.getMonth() === 11 ? 1 : 0);

export function holidayProps(holiday, date = new Date()) {
  if (holiday === "christmas") return { left: TREE, right: PRESENTS };
  if (holiday === "newyear") return { left: yearFigures(comingYear(date), 4, -42, 48), right: BALLOONS };
  if (holiday === "springfestival") return { left: FU_DIAMOND, right: INGOT };
  return null;
}
