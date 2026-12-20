#!/usr/bin/python3
"""Desktops on the virtio-gpu outputs, one rootful Xwayland per desktop.

  gpu-display serve
      Root service. Runs seatd and sway as the gpu-display account, which
      alone owns the outputs and sway's socket, and answers requests on
      /run/gpu-display/broker.sock from members of the gpu-desktops group: each
      request gets a free output and an Xwayland on it for as long as the
      request's connection stays open. Each size the requester reports there
      becomes the output's mode, and is answered once the output has it.
      /run/gpu-display/heads.json lists the outputs in use, and says whether
      they are accelerated: on a device with 3D (virgl) sway and Xwayland
      draw on the host's GPU and sway shows Xwayland's buffers as they are;
      on the 2D device both draw in memory (pixman, shared memory) and QEMU
      shows what sway composed. Before it starts sway it lets programs cache
      the host's buffers, where the device has a window onto them
      (cache_blob_window).

  gpu-display x XTIGERVNC-ARGUMENTS...
      For a desktop session, with Xtigervnc's arguments: the display and
      its -geometry, -displayfd, -auth, -rfbport/-localhost or -rfbunixpath,
      -SecurityTypes and -PasswordFile. Gets a display on a GPU output that
      admits whom Xtigervnc would (the -auth cookies, or every local user
      without -auth), and serves the viewer's input on the VNC address
      (display-input) under the desktop name gpu-head-N, N the output's
      index. The output's mode follows the display's size, and the display
      fits its picture to the output again each time. Without a free GPU
      output it becomes Xtigervnc with the same arguments.

  gpu-display mode OUTPUT MODE
      Switches OUTPUT of the display in DISPLAY to the mode named MODE, as
      `xrandr --output OUTPUT --mode MODE` does. Through a size change the
      screen's picture stays over it (switch_mode) until the display's
      output reports taking the new size (wait_output), at most COVER_LIMIT
      seconds; the command returns at once.
"""
import binascii
import importlib.machinery
import importlib.util
import json
import os
import re
import select
import signal
import socket
import struct
import subprocess
import sys
import threading
import time

RUN = '/run/gpu-display'
BROKER = RUN + '/broker.sock'
HEADS = RUN + '/heads.json'
DISPLAY_USER = 'gpu-display'
CLIENT_GROUP = 'gpu-desktops'
NO_GPU = 3
XTIGERVNC = '/usr/bin/Xtigervnc'
SIZE_LIMIT = 8192
GEOMETRY = re.compile(r'^([1-9][0-9]{2,4})x([1-9][0-9]{2,4})$')
COOKIE = re.compile(r'^[0-9a-f]{32}$')
HERE = os.path.dirname(os.path.realpath(__file__))
try:
    import grp
    import pwd
except ImportError:  # the tests run on other systems too
    grp = pwd = None


def geometry(text):
    m = GEOMETRY.match(str(text))
    if not m:
        return None
    width, height = int(m.group(1)), int(m.group(2))
    if width > SIZE_LIMIT or height > SIZE_LIMIT:
        return None
    return width, height


def connectors(root='/sys/class/drm'):
    """virtio-gpu connectors (Virtual-N), in output order."""
    found = []
    try:
        names = os.listdir(root)
    except OSError:
        return found
    for name in names:
        m = re.match(r'^card[0-9]+-(Virtual-([0-9]+))$', name)
        if m:
            found.append((int(m.group(2)), m.group(1)))
    return [name for _, name in sorted(found)]


# DRM_IOCTL_VIRTGPU_GETPARAM (_IOWR('d', 0x43, 16 bytes)) for
# VIRTGPU_PARAM_3D_FEATURES.
VIRTGPU_GETPARAM = 0xc0106443
VIRTGPU_PARAM_3D_FEATURES = 1


def accelerated(root='/dev/dri'):
    """Whether the virtio-gpu device has 3D (virgl): asked of its render
    node. False for the 2D device, and where no render node answers."""
    try:
        names = sorted(n for n in os.listdir(root) if n.startswith('renderD'))
    except OSError:
        return False
    if not names:
        return False
    import ctypes
    import fcntl
    for name in names:
        try:
            fd = os.open(os.path.join(root, name), os.O_RDWR | os.O_CLOEXEC)
        except OSError:
            continue
        try:
            value = ctypes.c_uint32(0)
            fcntl.ioctl(fd, VIRTGPU_GETPARAM, struct.pack('QQ', VIRTGPU_PARAM_3D_FEATURES, ctypes.addressof(value)))
            return value.value != 0
        except OSError:
            continue  # not a virtio-gpu device
        finally:
            os.close(fd)
    return False


