"""Unit tests for the single-node evidence renderer and integrity checks."""

from __future__ import annotations

import contextlib
import csv
import hashlib
import io
import json
import shutil
import sys
import tempfile
import unittest
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
sys.path.insert(0, str(Path(__file__).resolve().parent))
import render_results as renderer


def write_json(path: Path, value: object) -> None:
    path.write_text(json.dumps(value, indent=2, sort_keys=True) + "\n", encoding="utf-8")


def csv_value(value: object) -> str:
    if value is None:
        return ""
    if isinstance(value, bool):
        return "true" if value else "false"
    return str(value)


def write_csv_rows(
    path: Path,
    columns: tuple,
    rows: list,
) -> None:
    with path.open("w", encoding="utf-8", newline="") as handle:
        writer = csv.DictWriter(handle, fieldnames=list(columns))
        writer.writeheader()
        for row in rows:
            writer.writerow({name: csv_value(row.get(name, "")) for name in columns})


def read_csv_rows(path: Path) -> list:
    with path.open("r", encoding="utf-8", newline="") as handle:
        return list(csv.DictReader(handle))


def valid_provenance() -> dict:
    return {
        "git_commit": "0123456789abcdef0123456789abcdef01234567",
        "tracked_tree": "clean",
        "scripts": {
            "experiments/single-node/harness.py": "a" * 64,
            "experiments/single-node/single_node.py": "b" * 64,
        },
    }


def valid_approval(scope: str = "") -> dict:
    return {
        "approved_by": "owner-approver",
        "approval_reference": "owner-approval-001",
        "approval_scope": scope or renderer.protocol.CLOSED_LOOP_APPROVAL_SCOPE,
    }


def valid_reviewer_handoff() -> dict:
    return {
        "reviewer": "reviewer-name",
        "handoff_reference": "review-001",
        "self_attestation": False,
    }


def valid_source() -> dict:
    return {
        "commit": valid_provenance()["git_commit"],
        "tree": "0123456789abcdef0123456789abcdef01234567",
        "archive_sha256": "c" * 64,
    }


