import importlib.util
from pathlib import Path
import struct
import tempfile
import unittest
import zlib

spec = importlib.util.spec_from_file_location('display_input', Path(__file__).with_name('display-input.py'))
di = importlib.util.module_from_spec(spec)
spec.loader.exec_module(di)


class FakeBackend:
    def __init__(self):
        self.width, self.height = 1600, 1000
        self.events = []
        self.text = None
        self.guest_owner = False
        self.syncs = 0
        self.shape = None
        self.locks = None

    def size(self):
        return self.width, self.height

    def cursor(self):
        return self.shape

    def leds(self):
        return self.locks

    def sync(self):
        self.syncs += 1
        self.events.append(('sync',))

    def key(self, keycode, keysym, down):
        code = keycode if keycode is not None else 1000 + (keysym or 0)
        self.events.append(('key', code, down))
        return code

    def pointer(self, x, y, before, after):
        self.events.append(('pointer', x, y, before, after))

    def set_clipboard(self, text):
        self.text = text
        self.events.append(('clipboard', text))

    def guest_has_clipboard(self):
        return self.guest_owner

    def request_clipboard(self, session):
        session.provide_clipboard('来宾文字\nline2')


class FakeServer:
    name = 'Cage lite'

    def __init__(self):
        self.backend = FakeBackend()

    def set_clipboard(self, text, origin):
        self.backend.set_clipboard(text)

    def request_clipboard(self, session):
        self.backend.request_clipboard(session)

    def guest_has_clipboard(self):
        return self.backend.guest_has_clipboard()


def take(session):
    out = bytes(session.out)
    session.out.clear()
    return out


def connect(password=None, encodings=()):
    server = FakeServer()
    s = di.Session(server, password)
    assert take(s) == b'RFB 003.008\n'
    s.feed(b'RFB 003.008\n')
    kinds = take(s)
    if password is None:
        assert kinds == b'\x01\x01', kinds
        s.feed(b'\x01')
        assert take(s) == struct.pack('>I', 0)
    else:
        assert kinds == b'\x01\x02', kinds
        s.feed(b'\x02')
        challenge = take(s)
        s.feed(di.vnc_response(password, challenge))
        assert take(s) == struct.pack('>I', 0)
    s.feed(b'\x01')
    init = take(s)
    w, h = struct.unpack('>HH', init[:4])
    assert (w, h) == (1600, 1000)
    if encodings:
        s.feed(struct.pack(f'>BxH{len(encodings)}i', 2, len(encodings), *encodings))
    return server, s


class DesTest(unittest.TestCase):
    def test_standard_vector(self):
        key = bytes.fromhex('133457799BBCDFF1')
        block = bytes.fromhex('0123456789ABCDEF')
        cipher = di.des_block(key, block)
        self.assertEqual(cipher.hex().upper(), '85E813540F0AB405')
        self.assertEqual(di.des_block(key, cipher, decrypt=True), block)

    def test_password_file_round_trip(self):
        obfuscated = di.des_block(di._vnc_key(di._PASSWD_KEY), b'secret\0\0')
        with tempfile.NamedTemporaryFile(delete=False) as f:
            f.write(obfuscated)
        try:
            self.assertEqual(di.read_password_file(f.name), b'secret\0\0')
        finally:
            Path(f.name).unlink()

    def test_short_password_file_is_refused(self):
        with tempfile.NamedTemporaryFile(delete=False) as f:
            f.write(b'abc')
        try:
            with self.assertRaises(ValueError):
                di.read_password_file(f.name)
        finally:
            Path(f.name).unlink()


