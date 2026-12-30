#!/usr/bin/env bash
# Release helper tests: image/build-binary matrix single source, fail-closed
# Docker behavior, fake-Docker build and smoke checks, fake-Go binary archive
# packaging, fail-closed asset/manifest verification, and tag/version/
# reachability checks. No Docker, Go toolchain, cosign, or network access is
# required.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$root"

fail() {
  echo "release-test: $1" >&2
  exit 1
}

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

version="$(tr -d '[:space:]' < VERSION)"
expected_images="extender lease-controller lease-gate-controller collector dra-driver"
mapfile -t images < <(bash hack/build-images.sh --list)
if [[ "${images[*]}" != "$expected_images" ]]; then
  fail "unexpected image list: ${images[*]}"
fi
if [[ " ${images[*]} " == *" partition "* ]]; then
  fail "partition must not be in the release image list"
fi
if grep -Fq 'Dockerfile.partition' hack/build-images.sh hack/verify-release-assets.sh hack/verify-release-sboms.sh; then
  fail "release tooling still references the partition image"
fi
mapfile -t image_tags < <(bash hack/build-images.sh --list-tags)
if (( ${#image_tags[@]} != ${#images[@]} )); then
  fail "image tag list length does not match image list"
fi
for expected in \
  "extender	ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler:${version}" \
  "lease-controller	ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler:lease-controller-${version}" \
  "lease-gate-controller	ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler:lease-gate-controller-${version}" \
  "collector	ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler:collector-${version}" \
  "dra-driver	ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler:dra-driver-${version}"; do
  found=0
  for line in "${image_tags[@]}"; do
    [[ "$line" == "$expected" ]] && found=1
  done
  (( found == 1 )) || fail "image tag list is missing '$expected'"
done
for required in plugins/partition/main.go plugins/partition/main_test.go plugins/partition/README.md; do
  [[ -f "$required" ]] || fail "planner source, test, or documentation is missing: $required"
done
grep -Eq '^[-] Status: Accepted$' docs/adr/0005-local-gap-scope.md ||
  fail "ADR 0005 is not accepted"
grep -Fq '0005-local-gap-scope.md) | Local gap scope: opt-in mechanisms, partition, adapter/eviction, and evidence upkeep | Accepted |' docs/adr/README.md ||
  fail "ADR index does not mark 0005 accepted"
if grep -R -F -q 'extender, partition, and DRA-driver' RELEASE.md SECURITY.md docs/operations/ci.md docs/operations/registry-readiness.md; then
  fail "release documentation still lists the partition image"
fi
grep -Fq 'planner-only' plugins/partition/README.md ||
  fail "partition README does not state the planner-only boundary"
grep -Fq 'not in the release image list' plugins/partition/README.md ||
  fail "partition README does not state the release-image exclusion"

for dockerfile in \
  deploy/images/Dockerfile.extender \
  deploy/images/Dockerfile.lease-controller \
  deploy/images/Dockerfile.lease-gate-controller \
  deploy/images/Dockerfile.collector \
  deploy/images/Dockerfile.dra-driver; do
  grep -Fq 'ARG VERSION=' "$dockerfile" || fail "$dockerfile is missing the VERSION build arg"
  grep -Fq 'ARG REVISION=' "$dockerfile" || fail "$dockerfile is missing the REVISION build arg"
  grep -Fq 'org.opencontainers.image.version="${VERSION}"' "$dockerfile" ||
    fail "$dockerfile is missing the OCI version label"
  grep -Fq 'org.opencontainers.image.revision="${REVISION}"' "$dockerfile" ||
    fail "$dockerfile is missing the OCI revision label"
done
if grep -Fq 'apt-get install' deploy/images/Dockerfile.collector; then
  fail "collector Dockerfile still installs packages from a mutable package index"
fi
grep -Fq 'COPY --from=build /etc/ssl/certs/ca-certificates.crt /etc/ssl/certs/ca-certificates.crt' \
  deploy/images/Dockerfile.collector ||
  fail "collector Dockerfile does not copy CA certificates from the pinned builder"

bash hack/verify-image-pins.sh --self-test >/dev/null ||
  fail "image pin guard self-test failed"
fixtures_root="test/release/testdata/image-pins"
bash hack/verify-image-pins.sh --root "$fixtures_root/valid" >/dev/null ||
  fail "valid image pin fixture was rejected"
for fixture in invalid-syntax invalid-experiment invalid-chart invalid-kustomize invalid-digest; do
  if bash hack/verify-image-pins.sh --root "$fixtures_root/$fixture" >/dev/null 2>&1; then
    fail "image pin fixture $fixture was accepted"
  fi
done

if ! bash test/e2e/active-loop/test_cleanup.sh >/dev/null; then
  fail "active-loop cleanup ownership test failed"
fi

fake_docker="$tmp/fake-docker"
cat >"$fake_docker" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
log_file="${FAKE_DOCKER_LOG:?}"
printf '%s\n' "$*" >>"$log_file"
version="${FAKE_DOCKER_VERSION:-$(tr -d '[:space:]' < VERSION)}"
revision="${REVISION:-$(git rev-parse HEAD 2>/dev/null || echo unknown)}"
component_for_ref() {
  case "$1" in
    *:lease-gate-controller-*) printf 'lease-gate-controller' ;;
    *:lease-controller-*) printf 'lease-controller' ;;
    *:collector-*) printf 'collector' ;;
    *:dra-driver-*) printf 'dra-driver' ;;
    *) printf 'extender' ;;
  esac
}
title_for_component() {
  case "$1" in
    extender) printf 'gpu-reconcile-scheduler extender' ;;
    lease-controller) printf 'lease-controller' ;;
    lease-gate-controller) printf 'lease-gate-controller' ;;
    collector) printf 'gpu-reconcile-scheduler collector' ;;
    dra-driver) printf 'dra-driver' ;;
  esac
}
entrypoint_for_component() {
  case "$1" in
    extender) printf '%s' '["/usr/local/bin/gpu-reconcile-scheduler","extender"]' ;;
    lease-controller) printf '%s' '["/usr/local/bin/lease-controller"]' ;;
    lease-gate-controller) printf '%s' '["/usr/local/bin/lease-gate-controller"]' ;;
    collector) printf '%s' '["/usr/local/bin/gpu-reconcile-scheduler"]' ;;
    dra-driver) printf '%s' '["/usr/local/bin/dra-driver"]' ;;
  esac
}
user_for_component() {
  case "$1" in
    collector) printf '65532:65532' ;;
    *) printf 'nonroot:nonroot' ;;
  esac
}
if [[ "${1:-}" == "info" ]]; then
  if [[ "${FAKE_DOCKER_INFO_FAIL:-0}" == "1" ]]; then
    exit 1
  fi
  printf 'Server Version: fake\n'
  exit 0