def blob_window(root='/sys/bus/pci/devices'):
    """The (start, size) of the virtio-gpu device's window onto the host's
    buffers (shared memory region 1, host visible), from its PCI
    capabilities. None on a device without one, and without a device."""
    try:
        devices = sorted(os.listdir(root))
    except OSError:
        return None
    for device in devices:
        directory = os.path.join(root, device)
        try:
            with open(os.path.join(directory, 'config'), 'rb') as f:
                config = f.read()
            with open(os.path.join(directory, 'resource')) as f:
                bars = [int(line.split()[0], 16) for line in f]
        except (OSError, ValueError, IndexError):
            continue
        if config[:4] != b'\xf4\x1a\x50\x10' or len(config) < 256:  # 1af4:1050
            continue
        at, seen = config[0x34] & 0xfc, set()
        while at >= 0x40 and at not in seen:
            seen.add(at)
            capability = config[at:at + 24]
            # struct virtio_pci_cap64: VIRTIO_PCI_CAP_SHARED_MEMORY_CFG is 8.
            if len(capability) == 24 and capability[0] == 9 and capability[2] >= 24 and capability[3] == 8 and capability[5] == 1:
                bar = capability[4]
                low, size, high, size_high = struct.unpack('<4I', capability[8:24])
                if bar < len(bars) and bars[bar] and size | size_high << 32:
                    return bars[bar] + (low | high << 32), size | size_high << 32
            at = config[at + 1] & 0xfc
    return None


MTRR = re.compile(r'^reg(\d+): base=0x([0-9a-f]+) \(\s*\d+MB\), size=\s*(\d+)([KM])B, count=\d+: (\S+)$')


def cache_blob_window(root='/sys/bus/pci/devices', mtrr='/proc/mtrr', log=lambda text: print(text, file=sys.stderr, flush=True)):
    """Lets the guest cache the host's buffers it maps.

    The firmware marks its whole 64-bit PCI range uncachable in one memory
    type register, and the kernel then maps the host's buffers uncached
    whatever the device says of them: a program that writes to a mapped
    buffer becomes some 50 times slower. Without that register the device's
    word counts. Every other device in the range stays uncached: its driver
    maps it so in the page tables. Done before anything draws, as a mapping
    keeps the type it was made with.

    Only the one uncachable register that holds the whole window goes. A
    device without a window, and registers that are laid out otherwise, are
    left as they are. True when the register went."""
    window = blob_window(root)
    if window is None:
        return False
    start, size = window
    shown = f'the window onto the host buffers at 0x{start:x}, {size >> 20} MiB'
    try:
        with open(mtrr) as f:
            lines = f.read().splitlines()
    except OSError as error:
        log(f'{shown}: memory types not read ({error}); left as they are')
        return False
    over, unknown = [], []
    for line in lines:
        m = MTRR.match(line)
        if not m:
            unknown.append(line)
            continue
        base, length = int(m.group(2), 16), int(m.group(3)) << (10 if m.group(4) == 'K' else 20)
        if m.group(5) == 'uncachable' and base < start + size and start < base + length:
            over.append((int(m.group(1)), base, length))
    if unknown:
        log(f'{shown}: memory types left as they are, unknown line {unknown[0]!r}')
        return False
    if not over:
        return False
    number, base, length = over[0]
    if len(over) > 1 or base > start or base + length < start + size or base < 1 << 32:
        log(f'{shown}: memory types left as they are, no single uncachable register above 4 GiB holds it: {"; ".join(lines)}')
        return False
    try:
        with open(mtrr, 'w') as f:
            f.write(f'disable={number}\n')
        with open(mtrr) as f:
            left = any(line.startswith(f'reg{number:02d}:') for line in f.read().splitlines())
    except OSError as error:
        log(f'{shown}: register {number} not cleared ({error}); programs that map buffers are slow')
        return False
    if left:
        log(f'{shown}: register {number} is still set after clearing it; programs that map buffers are slow')
        return False
    log(f'{shown}: cached now, uncachable register {number} (0x{base:x}, {length >> 20} MiB) cleared')
    return True


def clear_sockets(directory):
    """Removes what an earlier run left in the outputs' runtime directory:
    its sway and Wayland sockets, which would be taken for this run's, and
    its displays' authority files. Logs stay."""
    for name in os.listdir(directory):
        if name.startswith(('sway-ipc.', 'wayland-', 'auth-')):
            try:
                os.unlink(os.path.join(directory, name))
            except OSError:
                pass


def reaches_displays(pid, proc='/proc'):
    """Whether the process pid can connect to a display this service
    starts: Xwayland listens on an abstract socket, which only its network
    namespace reaches, and on a file in /tmp/.X11-unix, which only a
    process that sees this /tmp reaches. A systemd unit with
    NetworkNamespacePath= and PrivateTmp=yes reaches neither. True when
    that cannot be told: the requester then finds out itself (run_x)."""
    try:
        if os.readlink(f'{proc}/{pid}/ns/net') == os.readlink(f'{proc}/self/ns/net'):
            return True
    except OSError:
        return True
    try:
        mine, theirs = os.stat('/tmp'), os.stat(f'{proc}/{pid}/root/tmp')
    except OSError:
        return False
    return (mine.st_dev, mine.st_ino) == (theirs.st_dev, theirs.st_ino)


