#!/usr/bin/env bash
# Install the pinned crane binary used to promote signed release archives to a
# registry. Only Linux amd64 is supported because the publish workflow runs on
# Ubuntu. The archive checksum is verified before extraction.
#
# Usage: hack/install-crane.sh [--dir DIR]
set -euo pipefail

fail() {
  echo "install-crane: $1" >&2
  exit 1
}

crane_version="v0.22.1"
archive_name="go-containerregistry_Linux_x86_64.tar.gz"
archive_sha256="0ab7a1d6932a213aed964ce97666c3077fe691c8606413674a8b3e0b9ec4cda0"
archive_url="https://github.com/google/go-containerregistry/releases/download/${crane_version}/${archive_name}"

install_dir="${CRANE_INSTALL_DIR:-${RUNNER_TEMP:-/tmp}/crane-bin}"
while (( $# > 0 )); do
  case "$1" in
    --dir)
      (( $# >= 2 )) || { echo "install-crane: --dir requires a value" >&2; exit 2; }
      install_dir="$2"
      shift 2
      ;;
    --dir=*)
      install_dir="${1#*=}"
      shift
      ;;
    -h|--help)
      sed -n '2,7p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'
      exit 0
      ;;
    *)
      echo "install-crane: unknown argument: $1" >&2
      exit 2
      ;;
  esac
done

[[ -n "$install_dir" ]] || fail "install directory is empty"
[[ "$(uname -s)" == "Linux" && "$(uname -m)" == "x86_64" ]] ||
  fail "pinned crane archive is Linux x86_64 only"
command -v curl >/dev/null 2>&1 || fail "curl is required"
command -v sha256sum >/dev/null 2>&1 || fail "sha256sum is required"
command -v tar >/dev/null 2>&1 || fail "tar is required"

tmpdir="$(mktemp -d)"
trap 'rm -rf "$tmpdir"' EXIT
curl -fsSL --retry 5 --retry-all-errors -o "$tmpdir/$archive_name" "$archive_url"
actual_sha256="$(sha256sum "$tmpdir/$archive_name" | awk '{print $1}')"
[[ "$actual_sha256" == "$archive_sha256" ]] ||
  fail "crane archive checksum mismatch: expected $archive_sha256, got $actual_sha256"
tar -xzf "$tmpdir/$archive_name" -C "$tmpdir"
[[ -s "$tmpdir/crane" ]] || fail "crane binary is missing from $archive_name"
mkdir -p "$install_dir"
install -m 0755 "$tmpdir/crane" "$install_dir/crane"
[[ -x "$install_dir/crane" ]] || fail "installed crane is not executable: $install_dir/crane"
echo "install-crane: installed crane $crane_version at $install_dir/crane"
