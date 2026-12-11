# Governance ledger

**Question.** Does a cumulative service ledger reduce share deviation compared with an instantaneous policy?

**Run.**

```bash
go run ./cmd/sim -scenario ledger
```

**Reference output.**

```text
scenario=ledger instantaneous=9.51pp cumulative=1.19pp
```

**What happens.** Three tenants target a 50/30/20 service split. The instantaneous policy leaves a maximum deviation of 9.51 percentage points; the cumulative ledger tracks served work and closes the gap to 1.19 points.

**Boundary.** The research matrix reports the same deviation pair with a 29% completion increase. The reference scenario replays the aggregate shares; it does not re-run the full matrix.
