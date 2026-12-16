import assert from "node:assert/strict";
import test from "node:test";
import { AudioOutput, audioRetryDelay, maxAudioFailures } from "./audio-output-controller.mjs";

const flush = () => new Promise(resolve => setImmediate(resolve));

function createHarness({ api = async () => ({ format: "s16le", sample_rate: 48000, channels: 2 }) } = {}) {
  const sockets = [];
  const posted = [];
  const timers = [];
  const calls = { api: 0 };
  let context = null;

  class FakeWebSocket {
    constructor(url) {
      this.url = url;
      this.readyState = 1;
      this.binaryType = "";
      this.closed = false;
      sockets.push(this);
    }
    close() {
      if (this.closed) return;
      this.closed = true;
      this.readyState = 3;
      this.onclose?.();
    }
  }

  class FakeAudioContext {
    constructor() {
      this.state = "suspended";
      this.resumes = 0;
      this.suspends = 0;
      this.destination = {};
      this.audioWorklet = { addModule: async () => {} };
      context = this;
    }
    resume() {
      this.resumes++;
      this.state = "running";
      this.onstatechange?.();
      return Promise.resolve();
    }
    suspend() {
      this.suspends++;
      this.state = "suspended";
      this.onstatechange?.();
      return Promise.resolve();
    }
    createGain() {
      return { gain: { value: 1 }, connect() { return this; }, disconnect() {} };
    }
    close() { this.state = "closed"; return Promise.resolve(); }
  }

  class FakeAudioWorkletNode {
    constructor() {
      this.port = { postMessage(data) { posted.push(data); } };
    }
    connect() { return { connect() {} }; }
    disconnect() {}
  }

  const states = [];
  const output = new AudioOutput(
    state => states.push(state),
    () => {},
    {
      api: async path => { calls.api++; return api(path); },
      socketURL: path => "ws://localhost:17777/api" + path,
      workletURL: "/assets/audio-worklet.js",
      WebSocket: FakeWebSocket,
      AudioContext: FakeAudioContext,
      AudioWorkletNode: FakeAudioWorkletNode,
      setTimeout: (callback, delay) => { const timer = { callback, delay, cleared: false }; timers.push(timer); return timer; },
      clearTimeout: timer => { if (timer) timer.cleared = true; },
    },
  );
  return {
    output, states, sockets, posted, timers, calls,
    get context() { return context; },
  };
}

async function connected(h) {
  h.output.setActive(true);
  await flush();
  await flush();
  const ws = h.sockets.at(-1);
  ws.onmessage({ data: JSON.stringify({ format: "s16le", sample_rate: 48000, channels: 2 }) });
  await flush();
  return ws;
}

test("PCM from /audio plays as it arrives", async () => {
  const h = createHarness();
  try {
    const ws = await connected(h);
    assert.match(ws.url, /\/audio$/);
    assert.equal(h.context.state, "running");
    const frame = new ArrayBuffer(8);
    ws.onmessage({ data: frame });
    assert.equal(h.posted.at(-1), frame);
    assert.equal(h.states.at(-1), "playing");
    assert.equal(ws.closed, false);
  } finally {
    h.output.close();
  }
});

test("keys and clicks while connected do not open another stream", async () => {
  const h = createHarness();
  try {
    await connected(h);
    for (let i = 0; i < 5; i++) h.output.activate();
    await flush();
    assert.equal(h.sockets.length, 1);
    assert.equal(h.calls.api, 1);
  } finally {
    h.output.close();
  }
});

test("a dropped stream backs off and stops after the last attempt (#1613)", async () => {
  const h = createHarness();
  try {
    const ws = await connected(h);
    ws.close();
    await flush();
    assert.equal(h.states.at(-1), "disconnected");
    assert.equal(h.timers.at(-1).delay, audioRetryDelay(1));
    // A key during the wait does not reconnect early.
    h.output.activate();
    await flush();
    assert.equal(h.sockets.length, 1);
    for (let attempt = 2; attempt <= maxAudioFailures; attempt++) {
      h.timers.at(-1).callback();
      await flush();
      await flush();
      h.sockets.at(-1).close();
      await flush();
      if (attempt < maxAudioFailures) assert.equal(h.timers.at(-1).delay, audioRetryDelay(attempt));
    }
    const timers = h.timers.length;
    const sockets = h.sockets.length;
    h.output.activate();
    await flush();
    assert.equal(h.timers.length, timers, "after the last attempt nothing retries by itself");
    assert.equal(h.sockets.length, sockets, "a key does not revive a stream that gave up");
    h.output.setActive(false);
    h.output.setActive(true);
    await flush();
    await flush();
    assert.equal(h.sockets.length, sockets + 1, "turning audio on again tries again");
  } finally {
    h.output.close();
  }
});

test("a confirmed stream clears earlier failures", async () => {
  let fail = true;
  const h = createHarness({ api: async () => {
    if (fail) throw new Error("请先启动并更新环境");
    return { format: "s16le", sample_rate: 48000, channels: 2 };
  } });
  try {
    h.output.setActive(true);
    await flush();
    await flush();
    assert.equal(h.output.failures, 1);
    fail = false;
    h.timers.at(-1).callback();
    await flush();
    await flush();
    h.sockets.at(-1).onmessage({ data: JSON.stringify({ format: "s16le", sample_rate: 48000, channels: 2 }) });
    assert.equal(h.output.failures, 0);
  } finally {
    h.output.close();
  }
});
