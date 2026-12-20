import importlib.machinery
import importlib.util
import os
from pathlib import Path
import struct
import tempfile
import unittest
from unittest import mock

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


class BlobWindowTest(unittest.TestCase):
    FIRMWARE = ('reg00: base=0x080000000 ( 2048MB), size= 2048MB, count=1: uncachable\n'
                'reg01: base=0xc000000000 (786432MB), size=131072MB, count=1: uncachable\n')

    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        self.pci = self.root / 'devices'
        self.pci.mkdir()
        self.mtrr = self.root / 'mtrr'
        self.logged = []

    def device(self, slot, ids=(0x1af4, 0x1050), start=0xc000000000, window=1 << 30, region=1):
        """A PCI device with a common configuration capability and, with
        WINDOW, the shared memory one for REGION in BAR 2."""
        config = bytearray(256)
        config[0:4] = struct.pack('<2H', *ids)
        config[0x34] = 0x84
        config[0x84:0x94] = struct.pack('<6B2x2I', 9, 0x98 if window else 0, 16, 1, 4, 0, 0, 0x1000)
        if window:
            config[0x98:0xb0] = struct.pack('<6B2x4I', 9, 0, 24, 8, 2, region, 0, window & 0xffffffff, 0, window >> 32)
        directory = self.pci / slot
        directory.mkdir()
        (directory / 'config').write_bytes(config)
        (directory / 'resource').write_text(''.join(f'0x{v:016x} 0x{v + 0xfff if v else 0:016x} 0x0\n' for v in (0, 0, start, 0, 0x381000000000, 0)))

    def run_on(self, text, keeps=False):
        """Runs on registers TEXT; the fake clears what is asked unless KEEPS.
        Returns (result, what was written)."""
        self.mtrr.write_text(text)
        written = []
        real = open
        def opened(path, mode='r', *rest, **kw):
            if str(path) == str(self.mtrr) and mode == 'w':
                class Control:
                    def __enter__(control): return control
                    def __exit__(control, *_): return False
                    def write(control, value):
                        written.append(value)
                        number = int(value.split('=')[1])
                        if not keeps:
                            self.mtrr.write_text(''.join(l for l in text.splitlines(True) if not l.startswith(f'reg{number:02d}:')))
                return Control()
            return real(path, mode, *rest, **kw)
        with mock.patch.object(gd, 'open', opened, create=True):
            return gd.cache_blob_window(str(self.pci), str(self.mtrr), self.logged.append), written

    def test_the_register_over_the_window_goes_and_no_other(self):
        self.device('slot3', ids=(0x1af4, 0x1042), window=0)
        self.device('slot4')
        self.assertEqual(self.run_on(self.FIRMWARE), (True, ['disable=1\n']))
        self.assertEqual(self.mtrr.read_text(), self.FIRMWARE.splitlines(True)[0])
        self.assertIn('register 1 (0xc000000000, 131072 MiB) cleared', self.logged[0])

    def test_a_device_without_a_window_changes_nothing(self):
        self.device('slot4', window=0)
        self.assertEqual(self.run_on(self.FIRMWARE), (False, []))
        self.assertEqual(self.logged, [])

    def test_another_shared_region_or_device_is_no_window(self):
        self.device('slot4', region=2)
        self.device('slot5', ids=(0x1af4, 0x105a))
        self.assertEqual(self.run_on(self.FIRMWARE), (False, []))

    def test_no_device_changes_nothing(self):
        self.assertEqual(self.run_on(self.FIRMWARE), (False, []))
        self.assertEqual(gd.cache_blob_window(str(self.root / 'none'), str(self.mtrr), self.logged.append), False)
        self.assertEqual(self.logged, [])

    def test_a_window_that_is_cached_already_stays(self):
        self.device('slot4')
        self.assertEqual(self.run_on(self.FIRMWARE.splitlines(True)[0]), (False, []))
        self.assertEqual(self.logged, [])

    def test_registers_laid_out_otherwise_stay(self):
        self.device('slot4')
        low = self.FIRMWARE.splitlines(True)[0]
        for text in (low + 'reg01: base=0xc020000000 (786944MB), size=  512MB, count=1: uncachable\n',
                     self.FIRMWARE + 'reg02: base=0xc000000000 (786432MB), size= 1024MB, count=1: uncachable\n',
                     self.FIRMWARE + 'something else\n'):
            self.logged.clear()
            self.assertEqual(self.run_on(text), (False, []), text)
            self.assertIn('left as they are', self.logged[0])

    def test_a_window_below_4_gib_stays(self):
        self.device('slot4', start=0x80000000, window=1 << 28)
        self.assertEqual(self.run_on(self.FIRMWARE), (False, []))
        self.assertIn('left as they are', self.logged[0])

    def test_a_register_that_stays_is_said(self):
        self.device('slot4')
        self.assertEqual(self.run_on(self.FIRMWARE, keeps=True), (False, ['disable=1\n']))
        self.assertIn('still set', self.logged[0])

    def test_without_memory_type_registers(self):
        self.device('slot4')
        self.assertFalse(gd.cache_blob_window(str(self.pci), str(self.root / 'none'), self.logged.append))
        self.assertIn('not read', self.logged[0])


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
        broker.needed = {}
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

    def test_sway_or_seatd_exiting_ends_the_service_with_a_failure(self):
        import socket
        import threading
        import time

        class Child:
            returncode = None

            def poll(self):
                return self.returncode
        listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        listener.bind(('127.0.0.1', 0))
        listener.listen(4)
        broker = gd.Broker.__new__(gd.Broker)
        broker.stopping = False
        broker.runtime = '/run/gpu-display/display'
        sway, seatd = Child(), Child()
        broker.needed = {'seatd': seatd, 'sway': sway}
        result = []
        loop = threading.Thread(target=lambda: result.append(broker.accept(listener)))
        loop.start()
        try:
            time.sleep(1.2)
            self.assertTrue(loop.is_alive())
            ended = time.monotonic()
            sway.returncode = 1
            loop.join(5)
            self.assertFalse(loop.is_alive())
            self.assertLess(time.monotonic() - ended, 3)
            self.assertEqual(result, [1])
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


