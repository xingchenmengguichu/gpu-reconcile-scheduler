#!/usr/bin/env bash
# Ensure external container image references are digest-pinned.
#
# Scans Dockerfiles, the observability compose file, test/e2e fixtures and
# scripts, DRA fixtures, and workflows. Local build tags are allowed. External
# references marked as known-unresolved (G-97) are reported so they stay
# visible; any other unpinned or malformed external reference fails the guard.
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
import shlex
import sys

ROOT = pathlib.Path.cwd()

DIGEST_RE = re.compile(r"@sha256:[0-9a-f]{64}$")
ANY_DIGEST_RE = re.compile(r"@sha256:")

# Local build tags are never pulled from a registry.
LOCAL_PATTERNS = [
    re.compile(r"^gpu-reconcile-scheduler:[A-Za-z0-9._-]+$"),
    re.compile(r"^gpu-reconcile-collector:[A-Za-z0-9._-]+$"),
    re.compile(r"^dra-driver:[A-Za-z0-9._-]+$"),
    re.compile(r"^dra-workload:[A-Za-z0-9._-]+$"),
    re.compile(r"^gpu-reconcile-observability-smoke-[A-Za-z0-9._:-]+$"),
]

# External references whose multi-arch manifest-list digest could not be
# resolved from the authoritative registry because the registry endpoints were
# unreachable from the working environment. They stay tag-pinned (never guess
# a digest) and are tracked in G-97 / docs/operations/ci.md. Remove an entry
# once its verified digest is pinned.
KNOWN_UNRESOLVED = {
    "golang:1.27-bookworm",
    "golang:1.27",
    "gcr.io/distroless/static-debian12:nonroot",
    "nvidia/cuda:12.4.0-base-ubuntu22.04",
    "busybox:1.36",
    "curlimages/curl:8.11.0",
    "prom/prometheus:v2.55.1",
    "prom/alertmanager:v0.27.0",
    "grafana/grafana:11.4.0",
    "registry.k8s.io/pause:3.9",
    "registry.k8s.io/kube-scheduler:v1.35.8",
}

pinned = []
local_refs = []
unresolved = []
errors = []

IMAGE_KEY_RE = re.compile(r"^\s*[A-Za-z0-9_-]*[Ii][Mm][Aa][Gg][Ee]:\s*(.*?)\s*$")
DEFAULT_IMAGE_RE = re.compile(
    r"""^\s*(?:export\s+)?[A-Z0-9_]*IMAGE=["']?\$\{[A-Z0-9_]+:-([^}]+)\}["']?\s*$"""
)
FROM_RE = re.compile(r"^FROM\s+", re.IGNORECASE)

# Docker run options that consume a following argument. Used to locate the
# image argument in workflow invocations.
DOCKER_RUN_VALUE_OPTS = {
    "--add-host", "--annotation", "--attach", "-a", "--blkio-weight",
    "--blkio-weight-device", "--cap-add", "--cap-drop", "--cgroup-parent",
    "--cgroupns", "--cidfile", "--cpu-period", "--cpu-quota",
    "--cpu-rt-period", "--cpu-rt-runtime", "--cpu-shares", "-c", "--cpus",
    "--cpuset-cpus", "--cpuset-mems", "--detach-keys", "--device",
    "--device-cgroup-rule", "--device-read-bps", "--device-read-iops",
    "--device-write-bps", "--device-write-iops", "--dns", "--dns-option",
    "--dns-search", "--domainname", "--entrypoint", "--env", "-e",
    "--env-file", "--expose", "--gpus", "--group-add", "--health-cmd",
    "--health-interval", "--health-retries", "--health-start-interval",
    "--health-start-period", "--health-timeout", "--hostname", "-h", "--ip",
    "--ip6", "--ipc", "--isolation", "--kernel-memory", "--label", "-l",
    "--label-file", "--link", "--link-local-ip", "--log-driver", "--log-opt",
    "--mac-address", "--memory", "-m", "--memory-reservation",
    "--memory-swap", "--memory-swappiness", "--mount", "--name", "--net",
    "--network", "--network-alias", "--oom-score-adj", "--pid",
    "--pids-limit", "--platform", "--publish", "-p", "--publish-all", "-P",
    "--pull", "--restart", "--runtime", "--security-opt", "--shm-size",
    "--sig-proxy", "--stop-signal", "--stop-timeout", "--storage-opt",
    "--sysctl", "--tmpfs", "--ulimit", "--user", "-u", "--userns", "--uts",
    "--volume", "-v", "--volume-driver", "--volumes-from", "--workdir", "-w",
}


