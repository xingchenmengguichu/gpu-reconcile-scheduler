"""Pure protocol logic for the single-node real-GPU experiments.

This module has no GPU, cluster, or third-party dependency. It defines the
pre-registered grids, CSV schemas, decision arithmetic, and summary verdicts
used by harness.py and its unit tests.
"""

from __future__ import annotations

import random
from typing import Any, Dict, Iterable, List, Optional, Sequence, Tuple


COLLECT_HIDDEN_MIB: Tuple[int, ...] = (0, 1024, 2048, 3072, 4096)
COLLECT_REQUEST_MIB: Tuple[int, ...] = (1024, 2048, 4096, 6144)
COLLECT_MARGINS_MIB: Tuple[int, ...] = (0, 256, 512, 1024, 2048)
COLLECT_REPEATS = 3
COLLECT_SEED = 20261228
COLLECT_CHUNK_MIB = 256
COLLECT_RESERVE_MIB = 512
FAILURE_PROBE_MIB = 999999

NATIVE_LINUX = "native-linux"
WINDOWS_WDDM = "windows-wddm"
WSL2 = "wsl2"
OTHER_PLATFORM = "other"


def classify_platform(
    system: str,
    release: str = "",
    proc_version: str = "",
    wsl_distro_name: str = "",
) -> str:
    """Classify the host independently of directory names or result labels."""
    lowered_system = system.lower()
    if lowered_system.startswith("win"):
        return WINDOWS_WDDM
    if lowered_system.startswith("linux"):
        marker = (release + " " + proc_version).lower()
        if "microsoft" in marker or wsl_distro_name:
            return WSL2
        return NATIVE_LINUX
    return OTHER_PLATFORM


LEASE_ONLY_MODE = "lease-only"
PLATFORM_LIMITED_EVIDENCE_PREFIX = "platform-limited-"
PLATFORM_LIMITED_SCOPES = {
    WSL2: PLATFORM_LIMITED_EVIDENCE_PREFIX + WSL2,
    WINDOWS_WDDM: PLATFORM_LIMITED_EVIDENCE_PREFIX + WINDOWS_WDDM,
    OTHER_PLATFORM: PLATFORM_LIMITED_EVIDENCE_PREFIX + OTHER_PLATFORM,
}


def lease_evidence_policy(platform_class: str) -> Dict[str, Any]:
    """Return lease-only scope fields; only native Linux is claim-grade."""
    if platform_class == NATIVE_LINUX:
        claim_grade = True
        evidence_scope = NATIVE_LINUX
    else:
        claim_grade = False
        evidence_scope = PLATFORM_LIMITED_SCOPES.get(
            platform_class, PLATFORM_LIMITED_EVIDENCE_PREFIX + OTHER_PLATFORM
        )
    return {
        "mode": LEASE_ONLY_MODE,
        "claim_grade": claim_grade,
        "evidence_scope": evidence_scope,
    }

CLUSTER_HIDDEN_MIB: Tuple[int, ...] = (0, 2048, 4096)
CLUSTER_REQUEST_MIB: Tuple[int, ...] = (1024, 4096, 6144)
CLUSTER_REPEATS = 3
CLUSTER_SEED = 20261229
CLUSTER_GATE_MARGIN_MIB = 512
CLUSTER_GATE_MAX_AGE = "30s"

LEASE_REQUEST_MIB = 4096
LEASE_MAX_AGE = "10m"
LEASE_REPEATS = 5
LEASE_SEED = 20261230
LEASE_IDLE_AFTER_MS = 3000
LEASE_POLL_INTERVAL = "1s"
LEASE_RELEASE_DELAY_SECONDS = 10
LEASE_HOLD_SECONDS = 120
LEASE_PROBE_OFFSET_MS = 5000
LEASE_TERMINATION_GRACE_SECONDS = 25
LEASE_MEMORY_TOLERANCE_MIB = 256
LEASE_MARGIN_MIB = 512
LEASE_SCHEDULING_GATE = "gpu-reconcile/lease-bound"

CLOSED_LOOP_MODE = "native-closed-loop"
CLOSED_LOOP_METADATA_SCHEMA = "single-node-closed-loop-metadata/v1"
CLOSED_LOOP_SUMMARY_SCHEMA = "single-node-closed-loop-summary/v1"
CLOSED_LOOP_ARM = "production_closed_loop"
CLOSED_LOOP_REPEATS = 3
CLOSED_LOOP_SEED = 20261230
CLOSED_LOOP_MAX_AGE = "30s"
CLOSED_LOOP_DECLARED_MAX_AGE_MILLIS = 30000
CLOSED_LOOP_TELEMETRY_INTERVAL_MS = 1000
CLOSED_LOOP_BASELINE_SAMPLES = 10
CLOSED_LOOP_BASELINE_INTERVAL_SECONDS = 1
CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB = LEASE_MEMORY_TOLERANCE_MIB
CLOSED_LOOP_NEGATIVE_CONTROL_OFFSET_MS = LEASE_PROBE_OFFSET_MS

NATIVE_LINUX_APPROVAL_SCOPE = "native-linux-claim-grade"
CLOSED_LOOP_APPROVAL_SCOPE = "native-linux-closed-loop"
APPROVAL_FIELDS: Tuple[str, ...] = (
    "approved_by",
    "approval_reference",
    "approval_scope",
)
REVIEWER_HANDOFF_FIELDS: Tuple[str, ...] = ("reviewer", "handoff_reference")
SOURCE_FIELDS: Tuple[str, ...] = ("commit", "tree", "archive_sha256")
CLOSED_LOOP_DECLARED_SOURCES: Tuple[str, ...] = ("static-capacity", "allocator")
CLOSED_LOOP_DECLARED_SOURCE = "static-capacity"
CLOSED_LOOP_DEPLOYMENT_CONTRACT: Dict[str, Any] = {
    "declared_source": CLOSED_LOOP_DECLARED_SOURCE,
    "journal": "persistent",
    "max_live_leases_per_card": 1,
    "webhook_scheduler_enrollment": True,
    "collector_snapshot": "shared-atomic",
    "release_source": "collector-snapshot",
}