class HandshakeTest(unittest.TestCase):
    def test_vnc_auth(self):
        connect(password=b'pw\0\0\0\0\0\0')

    def test_wrong_password_closes(self):
        s = di.Session(FakeServer(), b'right\0\0\0')
        take(s)
        s.feed(b'RFB 003.008\n\x02')
        take(s)
        s.feed(bytes(16))
        out = take(s)
        self.assertEqual(out[:4], struct.pack('>I', 1))
        self.assertTrue(s.closed)

    def test_security_type_must_match(self):
        s = di.Session(FakeServer(), b'pw\0\0\0\0\0\0')
        take(s)
        s.feed(b'RFB 003.008\n\x01')
        self.assertTrue(s.closed)

    def test_rfb_33(self):
        s = di.Session(FakeServer(), None)
        take(s)
        s.feed(b'RFB 003.003\n')
        self.assertEqual(take(s), struct.pack('>I', 1))
        s.feed(b'\x01')
        self.assertEqual(take(s)[:4], struct.pack('>HH', 1600, 1000))

    def test_bytes_arrive_split(self):
        server = FakeServer()
        s = di.Session(server, None)
        take(s)
        for byte in b'RFB 003.008\n\x01\x01':
            s.feed(bytes([byte]))
        self.assertEqual(s.state, 'normal')


