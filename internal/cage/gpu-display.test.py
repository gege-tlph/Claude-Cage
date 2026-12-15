import importlib.machinery
import importlib.util
import os
from pathlib import Path
import struct
import tempfile
import unittest

loader = importlib.machinery.SourceFileLoader('gpu_display', str(Path(__file__).with_name('gpu-display.py')))
spec = importlib.util.spec_from_loader('gpu_display', loader)
gd = importlib.util.module_from_spec(spec)
loader.exec_module(gd)


class XvncArgumentsTest(unittest.TestCase):
    def test_browser_display(self):
        args = gd.xvnc_arguments(':77 -geometry 2880x1800 -depth 24 -rfbport 15900 -localhost -nolisten tcp '
                                 '-SecurityTypes VncAuth -PasswordFile /home/b/.vnc/passwd -AlwaysShared'.split())
        self.assertEqual(args, {'display': 77, 'size': (2880, 1800), 'listen': 'tcp:127.0.0.1:15900',
                                'password': '/home/b/.vnc/passwd', 'auth': None, 'displayfd': None})

    def test_browser_display_with_render_node(self):
        args = gd.xvnc_arguments(':77 -rendernode /dev/dri/renderD128 -geometry 2880x1800 -rfbport 15900 -localhost '
                                 '-SecurityTypes VncAuth -PasswordFile p'.split())
        self.assertEqual(args['size'], (2880, 1800))

    def test_account_desktop(self):
        args = gd.xvnc_arguments(['-displayfd', '3', '-geometry', '2560x1600', '-depth', '24', '-rfbport', '-1',
                                  '-rfbunixpath', '/run/user/1000/x/vnc.sock', '-rfbunixmode', '0600', '-auth',
                                  '/run/user/1000/x/Xauthority', '-nolisten', 'tcp', '-SecurityTypes', 'VncAuth',
                                  '-PasswordFile', '/run/user/1000/x/vnc-password'])
        self.assertEqual(args, {'display': None, 'size': (2560, 1600), 'listen': 'unix:/run/user/1000/x/vnc.sock',
                                'password': '/run/user/1000/x/vnc-password', 'auth': '/run/user/1000/x/Xauthority',
                                'displayfd': 3})

    def test_claude_desktop_session(self):
        args = gd.xvnc_arguments([':12', '-geometry', '1600x1000', '-depth', '24', '-rfbport', '-1', '-rfbunixpath', 's',
                                  '-rfbunixmode', '0600', '-nolisten', 'tcp', '-auth', 'a', '-SecurityTypes', 'VncAuth',
                                  '-PasswordFile', 'p', '-AlwaysShared'])
        self.assertEqual((args['display'], args['listen'], args['auth']), (12, 'unix:s', 'a'))

    def test_unknown_or_unsafe_arguments_fall_back(self):
        for argv in (['-geometry', '800x600', '-rfbport', '5901', '-inetd'],
                     ['-geometry', '800x600', '-rfbport', '-1'],
                     ['-geometry', '9000x600', '-rfbport', '5901', '-SecurityTypes', 'None'],
                     ['-geometry', '800x600', '-rfbport', '5901', '-SecurityTypes', 'Plain'],
                     ['-geometry', '800x600', '-rfbport', '5901'],
                     ['-geometry']):
            with self.assertRaises(gd.Unsupported, msg=argv):
                gd.xvnc_arguments(argv)

    def test_no_security_needs_no_password(self):
        args = gd.xvnc_arguments(['-geometry', '800x600', '-rfbport', '5901', '-SecurityTypes', 'None'])
        self.assertEqual((args['listen'], args['password']), ('tcp:0.0.0.0:5901', None))


class XauthorityTest(unittest.TestCase):
    def test_cookies_round_trip(self):
        one, two = bytes(range(16)), bytes(range(16, 32))
        def entry(family, address, number, name, data):
            field = lambda b: struct.pack('>H', len(b)) + b
            return struct.pack('>H', family) + field(address) + field(number) + field(name) + field(data)
        data = (entry(256, b'host', b'0', b'MIT-MAGIC-COOKIE-1', one) + entry(256, b'host', b'7', b'MIT-MAGIC-COOKIE-1', one) +
                entry(256, b'host', b'7', b'XDM-AUTHORIZATION-1', bytes(16)) + gd.xauth_entry(two))
        with tempfile.TemporaryDirectory() as d:
            path = os.path.join(d, 'Xauthority')
            with open(path, 'wb') as f:
                f.write(data + b'\x01')
            self.assertEqual(gd.read_xauthority(path), [one.hex(), two.hex()])


class GeometryTest(unittest.TestCase):
    def test_limits(self):
        self.assertEqual(gd.geometry('320x200'), (320, 200))
        self.assertEqual(gd.geometry('8192x8192'), (8192, 8192))
        for text in ('8193x100', '99x100', '0x0', '640x480 ', 'x', '', None, '640X480'):
            self.assertIsNone(gd.geometry(text), text)


class ConnectorsTest(unittest.TestCase):
    def test_virtual_outputs_in_order(self):
        with tempfile.TemporaryDirectory() as d:
            for name in ('card0', 'card0-Virtual-10', 'card0-Virtual-2', 'card0-Virtual-1', 'renderD128', 'card1-HDMI-A-1', 'version'):
                os.mkdir(os.path.join(d, name))
            self.assertEqual(gd.connectors(d), ['Virtual-1', 'Virtual-2', 'Virtual-10'])
        self.assertEqual(gd.connectors(os.path.join(tempfile.gettempdir(), 'no-such-drm')), [])


