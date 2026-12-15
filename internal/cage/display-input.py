#!/usr/bin/python3
"""Serve viewer input for a display whose picture reaches the host directly.

An RFB 3.8 server that sends no pixels. Keys, pointer, clipboard text and
fences from a viewer reach the X display named by $DISPLAY through XTEST and
selections this process owns; the display's CLIPBOARD goes back to viewers
that ask for it. The framebuffer size it reports follows the root window,
the pointer's shape goes to viewers as a cursor update, and so does the
state of the keyboard's locks.

  display-input.py --listen unix:PATH [--password-file FILE]
  display-input.py --listen tcp:127.0.0.1:PORT --password-file FILE

A unix socket is created with mode 0600. FILE is a vncpasswd file; without
one, viewers connect with no authentication.
"""
import argparse
import hmac
import os
import selectors
import socket
import struct
import sys
import time
import zlib

TEXT_LIMIT = 2 * 1024 * 1024
WIRE_LIMIT = 8 * 1024 * 1024
INCR_CHUNK = 128 * 1024
# The root window's property with the size the display's output took last,
# set at each refit (gpu-display mode waits for it).
OUTPUT_SIZE = 'CAGE_OUTPUT_SIZE'

ENC_CURSOR = -239
ENC_DESKTOP_SIZE = -223
ENC_QEMU_KEY = -258
ENC_LED_STATE = -261
ENC_EXTENDED_DESKTOP_SIZE = -308
ENC_FENCE = -312
ENC_EXTENDED_MOUSE_BUTTONS = -316
ENC_EXTENDED_CLIPBOARD = -1063131698  # 0xC0A1E5CE
ENC_VMWARE_CURSOR = 0x574D5664

CURSOR_LIMIT = 256

# Lock state as viewers get it.
LED_SCROLL, LED_NUM, LED_CAPS = 1, 2, 4

CLIP_TEXT = 1
CLIP_CAPS = 1 << 24
CLIP_REQUEST = 1 << 25
CLIP_PEEK = 1 << 26
CLIP_NOTIFY = 1 << 27
CLIP_PROVIDE = 1 << 28
CLIP_ACTIONS = CLIP_CAPS | CLIP_REQUEST | CLIP_PEEK | CLIP_NOTIFY | CLIP_PROVIDE

# --- DES, for VNC authentication and vncpasswd files -----------------------

_PC1 = (57, 49, 41, 33, 25, 17, 9, 1, 58, 50, 42, 34, 26, 18, 10, 2, 59, 51, 43, 35, 27, 19, 11, 3,
        60, 52, 44, 36, 63, 55, 47, 39, 31, 23, 15, 7, 62, 54, 46, 38, 30, 22, 14, 6, 61, 53, 45, 37,
        29, 21, 13, 5, 28, 20, 12, 4)
_PC2 = (14, 17, 11, 24, 1, 5, 3, 28, 15, 6, 21, 10, 23, 19, 12, 4, 26, 8, 16, 7, 27, 20, 13, 2,
        41, 52, 31, 37, 47, 55, 30, 40, 51, 45, 33, 48, 44, 49, 39, 56, 34, 53, 46, 42, 50, 36, 29, 32)
_SHIFTS = (1, 1, 2, 2, 2, 2, 2, 2, 1, 2, 2, 2, 2, 2, 2, 1)
_IP = (58, 50, 42, 34, 26, 18, 10, 2, 60, 52, 44, 36, 28, 20, 12, 4, 62, 54, 46, 38, 30, 22, 14, 6,
       64, 56, 48, 40, 32, 24, 16, 8, 57, 49, 41, 33, 25, 17, 9, 1, 59, 51, 43, 35, 27, 19, 11, 3,
       61, 53, 45, 37, 29, 21, 13, 5, 63, 55, 47, 39, 31, 23, 15, 7)
_FP = (40, 8, 48, 16, 56, 24, 64, 32, 39, 7, 47, 15, 55, 23, 63, 31, 38, 6, 46, 14, 54, 22, 62, 30,
       37, 5, 45, 13, 53, 21, 61, 29, 36, 4, 44, 12, 52, 20, 60, 28, 35, 3, 43, 11, 51, 19, 59, 27,
       34, 2, 42, 10, 50, 18, 58, 26, 33, 1, 41, 9, 49, 17, 57, 25)
_E = (32, 1, 2, 3, 4, 5, 4, 5, 6, 7, 8, 9, 8, 9, 10, 11, 12, 13, 12, 13, 14, 15, 16, 17,
      16, 17, 18, 19, 20, 21, 20, 21, 22, 23, 24, 25, 24, 25, 26, 27, 28, 29, 28, 29, 30, 31, 32, 1)
_P = (16, 7, 20, 21, 29, 12, 28, 17, 1, 15, 23, 26, 5, 18, 31, 10,
      2, 8, 24, 14, 32, 27, 3, 9, 19, 13, 30, 6, 22, 11, 4, 25)