def _is_hex(value: Any, minimum: int, maximum: int) -> bool:
    return (
        isinstance(value, str)
        and minimum <= len(value) <= maximum
        and all(character in "0123456789abcdef" for character in value)
    )


def native_approval_error(approval: Any, expected_scope: str) -> str:
    """Return an empty string when the approval record is complete."""
    if not isinstance(approval, dict):
        return "approval record is missing"
    for field in APPROVAL_FIELDS:
        value = approval.get(field)
        if not isinstance(value, str) or not value.strip():
            return "approval field %s is missing" % field
    if approval.get("approval_scope") != expected_scope:
        return (
            "approval scope %r does not match required scope %r"
            % (approval.get("approval_scope"), expected_scope)
        )
    return ""


def reviewer_handoff_error(handoff: Any, approved_by: Any) -> str:
    """Return an empty string when the separate reviewer handoff is complete."""
    if not isinstance(handoff, dict):
        return "reviewer handoff record is missing"
    for field in REVIEWER_HANDOFF_FIELDS:
        value = handoff.get(field)
        if not isinstance(value, str) or not value.strip():
            return "reviewer handoff field %s is missing" % field
    if handoff.get("self_attestation") is not False:
        return "reviewer handoff must record self_attestation=false"
    reviewer = str(handoff.get("reviewer", "")).strip()
    approver = str(approved_by or "").strip()
    if approver and reviewer.casefold() == approver.casefold():
        return "reviewer handoff must be separate from approved_by"
    return ""


def source_record_error(source: Any) -> str:
    """Return an empty string when commit, tree, and archive hash are recorded."""
    if not isinstance(source, dict):
        return "source record is missing"
    if not _is_hex(source.get("commit"), 40, 64):
        return "source commit is not a hexadecimal commit hash"
    if not _is_hex(source.get("tree"), 40, 64):
        return "source tree is not a hexadecimal tree hash"
    if not _is_hex(source.get("archive_sha256"), 64, 64):
        return "source archive hash is not a SHA-256 hex digest"
    return ""

RAW_COLUMNS: Tuple[str, ...] = (
    "trial_id",
    "trial_kind",
    "repeat",
    "order",
    "h_mib",
    "r_mib",
    "total_mib",
    "baseline_free_mib",
    "baseline_used_mib",
    "measured_free_mib",
    "measured_used_mib",
    "cu_free_mib",
    "cu_total_mib",
    "touch_pages",
    "actual_alloc_result",
    "actual_allocated_mib",
    "actual_failure_code",
    "actual_failure_name",
    "failure_stage",
    "committed_mib",
    "holder_ready_ms",
    "release_ms",
    "snapshot_ms",
    "allocation_start_ms",
    "allocation_ms",
    "timestamp_ms",
    "notes",
)

DECISION_COLUMNS: Tuple[str, ...] = (
    "trial_id",
    "arm",
    "margin_mib",
    "repeat",
    "order",
    "h_mib",
    "r_mib",
    "declared_free_mib",
    "measured_free_mib",
    "decision",
    "reason",
    "actual_alloc_result",
    "startup_failure",
    "measured_shortfall_admit",
    "margin_band_reject",
    "reject_while_alloc_succeeded",
)

CLUSTER_GATE_COLUMNS: Tuple[str, ...] = (
    "trial_id",
    "arm",
    "repeat",
    "order",
    "h_mib",
    "r_mib",
    "margin_mib",
    "declared_free_mib",
    "measured_free_mib",
    "decision",
    "binding",
    "startup_result",
    "scheduler_reason",
    "allocated_mib",
    "failure_code",
    "timestamp_ms",
    "notes",
)

LEASE_COLUMNS: Tuple[str, ...] = (
    "trial_id",
    "arm",
    "repeat",
    "order",
    "workload_request_mib",
    "baseline_used_mib",
    "holding_used_mib",
    "delete_requested_ms",
    "probe_offset_ms",
    "probe_pod_present",
    "probe_device_released",
    "probe_measured_used_mib",
    "lease_state_before_probe",
    "second_admit_status",
    "second_admit_decision",
    "premature_reuse",
    "missing_evidence_status",
    "partial_evidence_status",
    "missing_evidence_blocked",
    "partial_evidence_blocked",
    "pod_gone_ms",
    "device_released_ms",
    "evidence_ready_ms",
    "evidence_sent_ms",
    "lease_release_ms",
    "device_release_to_capacity_return_ms",
    "premature_release",
    "premature_release_ms",
    "post_release_live_leases",
    "post_release_reserve_ok",
    "post_release_second_reserve_rejected",
    "duplicate_complete_rejected",
    "complete_replay_replayed",
    "revision_before_duplicate",
    "revision_after_duplicate",
    "notes",
    "lease_reserved_ms",
    "lease_bound_ms",
    "lease_activated_ms",
    "scheduling_gate_released_ms",
    "pod_uid_bound",
    "activated_before_allocation",
    "complete_evidence_status",
    "owner_evidence_status",
    "owner_evidence_blocked",
    "evidence_pod_uid_matched",
    "observed_by",
)

CLOSED_LOOP_COLUMNS: Tuple[str, ...] = (
    "trial_id",
    "arm",
    "repeat",
    "order",
    "preflight_components_ready",
    "baseline_samples",
    "baseline_drift_mib",
    "baseline_stable",
    "controller_lease_created",
    "pod_uid_bound",
    "activated_before_gate_release",
    "scheduling_gate_removed",
    "pod_bound",
    "startup_result",
    "holding_used_mib",
    "delete_requested_ms",
    "negative_control_offset_ms",
    "negative_control_pod_present",
    "negative_control_device_released",
    "negative_control_lease_state",
    "negative_control_observer_blocked",
    "negative_control_second_pod_bound",
    "premature_release",
    "pod_gone_ms",
    "device_released_ms",
    "lease_release_ms",
    "terminal_state",
    "release_after_observations",
    "observed_by",
    "observer_terminal_action_ok",
    "post_release_reuse_lease_created",
    "post_release_reuse_bound",
    "post_release_reuse_released",
    "harness_lease_mutation_requests",
    "notes",
)


