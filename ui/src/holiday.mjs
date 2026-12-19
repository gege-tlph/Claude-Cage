// The holiday egg on the home page (holiday-logo.jsx): on Christmas Eve and
// Christmas Day, and on New Year's Eve and New Year's Day, the crab leaves
// its cage for the day, wearing a hat, and the greeting's quip is a holiday
// one. Every other day nothing of it shows. Days follow this computer's
// local date.

// The holiday on a date: christmas, newyear, or "" for an ordinary day.
export function holidayOn(date) {
  const month = date.getMonth() + 1, day = date.getDate();
  if (month === 12 && (day === 24 || day === 25)) return "christmas";
  if ((month === 12 && day === 31) || (month === 1 && day === 1)) return "newyear";
  return "";
}

// A holiday named in the page address (?holiday=christmas), for a look on
// an ordinary day; only the development server reads it.
export function holidayPreview(search) {
  const asked = new URLSearchParams(search).get("holiday");
  return asked === "christmas" || asked === "newyear" ? asked : "";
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
};

// How long the escape lasts, once a session, after the crab's wave
// (crab-motion.mjs HELLO_MS), and then the snow or the fireworks
// (holiday.css plays them). The escape: the crab looks left and right,
// rattles the cage twice, knocks its right bar flying, dashes out sideways
// and hops down beside it, then looks back. Once out, the crab stands 50
// units right of where it was and 14 down, on the cage's floor, and the
// cage, one bar short, 40 units left, so the two stay about centred where
// the mark was; the flakes and bursts below are placed for that scene.
export const ESCAPE_MS = 3600;
export const SHOW_MS = { christmas: 7000, newyear: 3200 };

// The hats, drawn on the crab's head in cells of 4 units: [x, y, width,
// height, part]. The Santa hat leans right, its tip and pompom hanging past
// the brim; the party hat stands straight in gold and red bands.
export const HATS = {
  christmas: [
    [33, 25, 34, 6, "fur"],
    [36, 21, 28, 4, "red"],
    [40, 17, 24, 4, "red"],
    [46, 13, 20, 4, "red"],
    [54, 9, 16, 4, "red"],
    [62, 9, 8, 8, "red"],
    [68, 13, 8, 8, "fur"],
  ],
  newyear: [
    [39, 25, 22, 5, "gold"],
    [41, 21, 18, 4, "red"],
    [43, 17, 14, 4, "gold"],
    [45, 13, 10, 4, "red"],
    [47, 9, 6, 4, "gold"],
    [46, 3, 8, 6, "red"],
  ],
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

// Fireworks over the scene: each burst's centre, its colour, and when it
// goes off (seconds into the show).
export const BURSTS = [
  { x: 2, y: -30, color: "gold", at: 0 },
  { x: 96, y: -46, color: "red", at: 0.35 },
  { x: 142, y: -18, color: "teal", at: 0.7 },
  { x: 46, y: -52, color: "teal", at: 1.15 },
  { x: 120, y: -58, color: "gold", at: 1.5 },
  { x: -26, y: -8, color: "red", at: 1.85 },
];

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