def clean_value(raw):
    value = raw.strip()
    value = re.split(r"\s+#", value, maxsplit=1)[0].strip()
    if len(value) >= 2 and value[0] == value[-1] and value[0] in "\"'":
        value = value[1:-1].strip()
    return value


def is_placeholder(ref):
    if "$" in ref or "{{" in ref or "}}" in ref:
        return True
    # Uppercase identifiers such as SCHEDULER_IMAGE or IMAGE_PLACEHOLDER are
    # substitution placeholders in fixtures and workflows.
    return re.fullmatch(r"[A-Z][A-Z0-9_]*", ref) is not None


def check_ref(location, ref, allow_placeholder=False):
    ref = ref.strip()
    if len(ref) >= 2 and ref[0] == ref[-1] and ref[0] in "\"'":
        ref = ref[1:-1].strip()
    if not ref or ref.lower() == "scratch":
        return
    if allow_placeholder and is_placeholder(ref):
        return
    if DIGEST_RE.search(ref):
        pinned.append((location, ref))
        return
    if ANY_DIGEST_RE.search(ref):
        errors.append(
            (location, ref, "malformed @sha256 digest; expected 64 lowercase hex digits")
        )
        return
    if any(pattern.match(ref) for pattern in LOCAL_PATTERNS):
        local_refs.append((location, ref))
        return
    if ref in KNOWN_UNRESOLVED:
        unresolved.append((location, ref))
        return
    errors.append(
        (
            location,
            ref,
            "external image reference is not digest-pinned (expected image:tag@sha256:<64 hex>)",
        )
    )


def scan_dockerfile(path, rel):
    lines = path.read_text(encoding="utf-8").splitlines()
    stage_names = set()
    i = 0
    while i < len(lines):
        lineno = i + 1
        stripped = lines[i].strip()
        if not stripped or stripped.startswith("#"):
            i += 1
            continue
        if FROM_RE.match(stripped):
            combined = stripped
            while combined.rstrip().endswith("\\"):
                combined = combined.rstrip()[:-1].rstrip()
                i += 1
                if i >= len(lines):
                    break
                combined += " " + lines[i].strip()
            parts = combined.split()
            rest = parts[1:]
            while rest and rest[0].startswith("--"):
                rest.pop(0)
            if not rest:
                errors.append((f"{rel}:{lineno}", combined, "FROM is missing an image"))
                i += 1
                continue
            image = rest[0]
            stage_name = None
            upper_rest = [part.upper() for part in rest]
            if "AS" in upper_rest:
                as_index = upper_rest.index("AS")
                if as_index + 1 < len(rest):
                    stage_name = rest[as_index + 1].lower()
            if image.lower() != "scratch" and image.lower() not in stage_names:
                check_ref(f"{rel}:{lineno}", image)
            if stage_name:
                stage_names.add(stage_name)
            i += 1
            continue
        i += 1


def scan_compose(path, rel):
    for lineno, raw in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        stripped = raw.lstrip()
        if not stripped or stripped.startswith("#"):
            continue
        match = re.match(r"^\s*image:\s*(.+?)\s*$", raw)
        if not match:
            continue
        value = clean_value(match.group(1))
        if value:
            check_ref(f"{rel}:{lineno}", value)