fi
if [[ "${1:-}" == "buildx" && "${2:-}" == "build" ]]; then
  shift 2
  metadata_file=""
  output_dest=""
  tag=""
  while (( $# > 0 )); do
    case "$1" in
      --file|--platform|--build-arg)
        shift 2
        ;;
      --tag)
        tag="$2"
        shift 2
        ;;
      --metadata-file)
        metadata_file="$2"
        shift 2
        ;;
      --output)
        output_dest="${2#type=oci,dest=}"
        shift 2
        ;;
      --load|--push)
        shift
        ;;
      *)
        shift
        ;;
    esac
  done
  digest="sha256:$(printf '%s' "$tag" | sha256sum | awk '{print $1}')"
  if [[ -n "$metadata_file" ]]; then
    printf '{"containerimage.digest":"%s","image.name":"%s"}\n' "$digest" "$tag" >"$metadata_file"
  fi
  if [[ -n "$output_dest" ]]; then
    printf 'oci archive %s\n' "$tag" >"$output_dest"
  fi
  exit 0
fi
if [[ "${1:-}" == "image" && "${2:-}" == "inspect" ]]; then
  shift 2
  format=""
  ref=""
  while (( $# > 0 )); do
    case "$1" in
      --format)
        format="$2"
        shift 2
        ;;
      *)
        ref="$1"
        shift
        ;;
    esac
  done
  component="$(component_for_ref "$ref")"
  if [[ -z "$format" ]]; then
    printf '[{"Config":{"User":"%s"}}]\n' "$(user_for_component "$component")"
    exit 0
  fi
  case "$format" in
    *".Config.User"*)
      if [[ "${FAKE_DOCKER_BAD_USER:-0}" == "1" ]]; then
        printf 'root\n'
      else
        user_for_component "$component"
      fi
      ;;
    *".Config.Entrypoint"*)
      entrypoint_for_component "$component"
      ;;
    *"image.title"*)
      if [[ "${FAKE_DOCKER_BAD_LABEL:-0}" == "1" ]]; then
        printf 'wrong-title\n'
      else
        title_for_component "$component"
      fi
      ;;
    *"image.version"*)
      if [[ "${FAKE_DOCKER_BAD_LABEL:-0}" == "1" ]]; then
        printf '0.0.0-wrong\n'
      else
        printf '%s\n' "$version"
      fi
      ;;
    *"image.revision"*)
      printf '%s\n' "$revision"
      ;;
    *"image.source"*)
      printf 'https://github.com/xingchenmengguichu/gpu-reconcile-scheduler\n'
      ;;
    *"image.licenses"*)
      printf 'Apache-2.0\n'
      ;;
    *)
      printf '\n'
      ;;
  esac
  exit 0
