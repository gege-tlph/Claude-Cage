import test from "node:test";
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import vm from "node:vm";
import { caretPollDelay, caretPollFast, caretFreshFor } from "./caret-poll.mjs";
import { guestKeys } from "./guest-keys.mjs";
import { shortcutKey } from "./platform.mjs";

// The whole way of a key: the input layer, noVNC's own keyboard and
// guest-keys.mjs, with a keyboard that sends every event to whatever has the
// focus and repeats the key pressed last (macOS: except letters).
const noop = () => {};
const WINDOWS = "Win32", MAC = "MacIntel", LINUX = "Linux x86_64";
const REPEAT_AFTER = 500, REPEAT_EVERY = 35, STEP = 5;

// Just enough of a browser for noVNC's modules to load.
globalThis.window = Object.assign(new EventTarget(), { innerWidth: 1280, innerHeight: 800 });
globalThis.document = Object.assign(new EventTarget(), {
  documentElement: {}, body: { appendChild: noop, removeChild: noop },
  createElement: () => ({ style: {}, getContext: () => ({}), appendChild: noop }),
});
globalThis.MutationObserver = class { observe() {} disconnect() {} };
const quietly = async (load) => {
  const { log, error } = console;
  Object.assign(console, { log: noop, error: noop });
  try { return await load(); } finally { Object.assign(console, { log, error }); }
};
const { default: Keyboard } = await quietly(() => import("../vendor/novnc/core/input/keyboard.js"));
const { getKeycode, getKeysym } = await import("../vendor/novnc/core/input/util.js");
const source = readFileSync(new URL("./remote-input.js", import.meta.url), "utf8")
  .replace(/^import[\s\S]*?;\n/gm, "")
  .replace("export function installRemoteInput", "function installRemoteInput");

