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
import json
import os
from pathlib import Path
import re
import subprocess
import sys

tmp = Path(sys.argv[1])
files = sorted(p.name for p in Path("test").glob("*.go")
               if p.read_bytes().split(b"\n", 1)[0] == b"// run")
pattern = "^Test$/^(" + "|".join(map(re.escape, files)) + ")$"


# These upstream tests specifically rely on collection or finalization.
# Keep reporting them as failures. A new failure or a different diagnostic
# should still fail the check.
processheap_limits = {
    "deferfin.go": "panic: not all finalizers are called",
    "gc2.go": "too many objects left:",
    "heapsampling.go": "fatal error: out of memory",
    "init1.go": "panic: init1",
    "mallocfin.go": "not enough finalizing:",
    "stackobj.go": "panic: heap object never collected",
    "stackobj3.go": "panic: bad liveness",
    "tinyfin.go": "panic: not all finalizers are called",
}


def outcome(target, log):
    # A panic or tool failure must never count as an expected rejection,
    # even if the compiler also emitted an ordinary diagnostic.
    if "internal compiler error" in log:
        return "compiler-error"
    if "fatal error: out of memory" in log:
        return "out-of-memory"
    if re.search(r"panic:|fatal error:|signal: ", log):
        return "panic-or-signal"
    if target == "nogc":
        if "link: nogc: " in log:
            return "link-rejected"
        if re.search(r"\.go:\d+(?::\d+)?: [^\n]*\bnogc(?:strict)?: ", log):
            return "compile-rejected"
    return "other-failure"


baseline = None
unexpected = False
for target in ["", "hybridgc", "processheap", "nogc"]:
    env = dict(os.environ, GOEXPERIMENT=target)
    subprocess.run(["bin/go", "list", "-export", "std"], env=env, check=True,
                   stdout=subprocess.DEVNULL)
    # Bound memory per process, in particular on tests that expect
    # heap reclamation. Timeouts or incomplete results invalidate the run.
    result = subprocess.run(
        ["sh", "-ec", 'ulimit -v 2500000; ulimit -t 45; exec timeout -k 2 170 "$@"',
         "testdir", str(tmp / "runner"), "-test.v=test2json", "-test.short", "-test.parallel=4",
         "-test.timeout=155s", "-test.run=" + pattern],
        env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
    # Use the normal host tool to attribute interleaved diagnostics to
    # their subtests. Keep the runner's own exit code for timeout checks.
    events = subprocess.run(["bin/go", "tool", "test2json"], input=result.stdout,
                            stdout=subprocess.PIPE, check=True)
    status, logs = {}, {}
    for line in events.stdout.splitlines():
        event = json.loads(line)
        test = event.get("Test", "")
        if not test.startswith("Test/"):
            continue
        name = test[len("Test/"):]
        action = event["Action"]
        if action == "output":
            logs.setdefault(name, []).append(event["Output"])
        elif action in ("pass", "fail", "skip"):
            if name in status:
                sys.exit("duplicate test result: " + name)
            status[name] = action
    failures = [f for f in files if status.get(f) == "fail"]
    if sorted(status) != files or result.returncode != int(bool(failures)):
        sys.exit("incomplete test run\n" + result.stdout[-2000:].decode(errors="replace"))
    active = {name for name in files if status[name] != "skip"}
    if baseline is None:
        if failures or not active:
            for name in failures:
                print("".join(logs[name])[-2000:], file=sys.stderr)
            sys.exit("ordinary Go control failed: " + str(failures))
        baseline = active
    if active != baseline:
        sys.exit("different test selections for " + target)
    passed = len(active) - len(failures)
    print(target or "normal", f"{passed}/{len(active)} {100*passed/len(active):.1f}%",
          "skipped", len(files) - len(active), flush=True)
    groups = {}
    for name in failures:
        log = "".join(logs[name])
        kind = outcome(target, log)
        groups.setdefault(kind, []).append(name)
        if kind in ("compile-rejected", "link-rejected"):
            continue
        if (target == "processheap" and kind != "compiler-error" and
                name in processheap_limits and processheap_limits[name] in log):
            continue
        unexpected = True
        print(log[-2000:], file=sys.stderr)
    for kind, names in sorted(groups.items()):
        print(kind, len(names), *names, flush=True)
if unexpected:
    sys.exit("unexpected compatibility failures")
PY
