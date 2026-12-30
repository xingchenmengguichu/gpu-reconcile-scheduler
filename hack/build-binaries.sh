#!/usr/bin/env bash
# Package release binary archives for every active-loop binary: the root CLI
# (which also provides the collector command) and the nested lease and
# lease-gate controllers. Each platform archive contains all three binaries
# plus LICENSE, NOTICE, and README.md. Archives are deterministic and never
# pushed or uploaded by this script.
#
# Environment:
#   PLATFORMS   comma-separated os/arch list (default all six release targets)
#   DIST_DIR    output directory (default dist)
#   GO          Go command (default go)
#   PYTHON      Python command used to assemble deterministic archives
#               (default python3, falling back to python)
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if (( $# > 0 )); then
  echo "build-binaries: usage: build-binaries.sh" >&2
  exit 2
fi

version="$(tr -d '[:space:]' < VERSION)"
[[ -n "$version" ]] || { echo "build-binaries: VERSION is empty" >&2; exit 1; }

dist_dir="${DIST_DIR:-dist}"
case "$dist_dir" in
  /*) ;;
  *) dist_dir="$root/$dist_dir" ;;
esac
platforms="${PLATFORMS:-linux/amd64,linux/arm64,darwin/amd64,darwin/arm64,windows/amd64,windows/arm64}"
go_bin="${GO:-go}"
python_bin="${PYTHON:-}"
if [[ -z "$python_bin" ]]; then
  for candidate in python3 python; do
    if command -v "$candidate" >/dev/null 2>&1 && "$candidate" -c 'import sys' >/dev/null 2>&1; then
      python_bin="$candidate"
      break
    fi
  done
fi

if ! command -v "$go_bin" >/dev/null 2>&1; then
  echo "build-binaries: go command not found: $go_bin" >&2
  exit 1
fi
if ! command -v "$python_bin" >/dev/null 2>&1 || ! "$python_bin" -c 'import sys' >/dev/null 2>&1; then
  echo "build-binaries: working python is required to assemble deterministic archives" >&2
  exit 1
fi

for required in LICENSE NOTICE README.md VERSION; do
  [[ -s "$required" ]] || { echo "build-binaries: required file is missing or empty: $required" >&2; exit 1; }
done

mkdir -p "$dist_dir"
tmpdir="$(mktemp -d "$dist_dir/.build-binaries.XXXXXX")"
trap 'rm -rf "$tmpdir"' EXIT

build_binary() {
  local module_dir="$1" output="$2" package="$3" os="$4" arch="$5"
  rm -f "$output"
  (
    cd "$module_dir"
    GOOS="$os" GOARCH="$arch" CGO_ENABLED=0 "$go_bin" build \
      -trimpath \
      -ldflags "-s -w" \
      -o "$output" \
      "$package"
  )
  if [[ ! -s "$output" ]]; then
    echo "build-binaries: expected binary is missing or empty: $output" >&2
    exit 1
  fi
}

package_archive() {
  local archive="$1" stage="$2"
  rm -f "$archive"
  "$python_bin" - "$archive" "$stage" <<'PY'
import gzip
import io
import os
import pathlib
import sys
import tarfile
import zipfile

archive = pathlib.Path(sys.argv[1])
stage = pathlib.Path(sys.argv[2])
binary_names = {
    "gpu-reconcile-scheduler",
    "lease-controller",
    "lease-gate-controller",
    "gpu-reconcile-scheduler.exe",
    "lease-controller.exe",
    "lease-gate-controller.exe",
}
files = sorted(path for path in stage.iterdir() if path.is_file())
if not files:
    raise SystemExit("build-binaries: archive staging directory is empty")

if archive.suffix == ".zip":
    with zipfile.ZipFile(archive, "w", compression=zipfile.ZIP_DEFLATED) as bundle:
        for path in files:
            mode = 0o755 if path.name in binary_names else 0o644
            info = zipfile.ZipInfo(path.name, date_time=(1980, 1, 1, 0, 0, 0))
            info.compress_type = zipfile.ZIP_DEFLATED
            info.external_attr = (mode & 0xFFFF) << 16
            bundle.writestr(info, path.read_bytes())
else:
    with open(archive, "wb") as raw:
        with gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=0) as compressed:
            with tarfile.open(fileobj=compressed, mode="w", format=tarfile.PAX_FORMAT) as bundle:
                for path in files:
                    data = path.read_bytes()
                    mode = 0o755 if path.name in binary_names else 0o644
                    info = tarfile.TarInfo(path.name)
                    info.size = len(data)
                    info.mode = mode
                    info.mtime = 0
                    info.uid = 0
                    info.gid = 0
                    info.uname = ""
                    info.gname = ""
                    bundle.addfile(info, io.BytesIO(data))
PY
  if [[ ! -s "$archive" ]]; then
    echo "build-binaries: expected archive is missing or empty: $archive" >&2
    exit 1
  fi
}

count=0
IFS=',' read -r -a platform_list <<<"$platforms"
for platform in "${platform_list[@]}"; do
  [[ "$platform" == */* ]] || { echo "build-binaries: invalid platform '$platform' (expected os/arch)" >&2; exit 2; }
  os="${platform%%/*}"
  arch="${platform#*/}"
  [[ -n "$os" && -n "$arch" ]] || { echo "build-binaries: invalid platform '$platform' (expected os/arch)" >&2; exit 2; }

  extension=""
  archive_extension=".tar.gz"
  if [[ "$os" == "windows" ]]; then
    extension=".exe"
    archive_extension=".zip"
  fi

  stage="$tmpdir/${os}-${arch}"
  mkdir -p "$stage"
  build_binary "$root" "$stage/gpu-reconcile-scheduler${extension}" ./cmd/gpu-reconcile-scheduler "$os" "$arch"
  build_binary "$root/plugins/kube-scheduler" "$stage/lease-controller${extension}" ./cmd/lease-controller "$os" "$arch"
  build_binary "$root/plugins/kube-scheduler" "$stage/lease-gate-controller${extension}" ./cmd/lease-gate-controller "$os" "$arch"
  cp LICENSE NOTICE README.md "$stage/"

  archive="$dist_dir/gpu-reconcile-scheduler_${version}_${os}_${arch}${archive_extension}"
  package_archive "$archive" "$stage"
  echo "build-binaries: ${os}/${arch} -> $archive"
  count=$((count + 1))
done

echo "build-binaries: packaged ${count} platform archive(s) for version ${version}"
