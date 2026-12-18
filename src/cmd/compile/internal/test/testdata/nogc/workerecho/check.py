# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

"""Check cooperative scheduling on real sockets, including cancellation during panic."""
import contextlib
import re
import socket
import subprocess
import sys


def expect(sock, data):
    received = bytearray()
    while len(received) < len(data):
        block = sock.recv(min(65536, len(data) - len(received)))
        if not block:
            raise RuntimeError("premature EOF")
        received.extend(block)
    if received != data:
        raise RuntimeError("corrupt response")


def exchange(sock, data):
    sock.sendall(data)
    expect(sock, data)


def finish(sock):
    sock.shutdown(socket.SHUT_WR)
    if sock.recv(1):
        raise RuntimeError("trailing data")


def run(proc, mode):
    port = int(proc.stderr.readline())
    with contextlib.ExitStack() as stack:
        def connect():
            s = stack.enter_context(socket.socket())
            s.settimeout(8)
            s.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, 65536)
            s.connect(("127.0.0.1", port))
            return s

        # A reply on each socket proves that all four handlers actually
        # started. The previous handlers must park to let the next run.
        peers = [connect() for _ in range(4)]
        for i, peer in enumerate(peers):
            exchange(peer, bytes([65 + i]))
        if mode == "panic":
            peers[2].sendall(b"!")
        elif mode == "expiry":
            fast = connect()
            exchange(fast, b"after timeout")
            finish(fast)
            for s in peers:
                if s.recv(1):
                    raise RuntimeError("incomplete timeout")
        else:
            slow = peers[0]
            slow.sendall(b"!")
            expect(slow, b"x")
            # Leave most of the reply unread. A different handler must
            # complete a round trip before the blocked write can drain.
            for i in [3, 1, 2]:
                exchange(peers[i], bytes([i]) * (65537 + i))
                finish(peers[i])
            expect(slow, b"x" * ((8 << 20) - 1))
            if slow.recv(1):
                raise RuntimeError("long response")
            # Reuse slots, then cross the Serve boundary on the same fd.
            for i in range(9):
                s = connect()
                exchange(s, bytes([i]) * 1500)
                finish(s)

        out, err = proc.communicate(timeout=5)
        lines = err.decode().splitlines()
        panic = mode == "panic"
        expected = 4 if panic else 5 if mode == "expiry" else 12
        if out or proc.returncode != (2 if panic else 0):
            raise RuntimeError("exit", proc.returncode, out, lines)
        if panic and lines.pop() != "panic: standalone Go program terminated":
            raise RuntimeError("missing panic")
        stats = lines.pop()
        if not re.fullmatch(r"nogcstats slots=0 releases=0 mmap=7 hits=\d+ returns=\d+ "
                            r"munmap=7 peak=1310720 live=0 cached=0", stats):
            raise RuntimeError("unbalanced mappings", stats)
        if mode == "audit":
            if not re.fullmatch(r"net accepted=1 peak=1 reads=\d+ writes=0 expired=0", lines.pop()):
                raise RuntimeError("listener reuse")
        if len(lines) != 1:
            raise RuntimeError("diagnostics", lines)
        m = re.fullmatch(r"net accepted=(\d+) peak=4 reads=(\d+) writes=(\d+) expired=(\d+)", lines[0])
        if (not m or int(m[1]) != expected or int(m[2]) < 3 or
                (mode == "audit" and int(m[3]) == 0) or
                int(m[4]) != (4 if mode == "expiry" else 0)):
            raise RuntimeError("scheduler", lines)
        print(mode, lines[0], stats)


with subprocess.Popen([sys.argv[1]], stdout=subprocess.PIPE, stderr=subprocess.PIPE) as process:
    try:
        run(process, sys.argv[2])
    finally:
        if process.poll() is None:
            process.kill()
