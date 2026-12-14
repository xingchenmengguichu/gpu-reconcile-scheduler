# Small-pod anchor

Measure what many small GPU tenants cost beyond their declared holds. Each
worker is one CUDA process that allocates a small hold (256 or 512 MiB) and
sleeps; the parent samples `nvidia-smi` every 200 ms and reports

```
gap_mib = measured-used - baseline-used - sum(declared holds)
```

where `baseline-used` is the card's used memory just before the group starts.
The gap is the per-process CUDA context cost and driver-side accounting that a
declared allocator view does not see.

This complements [the real-gap anchor](../real-gap-anchor/): that sweep
isolates the fixed offset of one process; this one isolates the marginal cost
of each additional small tenant, which is what a dense light-edge fleet pays.

## Running

```bash
python experiments/small-pod-anchor/measure_many.py \
  --groups 1:256,2:256,4:256,8:256,4:512 \
  --hold-seconds 8 --sample-interval-ms 200 --reserve-mib 1024 \
  > experiments/small-pod-anchor/data/small-pod-groups.csv
```

Safety:

- Workers only allocate; they never write to the memory.
- The parent refuses a group whose holds plus `--reserve-mib` do not fit the
  card's free memory at that moment (this run skipped 8×512 for that reason).
- Every worker is terminated in a `finally` block; the parent exits after the
  last group.
- Run it on an idle card. On a desktop session the baseline includes whatever
  else is using the GPU, which is why the baseline is measured per group.

## Data

`data/small-pod-groups.csv` — one row per sample:
`group,workers,hold_mib_each,total_hold_mib,sample,elapsed_ms,baseline_used_mib,nvidia_used_mib,nvidia_free_mib,gap_mib`.

The measurements come from one RTX 4060 Laptop 8 GiB, one driver state, on a
machine whose desktop session used ~2.6 GiB at the time. That baseline is part
of the environment, not the experiment; the page reports the gap after
subtracting it.