def parse_nvidia_smi_query(text: str) -> List[Dict[str, Any]]:
    """Parse nvidia-smi query-gpu CSV rows into typed dictionaries."""
    rows: List[Dict[str, Any]] = []
    for raw in text.splitlines():
        line = raw.strip()
        if not line:
            continue
        parts = [part.strip() for part in line.split(",")]
        if len(parts) < 6:
            raise ValueError("nvidia-smi row has fewer than six columns: %r" % line)
        try:
            index = int(parts[0])
            total_mib = int(parts[2])
            used_mib = int(parts[3])
            free_mib = int(parts[4])
        except ValueError as error:
            raise ValueError("nvidia-smi row has a non-numeric memory column: %r" % line) from error
        rows.append({
            "index": index,
            "name": parts[1],
            "total_mib": total_mib,
            "used_mib": used_mib,
            "free_mib": free_mib,
            "driver_version": parts[5],
        })
    if not rows:
        raise ValueError("nvidia-smi returned no GPU rows")
    return rows


def make_telemetry_snapshot(
    node: str,
    total_mib: int,
    used_mib: int,
    free_mib: int,
    sampled_at_ms: int,
    declared_free_mib: Optional[int] = None,
    declared_sampled_at_ms: Optional[int] = None,
) -> Dict[str, Any]:
    """Build a telemetry snapshot matching the collector wire schema."""
    card = {
        "id": "%s/card-0" % node,
        "node": node,
        "form": "timeslice",
        "slice_count": 4,
        "used_slices": 0,
        "memory_mib": total_mib,
        "free_mib": free_mib,
        "used_mib": used_mib,
        "sampled_at_millis": sampled_at_ms,
    }
    if declared_free_mib is not None:
        card["declared_free_mib"] = declared_free_mib
    if declared_sampled_at_ms is not None:
        card["declared_sampled_at_millis"] = declared_sampled_at_ms
    return {"sampled_at_millis": sampled_at_ms, "cards": [card]}


def build_collect_grid(
    hidden_mib: Sequence[int] = COLLECT_HIDDEN_MIB,
    request_mib: Sequence[int] = COLLECT_REQUEST_MIB,
    repeats: int = COLLECT_REPEATS,
    seed: int = COLLECT_SEED,
) -> List[Dict[str, Any]]:
    """Return the randomized physical trial grid with stable trial IDs."""
    if repeats <= 0:
        raise ValueError("repeats must be > 0")
    if any(value < 0 for value in hidden_mib):
        raise ValueError("hidden memory values must be >= 0")
    if any(value <= 0 for value in request_mib):
        raise ValueError("request memory values must be > 0")
    trials: List[Dict[str, Any]] = []
    for h_mib in hidden_mib:
        for r_mib in request_mib:
            for repeat in range(1, repeats + 1):
                trials.append({
                    "trial_id": "h%d-r%d-rep%d" % (h_mib, r_mib, repeat),
                    "trial_kind": "grid",
                    "repeat": repeat,
                    "h_mib": int(h_mib),
                    "r_mib": int(r_mib),
                })
    random.Random(seed).shuffle(trials)
    for order, trial in enumerate(trials, start=1):
        trial["order"] = order
    return trials


def build_cluster_grid(
    hidden_mib: Sequence[int] = CLUSTER_HIDDEN_MIB,
    request_mib: Sequence[int] = CLUSTER_REQUEST_MIB,
    repeats: int = CLUSTER_REPEATS,
    seed: int = CLUSTER_SEED,
) -> List[Dict[str, Any]]:
    """Return the randomized cluster Pod trial grid."""
    return build_collect_grid(hidden_mib, request_mib, repeats, seed)


def build_lease_order(
    repeats: int = LEASE_REPEATS,
    seed: int = LEASE_SEED,
) -> List[Dict[str, Any]]:
    """Return the randomized arm order for paired lease trials."""
    if repeats <= 0:
        raise ValueError("repeats must be > 0")
    trials = []
    for repeat in range(1, repeats + 1):
        for arm in ("timer_only", "evidence_gated"):
            trials.append({"trial_id": "%s-rep%d" % (arm, repeat), "arm": arm, "repeat": repeat})
    random.Random(seed).shuffle(trials)
    for order, trial in enumerate(trials, start=1):
        trial["order"] = order
    return trials


def build_closed_loop_order(
    repeats: int = CLOSED_LOOP_REPEATS,
    seed: int = CLOSED_LOOP_SEED,
) -> List[Dict[str, Any]]:
    """Return the randomized native closed-loop deployment trial order."""
    if repeats <= 0:
        raise ValueError("repeats must be > 0")
    trials = [
        {
            "trial_id": "%s-rep%d" % (CLOSED_LOOP_ARM, repeat),
            "arm": CLOSED_LOOP_ARM,
            "repeat": repeat,
        }
        for repeat in range(1, repeats + 1)
    ]
    random.Random(seed).shuffle(trials)
    for order, trial in enumerate(trials, start=1):
        trial["order"] = order
    return trials


def validate_collect_fit(
    baseline_free_mib: int,
    hidden_mib: Sequence[int] = COLLECT_HIDDEN_MIB,
    reserve_mib: int = COLLECT_RESERVE_MIB,
) -> None:
    """Raise when the pre-registered hidden grid cannot fit the idle card."""
    max_hidden = max(hidden_mib) if hidden_mib else 0
    if baseline_free_mib - max_hidden < reserve_mib:
        raise ValueError(
            "idle free memory %d MiB cannot fit hidden %d MiB plus reserve %d MiB"
            % (baseline_free_mib, max_hidden, reserve_mib)
        )


def declared_only_decision(r_mib: int, declared_free_mib: int) -> Tuple[str, str]:
    """Declared-only admission: memory compared with the declared free value."""
    if r_mib < 0 or declared_free_mib < 0:
        return "reject", "invalid_request"
    if r_mib > declared_free_mib:
        return "reject", "declared_shortfall"
    return "admit", "ok"


def gate_decision(r_mib: int, measured_free_mib: int, margin_mib: int) -> Tuple[str, str]:
    """Measured gate admission: measured free minus margin must fit the request."""
    if r_mib < 0 or measured_free_mib < 0 or margin_mib < 0:
        return "reject", "invalid_request"
    if measured_free_mib - margin_mib < r_mib:
        return "reject", "measured_shortfall"
    return "admit", "ok"


