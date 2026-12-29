#!/usr/bin/env bash
# Enforce the repository layout documented in
# docs/architecture/repository-layout.md.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

status=0
fail() {
  echo "layout: $*" >&2
  status=1
}

# Exactly one command entry, and it must be the unified CLI.
cmd_dirs=()
while IFS= read -r dir; do
  cmd_dirs+=("$dir")
done < <(find cmd -mindepth 1 -maxdepth 1 -type d -printf '%f\n' 2>/dev/null | sort)

if (( ${#cmd_dirs[@]} != 1 )) || [[ "${cmd_dirs[0]}" != "gpu-reconcile-scheduler" ]]; then
  fail "cmd/ must contain exactly one directory, gpu-reconcile-scheduler; found: ${cmd_dirs[*]:-none}"
fi
if [[ ! -f cmd/gpu-reconcile-scheduler/main.go ]]; then
  fail "cmd/gpu-reconcile-scheduler/main.go is missing"
fi
if find cmd -maxdepth 1 -type f -name '*.go' | grep -q .; then
  fail "Go files must not live directly under cmd/; use cmd/<binary>/main.go"
fi

for stale in cmd/sim cmd/exporter plugins/extender; do
  if [[ -e "$stale" ]]; then
    fail "$stale is a removed duplicate entry point"
  fi
done

# Plugin binaries are allowed only where the README documents them. The DRA
# driver is a nested Go module, so its command lives two levels deeper.
while IFS= read -r main; do
  case "$main" in
    plugins/partition/main.go) ;;
    plugins/dra-driver/cmd/dra-driver/main.go) ;;
    plugins/kube-scheduler/cmd/lease-controller/main.go) ;;
    plugins/kube-scheduler/cmd/lease-gate-controller/main.go) ;;
    plugins/kube-scheduler/cmd/reservation-controller/main.go) ;;
    plugins/kube-scheduler/cmd/placement-controller/main.go) ;;
    *) fail "$main is a package main outside cmd/; document it or move it" ;;
  esac
done < <(find plugins -mindepth 2 -maxdepth 4 -type f -name 'main.go' | sort)

# The nested DRA driver module must stay nested: a root go.mod require block
# would break the dependency-free core module.
if grep -qE '^[[:space:]]*plugins/' go.mod 2>/dev/null; then
  fail "go.mod must not reference the nested plugin module"
fi
if [[ -f plugins/dra-driver/go.mod ]] && ! grep -q 'replace github.com/xingchenmengguichu/gpu-reconcile-scheduler => \.\./\.\.' plugins/dra-driver/go.mod; then
  fail "plugins/dra-driver/go.mod must replace the root module with ../.."
fi
if grep -qE '^[[:space:]]*backends/' go.mod 2>/dev/null; then
  fail "go.mod must not reference the nested backend module"
fi
if [[ -f backends/etcd/go.mod ]] && ! grep -q 'replace github.com/xingchenmengguichu/gpu-reconcile-scheduler => \.\./\.\.' backends/etcd/go.mod; then
  fail "backends/etcd/go.mod must replace the root module with ../.."
fi

if [[ ! -f docs/architecture/repository-layout.md ]]; then
  fail "docs/architecture/repository-layout.md is missing"
fi
if [[ ! -f pkg/README.md ]]; then
  fail "pkg/README.md is missing"
fi

# pkg/ is a library surface: no command packages, no private imports.
while IFS= read -r dir; do
  if ! find "$dir" -maxdepth 1 -type f -name '*.go' | grep -q .; then
    fail "$dir has no Go files"
  fi
done < <(find pkg -mindepth 1 -maxdepth 1 -type d | sort)

while IFS= read -r file; do
  fail "$file declares package main under pkg/"
done < <(grep -rl '^package main$' pkg --include='*.go' 2>/dev/null || true)

while IFS= read -r hit; do
  fail "pkg/ must not import internal/: $hit"
done < <(grep -rn 'gpu-reconcile-scheduler/internal/' pkg --include='*.go' 2>/dev/null || true)

if (( status == 0 )); then
  echo "layout: one command entry; pkg/ is a library surface"
fi
exit "$status"
