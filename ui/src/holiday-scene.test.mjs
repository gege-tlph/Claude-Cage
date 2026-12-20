import assert from "node:assert/strict";
import test from "node:test";
import { COUPLETS, GLYPHS, coupletPlaces, createScene, drawScene, palette, resizeScene, stepScene, wireY } from "./holiday-scene.mjs";

// A repeatable stand-in for Math.random.
function seeded(seed = 7) {
  let value = seed;
  return () => (value = (value * 16807) % 2147483647) / 2147483647;
}
// A canvas context that records the rectangles drawn, with their colour.
function recorder() {
  const rects = [];
  return { rects, globalAlpha: 1, fillStyle: "", clearRect() { rects.length = 0; },
    fillRect(x, y, width, height) { rects.push({ x, y, width, height, color: this.fillStyle }); } };
}
const count = (scene, kind) => scene.things.filter(thing => thing.kind === kind).length;

test("the garland's string sags between its anchors", () => {
  assert.equal(wireY(0, 80, 9, 2), 2);
  assert.equal(wireY(40, 80, 9, 2), 11);
  assert.equal(wireY(80, 80, 9, 2), 2);
});

test("calm, the falling things keep about the same number; lively, many more, and fireworks on New Year and the Spring Festival", () => {
  for (const [holiday, kind] of [["christmas", "flake"], ["newyear", "bit"], ["springfestival", "bit"]]) {
    const rand = seeded();
    const scene = createScene(holiday, 600, 400, rand);
    const opened = count(scene, kind);
    assert.ok(opened > 0, holiday);
    for (let step = 0; step < 200; step += 1) stepScene(scene, 0.05, false, rand);
    const calm = count(scene, kind);
    assert.ok(calm > opened * 0.6 && calm < opened * 1.6, `${holiday}: ${opened} → ${calm}`);
    assert.equal(count(scene, "spark") + count(scene, "rocket"), 0, holiday);
    let sparks = 0;
    for (let step = 0; step < 100; step += 1) {
      stepScene(scene, 0.05, true, rand);
      sparks = Math.max(sparks, count(scene, "spark"));
    }
    assert.ok(count(scene, kind) > calm * 1.5, `${holiday}: lively ${count(scene, kind)} vs calm ${calm}`);
    assert.equal(sparks > 0, holiday !== "christmas", holiday);
    // Nothing strays far off the page.
    for (const thing of scene.things) assert.ok(thing.x >= -4 && thing.x <= 604 && thing.y >= -4 && thing.y <= 402, holiday);
  }
});

test("still, the scene draws its garland and floor and nothing falling", () => {
  const colors = palette(false);
  for (const holiday of ["christmas", "newyear", "springfestival"]) {
    const scene = createScene(holiday, 300, 200, seeded());
    const still = recorder();
    drawScene(still, scene, 3, colors, "still");
    const calm = recorder();
    drawScene(calm, scene, 3, colors, "calm");
    assert.ok(still.rects.length > 0, holiday);
    assert.ok(calm.rects.length > still.rects.length, holiday);
    // Everything on the canvas, on whole scene pixels.
    for (const rect of still.rects) {
      assert.ok(rect.x >= -3 && rect.y >= -3 && rect.x < 900 && rect.y < 600, holiday);
      assert.equal(rect.x % 3, 0, holiday);
    }
  }
});

test("a new size keeps what is still on the page and lays the floor again", () => {
  const rand = seeded();
  const scene = createScene("christmas", 600, 400, rand);
  const smaller = resizeScene(scene, 300, 200, rand);
  assert.equal(smaller.floor.snow.length, 300);
  assert.ok(smaller.things.every(thing => thing.x < 300 && thing.y < 200));
});

test("the couplets: a pair of seven characters and a banner of four, every character drawn", () => {
  assert.equal([...COUPLETS.first].length, 7);
  assert.equal([...COUPLETS.second].length, 7);
  assert.equal([...COUPLETS.banner].length, 4);
  for (const char of COUPLETS.first + COUPLETS.second + COUPLETS.banner) {
    assert.match(GLYPHS[char] || "", /^[0-9a-f]{36}$/, char);
    assert.notEqual(GLYPHS[char], "0".repeat(36), char);
  }
  const colors = palette(false);
  const drawn = recorder();
  drawScene(drawn, createScene("springfestival", 600, 400, seeded()), 1, colors, "still");
  assert.ok(drawn.rects.filter(rect => rect.color === colors.coupletInk).length > 100);
});

test("the couplets keep clear of the content in the middle, and go where the page is too small", () => {
  for (const width of [330, 500, 900]) {
    const { first, second, banner } = coupletPlaces(width, 400);
    // The content: 460 CSS pixels, 230 scene pixels, in the middle.
    const content = [(width - 230) / 2, (width + 230) / 2];
    assert.ok(first.x + 18 <= content[0] && second.x >= content[1], `${width}`);
    assert.equal(banner.x + 30, Math.round(width / 2));
  }
  assert.equal(coupletPlaces(300, 400).first, null);
  assert.equal(coupletPlaces(600, 150).second, null);
  assert.equal(coupletPlaces(180, 400).banner, null);
});
