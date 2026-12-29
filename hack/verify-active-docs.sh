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
  docs/adr/0028-closed-loop-evidence-and-recovery.md \
  experiments/single-node/README.md \
  experiments/single-node/RESULTS.md \
  experiments/active-loop/README.md \
  experiments/active-loop/active-loop.csv \
  experiments/active-loop/summary.txt \
  test/e2e/active-loop/README.md; do
  [[ -f "$file" ]] || fail "missing required active document: $file"
done

grep -Fq '(0028-closed-loop-evidence-and-recovery.md)' docs/adr/README.md ||
  fail "docs/adr/README.md does not link ADR 0028"
grep -Fq 'docs/adr/0028-closed-loop-evidence-and-recovery.md' mkdocs.yml ||
  fail "mkdocs.yml does not include ADR 0028"

for file in experiments/active-loop/README.md test/e2e/active-loop/README.md; do
  grep -Fq 'synthetic functional evidence' "$file" ||
    fail "$file does not state the synthetic functional evidence boundary"
  grep -Fq 'not claim-grade' "$file" ||
    fail "$file does not state the not claim-grade evidence boundary"
done

summary=experiments/active-loop/summary.txt
for entry in \
  'runner=experiments/active-loop' \
  'evidence_class=synthetic_functional' \
  'claim_grade=false' \
  'failures=0' \
  'criteria=pass'; do
  grep -Fqx -- "$entry" "$summary" ||
    fail "$summary is missing pinned active-loop line: $entry"
done
summary_rows="$(sed -n 's/^rows=//p' "$summary" | head -n 1 | tr -d '\r')"
csv_rows="$(( $(wc -l < experiments/active-loop/active-loop.csv) - 1 ))"
[[ "$summary_rows" =~ ^[0-9]+$ && "$csv_rows" == "$summary_rows" ]] ||
  fail "active-loop.csv row count $csv_rows does not match summary rows '${summary_rows}'"
expected_csv_hash="$(sed -n 's/^csv_sha256=//p' "$summary" | head -n 1 | tr -d '\r')"
if command -v sha256sum >/dev/null 2>&1; then
  actual_csv_hash="$(sha256sum experiments/active-loop/active-loop.csv | awk '{print $1}')"
elif command -v shasum >/dev/null 2>&1; then
  actual_csv_hash="$(shasum -a 256 experiments/active-loop/active-loop.csv | awk '{print $1}')"
else
  fail "no sha256sum or shasum available to verify active-loop artifacts"
  actual_csv_hash=""
fi
if [[ -n "$actual_csv_hash" && "$actual_csv_hash" != "$expected_csv_hash" ]]; then
  fail "active-loop.csv sha256 $actual_csv_hash does not match summary csv_sha256 $expected_csv_hash"
fi
if [[ -n "$actual_csv_hash" ]]; then
  grep -Fq -- "$actual_csv_hash" experiments/active-loop/README.md ||
    fail "experiments/active-loop/README.md does not pin the active-loop.csv hash $actual_csv_hash"
fi
grep -Fq 'scenario,arm,trial,evidence_class,metric,observed,expected,pass' experiments/active-loop/active-loop.csv ||
  fail "active-loop.csv is missing the pinned result header"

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