def _bool_text(value: bool) -> str:
    return "true" if value else "false"


def csv_value(value: Any) -> str:
    if value is None:
        return ""
    if isinstance(value, bool):
        return _bool_text(value)
    return str(value)


def csv_rows(columns: Sequence[str], rows: Iterable[Dict[str, Any]]) -> List[Dict[str, str]]:
    return [{column: csv_value(row.get(column)) for column in columns} for row in rows]


def parse_bool(value: Any) -> bool:
    if isinstance(value, bool):
        return value
    return str(value).strip().lower() in ("1", "true", "yes")


def parse_int(value: Any, default: Optional[int] = None) -> Optional[int]:
    if value is None or value == "":
        return default
    return int(str(value).strip())


def resolve_collect_margins(margins: Optional[Sequence[Any]] = None) -> List[int]:
    """Return the ordered, deduplicated integer margin list used in a grid.

    Metadata, derived decision rows, and summary counts all use this helper so
    a run cannot report a margin list or decision-row expectation that differs
    from the decisions actually written.
    """
    raw = COLLECT_MARGINS_MIB if margins is None else margins
    resolved: List[int] = []
    for value in raw:
        margin = int(value)
        if margin not in resolved:
            resolved.append(margin)
    if not resolved:
        raise ValueError("at least one margin is required")
    return resolved


def expected_collect_counts(
    grid_trials: int,
    margins: Optional[Sequence[Any]] = None,
) -> Dict[str, int]:
    """Return the pre-run grid counts recorded in metadata.json."""
    resolved = resolve_collect_margins(margins)
    trials = int(grid_trials)
    if trials < 0:
        raise ValueError("grid_trials must be >= 0")
    return {
        "grid_trials": trials,
        "decision_rows": trials * (1 + len(resolved)),
        "failure_probes": 2,
    }


def derive_decision_rows(
    raw_rows: Iterable[Dict[str, Any]],
    margins: Optional[Sequence[Any]] = None,
) -> List[Dict[str, Any]]:
    """Derive declared-only and gate decisions from raw physical trial rows."""
    resolved_margins = resolve_collect_margins(margins)
    rows: List[Dict[str, Any]] = []
    for raw in raw_rows:
        if raw.get("trial_kind") != "grid":
            continue
        r_mib = int(raw["r_mib"])
        h_mib = int(raw["h_mib"])
        declared_free = int(raw["total_mib"])
        measured_free = int(raw["measured_free_mib"])
        actual_result = str(raw["actual_alloc_result"])
        base = {
            "trial_id": raw["trial_id"],
            "repeat": raw["repeat"],
            "order": raw["order"],
            "h_mib": h_mib,
            "r_mib": r_mib,
            "declared_free_mib": declared_free,
            "measured_free_mib": measured_free,
            "actual_alloc_result": actual_result,
        }
        decision, reason = declared_only_decision(r_mib, declared_free)
        rows.append({
            **base,
            "arm": "declared_only",
            "margin_mib": None,
            "decision": decision,
            "reason": reason,
            "startup_failure": decision == "admit" and actual_result == "failed",
            "measured_shortfall_admit": decision == "admit" and measured_free < r_mib,
            "margin_band_reject": False,
            "reject_while_alloc_succeeded": decision == "reject" and actual_result == "succeeded",
        })
        for margin in resolved_margins:
            decision, reason = gate_decision(r_mib, measured_free, margin)
            rows.append({
                **base,
                "arm": "gate",
                "margin_mib": int(margin),
                "decision": decision,
                "reason": reason,
                "startup_failure": decision == "admit" and actual_result == "failed",
                "measured_shortfall_admit": decision == "admit" and measured_free < r_mib,
                "margin_band_reject": decision == "reject" and r_mib <= measured_free < r_mib + int(margin),
                "reject_while_alloc_succeeded": decision == "reject" and actual_result == "succeeded",
            })
    return rows


def _decision_aggregate(rows: Sequence[Dict[str, Any]]) -> Dict[str, int]:
    return {
        "trials": len(rows),
        "admitted": sum(1 for row in rows if row["decision"] == "admit"),
        "rejected": sum(1 for row in rows if row["decision"] == "reject"),
        "startup_failures": sum(1 for row in rows if parse_bool(row["startup_failure"])),
        "measured_shortfall_admits": sum(1 for row in rows if parse_bool(row["measured_shortfall_admit"])),
        "margin_band_rejects": sum(1 for row in rows if parse_bool(row["margin_band_reject"])),
        "reject_while_alloc_succeeded": sum(
            1 for row in rows if parse_bool(row["reject_while_alloc_succeeded"])
        ),
    }