class InputTest(unittest.TestCase):
    def test_key_event_uses_keysym(self):
        server, s = connect()
        s.feed(struct.pack('>BBxxI', 4, 1, 0x61))
        s.feed(struct.pack('>BBxxI', 4, 0, 0x61))
        self.assertEqual(server.backend.events, [('key', 1000 + 0x61, True), ('key', 1000 + 0x61, False)])

    def test_qemu_key_uses_scancode(self):
        server, s = connect(encodings=(di.ENC_QEMU_KEY,))
        s.feed(struct.pack('>BBHII', 255, 0, 1, 0x61, 0x1e))       # KeyA
        s.feed(struct.pack('>BBHII', 255, 0, 1, 0xff52, 0xc8))     # ArrowUp (E0 48)
        s.feed(struct.pack('>BBHII', 255, 0, 1, 0x1234, 0x7f))     # unknown: keysym
        self.assertEqual(server.backend.events, [('key', 30 + 8, True), ('key', 103 + 8, True), ('key', 1000 + 0x1234, True)])

    def test_first_update_offers_qemu_keys_then_waits(self):
        server, s = connect(encodings=(di.ENC_QEMU_KEY, di.ENC_DESKTOP_SIZE))
        s.feed(struct.pack('>BBHHHH', 3, 0, 0, 0, 1600, 1000))
        update = take(s)
        self.assertEqual(update, struct.pack('>BxH', 0, 1) + struct.pack('>HHHHi', 0, 0, 0, 0, di.ENC_QEMU_KEY))
        s.feed(struct.pack('>BBHHHH', 3, 1, 0, 0, 1600, 1000))
        self.assertEqual(take(s), b'')
        server.backend.width, server.backend.height = 1280, 800
        s.send_update()
        self.assertEqual(take(s), struct.pack('>BxH', 0, 1) + struct.pack('>HHHHi', 0, 0, 1280, 800, di.ENC_DESKTOP_SIZE))
        s.feed(struct.pack('>BBHH', 5, 0, 5000, 5000))
        self.assertEqual(server.backend.events[-1], ('pointer', 1279, 799, 0, 0))

    def test_pointer_buttons_and_release_on_close(self):
        server, s = connect()
        s.feed(struct.pack('>BBHH', 5, 1, 10, 20))
        s.feed(struct.pack('>BBHH', 5, 1 | 8, 10, 20))
        s.release()
        self.assertEqual(server.backend.events, [
            ('pointer', 10, 20, 0, 1), ('pointer', 10, 20, 1, 9), ('pointer', None, None, 9, 0)])

    def test_more_buttons_where_offered(self):
        server, s = connect(encodings=(di.ENC_EXTENDED_MOUSE_BUTTONS,))
        s.feed(struct.pack('>BBHHHH', 3, 0, 0, 0, 1600, 1000))
        self.assertEqual(take(s), struct.pack('>BxH', 0, 1) + struct.pack('>HHHHi', 0, 0, 0, 0, di.ENC_EXTENDED_MOUSE_BUTTONS))
        s.feed(struct.pack('>BBHH', 5, 1, 10, 20))
        message = struct.pack('>BBHHB', 5, 0x80 | 1, 10, 20, 2)
        s.feed(message[:6])
        self.assertEqual(len(server.backend.events), 1)
        s.feed(message[6:])
        s.feed(struct.pack('>BBHHB', 5, 0x80, 10, 20, 1))
        s.feed(struct.pack('>BBHH', 5, 0, 10, 20))
        self.assertEqual(server.backend.events, [
            ('pointer', 10, 20, 0, 1), ('pointer', 10, 20, 1, 0x101), ('pointer', 10, 20, 0x101, 0x80),
            ('pointer', 10, 20, 0x80, 0)])

    def test_top_bit_is_button_eight_where_not_offered(self):
        server, s = connect()
        s.feed(struct.pack('>BBHHHH', 3, 0, 0, 0, 1600, 1000))
        s.feed(struct.pack('>BBHH', 5, 0x80, 10, 20) + struct.pack('>BBHH', 5, 0, 10, 20))
        self.assertEqual(server.backend.events, [('pointer', 10, 20, 0, 0x80), ('pointer', 10, 20, 0x80, 0)])

    def test_lock_state_goes_out_when_it_changes(self):
        server, s = connect(encodings=(di.ENC_LED_STATE,))
        led = lambda state: struct.pack('>BxH', 0, 1) + struct.pack('>HHHHiB', 0, 0, 0, 0, di.ENC_LED_STATE, state)
        server.backend.locks = di.LED_NUM
        s.feed(struct.pack('>BBHHHH', 3, 0, 0, 0, 1600, 1000))
        self.assertEqual(take(s), led(di.LED_NUM))
        s.feed(struct.pack('>BBHHHH', 3, 1, 0, 0, 1600, 1000))
        self.assertEqual(take(s), b'')
        server.backend.locks = di.LED_NUM | di.LED_CAPS
        s.send_update()
        self.assertEqual(take(s), led(di.LED_NUM | di.LED_CAPS))
        s.feed(struct.pack('>BBHHHH', 3, 1, 0, 0, 1600, 1000))
        s.feed(struct.pack('>BxHi', 2, 1, di.ENC_LED_STATE))
        s.send_update()
        self.assertEqual(take(s), led(di.LED_NUM | di.LED_CAPS))

    def test_no_lock_state_without_the_encoding_or_a_reading(self):
        server, s = connect(encodings=(di.ENC_DESKTOP_SIZE,))
        server.backend.locks = di.LED_CAPS
        s.feed(struct.pack('>BBHHHH', 3, 0, 0, 0, 1600, 1000))
        self.assertEqual(take(s), b'')
        server, s = connect(encodings=(di.ENC_LED_STATE,))
        s.feed(struct.pack('>BBHHHH', 3, 0, 0, 0, 1600, 1000))
        self.assertEqual(take(s), b'')

    def test_held_keys_released_on_close(self):
        server, s = connect()
        s.feed(struct.pack('>BBxxI', 4, 1, 0xffe1))
        s.release()
        self.assertEqual(server.backend.events[-1], ('key', 1000 + 0xffe1, False))

    def test_fence_syncs_then_answers(self):
        server, s = connect(encodings=(di.ENC_FENCE,))
        self.assertEqual(take(s), struct.pack('>B3xIB', 248, 1 << 31, 0))
        s.feed(struct.pack('>BBxxI', 4, 1, 0x61))
        payload = b'cage-input-1'
        s.feed(struct.pack('>B3xIB', 248, (1 << 31) | 1, len(payload)) + payload)
        self.assertEqual(server.backend.events[-1], ('sync',))
        self.assertEqual(take(s), struct.pack('>B3xIB', 248, 1, len(payload)) + payload)
        s.feed(struct.pack('>B3xIB', 248, 1, 0))  # the viewer's answer to ours
        self.assertEqual(take(s), b'')

    def test_desktop_size_request_is_refused(self):
        server, s = connect(encodings=(di.ENC_EXTENDED_DESKTOP_SIZE,))
        s.feed(struct.pack('>BxHHBx', 251, 800, 600, 1) + struct.pack('>IHHHHI', 0, 0, 0, 800, 600, 0))
        out = take(s)
        self.assertEqual(struct.unpack('>HH', out[4:8]), (1, 1))
        self.assertEqual(struct.unpack('>HH', out[8:12]), (1600, 1000))

    def test_unknown_message_is_a_protocol_error(self):
        server, s = connect()
        with self.assertRaises(di.ProtocolError):
            s.feed(b'\x07')


