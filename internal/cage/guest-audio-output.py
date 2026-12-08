#!/usr/bin/env python3
"""Stream guest playback only while a guest application is actually playing.

A workbench click used to start `parec --latency-msec=20` for the life of the
audio socket. That wakes the guest 50 times a second and keeps the host audio
device running even when the null sink has no sink-input. This bridge blocks
in `pactl subscribe` until a non-corked playback stream exists, and only then
starts parec. Quiet gaps inside a playing stream are still forwarded so the
host timeline does not jump.

The workbench keeps this program's stdin open for the life of the audio
socket. sshd sends no signal to a command without a terminal when the client
goes away, and an idle bridge writes nothing that could fail, so stdin EOF is
what ends a bridge whose socket is gone.
"""

import json
import os
import re
import signal
import struct
import subprocess
import sys
import threading
import time

SERVER = "unix:/run/audio-output/native"
FRAME_BYTES = 48000 * 2 * 2 // 50  # 20 ms stereo s16le
DEBOUNCE_SECONDS = 0.4
ACTIVE_RECHECK_SECONDS = 1.0
SUBSCRIBE_RETRY_MIN = 0.5
SUBSCRIBE_RETRY_MAX = 30.0
SUBSCRIBE_STABLE_SECONDS = 5.0
FRAME_DEMAND = 1
FRAME_PCM = 2
MONITOR = re.compile(r"^[a-z][A-Za-z0-9_.-]{0,119}\.monitor$")


def c_locale_env():
    env = os.environ.copy()
    env["LC_ALL"] = "C"
    env["LANG"] = "C"
    return env


def parse_monitor(argv):
    device = ""
    for arg in argv[1:]:
        if arg.startswith("--device="):
            device = arg.split("=", 1)[1]
    if not MONITOR.fullmatch(device):
        return None
    return device[: -len(".monitor")], device


def parse_sink_index(short_sinks_text, sink_name):
    for line in short_sinks_text.splitlines():
        parts = line.split("\t")
        if len(parts) >= 2 and parts[1].strip() == sink_name:
            return parts[0].strip()
    return None


def has_active_playback(sink_inputs_text, sink_index):
    """True when a non-corked sink-input targets this sink.

    parec records the monitor and shows up as a source-output, not a
    sink-input, so the capture process cannot keep itself alive.
    """
    if not sink_index:
        return False
    in_block = False
    current_sink = None
    current_corked = False

    def block_active():
        return in_block and current_sink == sink_index and not current_corked

    for raw in sink_inputs_text.splitlines():
        line = raw.strip()
        if line.startswith("Sink Input #"):
            if block_active():
                return True
            in_block = True
            current_sink = None
            current_corked = False
            continue
        if not in_block:
            continue
        if line.startswith("Sink:"):
            # "0" or "0 <null>", depending on the PulseAudio version.
            current_sink = line.split(":", 1)[1].strip().split(" ", 1)[0]
        elif line.startswith("Corked:"):
            current_corked = line.split(":", 1)[1].strip().lower() == "yes"
    return block_active()


def query_pulse_playing(server, sink_name):
    env = c_locale_env()
    try:
        sinks = subprocess.run(
            ["/usr/bin/pactl", f"--server={server}", "list", "short", "sinks"],
            capture_output=True, text=True, timeout=3, check=True, env=env,
        ).stdout
        index = parse_sink_index(sinks, sink_name)
        if not index:
            return False
        inputs = subprocess.run(
            ["/usr/bin/pactl", f"--server={server}", "list", "sink-inputs"],
            capture_output=True, text=True, timeout=3, check=True, env=env,
        ).stdout
        return has_active_playback(inputs, index)
    except (OSError, subprocess.SubprocessError):
        return False


def playback_event(line):
    """Pulse subscribe lines that can change whether anybody is playing."""
    return "sink-input" in line or " on sink " in line


def write_frame(out, kind, payload):
    if kind not in (FRAME_DEMAND, FRAME_PCM) or len(payload) > 0xFFFFFF:
        raise ValueError("invalid audio frame")
    out.write(struct.pack(">I", (kind << 24) | len(payload)))
    out.write(payload)
    out.flush()