const navigatorBefore = Object.getOwnPropertyDescriptor(globalThis, "navigator");
let dispose = noop;
// One screen at a time: the next one closes the last.
function setup(t, platform) {
  dispose();
  t.mock.timers.enable({ apis: ["setTimeout", "Date"], now: 1_000_000 });
  Object.defineProperty(globalThis, "navigator", { configurable: true, value: { platform, userAgent: "node" } });
  const doc = Object.assign(new EventTarget(), { visibilityState: "visible", hasFocus: () => true });
  const win = Object.assign(new EventTarget(), { innerWidth: 1280, innerHeight: 800 });
  if (platform === WINDOWS) win.chrome = { webview: {} };
  // noVNC listens on these for a window that is left.
  globalThis.window = win;
  globalThis.document = doc;
  const element = () => Object.assign(new EventTarget(), {
    value: "", style: {}, isConnected: true, setAttribute: noop, remove: noop, focus() { doc.activeElement = this; },
  });
  const target = element(), canvas = element(), dialog = element();
  doc.createElement = () => target;
  const container = Object.assign(new EventTarget(), {
    append: noop, querySelector: () => null, contains: value => value === target || value === canvas,
    getBoundingClientRect: () => ({ left: 0, top: 0 }),
  });
  const wire = [], texts = [], pastes = [];
  const keys = guestKeys((sym, code, down) => wire.push([sym, code, down]), globalThis, undefined, platform === WINDOWS);
  let keyboard;
  const transport = {
    events: new EventTarget(), focus: () => target.focus(), sendKey: keys.sendKey,
    runKeyAction: action => Promise.resolve().then(() => action(keys.sendKey)),
    // As RFB.cageSetKeyboardTarget (internal/cage/novnc-patch.py).
    setKeyboardTarget(value) {
      keyboard?.ungrab();
      const current = keyboard = new Keyboard(value || canvas);
      current.onkeyevent = (sym, code, down) => keys.sendKey(sym, code, down);
      current.grab();
      return (code) => {
        const sym = current._keyDownList[code];
        if (sym == null) return undefined;
        current._sendKeyEvent(sym, code, false);
        return sym;
      };
    },
  };
  const install = vm.runInNewContext(source + "\ninstallRemoteInput;", {
    document: doc, window: win, console, crypto, TextEncoder, Date, Promise, Map, Set,
    setTimeout: (...args) => setTimeout(...args), clearTimeout: id => clearTimeout(id),
    getKeycode, getKeysym, shortcutKey, caretPollDelay, caretPollFast, caretFreshFor,
    translate: text => text, pasteNotice: () => noop, handOnScreen: noop,
    nativeAvailable: () => true, native: async () => true,
    readClipboardContent: async () => ({ text: "clipboard" }), hasFiles: () => false, transferFiles: () => [],
  });
  const controller = install(transport, container, {
    mode: () => platform === MAC ? "mac" : "native", isActive: () => true, onStatus: noop, onFallback: noop,
    insertText: async (text) => { texts.push(text); },
    pasteContent: async (content) => { pastes.push((await content).text); },
  });
  dispose = () => {
    dispose = noop;
    controller.dispose();
    keyboard.ungrab();
    t.mock.timers.reset();
    Object.defineProperty(globalThis, "navigator", navigatorBefore);
  };
  t.after(() => dispose());
  target.focus();

  const modifiers = { Shift: false, Control: false, Alt: false, Meta: false };
  let now = 0, last = null;
  // The input layer hears the page first, then noVNC the element in focus.
  const send = (type, key, code, extra) => {
    const event = new Event(type, { cancelable: true });
    let stopped = false;
    for (const name of ["stopPropagation", "stopImmediatePropagation"]) {
      const stop = event[name].bind(event);
      event[name] = () => { stopped = true; stop(); };
    }
    Object.assign(event, {
      key, code, repeat: false, isComposing: false, keyCode: 0,
      location: code.endsWith("Left") && code !== "ArrowLeft" ? 1 : code.endsWith("Right") && code !== "ArrowRight" ? 2 : 0,
      shiftKey: modifiers.Shift, ctrlKey: modifiers.Control, altKey: modifiers.Alt, metaKey: modifiers.Meta,
      getModifierState: () => false, ...extra,
    });
    Object.defineProperty(event, "timeStamp", { value: 1000 + now });
    doc.dispatchEvent(event);
    if (!stopped) doc.activeElement.dispatchEvent(event);
    return event;
  };
  const f = {
    doc, win, target, canvas, dialog, wire, texts, pastes,
    down(key, code, extra) {
      if (key in modifiers) modifiers[key] = true;
      last = platform === MAC && code.startsWith("Key") ? null : { key, code, extra, next: now + REPEAT_AFTER };
      return send("keydown", key, code, extra);
    },
    up(key, code, extra) {
      if (key in modifiers) modifiers[key] = false;
      if (last?.code === code) last = null;
      return send("keyup", key, code, extra);
    },
    // The release goes to the system or another program, never to the page.
    loseRelease(key, code) {
      if (key in modifiers) modifiers[key] = false;
      if (last?.code === code) last = null;
    },
    // stalled: the computer is too busy to hand over the key's repeats.
    async wait(ms, { stalled = false } = {}) {
      for (const end = now + ms; now < end;) {
        now += STEP;
        t.mock.timers.tick(STEP);
        await Promise.resolve();
        if (stalled || !last || now < last.next) continue;
        last.next = now + REPEAT_EVERY;
        send("keydown", last.key, last.code, { ...last.extra, repeat: true });
      }
      for (let turn = 0; turn < 8; turn++) await Promise.resolve();
    },
    presses: code => wire.filter(([, sent, down]) => sent === code && down).length,
    // Keys the guest still holds.
    held() {
      const down = new Map();
      for (const [, code, pressed] of wire) down.set(code, pressed);
      return [...down].filter(([, pressed]) => pressed).map(([code]) => code);
    },
  };
  return f;
}