class ClipboardTest(unittest.TestCase):
    def provide(self, text):
        data = text.encode('utf-8') + b'\0'
        body = zlib.compress(struct.pack('>I', len(data)) + data)
        return struct.pack('>B3xiI', 6, -(4 + len(body)), di.CLIP_PROVIDE | di.CLIP_TEXT) + body

    def test_caps_announce_notify_and_provide(self):
        server, s = connect(encodings=(di.ENC_EXTENDED_CLIPBOARD,))
        caps = take(s)
        flags, size = struct.unpack('>II', caps[8:16])
        self.assertTrue(flags & di.CLIP_NOTIFY and flags & di.CLIP_PROVIDE and flags & di.CLIP_TEXT)
        self.assertEqual(size, di.TEXT_LIMIT)

    def test_paste_flow(self):
        server, s = connect(encodings=(di.ENC_EXTENDED_CLIPBOARD, di.ENC_FENCE))
        take(s)
        s.feed(struct.pack('>B3xiI', 6, -4, di.CLIP_NOTIFY | di.CLIP_TEXT))
        self.assertEqual(take(s), struct.pack('>B3xiI', 3, -4, di.CLIP_REQUEST | di.CLIP_TEXT))
        s.feed(self.provide('你好\r\nworld'))
        self.assertEqual(server.backend.text, '你好\nworld')

    def test_guest_text_reaches_viewer(self):
        server, s = connect(encodings=(di.ENC_EXTENDED_CLIPBOARD,))
        take(s)
        s.feed(struct.pack('>B3xiI', 6, -4, di.CLIP_REQUEST | di.CLIP_TEXT))
        out = take(s)
        kind, length, flags = struct.unpack('>B3xiI', out[:12])
        self.assertEqual((kind, flags), (3, di.CLIP_PROVIDE | di.CLIP_TEXT))
        self.assertEqual(-length, len(out) - 8)
        self.assertEqual(di.clipboard_text(out[12:]), '来宾文字\nline2')

    def test_peek_notifies_only_when_guest_owns(self):
        server, s = connect(encodings=(di.ENC_EXTENDED_CLIPBOARD,))
        take(s)
        s.feed(struct.pack('>B3xiI', 6, -4, di.CLIP_PEEK))
        self.assertEqual(take(s), b'')
        server.backend.guest_owner = True
        s.feed(struct.pack('>B3xiI', 6, -4, di.CLIP_PEEK))
        self.assertEqual(take(s), struct.pack('>B3xiI', 3, -4, di.CLIP_NOTIFY | di.CLIP_TEXT))

    def test_latin1_cut_text(self):
        server, s = connect()
        s.feed(struct.pack('>B3xI', 6, 5) + 'caf\xe9!'.encode('latin-1'))
        self.assertEqual(server.backend.text, 'caf\xe9!')

    def test_oversized_text_is_refused(self):
        data = b'x' * (di.TEXT_LIMIT + 10)
        body = zlib.compress(struct.pack('>I', len(data)) + data)
        with self.assertRaises(di.ProtocolError):
            di.clipboard_text(body)

    def test_oversized_wire_message_is_refused_before_reading(self):
        server, s = connect()
        with self.assertRaises(di.ProtocolError):
            s.feed(struct.pack('>B3xi', 6, -(di.WIRE_LIMIT + 1)))


