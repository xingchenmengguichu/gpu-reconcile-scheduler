#!/usr/bin/env bash
# Validate active deterministic experiment artifacts: runner, README, pinned
# CSV/summary digests, summary accounting, CSV column and negative-arm shape,
# evidence classification, package registration, and no artifactmeta sidecars.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

python_bin="${PYTHON:-}"
if [[ -z "$python_bin" ]]; then
  if python3 -c 'import sys' >/dev/null 2>&1; then
    python_bin=python3
  else
    python_bin=python
  fi
fi

"$python_bin" - <<'PY'
import csv
import hashlib
import pathlib
import sys

root = pathlib.Path.cwd()
experiments = [
    "active-catalog",
    "active-capacity-ledger",
    "active-faults",
    "active-lifecycle",
    "active-loop",
    "active-multicard",
    "active-optimization",
    "active-regional-plan",
    "active-role-placement",
]
required_columns = {"scenario", "evidence_class", "metric", "observed", "expected", "pass"}
negative_metric_terms = (
    "reject", "denied", "invalid", "stale", "missing", "conflict", "fail",
    "error", "unavailable", "overflow", "fenced", "corrupt", "rollback",
    "replay", "duplicate", "conflicting", "expired", "hold", "bounded",
)

active_packages = (root / "hack" / "active-packages.txt").read_text(encoding="utf-8")
inventory = (root / "experiments" / "README.md").read_text(encoding="utf-8")
checked = 0

def fail(message: str) -> None:
    print(f"active-experiments: {message}", file=sys.stderr)
    raise SystemExit(1)

def sha256(path: pathlib.Path) -> str:
    return hashlib.sha256(path.read_bytes()).hexdigest()

for name in experiments:
    directory = root / "experiments" / name
    for required in ("main.go", "main_test.go", "README.md", f"{name}.csv", "summary.txt"):
        if not (directory / required).is_file():
            fail(f"experiments/{name}/{required} is missing")
    csv_path = directory / f"{name}.csv"
    summary_path = directory / "summary.txt"
    csv_digest = sha256(csv_path)
    summary_digest = sha256(summary_path)

    readme = (directory / "README.md").read_text(encoding="utf-8")
    test_source = (directory / "main_test.go").read_text(encoding="utf-8")
    for digest, label in ((csv_digest, "CSV"), (summary_digest, "summary")):
        if digest not in readme:
            fail(f"experiments/{name}/README.md does not pin {label} SHA-256 {digest}")
        if digest not in test_source:
            fail(f"experiments/{name}/main_test.go does not pin {label} SHA-256 {digest}")
    for phrase in ("hash-pinned", "artifactmeta/v1"):
        if phrase not in readme:
            fail(f"experiments/{name}/README.md does not state {phrase!r}")
    if "not claim-grade" not in readme and "claim_grade=false" not in readme:
        fail(f"experiments/{name}/README.md does not state the claim-grade boundary")
    if f"(../{name}/README.md)" in inventory:
        pass
    elif f"({name}/README.md)" not in inventory:
        fail(f"experiments/README.md does not link {name}/README.md")
    if f"./experiments/{name}" not in active_packages:
        fail(f"hack/active-packages.txt does not register ./experiments/{name}")

    summary = {}
    for line in summary_path.read_text(encoding="utf-8").splitlines():
        if "=" in line:
            key, value = line.split("=", 1)
            summary[key.strip()] = value.strip()
    expected_summary = {
        "claim_grade": "false",
        "repeat_matches": "true",
        "criteria": "pass",
        "failures": "0",
        "csv_sha256": csv_digest,
        "evidence_class": "",
    }
    for key, expected in expected_summary.items():
        if key not in summary:
            fail(f"experiments/{name}/summary.txt is missing {key}")
        if expected and summary[key] != expected:
            fail(f"experiments/{name}/summary.txt {key}={summary[key]!r}, want {expected!r}")
    if not summary["evidence_class"]:
        fail(f"experiments/{name}/summary.txt has an empty evidence_class")

    with csv_path.open(encoding="utf-8", newline="") as handle:
        reader = csv.DictReader(handle)
        columns = set(reader.fieldnames or [])
        missing = required_columns - columns
        if missing:
            fail(f"experiments/{name}/{name}.csv is missing columns {sorted(missing)}")
        rows = list(reader)
    if not rows:
        fail(f"experiments/{name}/{name}.csv has no data rows")
    for index, row in enumerate(rows, start=2):
        if row.get("pass", "").lower() != "true":
            fail(f"experiments/{name}/{name}.csv row {index} is not pass=true")
        if not row.get("evidence_class", "").strip():
            fail(f"experiments/{name}/{name}.csv row {index} has an empty evidence_class")
    if "rows" in summary and int(summary["rows"]) != len(rows):
        fail(f"experiments/{name}/summary.txt rows={summary['rows']} does not match CSV rows={len(rows)}")
    if "checks" in summary and int(summary["checks"]) != len(rows):
        fail(f"experiments/{name}/summary.txt checks={summary['checks']} does not match CSV rows={len(rows)}")
    has_negative = False
    for row in rows:
        metric = row.get("metric", "").lower()
        observed = row.get("observed", "")
        expected = row.get("expected", "")
        if (observed == "0" and expected == "0") or any(term in metric for term in negative_metric_terms):
            has_negative = True
            break
    if not has_negative:
        fail(f"experiments/{name}/{name}.csv has no negative-arm or rejection metric")
    for sidecar in (csv_path.with_name(csv_path.name + ".meta.json"), summary_path.with_name(summary_path.name + ".meta.json")):
        if sidecar.exists():
            fail(f"experiments/{name}/{sidecar.name} must not carry an artifactmeta sidecar")
    checked += 1

print(f"active-experiments: {checked} active deterministic experiment(s) validated")
PY
