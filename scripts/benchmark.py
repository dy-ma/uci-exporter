"""Emit a CSV of alternating Go benchmark runs. CPU load is opt-in."""

import argparse
import csv
import os
from pathlib import Path
import re
import subprocess
import sys

ROOT = Path(__file__).resolve().parents[1]
PATHS = ("direct", "forward-only", "proxy", "collector", "absent", "stalled")
FIELDS = ("us/first", "ns/p50", "ns/p99", "ns/p99.9", "ns/max",
          "child-cpu-s", "child-peak-KiB", "collector-cpu-s",
          "collector-peak-KiB", "lost/run")


def run(writer, workers, reverse):
    order = "reverse" if reverse else "forward"
    pattern = "^Benchmark(Info)?RoundTrip$/^(" + "|".join(PATHS) + ")$"
    cmd = ["go", "test", "-run", "^$", "-bench", pattern, "-benchtime=100000x",
           "-count=1", "-timeout=8m", "./cmd/uci-exporter"]
    result = subprocess.run(cmd, cwd=ROOT, text=True, stdout=subprocess.PIPE,
                            env=dict(os.environ, UCI_BENCH_REVERSE=str(int(reverse))))
    print(result.stdout, file=sys.stderr, flush=True)
    result.check_returncode()
    seen = set()
    for line in result.stdout.splitlines():
        if not line.startswith("Benchmark"):
            continue
        name, n, *pairs = line.split()
        bench, path = re.sub(r"-[0-9]+$", "", name).split("/")
        metrics = dict(zip(pairs[1::2], pairs[::2]))
        if n != "100000" or any(key not in metrics for key in FIELDS[:7]):
            raise ValueError(line)
        if path == "collector" and any(key not in metrics for key in FIELDS[7:]):
            raise ValueError(line)
        writer.writerow([workers, order, bench, path, n, *(metrics.get(k, "") for k in FIELDS)])
        seen.add((bench, path))
    if seen != {(bench, path) for bench in ("BenchmarkRoundTrip", "BenchmarkInfoRoundTrip") for path in PATHS}:
        raise ValueError("incomplete benchmark matrix")
    sys.stdout.flush()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--workers", type=int, default=0,
                        help="also repeat under this many CPU-bound processes")
    args = parser.parse_args()
    if not 0 <= args.workers <= (os.cpu_count() or 1):
        parser.error("workers must be between zero and the logical CPU count")
    writer = csv.writer(sys.stdout, lineterminator="\n")
    writer.writerow(["workers", "order", "benchmark", "path", "samples", *FIELDS])
    run(writer, 0, False)
    run(writer, 0, True)
    if not args.workers:
        return
    # Also exit on an interrupted driver, including a SIGKILL that
    # prevents the finally block from stopping the workers.
    load = """
import os, sys, time
parent = int(sys.argv[1])
end = time.monotonic() + 1020
while os.getppid() == parent and time.monotonic() < end:
    check = time.monotonic() + 0.25
    while time.monotonic() < check:
        pass
"""
    children = []
    try:
        for _ in range(args.workers):
            children.append(subprocess.Popen([sys.executable, "-c", load, str(os.getpid())]))
        for reverse in (False, True):
            run(writer, args.workers, reverse)
            if any(p.poll() is not None for p in children):
                raise RuntimeError("CPU load stopped early")
    finally:
        for p in children:
            p.terminate()
        for p in children:
            p.wait()


if __name__ == "__main__":
    main()
