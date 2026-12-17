#!/usr/bin/env python3
"""Measure the declared-versus-measured free-memory gap on one real GPU.

The holder is a CUDA allocation made outside the declared view. The declared
free value is the device total; the measured free value comes from
cuMemGetInfo, exposed by torch.cuda.mem_get_info(). The holder is released
between samples.

This script allocates GPU memory but never writes to it, so it does not run a
workload. It is a local measurement, not a cluster operation. Run it only on an
idle card; the reserve keeps the last --reserve-mib free. The CSV goes to
stdout; redirect it into experiments/real-gap-anchor/data/ to keep a copy.
"""

import argparse
import csv
import statistics
import sys

import torch


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--max-mib", type=int, default=6144)
    parser.add_argument("--step-mib", type=int, default=256)
    parser.add_argument("--repeats", type=int, default=11)
    parser.add_argument("--baseline-runs", type=int, default=5)
    parser.add_argument("--reserve-mib", type=int, default=512)
    args = parser.parse_args()

    if not torch.cuda.is_available():
        print("CUDA is not available", file=sys.stderr)
        return 1
    if args.max_mib < 0 or args.step_mib <= 0 or args.repeats <= 0 or args.baseline_runs < 0 or args.reserve_mib < 0:
        print("max-mib and reserve-mib must be >= 0; step and repeats must be > 0; baseline-runs must be >= 0", file=sys.stderr)
        return 2

    free, total = torch.cuda.mem_get_info()
    total_mib = round(total / 2**20)
    free_mib = round(free / 2**20)
    limit = min(args.max_mib, max(0, free_mib - args.reserve_mib))
    limit -= limit % args.step_mib
    if limit < 0:
        print(f"not enough free memory: free={free_mib} MiB", file=sys.stderr)
        return 1

    steps = list(range(0, limit + 1, args.step_mib))
    sequence = [0] * args.baseline_runs
    sequence += [h for h in steps for _ in range(args.repeats)]

    rows = []
    for index, h_mib in enumerate(sequence, start=1):
        torch.cuda.empty_cache()
        torch.cuda.synchronize()
        before, _ = torch.cuda.mem_get_info()
        if before < (h_mib + args.reserve_mib) * 2**20:
            print(f"skip run {index}: H={h_mib} MiB does not fit free={round(before/2**20)} MiB", file=sys.stderr)
            continue
        holder = []
        try:
            remaining_bytes = h_mib * 2**20
            chunk_bytes = 256 * 2**20
            while remaining_bytes > 0:
                size = min(chunk_bytes, remaining_bytes)
                holder.append(torch.empty(size, dtype=torch.uint8, device="cuda"))
                remaining_bytes -= size
            torch.cuda.synchronize()
            after, _ = torch.cuda.mem_get_info()
        finally:
            del holder
            torch.cuda.empty_cache()
        measured_mib = round(after / 2**20)
        rows.append({
            "run": index,
            "h_mib": h_mib,
            "declared_free_mib": total_mib,
            "measured_free_mib": measured_mib,
            "gap_mib": total_mib - measured_mib,
        })

    if not rows:
        print("no samples collected", file=sys.stderr)
        return 1

    writer = csv.DictWriter(sys.stdout, fieldnames=list(rows[0]))
    writer.writeheader()
    writer.writerows(rows)

    baseline = statistics.median(row["gap_mib"] for row in rows if row["h_mib"] == 0)
    residuals = [abs(row["gap_mib"] - (baseline + row["h_mib"])) for row in rows]
    print(f"rows={len(rows)} baseline_gap_mib={baseline:.0f} max_residual_mib={max(residuals)}", file=sys.stderr)
    print("The fixed offset depends on the baseline occupancy of the card.", file=sys.stderr)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
