import { test } from 'node:test';
import assert from 'node:assert/strict';
import { readFile } from 'node:fs/promises';
import vm from 'node:vm';

// Loads cursor.js with the browser's answers given: whether it reports touch,
// and whether its main pointer is fine (a mouse or touchpad).
async function loadCursor({ touch = false, finePointer = true } = {}) {
  const source = (await readFile(new URL('../vendor/novnc/core/util/cursor.js', import.meta.url), 'utf8'))
    .replace(/^import .*;$/m, `const supportsCursorURIs = true, isTouchDevice = ${touch};`)
    .replace('export default class Cursor', 'globalThis.Cursor = class Cursor');
  const context = vm.createContext({
    document: {
      createElement: () => ({ style: {}, width: 0, height: 0,
        getContext: () => ({ clearRect() {}, putImageData() {} }),
        toDataURL: () => 'data:image/png;base64,test' }),
      body: { appendChild() {}, removeChild() {} },
      contains: () => true,
    },
    matchMedia: (query) => ({ matches: query === '(pointer: fine)' && finePointer }),
    ImageData: class {}, Uint8ClampedArray,
  });
  vm.runInContext(source, context);
  return context.Cursor;
}

const target = () => ({ style: {}, addEventListener() {}, removeEventListener() {} });

test('empty cursor uses opt-in fallback and real cursor shapes still win', async () => {
  const Cursor = await loadCursor();
  for (const fallback of ['default', 'none']) {
    const t = target();
    const cursor = new Cursor(fallback);
    cursor.attach(t);
    assert.equal(t.style.cursor, fallback);
    cursor.change(new Uint8Array([0, 0, 0, 255]), 0, 0, 1, 1);
    assert.match(t.style.cursor, /^url\(/);
    cursor.change(new Uint8Array(), 0, 0, 0, 0);
    assert.equal(t.style.cursor, fallback);
  }
});

// A laptop with a touch screen: the touchpad moves the system cursor, which
// shows the guest's shape itself; a drawn one would trail next to it.
test('a touch screen with a fine main pointer keeps the system cursor', async () => {
  const Cursor = await loadCursor({ touch: true, finePointer: true });
  const t = target();
  const cursor = new Cursor('default');
  cursor.attach(t);
  cursor.change(new Uint8Array([0, 0, 0, 255]), 0, 0, 1, 1);
  assert.match(t.style.cursor, /^url\(/);
});

// A phone or tablet: the guest's cursor is drawn, and never next to a
// system cursor that the browser display's 'default' fallback showed.
test('a drawn cursor hides the system one, an empty one shows the fallback', async () => {
  const Cursor = await loadCursor({ touch: true, finePointer: false });
  for (const fallback of ['default', 'none']) {
    const t = target();
    const cursor = new Cursor(fallback);
    cursor.attach(t);
    assert.equal(t.style.cursor, fallback);
    cursor.change(new Uint8Array([0, 0, 0, 255]), 0, 0, 1, 1);
    assert.equal(t.style.cursor, 'none');
    cursor.change(new Uint8Array(), 0, 0, 0, 0);
    assert.equal(t.style.cursor, fallback);
  }
});

// The guest's apps send their cursors at the size they picked (12-14, screen
// at 150 %: the browser the 30 sized arrow, Claude Desktop the 24 sized one);
// both show 20 CSS pixels tall, a little over the Windows arrow, and every image
// after an arrow shrinks as much as it did.
test('cursor images show at the size the arrow sets, never larger', async () => {
  const Cursor = await loadCursor();
  const shown = (t) => {
    const match = /image-set\(url\([^)]*\) ([\d.]+)x\) ([\d.]+) ([\d.]+)/.exec(t.style.cursor);
    return match ? { ratio: Number(match[1]), hotx: Number(match[2]), hoty: Number(match[3]) } : { ratio: 1 };
  };
  for (const [w, h, hotx, ratio] of [[16, 23, 2, 1.15], [21, 29, 2, 1.45], [32, 46, 3, 2.3]]) {
    const t = target();
    const cursor = new Cursor('default');
    cursor.attach(t);
    cursor.change(new Uint8Array(w * h * 4), hotx, 0, w, h);
    assert.equal(shown(t).ratio, ratio, `${w}x${h} arrow`);
    assert.ok(Math.abs(shown(t).hotx - hotx / ratio) < 0.01, 'the hotspot is in CSS pixels');
    // The I-beam after it (hotspot in its middle) shrinks the same.
    cursor.change(new Uint8Array(8 * h * 4), 4, h / 2, 8, h - 2);
    assert.equal(shown(t).ratio, ratio, `${w}x${h} I-beam`);
    // An arrow with a badge (wider) does not change it.
    cursor.change(new Uint8Array(h * h * 4), hotx, 0, h, h);
    assert.equal(shown(t).ratio, ratio, `${w}x${h} progress`);
  }
  // Before any arrow, the image's longer side stands in for it.
  const t = target();
  const cursor = new Cursor('default');
  cursor.attach(t);
  cursor.change(new Uint8Array(18 * 22 * 4), 6, 1, 18, 22);
  assert.equal(shown(t).ratio, 1.1);
  // A cursor no taller than the arrow is shown as it is, not enlarged.
  const small = target();
  const plain = new Cursor('default');
  plain.attach(small);
  plain.change(new Uint8Array(12 * 17 * 4), 1, 0, 12, 17);
  assert.match(small.style.cursor, /^url\(/);
});