def sd_notify(message):
    address = os.environ.get('NOTIFY_SOCKET')
    if not address:
        return
    if address.startswith('@'):
        address = '\0' + address[1:]
    with socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM) as s:
        s.sendto(message.encode(), address)


# sway only shows the Xwayland windows: it starts no Xwayland of its own.
SWAY_CONFIG = '''output * bg #000000 solid_color
output * scale 1
default_border none
xwayland disable
for_window [app_id=".*"] fullscreen enable
'''


class Lines:
    """A connection's lines. None is held back from select(): a line that
    arrived together with the one before it is the next one read."""

    def __init__(self, conn):
        self.conn = conn
        self.held = b''

    def next(self, waiting=lambda: True, limit=4096):
        """The next line, or None: the connection ended, the line is over
        the limit, or waiting() turned false (asked once a second)."""
        while b'\n' not in self.held:
            if len(self.held) > limit:
                return None
            ready, _, _ = select.select([self.conn], [], [], 1)
            if not waiting():
                return None
            if not ready:
                continue
            try:
                chunk = self.conn.recv(4096)
            except OSError:
                return None
            if not chunk:
                return None
            self.held += chunk
        line, _, self.held = self.held.partition(b'\n')
        return line


class Broker:
    def __init__(self):
        self.user = pwd.getpwnam(DISPLAY_USER)
        self.runtime = os.path.join(RUN, 'display')
        self.outputs = connectors()
        if not self.outputs:
            print('no virtio-gpu outputs (Virtual-N under /sys/class/drm)', file=sys.stderr, flush=True)
            sys.exit(NO_GPU)
        self.accelerated = accelerated()
        self.heads = {}  # index -> request dict
        self.lock = threading.Lock()
        self.children = []
        # The programs every output needs, by name: once one exits, the
        # service ends (accept).
        self.needed = {}
        self.stopping = False

    def as_display(self, args, env=None, **kw):
        base = {'PATH': '/usr/sbin:/usr/bin:/sbin:/bin', 'HOME': self.runtime, 'XDG_RUNTIME_DIR': self.runtime}
        base.update(env or {})
        return subprocess.Popen(self.drop() + args, env=base, **kw)

    def drop(self):
        return ['setpriv', f'--reuid={self.user.pw_uid}', f'--regid={self.user.pw_gid}', '--init-groups', '--']

    def log(self, name):
        return open(os.path.join(self.runtime, name), 'ab')

    def start(self):
        os.makedirs(RUN, mode=0o755, exist_ok=True)
        os.makedirs(self.runtime, mode=0o700, exist_ok=True)
        os.chown(self.runtime, self.user.pw_uid, self.user.pw_gid)
        os.chmod(self.runtime, 0o700)
        clear_sockets(self.runtime)
        seat = '/run/seatd.sock'
        if not os.path.exists(seat):
            self.needed['seatd'] = subprocess.Popen(['seatd', '-u', DISPLAY_USER, '-g', DISPLAY_USER],
                                                    env={'PATH': '/usr/sbin:/usr/bin:/sbin:/bin', 'SEATD_VTBOUND': '0'},
                                                    stdout=self.log('seatd.log'), stderr=subprocess.STDOUT)
            self.children.append(self.needed['seatd'])
            for _ in range(100):
                if os.path.exists(seat):
                    break
                time.sleep(.05)
        config = os.path.join(self.runtime, 'sway.conf')
        with open(config, 'w') as f:
            f.write(SWAY_CONFIG)
        os.chown(config, self.user.pw_uid, self.user.pw_gid)
        self.sway = self.as_display(['sway', '-c', config],
                                    env={'LIBSEAT_BACKEND': 'seatd', 'WLR_RENDERER': 'gles2' if self.accelerated else 'pixman',
                                         'WLR_LIBINPUT_NO_DEVICES': '1'},
                                    stdout=self.log('sway.log'), stderr=subprocess.STDOUT)
        self.children.append(self.sway)
        self.needed['sway'] = self.sway
        for _ in range(200):
            names = os.listdir(self.runtime)
            wayland = [n for n in names if re.match(r'^wayland-[0-9]+$', n)]
            ipc = [n for n in names if n.startswith('sway-ipc.')]
            if wayland and ipc:
                self.wayland, self.ipc = wayland[0], os.path.join(self.runtime, ipc[0])
                break
            if self.sway.poll() is not None:
                raise SystemExit(f'sway exited with {self.sway.returncode}; see {self.runtime}/sway.log')
            time.sleep(.05)
        else:
            raise SystemExit(f'sway did not open its sockets within 10 s; see {self.runtime}/sway.log')
        for output in self.outputs:
            self.swaymsg('output', output, 'disable')
        self.write_heads()

    def write_heads(self):
        data = {'outputs': len(self.outputs), 'accelerated': self.accelerated, 'heads': [
            {'head': i, 'output': self.outputs[i], 'display': r['display'], 'user': r['user'], 'width': r['width'], 'height': r['height']}
            for i, r in sorted(self.heads.items()) if r['display'] is not None]}
        temporary = HEADS + '.tmp'
        with open(temporary, 'w') as f:
            json.dump(data, f)
        os.chmod(temporary, 0o644)
        os.replace(temporary, HEADS)

    def swaymsg(self, *args):
        return subprocess.run(self.drop() + ['swaymsg', '-s', self.ipc, '--'] + list(args), capture_output=True, text=True, timeout=10)

    def set_mode(self, output, width, height):
        # Each output keeps a place of its own in sway's layout, wide enough
        # for any size: left to arrange them side by side, an output that
        # grows would cover its neighbour until sway moves that one along,
        # and show the neighbour's windows in the frames between.
        x = self.outputs.index(output) * SIZE_LIMIT
        result = self.swaymsg('output', output, 'enable', 'position', str(x), '0', 'mode', '--custom', f'{width}x{height}')
        if result.returncode != 0:
            raise RuntimeError(f'sway refused {width}x{height} on {output}: {(result.stderr or result.stdout).strip()}')

    def serve(self):
        try:
            os.unlink(BROKER)
        except FileNotFoundError:
            pass
        listener = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        listener.bind(BROKER)
        os.chown(BROKER, 0, grp.getgrnam(CLIENT_GROUP).gr_gid)
        os.chmod(BROKER, 0o660)
        listener.listen(16)
        signal.signal(signal.SIGTERM, lambda *_: setattr(self, 'stopping', True))
        sd_notify('READY=1')
        self.stop(self.accept(listener))

    def accept(self, listener):
        """Serves requests until a stop is asked for (0) or sway or seatd
        has exited (1), and notices either within a second. Without them no
        output shows anything and no display can start, while this process
        alone keeps the unit active: ending it with a failure has systemd
        start the outputs again (Restart=on-failure), and ends every
        request's connection, so each desktop's gpu-display x ends too.
        Python runs a signal's handler in this thread only, between its own
        steps: a signal the kernel hands to another thread would leave an
        accept() without a time limit asleep, and the service running until
        systemd gives up on the stop (90 s of a shutdown)."""
        listener.settimeout(1)
        while not self.stopping:
            ended = [f'{name} exited with {child.returncode}' for name, child in self.needed.items() if child.poll() is not None]
            if ended:
                print(f'{", ".join(ended)}; see {self.runtime}; the service ends to be started again', file=sys.stderr, flush=True)
                return 1
            try:
                conn, _ = listener.accept()
            except (socket.timeout, InterruptedError):
                continue
            conn.settimeout(None)
            threading.Thread(target=self.handle, args=(conn,), daemon=True).start()
        return 0

    def stop(self, status=0):
        for child in self.children:
            child.terminate()
        # At once: the requests' threads are not waited for.
        os._exit(status)

    def handle(self, conn):
        head = None
        try:
            pid, uid, _ = struct.unpack('3i', conn.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, struct.calcsize('3i')))
            user = pwd.getpwuid(uid).pw_name
            if not reaches_displays(pid):
                raise RuntimeError(f'process {pid} has another network namespace and another /tmp: '
                                   'it could not connect to a display started here')
            lines = Lines(conn)
            deadline = time.monotonic() + 10
            request = json.loads(lines.next(lambda: time.monotonic() < deadline) or b'{}')
            if not isinstance(request, dict):
                raise ValueError('a request is a JSON object')
            head, xwayland = self.open(request, user)
            conn.sendall(json.dumps({'display': self.heads[head]['display'], 'head': head, 'output': self.outputs[head]}).encode() + b'\n')
            self.follow(conn, lines, head, xwayland)
        except Exception as error:  # one request's failure must not end the service
            print(f'request failed: {error}', file=sys.stderr, flush=True)
            try:
                conn.sendall(json.dumps({'error': str(error)}).encode() + b'\n')
            except OSError:
                pass
        finally:
            if head is not None:
                self.close(head)
            conn.close()

    def open(self, request, user):
        size = geometry(request.get('geometry', ''))
        if not size:
            raise ValueError(f'geometry must be WxH, at most {SIZE_LIMIT} each')
        wanted = request.get('display')
        if wanted is not None and not (isinstance(wanted, int) and 1 <= wanted <= 999):
            raise ValueError('display must be a number from 1 to 999')
        cookies = request.get('cookies') or []
        if not isinstance(cookies, list) or len(cookies) > 16 or not all(isinstance(c, str) and COOKIE.match(c) for c in cookies):
            raise ValueError('cookies must be up to 16 MIT-MAGIC-COOKIE-1 values in hex')
        with self.lock:
            free = [i for i in range(len(self.outputs)) if i not in self.heads]
            if not free:
                raise RuntimeError(f'all {len(self.outputs)} GPU outputs are in use')
            head = free[0]
            self.heads[head] = {'display': None, 'user': user, 'width': size[0], 'height': size[1], 'process': None}
        try:
            output = self.outputs[head]
            self.set_mode(output, *size)
            args = ['Xwayland', '-fullscreen', '-output', output, '-geometry', f'{size[0]}x{size[1]}', '-nolisten', 'tcp', '-noreset']
            if not self.accelerated:
                # Without 3D Xwayland would set up its GL drawing on Mesa's
                # software rasterizer and hand sway buffers it cannot show
                # directly anyway.
                args.append('-shm')
            auth = None
            if cookies:
                auth = os.path.join(self.runtime, f'auth-{head}')
                with open(auth, 'wb') as f:
                    for cookie in cookies:
                        f.write(xauth_entry(binascii.unhexlify(cookie)))
                os.chown(auth, self.user.pw_uid, self.user.pw_gid)
                os.chmod(auth, 0o600)
                args += ['-auth', auth]
            else:
                # Xtigervnc without -auth admits every local user from the
                # start: so does this display, before anyone can connect.
                args += ['-ac']
            read_fd = write_fd = None
            if wanted:
                args.insert(1, f':{wanted}')
            else:
                read_fd, write_fd = os.pipe()
                args += ['-displayfd', str(write_fd)]
            xwayland = self.as_display(args, env={'WAYLAND_DISPLAY': self.wayland}, pass_fds=(write_fd,) if write_fd else (),
                                       stdout=self.log(f'xwayland-{head}.log'), stderr=subprocess.STDOUT)
            self.heads[head]['process'] = xwayland
            if write_fd:
                os.close(write_fd)
                display = read_display(read_fd, xwayland)
            else:
                display = wanted
            wait_socket(display, xwayland)
            if auth:
                # The requester's account too, which has the cookie anyway:
                # its input server connects before the session's Xauthority
                # names this display. Xwayland's own account sets this with
                # the cookie, whose records hold for any display.
                grant = f'+si:localuser:{user}'
                env = {'DISPLAY': f':{display}', 'PATH': '/usr/bin:/bin', 'XAUTHORITY': auth}
                result = subprocess.run(self.drop() + ['xhost', grant], env=env, capture_output=True, text=True, timeout=10)
                if result.returncode != 0:
                    raise RuntimeError(f'xhost {grant} failed on :{display}: {result.stderr.strip()}')
        except Exception:
            self.close(head)
            raise
        with self.lock:
            self.heads[head]['display'] = display
            self.write_heads()
        return head, xwayland

    def follow(self, conn, lines, head, xwayland):
        """Until the requester or Xwayland ends: apply the sizes it reports, and say so."""
        while True:
            line = lines.next(lambda: xwayland.poll() is None)
            if line is None:
                return
            try:
                size = geometry(json.loads(line).get('size', ''))
            except (ValueError, AttributeError):
                size = None
            if not size:
                continue
            if size != (self.heads[head]['width'], self.heads[head]['height']):
                try:
                    self.set_mode(self.outputs[head], *size)
                except (RuntimeError, subprocess.TimeoutExpired) as error:
                    print(error, file=sys.stderr, flush=True)
                    continue
                with self.lock:
                    self.heads[head]['width'], self.heads[head]['height'] = size
                    self.write_heads()
            # The output has this size now: the display can fit its picture
            # to it.
            try:
                conn.sendall(json.dumps({'size': '%dx%d' % size}).encode() + b'\n')
            except OSError:
                return

    def close(self, head):
        process = self.heads.get(head, {}).get('process')
        if process and process.poll() is None:
            process.terminate()
            try:
                process.wait(5)
            except subprocess.TimeoutExpired:
                process.kill()
        try:
            self.swaymsg('output', self.outputs[head], 'disable')
        except subprocess.TimeoutExpired:
            pass
        try:
            os.unlink(os.path.join(self.runtime, f'auth-{head}'))
        except FileNotFoundError:
            pass
        with self.lock:
            self.heads.pop(head, None)
            self.write_heads()


