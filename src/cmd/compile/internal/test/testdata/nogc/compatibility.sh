#!/bin/sh
# Copyright 2026 The Go Authors. All rights reserved.
# Use of this source code is governed by a BSD-style
# license that can be found in the LICENSE file.

# Use the stock testdir runner and goldens. Select by recipe before
# running anything. The host runner stays on the ordinary runtime.
set -eu
export GOROOT=$PWD PATH=$PWD/bin:$PATH CGO_ENABLED=0 GOTOOLCHAIN=local GOFLAGS= GOEXPERIMENT= GOMAXPROCS=4
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
bin/go test -c cmd/internal/testdir -o "$tmp/runner"
python3 - "$tmp" <<'PY'
import os
from pathlib import Path
import re
import subprocess
import sys

tmp = Path(sys.argv[1])
files = sorted(p.name for p in Path("test").glob("*.go")
               if p.read_bytes().split(b"\n", 1)[0] == b"// run")
pattern = "^Test$/^(" + "|".join(map(re.escape, files)) + ")$"
baseline = None
for target in ["", "processheap", "nogc"]:
    env = dict(os.environ, GOEXPERIMENT=target)
    subprocess.run(["bin/go", "list", "-export", "std"], env=env, check=True,
                   stdout=subprocess.DEVNULL)
    # Bound memory per process, in particular on tests that expect
    # heap reclamation. Timeouts or incomplete results invalidate the run.
    result = subprocess.run(
        ["sh", "-ec", 'ulimit -v 2500000; ulimit -t 45; exec timeout -k 2 170 "$@"',
         "testdir", str(tmp / "runner"), "-test.v", "-test.short", "-test.parallel=4",
         "-test.timeout=155s", "-test.run=" + pattern],
        env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    log = result.stdout.decode(errors="replace")
    matches = re.findall(r"^\s*--- (PASS|FAIL|SKIP): Test/(\S+) ", log, re.M)
    status = {name: state for state, name in matches}
    failures = sorted(f for f in files if status.get(f) == "FAIL")
    if (len(matches) != len(files) or sorted(status) != files or
            result.returncode != int(bool(failures))):
        sys.exit("incomplete test run\n" + log[-2000:])
    active = {name for name in files if status[name] != "SKIP"}
    if baseline is None:
        if failures or not active:
            sys.exit("ordinary Go control failed: " + str(failures))
        baseline = active
    if active != baseline:
        sys.exit("different test selections for " + target)
    passed = len(active) - len(failures)
    print(target or "normal", f"{passed}/{len(active)} {100*passed/len(active):.1f}%",
          "skipped", len(files) - len(active), flush=True)
    if failures:
        print("failed", *failures, flush=True)
PY
