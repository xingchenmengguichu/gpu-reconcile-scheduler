#!/usr/bin/env bash
# Lightweight active documentation check: required active files and links
# exist, the pinned reference output is present in both READMEs, and stale
# active-semantics phrases are absent. Historical evidence pages and frozen
# byte-reproduction belong to hack/verify-docs.sh and the historical job.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

status=0
fail() {
  echo "active-docs: $*" >&2
  status=1
}

for file in \
  README.md \
  README.zh-CN.md \
  docs/scope.md \
  docs/architecture/first-principles.md \
  docs/architecture/formal-contract.md \
  experiments/single-node/README.md \
  experiments/single-node/RESULTS.md; do
  [[ -f "$file" ]] || fail "missing required active document: $file"
done

for file in README.md README.zh-CN.md; do
  grep -Fq 'docs/scope.md' "$file" || fail "$file does not link to docs/scope.md"
  grep -Fq 'docs/architecture/formal-contract.md' "$file" || fail "$file does not link to docs/architecture/formal-contract.md"
done

while IFS= read -r line; do
  [[ "$line" == scenario=* ]] || continue
  grep -Fq -- "$line" README.md || fail "README.md missing pinned line: $line"
  grep -Fq -- "$line" README.zh-CN.md || fail "README.zh-CN.md missing pinned line: $line"
done < <(grep -F 'scenario=' hack/expected-demo.txt)

for phrase in \
  'legacy completion/eviction defaults are unchanged' \
  'legacy defaults unchanged' \
  'opt-in strict path requires' \
  '旧完成/驱逐默认行为不变' \
  '旧默认不变' \
  '旧默认行为不变'; do
  for file in \
    README.md \
    README.zh-CN.md \
    docs/architecture/first-principles.md \
    docs/architecture/formal-contract.md \
    docs/scope.md; do
    if grep -Fq -- "$phrase" "$file"; then
      fail "$file still contains stale active phrase: $phrase"
    fi
  done
done

for heading in \
  'C1 — Binding-time safety' \
  'C2 — Allocation non-reinterpretation' \
  'C3 — Terminal occupancy and conservation' \
  'Frozen historical contract extensions'; do
  grep -Fq -- "$heading" docs/architecture/formal-contract.md ||
    fail "docs/architecture/formal-contract.md missing heading: $heading"
done

if (( status != 0 )); then
  exit "$status"
fi
echo "active-docs: active documents, links, pinned output, and contract markers are consistent"
