#!/usr/bin/env bash
# Ensure external container image references are digest-pinned.
#
# Scans Dockerfiles (including # syntax= frontends), the observability compose
# file, test/e2e fixtures and scripts, DRA fixtures, Helm chart values and
# templates, Kustomize image references, and workflows. Local build tags and
# project image tags used as release placeholders are allowed. External
# references marked as known-unresolved are reported so they stay visible; any
# other unpinned or malformed external reference fails the guard.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
scan_root="$root"
mode="scan"
while (( $# > 0 )); do
  case "$1" in
    --root)
      (( $# >= 2 )) || { echo "verify-image-pins: --root requires a directory" >&2; exit 2; }
      scan_root="$(cd "$2" && pwd)"
      shift 2
      ;;
    --root=*)
      scan_root="$(cd "${1#*=}" && pwd)"
      shift
      ;;
    --self-test)
      mode="self-test"
      shift
      ;;
    -h|--help)
      sed -n '2,9p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "verify-image-pins: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

self_test() {
  local tmp
  tmp="$(mktemp -d)"
  trap 'rm -rf "$tmp"' RETURN
  local good="$tmp/good"
  mkdir -p \
    "$good/deploy/images" \
    "$good/experiments/single-node" \
    "$good/deploy/helm/gpu-reconcile-scheduler/templates" \
    "$good/deploy/kustomize/overlay/dev" \
    "$good/test/e2e/fixture"
  cat >"$good/deploy/images/Dockerfile.example" <<'DOCKERFILE'
# syntax=docker/dockerfile:1.7.1@sha256:a57df69d0ea827fb7266491f2813635de6f17269be881f696fbfdf2d83dda33e
FROM golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
FROM gcr.io/distroless/static-debian12:nonroot@sha256:afa5c872c891853ca7fcf1f12c3edb23f7eeef36189728842dd51042ff57f7ab
DOCKERFILE
  cat >"$good/experiments/single-node/Dockerfile.example" <<'DOCKERFILE'
FROM registry.k8s.io/pause:3.9@sha256:7031c1b283388d2c2e09b57badb803c05ebed362dc88d84b480cc47f72a21097
DOCKERFILE
  cat >"$good/deploy/helm/gpu-reconcile-scheduler/values.yaml" <<'YAML'
image:
  repository: xingchenmengguichu/gpu-reconcile-scheduler
  tag: 0.0.7
  digest: ""
collector:
  image:
    repository: ""
    tag: ""
    digest: ""
pinned:
  image:
    repository: ghcr.io/example/collector
    digest: sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
YAML
  cat >"$good/deploy/helm/gpu-reconcile-scheduler/templates/deployment.yaml" <<'YAML'
spec:
  containers:
    - name: app
      image: {{ $image }}
YAML
  cat >"$good/deploy/kustomize/overlay/dev/kustomization.yaml" <<'YAML'
images:
  - name: ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler
    newTag: dev
YAML
  cat >"$good/test/e2e/fixture/deployment.yaml" <<'YAML'
spec:
  containers:
    - name: app
      image: gpu-reconcile-scheduler:e2e
    - name: gate
      image: lease-gate-controller:e2e
    - name: admission
      image: fake-admission:e2e
    - name: serve
      image: admission:e2e
    - name: observer
      image: lease-controller:e2e
YAML
  if ! bash "${BASH_SOURCE[0]}" --root "$good" >/dev/null; then
    echo "verify-image-pins: self-test failed: valid fixture was rejected" >&2
    return 1
  fi

  local bad="$tmp/bad"
  mkdir -p "$bad/deploy/images"
  cat >"$bad/deploy/images/Dockerfile.bad" <<'DOCKERFILE'
# syntax=docker/dockerfile:1.7
FROM golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
DOCKERFILE
  if bash "${BASH_SOURCE[0]}" --root "$bad" >/dev/null 2>&1; then
    echo "verify-image-pins: self-test failed: unpinned syntax frontend was accepted" >&2
    return 1
  fi
  cat >"$bad/deploy/images/Dockerfile.bad" <<'DOCKERFILE'
# syntax=docker/dockerfile:1.7.1@sha256:bad
FROM golang:1.27-bookworm@sha256:d4287285014a0f2664e06158c254c19ac707abbdc2120e66cf6a5b6b6d29ed8f AS build
DOCKERFILE
  if bash "${BASH_SOURCE[0]}" --root "$bad" >/dev/null 2>&1; then
    echo "verify-image-pins: self-test failed: malformed syntax digest was accepted" >&2
    return 1
  fi

  rm -rf "$bad"
  mkdir -p "$bad/experiments/single-node"
  cat >"$bad/experiments/single-node/Dockerfile.bad" <<'DOCKERFILE'
FROM golang:1.27-bookworm AS build
DOCKERFILE
  if bash "${BASH_SOURCE[0]}" --root "$bad" >/dev/null 2>&1; then
    echo "verify-image-pins: self-test failed: unpinned experiment Dockerfile was accepted" >&2
    return 1
  fi

  rm -rf "$bad"
  mkdir -p "$bad/deploy/helm/gpu-reconcile-scheduler"
  cat >"$bad/deploy/helm/gpu-reconcile-scheduler/values.yaml" <<'YAML'
collector:
  image:
    repository: docker.io/library/busybox
    tag: "1.36"
    digest: ""
YAML
  if bash "${BASH_SOURCE[0]}" --root "$bad" >/dev/null 2>&1; then
    echo "verify-image-pins: self-test failed: unpinned chart image was accepted" >&2
    return 1
  fi

  rm -rf "$bad"
  mkdir -p "$bad/deploy/kustomize/overlay/dev"
  cat >"$bad/deploy/kustomize/overlay/dev/kustomization.yaml" <<'YAML'
images:
  - name: docker.io/library/busybox
    newTag: "1.36"
YAML
  if bash "${BASH_SOURCE[0]}" --root "$bad" >/dev/null 2>&1; then
    echo "verify-image-pins: self-test failed: unpinned kustomize image was accepted" >&2
    return 1
  fi
  echo "verify-image-pins: self-test passed"
}

if [ "$mode" = "self-test" ]; then
  self_test
  exit $?
fi

cd "$scan_root"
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
BARE_DIGEST_RE = re.compile(r"^sha256:[0-9a-f]{64}$")
SYNTAX_RE = re.compile(r"^\s*#\s*syntax\s*=\s*(.+?)\s*$")

# Local build tags and project release placeholder tags are never pulled as
# external base images in the scanned manifests.
LOCAL_PATTERNS = [
    re.compile(r"^gpu-reconcile-scheduler:[A-Za-z0-9._-]+$"),
    re.compile(r"^gpu-reconcile-collector:[A-Za-z0-9._-]+$"),
    re.compile(r"^dra-driver:[A-Za-z0-9._-]+$"),
    re.compile(r"^dra-workload:[A-Za-z0-9._-]+$"),
    re.compile(r"^lease-gate-controller:[A-Za-z0-9._-]+$"),
    re.compile(r"^lease-controller:[A-Za-z0-9._-]+$"),
    re.compile(r"^admission:[A-Za-z0-9._-]+$"),
    re.compile(r"^fake-admission:[A-Za-z0-9._-]+$"),
    re.compile(r"^gpu-reconcile-observability-smoke-[A-Za-z0-9._:-]+$"),
    re.compile(r"^(?:ghcr\.io/)?xingchenmengguichu/gpu-reconcile-scheduler:[A-Za-z0-9._-]+$"),
]

# External references whose manifest-list digest could not be resolved remain
# explicitly allowlisted here (never guess a digest) and are reported on every
# run. No entries remain: all scanned references and syntax frontends are
# digest-pinned.
KNOWN_UNRESOLVED = set()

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
    if not ref:
        return False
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
        syntax_match = SYNTAX_RE.match(lines[i])
        if syntax_match:
            check_ref(f"{rel}:{lineno}", syntax_match.group(1))
            i += 1
            continue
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


def validate_image_block(location, fields):
    repository = fields.get("repository", "")
    tag = fields.get("tag", "")
    digest = fields.get("digest", "")
    if not repository and not tag and not digest:
        return
    if any(is_placeholder(value) for value in (repository, tag, digest) if value):
        return
    if digest:
        if not BARE_DIGEST_RE.match(digest):
            errors.append(
                (location, digest, "malformed sha256 digest; expected sha256:<64 lowercase hex>")
            )
            return
        if "@" in repository:
            errors.append(
                (
                    location,
                    f"{repository}@{digest}",
                    "image repository already contains a digest; digest field must be empty",
                )
            )
            return
        pinned.append((location, f"{repository}@{digest}"))
        return
    if not repository:
        if tag:
            errors.append((location, tag, "image tag is set without a repository"))
        return
    if "@" in repository:
        check_ref(location, repository)
        return
    if tag:
        check_ref(location, f"{repository}:{tag}")
        return
    errors.append((location, repository, "image block needs a tag or digest"))


def scan_image_blocks(path, rel):
    lines = path.read_text(encoding="utf-8").splitlines()
    i = 0
    while i < len(lines):
        raw = lines[i]
        stripped = raw.strip()
        if not stripped or stripped.startswith("#"):
            i += 1
            continue
        match = re.match(r"^(\s*)image:\s*(.*?)\s*$", raw)
        if not match:
            i += 1
            continue
        indent = len(match.group(1))
        inline = clean_value(match.group(2))
        lineno = i + 1
        if inline:
            check_ref(f"{rel}:{lineno}", inline, allow_placeholder=True)
            i += 1
            continue
        fields = {}
        j = i + 1
        while j < len(lines):
            sub = lines[j]
            if not sub.strip() or sub.lstrip().startswith("#"):
                j += 1
                continue
            sub_indent = len(sub) - len(sub.lstrip())
            if sub_indent <= indent:
                break
            field_match = re.match(r"^\s*([A-Za-z0-9_-]+):\s*(.*?)\s*$", sub)
            if field_match and field_match.group(1) in {"repository", "tag", "digest"}:
                fields[field_match.group(1)] = clean_value(field_match.group(2))
            j += 1
        validate_image_block(f"{rel}:{lineno}", fields)
        i = j


def scan_kustomization_images(path, rel):
    lines = path.read_text(encoding="utf-8").splitlines()
    i = 0
    while i < len(lines):
        raw = lines[i]
        stripped = raw.strip()
        if not stripped or stripped.startswith("#"):
            i += 1
            continue
        if not re.match(r"^images:\s*$", raw):
            i += 1
            continue
        j = i + 1
        items = []
        current = None
        item_indent = 0
        while j < len(lines):
            sub = lines[j]
            stripped_sub = sub.strip()
            if not stripped_sub or stripped_sub.startswith("#"):
                j += 1
                continue
            indent = len(sub) - len(sub.lstrip())
            if indent == 0 and not stripped_sub.startswith("-"):
                break
            if stripped_sub.startswith("- "):
                if current is not None:
                    items.append(current)
                current = {}
                item_indent = indent
                rest = stripped_sub[2:].strip()
                pair = re.match(r"^([A-Za-z0-9_-]+):\s*(.*)$", rest)
                if pair:
                    current[pair.group(1)] = clean_value(pair.group(2))
                j += 1
                continue
            if current is not None and indent > item_indent:
                pair = re.match(r"^([A-Za-z0-9_-]+):\s*(.*)$", stripped_sub)
                if pair:
                    current[pair.group(1)] = clean_value(pair.group(2))
            j += 1
        if current is not None:
            items.append(current)
        for item in items:
            base = item.get("newName") or item.get("name", "")
            new_tag = item.get("newTag", "")
            digest = item.get("digest", "")
            location = f"{rel}:{i + 1}"
            if not base:
                if new_tag or digest:
                    errors.append((location, new_tag or digest, "kustomization image entry has no name"))
                continue
            if any(is_placeholder(value) for value in (base, new_tag, digest) if value):
                continue
            if digest:
                if not BARE_DIGEST_RE.match(digest):
                    errors.append(
                        (location, digest, "malformed sha256 digest; expected sha256:<64 lowercase hex>")
                    )
                    continue
                pinned.append((location, f"{base}@{digest}"))
                continue
            if new_tag:
                check_ref(location, f"{base}:{new_tag}")
                continue
            check_ref(location, base)
        i = j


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


for pattern in ("deploy/images/Dockerfile.*", "experiments/single-node/Dockerfile.*"):
    for path in sorted(ROOT.glob(pattern)):
        if path.is_file():
            scan_dockerfile(path, path.relative_to(ROOT).as_posix())

compose = ROOT / "deploy/observability/docker-compose.yaml"
if compose.is_file():
    scan_compose(compose, compose.relative_to(ROOT).as_posix())

for path in sorted((ROOT / "deploy/dra").glob("*.yaml")):
    if path.is_file():
        scan_image_keys(path, path.relative_to(ROOT).as_posix())

helm_dir = ROOT / "deploy/helm/gpu-reconcile-scheduler"
if helm_dir.is_dir():
    for path in sorted(helm_dir.rglob("*.yaml")):
        if path.is_file():
            scan_image_blocks(path, path.relative_to(ROOT).as_posix())

kustomize_dir = ROOT / "deploy/kustomize"
if kustomize_dir.is_dir():
    for path in sorted(kustomize_dir.rglob("*.yaml")):
        if not path.is_file():
            continue
        rel = path.relative_to(ROOT).as_posix()
        scan_image_blocks(path, rel)
        if path.name == "kustomization.yaml":
            scan_kustomization_images(path, rel)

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
        "are known unresolved (see docs/operations/ci.md):"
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
    f"{len(unresolved)} known-unresolved reference(s)"
)
print("image-pins: ok")
PY