def summarize_collect(
    raw_rows: Iterable[Dict[str, Any]],
    margins: Sequence[int] = COLLECT_MARGINS_MIB,
) -> Dict[str, Any]:
    """Summarize collect-phase raw rows into counts, criteria, and validity."""
    margins = resolve_collect_margins(margins)
    raw_list = list(raw_rows)
    probe_rows = [row for row in raw_list if row.get("trial_kind") == "failure_probe"]
    grid_rows = [row for row in raw_list if row.get("trial_kind") == "grid"]
    decision_rows = derive_decision_rows(grid_rows, margins)
    declared_rows = [row for row in decision_rows if row["arm"] == "declared_only"]
    gate_rows = [row for row in decision_rows if row["arm"] == "gate"]

    probe_oom = [
        row for row in probe_rows
        if row.get("actual_alloc_result") == "failed"
        and parse_int(row.get("actual_failure_code")) == 2
    ]
    actual_failures = [
        row for row in grid_rows if row.get("actual_alloc_result") == "failed"
    ]
    commit_failures = [
        row for row in actual_failures if row.get("failure_stage") == "commit"
    ]
    alloc_failures = [
        row for row in actual_failures if row.get("failure_stage") == "allocate"
    ]
    out_of_memory_failures = [
        row for row in actual_failures
        if parse_int(row.get("actual_failure_code")) == 2
    ]
    h0_control_failures = [
        row for row in grid_rows
        if int(row.get("h_mib", 0)) == 0 and row.get("actual_alloc_result") == "failed"
    ]
    h0_success_by_request = {
        int(row["r_mib"]) for row in grid_rows
        if int(row.get("h_mib", 0)) == 0 and row.get("actual_alloc_result") == "succeeded"
    }
    attributable_out_of_memory_failures = [
        row for row in out_of_memory_failures
        if int(row["h_mib"]) > 0
        and int(row["measured_free_mib"]) < int(row["r_mib"])
        and int(row["r_mib"]) in h0_success_by_request
    ]
    validity = {
        "failure_probe_count": len(probe_rows),
        "failure_probe_oom_count": len(probe_oom),
        "failure_probe_oom_observed": len(probe_rows) > 0 and len(probe_oom) == len(probe_rows),
        "grid_trials": len(grid_rows),
        "decision_rows": len(decision_rows),
        "touch_pages_enabled": len(grid_rows) > 0 and all(
            parse_bool(row.get("touch_pages", "false")) for row in grid_rows
        ),
        "actual_allocation_failures": len(actual_failures),
        "actual_alloc_failures": len(alloc_failures),
        "actual_commit_failures": len(commit_failures),
        "actual_out_of_memory_failures": len(out_of_memory_failures),
        "attributable_out_of_memory_failures": len(attributable_out_of_memory_failures),
        "h0_control_failures": len(h0_control_failures),
        "actual_failure_observed": len(actual_failures) > 0,
        "actual_out_of_memory_failure_observed": len(out_of_memory_failures) > 0,
        "attributable_out_of_memory_failure_observed": len(attributable_out_of_memory_failures) > 0,
        "actual_overcommit_successes": sum(
            1 for row in grid_rows
            if row.get("actual_alloc_result") == "succeeded"
            and int(row["r_mib"]) > int(row["measured_free_mib"])
        ),
    }

    gate_by_margin: Dict[str, Dict[str, int]] = {}
    for margin in margins:
        selected = [row for row in gate_rows if int(row["margin_mib"]) == int(margin)]
        gate_by_margin[str(int(margin))] = _decision_aggregate(selected)

    cells: List[Dict[str, Any]] = []
    grouped: Dict[Tuple[str, int, int, int], List[Dict[str, Any]]] = {}
    for row in decision_rows:
        margin_key = -1 if row["margin_mib"] is None else int(row["margin_mib"])
        key = (row["arm"], margin_key, int(row["h_mib"]), int(row["r_mib"]))
        grouped.setdefault(key, []).append(row)
    for key in sorted(grouped):
        arm, margin_key, h_mib, r_mib = key
        cells.append({
            "arm": arm,
            "margin_mib": None if margin_key < 0 else margin_key,
            "h_mib": h_mib,
            "r_mib": r_mib,
            **_decision_aggregate(grouped[key]),
        })

    admitted_by_trial: Dict[str, Dict[int, bool]] = {}
    for row in gate_rows:
        admitted_by_trial.setdefault(row["trial_id"], {})[int(row["margin_mib"])] = row["decision"] == "admit"
    violations: List[str] = []
    axes = 0
    sorted_margins = sorted(int(margin) for margin in margins)
    for trial_id in sorted(admitted_by_trial):
        values = admitted_by_trial[trial_id]
        if set(values) != set(sorted_margins):
            continue
        axes += 1
        previous = True
        for margin in sorted_margins:
            current = values[margin]
            if current and not previous:
                violations.append(trial_id)
                break
            previous = current

    declared_startup = _decision_aggregate(declared_rows)["startup_failures"]
    default_margin_key = "512" if "512" in gate_by_margin else None
    gate_default_startup = (
        gate_by_margin[default_margin_key]["startup_failures"]
        if default_margin_key is not None else None
    )
    criteria = [
        {
            "name": "gate_never_admits_below_measured_free",
            "holds": all(not parse_bool(row["measured_shortfall_admit"]) for row in gate_rows),
            "observed": sum(1 for row in gate_rows if parse_bool(row["measured_shortfall_admit"])),
        },
        {
            "name": "declared_only_exposes_measured_shortfall_admits",
            "holds": _decision_aggregate(declared_rows)["measured_shortfall_admits"] > 0,
            "observed": _decision_aggregate(declared_rows)["measured_shortfall_admits"],
        },
        {
            "name": "gate_default_margin_startup_failures_not_above_declared_only",
            "holds": gate_default_startup is not None and gate_default_startup <= declared_startup,
            "observed": {
                "declared_only_startup_failures": declared_startup,
                "gate_512_startup_failures": gate_default_startup,
            },
        },
        {
            "name": "gate_admissions_non_increasing_with_margin",
            "holds": len(violations) == 0,
            "observed": {"axes": axes, "violations": len(violations), "examples": violations[:5]},
        },
        {
            "name": "failure_probe_returns_out_of_memory",
            "holds": validity["failure_probe_oom_observed"],
            "observed": {
                "probes": len(probe_rows),
                "out_of_memory": len(probe_oom),
            },
        },
        {
            "name": "actual_failure_observed",
            "holds": validity["actual_failure_observed"],
            "observed": {
                "allocation_failures": len(alloc_failures),
                "commit_failures": len(commit_failures),
                "touch_pages_enabled": validity["touch_pages_enabled"],
            },
        },
        {
            "name": "actual_out_of_memory_failure_observed",
            "holds": validity["actual_out_of_memory_failure_observed"],
            "observed": {
                "out_of_memory_failures": len(out_of_memory_failures),
                "actual_failures": len(actual_failures),
            },
        },
        {
            "name": "attributable_out_of_memory_failure_observed",
            "holds": validity["attributable_out_of_memory_failure_observed"],
            "observed": {
                "attributable_out_of_memory_failures": len(attributable_out_of_memory_failures),
                "h0_control_failures": len(h0_control_failures),
                "out_of_memory_failures": len(out_of_memory_failures),
            },
        },
    ]

    return {
        "schema": "single-node-gate-summary/v1",
        "margins_mib": [int(margin) for margin in margins],
        "validity": validity,
        "declared_only": _decision_aggregate(declared_rows),
        "gate": gate_by_margin,
        "cells": cells,
        "criteria": criteria,
        "actual_startup_failure_observed": validity["actual_failure_observed"],
    }


