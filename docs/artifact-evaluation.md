# Artifact evaluation and reproducibility guide

Status: active evaluation guide; last updated: 2027-01-02.
This guide gives a shortest reproducible path from the problem statement to
design, deterministic evidence, explicit limitations, and fresh commands. It
does not add claims beyond [Project scope](scope.md) and
[open boundaries](architecture/open-boundaries.md).

## Five-minute path

1. Read [README.md](../README.md) and [first principles](architecture/first-principles.md)
   for the binding-time gate and evidence-gated lease contract.
2. Read [contributions and evidence](architecture/contributions-and-evidence.md)
   for the six mechanisms, invariants, failure modes, and evidence links.
3. Run `make demo` and `bash hack/verify-active.sh` to reproduce deterministic
   simulator output and active package/experiment checks.
4. Run `python hack/panel-browser-check.py` for the local panel flow and
   `python hack/verify-qr-decode.py` for deterministic QR decode.
5. Read [alerts](operations/alerts.md), [alert confirmation integration](operations/alert-confirmation-integration.md),
   and [local GPU and Feishu validation](operations/local-gpu-and-feishu-validation.md)
   for the security boundary and what remains owner-gated or unrun.

## Environment

- Go toolchain (the repository uses Go 1.27.5 in required CI; root module
  declares Go 1.24). Set `GO` or add `go` to `PATH`.
- Bash and Python 3 for repository guards and optional browser/QR/lock scripts.
- Docker, kind, kubectl, and helm only for Pack B cluster checks; not required
  for the deterministic/local Pack A path.
- Python Playwright with Chromium for `hack/panel-browser-check.py` (optional;
  it prints a skip when unavailable).
- Python OpenCV for `hack/verify-qr-decode.py` (optional local helper).
- Owner-approved GPU, Secret, or cluster only for Pack C; none is required for
  Pack A.

## Commands and expected artifacts

```bash
# Active packages, guards, loopback smoke, deterministic demo, experiment pins.
make verify
# Full historical/release/asset guard suite (slower; no tag or push).
make verify-all

# Deterministic simulator reference output.
make demo

# Loopback panel demo with synthetic data; waits for Ctrl-C unless NO_WAIT=1.
LOCAL_UI_DEMO_NO_WAIT=1 bash hack/local-ui-demo.sh

# QR output from a synthetic alert and a local confirmation store.
gpu-reconcile-scheduler alerts request -file alert.json \
  -confirmation-file /tmp/panel-confirmations.json \
  -confirm-base https://panel.example \
  -qr-out /tmp/alert-confirmation.svg \
  -operations-log /tmp/panel-operations.jsonl

# Deterministic QR decode and cross-process shared-state checks.
python hack/verify-qr-decode.py
python hack/verify-cross-process-locks.py

# Release candidate version/guard checks without publishing.
bash hack/verify-chart-version.sh
bash hack/verify-release.sh --dry-run --tag v0.0.9
```

| Artifact | Pinned value |
|---|---|
| QR example SVG [`docs/assets/alert-confirmation-example.svg`](assets/alert-confirmation-example.svg) | SHA-256 `880cf4def2a01bf9562346517f20e9ed54afcb39a56bf28662efead753aaaeeb` |
| QR example PNG [`docs/assets/alert-confirmation-example.png`](assets/alert-confirmation-example.png) | SHA-256 `537f46d1f09de1d480c15204d53b1c8b633e71abf20765e8d0d95d1edfccef6e` |
| QR example payload | `https://panel.example/alerts/confirm?action=synthetic-demo-handle-not-a-credential` (version 5, 37 modules, mask 2, SVG/PNG scale 8, quiet zone 4, level M) |
| `pkg/qr` golden confirmation URL matrix digest | `417194dd99712473ee336eb0915cb9a1fdf8751d864ff1b295af2f7e5d493fbb` (version 6, 41 modules, mask 2) |
| `pkg/qr` golden SVG/PNG SHA-256 | `e6f50d2ba48bbcfd74c7b22f4e98fccb45ae30a0a162597e2bc522afab067bbf` / `bdd7477cb07c235c2a6873011f2d56926ebf2a05bfb69d9a3bf76a5071d457e9` |
| `experiments/active-catalog` CSV SHA-256 | `a559360a985b81e8db2dc7a7b26dd67a2ca5599c4d3dd61c0b1e28e58b1f62e3` |
| `experiments/active-lifecycle` CSV SHA-256 | `617e9637ad1d29f24066c52d3058ff122b8f9a1afb4622537a69a2bc911b0707` |
| `experiments/active-optimization` CSV SHA-256 | `3b483ea7f75d623f90e2ee6a6d08f2b10ca0464ad376093c1dc646588a13471b` |
| `experiments/active-capacity-ledger` CSV SHA-256 | `8a42b904747b00630dce1d02de1d067bab9245ee49632347d21701efd136402a` |
| `experiments/active-role-placement` CSV SHA-256 | `e61f88cfb05ee03c91afde6a717f1074935726a8f0a05d7c01208caf19569e2d` |
| `experiments/active-regional-plan` CSV SHA-256 | `1488aa41e995091a200d06ba09fff01c38b4a9982782bd36ea8b561cb8aa7545` |

The QR example files were generated locally from the synthetic payload above
with the repository encoder and decoded with OpenCV. They contain no real
handle, admission token, webhook secret, or internal hostname.

## Expected results and troubleshooting

- `make verify-active` prints `verify-active: N active package(s) formatted,
  vetted, built, and tested with race`; experiment guards print pass summaries
  with `claim_grade=false`, `repeat_matches=true`, `criteria=pass`, and
  `failures=0`.
- `hack/verify-qr-decode.py` prints three `qr decode ok` lines (versions 6, 12,
  14) and `qr decode check: passed`; if OpenCV is missing it exits `2` with an
  install message.
- `hack/verify-cross-process-locks.py` prints four process summaries and
  `cross-process lock check: passed`; lock errors or JSON corruption fail.
- `hack/verify-release.sh --dry-run --tag v0.0.9` prints that only the tag name
  and version files were checked; full release checks require a real tag and
  owner approval.
- If `go` is not on `PATH`, set `GO=/path/to/go` or export `PATH`. If Docker
  is unavailable, image build smoke is reported unrun; no digest is invented.
- If Playwright is absent, the browser script prints an explicit skip; it is
  not a required CI context. If a local port is busy, use the script's port
  environment settings or clean only your own temporary process.

## Explicit limitations

Local checks prove deterministic models, loopback/kind wiring, local panel and
QR behavior, and single-host lock behavior only. They do not prove native Linux
claim-grade out-of-memory prevention, real multi-card/NVIDIA DRA/MIG, HA,
multi-host coordination, or production Feishu delivery. The live Feishu test
defaults to explicit `SKIP` unless the owner injects a secret; the recorded
local run skipped it. Local GPU smoke is platform-limited (`claim_grade=false`).
