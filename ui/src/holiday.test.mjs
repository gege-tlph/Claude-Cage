import { readFileSync } from "node:fs";
import assert from "node:assert/strict";
import test from "node:test";
import { HOLIDAY_LINES, SPRING_FESTIVAL, WEAR, burstFrames, holidayOn, holidayPreview, sprite } from "./holiday.mjs";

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
