# Governance ledger

**Question.** Does a cumulative service ledger reduce share deviation compared with an instantaneous policy?

**Run.**

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario ledger
```

**Reference output.**

```text
scenario=ledger instantaneous=8.33pp cumulative=1.67pp
```

**What happens.** Three tenants target a 50/30/20 service split over a fixed 12-round trace. The instantaneous policy uses the previous round's shares as a stale sample and leaves a maximum deviation of 8.33 percentage points; the cumulative ledger updates after every allocation and closes the gap to 1.67 points.

**Boundary.** The research matrix reports 9.51 → 1.19 points with a 29% completion increase. The reference scenario computes both policies from a smaller trace; it does not re-run the full matrix.
