#!/usr/bin/env python3
"""Render LaTeX tables, text, and pgfplots data from single-node evidence.

Reads ``raw_measurements.csv``, ``decisions.csv``, ``summary.json``, and
``metadata.json`` from a collect run directory, recomputes decisions, cells,
and summaries from raw rows, and writes deterministic LaTeX fragments and
pgfplots data under ``paper/generated``. Native Linux collect runs, cluster
gate summaries, and lease trial summaries are validated and rendered with
fail-closed rules. With ``--check`` it compares the expected files with the
files on disk and exits nonzero when any file is missing or has drifted.
"""

from __future__ import annotations

import argparse
import csv
import hashlib
import json
import re
import sys
from collections import Counter
from pathlib import Path, PurePosixPath
from typing import Any, Dict, Iterable, List, Mapping, Optional, Sequence, Tuple

import single_node as protocol


DEFAULT_RESULTS_DIR = Path(
    "experiments/single-node/results/collect-2026-12-28"
)
DEFAULT_TOUCH_PROBE_DIRS = (
    Path("experiments/single-node/results/wddm-touch-probe-2026-12-28"),
    Path("experiments/single-node/results/wsl-touch-probe-2026-12-28"),
)
DEFAULT_PAPER = Path("paper/main.tex")
DEFAULT_OUTPUT_DIR = Path("paper/generated")
DEFAULT_MARGIN_MIB = 512

NUMBERS_FILE = "single_node_collect_numbers.tex"
STATEMENT_FILE = "single_node_collect_statement.tex"
MARGIN_TABLE_FILE = "single_node_collect_margin_table.tex"
OUTCOME_TABLE_FILE = "single_node_collect_outcome_table.tex"
PLOT_FILE = "single_node_collect_margin_plot.tex"
PLOT_DATA_FILE = "single_node_collect_margin.dat"

PLATFORM_NUMBERS_FILE = "single_node_platform_validity_numbers.tex"
PLATFORM_STATEMENT_FILE = "single_node_platform_validity_statement.tex"
PLATFORM_TABLE_FILE = "single_node_platform_validity_table.tex"

NEGATIVE_NUMBERS_FILE = "single_node_negative_metrics_numbers.tex"
NEGATIVE_STATEMENT_FILE = "single_node_negative_metrics_statement.tex"
NEGATIVE_TABLE_FILE = "single_node_negative_metrics_table.tex"
NEGATIVE_PLOT_FILE = "single_node_negative_metrics_plot.tex"
NEGATIVE_PLOT_DATA_FILE = "single_node_negative_metrics_plot.dat"

NATIVE_COLLECT_NUMBERS_FILE = "single_node_native_collect_numbers.tex"
NATIVE_COLLECT_STATEMENT_FILE = "single_node_native_collect_statement.tex"
NATIVE_COLLECT_TABLE_FILE = "single_node_native_collect_table.tex"

CLUSTER_GATE_NUMBERS_FILE = "single_node_cluster_gate_numbers.tex"
CLUSTER_GATE_STATEMENT_FILE = "single_node_cluster_gate_statement.tex"
CLUSTER_GATE_TABLE_FILE = "single_node_cluster_gate_table.tex"

LEASE_NUMBERS_FILE = "single_node_lease_numbers.tex"
LEASE_STATEMENT_FILE = "single_node_lease_statement.tex"
LEASE_TABLE_FILE = "single_node_lease_table.tex"

LEGACY_GENERATED_FILES = (
    NUMBERS_FILE,
    STATEMENT_FILE,
    MARGIN_TABLE_FILE,
    OUTCOME_TABLE_FILE,
    PLOT_FILE,
    PLOT_DATA_FILE,
    PLATFORM_NUMBERS_FILE,
    PLATFORM_STATEMENT_FILE,
    PLATFORM_TABLE_FILE,
)

NEGATIVE_GENERATED_FILES = (
    NEGATIVE_NUMBERS_FILE,
    NEGATIVE_STATEMENT_FILE,
    NEGATIVE_TABLE_FILE,
    NEGATIVE_PLOT_FILE,
    NEGATIVE_PLOT_DATA_FILE,
)

DEFAULT_GENERATED_FILES = LEGACY_GENERATED_FILES + NEGATIVE_GENERATED_FILES
GENERATED_FILES = DEFAULT_GENERATED_FILES

PAPER_INTEGRATED_TEX_FILES = tuple(
    filename for filename in LEGACY_GENERATED_FILES if filename.endswith(".tex")
)

PLATFORM_LABEL_ORDER = ("Windows/WDDM", "WSL2")

LEGACY_RESULT_DIRECTORY_NAMES = frozenset(
    {
        "collect-2026-12-28",
        "wddm-touch-probe-2026-12-28",
        "wsl-touch-probe-2026-12-28",
    }
)

KNOWN_TOUCH_PROBE_ERRATUM = {
    "expected_decision_rows": 2,
    "metadata_margins_mib": [512],
    "summary_margins_mib": [0, 256, 512, 1024, 2048],
    "decision_rows": 6,
    "grid_trials": 1,
    "failure_probes": 2,
}
KNOWN_TOUCH_PROBE_ERRATUM_MARKER = (
    "known_touch_probe_metadata_decision_rows_and_margins"
)

PROVENANCE_FIELDS = ("git_commit", "tracked_tree", "scripts")
TRACKED_TREE_VALUES = frozenset({"clean", "dirty"})
PLATFORM_LIMITED_EVIDENCE_PREFIX = "platform-limited-"
LEASE_ONLY_MODE = "lease-only"
LEASE_ONLY_METADATA_SCHEMA = "single-node-lease-only-metadata/v1"
GIT_COMMIT_PATTERN = re.compile(r"^[0-9a-fA-F]{7,64}$")
SHA256_PATTERN = re.compile(r"^[0-9a-f]{64}$")

RAW_REQUIRED_COLUMNS = (
    "trial_id",
    "trial_kind",
    "repeat",
    "order",
    "h_mib",
    "r_mib",
    "total_mib",
    "baseline_used_mib",
    "measured_free_mib",
    "cu_free_mib",
    "actual_alloc_result",
    "actual_failure_code",
)

RAW_VERSION_TWO_COLUMNS = (
    "touch_pages",
    "failure_stage",
    "committed_mib",
)