def collect_raw_columns() -> tuple:
    return (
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


def raw_collect_row(
    trial_id: str,
    trial_kind: str,
    hidden_mib: int,
    request_mib: int,
    measured_free_mib: int,
    result: str,
    failure_code: int = 0,
    failure_stage: str = "",
    committed_mib: int = 0,
    touch_pages: bool = True,
    repeat: object = "",
    order: object = "",
    baseline_free_mib: int = 7000,
    baseline_used_mib: int = 1188,
) -> dict:
    return {
        "trial_id": trial_id,
        "trial_kind": trial_kind,
        "repeat": repeat,
        "order": order,
        "h_mib": hidden_mib,
        "r_mib": request_mib,
        "total_mib": 8188,
        "baseline_free_mib": baseline_free_mib,
        "baseline_used_mib": baseline_used_mib,
        "measured_free_mib": measured_free_mib,
        "measured_used_mib": 8188 - measured_free_mib,
        "cu_free_mib": 7099,
        "cu_total_mib": 8188,
        "touch_pages": touch_pages,
        "actual_alloc_result": result,
        "actual_allocated_mib": request_mib if result == "succeeded" else 0,
        "actual_failure_code": failure_code,
        "actual_failure_name": "CUDA_ERROR_OUT_OF_MEMORY" if failure_code == 2 else "",
        "failure_stage": failure_stage,
        "committed_mib": committed_mib,
        "holder_ready_ms": 1,
        "release_ms": 2,
        "snapshot_ms": 3,
        "allocation_start_ms": 4,
        "allocation_ms": 5,
        "timestamp_ms": 6,
        "notes": "",
    }


def create_native_collect_fixture(
    directory: Path,
    platform_class: str = "native-linux",
    actual_failure: bool = True,
    include_provenance: bool = True,
) -> Path:
    directory.mkdir(parents=True, exist_ok=True)
    margins = [0, 512]
    hidden = [0, 4096]
    requests = [1024, 6144]
    repeats = 1
    probe_before = raw_collect_row(
        "probe-before",
        "failure_probe",
        0,
        999999,
        7000,
        "failed",
        failure_code=2,
        failure_stage="allocate",
        committed_mib=0,
        touch_pages=False,
    )
    grid_rows = [
        raw_collect_row(
            "h0-r1024-rep1",
            "grid",
            0,
            1024,
            7000,
            "succeeded",
            committed_mib=1024,
            repeat=1,
            order=1,
        ),
        raw_collect_row(
            "h0-r6144-rep1",
            "grid",
            0,
            6144,
            7000,
            "succeeded",
            committed_mib=6144,
            repeat=1,
            order=2,
        ),
        raw_collect_row(
            "h4096-r1024-rep1",
            "grid",
            4096,
            1024,
            2800,
            "succeeded",
            committed_mib=1024,
            repeat=1,
            order=3,
        ),
        raw_collect_row(
            "h4096-r6144-rep1",
            "grid",
            4096,
            6144,
            2800,
            "failed" if actual_failure else "succeeded",
            failure_code=2 if actual_failure else 0,
            failure_stage="allocate" if actual_failure else "",
            committed_mib=0 if actual_failure else 6144,
            repeat=1,
            order=4,
        ),
    ]
    probe_after = raw_collect_row(
        "probe-after",
        "failure_probe",
        0,
        999999,
        7000,
        "failed",
        failure_code=2,
        failure_stage="allocate",
        committed_mib=0,
        touch_pages=False,
    )
    raw_rows = [probe_before] + grid_rows + [probe_after]
    write_csv_rows(directory / "raw_measurements.csv", collect_raw_columns(), raw_rows)
    raw_rows = read_csv_rows(directory / "raw_measurements.csv")
    grid_raw = [row for row in raw_rows if row["trial_kind"] == "grid"]
    derived = renderer.derive_decisions_from_raw(grid_raw, margins)
    write_csv_rows(directory / "decisions.csv", renderer.DECISION_COLUMNS, derived)
    summary = renderer.compute_collect_summary(raw_rows, margins, "native_v2")
    write_json(directory / "summary.json", summary)
    metadata = {
        "schema": "single-node-collect-metadata/v1",
        "kind": "collect",
        "protocol": "v2-touch",
        "status": "complete",
        "platform": "linux",
        "platform_class": platform_class,
        "kernel_release": "6.8.0-generic",
        "machine": "x86_64",
        "python": "3.12.2",
        "grid": {
            "hidden_mib": hidden,
            "request_mib": requests,
            "margins_mib": margins,
            "repeats": repeats,
            "seed": 20261229,
            "chunk_mib": 256,
            "reserve_mib": 512,
            "failure_probe_mib": 999999,
            "touch_pages": True,
            "require_actual_failure": True,
            "require_native_linux": True,
        },
        "expected": {
            "grid_trials": len(hidden) * len(requests) * repeats,
            "decision_rows": len(hidden) * len(requests) * repeats * (1 + len(margins)),
            "failure_probes": 2,
        },
        "gpu": {
            "name": "NVIDIA GeForce RTX 4060 Laptop GPU",
            "driver_version": "566.24",
            "total_mib": 8188,
            "baseline_free_mib": 7000,
            "baseline_used_mib": 1188,
        },
        "approval": valid_approval(renderer.protocol.NATIVE_LINUX_APPROVAL_SCOPE),
        "reviewer_handoff": valid_reviewer_handoff(),
    }
    if include_provenance:
        metadata["provenance"] = valid_provenance()
    write_json(directory / "metadata.json", metadata)
    return directory


def cluster_gate_row(
    arm: str,
    trial_id: str,
    hidden_mib: int,
    request_mib: int,
    measured_free_mib: int,
    decision: str,
    binding: str,
    startup_result: str,
    scheduler_reason: str = "",
    failure_code: str = "",
    allocated_mib: str = "",
    repeat: int = 1,
    order: int = 1,
    margin_mib: int = 512,
) -> dict:
    return {
        "trial_id": trial_id,
        "arm": arm,
        "repeat": repeat,
        "order": order,
        "h_mib": hidden_mib,
        "r_mib": request_mib,
        "margin_mib": 0 if arm == "declared_only" else margin_mib,
        "declared_free_mib": 8188,
        "measured_free_mib": measured_free_mib,
        "decision": decision,
        "binding": binding,
        "startup_result": startup_result,
        "scheduler_reason": scheduler_reason,
        "allocated_mib": allocated_mib,
        "failure_code": failure_code,
        "timestamp_ms": 1,
        "notes": "",
    }


def create_cluster_gate_fixture(
    directory: Path,
    platform_class: str = "native-linux",
    startup_failure: bool = True,
) -> Path:
    directory.mkdir(parents=True, exist_ok=True)
    rows = [
        cluster_gate_row(
            "declared_only",
            "declared_only-1",
            0,
            1024,
            7000,
            "admitted",
            "bound",
            "succeeded",
            allocated_mib="1024",
            order=1,
        ),
        cluster_gate_row(
            "declared_only",
            "declared_only-2",
            0,
            6144,
            7000,
            "admitted",
            "bound",
            "succeeded",
            allocated_mib="6144",
            order=2,
        ),
        cluster_gate_row(
            "declared_only",
            "declared_only-3",
            4096,
            1024,
            2800,
            "admitted",
            "bound",
            "succeeded",
            allocated_mib="1024",
            order=3,
        ),
        cluster_gate_row(
            "declared_only",
            "declared_only-4",
            4096,
            6144,
            2800,
            "admitted",
            "bound",
            "failed" if startup_failure else "succeeded",
            failure_code="2" if startup_failure else "",
            allocated_mib="" if startup_failure else "6144",
            order=4,
        ),
        cluster_gate_row(
            "gate",
            "gate-1",
            0,
            1024,
            7000,
            "admitted",
            "bound",
            "succeeded",
            allocated_mib="1024",
            order=1,
        ),
        cluster_gate_row(
            "gate",
            "gate-2",
            0,
            6144,
            7000,
            "admitted",
            "bound",
            "succeeded",
            allocated_mib="6144",
            order=2,
        ),
        cluster_gate_row(
            "gate",
            "gate-3",
            4096,
            1024,
            2800,
            "admitted",
            "bound",
            "succeeded",
            allocated_mib="1024",
            order=3,
        ),
        cluster_gate_row(
            "gate",
            "gate-4",
            4096,
            6144,
            2800,
            "rejected",
            "unbound",
            "not_started",
            scheduler_reason="measured_shortfall",
            order=4,
        ),
    ]
    write_csv_rows(
        directory / "cluster_gate_trials.csv",
        renderer.CLUSTER_GATE_COLUMNS,
        rows,
    )
    written_rows = read_csv_rows(directory / "cluster_gate_trials.csv")
    summary = renderer.compute_cluster_gate_summary(written_rows, 512)
    write_json(directory / "cluster_gate_summary.json", summary)
    metadata = {
        "schema": "single-node-cluster-metadata/v1",
        "kind": "cluster",
        "protocol": "v2-touch",
        "status": "complete",
        "platform": "linux",
        "platform_class": platform_class,
        "kernel_release": "6.8.0-generic",
        "machine": "x86_64",
        "python": "3.12.2",
        "grids": {
            "cluster_gate": {
                "hidden_mib": [0, 4096],
                "request_mib": [1024, 6144],
                "repeats": 1,
                "seed": 20261229,
                "gate_margin_mib": 512,
                "gate_max_age": "30s",
                "require_actual_failure": True,
            }
        },
        "provenance": valid_provenance(),
        "approval": valid_approval(renderer.protocol.NATIVE_LINUX_APPROVAL_SCOPE),
        "reviewer_handoff": valid_reviewer_handoff(),
    }
    write_json(directory / "metadata.json", metadata)
    return directory


def lease_row(arm: str, premature: bool) -> dict:
    evidence = arm == "evidence_gated"
    return {
        "trial_id": "lease-%s-rep1" % arm,
        "arm": arm,
        "repeat": 1,
        "order": 1,
        "workload_request_mib": 4096,
        "baseline_used_mib": 2400,
        "holding_used_mib": 6600,
        "delete_requested_ms": 10000,
        "probe_offset_ms": 15000,
        "probe_pod_present": True,
        "probe_device_released": False,
        "probe_measured_used_mib": 6500,
        "lease_state_before_probe": "active" if evidence else "expired",
        "second_admit_status": 409 if evidence else 200,
        "second_admit_decision": "rejected" if evidence else "admitted",
        "premature_reuse": premature,
        "missing_evidence_status": "409" if evidence else "",
        "partial_evidence_status": "409" if evidence else "",
        "missing_evidence_blocked": evidence,
        "partial_evidence_blocked": evidence,
        "pod_gone_ms": 20000,
        "device_released_ms": 21000,
        "evidence_ready_ms": 21000 if evidence else 0,
        "evidence_sent_ms": 21100 if evidence else 0,
        "lease_release_ms": 21200 if evidence else 12000,
        "device_release_to_capacity_return_ms": 200 if evidence else -9000,
        "premature_release": premature,
        "premature_release_ms": 0 if evidence else 9000,
        "post_release_live_leases": 0,
        "post_release_reserve_ok": True,
        "post_release_second_reserve_rejected": True,
        "duplicate_complete_rejected": True,
        "complete_replay_replayed": evidence,
        "revision_before_duplicate": 11,
        "revision_after_duplicate": 11,
        "notes": "",
    }


def create_lease_fixture(
    directory: Path,
    platform_class: str = "native-linux",
    valid_evidence: bool = True,
) -> Path:
    directory.mkdir(parents=True, exist_ok=True)
    rows = [
        lease_row("timer_only", True),
        lease_row("evidence_gated", False),
    ]
    if not valid_evidence:
        rows[1]["missing_evidence_blocked"] = False
        rows[1]["partial_evidence_blocked"] = False
    write_csv_rows(directory / "lease_trials.csv", renderer.LEASE_COLUMNS, rows)
    written_rows = read_csv_rows(directory / "lease_trials.csv")
    summary = renderer.compute_lease_summary(written_rows)
    write_json(directory / "lease_summary.json", summary)
    metadata = {
        "schema": "single-node-cluster-metadata/v1",
        "kind": "cluster",
        "protocol": "v2-touch",
        "status": "complete",
        "platform": "linux",
        "platform_class": platform_class,
        "kernel_release": "6.8.0-generic",
        "machine": "x86_64",
        "python": "3.12.2",
        "grids": {
            "lease": {
                "request_mib": 4096,
                "repeats": 1,
                "seed": 20261230,
                "idle_after_ms": 3000,
                "poll_interval": "1s",
                "release_delay_seconds": 10,
                "probe_offset_ms": 5000,
                "termination_grace_seconds": 25,
                "margin_mib": 512,
                "max_age": "10m",
            }
        },
        "provenance": valid_provenance(),
        "approval": valid_approval(renderer.protocol.NATIVE_LINUX_APPROVAL_SCOPE),
        "reviewer_handoff": valid_reviewer_handoff(),
    }
    write_json(directory / "metadata.json", metadata)
    return directory


def create_result_tree_fixture(root: Path, name: str = "registered-run") -> tuple:
    directory = root / name
    directory.mkdir(parents=True)
    contents = {
        "summary.json": b'{"ok": true}\n',
        "raw.csv": b"a,b\n1,2\n",
    }
    manifest_lines = []
    for file_name, data in sorted(contents.items()):
        (directory / file_name).write_bytes(data)
        digest = hashlib.sha256(data).hexdigest()
        manifest_lines.append("%s  %s" % (digest, file_name))
    manifest = directory / "SHA256SUMS"
    manifest.write_text("\n".join(manifest_lines) + "\n", encoding="utf-8")
    pin = hashlib.sha256(manifest.read_bytes()).hexdigest()
    return directory, pin


class EvidenceIntegrityTests(unittest.TestCase):
    def test_verify_result_tree_accepts_registered_directory(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            create_result_tree_fixture(root)
            pins = {"registered-run": hashlib.sha256(
                (root / "registered-run" / "SHA256SUMS").read_bytes()
            ).hexdigest()}
            self.assertEqual(
                renderer.verify_result_tree(root, pins),
                ["registered-run"],
            )

    def test_verify_result_tree_rejects_pinned_manifest_mismatch(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            directory, pin = create_result_tree_fixture(root)
            (directory / "summary.json").write_bytes(b'{"ok": false}\n')
            manifest = directory / "SHA256SUMS"
            contents = {"summary.json": b'{"ok": false}\n', "raw.csv": b"a,b\n1,2\n"}
            manifest.write_text(
                "\n".join(
                    "%s  %s" % (hashlib.sha256(data).hexdigest(), name)
                    for name, data in sorted(contents.items())
                )
                + "\n",
                encoding="utf-8",
            )
            with self.assertRaisesRegex(renderer.RenderError, "digest mismatch"):
                renderer.verify_result_tree(root, {"registered-run": pin})

    def test_verify_result_tree_rejects_extra_file(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            directory, pin = create_result_tree_fixture(root)
            (directory / "extra.txt").write_text("unexpected\n", encoding="utf-8")
            with self.assertRaisesRegex(renderer.RenderError, "extra files"):
                renderer.verify_result_tree(root, {"registered-run": pin})

    def test_verify_result_tree_rejects_missing_file(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            directory, pin = create_result_tree_fixture(root)
            (directory / "raw.csv").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing file"):
                renderer.verify_result_tree(root, {"registered-run": pin})

    def test_verify_result_tree_rejects_unregistered_directory(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            _directory, pin = create_result_tree_fixture(root)
            (root / "unregistered-run").mkdir()
            with self.assertRaisesRegex(
                renderer.RenderError, "unregistered result directory"
            ):
                renderer.verify_result_tree(root, {"registered-run": pin})

    def test_verify_result_tree_rejects_missing_registered_directory(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            root = Path(temp_dir)
            _directory, pin = create_result_tree_fixture(root)
            with self.assertRaisesRegex(
                renderer.RenderError, "registered result directory is missing"
            ):
                renderer.verify_result_tree(
                    root,
                    {"registered-run": pin, "missing-run": "0" * 64},
                )


class PlatformLimitedArchiveTests(unittest.TestCase):
    archive_source = (
        REPO_ROOT
        / "experiments"
        / "single-node"
        / "platform-limited"
        / "wsl2-20261229"
    )

    def copy_archive(self, directory: Path) -> Path:
        target = directory / "platform-limited" / "wsl2-20261229"
        shutil.copytree(self.archive_source, target)
        return target

    def archive_pins(self, archive: Path) -> dict:
        return {
            "wsl2-20261229": {
                name: hashlib.sha256((archive / name).read_bytes()).hexdigest()
                for name in ("SHA256SUMS", "manifest.json")
            }
        }

    def rewrite_checksums(self, archive: Path) -> None:
        lines = []
        for path in sorted(archive.rglob("*")):
            if not path.is_file():
                continue
            relative = path.relative_to(archive).as_posix()
            if relative in ("SHA256SUMS", "manifest.json"):
                continue
            lines.append(
                "%s  %s" % (hashlib.sha256(path.read_bytes()).hexdigest(), relative)
            )
        (archive / "SHA256SUMS").write_text(
            "\n".join(lines) + "\n", encoding="utf-8"
        )

    def test_platform_limited_archive_accepts_external_pins(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            archive = self.copy_archive(Path(temp_dir))
            self.assertEqual(
                renderer.verify_platform_limited_archive(
                    archive.parent, self.archive_pins(archive)
                ),
                ["wsl2-20261229"],
            )

    def test_platform_limited_archive_rejects_rewritten_checksums(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            archive = self.copy_archive(Path(temp_dir))
            pins = self.archive_pins(archive)
            trial_path = archive / "lease" / "lease_trials.csv"
            trial_path.write_text(
                trial_path.read_text(encoding="utf-8") + "tampered\n",
                encoding="utf-8",
            )
            self.rewrite_checksums(archive)
            with self.assertRaisesRegex(renderer.RenderError, "external pin mismatch"):
                renderer.verify_platform_limited_archive(archive.parent, pins)

    def test_platform_limited_archive_rejects_manifest_tamper(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            archive = self.copy_archive(Path(temp_dir))
            pins = self.archive_pins(archive)
            manifest_path = archive / "manifest.json"
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            manifest["status"] = "tampered"
            write_json(manifest_path, manifest)
            with self.assertRaisesRegex(renderer.RenderError, "external pin mismatch"):
                renderer.verify_platform_limited_archive(archive.parent, pins)

    def test_platform_limited_archive_rejects_extra_and_missing_files(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            archive = self.copy_archive(Path(temp_dir))
            pins = self.archive_pins(archive)
            (archive / "extra.txt").write_text("unexpected\n", encoding="utf-8")
            with self.assertRaisesRegex(renderer.RenderError, "extra files"):
                renderer.verify_platform_limited_archive(archive.parent, pins)
        with tempfile.TemporaryDirectory() as temp_dir:
            archive = self.copy_archive(Path(temp_dir))
            pins = self.archive_pins(archive)
            (archive / "lease" / "lease_trials.csv").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing file"):
                renderer.verify_platform_limited_archive(archive.parent, pins)

    def test_platform_limited_archive_rejects_claim_grade_manifest(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            archive = self.copy_archive(Path(temp_dir))
            manifest_path = archive / "manifest.json"
            manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
            manifest["claim_grade"] = True
            write_json(manifest_path, manifest)
            pins = self.archive_pins(archive)
            with self.assertRaisesRegex(
                renderer.RenderError, "must keep claim_grade=false"
            ):
                renderer.verify_platform_limited_archive(archive.parent, pins)


class FrozenCollectTests(unittest.TestCase):
    def frozen_collect_dir(self) -> Path:
        return REPO_ROOT / "experiments" / "single-node" / "results" / "collect-2026-12-28"

    def test_v1_raw_mutation_fails_check(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            temp_path = Path(temp_dir)
            collect_dir = temp_path / "collect-2026-12-28"
            shutil.copytree(self.frozen_collect_dir(), collect_dir)
            output_dir = temp_path / "generated"
            with contextlib.redirect_stdout(io.StringIO()):
                status = renderer.main(
                    [
                        "--results-dir",
                        str(collect_dir),
                        "--output-dir",
                        str(output_dir),
                    ]
                )
            self.assertEqual(status, 0)
            raw_path = collect_dir / "raw_measurements.csv"
            rows = read_csv_rows(raw_path)
            for row in rows:
                if row["trial_kind"] == "grid":
                    row["measured_free_mib"] = str(
                        int(row["measured_free_mib"]) + 1000
                    )
                    break
            with raw_path.open("w", encoding="utf-8", newline="") as handle:
                writer = csv.DictWriter(handle, fieldnames=list(rows[0].keys()))
                writer.writeheader()
                writer.writerows(rows)
            with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(
                io.StringIO()
            ):
                status = renderer.main(
                    [
                        "--results-dir",
                        str(collect_dir),
                        "--output-dir",
                        str(output_dir),
                        "--check",
                    ]
                )
            self.assertNotEqual(status, 0)

    def test_v1_baseline_mutation_fails_generated_check(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            temp_path = Path(temp_dir)
            collect_dir = temp_path / "collect-2026-12-28"
            shutil.copytree(self.frozen_collect_dir(), collect_dir)
            output_dir = temp_path / "generated"
            with contextlib.redirect_stdout(io.StringIO()):
                self.assertEqual(
                    renderer.main(
                        [
                            "--results-dir",
                            str(collect_dir),
                            "--output-dir",
                            str(output_dir),
                        ]
                    ),
                    0,
                )
            raw_path = collect_dir / "raw_measurements.csv"
            rows = read_csv_rows(raw_path)
            for row in rows:
                if row["trial_kind"] == "grid":
                    row["baseline_used_mib"] = str(
                        int(row["baseline_used_mib"]) + 500
                    )
                    break
            with raw_path.open("w", encoding="utf-8", newline="") as handle:
                writer = csv.DictWriter(handle, fieldnames=list(rows[0].keys()))
                writer.writeheader()
                writer.writerows(rows)
            with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(
                io.StringIO()
            ):
                status = renderer.main(
                    [
                        "--results-dir",
                        str(collect_dir),
                        "--output-dir",
                        str(output_dir),
                        "--check",
                    ]
                )
            self.assertEqual(status, 1)

    def test_v1_notes_mutation_fails_generated_check(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            temp_path = Path(temp_dir)
            collect_dir = temp_path / "collect-2026-12-28"
            shutil.copytree(self.frozen_collect_dir(), collect_dir)
            output_dir = temp_path / "generated"
            with contextlib.redirect_stdout(io.StringIO()):
                self.assertEqual(
                    renderer.main(
                        [
                            "--results-dir",
                            str(collect_dir),
                            "--output-dir",
                            str(output_dir),
                        ]
                    ),
                    0,
                )
            raw_path = collect_dir / "raw_measurements.csv"
            rows = read_csv_rows(raw_path)
            for row in rows:
                if row["trial_kind"] == "grid":
                    row["notes"] = "mutated"
                    break
            with raw_path.open("w", encoding="utf-8", newline="") as handle:
                writer = csv.DictWriter(handle, fieldnames=list(rows[0].keys()))
                writer.writeheader()
                writer.writerows(rows)
            with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(
                io.StringIO()
            ):
                status = renderer.main(
                    [
                        "--results-dir",
                        str(collect_dir),
                        "--output-dir",
                        str(output_dir),
                        "--check",
                    ]
                )
            self.assertEqual(status, 1)

    def test_v1_metadata_mismatch_fails_validation(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            collect_dir = Path(temp_dir) / "collect-2026-12-28"
            shutil.copytree(self.frozen_collect_dir(), collect_dir)
            metadata_path = collect_dir / "metadata.json"
            metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
            metadata["expected"]["decision_rows"] = 361
            write_json(metadata_path, metadata)
            with contextlib.redirect_stdout(io.StringIO()), contextlib.redirect_stderr(
                io.StringIO()
            ):
                status = renderer.main(
                    [
                        "--results-dir",
                        str(collect_dir),
                        "--output-dir",
                        str(Path(temp_dir) / "generated"),
                    ]
                )
            self.assertEqual(status, 2)

    def test_negative_metrics_from_frozen_v1(self) -> None:
        collect_dir = self.frozen_collect_dir()
        summary = renderer.load_json(collect_dir / "summary.json")
        metadata = renderer.load_json(collect_dir / "metadata.json")
        decisions = renderer.load_decisions(collect_dir / "decisions.csv")
        raw_rows = renderer.load_raw_measurements(
            collect_dir / "raw_measurements.csv", require_version_two=False
        )
        data = renderer.validate_legacy_v1_collect(
            summary, metadata, decisions, raw_rows, collect_dir
        )
        metrics = renderer.compute_negative_metrics(data, raw_rows)
        self.assertEqual(metrics["prevented_startup_failures_default_margin"], 0)
        self.assertEqual(metrics["false_reject_fraction_default_margin"], 1.0)
        self.assertAlmostEqual(metrics["false_reject_fraction_default_margin"], 1.0)
        self.assertAlmostEqual(metrics["false_reject_fraction_min_margin"], 1.0)
        self.assertAlmostEqual(metrics["false_reject_fraction_max_margin"], 1.0)
        self.assertEqual(metrics["baseline_used_min_mib"], 624)
        self.assertEqual(metrics["baseline_used_max_mib"], 1487)
        self.assertEqual(metrics["baseline_used_drift_mib"], 863)
        self.assertEqual(metrics["cu_mem_get_info_max_overstatement_mib"], 4797)
        self.assertEqual(metrics["cu_mem_get_info_min_difference_mib"], -213)
        self.assertEqual(metrics["cu_mem_get_info_max_absolute_difference_mib"], 4797)
        self.assertEqual(metrics["cu_mem_get_info_overstatement_trial_count"], 50)
        self.assertEqual(metrics["grid_trial_count"], 60)
        self.assertEqual(
            [item["margin_mib"] for item in metrics["per_margin"]],
            [0, 256, 512, 1024, 2048],
        )
        self.assertTrue(
            all(
                item["false_reject_fraction"] == 1.0
                for item in metrics["per_margin"]
            )
        )
        self.assertTrue(
            all(item["prevented_startup_failures"] == 0 for item in metrics["per_margin"])
        )
        generated_dir = REPO_ROOT / "paper" / "generated"
        for filename in renderer.NEGATIVE_GENERATED_FILES:
            self.assertTrue((generated_dir / filename).is_file(), filename)
        numbers = (generated_dir / renderer.NEGATIVE_NUMBERS_FILE).read_text(
            encoding="utf-8"
        )
        self.assertIn(
            r"\newcommand{\collectNegativeBaselineUsedDriftMib}{863}", numbers
        )
        self.assertIn(
            r"\newcommand{\collectNegativeCuMemGetInfoMaxOverstatementMib}{4797}",
            numbers,
        )


class TouchProbeTests(unittest.TestCase):
    def probe_dir(self, name: str) -> Path:
        return (
            REPO_ROOT
            / "experiments"
            / "single-node"
            / "results"
            / name
        )

    def test_known_v2_metadata_erratum_is_explicit_and_not_fabricated(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            probe_dir = Path(temp_dir) / "wddm-touch-probe-2026-12-28"
            shutil.copytree(self.probe_dir("wddm-touch-probe-2026-12-28"), probe_dir)
            probe = renderer.load_touch_probe(probe_dir, REPO_ROOT)
            self.assertEqual(
                probe["metadata_erratum"],
                renderer.KNOWN_TOUCH_PROBE_ERRATUM_MARKER,
            )
            self.assertFalse(probe["provenance"]["recorded"])
            self.assertTrue(probe["provenance"]["legacy_unrecorded"])
            self.assertNotIn("git_commit", probe["provenance"])
            self.assertNotIn("scripts", probe["provenance"])

    def test_unknown_probe_metadata_mismatch_fails(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            probe_dir = Path(temp_dir) / "wddm-touch-probe-2026-12-28"
            shutil.copytree(self.probe_dir("wddm-touch-probe-2026-12-28"), probe_dir)
            metadata_path = probe_dir / "metadata.json"
            metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
            metadata["grid"]["margins_mib"] = [1024]
            write_json(metadata_path, metadata)
            with self.assertRaisesRegex(renderer.RenderError, "disagrees"):
                renderer.load_touch_probe(probe_dir, REPO_ROOT)

    def test_probe_raw_mutation_fails_validation(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            probe_dir = Path(temp_dir) / "wddm-touch-probe-2026-12-28"
            shutil.copytree(self.probe_dir("wddm-touch-probe-2026-12-28"), probe_dir)
            raw_path = probe_dir / "raw_measurements.csv"
            rows = read_csv_rows(raw_path)
            for row in rows:
                if row["trial_kind"] == "grid":
                    row["measured_free_mib"] = str(
                        int(row["measured_free_mib"]) - 500
                    )
                    break
            with raw_path.open("w", encoding="utf-8", newline="") as handle:
                writer = csv.DictWriter(handle, fieldnames=list(rows[0].keys()))
                writer.writeheader()
                writer.writerows(rows)
            with self.assertRaises(renderer.RenderError):
                renderer.load_touch_probe(probe_dir, REPO_ROOT)

    def test_consistent_new_probe_metadata_passes_with_provenance(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            probe_dir = Path(temp_dir) / "wddm-touch-probe-2026-12-28"
            shutil.copytree(self.probe_dir("wddm-touch-probe-2026-12-28"), probe_dir)
            metadata_path = probe_dir / "metadata.json"
            metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
            metadata["grid"]["margins_mib"] = [0, 256, 512, 1024, 2048]
            metadata["expected"]["decision_rows"] = 6
            metadata["platform_class"] = "windows-wddm"
            metadata["kernel_release"] = "10.0.26100"
            metadata["provenance"] = valid_provenance()
            write_json(metadata_path, metadata)
            probe = renderer.load_touch_probe(probe_dir, REPO_ROOT)
            self.assertIsNone(probe["metadata_erratum"])
            self.assertTrue(probe["provenance"]["recorded"])
            self.assertEqual(
                probe["provenance"]["git_commit"],
                valid_provenance()["git_commit"],
            )


class NativeCollectTests(unittest.TestCase):
    def test_valid_native_collect_renders(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            temp_path = Path(temp_dir)
            fixture = create_native_collect_fixture(temp_path / "native")
            output_dir = temp_path / "generated"
            with contextlib.redirect_stdout(io.StringIO()):
                status = renderer.main(
                    [
                        "--native-collect-dir",
                        str(fixture),
                        "--output-dir",
                        str(output_dir),
                    ]
                )
                self.assertEqual(status, 0)
                check_status = renderer.main(
                    [
                        "--native-collect-dir",
                        str(fixture),
                        "--output-dir",
                        str(output_dir),
                        "--check",
                    ]
                )
            self.assertEqual(check_status, 0)
            for filename in (
                renderer.NATIVE_COLLECT_NUMBERS_FILE,
                renderer.NATIVE_COLLECT_STATEMENT_FILE,
                renderer.NATIVE_COLLECT_TABLE_FILE,
            ):
                self.assertTrue((output_dir / filename).is_file(), filename)

    def test_native_collect_rejects_invalid_platform(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_native_collect_fixture(
                Path(temp_dir) / "native", platform_class="windows-wddm"
            )
            with self.assertRaisesRegex(renderer.RenderError, "native-linux"):
                renderer.build_native_collect_files(fixture, REPO_ROOT)

    def test_native_collect_rejects_failed_criteria(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_native_collect_fixture(
                Path(temp_dir) / "native", actual_failure=False
            )
            with self.assertRaises(renderer.RenderError):
                renderer.build_native_collect_files(fixture, REPO_ROOT)

    def test_native_collect_rejects_tampered_summary_criteria(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_native_collect_fixture(Path(temp_dir) / "native")
            summary_path = fixture / "summary.json"
            summary = json.loads(summary_path.read_text(encoding="utf-8"))
            summary["criteria"][0]["holds"] = False
            write_json(summary_path, summary)
            with self.assertRaisesRegex(renderer.RenderError, "criterion failed"):
                renderer.build_native_collect_files(fixture, REPO_ROOT)

    def test_native_collect_rejects_missing_raw_or_summary(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_native_collect_fixture(Path(temp_dir) / "native")
            (fixture / "raw_measurements.csv").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing input file"):
                renderer.build_native_collect_files(fixture, REPO_ROOT)
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_native_collect_fixture(Path(temp_dir) / "native")
            (fixture / "summary.json").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing input file"):
                renderer.build_native_collect_files(fixture, REPO_ROOT)

    def test_native_collect_rejects_missing_and_malformed_provenance(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_native_collect_fixture(
                Path(temp_dir) / "native", include_provenance=False
            )
            with self.assertRaisesRegex(renderer.RenderError, "missing provenance"):
                renderer.build_native_collect_files(fixture, REPO_ROOT)
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_native_collect_fixture(Path(temp_dir) / "native")
            metadata_path = fixture / "metadata.json"
            metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
            metadata["provenance"]["tracked_tree"] = "unknown"
            write_json(metadata_path, metadata)
            with self.assertRaisesRegex(renderer.RenderError, "tracked_tree"):
                renderer.build_native_collect_files(fixture, REPO_ROOT)

    def test_native_collect_rejects_incomplete_claim_grade_evidence(self) -> None:
        cases = (
            (
                "dirty-tree",
                lambda metadata: metadata["provenance"].update(
                    {"tracked_tree": "dirty"}
                ),
                "clean tracked tree",
            ),
            (
                "approval-missing",
                lambda metadata: metadata.pop("approval"),
                "approval",
            ),
            (
                "approval-field",
                lambda metadata: metadata["approval"].update(
                    {"approved_by": ""}
                ),
                "approval field approved_by",
            ),
            (
                "approval-scope",
                lambda metadata: metadata["approval"].update(
                    {
                        "approval_scope": renderer.protocol.CLOSED_LOOP_APPROVAL_SCOPE
                    }
                ),
                "approval scope",
            ),
            (
                "reviewer-missing",
                lambda metadata: metadata.pop("reviewer_handoff"),
                "reviewer handoff",
            ),
            (
                "reviewer-field",
                lambda metadata: metadata["reviewer_handoff"].update(
                    {"handoff_reference": ""}
                ),
                "reviewer handoff field handoff_reference",
            ),
            (
                "reviewer-self-attested",
                lambda metadata: metadata["reviewer_handoff"].update(
                    {"self_attestation": True}
                ),
                "self_attestation=false",
            ),
            (
                "reviewer-equals-approver",
                lambda metadata: metadata["reviewer_handoff"].update(
                    {"reviewer": "Owner-Approver"}
                ),
                "separate from approved_by",
            ),
        )
        with tempfile.TemporaryDirectory() as temp_dir:
            base = Path(temp_dir)
            for name, mutate, message in cases:
                with self.subTest(case=name):
                    fixture = create_native_collect_fixture(base / name)
                    metadata_path = fixture / "metadata.json"
                    metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
                    mutate(metadata)
                    write_json(metadata_path, metadata)
                    with self.assertRaisesRegex(renderer.RenderError, message):
                        renderer.build_native_collect_files(fixture, REPO_ROOT)


class ClusterGateTests(unittest.TestCase):
    def test_valid_cluster_gate_renders(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            temp_path = Path(temp_dir)
            fixture = create_cluster_gate_fixture(temp_path / "cluster")
            output_dir = temp_path / "generated"
            with contextlib.redirect_stdout(io.StringIO()):
                status = renderer.main(
                    [
                        "--cluster-dir",
                        str(fixture),
                        "--output-dir",
                        str(output_dir),
                    ]
                )
                self.assertEqual(status, 0)
                check_status = renderer.main(
                    [
                        "--cluster-dir",
                        str(fixture),
                        "--output-dir",
                        str(output_dir),
                        "--check",
                    ]
                )
            self.assertEqual(check_status, 0)
            for filename in (
                renderer.CLUSTER_GATE_NUMBERS_FILE,
                renderer.CLUSTER_GATE_STATEMENT_FILE,
                renderer.CLUSTER_GATE_TABLE_FILE,
            ):
                self.assertTrue((output_dir / filename).is_file(), filename)

    def test_cluster_gate_rejects_invalid_platform(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_cluster_gate_fixture(
                Path(temp_dir) / "cluster", platform_class="wsl2"
            )
            with self.assertRaisesRegex(renderer.RenderError, "native-linux"):
                renderer.build_cluster_files(fixture, REPO_ROOT)

    def test_cluster_gate_rejects_failed_criteria(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_cluster_gate_fixture(
                Path(temp_dir) / "cluster", startup_failure=False
            )
            with self.assertRaises(renderer.RenderError):
                renderer.build_cluster_files(fixture, REPO_ROOT)

    def test_cluster_gate_rejects_missing_raw_or_summary(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_cluster_gate_fixture(Path(temp_dir) / "cluster")
            (fixture / "cluster_gate_trials.csv").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing input file"):
                renderer.build_cluster_files(fixture, REPO_ROOT)
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_cluster_gate_fixture(Path(temp_dir) / "cluster")
            (fixture / "cluster_gate_summary.json").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing cluster gate summary"):
                renderer.build_cluster_files(fixture, REPO_ROOT)

    def test_cluster_gate_rejects_summary_mismatch(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_cluster_gate_fixture(Path(temp_dir) / "cluster")
            summary_path = fixture / "cluster_gate_summary.json"
            summary = json.loads(summary_path.read_text(encoding="utf-8"))
            summary["gate"]["admitted"] += 1
            write_json(summary_path, summary)
            with self.assertRaisesRegex(renderer.RenderError, "differs from raw"):
                renderer.build_cluster_files(fixture, REPO_ROOT)


class LeaseTests(unittest.TestCase):
    def test_valid_lease_renders(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            temp_path = Path(temp_dir)
            fixture = create_lease_fixture(temp_path / "lease")
            output_dir = temp_path / "generated"
            with contextlib.redirect_stdout(io.StringIO()):
                status = renderer.main(
                    [
                        "--lease-dir",
                        str(fixture),
                        "--output-dir",
                        str(output_dir),
                    ]
                )
                self.assertEqual(status, 0)
                check_status = renderer.main(
                    [
                        "--lease-dir",
                        str(fixture),
                        "--output-dir",
                        str(output_dir),
                        "--check",
                    ]
                )
            self.assertEqual(check_status, 0)
            for filename in (
                renderer.LEASE_NUMBERS_FILE,
                renderer.LEASE_STATEMENT_FILE,
                renderer.LEASE_TABLE_FILE,
            ):
                self.assertTrue((output_dir / filename).is_file(), filename)

    def test_lease_rejects_invalid_platform(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_lease_fixture(
                Path(temp_dir) / "lease", platform_class="windows-wddm"
            )
            with self.assertRaisesRegex(renderer.RenderError, "native-linux"):
                renderer.build_lease_files(fixture, REPO_ROOT)

    def test_lease_rejects_failed_criteria(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_lease_fixture(
                Path(temp_dir) / "lease", valid_evidence=False
            )
            with self.assertRaises(renderer.RenderError):
                renderer.build_lease_files(fixture, REPO_ROOT)

    def test_lease_rejects_missing_raw_or_summary(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_lease_fixture(Path(temp_dir) / "lease")
            (fixture / "lease_trials.csv").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing input file"):
                renderer.build_lease_files(fixture, REPO_ROOT)
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_lease_fixture(Path(temp_dir) / "lease")
            (fixture / "lease_summary.json").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing lease summary"):
                renderer.build_lease_files(fixture, REPO_ROOT)


class ActiveEvidenceScopeTests(unittest.TestCase):
    def test_active_renderer_rejects_wsl2_and_non_native_inputs(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            base = Path(temp_dir)
            for platform_class in ("wsl2", "windows-wddm", "other"):
                with self.subTest(kind="collect", platform_class=platform_class):
                    fixture = create_native_collect_fixture(
                        base / ("collect-%s" % platform_class),
                        platform_class=platform_class,
                    )
                    with self.assertRaisesRegex(renderer.RenderError, "native-linux"):
                        renderer.build_native_collect_files(fixture, REPO_ROOT)
                with self.subTest(kind="cluster", platform_class=platform_class):
                    fixture = create_cluster_gate_fixture(
                        base / ("cluster-%s" % platform_class),
                        platform_class=platform_class,
                    )
                    with self.assertRaisesRegex(renderer.RenderError, "native-linux"):
                        renderer.build_cluster_files(fixture, REPO_ROOT)
                with self.subTest(kind="lease", platform_class=platform_class):
                    fixture = create_lease_fixture(
                        base / ("lease-%s" % platform_class),
                        platform_class=platform_class,
                    )
                    with self.assertRaisesRegex(renderer.RenderError, "native-linux"):
                        renderer.build_lease_files(fixture, REPO_ROOT)

    def test_platform_limited_scope_is_not_active_evidence(self) -> None:
        cases = (
            ("mode", {"mode": "lease-only"}),
            ("claim_grade", {"claim_grade": False}),
            ("scope", {"evidence_scope": "platform-limited-wsl2"}),
        )
        with tempfile.TemporaryDirectory() as temp_dir:
            base = Path(temp_dir)
            for name, fields in cases:
                with self.subTest(field=name, kind="lease"):
                    fixture = create_lease_fixture(base / ("lease-%s" % name))
                    metadata_path = fixture / "metadata.json"
                    metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
                    metadata.update(fields)
                    write_json(metadata_path, metadata)
                    with self.assertRaisesRegex(
                        renderer.RenderError, "not active evidence"
                    ):
                        renderer.build_lease_files(fixture, REPO_ROOT)
                with self.subTest(field=name, kind="cluster"):
                    fixture = create_cluster_gate_fixture(
                        base / ("cluster-%s" % name)
                    )
                    metadata_path = fixture / "metadata.json"
                    metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
                    metadata.update(fields)
                    write_json(metadata_path, metadata)
                    with self.assertRaisesRegex(
                        renderer.RenderError, "not active evidence"
                    ):
                        renderer.build_cluster_files(fixture, REPO_ROOT)
                with self.subTest(field=name, kind="collect"):
                    fixture = create_native_collect_fixture(
                        base / ("collect-%s" % name)
                    )
                    metadata_path = fixture / "metadata.json"
                    metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
                    metadata.update(fields)
                    write_json(metadata_path, metadata)
                    with self.assertRaisesRegex(
                        renderer.RenderError, "not active evidence"
                    ):
                        renderer.build_native_collect_files(fixture, REPO_ROOT)

    def test_cluster_and_lease_reject_incomplete_claim_grade_evidence(self) -> None:
        cases = (
            (
                "dirty-tree",
                lambda metadata: metadata["provenance"].update(
                    {"tracked_tree": "dirty"}
                ),
                "clean tracked tree",
            ),
            (
                "approval-missing",
                lambda metadata: metadata.pop("approval"),
                "approval",
            ),
            (
                "approval-field",
                lambda metadata: metadata["approval"].update(
                    {"approval_reference": ""}
                ),
                "approval field approval_reference",
            ),
            (
                "approval-scope",
                lambda metadata: metadata["approval"].update(
                    {
                        "approval_scope": renderer.protocol.CLOSED_LOOP_APPROVAL_SCOPE
                    }
                ),
                "approval scope",
            ),
            (
                "reviewer-missing",
                lambda metadata: metadata.pop("reviewer_handoff"),
                "reviewer handoff",
            ),
            (
                "reviewer-self-attested",
                lambda metadata: metadata["reviewer_handoff"].update(
                    {"self_attestation": True}
                ),
                "self_attestation=false",
            ),
            (
                "reviewer-equals-approver",
                lambda metadata: metadata["reviewer_handoff"].update(
                    {"reviewer": "owner-approver"}
                ),
                "separate from approved_by",
            ),
        )
        with tempfile.TemporaryDirectory() as temp_dir:
            base = Path(temp_dir)
            for kind, builder, build_files in (
                ("cluster", create_cluster_gate_fixture, renderer.build_cluster_files),
                ("lease", create_lease_fixture, renderer.build_lease_files),
            ):
                for name, mutate, message in cases:
                    with self.subTest(kind=kind, case=name):
                        fixture = builder(base / ("%s-%s" % (kind, name)))
                        metadata_path = fixture / "metadata.json"
                        metadata = json.loads(
                            metadata_path.read_text(encoding="utf-8")
                        )
                        mutate(metadata)
                        write_json(metadata_path, metadata)
                        with self.assertRaisesRegex(renderer.RenderError, message):
                            build_files(fixture, REPO_ROOT)

    def test_lease_only_results_kind_is_not_active(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            directory = Path(temp_dir) / "lease-only"
            directory.mkdir(parents=True)
            write_json(
                directory / "metadata.json",
                {
                    "schema": "single-node-lease-only-metadata/v1",
                    "kind": "lease-only",
                    "mode": "lease-only",
                    "claim_grade": False,
                    "evidence_scope": "platform-limited-wsl2",
                },
            )
            with self.assertRaisesRegex(renderer.RenderError, "not active evidence"):
                renderer.detect_results_kind(directory)
            with self.assertRaisesRegex(renderer.RenderError, "not active evidence"):
                renderer.build_run_files(directory, (), REPO_ROOT)


def closed_loop_row(**overrides: object) -> dict:
    row = {
        "trial_id": "production_closed_loop-rep1",
        "arm": renderer.protocol.CLOSED_LOOP_ARM,
        "repeat": 1,
        "order": 1,
        "preflight_components_ready": True,
        "baseline_samples": renderer.protocol.CLOSED_LOOP_BASELINE_SAMPLES,
        "baseline_drift_mib": 42,
        "baseline_stable": True,
        "controller_lease_created": True,
        "pod_uid_bound": True,
        "activated_before_gate_release": True,
        "scheduling_gate_removed": True,
        "pod_bound": True,
        "startup_result": "succeeded",
        "holding_used_mib": 6600,
        "delete_requested_ms": 10000,
        "negative_control_offset_ms": 15000,
        "negative_control_pod_present": True,
        "negative_control_device_released": False,
        "negative_control_lease_state": "active",
        "negative_control_observer_blocked": True,
        "negative_control_second_pod_bound": False,
        "premature_release": False,
        "pod_gone_ms": 20000,
        "device_released_ms": 21000,
        "lease_release_ms": 21400,
        "terminal_state": "released",
        "release_after_observations": True,
        "observed_by": "observer",
        "observer_terminal_action_ok": True,
        "post_release_reuse_lease_created": True,
        "post_release_reuse_bound": True,
        "post_release_reuse_released": True,
        "harness_lease_mutation_requests": 0,
        "notes": "",
    }
    row.update(overrides)
    return row


def create_closed_loop_fixture(
    directory: Path,
    platform_class: str = "native-linux",
    claim_grade: bool = True,
    include_provenance: bool = True,
    timer_paired: bool = False,
    baseline_drift_mib: int = 42,
    row_overrides: object = None,
) -> Path:
    directory.mkdir(parents=True, exist_ok=True)
    overrides = dict(row_overrides or {})
    rows = []
    for item in renderer.protocol.build_closed_loop_order():
        row = closed_loop_row(
            trial_id=item["trial_id"],
            repeat=item["repeat"],
            order=item["order"],
            **overrides,
        )
        rows.append(row)
    write_csv_rows(
        directory / "closed_loop_trials.csv",
        renderer.protocol.CLOSED_LOOP_COLUMNS,
        rows,
    )
    written_rows = read_csv_rows(directory / "closed_loop_trials.csv")
    summary = renderer.protocol.summarize_closed_loop(written_rows)
    write_json(directory / "closed_loop_summary.json", summary)
    metadata = {
        "schema": renderer.protocol.CLOSED_LOOP_METADATA_SCHEMA,
        "kind": "closed-loop",
        "mode": renderer.protocol.CLOSED_LOOP_MODE,
        "claim_grade": claim_grade,
        "evidence_scope": "native-linux",
        "protocol": "v2-touch",
        "status": "complete",
        "platform_class": platform_class,
        "kernel_release": "6.8.0-generic",
        "machine": "x86_64",
        "python": "3.12.2",
        "grids": {
            "closed_loop": {
                "request_mib": renderer.protocol.LEASE_REQUEST_MIB,
                "margin_mib": renderer.protocol.LEASE_MARGIN_MIB,
                "repeats": renderer.protocol.CLOSED_LOOP_REPEATS,
                "seed": renderer.protocol.CLOSED_LOOP_SEED,
                "max_age": renderer.protocol.CLOSED_LOOP_MAX_AGE,
                "telemetry_interval_ms": renderer.protocol.CLOSED_LOOP_TELEMETRY_INTERVAL_MS,
                "baseline_samples": renderer.protocol.CLOSED_LOOP_BASELINE_SAMPLES,
                "baseline_drift_tolerance_mib": renderer.protocol.CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB,
            }
        },
        "timer_arm": {
            "paired": timer_paired,
            "reason": "timer-only baseline remains in the harness-driven lease phase",
        },
        "deployment_contract": dict(
            renderer.protocol.CLOSED_LOOP_DEPLOYMENT_CONTRACT
        ),
        "approval": valid_approval(),
        "reviewer_handoff": valid_reviewer_handoff(),
        "source": valid_source(),
        "baseline": {
            "samples": renderer.protocol.CLOSED_LOOP_BASELINE_SAMPLES,
            "used_mib": 1500,
            "drift_mib": baseline_drift_mib,
            "tolerance_mib": renderer.protocol.CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB,
            "stable": baseline_drift_mib
            <= renderer.protocol.CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB,
        },
    }
    if include_provenance:
        metadata["provenance"] = valid_provenance()
    write_json(directory / "metadata.json", metadata)
    return directory


class ClosedLoopHandoffTests(unittest.TestCase):
    def test_valid_closed_loop_handoff_passes(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_closed_loop_fixture(Path(temp_dir) / "closed-loop")
            data = renderer.validate_closed_loop_handoff(fixture)
            self.assertEqual(
                data["summary"]["validity"]["trials"],
                renderer.protocol.CLOSED_LOOP_REPEATS,
            )
            self.assertTrue(all(item["holds"] for item in data["summary"]["criteria"]))
            with contextlib.redirect_stdout(io.StringIO()):
                status = renderer.main(
                    ["--closed-loop-handoff", str(fixture)]
                )
            self.assertEqual(status, 0)

    def test_closed_loop_handoff_rejects_non_native_or_scope(self) -> None:
        cases = (
            ("platform", {"platform_class": "wsl2"}),
            ("scope", {"evidence_scope": "platform-limited-wsl2"}),
        )
        with tempfile.TemporaryDirectory() as temp_dir:
            base = Path(temp_dir)
            for name, fields in cases:
                with self.subTest(field=name):
                    fixture = create_closed_loop_fixture(base / name)
                    metadata_path = fixture / "metadata.json"
                    metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
                    metadata.update(fields)
                    write_json(metadata_path, metadata)
                    with self.assertRaises(renderer.RenderError):
                        renderer.validate_closed_loop_handoff(fixture)

    def test_closed_loop_handoff_rejects_claim_grade_or_provenance_gaps(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            base = Path(temp_dir)
            fixture = create_closed_loop_fixture(base / "claim", claim_grade=False)
            with self.assertRaisesRegex(renderer.RenderError, "claim_grade"):
                renderer.validate_closed_loop_handoff(fixture)
            fixture = create_closed_loop_fixture(
                base / "missing-provenance", include_provenance=False
            )
            with self.assertRaisesRegex(renderer.RenderError, "provenance"):
                renderer.validate_closed_loop_handoff(fixture)
            fixture = create_closed_loop_fixture(base / "dirty")
            metadata_path = fixture / "metadata.json"
            metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
            metadata["provenance"]["tracked_tree"] = "dirty"
            write_json(metadata_path, metadata)
            with self.assertRaisesRegex(renderer.RenderError, "clean tracked tree"):
                renderer.validate_closed_loop_handoff(fixture)

    def test_closed_loop_handoff_rejects_timer_pairing_or_baseline_drift(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            base = Path(temp_dir)
            fixture = create_closed_loop_fixture(base / "paired", timer_paired=True)
            with self.assertRaisesRegex(renderer.RenderError, "timer-arm"):
                renderer.validate_closed_loop_handoff(fixture)
            fixture = create_closed_loop_fixture(
                base / "drift",
                baseline_drift_mib=renderer.protocol.CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB
                + 1,
            )
            with self.assertRaisesRegex(renderer.RenderError, "baseline"):
                renderer.validate_closed_loop_handoff(fixture)

    def test_closed_loop_handoff_rejects_failed_criterion_or_summary_drift(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            base = Path(temp_dir)
            fixture = create_closed_loop_fixture(
                base / "premature", row_overrides={"premature_release": True}
            )
            with self.assertRaisesRegex(renderer.RenderError, "criteria failed"):
                renderer.validate_closed_loop_handoff(fixture)
            fixture = create_closed_loop_fixture(base / "mutation")
            summary_path = fixture / "closed_loop_summary.json"
            summary = json.loads(summary_path.read_text(encoding="utf-8"))
            summary["criteria"][0]["holds"] = False
            write_json(summary_path, summary)
            with self.assertRaisesRegex(renderer.RenderError, "differs from raw"):
                renderer.validate_closed_loop_handoff(fixture)

    def test_closed_loop_handoff_rejects_approval_reviewer_and_source_gaps(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            base = Path(temp_dir)
            cases = (
                (
                    "approval-missing",
                    lambda metadata: metadata.pop("approval"),
                    "approval",
                ),
                (
                    "approval-field",
                    lambda metadata: metadata["approval"].update(
                        {"approved_by": ""}
                    ),
                    "approval field approved_by",
                ),
                (
                    "approval-scope",
                    lambda metadata: metadata["approval"].update(
                        {"approval_scope": "native-linux-claim-grade"}
                    ),
                    "approval scope",
                ),
                (
                    "reviewer-missing",
                    lambda metadata: metadata.pop("reviewer_handoff"),
                    "reviewer handoff",
                ),
                (
                    "reviewer-self",
                    lambda metadata: metadata["reviewer_handoff"].update(
                        {"reviewer": "owner-approver"}
                    ),
                    "separate from approved_by",
                ),
                (
                    "reviewer-self-attested",
                    lambda metadata: metadata["reviewer_handoff"].update(
                        {"self_attestation": True}
                    ),
                    "self_attestation=false",
                ),
                (
                    "source-missing",
                    lambda metadata: metadata.pop("source"),
                    "source",
                ),
                (
                    "source-commit",
                    lambda metadata: metadata["source"].update(
                        {"commit": "f" * 40}
                    ),
                    "source commit",
                ),
                (
                    "source-bad-tree",
                    lambda metadata: metadata["source"].update(
                        {"tree": "not-a-tree"}
                    ),
                    "source tree",
                ),
                (
                    "deployment-contract",
                    lambda metadata: metadata["deployment_contract"].update(
                        {"declared_source": "allocator"}
                    ),
                    "deployment_contract",
                ),
            )
            for name, mutate, message in cases:
                with self.subTest(case=name):
                    fixture = create_closed_loop_fixture(base / name)
                    metadata_path = fixture / "metadata.json"
                    metadata = json.loads(metadata_path.read_text(encoding="utf-8"))
                    mutate(metadata)
                    write_json(metadata_path, metadata)
                    with self.assertRaisesRegex(renderer.RenderError, message):
                        renderer.validate_closed_loop_handoff(fixture)

    def test_closed_loop_handoff_rejects_missing_inputs(self) -> None:
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_closed_loop_fixture(Path(temp_dir) / "missing")
            (fixture / "closed_loop_trials.csv").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing input file"):
                renderer.validate_closed_loop_handoff(fixture)
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_closed_loop_fixture(Path(temp_dir) / "missing-summary")
            (fixture / "closed_loop_summary.json").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing input file"):
                renderer.validate_closed_loop_handoff(fixture)
        with tempfile.TemporaryDirectory() as temp_dir:
            fixture = create_closed_loop_fixture(Path(temp_dir) / "missing-metadata")
            (fixture / "metadata.json").unlink()
            with self.assertRaisesRegex(renderer.RenderError, "missing input file"):
                renderer.validate_closed_loop_handoff(fixture)


class RepositoryCheckTest(unittest.TestCase):
    def test_current_repository_check_passes(self) -> None:
        with contextlib.redirect_stdout(io.StringIO()):
            status = renderer.main(["--check"])
        self.assertEqual(status, 0)


if __name__ == "__main__":
    unittest.main()
