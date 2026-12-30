#!/usr/bin/env bash
# Script-level test for the active-loop resource ownership and cleanup
# helpers. Uses fake kubectl and helm commands so it needs no cluster and
# proves that a pre-existing namespace and unrelated cluster-scoped resources
# are preserved while resources created by the run are deleted.
set -euo pipefail

here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
source "$here/lifecycle.sh"

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

record_pass=0
record_fail=0
ok() { printf 'ok - %s\n' "$1"; record_pass=$((record_pass + 1)); }
bad() { printf 'not ok - %s\n' "$1" >&2; record_fail=$((record_fail + 1)); }

fakebin="$tmp/bin"
mkdir -p "$fakebin"

cat >"$fakebin/kubectl" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
log_file="${FAKE_LOG:?}"
printf 'kubectl %s\n' "$*" >>"$log_file"
exists_check() {
  local resource="$1" name="$2"
  for pattern in ${FAKE_EXISTING_RESOURCES:-}; do
    if [ "$pattern" = "${resource}/${name}" ]; then
      return 0
    fi
  done
  return 1
}
if [ "${1:-}" = "get" ]; then
  exists_check "$2" "$3"
  exit $?
fi
if [ "${1:-}" = "-n" ] && [ "${3:-}" = "get" ]; then
  exists_check "$4" "$5"
  exit $?
fi
exit 0
SH

cat >"$fakebin/helm" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
printf 'helm %s\n' "$*" >>"${FAKE_LOG:?}"
exit 0
SH

chmod +x "$fakebin/kubectl" "$fakebin/helm"

run_case() {
  local name="$1"
  shift
  case_log="$tmp/$name.log"
  : >"$case_log"
  PATH="$fakebin:$PATH" FAKE_LOG="$case_log" "$@" >"$tmp/$name.out" 2>"$tmp/$name.err" || {
    bad "$name: unexpected failure"
    cat "$tmp/$name.out" "$tmp/$name.err" >&2
    return 1
  }
}

log_has() {
  local name="$1" needle="$2"
  grep -Fq -- "$needle" "$tmp/$name.log"
}

log_lacks() {
  local name="$1" needle="$2"
  ! grep -Fq -- "$needle" "$tmp/$name.log"
}

# Case 1: a pre-existing namespace is detected and preserved on cleanup.
run_case preexisting_namespace bash -c '
  set -euo pipefail
  source "$1"
  export FAKE_EXISTING_RESOURCES="namespace/test-ns"
  NAMESPACE="test-ns"
  RELEASE_NAME="release"
  helm_installed=0
  ensure_namespace_owned "$NAMESPACE"
  [ "$namespace_created" = "0" ]
  cleanup_owned_resources
' _ "$here/lifecycle.sh"
if log_lacks preexisting_namespace "kubectl create namespace" &&
   log_has preexisting_namespace "kubectl get namespace test-ns" &&
   log_lacks preexisting_namespace "kubectl delete namespace" &&
   log_lacks preexisting_namespace "kubectl delete clusterrole"; then
  ok "pre-existing namespace is detected and preserved"
else
  bad "pre-existing namespace cleanup mutated or deleted the namespace"
fi

# Case 2: a missing namespace is created and deleted when owned.
run_case created_namespace bash -c '
  set -euo pipefail
  source "$1"
  unset FAKE_EXISTING_RESOURCES || true
  NAMESPACE="run-ns"
  RELEASE_NAME="release"
  helm_installed=0
  ensure_namespace_owned "$NAMESPACE"
  [ "$namespace_created" = "1" ]
  cleanup_owned_resources
' _ "$here/lifecycle.sh"
if log_has created_namespace "kubectl create namespace run-ns" &&
   log_has created_namespace "kubectl -n run-ns delete namespace run-ns"; then
  ok "created namespace is removed when owned"
else
  bad "created namespace was not deleted"
fi