_S = (
    (14, 4, 13, 1, 2, 15, 11, 8, 3, 10, 6, 12, 5, 9, 0, 7, 0, 15, 7, 4, 14, 2, 13, 1, 10, 6, 12, 11, 9, 5, 3, 8,
     4, 1, 14, 8, 13, 6, 2, 11, 15, 12, 9, 7, 3, 10, 5, 0, 15, 12, 8, 2, 4, 9, 1, 7, 5, 11, 3, 14, 10, 0, 6, 13),
    (15, 1, 8, 14, 6, 11, 3, 4, 9, 7, 2, 13, 12, 0, 5, 10, 3, 13, 4, 7, 15, 2, 8, 14, 12, 0, 1, 10, 6, 9, 11, 5,
     0, 14, 7, 11, 10, 4, 13, 1, 5, 8, 12, 6, 9, 3, 2, 15, 13, 8, 10, 1, 3, 15, 4, 2, 11, 6, 7, 12, 0, 5, 14, 9),
    (10, 0, 9, 14, 6, 3, 15, 5, 1, 13, 12, 7, 11, 4, 2, 8, 13, 7, 0, 9, 3, 4, 6, 10, 2, 8, 5, 14, 12, 11, 15, 1,
     13, 6, 4, 9, 8, 15, 3, 0, 11, 1, 2, 12, 5, 10, 14, 7, 1, 10, 13, 0, 6, 9, 8, 7, 4, 15, 14, 3, 11, 5, 2, 12),
    (7, 13, 14, 3, 0, 6, 9, 10, 1, 2, 8, 5, 11, 12, 4, 15, 13, 8, 11, 5, 6, 15, 0, 3, 4, 7, 2, 12, 1, 10, 14, 9,
     10, 6, 9, 0, 12, 11, 7, 13, 15, 1, 3, 14, 5, 2, 8, 4, 3, 15, 0, 6, 10, 1, 13, 8, 9, 4, 5, 11, 12, 7, 2, 14),
    (2, 12, 4, 1, 7, 10, 11, 6, 8, 5, 3, 15, 13, 0, 14, 9, 14, 11, 2, 12, 4, 7, 13, 1, 5, 0, 15, 10, 3, 9, 8, 6,
     4, 2, 1, 11, 10, 13, 7, 8, 15, 9, 12, 5, 6, 3, 0, 14, 11, 8, 12, 7, 1, 14, 2, 13, 6, 15, 0, 9, 10, 4, 5, 3),
    (12, 1, 10, 15, 9, 2, 6, 8, 0, 13, 3, 4, 14, 7, 5, 11, 10, 15, 4, 2, 7, 12, 9, 5, 6, 1, 13, 14, 0, 11, 3, 8,
     9, 14, 15, 5, 2, 8, 12, 3, 7, 0, 4, 10, 1, 13, 11, 6, 4, 3, 2, 12, 9, 5, 15, 10, 11, 14, 1, 7, 6, 0, 8, 13),
    (4, 11, 2, 14, 15, 0, 8, 13, 3, 12, 9, 7, 5, 10, 6, 1, 13, 0, 11, 7, 4, 9, 1, 10, 14, 3, 5, 12, 2, 15, 8, 6,
     1, 4, 11, 13, 12, 3, 7, 14, 10, 15, 6, 8, 0, 5, 9, 2, 6, 11, 13, 8, 1, 4, 10, 7, 9, 5, 0, 15, 14, 2, 3, 12),
    (13, 2, 8, 4, 6, 15, 11, 1, 10, 9, 3, 14, 5, 0, 12, 7, 1, 15, 13, 8, 10, 3, 7, 4, 12, 5, 6, 11, 0, 14, 9, 2,
     7, 11, 4, 1, 9, 12, 14, 2, 0, 6, 10, 13, 15, 3, 5, 8, 2, 1, 14, 7, 4, 10, 8, 13, 15, 12, 9, 0, 3, 5, 6, 11),
)


def _permute(value, table, width):
    out = 0
    for position in table:
        out = (out << 1) | ((value >> (width - position)) & 1)
    return out


def _subkeys(key):
    cd = _permute(int.from_bytes(key, 'big'), _PC1, 64)
    c, d = cd >> 28, cd & 0xfffffff
    keys = []
    for shift in _SHIFTS:
        c = ((c << shift) | (c >> (28 - shift))) & 0xfffffff
        d = ((d << shift) | (d >> (28 - shift))) & 0xfffffff
        keys.append(_permute((c << 28) | d, _PC2, 56))
    return keys


def _feistel(right, key):
    expanded = _permute(right, _E, 32) ^ key
    out = 0
    for i in range(8):
        six = (expanded >> (42 - 6 * i)) & 0x3f
        out = (out << 4) | _S[i][((six & 0x20) >> 4 | (six & 1)) * 16 + ((six >> 1) & 0xf)]
    return _permute(out, _P, 32)


def des_block(key, block, decrypt=False):
    keys = _subkeys(key)
    if decrypt:
        keys.reverse()
    value = _permute(int.from_bytes(block, 'big'), _IP, 64)
    left, right = value >> 32, value & 0xffffffff
    for k in keys:
        left, right = right, left ^ _feistel(right, k)
    return _permute((right << 32) | left, _FP, 64).to_bytes(8, 'big')


def _vnc_key(password):
    # VNC's DES takes each key byte with its bits in reverse order.
    return bytes(int(f'{b:08b}'[::-1], 2) for b in (password + bytes(8))[:8])


_PASSWD_KEY = bytes((23, 82, 107, 6, 35, 78, 88, 7))


def read_password_file(path):
    with open(path, 'rb') as f:
        data = f.read(8)
    if len(data) != 8:
        raise ValueError(f'{path} holds {len(data)} bytes; a vncpasswd file holds 8')
    return des_block(_vnc_key(_PASSWD_KEY), data, decrypt=True)


def vnc_response(password, challenge):
    key = _vnc_key(password)
    return des_block(key, challenge[:8]) + des_block(key, challenge[8:16])


# --- keys --------------------------------------------------------------------