def xauth_entry(cookie):
    """An Xauthority record for any display, as the server's -auth file."""
    def field(data):
        return struct.pack('>H', len(data)) + data
    return struct.pack('>H', 0xffff) + field(b'') + field(b'') + field(b'MIT-MAGIC-COOKIE-1') + field(cookie)


def read_xauthority(path):
    """MIT-MAGIC-COOKIE-1 values in an Xauthority file, in hex, without repeats."""
    cookies = []
    with open(path, 'rb') as f:
        data = f.read()
    position = 0
    try:
        while position < len(data):
            position += 2
            fields = []
            for _ in range(4):
                (length,) = struct.unpack_from('>H', data, position)
                position += 2
                fields.append(data[position:position + length])
                position += length
            if fields[2] == b'MIT-MAGIC-COOKIE-1' and len(fields[3]) == 16:
                value = binascii.hexlify(fields[3]).decode()
                if value not in cookies:
                    cookies.append(value)
    except struct.error:
        pass
    return cookies


def read_display(fd, process):
    data = b''
    deadline = time.monotonic() + 15
    try:
        while b'\n' not in data:
            if time.monotonic() > deadline or process.poll() is not None:
                raise RuntimeError('Xwayland did not report its display')
            ready, _, _ = select.select([fd], [], [], .2)
            if ready:
                chunk = os.read(fd, 64)
                if not chunk:
                    raise RuntimeError('Xwayland closed its display pipe')
                data += chunk
    finally:
        os.close(fd)
    return int(data.strip())


