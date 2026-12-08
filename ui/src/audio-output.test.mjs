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
  ws.onmessage({ data: JSON.stringify({ demand: false }) });
  await flush();
  return ws;
}

test("silent guest suspends the host audio device and does not play PCM", async () => {
  const h = createHarness();
  try {
    h.output.setActive(true);
    await flush();
    await flush();
    assert.equal(h.sockets.length, 1, "the watcher socket stays up so playback can start later");
    const ws = h.sockets[0];
    ws.onmessage({ data: JSON.stringify({ format: "s16le", sample_rate: 48000, channels: 2 }) });
    ws.onmessage({ data: JSON.stringify({ demand: false }) });
    await flush();
    assert.equal(h.context.state, "suspended");
    assert.ok(h.context.suspends >= 1);
    assert.equal(h.states.at(-1), "idle");
    const frame = new ArrayBuffer(8);
    ws.onmessage({ data: frame });
    assert.equal(h.posted.includes(frame), false, "PCM must not reach the worklet while the guest is silent");
    assert.equal(ws.closed, false);
  } finally {
    h.output.close();
  }
});

test("guest playback resumes the host audio device and forwards PCM", async () => {
  const h = createHarness();
  try {
    h.output.setActive(true);
    await flush();
    await flush();
    const ws = h.sockets[0];
    ws.onmessage({ data: JSON.stringify({ format: "s16le", sample_rate: 48000, channels: 2 }) });
    ws.onmessage({ data: JSON.stringify({ demand: false }) });
    await flush();
    const suspends = h.context.suspends;
    ws.onmessage({ data: JSON.stringify({ demand: true }) });
    await flush();
    assert.equal(h.context.state, "running");
    const frame = new ArrayBuffer(8);
    ws.onmessage({ data: frame });
    assert.equal(h.posted.at(-1), frame);
    assert.equal(h.states.at(-1), "playing");
    ws.onmessage({ data: JSON.stringify({ demand: false }) });
    await flush();
    assert.ok(h.context.suspends > suspends);
    assert.equal(h.context.state, "suspended");
    assert.equal(h.states.at(-1), "idle");
    assert.equal(ws.closed, false);
  } finally {
    h.output.close();
  }
});

test("keys and clicks while idle neither wake the device nor open another stream", async () => {
  const h = createHarness();
  try {
    await connected(h);
    const { resumes, suspends } = h.context;
    for (let i = 0; i < 5; i++) h.output.activate();
    await flush();
    assert.equal(h.context.resumes, resumes, "typing must not resume a device that has nothing to play");
    assert.equal(h.context.suspends, suspends);
    assert.equal(h.sockets.length, 1);
    assert.equal(h.calls.api, 1);
  } finally {
    h.output.close();
  }
});

test("a dropped stream releases the device, backs off, and stops after the last attempt (#1613)", async () => {
  const h = createHarness();
  try {
    const ws = await connected(h);
    ws.onmessage({ data: JSON.stringify({ demand: true }) });
    await flush();
    assert.equal(h.context.state, "running");
    ws.close();
    await flush();
    assert.equal(h.context.state, "suspended", "no stream, so nothing may keep the device running");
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

test("asks for demand messages and plays PCM from a server that never sends them", async () => {
  const h = createHarness();
  try {
    h.output.setActive(true);
    await flush();
    await flush();
    const ws = h.sockets[0];
    assert.match(ws.url, /\/audio\?demand=1$/);
    ws.onmessage({ data: JSON.stringify({ format: "s16le", sample_rate: 48000, channels: 2 }) });
    await flush();
    const frame = new ArrayBuffer(8);
    ws.onmessage({ data: frame });
    await flush();
    assert.equal(h.posted.includes(frame), true, "an older server's PCM must still play");
    assert.equal(h.context.state, "running");
    assert.equal(ws.closed, false);
  } finally {
    h.output.close();
  }
});