DECISION_COLUMNS = (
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

AGGREGATE_KEYS = (
    "trials",
    "admitted",
    "rejected",
    "startup_failures",
    "measured_shortfall_admits",
    "margin_band_rejects",
    "reject_while_alloc_succeeded",
)

CLUSTER_GATE_COLUMNS = (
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

LEASE_COLUMNS = (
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
)


class RenderError(RuntimeError):
    """An input, consistency, or integration check failed."""


def parse_bool(value: Any) -> bool:
    if isinstance(value, bool):
        return value
    return str(value).strip().lower() in ("1", "true", "yes")


def load_json(path: Path) -> Dict[str, Any]:
    try:
        with path.open("r", encoding="utf-8") as handle:
            value = json.load(handle)
    except FileNotFoundError as error:
        raise RenderError("missing input file: %s" % path) from error
    except json.JSONDecodeError as error:
        raise RenderError("invalid JSON in %s: %s" % (path, error)) from error
    if not isinstance(value, dict):
        raise RenderError("expected a JSON object in %s" % path)
    return value


def load_csv_rows(
    path: Path,
    required_columns: Sequence[str],
    label: str,
) -> List[Dict[str, str]]:
    try:
        with path.open("r", encoding="utf-8", newline="") as handle:
            reader = csv.DictReader(handle)
            if reader.fieldnames is None:
                raise RenderError("missing CSV header in %s" % path)
            missing = [
                name for name in required_columns if name not in reader.fieldnames
            ]
            if missing:
                raise RenderError(
                    "missing %s columns in %s: %s"
                    % (label, path, ", ".join(missing))
                )
            return list(reader)
    except FileNotFoundError as error:
        raise RenderError("missing input file: %s" % path) from error


def load_decisions(path: Path) -> List[Dict[str, str]]:
    return load_csv_rows(path, DECISION_COLUMNS, "decision CSV")


def load_raw_measurements(
    path: Path,
    require_version_two: bool = False,
) -> List[Dict[str, str]]:
    required = list(RAW_REQUIRED_COLUMNS)
    if require_version_two:
        required.extend(RAW_VERSION_TWO_COLUMNS)
    return load_csv_rows(path, required, "raw measurement CSV")


def load_cluster_gate_trials(path: Path) -> List[Dict[str, str]]:
    return load_csv_rows(path, CLUSTER_GATE_COLUMNS, "cluster gate CSV")


def load_lease_trials(path: Path) -> List[Dict[str, str]]:
    return load_csv_rows(path, LEASE_COLUMNS, "lease trial CSV")


def aggregate(rows: Sequence[Mapping[str, str]]) -> Dict[str, int]:
    return {
        "trials": len(rows),
        "admitted": sum(1 for row in rows if row["decision"] == "admit"),
        "rejected": sum(1 for row in rows if row["decision"] == "reject"),
        "startup_failures": sum(1 for row in rows if parse_bool(row["startup_failure"])),
        "measured_shortfall_admits": sum(
            1 for row in rows if parse_bool(row["measured_shortfall_admit"])
        ),
        "margin_band_rejects": sum(
            1 for row in rows if parse_bool(row["margin_band_reject"])
        ),
        "reject_while_alloc_succeeded": sum(
            1 for row in rows if parse_bool(row["reject_while_alloc_succeeded"])
        ),
    }


def require(condition: bool, message: str) -> None:
    if not condition:
        raise RenderError(message)


def is_legacy_metadata_shape(metadata: Mapping[str, Any]) -> bool:
    """Frozen V1/V2 collect metadata predates platform_class and provenance."""
    return (
        metadata.get("schema") == "single-node-collect-metadata/v1"
        and metadata.get("kind") == "collect"
        and "platform_class" not in metadata
        and "kernel_release" not in metadata
    )


def validate_provenance(
    metadata: Mapping[str, Any],
    results_dir: Path,
) -> Dict[str, Any]:
    """Validate optional metadata.provenance for new runs.

    Frozen V1/V2 artifacts have no provenance; they are returned explicitly as
    legacy/unrecorded without inventing any commit, tree, or script hash.
    """
    if "provenance" not in metadata:
        if is_legacy_metadata_shape(metadata):
            return {"recorded": False, "legacy_unrecorded": True}
        raise RenderError(
            "metadata is missing provenance for new run: %s" % results_dir
        )
    provenance = metadata.get("provenance")
    require(
        isinstance(provenance, dict),
        "metadata provenance must be an object in %s" % results_dir,
    )
    require(
        set(provenance) == set(PROVENANCE_FIELDS),
        "metadata provenance fields in %s must be exactly %s"
        % (results_dir, ", ".join(PROVENANCE_FIELDS)),
    )
    git_commit = provenance.get("git_commit")
    require(
        isinstance(git_commit, str) and GIT_COMMIT_PATTERN.fullmatch(git_commit),
        "metadata provenance git_commit is not a commit hash in %s" % results_dir,
    )
    tracked_tree = provenance.get("tracked_tree")
    require(
        isinstance(tracked_tree, str) and tracked_tree in TRACKED_TREE_VALUES,
        "metadata provenance tracked_tree must be clean or dirty in %s"
        % results_dir,
    )
    scripts = provenance.get("scripts")
    require(
        isinstance(scripts, dict) and bool(scripts),
        "metadata provenance scripts must be a non-empty object in %s"
        % results_dir,
    )
    normalized_scripts: Dict[str, str] = {}
    for relative_path, digest in scripts.items():
        require(
            isinstance(relative_path, str)
            and bool(relative_path)
            and "\\" not in relative_path
            and not relative_path.startswith("/"),
            "metadata provenance script path is not relative in %s: %r"
            % (results_dir, relative_path),
        )
        pure_path = PurePosixPath(relative_path)
        require(
            not pure_path.is_absolute()
            and "." not in pure_path.parts
            and ".." not in pure_path.parts
            and bool(pure_path.parts),
            "metadata provenance script path is not normalized in %s: %r"
            % (results_dir, relative_path),
        )
        require(
            isinstance(digest, str) and SHA256_PATTERN.fullmatch(digest),
            "metadata provenance script hash is not a SHA-256 hex digest in %s: %s"
            % (results_dir, relative_path),
        )
        normalized_scripts[relative_path] = digest
    return {
        "recorded": True,
        "legacy_unrecorded": False,
        "git_commit": git_commit,
        "tracked_tree": tracked_tree,
        "scripts": normalized_scripts,
    }


def validate_claim_grade_metadata(
    metadata: Mapping[str, Any],
    provenance: Mapping[str, Any],
    expected_scope: str,
    label: str,
) -> None:
    """Require clean provenance, complete approval, and a separate reviewer handoff."""
    require(
        provenance.get("recorded") is True,
        "%s has no recorded provenance" % label,
    )
    require(
        provenance.get("tracked_tree") == "clean",
        "%s requires a clean tracked tree, found %r"
        % (label, provenance.get("tracked_tree")),
    )
    approval = metadata.get("approval")
    approval_error = protocol.native_approval_error(approval, expected_scope)
    require(
        not approval_error,
        "%s approval is incomplete: %s" % (label, approval_error),
    )
    reviewer_handoff = metadata.get("reviewer_handoff")
    handoff_error = protocol.reviewer_handoff_error(
        reviewer_handoff,
        approval.get("approved_by") if isinstance(approval, dict) else "",
    )
    require(
        not handoff_error,
        "%s reviewer handoff is incomplete: %s" % (label, handoff_error),
    )


def validate_platform_validity_flags(
    mapping: Mapping[str, Any],
    label: str,
) -> None:
    for key in (
        "platform_valid",
        "platform_validity",
        "canary_passed",
        "canary_valid",
        "require_actual_failure_satisfied",
    ):
        if key in mapping and not parse_bool(mapping[key]):
            raise RenderError("%s reports failed platform validity via %s" % (label, key))


def validate_active_evidence_scope(
    metadata: Mapping[str, Any],
    label: str,
) -> None:
    mode = str(metadata.get("mode", "") or "")
    require(
        mode in ("", "active"),
        "%s is not active evidence: mode %r cannot be rendered"
        % (label, mode),
    )
    if "claim_grade" in metadata:
        require(
            parse_bool(metadata.get("claim_grade")),
            "%s is not active evidence: claim_grade must be true" % label,
        )
    evidence_scope = str(metadata.get("evidence_scope", "") or "")
    require(
        not evidence_scope.startswith(PLATFORM_LIMITED_EVIDENCE_PREFIX),
        "%s is not active evidence: platform-limited scope %r cannot be rendered"
        % (label, evidence_scope),
    )


def verify_result_tree(
    results_root: Path,
    manifest_pins: Mapping[str, str],
) -> List[str]:
    """Verify registered result directories against pinned manifest digests.

    Every directory under ``results_root`` must be registered. Each registered
    directory's ``SHA256SUMS`` digest must equal its hard-coded pin, every file
    listed in the manifest must exist with the listed digest, and no extra
    files may exist in the directory.
    """
    require(
        isinstance(manifest_pins, Mapping) and bool(manifest_pins),
        "no result directory manifest pins are registered",
    )
    require(
        results_root.is_dir(),
        "missing results directory: %s" % results_root,
    )
    registered = set(manifest_pins)
    for entry in sorted(results_root.iterdir(), key=lambda item: item.name):
        if entry.is_dir():
            require(
                entry.name in registered,
                "unregistered result directory: %s" % entry,
            )
        else:
            raise RenderError("unexpected file in results root: %s" % entry)

    verified: List[str] = []
    for name in sorted(registered):
        directory = results_root / name
        require(
            directory.is_dir(),
            "registered result directory is missing: %s" % directory,
        )
        manifest = directory / "SHA256SUMS"
        require(
            manifest.is_file(),
            "missing SHA256SUMS in registered result directory: %s" % directory,
        )
        pin = manifest_pins[name]
        require(
            isinstance(pin, str) and SHA256_PATTERN.fullmatch(pin),
            "registered manifest pin is not a SHA-256 hex digest: %s" % name,
        )
        manifest_digest = hashlib.sha256(manifest.read_bytes()).hexdigest()
        require(
            manifest_digest == pin,
            "SHA256SUMS digest mismatch for %s: pinned %s, found %s"
            % (name, pin, manifest_digest),
        )
        listed: Dict[str, str] = {}
        for line_number, line in enumerate(
            manifest.read_text(encoding="utf-8").splitlines(), start=1
        ):
            if not line.strip():
                continue
            parts = line.split(None, 1)
            require(
                len(parts) == 2,
                "malformed SHA256SUMS line in %s:%d" % (manifest, line_number),
            )
            expected_digest = parts[0].strip()
            require(
                SHA256_PATTERN.fullmatch(expected_digest) is not None,
                "invalid SHA-256 digest in %s:%d" % (manifest, line_number),
            )
            relative_name = parts[1].strip()
            if relative_name.startswith("*"):
                relative_name = relative_name[1:]
            require(
                bool(relative_name)
                and relative_name != "SHA256SUMS"
                and "\\" not in relative_name,
                "invalid file name in %s:%d" % (manifest, line_number),
            )
            pure_path = PurePosixPath(relative_name)
            require(
                not pure_path.is_absolute()
                and "." not in pure_path.parts
                and ".." not in pure_path.parts
                and bool(pure_path.parts),
                "unsafe file name in %s:%d" % (manifest, line_number),
            )
            canonical = pure_path.as_posix()
            require(
                canonical not in listed,
                "duplicate SHA256SUMS entry in %s: %s" % (manifest, canonical),
            )
            target = directory.joinpath(*pure_path.parts)
            require(
                target.is_file(),
                "missing file listed in %s: %s" % (manifest, canonical),
            )
            actual_digest = hashlib.sha256(target.read_bytes()).hexdigest()
            require(
                actual_digest == expected_digest,
                "hash mismatch for %s" % target,
            )
            listed[canonical] = expected_digest
        actual_files = {
            path.relative_to(directory).as_posix()
            for path in directory.rglob("*")
            if path.is_file()
        }
        actual_files.discard("SHA256SUMS")
        extra = sorted(actual_files - set(listed))
        require(
            not extra,
            "extra files in %s not listed in SHA256SUMS: %s"
            % (directory, ", ".join(extra)),
        )
        missing = sorted(set(listed) - actual_files)
        require(
            not missing,
            "files listed in SHA256SUMS are missing from %s: %s"
            % (directory, ", ".join(missing)),
        )
        verified.append(name)
    return verified


def verify_platform_limited_archive(
    platform_root: Path,
    archive_pins: Mapping[str, Mapping[str, str]],
) -> List[str]:
    """Verify frozen platform-limited archives against external pins.

    The archive's own SHA256SUMS is not trusted alone: SHA256SUMS and
    manifest.json are pinned externally by the caller, every listed file must
    match its digest, the directory file set must equal the expected files,
    and the manifest must keep its non-claim-grade scope.
    """
    require(
        isinstance(archive_pins, Mapping) and bool(archive_pins),
        "no platform-limited archive pins are registered",
    )
    require(
        platform_root.is_dir(),
        "missing platform-limited directory: %s" % platform_root,
    )
    verified: List[str] = []
    for name in sorted(archive_pins):
        pins = archive_pins[name]
        require(
            isinstance(pins, Mapping),
            "platform-limited pin entry is not an object: %s" % name,
        )
        require(
            {"SHA256SUMS", "manifest.json"} <= set(pins),
            "platform-limited pin for %s must pin SHA256SUMS and manifest.json"
            % name,
        )
        archive = platform_root / name
        require(
            archive.is_dir(),
            "platform-limited archive is missing: %s" % archive,
        )
        for filename in sorted(pins):
            require(
                filename in ("SHA256SUMS", "manifest.json"),
                "unsupported platform-limited pin target %r for %s"
                % (filename, name),
            )
            expected_digest = pins[filename]
            require(
                isinstance(expected_digest, str)
                and SHA256_PATTERN.fullmatch(expected_digest) is not None,
                "platform-limited pin for %s/%s is not a SHA-256 hex digest"
                % (name, filename),
            )
            target = archive / filename
            require(
                target.is_file(),
                "missing pinned platform-limited file: %s" % target,
            )
            actual_digest = hashlib.sha256(target.read_bytes()).hexdigest()
            require(
                actual_digest == expected_digest,
                "external pin mismatch for %s/%s: pinned %s, found %s"
                % (name, filename, expected_digest, actual_digest),
            )
        manifest_path = archive / "manifest.json"
        manifest = load_json(manifest_path)
        require(
            manifest.get("claim_grade") is False,
            "platform-limited archive %s must keep claim_grade=false" % name,
        )
        for field in (
            "active_results_allowed",
            "paper_evidence_allowed",
            "oom_prevention_claimed",
        ):
            require(
                manifest.get(field) is False,
                "platform-limited archive %s must keep %s=false" % (name, field),
            )
        evidence_scope = str(manifest.get("evidence_scope", "") or "")
        require(
            evidence_scope.startswith(PLATFORM_LIMITED_EVIDENCE_PREFIX),
            "platform-limited archive %s has unexpected evidence_scope %r"
            % (name, evidence_scope),
        )
        require(
            manifest.get("checksums_file") == "SHA256SUMS",
            "platform-limited archive %s must name SHA256SUMS" % name,
        )
        excluded = manifest.get("checksums_exclude")
        require(
            isinstance(excluded, list)
            and set(excluded) == {"manifest.json", "SHA256SUMS"},
            "platform-limited archive %s has unexpected checksums_exclude" % name,
        )
        checksum_path = archive / "SHA256SUMS"
        listed: Dict[str, str] = {}
        for line_number, line in enumerate(
            checksum_path.read_text(encoding="utf-8").splitlines(), start=1
        ):
            if not line.strip():
                continue
            parts = line.split(None, 1)
            require(
                len(parts) == 2,
                "malformed SHA256SUMS line in %s:%d"
                % (checksum_path, line_number),
            )
            expected_digest = parts[0].strip()
            require(
                SHA256_PATTERN.fullmatch(expected_digest) is not None,
                "invalid SHA-256 digest in %s:%d"
                % (checksum_path, line_number),
            )
            relative_name = parts[1].strip()
            if relative_name.startswith("*"):
                relative_name = relative_name[1:]
            require(
                bool(relative_name)
                and relative_name not in ("SHA256SUMS", "manifest.json")
                and "\\" not in relative_name,
                "invalid file name in %s:%d" % (checksum_path, line_number),
            )
            pure_path = PurePosixPath(relative_name)
            require(
                not pure_path.is_absolute()
                and "." not in pure_path.parts
                and ".." not in pure_path.parts
                and bool(pure_path.parts),
                "unsafe file name in %s:%d" % (checksum_path, line_number),
            )
            canonical = pure_path.as_posix()
            require(
                canonical not in listed,
                "duplicate SHA256SUMS entry in %s: %s"
                % (checksum_path, canonical),
            )
            target = archive.joinpath(*pure_path.parts)
            require(
                target.is_file(),
                "missing file listed in %s: %s" % (checksum_path, canonical),
            )
            actual_digest = hashlib.sha256(target.read_bytes()).hexdigest()
            require(
                actual_digest == expected_digest,
                "hash mismatch for %s" % target,
            )
            listed[canonical] = expected_digest
        actual_files = {
            path.relative_to(archive).as_posix()
            for path in archive.rglob("*")
            if path.is_file()
        }
        expected_files = set(listed) | {"manifest.json", "SHA256SUMS"}
        extra = sorted(actual_files - expected_files)
        require(
            not extra,
            "extra files in platform-limited archive %s: %s"
            % (name, ", ".join(extra)),
        )
        missing = sorted(expected_files - actual_files)
        require(
            not missing,
            "missing files in platform-limited archive %s: %s"
            % (name, ", ".join(missing)),
        )
        verified.append(name)
    return verified


def _normalize_decision_rows(
    decisions: Sequence[Mapping[str, str]],
) -> List[Dict[str, Any]]:
    normalized: List[Dict[str, Any]] = []
    seen = set()
    for row in decisions:
        item = normalize_decision_row(row)
        key = (item["trial_id"], item["arm"], item["margin_mib"])
        require(key not in seen, "duplicate decision row key: %r" % (key,))
        seen.add(key)
        normalized.append(item)
    return normalized


def _validate_collect_grid_metadata(
    metadata: Mapping[str, Any],
    summary: Mapping[str, Any],
) -> Dict[str, Any]:
    grid = metadata.get("grid")
    require(isinstance(grid, dict), "metadata is missing grid")
    margins = [int(value) for value in summary.get("margins_mib", [])]
    require(bool(margins), "summary is missing margins_mib")
    meta_margins = [int(value) for value in grid.get("margins_mib", [])]
    require(
        meta_margins == margins,
        "metadata margins %r do not match summary margins %r"
        % (meta_margins, margins),
    )
    hidden = [int(value) for value in grid.get("hidden_mib", [])]
    requests = [int(value) for value in grid.get("request_mib", [])]
    repeats = parse_int_value(grid.get("repeats"), 0)
    require(
        bool(hidden) and bool(requests) and repeats > 0,
        "metadata grid is incomplete",
    )
    expected_trials = len(hidden) * len(requests) * repeats
    expected_decision_rows = expected_trials * (1 + len(margins))
    expected = metadata.get("expected")
    require(isinstance(expected, dict), "metadata is missing expected counts")
    require(
        parse_int_value(expected.get("grid_trials"), -1) == expected_trials,
        "metadata expected grid_trials does not match the grid",
    )
    require(
        parse_int_value(expected.get("decision_rows"), -1) == expected_decision_rows,
        "metadata expected decision_rows does not match the grid",
    )
    expected_failure_probes = parse_int_value(expected.get("failure_probes"), -1)
    require(
        expected_failure_probes > 0,
        "metadata expected failure_probes must be positive",
    )
    failure_probe_mib = parse_int_value(grid.get("failure_probe_mib"), -1)
    require(failure_probe_mib > 0, "metadata grid is missing failure_probe_mib")
    return {
        "margins": margins,
        "hidden": hidden,
        "requests": requests,
        "repeats": repeats,
        "expected_trials": expected_trials,
        "expected_decision_rows": expected_decision_rows,
        "expected_failure_probes": expected_failure_probes,
        "failure_probe_mib": failure_probe_mib,
        "seed": parse_int_value(grid.get("seed"), 0),
    }


def _validate_raw_grid_coverage(
    raw_rows: Sequence[Mapping[str, str]],
    margins: Sequence[int],
    grid_info: Mapping[str, Any],
    decisions: Sequence[Mapping[str, str]],
) -> Tuple[List[Mapping[str, str]], List[Mapping[str, str]]]:
    grid_rows = [row for row in raw_rows if row.get("trial_kind") == "grid"]
    probe_rows = [
        row for row in raw_rows if row.get("trial_kind") == "failure_probe"
    ]
    unknown_kinds = sorted(
        {
            str(row.get("trial_kind", ""))
            for row in raw_rows
            if row.get("trial_kind") not in ("grid", "failure_probe")
        }
    )
    require(
        not unknown_kinds,
        "raw measurements contain unknown trial_kind values: %s"
        % ", ".join(unknown_kinds),
    )
    expected_trials = int(grid_info["expected_trials"])
    expected_decision_rows = int(grid_info["expected_decision_rows"])
    expected_failure_probes = int(grid_info["expected_failure_probes"])
    require(
        len(grid_rows) == expected_trials,
        "raw grid row count %d does not match metadata grid trial count %d"
        % (len(grid_rows), expected_trials),
    )
    require(
        len(probe_rows) == expected_failure_probes,
        "raw failure probe row count %d does not match metadata expected %d"
        % (len(probe_rows), expected_failure_probes),
    )
    require(
        len(decisions) == expected_decision_rows,
        "decision row count does not match the grid",
    )
    hidden = [int(value) for value in grid_info["hidden"]]
    requests = [int(value) for value in grid_info["requests"]]
    repeats = int(grid_info["repeats"])
    cell_counts = Counter(
        (parse_int_value(row["h_mib"]), parse_int_value(row["r_mib"]))
        for row in grid_rows
    )
    expected_cells = Counter(
        {(hidden_value, request_value): repeats
         for hidden_value in hidden
         for request_value in requests}
    )
    require(
        cell_counts == expected_cells,
        "raw grid rows do not cover the metadata hidden/request grid with repeats",
    )
    combo_counts = Counter(
        (
            parse_int_value(row["h_mib"]),
            parse_int_value(row["r_mib"]),
            parse_int_value(row["repeat"]),
        )
        for row in grid_rows
    )
    expected_combos = Counter(
        {
            (hidden_value, request_value, repeat_value): 1
            for hidden_value in hidden
            for request_value in requests
            for repeat_value in range(1, repeats + 1)
        }
    )
    require(
        combo_counts == expected_combos,
        "raw grid rows do not cover each hidden/request/repeat cell once",
    )
    orders = [parse_int_value(row["order"]) for row in grid_rows]
    require(
        len(set(orders)) == len(orders),
        "raw grid trial order values are not unique",
    )
    require(
        all(str(row.get("trial_id", "")).strip() for row in grid_rows),
        "raw grid row is missing a trial_id",
    )
    failure_probe_mib = int(grid_info["failure_probe_mib"])
    require(
        all(
            parse_int_value(row["r_mib"]) == failure_probe_mib
            for row in probe_rows
        ),
        "raw failure probe rows do not match metadata failure_probe_mib",
    )
    return grid_rows, probe_rows


def _validate_collect_gpu(
    metadata: Mapping[str, Any],
    raw_rows: Sequence[Mapping[str, str]],
) -> None:
    gpu = metadata.get("gpu")
    require(isinstance(gpu, dict), "metadata is missing gpu")
    if "total_mib" in gpu and raw_rows:
        total_values = {
            parse_int_value(row.get("total_mib"), -1) for row in raw_rows
        }
        require(
            total_values == {parse_int_value(gpu.get("total_mib"), -2)},
            "metadata gpu total_mib does not match raw measurements",
        )
    first = raw_rows[0] if raw_rows else None
    if first is not None:
        for key in ("baseline_free_mib", "baseline_used_mib"):
            if key in gpu and str(first.get(key, "")).strip() != "":
                require(
                    parse_int_value(first[key]) == parse_int_value(gpu[key], -1),
                    "metadata gpu %s does not match the first raw row" % key,
                )


def _collect_data_from_recomputed(
    recomputed: Mapping[str, Any],
    metadata: Mapping[str, Any],
    raw_rows: Sequence[Mapping[str, str]],
    decisions: Sequence[Mapping[str, Any]],
    provenance: Mapping[str, Any],
    profile: str,
) -> Dict[str, Any]:
    margins = [int(value) for value in recomputed["margins_mib"]]
    declared = recomputed["declared_only"]
    gate = {int(key): value for key, value in recomputed["gate"].items()}
    validity = recomputed["validity"]
    rejected_decision_count = int(declared["rejected"]) + sum(
        int(gate[margin]["rejected"]) for margin in margins
    )
    rejected_with_success = int(declared["reject_while_alloc_succeeded"]) + sum(
        int(gate[margin]["reject_while_alloc_succeeded"])
        for margin in margins
    )
    admitted_startup_failures = int(declared["startup_failures"]) + sum(
        int(gate[margin]["startup_failures"]) for margin in margins
    )
    grid = metadata["grid"]
    return {
        "margins": margins,
        "hidden": [int(value) for value in grid.get("hidden_mib", [])],
        "requests": [int(value) for value in grid.get("request_mib", [])],
        "repeats": parse_int_value(grid.get("repeats"), 0),
        "seed": parse_int_value(grid.get("seed"), 0),
        "failure_probe_mib": parse_int_value(grid.get("failure_probe_mib"), 0),
        "declared": declared,
        "gate": gate,
        "validity": validity,
        "trial_count": int(validity["grid_trials"]),
        "decision_row_count": int(validity["decision_rows"]),
        "actual_allocation_failures": int(validity["actual_allocation_failures"]),
        "actual_overcommit_successes": int(validity["actual_overcommit_successes"]),
        "failure_probe_count": int(validity["failure_probe_count"]),
        "failure_probe_oom_count": int(validity["failure_probe_oom_count"]),
        "actual_startup_failure_observed": bool(
            recomputed["actual_startup_failure_observed"]
        ),
        "rejected_decision_count": rejected_decision_count,
        "rejected_with_success": rejected_with_success,
        "admitted_startup_failures": admitted_startup_failures,
        "raw_rows": list(raw_rows),
        "decisions": list(decisions),
        "summary": dict(recomputed),
        "metadata": dict(metadata),
        "provenance": dict(provenance),
        "profile": profile,
    }


def validate_legacy_v1_collect(
    summary: Mapping[str, Any],
    metadata: Mapping[str, Any],
    decisions: Sequence[Mapping[str, str]],
    raw_rows: Sequence[Mapping[str, str]],
    results_dir: Path,
) -> Dict[str, Any]:
    validate_active_evidence_scope(metadata, "legacy collect metadata")
    provenance = validate_provenance(metadata, results_dir)
    require(
        summary.get("schema") == "single-node-gate-summary/v1",
        "unexpected summary schema: %r" % summary.get("schema"),
    )
    require(
        metadata.get("schema") == "single-node-collect-metadata/v1",
        "unexpected metadata schema: %r" % metadata.get("schema"),
    )
    require(
        metadata.get("kind") == "collect",
        "metadata kind is not collect: %r" % metadata.get("kind"),
    )
    require(
        metadata.get("status") == "complete",
        "collect metadata status is not complete: %r" % metadata.get("status"),
    )
    require(
        metadata.get("protocol") in (None, "", "v1-allocate-only"),
        "legacy V1 collect metadata has unexpected protocol: %r"
        % metadata.get("protocol"),
    )
    grid = metadata.get("grid")
    require(isinstance(grid, dict), "metadata is missing grid")
    require(
        not parse_bool(grid.get("touch_pages", False)),
        "legacy V1 collect must not enable page touching",
    )
    grid_info = _validate_collect_grid_metadata(metadata, summary)
    grid_rows, _probe_rows = _validate_raw_grid_coverage(
        raw_rows, grid_info["margins"], grid_info, decisions
    )
    _validate_collect_gpu(metadata, raw_rows)
    derived = derive_decisions_from_raw(grid_rows, grid_info["margins"])
    normalized = _normalize_decision_rows(decisions)
    require(
        normalized == derived,
        "decisions.csv differs from decisions derived from raw_measurements.csv",
    )
    recomputed = compute_collect_summary(
        raw_rows, grid_info["margins"], profile="v1_legacy"
    )
    require(
        set(summary.keys()) == set(recomputed.keys()),
        "summary.json fields differ from recomputed V1 summary",
    )
    require(
        summary == recomputed,
        "summary.json differs from recomputation from raw_measurements.csv",
    )
    return _collect_data_from_recomputed(
        recomputed, metadata, raw_rows, normalized, provenance, "v1_legacy"
    )


def validate_native_collect(
    summary: Mapping[str, Any],
    metadata: Mapping[str, Any],
    decisions: Sequence[Mapping[str, str]],
    raw_rows: Sequence[Mapping[str, str]],
    results_dir: Path,
) -> Dict[str, Any]:
    validate_active_evidence_scope(metadata, "native collect metadata")
    provenance = validate_provenance(metadata, results_dir)
    require(
        summary.get("schema") == "single-node-gate-summary/v1",
        "unexpected summary schema: %r" % summary.get("schema"),
    )
    require(
        metadata.get("schema") == "single-node-collect-metadata/v1",
        "unexpected metadata schema: %r" % metadata.get("schema"),
    )
    require(
        metadata.get("kind") == "collect",
        "metadata kind is not collect: %r" % metadata.get("kind"),
    )
    require(
        metadata.get("status") == "complete",
        "collect metadata status is not complete: %r" % metadata.get("status"),
    )
    require(
        metadata.get("platform_class") == "native-linux",
        "native collect requires platform_class native-linux, found %r"
        % metadata.get("platform_class"),
    )
    require(
        metadata.get("protocol") in (None, "", "v2-touch"),
        "native collect requires protocol v2-touch, found %r"
        % metadata.get("protocol"),
    )
    validate_claim_grade_metadata(
        metadata,
        provenance,
        protocol.NATIVE_LINUX_APPROVAL_SCOPE,
        "native collect metadata",
    )
    grid = metadata.get("grid")
    require(isinstance(grid, dict), "metadata is missing grid")
    require(
        parse_bool(grid.get("touch_pages")),
        "native collect requires page touching",
    )
    grid_info = _validate_collect_grid_metadata(metadata, summary)
    grid_rows, probe_rows = _validate_raw_grid_coverage(
        raw_rows, grid_info["margins"], grid_info, decisions
    )
    _validate_collect_gpu(metadata, raw_rows)
    require(
        all(parse_bool(row.get("touch_pages")) for row in grid_rows),
        "native collect raw grid rows do not all record page touching",
    )
    derived = derive_decisions_from_raw(grid_rows, grid_info["margins"])
    normalized = _normalize_decision_rows(decisions)
    require(
        normalized == derived,
        "decisions.csv differs from decisions derived from raw_measurements.csv",
    )

    probe_recomputed = compute_collect_summary(
        raw_rows, grid_info["margins"], profile="v2_probe"
    )
    native_recomputed = compute_collect_summary(
        raw_rows, grid_info["margins"], profile="native_v2"
    )
    stored_criteria = summary.get("criteria")
    require(
        isinstance(stored_criteria, list) and bool(stored_criteria),
        "native collect summary is missing criteria",
    )
    stored_validity = summary.get("validity")
    require(isinstance(stored_validity, dict), "native collect summary is missing validity")
    extended_names = {
        "actual_out_of_memory_failure_observed",
        "attributable_out_of_memory_failure_observed",
    }
    extended_validity_keys = {
        "actual_out_of_memory_failures",
        "attributable_out_of_memory_failures",
        "h0_control_failures",
        "actual_out_of_memory_failure_observed",
        "attributable_out_of_memory_failure_observed",
    }
    uses_native_schema = any(
        isinstance(item, dict) and item.get("name") in extended_names
        for item in stored_criteria
    ) or bool(extended_validity_keys & set(stored_validity))
    recomputed = native_recomputed if uses_native_schema else probe_recomputed
    profile = "native_v2" if uses_native_schema else "v2_probe"

    require(
        summary.get("schema") == recomputed["schema"],
        "native collect summary schema does not match",
    )
    require(
        summary.get("margins_mib") == recomputed["margins_mib"],
        "native collect summary margins do not match raw grid",
    )
    for key in ("declared_only", "gate"):
        require(
            key in summary and summary[key] == recomputed[key],
            "native collect summary %s differs from raw recomputation" % key,
        )
    if "cells" in summary:
        require(
            summary["cells"] == recomputed["cells"],
            "native collect summary cells differ from raw recomputation",
        )
    for key, value in stored_validity.items():
        if key in recomputed["validity"]:
            require(
                value == recomputed["validity"][key],
                "native collect validity %s differs from raw recomputation" % key,
            )
        elif key in (
            "platform_valid",
            "platform_validity",
            "canary_passed",
            "canary_valid",
        ):
            require(parse_bool(value), "native collect summary reports failed %s" % key)
        else:
            raise RenderError(
                "native collect validity has unexpected field: %s" % key
            )
    for key in (
        "failure_probe_count",
        "failure_probe_oom_count",
        "failure_probe_oom_observed",
        "grid_trials",
        "decision_rows",
        "actual_allocation_failures",
        "actual_overcommit_successes",
    ):
        require(
            key in stored_validity,
            "native collect validity is missing %s" % key,
        )
    base_by_name = {
        str(item.get("name")): item for item in recomputed["criteria"]
    }
    for item in stored_criteria:
        require(
            isinstance(item, dict) and "name" in item and "holds" in item,
            "native collect criterion entry is malformed",
        )
        name = str(item["name"])
        require(
            parse_bool(item["holds"]),
            "native collect criterion failed: %s" % name,
        )
        if name in base_by_name:
            require(
                parse_bool(item["holds"])
                == parse_bool(base_by_name[name]["holds"]),
                "native collect criterion %s disagrees with raw recomputation"
                % name,
            )
            if "observed" in item and "observed" in base_by_name[name]:
                require(
                    item["observed"] == base_by_name[name]["observed"],
                    "native collect criterion %s observed value differs from raw recomputation"
                    % name,
                )
    failed_criteria = [
        str(item["name"])
        for item in recomputed["criteria"]
        if not parse_bool(item.get("holds"))
    ]
    require(
        not failed_criteria,
        "native collect raw measurements fail criteria: %s"
        % ", ".join(failed_criteria),
    )
    require(
        parse_bool(summary.get("actual_startup_failure_observed"))
        == bool(recomputed["actual_startup_failure_observed"]),
        "native collect actual_startup_failure_observed differs from raw recomputation",
    )
    require(
        bool(recomputed["validity"].get("actual_failure_observed")),
        "native collect did not observe an actual failure; refusing success rendering",
    )
    require(
        bool(recomputed["validity"].get("failure_probe_oom_observed")),
        "native collect failure prober did not return out-of-memory",
    )
    if uses_native_schema:
        require(
            bool(recomputed["validity"].get("actual_out_of_memory_failure_observed")),
            "native collect did not observe an out-of-memory failure",
        )
        require(
            bool(
                recomputed["validity"].get(
                    "attributable_out_of_memory_failure_observed"
                )
            ),
            "native collect did not observe an attributable out-of-memory failure",
        )
    require(
        any(
            row.get("actual_alloc_result") == "failed"
            and parse_int_value(row.get("actual_failure_code"), -1) == 2
            for row in grid_rows
        ),
        "native collect raw grid has no CUDA out-of-memory failure",
    )
    validate_platform_validity_flags(metadata, "native collect metadata")
    validate_platform_validity_flags(summary, "native collect summary")
    validate_platform_validity_flags(stored_validity, "native collect validity")
    return _collect_data_from_recomputed(
        recomputed, metadata, raw_rows, normalized, provenance, profile
    )


def validate_collect_metadata_provenance(
    metadata: Mapping[str, Any],
    results_dir: Path,
) -> Dict[str, Any]:
    return validate_provenance(metadata, results_dir)


def validate_cluster_metadata(
    metadata: Mapping[str, Any],
    results_dir: Path,
) -> Dict[str, Any]:
    validate_active_evidence_scope(metadata, "cluster metadata")
    provenance = validate_provenance(metadata, results_dir)
    require(
        metadata.get("schema") == "single-node-cluster-metadata/v1",
        "unexpected cluster metadata schema: %r" % metadata.get("schema"),
    )
    require(
        metadata.get("kind") == "cluster",
        "cluster metadata kind is not cluster: %r" % metadata.get("kind"),
    )
    require(
        metadata.get("status") == "complete",
        "cluster metadata status is not complete: %r" % metadata.get("status"),
    )
    require(
        metadata.get("platform_class") == "native-linux",
        "cluster requires platform_class native-linux, found %r"
        % metadata.get("platform_class"),
    )
    validate_claim_grade_metadata(
        metadata,
        provenance,
        protocol.NATIVE_LINUX_APPROVAL_SCOPE,
        "cluster metadata",
    )
    validate_platform_validity_flags(metadata, "cluster metadata")
    return provenance


def _validate_rows_against_cluster_grid(
    metadata: Mapping[str, Any],
    raw_rows: Sequence[Mapping[str, str]],
) -> None:
    grids = metadata.get("grids")
    if not isinstance(grids, dict):
        return
    grid = grids.get("cluster_gate")
    if not isinstance(grid, dict):
        return
    hidden = [int(value) for value in grid.get("hidden_mib", [])]
    requests = [int(value) for value in grid.get("request_mib", [])]
    repeats = parse_int_value(grid.get("repeats"), 0)
    if not (hidden and requests and repeats > 0):
        return
    for row in raw_rows:
        h_mib = parse_int_value(row.get("h_mib"), -1)
        r_mib = parse_int_value(row.get("r_mib"), -1)
        repeat = parse_int_value(row.get("repeat"), -1)
        require(
            h_mib in hidden,
            "cluster gate raw row hidden %d is not in metadata grid" % h_mib,
        )
        require(
            r_mib in requests,
            "cluster gate raw row request %d is not in metadata grid" % r_mib,
        )
        require(
            1 <= repeat <= repeats,
            "cluster gate raw row repeat %d is outside metadata repeats" % repeat,
        )


def validate_cluster_gate(
    summary: Mapping[str, Any],
    metadata: Mapping[str, Any],
    raw_rows: Sequence[Mapping[str, str]],
    results_dir: Path,
) -> Dict[str, Any]:
    provenance = validate_cluster_metadata(metadata, results_dir)
    require(
        summary.get("schema") == "single-node-cluster-gate-summary/v1",
        "unexpected cluster gate summary schema: %r" % summary.get("schema"),
    )
    require(bool(raw_rows), "cluster gate raw rows are empty")
    arms = {str(row.get("arm", "")) for row in raw_rows}
    require(
        arms <= {"declared_only", "gate"} and bool(arms),
        "cluster gate raw rows contain an unknown arm: %s" % ", ".join(sorted(arms)),
    )
    _validate_rows_against_cluster_grid(metadata, raw_rows)
    gate_margin = summary.get("gate_margin_mib")
    if gate_margin is None:
        grids = metadata.get("grids")
        grid = grids.get("cluster_gate") if isinstance(grids, dict) else None
        if isinstance(grid, dict) and "gate_margin_mib" in grid:
            gate_margin = grid["gate_margin_mib"]
        else:
            gate_margin = 512
    gate_margin_int = parse_int_value(gate_margin, -1)
    require(gate_margin_int >= 0, "cluster gate margin must be non-negative")
    recomputed = compute_cluster_gate_summary(raw_rows, gate_margin_int)
    for key in (
        "schema",
        "gate_margin_mib",
        "validity",
        "declared_only",
        "gate",
        "criteria",
        "actual_startup_failure_observed",
    ):
        require(
            key in summary,
            "cluster gate summary is missing %s" % key,
        )
        require(
            summary[key] == recomputed[key],
            "cluster gate summary %s differs from raw recomputation" % key,
        )
    require(
        bool(recomputed["criteria"]),
        "cluster gate summary has no criteria",
    )
    failed = [
        str(item.get("name"))
        for item in recomputed["criteria"]
        if not parse_bool(item.get("holds"))
    ]
    require(
        not failed,
        "cluster gate criteria failed: %s" % ", ".join(failed),
    )
    require(
        bool(recomputed["actual_startup_failure_observed"]),
        "cluster gate actual_startup_failure_observed is false; refusing success rendering",
    )
    require(
        bool(recomputed["validity"].get("actual_startup_failure_observed")),
        "cluster gate validity did not observe an actual startup failure",
    )
    validate_platform_validity_flags(summary, "cluster gate summary")
    validate_platform_validity_flags(
        recomputed.get("validity", {}), "cluster gate validity"
    )
    return {
        "summary": recomputed,
        "metadata": dict(metadata),
        "raw_rows": list(raw_rows),
        "provenance": provenance,
        "gate_margin_mib": gate_margin_int,
    }


def validate_lease(
    summary: Mapping[str, Any],
    metadata: Mapping[str, Any],
    raw_rows: Sequence[Mapping[str, str]],
    results_dir: Path,
) -> Dict[str, Any]:
    provenance = validate_cluster_metadata(metadata, results_dir)
    require(
        summary.get("schema") == "single-node-lease-summary/v1",
        "unexpected lease summary schema: %r" % summary.get("schema"),
    )
    require(bool(raw_rows), "lease raw rows are empty")
    arms = {str(row.get("arm", "")) for row in raw_rows}
    require(
        arms <= {"timer_only", "evidence_gated"} and bool(arms),
        "lease raw rows contain an unknown arm: %s" % ", ".join(sorted(arms)),
    )
    recomputed = compute_lease_summary(raw_rows)
    for key in ("schema", "timer_only", "evidence_gated", "criteria"):
        require(key in summary, "lease summary is missing %s" % key)
        require(
            summary[key] == recomputed[key],
            "lease summary %s differs from raw recomputation" % key,
        )
    require(bool(recomputed["criteria"]), "lease summary has no criteria")
    failed = [
        str(item.get("name"))
        for item in recomputed["criteria"]
        if not parse_bool(item.get("holds"))
    ]
    require(
        not failed,
        "lease criteria failed: %s" % ", ".join(failed),
    )
    validate_platform_validity_flags(summary, "lease summary")
    return {
        "summary": recomputed,
        "metadata": dict(metadata),
        "raw_rows": list(raw_rows),
        "provenance": provenance,
    }


def load_closed_loop_trials(path: Path) -> List[Dict[str, str]]:
    return load_csv_rows(
        path, protocol.CLOSED_LOOP_COLUMNS, "closed-loop trial CSV"
    )


def validate_closed_loop_handoff(directory: Path) -> Dict[str, Any]:
    """Validate a native closed-loop deployment run before manual handoff."""
    require(
        directory.is_dir(),
        "closed-loop directory does not exist: %s" % directory,
    )
    metadata = load_json(directory / "metadata.json")
    require(
        metadata.get("schema") == protocol.CLOSED_LOOP_METADATA_SCHEMA,
        "unexpected closed-loop metadata schema: %r" % metadata.get("schema"),
    )
    require(
        metadata.get("kind") == "closed-loop",
        "closed-loop metadata kind is not closed-loop: %r" % metadata.get("kind"),
    )
    require(
        metadata.get("mode") == protocol.CLOSED_LOOP_MODE,
        "closed-loop metadata mode is not %s" % protocol.CLOSED_LOOP_MODE,
    )
    require(
        metadata.get("platform_class") == "native-linux",
        "closed-loop handoff requires platform_class native-linux, found %r"
        % metadata.get("platform_class"),
    )
    require(
        metadata.get("evidence_scope") == "native-linux",
        "closed-loop handoff requires evidence_scope native-linux, found %r"
        % metadata.get("evidence_scope"),
    )
    require(
        metadata.get("status") == "complete",
        "closed-loop metadata status is not complete: %r" % metadata.get("status"),
    )
    require(
        parse_bool(metadata.get("claim_grade")),
        "closed-loop metadata is not claim_grade=true",
    )
    validate_platform_validity_flags(metadata, "closed-loop metadata")
    provenance = validate_provenance(metadata, directory)
    validate_claim_grade_metadata(
        metadata,
        provenance,
        protocol.CLOSED_LOOP_APPROVAL_SCOPE,
        "closed-loop metadata",
    )
    source = metadata.get("source")
    source_error = protocol.source_record_error(source)
    require(
        not source_error,
        "closed-loop metadata source provenance is incomplete: %s" % source_error,
    )
    require(
        source.get("commit") == provenance.get("git_commit"),
        "closed-loop metadata source commit differs from provenance git_commit",
    )
    require(
        metadata.get("deployment_contract")
        == protocol.CLOSED_LOOP_DEPLOYMENT_CONTRACT,
        "closed-loop metadata deployment_contract does not match ADR 0029",
    )
    grids = metadata.get("grids")
    closed_grid = grids.get("closed_loop") if isinstance(grids, dict) else None
    require(
        isinstance(closed_grid, dict),
        "closed-loop metadata is missing grids.closed_loop",
    )
    expected_grid = {
        "request_mib": protocol.LEASE_REQUEST_MIB,
        "margin_mib": protocol.LEASE_MARGIN_MIB,
        "repeats": protocol.CLOSED_LOOP_REPEATS,
        "seed": protocol.CLOSED_LOOP_SEED,
        "max_age": protocol.CLOSED_LOOP_MAX_AGE,
        "telemetry_interval_ms": protocol.CLOSED_LOOP_TELEMETRY_INTERVAL_MS,
        "baseline_samples": protocol.CLOSED_LOOP_BASELINE_SAMPLES,
        "baseline_drift_tolerance_mib": protocol.CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB,
    }
    for key, expected in expected_grid.items():
        require(
            closed_grid.get(key) == expected,
            "closed-loop grid %s is %r, expected %r"
            % (key, closed_grid.get(key), expected),
        )
    timer_arm = metadata.get("timer_arm")
    require(
        isinstance(timer_arm, dict) and timer_arm.get("paired") is False,
        "closed-loop metadata must record the timer-arm asymmetry as unpaired",
    )
    baseline = metadata.get("baseline")
    require(
        isinstance(baseline, dict)
        and parse_bool(baseline.get("stable"))
        and parse_int_value(baseline.get("drift_mib"), 0)
        <= protocol.CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB,
        "closed-loop baseline is missing or not stable within tolerance",
    )
    raw_rows = load_closed_loop_trials(directory / "closed_loop_trials.csv")
    require(bool(raw_rows), "closed-loop trial rows are empty")
    require(
        list(raw_rows[0].keys()) == list(protocol.CLOSED_LOOP_COLUMNS),
        "closed-loop CSV columns differ from the pre-registered schema",
    )
    arms = {str(row.get("arm", "")) for row in raw_rows}
    require(
        arms == {protocol.CLOSED_LOOP_ARM},
        "closed-loop trial rows contain an unknown arm: %s"
        % ", ".join(sorted(arms)),
    )
    expected_order = {
        (protocol.CLOSED_LOOP_ARM, item["repeat"], item["order"])
        for item in protocol.build_closed_loop_order()
    }
    observed_order = {
        (
            str(row.get("arm", "")),
            parse_int_value(row.get("repeat"), -1),
            parse_int_value(row.get("order"), -1),
        )
        for row in raw_rows
    }
    require(
        len(raw_rows) == len(expected_order) and observed_order == expected_order,
        "closed-loop trial rows do not match the pre-registered repeats and order",
    )
    summary = load_json(directory / "closed_loop_summary.json")
    recomputed = protocol.summarize_closed_loop(raw_rows)
    require(
        summary.get("schema") == protocol.CLOSED_LOOP_SUMMARY_SCHEMA,
        "unexpected closed-loop summary schema: %r" % summary.get("schema"),
    )
    for key in ("schema", "validity", "criteria"):
        require(key in summary, "closed-loop summary is missing %s" % key)
        require(
            summary[key] == recomputed[key],
            "closed-loop summary %s differs from raw recomputation" % key,
        )
    require(bool(recomputed["criteria"]), "closed-loop summary has no criteria")
    failed = [
        str(item.get("name"))
        for item in recomputed["criteria"]
        if not parse_bool(item.get("holds"))
    ]
    require(
        not failed,
        "closed-loop criteria failed: %s" % ", ".join(failed),
    )
    require(
        recomputed["validity"].get("harness_lease_mutation_requests") == 0,
        "closed-loop run recorded harness lease mutation requests",
    )
    return {
        "summary": recomputed,
        "metadata": dict(metadata),
        "raw_rows": list(raw_rows),
        "provenance": provenance,
    }


def latex_escape(value: Any) -> str:
    replacements = {
        "\\": r"\textbackslash{}",
        "&": r"\&",
        "%": r"\%",
        "$": r"\$",
        "#": r"\#",
        "_": r"\_",
        "{": r"\{",
        "}": r"\}",
        "~": r"\textasciitilde{}",
        "^": r"\textasciicircum{}",
    }
    return "".join(replacements.get(char, char) for char in str(value))


def display_path(path: Path, root: Path) -> str:
    try:
        return path.resolve().relative_to(root.resolve()).as_posix()
    except ValueError:
        return path.as_posix()


def provenance_lines(source_label: str, comment: str = "%") -> List[str]:
    return [
        f"{comment} Generated by experiments/single-node/render_results.py from {source_label}.",
        f"{comment} Do not edit by hand; run the script to regenerate.",
    ]


def short_gpu_label(name: Any) -> str:
    label = str(name).strip()
    for prefix in ("NVIDIA GeForce ", "NVIDIA "):
        if label.startswith(prefix):
            return label[len(prefix):]
    return label


def render_numbers(
    data: Mapping[str, Any],
    metadata: Mapping[str, Any],
    source_label: str,
) -> str:
    gpu = metadata.get("gpu", {})
    require(isinstance(gpu, dict), "metadata is missing gpu")
    platform_raw = str(metadata.get("platform", ""))
    platform_label = "Windows/WDDM" if platform_raw == "win32" else platform_raw
    default_margin = (
        DEFAULT_MARGIN_MIB if DEFAULT_MARGIN_MIB in data["margins"] else data["margins"][0]
    )
    min_margin = min(data["margins"])
    max_margin = max(data["margins"])
    min_gate = data["gate"][min_margin]
    max_gate = data["gate"][max_margin]
    default_gate = data["gate"][default_margin]

    values = [
        ("collectTrialCount", data["trial_count"]),
        ("collectDecisionRowCount", data["decision_row_count"]),
        ("collectSeed", data["seed"]),
        ("collectRepeats", data["repeats"]),
        ("collectHiddenMin", min(data["hidden"])),
        ("collectHiddenMax", max(data["hidden"])),
        ("collectRequestMin", min(data["requests"])),
        ("collectRequestMax", max(data["requests"])),
        ("collectMarginMin", min_margin),
        ("collectMarginMax", max_margin),
        ("collectDefaultMargin", default_margin),
        ("collectGraphicsProcessor", latex_escape(short_gpu_label(gpu.get("name", "")))),
        ("collectPlatformLabel", latex_escape(platform_label)),
        ("collectDriverVersion", latex_escape(gpu.get("driver_version", ""))),
        ("collectDeclaredAdmitted", data["declared"]["admitted"]),
        ("collectDeclaredShortfallAdmits", data["declared"]["measured_shortfall_admits"]),
        ("collectGateMinMarginRejected", min_gate["rejected"]),
        ("collectGateMaxMarginRejected", max_gate["rejected"]),
        ("collectGateDefaultRejected", default_gate["rejected"]),
        (
            "collectGateDefaultRejectedWhileAllocationSucceeded",
            default_gate["reject_while_alloc_succeeded"],
        ),
        ("collectRejectedDecisionCount", data["rejected_decision_count"]),
        ("collectRejectedWhileAllocationSucceeded", data["rejected_with_success"]),
        ("collectActualAllocationFailures", data["actual_allocation_failures"]),
        ("collectActualOvercommitSuccesses", data["actual_overcommit_successes"]),
        ("collectAdmittedStartupFailureCount", data["admitted_startup_failures"]),
        ("collectFailureProbeCount", data["failure_probe_count"]),
        ("collectFailureProbeOutOfMemoryCount", data["failure_probe_oom_count"]),
        ("collectFailureProbeMib", data["failure_probe_mib"]),
        (
            "collectStartupFailureObserved",
            "true" if data["actual_startup_failure_observed"] else "false",
        ),
    ]
    lines = provenance_lines(source_label)
    for name, value in values:
        lines.append("\\newcommand{\\%s}{%s}" % (name, value))
    return "\n".join(lines) + "\n"


def render_statement(
    data: Mapping[str, Any],
    metadata: Mapping[str, Any],
    source_label: str,
) -> str:
    platform_raw = str(metadata.get("platform", ""))
    platform_label = "Windows/WDDM" if platform_raw == "win32" else platform_raw
    observed = data["actual_startup_failure_observed"]
    observed_text = "true" if observed else "false"
    rejected = data["rejected_decision_count"]
    rejected_with_success = data["rejected_with_success"]
    if rejected > 0 and rejected == rejected_with_success:
        rejection_sentence = (
            "Every rejected decision whose counterfactual allocation was tested "
            "succeeded in that allocation (\\collectRejectedWhileAllocationSucceeded{} "
            "of \\collectRejectedDecisionCount{} rejected decisions)."
        )
    else:
        rejection_sentence = (
            "Of \\collectRejectedDecisionCount{} rejected decisions, "
            "\\collectRejectedWhileAllocationSucceeded{} succeeded in the "
            "counterfactual allocation test."
        )

    if data["actual_allocation_failures"] == 0:
        allocation_sentence = (
            "All \\collectTrialCount{} grid allocations succeeded; actual startup "
            "failure was not observed "
            "(\\texttt{actual\\_startup\\_failure\\_observed=%s}), and "
            "\\collectFailureProbeOutOfMemoryCount{} of "
            "\\collectFailureProbeCount{} validity probes at "
            "\\collectFailureProbeMib~MiB returned out-of-memory." % observed_text
        )
    else:
        allocation_sentence = (
            "The grid recorded \\collectActualAllocationFailures{} actual allocation "
            "failures (\\texttt{actual\\_startup\\_failure\\_observed=%s})." % observed_text
        )

    if not observed:
        if platform_raw == "win32":
            negative_sentence = (
                "On this Windows/WDDM host, memory overcommit let allocations succeed "
                "below measured free memory; this is a WDDM negative platform result: "
                "it shows the gate's decision rule and the measured-shortfall exposure, "
                "but it does not show that the gate prevents a committed-memory startup "
                "failure. The cluster phase remains unrun."
            )
        else:
            negative_sentence = (
                "Memory overcommit let allocations succeed below measured free memory; "
                "this is a negative platform result: it shows the gate's decision rule "
                "and the measured-shortfall exposure, but it does not show that the "
                "gate prevents a committed-memory startup failure. The cluster phase "
                "remains unrun."
            )
    else:
        negative_sentence = (
            "The run observed at least one actual allocation failure; the cluster "
            "phase remains unrun."
        )

    body = (
        "On one \\collectGraphicsProcessor{} (\\collectPlatformLabel{}, driver "
        "\\collectDriverVersion{}), the pre-registered collect grid ran "
        "\\collectTrialCount{} physical trials over hidden holds "
        "\\collectHiddenMin--\\collectHiddenMax~MiB, requests "
        "\\collectRequestMin--\\collectRequestMax~MiB, and gate margins "
        "\\collectMarginMin--\\collectMarginMax~MiB; the seed was \\collectSeed "
        "and each cell was repeated \\collectRepeats{} times. Declared-only "
        "admission admitted \\collectDeclaredAdmitted{} of \\collectTrialCount{} "
        "trials and exposed \\collectDeclaredShortfallAdmits{} measured-shortfall "
        "admissions. The gate rejected \\collectGateMinMarginRejected{} trials at "
        "margin \\collectMarginMin~MiB and \\collectGateMaxMarginRejected{} at "
        "margin \\collectMarginMax~MiB; at the \\collectDefaultMargin~MiB default "
        "margin it rejected \\collectGateDefaultRejected{} trials. "
        + rejection_sentence
        + " "
        + allocation_sentence
        + " "
        + negative_sentence
        + " The protocol and raw counts are in \\texttt{experiments/single-node/}; "
        "the tables and figure are generated by "
        "\\texttt{experiments/single-node/render\\_results.py}."
    )
    lines = provenance_lines(source_label)
    lines.append(body)
    return "\n".join(lines) + "\n"


def render_margin_table(data: Mapping[str, Any], source_label: str) -> str:
    margins = sorted(data["margins"])
    lines = provenance_lines(source_label) + [
        "\\begin{table}[t]",
        "\\centering",
        "\\small",
        "\\setlength{\\tabcolsep}{4pt}",
        "\\caption{Margin decisions for the first single-node collect run. "
        "Declared-only has no margin. Shortfall admits counts admitted decisions "
        "with measured free memory below the request; rejected, alloc.\\ succeeded "
        "counts rejected decisions whose counterfactual allocation succeeded.}",
        "\\label{tab:single-node-collect-margin}",
        "\\begin{tabular}{@{}llrrrrrr@{}}",
        "\\toprule",
        "Arm & Margin (MiB) & Trials & Admitted & Rejected & "
        "\\shortstack{Shortfall\\\\admits} & "
        "\\shortstack{Rejected, alloc.\\\\succeeded} & "
        "\\shortstack{Startup\\\\failures} \\\\",
        "\\midrule",
    ]
    declared = data["declared"]
    lines.append(
        "Declared only & -- & %d & %d & %d & %d & %d & %d \\\\"
        % (
            declared["trials"],
            declared["admitted"],
            declared["rejected"],
            declared["measured_shortfall_admits"],
            declared["reject_while_alloc_succeeded"],
            declared["startup_failures"],
        )
    )
    for margin in margins:
        gate = data["gate"][margin]
        lines.append(
            "Gate & %d & %d & %d & %d & %d & %d & %d \\\\"
            % (
                margin,
                gate["trials"],
                gate["admitted"],
                gate["rejected"],
                gate["measured_shortfall_admits"],
                gate["reject_while_alloc_succeeded"],
                gate["startup_failures"],
            )
        )
    lines.extend([
        "\\bottomrule",
        "\\end{tabular}",
        "\\end{table}",
    ])
    return "\n".join(lines) + "\n"


def render_outcome_table(data: Mapping[str, Any], source_label: str) -> str:
    observed = "true" if data["actual_startup_failure_observed"] else "false"
    rows = [
        ("Physical grid trials", str(data["trial_count"])),
        ("Decision rows", str(data["decision_row_count"])),
        ("Actual allocation failures", str(data["actual_allocation_failures"])),
        ("Actual overcommit successes", str(data["actual_overcommit_successes"])),
        ("Rejected decisions", str(data["rejected_decision_count"])),
        (
            "Rejected decisions with successful allocation",
            str(data["rejected_with_success"]),
        ),
        (
            "Admitted decisions with startup failure",
            str(data["admitted_startup_failures"]),
        ),
        (
            "Failure probes returning out-of-memory",
            "%d/%d" % (data["failure_probe_oom_count"], data["failure_probe_count"]),
        ),
        (
            "\\texttt{actual\\_startup\\_failure\\_observed}",
            "\\texttt{%s}" % observed,
        ),
    ]
    lines = provenance_lines(source_label) + [
        "\\begin{table}[t]",
        "\\centering",
        "\\small",
        "\\caption{Allocation outcomes and validity counts for the first single-node "
        "collect run. Actual allocation failures and overcommit successes count "
        "physical grid trials; rejection and startup rows count decision rows.}",
        "\\label{tab:single-node-collect-allocation}",
        "\\begin{tabular}{@{}lr@{}}",
        "\\toprule",
        "Metric & Value \\\\",
        "\\midrule",
    ]
    for label, value in rows:
        lines.append("%s & %s \\\\" % (label, value))
    lines.extend([
        "\\bottomrule",
        "\\end{tabular}",
        "\\end{table}",
    ])
    return "\n".join(lines) + "\n"


def render_plot_data(data: Mapping[str, Any], source_label: str) -> str:
    lines = provenance_lines(source_label, "#") + [
        "margin_mib admitted rejected measured_shortfall_admits "
        "rejected_while_alloc_succeeded startup_failures trials",
    ]
    for margin in sorted(data["margins"]):
        gate = data["gate"][margin]
        lines.append(
            "%d %d %d %d %d %d %d"
            % (
                margin,
                gate["admitted"],
                gate["rejected"],
                gate["measured_shortfall_admits"],
                gate["reject_while_alloc_succeeded"],
                gate["startup_failures"],
                gate["trials"],
            )
        )
    return "\n".join(lines) + "\n"


def render_plot(data: Mapping[str, Any], source_label: str) -> str:
    margins = sorted(data["margins"])
    max_rejected = max(data["gate"][margin]["rejected"] for margin in margins)
    all_rejected_succeeded = all(
        data["gate"][margin]["rejected"] == data["gate"][margin]["reject_while_alloc_succeeded"]
        for margin in margins
    )
    scale = max(5, max_rejected or 0)
    step = 5
    ymax = ((max_rejected + step - 1) // step) * step
    if ymax <= max_rejected:
        ymax += step
    x_min = min(margins)
    x_max = max(margins)
    x_pad = max(100, int(round((x_max - x_min) * 0.05)))
    xticks = ",".join(str(margin) for margin in margins)
    yticks = ",".join(str(value) for value in range(0, ymax + 1, step))
    caption = (
        "Gate rejections by margin on the first single-node collect run. "
        + (
            "The two series coincide because every gate-rejected trial succeeded "
            "in the counterfactual allocation test."
            if all_rejected_succeeded
            else "The two series separate where a rejected trial also failed allocation."
        )
    )
    lines = provenance_lines(source_label) + [
        "\\begin{figure}[t]",
        "\\centering",
        "\\begin{tikzpicture}",
        "\\begin{axis}[",
        "    width=0.82\\linewidth,",
        "    height=0.46\\linewidth,",
        "    xlabel={Gate margin (MiB)},",
        "    ylabel={Gate rejections (of \\collectTrialCount{} trials)},",
        "    xmin=%d," % (x_min - x_pad),
        "    xmax=%d," % (x_max + x_pad),
        "    ymin=0,",
        "    ymax=%d," % ymax,
        "    xtick={%s}," % xticks,
        "    ytick={%s}," % yticks,
        "    legend pos=north west,",
        "    legend cell align=left,",
        "    grid=major,",
        "]",
        "\\addplot+[mark=*, line width=1pt] "
        "table[x=margin_mib, y=rejected] "
        "{\\generatedresultsdir/%s};" % PLOT_DATA_FILE,
        "\\addlegendentry{Rejected decisions}",
        "\\addplot+[mark=square*, line width=1pt] "
        "table[x=margin_mib, y=rejected_while_alloc_succeeded] "
        "{\\generatedresultsdir/%s};" % PLOT_DATA_FILE,
        "\\addlegendentry{Rejected while allocation succeeded}",
        "\\end{axis}",
        "\\end{tikzpicture}",
        "\\caption{%s}" % caption,
        "\\label{fig:single-node-collect-margin}",
        "\\end{figure}",
    ]
    return "\n".join(lines) + "\n"


def parse_int_value(value: Any, default: int = 0) -> int:
    if value is None or str(value).strip() == "":
        return default
    return int(str(value).strip())


def derive_decisions_from_raw(
    grid_rows: Sequence[Mapping[str, str]],
    margins: Sequence[int],
) -> List[Dict[str, Any]]:
    rows: List[Dict[str, Any]] = []
    for raw in grid_rows:
        r_mib = parse_int_value(raw["r_mib"])
        h_mib = parse_int_value(raw["h_mib"])
        declared_free = parse_int_value(raw["total_mib"])
        measured_free = parse_int_value(raw["measured_free_mib"])
        actual_result = str(raw["actual_alloc_result"])
        base = {
            "trial_id": str(raw["trial_id"]),
            "repeat": parse_int_value(raw["repeat"]),
            "order": parse_int_value(raw["order"]),
            "h_mib": h_mib,
            "r_mib": r_mib,
            "declared_free_mib": declared_free,
            "measured_free_mib": measured_free,
            "actual_alloc_result": actual_result,
        }
        if r_mib < 0 or declared_free < 0:
            decision, reason = "reject", "invalid_request"
        elif r_mib > declared_free:
            decision, reason = "reject", "declared_shortfall"
        else:
            decision, reason = "admit", "ok"
        rows.append({
            **base,
            "arm": "declared_only",
            "margin_mib": None,
            "decision": decision,
            "reason": reason,
            "startup_failure": decision == "admit" and actual_result == "failed",
            "measured_shortfall_admit": decision == "admit" and measured_free < r_mib,
            "margin_band_reject": False,
            "reject_while_alloc_succeeded": decision == "reject"
            and actual_result == "succeeded",
        })
        for margin in margins:
            if r_mib < 0 or measured_free < 0 or margin < 0:
                decision, reason = "reject", "invalid_request"
            elif measured_free - margin < r_mib:
                decision, reason = "reject", "measured_shortfall"
            else:
                decision, reason = "admit", "ok"
            rows.append({
                **base,
                "arm": "gate",
                "margin_mib": int(margin),
                "decision": decision,
                "reason": reason,
                "startup_failure": decision == "admit" and actual_result == "failed",
                "measured_shortfall_admit": decision == "admit" and measured_free < r_mib,
                "margin_band_reject": decision == "reject"
                and r_mib <= measured_free < r_mib + int(margin),
                "reject_while_alloc_succeeded": decision == "reject"
                and actual_result == "succeeded",
            })
    return rows


def normalize_decision_row(row: Mapping[str, Any]) -> Dict[str, Any]:
    return {
        "trial_id": str(row["trial_id"]),
        "arm": str(row["arm"]),
        "margin_mib": None
        if str(row["margin_mib"]).strip() == ""
        else int(str(row["margin_mib"])),
        "repeat": parse_int_value(row["repeat"]),
        "order": parse_int_value(row["order"]),
        "h_mib": parse_int_value(row["h_mib"]),
        "r_mib": parse_int_value(row["r_mib"]),
        "declared_free_mib": parse_int_value(row["declared_free_mib"]),
        "measured_free_mib": parse_int_value(row["measured_free_mib"]),
        "decision": str(row["decision"]),
        "reason": str(row["reason"]),
        "actual_alloc_result": str(row["actual_alloc_result"]),
        "startup_failure": parse_bool(row["startup_failure"]),
        "measured_shortfall_admit": parse_bool(row["measured_shortfall_admit"]),
        "margin_band_reject": parse_bool(row["margin_band_reject"]),
        "reject_while_alloc_succeeded": parse_bool(
            row["reject_while_alloc_succeeded"]
        ),
    }


def aggregate_typed(rows: Sequence[Mapping[str, Any]]) -> Dict[str, int]:
    return {
        "trials": len(rows),
        "admitted": sum(1 for row in rows if row["decision"] == "admit"),
        "rejected": sum(1 for row in rows if row["decision"] == "reject"),
        "startup_failures": sum(1 for row in rows if row["startup_failure"]),
        "measured_shortfall_admits": sum(
            1 for row in rows if row["measured_shortfall_admit"]
        ),
        "margin_band_rejects": sum(1 for row in rows if row["margin_band_reject"]),
        "reject_while_alloc_succeeded": sum(
            1 for row in rows if row["reject_while_alloc_succeeded"]
        ),
    }


def _compute_collect_components(
    raw_rows: Sequence[Mapping[str, str]],
    margins: Sequence[int],
) -> Dict[str, Any]:
    raw_list = [dict(row) for row in raw_rows]
    probe_rows = [row for row in raw_list if row.get("trial_kind") == "failure_probe"]
    grid_rows = [row for row in raw_list if row.get("trial_kind") == "grid"]
    decision_rows = derive_decisions_from_raw(grid_rows, margins)
    declared_rows = [row for row in decision_rows if row["arm"] == "declared_only"]
    gate_rows = [row for row in decision_rows if row["arm"] == "gate"]

    probe_oom = [
        row
        for row in probe_rows
        if row.get("actual_alloc_result") == "failed"
        and parse_int_value(row.get("actual_failure_code"), -1) == 2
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
        row
        for row in actual_failures
        if parse_int_value(row.get("actual_failure_code"), -1) == 2
    ]
    h0_control_failures = [
        row
        for row in grid_rows
        if parse_int_value(row.get("h_mib"), 0) == 0
        and row.get("actual_alloc_result") == "failed"
    ]
    h0_success_by_request = {
        parse_int_value(row["r_mib"])
        for row in grid_rows
        if parse_int_value(row.get("h_mib"), 0) == 0
        and row.get("actual_alloc_result") == "succeeded"
    }
    attributable_out_of_memory_failures = [
        row
        for row in out_of_memory_failures
        if parse_int_value(row["h_mib"]) > 0
        and parse_int_value(row["measured_free_mib"]) < parse_int_value(row["r_mib"])
        and parse_int_value(row["r_mib"]) in h0_success_by_request
    ]
    validity = {
        "failure_probe_count": len(probe_rows),
        "failure_probe_oom_count": len(probe_oom),
        "failure_probe_oom_observed": len(probe_rows) > 0
        and len(probe_oom) == len(probe_rows),
        "grid_trials": len(grid_rows),
        "decision_rows": len(decision_rows),
        "touch_pages_enabled": len(grid_rows) > 0
        and all(parse_bool(row.get("touch_pages", "false")) for row in grid_rows),
        "actual_allocation_failures": len(actual_failures),
        "actual_alloc_failures": len(alloc_failures),
        "actual_commit_failures": len(commit_failures),
        "actual_failure_observed": len(actual_failures) > 0,
        "actual_overcommit_successes": sum(
            1
            for row in grid_rows
            if row.get("actual_alloc_result") == "succeeded"
            and parse_int_value(row["r_mib"])
            > parse_int_value(row["measured_free_mib"])
        ),
    }
    native_validity = dict(validity)
    native_validity.update(
        {
            "actual_out_of_memory_failures": len(out_of_memory_failures),
            "attributable_out_of_memory_failures": len(
                attributable_out_of_memory_failures
            ),
            "h0_control_failures": len(h0_control_failures),
            "actual_out_of_memory_failure_observed": len(out_of_memory_failures) > 0,
            "attributable_out_of_memory_failure_observed": len(
                attributable_out_of_memory_failures
            )
            > 0,
        }
    )

    gate_by_margin: Dict[str, Dict[str, int]] = {}
    for margin in margins:
        selected = [row for row in gate_rows if int(row["margin_mib"]) == int(margin)]
        gate_by_margin[str(int(margin))] = aggregate_typed(selected)

    cells: List[Dict[str, Any]] = []
    grouped: Dict[Tuple[str, int, int, int], List[Dict[str, Any]]] = {}
    for row in decision_rows:
        margin_key = -1 if row["margin_mib"] is None else int(row["margin_mib"])
        key = (row["arm"], margin_key, int(row["h_mib"]), int(row["r_mib"]))
        grouped.setdefault(key, []).append(row)
    for key in sorted(grouped):
        arm, margin_key, h_mib, r_mib = key
        cells.append(
            {
                "arm": arm,
                "margin_mib": None if margin_key < 0 else margin_key,
                "h_mib": h_mib,
                "r_mib": r_mib,
                **aggregate_typed(grouped[key]),
            }
        )

    admitted_by_trial: Dict[str, Dict[int, bool]] = {}
    for row in gate_rows:
        admitted_by_trial.setdefault(row["trial_id"], {})[int(row["margin_mib"])] = (
            row["decision"] == "admit"
        )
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

    declared_aggregate = aggregate_typed(declared_rows)
    declared_startup = declared_aggregate["startup_failures"]
    default_margin_key = "512" if "512" in gate_by_margin else None
    gate_default_startup = (
        gate_by_margin[default_margin_key]["startup_failures"]
        if default_margin_key is not None
        else None
    )
    criteria = [
        {
            "name": "gate_never_admits_below_measured_free",
            "holds": all(not row["measured_shortfall_admit"] for row in gate_rows),
            "observed": sum(
                1 for row in gate_rows if row["measured_shortfall_admit"]
            ),
        },
        {
            "name": "declared_only_exposes_measured_shortfall_admits",
            "holds": declared_aggregate["measured_shortfall_admits"] > 0,
            "observed": declared_aggregate["measured_shortfall_admits"],
        },
        {
            "name": "gate_default_margin_startup_failures_not_above_declared_only",
            "holds": gate_default_startup is not None
            and gate_default_startup <= declared_startup,
            "observed": {
                "declared_only_startup_failures": declared_startup,
                "gate_512_startup_failures": gate_default_startup,
            },
        },
        {
            "name": "gate_admissions_non_increasing_with_margin",
            "holds": len(violations) == 0,
            "observed": {
                "axes": axes,
                "violations": len(violations),
                "examples": violations[:5],
            },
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
    ]
    native_criteria = list(criteria) + [
        {
            "name": "actual_out_of_memory_failure_observed",
            "holds": native_validity["actual_out_of_memory_failure_observed"],
            "observed": {
                "out_of_memory_failures": len(out_of_memory_failures),
                "actual_failures": len(actual_failures),
            },
        },
        {
            "name": "attributable_out_of_memory_failure_observed",
            "holds": native_validity["attributable_out_of_memory_failure_observed"],
            "observed": {
                "attributable_out_of_memory_failures": len(
                    attributable_out_of_memory_failures
                ),
                "h0_control_failures": len(h0_control_failures),
                "out_of_memory_failures": len(out_of_memory_failures),
            },
        },
    ]
    return {
        "schema": "single-node-gate-summary/v1",
        "margins_mib": [int(margin) for margin in margins],
        "validity": native_validity,
        "declared_only": declared_aggregate,
        "gate": gate_by_margin,
        "cells": cells,
        "criteria": native_criteria,
        "actual_startup_failure_observed": native_validity[
            "actual_failure_observed"
        ],
    }


PROBE_VALIDITY_KEYS = (
    "failure_probe_count",
    "failure_probe_oom_count",
    "failure_probe_oom_observed",
    "grid_trials",
    "decision_rows",
    "touch_pages_enabled",
    "actual_allocation_failures",
    "actual_alloc_failures",
    "actual_commit_failures",
    "actual_failure_observed",
    "actual_overcommit_successes",
)
LEGACY_V1_VALIDITY_KEYS = (
    "failure_probe_count",
    "failure_probe_oom_count",
    "failure_probe_oom_observed",
    "grid_trials",
    "decision_rows",
    "actual_allocation_failures",
    "actual_overcommit_successes",
)
LEGACY_V1_CRITERIA_NAMES = (
    "gate_never_admits_below_measured_free",
    "declared_only_exposes_measured_shortfall_admits",
    "gate_default_margin_startup_failures_not_above_declared_only",
    "gate_admissions_non_increasing_with_margin",
    "failure_probe_returns_out_of_memory",
)
PROBE_CRITERIA_NAMES = LEGACY_V1_CRITERIA_NAMES + ("actual_failure_observed",)


def compute_collect_summary(
    raw_rows: Sequence[Mapping[str, str]],
    margins: Sequence[int],
    profile: str = "v2_probe",
) -> Dict[str, Any]:
    components = _compute_collect_components(raw_rows, margins)
    if profile == "native_v2":
        return components
    criteria_by_name = {item["name"]: item for item in components["criteria"]}
    if profile == "v2_probe":
        return {
            **components,
            "validity": {
                key: components["validity"][key] for key in PROBE_VALIDITY_KEYS
            },
            "criteria": [
                criteria_by_name[name] for name in PROBE_CRITERIA_NAMES
            ],
        }
    if profile == "v1_legacy":
        return {
            **components,
            "validity": {
                key: components["validity"][key]
                for key in LEGACY_V1_VALIDITY_KEYS
            },
            "criteria": [
                criteria_by_name[name] for name in LEGACY_V1_CRITERIA_NAMES
            ],
        }
    raise RenderError("unknown collect summary profile: %s" % profile)


def compute_probe_summary(
    raw_rows: Sequence[Mapping[str, str]],
    margins: Sequence[int],
) -> Dict[str, Any]:
    return compute_collect_summary(raw_rows, margins, profile="v2_probe")


def compute_cluster_gate_summary(
    raw_rows: Sequence[Mapping[str, str]],
    gate_margin_mib: int = 512,
) -> Dict[str, Any]:
    row_list: List[Dict[str, Any]] = []
    for raw in raw_rows:
        row = dict(raw)
        row["margin_mib"] = parse_int_value(row.get("margin_mib"), 0)
        row["r_mib"] = parse_int_value(row.get("r_mib"), 0)
        row["h_mib"] = parse_int_value(row.get("h_mib"), 0)
        row["measured_free_mib"] = parse_int_value(
            row.get("measured_free_mib"), 0
        )
        row["declared_free_mib"] = parse_int_value(
            row.get("declared_free_mib"), 0
        )
        row_list.append(row)

    declared = [row for row in row_list if row["arm"] == "declared_only"]
    gate = [row for row in row_list if row["arm"] == "gate"]

    unexpected_declared = [
        row
        for row in declared
        if row["decision"] != "admitted" or row["binding"] != "bound"
    ]
    declared_shortfall = [
        row for row in declared if row["measured_free_mib"] < row["r_mib"]
    ]
    declared_shortfall_failures = [
        row for row in declared_shortfall if row["startup_result"] == "failed"
    ]
    declared_shortfall_oom_failures = [
        row
        for row in declared_shortfall_failures
        if parse_int_value(row.get("failure_code"), -2) == 2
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
        "declared_only_shortfall_out_of_memory_failures": len(
            declared_shortfall_oom_failures
        ),
        "declared_only_shortfall_failure_codes": failure_codes,
        "actual_startup_failure_observed": len(declared_shortfall_oom_failures)
        > 0,
    }
    gate_mismatch: List[Dict[str, Any]] = []
    for row in gate:
        expected_reject = row["measured_free_mib"] - gate_margin_mib < row["r_mib"]
        if expected_reject:
            ok = (
                row["decision"] == "rejected"
                and row["binding"] == "unbound"
                and row.get("scheduler_reason") == "measured_shortfall"
            )
        else:
            ok = row["decision"] == "admitted" and row["binding"] == "bound"
        if not ok:
            gate_mismatch.append(row)

    def arm_counts(arm_rows: Sequence[Mapping[str, Any]]) -> Dict[str, Any]:
        return {
            "trials": len(arm_rows),
            "admitted": sum(
                1 for row in arm_rows if row["decision"] == "admitted"
            ),
            "rejected": sum(
                1 for row in arm_rows if row["decision"] == "rejected"
            ),
            "startup_succeeded": sum(
                1 for row in arm_rows if row["startup_result"] == "succeeded"
            ),
            "startup_failures": sum(
                1 for row in arm_rows if row["startup_result"] == "failed"
            ),
            "not_started": sum(
                1 for row in arm_rows if row["startup_result"] == "not_started"
            ),
            "measured_shortfall_admits": sum(
                1
                for row in arm_rows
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
            )
            and any(
                row["measured_free_mib"] - gate_margin_mib < row["r_mib"]
                for row in gate
            ),
            "observed": sum(
                1
                for row in gate
                if row["measured_free_mib"] - gate_margin_mib < row["r_mib"]
            ),
        },
        {
            "name": "gate_has_no_measured_shortfall_admits",
            "holds": all(
                row["measured_free_mib"] - gate_margin_mib >= row["r_mib"]
                for row in gate
                if row["decision"] == "admitted"
            ),
            "observed": sum(
                1
                for row in gate
                if row["decision"] == "admitted"
                and row["measured_free_mib"] - gate_margin_mib < row["r_mib"]
            ),
        },
        {
            "name": "declared_only_exposes_startup_failure_at_measured_shortfall",
            "holds": len(declared_shortfall_oom_failures) > 0,
            "observed": {
                "declared_only_shortfall_trials": len(declared_shortfall),
                "declared_only_shortfall_failures": len(
                    declared_shortfall_failures
                ),
                "out_of_memory_failures": len(declared_shortfall_oom_failures),
                "failure_codes": failure_codes,
            },
        },
        {
            "name": "gate_admitted_trials_start_successfully",
            "holds": len(admitted_gate) > 0
            and len(gate_admitted_failures) == 0,
            "observed": {
                "admitted": len(admitted_gate),
                "startup_succeeded": sum(
                    1
                    for row in admitted_gate
                    if row["startup_result"] == "succeeded"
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
        "actual_startup_failure_observed": validity[
            "actual_startup_failure_observed"
        ],
    }


def compute_lease_summary(
    raw_rows: Sequence[Mapping[str, str]],
) -> Dict[str, Any]:
    row_list = [dict(row) for row in raw_rows]
    timer = [row for row in row_list if row["arm"] == "timer_only"]
    evidence = [row for row in row_list if row["arm"] == "evidence_gated"]

    def count(rows_in_arm: Sequence[Mapping[str, str]], field: str) -> int:
        return sum(1 for row in rows_in_arm if parse_bool(row.get(field)))

    def timing_valid(row: Mapping[str, str]) -> bool:
        keys = (
            "delete_requested_ms",
            "probe_offset_ms",
            "pod_gone_ms",
            "device_released_ms",
            "lease_release_ms",
        )
        return all(parse_int_value(row.get(key), 0) > 0 for key in keys)

    def capacity_unique(row: Mapping[str, str]) -> bool:
        before = parse_int_value(row.get("revision_before_duplicate"), 0)
        after = parse_int_value(row.get("revision_after_duplicate"), 0)
        replay_ok = row.get("arm") != "evidence_gated" or parse_bool(
            row.get("complete_replay_replayed")
        )
        return (
            parse_bool(row.get("post_release_reserve_ok"))
            and parse_bool(row.get("post_release_second_reserve_rejected"))
            and parse_bool(row.get("duplicate_complete_rejected"))
            and replay_ok
            and before == after
        )

    def evidence_timing_valid(row: Mapping[str, str]) -> bool:
        return (
            timing_valid(row)
            and parse_int_value(row.get("evidence_sent_ms"), 0)
            >= parse_int_value(row.get("pod_gone_ms"), 0)
            and parse_int_value(row.get("evidence_sent_ms"), 0)
            >= parse_int_value(row.get("device_released_ms"), 0)
            and parse_int_value(row.get("lease_release_ms"), 0)
            >= parse_int_value(row.get("pod_gone_ms"), 0)
            and parse_int_value(row.get("lease_release_ms"), 0)
            >= parse_int_value(row.get("device_released_ms"), 0)
        )

    criteria = [
        {
            "name": "timer_only_reuses_capacity_before_device_release",
            "holds": len(timer) > 0
            and count(timer, "premature_reuse") == len(timer)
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
            "holds": len(row_list) > 0
            and all(capacity_unique(row) for row in row_list),
            "observed": sum(1 for row in row_list if capacity_unique(row)),
        },
        {
            "name": "evidence_release_waits_for_pod_and_device",
            "holds": len(evidence) > 0
            and all(evidence_timing_valid(row) for row in evidence),
            "observed": {
                "trials": len(evidence),
                "valid": sum(
                    1 for row in evidence if evidence_timing_valid(row)
                ),
            },
        },
        {
            "name": "timer_release_precedes_device_release",
            "holds": len(timer) > 0
            and all(
                timing_valid(row)
                and parse_int_value(row.get("lease_release_ms"), 0)
                < parse_int_value(row.get("device_released_ms"), 0)
                for row in timer
            ),
            "observed": sum(
                1
                for row in timer
                if timing_valid(row)
                and parse_int_value(row.get("lease_release_ms"), 0)
                < parse_int_value(row.get("device_released_ms"), 0)
            ),
        },
        {
            "name": "probe_occurs_while_device_is_held",
            "holds": len(row_list) > 0
            and all(
                parse_bool(row.get("probe_pod_present"))
                and not parse_bool(row.get("probe_device_released"))
                and parse_int_value(row.get("probe_measured_used_mib"), 0)
                >= parse_int_value(row.get("baseline_used_mib"), 0)
                + parse_int_value(row.get("workload_request_mib"), 0) // 2
                for row in row_list
            ),
            "observed": sum(
                1
                for row in row_list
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
            "missing_evidence_blocked": count(
                evidence, "missing_evidence_blocked"
            ),
            "partial_evidence_blocked": count(
                evidence, "partial_evidence_blocked"
            ),
            "capacity_unique": sum(
                1 for row in evidence if capacity_unique(row)
            ),
        },
        "criteria": criteria,
    }


def probe_platform_label(metadata: Mapping[str, Any], results_dir: Path) -> str:
    platform_raw = str(metadata.get("platform", ""))
    if platform_raw == "win32":
        return "Windows/WDDM"
    if platform_raw == "linux":
        marker = (results_dir.name + " " + str(metadata.get("output_dir", ""))).lower()
        if "wsl" in marker:
            return "WSL2"
        return "Linux"
    return platform_raw


def matches_known_touch_probe_erratum(
    metadata: Mapping[str, Any],
    metadata_margins: Sequence[int],
    summary_margins: Sequence[int],
    expected_decision_rows: int,
    actual_decision_rows: int,
    grid_trial_count: int,
    failure_probe_count: int,
) -> bool:
    """Match the exact frozen V2 metadata mismatch documented in RESULTS.md.

    The two frozen touch probes recorded expected.decision_rows=2 and
    grid.margins_mib=[512], while their raw rows, decisions.csv, and summary
    contain one grid trial, six decision rows, and five summary margins.
    Raw rows, decisions, and summary are authoritative; only this exact legacy
    signature is accepted and new runs must keep metadata consistent.
    """
    if not is_legacy_metadata_shape(metadata):
        return False
    if metadata.get("protocol") != "v2-touch":
        return False
    return (
        list(metadata_margins)
        == KNOWN_TOUCH_PROBE_ERRATUM["metadata_margins_mib"]
        and list(summary_margins)
        == KNOWN_TOUCH_PROBE_ERRATUM["summary_margins_mib"]
        and expected_decision_rows
        == KNOWN_TOUCH_PROBE_ERRATUM["expected_decision_rows"]
        and actual_decision_rows == KNOWN_TOUCH_PROBE_ERRATUM["decision_rows"]
        and grid_trial_count == KNOWN_TOUCH_PROBE_ERRATUM["grid_trials"]
        and failure_probe_count == KNOWN_TOUCH_PROBE_ERRATUM["failure_probes"]
    )


def validate_touch_probe(
    summary: Mapping[str, Any],
    metadata: Mapping[str, Any],
    decisions: Sequence[Mapping[str, str]],
    raw_rows: Sequence[Mapping[str, str]],
    results_dir: Path,
) -> Dict[str, Any]:
    provenance = validate_provenance(metadata, results_dir)
    require(
        summary.get("schema") == "single-node-gate-summary/v1",
        "unexpected probe summary schema: %r" % summary.get("schema"),
    )
    require(
        metadata.get("schema") == "single-node-collect-metadata/v1",
        "unexpected probe metadata schema: %r" % metadata.get("schema"),
    )
    require(
        metadata.get("kind") == "collect",
        "probe metadata kind is not collect: %r" % metadata.get("kind"),
    )
    require(
        metadata.get("status") == "complete",
        "probe metadata status is not complete: %r" % metadata.get("status"),
    )
    require(
        metadata.get("protocol") == "v2-touch",
        "probe metadata protocol is not v2-touch: %r" % metadata.get("protocol"),
    )
    grid = metadata.get("grid")
    require(isinstance(grid, dict), "probe metadata is missing grid")
    require(
        parse_bool(grid.get("touch_pages")),
        "probe metadata does not enable page touching",
    )
    require(
        parse_bool(grid.get("require_actual_failure")),
        "probe metadata does not require an actual failure",
    )

    probe_rows = [row for row in raw_rows if row.get("trial_kind") == "failure_probe"]
    grid_rows = [row for row in raw_rows if row.get("trial_kind") == "grid"]
    require(
        len(grid_rows) == 1,
        "touch probe must record exactly one physical grid trial",
    )
    require(len(probe_rows) == 2, "touch probe must record two failure probes")
    expected = metadata.get("expected")
    require(isinstance(expected, dict), "probe metadata is missing expected counts")
    require(
        parse_int_value(expected.get("grid_trials"), -1) == len(grid_rows),
        "probe metadata expected grid_trials does not match raw rows",
    )
    require(
        parse_int_value(expected.get("failure_probes"), -1) == len(probe_rows),
        "probe metadata expected failure_probes does not match raw rows",
    )

    grid_row = grid_rows[0]
    hidden_mib = parse_int_value(grid_row["h_mib"])
    request_mib = parse_int_value(grid_row["r_mib"])
    meta_hidden = [int(value) for value in grid.get("hidden_mib", [])]
    meta_requests = [int(value) for value in grid.get("request_mib", [])]
    meta_repeats = parse_int_value(grid.get("repeats"), -1)
    require(
        meta_hidden == [hidden_mib] and meta_requests == [request_mib]
        and meta_repeats == 1,
        "probe metadata grid does not describe the recorded cell",
    )

    summary_margins = [int(value) for value in summary.get("margins_mib", [])]
    require(bool(summary_margins), "probe summary is missing margins_mib")
    meta_margins = [int(value) for value in grid.get("margins_mib", [])]
    require(bool(meta_margins), "probe metadata is missing margins_mib")
    require(
        all(margin in summary_margins for margin in meta_margins),
        "probe metadata margin is absent from summary margins",
    )
    expected_decision_rows = parse_int_value(
        expected.get("decision_rows"), -1
    )
    require(
        expected_decision_rows == len(grid_rows) * (1 + len(meta_margins)),
        "probe metadata expected decision_rows does not match its grid",
    )
    metadata_erratum: Optional[str] = None
    metadata_disagrees = (
        meta_margins != summary_margins
        or expected_decision_rows != len(decisions)
    )
    if metadata_disagrees:
        require(
            matches_known_touch_probe_erratum(
                metadata,
                meta_margins,
                summary_margins,
                expected_decision_rows,
                len(decisions),
                len(grid_rows),
                len(probe_rows),
            ),
            "probe metadata disagrees with raw, decisions, and summary: "
            "metadata margins %r and expected decision_rows %d vs summary "
            "margins %r and %d decision rows"
            % (
                meta_margins,
                expected_decision_rows,
                summary_margins,
                len(decisions),
            ),
        )
        metadata_erratum = KNOWN_TOUCH_PROBE_ERRATUM_MARKER

    failure_probe_mib = parse_int_value(grid.get("failure_probe_mib"), -1)
    require(
        all(
            parse_int_value(row["r_mib"]) == failure_probe_mib
            for row in probe_rows
        ),
        "probe rows do not match metadata failure_probe_mib",
    )
    require(
        parse_int_value(grid_row["measured_free_mib"]) < request_mib,
        "touch probe grid cell is not a measured-shortfall cell",
    )
    require(
        parse_bool(grid_row["touch_pages"]),
        "touch probe grid row does not record page touching",
    )
    allocation_result = str(grid_row["actual_alloc_result"])
    require(
        allocation_result in ("succeeded", "failed"),
        "unexpected allocation result in probe raw row",
    )
    committed_mib = parse_int_value(grid_row["committed_mib"], -1)
    require(
        0 <= committed_mib <= request_mib,
        "probe committed_mib is outside the request",
    )
    if allocation_result == "succeeded":
        require(
            committed_mib == request_mib,
            "succeeded touch probe did not commit the full request",
        )

    recomputed = compute_probe_summary(raw_rows, summary_margins)
    for key in (
        "validity",
        "declared_only",
        "gate",
        "cells",
        "criteria",
        "actual_startup_failure_observed",
    ):
        require(
            summary.get(key) == recomputed[key],
            "probe summary %s differs from raw measurements" % key,
        )

    require(
        len(decisions) == recomputed["validity"]["decision_rows"],
        "probe decision row count differs from raw measurements",
    )
    derived = derive_decisions_from_raw(grid_rows, summary_margins)
    derived_by_key = {
        (row["trial_id"], row["arm"], row["margin_mib"]): row for row in derived
    }
    csv_by_key: Dict[Tuple[str, str, Any], Dict[str, Any]] = {}
    for row in decisions:
        normalized = normalize_decision_row(row)
        key = (
            normalized["trial_id"],
            normalized["arm"],
            normalized["margin_mib"],
        )
        require(key not in csv_by_key, "duplicate decision row key: %r" % (key,))
        csv_by_key[key] = normalized
    require(
        set(derived_by_key) == set(csv_by_key),
        "probe decisions do not match decisions derived from raw measurements",
    )
    for key, expected_row in derived_by_key.items():
        require(
            csv_by_key[key] == expected_row,
            "probe decision row %r differs from raw measurements" % (key,),
        )

    validity = recomputed["validity"]
    gpu = metadata.get("gpu")
    require(isinstance(gpu, dict), "probe metadata is missing gpu")
    require(bool(gpu.get("name")), "probe metadata is missing gpu name")
    require(bool(gpu.get("driver_version")), "probe metadata is missing driver version")
    actual_failure = bool(validity["actual_failure_observed"])
    failure_code = parse_int_value(grid_row.get("actual_failure_code"), -1)
    platform_valid = actual_failure and failure_code == 2
    require(
        validity["failure_probe_oom_observed"],
        "probe failure probes did not all return out-of-memory",
    )

    return {
        "label": probe_platform_label(metadata, results_dir),
        "source": results_dir.as_posix(),
        "hidden_mib": hidden_mib,
        "request_mib": request_mib,
        "touch_pages": True,
        "measured_free_mib": parse_int_value(grid_row["measured_free_mib"]),
        "allocation_result": allocation_result,
        "committed_mib": committed_mib,
        "actual_failure": actual_failure,
        "platform_valid": platform_valid,
        "failure_probe_count": int(validity["failure_probe_count"]),
        "failure_probe_out_of_memory_count": int(
            validity["failure_probe_oom_count"]
        ),
        "failure_probe_mib": failure_probe_mib,
        "gpu_name": str(gpu.get("name")),
        "driver_version": str(gpu.get("driver_version")),
        "metadata_erratum": metadata_erratum,
        "provenance": provenance,
    }


def load_touch_probe(results_dir: Path, root: Path) -> Dict[str, Any]:
    require(results_dir.is_dir(), "probe directory does not exist: %s" % results_dir)
    summary = load_json(results_dir / "summary.json")
    metadata = load_json(results_dir / "metadata.json")
    decisions = load_decisions(results_dir / "decisions.csv")
    raw_rows = load_raw_measurements(
        results_dir / "raw_measurements.csv", require_version_two=True
    )
    probe = validate_touch_probe(summary, metadata, decisions, raw_rows, results_dir)
    probe["source"] = display_path(results_dir, root)
    return probe


def validate_probe_set(probes: Sequence[Dict[str, Any]]) -> None:
    require(
        len(probes) == len(PLATFORM_LABEL_ORDER),
        "expected exactly the two recorded touch probes",
    )
    labels = [probe["label"] for probe in probes]
    require(
        sorted(labels) == sorted(PLATFORM_LABEL_ORDER),
        "touch probe labels must be %s" % " and ".join(PLATFORM_LABEL_ORDER),
    )
    require(
        len({probe["gpu_name"] for probe in probes}) == 1,
        "touch probes disagree on GPU model",
    )
    require(
        len({probe["driver_version"] for probe in probes}) == 1,
        "touch probes disagree on driver version",
    )
    require(
        len({(probe["hidden_mib"], probe["request_mib"]) for probe in probes}) == 1,
        "touch probes must share one hidden/request cell",
    )
    require(
        len({probe["failure_probe_count"] for probe in probes}) == 1,
        "touch probes disagree on failure probe count",
    )
    require(
        len({probe["failure_probe_mib"] for probe in probes}) == 1,
        "touch probes disagree on failure probe size",
    )


def render_platform_numbers(
    probes: Sequence[Dict[str, Any]],
    source_label: str,
) -> str:
    windows = next(probe for probe in probes if probe["label"] == "Windows/WDDM")
    windows_subsystem = next(probe for probe in probes if probe["label"] == "WSL2")
    invalid_count = sum(1 for probe in probes if not probe["platform_valid"])
    values = [
        ("platformValidityWindowsLabel", latex_escape(windows["label"])),
        ("platformValidityWindowsSubsystemLabel", latex_escape(windows_subsystem["label"])),
        (
            "platformValidityGraphicsProcessor",
            latex_escape(short_gpu_label(windows["gpu_name"])),
        ),
        ("platformValidityDriverVersion", latex_escape(windows["driver_version"])),
        ("platformValidityCanaryHiddenMib", windows["hidden_mib"]),
        ("platformValidityCanaryRequestMib", windows["request_mib"]),
        (
            "platformValidityWindowsMeasuredFreeMib",
            windows["measured_free_mib"],
        ),
        (
            "platformValidityWindowsSubsystemMeasuredFreeMib",
            windows_subsystem["measured_free_mib"],
        ),
        ("platformValidityWindowsCommittedMib", windows["committed_mib"]),
        ("platformValidityWindowsSubsystemCommittedMib", windows_subsystem["committed_mib"]),
        (
            "platformValidityWindowsResult",
            latex_escape(windows["allocation_result"]),
        ),
        (
            "platformValidityWindowsSubsystemResult",
            latex_escape(windows_subsystem["allocation_result"]),
        ),
        (
            "platformValidityWindowsActualFailure",
            "true" if windows["actual_failure"] else "false",
        ),
        (
            "platformValidityWindowsSubsystemActualFailure",
            "true" if windows_subsystem["actual_failure"] else "false",
        ),
        (
            "platformValidityWindowsPlatformValid",
            "true" if windows["platform_valid"] else "false",
        ),
        (
            "platformValidityWindowsSubsystemPlatformValid",
            "true" if windows_subsystem["platform_valid"] else "false",
        ),
        ("platformValidityFailureProbeCount", windows["failure_probe_count"]),
        ("platformValidityFailureProbeMib", windows["failure_probe_mib"]),
        ("platformValidityPlatformCount", len(probes)),
        ("platformValidityInvalidPlatformCount", invalid_count),
        ("platformValidityClaimGradePlatform", "native Linux single-GPU host"),
    ]
    lines = provenance_lines(source_label)
    for name, value in values:
        lines.append("\\newcommand{\\%s}{%s}" % (name, value))
    return "\n".join(lines) + "\n"


def render_platform_table(
    probes: Sequence[Dict[str, Any]],
    source_label: str,
) -> str:
    invalid_labels = [
        probe["label"] for probe in probes if not probe["platform_valid"]
    ]
    valid_labels = [probe["label"] for probe in probes if probe["platform_valid"]]
    if not invalid_labels:
        outcome_sentence = (
            "All %d probed platforms passed the platform-validity gate." % len(probes)
        )
    elif not valid_labels:
        outcome_sentence = (
            "All %d probed platforms committed the request without an actual "
            "failure, so all fail the platform-validity gate." % len(probes)
        )
    else:
        outcome_sentence = "%s failed the platform-validity gate; %s passed it." % (
            ", ".join(invalid_labels),
            ", ".join(valid_labels),
        )
    all_probes_oom = all(
        probe["failure_probe_count"] > 0
        and probe["failure_probe_out_of_memory_count"] == probe["failure_probe_count"]
        for probe in probes
    )
    probe_sentence = ""
    if all_probes_oom:
        probe_sentence = (
            " Each probe also ran %d oversized (%d~MiB) validity probes that "
            "returned out-of-memory."
            % (probes[0]["failure_probe_count"], probes[0]["failure_probe_mib"])
        )
    caption = (
        "Platform-validity canary after page touching. Each probe ran one "
        "measured-shortfall cell with page touching enabled. A platform is valid "
        "for the out-of-memory claim only when the shortfall cell produces an "
        "actual allocation or commit failure. "
        + outcome_sentence
        + probe_sentence
    )
    lines = provenance_lines(source_label) + [
        "\\begin{table}[t]",
        "\\centering",
        "\\small",
        "\\setlength{\\tabcolsep}{4pt}",
        "\\caption{%s}" % caption,
        "\\label{tab:single-node-platform-validity}",
        "\\begin{tabular}{@{}lrrcrlrcc@{}}",
        "\\toprule",
        "Platform & \\shortstack{H\\\\(MiB)} & \\shortstack{R\\\\(MiB)} & "
        "Touch & \\shortstack{Measured\\\\free (MiB)} & Result & "
        "\\shortstack{Committed\\\\(MiB)} & \\shortstack{Actual\\\\failure} & "
        "\\shortstack{Platform\\\\valid} \\\\",
        "\\midrule",
    ]
    for probe in probes:
        lines.append(
            "%s & %d & %d & %s & %d & \\texttt{%s} & %d & \\texttt{%s} & "
            "\\texttt{%s} \\\\"
            % (
                latex_escape(probe["label"]),
                probe["hidden_mib"],
                probe["request_mib"],
                "yes" if probe["touch_pages"] else "no",
                probe["measured_free_mib"],
                latex_escape(probe["allocation_result"]),
                probe["committed_mib"],
                "true" if probe["actual_failure"] else "false",
                "true" if probe["platform_valid"] else "false",
            )
        )
    lines.extend([
        "\\bottomrule",
        "\\end{tabular}",
        "\\end{table}",
    ])
    return "\n".join(lines) + "\n"


def render_platform_statement(
    probes: Sequence[Dict[str, Any]],
    source_label: str,
) -> str:
    windows = next(probe for probe in probes if probe["label"] == "Windows/WDDM")
    windows_subsystem = next(probe for probe in probes if probe["label"] == "WSL2")
    invalid_labels = [
        probe["label"] for probe in probes if not probe["platform_valid"]
    ]
    if len(invalid_labels) == len(probes):
        verdict = (
            "Neither platform produced an actual allocation or commit failure in "
            "the shortfall cell, so the canary failed the platform-validity gate "
            "on both platforms; memory overcommit let the request commit below "
            "measured free memory even after pages were written. This is not a "
            "mechanism success, and no claim-grade grid was run on either platform."
        )
    elif invalid_labels:
        verdict = (
            "%s failed the platform-validity gate; the canary is not a mechanism "
            "success on those platforms, and no claim-grade grid was run there."
            % ", ".join(invalid_labels)
        )
    else:
        verdict = (
            "All probed platforms produced an actual failure in the shortfall "
            "cell and passed the platform-validity gate."
        )
    body = (
        "After the V1 allocate-only collect run, a page-touch platform canary ran "
        "the shortfall cell $H=\\platformValidityCanaryHiddenMib$~MiB, "
        "$R=\\platformValidityCanaryRequestMib$~MiB with page touching enabled "
        "once on \\platformValidityWindowsLabel{} and once under "
        "\\platformValidityWindowsSubsystemLabel{} on the same "
        "\\platformValidityGraphicsProcessor{} (driver "
        "\\platformValidityDriverVersion{}). On "
        "\\platformValidityWindowsLabel{} the allocation result was "
        "\\texttt{\\platformValidityWindowsResult}, measured free memory was "
        "\\platformValidityWindowsMeasuredFreeMib~MiB, committed memory was "
        "\\platformValidityWindowsCommittedMib~MiB, and \\texttt{actual\\_failure} "
        "was \\texttt{\\platformValidityWindowsActualFailure}; on "
        "\\platformValidityWindowsSubsystemLabel{} the allocation result was "
        "\\texttt{\\platformValidityWindowsSubsystemResult}, measured free memory "
        "was \\platformValidityWindowsSubsystemMeasuredFreeMib~MiB, committed "
        "memory was \\platformValidityWindowsSubsystemCommittedMib~MiB, and "
        "\\texttt{actual\\_failure} was "
        "\\texttt{\\platformValidityWindowsSubsystemActualFailure}. In every run, "
        "\\platformValidityFailureProbeCount{} oversized "
        "(\\platformValidityFailureProbeMib~MiB) validity probes returned CUDA "
        "error code 2. "
        + verdict
        + " The claim-grade experiment requires a "
        "\\platformValidityClaimGradePlatform{} and has not yet been run; the "
        "cluster phase remains unrun. Probe summaries and raw measurements are in "
        "\\texttt{experiments/single-node/}; this statement and the table are "
        "generated by \\texttt{experiments/single-node/render\\_results.py}."
    )
    lines = provenance_lines(source_label)
    lines.append(body)
    return "\n".join(lines) + "\n"


def build_platform_validity_files(
    probe_dirs: Sequence[Path],
    root: Path,
) -> Dict[str, str]:
    probes = [load_touch_probe(probe_dir, root) for probe_dir in probe_dirs]
    validate_probe_set(probes)
    ordered = [
        next(probe for probe in probes if probe["label"] == label)
        for label in PLATFORM_LABEL_ORDER
    ]
    source_label = " and ".join(probe["source"] for probe in ordered)
    return {
        PLATFORM_NUMBERS_FILE: render_platform_numbers(ordered, source_label),
        PLATFORM_STATEMENT_FILE: render_platform_statement(ordered, source_label),
        PLATFORM_TABLE_FILE: render_platform_table(ordered, source_label),
    }


def compute_negative_metrics(
    data: Mapping[str, Any],
    raw_rows: Sequence[Mapping[str, str]],
) -> Dict[str, Any]:
    margins = sorted(int(value) for value in data["margins"])
    gate = data["gate"]
    declared = data["declared"]
    declared_startup = int(declared["startup_failures"])
    per_margin: List[Dict[str, Any]] = []
    for margin in margins:
        entry = gate[margin]
        rejected = int(entry["rejected"])
        rejected_while_succeeded = int(entry["reject_while_alloc_succeeded"])
        fraction = (
            float(rejected_while_succeeded) / float(rejected)
            if rejected > 0
            else 0.0
        )
        per_margin.append(
            {
                "margin_mib": margin,
                "gate_rejected": rejected,
                "rejected_while_alloc_succeeded": rejected_while_succeeded,
                "false_reject_fraction": fraction,
                "prevented_startup_failures": declared_startup
                - int(entry["startup_failures"]),
                "gate_startup_failures": int(entry["startup_failures"]),
            }
        )
    default_margin = (
        DEFAULT_MARGIN_MIB if DEFAULT_MARGIN_MIB in margins else margins[0]
    )
    by_margin = {item["margin_mib"]: item for item in per_margin}
    default_entry = by_margin[default_margin]
    first_entry = by_margin[margins[0]]
    last_entry = by_margin[margins[-1]]
    grid_rows = [
        row for row in raw_rows if row.get("trial_kind") == "grid"
    ]
    require(bool(grid_rows), "negative metrics require grid rows")
    baseline_used = [
        parse_int_value(row["baseline_used_mib"]) for row in grid_rows
    ]
    measured_free = [
        parse_int_value(row["measured_free_mib"]) for row in grid_rows
    ]
    cu_free = [parse_int_value(row["cu_free_mib"]) for row in grid_rows]
    differences = [
        cu_value - measured_value
        for cu_value, measured_value in zip(cu_free, measured_free)
    ]
    return {
        "grid_trial_count": len(grid_rows),
        "declared_startup_failures": declared_startup,
        "default_margin_mib": default_margin,
        "gate_default_startup_failures": int(
            default_entry["gate_startup_failures"]
        ),
        "prevented_startup_failures_default_margin": int(
            default_entry["prevented_startup_failures"]
        ),
        "false_reject_fraction_default_margin": float(
            default_entry["false_reject_fraction"]
        ),
        "false_reject_numerator_default_margin": int(
            default_entry["rejected_while_alloc_succeeded"]
        ),
        "false_reject_denominator_default_margin": int(
            default_entry["gate_rejected"]
        ),
        "false_reject_fraction_min_margin": float(
            first_entry["false_reject_fraction"]
        ),
        "false_reject_fraction_max_margin": float(
            last_entry["false_reject_fraction"]
        ),
        "baseline_used_min_mib": min(baseline_used),
        "baseline_used_max_mib": max(baseline_used),
        "baseline_used_drift_mib": max(baseline_used) - min(baseline_used),
        "cu_free_min_mib": min(cu_free),
        "cu_free_max_mib": max(cu_free),
        "measured_free_min_mib": min(measured_free),
        "measured_free_max_mib": max(measured_free),
        "cu_mem_get_info_max_overstatement_mib": max(differences),
        "cu_mem_get_info_min_difference_mib": min(differences),
        "cu_mem_get_info_max_absolute_difference_mib": max(
            abs(value) for value in differences
        ),
        "cu_mem_get_info_overstatement_trial_count": sum(
            1 for value in differences if value > 0
        ),
        "order_min": min(
            parse_int_value(row["order"]) for row in grid_rows
        ),
        "order_max": max(
            parse_int_value(row["order"]) for row in grid_rows
        ),
        "per_margin": per_margin,
    }


def format_fraction(value: float) -> str:
    return "%.3f" % value


def render_negative_numbers(
    metrics: Mapping[str, Any],
    source_label: str,
    raw_measurement_digest: str = "",
) -> str:
    values = [
        ("collectNegativeGridTrialCount", metrics["grid_trial_count"]),
        (
            "collectNegativeDeclaredStartupFailures",
            metrics["declared_startup_failures"],
        ),
        (
            "collectNegativeDefaultMarginMib",
            metrics["default_margin_mib"],
        ),
        (
            "collectNegativeGateDefaultStartupFailures",
            metrics["gate_default_startup_failures"],
        ),
        (
            "collectNegativePreventedStartupFailuresDefaultMargin",
            metrics["prevented_startup_failures_default_margin"],
        ),
        (
            "collectNegativeFalseRejectFractionDefaultMargin",
            format_fraction(metrics["false_reject_fraction_default_margin"]),
        ),
        (
            "collectNegativeFalseRejectNumeratorDefaultMargin",
            metrics["false_reject_numerator_default_margin"],
        ),
        (
            "collectNegativeFalseRejectDenominatorDefaultMargin",
            metrics["false_reject_denominator_default_margin"],
        ),
        (
            "collectNegativeFalseRejectFractionMinMargin",
            format_fraction(metrics["false_reject_fraction_min_margin"]),
        ),
        (
            "collectNegativeFalseRejectFractionMaxMargin",
            format_fraction(metrics["false_reject_fraction_max_margin"]),
        ),
        (
            "collectNegativeBaselineUsedMinMib",
            metrics["baseline_used_min_mib"],
        ),
        (
            "collectNegativeBaselineUsedMaxMib",
            metrics["baseline_used_max_mib"],
        ),
        (
            "collectNegativeBaselineUsedDriftMib",
            metrics["baseline_used_drift_mib"],
        ),
        (
            "collectNegativeCuMemGetInfoMaxOverstatementMib",
            metrics["cu_mem_get_info_max_overstatement_mib"],
        ),
        (
            "collectNegativeCuMemGetInfoMinDifferenceMib",
            metrics["cu_mem_get_info_min_difference_mib"],
        ),
        (
            "collectNegativeCuMemGetInfoMaxAbsoluteDifferenceMib",
            metrics["cu_mem_get_info_max_absolute_difference_mib"],
        ),
        (
            "collectNegativeCuMemGetInfoOverstatementTrialCount",
            metrics["cu_mem_get_info_overstatement_trial_count"],
        ),
    ]
    lines = provenance_lines(source_label)
    if raw_measurement_digest:
        lines.append("%% Raw measurements SHA-256: %s" % raw_measurement_digest)
    for name, value in values:
        lines.append("\\newcommand{\\%s}{%s}" % (name, value))
    return "\n".join(lines) + "\n"


def render_negative_statement(
    metrics: Mapping[str, Any],
    source_label: str,
) -> str:
    body = (
        "Across the V1 allocate-only grid of "
        "\\collectNegativeGridTrialCount{} physical trials, declared-only "
        "recorded \\collectNegativeDeclaredStartupFailures{} startup failures "
        "and the gate recorded "
        "\\collectNegativeGateDefaultStartupFailures{} at the "
        "\\collectNegativeDefaultMarginMib~MiB default margin, so the "
        "prevented-startup-failure count is "
        "\\collectNegativePreventedStartupFailuresDefaultMargin{}. The "
        "false-reject fraction among gate rejections at the default margin is "
        "\\collectNegativeFalseRejectFractionDefaultMargin{} "
        "(\\collectNegativeFalseRejectNumeratorDefaultMargin{} of "
        "\\collectNegativeFalseRejectDenominatorDefaultMargin{}); over the "
        "minimum and maximum margins it is "
        "\\collectNegativeFalseRejectFractionMinMargin{} and "
        "\\collectNegativeFalseRejectFractionMaxMargin{}. Baseline used "
        "memory drifted by \\collectNegativeBaselineUsedDriftMib~MiB across "
        "the grid (from \\collectNegativeBaselineUsedMinMib{} to "
        "\\collectNegativeBaselineUsedMaxMib~MiB). "
        "\\texttt{cuMemGetInfo} exceeded measured free memory by at most "
        "\\collectNegativeCuMemGetInfoMaxOverstatementMib~MiB (minimum "
        "difference \\collectNegativeCuMemGetInfoMinDifferenceMib~MiB; "
        "maximum absolute difference "
        "\\collectNegativeCuMemGetInfoMaxAbsoluteDifferenceMib~MiB)."
    )
    lines = provenance_lines(source_label)
    lines.append(body)
    return "\n".join(lines) + "\n"


def render_negative_table(
    metrics: Mapping[str, Any],
    source_label: str,
) -> str:
    lines = provenance_lines(source_label) + [
        "\\begin{table}[t]",
        "\\centering",
        "\\small",
        "\\setlength{\\tabcolsep}{4pt}",
        "\\caption{Negative-result metrics for the V1 allocate-only collect "
        "run. False-reject fraction is the share of gate rejections whose "
        "counterfactual allocation succeeded. Prevented startup failures is "
        "declared-only startup failures minus gate startup failures at each "
        "margin.}",
        "\\label{tab:single-node-negative-margin}",
        "\\begin{tabular}{@{}rrrrr@{}}",
        "\\toprule",
        "Margin (MiB) & Gate rejections & "
        "\\shortstack{Rejected, allocation\\\\succeeded} & "
        "False-reject fraction & "
        "\\shortstack{Prevented startup\\\\failures} \\\\",
        "\\midrule",
    ]
    for item in metrics["per_margin"]:
        lines.append(
            "%d & %d & %d & %s & %d \\\\"
            % (
                item["margin_mib"],
                item["gate_rejected"],
                item["rejected_while_alloc_succeeded"],
                format_fraction(item["false_reject_fraction"]),
                item["prevented_startup_failures"],
            )
        )
    lines.extend(
        [
            "\\bottomrule",
            "\\end{tabular}",
            "\\end{table}",
            "",
            "\\begin{table}[t]",
            "\\centering",
            "\\small",
            "\\caption{Grid-level negative-result metrics for the V1 "
            "allocate-only collect run. The blind-spot rows compare "
            "\\texttt{cuMemGetInfo} free memory with measured free memory "
            "over the %d grid trials.}" % metrics["grid_trial_count"],
            "\\label{tab:single-node-negative-grid}",
            "\\begin{tabular}{@{}lr@{}}",
            "\\toprule",
            "Metric & Value \\\\",
            "\\midrule",
            "Prevented startup failures at %d~MiB margin & %d \\\\"
            % (
                metrics["default_margin_mib"],
                metrics["prevented_startup_failures_default_margin"],
            ),
            "Baseline used-memory drift (MiB) & %d \\\\"
            % metrics["baseline_used_drift_mib"],
            "\\texttt{cuMemGetInfo} maximum overstatement (MiB) & %d \\\\"
            % metrics["cu_mem_get_info_max_overstatement_mib"],
            "\\texttt{cuMemGetInfo} minimum difference (MiB) & %d \\\\"
            % metrics["cu_mem_get_info_min_difference_mib"],
            "\\texttt{cuMemGetInfo} maximum absolute difference (MiB) & %d \\\\"
            % metrics["cu_mem_get_info_max_absolute_difference_mib"],
            "\\bottomrule",
            "\\end{tabular}",
            "\\end{table}",
        ]
    )
    return "\n".join(lines) + "\n"


def render_negative_plot_data(
    data: Mapping[str, Any],
    metrics: Mapping[str, Any],
    raw_rows: Sequence[Mapping[str, str]],
    source_label: str,
) -> str:
    lines = provenance_lines(source_label, "#") + [
        "order h_mib r_mib baseline_used_mib measured_free_mib cu_free_mib "
        "blind_spot_mib"
    ]
    grid_rows = sorted(
        (row for row in raw_rows if row.get("trial_kind") == "grid"),
        key=lambda row: (
            parse_int_value(row["order"]),
            str(row["trial_id"]),
        ),
    )
    for row in grid_rows:
        measured_free = parse_int_value(row["measured_free_mib"])
        cu_free = parse_int_value(row["cu_free_mib"])
        lines.append(
            "%d %d %d %d %d %d %d"
            % (
                parse_int_value(row["order"]),
                parse_int_value(row["h_mib"]),
                parse_int_value(row["r_mib"]),
                parse_int_value(row["baseline_used_mib"]),
                measured_free,
                cu_free,
                cu_free - measured_free,
            )
        )
    return "\n".join(lines) + "\n"


def render_negative_plot(
    metrics: Mapping[str, Any],
    source_label: str,
) -> str:
    x_min = int(metrics["order_min"])
    x_max = int(metrics["order_max"])
    x_pad = max(1, int(round((x_max - x_min) * 0.02)))
    max_y = max(
        int(metrics["cu_free_max_mib"]),
        int(metrics["measured_free_max_mib"]),
    )
    ymax = ((max_y + 999) // 1000) * 1000
    if ymax <= max_y:
        ymax += 1000
    yticks = ",".join(str(value) for value in range(0, ymax + 1, 1000))
    caption = (
        "V1 allocate-only negative result: \\texttt{cuMemGetInfo} reported "
        "free memory against measured free memory over the %d grid trials. "
        "The maximum overstatement is %d~MiB and the minimum difference is "
        "%d~MiB; baseline used memory varied by %d~MiB."
        % (
            metrics["grid_trial_count"],
            metrics["cu_mem_get_info_max_overstatement_mib"],
            metrics["cu_mem_get_info_min_difference_mib"],
            metrics["baseline_used_drift_mib"],
        )
    )
    lines = provenance_lines(source_label) + [
        "\\begin{figure}[t]",
        "\\centering",
        "\\begin{tikzpicture}",
        "\\begin{axis}[",
        "    width=0.82\\linewidth,",
        "    height=0.46\\linewidth,",
        "    xlabel={Grid trial order},",
        "    ylabel={Free memory (MiB)},",
        "    xmin=%d," % (x_min - x_pad),
        "    xmax=%d," % (x_max + x_pad),
        "    ymin=0,",
        "    ymax=%d," % ymax,
        "    ytick={%s}," % yticks,
        "    legend pos=south west,",
        "    legend cell align=left,",
        "    grid=major,",
        "]",
        "\\addplot+[mark=none, line width=1pt] "
        "table[x=order, y=cu_free_mib] "
        "{\\generatedresultsdir/%s};" % NEGATIVE_PLOT_DATA_FILE,
        "\\addlegendentry{\\texttt{cuMemGetInfo} reported free}",
        "\\addplot+[mark=*, mark size=1.2pt, line width=0.8pt] "
        "table[x=order, y=measured_free_mib] "
        "{\\generatedresultsdir/%s};" % NEGATIVE_PLOT_DATA_FILE,
        "\\addlegendentry{Measured free}",
        "\\end{axis}",
        "\\end{tikzpicture}",
        "\\caption{%s}" % caption,
        "\\label{fig:single-node-negative-memory}",
        "\\end{figure}",
    ]
    return "\n".join(lines) + "\n"


def build_negative_metrics_files(
    data: Mapping[str, Any],
    source_label: str,
    raw_measurement_digest: str = "",
) -> Dict[str, str]:
    raw_rows = data["raw_rows"]
    metrics = compute_negative_metrics(data, raw_rows)
    return {
        NEGATIVE_NUMBERS_FILE: render_negative_numbers(
            metrics, source_label, raw_measurement_digest
        ),
        NEGATIVE_STATEMENT_FILE: render_negative_statement(metrics, source_label),
        NEGATIVE_TABLE_FILE: render_negative_table(metrics, source_label),
        NEGATIVE_PLOT_FILE: render_negative_plot(metrics, source_label),
        NEGATIVE_PLOT_DATA_FILE: render_negative_plot_data(
            data, metrics, raw_rows, source_label
        ),
    }


def render_native_collect_numbers(
    data: Mapping[str, Any],
    metadata: Mapping[str, Any],
    source_label: str,
) -> str:
    provenance = data.get("provenance", {})
    gpu = metadata.get("gpu", {})
    margins = sorted(data["margins"])
    default_margin = (
        DEFAULT_MARGIN_MIB if DEFAULT_MARGIN_MIB in margins else margins[0]
    )
    values = [
        ("nativeCollectTrialCount", data["trial_count"]),
        ("nativeCollectDecisionRowCount", data["decision_row_count"]),
        ("nativeCollectSeed", data["seed"]),
        ("nativeCollectRepeats", data["repeats"]),
        ("nativeCollectHiddenMin", min(data["hidden"])),
        ("nativeCollectHiddenMax", max(data["hidden"])),
        ("nativeCollectRequestMin", min(data["requests"])),
        ("nativeCollectRequestMax", max(data["requests"])),
        ("nativeCollectMarginMin", min(margins)),
        ("nativeCollectMarginMax", max(margins)),
        ("nativeCollectDefaultMarginMib", default_margin),
        (
            "nativeCollectPlatformClass",
            latex_escape(metadata.get("platform_class", "")),
        ),
        (
            "nativeCollectGraphicsProcessor",
            latex_escape(short_gpu_label(gpu.get("name", ""))),
        ),
        (
            "nativeCollectDriverVersion",
            latex_escape(gpu.get("driver_version", "")),
        ),
        ("nativeCollectDeclaredAdmitted", data["declared"]["admitted"]),
        (
            "nativeCollectDeclaredStartupFailures",
            data["declared"]["startup_failures"],
        ),
        (
            "nativeCollectActualAllocationFailures",
            data["actual_allocation_failures"],
        ),
        (
            "nativeCollectActualOutOfMemoryFailures",
            data["validity"].get("actual_out_of_memory_failures", 0),
        ),
        ("nativeCollectFailureProbeCount", data["failure_probe_count"]),
        (
            "nativeCollectFailureProbeOutOfMemoryCount",
            data["failure_probe_oom_count"],
        ),
        (
            "nativeCollectGateDefaultRejected",
            data["gate"][default_margin]["rejected"],
        ),
        (
            "nativeCollectGateDefaultStartupFailures",
            data["gate"][default_margin]["startup_failures"],
        ),
        (
            "nativeCollectProvenanceGitCommit",
            latex_escape(provenance.get("git_commit", "unrecorded")),
        ),
        (
            "nativeCollectProvenanceTrackedTree",
            latex_escape(provenance.get("tracked_tree", "unrecorded")),
        ),
    ]
    lines = provenance_lines(source_label)
    for name, value in values:
        lines.append("\\newcommand{\\%s}{%s}" % (name, value))
    return "\n".join(lines) + "\n"


def render_native_collect_statement(
    data: Mapping[str, Any],
    metadata: Mapping[str, Any],
    source_label: str,
) -> str:
    gpu = metadata.get("gpu", {})
    body = (
        "On a \\nativeCollectPlatformClass{} host with "
        "\\nativeCollectGraphicsProcessor{} (driver "
        "\\nativeCollectDriverVersion{}), the pre-registered collect grid ran "
        "\\nativeCollectTrialCount{} physical trials with page touching "
        "enabled over hidden holds \\nativeCollectHiddenMin--"
        "\\nativeCollectHiddenMax~MiB, requests \\nativeCollectRequestMin--"
        "\\nativeCollectRequestMax~MiB, and margins "
        "\\nativeCollectMarginMin--\\nativeCollectMarginMax~MiB; the seed "
        "was \\nativeCollectSeed{} and each cell was repeated "
        "\\nativeCollectRepeats{} times. Declared-only admitted "
        "\\nativeCollectDeclaredAdmitted{} trials with "
        "\\nativeCollectDeclaredStartupFailures{} startup failures; the gate "
        "recorded \\nativeCollectActualAllocationFailures{} actual allocation "
        "failures and \\nativeCollectActualOutOfMemoryFailures{} "
        "out-of-memory failures, and its \\nativeCollectDefaultMarginMib~MiB "
        "default margin rejected \\nativeCollectGateDefaultRejected{} trials "
        "with \\nativeCollectGateDefaultStartupFailures{} startup failures. "
        "The failure probes returned out-of-memory on "
        "\\nativeCollectFailureProbeOutOfMemoryCount{} of "
        "\\nativeCollectFailureProbeCount{} runs, and all pre-registered "
        "criteria held. Provenance is commit "
        "\\texttt{\\nativeCollectProvenanceGitCommit} on a "
        "\\texttt{\\nativeCollectProvenanceTrackedTree} tree."
    )
    lines = provenance_lines(source_label)
    lines.append(body)
    return "\n".join(lines) + "\n"


def render_native_collect_table(
    data: Mapping[str, Any],
    source_label: str,
) -> str:
    lines = provenance_lines(source_label) + [
        "\\begin{table}[t]",
        "\\centering",
        "\\small",
        "\\setlength{\\tabcolsep}{4pt}",
        "\\caption{Margin decisions for the native Linux collect run. "
        "Declared-only has no margin.}",
        "\\label{tab:single-node-native-collect-margin}",
        "\\begin{tabular}{@{}lrrrrrr@{}}",
        "\\toprule",
        "Arm & Margin (MiB) & Trials & Admitted & Rejected & "
        "\\shortstack{Shortfall\\\\admits} & "
        "\\shortstack{Startup\\\\failures} \\\\",
        "\\midrule",
    ]
    declared = data["declared"]
    lines.append(
        "Declared only & -- & %d & %d & %d & %d & %d \\\\"
        % (
            declared["trials"],
            declared["admitted"],
            declared["rejected"],
            declared["measured_shortfall_admits"],
            declared["startup_failures"],
        )
    )
    for margin in sorted(int(value) for value in data["margins"]):
        entry = data["gate"][margin]
        lines.append(
            "Gate & %d & %d & %d & %d & %d & %d \\\\"
            % (
                margin,
                entry["trials"],
                entry["admitted"],
                entry["rejected"],
                entry["measured_shortfall_admits"],
                entry["startup_failures"],
            )
        )
    lines.extend(
        [
            "\\bottomrule",
            "\\end{tabular}",
            "\\end{table}",
        ]
    )
    return "\n".join(lines) + "\n"


def build_native_collect_files(
    results_dir: Path,
    root: Path,
) -> Dict[str, str]:
    require(
        results_dir.is_dir(),
        "native collect directory does not exist: %s" % results_dir,
    )
    summary = load_json(results_dir / "summary.json")
    metadata = load_json(results_dir / "metadata.json")
    decisions = load_decisions(results_dir / "decisions.csv")
    raw_rows = load_raw_measurements(
        results_dir / "raw_measurements.csv", require_version_two=True
    )
    data = validate_native_collect(
        summary, metadata, decisions, raw_rows, results_dir
    )
    source_label = display_path(results_dir, root)
    return {
        NATIVE_COLLECT_NUMBERS_FILE: render_native_collect_numbers(
            data, metadata, source_label
        ),
        NATIVE_COLLECT_STATEMENT_FILE: render_native_collect_statement(
            data, metadata, source_label
        ),
        NATIVE_COLLECT_TABLE_FILE: render_native_collect_table(
            data, source_label
        ),
    }


def _load_cluster_summary(directory: Path) -> Dict[str, Any]:
    standalone_path = directory / "cluster_gate_summary.json"
    combined_path = directory / "summary.json"
    combined = load_json(combined_path) if combined_path.is_file() else None
    combined_gate = None
    if combined is not None and "cluster_gate" in combined:
        combined_gate = combined["cluster_gate"]
        require(
            isinstance(combined_gate, dict),
            "summary.json cluster_gate must be an object",
        )
    if standalone_path.is_file():
        summary = load_json(standalone_path)
        if combined_gate is not None:
            require(
                combined_gate == summary,
                "cluster_gate_summary.json differs from summary.json cluster_gate",
            )
        return summary
    if combined_gate is not None:
        return combined_gate
    raise RenderError(
        "missing cluster gate summary in %s" % directory
    )


def _load_lease_summary(directory: Path) -> Dict[str, Any]:
    standalone_path = directory / "lease_summary.json"
    combined_path = directory / "summary.json"
    combined = load_json(combined_path) if combined_path.is_file() else None
    combined_lease = None
    if combined is not None and "lease" in combined:
        combined_lease = combined["lease"]
        require(
            isinstance(combined_lease, dict),
            "summary.json lease must be an object",
        )
    if standalone_path.is_file():
        summary = load_json(standalone_path)
        if combined_lease is not None:
            require(
                combined_lease == summary,
                "lease_summary.json differs from summary.json lease",
            )
        return summary
    if combined_lease is not None:
        return combined_lease
    raise RenderError("missing lease summary in %s" % directory)


def build_cluster_files(directory: Path, root: Path) -> Dict[str, str]:
    require(
        directory.is_dir(),
        "cluster directory does not exist: %s" % directory,
    )
    metadata = load_json(directory / "metadata.json")
    raw_rows = load_cluster_gate_trials(
        directory / "cluster_gate_trials.csv"
    )
    summary = _load_cluster_summary(directory)
    data = validate_cluster_gate(summary, metadata, raw_rows, directory)
    summary_data = data["summary"]
    validation = summary_data["validity"]
    declared = summary_data["declared_only"]
    gate = summary_data["gate"]
    provenance = data["provenance"]
    source_label = display_path(directory, root)
    values = [
        ("clusterGatePlatformClass", latex_escape(metadata.get("platform_class", ""))),
        ("clusterGateGateMarginMib", data["gate_margin_mib"]),
        ("clusterGateDeclaredTrials", declared["trials"]),
        ("clusterGateDeclaredAdmitted", declared["admitted"]),
        ("clusterGateDeclaredRejected", declared["rejected"]),
        ("clusterGateDeclaredStartupSucceeded", declared["startup_succeeded"]),
        ("clusterGateDeclaredStartupFailures", declared["startup_failures"]),
        (
            "clusterGateDeclaredMeasuredShortfallAdmits",
            declared["measured_shortfall_admits"],
        ),
        ("clusterGateTrials", gate["trials"]),
        ("clusterGateAdmitted", gate["admitted"]),
        ("clusterGateRejected", gate["rejected"]),
        ("clusterGateStartupSucceeded", gate["startup_succeeded"]),
        ("clusterGateStartupFailures", gate["startup_failures"]),
        ("clusterGateNotStarted", gate["not_started"]),
        (
            "clusterGateMeasuredShortfallAdmits",
            gate["measured_shortfall_admits"],
        ),
        (
            "clusterGateDeclaredShortfallTrials",
            validation["declared_only_shortfall_trials"],
        ),
        (
            "clusterGateDeclaredShortfallFailures",
            validation["declared_only_shortfall_failures"],
        ),
        (
            "clusterGateDeclaredShortfallOutOfMemoryFailures",
            validation["declared_only_shortfall_out_of_memory_failures"],
        ),
        (
            "clusterGateActualStartupFailureObserved",
            "true"
            if summary_data["actual_startup_failure_observed"]
            else "false",
        ),
        (
            "clusterGateCriterionCount",
            len(summary_data["criteria"]),
        ),
        (
            "clusterGateProvenanceGitCommit",
            latex_escape(provenance.get("git_commit", "unrecorded")),
        ),
        (
            "clusterGateProvenanceTrackedTree",
            latex_escape(provenance.get("tracked_tree", "unrecorded")),
        ),
    ]
    numbers_lines = provenance_lines(source_label)
    for name, value in values:
        numbers_lines.append("\\newcommand{\\%s}{%s}" % (name, value))
    numbers = "\n".join(numbers_lines) + "\n"
    statement_body = (
        "On a \\clusterGatePlatformClass{} host, the cluster gate phase ran "
        "\\clusterGateDeclaredTrials{} declared-only trials and "
        "\\clusterGateTrials{} gate trials at margin "
        "\\clusterGateGateMarginMib~MiB. Declared-only admitted "
        "\\clusterGateDeclaredAdmitted{} trials with "
        "\\clusterGateDeclaredStartupFailures{} startup failures; "
        "\\clusterGateDeclaredShortfallTrials{} trials were measured "
        "shortfall trials, of which \\clusterGateDeclaredShortfallFailures{} "
        "failed startup and "
        "\\clusterGateDeclaredShortfallOutOfMemoryFailures{} failed with "
        "out-of-memory. The gate admitted \\clusterGateAdmitted{} trials and "
        "rejected \\clusterGateRejected{} trials, with "
        "\\clusterGateStartupFailures{} startup failures among admitted "
        "gate trials. All \\clusterGateCriterionCount{} pre-registered "
        "cluster gate criteria held, and "
        "\\texttt{actual\\_startup\\_failure\\_observed} is "
        "\\texttt{\\clusterGateActualStartupFailureObserved}."
    )
    statement_lines = provenance_lines(source_label)
    statement_lines.append(statement_body)
    statement = "\n".join(statement_lines) + "\n"
    table_lines = provenance_lines(source_label) + [
        "\\begin{table}[t]",
        "\\centering",
        "\\small",
        "\\caption{Cluster gate outcomes on native Linux at gate margin "
        "\\clusterGateGateMarginMib~MiB. Trials count Pod trial rows; "
        "startup failures count Pod probe allocation or commit failures.}",
        "\\label{tab:single-node-cluster-gate}",
        "\\begin{tabular}{@{}lrrrrrr@{}}",
        "\\toprule",
        "Arm & Trials & Admitted & Rejected & "
        "\\shortstack{Startup\\\\succeeded} & "
        "\\shortstack{Startup\\\\failures} & "
        "\\shortstack{Shortfall\\\\admits} \\\\",
        "\\midrule",
        "Declared only & %d & %d & %d & %d & %d & %d \\\\"
        % (
            declared["trials"],
            declared["admitted"],
            declared["rejected"],
            declared["startup_succeeded"],
            declared["startup_failures"],
            declared["measured_shortfall_admits"],
        ),
        "Gate & %d & %d & %d & %d & %d & %d \\\\"
        % (
            gate["trials"],
            gate["admitted"],
            gate["rejected"],
            gate["startup_succeeded"],
            gate["startup_failures"],
            gate["measured_shortfall_admits"],
        ),
        "\\bottomrule",
        "\\end{tabular}",
        "\\end{table}",
    ]
    table = "\n".join(table_lines) + "\n"
    return {
        CLUSTER_GATE_NUMBERS_FILE: numbers,
        CLUSTER_GATE_STATEMENT_FILE: statement,
        CLUSTER_GATE_TABLE_FILE: table,
    }


def build_lease_files(directory: Path, root: Path) -> Dict[str, str]:
    require(
        directory.is_dir(),
        "lease directory does not exist: %s" % directory,
    )
    metadata = load_json(directory / "metadata.json")
    raw_rows = load_lease_trials(directory / "lease_trials.csv")
    summary = _load_lease_summary(directory)
    data = validate_lease(summary, metadata, raw_rows, directory)
    summary_data = data["summary"]
    timer = summary_data["timer_only"]
    evidence = summary_data["evidence_gated"]
    provenance = data["provenance"]
    source_label = display_path(directory, root)
    values = [
        ("leasePlatformClass", latex_escape(metadata.get("platform_class", ""))),
        ("leaseTimerTrials", timer["trials"]),
        ("leaseTimerPrematureReuse", timer["premature_reuse"]),
        ("leaseTimerPrematureRelease", timer["premature_release"]),
        ("leaseTimerCapacityUnique", timer["capacity_unique"]),
        ("leaseEvidenceTrials", evidence["trials"]),
        ("leaseEvidencePrematureReuse", evidence["premature_reuse"]),
        ("leaseEvidencePrematureRelease", evidence["premature_release"]),
        (
            "leaseEvidenceMissingEvidenceBlocked",
            evidence["missing_evidence_blocked"],
        ),
        (
            "leaseEvidencePartialEvidenceBlocked",
            evidence["partial_evidence_blocked"],
        ),
        ("leaseEvidenceCapacityUnique", evidence["capacity_unique"]),
        ("leaseCriterionCount", len(summary_data["criteria"])),
        (
            "leaseProvenanceGitCommit",
            latex_escape(provenance.get("git_commit", "unrecorded")),
        ),
        (
            "leaseProvenanceTrackedTree",
            latex_escape(provenance.get("tracked_tree", "unrecorded")),
        ),
    ]
    numbers_lines = provenance_lines(source_label)
    for name, value in values:
        numbers_lines.append("\\newcommand{\\%s}{%s}" % (name, value))
    numbers = "\n".join(numbers_lines) + "\n"
    statement_body = (
        "On a \\leasePlatformClass{} host, the evidence-gated lease phase ran "
        "\\leaseTimerTrials{} timer-only trials and "
        "\\leaseEvidenceTrials{} evidence-gated trials. Timer-only trials "
        "showed premature capacity reuse in \\leaseTimerPrematureReuse{} "
        "trials and premature release in \\leaseTimerPrematureRelease{} "
        "trials; evidence-gated trials showed premature reuse in "
        "\\leaseEvidencePrematureReuse{} trials and premature release in "
        "\\leaseEvidencePrematureRelease{} trials, blocked missing evidence "
        "in \\leaseEvidenceMissingEvidenceBlocked{} trials and partial "
        "evidence in \\leaseEvidencePartialEvidenceBlocked{} trials, and "
        "returned capacity uniquely in \\leaseEvidenceCapacityUnique{} "
        "trials. All \\leaseCriterionCount{} pre-registered lease criteria "
        "held."
    )
    statement_lines = provenance_lines(source_label)
    statement_lines.append(statement_body)
    statement = "\n".join(statement_lines) + "\n"
    table_lines = provenance_lines(source_label) + [
        "\\begin{table}[t]",
        "\\centering",
        "\\small",
        "\\caption{Lease evidence outcomes on native Linux. Premature reuse "
        "and premature release count trial rows; blocked evidence counts "
        "rejected completion requests; capacity unique counts trials where "
        "capacity was returned exactly once.}",
        "\\label{tab:single-node-lease}",
        "\\begin{tabular}{@{}lrrrrrr@{}}",
        "\\toprule",
        "Arm & Trials & "
        "\\shortstack{Premature\\\\reuse} & "
        "\\shortstack{Premature\\\\release} & "
        "\\shortstack{Missing\\\\evidence blocked} & "
        "\\shortstack{Partial\\\\evidence blocked} & "
        "\\shortstack{Capacity\\\\unique} \\\\",
        "\\midrule",
        "Timer only & %d & %d & %d & -- & -- & %d \\\\"
        % (
            timer["trials"],
            timer["premature_reuse"],
            timer["premature_release"],
            timer["capacity_unique"],
        ),
        "Evidence gated & %d & %d & %d & %d & %d & %d \\\\"
        % (
            evidence["trials"],
            evidence["premature_reuse"],
            evidence["premature_release"],
            evidence["missing_evidence_blocked"],
            evidence["partial_evidence_blocked"],
            evidence["capacity_unique"],
        ),
        "\\bottomrule",
        "\\end{tabular}",
        "\\end{table}",
    ]
    table = "\n".join(table_lines) + "\n"
    return {
        LEASE_NUMBERS_FILE: numbers,
        LEASE_STATEMENT_FILE: statement,
        LEASE_TABLE_FILE: table,
    }


def paper_references(paper_text: str, filename: str) -> bool:
    pattern = r"\\input\{[^}]*%s\}" % re.escape(filename)
    return re.search(pattern, paper_text) is not None


def check_paper_integration(paper_text: str) -> None:
    missing = [
        filename
        for filename in PAPER_INTEGRATED_TEX_FILES
        if not paper_references(paper_text, filename)
    ]
    if missing:
        raise RenderError(
            "paper main file does not input generated file(s): %s" % ", ".join(missing)
        )


def is_legacy_v1_collect_metadata(metadata: Mapping[str, Any]) -> bool:
    grid = metadata.get("grid")
    return (
        metadata.get("schema") == "single-node-collect-metadata/v1"
        and metadata.get("kind") == "collect"
        and metadata.get("protocol") in (None, "", "v1-allocate-only")
        and isinstance(grid, dict)
        and not parse_bool(grid.get("touch_pages", False))
        and "platform_class" not in metadata
    )


def detect_results_kind(directory: Path) -> str:
    metadata = load_json(directory / "metadata.json")
    if (
        metadata.get("mode") == LEASE_ONLY_MODE
        or metadata.get("kind") == LEASE_ONLY_MODE
        or metadata.get("schema") == LEASE_ONLY_METADATA_SCHEMA
        or str(metadata.get("evidence_scope", "") or "").startswith(
            PLATFORM_LIMITED_EVIDENCE_PREFIX
        )
    ):
        raise RenderError(
            "lease-only or platform-limited results are not active evidence: %s"
            % directory
        )
    if (
        metadata.get("kind") == "cluster"
        or metadata.get("schema") == "single-node-cluster-metadata/v1"
    ):
        return "cluster"
    if metadata.get("kind") == "collect":
        if is_legacy_v1_collect_metadata(metadata):
            return "legacy_collect"
        return "native_collect"
    raise RenderError(
        "unsupported results metadata schema/kind in %s: %r/%r"
        % (directory, metadata.get("schema"), metadata.get("kind"))
    )


def build_legacy_collect_files(
    results_dir: Path,
    touch_probe_dirs: Sequence[Path],
    root: Path,
) -> Dict[str, str]:
    require(
        results_dir.is_dir(),
        "results directory does not exist: %s" % results_dir,
    )
    summary = load_json(results_dir / "summary.json")
    metadata = load_json(results_dir / "metadata.json")
    decisions = load_decisions(results_dir / "decisions.csv")
    raw_path = results_dir / "raw_measurements.csv"
    raw_measurement_digest = hashlib.sha256(raw_path.read_bytes()).hexdigest()
    raw_rows = load_raw_measurements(raw_path, require_version_two=False)
    data = validate_legacy_v1_collect(
        summary, metadata, decisions, raw_rows, results_dir
    )
    source_label = display_path(results_dir, root)
    contents = {
        NUMBERS_FILE: render_numbers(data, metadata, source_label),
        STATEMENT_FILE: render_statement(data, metadata, source_label),
        MARGIN_TABLE_FILE: render_margin_table(data, source_label),
        OUTCOME_TABLE_FILE: render_outcome_table(data, source_label),
        PLOT_FILE: render_plot(data, source_label),
        PLOT_DATA_FILE: render_plot_data(data, source_label),
    }
    contents.update(build_platform_validity_files(touch_probe_dirs, root))
    contents.update(
        build_negative_metrics_files(data, source_label, raw_measurement_digest)
    )
    return contents


def build_run_files(
    results_dir: Path,
    touch_probe_dirs: Sequence[Path],
    root: Path,
) -> Tuple[Dict[str, str], bool]:
    require(
        results_dir.is_dir(),
        "results directory does not exist: %s" % results_dir,
    )
    kind = detect_results_kind(results_dir)
    if kind == "legacy_collect":
        return (
            build_legacy_collect_files(results_dir, touch_probe_dirs, root),
            True,
        )
    if kind == "native_collect":
        return build_native_collect_files(results_dir, root), False
    contents: Dict[str, str] = {}
    combined_path = results_dir / "summary.json"
    combined = load_json(combined_path) if combined_path.is_file() else None
    gate_present = (
        (results_dir / "cluster_gate_trials.csv").exists()
        or (results_dir / "cluster_gate_summary.json").exists()
        or (combined is not None and "cluster_gate" in combined)
    )
    lease_present = (
        (results_dir / "lease_trials.csv").exists()
        or (results_dir / "lease_summary.json").exists()
        or (combined is not None and "lease" in combined)
    )
    if gate_present:
        contents.update(build_cluster_files(results_dir, root))
    if lease_present:
        contents.update(build_lease_files(results_dir, root))
    if not contents:
        raise RenderError(
            "cluster results directory has no cluster gate or lease artifacts: %s"
            % results_dir
        )
    return contents, False


def build_files(
    results_dir: Path,
    touch_probe_dirs: Sequence[Path],
    paper_path: Path,
    root: Path,
) -> Dict[Path, str]:
    files, legacy_rendered = build_run_files(
        results_dir, touch_probe_dirs, root
    )
    if legacy_rendered:
        try:
            paper_text = paper_path.read_text(encoding="utf-8")
        except FileNotFoundError as error:
            raise RenderError("missing paper main file: %s" % paper_path) from error
        check_paper_integration(paper_text)
    return {Path(name): text for name, text in files.items()}


def resolve_path(value: Path, root: Path) -> Path:
    return value if value.is_absolute() else root / value


def merge_generated_files(
    target: Dict[str, str],
    extra: Mapping[str, str],
) -> None:
    for name, text in extra.items():
        if name in target and target[name] != text:
            raise RenderError("conflicting generated file content: %s" % name)
        target[name] = text


def main(argv: Sequence[str] | None = None) -> int:
    root = Path(__file__).resolve().parents[2]
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--results-dir",
        type=Path,
        default=None,
        help="results directory for a collect, native collect, or cluster run "
        "(default: the frozen V1 collect directory)",
    )
    parser.add_argument(
        "--touch-probe-dir",
        action="append",
        type=Path,
        default=None,
        help="touch probe run directory; repeat for each probe "
        "(default: the two recorded touch probes for legacy collect runs)",
    )
    parser.add_argument(
        "--native-collect-dir",
        type=Path,
        default=None,
        help="native Linux collect run directory to validate and render",
    )
    parser.add_argument(
        "--cluster-dir",
        type=Path,
        default=None,
        help="cluster results directory with cluster gate summary and trials",
    )
    parser.add_argument(
        "--lease-dir",
        type=Path,
        default=None,
        help="cluster results directory with lease summary and trials",
    )
    parser.add_argument(
        "--closed-loop-dir",
        "--closed-loop-handoff",
        dest="closed_loop_dir",
        type=Path,
        default=None,
        help="validate a native closed-loop deployment run directory and exit",
    )
    parser.add_argument(
        "--paper",
        type=Path,
        default=DEFAULT_PAPER,
        help="paper main LaTeX file that inputs the generated files",
    )
    parser.add_argument(
        "--output-dir",
        type=Path,
        default=DEFAULT_OUTPUT_DIR,
        help="directory for generated LaTeX and pgfplots files",
    )
    parser.add_argument(
        "--check",
        action="store_true",
        help="compare generated content with files on disk and exit nonzero on drift",
    )
    args = parser.parse_args(argv)

    if args.closed_loop_dir is not None:
        try:
            closed = validate_closed_loop_handoff(
                resolve_path(args.closed_loop_dir, root)
            )
        except RenderError as error:
            print("render_results: error: %s" % error, file=sys.stderr)
            return 2
        print(
            "render_results: closed-loop handoff verified: %d trials, %d criteria"
            % (
                closed["summary"]["validity"]["trials"],
                len(closed["summary"]["criteria"]),
            )
        )
        return 0

    output_dir = resolve_path(args.output_dir, root)
    paper_path = resolve_path(args.paper, root)
    files: Dict[str, str] = {}
    legacy_rendered = False
    requested = False
    try:
        if args.results_dir is not None or args.touch_probe_dir is not None:
            results_dir = resolve_path(
                args.results_dir or DEFAULT_RESULTS_DIR, root
            )
            probe_dirs = [
                resolve_path(value, root)
                for value in (args.touch_probe_dir or DEFAULT_TOUCH_PROBE_DIRS)
            ]
            run_files, run_legacy = build_run_files(
                results_dir, probe_dirs, root
            )
            merge_generated_files(files, run_files)
            legacy_rendered = legacy_rendered or run_legacy
            requested = True
        if args.native_collect_dir is not None:
            merge_generated_files(
                files,
                build_native_collect_files(
                    resolve_path(args.native_collect_dir, root), root
                ),
            )
            requested = True
        if args.cluster_dir is not None:
            merge_generated_files(
                files,
                build_cluster_files(
                    resolve_path(args.cluster_dir, root), root
                ),
            )
            requested = True
        if args.lease_dir is not None:
            merge_generated_files(
                files,
                build_lease_files(resolve_path(args.lease_dir, root), root),
            )
            requested = True
        if not requested:
            run_files, run_legacy = build_run_files(
                resolve_path(DEFAULT_RESULTS_DIR, root),
                [resolve_path(value, root) for value in DEFAULT_TOUCH_PROBE_DIRS],
                root,
            )
            merge_generated_files(files, run_files)
            legacy_rendered = run_legacy
        if legacy_rendered:
            try:
                paper_text = paper_path.read_text(encoding="utf-8")
            except FileNotFoundError as error:
                raise RenderError(
                    "missing paper main file: %s" % paper_path
                ) from error
            check_paper_integration(paper_text)
    except RenderError as error:
        print("render_results: error: %s" % error, file=sys.stderr)
        return 2

    targets = {output_dir / name: text for name, text in files.items()}
    if args.check:
        problems: List[str] = []
        for path in sorted(targets):
            expected = targets[path].encode("utf-8")
            label = display_path(path, root)
            if not path.exists():
                problems.append("%s: missing" % label)
            elif path.read_bytes() != expected:
                problems.append("%s: content drift" % label)
        if problems:
            for problem in problems:
                print("render_results: check failed: %s" % problem, file=sys.stderr)
            print(
                "render_results: generated results are stale; run "
                "python experiments/single-node/render_results.py",
                file=sys.stderr,
            )
            return 1
        print("render_results: generated results are up to date")
        return 0

    output_dir.mkdir(parents=True, exist_ok=True)
    for path in sorted(targets):
        path.write_bytes(targets[path].encode("utf-8"))
        print("render_results: wrote %s" % display_path(path, root))
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