def wait_socket(display, process):
    path = f'/tmp/.X11-unix/X{display}'
    for _ in range(300):
        if os.path.exists(path):
            return
        if process.poll() is not None:
            raise RuntimeError(f'Xwayland :{display} exited with {process.returncode}')
        time.sleep(.05)
    raise RuntimeError(f'Xwayland :{display} did not open its socket within 15 s')


# Xtigervnc options that take a value; any other option with one is unknown.
VALUED = {'-geometry', '-depth', '-rfbport', '-rfbunixpath', '-rfbunixmode', '-auth', '-nolisten', '-SecurityTypes',
          '-PasswordFile', '-displayfd', '-rendernode', '-desktop', '-FrameRate', '-pixelformat', '-dpi'}
FLAGS = {'-localhost', '-AlwaysShared', '-NeverShared'}


class Unsupported(Exception):
    pass


def xvnc_arguments(argv):
    """The parts of an Xtigervnc command line a GPU display needs."""
    options, display = {}, None
    i = 0
    while i < len(argv):
        arg = argv[i]
        if re.match(r'^:[0-9]+$', arg):
            display = int(arg[1:])
        elif arg in FLAGS:
            options[arg] = True
        elif arg in VALUED:
            if i + 1 >= len(argv):
                raise Unsupported(f'{arg} needs a value')
            options[arg] = argv[i + 1]
            i += 1
        else:
            raise Unsupported(f'unknown Xtigervnc argument {arg}')
        i += 1
    size = geometry(options.get('-geometry', '1024x768'))
    if not size:
        raise Unsupported(f'geometry {options.get("-geometry")}')
    if '-rfbunixpath' in options:
        listen = 'unix:' + options['-rfbunixpath']
    elif options.get('-rfbport', '5900') != '-1':
        host = '127.0.0.1' if options.get('-localhost') else '0.0.0.0'
        listen = f'tcp:{host}:{int(options.get("-rfbport", "5900"))}'
    else:
        raise Unsupported('no VNC address')
    security = options.get('-SecurityTypes', 'VncAuth')
    if security not in ('VncAuth', 'None'):
        raise Unsupported(f'security types {security}')
    password = options.get('-PasswordFile') if security == 'VncAuth' else None
    if security == 'VncAuth' and not password:
        raise Unsupported('VncAuth without -PasswordFile')
    displayfd = int(options['-displayfd']) if '-displayfd' in options else None
    return {'display': display, 'size': size, 'listen': listen, 'password': password,
            'auth': options.get('-auth'), 'displayfd': displayfd}


