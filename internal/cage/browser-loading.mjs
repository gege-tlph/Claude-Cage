// Chromium's loading tabs are read through the split extension
// (readPaneLoading). One read is out at a time: a change reported while it is
// out asks for one more read when it ends, so a slow answer is applied and
// then followed instead of being dropped for a newer read. While a tab still
// loads or opens, the next read starts a fixed delay after the last one ends:
// a download, a 204 answer or a new tab's first page can stop loading without
// a status change to report.

export const loadingReadDelay = 1200;

export class LoadingPoll {
  #read;
  #pending;
  #delay;
  #setTimer;
  #clearTimer;
  #reading = false;
  #again = false;
  #timer = null;

  constructor({ read, pending, delay = loadingReadDelay, setTimer = setTimeout, clearTimer = clearTimeout }) {
    this.#read = read;
    this.#pending = pending;
    this.#delay = delay;
    this.#setTimer = setTimer;
    this.#clearTimer = clearTimer;
  }

  // Reads now, or once more when the read that is out ends.
  request() {
    if (this.#reading) {
      this.#again = true;
      return;
    }
    if (this.#timer !== null) {
      this.#clearTimer(this.#timer);
      this.#timer = null;
    }
    this.#reading = true;
    let reading;
    try {
      reading = Promise.resolve(this.#read());
    } catch (error) {
      reading = Promise.reject(error);
    }
    void reading.catch(() => {}).finally(() => {
      this.#reading = false;
      if (this.#again) {
        this.#again = false;
        this.request();
      } else if (this.#pending()) {
        this.#timer = this.#setTimer(() => {
          this.#timer = null;
          this.request();
        }, this.#delay);
        this.#timer?.unref?.();
      }
    });
  }
}
