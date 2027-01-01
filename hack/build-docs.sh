#!/usr/bin/env bash
# Stage the public documentation set into .site/ and run MkDocs. MkDocs 1.6
# rejects a docs_dir that is the config file's parent, so the repository root
# cannot be the docs_dir directly. This script copies only the pages the site
# publishes; the staged tree is generated and gitignored.
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

stage="$root/.site"
if [[ "$stage" != "$root/.site" ]]; then
  echo "build-docs: refusing to clean unexpected path: $stage" >&2
  exit 2
fi
rm -rf "$stage"
mkdir -p "$stage"

cp README.md README.zh-CN.md CONTRIBUTING.md "$stage"/
cp AGENTS.md SECURITY.md LICENSE NOTICE TRADEMARK.md RELEASE.md PRIVACY.md "$stage"/
cp CODE_OF_CONDUCT.md SUPPORT.md GOVERNANCE.md MAINTAINERS.md ROADMAP.md CHANGELOG.md CITATION.cff "$stage"/
cp .golangci.yml .markdownlint.json "$stage"/
cp -R docs evidence skills "$stage"/
mkdir -p "$stage/deploy/dashboards" "$stage/deploy/examples/alert-panel" "$stage/experiments/single-node/platform-limited" "$stage/experiments/active-loop" "$stage/experiments/active-multicard" "$stage/experiments/active-lifecycle" "$stage/experiments/active-optimization"
cp deploy/dashboards/README.md "$stage/deploy/dashboards/"
cp deploy/examples/alert-panel/README.md deploy/examples/alert-panel/nginx.conf.example deploy/examples/alert-panel/panel-kubernetes.yaml.example "$stage/deploy/examples/alert-panel/"
cp experiments/single-node/README.md experiments/single-node/RESULTS.md "$stage/experiments/single-node/"
cp experiments/single-node/platform-limited/README.md "$stage/experiments/single-node/platform-limited/"
cp experiments/active-loop/README.md "$stage/experiments/active-loop/"
cp experiments/active-multicard/README.md "$stage/experiments/active-multicard/"
cp experiments/active-lifecycle/README.md "$stage/experiments/active-lifecycle/"
cp experiments/active-optimization/README.md "$stage/experiments/active-optimization/"

if ! command -v "${MKDOCS:-mkdocs}" >/dev/null 2>&1; then
  echo "build-docs: mkdocs is not installed; install mkdocs-material first" >&2
  exit 2
fi

"${MKDOCS:-mkdocs}" build "$@"