def scan_image_keys(path, rel, include_shell_defaults=False):
    for lineno, raw in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        stripped = raw.lstrip()
        if not stripped or stripped.startswith("#"):
            continue
        match = IMAGE_KEY_RE.match(raw)
        if match:
            value = clean_value(match.group(1))
            if value:
                check_ref(f"{rel}:{lineno}", value, allow_placeholder=True)
            continue
        if include_shell_defaults:
            match = DEFAULT_IMAGE_RE.match(raw)
            if match:
                value = clean_value(match.group(1))
                if value:
                    check_ref(f"{rel}:{lineno}", value, allow_placeholder=True)


def scan_docker_run_block(location, block):
    match = re.search(r"\bdocker\s+run\b", block)
    if not match:
        return
    try:
        tokens = shlex.split(block[match.start():], posix=True)
    except ValueError as exc:
        errors.append((location, block, f"failed to parse docker run command: {exc}"))
        return
    idx = 2
    while idx < len(tokens):
        token = tokens[idx]
        if token == "--":
            idx += 1
            break
        if token.startswith("-"):
            if "=" in token:
                idx += 1
                continue
            if token in DOCKER_RUN_VALUE_OPTS:
                idx += 2
                continue
            idx += 1
            continue
        break
    if idx >= len(tokens):
        errors.append((location, block, "docker run has no image argument"))
        return
    check_ref(location, tokens[idx], allow_placeholder=True)


def scan_workflow(path, rel):
    scan_image_keys(path, rel)
    lines = path.read_text(encoding="utf-8").splitlines()
    i = 0
    while i < len(lines):
        raw = lines[i]
        if raw.lstrip().startswith("#") or not re.search(r"\bdocker\s+run\b", raw):
            i += 1
            continue
        lineno = i + 1
        block = raw.strip()
        while block.endswith("\\"):
            block = block[:-1].rstrip()
            i += 1
            if i >= len(lines):
                break
            block += " " + lines[i].strip()
        scan_docker_run_block(f"{rel}:{lineno}", block)
        i += 1


for path in sorted((ROOT / "deploy/images").glob("Dockerfile.*")):
    if path.is_file():
        scan_dockerfile(path, path.relative_to(ROOT).as_posix())

compose = ROOT / "deploy/observability/docker-compose.yaml"
if compose.is_file():
    scan_compose(compose, compose.relative_to(ROOT).as_posix())

for path in sorted((ROOT / "deploy/dra").glob("*.yaml")):
    if path.is_file():
        scan_image_keys(path, path.relative_to(ROOT).as_posix())

for path in sorted((ROOT / "test/e2e").rglob("*")):
    if path.is_file() and path.suffix in {".sh", ".yaml", ".yml"}:
        scan_image_keys(
            path,
            path.relative_to(ROOT).as_posix(),
            include_shell_defaults=path.suffix == ".sh",
        )

for path in sorted((ROOT / ".github/workflows").glob("*.yml")):
    if path.is_file():
        scan_workflow(path, path.relative_to(ROOT).as_posix())

if unresolved:
    by_ref = {}
    for location, ref in unresolved:
        by_ref.setdefault(ref, []).append(location)
    print(
        f"image-pins: {len(unresolved)} unpinned external reference occurrence(s) "
        "are known unresolved (G-97; see docs/operations/ci.md):"
    )
    for ref in sorted(by_ref):
        print(f"  {ref}: {', '.join(sorted(by_ref[ref]))}")

if errors:
    print(
        f"image-pins: {len(errors)} unpinned or malformed external image reference(s):",
        file=sys.stderr,
    )
    for location, ref, reason in errors:
        print(f"  {location}: {ref}: {reason}", file=sys.stderr)
    sys.exit(1)

print(
    f"image-pins: {len(pinned)} pinned reference(s) accepted, "
    f"{len(local_refs)} local build tag(s) allowed, "
    f"{len(unresolved)} known-unresolved reference(s) tracked in G-97"
)
print("image-pins: ok")
PY
