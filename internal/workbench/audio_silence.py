"""Send on what parec records, without the long silences.

argv is the parec command; its sound is 48 kHz stereo s16le. It goes on in
whole packets of 20 ms: of exact silence the first second in full, then one
packet a second for a player that waits for them. parec records throughout, so
a packet with any sound in it is complete and goes on as soon as it is read.
"""
import os
import subprocess
import sys

PACKET = 48000 * 2 * 2 // 50
SECOND = 50

parec = subprocess.Popen(sys.argv[1:], stdout=subprocess.PIPE)
source = parec.stdout.fileno()
silence = bytes(PACKET)
silent = 0
packet = b""
try:
    while True:
        data = os.read(source, PACKET - len(packet))
        packet += data
        if data and len(packet) < PACKET:
            continue
        silent = silent + 1 if packet == silence else 0
        if silent <= SECOND or silent % SECOND == 1:
            while packet:
                packet = packet[os.write(1, packet):]
        packet = b""
        if not data:
            break
except BrokenPipeError:
    pass  # The connection has ended.
finally:
    parec.kill()
