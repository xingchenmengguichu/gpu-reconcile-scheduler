#!/usr/bin/env bash
# Write one telemetry snapshot from nvidia-smi. Run it from a cron job or a
# DaemonSet on a GPU node; the exporter reads the file with -source=file.
#
#   collect-gpu-telemetry.sh <output> [node] [form] [slice-count]
#
# The script uses only nvidia-smi, awk, date, and mktemp. It does not accept a
# command path, so the executable is fixed by this file.
set -euo pipefail

output="${1:-/var/lib/gpu-reconcile/telemetry.json}"
node="${2:-$(hostname)}"
case "$node" in
  ""|*/*) echo "collect-gpu-telemetry: invalid node: $node" >&2; exit 2 ;;
esac
form="${3:-timeslice}"
slices="${4:-4}"
now="$(date +%s%3N)"

rows="$(nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free --format=csv,noheader,nounits)"

cards="$(printf '%s\n' "$rows" | awk -F',' -v node="$node" -v form="$form" -v slices="$slices" '
  BEGIN { sep = "" }
  {
    for (i = 1; i <= 4; i++) { gsub(/^[ \t]+|[ \t]+$/, "", $i) }
    if ($1 == "" || $2 == "" || $3 == "" || $4 == "") { next }
    printf "%s{\"id\":\"%s/card-%d\",\"node\":\"%s\",\"form\":\"%s\",\"slice_count\":%d,\"used_slices\":0,\"memory_mib\":%d,\"free_mib\":%d,\"used_mib\":%d,\"sampled_at_millis\":%s}", \
      sep, node, $1, node, form, slices, $2, $4, $3, now
    sep = ","
  }')"

if [[ -z "$cards" ]]; then
  echo "collect-gpu-telemetry: nvidia-smi returned no GPUs" >&2
  exit 1
fi

mkdir -p "$(dirname "$output")"
tmp="$(mktemp "${output}.XXXXXX")"
trap 'rm -f "$tmp"' EXIT
printf '{"sampled_at_millis":%s,"cards":[%s]}\n' "$now" "$cards" > "$tmp"
mv "$tmp" "$output"
trap - EXIT
echo "collect-gpu-telemetry: wrote $output"
