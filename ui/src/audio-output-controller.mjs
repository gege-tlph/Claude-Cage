import { audioRetryDelay, stableConnectionMs } from "./audio-retry.mjs";

// Connection attempts in a row before audio stops retrying by itself, until
// audio is turned on again (#1613).
export const maxAudioFailures = 4;
// The stream carries the guest's silence as well. After this long of all-zero
// PCM the host device is suspended until the next packet with sound.
export const silenceSuspendMs = 1000;

function silentPacket(data) {
  const bytes = new Uint8Array(data);
  for (let i = 0; i < bytes.length; i++) if (bytes[i] !== 0) return false;
  return true;
}

export class AudioOutput {
  constructor(onState, onError = () => {}, deps = {}) {
    this.onState = onState;
    this.onError = onError;
    this.deps = {
      api: deps.api,
      socketURL: deps.socketURL,
      workletURL: deps.workletURL,
      WebSocket: deps.WebSocket ?? globalThis.WebSocket,
      AudioContext: deps.AudioContext ?? globalThis.AudioContext,
      AudioWorkletNode: deps.AudioWorkletNode ?? globalThis.AudioWorkletNode,
      now: deps.now ?? (() => performance.now()),
      setTimeout: deps.setTimeout ?? ((callback, delay) => setTimeout(callback, delay)),
      clearTimeout: deps.clearTimeout ?? (timer => clearTimeout(timer)),
    };
    this.active = false;
    this.visible = true;
    // The device is suspended for silence or while a reconnect waits. It has
    // run once by then, so the next sound resumes it without a gesture.
    this.sleeping = false;
    this.volume = 1;
    this.generation = 0;
    this.failures = 0;
    this.context = null;
    this.node = null;
    this.gain = null;
    this.socket = null;
    this.opening = false;
    this.disposed = false;
    this.retry = null;
    this.preparing = null;
  }
  setVisible(visible) {
    // A working stream keeps playing in a hidden window; only new attempts wait.
    this.visible = visible;
    if (visible) this.activate();
  }
  setActive(active) {
    if (this.active === active) return;
    this.active = active;
    this.failures = 0;
    if (active) this.activate();
    else {
      this.disconnect();
      this.sleeping = false;
      this.context?.suspend().catch(() => {});
      this.onState("idle");
      this.onError("");
    }
  }
  setVolume(value) {
    this.volume = value;
    if (this.gain) this.gain.gain.value = value;
  }
  // Called for every key and click in the window. It does not cut a retry's
  // wait short or revive audio that gave up (#1613), and it does not wake a
  // device that is suspended for silence.
  activate() {
    if (this.disposed || !this.active || !this.visible || this.retry || this.failures >= maxAudioFailures) return;
    if (this.sleeping || this.context?.state === "running") {
      this.connect();
      return;
    }
    try {
      if (!this.context) {
        const Context = this.deps.AudioContext;
        this.context = new Context({ latencyHint: "interactive" });
        this.context.onstatechange = () => {
          if (this.disposed || !this.active || this.sleeping || this.retry) return;
          if (this.context.state === "running") this.connect();
          else { this.disconnect(); this.onState("blocked"); }
        };
      }
      // Call resume directly from the pointer/key handler, before awaiting any
      // API request, so the WebView keeps the user gesture.
      const resume = this.context.resume();
      if (this.context.state !== "running") this.onState("blocked");
      void resume.then(() => {
        if (this.context.state === "running") this.connect();
      }).catch(() => this.onState("blocked"));
    } catch { this.onState("unsupported"); }
  }
  disconnect() {
    this.generation++;
    this.deps.clearTimeout(this.retry);
    this.retry = null;
    this.opening = false;
    const socket = this.socket;
    this.socket = null;
    if (socket) { socket.onclose = null; socket.close(); }
    this.node?.port.postMessage("reset");
  }
  async prepare() {
    if (!this.preparing) {
      this.preparing = this.context.audioWorklet.addModule(this.deps.workletURL).then(() => {
        if (this.disposed) return;
        const Node = this.deps.AudioWorkletNode;
        this.node = new Node(this.context, "cage-audio", { numberOfInputs: 0, numberOfOutputs: 1, outputChannelCount: [2] });
        this.gain = this.context.createGain();
        this.gain.gain.value = this.volume;
        this.node.connect(this.gain).connect(this.context.destination);
      }).catch(error => { this.preparing = null; throw error; });
    }
    return this.preparing;
  }
  async connect() {
    if (!this.active || this.disposed || !this.visible || this.retry || this.socket || this.opening) return;
    if (this.failures >= maxAudioFailures) return;
    if (!this.sleeping && this.context?.state !== "running") return;
    this.opening = true;
    const generation = this.generation;
    const live = () => this.active && !this.disposed && generation === this.generation;
    this.onState("connecting");
    const reconnect = () => {
      if (!live()) return;
      this.disconnect();
      // Without a stream nothing may keep the device running.
      this.sleep();
      const delay = audioRetryDelay(this.failures++);
      this.onState("disconnected");
      if (this.failures >= maxAudioFailures) {
        // The last attempt's own reason stays; a socket that just closed has none.
        this.onError(this.lastReason || "声音连接未能建立");
        return;
      }
      this.retry = this.deps.setTimeout(() => {
        this.retry = null;
        this.activate();
      }, delay);
    };
    try {
      await this.prepare();
      if (!live()) return;
      const format = await this.deps.api("/audio");
      if (!live()) return;
      if (format.format !== "s16le" || format.sample_rate !== 48000 || format.channels !== 2) throw new Error("声音格式不兼容");
      this.lastReason = "";
      this.onError("");
      const socket = new this.deps.WebSocket(this.deps.socketURL("/audio?silence=compact"));
      socket.binaryType = "arraybuffer";
      this.socket = socket;
      const opened = this.deps.now();
      let confirmed = false;
      let silentSince = null;
      socket.onmessage = ({ data }) => {
        if (!live()) return;
        if (typeof data === "string") {
          try {
            const header = JSON.parse(data);
            confirmed = header.format === "s16le" && header.sample_rate === 48000 && header.channels === 2;
          } catch { confirmed = false; }
          if (!confirmed) socket.close();
          else if (this.sleeping) this.onState("idle");
          return;
        }
        if (!confirmed) return;
        // Only all-zero PCM is silence. A shorter gap stays in the playback
        // queue so sounds keep their spacing. A suspended device keeps the
        // stream open, and the packet that wakes it is queued, not dropped.
        if (silentPacket(data)) {
          if (this.sleeping) return;
          silentSince ??= this.deps.now();
          if (this.deps.now() - silentSince >= silenceSuspendMs) {
            this.node.port.postMessage("reset");
            this.sleep();
            this.onState("idle");
            return;
          }
        } else {
          silentSince = null;
          if (this.sleeping) {
            this.sleeping = false;
            this.context.resume().catch(() => { if (live()) this.onState("blocked"); });
          }
        }
        this.onState("playing");
        this.node.port.postMessage(data, [data]);
      };
      socket.onclose = () => {
        // A header followed by a quick close is still a failed attempt; only
        // a stream that stayed up clears the count.
        if (confirmed && this.deps.now() - opened >= stableConnectionMs) this.failures = 0;
        reconnect();
      };
      socket.onerror = () => socket.close();
      this.opening = false;
    } catch (error) {
      this.lastReason = error.message || "";
      if (live()) this.onError(error.message || "声音连接未能建立，请重试");
      reconnect();
    }
  }
  sleep() {
    if (this.sleeping) return;
    this.sleeping = true;
    this.context?.suspend().catch(() => {});
  }
  close() {
    this.disposed = true;
    this.disconnect();
    this.node?.disconnect();
    this.gain?.disconnect();
    this.context?.close().catch(() => {});
  }
}
