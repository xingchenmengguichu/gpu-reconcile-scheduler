#!/usr/bin/env bash
# Resource ownership and cleanup helpers for the active-loop kind e2e.
#
# Sourced by test/e2e/active-loop/run.sh and exercised by test_cleanup.sh with
# fake kubectl and helm commands. The helpers record whether the run created
# the namespace and cluster-scoped resources so cleanup never deletes a
# pre-existing namespace or unrelated cluster-scoped objects.

ensure_namespace_owned() {
  local namespace="$1"
  namespace_created=0
  if kubectl get namespace "$namespace" >/dev/null 2>&1; then
    echo "e2e: namespace $namespace already exists; cleanup will preserve it" >&2
    return 0
  fi
  if ! kubectl create namespace "$namespace" >/dev/null; then
    echo "e2e: failed to create namespace $namespace" >&2
    return 1
  fi
  namespace_created=1
  return 0
}

record_resource_ownership() {
  local variable="$1" kind="$2" name="$3"
  shift 3
  if kubectl "$@" get "$kind" "$name" >/dev/null 2>&1; then
    printf -v "$variable" '%s' 0
    echo "e2e: $kind/$name already exists; cleanup will preserve it" >&2
  else
    printf -v "$variable" '%s' 1
  fi
}

cleanup_owned_resources() {
  if [ "${KEEP_RESOURCES:-0}" = "1" ]; then
    return 0
  fi
  if [ "${helm_installed:-0}" = "1" ]; then
    echo "cleanup: uninstalling Helm release ${RELEASE_NAME}" >&2
    timeout -k 5 135 helm uninstall "${RELEASE_NAME}" \
      --namespace "${NAMESPACE}" --wait --timeout 90s >/dev/null 2>&1 || true
  fi
  if [ "${scheduler_clusterrole_created:-0}" = "1" ]; then
    timeout -k 5 30 kubectl delete clusterrole "${NAMESPACE}-scheduler" \
      --ignore-not-found --request-timeout=20s >/dev/null 2>&1 || true
  fi
  if [ "${scheduler_clusterrolebinding_created:-0}" = "1" ]; then
    timeout -k 5 30 kubectl delete clusterrolebinding "${NAMESPACE}-scheduler" \
      --ignore-not-found --request-timeout=20s >/dev/null 2>&1 || true
  fi
  if [ "${scheduler_builtin_clusterrolebinding_created:-0}" = "1" ]; then
    timeout -k 5 30 kubectl delete clusterrolebinding "${NAMESPACE}-scheduler-builtin" \
      --ignore-not-found --request-timeout=20s >/dev/null 2>&1 || true
  fi
  if [ "${journal_pvc_created:-0}" = "1" ]; then
    timeout -k 5 30 kubectl -n "${NAMESPACE}" delete persistentvolumeclaim active-loop-journal \
      --ignore-not-found --request-timeout=20s >/dev/null 2>&1 || true
  fi
  if [ "${journal_pv_created:-0}" = "1" ]; then
    timeout -k 5 30 kubectl delete persistentvolume "${JOURNAL_PV_NAME:-${NAMESPACE}-journal-pv}" \
      --ignore-not-found --request-timeout=20s >/dev/null 2>&1 || true
  fi
  if [ "${namespace_created:-0}" = "1" ]; then
    timeout -k 5 30 kubectl -n "${NAMESPACE}" delete namespace "${NAMESPACE}" \
      --ignore-not-found --wait=false --request-timeout=20s >/dev/null 2>&1 || true
  else
    echo "cleanup: preserving pre-existing namespace ${NAMESPACE}" >&2
  fi
}
