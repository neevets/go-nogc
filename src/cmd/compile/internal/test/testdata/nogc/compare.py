#!/usr/bin/env python3
# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

"""Compare the unmodified packet executables on Linux/amd64. Run from GOROOT."""

import os
from pathlib import Path
from statistics import median
import subprocess
from tempfile import TemporaryDirectory
import time

SOURCE = Path(__file__).parent / "packet/main.go"
WANT = b"187290\n"


def elapsed(exe):
    start = time.perf_counter_ns()
    run = subprocess.run([exe], stderr=subprocess.PIPE, check=True, timeout=5)
    elapsed_us = (time.perf_counter_ns() - start) / 1000
    if run.stderr != WANT:
        raise RuntimeError(run.stderr)
    return elapsed_us


def resident(exe):
    # Hold the program at its final println, after the packet has returned.
    # This avoids racing a very short process or measuring the parent Python
    # interpreter's high-water mark with wait4. Timing uses a separate run.
    r, w = os.pipe()
    with os.fdopen(r, "rb", buffering=0) as reader, os.fdopen(w, "wb", buffering=0) as writer:
        os.set_blocking(w, False)
        filled = 0
        try:
            while True:
                filled += os.write(w, bytes(4096))
        except BlockingIOError:
            pass
        os.set_blocking(w, True)
        with subprocess.Popen([exe], stderr=writer) as child:
            writer.close()
            try:
                proc = Path("/proc") / str(child.pid)
                deadline = time.monotonic() + 2
                while not any("pipe_write" in f.read_text() for f in proc.glob("task/*/wchan")):
                    if child.poll() is not None or time.monotonic() > deadline:
                        raise RuntimeError("Cannot observe pipe_write in /proc")
                    time.sleep(0.001)
                lines = (proc / "smaps_rollup").read_text().splitlines()
                rss = next(int(line.split()[1]) for line in lines if line.startswith("Rss:"))
                threads = len(list((proc / "task").iterdir()))
                while filled:
                    filled -= len(reader.read(filled))
                if child.wait(timeout=5) or reader.read() != WANT:
                    raise RuntimeError("bad packet output")
                return rss, threads
            finally:
                if child.poll() is None:
                    child.kill()


def main():
    with TemporaryDirectory() as tmp:
        programs = [Path(tmp) / mode for mode in ("normal", "nogc")]
        samples = {exe: [] for exe in programs}
        for exe in programs:
            env = dict(os.environ, CGO_ENABLED="0", GOFLAGS="", GOTOOLCHAIN="local",
                       GOEXPERIMENT="nogc" if exe.name == "nogc" else "")
            subprocess.run(["./bin/go", "build", "-o", exe, SOURCE], env=env, check=True)
            for _ in range(5):
                elapsed(exe)
        for i in range(101):
            for exe in programs[::1 if i % 2 == 0 else -1]:
                samples[exe].append(elapsed(exe))
        print("mode bytes rss_KiB threads launch_to_exit_us")
        for exe in programs:
            rss, threads = zip(*(resident(exe) for _ in range(5)))
            if exe.name == "nogc" and max(threads) != 1:
                raise RuntimeError("more than one standalone thread")
            print(exe.name, exe.stat().st_size, median(rss), median(threads),
                  round(median(samples[exe]), 1))


if __name__ == "__main__":
    main()