def load_display_input():
    for name in ('display-input', 'display-input.py'):
        path = os.path.join(HERE, name)
        if os.path.exists(path):
            loader = importlib.machinery.SourceFileLoader('display_input', path)
            spec = importlib.util.spec_from_loader('display_input', loader)
            module = importlib.util.module_from_spec(spec)
            loader.exec_module(module)
            return module
    raise SystemExit(f'display-input is missing from {HERE}')


def run_x(argv):
    try:
        args = xvnc_arguments(argv)
    except (Unsupported, ValueError) as error:
        print(f'gpu-display: {error}', file=sys.stderr, flush=True)
        return NO_GPU
    if not os.path.exists(BROKER):
        return NO_GPU
    request = {'geometry': '%dx%d' % args['size']}
    if args['display'] is not None:
        request['display'] = args['display']
    if args['auth']:
        try:
            request['cookies'] = read_xauthority(args['auth'])
        except OSError as error:
            print(f'gpu-display: {error}', file=sys.stderr, flush=True)
            return NO_GPU
        if not request['cookies']:
            print(f'gpu-display: no MIT-MAGIC-COOKIE-1 in {args["auth"]}', file=sys.stderr, flush=True)
            return NO_GPU
    try:
        broker = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        broker.settimeout(30)
        broker.connect(BROKER)
        broker.sendall(json.dumps(request).encode() + b'\n')
        answers = broker.makefile('rb')
        reply = json.loads(answers.readline(4096) or b'{}')
    except (OSError, ValueError) as error:
        print(f'gpu-display: broker: {error}', file=sys.stderr, flush=True)
        return NO_GPU
    if 'display' not in reply:
        print(f'gpu-display: {reply.get("error", "no reply from the broker")}', file=sys.stderr, flush=True)
        return NO_GPU
    broker.settimeout(None)
    display, head = reply['display'], reply['head']
    os.environ['DISPLAY'] = f':{display}'
    module = load_display_input()
    password = module.read_password_file(args['password']) if args['password'] else None
    lock = threading.Lock()

    def report(width, height):
        with lock:
            try:
                broker.sendall(json.dumps({'size': f'{width}x{height}'}).encode() + b'\n')
            except OSError:
                pass

    try:
        server = module.Server(args['listen'], password, name=f'gpu-head-{head}', on_size=report)
    except Exception as error:
        # Input is served from this process, as is everything the session
        # starts on this display: one it cannot reach (another network
        # namespace and another /tmp than the service's) gets Xtigervnc
        # here instead. Closing the request ends the display on the output.
        print(f'gpu-display: cannot use display :{display}: {error!r}', file=sys.stderr, flush=True)
        answers.close()
        broker.close()
        os.environ.pop('DISPLAY', None)
        return NO_GPU
    # The caller learns the display once input is served, as from Xtigervnc.
    if args['displayfd'] is not None:
        os.write(args['displayfd'], f'{display}\n'.encode())
        os.close(args['displayfd'])

    def watch():
        # Each line: the output took a size this display reported. Xwayland
        # fits its picture to the output only when told (display-input).
        try:
            while True:
                line = answers.readline(4096)
                if not line:
                    break
                try:
                    took = geometry(json.loads(line).get('size', ''))
                except (ValueError, AttributeError):
                    took = None
                if took:
                    server.refit(took)
        except OSError:
            pass
        os.kill(os.getpid(), signal.SIGTERM)
    threading.Thread(target=watch, daemon=True).start()
    server.run()
    return 0


