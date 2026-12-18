# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

"""Drive the standalone TCP echo probe over an ephemeral loopback port."""
import socket
import subprocess
import sys


def check(size):
    with subprocess.Popen([sys.argv[1]], stdout=subprocess.PIPE, stderr=subprocess.PIPE) as proc:
        try:
            header = proc.stdout.read(2)
            if len(header) != 2:
                raise RuntimeError("no listening port", proc.stderr.read())
            port = int.from_bytes(header, "big")
            with socket.create_connection(("127.0.0.1", port), timeout=5) as client:
                data = (bytes(range(256)) * (size // 256 + 1))[:size]
                for start in range(0, size, 8191):
                    client.sendall(data[start:start+8191])
                client.shutdown(socket.SHUT_WR)
                reply = bytearray()
                while chunk := client.recv(4093):
                    reply.extend(chunk)
                if data != reply:
                    raise RuntimeError("echo mismatch", len(data), len(reply))
            count, stats = proc.communicate(timeout=5)
            if proc.returncode or count != size.to_bytes(8, "big"):
                raise RuntimeError("echo exit", proc.returncode, count, stats)
            if len(sys.argv) > 2:
                if stats != (b"nogcstats slots=0 releases=0 mmap=1 hits=0 returns=1 "
                             b"munmap=1 peak=131072 live=0 cached=0\n"):
                    raise RuntimeError("unexpected balance", stats)
            elif stats:
                raise RuntimeError("unexpected diagnostics", stats)
            print("TCP echo", size, stats.decode().strip())
        finally:
            if proc.poll() is None:
                proc.kill()


for length in (0, 1, 262177):
    check(length)