class AudioOutputBridge:
    def __init__(
        self,
        sink_name,
        device,
        server=SERVER,
        query_fn=None,
        spawn=None,
        stdout=None,
        stdin=None,
        debounce_seconds=DEBOUNCE_SECONDS,
        active_recheck_seconds=ACTIVE_RECHECK_SECONDS,
    ):
        self.sink_name = sink_name
        self.device = device
        self.server = server
        self.query_fn = query_fn or (lambda: query_pulse_playing(self.server, self.sink_name))
        self.spawn = spawn or self._spawn_parec
        self.stdout = stdout if stdout is not None else sys.stdout.buffer
        # None: nothing watches for the connection to end (tests).
        self.stdin = stdin
        self.debounce_seconds = debounce_seconds
        self.active_recheck_seconds = active_recheck_seconds
        self.stop_event = threading.Event()
        self.check_event = threading.Event()
        self.active_event = threading.Event()
        self._state_lock = threading.Lock()
        self._stdout_lock = threading.Lock()
        self._sub_lock = threading.Lock()
        self._capture_lock = threading.Lock()
        self._active = False
        self._inactive_since = None
        self._sub_proc = None
        self._capture = None

    def is_active(self):
        with self._state_lock:
            return self._active

    def _emit_demand(self, active):
        payload = json.dumps({"demand": bool(active)}, separators=(",", ":")).encode()
        self._write(FRAME_DEMAND, payload)

    def _write(self, kind, payload):
        with self._stdout_lock:
            try:
                write_frame(self.stdout, kind, payload)
            except (OSError, ValueError):
                self.stop()

    def apply_observed_state(self, observed, now=None):
        if now is None:
            now = time.monotonic()
        emit = None
        with self._state_lock:
            if observed:
                self._inactive_since = None
                if not self._active:
                    self._active = True
                    self.active_event.set()
                    emit = True
            elif self._active:
                if self._inactive_since is None:
                    self._inactive_since = now
                elif now - self._inactive_since >= self.debounce_seconds:
                    self._active = False
                    self._inactive_since = None
                    self.active_event.clear()
                    emit = False
        if emit is not None:
            self._emit_demand(emit)
        return emit

    def _next_wait_timeout(self):
        """None while idle: the monitor blocks on the next Pulse event.

        A playing stream is rechecked on a timer so a missed unsubscribe
        cannot leave parec running. Idle must not arm that timer.
        """
        with self._state_lock:
            if not self._active:
                return None
            if self._inactive_since is not None:
                remaining = self.debounce_seconds - (time.monotonic() - self._inactive_since)
                return max(0.01, remaining)
            return self.active_recheck_seconds

    def reconcile_capture(self):
        """Start parec only for confirmed playback. Idle never spawns it."""
        if not self.is_active():
            self._stop_capture()
            return "idle"
        with self._capture_lock:
            if self._capture is None:
                self._capture = self.spawn()
        return "playing"

    def _spawn_parec(self):
        return subprocess.Popen(
            [
                "/usr/bin/parec", f"--server={self.server}", "--record", "--raw",
                "--format=s16le", "--rate=48000", "--channels=2",
                f"--device={self.device}", "--latency-msec=20",
            ],
            stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
        )

    def _stop_capture(self):
        with self._capture_lock:
            proc = self._capture
            self._capture = None
        if proc is None:
            return
        try:
            proc.terminate()
            proc.wait(timeout=1)
        except (OSError, subprocess.SubprocessError):
            try:
                proc.kill()
            except OSError:
                pass

    def _subscribe_loop(self):
        env = c_locale_env()
        delay = SUBSCRIBE_RETRY_MIN
        while not self.stop_event.is_set():
            proc = None
            started = time.monotonic()
            try:
                proc = subprocess.Popen(
                    ["/usr/bin/pactl", f"--server={self.server}", "subscribe"],
                    stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, text=True, bufsize=1, env=env,
                )
                with self._sub_lock:
                    self._sub_proc = proc
                # stop() may have run before the process was recorded.
                if self.stop_event.is_set():
                    break
                self.check_event.set()
                assert proc.stdout is not None
                for line in proc.stdout:
                    if self.stop_event.is_set():
                        break
                    if playback_event(line):
                        self.check_event.set()
            except OSError:
                pass
            finally:
                with self._sub_lock:
                    if self._sub_proc is proc:
                        self._sub_proc = None
                if proc is not None:
                    try:
                        proc.terminate()
                        proc.wait(timeout=1)
                    except (OSError, subprocess.SubprocessError):
                        try:
                            proc.kill()
                        except OSError:
                            pass
            if not self.stop_event.is_set():
                self.check_event.set()
                # A sound server that is down must not become a restart loop
                # twice a second: back off until a subscription holds.
                if time.monotonic() - started >= SUBSCRIBE_STABLE_SECONDS:
                    delay = SUBSCRIBE_RETRY_MIN
                else:
                    delay = self.subscribe_retry(delay)
                self.stop_event.wait(delay)

    @staticmethod
    def subscribe_retry(delay):
        return min(delay * 2, SUBSCRIBE_RETRY_MAX)

    def _monitor_loop(self):
        self.check_event.set()
        while not self.stop_event.is_set():
            timeout = self._next_wait_timeout()
            self.check_event.wait(timeout=timeout)
            if self.stop_event.is_set():
                break
            self.check_event.clear()
            self.apply_observed_state(self.query_fn())
            self.reconcile_capture()

    def _capture_loop(self):
        while not self.stop_event.is_set():
            if self.reconcile_capture() != "playing":
                self.active_event.wait()
                continue
            with self._capture_lock:
                proc = self._capture
            if proc is None or proc.stdout is None:
                self.stop_event.wait(0.2)
                continue
            try:
                chunk = proc.stdout.read(FRAME_BYTES)
            except OSError:
                chunk = b""
            if not chunk:
                self._stop_capture()
                self.stop_event.wait(0.2)
                continue
            if not self.is_active():
                continue
            chunk = chunk[: len(chunk) - (len(chunk) % 4)]
            if chunk:
                self._write(FRAME_PCM, chunk)

    def _stdin_loop(self):
        # Nothing is ever sent after the program itself. EOF, or a read
        # error, means the workbench closed this connection.
        try:
            while self.stdin.read(4096):
                pass
        except (OSError, ValueError):
            pass
        self.stop()

    def stop(self):
        self.stop_event.set()
        self.check_event.set()
        self.active_event.set()
        with self._sub_lock:
            proc = self._sub_proc
        if proc is not None:
            try:
                proc.terminate()
            except OSError:
                pass
        self._stop_capture()

    def run(self, start_subscriber=True):
        # The host suspends its audio device on this frame and keeps it
        # suspended until a later demand:true. Nothing is captured before then.
        self._emit_demand(False)
        threads = [
            threading.Thread(target=self._monitor_loop, name="monitor", daemon=True),
            threading.Thread(target=self._capture_loop, name="capture", daemon=True),
        ]
        if start_subscriber:
            threads.append(threading.Thread(target=self._subscribe_loop, name="subscribe", daemon=True))
        if self.stdin is not None:
            threads.append(threading.Thread(target=self._stdin_loop, name="stdin", daemon=True))
        for thread in threads:
            thread.start()
        try:
            self.stop_event.wait()
        finally:
            self.stop()
            for thread in threads:
                thread.join(timeout=1.5)


def main(argv):
    parsed = parse_monitor(argv)
    if parsed is None:
        sys.stderr.write("usage: audio-output --device=<sink>.monitor\n")
        return 2
    sink_name, device = parsed
    bridge = AudioOutputBridge(sink_name, device, stdin=sys.stdin.buffer)

    def handle_signal(_signum, _frame):
        bridge.stop()

    signal.signal(signal.SIGTERM, handle_signal)
    signal.signal(signal.SIGINT, handle_signal)
    signal.signal(signal.SIGHUP, handle_signal)
    bridge.run()
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
