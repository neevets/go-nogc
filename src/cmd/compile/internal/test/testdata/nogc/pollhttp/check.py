# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

"""Exercise the audit-mode HTTP service without sleeps or fixed ports."""
import contextlib
import http.client
import socket
import struct
import subprocess
import sys


def receive(sock, status):
    sock.shutdown(socket.SHUT_WR)
    with http.client.HTTPResponse(sock) as response:
        response.begin()
        expected = http.client.responses[status]
        body = response.read()
        if (response.status, response.reason) != (status, expected):
            raise RuntimeError("unexpected status", status, response.status, response.reason)
        if body != (expected + "\n").encode() or response.getheader("Connection") != "close":
            raise RuntimeError("unexpected response", status, body[:100])
    if sock.recv(1):
        raise RuntimeError("trailing bytes")


def run(proc):
    header = proc.stdout.read(2)
    if len(header) != 2:
        raise RuntimeError("missing port", proc.stderr.read())
    address = ("127.0.0.1", int.from_bytes(header, "big"))
    total = 0

    def connect(*, receive_buffer=None):
        nonlocal total
        s = socket.socket(socket.AF_INET, socket.SOCK_STREAM)
        try:
            s.settimeout(5)
            if receive_buffer is not None:
                # Set the window before the handshake. Shrinking it after
                # connect can stall the subsequent drain on loopback.
                s.setsockopt(socket.SOL_SOCKET, socket.SO_RCVBUF, receive_buffer)
            s.connect(address)
        except OSError:
            s.close()
            raise
        total += 1
        return s

    if sys.argv[-1] == "expiry":
        # Fill every slot. The next client is accepted only after the
        # service expires an incomplete request. No client releases a slot.
        with contextlib.ExitStack() as stack:
            idle = [stack.enter_context(connect()) for _ in range(16)]
            for s in idle:
                s.sendall(b"GET /hea")
            with connect() as fast:
                fast.sendall(b"GET /health HTTP/1.1\r\nHost: local\r\n\r\n")
                receive(fast, 200)
            for s in idle:
                if s.recv(1):
                    raise RuntimeError("expected timeout")
        finish(proc, b"clients 17 peak 16 expired 16\n")
        return

    health = b"GET /health HTTP/1.1\r\nHost: local\r\n\r\n"
    with contextlib.ExitStack() as stack:
        # Keep the first fifteen slots occupied with incomplete input.
        pending = [stack.enter_context(connect()) for _ in range(15)]
        for s in pending:
            s.sendall(health[:-1])

        # The sixteenth client advertises a small receive window. Read
        # only the headers so the server cannot finish its 8 MiB write.
        slow = stack.enter_context(connect(receive_buffer=65536))
        slow.sendall(b"GET /large HTTP/1.1\r\nHost: local\r\n\r\n")
        slow.shutdown(socket.SHUT_WR)
        response = stack.enter_context(http.client.HTTPResponse(slow))
        response.begin()
        if response.status != 200 or response.length != 8 << 20:
            raise RuntimeError("unexpected large response")

        # A seventeenth client can enter the listen backlog. Free one
        # slot, then demand a reply before consuming the slow response.
        with connect() as fast:
            fast.sendall(health)
            pending[0].sendall(health[-1:])
            receive(pending[0], 200)
            receive(fast, 200)
        for s in reversed(pending[1:]):
            s.sendall(health[-1:])
            receive(s, 200)
        if response.read() != b"x" * (8 << 20) or slow.recv(1):
            raise RuntimeError("short, corrupt or duplicated write")

    # A reset and EOF part way through a header must release both slots.
    with connect() as s:
        s.sendall(b"GET /")
        s.setsockopt(socket.SOL_SOCKET, socket.SO_LINGER, struct.pack("ii", 1, 0))
    with connect() as s:
        s.sendall(b"GET /health")
        s.shutdown(socket.SHUT_WR)
        if s.recv(1):
            raise RuntimeError("response to incomplete request")

    exact = b"GET / HTTP/1.1\r\nHost: local\r\nX-Pad: "
    exact += b"x" * (8192 - len(exact) - 4) + b"\r\n\r\n"
    cases = [
        (b"GET / HTTP/1.1\r\nhOsT: localhost\r\n\r\n", 200),
        (b"GET /missing HTTP/1.1\r\nHost: local\r\n\r\n", 404),
        (b"POST / HTTP/1.1\r\nHost: local\r\n\r\n", 405),
        (b"GET / HTTP/1.1\r\n\r\n", 400),
        (b"GET / HTTP/1.1\r\nHost: a\r\nHost: b\r\n\r\n", 400),
        (b"GET / HTTP/1.1\r\nHost: a\r\nContent-Length: 1\r\n\r\n", 400),
        (b"GET / HTTP/1.1\r\nHost: a\r\nTransfer-Encoding: chunked\r\n\r\n", 400),
        (b"\r\n\r\n", 400),
        (exact, 200),
        (b"x" * 8192, 431),
    ]
    for request, status in cases:
        with connect() as s:
            s.sendall(request)
            receive(s, status)
    while total < 40:
        with connect() as s:
            s.sendall(health)
            receive(s, 200)
    finish(proc, b"clients 40 peak 16 expired 0\n")


def finish(proc, expected):
    rest, diagnostics = proc.communicate(timeout=5)
    if len(sys.argv) > 2:
        expected += (b"nogcstats slots=0 releases=0 mmap=1 hits=0 returns=1 "
                     b"munmap=1 peak=131072 live=0 cached=0\n")
    if rest or proc.returncode or diagnostics != expected:
        raise RuntimeError("bad exit", proc.returncode, rest, diagnostics)
    print("pollhttp", diagnostics.decode().strip())


with subprocess.Popen([sys.argv[1]], stdout=subprocess.PIPE, stderr=subprocess.PIPE) as proc:
    try:
        run(proc)
    finally:
        if proc.poll() is None:
            proc.kill()
