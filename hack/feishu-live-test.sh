#!/usr/bin/env bash
# Controlled owner-gated live Feishu verification.
#
# The webhook is read only from FEISHU_TEST_WEBHOOK_URL or a restricted
# FEISHU_TEST_WEBHOOK_FILE (file takes precedence). This script never prints
# the webhook value and never writes it to a repository or temporary log. When
# neither input is present it prints an explicit SKIP and exits 0; it never
# fabricates a delivery result. FEISHU_TEST_ALLOWED_HOSTS optionally overrides
# the default allowlist (open.feishu.cn, open.larksuite.com).
set -euo pipefail

root="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
cd "$root"

if [[ -z "${FEISHU_TEST_WEBHOOK_URL:-}" && -z "${FEISHU_TEST_WEBHOOK_FILE:-}" ]]; then
  echo "feishu live test: SKIP (no owner-injected FEISHU_TEST_WEBHOOK_URL or FEISHU_TEST_WEBHOOK_FILE)"
  exit 0
fi

go_bin="${GO:-go}"
"$go_bin" test ./pkg/notify -run '^TestFeishuLiveOwnerGated$' -count=1 -v