# QEMU key numbers (XT set 1; 0x80 marks an E0-prefixed key) to evdev codes.
QNUM_TO_EVDEV = {n: n for n in range(0x01, 0x54)}
QNUM_TO_EVDEV.update({
    0x54: 99, 0x56: 86, 0x57: 87, 0x58: 88, 0x59: 117, 0x70: 93, 0x73: 89, 0x79: 92, 0x7b: 94,
    0x7d: 124, 0x7e: 121,
    0x90: 165, 0x99: 163, 0x9c: 96, 0x9d: 97, 0xa0: 113, 0xa1: 140, 0xa2: 164, 0xa4: 166,
    0xae: 114, 0xb0: 115, 0xb2: 172, 0xb5: 98, 0xb7: 99, 0xb8: 100, 0xc6: 119, 0xc7: 102,
    0xc8: 103, 0xc9: 104, 0xcb: 105, 0xcd: 106, 0xcf: 107, 0xd0: 108, 0xd1: 109, 0xd2: 110,
    0xd3: 111, 0xdb: 125, 0xdc: 126, 0xdd: 127, 0xde: 116, 0xdf: 142, 0xe3: 143, 0xe5: 217,
    0xe6: 156, 0xe7: 173, 0xe8: 128, 0xe9: 159, 0xea: 158, 0xeb: 157, 0xec: 155, 0xed: 226,
})


def x_keycode(qnum):
    evdev = QNUM_TO_EVDEV.get(qnum)
    return evdev + 8 if evdev else None


# --- RFB session -------------------------------------------------------------

class ProtocolError(Exception):
    pass


SERVER_FORMAT = (32, 24, 0, 1, 255, 255, 255, 16, 8, 0)


def _pixel_format():
    return struct.pack('>BBBBHHHBBB3x', *SERVER_FORMAT)


