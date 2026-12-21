# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style license in the LICENSE file.
"""Compare clean-cache builds and cached rebuilds with a fresh output file."""
import csv
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import time

root = Path(__file__).resolve().parents[2]
stock = Path(os.environ["STOCK_GO"]).resolve()
fork = root / "bin/go"
env = dict(os.environ, GOTOOLCHAIN="local", GOWORK="off", GOFLAGS="",
           CGO_ENABLED="0", GOOS="linux", GOARCH="amd64", GOAMD64="v1",
           GOEXPERIMENT="", GOMAXPROCS="8")
env.pop("GOROOT", None)
for go in (stock, fork):
    version = subprocess.check_output([go, "version"], env=env, text=True)
    if version.strip() != "go version go1.27.5 linux/amd64":
        sys.exit(version)
bot = root / "misc/nogc/botapi"
subprocess.run([stock, "mod", "download"], cwd=bot, env=env, check=True)
env["GOPROXY"] = "off"
writer = csv.writer(sys.stdout, lineterminator="\n")
writer.writerow(["workload", "trial", "profile", "cache", "ms", "bytes"])
for trial in range(1, 6):
    for app, cwd, target in [("api", root, "misc/nogc/api/main.go"), ("botapi", bot, ".")]:
        order = [(stock, ""), (fork, "hybridgc")]
        if trial % 2 == 0:
            order.reverse()
        for go, experiment in order:
            with tempfile.TemporaryDirectory() as tmp:
                env.update(GOCACHE=str(Path(tmp) / "cache"), GOEXPERIMENT=experiment)
                binary = Path(tmp) / app
                cmd = [go, "build", "-buildvcs=false", "-trimpath", "-o", binary, target]
                for cache in ("cold", "warm"):
                    start = time.perf_counter_ns()
                    subprocess.run(cmd, cwd=cwd, env=env, check=True)
                    ms = (time.perf_counter_ns() - start) / 1e6
                    writer.writerow([app, trial, experiment or "go1.27.5", cache,
                                     f"{ms:.3f}", binary.stat().st_size])
                    sys.stdout.flush()
                    binary.unlink()
