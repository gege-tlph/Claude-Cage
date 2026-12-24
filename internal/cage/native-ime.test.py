"""Exercise the input socket without a desktop."""
import ast
import contextlib
import json
import os
import socket
import socketserver
import subprocess
import sys
import tempfile
import threading
import unittest
from pathlib import Path

try:
    from gi.repository import GLib
except ImportError:
    GLib = None


@unittest.skipUnless(GLib, "requires PyGObject and GLib")
class NativeInputTest(unittest.TestCase):
    def test_busy_loop_still_delivers_text(self):
        # Load the socket handler without registering a global input engine.
        source = Path(__file__).with_name("native-ime.py")
        module = ast.parse(source.read_text())
        module.body = [node for node in module.body if isinstance(node, ast.ClassDef)
                       and node.name in ("Handler", "Server")]
        committed = []

        def apply(value):
            committed.append(value["text"])
            return {"available": True}

        scope = dict(globals(), active=None, probe_ready=False, apply=apply, limit=32768)
        exec(compile(module, str(source), "exec"), scope)
        loop = GLib.MainLoop()
        # A continuously ready, normal-priority source models a busy UI.
        busy = GLib.idle_add(lambda: True, priority=GLib.PRIORITY_DEFAULT)
        worker = threading.Thread(target=loop.run, daemon=True)
        worker.start()
        try:
            with tempfile.TemporaryDirectory() as root:
                path = str(Path(root) / "input.sock")
                with scope["Server"](path, scope["Handler"]) as server:
                    for text in ["a", "中文", "!"]:
                        with socket.socket(socket.AF_UNIX) as client:
                            client.settimeout(3)
                            client.connect(path)
                            client.sendall((json.dumps({"mode": "commit", "text": text}) + "\n").encode())
                            server.handle_request()
                            with client.makefile("rb") as response:
                                self.assertEqual(json.loads(response.readline()), {"available": True})
            self.assertEqual(committed, ["a", "中文", "!"])
        finally:
            GLib.source_remove(busy)
            loop.quit()
            worker.join(3)


@unittest.skipUnless(Path("/proc/self/fd").is_dir() and hasattr(socket, "AF_UNIX"), "requires Linux")
class LongPathTest(unittest.TestCase):
    """The work account's name and home directory make these paths long."""

    def home(self, name, length):
        """A home directory where name has a path of length bytes."""
        temporary = tempfile.TemporaryDirectory(dir="/tmp", prefix="ime-")
        self.addCleanup(temporary.cleanup)
        padding = length - len(os.fsencode(Path(temporary.name) / "x" / ".cache/input-method" / name)) + 1
        home = Path(temporary.name) / ("x" * padding)
        path = home / ".cache/input-method" / name
        path.parent.mkdir(parents=True)
        self.assertEqual(len(os.fsencode(path)), length)
        return home, path

    def test_requests_reach_the_bridge(self):
        source = Path(__file__).with_name("native-ime.py")
        module = ast.parse(source.read_text())
        module.body = [node for node in module.body if getattr(node, "name", "") in ("socket_address", "Server")]
        scope = dict(globals())
        exec(compile(module, str(source), "exec"), scope)

        class Handler(socketserver.StreamRequestHandler):
            def handle(self):
                self.wfile.write(b'{"asked":' + self.rfile.readline().strip() + b"}\n")

        for length in (107, 108, 160):
            with self.subTest(length=length):
                home, path = self.home("input.sock", length)
                with scope["socket_address"](path) as address:
                    self.assertEqual(address == str(path), length == 107)
                    server = scope["Server"](address, Handler)
                with server:
                    # The workbench looks for it here.
                    self.assertTrue(path.is_socket())
                    worker = threading.Thread(target=server.serve_forever, daemon=True)
                    worker.start()
                    result = subprocess.run([sys.executable, str(source), "--request"], input=b'{"mode":"status"}\n',
                                            env={**os.environ, "HOME": str(home)}, capture_output=True, timeout=10)
                    server.shutdown()
                    worker.join(3)
                self.assertEqual((result.returncode, result.stdout, result.stderr),
                                 (0, b'{"asked":{"mode":"status"}}\n', b""))

    def test_the_session_bus_moves_only_when_its_path_is_too_long(self):
        for length in (107, 108):
            with self.subTest(length=length):
                home, path = self.home("bus", length)
                runtime = home.parent / "run"
                runtime.mkdir()
                daemon = runtime / "ibus-daemon"
                daemon.write_text("#!" + sys.executable + """
import signal, socket, sys
address = next(value for value in sys.argv if value.startswith("--address=unix:path="))
with socket.socket(socket.AF_UNIX) as listener:
    listener.bind(address.partition("path=")[2])
    signal.pause()
""")
                daemon.chmod(0o700)
                bridge = runtime / "bridge"
                bridge.write_text('#!/bin/sh\n: > "$HOME/.cache/input-method/ready"\nexec sleep 30\n')
                bridge.chmod(0o700)
                script = Path(__file__).with_name("native-ime-session.sh").read_text()
                self.assertEqual(script.count("/usr/bin/python3 -c"), 1)
                self.assertEqual(script.count("/usr/local/libexec/native-input"), 1)
                script = script.replace("/usr/bin/python3 -c", "true").replace("/usr/local/libexec/native-input", str(bridge))
                env = {**os.environ, "HOME": str(home), "XDG_RUNTIME_DIR": str(runtime),
                       "PATH": str(runtime) + os.pathsep + os.environ["PATH"], "DBUS_SESSION_BUS_ADDRESS": "unix:path=/unused"}
                env.pop("PHONE_INPUT", None)
                result = subprocess.run(["bash", "-c", script, "input-session", "sh", "-c", 'printf %s "$IBUS_ADDRESS"'],
                                        env=env, capture_output=True, text=True, timeout=30)
                expected = path if length == 107 else runtime / "ibus"
                self.assertEqual((result.returncode, result.stdout), (0, "unix:path=" + str(expected)), result.stderr)


if __name__ == "__main__":
    unittest.main()
