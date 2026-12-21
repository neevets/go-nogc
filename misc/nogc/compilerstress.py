#!/usr/bin/env python3
# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

"""Compile one large package and compare all profiles. Run from GOROOT on linux/amd64."""

import os
from pathlib import Path
import resource
import subprocess
from tempfile import TemporaryDirectory


def source():
    # Keep distinct allocation sites in the compiler, not just a long
    # run-time loop. Exercise both stack bounds and changing region sizes.
    functions = ["package main"]
    calls = []
    for k in range(512):
        bound = f"min(n, {65 + 3*k})"
        size = (bound, "n", "n & 2047", bound)[k % 4]
        snapshot = """
        s := string(a)
        a[len(a)-1] ^= 0xff
        if s[len(s)-1] != tag { panic("snapshot") }
        sum += uint64(s[0])""" if k % 4 == 1 else ""
        functions.append(f"""
//go:noinline
func test{k}(n int, tag byte) uint64 {{
    var sum uint64
    for i := range 3 {{
        a := make([]byte, {size})
        if len(a) != {size} || cap(a) != len(a) {{ panic("size") }}
        if len(a) == 0 {{ continue }}
        if a[0] != 0 || a[len(a)-1] != 0 {{ panic("stale") }}
        a[0], a[len(a)-1] = byte(i), tag
        sum += uint64(len(a)) + uint64(a[0]) + uint64(a[len(a)-1]){snapshot}
    }}
    return sum
}}""")
        calls.append(f"sum += test{k}(n, {k % 255 + 1})")
    functions.append("""
func main() {
    var sum uint64
    for _, n := range [...]int{0,1,32,33,63,64,65,255,1500,2047,2048,2049,65535,65536,65537,131072,131073} {
""")
    return "\n".join(functions + calls + ["}", "println(sum)", "}"])


def limit_standalone():
    resource.setrlimit(resource.RLIMIT_AS, (16 << 20, 16 << 20))


def main():
    env = dict(os.environ, CGO_ENABLED="0", GOFLAGS="", GOTOOLCHAIN="local")
    env.pop("GOROOT", None)
    with TemporaryDirectory() as tmp:
        src = Path(tmp) / "main.go"
        src.write_text(source())
        exe = Path(tmp) / "stress"
        for mode in ("stock", "normal", "hybridgc", "processheap", "nogc"):
            go = os.environ.get("STOCK_GO") if mode == "stock" else "bin/go"
            if not go:
                continue
            env["GOEXPERIMENT"] = "" if mode in ("stock", "normal") else mode
            subprocess.run([go, "build", "-buildvcs=false", "-o", exe, src],
                           env=env, check=True, timeout=180)
            for _ in range(3):
                run = subprocess.run([exe], capture_output=True, timeout=10,
                                     preexec_fn=limit_standalone if mode == "nogc" else None)
                # Same golden for every build, including the stock control.
                if run.returncode or run.stdout or run.stderr != b"191174619\n":
                    raise SystemExit(f"{mode}: {run}")
            print(mode, "3/3", run.stderr.decode().strip(), flush=True)


if __name__ == "__main__":
    main()