for (const platform of [WINDOWS, MAC, LINUX]) {
  test(`${platform}: a key whose release goes to a dialog that just opened is typed once and released`, async (t) => {
    for (const [key, code] of [["z", "KeyZ"], ["Backspace", "Backspace"]]) {
      const f = setup(t, platform);
      f.down(key, code);
      await f.wait(40);
      f.dialog.focus();
      await f.wait(50);
      f.up(key, code);
      await f.wait(5000);
      assert.equal(f.presses(code), 1, code);
      assert.deepEqual(f.held(), [], code);
    }
  });

  test(`${platform}: a modifier whose release goes to a dialog does not stay held`, async (t) => {
    const f = setup(t, platform);
    f.down("Control", "ControlLeft");
    await f.wait(200);
    f.dialog.focus();
    f.up("Control", "ControlLeft");
    await f.wait(500);
    assert.deepEqual(f.held(), []);
  });

  test(`${platform}: Shift+Enter with Shift let go first is one line break`, async (t) => {
    const f = setup(t, platform);
    f.down("Shift", "ShiftLeft");
    await f.wait(60);
    f.down("Enter", "Enter");
    await f.wait(40);
    f.up("Shift", "ShiftLeft");
    await f.wait(900);
    f.up("Enter", "Enter");
    await f.wait(3000);
    assert.equal(f.presses("Enter"), 1);
    assert.deepEqual(f.held(), []);
    // The next Enter, without Shift, is an ordinary one.
    f.down("Enter", "Enter");
    await f.wait(40);
    f.up("Enter", "Enter");
    assert.equal(f.presses("Enter"), 2);
    assert.deepEqual(f.held(), []);
  });

  test(`${platform}: a lost Shift release ends with the next key`, async (t) => {
    for (const code of ["ShiftLeft", "ShiftRight"]) {
      const f = setup(t, platform);
      const sym = code === "ShiftLeft" ? 0xffe1 : 0xffe2;
      f.down("Shift", code);
      await f.wait(60);
      f.loseRelease("Shift", code);
      f.down("a", "KeyA");
      f.up("a", "KeyA");
      f.down("b", "KeyB");
      f.up("b", "KeyB");
      assert.deepEqual(f.wire, [
        [sym, code, true], [sym, code, false],
        [0x61, "KeyA", true], [0x61, "KeyA", false], [0x62, "KeyB", true], [0x62, "KeyB", false],
      ]);
    }
  });

  test(`${platform}: Shift stays down for as long as it is held`, async (t) => {
    const f = setup(t, platform);
    f.down("Shift", "ShiftLeft");
    await f.wait(700);
    for (const [key, code] of [["ArrowLeft", "ArrowLeft"], ["A", "KeyA"], ["Tab", "Tab"]]) {
      f.down(key, code);
      await f.wait(40);
      f.up(key, code);
    }
    assert.deepEqual(f.held(), ["ShiftLeft"]);
    assert.ok(!f.wire.some(([, code, down]) => code === "ShiftLeft" && !down));
    f.up("Shift", "ShiftLeft");
    assert.deepEqual(f.held(), []);
  });
}

for (const platform of [WINDOWS, LINUX]) {
  test(`${platform}: Ctrl+V with Ctrl let go first pastes once and types no v`, async (t) => {
    const f = setup(t, platform);
    f.down("Control", "ControlLeft");
    await f.wait(150);
    f.down("v", "KeyV");
    await f.wait(80);
    f.up("Control", "ControlLeft");
    await f.wait(900);
    f.up("v", "KeyV");
    await f.wait(3000);
    assert.deepEqual(f.pastes, ["clipboard"]);
    assert.equal(f.presses("KeyV"), 0);
    assert.deepEqual(f.held(), []);
    // The key itself types as before.
    f.down("v", "KeyV");
    await f.wait(40);
    f.up("v", "KeyV");
    assert.equal(f.presses("KeyV"), 1);
    assert.deepEqual(f.held(), []);
  });
}

test("macOS: a v typed after Command+V is released, though Command took the release of the first", async (t) => {
  const f = setup(t, MAC);
  f.down("Meta", "MetaLeft");
  await f.wait(30);
  f.down("v", "KeyV");
  await f.wait(70);
  f.up("Meta", "MetaLeft");
  await f.wait(500);
  assert.equal(f.presses("KeyV"), 0);
  f.down("v", "KeyV");
  await f.wait(80);
  f.up("v", "KeyV");
  await f.wait(3000);
  assert.equal(f.presses("KeyV"), 1);
  assert.deepEqual(f.held(), []);
});

test("Windows: a release that arrives three seconds late adds no letters", async (t) => {
  const f = setup(t, WINDOWS);
  f.down("z", "KeyZ");
  await f.wait(3000, { stalled: true });
  f.up("z", "KeyZ");
  await f.wait(1000);
  assert.equal(f.presses("KeyZ"), 1);
  assert.deepEqual(f.held(), []);
});

