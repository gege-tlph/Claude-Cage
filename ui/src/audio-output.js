import { api } from "./api";
import { runtimeSocketURL } from "./client-context.mjs";
import { AudioOutput as BaseAudioOutput } from "./audio-output-controller.mjs";
import workletURL from "./audio-worklet.js?url&no-inline";

// The playback logic lives in audio-output-controller.mjs so node --test can
// drive it without a browser.
export class AudioOutput extends BaseAudioOutput {
  constructor(onState, onError, deps = {}) {
    super(onState, onError, {
      api,
      socketURL: runtimeSocketURL,
      workletURL,
      ...deps,
    });
  }
}