class ReachesDisplaysTest(unittest.TestCase):
    def check(self, links, tmps):
        """links: path -> namespace link (missing: OSError); tmps: path ->
        (device, inode) (missing: OSError)."""
        def readlink(path):
            if path not in links:
                raise OSError(path)
            return links[path]

        def stat(path):
            if path not in tmps:
                raise OSError(path)
            return os.stat_result((0, tmps[path][1], tmps[path][0], 1, 0, 0, 0, 0, 0, 0))
        with mock.patch.object(gd.os, 'readlink', readlink), mock.patch.object(gd.os, 'stat', stat):
            return gd.reaches_displays(42, proc='/proc')

    def test_same_network_namespace_reaches_the_abstract_socket(self):
        self.assertTrue(self.check({'/proc/42/ns/net': 'net:[1]', '/proc/self/ns/net': 'net:[1]'}, {}))

    def test_another_network_namespace_needs_the_same_tmp(self):
        links = {'/proc/42/ns/net': 'net:[2]', '/proc/self/ns/net': 'net:[1]'}
        self.assertTrue(self.check(links, {'/tmp': (8, 100), '/proc/42/root/tmp': (8, 100)}))
        # PrivateTmp=yes: another directory on /tmp.
        self.assertFalse(self.check(links, {'/tmp': (8, 100), '/proc/42/root/tmp': (8, 555)}))
        self.assertFalse(self.check(links, {'/tmp': (8, 100)}))

    def test_unknown_namespace_lets_the_requester_try(self):
        self.assertTrue(self.check({}, {}))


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


class SetModeTest(unittest.TestCase):
    def test_each_output_keeps_its_own_place(self):
        broker = gd.Broker.__new__(gd.Broker)
        broker.outputs = ['Virtual-1', 'Virtual-2', 'Virtual-3']
        calls = []

        class Done:
            returncode = 0
        broker.swaymsg = lambda *args: calls.append(args) or Done
        broker.set_mode('Virtual-1', 1523, 1106)
        broker.set_mode('Virtual-3', 8192, 8192)
        self.assertEqual(calls, [
            ('output', 'Virtual-1', 'enable', 'position', '0', '0', 'mode', '--custom', '1523x1106'),
            ('output', 'Virtual-3', 'enable', 'position', str(2 * gd.SIZE_LIMIT), '0', 'mode', '--custom', '8192x8192'),
        ])


class RepeatEdgeTest(unittest.TestCase):
    def test_fills_the_new_strips_with_the_last_column_and_row(self):
        # A pixmap as rows of values, with copy_area as the server does it.
        cells = [[(x, y) if x < 3 and y < 2 else None for x in range(11)] for y in range(6)]

        class Picture:
            def copy_area(self, gc, source, sx, sy, w, h, dx, dy):
                block = [row[sx:sx + w] for row in cells[sy:sy + h]]
                for j, row in enumerate(block):
                    cells[dy + j][dx:dx + w] = row
        picture = Picture()
        gd.repeat_edge(picture, None, 3, 2, 11, 6)
        for y in range(6):
            for x in range(11):
                self.assertEqual(cells[y][x], (min(x, 2), min(y, 1)), (x, y))