test("a key that is really held keeps repeating, and stops with its release", async (t) => {
  // Windows repeats at its own pace: 500 ms, then every 35 ms, 29 more by
  // 1.5 s. Elsewhere it is the guest display's own: 660 ms, then every 40 ms.
  for (const [platform, repeats] of [[WINDOWS, 29], [MAC, 22], [LINUX, 22]]) {
    for (const [key, code] of [["Backspace", "Backspace"], ["ArrowLeft", "ArrowLeft"], ["x", "KeyX"]]) {
      const f = setup(t, platform);
      f.down(key, code);
      await f.wait(1500);
      f.up(key, code);
      const presses = f.presses(code);
      assert.equal(presses, 1 + repeats, `${platform} ${code}`);
      await f.wait(2000);
      assert.equal(f.presses(code), presses, `${platform} ${code}`);
      assert.deepEqual(f.held(), [], `${platform} ${code}`);
    }
  }
});

test("Windows: AltGr text types its symbol, and none when AltGr is let go first", async (t) => {
  const f = setup(t, WINDOWS);
  const altGr = () => { f.down("Control", "ControlLeft"); f.down("AltGraph", "AltRight", { altKey: true }); };
  const symbol = { ctrlKey: true, altKey: true, getModifierState: name => name === "AltGraph" };
  altGr();
  f.down("@", "KeyQ", symbol);
  await f.wait(60);
  f.up("AltGraph", "AltRight");
  f.up("Control", "ControlLeft");
  // Q is still down: the system goes on repeating the plain letter.
  for (let count = 0; count < 5; count++) f.down("q", "KeyQ", { repeat: true });
  f.up("q", "KeyQ");
  await f.wait(1000);
  assert.deepEqual(f.texts, ["@"]);
  assert.equal(f.presses("KeyQ"), 0);
  assert.deepEqual(f.held(), []);
  f.down("q", "KeyQ");
  f.up("q", "KeyQ");
  assert.equal(f.presses("KeyQ"), 1);
});

test("keys of a host composition stay with the input method", async (t) => {
  for (const platform of [WINDOWS, MAC, LINUX]) {
    const f = setup(t, platform);
    const input = (type, properties) => f.target.dispatchEvent(Object.assign(new Event(type), properties));
    const composing = { key: "Process", keyCode: 229, isComposing: true };
    // Shift, still held from the letter before, belongs to the user: the keys
    // of the composition say so and leave it alone.
    f.down("Shift", "ShiftLeft");
    f.down("n", "KeyN", composing);
    input("compositionstart");
    f.target.value = "N";
    input("input", { data: "N", inputType: "insertCompositionText", isComposing: true });
    f.up("n", "KeyN", composing);
    f.down("i", "KeyI", composing);
    await f.wait(700);
    f.up("i", "KeyI", composing);
    assert.deepEqual(f.wire.filter(([, code]) => code !== "ShiftLeft"), [], platform);
    assert.deepEqual(f.held(), ["ShiftLeft"], platform);
    f.up("Shift", "ShiftLeft");
    f.down("Enter", "Enter", composing);
    f.up("Enter", "Enter", { isComposing: true });
    input("compositionend", { data: "你" });
    await f.wait(50);
    assert.deepEqual(f.texts, ["你"], platform);
    assert.equal(f.presses("Enter"), 0, platform);
    assert.deepEqual(f.held(), [], platform);
    f.down("Enter", "Enter");
    f.up("Enter", "Enter");
    assert.equal(f.presses("Enter"), 1, platform);
  }
});

test("text sent without a physical key is never taken for a repeat", async (t) => {
  const f = setup(t, WINDOWS);
  // An input method or a remote control program types one character after the
  // other through the same virtual key, without a release between them.
  for (const [index, key] of [..."中文ab"].entries()) f.down(key, "", { repeat: index > 0 });
  await f.wait(20);
  assert.deepEqual(f.texts, ["中文"]);
  assert.deepEqual(f.wire.filter(([, , down]) => down).map(([sym]) => sym), [0x61, 0x62]);
});