# Case 3: pre-existing cluster-scoped resources are preserved while resources
# created by this run are removed from a pre-existing namespace.
run_case mixed_ownership bash -c '
  set -euo pipefail
  source "$1"
  export FAKE_EXISTING_RESOURCES="namespace/shared-ns clusterrolebinding/shared-ns-scheduler"
  NAMESPACE="shared-ns"
  RELEASE_NAME="release"
  JOURNAL_PV_NAME="shared-ns-journal-pv"
  namespace_created=0
  helm_installed=1
  record_resource_ownership scheduler_clusterrole_created clusterrole shared-ns-scheduler
  record_resource_ownership scheduler_clusterrolebinding_created clusterrolebinding shared-ns-scheduler
  record_resource_ownership scheduler_builtin_clusterrolebinding_created clusterrolebinding shared-ns-scheduler-builtin
  record_resource_ownership journal_pv_created persistentvolume shared-ns-journal-pv
  record_resource_ownership journal_pvc_created persistentvolumeclaim active-loop-journal -n shared-ns
  [ "$scheduler_clusterrole_created" = "1" ]
  [ "$scheduler_clusterrolebinding_created" = "0" ]
  [ "$scheduler_builtin_clusterrolebinding_created" = "1" ]
  [ "$journal_pv_created" = "1" ]
  [ "$journal_pvc_created" = "1" ]
  cleanup_owned_resources
' _ "$here/lifecycle.sh"
if log_has mixed_ownership "helm uninstall release" &&
   log_has mixed_ownership "kubectl delete clusterrole shared-ns-scheduler" &&
   log_has mixed_ownership "kubectl delete clusterrolebinding shared-ns-scheduler-builtin" &&
   log_lacks mixed_ownership "delete clusterrolebinding shared-ns-scheduler " &&
   log_has mixed_ownership "kubectl -n shared-ns delete persistentvolumeclaim active-loop-journal" &&
   log_has mixed_ownership "kubectl delete persistentvolume shared-ns-journal-pv" &&
   log_lacks mixed_ownership "kubectl delete namespace" &&
   log_lacks mixed_ownership "delete namespace shared-ns"; then
  ok "pre-existing namespace and unowned cluster resources are preserved"
else
  bad "cleanup deleted an unowned resource or missed an owned one"
fi

# Case 4: KEEP_RESOURCES suppresses every cleanup action.
run_case keep_resources bash -c '
  set -euo pipefail
  source "$1"
  NAMESPACE="keep-ns"
  RELEASE_NAME="release"
  JOURNAL_PV_NAME="keep-ns-journal-pv"
  namespace_created=1
  helm_installed=1
  scheduler_clusterrole_created=1
  scheduler_clusterrolebinding_created=1
  scheduler_builtin_clusterrolebinding_created=1
  journal_pv_created=1
  journal_pvc_created=1
  KEEP_RESOURCES=1
  cleanup_owned_resources
' _ "$here/lifecycle.sh"
if [ ! -s "$tmp/keep_resources.log" ]; then
  ok "KEEP_RESOURCES preserves all resources"
else
  bad "KEEP_RESOURCES still invoked cleanup commands"
fi

# Case 5: ownership of pre-existing PV and scheduler RBAC is not claimed.
run_case preexisting_cluster bash -c '
  set -euo pipefail
  source "$1"
  export FAKE_EXISTING_RESOURCES="clusterrole/owned-ns-scheduler clusterrolebinding/owned-ns-scheduler clusterrolebinding/owned-ns-scheduler-builtin persistentvolume/owned-ns-journal-pv"
  NAMESPACE="owned-ns"
  RELEASE_NAME="release"
  JOURNAL_PV_NAME="owned-ns-journal-pv"
  namespace_created=0
  helm_installed=0
  record_resource_ownership scheduler_clusterrole_created clusterrole owned-ns-scheduler
  record_resource_ownership scheduler_clusterrolebinding_created clusterrolebinding owned-ns-scheduler
  record_resource_ownership scheduler_builtin_clusterrolebinding_created clusterrolebinding owned-ns-scheduler-builtin
  record_resource_ownership journal_pv_created persistentvolume owned-ns-journal-pv
  cleanup_owned_resources
' _ "$here/lifecycle.sh"
if [ ! -s "$tmp/preexisting_cluster.log" ] || ! grep -Eq 'kubectl .*delete' "$tmp/preexisting_cluster.log"; then
  ok "pre-existing cluster-scoped resources are not claimed or deleted"
else
  bad "pre-existing cluster-scoped resources were deleted"
fi

if (( record_fail > 0 )); then
  echo "test-cleanup: $record_fail case(s) failed, $record_pass passed" >&2
  exit 1
fi
echo "test-cleanup: $record_pass case(s) passed"
