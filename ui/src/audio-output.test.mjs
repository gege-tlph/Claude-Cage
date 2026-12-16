import assert from "node:assert/strict";
import test from "node:test";
import { AudioOutput, maxAudioFailures, silenceSuspendMs } from "./audio-output-controller.mjs";
import { audioRetryDelay } from "./audio-retry.mjs";
import { PCMQueue } from "./audio-worklet.js";

const flush = () => new Promise(resolve => setImmediate(resolve));
const format = { format: "s16le", sample_rate: 48000, channels: 2 };

function harness(t) {
  const h = { now: 0, requests: 0, wakeups: 0, error: "", timers: new Map(), sockets: [] };
  h.player = new AudioOutput(state => { h.state = state; }, error => { h.error = error; }, {
    now: () => h.now,
    setTimeout(fn, delay) { h.timers.set(fn, delay); return fn; },
    clearTimeout(fn) { h.timers.delete(fn); },
    async api() {
      h.requests++;
      if (h.offline) throw new Error("unavailable");
      return format;
    },
    socketURL: path => path,
    workletURL: "/assets/audio-worklet.js",
    WebSocket: class {
      constructor(url) { this.url = url; h.sockets.push(this); }
      close() { this.onclose?.(); }
      header() { this.onmessage({ data: JSON.stringify(format) }); }
      send(data = new ArrayBuffer(3840)) { this.onmessage({ data }); }
    },
    AudioContext: class {
      audioWorklet = { addModule: async () => {} };
      createGain() { return { gain: {}, connect() {}, disconnect() {} }; }
      async resume() { h.wakeups++; this.state = h.device = "running"; this.onstatechange(); }
      async suspend() { this.state = h.device = "suspended"; this.onstatechange(); }
      async close() { h.device = "closed"; }
    },
    AudioWorkletNode: class {
      port = { postMessage(data) {
        if (data === "reset") h.queue = new PCMQueue();
        else h.queue.push(data);
      } };
      connect(node) { h.queue = new PCMQueue(); return node; }
      disconnect() {}
    },
  });
  h.retry = async delay => {
    assert.deepEqual([...h.timers.values()], [delay]);
    const [fn] = h.timers.keys();
    h.timers.delete(fn);
    h.now += delay;
    fn();
    await flush();
  };
  t.after(() => h.player.close());
  return h;
}

function tone() {
  const data = new ArrayBuffer(3840);
  new Int16Array(data)[0] = 1;
  return data;
}

test("PCM plays as it arrives, and the stream asks for compact silence", async t => {
  const h = harness(t);
  h.player.setActive(true);
  await flush();
  const [socket] = h.sockets;
  assert.equal(socket.url, "/audio?silence=compact");
  socket.header();
  socket.send(tone());
  assert.equal(h.state, "playing");
  assert.equal(h.device, "running");
  const left = new Float32Array(2880);
  h.queue.push(new ArrayBuffer(7680));
  h.queue.render(left, new Float32Array(2880), 48000);
  assert.equal(left[0], 1 / 32768);
});

test("gestures cannot bypass output backoff, and audio stops retrying after the last attempt (#1613)", async t => {
  const h = harness(t);
  h.offline = true;
  h.player.setActive(true);
  await flush();
  assert.equal(h.error, "unavailable");
  for (let failures = 1; failures < maxAudioFailures; failures++) {
    const before = h.requests;
    for (let i = 0; i < 30; i++) { h.player.activate(); await flush(); }
    assert.equal(h.requests, before);
    assert.equal(h.device, "suspended");
    await h.retry(audioRetryDelay(failures - 1));
    assert.equal(h.requests, before + 1);
  }
  assert.equal(h.timers.size, 0, "after the last attempt nothing retries by itself");
  assert.equal(h.state, "disconnected");
  assert.equal(h.error, "unavailable", "giving up keeps the last attempt's own reason");
  const requests = h.requests;
  for (let i = 0; i < 30; i++) { h.player.activate(); h.player.setVisible(true); await flush(); }
  assert.equal(h.requests, requests, "a key or a shown window does not revive audio that gave up");
  assert.equal(h.device, "suspended");
  assert.equal(h.wakeups, 1);
  h.player.setActive(false);
  assert.equal(h.error, "");
  h.offline = false;
  h.player.setActive(true);
  await flush();
  assert.equal(h.requests, requests + 1, "turning audio on again tries again");
});