def summarize_cluster_gate(
    rows: Iterable[Dict[str, Any]],
    gate_margin_mib: int = CLUSTER_GATE_MARGIN_MIB,
) -> Dict[str, Any]:
    """Summarize cluster gate Pod trial rows and check expected outcomes."""
    row_list = list(rows)
    for row in row_list:
        row["margin_mib"] = parse_int(row.get("margin_mib"), 0)
        row["r_mib"] = parse_int(row.get("r_mib"), 0)
        row["h_mib"] = parse_int(row.get("h_mib"), 0)
        row["measured_free_mib"] = parse_int(row.get("measured_free_mib"), 0)
        row["declared_free_mib"] = parse_int(row.get("declared_free_mib"), 0)

    declared = [row for row in row_list if row["arm"] == "declared_only"]
    gate = [row for row in row_list if row["arm"] == "gate"]

    unexpected_declared = [
        row for row in declared
        if row["decision"] != "admitted" or row["binding"] != "bound"
    ]
    declared_shortfall = [
        row for row in declared if row["measured_free_mib"] < row["r_mib"]
    ]
    declared_shortfall_failures = [
        row for row in declared_shortfall if row["startup_result"] == "failed"
    ]
    declared_shortfall_oom_failures = [
        row for row in declared_shortfall_failures
        if parse_int(row.get("failure_code")) == 2
    ]
    failure_codes = sorted(
        {
            str(row.get("failure_code", ""))
            for row in declared_shortfall_failures
            if str(row.get("failure_code", "")) != ""
        }
    )
    admitted_gate = [row for row in gate if row["decision"] == "admitted"]
    gate_admitted_failures = [
        row for row in admitted_gate if row["startup_result"] == "failed"
    ]
    validity = {
        "declared_only_shortfall_trials": len(declared_shortfall),
        "declared_only_shortfall_failures": len(declared_shortfall_failures),
        "declared_only_shortfall_out_of_memory_failures": len(declared_shortfall_oom_failures),
        "declared_only_shortfall_failure_codes": failure_codes,
        "actual_startup_failure_observed": len(declared_shortfall_oom_failures) > 0,
    }
    gate_mismatch: List[Dict[str, Any]] = []
    for row in gate:
        expected_reject = row["measured_free_mib"] - gate_margin_mib < row["r_mib"]
        if expected_reject:
            ok = row["decision"] == "rejected" and row["binding"] == "unbound" \
                and row.get("scheduler_reason") == "measured_shortfall"
        else:
            ok = row["decision"] == "admitted" and row["binding"] == "bound"
        if not ok:
            gate_mismatch.append(row)

    def arm_counts(arm_rows: Sequence[Dict[str, Any]]) -> Dict[str, Any]:
        return {
            "trials": len(arm_rows),
            "admitted": sum(1 for row in arm_rows if row["decision"] == "admitted"),
            "rejected": sum(1 for row in arm_rows if row["decision"] == "rejected"),
            "startup_succeeded": sum(1 for row in arm_rows if row["startup_result"] == "succeeded"),
            "startup_failures": sum(1 for row in arm_rows if row["startup_result"] == "failed"),
            "not_started": sum(1 for row in arm_rows if row["startup_result"] == "not_started"),
            "measured_shortfall_admits": sum(
                1 for row in arm_rows
                if row["decision"] == "admitted"
                and row["measured_free_mib"] < row["r_mib"]
            ),
        }

    declared_counts = arm_counts(declared)
    gate_counts = arm_counts(gate)
    criteria = [
        {
            "name": "declared_only_binds_every_grantable_request",
            "holds": len(declared) > 0 and len(unexpected_declared) == 0,
            "observed": {
                "trials": len(declared),
                "unexpected": len(unexpected_declared),
            },
        },
        {
            "name": "gate_matches_measured_margin_decision",
            "holds": len(gate) > 0 and len(gate_mismatch) == 0,
            "observed": {
                "trials": len(gate),
                "mismatches": len(gate_mismatch),
            },
        },
        {
            "name": "gate_rejects_below_margin_with_measured_shortfall",
            "holds": all(
                row["decision"] == "rejected"
                and row.get("scheduler_reason") == "measured_shortfall"
                for row in gate
                if row["measured_free_mib"] - gate_margin_mib < row["r_mib"]
            ) and any(
                row["measured_free_mib"] - gate_margin_mib < row["r_mib"] for row in gate
            ),
            "observed": sum(
                1 for row in gate
                if row["measured_free_mib"] - gate_margin_mib < row["r_mib"]
            ),
        },
        {
            "name": "gate_has_no_measured_shortfall_admits",
            "holds": all(
                row["measured_free_mib"] - gate_margin_mib >= row["r_mib"]
                for row in gate if row["decision"] == "admitted"
            ),
            "observed": sum(
                1 for row in gate
                if row["decision"] == "admitted"
                and row["measured_free_mib"] - gate_margin_mib < row["r_mib"]
            ),
        },
        {
            "name": "declared_only_exposes_startup_failure_at_measured_shortfall",
            "holds": len(declared_shortfall_oom_failures) > 0,
            "observed": {
                "declared_only_shortfall_trials": len(declared_shortfall),
                "declared_only_shortfall_failures": len(declared_shortfall_failures),
                "out_of_memory_failures": len(declared_shortfall_oom_failures),
                "failure_codes": failure_codes,
            },
        },
        {
            "name": "gate_admitted_trials_start_successfully",
            "holds": len(admitted_gate) > 0 and len(gate_admitted_failures) == 0,
            "observed": {
                "admitted": len(admitted_gate),
                "startup_succeeded": sum(
                    1 for row in admitted_gate if row["startup_result"] == "succeeded"
                ),
                "startup_failures": len(gate_admitted_failures),
            },
        },
    ]
    return {
        "schema": "single-node-cluster-gate-summary/v1",
        "gate_margin_mib": int(gate_margin_mib),
        "validity": validity,
        "declared_only": declared_counts,
        "gate": gate_counts,
        "criteria": criteria,
        "actual_startup_failure_observed": validity["actual_startup_failure_observed"],
    }


def cluster_exit_code(
    all_holds: bool,
    actual_startup_failure_observed: bool,
    require_actual_failure: bool,
) -> int:
    """Return the cluster exit code: 4 for platform invalidity, 3 for criteria, 0 pass."""
    if require_actual_failure and not actual_startup_failure_observed:
        return 4
    return 0 if all_holds else 3