class SwitchModeTest(unittest.TestCase):
    """switch_mode against a stand-in for python-xlib that logs requests."""

    def setUp(self):
        import sys
        import types
        log = self.log = []
        self.status = 0
        test = self

        class SetCrtcConfig:
            def __init__(self, display, opcode, defer, **fields):
                assert defer
                log.append(('switch', fields['mode'], fields['outputs']))
                self.status = test.status

            def reply(self):
                log.append('reply')

        xlib = types.ModuleType('Xlib')
        xlib.X = types.SimpleNamespace(IncludeInferiors=1, CurrentTime=0, InputOutput=1, CopyFromParent=0, Unsorted=0)
        ext = types.ModuleType('Xlib.ext')
        ext.randr = types.SimpleNamespace(extname='RANDR', SetCrtcConfig=SetCrtcConfig)
        ext.shape = types.SimpleNamespace(SO=types.SimpleNamespace(Set=0), SK=types.SimpleNamespace(Input=2))
        self.saved = {name: sys.modules.get(name) for name in ('Xlib', 'Xlib.ext')}
        sys.modules.update({'Xlib': xlib, 'Xlib.ext': ext})

    def tearDown(self):
        import sys
        for name, module in self.saved.items():
            if module is None:
                sys.modules.pop(name, None)
            else:
                sys.modules[name] = module

    def display(self, width, height, shape=True):
        from types import SimpleNamespace as NS
        log = self.log

        class Pixmap:
            def copy_area(self, gc, source, *area):
                log.append(('copy', 'screen' if source is root else 'edge', area))

            def free(self):
                log.append('free')

        class Window:
            def shape_rectangles(self, operation, kind, ordering, x, y, rectangles):
                log.append(('input', kind, rectangles))

            def map(self):
                log.append('map')

            def destroy(self):
                log.append('destroy')

        class Root:
            def xrandr_get_screen_resources(self):
                return NS(modes=[NS(id=7, name_length=14, width=1523, height=1106),
                                 NS(id=9, name_length=14, width=1400, height=1000)],
                          mode_names='mode-1523x1106mode-1400x1000', outputs=[63], config_timestamp=5)

            def get_geometry(self):
                return NS(width=width, height=height, depth=24)

            def create_pixmap(self, w, h, depth):
                log.append(('pixmap', w, h, depth))
                return Pixmap()

            def create_gc(self, **values):
                return NS(free=lambda: None)

            def copy_area(self, gc, source, *area):
                log.append(('back', area))

            def create_window(self, x, y, w, h, border, depth, kind, visual, background_pixmap, override_redirect):
                assert isinstance(background_pixmap, Pixmap)
                log.append(('cover', x, y, w, h, override_redirect))
                return Window()

        root = Root()
        return NS(screen=lambda: NS(root=root), display=NS(get_extension_major=lambda name: 140),
                  has_extension=lambda name: shape and name == 'SHAPE',
                  xrandr_get_output_info=lambda output, stamp: NS(name='XWAYLAND0', crtc=62),
                  xrandr_get_crtc_info=lambda crtc, stamp: NS(x=0, y=0, rotation=1, outputs=[63]),
                  grab_server=lambda: log.append('grab'), ungrab_server=lambda: log.append('ungrab'),
                  flush=lambda: log.append('flush'))

    def test_a_smaller_size_holds_the_picture_over_the_switch(self):
        cover = gd.switch_mode(self.display(1523, 1106), 'XWAYLAND0', 'mode-1400x1000')
        self.assertIsNotNone(cover)
        self.assertEqual(self.log, ['grab', ('pixmap', 1523, 1106, 24), ('copy', 'screen', (0, 0, 1523, 1106, 0, 0)),
                                    ('cover', 0, 0, 1523, 1106, True), ('input', 2, []), 'map',
                                    ('switch', 9, [63]), ('back', (0, 0, 1400, 1000, 0, 0)),
                                    'free', 'ungrab', 'flush', 'reply'])

    def test_a_larger_size_covers_the_new_strips_too(self):
        gd.switch_mode(self.display(1400, 1000), 'XWAYLAND0', 'mode-1523x1106')
        self.assertEqual(self.log[:3], ['grab', ('pixmap', 1523, 1106, 24), ('copy', 'screen', (0, 0, 1400, 1000, 0, 0))])
        edges = [entry[2] for entry in self.log if entry[:2] == ('copy', 'edge')]
        self.assertEqual(edges[0], (1399, 0, 1, 1000, 1400, 0))
        self.assertEqual(sum(e[2] for e in edges if e[1] == 0 and e[3] == 1000), 123)
        self.assertEqual(sum(e[3] for e in edges if e[0] == 0 and e[2] == 1523), 106)
        # The screen is drawn at its new size in the batch, so Xwayland's
        # buffer of that size goes out with the switch.
        self.assertEqual(self.log[-9:], [('cover', 0, 0, 1523, 1106, True), ('input', 2, []), 'map',
                                         ('switch', 7, [63]), ('back', (0, 0, 1523, 1106, 0, 0)),
                                         'free', 'ungrab', 'flush', 'reply'])

    def test_without_shape_the_cover_still_holds_the_picture(self):
        gd.switch_mode(self.display(1523, 1106, shape=False), 'XWAYLAND0', 'mode-1400x1000')
        self.assertNotIn(('input', 2, []), self.log)
        self.assertIn('map', self.log)

    def test_the_same_size_takes_the_picture_along_in_one_batch(self):
        cover = gd.switch_mode(self.display(1523, 1106), 'XWAYLAND0', 'mode-1523x1106')
        self.assertIsNone(cover)
        whole = (0, 0, 1523, 1106, 0, 0)
        self.assertEqual(self.log, ['grab', ('pixmap', 1523, 1106, 24), ('copy', 'screen', whole), ('switch', 7, [63]),
                                    ('back', whole), 'free', 'ungrab', 'flush', 'reply'])

    def test_a_refused_switch_takes_the_cover_away(self):
        self.status = 1
        with self.assertRaisesRegex(RuntimeError, r'XWAYLAND0 refused mode-1400x1000 \(RandR status 1\)'):
            gd.switch_mode(self.display(1523, 1106), 'XWAYLAND0', 'mode-1400x1000')
        self.assertEqual(self.log[-3:], ['reply', 'destroy', 'flush'])

    def test_unknown_names(self):
        with self.assertRaisesRegex(ValueError, 'no mode mode-1x1'):
            gd.switch_mode(self.display(1523, 1106), 'XWAYLAND0', 'mode-1x1')
        with self.assertRaisesRegex(ValueError, 'no output VNC-0'):
            gd.switch_mode(self.display(1523, 1106), 'VNC-0', 'mode-1400x1000')
        self.assertEqual(self.log, [])


