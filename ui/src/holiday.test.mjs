import { readFileSync } from "node:fs";
import assert from "node:assert/strict";
import test from "node:test";
import { HOLIDAY_COLORS, HOLIDAY_LINES, SPRING_FESTIVAL, WEAR, burstFrames, comingYear, holidayLines, holidayOn, holidayPreview, holidayProps, holidayTheme, holidayVariables, sprite, yearFigures } from "./holiday.mjs";
import { mix, normalizeAppearance, terminalTheme, themeVariables } from "./appearance-state.mjs";

const day = (month, date, hour = 12) => new Date(2026, month - 1, date, hour);

test("the egg shows on Christmas Eve and Day and on New Year's Eve and Day", () => {
  assert.equal(holidayOn(day(12, 23, 23)), "");
  assert.equal(holidayOn(day(12, 24, 0)), "christmas");
  assert.equal(holidayOn(day(12, 25, 23)), "christmas");
  assert.equal(holidayOn(day(12, 26, 0)), "");
  assert.equal(holidayOn(day(12, 30, 23)), "");
  assert.equal(holidayOn(day(12, 31, 0)), "newyear");
  assert.equal(holidayOn(new Date(2027, 0, 1, 23)), "newyear");
  assert.equal(holidayOn(new Date(2027, 0, 2, 0)), "");
  // Other 24ths, 25ths and 1sts are ordinary days.
  for (const month of [1, 2, 6, 11]) {
    assert.equal(holidayOn(day(month, 24)), "");
    assert.equal(holidayOn(day(month, 25)), "");
  }
  assert.equal(holidayOn(day(2, 1)), "");
});

test("the egg shows on the Spring Festival's eve and first day, from the published calendar", () => {
  // 2027 and 2030 are the years Intl's Chinese calendar puts a day late or early.
  assert.equal(holidayOn(new Date(2027, 1, 4, 23)), "");
  assert.equal(holidayOn(new Date(2027, 1, 5, 0)), "springfestival");
  assert.equal(holidayOn(new Date(2027, 1, 6, 23, 59)), "springfestival");
  assert.equal(holidayOn(new Date(2027, 1, 7, 0)), "");
  assert.equal(holidayOn(new Date(2030, 1, 2)), "springfestival");
  assert.equal(holidayOn(new Date(2030, 1, 3)), "springfestival");
  assert.equal(holidayOn(new Date(2030, 1, 4)), "");
  // An eve on the last day of January.
  assert.equal(holidayOn(new Date(2033, 0, 30)), "springfestival");
  assert.equal(holidayOn(new Date(2033, 0, 31)), "springfestival");
  assert.equal(holidayOn(new Date(2033, 1, 1)), "");
  // Years past the table show nothing.
  assert.equal(holidayOn(new Date(2041, 1, 1)), "");
  for (const [year, [month, day]] of Object.entries(SPRING_FESTIVAL)) {
    assert.ok((month === 1 && day >= 21) || (month === 2 && day <= 20), `${year}: ${month}-${day}`);
    assert.equal(holidayOn(new Date(Number(year), month - 1, day)), "springfestival", year);
  }
});

test("the page address names a holiday only by its exact name", () => {
  assert.equal(holidayPreview("?holiday=christmas"), "christmas");
  assert.equal(holidayPreview("?holiday=newyear"), "newyear");
  assert.equal(holidayPreview("?holiday=springfestival"), "springfestival");
  assert.equal(holidayPreview("?holiday=easter"), "");
  assert.equal(holidayPreview(""), "");
});

test("pixel art becomes one rectangle per run of a part", () => {
  assert.deepEqual(sprite(`
RR.G
.WWW`, 4, 10, 20), [
    [10, 20, 8, 4, "red"], [22, 20, 4, 4, "gold"],
    [14, 24, 12, 4, "fur"],
  ]);
});