class Cursor:
    """A pointer shape: size, hot spot and ARGB pixels with premultiplied
    alpha, as XFixes gives them; serial changes with the shape."""

    def __init__(self, serial, width, height, xhot, yhot, argb):
        self.serial, self.width, self.height = serial, width, height
        self.xhot, self.yhot = min(xhot, max(width - 1, 0)), min(yhot, max(height - 1, 0))
        self.argb = list(argb)[:width * height]

    def rgba(self):
        """Pixels as straight-alpha (r, g, b, a)."""
        out = []
        for p in self.argb:
            a, r, g, b = p >> 24 & 255, p >> 16 & 255, p >> 8 & 255, p & 255
            if 0 < a < 255:
                r, g, b = (min(255, c * 255 // a) for c in (r, g, b))
            out.append((r, g, b, a))
        return out


def cursor_rect(cursor, encodings, pixel_format):
    """The cursor as an update rectangle the viewer supports, or None:
    VMware's alpha cursor where offered, else the classic cursor with a
    one-bit mask in the viewer's pixel format."""
    w, h = cursor.width, cursor.height
    head = struct.pack('>HHHH', cursor.xhot, cursor.yhot, w, h)
    pixels = cursor.rgba()
    if ENC_VMWARE_CURSOR in encodings:
        return head + struct.pack('>iBx', ENC_VMWARE_CURSOR, 1) + b''.join(struct.pack('>BBBB', *p) for p in pixels)
    if ENC_CURSOR not in encodings:
        return None
    bpp, _, big, true_colour, rmax, gmax, bmax, rshift, gshift, bshift = pixel_format
    if not true_colour or bpp not in (8, 16, 32):
        return None
    order = '>' if big else '<'
    size = {8: 'B', 16: 'H', 32: 'I'}[bpp]
    data = bytearray()
    for r, g, b, _ in pixels:
        value = (r * rmax // 255) << rshift | (g * gmax // 255) << gshift | (b * bmax // 255) << bshift
        data += struct.pack(order + size, value)
    row = (w + 7) // 8
    mask = bytearray(row * h)
    for i, (_, _, _, a) in enumerate(pixels):
        if a >= 128:
            y, x = divmod(i, w)
            mask[y * row + x // 8] |= 0x80 >> (x % 8)
    return head + struct.pack('>i', ENC_CURSOR) + bytes(data) + bytes(mask)


def clipboard_text(data):
    """Text from an extended clipboard provide payload (zlib stream)."""
    inflater = zlib.decompressobj()
    raw = inflater.decompress(data, TEXT_LIMIT + 8)
    if inflater.unconsumed_tail:
        raise ProtocolError('clipboard text exceeds the limit')
    if len(raw) < 4:
        raise ProtocolError('clipboard provide without text')
    size, = struct.unpack('>I', raw[:4])
    if size > TEXT_LIMIT or len(raw) < 4 + size:
        raise ProtocolError('clipboard text length does not match its data')
    text = raw[4:4 + size].split(b'\0', 1)[0]
    return text.decode('utf-8', errors='replace').replace('\r\n', '\n')


def clipboard_provide(text):
    data = text.replace('\r\n', '\n').replace('\n', '\r\n').encode('utf-8') + b'\0'
    body = zlib.compress(struct.pack('>I', len(data)) + data)
    return struct.pack('>B3xiI', 3, -(4 + len(body)), CLIP_PROVIDE | CLIP_TEXT) + body


class Session:
    """One viewer connection. feed() takes bytes; replies collect in out."""

    def __init__(self, server, password=None):
        self.server = server
        self.password = password
        self.out = bytearray()
        self.buf = bytearray()
        self.state = 'version'
        self.minor = 8
        self.challenge = b''
        self.encodings = set()
        self.fence_sent = False
        self.clip_caps_sent = False
        self.update_pending = False
        self.first_update = True
        self.size = None
        self.pixel_format = SERVER_FORMAT
        self.cursor_serial = None
        self.leds = None
        self.more_buttons = False
        self.buttons = 0
        self.keys = set()
        self.closed = False
        self.out += b'RFB 003.008\n'

    def feed(self, data):
        self.buf += data
        while not self.closed:
            used = self._step()
            if not used:
                break
            del self.buf[:used]

    def _need(self, n):
        return len(self.buf) >= n

    def _step(self):
        b = self.buf
        if self.state == 'version':
            if not self._need(12):
                return 0
            version = bytes(b[:12])
            if version[:8] != b'RFB 003.' or version[11:12] != b'\n':
                raise ProtocolError('not an RFB client')
            minor = int(version[8:11])
            if minor < 3:
                raise ProtocolError(f'RFB 3.{minor} is not supported')
            self.minor = 3 if minor < 7 else 7 if minor == 7 else 8
            kind = 2 if self.password is not None else 1
            if self.minor == 3:
                self.out += struct.pack('>I', kind)
                self._start_security(kind)
            else:
                self.out += bytes((1, kind))
                self.state = 'security'
            return 12
        if self.state == 'security':
            if not self._need(1):
                return 0
            kind = b[0]
            if kind != (2 if self.password is not None else 1):
                self._fail_security('security type not offered')
                return 1
            self._start_security(kind)
            return 1
        if self.state == 'auth':
            if not self._need(16):
                return 0
            if hmac.compare_digest(bytes(b[:16]), vnc_response(self.password, self.challenge)):
                self.out += struct.pack('>I', 0)
                self.state = 'init'
            else:
                self._fail_security('authentication failed')
            return 16
        if self.state == 'init':
            if not self._need(1):
                return 0
            w, h = self.server.backend.size()
            self.size = (w, h)
            name = self.server.name.encode('utf-8')
            self.out += struct.pack('>HH', w, h) + _pixel_format() + struct.pack('>I', len(name)) + name
            self.state = 'normal'
            return 1
        return self._message()

    def _start_security(self, kind):
        if kind == 2:
            self.challenge = os.urandom(16)
            self.out += self.challenge
            self.state = 'auth'
        else:
            if self.minor == 8:
                self.out += struct.pack('>I', 0)
            self.state = 'init'

    def _fail_security(self, reason):
        self.out += struct.pack('>I', 1)
        if self.minor == 8:
            text = reason.encode()
            self.out += struct.pack('>I', len(text)) + text
        self.closed = True

    def _message(self):
        b = self.buf
        if not self._need(1):
            return 0
        kind = b[0]
        if kind == 0:  # SetPixelFormat
            if not self._need(20):
                return 0
            self.pixel_format = struct.unpack('>BBBBHHHBBB', b[4:17])
            self.cursor_serial = None
            return 20
        if kind == 2:  # SetEncodings
            if not self._need(4):
                return 0
            n, = struct.unpack('>H', b[2:4])
            if not self._need(4 + 4 * n):
                return 0
            self._set_encodings(struct.unpack(f'>{n}i', b[4:4 + 4 * n]))
            return 4 + 4 * n
        if kind == 3:  # FramebufferUpdateRequest
            if not self._need(10):
                return 0
            self.update_pending = True
            self.send_update()
            return 10
        if kind == 4:  # KeyEvent
            if not self._need(8):
                return 0
            down, keysym = struct.unpack('>B2xI', b[1:8])
            self._key(None, keysym, bool(down))
            return 8
        if kind == 5:  # PointerEvent
            if not self._need(6):
                return 0
            mask, x, y = struct.unpack('>BHH', b[1:6])
            length = 6
            if self.more_buttons:
                # The top bit marks a message with one more byte: buttons
                # eight and nine, where it would otherwise be button eight.
                if mask & 0x80:
                    if not self._need(7):
                        return 0
                    length = 7
                    mask = (mask & 0x7f) | ((b[6] & 3) << 7)
            w, h = self.size
            self.server.backend.pointer(min(x, w - 1), min(y, h - 1), self.buttons, mask)
            self.buttons = mask
            return length
        if kind == 6:  # ClientCutText
            if not self._need(8):
                return 0
            length, = struct.unpack('>i', b[4:8])
            if abs(length) > WIRE_LIMIT:
                raise ProtocolError(f'clipboard message of {abs(length)} bytes exceeds the limit')
            if not self._need(8 + abs(length)):
                return 0
            data = bytes(b[8:8 + abs(length)])
            if length >= 0:
                self.server.set_clipboard(data.decode('latin-1').replace('\r\n', '\n'), self)
            else:
                self._extended_clipboard(data)
            return 8 + abs(length)
        if kind == 150:  # EnableContinuousUpdates: never offered
            return 10 if self._need(10) else 0
        if kind == 248:  # ClientFence
            if not self._need(9):
                return 0
            flags, n = struct.unpack('>IB', b[4:9])
            if n > 64:
                raise ProtocolError('fence payload exceeds 64 bytes')
            if not self._need(9 + n):
                return 0
            if flags & (1 << 31):
                # Everything before the fence has reached the X server once
                # the round trip returns.
                self.server.backend.sync()
                payload = bytes(b[9:9 + n])
                self.out += struct.pack('>B3xIB', 248, flags & 7, n) + payload
            return 9 + n
        if kind == 251:  # SetDesktopSize: the display size is fixed here
            if not self._need(8):
                return 0
            n = b[6]
            if not self._need(8 + 16 * n):
                return 0
            if ENC_EXTENDED_DESKTOP_SIZE in self.encodings:
                self._send_rects([self._extended_size_rect(reason=1, status=1)])
            return 8 + 16 * n
        if kind == 255:  # QEMU client message
            if not self._need(2):
                return 0
            if b[1] != 0:
                raise ProtocolError(f'QEMU message {b[1]} is not supported')
            if not self._need(12):
                return 0
            down, keysym, qnum = struct.unpack('>HII', b[2:12])
            self._key(x_keycode(qnum), keysym, bool(down))
            return 12
        raise ProtocolError(f'message type {kind} is not supported')

    def _set_encodings(self, encodings):
        self.encodings = set(encodings)
        self.cursor_serial = None
        self.leds = None
        if ENC_FENCE in self.encodings and not self.fence_sent:
            self.fence_sent = True
            self.out += struct.pack('>B3xIB', 248, 1 << 31, 0)
        if ENC_EXTENDED_CLIPBOARD in self.encodings and not self.clip_caps_sent:
            self.clip_caps_sent = True
            self.out += struct.pack('>B3xiII', 3, -8, CLIP_ACTIONS | CLIP_TEXT, TEXT_LIMIT)

    def _key(self, keycode, keysym, down):
        used = self.server.backend.key(keycode, keysym, down)
        if used is None:
            return
        if down:
            self.keys.add(used)
        else:
            self.keys.discard(used)

    def _extended_clipboard(self, data):
        if len(data) < 4:
            raise ProtocolError('extended clipboard message without flags')
        flags, = struct.unpack('>I', data[:4])
        action = flags & 0xff000000
        if action & CLIP_CAPS:
            return
        if action & CLIP_NOTIFY:
            if flags & CLIP_TEXT:
                self.out += struct.pack('>B3xiI', 3, -4, CLIP_REQUEST | CLIP_TEXT)
        elif action & CLIP_PROVIDE:
            if flags & CLIP_TEXT:
                self.server.set_clipboard(clipboard_text(data[4:]), self)
        elif action & CLIP_REQUEST:
            if flags & CLIP_TEXT:
                self.server.request_clipboard(self)
        elif action & CLIP_PEEK:
            if self.server.guest_has_clipboard():
                self.notify_clipboard()

    def notify_clipboard(self):
        if self.state != 'normal':
            return
        if ENC_EXTENDED_CLIPBOARD in self.encodings:
            self.out += struct.pack('>B3xiI', 3, -4, CLIP_NOTIFY | CLIP_TEXT)

    def provide_clipboard(self, text):
        if self.state != 'normal':
            return
        if ENC_EXTENDED_CLIPBOARD in self.encodings:
            self.out += clipboard_provide(text)
        else:
            data = text.encode('latin-1', errors='replace')
            self.out += struct.pack('>B3xI', 3, len(data)) + data

    def _extended_size_rect(self, reason=0, status=0):
        w, h = self.size
        screen = struct.pack('>IHHHHI', 0, 0, 0, w, h, 0)
        return struct.pack('>HHHHi', reason, status, w, h, ENC_EXTENDED_DESKTOP_SIZE) + struct.pack('>B3x', 1) + screen

    def _send_rects(self, rects):
        self.out += struct.pack('>BxH', 0, len(rects)) + b''.join(rects)
        self.update_pending = False

    def send_update(self):
        """Answer a pending update request with what changed: nothing but
        the key and button capabilities (once), the framebuffer size, the
        pointer's shape and the keyboard's locks."""
        if self.state != 'normal' or not self.update_pending:
            return
        rects = []
        if self.first_update:
            self.first_update = False
            if ENC_QEMU_KEY in self.encodings:
                rects.append(struct.pack('>HHHHi', 0, 0, 0, 0, ENC_QEMU_KEY))
            if ENC_EXTENDED_MOUSE_BUTTONS in self.encodings:
                self.more_buttons = True
                rects.append(struct.pack('>HHHHi', 0, 0, 0, 0, ENC_EXTENDED_MOUSE_BUTTONS))
        size = self.server.backend.size()
        if size != self.size:
            self.size = size
            if ENC_EXTENDED_DESKTOP_SIZE in self.encodings:
                rects.append(self._extended_size_rect())
            elif ENC_DESKTOP_SIZE in self.encodings:
                rects.append(struct.pack('>HHHHi', 0, 0, size[0], size[1], ENC_DESKTOP_SIZE))
        cursor = self.server.backend.cursor()
        if cursor is not None and cursor.serial != self.cursor_serial:
            self.cursor_serial = cursor.serial
            rect = cursor_rect(cursor, self.encodings, self.pixel_format)
            if rect is not None:
                rects.append(rect)
        leds = self.server.backend.leds()
        if leds is not None and leds != self.leds and ENC_LED_STATE in self.encodings:
            self.leds = leds
            rects.append(struct.pack('>HHHHiB', 0, 0, 0, 0, ENC_LED_STATE, leds))
        if rects:
            self._send_rects(rects)

    def release(self):
        """Lift whatever this viewer still holds down."""
        backend = self.server.backend
        for keycode in list(self.keys):
            backend.key(keycode, None, False)
        self.keys.clear()
        if self.buttons and self.size:
            backend.pointer(None, None, self.buttons, 0)
            self.buttons = 0


# --- X display ---------------------------------------------------------------

class Held:
    """The keys held down on one display, and what each key event does.

    A viewer repeats a held key by pressing it again without letting go,
    at the rate of its own keyboard. The X server can repeat a key too, but
    only the last key pressed on a keyboard, and every program that sends
    keys by XTEST shares one keyboard: a key any of them presses ends the
    repeat. So the server's repeat is off for the display, and a further
    press lets the key go and presses it again, as the X server does for a
    key it repeats. A modifier pressed again stays down.
    """

    def __init__(self, modifiers=()):
        self.modifiers = frozenset(modifiers)
        self.down = set()

    def steps(self, keycode, down):
        """The key states to send, in order: True is a press."""
        if not down:
            self.down.discard(keycode)
            return [False]
        if keycode not in self.down:
            self.down.add(keycode)
            return [True]
        return [] if keycode in self.modifiers else [False, True]


class XBackend:
    """XTEST input, clipboard ownership and root size for one display."""

    def __init__(self, server):
        from Xlib import X, Xatom, display
        from Xlib.ext import xtest
        from Xlib.protocol import event
        self.X, self.Xatom, self.xtest, self.event = X, Xatom, xtest, event
        self.server = server
        self.d = display.Display()
        if not self.d.has_extension('XTEST'):
            raise SystemExit(f'{self.d.get_display_name()} has no XTEST extension')
        screen = self.d.screen()
        self.root = screen.root
        self.root.change_attributes(event_mask=X.StructureNotifyMask)
        geometry = self.root.get_geometry()
        self.width, self.height = geometry.width, geometry.height
        self.window = self.root.create_window(-10, -10, 1, 1, 0, X.CopyFromParent, X.InputOnly,
                                              X.CopyFromParent, event_mask=X.PropertyChangeMask)
        atom = lambda name: self.d.intern_atom(name)
        self.CLIPBOARD, self.UTF8, self.TARGETS = atom('CLIPBOARD'), atom('UTF8_STRING'), atom('TARGETS')
        self.TEXT, self.TIMESTAMP, self.INCR = atom('TEXT'), atom('TIMESTAMP'), atom('INCR')
        self.PLAIN_UTF8, self.PLAIN = atom('text/plain;charset=utf-8'), atom('text/plain')
        self.TRANSFER = atom('CAGE_DISPLAY_INPUT')
        self.OUTPUT_SIZE = atom(OUTPUT_SIZE)
        self.text = None
        self.owned_since = X.CurrentTime
        self.incr = {}
        self.reading = 0.0
        self.readers = []
        self.guest_owner = False
        self.spare = []
        self.bound = {}
        self.held = Held(code for codes in self.d.get_modifier_mapping() for code in codes if code)
        self.d.change_keyboard_control(auto_repeat_mode=X.AutoRepeatModeOff)
        self.locks = None
        self.lock_keys = {}
        self.lock_read = 0.0
        self._read_lock_keys()
        self._read_locks()
        self.xfixes_event = None
        self.cursor_event = None
        self.shape = None
        self.mover = None
        self.whole = None
        self.nudged = False
        if self.d.has_extension('XFIXES'):
            from Xlib.ext import xfixes
            self.d.xfixes_query_version()
            self.d.xfixes_select_selection_input(self.window, self.CLIPBOARD,
                                                 xfixes.XFixesSetSelectionOwnerNotifyMask)
            code = self.d.extension_event.SetSelectionOwnerNotify
            self.xfixes_event = tuple(code) if isinstance(code, (tuple, list)) else (code, None)
            # The pointer's shape, where this python-xlib has it.
            if hasattr(self.d, 'xfixes_get_cursor_image') and hasattr(self.d, 'xfixes_select_cursor_input'):
                self.d.xfixes_select_cursor_input(self.root, xfixes.XFixesDisplayCursorNotifyMask)
                code = self.d.extension_event.DisplayCursorNotify
                self.cursor_event = tuple(code) if isinstance(code, (tuple, list)) else (code, None)
                self._read_cursor()
        self.d.flush()

    def fileno(self):
        return self.d.fileno()

    def size(self):
        return self.width, self.height

    def refit(self, size=None):
        """Has the X server fit its picture to its output as the output is now,
        and, given the output's size (width, height), sets OUTPUT_SIZE on the
        root window to it, as WIDTHxHEIGHT.

        A rootful Xwayland in full screen stretches its screen to the size
        the output had when the screen last changed. It looks at the output
        again when a top-level window moves, and the new stretch goes out
        with its next picture. A window of this client's, never mapped,
        moves by a pixel; one pixel of the screen copied onto itself is a
        picture. The window is override-redirect: the server moves it at
        once, before the copy, where a window manager would move any other
        in its own time.
        """
        X = self.X
        if self.mover is None:
            self.mover = self.root.create_window(-20, -20, 1, 1, 0, X.CopyFromParent, X.InputOnly,
                                                 X.CopyFromParent, override_redirect=True)
            self.whole = self.root.create_gc(subwindow_mode=X.IncludeInferiors)
        self.nudged = not self.nudged
        self.mover.configure(x=-21 if self.nudged else -20)
        self.root.copy_area(self.whole, self.root, 0, 0, 1, 1, 0, 0)
        if size:
            self.root.change_property(self.OUTPUT_SIZE, self.Xatom.STRING, 8, b'%dx%d' % size)
        self.d.flush()

    def cursor(self):
        return self.shape

    def _read_cursor(self):
        image = self.d.xfixes_get_cursor_image(self.root)
        w, h = image.width, image.height
        if w > CURSOR_LIMIT or h > CURSOR_LIMIT or len(image.cursor_image) < w * h:
            return
        self.shape = Cursor(image.cursor_serial, w, h, image.xhot, image.yhot, image.cursor_image)

    def sync(self):
        self.d.sync()

    def leds(self):
        return self.locks

    def _read_lock_keys(self):
        """Which modifier each lock key sets on this keyboard."""
        mapping = self.d.get_modifier_mapping()
        self.lock_keys = {}
        for led, keysym in ((LED_CAPS, 0xffe5), (LED_NUM, 0xff7f), (LED_SCROLL, 0xff14)):
            keycode = self.d.keysym_to_keycode(keysym)
            for index, codes in enumerate(mapping):
                if keycode and keycode in codes:
                    self.lock_keys[keycode] = (led, 1 << index)

    def _read_locks(self):
        """The locks that are on now; viewers hear of a change."""
        self.lock_read = time.monotonic()
        state = self.root.query_pointer().mask
        locks = 0
        for led, mask in self.lock_keys.values():
            if state & mask:
                locks |= led
        if locks != self.locks:
            first = self.locks is None
            self.locks = locks
            if not first:
                self.server.leds_changed()

    def _keycode_for(self, keysym):
        keycode = self.d.keysym_to_keycode(keysym)
        if keycode:
            return keycode
        keycode = self.bound.get(keysym)
        if keycode:
            return keycode
        if not self.spare:
            first = self.d.display.info.min_keycode
            count = self.d.display.info.max_keycode - first + 1
            mapping = self.d.get_keyboard_mapping(first, count)
            self.spare = [first + i for i, syms in enumerate(mapping) if not any(syms)][-8:]
            if not self.spare:
                return None
        keycode = self.spare.pop(0)
        self.spare.append(keycode)
        for sym, code in list(self.bound.items()):
            if code == keycode:
                del self.bound[sym]
        self.d.change_keyboard_mapping(keycode, [(keysym, keysym)])
        self.d.sync()
        self.bound[keysym] = keycode
        return keycode

    def key(self, keycode, keysym, down):
        if keycode is None:
            if keysym is None:
                return None
            keycode = self._keycode_for(keysym)
            if keycode is None:
                return None
        for press in self.held.steps(keycode, down):
            self.xtest.fake_input(self.d, self.X.KeyPress if press else self.X.KeyRelease, keycode)
        self.d.flush()
        if keycode in self.lock_keys:
            self._read_locks()
        return keycode

    def pointer(self, x, y, before, after):
        X = self.X
        if x is not None:
            self.xtest.fake_input(self.d, X.MotionNotify, x=x, y=y)
        for bit in range(9):
            mask = 1 << bit
            if (before ^ after) & mask:
                self.xtest.fake_input(self.d, X.ButtonPress if after & mask else X.ButtonRelease, bit + 1)
        self.d.flush()

    # CLIPBOARD and PRIMARY owned for a viewer's text.
    def set_clipboard(self, text):
        self.text = text[:TEXT_LIMIT]
        self.guest_owner = False
        for selection in (self.CLIPBOARD, self.Xatom.PRIMARY):
            self.window.set_selection_owner(selection, self.X.CurrentTime)
        self.d.flush()

    def guest_has_clipboard(self):
        return self.guest_owner

    def request_clipboard(self, session):
        """Read the guest's CLIPBOARD for session; answered from events()."""
        if self.text is not None and not self.guest_owner:
            session.provide_clipboard(self.text)
            return
        self.readers.append(session)
        if not self.reading:
            self.reading = time.monotonic()
            self.window.delete_property(self.TRANSFER)
            self.window.convert_selection(self.CLIPBOARD, self.UTF8, self.TRANSFER, self.X.CurrentTime)
            self.d.flush()

    def tick(self):
        # An owner that never answers must not hold later reads.
        if self.reading and time.monotonic() - self.reading > 3:
            self._finish_read(None)
        # No event tells of a lock another client changed.
        if time.monotonic() - self.lock_read >= 1:
            self._read_locks()

    def _finish_read(self, text):
        self.reading = 0.0
        readers, self.readers = self.readers, []
        for session in readers:
            if not session.closed:
                session.provide_clipboard(text if text is not None else '')

    def _answer(self, ev):
        X = self.X
        prop = ev.property if ev.property != X.NONE else ev.target
        ok = self.text is not None and ev.selection in (self.CLIPBOARD, self.Xatom.PRIMARY)
        if ok and ev.target == self.TARGETS:
            ev.requestor.change_property(prop, self.Xatom.ATOM, 32,
                                         [self.TARGETS, self.TIMESTAMP, self.UTF8, self.PLAIN_UTF8,
                                          self.Xatom.STRING, self.TEXT, self.PLAIN])
        elif ok and ev.target == self.TIMESTAMP:
            ev.requestor.change_property(prop, self.Xatom.INTEGER, 32, [self.owned_since])
        elif ok and ev.target in (self.UTF8, self.PLAIN_UTF8, self.TEXT, self.Xatom.STRING, self.PLAIN):
            latin = ev.target in (self.Xatom.STRING, self.PLAIN)
            data = self.text.encode('latin-1', errors='replace') if latin else self.text.encode('utf-8')
            kind = self.Xatom.STRING if latin else self.UTF8
            if len(data) > INCR_CHUNK:
                ev.requestor.change_attributes(event_mask=X.PropertyChangeMask)
                ev.requestor.change_property(prop, self.INCR, 32, [len(data)])
                self.incr[(ev.requestor.id, prop)] = (ev.requestor, kind, data, 0)
            else:
                ev.requestor.change_property(prop, kind, 8, data)
        else:
            prop = X.NONE
        ev.requestor.send_event(self.event.SelectionNotify(
            time=ev.time, requestor=ev.requestor, selection=ev.selection, target=ev.target, property=prop))

    def _incr_next(self, ev):
        key = (ev.window.id, ev.atom)
        entry = self.incr.get(key)
        if not entry or ev.state != self.X.PropertyDelete:
            return
        requestor, kind, data, offset = entry
        chunk = data[offset:offset + INCR_CHUNK]
        requestor.change_property(ev.atom, kind, 8, chunk)
        if chunk:
            self.incr[key] = (requestor, kind, data, offset + len(chunk))
        else:
            del self.incr[key]

    def events(self):
        while self.d.pending_events():
            ev = self.d.next_event()
            try:
                self._event(ev)
            except Exception as error:  # one bad event must not end input
                print(f'X event {ev.__class__.__name__}: {error!r}', file=sys.stderr, flush=True)
        self.d.flush()

    def _event(self, ev):
        X = self.X
        if ev.type == X.SelectionRequest:
            self._answer(ev)
        elif ev.type == X.SelectionClear:
            if ev.atom == self.CLIPBOARD:
                self.text = None
        elif ev.type == X.PropertyNotify:
            if ev.window.id != self.window.id:
                self._incr_next(ev)
        elif ev.type == X.SelectionNotify:
            text = None
            if ev.property != X.NONE:
                reply = self.window.get_property(self.TRANSFER, X.AnyPropertyType, 0, TEXT_LIMIT // 4 + 1, True)
                if reply and reply.property_type != self.INCR and reply.format == 8:
                    text = bytes(reply.value).decode('utf-8', errors='replace')
            self._finish_read(text)
        elif ev.type == X.ConfigureNotify and ev.window.id == self.root.id:
            if (ev.width, ev.height) != (self.width, self.height):
                self.width, self.height = ev.width, ev.height
                self.server.size_changed()
        elif ev.type == X.MappingNotify:
            self.d.refresh_keyboard_mapping(ev)
            self._read_lock_keys()
        elif self.xfixes_event and (ev.type, getattr(ev, 'sub_code', None)) == self.xfixes_event:
            if getattr(ev.owner, 'id', ev.owner) not in (0, self.window.id):
                self.guest_owner = True
                self.server.guest_clipboard_changed()
        elif self.cursor_event and (ev.type, getattr(ev, 'sub_code', None)) == self.cursor_event:
            self._read_cursor()
            self.server.cursor_changed()


# --- server loop ---------------------------------------------------------------

class Server:
    def __init__(self, listen, password, backend_factory=XBackend, name='x11', on_size=None):
        self.password = password
        self.name = name
        self.on_size = on_size
        self.sessions = {}
        self.backend = backend_factory(self)
        if on_size:
            on_size(*self.backend.size())
        self.sel = selectors.DefaultSelector()
        self.listener = self._listen(listen)
        self.sel.register(self.listener, selectors.EVENT_READ, 'listen')
        self.sel.register(self.backend.fileno(), selectors.EVENT_READ, 'x')
        # refit() comes from another thread and only wakes this loop.
        self.took = None
        self.woken, self.wake = socket.socketpair()
        self.woken.setblocking(False)
        self.wake.setblocking(False)
        self.sel.register(self.woken, selectors.EVENT_READ, 'wake')

    def _listen(self, spec):
        kind, _, where = spec.partition(':')
        if kind == 'unix':
            if os.path.exists(where):
                os.unlink(where)
            sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
            old = os.umask(0o177)
            try:
                sock.bind(where)
            finally:
                os.umask(old)
            os.chmod(where, 0o600)
        elif kind == 'tcp':
            host, _, port = where.rpartition(':')
            sock = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            sock.bind((host, int(port)))
        else:
            raise SystemExit(f'--listen {spec}: use unix:PATH or tcp:HOST:PORT')
        sock.listen(8)
        sock.setblocking(False)
        return sock

    def set_clipboard(self, text, origin):
        self.backend.set_clipboard(text)

    def request_clipboard(self, session):
        self.backend.request_clipboard(session)

    def guest_has_clipboard(self):
        return self.backend.guest_has_clipboard()

    def guest_clipboard_changed(self):
        for session in self.sessions.values():
            session.notify_clipboard()

    def size_changed(self):
        if self.on_size:
            self.on_size(*self.backend.size())
        for session in self.sessions.values():
            session.send_update()

    def refit(self, size=None):
        """The display's output took the size reported, (width, height) if
        given: fit the picture to it. From any thread."""
        self.took = size or self.took
        try:
            self.wake.send(b'r')
        except (BlockingIOError, InterruptedError):
            pass  # already woken

    def cursor_changed(self):
        for session in self.sessions.values():
            session.send_update()

    def leds_changed(self):
        for session in self.sessions.values():
            session.send_update()

    def _close(self, sock):
        session = self.sessions.pop(sock, None)
        if session:
            session.closed = True
            session.release()
        try:
            self.sel.unregister(sock)
        except (KeyError, ValueError):
            pass
        sock.close()

    def _flush(self, sock, session):
        if session.out:
            try:
                sent = sock.send(session.out)
                del session.out[:sent]
            except (BlockingIOError, InterruptedError):
                pass
        events = selectors.EVENT_READ | (selectors.EVENT_WRITE if session.out else 0)
        self.sel.modify(sock, events, 'client')
        if session.closed and not session.out:
            self._close(sock)

    def run(self):
        while True:
            self.turn()

    def turn(self, timeout=1):
        ready = self.sel.select(timeout=timeout)
        self.backend.tick()
        for key, mask in ready:
            if key.data == 'listen':
                try:
                    sock, _ = self.listener.accept()
                except (BlockingIOError, InterruptedError):
                    continue
                sock.setblocking(False)
                if sock.family == socket.AF_INET:
                    sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
                session = Session(self, self.password)
                self.sessions[sock] = session
                self.sel.register(sock, selectors.EVENT_READ, 'client')
                self._flush(sock, session)
            elif key.data == 'x':
                self.backend.events()
            elif key.data == 'wake':
                try:
                    self.woken.recv(64)
                except (BlockingIOError, InterruptedError):
                    pass
                self.backend.refit(self.took)
            else:
                sock = key.fileobj
                session = self.sessions.get(sock)
                if session is None:
                    continue
                if mask & selectors.EVENT_READ:
                    try:
                        data = sock.recv(65536)
                    except (BlockingIOError, InterruptedError):
                        data = None
                    except OSError:
                        data = b''
                    if data == b'':
                        self._close(sock)
                        continue
                    if data:
                        try:
                            session.feed(data)
                        except (ProtocolError, ValueError, struct.error, zlib.error) as error:
                            print(f'viewer closed: {error}', file=sys.stderr, flush=True)
                            self._close(sock)
                            continue
                self.backend.events()
        for sock, session in list(self.sessions.items()):
            self._flush(sock, session)


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.split('\n')[0])
    parser.add_argument('--listen', required=True)
    parser.add_argument('--password-file')
    args = parser.parse_args(argv)
    password = read_password_file(args.password_file) if args.password_file else None
    Server(args.listen, password).run()


if __name__ == '__main__':
    main()
