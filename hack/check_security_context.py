#!/usr/bin/env python3
"""Assert workload manifests run non-root with seccomp and locked-down containers.

Parses YAML with PyYAML instead of grepping rendered text, so indentation or
field reordering cannot hide a missing securityContext. Checks Deployments,
DaemonSets, StatefulSets, Jobs, and Pods in the named files.
"""
import pathlib
import sys

import yaml


def check_pod(pod_spec, source, name):
    errors = []
    if not isinstance(pod_spec, dict):
        return [f"{source}: {name}: missing pod template spec"]
    pod_sc = pod_spec.get("securityContext") or {}
    if pod_sc.get("runAsNonRoot") is not True:
        errors.append(f"{source}: {name}: pod securityContext.runAsNonRoot must be true")
    if pod_sc.get("runAsUser") != 65532:
        errors.append(f"{source}: {name}: pod securityContext.runAsUser must be 65532")
    if (pod_sc.get("seccompProfile") or {}).get("type") != "RuntimeDefault":
        errors.append(f"{source}: {name}: pod seccompProfile.type must be RuntimeDefault")
    containers = (pod_spec.get("initContainers") or []) + (pod_spec.get("containers") or [])
    if not (pod_spec.get("containers") or []):
        errors.append(f"{source}: {name}: no containers")
    for container in containers:
        container_name = container.get("name", "<unnamed>")
        cs = container.get("securityContext") or {}
        if cs.get("allowPrivilegeEscalation") is not False:
            errors.append(f"{source}: {name}/{container_name}: allowPrivilegeEscalation must be false")
        if cs.get("readOnlyRootFilesystem") is not True:
            errors.append(f"{source}: {name}/{container_name}: readOnlyRootFilesystem must be true")
        drops = (cs.get("capabilities") or {}).get("drop") or []
        if "ALL" not in drops:
            errors.append(f"{source}: {name}/{container_name}: capabilities.drop must include ALL")
    return errors


def check_document(document, source):
    if not isinstance(document, dict):
        return []
    kind = document.get("kind")
    name = (document.get("metadata") or {}).get("name", "<unnamed>")
    if kind in ("Deployment", "DaemonSet", "StatefulSet", "Job"):
        spec = (((document.get("spec") or {}).get("template") or {}).get("spec"))
        return check_pod(spec, source, f"{kind}/{name}")
    if kind == "Pod":
        return check_pod(document.get("spec"), source, f"Pod/{name}")
    return []


def main(argv):
    if len(argv) < 2:
        print("usage: check_security_context.py MANIFEST [...]", file=sys.stderr)
        return 2
    failed = False
    for raw_path in argv[1:]:
        path = pathlib.Path(raw_path)
        try:
            documents = list(yaml.safe_load_all(path.read_text(encoding="utf-8")))
        except Exception as error:
            print(f"security-context: {path}: parse failed: {error}", file=sys.stderr)
            failed = True
            continue
        for document in documents:
            for message in check_document(document, str(path)):
                print(f"security-context: {message}", file=sys.stderr)
                failed = True
    if failed:
        return 1
    print(f"security-context: checked {len(argv) - 1} manifest file(s)")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
