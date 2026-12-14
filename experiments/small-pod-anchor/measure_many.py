#!/usr/bin/env python3
"""Measure declared-versus-measured memory while several small GPU processes
hold memory at the same time.

Each worker is one CUDA process that allocates a small hold and sleeps. The
parent samples nvidia-smi every interval and reports, per sample:

  gap_mib = measured-used - baseline-used - sum of the declared holds

The baseline is the card's used memory just before the group starts (desktop
and driver overhead); subtracting it leaves the per-process CUDA context cost
and driver-side accounting that a declared allocator view would miss. This
complements the single-process sweep in experiments/real-gap-anchor: that
script isolates the fixed offset, this one isolates the per-process cost of
many small tenants.

Safety: workers only allocate; they never write to the memory. The parent
refuses a group whose holds plus the reserve do not fit the current free
memory, and every worker is terminated in a finally block. Run it only on an
idle card. The CSV goes to stdout; redirect it into data/ to keep a copy.

Usage:
  python measure_many.py --groups 1:256,2:256,4:256,8:256,4:512
"""

import argparse
import csv
import subprocess
import sys
import time


def nvidia_smi_mib():
    """Return (used, free) for GPU 0 from nvidia-smi, in MiB."""
    out = subprocess.check_output(
        ["nvidia-smi", "--query-gpu=memory.used,memory.free",
         "--format=csv,noheader,nounits"],
        encoding="utf-8",
    )
    line = out.strip().splitlines()[0]
    used, free = [int(part.strip()) for part in line.split(",")]
    return used, free


def run_worker(hold_mib: int, hold_seconds: float) -> int:
    """Allocate hold_mib in 64 MiB chunks, sleep, then release. Never writes."""
    import torch

    if not torch.cuda.is_available():
        print("CUDA is not available", file=sys.stderr)
        return 1
    holders = []
    chunk_mib = 64
    remaining = hold_mib
    try:
        while remaining > 0:
            take = min(chunk_mib, remaining)
            holders.append(
                torch.empty(take * 1024 * 1024, dtype=torch.uint8, device="cuda")
            )
            remaining -= take
        torch.cuda.synchronize()
        print("ready", flush=True)
        time.sleep(hold_seconds)
    finally:
        del holders
        torch.cuda.empty_cache()
    return 0


def parse_groups(spec: str) -> list[tuple[int, int]]:
    groups = []
    for part in spec.split(","):
        part = part.strip()
        if not part:
            continue
        workers, hold = part.split(":")
        groups.append((int(workers), int(hold)))
    if not groups:
        raise ValueError("no groups given")
    return groups


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--groups", default="1:256,2:256,4:256,8:256,4:512",
                        help="comma list of workers:hold_mib")
    parser.add_argument("--hold-seconds", type=float, default=8.0)
    parser.add_argument("--sample-interval-ms", type=int, default=100)
    parser.add_argument("--reserve-mib", type=int, default=1024,
                        help="free memory kept untouched on top of the holds")
    parser.add_argument("--worker-hold-mib", type=int, default=0,
                        help=argparse.SUPPRESS)
    parser.add_argument("--worker-hold-seconds", type=float, default=0,
                        help=argparse.SUPPRESS)
    args = parser.parse_args()

    if args.worker_hold_mib > 0:
        return run_worker(args.worker_hold_mib, args.worker_hold_seconds)

    groups = parse_groups(args.groups)
    rows = []
    for workers, hold_mib in groups:
        total_hold = workers * hold_mib
        baseline_used, free = nvidia_smi_mib()
        if free < total_hold + args.reserve_mib:
            print(
                f"skip group {workers}x{hold_mib} MiB: free={free} MiB is less "
                f"than holds {total_hold} + reserve {args.reserve_mib} MiB",
                file=sys.stderr,
            )
            continue

        procs = []
        try:
            for _ in range(workers):
                procs.append(
                    subprocess.Popen(
                        [sys.executable, __file__,
                         "--worker-hold-mib", str(hold_mib),
                         "--worker-hold-seconds", str(args.hold_seconds)],
                        stdout=subprocess.PIPE,
                        stderr=subprocess.DEVNULL,
                        text=True,
                    )
                )
            ready = 0
            deadline = time.monotonic() + 60
            for proc in procs:
                while True:
                    line = proc.stdout.readline()
                    if line.strip() == "ready":
                        ready += 1
                        break
                    if proc.poll() is not None or time.monotonic() > deadline:
                        raise RuntimeError("a worker failed to become ready")
            if ready != workers:
                raise RuntimeError(f"only {ready}/{workers} workers became ready")

            start = time.monotonic()
            sample = 0
            while time.monotonic() - start < args.hold_seconds - 0.5:
                sample += 1
                used, free = nvidia_smi_mib()
                declared_used = total_hold
                rows.append({
                    "group": f"{workers}x{hold_mib}",
                    "workers": workers,
                    "hold_mib_each": hold_mib,
                    "total_hold_mib": total_hold,
                    "sample": sample,
                    "elapsed_ms": int((time.monotonic() - start) * 1000),
                    "baseline_used_mib": baseline_used,
                    "nvidia_used_mib": used,
                    "nvidia_free_mib": free,
                    "gap_mib": used - baseline_used - declared_used,
                })
                time.sleep(args.sample_interval_ms / 1000.0)
        finally:
            for proc in procs:
                if proc.poll() is None:
                    proc.terminate()
            for proc in procs:
                try:
                    proc.wait(timeout=10)
                except subprocess.TimeoutExpired:
                    proc.kill()
                    proc.wait()

    if not rows:
        print("no samples collected", file=sys.stderr)
        return 1
    writer = csv.DictWriter(sys.stdout, fieldnames=list(rows[0]))
    writer.writeheader()
    writer.writerows(rows)
    print(
        f"rows={len(rows)} groups={len(groups)} "
        f"reserve_mib={args.reserve_mib} interval_ms={args.sample_interval_ms}",
        file=sys.stderr,
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