test("every holiday has a hat and quips, each quip in English", () => {
  const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  for (const holiday of ["christmas", "newyear", "springfestival"]) {
    assert.ok(WEAR[holiday].hat.length > 0 && WEAR[holiday].pressed.length > 0, holiday);
    for (const [, , width, height, part] of [...WEAR[holiday].hat, ...WEAR[holiday].pressed, ...(WEAR[holiday].held || [])]) {
      assert.ok(width > 0 && height > 0 && part, holiday);
    }
    // Pressed, the hat stays under the cage's roof: nothing above the
    // frame's top edge (cage-logo.jsx: y 12.3, stroke 7.2).
    assert.ok(Math.min(...WEAR[holiday].pressed.map(([, y]) => y)) >= 12.3 - 3.6, holiday);
    assert.ok(Math.min(...WEAR[holiday].hat.map(([, y]) => y)) < Math.min(...WEAR[holiday].pressed.map(([, y]) => y)), holiday);
    assert.ok(HOLIDAY_LINES[holiday].length > 1, holiday);
    for (const line of HOLIDAY_LINES[holiday]) {
      assert.ok(english[line] && !/\p{Script=Han}/u.test(english[line]), `en is missing "${line}"`);
    }
  }
});

test("a quip about one day is only offered on that day", () => {
  const offered = (holiday, month, day) => holidayLines(holiday, new Date(2026, month - 1, day, 12)).join("\n");
  assert.match(offered("christmas", 12, 24), /平安夜/);
  assert.doesNotMatch(offered("christmas", 12, 25), /平安夜/);
  assert.match(offered("newyear", 1, 1), /新年第一个 commit/);
  assert.doesNotMatch(offered("newyear", 12, 31), /新年第一个 commit/);
  // Every day keeps enough quips not to repeat one at once.
  for (const [holiday, month, day] of [["christmas", 12, 25], ["newyear", 12, 31], ["springfestival", 2, 6]]) {
    assert.ok(holidayLines(holiday, new Date(2027, month - 1, day)).length > 1, holiday);
  }
  assert.deepEqual(holidayLines("", new Date(2026, 5, 1)), []);
});

test("a burst grows from one spark through rings of 4, 8 and 8", () => {
  const frames = burstFrames(10, 20);
  assert.deepEqual(frames.map(frame => frame.length), [1, 4, 8, 8]);
  assert.deepEqual(frames[0][0], { x: 7.5, y: 17.5, width: 5, height: 5 });
  // Each ring centres on the spark.
  for (const frame of frames) {
    const middle = frame.reduce((sum, rect) => [sum[0] + rect.x + 2.5, sum[1] + rect.y + 2.5], [0, 0]).map(total => total / frame.length);
    assert.deepEqual(middle, [10, 20]);
  }
});

// Contrast between two colours, as WCAG counts it.
function contrast(a, b) {
  const lum = hex => [1, 3, 5].map(at => parseInt(hex.slice(at, at + 2), 16) / 255)
    .map(v => (v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4))
    .reduce((sum, v, at) => sum + v * [0.2126, 0.7152, 0.0722][at], 0);
  const [high, low] = [lum(a), lum(b)].sort((x, y) => y - x);
  return (high + 0.05) / (low + 0.05);
}