fi
if [[ "${1:-}" == "run" ]]; then
  shift
  entrypoint=""
  image=""
  run_args=()
  while (( $# > 0 )); do
    case "$1" in
      --rm)
        shift
        ;;
      --entrypoint)
        entrypoint="$2"
        shift 2
        ;;
      --entrypoint=*)
        entrypoint="${1#*=}"
        shift
        ;;
      *)
        if [[ -z "$image" ]]; then
          image="$1"
        else
          run_args+=("$1")
        fi
        shift
        ;;
    esac
  done
  component="$(component_for_ref "$image")"
  if [[ -n "$entrypoint" ]]; then
    if [[ " ${run_args[*]} " == *" help "* ]]; then
      printf 'Commands:\n  version\n'
    else
      printf 'gpu-reconcile-scheduler %s (go-fake)\n' "$version"
    fi
    exit 0
  fi
  case "$component" in
    extender)
      if [[ " ${run_args[*]} " == *" -h "* ]]; then
        printf 'Usage of extender:\n  -margin-mib int\n'
      else
        printf 'Commands:\n  version\n'
      fi
      ;;
    lease-controller|lease-gate-controller)
      if [[ " ${run_args[*]} " == *" -version "* ]]; then
        printf '%s %s\n' "$component" "$version"
      else
        printf 'Usage of %s:\n  -role string\n' "$component"
      fi
      ;;
    collector)
      if [[ " ${run_args[*]} " == *" help "* ]]; then
        printf 'Commands:\n  version\n'
      else
        printf 'gpu-reconcile-scheduler %s (go-fake)\n' "$version"
      fi
      ;;
    dra-driver)
      printf 'Usage of dra-driver:\n  -driver-name string\n'
      ;;
  esac
  exit 0
fi
echo "fake docker: unsupported command: $*" >&2
exit 1
SH
chmod +x "$fake_docker" 2>/dev/null || true
# Use a small wrapper when the executable bit is not honored on Windows hosts.
fake_docker_runner="$tmp/fake-docker-runner"
cat >"$fake_docker_runner" <<SH
#!/usr/bin/env bash
exec bash "$fake_docker" "\$@"
SH
chmod +x "$fake_docker_runner" 2>/dev/null || true
log_dir="$tmp/logs"
mkdir -p "$log_dir"

if DOCKER="$tmp/missing-docker" bash hack/build-images.sh >/dev/null 2>&1; then
  fail "missing docker did not fail closed"
fi
if ! DOCKER="$tmp/missing-docker" ALLOW_MISSING_DOCKER=1 bash hack/build-images.sh >/dev/null 2>&1; then
  fail "explicit ALLOW_MISSING_DOCKER=1 skip did not succeed"
fi
if FAKE_DOCKER_LOG="$log_dir/docker-info-fail.log" FAKE_DOCKER_INFO_FAIL=1 DOCKER="$fake_docker_runner" bash hack/build-images.sh >/dev/null 2>&1; then
  fail "unavailable docker daemon did not fail closed"
