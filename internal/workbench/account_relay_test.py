"""The host tools case additionally requires a privileged Linux network namespace."""
import asyncio
import os
import runpy
import select
import shutil
import socket
import struct
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch


@unittest.skipUnless(hasattr(asyncio, "start_unix_server"), "the guest relay uses Unix domain sockets")
class AccountDNSTest(unittest.IsolatedAsyncioTestCase):
    async def test_concurrent_lookups_leave_room_for_other_questions(self):
        script = Path(__file__).with_name("account-relay.py")
        received = []

        async def upstream(reader, writer):
            try:
                header = await reader.readuntil(b"\r\n\r\n")
                size = int(header.split(b"Content-Length: ")[1].split(b"\r\n", 1)[0])
                query = await reader.readexactly(size)
                received.append(query[2:])
                reply = query[:2] + b"\x81\x80" + query[4:]
                writer.write(f"HTTP/1.1 200 OK\r\nContent-Length: {size}\r\n\r\n".encode() + reply)
                await writer.drain()
            finally:
                writer.close()

        answers = asyncio.Queue()

        class Transport:
            def sendto(self, data, peer):
                answers.put_nowait((data, peer))

        with tempfile.TemporaryDirectory() as directory:
            endpoint = str(Path(directory) / "dns.sock")
            with patch.object(sys, "argv", [str(script), endpoint, "", "", "18962"]):
                relay = runpy.run_path(str(script))
            udp = relay["UDP"]()
            udp.connection_made(Transport())
            question = b"\x01\x00\x00\x01" + bytes(6) + b"\x03api\x07example\x00\x00\x01\x00\x01"
            other = question.replace(b"api", b"web")
            async with await asyncio.start_unix_server(upstream, endpoint):
                expected = []
                for i, body in enumerate([question] * 32 + [other]):
                    peer = ("127.0.0.1", 10000 + i)
                    ident = i.to_bytes(2, "big")
                    udp.datagram_received(ident + body, peer)
                    expected.append((ident + b"\x81\x80" + body[2:], peer))
                replies = [await asyncio.wait_for(answers.get(), 2) for _ in expected]
                self.assertCountEqual(received, [question, other])
                self.assertCountEqual(replies, expected)
                # A later lookup must go through the host's current authorization.
                udp.datagram_received(bytes(2) + question, expected[0][1])
                self.assertEqual(await asyncio.wait_for(answers.get(), 2), expected[0])
                self.assertCountEqual(received, [question, other, question])

    async def test_datagrams_go_to_the_route_or_are_refused(self):
        script = Path(__file__).with_name("account-relay.py")
        requests = []

        async def upstream(reader, writer):
            # The host: 8.8.8.8 answers, every other address is refused.
            try:
                requests.append((await reader.readuntil(b"\r\n\r\n")).split(b"\r\n", 1)[0])
                if len(requests) == 1:
                    writer.write(b"HTTP/1.1 403 Forbidden\r\n\r\n")
                    return
                writer.write(b"HTTP/1.1 200 OK\r\n\r\n")
                while True:
                    size = int.from_bytes(await reader.readexactly(2), "big")
                    body = await reader.readexactly(size)
                    if body[0] == 2 and body[3:7] == bytes([9, 9, 9, 9]):
                        continue  # does not answer pings
                    if body[3:7] == bytes([8, 8, 8, 8]):
                        reply = size.to_bytes(2, "big") + body
                        writer.write(reply[:5])
                        await writer.drain()
                        await asyncio.sleep(0.01)
                        writer.write(reply[5:])
                    else:
                        writer.write(b"\x00\x09\x01" + body[1:9])
            except asyncio.IncompleteReadError:
                pass
            finally:
                writer.close()

        with tempfile.TemporaryDirectory() as directory:
            endpoint = str(Path(directory) / "route.sock")
            with patch.object(sys, "argv", [str(script), endpoint, "", "", "18962"]):
                relay = runpy.run_path(str(script))
            kernel, device = socket.socketpair(socket.AF_UNIX, socket.SOCK_DGRAM)
            kernel.setblocking(False)
            device.setblocking(False)
            loop = asyncio.get_running_loop()
            datagrams = relay["Datagrams"](device.fileno())
            local = datagrams.LOCAL

            def send(local_port, remote, port, payload, sender=local, fragment=0x4000):
                size = 8 + len(payload)
                head = relay["ipv4"](17, sender, socket.inet_aton(remote), size)
                head = head[:6] + fragment.to_bytes(2, "big") + head[8:]
                kernel.send(head + struct.pack("!HHHH", local_port, port, size, 0) + payload)

            async def arrived():
                packet = await asyncio.wait_for(loop.sock_recv(kernel, 65535), 3)
                self.assertEqual(relay["checksum"](packet[:20]), 0)
                self.assertEqual(packet[16:20], local)
                self.assertEqual(int.from_bytes(packet[2:4], "big"), len(packet))
                return packet

            def refused(packet, local_port, remote, port):
                self.assertEqual((packet[9], packet[20], packet[21]), (1, 3, 3))
                self.assertEqual(relay["checksum"](packet[20:]), 0)
                about = packet[28:]
                self.assertEqual((about[9], about[12:16], about[16:20]), (17, local, socket.inet_aton(remote)))
                self.assertEqual(struct.unpack("!HH", about[20:24]), (local_port, port))

            async with await asyncio.start_unix_server(upstream, endpoint):
                loop.add_reader(device, datagrams.readable)
                try:
                    # The route is closed: the program hears so, now and for
                    # the next datagrams, without another request each time.
                    send(4000, "8.8.8.8", 443, b"early")
                    refused(await arrived(), 4000, "8.8.8.8", 443)
                    send(4000, "8.8.8.8", 443, b"early")
                    refused(await arrived(), 4000, "8.8.8.8", 443)
                    self.assertEqual(requests, [b"GET /udp HTTP/1.1"])
                    datagrams.closed_until = 0
                    # What comes before the stream is up is held, in order.
                    for payload in (b"one", b"", b"x" * 60000):
                        send(4001, "8.8.8.8", 443, payload)
                    for payload in (b"one", b"", b"x" * 60000):
                        packet = await arrived()
                        self.assertEqual(packet[12:16], socket.inet_aton("8.8.8.8"))
                        self.assertEqual(struct.unpack("!HHHH", packet[20:28]), (443, 4001, 8 + len(payload), 0))
                        self.assertEqual(packet[28:], payload)
                    send(4002, "1.1.1.1", 443, b"no")
                    refused(await arrived(), 4002, "1.1.1.1", 443)
                    # Private, DNS, multicast, spoofed and partial ones stay.
                    send(4003, "10.0.0.1", 443, b"no")
                    send(4003, "8.8.8.8", 53, b"no")
                    send(4003, "224.0.0.251", 5353, b"no")
                    send(4003, "8.8.8.8", 443, b"no", sender=socket.inet_aton("10.0.0.2"))
                    send(4003, "8.8.8.8", 443, b"no", fragment=0x2000)
                    send(4003, "8.8.8.8", 443, b"last")
                    self.assertEqual((await arrived())[28:], b"last")

                    def ping(remote, sequence, payload, kind=8):
                        message = struct.pack("!BBHHH", kind, 0, 0, 4004, sequence) + payload
                        head = relay["ipv4"](1, local, socket.inet_aton(remote), len(message))
                        kernel.send(head + message)

                    # A ping comes back only when the host returns it.
                    ping("9.9.9.9", 1, b"no")
                    ping("10.0.0.1", 1, b"no")
                    ping("8.8.8.8", 1, b"no", kind=13)
                    for payload in (b"even", b"odd", b"", b"x" * 60001):
                        ping("8.8.8.8", 2, payload)
                        packet = await arrived()
                        self.assertEqual((packet[9], packet[12:16]), (1, socket.inet_aton("8.8.8.8")))
                        self.assertEqual(relay["checksum"](packet[20:]), 0)
                        self.assertEqual(struct.unpack("!BBHH", packet[20:22] + packet[24:28]), (0, 0, 4004, 2))
                        self.assertEqual(packet[28:], payload)
                    self.assertEqual(len(requests), 2)
                finally:
                    loop.remove_reader(device)
                    if datagrams.writer:
                        datagrams.writer.close()
                    await asyncio.sleep(0.05)
                    kernel.close()
                    device.close()

    async def test_dns_survives_busy_connections_and_identifies_udp(self):
        script = Path(__file__).with_name("account-relay.py")
        received = []

        async def upstream(reader, writer):
            try:
                request = await reader.readuntil(b"\r\n\r\n")
                received.append(request.split(b"\r\n", 1)[0])
                self.assertEqual(await reader.readexactly(5), b"query")
                writer.write(b"HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nreply")
                await writer.drain()
            finally:
                writer.close()

        with tempfile.TemporaryDirectory() as directory:
            endpoint = str(Path(directory) / "dns.sock")
            with patch.object(sys, "argv", [str(script), endpoint, "", "", "18962"]):
                relay = runpy.run_path(str(script))
            while not relay["slots"].locked():
                await relay["slots"].acquire()
            async with await asyncio.start_unix_server(upstream, endpoint):
                udp = relay["UDP"]()
                done = asyncio.get_running_loop().create_future()

                class Transport:
                    def sendto(self, data, peer):
                        done.set_result(data)

                udp.connection_made(Transport())
                udp.datagram_received(b"query", ("127.0.0.1", 12345))
                self.assertEqual(await asyncio.wait_for(done, 2), b"reply")
                async with await asyncio.start_server(relay["dns_tcp"], "127.0.0.1", 0) as server:
                    reader, writer = await asyncio.open_connection(*server.sockets[0].getsockname())
                    try:
                        writer.write(b"\x00\x05query")
                        await writer.drain()
                        self.assertEqual(await asyncio.wait_for(reader.readexactly(7), 2), b"\x00\x05reply")
                    finally:
                        writer.close()
                        await writer.wait_closed()
            self.assertEqual(received, [b"POST /dns?udp=1 HTTP/1.1", b"POST /dns HTTP/1.1"])