# The longest the picture stays over the screen after a size change, in
# seconds, when the display's output does not report taking the new size.
COVER_LIMIT = 1.0
# The root window's property where display-input puts the size the output
# took (display-input's OUTPUT_SIZE).
OUTPUT_SIZE = 'CAGE_OUTPUT_SIZE'


def repeat_edge(picture, gc, width, height, new_width, new_height):
    """Fills picture right of width and below height, up to new_width by
    new_height, with its last column and then its last row repeated: the
    first copy one pixel wide, each next one twice what is filled."""
    x = width
    while x < new_width:
        size = 1 if x == width else min(x - width, new_width - x)
        picture.copy_area(gc, picture, width - 1 if x == width else width, 0, size, height, x, 0)
        x += size
    y = height
    while y < new_height:
        size = 1 if y == height else min(y - height, new_height - y)
        picture.copy_area(gc, picture, 0, height - 1 if y == height else height, new_width, size, 0, y)
        y += size


def switch_mode(d, output_name, mode_name):
    """Switches the output named output_name of the display d (an
    Xlib.display.Display) to the mode named mode_name.

    A rootful Xwayland gives its screen a new, empty pixmap at every switch.
    At an unchanged size the output goes on showing what it showed, but the
    screen holds only what is drawn after the switch, and a copy of the
    screen, such as a later switch to a new size takes, is black elsewhere.
    So there the screen's picture, windows included, is copied aside and
    back onto the new screen in one batch with the switch: the server
    handles a client's queued requests one after another and hands its next
    picture to the compositor only after them. At a new size the screen is empty
    until each client has drawn again, and clients that draw with the GPU,
    such as Chromium, show black frames of their own for up to about 200 ms
    after their window takes the new size. So there a window of this
    client's, override-redirect and without input, holds the screen's
    picture over everything from before the switch, as large as the larger
    of the two sizes, the strips the old picture does not reach filled with
    its last column and row. The server paints it again within the switch.

    The picture also goes back onto the screen itself in the batch, at
    either size. Xwayland scales its screen onto the output through a
    viewport whose source takes the screen's new size at the switch, while
    a buffer of that size goes out only with the next drawing on the screen;
    a commit in between, such as the one Xwayland makes when the output then
    takes the new size, sends the larger source with the smaller buffer, and
    sway ends the connection (source rectangle out of buffer bounds). Under
    a compositing manager such as xcompmgr -n the server draws nothing onto
    the screen by itself, the cover included, until the manager paints
    again; drawn here, the new buffer goes out with the switch.
    Returns the cover window, or None at an unchanged size; it stays until
    destroyed or until d closes.
    """
    from Xlib import X
    from Xlib.ext import randr
    root = d.screen().root
    resources = root.xrandr_get_screen_resources()
    offset, mode = 0, None
    for candidate in resources.modes:
        if resources.mode_names[offset:offset + candidate.name_length] == mode_name:
            mode = candidate
        offset += candidate.name_length
    if mode is None:
        raise ValueError(f'no mode {mode_name}')
    for output in resources.outputs:
        info = d.xrandr_get_output_info(output, resources.config_timestamp)
        if info.name == output_name:
            break
    else:
        raise ValueError(f'no output {output_name}')
    if not info.crtc:
        raise ValueError(f'{output_name} has no CRTC')
    crtc = d.xrandr_get_crtc_info(info.crtc, resources.config_timestamp)
    screen = root.get_geometry()
    resized = (mode.width, mode.height) != (screen.width, screen.height)
    width, height = max(screen.width, mode.width), max(screen.height, mode.height)
    cover = None
    # As xrandr does; here it also keeps other clients' drawing out of the
    # time between the copy of the picture and the switch.
    d.grab_server()
    picture = root.create_pixmap(width, height, screen.depth)
    gc = root.create_gc(subwindow_mode=X.IncludeInferiors, graphics_exposures=False)
    picture.copy_area(gc, root, 0, 0, screen.width, screen.height, 0, 0)
    if resized:
        repeat_edge(picture, gc, screen.width, screen.height, width, height)
        cover = root.create_window(0, 0, width, height, 0, screen.depth, X.InputOutput, X.CopyFromParent,
                                   background_pixmap=picture, override_redirect=True)
        if d.has_extension('SHAPE'):
            from Xlib.ext import shape
            # Pointer events go to the windows below.
            cover.shape_rectangles(shape.SO.Set, shape.SK.Input, X.Unsorted, 0, 0, [])
        cover.map()
    # Queued with its reply read afterwards, so a copy back goes out with it.
    request = randr.SetCrtcConfig(display=d.display, opcode=d.display.get_extension_major(randr.extname), defer=True,
                                  crtc=info.crtc, timestamp=X.CurrentTime, config_timestamp=resources.config_timestamp,
                                  x=crtc.x, y=crtc.y, mode=mode.id, rotation=crtc.rotation, outputs=list(crtc.outputs))
    root.copy_area(gc, picture, 0, 0, mode.width, mode.height, 0, 0)
    # A window keeps its background.
    picture.free()
    gc.free()
    d.ungrab_server()
    d.flush()
    request.reply()
    if request.status != 0:
        if cover:
            cover.destroy()
            d.flush()
        raise RuntimeError(f'{output_name} refused {mode_name} (RandR status {request.status})')
    return cover