test("a holiday colours the interface over the theme, readably; an ordinary day changes nothing", () => {
  const appearance = normalizeAppearance({});
  for (const variant of ["light", "dark"]) {
    const theme = variant === "dark" ? appearance.darkTheme : appearance.lightTheme;
    assert.deepEqual(holidayVariables(themeVariables(theme, variant), "", variant), {});
    assert.equal(holidayTheme(theme, "", variant), theme);
    for (const holiday of Object.keys(HOLIDAY_COLORS)) {
      const variables = themeVariables(holidayTheme(theme, holiday, variant), variant);
      const changed = holidayVariables(variables, holiday, variant);
      assert.equal(changed["--accent"], HOLIDAY_COLORS[holiday][variant].accent);
      assert.ok(contrast(changed["--accent"], variables["--paper"]) >= 4.5, `${holiday} ${variant} accent on paper`);
      assert.ok(contrast(variables["--ink"], changed["--selected"]) >= 4.5, `${holiday} ${variant} text on a selected row`);
      for (const value of Object.values(changed)) assert.match(value, /^#[0-9a-f]{6}$/);
    }
  }
});

test("the page, panels and terminals are tinted alike on a holiday, the theme as chosen left alone", () => {
  for (const variant of ["light", "dark"]) {
    const appearance = normalizeAppearance({});
    const theme = { ...(variant === "dark" ? appearance.darkTheme : appearance.lightTheme),
      colors: { input: "#808080", danger: "#bb3535" }, terminal: { background: "#202020", red: "#c43d3d" } };
    const before = structuredClone(theme);
    for (const holiday of Object.keys(HOLIDAY_COLORS)) {
      const { tint } = HOLIDAY_COLORS[holiday][variant];
      const dressed = holidayTheme(theme, holiday, variant);
      const variables = themeVariables(dressed, variant);
      const weight = variant === "dark" ? 0.06 : 0.05;
      assert.equal(variables["--paper"], mix(theme.surface, tint, weight));
      assert.equal(variables["--toolbar"], variables["--paper"]);
      assert.equal(variables["--input"], mix("#808080", tint, weight));
      assert.equal(variables["--danger"], "#bb3535");
      const terminal = terminalTheme(dressed, variant);
      assert.equal(terminal.background, mix("#202020", tint, weight));
      assert.equal(terminal.red, "#c43d3d");
      // Without a colour of its own the terminal is the page's.
      assert.equal(terminalTheme(holidayTheme({ ...theme, terminal: {} }, holiday, variant), variant).background, variables["--paper"]);
      for (const ink of ["--ink", "--muted"]) assert.ok(contrast(variables[ink], variables["--paper"]) >= 4.5, `${holiday} ${variant} ${ink}`);
    }
    assert.deepEqual(theme, before);
  }
});

test("the status bar takes the sidebar's colour on a holiday, its own where its text would not read there", () => {
  for (const variant of ["light", "dark"]) {
    const appearance = normalizeAppearance({});
    const theme = variant === "dark" ? appearance.darkTheme : appearance.lightTheme;
    for (const holiday of Object.keys(HOLIDAY_COLORS)) {
      const shown = value => themeVariables(holidayTheme(value, holiday, variant), variant);
      const variables = shown(theme);
      const opposite = shown({ ...theme, colors: { sidebar: variant === "dark" ? "#f4f4f4" : "#101418" } });
      const changed = holidayVariables(variables, holiday, variant);
      assert.equal(changed["--holiday-bar"], changed["--sidebar"], `${holiday} ${variant}`);
      for (const ink of ["--toolbar-ink", "--muted"]) {
        assert.ok(contrast(variables[ink], changed["--holiday-bar"]) >= 4.5, `${holiday} ${variant} ${ink} on the bar`);
      }
      const own = holidayVariables(opposite, holiday, variant);
      assert.notEqual(own["--holiday-bar"], own["--sidebar"], `${holiday} ${variant}`);
      assert.ok(contrast(opposite["--toolbar-ink"], own["--holiday-bar"]) >= 4.5, `${holiday} ${variant} beside an opposite sidebar`);
    }
  }
});

test("the things beside the cage stand on its floor, clear of the cage and the crab once out", () => {
  for (const holiday of ["christmas", "newyear", "springfestival"]) {
    const { left, right } = holidayProps(holiday, new Date(2026, 11, 31));
    // Out: the cage's left edge at -36.3 (7.3 - 40 - 3.6), the crab's right
    // claw at 137.5 (87.5 + 50), the floor at 89.5.
    assert.ok(Math.max(...left.map(([x, , width]) => x + width)) <= -40, holiday);
    assert.ok(Math.min(...right.map(([x]) => x)) >= 140, holiday);
    assert.ok(Math.max(...[...left, ...right].map(([, y, , height]) => y + height)) <= 89.5, holiday);
  }
  assert.equal(holidayProps(""), null);
});

test("New Year shows the year it welcomes", () => {
  assert.equal(comingYear(new Date(2026, 11, 31)), 2027);
  assert.equal(comingYear(new Date(2027, 0, 1)), 2027);
  // Four figures, four cells apart, ending at the right edge given.
  const rects = yearFigures(2027, 4, -42, 48);
  assert.equal(Math.min(...rects.map(([x]) => x)), -42 - 16 * 4);
  assert.ok(Math.max(...rects.map(([x, , width]) => x + width)) <= -42);
  assert.ok(rects.some(([, , , , part]) => part === "gold") && rects.some(([, , , , part]) => part === "dark"));
});