def update(s, w=1600, h=1000):
    s.feed(struct.pack('>BBHHHH', 3, 1, 0, 0, w, h))
    return take(s)


class CursorTest(unittest.TestCase):
    ARROW = di.Cursor(5, 2, 1, 1, 0, [0xff112233, 0x00000000])

    def test_premultiplied_alpha_becomes_straight(self):
        c = di.Cursor(1, 3, 1, 0, 0, [0x80402010, 0xff0000ff, 0])
        self.assertEqual(c.rgba(), [(127, 63, 31, 128), (0, 0, 255, 255), (0, 0, 0, 0)])

    def test_hot_spot_stays_inside(self):
        c = di.Cursor(1, 4, 4, 9, 9, [0] * 16)
        self.assertEqual((c.xhot, c.yhot), (3, 3))

    def test_alpha_cursor_where_offered(self):
        server, s = connect(encodings=(di.ENC_VMWARE_CURSOR, di.ENC_CURSOR))
        server.backend.shape = self.ARROW
        rect = struct.pack('>HHHHiBx', 1, 0, 2, 1, di.ENC_VMWARE_CURSOR, 1) + bytes([0x11, 0x22, 0x33, 0xff, 0, 0, 0, 0])
        self.assertEqual(update(s), struct.pack('>BxH', 0, 1) + rect)
        # The same shape is not sent again.
        self.assertEqual(update(s), b'')
        server.backend.shape = di.Cursor(6, 1, 1, 0, 0, [0xff000000])
        s.send_update()
        self.assertEqual(take(s), struct.pack('>BxH', 0, 1) + struct.pack('>HHHHiBx', 0, 0, 1, 1, di.ENC_VMWARE_CURSOR, 1) + bytes([0, 0, 0, 255]))

    def test_classic_cursor_in_the_viewer_format(self):
        server, s = connect(encodings=(di.ENC_CURSOR,))
        server.backend.shape = self.ARROW
        pixels = struct.pack('<II', 0x112233, 0)
        self.assertEqual(update(s), struct.pack('>BxH', 0, 1) + struct.pack('>HHHHi', 1, 0, 2, 1, di.ENC_CURSOR) + pixels + b'\x80')
        # RGB565, big endian: sent again in that format.
        s.feed(struct.pack('>B3xBBBBHHHBBB3x', 0, 16, 16, 1, 1, 31, 63, 31, 11, 5, 0))
        rgb565 = (0x11 * 31 // 255) << 11 | (0x22 * 63 // 255) << 5 | (0x33 * 31 // 255)
        self.assertEqual(update(s), struct.pack('>BxH', 0, 1) + struct.pack('>HHHHi', 1, 0, 2, 1, di.ENC_CURSOR) + struct.pack('>HH', rgb565, 0) + b'\x80')

    def test_mask_rows_are_padded_to_bytes(self):
        c = di.Cursor(1, 9, 2, 0, 0, [0xff000000] * 9 + [0] * 8 + [0xff000000])
        rect = di.cursor_rect(c, {di.ENC_CURSOR}, di.SERVER_FORMAT)
        self.assertEqual(rect[-4:], bytes([0xff, 0x80, 0x00, 0x80]))

    def test_no_cursor_without_the_encoding(self):
        server, s = connect(encodings=(di.ENC_DESKTOP_SIZE,))
        server.backend.shape = self.ARROW
        self.assertEqual(update(s), b'')

    def test_new_encodings_send_the_shape_again(self):
        server, s = connect(encodings=(di.ENC_VMWARE_CURSOR,))
        server.backend.shape = self.ARROW
        self.assertTrue(update(s))
        s.feed(struct.pack('>BxHi', 2, 1, di.ENC_VMWARE_CURSOR))
        self.assertTrue(update(s))


class ServerSizeTest(unittest.TestCase):
    def test_size_reaches_callback_at_start_and_on_change(self):
        sizes = []
        with tempfile.TemporaryDirectory() as d:
            backend = FakeBackend()
            backend.fileno = lambda: listener.fileno()
            import socket
            listener = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
            try:
                server = di.Server('tcp:127.0.0.1:0', None, backend_factory=lambda _: backend, name='gpu-head-2',
                                   on_size=lambda w, h: sizes.append((w, h)))
                self.assertEqual(server.name, 'gpu-head-2')
                backend.width, backend.height = 1000, 700
                server.size_changed()
                server.listener.close()
            finally:
                listener.close()
        self.assertEqual(sizes, [(1600, 1000), (1000, 700)])


class ServerRefitTest(unittest.TestCase):
    def test_refit_from_another_thread_reaches_the_display_once(self):
        import socket
        import threading
        backend = FakeBackend()
        # The display's connection stays quiet: one end of a pair nobody
        # writes to. An unconnected socket reads as hung up on Linux.
        display, peer = socket.socketpair()
        fits = []
        backend.fileno = lambda: display.fileno()
        backend.tick = lambda: None
        backend.refit = lambda size: fits.append((threading.current_thread(), size))
        try:
            server = di.Server('tcp:127.0.0.1:0', None, backend_factory=lambda _: backend)
            server.turn(timeout=0)
            self.assertEqual(fits, [])
            caller = threading.Thread(target=lambda: (server.refit((1400, 1000)), server.refit()))
            caller.start()
            caller.join()
            server.turn(timeout=5)
            # Both calls woke the loop before it ran: one fit, in the loop's thread,
            # with the last size given.
            self.assertEqual(fits, [(threading.current_thread(), (1400, 1000))])
            server.turn(timeout=0)
            self.assertEqual(len(fits), 1)
            server.listener.close()
            server.woken.close()
            server.wake.close()
        finally:
            display.close()
            peer.close()


class HeldTest(unittest.TestCase):
    def test_press_and_release(self):
        held = di.Held()
        self.assertEqual(held.steps(22, True), [True])
        self.assertEqual(held.steps(22, False), [False])
        self.assertEqual(held.steps(22, True), [True])

    def test_a_held_key_pressed_again_is_let_go_and_pressed(self):
        held = di.Held()
        held.steps(22, True)
        self.assertEqual(held.steps(22, True), [False, True])
        self.assertEqual(held.steps(22, True), [False, True])
        self.assertEqual(held.steps(22, False), [False])

    def test_another_key_between_does_not_end_the_repeat(self):
        held = di.Held()
        held.steps(22, True)
        self.assertEqual(held.steps(248, True), [True])
        self.assertEqual(held.steps(248, False), [False])
        self.assertEqual(held.steps(22, True), [False, True])

    def test_a_modifier_pressed_again_stays_down(self):
        held = di.Held(modifiers=[50, 37])
        self.assertEqual(held.steps(50, True), [True])
        self.assertEqual(held.steps(50, True), [])
        self.assertEqual(held.steps(50, False), [False])

    def test_a_release_of_a_key_not_held_still_goes_out(self):
        self.assertEqual(di.Held().steps(22, False), [False])


class KeymapTest(unittest.TestCase):
    def test_main_block_and_extended_keys(self):
        self.assertEqual(di.x_keycode(0x01), 9)      # Escape
        self.assertEqual(di.x_keycode(0x1c), 36)     # Return
        self.assertEqual(di.x_keycode(0x9c), 104)    # KP Enter
        self.assertEqual(di.x_keycode(0xd3), 119)    # Delete
        self.assertEqual(di.x_keycode(0xdb), 133)    # Super_L
        self.assertIsNone(di.x_keycode(0x7f))


if __name__ == '__main__':
    unittest.main()