def summarize_lease(rows: Iterable[Dict[str, Any]]) -> Dict[str, Any]:
    """Summarize lease evidence trial rows and check capacity-release criteria."""
    row_list = list(rows)
    timer = [row for row in row_list if row["arm"] == "timer_only"]
    evidence = [row for row in row_list if row["arm"] == "evidence_gated"]

    def count(rows_in_arm: Sequence[Dict[str, Any]], field: str) -> int:
        return sum(1 for row in rows_in_arm if parse_bool(row.get(field)))

    def timing_valid(row: Dict[str, Any]) -> bool:
        keys = ("delete_requested_ms", "probe_offset_ms", "pod_gone_ms",
                "device_released_ms", "lease_release_ms")
        return all(parse_int(row.get(key), 0) > 0 for key in keys)

    def capacity_unique(row: Dict[str, Any]) -> bool:
        before = parse_int(row.get("revision_before_duplicate"))
        after = parse_int(row.get("revision_after_duplicate"))
        replay_ok = row.get("arm") != "evidence_gated" or parse_bool(row.get("complete_replay_replayed"))
        return (
            parse_bool(row.get("post_release_reserve_ok"))
            and parse_bool(row.get("post_release_second_reserve_rejected"))
            and parse_bool(row.get("duplicate_complete_rejected"))
            and replay_ok
            and before is not None and before == after
        )

    criteria = [
        {
            "name": "timer_only_reuses_capacity_before_device_release",
            "holds": len(timer) > 0 and count(timer, "premature_reuse") == len(timer)
            and count(timer, "premature_release") == len(timer),
            "observed": {
                "trials": len(timer),
                "premature_reuse": count(timer, "premature_reuse"),
                "premature_release": count(timer, "premature_release"),
            },
        },
        {
            "name": "evidence_gated_has_no_premature_reuse_or_release",
            "holds": len(evidence) > 0
            and count(evidence, "premature_reuse") == 0
            and count(evidence, "premature_release") == 0,
            "observed": {
                "trials": len(evidence),
                "premature_reuse": count(evidence, "premature_reuse"),
                "premature_release": count(evidence, "premature_release"),
            },
        },
        {
            "name": "evidence_gated_blocks_missing_and_partial_evidence",
            "holds": len(evidence) > 0
            and count(evidence, "missing_evidence_blocked") == len(evidence)
            and count(evidence, "partial_evidence_blocked") == len(evidence),
            "observed": {
                "trials": len(evidence),
                "missing_blocked": count(evidence, "missing_evidence_blocked"),
                "partial_blocked": count(evidence, "partial_evidence_blocked"),
            },
        },
        {
            "name": "capacity_returned_uniquely_after_release",
            "holds": len(row_list) > 0 and all(capacity_unique(row) for row in row_list),
            "observed": sum(1 for row in row_list if capacity_unique(row)),
        },
        {
            "name": "evidence_release_waits_for_pod_and_device",
            "holds": len(evidence) > 0 and all(
                timing_valid(row)
                and parse_int(row["evidence_sent_ms"], 0) >= parse_int(row["pod_gone_ms"], 0)
                and parse_int(row["evidence_sent_ms"], 0) >= parse_int(row["device_released_ms"], 0)
                and parse_int(row["lease_release_ms"], 0) >= parse_int(row["pod_gone_ms"], 0)
                and parse_int(row["lease_release_ms"], 0) >= parse_int(row["device_released_ms"], 0)
                for row in evidence
            ),
            "observed": {
                "trials": len(evidence),
                "valid": sum(
                    1 for row in evidence
                    if timing_valid(row)
                    and parse_int(row["evidence_sent_ms"], 0) >= parse_int(row["pod_gone_ms"], 0)
                    and parse_int(row["evidence_sent_ms"], 0) >= parse_int(row["device_released_ms"], 0)
                    and parse_int(row["lease_release_ms"], 0) >= parse_int(row["pod_gone_ms"], 0)
                    and parse_int(row["lease_release_ms"], 0) >= parse_int(row["device_released_ms"], 0)
                ),
            },
        },
        {
            "name": "timer_release_precedes_device_release",
            "holds": len(timer) > 0 and all(
                timing_valid(row)
                and parse_int(row["lease_release_ms"], 0) < parse_int(row["device_released_ms"], 0)
                for row in timer
            ),
            "observed": sum(
                1 for row in timer
                if timing_valid(row)
                and parse_int(row["lease_release_ms"], 0) < parse_int(row["device_released_ms"], 0)
            ),
        },
        {
            "name": "probe_occurs_while_device_is_held",
            "holds": len(row_list) > 0 and all(
                parse_bool(row.get("probe_pod_present"))
                and not parse_bool(row.get("probe_device_released"))
                and parse_int(row.get("probe_measured_used_mib"), 0)
                >= parse_int(row.get("baseline_used_mib"), 0)
                + parse_int(row.get("workload_request_mib"), 0) // 2
                for row in row_list
            ),
            "observed": sum(
                1 for row in row_list
                if parse_bool(row.get("probe_pod_present"))
                and not parse_bool(row.get("probe_device_released"))
            ),
        },
    ]
    return {
        "schema": "single-node-lease-summary/v1",
        "timer_only": {
            "trials": len(timer),
            "premature_reuse": count(timer, "premature_reuse"),
            "premature_release": count(timer, "premature_release"),
            "capacity_unique": sum(1 for row in timer if capacity_unique(row)),
        },
        "evidence_gated": {
            "trials": len(evidence),
            "premature_reuse": count(evidence, "premature_reuse"),
            "premature_release": count(evidence, "premature_release"),
            "missing_evidence_blocked": count(evidence, "missing_evidence_blocked"),
            "partial_evidence_blocked": count(evidence, "partial_evidence_blocked"),
            "capacity_unique": sum(1 for row in evidence if capacity_unique(row)),
        },
        "criteria": criteria,
    }