fi
if ! FAKE_DOCKER_LOG="$log_dir/docker-info-skip.log" FAKE_DOCKER_INFO_FAIL=1 ALLOW_MISSING_DOCKER=1 DOCKER="$fake_docker_runner" bash hack/build-images.sh >/dev/null 2>&1; then
  fail "explicit ALLOW_MISSING_DOCKER=1 daemon skip did not succeed"
fi

if FAKE_DOCKER_LOG="$log_dir/docker-list.log" DOCKER="$fake_docker_runner" OUTPUT=registry bash hack/build-images.sh >/dev/null 2>&1; then
  fail "registry output without explicit confirmation succeeded"
fi
if [[ -s "$log_dir/docker-list.log" ]] && grep -q 'buildx build' "$log_dir/docker-list.log"; then
  fail "unconfirmed registry output invoked a build"
fi

docker_log="$log_dir/docker-load.log"
: >"$docker_log"
load_dist="$tmp/load-dist"
FAKE_DOCKER_LOG="$docker_log" DOCKER="$fake_docker_runner" DIST_DIR="$load_dist" REVISION="revision-test-123" bash hack/build-images.sh >/dev/null
(( $(grep -c 'buildx build' "$docker_log") == ${#images[@]} )) ||
  fail "load build did not build every matrix image exactly once"
for name in "${images[@]}"; do
  grep -Eq -- "--tag .*:(${name}-)?${version}( |$)" "$docker_log" ||
    fail "load build is missing the tag for $name"
done
for arg in "--build-arg VERSION=${version}" "--build-arg REVISION=revision-test-123"; do
  (( $(grep -Fc -- "$arg" "$docker_log") == ${#images[@]} )) ||
    fail "load build did not pass '$arg' to every image"
done
if grep -Fq -- '--push' "$docker_log"; then
  fail "load build performed a push"
fi
[[ -s "$load_dist/image-digests.tsv" ]] || fail "load build did not write image-digests.tsv"
bash hack/verify-image-digests.sh --file "$load_dist/image-digests.tsv" >/dev/null ||
  fail "load build digest file did not verify"
[[ "$(grep -vc '^#' "$load_dist/image-digests.tsv")" == "${#images[@]}" ]] ||
  fail "load build digest file row count mismatch"

oci_log="$log_dir/docker-oci.log"
: >"$oci_log"
oci_dist="$tmp/oci-dist"
FAKE_DOCKER_LOG="$oci_log" DOCKER="$fake_docker_runner" DIST_DIR="$oci_dist" OUTPUT=oci PLATFORMS=linux/amd64 REVISION="revision-oci-123" bash hack/build-images.sh >/dev/null
(( $(grep -c 'buildx build' "$oci_log") == ${#images[@]} * 2 )) ||
  fail "oci build did not build the multi-arch and SBOM archives for every image"
for name in "${images[@]}"; do
  [[ -s "$oci_dist/images/${name}-${version}.oci.tar" ]] || fail "missing multi-arch archive for $name"
  [[ -s "$oci_dist/images/${name}-${version}-amd64.oci.tar" ]] || fail "missing amd64 archive for $name"
done
bash hack/verify-image-digests.sh --file "$oci_dist/image-digests.tsv" >/dev/null ||
  fail "oci build digest file did not verify"

push_log="$log_dir/docker-push.log"
: >"$push_log"
push_dist="$tmp/push-dist"
FAKE_DOCKER_LOG="$push_log" DOCKER="$fake_docker_runner" DIST_DIR="$push_dist" OUTPUT=registry CONFIRM_REGISTRY_PUSH=1 PLATFORMS=linux/amd64,linux/arm64 REVISION="revision-push-123" bash hack/build-images.sh >/dev/null
(( $(grep -Fc -- '--push' "$push_log") == ${#images[@]} )) ||
  fail "confirmed registry output did not push every matrix image"
bash hack/verify-image-digests.sh --file "$push_dist/image-digests.tsv" >/dev/null ||
  fail "push digest file did not verify"

verify_log="$log_dir/docker-verify.log"
: >"$verify_log"
REVISION="revision-test-123" FAKE_DOCKER_LOG="$verify_log" DOCKER="$fake_docker_runner" bash hack/verify-images.sh >/dev/null ||
  fail "image smoke verification failed with fake docker"
if REVISION="revision-test-123" FAKE_DOCKER_LOG="$verify_log" FAKE_DOCKER_BAD_USER=1 DOCKER="$fake_docker_runner" bash hack/verify-images.sh >/dev/null 2>&1; then
  fail "root image user passed smoke verification"
fi
if REVISION="revision-test-123" FAKE_DOCKER_LOG="$verify_log" FAKE_DOCKER_BAD_LABEL=1 DOCKER="$fake_docker_runner" bash hack/verify-images.sh >/dev/null 2>&1; then
  fail "wrong OCI label passed smoke verification"
fi

fake_go="$tmp/fake-go"
cat >"$fake_go" <<'SH'
#!/usr/bin/env bash
set -euo pipefail
log_file="${FAKE_GO_LOG:?}"
printf '%s|%s|%s\n' "$PWD" "${GOOS:-}|${GOARCH:-}" "$*" >>"$log_file"
output=""
args=("$@")
for (( index = 0; index < ${#args[@]}; index++ )); do
  if [[ "${args[index]}" == "-o" ]]; then
    output="${args[index + 1]:-}"
    index=$((index + 1))
  fi
done
if [[ -z "$output" ]]; then
  echo "fake go: missing -o" >&2
  exit 1
fi
mkdir -p "$(dirname "$output")"
printf 'fake binary %s %s %s\n' "${GOOS:-}" "${GOARCH:-}" "$*" >"$output"
chmod +x "$output" 2>/dev/null || true
SH
chmod +x "$fake_go" 2>/dev/null || true
fake_go_runner="$tmp/fake-go-runner"
cat >"$fake_go_runner" <<SH
#!/usr/bin/env bash
exec bash "$fake_go" "\$@"
SH
chmod +x "$fake_go_runner" 2>/dev/null || true
go_log="$log_dir/go.log"
: >"$go_log"
binaries_dist="$tmp/binaries-dist"
FAKE_GO_LOG="$go_log" GO="$fake_go_runner" PLATFORMS="linux/amd64,windows/amd64" DIST_DIR="$binaries_dist" bash hack/build-binaries.sh >/dev/null
(( $(wc -l <"$go_log") == 6 )) || fail "build-binaries did not build three binaries for each test platform"
grep -Fq "$root/plugins/kube-scheduler|linux|amd64" "$go_log" ||
  fail "build-binaries did not build the nested controllers from the plugin module"
for os in linux windows; do
  ext="tar.gz"
  [[ "$os" == "windows" ]] && ext="zip"
  [[ -s "$binaries_dist/gpu-reconcile-scheduler_${version}_${os}_amd64.${ext}" ]] ||
    fail "build-binaries did not create the ${os} archive"
done
python_bin="${PYTHON:-}"
if [[ -z "$python_bin" ]]; then
  for candidate in python3 python; do
    if command -v "$candidate" >/dev/null 2>&1 && "$candidate" -c 'import sys' >/dev/null 2>&1; then
      python_bin="$candidate"
      break
    fi
  done
fi
[[ -n "$python_bin" ]] || fail "working python is required for release tests"
"$python_bin" - "$binaries_dist" "$version" <<'PY'
import pathlib
import sys
import tarfile
import zipfile

dist = pathlib.Path(sys.argv[1])
version = sys.argv[2]
expected_unix = {"gpu-reconcile-scheduler", "lease-controller", "lease-gate-controller", "LICENSE", "NOTICE", "README.md"}
expected_windows = {name + ".exe" if name in {"gpu-reconcile-scheduler", "lease-controller", "lease-gate-controller"} else name for name in expected_unix}
with tarfile.open(dist / f"gpu-reconcile-scheduler_{version}_linux_amd64.tar.gz", "r:gz") as bundle:
    names = {pathlib.PurePosixPath(member.name).name for member in bundle.getmembers() if member.isfile()}
if not expected_unix <= names:
    raise SystemExit(f"linux archive missing {sorted(expected_unix - names)}")
with zipfile.ZipFile(dist / f"gpu-reconcile-scheduler_{version}_windows_amd64.zip") as bundle:
    names = {pathlib.PurePosixPath(name).name for name in bundle.namelist() if not name.endswith("/")}
if not expected_windows <= names:
    raise SystemExit(f"windows archive missing {sorted(expected_windows - names)}")
PY

bash hack/verify-release.sh --dry-run --skip-gates >/dev/null
if bash hack/verify-release.sh --tag v9.9.9 --dry-run --skip-gates >/dev/null 2>&1; then
  fail "mismatched tag passed dry-run verification"
fi

dist="$tmp/dist"
mkdir -p "$dist/images" "$dist/sbom"
"$python_bin" - "$dist" "$version" <<'PY'
import io
import pathlib
import sys
import tarfile
import zipfile

dist = pathlib.Path(sys.argv[1])
version = sys.argv[2]
binary_names = ["gpu-reconcile-scheduler", "lease-controller", "lease-gate-controller"]
docs = {name: f"{name}\n".encode() for name in ["LICENSE", "NOTICE", "README.md"]}
for os in ["linux", "darwin", "windows"]:
    for arch in ["amd64", "arm64"]:
        if os == "windows":
            path = dist / f"gpu-reconcile-scheduler_{version}_{os}_{arch}.zip"
            with zipfile.ZipFile(path, "w", compression=zipfile.ZIP_DEFLATED) as bundle:
                for name in binary_names:
                    bundle.writestr(name + ".exe", b"binary\n")
                for name, data in docs.items():
                    bundle.writestr(name, data)
        else:
            path = dist / f"gpu-reconcile-scheduler_{version}_{os}_{arch}.tar.gz"
            with tarfile.open(path, "w:gz") as bundle:
                for name in binary_names:
                    data = b"binary\n"
                    info = tarfile.TarInfo(name)
                    info.size = len(data)
                    info.mode = 0o755
                    bundle.addfile(info, io.BytesIO(data))
                for name, data in docs.items():
                    info = tarfile.TarInfo(name)
                    info.size = len(data)
                    info.mode = 0o644
                    bundle.addfile(info, io.BytesIO(data))
PY
printf 'chart\n' >"$dist/gpu-reconcile-scheduler-${version}.tgz"
repo="ghcr.io/xingchenmengguichu/gpu-reconcile-scheduler"
{
  printf '# component	image	digest	reference\n'
  for name in "${images[@]}"; do
    if [[ "$name" == "extender" ]]; then
      tag="$version"
    else
      tag="${name}-${version}"
    fi
    digest="sha256:$(printf '%s' "$name" | sha256sum | awk '{print $1}')"
    printf '%s\t%s:%s\t%s\t%s@%s\n' "$name" "$repo" "$tag" "$digest" "$repo" "$digest"
  done
} >"$dist/image-digests.tsv"
for name in "${images[@]}"; do
  printf 'multi %s\n' "$name" >"$dist/images/${name}-${version}.oci.tar"
  printf 'single %s\n' "$name" >"$dist/images/${name}-${version}-amd64.oci.tar"
  printf '{"spdx":"%s"}\n' "$name" >"$dist/sbom/${name}-${version}-amd64.spdx.json"
done
printf '{"spdx":"source"}\n' >"$dist/sbom/source.spdx.json"

if bash hack/verify-release-assets.sh --dist "$tmp/empty" >/dev/null 2>&1; then
  fail "empty dist passed asset verification"
fi
if bash hack/verify-release-assets.sh --dist "$dist" >/dev/null 2>&1; then
  fail "dist without a manifest passed asset verification"
fi

bash hack/verify-release-assets.sh --dist "$dist" --write-manifest >/dev/null
[[ -s "$dist/release-manifest.txt" && -s "$dist/checksums.txt" ]] ||
  fail "archive/manifest generation did not write release-manifest.txt and checksums.txt"
if grep -Fq 'partition' "$dist/release-manifest.txt" "$dist/checksums.txt"; then
  fail "release manifest or checksums still list a partition artifact"
fi
grep -Fq 'image-digests.tsv' "$dist/release-manifest.txt" ||
  fail "release manifest does not include image-digests.tsv"
(cd "$dist" && sha256sum -c checksums.txt >/dev/null) ||
  fail "generated checksums.txt does not verify"
bash hack/verify-release-assets.sh --dist "$dist" >/dev/null

cp -a "$dist" "$tmp/tamper"
printf 'tamper\n' >>"$tmp/tamper/sbom/source.spdx.json"
if bash hack/verify-release-assets.sh --dist "$tmp/tamper" >/dev/null 2>&1; then
  fail "tampered asset passed verification"
fi

cp -a "$dist" "$tmp/zero"
: >"$tmp/zero/images/${images[0]}-${version}.oci.tar"
if bash hack/verify-release-assets.sh --dist "$tmp/zero" >/dev/null 2>&1; then
  fail "zero-byte asset passed verification"
fi

cp -a "$dist" "$tmp/bad-digest"
printf '# component\timage\tdigest\treference\n' >"$tmp/bad-digest/image-digests.tsv"
if bash hack/verify-release-assets.sh --dist "$tmp/bad-digest" >/dev/null 2>&1; then
  fail "incomplete digest file passed asset verification"
fi

cp -a "$dist" "$tmp/missing-binary"
"$python_bin" - "$tmp/missing-binary/gpu-reconcile-scheduler_${version}_linux_amd64.tar.gz" <<'PY'
import io
import sys
import tarfile

path = sys.argv[1]
with tarfile.open(path, "w:gz") as bundle:
    data = b"binary\n"
    info = tarfile.TarInfo("gpu-reconcile-scheduler")
    info.size = len(data)
    info.mode = 0o755
    bundle.addfile(info, io.BytesIO(data))
PY
if bash hack/verify-release-assets.sh --dist "$tmp/missing-binary" >/dev/null 2>&1; then
  fail "binary archive without controller binaries passed verification"
fi

cp -a "$dist" "$tmp/nosig"
printf '{}\n' >"$tmp/nosig/checksums.txt.sigstore.json"
for archive in "$tmp"/nosig/images/*.oci.tar; do
  printf '{}\n' >"${archive}.sigstore.json"
done
rm -f "$tmp/nosig/images/${images[0]}-${version}.oci.tar.sigstore.json"
if bash hack/verify-release-assets.sh --dist "$tmp/nosig" --verify-signatures >/dev/null 2>&1; then
  fail "missing signature bundle passed verification"
fi

repo="$tmp/release-repo"
mkdir -p "$repo/hack" "$repo/internal/version"
cp VERSION "$repo/VERSION"
cp internal/version/version.go "$repo/internal/version/version.go"
cp hack/verify-release.sh "$repo/hack/verify-release.sh"
chmod +x "$repo/hack/verify-release.sh"
(
  cd "$repo"
  git init -q
  git config user.name "Release Test"
  git config user.email "release-test@example.invalid"
  git add VERSION internal/version/version.go hack/verify-release.sh
  git commit -qm "test: initial"
  git branch -M main
  git tag -a "v${version}" -m "Release v${version}"
  git update-ref refs/remotes/origin/main HEAD
  git update-ref refs/remotes/origin/dev HEAD
)
bash "$repo/hack/verify-release.sh" --tag "v${version}" --skip-gates >/dev/null

(
  cd "$repo"
  git tag -d "v${version}" >/dev/null
  git tag "v${version}"
)
if bash "$repo/hack/verify-release.sh" --tag "v${version}" --skip-gates >/dev/null 2>&1; then
  fail "lightweight tag passed release verification"
fi

(
  cd "$repo"
  git tag -d "v${version}" >/dev/null
  git checkout -q -b side
  printf 'side\n' >side.txt
  git add side.txt
  git commit -qm "test: side"
  git tag -a "v${version}" -m "Release v${version}"
  git update-ref refs/remotes/origin/main main
  git update-ref refs/remotes/origin/dev HEAD
)
if bash "$repo/hack/verify-release.sh" --tag "v${version}" --skip-gates >/dev/null 2>&1; then
  fail "tag unreachable from origin/main passed release verification"
fi

(
  cd "$repo"
  git checkout -q main
  git tag -d "v${version}" >/dev/null
  git tag -a "v${version}" -m "Release v${version}"
  git update-ref refs/remotes/origin/main HEAD
  git update-ref refs/remotes/origin/dev side
)
if bash "$repo/hack/verify-release.sh" --tag "v${version}" --skip-gates >/dev/null 2>&1; then
  fail "unmerged origin/dev passed release verification"
fi
bash "$repo/hack/verify-release.sh" --tag "v${version}" --skip-gates --skip-dev >/dev/null

echo "release-test: ok"
