#!/usr/bin/env bash
# Verify active experiment evidence integrity: every registered result directory
# matches its pinned SHA256SUMS, contains exactly the listed files, generated
# paper tables and macros match the frozen raw results, and the frozen
# platform-limited archive matches separate external pins (not active evidence).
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
import pathlib
import sys

root = pathlib.Path.cwd()
sys.path.insert(0, str(root / "experiments" / "single-node"))
import render_results

manifest_pins = {
    "collect-2026-12-28": (
        "8b99a67bc4da4e2b7e3e3fee2a783fa80b060c541ed6af8af2ab223a75c81d16"
    ),
    "wddm-touch-probe-2026-12-28": (
        "61858d6498bf50b95d41a19fb920933418334cf6af6b57ce11f1792a64aaa117"
    ),
    "wsl-touch-probe-2026-12-28": (
        "d833d023f6bcda8eb2fe44a948bb722c5f440c227a453455632f36156d75c496"
    ),
}

# Platform-limited archives are not active evidence and are never registered
# in manifest_pins or experiments/single-node/results/. They carry separate
# external pins so their frozen bytes can still be checked independently.
platform_limited_archive_pins = {
    "wsl2-20261229": {
        "SHA256SUMS": (
            "e15577e82323d143552a4ff4ab8550ba3016e2a361f057f5fb9b2580ad0a48c2"
        ),
        "manifest.json": (
            "ff582a27118bc1e859f0686d603b93edc5aa51a216733396e39a21395307eeb5"
        ),
    },
}

try:
    verified = render_results.verify_result_tree(
        root / "experiments" / "single-node" / "results",
        manifest_pins,
    )
    verified_platform_limited = render_results.verify_platform_limited_archive(
        root / "experiments" / "single-node" / "platform-limited",
        platform_limited_archive_pins,
    )
except render_results.RenderError as error:
    print("active-evidence: %s" % error, file=sys.stderr)
    raise SystemExit(1)

for directory_name in verified:
    print("active-evidence: %s hashes match (manifest pinned)" % directory_name)
for archive_name in verified_platform_limited:
    print(
        "active-evidence: platform-limited/%s hashes match (external pin, not active evidence)"
        % archive_name
    )
PY

"$python_bin" experiments/single-node/render_results.py --check
"$python_bin" experiments/single-node/test_render_results.py
