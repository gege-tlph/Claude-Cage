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
  setActive(active) {
    if (this.active === active) return;
    this.active = active;
    if (active) {
      this.failures = 0;
      this.activate();
    } else {
      this.disconnect();
      this.context?.suspend().catch(() => {});
      this.onState("idle");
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
      if (!this.context) {
        const Context = this.deps.AudioContext;
        this.context = new Context({ latencyHint: "interactive" });
        this.context.onstatechange = () => {
          if (this.disposed || !this.active || this.retry) return;
          if (this.context.state === "running") this.connect();
          else { this.disconnect(); this.onState("blocked"); }
        };
      }
      // Call resume directly from the pointer/key handler, before awaiting any
      // API request, so the WebView keeps the user gesture.
      const resume = this.context.resume();
      if (this.context.state !== "running") this.onState("blocked");
      void resume.then(() => {
        // A key or click resumes playback; it does not cut a retry's wait
        // short or revive one that gave up (#1613).
        if (this.context.state === "running" && !this.retry) this.connect();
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
    if (!this.active || this.disposed || this.context?.state !== "running" || this.socket || this.opening) return;
    if (this.failures >= maxAudioFailures) return;
    this.deps.clearTimeout(this.retry);
    this.retry = null;
    this.opening = true;
    const generation = this.generation;
    const live = () => this.active && !this.disposed && generation === this.generation;
    this.onState("connecting");
    const reconnect = () => {
      if (!live()) return;
      this.opening = false;
      this.socket = null;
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
      const socket = new this.deps.WebSocket(this.deps.socketURL("/audio"));
      socket.binaryType = "arraybuffer";
      this.socket = socket;
      let confirmed = false;
      socket.onmessage = ({ data }) => {
        if (!live()) return;
        if (typeof data === "string") {
          try {
            const header = JSON.parse(data);
            confirmed = header.format === "s16le" && header.sample_rate === 48000 && header.channels === 2;
          } catch { confirmed = false; }
          if (!confirmed) socket.close();
          // The server took the connection; a quiet stream is not a failure.
          else this.failures = 0;
        } else if (confirmed) {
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