class AcceptTest(unittest.TestCase):
    def test_requests_are_served_until_a_stop_is_asked_for(self):
        import socket
        import threading
        import time
        listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        listener.bind(('127.0.0.1', 0))
        listener.listen(4)
        broker = gd.Broker.__new__(gd.Broker)
        broker.stopping = False
        served = []
        broker.handle = lambda conn: (served.append(conn.gettimeout()), conn.close())
        loop = threading.Thread(target=broker.accept, args=(listener,))
        loop.start()
        try:
            client = socket.create_connection(listener.getsockname())
            client.close()
            for _ in range(100):
                if served:
                    break
                time.sleep(.02)
            # A request's connection has no time limit of its own.
            self.assertEqual(served, [None])
            # Asked to stop with nothing arriving: noticed within the loop's second.
            asked = time.monotonic()
            broker.stopping = True
            loop.join(5)
            self.assertFalse(loop.is_alive())
            self.assertLess(time.monotonic() - asked, 3)
        finally:
            broker.stopping = True
            listener.close()


class AcceleratedTest(unittest.TestCase):
    def test_no_render_node_is_not_accelerated(self):
        with tempfile.TemporaryDirectory() as d:
            self.assertFalse(gd.accelerated(d))
            self.assertFalse(gd.accelerated(os.path.join(d, 'missing')))
            open(os.path.join(d, 'card0'), 'w').close()
            self.assertFalse(gd.accelerated(d))

    @unittest.skipIf(os.name != 'posix', 'ioctl needs a POSIX system')
    def test_a_node_that_is_no_virtio_gpu_is_not_accelerated(self):
        with tempfile.TemporaryDirectory() as d:
            open(os.path.join(d, 'renderD128'), 'w').close()
            self.assertFalse(gd.accelerated(d))

    def test_request_number(self):
        # _IOWR('d', DRM_COMMAND_BASE + DRM_VIRTGPU_GETPARAM, struct drm_virtgpu_getparam)
        self.assertEqual(gd.VIRTGPU_GETPARAM, (3 << 30) | (16 << 16) | (ord('d') << 8) | (0x40 + 0x03))


class ClearSocketsTest(unittest.TestCase):
    def test_an_earlier_runs_sockets_go_and_logs_stay(self):
        with tempfile.TemporaryDirectory() as d:
            for name in ('sway-ipc.999.974.sock', 'wayland-1', 'wayland-1.lock', 'auth-0', 'sway.log', 'sway.conf', 'xwayland-0.log', 'seatd.log'):
                open(os.path.join(d, name), 'w').close()
            os.mkdir(os.path.join(d, '.cache'))
            gd.clear_sockets(d)
            self.assertEqual(sorted(os.listdir(d)), ['.cache', 'seatd.log', 'sway.conf', 'sway.log', 'xwayland-0.log'])


class LinesTest(unittest.TestCase):
    def test_lines_that_arrive_together_and_the_ends(self):
        import socket
        ours, theirs = socket.socketpair()
        try:
            lines = gd.Lines(theirs)
            ours.sendall(b'one\ntwo\nthr')
            self.assertEqual(lines.next(), b'one')
            self.assertEqual(lines.next(), b'two')
            calls = []
            self.assertIsNone(lines.next(lambda: calls.append(1) or len(calls) < 2))
            ours.sendall(b'ee\n' + b'x' * 5000)
            self.assertEqual(lines.next(), b'three')
            self.assertIsNone(lines.next())  # over the limit without an end
            ours.close()
            self.assertIsNone(gd.Lines(theirs).next())
        finally:
            ours.close()
            theirs.close()


class FollowTest(unittest.TestCase):
    def test_each_size_becomes_the_mode_and_is_answered(self):
        import json
        import socket
        import threading
        ours, theirs = socket.socketpair()
        broker = gd.Broker.__new__(gd.Broker)
        broker.outputs = ['Virtual-1']
        broker.lock = threading.Lock()
        broker.heads = {0: {'width': 2560, 'height': 1440}}
        modes, written = [], []

        def set_mode(output, width, height):
            if width == 4000:
                raise RuntimeError('refused')
            modes.append((output, width, height))
        broker.set_mode = set_mode
        broker.write_heads = lambda: written.append(dict(broker.heads[0]))

        class Running:
            poll = staticmethod(lambda: None)
        thread = threading.Thread(target=broker.follow, args=(theirs, gd.Lines(theirs), 0, Running))
        thread.start()
        answers = ours.makefile('rb')
        try:
            ours.sendall(b'{"size": "1540x1052"}\n')
            self.assertEqual(json.loads(answers.readline()), {'size': '1540x1052'})
            # The size the output has already: answered, the mode left alone.
            ours.sendall(b'{"size": "1540x1052"}\n')
            self.assertEqual(json.loads(answers.readline()), {'size': '1540x1052'})
            # Not a size, and a size sway refuses: no answer. Lines that
            # arrive together are each read.
            ours.sendall(b'not json\n{"size": "1x1"}\n{"size": "4000x3000"}\n{"size": "800x600"}\n')
            self.assertEqual(json.loads(answers.readline()), {'size': '800x600'})
        finally:
            answers.close()
            ours.close()
            thread.join(10)
            alive = thread.is_alive()
            theirs.close()
        self.assertFalse(alive)
        self.assertEqual(modes, [('Virtual-1', 1540, 1052), ('Virtual-1', 800, 600)])
        self.assertEqual(written, [{'width': 1540, 'height': 1052}, {'width': 800, 'height': 600}])


if __name__ == '__main__':
    unittest.main()
