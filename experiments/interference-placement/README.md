# Interference-aware placement

**Question.** Does measured neighbor interference change placement quality?

**Run.**

```bash
go run ./cmd/gpu-reconcile-scheduler sim -scenario interference
```

**Reference output.**

```text
scenario=interference stock_sensitive=0/8 aware_sensitive=8/8
```

**What happens.** Two cards host eight sensitive and eight noisy pods. First-fit mixes them on both cards, so every sensitive pod shares a card with a noisy neighbor. The interference-aware score uses measured card usage and places sensitive pods on the quiet card.

**Boundary.** This reference scenario is small and deterministic. A larger controlled matrix from an earlier archive is not reproduced in this repository.
