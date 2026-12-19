import { readFileSync } from "node:fs";
import assert from "node:assert/strict";
import test from "node:test";
import { HATS, HOLIDAY_LINES, burstFrames, holidayOn, holidayPreview } from "./holiday.mjs";

const day = (month, date, hour = 12) => new Date(2026, month - 1, date, hour);

test("the egg shows on Christmas Eve and Day and on New Year's Eve and Day only", () => {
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

test("the page address names a holiday only by its exact name", () => {
  assert.equal(holidayPreview("?holiday=christmas"), "christmas");
  assert.equal(holidayPreview("?holiday=newyear"), "newyear");
  assert.equal(holidayPreview("?holiday=easter"), "");
  assert.equal(holidayPreview(""), "");
});

test("every holiday has a hat and quips, each quip in English", () => {
  const english = JSON.parse(readFileSync(new URL("./locales/en.json", import.meta.url), "utf8"));
  for (const holiday of ["christmas", "newyear"]) {
    assert.ok(HATS[holiday].length > 0, holiday);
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
