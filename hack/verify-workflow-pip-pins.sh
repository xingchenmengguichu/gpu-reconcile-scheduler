#!/usr/bin/env bash
# Reject unpinned pip installs in GitHub Actions workflows.
#
# Every workflow pip install must use the hash-pinned CI requirements file:
#   python -m pip install --require-hashes -r requirements/ci-requirements.txt
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

py=python
if ! "$py" -c 'import sys' >/dev/null 2>&1; then
  py=python3
fi
"$py" - <<'PY'
import pathlib
import re
import sys

PIP_INSTALL_RE = re.compile(r"\b(?:python3?\s+-m\s+)?pip3?\s+install\b")
REQUIRED_RE = re.compile(
    r"--require-hashes\b.*\s-r\s+requirements/ci-requirements\.txt\b"
    r"|\s-r\s+requirements/ci-requirements\.txt\b.*--require-hashes\b"
)

paths = sorted(pathlib.Path(".github/workflows").glob("*.yml")) + sorted(
    pathlib.Path(".github/workflows").glob("*.yaml")
)
if not paths:
    print("workflow-pip-pins: no workflow files found", file=sys.stderr)
    sys.exit(2)

checked = 0
errors = []
for path in paths:
    for lineno, raw in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        if raw.lstrip().startswith("#"):
            continue
        if not PIP_INSTALL_RE.search(raw):
            continue
        checked += 1
        if not REQUIRED_RE.search(raw):
            errors.append(
                f"{path.as_posix()}:{lineno}: pip install must use "
                "--require-hashes -r requirements/ci-requirements.txt: "
                f"{raw.strip()}"
            )

if errors:
    print(f"workflow-pip-pins: {len(errors)} unpinned pip install(s):", file=sys.stderr)
    for error in errors:
        print(f"  {error}", file=sys.stderr)
    sys.exit(1)

print(f"workflow-pip-pins: {checked} pip install command(s) use the hash-pinned CI requirements")
PY