test("hidden windows defer recovery and mute cancels it", async t => {
  const h = harness(t);
  h.offline = true;
  h.player.setActive(true);
  await flush();
  const before = h.requests;
  h.player.setVisible(false);
  await h.retry(audioRetryDelay(0));
  assert.equal(h.requests, before);
  assert.equal(h.timers.size, 0);
  h.player.setVisible(true);
  await flush();
  assert.equal(h.requests, before + 1);
  assert.equal(h.wakeups, 1, "a reconnect attempt does not wake the device");
  assert.deepEqual([...h.timers.values()], [audioRetryDelay(1)]);
  h.player.setActive(false);
  assert.equal(h.timers.size, 0);
});

test("an audio header alone cannot defeat backoff, a stable stream can recover", async t => {
  const h = harness(t);
  h.player.setActive(true);
  await flush();
  for (const delay of [2500, 5000]) {
    const socket = h.sockets.at(-1);
    socket.header();
    socket.close();
    await h.retry(delay);
  }
  const socket = h.sockets.at(-1);
  socket.header();
  socket.send(tone());
  assert.equal(h.device, "running");
  h.now += 10000;
  socket.close();
  assert.equal(h.device, "suspended", "a dropped stream releases the device");
  assert.equal(h.state, "disconnected");
  await h.retry(2500);
  assert.equal(h.sockets.length, 4);
});

test("keys and clicks during silence neither wake the device nor open another stream", async t => {
  const h = harness(t);
  h.player.setActive(true);
  await flush();
  const [socket] = h.sockets;
  socket.header();
  socket.send();
  h.now += silenceSuspendMs - 20;
  socket.send();
  assert.equal(h.device, "running", "a pause shorter than a second keeps the device running");
  h.now += 20;
  socket.send();
  assert.equal(h.device, "suspended");
  assert.equal(h.state, "idle");
  for (let i = 0; i < 5; i++) h.player.activate();
  await flush();
  assert.equal(h.wakeups, 1);
  assert.equal(h.device, "suspended");
  assert.equal(h.sockets.length, 1);
  assert.equal(h.requests, 1);
});

test("background silence sleeps the device but preserves a one-sample notification and short gaps", async t => {
  const h = harness(t);
  h.player.setActive(true);
  await flush();
  const [socket] = h.sockets;
  socket.header();
  h.player.setVisible(false);
  socket.send();
  h.now += 1000;
  socket.send();
  assert.equal(h.device, "suspended");
  h.player.setVisible(true);
  h.player.activate();
  await flush();
  assert.equal(h.wakeups, 1);
  h.player.setVisible(false);
  socket.send(tone());
  socket.send();
  socket.send(tone());
  assert.equal(h.device, "running");
  assert.equal(h.requests, 1);
  const left = new Float32Array(2880);
  // The worklet queue must play both impulses exactly 40 ms apart.
  h.queue.render(left, new Float32Array(2880), 48000);
  assert.deepEqual([...left.keys()].filter(i => left[i] !== 0).map(i => [i, left[i]]), [[0, 1 / 32768], [1920, 1 / 32768]]);
});

test("a stream that closes by itself gives up with the general sentence, a cleared reason stays cleared", async t => {
  const h = harness(t);
  h.offline = true;
  h.player.setActive(true);
  await flush();
  assert.equal(h.error, "unavailable");
  h.offline = false;
  for (let failures = 1; failures < maxAudioFailures; failures++) {
    await h.retry(audioRetryDelay(failures - 1));
    assert.equal(h.error, "", "a reachable server clears the earlier reason");
    h.sockets.at(-1).close();
  }
  assert.equal(h.timers.size, 0);
  assert.equal(h.error, "声音连接未能建立");
});