def run_mode(argv):
    if len(argv) != 2:
        print(__doc__, file=sys.stderr)
        return 2
    from Xlib import X, display, error
    try:
        d = display.Display()
    except error.DisplayError as failure:
        print(f'gpu-display: {failure}', file=sys.stderr, flush=True)
        return 1
    root = d.screen().root
    try:
        # Before the switch: the output's report can come before the child
        # below runs.
        root.change_attributes(event_mask=X.PropertyChangeMask)
        cover = switch_mode(d, argv[0], argv[1])
    except (ValueError, RuntimeError, error.XError) as failure:
        print(f'gpu-display: {failure}', file=sys.stderr, flush=True)
        d.close()
        return 1
    if cover is None:
        d.close()
        return 0
    # The caller goes on at once. A child keeps the connection, and with it
    # the window over the screen, away from the caller's output pipes; the
    # server destroys the window when the connection closes.
    if os.fork():
        os._exit(0)
    os.setsid()
    null = os.open(os.devnull, os.O_RDWR)
    for fd in (0, 1, 2):
        os.dup2(null, fd)
    try:
        wait_output(d, root, COVER_LIMIT)
    except error.XError:
        pass
    os._exit(0)


def wait_output(d, root, limit):
    """Waits, at most limit seconds, until OUTPUT_SIZE on root is set anew to
    the screen's size: the display's output took it. From the output's mode
    change on, the QEMU head that shows it keeps its last picture while the
    clients draw at the new size (patches/qemu/0007). Returns whether it was
    set. The caller has selected PropertyChangeMask on root."""
    import select
    from Xlib import X
    atom = d.intern_atom(OUTPUT_SIZE)
    deadline = time.monotonic() + limit
    while True:
        while d.pending_events():
            event = d.next_event()
            if event.type != X.PropertyNotify or event.atom != atom or event.state != X.PropertyNewValue:
                continue
            took = root.get_full_property(atom, X.AnyPropertyType)
            screen = root.get_geometry()
            value = took.value if took is not None else b''
            if isinstance(value, str):
                value = value.encode()
            if value == b'%dx%d' % (screen.width, screen.height):
                return True
        left = deadline - time.monotonic()
        if left <= 0:
            return False
        select.select([d.fileno()], [], [], left)


def main(argv=None):
    argv = sys.argv[1:] if argv is None else argv
    if argv[:1] == ['mode']:
        return run_mode(argv[1:])
    if argv[:1] == ['serve']:
        cache_blob_window()
        broker = Broker()
        broker.start()
        broker.serve()
        return 0
    if argv[:1] == ['x']:
        status = run_x(argv[1:])
        if status == NO_GPU:
            os.execv(XTIGERVNC, [XTIGERVNC] + argv[1:])
        return status
    print(__doc__, file=sys.stderr)
    return 2


if __name__ == '__main__':
    sys.exit(main())
