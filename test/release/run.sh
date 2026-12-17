#!/usr/bin/env bash
# Release helper tests: image list single source, fail-closed asset/manifest
# verification, and tag/version/reachability checks. No Docker, Go, cosign,
# or network access is required.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/../.." && pwd)"
cd "$root"

fail() {
  echo "release-test: $1" >&2
  exit 1
}

tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

mapfile -t images < <(bash hack/build-images.sh --list)
if [[ "${images[*]}" != "extender partition dra-driver" ]]; then
  fail "unexpected image list: ${images[*]}"
fi

version="$(tr -d '[:space:]' < VERSION)"

bash hack/verify-release.sh --dry-run --skip-gates >/dev/null
if bash hack/verify-release.sh --tag v9.9.9 --dry-run --skip-gates >/dev/null 2>&1; then
  fail "mismatched tag passed dry-run verification"
fi

dist="$tmp/dist"
mkdir -p "$dist/images" "$dist/sbom"
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    ext="tar.gz"
    if [[ "$os" == "windows" ]]; then
      ext="zip"
    fi
    printf 'archive %s %s\n' "$os" "$arch" >"$dist/gpu-reconcile-scheduler_${version}_${os}_${arch}.${ext}"
  done
done
printf 'chart\n' >"$dist/gpu-reconcile-scheduler-${version}.tgz"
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