class WaitOutputTest(unittest.TestCase):
    """wait_output against a stand-in display whose events are a list."""

    def setUp(self):
        import sys
        import types
        xlib = types.ModuleType('Xlib')
        xlib.X = types.SimpleNamespace(PropertyNotify=28, PropertyNewValue=0, PropertyDelete=1, AnyPropertyType=0)
        self.saved = sys.modules.get('Xlib')
        sys.modules['Xlib'] = xlib

    def tearDown(self):
        import sys
        if self.saved is None:
            sys.modules.pop('Xlib', None)
        else:
            sys.modules['Xlib'] = self.saved

    def run_wait(self, events, values, limit=5):
        from types import SimpleNamespace as NS
        events = [NS(type=28, atom=atom, state=state) for atom, state in events]
        values = list(values)
        root = NS(get_full_property=lambda atom, kind: NS(value=values.pop(0)),
                  get_geometry=lambda: NS(width=1400, height=1000))
        d = NS(intern_atom=lambda name: 77 if name == 'CAGE_OUTPUT_SIZE' else 0,
               pending_events=lambda: len(events), next_event=lambda: events.pop(0), fileno=lambda: -1)
        return gd.wait_output(d, root, limit), events, values

    def test_ends_when_the_output_reports_the_screens_size(self):
        done, events, values = self.run_wait([(5, 0), (77, 1), (77, 0), (77, 0), (77, 0)], [b'1523x1106', '1400x1000', b'1300x900'])
        self.assertTrue(done)
        # Other properties and a deletion are not read; it stops at the match.
        self.assertEqual((len(events), values), (1, [b'1300x900']))

    def test_gives_up_after_the_limit(self):
        import select
        waits = []
        saved = select.select
        select.select = lambda r, w, x, timeout: waits.append(timeout) or ([], [], [])
        try:
            done, _, _ = self.run_wait([(77, 0)], [b'1523x1106'], limit=0.05)
        finally:
            select.select = saved
        self.assertFalse(done)
        self.assertTrue(waits and all(0 < wait <= 0.05 for wait in waits))


if __name__ == '__main__':
    unittest.main()
