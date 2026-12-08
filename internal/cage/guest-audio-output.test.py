import importlib.util
import io
import os
import struct
import threading
import unittest
from pathlib import Path

MODULE_PATH = Path(__file__).with_name("guest-audio-output.py")
SPEC = importlib.util.spec_from_file_location("guest_audio_output", MODULE_PATH)
MOD = importlib.util.module_from_spec(SPEC)
assert SPEC and SPEC.loader
SPEC.loader.exec_module(MOD)


class FakeCapture:
    def __init__(self):
        self.stdout = io.BytesIO(b"")
        self.stopped = False
        self.returncode = None

    def terminate(self):
        self.stopped = True
        self.returncode = -15

    def kill(self):
        self.stopped = True
        self.returncode = -9

    def wait(self, timeout=None):
        return self.returncode


class GuestAudioOutputTests(unittest.TestCase):
    def bridge(self, query=lambda: False):
        spawned = []

        def spawn():
            proc = FakeCapture()
            spawned.append(proc)
            return proc

        stdout = io.BytesIO()
        bridge = MOD.AudioOutputBridge(
            "null", "null.monitor", query_fn=query, spawn=spawn, stdout=stdout, debounce_seconds=0.4,
        )
        bridge.spawned = spawned
        return bridge

    def test_monitor_name(self):
        self.assertEqual(MOD.parse_monitor(["audio-output", "--device=null.monitor"]), ("null", "null.monitor"))
        self.assertEqual(MOD.parse_monitor(["audio-output", "--device=speakers.monitor"]), ("speakers", "speakers.monitor"))
        self.assertIsNone(MOD.parse_monitor(["audio-output", "--device=null"]))
        self.assertIsNone(MOD.parse_monitor(["audio-output"]))

    def test_playback_ignores_other_sinks_and_corked_streams(self):
        sinks = "0\tnull\tmodule-null-sink.c\ts16le 2ch 48000Hz\tSUSPENDED\n1\tother\tmodule-null-sink.c\ts16le 2ch 48000Hz\tRUNNING\n"
        self.assertEqual(MOD.parse_sink_index(sinks, "null"), "0")
        corked = """
Sink Input #4
\tSink: 0
\tCorked: yes
"""
        self.assertFalse(MOD.has_active_playback(corked, "0"))
        other = """
Sink Input #5
\tSink: 1
\tCorked: no
"""
        self.assertFalse(MOD.has_active_playback(other, "0"))
        named = """
Sink Input #7
\tSink: 0 <null>
\tCorked: no
"""
        self.assertTrue(MOD.has_active_playback(named, "0"))
        playing = """
Sink Input #5
\tSink: 1
\tCorked: no
Sink Input #6
\tSink: 0
\tCorked: no
"""
        self.assertTrue(MOD.has_active_playback(playing, "0"))
        self.assertFalse(MOD.has_active_playback("", "0"))

    def test_idle_does_not_spawn_capture_or_arm_a_timer(self):
        bridge = self.bridge()
        self.assertIsNone(bridge.apply_observed_state(False, now=10))
        self.assertIsNone(bridge._next_wait_timeout(), "idle must block on the next Pulse event, not a poll")
        self.assertEqual(bridge.reconcile_capture(), "idle")
        self.assertEqual(bridge.spawned, [])
        self.assertFalse(bridge.is_active())

    def test_playback_starts_once_and_stops_after_debounce(self):
        bridge = self.bridge()
        self.assertEqual(bridge.apply_observed_state(True, now=10), True)
        self.assertEqual(bridge._next_wait_timeout(), bridge.active_recheck_seconds)
        self.assertEqual(bridge.reconcile_capture(), "playing")
        self.assertEqual(len(bridge.spawned), 1)
        self.assertEqual(bridge.reconcile_capture(), "playing")
        self.assertEqual(len(bridge.spawned), 1, "an active stream must not spawn a second parec")

        self.assertIsNone(bridge.apply_observed_state(False, now=10.1))
        self.assertTrue(bridge.is_active())
        self.assertEqual(bridge.reconcile_capture(), "playing")
        self.assertFalse(bridge.spawned[0].stopped)

        self.assertEqual(bridge.apply_observed_state(False, now=10.5), False)
        self.assertIsNone(bridge._next_wait_timeout())
        self.assertEqual(bridge.reconcile_capture(), "idle")
        self.assertTrue(bridge.spawned[0].stopped)
        self.assertEqual(len(bridge.spawned), 1)

    def test_startup_demand_false_is_a_single_frame_without_pcm(self):
        bridge = self.bridge()
        bridge._emit_demand(False)
        raw = bridge.stdout.getvalue()
        kind = raw[0]
        length = struct.unpack(">I", raw[:4])[0] & 0xFFFFFF
        self.assertEqual(kind, MOD.FRAME_DEMAND)
        self.assertEqual(raw[4:4 + length], b'{"demand":false}')
        self.assertEqual(raw[4 + length:], b"")
        self.assertEqual(bridge.spawned, [])

    def test_subscribe_interest_is_playback_only(self):
        for line in ["Event 'new' on sink-input #1", "Event 'remove' on sink #0"]:
            self.assertTrue(MOD.playback_event(line), line)
        for line in ["Event 'new' on source-output #3", "Event 'change' on source #0"]:
            self.assertFalse(MOD.playback_event(line), line)

    def test_bridge_lives_while_stdin_is_open_and_ends_on_eof(self):
        # sshd sends no signal to a command without a terminal when the
        # workbench drops the connection, and an idle bridge writes nothing
        # that could fail. Without this it would wait in pactl subscribe.
        read_end, write_end = os.pipe()
        stdin = os.fdopen(read_end, "rb")
        spawned = []
        bridge = MOD.AudioOutputBridge(
            "null", "null.monitor", query_fn=lambda: False, spawn=lambda: spawned.append(1),
            stdout=io.BytesIO(), stdin=stdin,
        )
        done = threading.Event()

        def run():
            bridge.run(start_subscriber=False)
            done.set()

        threading.Thread(target=run, daemon=True).start()
        try:
            self.assertFalse(done.wait(0.3), "the bridge ended while the workbench still held stdin")
        finally:
            os.close(write_end)
        self.assertTrue(done.wait(5), "stdin EOF did not end the bridge")
        self.assertEqual(spawned, [], "an idle bridge started parec")
        stdin.close()

    def test_subscribe_restarts_back_off(self):
        delays, delay = [], MOD.SUBSCRIBE_RETRY_MIN
        for _ in range(8):
            delay = MOD.AudioOutputBridge.subscribe_retry(delay)
            delays.append(delay)
        self.assertEqual(delays[:3], [1.0, 2.0, 4.0])
        self.assertEqual(delays[-1], MOD.SUBSCRIBE_RETRY_MAX)


if __name__ == "__main__":
    unittest.main()