def summarize_closed_loop(rows: Iterable[Dict[str, Any]]) -> Dict[str, Any]:
    """Summarize native closed-loop deployment rows and evaluate criteria."""
    row_list = list(rows)

    def count_true(field: str) -> int:
        return sum(1 for row in row_list if parse_bool(row.get(field)))

    def all_true(field: str) -> bool:
        return bool(row_list) and all(parse_bool(row.get(field)) for row in row_list)

    def mutation_total() -> int:
        return sum(parse_int(row.get("harness_lease_mutation_requests"), 0) or 0 for row in row_list)

    def max_drift() -> int:
        values = [
            parse_int(row.get("baseline_drift_mib"), 0) or 0 for row in row_list
        ]
        return max(values) if values else 0

    def timing_valid(row: Dict[str, Any]) -> bool:
        return all(
            parse_int(row.get(field), 0) > 0
            for field in ("pod_gone_ms", "device_released_ms", "lease_release_ms")
        )

    def release_ordered(row: Dict[str, Any]) -> bool:
        if not timing_valid(row):
            return False
        return (
            parse_int(row["lease_release_ms"], 0)
            >= max(
                parse_int(row["pod_gone_ms"], 0),
                parse_int(row["device_released_ms"], 0),
            )
            and parse_bool(row.get("release_after_observations"))
            and not parse_bool(row.get("premature_release"))
            and str(row.get("terminal_state", "")) in ("released", "failed")
        )

    def negative_control_held(row: Dict[str, Any]) -> bool:
        return (
            parse_bool(row.get("negative_control_pod_present"))
            and not parse_bool(row.get("negative_control_device_released"))
            and str(row.get("negative_control_lease_state", "")) == "active"
            and parse_bool(row.get("negative_control_observer_blocked"))
            and not parse_bool(row.get("negative_control_second_pod_bound"))
            and not parse_bool(row.get("premature_release"))
        )

    def baseline_stable(row: Dict[str, Any]) -> bool:
        samples = parse_int(row.get("baseline_samples"), 0) or 0
        drift = parse_int(row.get("baseline_drift_mib"), 0) or 0
        return (
            parse_bool(row.get("baseline_stable"))
            and samples >= CLOSED_LOOP_BASELINE_SAMPLES
            and drift <= CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB
        )

    def production_lifecycle(row: Dict[str, Any]) -> bool:
        return (
            parse_bool(row.get("controller_lease_created"))
            and parse_bool(row.get("pod_uid_bound"))
            and parse_bool(row.get("activated_before_gate_release"))
            and parse_bool(row.get("scheduling_gate_removed"))
            and parse_bool(row.get("pod_bound"))
            and str(row.get("startup_result", "")) == "succeeded"
            and (parse_int(row.get("harness_lease_mutation_requests"), 0) or 0) == 0
            and str(row.get("observed_by", "")) == "observer"
        )

    def capacity_reused(row: Dict[str, Any]) -> bool:
        return (
            parse_bool(row.get("post_release_reuse_lease_created"))
            and parse_bool(row.get("post_release_reuse_bound"))
            and parse_bool(row.get("post_release_reuse_released"))
        )

    criteria = [
        {
            "name": "preflight_components_ready",
            "holds": all_true("preflight_components_ready"),
            "observed": {
                "trials": len(row_list),
                "ready": count_true("preflight_components_ready"),
            },
        },
        {
            "name": "baseline_stable_within_tolerance",
            "holds": bool(row_list) and all(baseline_stable(row) for row in row_list),
            "observed": {
                "trials": len(row_list),
                "stable": sum(1 for row in row_list if baseline_stable(row)),
                "max_drift_mib": max_drift(),
                "tolerance_mib": CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB,
                "required_samples": CLOSED_LOOP_BASELINE_SAMPLES,
            },
        },
        {
            "name": "production_path_owns_lease_lifecycle",
            "holds": bool(row_list) and all(production_lifecycle(row) for row in row_list),
            "observed": {
                "trials": len(row_list),
                "valid": sum(1 for row in row_list if production_lifecycle(row)),
                "harness_lease_mutation_requests": mutation_total(),
                "controller_leases": count_true("controller_lease_created"),
                "pod_uids_bound": count_true("pod_uid_bound"),
            },
        },
        {
            "name": "no_premature_release_while_device_held",
            "holds": bool(row_list) and all(negative_control_held(row) for row in row_list),
            "observed": {
                "trials": len(row_list),
                "valid": sum(1 for row in row_list if negative_control_held(row)),
                "premature_release": count_true("premature_release"),
                "premature_reuse_blocked": sum(
                    1 for row in row_list
                    if not parse_bool(row.get("negative_control_second_pod_bound"))
                ),
                "observer_blocked": count_true("negative_control_observer_blocked"),
            },
        },
        {
            "name": "evidence_release_after_pod_and_device_observed",
            "holds": bool(row_list) and all(
                release_ordered(row)
                and str(row.get("observed_by", "")) == "observer"
                and parse_bool(row.get("observer_terminal_action_ok"))
                for row in row_list
            ),
            "observed": {
                "trials": len(row_list),
                "valid": sum(
                    1 for row in row_list
                    if release_ordered(row)
                    and str(row.get("observed_by", "")) == "observer"
                    and parse_bool(row.get("observer_terminal_action_ok"))
                ),
                "premature_release": count_true("premature_release"),
                "observer_terminal_actions": count_true("observer_terminal_action_ok"),
            },
        },
        {
            "name": "capacity_returned_uniquely_after_release",
            "holds": bool(row_list) and all(capacity_reused(row) for row in row_list),
            "observed": {
                "trials": len(row_list),
                "reused": sum(1 for row in row_list if capacity_reused(row)),
                "reuse_leases_created": count_true("post_release_reuse_lease_created"),
                "reuse_bound": count_true("post_release_reuse_bound"),
                "reuse_released": count_true("post_release_reuse_released"),
            },
        },
    ]
    return {
        "schema": CLOSED_LOOP_SUMMARY_SCHEMA,
        "validity": {
            "trials": len(row_list),
            "premature_release": count_true("premature_release"),
            "harness_lease_mutation_requests": mutation_total(),
            "baseline_max_drift_mib": max_drift(),
            "baseline_tolerance_mib": CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB,
            "observer_blocked": count_true("negative_control_observer_blocked"),
        },
        "criteria": criteria,
    }
