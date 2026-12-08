// Host playback follows guest demand (open PR #1644). While nothing in the
// environment is playing, the AudioContext stays suspended so the host audio
// device is not kept running for silence, and the socket only carries the
// guest's blocked Pulse subscription.

// Connection attempts in a row before audio stops retrying by itself, until
// audio is turned on again (#1613).
export const maxAudioFailures = 4;
export const audioRetryDelay = failures => Math.min(2500 * 2 ** (failures - 1), 20000);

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
      setTimeout: deps.setTimeout ?? ((callback, delay) => setTimeout(callback, delay)),
      clearTimeout: deps.clearTimeout ?? (timer => clearTimeout(timer)),
    };
    this.active = false;
    this.demand = false;
    // A resume has succeeded once in this window: later playback can resume
    // the device without a gesture, and an idle one needs no device at all.
    this.unlocked = false;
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
    this.finishing = false;
  }
  setActive(active) {
    if (this.active === active) return;
    this.active = active;
    if (active) {
      this.failures = 0;
      this.activate();
    } else {
      this.demand = false;
      this.disconnect();
      this.suspendPlayback();
      this.onError("");
    }
  }
  setVolume(value) {
    this.volume = value;
    if (this.gain) this.gain.gain.value = value;
  }
  // Called for every key and click in the window.
  activate() {
    if (this.disposed || !this.active) return;
    try {
      this.ensureContext();
      if (this.unlocked && !this.demand) {
        // Nothing plays: the device stays suspended, and a key or click does
        // not cut a retry's wait short or revive one that gave up (#1613).
        if (!this.retry) this.connect();
        return;
      }
      // Call resume directly from the pointer/key handler, before awaiting any
      // API request, so the WebView keeps the user gesture.
      const resume = this.context.resume();
      if (this.context.state === "running") this.finishUnlock();
      else this.onState(this.demand ? "blocked" : "idle");
      void resume.then(() => {
        if (this.disposed || !this.active) return;
        if (this.context.state === "running") this.finishUnlock();
        else if (this.demand) this.onState("blocked");
      }).catch(() => this.onState(this.demand ? "blocked" : "idle"));
    } catch { this.onState("unsupported"); }
  }
  // A successful resume unlocks later playback. Silence must not leave the
  // device running, but the watcher still has to be connected so the next
  // real playback can start capture. No resume means no guest process.
  finishUnlock() {
    if (this.finishing) return;
    this.finishing = true;
    try {
      this.unlocked = true;
      if (!this.retry) this.connect();
      if (!this.demand) this.suspendPlayback();
    } finally {
      this.finishing = false;
    }
  }
  ensureContext() {
    if (this.context) return;
    const Context = this.deps.AudioContext;
    this.context = new Context({ latencyHint: "interactive" });
    this.context.onstatechange = () => {
      if (this.disposed || !this.active) return;
      if (this.context.state === "running") this.finishUnlock();
      else this.onState(this.demand ? "blocked" : "idle");
    };
  }
  applyDemand(demand) {
    this.demand = Boolean(demand);
    if (this.disposed || !this.active) return;
    if (!this.demand) {
      this.suspendPlayback();
      return;
    }
    try {
      this.ensureContext();
      void this.context.resume().then(() => {
        if (!this.demand || this.disposed || !this.active) return;
        this.onState(this.context.state === "running" ? "playing" : "blocked");
      }).catch(() => { if (this.demand) this.onState("blocked"); });
    } catch { this.onState("unsupported"); }
  }
  suspendPlayback() {
    this.node?.port.postMessage("reset");
    const pending = this.context?.suspend();
    this.onState("idle");
    return pending?.catch(() => {});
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
    if (!this.active || this.disposed || !this.context || this.socket || this.opening) return;
    if (this.failures >= maxAudioFailures) return;
    this.deps.clearTimeout(this.retry);
    this.retry = null;
    this.opening = true;
    const generation = this.generation;
    const live = () => this.active && !this.disposed && generation === this.generation;
    this.onState(this.demand ? "connecting" : "idle");
    const reconnect = () => {
      if (!live()) return;
      this.opening = false;
      this.socket = null;
      // Whatever was playing has no stream any more: release the device.
      if (this.demand) {
        this.demand = false;
        this.suspendPlayback();
      }
      this.node?.port.postMessage("reset");
      this.failures++;
      this.onState("disconnected");
      if (this.failures >= maxAudioFailures) {
        this.onError("声音连接未能建立");
        return;
      }
      this.retry = this.deps.setTimeout(() => {
        this.retry = null;
        this.connect();
      }, audioRetryDelay(this.failures));
    };
    try {
      await this.prepare();
      const format = await this.deps.api("/audio");
      if (!live()) return;
      if (format.format !== "s16le" || format.sample_rate !== 48000 || format.channels !== 2) throw new Error("声音格式不兼容");
      this.onError("");
      // demand=1 asks for the demand messages; an older server ignores it and
      // sends PCM alone, which then plays as it arrives (12-09).
      const socket = new this.deps.WebSocket(this.deps.socketURL("/audio?demand=1"));
      socket.binaryType = "arraybuffer";
      this.socket = socket;
      let confirmed = false, demandKnown = false;
      socket.onmessage = ({ data }) => {
        if (!live()) return;
        if (typeof data === "string") {
          let header;
          try { header = JSON.parse(data); }
          catch { socket.close(); return; }
          if (header?.format !== undefined) {
            confirmed = header.format === "s16le" && header.sample_rate === 48000 && header.channels === 2;
            if (!confirmed) socket.close();
            // The server took the connection; a quiet stream is not a failure.
            else this.failures = 0;
            return;
          }
          if (confirmed && typeof header?.demand === "boolean") { demandKnown = true; this.applyDemand(header.demand); }
          return;
        }
        if (confirmed && !demandKnown && !this.demand) this.applyDemand(true);
        if (confirmed && this.demand) {
          this.onState("playing");
          this.node.port.postMessage(data, [data]);
        }
      };
      socket.onclose = reconnect;
      socket.onerror = () => socket.close();
      this.opening = false;
    } catch (error) {
      if (live()) this.onError(error.message || "声音连接未能建立，请重试");
      reconnect();
    }
  }
  close() {
    this.disposed = true;
    this.disconnect();
    this.node?.disconnect();
    this.gain?.disconnect();
    this.context?.close().catch(() => {});
  }
}