@unittest.skipUnless(sys.platform == "linux" and os.geteuid() == 0 and shutil.which("ip"),
                     "requires Linux network namespaces and iproute2")
class AccountHostToolsTest(unittest.TestCase):
    def test_existing_account_reconnects_when_host_tools_restart(self):
        relay = Path(__file__).with_name("account-relay.py")
        with tempfile.TemporaryDirectory() as directory:
            endpoint = Path(directory) / "tools.sock"
            # The relay starts before host tools, in its own network namespace.
            command = ["unshare", "-n", "sh", "-ec", 'ip link set lo up; exec "$@"', "--",
                       sys.executable, str(relay), directory + "/unused-egress",
                       directory + "/browser.sock", str(endpoint), "18962"]
            with subprocess.Popen(command, stdin=subprocess.PIPE, stdout=subprocess.PIPE) as process:
                try:
                    self.assertTrue(select.select([process.stdout], [], [], 5)[0], "relay startup timed out")
                    self.assertTrue(process.stdout.readline().startswith(b"ready "))
                    client = ["nsenter", "-t", str(process.pid), "-n", sys.executable, "-c",
                              "import socket; s = socket.create_connection(('127.0.0.1', 18962), 3); "
                              "s.sendall(b'authenticated request'); print(s.recv(100).decode())"]
                    for response in (b"first server", b"restarted server"):
                        with socket.socket(socket.AF_UNIX) as server:
                            server.settimeout(3)
                            server.bind(str(endpoint))
                            server.listen()
                            with subprocess.Popen(client, stdout=subprocess.PIPE) as caller:
                                conn, _ = server.accept()
                                with conn, conn.makefile("rb") as request:
                                    self.assertEqual(request.read(len(b"authenticated request")),
                                                     b"authenticated request")
                                    conn.sendall(response)
                                self.assertEqual(caller.communicate(timeout=5)[0].strip(), response)
                        endpoint.unlink()
                finally:
                    process.stdin.close()
                    process.wait(timeout=5)


if __name__ == "__main__":
    unittest.main()
