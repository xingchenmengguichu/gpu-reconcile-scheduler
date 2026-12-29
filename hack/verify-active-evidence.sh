#!/usr/bin/env bash
# Verify active experiment evidence integrity: every recorded result directory
# matches its SHA256SUMS, and generated paper tables and macros match the
# frozen raw results.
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
import hashlib
import pathlib
import sys

root = pathlib.Path("experiments/single-node/results")
if not root.is_dir():
    print("active-evidence: missing experiments/single-node/results", file=sys.stderr)
    raise SystemExit(1)
directories = sorted(path for path in root.iterdir() if path.is_dir())
if not directories:
    print("active-evidence: no result directories under experiments/single-node/results", file=sys.stderr)
    raise SystemExit(2)
for directory in directories:
    manifest = directory / "SHA256SUMS"
    if not manifest.is_file():
        print("active-evidence: missing SHA256SUMS in %s" % directory, file=sys.stderr)
        raise SystemExit(1)
    for line in manifest.read_text(encoding="utf-8").splitlines():
        if not line.strip():
            continue
        parts = line.split(None, 1)
        if len(parts) != 2:
            print("active-evidence: malformed SHA256SUMS line in %s" % manifest, file=sys.stderr)
            raise SystemExit(1)
        expected, name = parts[0], parts[1].lstrip("*")
        target = directory / name
        if not target.is_file():
            print("active-evidence: missing %s" % target, file=sys.stderr)
            raise SystemExit(1)
        actual = hashlib.sha256(target.read_bytes()).hexdigest()
        if actual != expected:
            print("active-evidence: hash mismatch for %s" % target, file=sys.stderr)
            raise SystemExit(1)
    print("active-evidence: %s hashes match" % directory)
PY

"$python_bin" experiments/single-node/render_results.py --check
