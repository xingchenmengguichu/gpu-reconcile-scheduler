"""Unit tests for the pure single-node experiment protocol logic."""

from __future__ import annotations

import hashlib
import http.server
import json
import re
import tempfile
import threading
import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest import mock

import harness
import single_node as protocol


REPOSITORY_ROOT = Path(__file__).resolve().parents[2]
PLATFORM_LIMITED_ARCHIVE = (
    REPOSITORY_ROOT
    / "experiments"
    / "single-node"
    / "platform-limited"
    / "wsl2-20261229"
)


def raw_row(
    trial_id: str,
    h_mib: int,
    r_mib: int,
    measured_free_mib: int,
    total_mib: int = 8188,
    result: str = "succeeded",
    failure_code: object = "",
    repeat: int = 1,
    order: int = 1,
) -> dict:
    return {
        "trial_id": trial_id,
        "trial_kind": "grid",
        "repeat": repeat,
        "order": order,
        "h_mib": h_mib,
        "r_mib": r_mib,
        "total_mib": total_mib,
        "baseline_free_mib": 5842,
        "baseline_used_mib": 2346,
        "measured_free_mib": measured_free_mib,
        "measured_used_mib": total_mib - measured_free_mib,
        "cu_free_mib": measured_free_mib,
        "cu_total_mib": total_mib,
        "touch_pages": result != "succeeded",
        "actual_alloc_result": result,
        "actual_allocated_mib": r_mib if result == "succeeded" else 0,
        "actual_failure_code": failure_code,
        "actual_failure_name": "" if result == "succeeded" else "CUDA_ERROR_OUT_OF_MEMORY",
        "failure_stage": "" if result == "succeeded" else "allocate",
        "committed_mib": r_mib if result == "succeeded" else 0,
        "holder_ready_ms": 1,
        "release_ms": 2,
        "snapshot_ms": 3,
        "allocation_start_ms": 4,
        "allocation_ms": 5,
        "timestamp_ms": 6,
        "notes": "",
    }


def probe_row(trial_id: str, failure_code: int = 2) -> dict:
    return {
        "trial_id": trial_id,
        "trial_kind": "failure_probe",
        "repeat": "",
        "order": "",
        "h_mib": 0,
        "r_mib": protocol.FAILURE_PROBE_MIB,
        "total_mib": 8188,
        "baseline_free_mib": 5842,
        "baseline_used_mib": 2346,
        "measured_free_mib": 5842,
        "measured_used_mib": 2346,
        "cu_free_mib": 5842,
        "cu_total_mib": 8188,
        "actual_alloc_result": "failed" if failure_code else "succeeded",
        "actual_allocated_mib": 0,
        "actual_failure_code": failure_code,
        "actual_failure_name": "CUDA_ERROR_OUT_OF_MEMORY",
        "holder_ready_ms": 0,
        "release_ms": 0,
        "snapshot_ms": 7,
        "allocation_start_ms": 8,
        "allocation_ms": 9,
        "timestamp_ms": 10,
        "notes": "single_allocation_failure_probe",
    }


def lease_row(arm: str, premature: bool) -> dict:
    row = {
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
        "lease_state_before_probe": "expired" if arm == "timer_only" else "active",
        "second_admit_status": 200 if premature else 409,
        "second_admit_decision": "admitted" if premature else "rejected",
        "premature_reuse": premature,
        "missing_evidence_status": "" if arm == "timer_only" else "409",
        "partial_evidence_status": "" if arm == "timer_only" else "409",
        "missing_evidence_blocked": arm == "evidence_gated",
        "partial_evidence_blocked": arm == "evidence_gated",
        "pod_gone_ms": 20000,
        "device_released_ms": 21000,
        "evidence_ready_ms": 21000 if arm == "evidence_gated" else 0,
        "evidence_sent_ms": 21100 if arm == "evidence_gated" else 0,
        "lease_release_ms": 12000 if premature else 21200,
        "device_release_to_capacity_return_ms": -9000 if premature else 200,
        "premature_release": premature,
        "premature_release_ms": 9000 if premature else 0,
        "post_release_live_leases": 0,
        "post_release_reserve_ok": True,
        "post_release_second_reserve_rejected": True,
        "duplicate_complete_rejected": True,
        "complete_replay_replayed": arm == "evidence_gated",
        "revision_before_duplicate": 11,
        "revision_after_duplicate": 11,
        "notes": "",
    }
    return row


def cluster_row(
    arm: str,
    trial_id: str,
    h_mib: int,
    r_mib: int,
    measured_free_mib: int,
    decision: str,
    binding: str,
    startup_result: str,
    scheduler_reason: str = "",
    failure_code: str = "",
) -> dict:
    return {
        "trial_id": trial_id,
        "arm": arm,
        "repeat": 1,
        "order": 1,
        "h_mib": h_mib,
        "r_mib": r_mib,
        "margin_mib": 0 if arm == "declared_only" else protocol.CLUSTER_GATE_MARGIN_MIB,
        "declared_free_mib": 8188,
        "measured_free_mib": measured_free_mib,
        "decision": decision,
        "binding": binding,
        "startup_result": startup_result,
        "scheduler_reason": scheduler_reason,
        "allocated_mib": r_mib if startup_result == "succeeded" else "",
        "failure_code": failure_code,
        "timestamp_ms": 1,
        "notes": "",
    }


class GridTests(unittest.TestCase):
    def test_collect_grid_size_seed_and_cells(self) -> None:
        grid = protocol.build_collect_grid()
        self.assertEqual(len(grid), 60)
        self.assertEqual(
            len(grid),
            len(protocol.COLLECT_HIDDEN_MIB)
            * len(protocol.COLLECT_REQUEST_MIB)
            * protocol.COLLECT_REPEATS,
        )
        ids = {trial["trial_id"] for trial in grid}
        self.assertEqual(len(ids), 60)
        self.assertEqual(sorted(trial["order"] for trial in grid), list(range(1, 61)))
        cells = {(trial["h_mib"], trial["r_mib"], trial["repeat"]) for trial in grid}
        expected = {
            (h, r, repeat)
            for h in protocol.COLLECT_HIDDEN_MIB
            for r in protocol.COLLECT_REQUEST_MIB
            for repeat in range(1, protocol.COLLECT_REPEATS + 1)
        }
        self.assertEqual(cells, expected)
        self.assertEqual(grid, protocol.build_collect_grid())
        other = protocol.build_collect_grid(seed=protocol.COLLECT_SEED + 1)
        self.assertNotEqual([t["trial_id"] for t in grid], [t["trial_id"] for t in other])

    def test_cluster_and_lease_grids(self) -> None:
        self.assertEqual(len(protocol.build_cluster_grid()), 27)
        lease_order = protocol.build_lease_order()
        self.assertEqual(len(lease_order), 10)
        for arm in ("timer_only", "evidence_gated"):
            self.assertEqual(sum(1 for item in lease_order if item["arm"] == arm), 5)
        self.assertEqual(sorted(item["order"] for item in lease_order), list(range(1, 11)))
        with self.assertRaises(ValueError):
            protocol.build_collect_grid(repeats=0)
        with self.assertRaises(ValueError):
            protocol.build_lease_order(repeats=0)

    def test_collect_fit(self) -> None:
        protocol.validate_collect_fit(5842)
        with self.assertRaises(ValueError):
            protocol.validate_collect_fit(4096)

    def test_collect_requires_holder_release(self) -> None:
        harness.require_release_complete("trial", True)
        with self.assertRaises(harness.HarnessError):
            harness.require_release_complete("trial", False)


class MeasurementAndDecisionTests(unittest.TestCase):
    def test_parse_nvidia_smi_query(self) -> None:
        rows = protocol.parse_nvidia_smi_query(
            "0, NVIDIA GeForce RTX 4060 Laptop GPU, 8188, 2116, 5842, 566.24\n"
        )
        self.assertEqual(rows[0]["index"], 0)
        self.assertEqual(rows[0]["total_mib"], 8188)
        self.assertEqual(rows[0]["used_mib"], 2116)
        self.assertEqual(rows[0]["free_mib"], 5842)
        self.assertEqual(rows[0]["driver_version"], "566.24")
        with self.assertRaises(ValueError):
            protocol.parse_nvidia_smi_query("")
        with self.assertRaises(ValueError):
            protocol.parse_nvidia_smi_query("0, GPU, nope, 1, 2, 3")

    def test_make_telemetry_snapshot(self) -> None:
        snapshot = protocol.make_telemetry_snapshot(
            "local", 8188, 2400, 5842, 1234, declared_free_mib=8188, declared_sampled_at_ms=1234
        )
        card = snapshot["cards"][0]
        self.assertEqual(card["id"], "local/card-0")
        self.assertEqual(card["node"], "local")
        self.assertEqual(card["memory_mib"], 8188)
        self.assertEqual(card["free_mib"], 5842)
        self.assertEqual(card["declared_free_mib"], 8188)
        self.assertEqual(card["declared_sampled_at_millis"], 1234)
        self.assertEqual(card["slice_count"], 4)
        self.assertEqual(snapshot["sampled_at_millis"], 1234)

    def test_decisions_at_boundaries(self) -> None:
        self.assertEqual(protocol.declared_only_decision(1024, 8188), ("admit", "ok"))
        self.assertEqual(protocol.declared_only_decision(8188, 8188), ("admit", "ok"))
        self.assertEqual(protocol.declared_only_decision(8189, 8188), ("reject", "declared_shortfall"))
        self.assertEqual(protocol.gate_decision(1024, 1536, 512), ("admit", "ok"))
        self.assertEqual(protocol.gate_decision(1024, 1535, 512), ("reject", "measured_shortfall"))
        self.assertEqual(protocol.gate_decision(1024, 5842, 0), ("admit", "ok"))
        self.assertEqual(protocol.gate_decision(0, 5842, 0), ("admit", "ok"))
        self.assertEqual(protocol.gate_decision(1024, 5842, -1), ("reject", "invalid_request"))
        self.assertEqual(protocol.gate_decision(-1, 5842, 0), ("reject", "invalid_request"))

    def test_derive_decisions_exposes_and_blocks(self) -> None:
        rows = [
            raw_row("a", 0, 1024, 5842, result="succeeded"),
            raw_row("b", 0, 6144, 5842, result="failed", failure_code=2),
            raw_row("c", 4096, 1024, 1746, result="succeeded"),
            raw_row("d", 4096, 6144, 1746, result="failed", failure_code=2),
        ]
        decisions = protocol.derive_decision_rows(rows, (0, 512, 1024))
        declared = [row for row in decisions if row["arm"] == "declared_only"]
        self.assertEqual(len(declared), 4)
        self.assertTrue(all(row["decision"] == "admit" for row in declared))
        self.assertEqual(sum(1 for row in declared if row["measured_shortfall_admit"]), 2)
        self.assertEqual(sum(1 for row in declared if row["startup_failure"]), 2)
        gate_512 = [row for row in decisions if row["arm"] == "gate" and row["margin_mib"] == 512]
        by_id = {row["trial_id"]: row for row in gate_512}
        self.assertEqual(by_id["a"]["decision"], "admit")
        self.assertEqual(by_id["b"]["decision"], "reject")
        self.assertFalse(by_id["b"]["startup_failure"])
        self.assertTrue(by_id["b"]["reject_while_alloc_succeeded"] is False)
        self.assertTrue(by_id["d"]["margin_band_reject"] or by_id["d"]["decision"] == "reject")
        gate_1024 = [row for row in decisions if row["arm"] == "gate" and row["margin_mib"] == 1024]
        c_row = [row for row in gate_1024 if row["trial_id"] == "c"][0]
        self.assertEqual(c_row["decision"], "reject")
        self.assertTrue(c_row["margin_band_reject"])
        self.assertTrue(c_row["reject_while_alloc_succeeded"])


class SummaryAndSchemaTests(unittest.TestCase):
    def sample_raw(self) -> list:
        return [
            probe_row("probe-before"),
            raw_row("a", 0, 1024, 5842, result="succeeded", order=1),
            raw_row("b", 0, 6144, 5842, result="succeeded", order=2),
            raw_row("c", 4096, 1024, 1746, result="succeeded", order=3),
            raw_row("d", 4096, 6144, 1746, result="failed", failure_code=2, order=4),
            probe_row("probe-after"),
        ]

    def test_collect_summary_counts_and_criteria(self) -> None:
        summary = protocol.summarize_collect(self.sample_raw())
        self.assertEqual(summary["schema"], "single-node-gate-summary/v1")
        self.assertTrue(summary["validity"]["failure_probe_oom_observed"])
        self.assertEqual(summary["validity"]["failure_probe_count"], 2)
        self.assertEqual(summary["validity"]["grid_trials"], 4)
        self.assertEqual(summary["validity"]["decision_rows"], 4 * (1 + 5))
        self.assertTrue(summary["actual_startup_failure_observed"])
        self.assertEqual(summary["declared_only"]["trials"], 4)
        self.assertEqual(summary["declared_only"]["startup_failures"], 1)
        self.assertEqual(summary["declared_only"]["measured_shortfall_admits"], 2)
        self.assertEqual(summary["gate"]["0"]["admitted"], 2)
        self.assertEqual(summary["gate"]["512"]["startup_failures"], 0)
        self.assertEqual(summary["gate"]["512"]["measured_shortfall_admits"], 0)
        criteria = {item["name"]: item for item in summary["criteria"]}
        self.assertTrue(all(item["holds"] for item in summary["criteria"]))
        self.assertTrue(criteria["gate_never_admits_below_measured_free"]["holds"])
        self.assertTrue(criteria["declared_only_exposes_measured_shortfall_admits"]["holds"])
        self.assertEqual(
            criteria["gate_admissions_non_increasing_with_margin"]["observed"]["violations"], 0
        )

    def test_collect_summary_overcommit_without_actual_failure(self) -> None:
        raw = [
            probe_row("probe-before"),
            raw_row("a", 0, 1024, 5842, result="succeeded"),
            raw_row("b", 0, 6144, 5842, result="succeeded"),
            raw_row("d", 4096, 6144, 1746, result="succeeded"),
            probe_row("probe-after"),
        ]
        summary = protocol.summarize_collect(raw)
        self.assertFalse(summary["actual_startup_failure_observed"])
        self.assertEqual(summary["declared_only"]["measured_shortfall_admits"], 2)
        self.assertEqual(summary["declared_only"]["startup_failures"], 0)
        self.assertGreater(summary["validity"]["actual_overcommit_successes"], 0)
        criteria = {item["name"]: item for item in summary["criteria"]}
        self.assertTrue(
            criteria["gate_default_margin_startup_failures_not_above_declared_only"]["holds"]
        )
        self.assertFalse(criteria["actual_failure_observed"]["holds"])

    def test_platform_classification(self) -> None:
        self.assertEqual(protocol.classify_platform("win32"), "windows-wddm")
        self.assertEqual(
            protocol.classify_platform("linux", "5.15.153.1-microsoft-standard-WSL2", "", ""),
            "wsl2",
        )
        self.assertEqual(protocol.classify_platform("linux", "6.8.0", "", "Ubuntu"), "wsl2")
        self.assertEqual(protocol.classify_platform("linux", "6.8.0-generic", "", ""), "native-linux")
        self.assertEqual(protocol.classify_platform("darwin"), "other")

    def test_collect_summary_failed_failure_probe(self) -> None:
        raw = [probe_row("probe-before", failure_code=1)]
        summary = protocol.summarize_collect(raw)
        self.assertFalse(summary["validity"]["failure_probe_oom_observed"])
        criteria = {item["name"]: item for item in summary["criteria"]}
        self.assertFalse(criteria["failure_probe_returns_out_of_memory"]["holds"])

    def test_csv_schema_and_roundtrip(self) -> None:
        rows = self.sample_raw()
        with tempfile.TemporaryDirectory() as directory:
            directory_path = Path(directory)
            raw_path = directory_path / "raw.csv"
            decision_path = directory_path / "decisions.csv"
            summary_path = directory_path / "summary.json"
            harness.write_csv_file(raw_path, protocol.RAW_COLUMNS, rows)
            decisions = protocol.derive_decision_rows(rows)
            harness.write_csv_file(decision_path, protocol.DECISION_COLUMNS, decisions)
            read_raw = harness.read_csv_file(raw_path)
            read_decisions = harness.read_csv_file(decision_path)
            self.assertEqual(list(read_raw[0].keys()), list(protocol.RAW_COLUMNS))
            self.assertEqual(list(read_decisions[0].keys()), list(protocol.DECISION_COLUMNS))
            self.assertEqual(len(read_raw), len(rows))
            self.assertEqual(len(read_decisions), len(decisions))
            self.assertIn(read_decisions[0]["startup_failure"], ("true", "false"))
            resummary = protocol.summarize_collect(read_raw)
            original = protocol.summarize_collect(rows)
            harness.write_json_file(summary_path, resummary)
            self.assertEqual(resummary, original)
            self.assertEqual(json.loads(summary_path.read_text(encoding="utf-8")), original)

    def test_commit_failure_is_counted_and_valid(self) -> None:
        rows = [
            probe_row("probe-before"),
            raw_row("a", 0, 1024, 5842, result="succeeded", order=1),
            raw_row("b", 4096, 6144, 1746, result="failed", failure_code=2, order=2),
            raw_row("c", 4096, 6144, 1746, result="succeeded", order=3),
            probe_row("probe-after"),
        ]
        for row in rows:
            if row.get("trial_kind") == "grid":
                row["touch_pages"] = True
        rows[2]["failure_stage"] = "commit"
        rows[2]["committed_mib"] = 2048
        rows[3]["committed_mib"] = 6144
        summary = protocol.summarize_collect(rows)
        self.assertTrue(summary["validity"]["touch_pages_enabled"])
        self.assertEqual(summary["validity"]["actual_commit_failures"], 1)
        self.assertEqual(summary["validity"]["actual_alloc_failures"], 0)
        criteria = {item["name"]: item for item in summary["criteria"]}
        self.assertTrue(criteria["actual_failure_observed"]["holds"])
        self.assertTrue(criteria["actual_out_of_memory_failure_observed"]["holds"])

    def test_non_out_of_memory_failure_does_not_pass_platform_gate(self) -> None:
        rows = [
            probe_row("probe-before"),
            raw_row("a", 0, 1024, 5842, result="succeeded", order=1),
            raw_row("b", 4096, 6144, 1746, result="failed", failure_code=700, order=2),
            probe_row("probe-after"),
        ]
        for row in rows:
            if row.get("trial_kind") == "grid":
                row["touch_pages"] = True
        summary = protocol.summarize_collect(rows)
        self.assertTrue(summary["validity"]["actual_failure_observed"])
        self.assertFalse(summary["validity"]["actual_out_of_memory_failure_observed"])
        criteria = {item["name"]: item for item in summary["criteria"]}
        self.assertTrue(criteria["actual_failure_observed"]["holds"])
        self.assertFalse(criteria["actual_out_of_memory_failure_observed"]["holds"])

    def test_cluster_gate_summary(self) -> None:
        rows = [
            {
                "trial_id": "declared-a", "arm": "declared_only", "repeat": 1, "order": 1,
                "h_mib": 0, "r_mib": 1024, "margin_mib": 0,
                "declared_free_mib": 8188, "measured_free_mib": 1746,
                "decision": "admitted", "binding": "bound", "startup_result": "succeeded",
                "scheduler_reason": "", "allocated_mib": 1024, "failure_code": "",
                "timestamp_ms": 1, "notes": "",
            },
            {
                "trial_id": "declared-b", "arm": "declared_only", "repeat": 1, "order": 2,
                "h_mib": 4096, "r_mib": 6144, "margin_mib": 0,
                "declared_free_mib": 8188, "measured_free_mib": 1746,
                "decision": "admitted", "binding": "bound", "startup_result": "failed",
                "scheduler_reason": "", "allocated_mib": 0, "failure_code": 2,
                "timestamp_ms": 2, "notes": "",
            },
            {
                "trial_id": "gate-a", "arm": "gate", "repeat": 1, "order": 1,
                "h_mib": 0, "r_mib": 1024, "margin_mib": 512,
                "declared_free_mib": 8188, "measured_free_mib": 1746,
                "decision": "admitted", "binding": "bound", "startup_result": "succeeded",
                "scheduler_reason": "", "allocated_mib": 1024, "failure_code": "",
                "timestamp_ms": 3, "notes": "",
            },
            {
                "trial_id": "gate-b", "arm": "gate", "repeat": 1, "order": 2,
                "h_mib": 4096, "r_mib": 6144, "margin_mib": 512,
                "declared_free_mib": 8188, "measured_free_mib": 1746,
                "decision": "rejected", "binding": "unbound", "startup_result": "not_started",
                "scheduler_reason": "measured_shortfall", "allocated_mib": "", "failure_code": "",
                "timestamp_ms": 4, "notes": "",
            },
        ]
        summary = protocol.summarize_cluster_gate(rows)
        self.assertTrue(all(item["holds"] for item in summary["criteria"]))
        self.assertEqual(summary["declared_only"]["startup_failures"], 1)
        self.assertEqual(summary["gate"]["rejected"], 1)
        self.assertTrue(summary["actual_startup_failure_observed"])
        self.assertEqual(summary["validity"]["declared_only_shortfall_trials"], 1)
        self.assertEqual(summary["validity"]["declared_only_shortfall_failures"], 1)
        self.assertEqual(
            summary["validity"]["declared_only_shortfall_out_of_memory_failures"], 1
        )
        self.assertEqual(summary["validity"]["declared_only_shortfall_failure_codes"], ["2"])
        broken = [dict(row) for row in rows]
        broken[-1]["scheduler_reason"] = ""
        broken_summary = protocol.summarize_cluster_gate(broken)
        criteria = {item["name"]: item for item in broken_summary["criteria"]}
        self.assertFalse(criteria["gate_matches_measured_margin_decision"]["holds"])
        self.assertFalse(criteria["gate_rejects_below_margin_with_measured_shortfall"]["holds"])

    def test_cluster_gate_flags_overcommitting_platform(self) -> None:
        rows = [
            cluster_row("declared_only", "declared-a", 0, 1024, 1746,
                        "admitted", "bound", "succeeded"),
            cluster_row("declared_only", "declared-b", 4096, 6144, 1746,
                        "admitted", "bound", "succeeded"),
            cluster_row("gate", "gate-a", 0, 1024, 1746,
                        "admitted", "bound", "succeeded"),
            cluster_row("gate", "gate-b", 4096, 6144, 1746,
                        "rejected", "unbound", "not_started", "measured_shortfall"),
        ]
        summary = protocol.summarize_cluster_gate(rows)
        self.assertFalse(summary["actual_startup_failure_observed"])
        self.assertEqual(summary["validity"]["declared_only_shortfall_trials"], 1)
        self.assertEqual(summary["validity"]["declared_only_shortfall_failures"], 0)
        self.assertEqual(
            summary["validity"]["declared_only_shortfall_out_of_memory_failures"], 0
        )
        criteria = {item["name"]: item for item in summary["criteria"]}
        self.assertFalse(
            criteria["declared_only_exposes_startup_failure_at_measured_shortfall"]["holds"]
        )
        self.assertTrue(criteria["gate_admitted_trials_start_successfully"]["holds"])
        all_holds = all(item["holds"] for item in summary["criteria"])
        self.assertFalse(all_holds)
        self.assertEqual(protocol.cluster_exit_code(all_holds, False, True), 4)
        self.assertEqual(protocol.cluster_exit_code(all_holds, False, False), 3)
        self.assertEqual(protocol.cluster_exit_code(True, True, True), 0)
        self.assertEqual(protocol.cluster_exit_code(True, True, False), 0)

    def test_cluster_gate_flags_failed_gate_admitted_trial(self) -> None:
        rows = [
            cluster_row("declared_only", "declared-a", 0, 1024, 1746,
                        "admitted", "bound", "succeeded"),
            cluster_row("declared_only", "declared-b", 4096, 6144, 1746,
                        "admitted", "bound", "failed", failure_code="2"),
            cluster_row("gate", "gate-a", 0, 1024, 1746,
                        "admitted", "bound", "failed", failure_code="2"),
            cluster_row("gate", "gate-b", 4096, 6144, 1746,
                        "rejected", "unbound", "not_started", "measured_shortfall"),
        ]
        summary = protocol.summarize_cluster_gate(rows)
        criteria = {item["name"]: item for item in summary["criteria"]}
        self.assertTrue(
            criteria["declared_only_exposes_startup_failure_at_measured_shortfall"]["holds"]
        )
        self.assertFalse(criteria["gate_admitted_trials_start_successfully"]["holds"])
        self.assertEqual(
            criteria["gate_admitted_trials_start_successfully"]["observed"]["startup_failures"],
            1,
        )

    def test_cluster_gate_requires_out_of_memory_failure(self) -> None:
        rows = [
            cluster_row("declared_only", "declared-a", 0, 1024, 1746,
                        "admitted", "bound", "succeeded"),
            cluster_row("declared_only", "declared-b", 4096, 6144, 1746,
                        "admitted", "bound", "failed", failure_code="700"),
            cluster_row("gate", "gate-a", 0, 1024, 1746,
                        "admitted", "bound", "succeeded"),
            cluster_row("gate", "gate-b", 4096, 6144, 1746,
                        "rejected", "unbound", "not_started", "measured_shortfall"),
        ]
        summary = protocol.summarize_cluster_gate(rows)
        self.assertFalse(summary["actual_startup_failure_observed"])
        self.assertEqual(summary["validity"]["declared_only_shortfall_failures"], 1)
        self.assertEqual(
            summary["validity"]["declared_only_shortfall_out_of_memory_failures"], 0
        )
        criteria = {item["name"]: item for item in summary["criteria"]}
        self.assertFalse(
            criteria["declared_only_exposes_startup_failure_at_measured_shortfall"]["holds"]
        )

    def test_cluster_parser_require_actual_failure_flag(self) -> None:
        required = harness.build_parser().parse_args(["cluster", "--require-actual-failure"])
        self.assertTrue(required.require_actual_failure)
        default = harness.build_parser().parse_args(["cluster"])
        self.assertFalse(default.require_actual_failure)

    def test_lease_summary_criteria(self) -> None:
        rows = [lease_row("timer_only", True), lease_row("evidence_gated", False)]
        summary = protocol.summarize_lease(rows)
        self.assertEqual(summary["schema"], "single-node-lease-summary/v1")
        self.assertTrue(all(item["holds"] for item in summary["criteria"]))
        self.assertEqual(summary["timer_only"]["premature_reuse"], 1)
        self.assertEqual(summary["evidence_gated"]["premature_reuse"], 0)
        bad = [lease_row("timer_only", True), lease_row("evidence_gated", True)]
        bad_summary = protocol.summarize_lease(bad)
        criteria = {item["name"]: item for item in bad_summary["criteria"]}
        self.assertFalse(criteria["evidence_gated_has_no_premature_reuse_or_release"]["holds"])
        bad_replay = [lease_row("timer_only", True), lease_row("evidence_gated", False)]
        bad_replay[1]["complete_replay_replayed"] = False
        replay_criteria = {item["name"]: item for item in protocol.summarize_lease(bad_replay)["criteria"]}
        self.assertFalse(replay_criteria["capacity_returned_uniquely_after_release"]["holds"])
        bad_timing = [lease_row("timer_only", True), lease_row("evidence_gated", False)]
        bad_timing[0]["lease_release_ms"] = 22000
        bad_timing[0]["device_released_ms"] = 21000
        timing_criteria = {item["name"]: item for item in protocol.summarize_lease(bad_timing)["criteria"]}
        self.assertFalse(timing_criteria["timer_release_precedes_device_release"]["holds"])

    def test_lease_csv_schema(self) -> None:
        rows = [lease_row("timer_only", True), lease_row("evidence_gated", False)]
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / "lease.csv"
            harness.write_csv_file(path, protocol.LEASE_COLUMNS, rows)
            read_rows = harness.read_csv_file(path)
            self.assertEqual(list(read_rows[0].keys()), list(protocol.LEASE_COLUMNS))
            self.assertEqual(len(read_rows), 2)
            summary = protocol.summarize_lease(read_rows)
            self.assertTrue(all(item["holds"] for item in summary["criteria"]))



class StrictLeaseHelperTests(unittest.TestCase):
    def test_callers_config_names_roles_and_tokens(self) -> None:
        config = harness.build_callers_config("owner-secret-token", "observer-secret-token")
        callers = config["callers"]
        self.assertEqual([caller["name"] for caller in callers], ["owner", "observer"])
        self.assertEqual(callers[0]["token"], "owner-secret-token")
        self.assertNotIn("evidence_observer", callers[0])
        self.assertIs(callers[1]["evidence_observer"], True)
        self.assertEqual(callers[1]["token"], "observer-secret-token")
        self.assertNotEqual(callers[0]["token"], callers[1]["token"])
        with self.assertRaises(harness.HarnessError):
            harness.build_callers_config("", "token")
        with self.assertRaises(harness.HarnessError):
            harness.build_callers_config("same-token", "same-token")

    def test_reuse_admit_payload_carries_non_empty_pod_uid(self) -> None:
        payload, pod_uid = harness.build_reuse_admit_payload(
            "lease-probe", "node-a/card-0", "node-a", 4096
        )
        self.assertTrue(pod_uid)
        self.assertEqual(payload["pod"]["pod_uid"], pod_uid)
        self.assertEqual(payload["pod"]["id"], "lease-probe-reuse")
        self.assertEqual(payload["request_id"], "reuse-lease-probe")
        self.assertEqual(payload["card_id"], "node-a/card-0")
        self.assertEqual(payload["node"], "node-a")
        self.assertEqual(payload["pod"]["memory_mib"], 4096)

    def test_callers_secret_manifest_contains_callers_json(self) -> None:
        config = harness.build_callers_config("owner-token", "observer-token")
        manifest = harness.admission_callers_secret_manifest("test-ns", config)
        self.assertIn("name: admission-callers", manifest)
        self.assertIn("namespace: test-ns", manifest)
        self.assertIn("callers.json: |", manifest)
        lines = manifest.splitlines()
        start = lines.index("  callers.json: |") + 1
        block = []
        for line in lines[start:]:
            if line.startswith("    "):
                block.append(line[4:])
            else:
                break
        self.assertEqual(json.loads("\n".join(block)), config)

    def test_authorization_headers(self) -> None:
        self.assertEqual(harness.authorization_headers(None), {})
        self.assertEqual(harness.authorization_headers(""), {})
        self.assertEqual(
            harness.authorization_headers("owner-token"),
            {"Authorization": "Bearer owner-token"},
        )
        headers = harness.request_headers("observer-token", {"lease_id": "lease-1"})
        self.assertEqual(headers["Authorization"], "Bearer observer-token")
        self.assertEqual(headers["Content-Type"], "application/json")
        self.assertNotIn("Content-Type", harness.request_headers("observer-token", None))

    def test_terminal_evidence_payload_includes_pod_uid_and_omits_observed_by(self) -> None:
        evidence = harness.build_terminal_evidence(
            pod_gone=True,
            device_released=True,
            observed_at_millis=123456,
            pod_uid="real-pod-uid",
            lease_id="lease-1",
            card_id="node/card-0",
            node="node",
        )
        self.assertTrue(evidence["pod_gone"])
        self.assertTrue(evidence["device_released"])
        self.assertEqual(evidence["observed_at_millis"], 123456)
        self.assertEqual(evidence["pod_uid"], "real-pod-uid")
        self.assertEqual(evidence["lease_id"], "lease-1")
        self.assertEqual(evidence["card_id"], "node/card-0")
        self.assertEqual(evidence["node"], "node")
        self.assertNotIn("observed_by", evidence)
        partial = harness.build_terminal_evidence(
            pod_gone=True,
            device_released=False,
            observed_at_millis=7,
            pod_uid="real-pod-uid",
        )
        self.assertFalse(partial["device_released"])
        self.assertEqual(partial["pod_uid"], "real-pod-uid")
        with self.assertRaises(harness.HarnessError):
            harness.build_terminal_evidence(
                pod_gone=True, device_released=True, observed_at_millis=-1
            )

    def test_probe_manifest_carries_scheduling_gate(self) -> None:
        manifest = harness.build_probe_pod_manifest(
            "lease-pod",
            4096,
            "registry/probe:tag",
            extra_args=["--hold-seconds", "120", "--touch"],
            grace=25,
            custom_scheduler=False,
            scheduling_gate=protocol.LEASE_SCHEDULING_GATE,
        )
        self.assertIn('gpu-reconcile/memory-mib: "4096"', manifest)
        self.assertIn("terminationGracePeriodSeconds: 25", manifest)
        self.assertIn("schedulingGates:", manifest)
        self.assertIn('- name: "%s"' % protocol.LEASE_SCHEDULING_GATE, manifest)
        self.assertNotIn("schedulerName:", manifest)
        plain = harness.build_probe_pod_manifest("plain-pod", 1024, "image", custom_scheduler=True)
        self.assertNotIn("schedulingGates:", plain)
        self.assertIn("schedulerName: gpu-reconcile-scheduler", plain)
        patch = json.loads(harness.release_scheduling_gate_patch())
        self.assertEqual(patch, [{"op": "remove", "path": "/spec/schedulingGates"}])

    def test_provenance_fields_and_script_hashes(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / "first.py").write_text("first\n", encoding="utf-8")
            (root / "nested").mkdir()
            (root / "nested" / "runner.sh").write_text("runner\n", encoding="utf-8")
            provenance = harness.build_provenance(root, ["first.py", "nested/runner.sh"])
            self.assertEqual(
                set(provenance.keys()), {"git_commit", "tracked_tree", "scripts"}
            )
            self.assertEqual(provenance["tracked_tree"], "dirty")
            self.assertEqual(
                set(provenance["scripts"].keys()), {"first.py", "nested/runner.sh"}
            )
            self.assertEqual(
                provenance["scripts"]["first.py"],
                harness.sha256_file(root / "first.py"),
            )
            self.assertEqual(len(provenance["scripts"]["first.py"]), 64)
        repository = harness.build_provenance()
        self.assertEqual(
            set(repository.keys()), {"git_commit", "tracked_tree", "scripts"}
        )
        self.assertIn(repository["tracked_tree"], ("clean", "dirty"))
        expected_scripts = {
            "experiments/single-node/harness.py",
            "experiments/single-node/single_node.py",
            "experiments/single-node/env/run_native_linux.sh",
            "experiments/single-node/env/run_wsl_platform_limited.sh",
            "experiments/single-node/env/run_native_closed_loop.sh",
            "experiments/single-node/env/preflight.sh",
            "experiments/k3s-gpu-smoke/run.sh",
        }
        self.assertEqual(set(harness.PROVENANCE_SCRIPT_FILES), expected_scripts)
        self.assertEqual(set(repository["scripts"]), expected_scripts)
        for relative_path in harness.PROVENANCE_SCRIPT_FILES:
            self.assertEqual(len(repository["scripts"][relative_path]), 64)
        for runner in (
            "run_native_linux.sh",
            "run_wsl_platform_limited.sh",
            "run_native_closed_loop.sh",
        ):
            text = (
                REPOSITORY_ROOT
                / "experiments"
                / "single-node"
                / "env"
                / runner
            ).read_text(encoding="utf-8")
            for relative_path in expected_scripts:
                self.assertIn('"%s"' % relative_path, text)

    def test_future_grid_metadata_counts_match_decisions_and_summary(self) -> None:
        margins = protocol.resolve_collect_margins([512, "512", 0, 512])
        self.assertEqual(margins, [512, 0])
        counts = protocol.expected_collect_counts(1, [512, "512", 0, 512])
        self.assertEqual(counts["grid_trials"], 1)
        self.assertEqual(counts["decision_rows"], 1 * (1 + 2))
        self.assertEqual(counts["failure_probes"], 2)
        raw = [raw_row("a", 0, 1024, 5842, order=1)]
        decisions = protocol.derive_decision_rows(raw, [512, "512", 0, 512])
        summary = protocol.summarize_collect(raw, [512, "512", 0, 512])
        self.assertEqual(len(decisions), counts["decision_rows"])
        self.assertEqual(summary["validity"]["decision_rows"], counts["decision_rows"])
        self.assertEqual(summary["margins_mib"], margins)
        self.assertEqual(sorted(int(key) for key in summary["gate"]), sorted(margins))
        with self.assertRaises(ValueError):
            protocol.resolve_collect_margins([])

    def test_lease_columns_extend_without_reordering_existing_fields(self) -> None:
        self.assertEqual(protocol.LEASE_COLUMNS[0], "trial_id")
        self.assertEqual(protocol.LEASE_COLUMNS.index("notes"), 35)
        for field in (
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
        ):
            self.assertIn(field, protocol.LEASE_COLUMNS)

    def test_http_sends_bearer_token_and_parses_json(self) -> None:
        captured = {}

        class Handler(http.server.BaseHTTPRequestHandler):
            def do_GET(self) -> None:  # noqa: N802
                captured["authorization"] = self.headers.get("Authorization")
                payload = json.dumps({"live": 0}).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            def do_POST(self) -> None:  # noqa: N802
                captured["post_authorization"] = self.headers.get("Authorization")
                length = int(self.headers.get("Content-Length", "0"))
                captured["body"] = json.loads(self.rfile.read(length).decode("utf-8"))
                payload = json.dumps({"ok": True}).encode("utf-8")
                self.send_response(200)
                self.send_header("Content-Length", str(len(payload)))
                self.end_headers()
                self.wfile.write(payload)

            def log_message(self, _format: str, *args: object) -> None:
                return

        server = http.server.ThreadingHTTPServer(("127.0.0.1", 0), Handler)
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            base_url = "http://127.0.0.1:%d" % server.server_address[1]
            status, _text, parsed = harness.ClusterRunner._http(
                None, base_url, "GET", "/status", token="owner-token"
            )
            self.assertEqual(status, 200)
            self.assertEqual(parsed, {"live": 0})
            self.assertEqual(captured["authorization"], "Bearer owner-token")
            status, _text, parsed = harness.ClusterRunner._http(
                None, base_url, "POST", "/reserve", {"lease_id": "lease-1"}, token="observer-token"
            )
            self.assertEqual(status, 200)
            self.assertEqual(parsed, {"ok": True})
            self.assertEqual(captured["post_authorization"], "Bearer observer-token")
            self.assertEqual(captured["body"], {"lease_id": "lease-1"})
        finally:
            server.shutdown()
            server.server_close()
            thread.join(timeout=5)


def closed_loop_row(
    trial_id: str = "production_closed_loop-rep1",
    repeat: int = 1,
    order: int = 1,
    **overrides: object,
) -> dict:
    row = {
        "trial_id": trial_id,
        "arm": protocol.CLOSED_LOOP_ARM,
        "repeat": repeat,
        "order": order,
        "preflight_components_ready": True,
        "baseline_samples": protocol.CLOSED_LOOP_BASELINE_SAMPLES,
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


class ClosedLoopProtocolTests(unittest.TestCase):
    def test_closed_loop_order_and_columns(self) -> None:
        order = protocol.build_closed_loop_order()
        self.assertEqual(len(order), protocol.CLOSED_LOOP_REPEATS)
        self.assertEqual(
            sorted(item["order"] for item in order),
            list(range(1, protocol.CLOSED_LOOP_REPEATS + 1)),
        )
        self.assertEqual(
            {item["arm"] for item in order}, {protocol.CLOSED_LOOP_ARM}
        )
        self.assertEqual(order, protocol.build_closed_loop_order())
        self.assertEqual(protocol.CLOSED_LOOP_COLUMNS[0], "trial_id")
        self.assertEqual(protocol.CLOSED_LOOP_COLUMNS[-1], "notes")
        for field in (
            "baseline_drift_mib",
            "controller_lease_created",
            "activated_before_gate_release",
            "negative_control_observer_blocked",
            "premature_release",
            "release_after_observations",
            "observed_by",
            "post_release_reuse_released",
            "harness_lease_mutation_requests",
        ):
            self.assertIn(field, protocol.CLOSED_LOOP_COLUMNS)
        with self.assertRaises(ValueError):
            protocol.build_closed_loop_order(repeats=0)

    def test_closed_loop_summary_accepts_valid_rows(self) -> None:
        rows = [
            closed_loop_row(repeat=1, order=1),
            closed_loop_row(
                trial_id="production_closed_loop-rep2", repeat=2, order=2
            ),
        ]
        summary = protocol.summarize_closed_loop(rows)
        self.assertEqual(summary["schema"], protocol.CLOSED_LOOP_SUMMARY_SCHEMA)
        self.assertTrue(all(item["holds"] for item in summary["criteria"]))
        self.assertEqual(summary["validity"]["trials"], 2)
        self.assertEqual(summary["validity"]["premature_release"], 0)
        self.assertEqual(summary["validity"]["harness_lease_mutation_requests"], 0)
        criteria = {item["name"]: item for item in summary["criteria"]}
        self.assertEqual(len(criteria), 6)
        self.assertTrue(criteria["baseline_stable_within_tolerance"]["holds"])
        self.assertTrue(criteria["no_premature_release_while_device_held"]["holds"])

    def test_closed_loop_summary_rejects_failures(self) -> None:
        cases = {
            "preflight_components_ready": {"preflight_components_ready": False},
            "baseline_stable_within_tolerance": {
                "baseline_drift_mib": protocol.CLOSED_LOOP_BASELINE_DRIFT_TOLERANCE_MIB + 1
            },
            "production_path_owns_lease_lifecycle": {
                "harness_lease_mutation_requests": 1
            },
            "no_premature_release_while_device_held": {
                "negative_control_second_pod_bound": True
            },
            "evidence_release_after_pod_and_device_observed": {
                "release_after_observations": False
            },
            "capacity_returned_uniquely_after_release": {
                "post_release_reuse_released": False
            },
        }
        for criterion, overrides in cases.items():
            with self.subTest(criterion=criterion):
                summary = protocol.summarize_closed_loop(
                    [closed_loop_row(**overrides)]
                )
                criteria = {item["name"]: item for item in summary["criteria"]}
                self.assertFalse(criteria[criterion]["holds"])

    def test_closed_loop_parser_and_owner_gate(self) -> None:
        parsed = harness.build_parser().parse_args(
            [
                "closed-loop",
                "--output-dir",
                "results/native-closed-loop",
                "--owner-approved",
                "--require-native-linux",
            ]
        )
        self.assertEqual(parsed.command, "closed-loop")
        self.assertTrue(parsed.owner_approved)
        self.assertTrue(parsed.require_native_linux)
        with tempfile.TemporaryDirectory() as directory:
            output_dir = Path(directory) / "owner-gated"
            with self.assertRaisesRegex(harness.HarnessError, "owner-gated"):
                harness.command_closed_loop(
                    SimpleNamespace(
                        owner_approved=False, output_dir=str(output_dir)
                    )
                )
            self.assertFalse(output_dir.exists())

    def test_callers_config_can_add_read_only_reader(self) -> None:
        config = harness.build_callers_config(
            "owner-token", "observer-token", "reader-token"
        )
        self.assertEqual(
            [caller["name"] for caller in config["callers"]],
            ["owner", "observer", "reader"],
        )
        self.assertIs(config["callers"][2]["read_only"], True)
        self.assertNotIn("evidence_observer", config["callers"][2])
        with self.assertRaises(harness.HarnessError):
            harness.build_callers_config(
                "owner-token", "observer-token", "owner-token"
            )

    def test_native_approval_reviewer_and_source_validation(self) -> None:
        approval = {
            "approved_by": "owner-approver",
            "approval_reference": "owner-approval-001",
            "approval_scope": protocol.CLOSED_LOOP_APPROVAL_SCOPE,
        }
        self.assertEqual(
            protocol.native_approval_error(
                approval, protocol.CLOSED_LOOP_APPROVAL_SCOPE
            ),
            "",
        )
        for field in protocol.APPROVAL_FIELDS:
            broken = dict(approval)
            broken[field] = ""
            self.assertIn(
                field,
                protocol.native_approval_error(
                    broken, protocol.CLOSED_LOOP_APPROVAL_SCOPE
                ),
            )
        self.assertIn(
            "missing",
            protocol.native_approval_error(
                None, protocol.CLOSED_LOOP_APPROVAL_SCOPE
            ),
        )
        self.assertIn(
            "does not match",
            protocol.native_approval_error(
                approval, protocol.NATIVE_LINUX_APPROVAL_SCOPE
            ),
        )
        handoff = {
            "reviewer": "reviewer-name",
            "handoff_reference": "review-001",
            "self_attestation": False,
        }
        self.assertEqual(
            protocol.reviewer_handoff_error(handoff, "owner-approver"), ""
        )
        self.assertIn(
            "separate",
            protocol.reviewer_handoff_error(
                dict(handoff, reviewer="Owner-Approver"), "owner-approver"
            ),
        )
        self.assertIn(
            "self_attestation=false",
            protocol.reviewer_handoff_error(
                dict(handoff, self_attestation=True), "owner-approver"
            ),
        )
        self.assertIn(
            "reviewer handoff field handoff_reference",
            protocol.reviewer_handoff_error(
                dict(handoff, handoff_reference=""), "owner-approver"
            ),
        )
        source = {
            "commit": "a" * 40,
            "tree": "b" * 40,
            "archive_sha256": "c" * 64,
        }
        self.assertEqual(protocol.source_record_error(source), "")
        self.assertIn(
            "source commit",
            protocol.source_record_error(dict(source, commit="xyz")),
        )
        self.assertIn(
            "source tree",
            protocol.source_record_error(dict(source, tree="b" * 39)),
        )
        self.assertIn(
            "source archive hash",
            protocol.source_record_error(
                dict(source, archive_sha256="c" * 63)
            ),
        )
        self.assertIn("source record is missing", protocol.source_record_error(None))

    def test_source_state_rejects_untracked_and_dirty_sources(self) -> None:
        valid = {
            "commit": "a" * 40,
            "tree": "b" * 40,
            "archive_sha256": "c" * 64,
            "status_readable": True,
            "tracked_dirty": False,
            "untracked": [],
            "clean": True,
        }
        self.assertEqual(harness.source_state_error(valid), "")
        self.assertIn(
            "untracked source files",
            harness.source_state_error(dict(valid, untracked=["scratch.txt"])),
        )
        self.assertIn(
            "tracked files are dirty",
            harness.source_state_error(dict(valid, tracked_dirty=True)),
        )
        self.assertIn(
            "cannot inspect source status",
            harness.source_state_error(dict(valid, status_readable=False)),
        )
        self.assertIn(
            "source commit",
            harness.source_state_error(dict(valid, commit="unavailable")),
        )
        with mock.patch.object(harness, "_git_output") as git_output, \
            mock.patch.object(
                harness, "_git_archive_sha256", return_value="c" * 64
            ):
            def fake_git(_repository, args):
                if args[:2] == ["rev-parse", "HEAD^{tree}"]:
                    return "b" * 40
                if args[:2] == ["rev-parse", "HEAD"]:
                    return "a" * 40
                if args[:1] == ["status"]:
                    return "?? experiments/single-node/scratch.txt\n"
                raise AssertionError("unexpected git args: %r" % (args,))

            git_output.side_effect = fake_git
            state = harness.build_source_metadata(Path("."))
        self.assertFalse(state["clean"])
        self.assertFalse(state["tracked_dirty"])
        self.assertEqual(
            state["untracked"], ["experiments/single-node/scratch.txt"]
        )
        self.assertIn("untracked source files", harness.source_state_error(state))

    def test_closed_loop_declared_source_and_component_manifests(self) -> None:
        self.assertEqual(
            protocol.CLOSED_LOOP_DEPLOYMENT_CONTRACT,
            {
                "declared_source": "static-capacity",
                "journal": "persistent",
                "max_live_leases_per_card": 1,
                "webhook_scheduler_enrollment": True,
                "collector_snapshot": "shared-atomic",
                "release_source": "collector-snapshot",
            },
        )
        self.assertEqual(
            protocol.CLOSED_LOOP_DECLARED_SOURCES,
            ("static-capacity", "allocator"),
        )
        collector = harness.build_closed_loop_collector_manifest(
            "registry/collector:test", "/var/lib/telemetry"
        )
        for needle in (
            "index,memory.total,memory.used,memory.free,uuid,pci.bus_id",
            "-declared-file /var/lib/gpu/telemetry/declared.json",
            '-declared-source "static-capacity"',
            "snapshot.json.tmp",
            "mv /var/lib/gpu/telemetry/snapshot.json.tmp /var/lib/gpu/telemetry/snapshot.json",
            "path: /var/lib/telemetry",
        ):
            self.assertIn(needle, collector)
        allocator = harness.build_closed_loop_collector_manifest(
            "registry/collector:test", "/var/lib/telemetry", "allocator"
        )
        self.assertIn('-declared-source "allocator"', allocator)
        with self.assertRaises(harness.HarnessError):
            harness.build_closed_loop_collector_manifest(
                "registry/collector:test", "/var/lib/telemetry", "unknown"
            )
        webhook = harness.build_closed_loop_webhook_manifest(
            "namespace-a", "Y2EtYnVuZGxl"
        )
        for needle in (
            "kind: Service",
            "kind: MutatingWebhookConfiguration",
            "name: lease-gate-controller-webhook",
            "namespaceSelector:",
            "kubernetes.io/metadata.name: namespace-a",
            "failurePolicy: Fail",
            "reinvocationPolicy: Never",
            "path: /mutate",
            "caBundle: Y2EtYnVuZGxl",
            "resources: [\"pods\"]",
        ):
            self.assertIn(needle, webhook)

    def test_closed_loop_command_refuses_incomplete_records(self) -> None:
        base = {
            "owner_approved": True,
            "approved_by": "owner-approver",
            "approval_reference": "owner-approval-001",
            "approval_scope": protocol.CLOSED_LOOP_APPROVAL_SCOPE,
            "reviewer": "reviewer-name",
            "reviewer_handoff_reference": "review-001",
        }
        cases = (
            (
                "missing-approval",
                {"approved_by": ""},
                "approval field approved_by",
            ),
            (
                "wrong-scope",
                {"approval_scope": protocol.NATIVE_LINUX_APPROVAL_SCOPE},
                "approval scope",
            ),
            (
                "missing-reviewer",
                {"reviewer": ""},
                "reviewer handoff field reviewer",
            ),
            (
                "self-reviewer",
                {"reviewer": "owner-approver"},
                "separate from approved_by",
            ),
        )
        with tempfile.TemporaryDirectory() as directory:
            for name, overrides, message in cases:
                with self.subTest(case=name):
                    args = SimpleNamespace(
                        output_dir=str(Path(directory) / name), **dict(base, **overrides)
                    )
                    with self.assertRaisesRegex(harness.HarnessError, message):
                        harness.command_closed_loop(args)
                    self.assertFalse(Path(args.output_dir).exists())
            args = SimpleNamespace(
                output_dir=str(Path(directory) / "untracked"), **base
            )
            with mock.patch.object(
                harness,
                "platform_details",
                return_value={"platform_class": protocol.NATIVE_LINUX},
            ), mock.patch.object(
                harness,
                "build_source_metadata",
                return_value={
                    "commit": "a" * 40,
                    "tree": "b" * 40,
                    "archive_sha256": "c" * 64,
                    "status_readable": True,
                    "tracked_dirty": False,
                    "untracked": ["scratch.txt"],
                    "clean": False,
                },
            ):
                with self.assertRaisesRegex(
                    harness.HarnessError, "untracked source files"
                ):
                    harness.command_closed_loop(args)
            self.assertFalse(Path(args.output_dir).exists())

    def test_closed_loop_metadata_records_boundary(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            args = SimpleNamespace(
                namespace="",
                output_dir=str(Path(directory) / "closed-loop"),
                extender_image="localhost/extender:test",
                baseline_image="localhost/baseline:test",
                probe_image="localhost/probe:test",
                scheduler_image="localhost/scheduler:test",
                binary="",
                kubeconfig="",
                approved_by="owner-approver",
                approval_reference="owner-approval-001",
                approval_scope=protocol.CLOSED_LOOP_APPROVAL_SCOPE,
                reviewer="reviewer-name",
                reviewer_handoff_reference="review-001",
                native_source_state={
                    "commit": "a" * 40,
                    "tree": "b" * 40,
                    "archive_sha256": "c" * 64,
                    "clean": True,
                    "tracked_dirty": False,
                    "untracked": [],
                    "status_readable": True,
                },
            )
            runner = harness.ClusterRunner(args, closed_loop=True)
            try:
                metadata = runner.metadata
                self.assertEqual(
                    metadata["schema"], protocol.CLOSED_LOOP_METADATA_SCHEMA
                )
                self.assertEqual(metadata["kind"], "closed-loop")
                self.assertEqual(metadata["mode"], protocol.CLOSED_LOOP_MODE)
                self.assertFalse(metadata["claim_grade"])
                self.assertEqual(metadata["evidence_scope"], "native-linux")
                self.assertEqual(set(metadata["grids"].keys()), {"closed_loop"})
                self.assertFalse(metadata["timer_arm"]["paired"])
                self.assertIn("timer-only", metadata["timer_arm"]["reason"])
                self.assertEqual(
                    metadata["deployment_contract"],
                    protocol.CLOSED_LOOP_DEPLOYMENT_CONTRACT,
                )
                self.assertEqual(
                    metadata["approval"]["approved_by"], "owner-approver"
                )
                self.assertEqual(
                    metadata["reviewer_handoff"]["reviewer"], "reviewer-name"
                )
                self.assertEqual(metadata["source"]["commit"], "a" * 40)
            finally:
                runner.close(keep=True)

    def test_closed_loop_manifests_use_production_components(self) -> None:
        runner = object.__new__(harness.ClusterRunner)
        runner.extender_image = "registry/extender:test"
        runner.lease_controller_image = "registry/lease-controller:test"
        runner.lease_gate_controller_image = "registry/gate-controller:test"
        runner.collector_image = "registry/collector:test"
        runner.namespace = "namespace-a"
        runner.node = "node-a"
        runner.telemetry_host_path = Path("/tmp/telemetry-a")
        runner.closed_loop_journal_host_path = Path("/tmp/journal-a")
        runner.closed_loop_cluster_role_base = "cluster-role-a"
        runner.closed_loop_cluster_role_created = False
        runner.closed_loop_webhook_ca_bundle = ""
        runner.closed_loop_webhook_created = False
        runner.kubectl = mock.Mock(
            return_value=SimpleNamespace(returncode=0, stdout="", stderr="")
        )
        runner._apply_closed_loop_admission()
        admission_manifest = runner.kubectl.call_args_list[0].kwargs["input_text"]
        self.assertIn('command: ["/usr/local/bin/gpu-reconcile-scheduler"]', admission_manifest)
        self.assertIn("-require-terminal-evidence", admission_manifest)
        self.assertIn("-auth-config=/etc/gpu-reconcile/auth/callers.json", admission_manifest)
        self.assertIn("-telemetry-snapshot=/etc/gpu/telemetry/snapshot.json", admission_manifest)
        self.assertIn("-max-live-leases-per-card=1", admission_manifest)
        self.assertIn("-declared-max-age-millis=30000", admission_manifest)
        self.assertIn("path: /tmp/telemetry-a", admission_manifest)
        self.assertIn("path: /tmp/journal-a", admission_manifest)
        self.assertIn("-journal=/var/lib/gpu-reconcile/leases.json", admission_manifest)
        runner.kubectl.reset_mock()
        runner._apply_closed_loop_extender()
        extender_manifest = runner.kubectl.call_args_list[0].kwargs["input_text"]
        self.assertIn("-require-lease", extender_manifest)
        self.assertIn("-lease-admission-url=http://admission:8080", extender_manifest)
        self.assertIn("-lease-token-env=ADMISSION_LEASE_TOKEN", extender_manifest)
        self.assertIn("-declared-max-age-millis=30000", extender_manifest)
        self.assertIn("key: reader-token", extender_manifest)
        self.assertIn("name: gpu-reconcile-scheduler", extender_manifest)
        runner.kubectl.reset_mock()
        runner._apply_closed_loop_gate_controller()
        gate_manifest = runner.kubectl.call_args_list[0].kwargs["input_text"]
        self.assertIn("image: registry/gate-controller:test", gate_manifest)
        self.assertIn("-admission-url=http://admission:8080", gate_manifest)
        self.assertIn("-node=node-a", gate_manifest)
        self.assertIn("-card=node-a/card-0", gate_manifest)
        self.assertIn("-namespace=namespace-a", gate_manifest)
        self.assertIn("-unscheduled-timeout=30s", gate_manifest)
        self.assertIn("-webhook-scheduler-name=gpu-reconcile-scheduler", gate_manifest)
        self.assertIn("-webhook-enforce-scheduler=true", gate_manifest)
        self.assertIn("secretName: lease-gate-controller-webhook-tls", gate_manifest)
        self.assertIn("key: owner-token", gate_manifest)
        self.assertTrue(runner.closed_loop_cluster_role_created)
        runner.kubectl.reset_mock()
        runner._apply_closed_loop_observer(2048)
        observer_manifest = runner.kubectl.call_args_list[0].kwargs["input_text"]
        self.assertIn("image: registry/lease-controller:test", observer_manifest)
        self.assertIn("-role=observer", observer_manifest)
        self.assertIn("-device-release-snapshot=/etc/gpu/telemetry/snapshot.json", observer_manifest)
        self.assertIn("-device-release-source=static-capacity", observer_manifest)
        self.assertIn("-device-release-baseline-used-mib=2048", observer_manifest)
        self.assertIn("-require-terminal-evidence", observer_manifest)
        self.assertIn("key: observer-token", observer_manifest)
        runner.kubectl.reset_mock()
        runner._apply_closed_loop_collector()
        collector_manifest = runner.kubectl.call_args_list[0].kwargs["input_text"]
        self.assertIn("image: registry/collector:test", collector_manifest)
        self.assertIn(
            "nvidia-smi --query-gpu=index,memory.total,memory.used,memory.free,uuid,pci.bus_id",
            collector_manifest,
        )
        self.assertIn("uuid,pci.bus_id", collector_manifest)
        self.assertIn('-declared-source "static-capacity"', collector_manifest)
        self.assertIn("path: /tmp/telemetry-a", collector_manifest)
        runner.kubectl.reset_mock()
        runner.closed_loop_webhook_ca_bundle = "Y2EtYnVuZGxl"
        runner._apply_closed_loop_webhook()
        webhook_manifest = runner.kubectl.call_args_list[0].kwargs["input_text"]
        self.assertIn("kind: MutatingWebhookConfiguration", webhook_manifest)
        self.assertIn("caBundle: Y2EtYnVuZGxl", webhook_manifest)
        self.assertTrue(runner.closed_loop_webhook_created)


class ClosedLoopFlagParityTests(unittest.TestCase):
    """Guard closed-loop manifest flags against the current binary and chart."""

    FLAG_LINE = re.compile(
        r"^\s*(?:-\s+)?-([a-z][a-z0-9-]*)(?:=|\s|$)", re.MULTILINE
    )
    COMPONENTS = {
        "admission": {
            "source": "internal/cli/serve.go",
            "chart": "deploy/helm/gpu-reconcile-scheduler/templates/active-loop-admission.yaml",
        },
        "extender": {
            "source": "internal/cli/extender.go",
            "chart": "deploy/helm/gpu-reconcile-scheduler/templates/active-loop-extender.yaml",
        },
        "lease_gate_controller": {
            "source": "plugins/kube-scheduler/cmd/lease-gate-controller/main.go",
            "chart": "deploy/helm/gpu-reconcile-scheduler/templates/active-loop-lease-gate-controller.yaml",
        },
        "observer": {
            "source": "plugins/kube-scheduler/cmd/lease-controller/main.go",
            "chart": "deploy/helm/gpu-reconcile-scheduler/templates/active-loop-observer.yaml",
        },
        "collector": {
            "source": "internal/cli/telemetry.go",
            "chart": "deploy/helm/gpu-reconcile-scheduler/templates/_helpers.tpl",
        },
    }
    REQUIRED_FLAGS = {
        "admission": {
            "require-terminal-evidence",
            "evidence-max-age",
            "max-live-leases-per-card",
            "declared-max-age-millis",
            "margin-mib",
            "max-age",
        },
        "extender": {
            "require-lease",
            "declared-max-age-millis",
            "margin-mib",
            "max-age",
        },
        "lease_gate_controller": {
            "webhook-enforce-scheduler",
            "webhook-scheduler-name",
            "webhook-listen",
            "webhook-cert",
            "webhook-key",
        },
        "observer": {
            "require-terminal-evidence",
            "device-release-snapshot",
            "device-release-source",
            "device-release-max-age",
            "evidence-max-age",
            "role",
        },
        "collector": {
            "input",
            "output",
            "node",
            "form",
            "slice-count",
            "declared-file",
            "declared-source",
        },
    }

    def go_flag_names(self, relative_path: str) -> set[str]:
        source = (REPOSITORY_ROOT / relative_path).read_text(encoding="utf-8")
        variables = set(
            re.findall(
                r"\b([A-Za-z_][A-Za-z0-9_]*)\s*:=\s*flag\.NewFlagSet\s*\(",
                source,
            )
        )
        self.assertTrue(
            variables, f"{relative_path} has no flag.NewFlagSet declaration"
        )
        definitions: set[str] = set()
        for variable in variables:
            pattern = re.compile(
                r"\b"
                + re.escape(variable)
                + r'\.(?:String|Bool|Int|Int64|Uint|Uint64|Float64|Duration)\(\s*"([^"]+)"'
            )
            definitions.update(pattern.findall(source))
        self.assertTrue(
            definitions,
            f"{relative_path} declares no typed flags on {sorted(variables)}",
        )
        return definitions

    def template_flags(self, relative_path: str) -> set[str]:
        content = (REPOSITORY_ROOT / relative_path).read_text(encoding="utf-8")
        return set(self.FLAG_LINE.findall(content))

    def manifest_flags(self, manifest: str) -> set[str]:
        return set(self.FLAG_LINE.findall(manifest))

    def closed_loop_manifests(self) -> dict[str, str]:
        """Render the same component manifests used by command_closed_loop."""
        runner = object.__new__(harness.ClusterRunner)
        runner.extender_image = "registry/extender:test"
        runner.lease_controller_image = "registry/lease-controller:test"
        runner.lease_gate_controller_image = "registry/gate-controller:test"
        runner.collector_image = "registry/collector:test"
        runner.namespace = "namespace-a"
        runner.node = "node-a"
        runner.telemetry_host_path = Path("/tmp/telemetry-a")
        runner.closed_loop_journal_host_path = Path("/tmp/journal-a")
        runner.closed_loop_cluster_role_base = "cluster-role-a"
        runner.closed_loop_cluster_role_created = False
        runner.closed_loop_webhook_ca_bundle = ""
        runner.closed_loop_webhook_created = False
        runner.kubectl = mock.Mock(
            return_value=SimpleNamespace(returncode=0, stdout="", stderr="")
        )
        manifests: dict[str, str] = {}
        for name, apply_method in (
            ("admission", runner._apply_closed_loop_admission),
            ("extender", runner._apply_closed_loop_extender),
            ("lease_gate_controller", runner._apply_closed_loop_gate_controller),
            ("observer", lambda: runner._apply_closed_loop_observer(2048)),
            ("collector", runner._apply_closed_loop_collector),
        ):
            runner.kubectl.reset_mock()
            apply_method()
            manifests[name] = runner.kubectl.call_args_list[0].kwargs[
                "input_text"
            ]
        return manifests

    def test_closed_loop_manifest_flags_match_binary_and_chart(self) -> None:
        manifests = self.closed_loop_manifests()
        self.assertEqual(
            set(self.REQUIRED_FLAGS),
            set(self.COMPONENTS),
            "every closed-loop component needs a required strict flag set",
        )
        for component, configuration in self.COMPONENTS.items():
            with self.subTest(component=component):
                emitted = self.manifest_flags(manifests[component])
                self.assertTrue(
                    emitted, f"{component} manifest emits no flags"
                )
                binary_flags = self.go_flag_names(configuration["source"])
                chart_flags = self.template_flags(configuration["chart"])
                self.assertEqual(
                    sorted(emitted - binary_flags),
                    [],
                    f"{component} manifest flags are not accepted by "
                    f"{configuration['source']}",
                )
                self.assertEqual(
                    sorted(emitted - chart_flags),
                    [],
                    f"{component} harness manifest flags are missing from "
                    f"{configuration['chart']}",
                )
                self.assertEqual(
                    sorted(chart_flags - binary_flags),
                    [],
                    f"{component} chart flags are not accepted by "
                    f"{configuration['source']}",
                )
                required = self.REQUIRED_FLAGS[component]
                missing_emitted = sorted(required - emitted)
                self.assertEqual(
                    missing_emitted,
                    [],
                    f"{component} manifest is missing required strict flags: "
                    f"{', '.join(missing_emitted)}",
                )
                missing_chart = sorted(required - chart_flags)
                self.assertEqual(
                    missing_chart,
                    [],
                    f"{component} chart is missing required strict flags: "
                    f"{', '.join(missing_chart)}",
                )
                missing_binary = sorted(required - binary_flags)
                self.assertEqual(
                    missing_binary,
                    [],
                    f"{component} binary does not accept required strict flags: "
                    f"{', '.join(missing_binary)}",
                )


class LeaseOnlyPathTests(unittest.TestCase):
    def test_lease_parser_accepts_options_and_preserves_cluster(self) -> None:
        parser = harness.build_parser()
        lease = parser.parse_args(
            [
                "lease",
                "--output-dir",
                "platform-limited/run",
                "--node",
                "node-a",
                "--namespace",
                "namespace-a",
                "--kubeconfig",
                "kubeconfig-a",
                "--keep-resources",
                "--require-native-linux",
                "--skip-image-build",
            ]
        )
        self.assertEqual(lease.command, "lease")
        self.assertEqual(lease.output_dir, "platform-limited/run")
        self.assertEqual(lease.node, "node-a")
        self.assertEqual(lease.namespace, "namespace-a")
        self.assertEqual(lease.kubeconfig, "kubeconfig-a")
        self.assertTrue(lease.keep_resources)
        self.assertTrue(lease.require_native_linux)
        self.assertTrue(lease.skip_image_build)
        cluster = parser.parse_args(
            [
                "cluster",
                "--output-dir",
                "results/cluster-run",
                "--require-actual-failure",
            ]
        )
        self.assertEqual(cluster.command, "cluster")
        self.assertEqual(cluster.output_dir, "results/cluster-run")
        self.assertTrue(cluster.require_actual_failure)
        self.assertFalse(cluster.require_native_linux)

    def test_lease_evidence_policy_marks_claim_grade_and_scope(self) -> None:
        wsl2 = protocol.lease_evidence_policy("wsl2")
        self.assertEqual(
            wsl2,
            {
                "mode": "lease-only",
                "claim_grade": False,
                "evidence_scope": "platform-limited-wsl2",
            },
        )
        windows = protocol.lease_evidence_policy("windows-wddm")
        self.assertEqual(windows["mode"], "lease-only")
        self.assertFalse(windows["claim_grade"])
        self.assertEqual(windows["evidence_scope"], "platform-limited-windows-wddm")
        other = protocol.lease_evidence_policy("other")
        self.assertFalse(other["claim_grade"])
        self.assertEqual(other["evidence_scope"], "platform-limited-other")
        native = protocol.lease_evidence_policy("native-linux")
        self.assertEqual(
            native,
            {
                "mode": "lease-only",
                "claim_grade": True,
                "evidence_scope": "native-linux",
            },
        )

    def test_lease_only_metadata_contains_scope_fields_without_cluster(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            args = SimpleNamespace(
                namespace="",
                output_dir=str(Path(directory) / "lease-output"),
                extender_image="localhost/extender:test",
                baseline_image="localhost/baseline:test",
                probe_image="localhost/probe:test",
                scheduler_image="localhost/scheduler:test",
                binary="",
                kubeconfig="",
            )
            runner = harness.ClusterRunner(args, lease_only=True)
            try:
                metadata = runner.metadata
                self.assertEqual(
                    metadata["schema"], "single-node-lease-only-metadata/v1"
                )
                self.assertEqual(metadata["kind"], "lease-only")
                self.assertEqual(metadata["mode"], "lease-only")
                self.assertEqual(metadata["status"], "running")
                self.assertEqual(set(metadata["grids"].keys()), {"lease"})
                self.assertEqual(
                    set(metadata["provenance"].keys()),
                    {"git_commit", "tracked_tree", "scripts"},
                )
                policy = protocol.lease_evidence_policy(metadata["platform_class"])
                self.assertEqual(metadata["claim_grade"], policy["claim_grade"])
                self.assertEqual(metadata["evidence_scope"], policy["evidence_scope"])
            finally:
                runner.close(keep=True)

    def test_lease_preflight_require_native_linux_rejects_wsl2(self) -> None:
        runner = object.__new__(harness.ClusterRunner)
        runner.args = SimpleNamespace(require_native_linux=True)
        with mock.patch.object(harness.sys, "platform", "linux"), mock.patch.object(
            harness,
            "platform_details",
            return_value={
                "platform_class": "wsl2",
                "kernel_release": "5.15.153.1-microsoft-standard-WSL2",
            },
        ):
            with self.assertRaisesRegex(harness.HarnessError, "--require-native-linux"):
                runner.preflight()

    def test_lease_only_run_skips_cluster_gate(self) -> None:
        with tempfile.TemporaryDirectory() as directory:
            runner = object.__new__(harness.ClusterRunner)
            runner.args = SimpleNamespace(keep_resources=True)
            runner.output_dir = Path(directory)
            runner.metadata = {
                "schema": "single-node-lease-only-metadata/v1",
                "kind": "lease-only",
                "mode": "lease-only",
                "status": "running",
            }
            calls = []

            def run_lease() -> dict:
                calls.append("run_lease")
                return {"criteria": [{"name": "criterion", "holds": True}]}

            def fail_gate() -> dict:
                calls.append("run_cluster_gate")
                raise AssertionError("cluster gate must not run in lease-only mode")

            runner.preflight = lambda: calls.append("preflight")
            runner.setup_cluster = lambda: calls.append("setup_cluster")
            runner.run_lease = run_lease
            runner.run_cluster_gate = fail_gate
            runner.close = lambda keep: calls.append("close:%s" % keep)
            result = runner.run_lease_only()
            self.assertEqual(
                calls,
                ["preflight", "setup_cluster", "run_lease", "close:True"],
            )
            self.assertTrue(result["all_holds"])
            self.assertEqual(runner.metadata["status"], "complete")
            self.assertTrue((runner.output_dir / "metadata.json").is_file())
            self.assertFalse(
                (runner.output_dir / "cluster_gate_trials.csv").exists()
            )
            self.assertFalse(
                (runner.output_dir / "cluster_gate_summary.json").exists()
            )


class ClusterGateTrialTests(unittest.TestCase):
    def make_runner(self) -> harness.ClusterRunner:
        runner = object.__new__(harness.ClusterRunner)
        runner.probe_image = "registry/probe:test"
        runner.work_dir = Path(tempfile.gettempdir())
        runner.holders = []
        return runner

    def gpu_state(self) -> dict:
        return {
            "index": 0,
            "name": "test-gpu",
            "total_mib": 8188,
            "used_mib": 2346,
            "free_mib": 5842,
            "driver_version": "566.24",
        }

    def test_gate_trial_rejects_measured_shortfall_and_cleans_pod(self) -> None:
        runner = self.make_runner()
        runner._new_pod_name = mock.Mock(return_value="gate-rejected")
        runner._push_snapshot = mock.Mock(
            return_value={
                "total_mib": 8188,
                "measured_free_mib": 5842,
                "measured_used_mib": 2346,
                "declared_free_mib": 8188,
                "sampled_at_millis": 10,
            }
        )
        applied_manifests = []
        runner._apply_pod = mock.Mock(side_effect=applied_manifests.append)
        runner._pod_json = mock.Mock(
            return_value={"spec": {}, "status": {"phase": "Pending"}}
        )
        runner._scheduler_reason = mock.Mock(return_value="measured_shortfall")
        runner._delete_pod = mock.Mock()
        baseline = self.gpu_state()
        with mock.patch.object(
            harness, "query_gpu", return_value=baseline
        ), mock.patch.object(harness, "_start_holder") as start_holder, mock.patch.object(
            harness, "_stop_holder"
        ) as stop_holder:
            row = runner._run_cluster_gate_trial(
                "gate",
                {"trial_id": "cell", "h_mib": 0, "r_mib": 6144, "repeat": 1, "order": 1},
                19091,
                "gate-1",
            )
        self.assertEqual(row["trial_id"], "gate-cell")
        self.assertEqual(row["arm"], "gate")
        self.assertEqual(row["margin_mib"], 512)
        self.assertEqual(row["measured_free_mib"], 5842)
        self.assertEqual(row["declared_free_mib"], 8188)
        self.assertEqual(row["decision"], "rejected")
        self.assertEqual(row["binding"], "unbound")
        self.assertEqual(row["startup_result"], "not_started")
        self.assertEqual(row["scheduler_reason"], "measured_shortfall")
        self.assertEqual(row["allocated_mib"], "")
        self.assertEqual(row["failure_code"], "")
        self.assertEqual(len(applied_manifests), 1)
        self.assertIn("schedulerName: gpu-reconcile-scheduler", applied_manifests[0])
        self.assertIn('gpu-reconcile/memory-mib: "6144"', applied_manifests[0])
        runner._new_pod_name.assert_called_once_with("gate")
        runner._push_snapshot.assert_called_once_with(19091)
        runner._scheduler_reason.assert_called_once_with("gate-rejected")
        self.assertGreaterEqual(runner._delete_pod.call_count, 1)
        for call in runner._delete_pod.call_args_list:
            self.assertEqual(call.args, ("gate-rejected",))
            self.assertEqual(call.kwargs, {"wait": True})
        start_holder.assert_not_called()
        stop_holder.assert_not_called()
        self.assertEqual(runner.holders, [])

    def test_gate_trial_admits_bound_succeeded_pod(self) -> None:
        runner = self.make_runner()
        runner._new_pod_name = mock.Mock(return_value="gate-admitted")
        runner._push_snapshot = mock.Mock(
            return_value={
                "total_mib": 8188,
                "measured_free_mib": 5842,
                "measured_used_mib": 2346,
                "declared_free_mib": 8188,
                "sampled_at_millis": 10,
            }
        )
        applied_manifests = []
        runner._apply_pod = mock.Mock(side_effect=applied_manifests.append)
        runner._pod_json = mock.Mock(
            return_value={
                "spec": {"nodeName": "node-a"},
                "status": {"phase": "Succeeded"},
            }
        )
        runner._pod_logs = mock.Mock(return_value="ALLOCATED mib=4096\n")
        runner._scheduler_reason = mock.Mock(return_value="")
        runner._delete_pod = mock.Mock()
        baseline = self.gpu_state()
        with mock.patch.object(
            harness, "query_gpu", return_value=baseline
        ), mock.patch.object(harness, "_start_holder") as start_holder, mock.patch.object(
            harness, "_stop_holder"
        ) as stop_holder:
            row = runner._run_cluster_gate_trial(
                "gate",
                {"trial_id": "cell", "h_mib": 0, "r_mib": 4096, "repeat": 1, "order": 1},
                19091,
                "gate-2",
            )
        self.assertEqual(row["decision"], "admitted")
        self.assertEqual(row["binding"], "bound")
        self.assertEqual(row["startup_result"], "succeeded")
        self.assertEqual(row["allocated_mib"], "4096")
        self.assertEqual(row["failure_code"], "")
        self.assertEqual(row["scheduler_reason"], "")
        self.assertEqual(row["margin_mib"], 512)
        self.assertEqual(row["measured_free_mib"], 5842)
        self.assertEqual(row["declared_free_mib"], 8188)
        self.assertEqual(len(applied_manifests), 1)
        self.assertIn("schedulerName: gpu-reconcile-scheduler", applied_manifests[0])
        self.assertIn('gpu-reconcile/memory-mib: "4096"', applied_manifests[0])
        runner._pod_logs.assert_called_once_with("gate-admitted")
        runner._scheduler_reason.assert_not_called()
        self.assertGreaterEqual(runner._delete_pod.call_count, 1)
        for call in runner._delete_pod.call_args_list:
            self.assertEqual(call.args, ("gate-admitted",))
            self.assertEqual(call.kwargs, {"wait": True})
        start_holder.assert_not_called()
        stop_holder.assert_not_called()
        self.assertEqual(runner.holders, [])

    def test_declared_only_trial_records_bound_failed_pod(self) -> None:
        runner = self.make_runner()
        runner._new_pod_name = mock.Mock(return_value="declared-failed")
        runner._push_snapshot = mock.Mock()
        applied_manifests = []
        runner._apply_pod = mock.Mock(side_effect=applied_manifests.append)
        runner._pod_json = mock.Mock(
            return_value={
                "spec": {"nodeName": "node-a"},
                "status": {"phase": "Failed"},
            }
        )
        runner._pod_logs = mock.Mock(return_value="ALLOCATION_FAILED code=2\n")
        runner._scheduler_reason = mock.Mock(return_value="")
        runner._delete_pod = mock.Mock()
        baseline = self.gpu_state()
        with mock.patch.object(
            harness, "query_gpu", return_value=baseline
        ), mock.patch.object(harness, "_start_holder") as start_holder, mock.patch.object(
            harness, "_stop_holder"
        ) as stop_holder:
            row = runner._run_cluster_gate_trial(
                "declared_only",
                {"trial_id": "cell", "h_mib": 0, "r_mib": 6144, "repeat": 1, "order": 1},
                None,
                "declared-1",
            )
        self.assertEqual(row["decision"], "admitted")
        self.assertEqual(row["binding"], "bound")
        self.assertEqual(row["startup_result"], "failed")
        self.assertEqual(row["failure_code"], "2")
        self.assertEqual(row["allocated_mib"], "")
        self.assertEqual(row["scheduler_reason"], "")
        self.assertEqual(row["margin_mib"], 0)
        self.assertEqual(row["measured_free_mib"], 5842)
        self.assertEqual(row["declared_free_mib"], 8188)
        self.assertEqual(len(applied_manifests), 1)
        self.assertNotIn("schedulerName:", applied_manifests[0])
        self.assertIn('gpu-reconcile/memory-mib: "6144"', applied_manifests[0])
        runner._push_snapshot.assert_not_called()
        runner._pod_logs.assert_called_once_with("declared-failed")
        runner._scheduler_reason.assert_not_called()
        self.assertGreaterEqual(runner._delete_pod.call_count, 1)
        for call in runner._delete_pod.call_args_list:
            self.assertEqual(call.args, ("declared-failed",))
            self.assertEqual(call.kwargs, {"wait": True})
        start_holder.assert_not_called()
        stop_holder.assert_not_called()
        self.assertEqual(runner.holders, [])

    def test_delete_pod_waits_with_ignore_not_found(self) -> None:
        runner = object.__new__(harness.ClusterRunner)
        runner.kubectl = mock.Mock(
            return_value=SimpleNamespace(returncode=0, stdout="", stderr="")
        )
        runner._delete_pod("probe-pod", wait=True)
        runner.kubectl.assert_called_once_with(
            [
                "delete",
                "pod",
                "probe-pod",
                "--ignore-not-found",
                "--wait=true",
                "--timeout=40s",
            ],
            check=False,
            timeout=50,
        )


class ClusterManifestTests(unittest.TestCase):
    def make_runner(self) -> harness.ClusterRunner:
        runner = object.__new__(harness.ClusterRunner)
        runner.extender_image = "registry/extender:test"
        runner.baseline_image = "registry/timer-baseline:test"
        runner.kubectl = mock.Mock(
            return_value=SimpleNamespace(returncode=0, stdout="", stderr="")
        )
        return runner

    def test_extender_manifest_uses_gate_flags_and_admin_token(self) -> None:
        runner = self.make_runner()
        runner._apply_extender()
        self.assertEqual(len(runner.kubectl.call_args_list), 2)
        apply_call, rollout_call = runner.kubectl.call_args_list
        self.assertEqual(apply_call.args[0], ["apply", "-f", "-"])
        self.assertEqual(apply_call.kwargs["timeout"], 30)
        manifest = apply_call.kwargs["input_text"]
        self.assertIn("image: registry/extender:test", manifest)
        self.assertIn("-margin-mib=512", manifest)
        self.assertIn("-max-age=30s", manifest)
        self.assertIn("-telemetry-dir=/var/lib/gpu-reconcile/telemetry", manifest)
        self.assertIn("name: EXTENDER_ADMIN_TOKEN", manifest)
        self.assertIn("name: extender-admin-token", manifest)
        self.assertIn("key: token", manifest)
        self.assertNotIn("-allow-no-max-age", manifest)
        self.assertNotIn("-reconcile-enabled=false", manifest)
        self.assertEqual(
            rollout_call.args[0],
            [
                "rollout",
                "status",
                "deployment/gpu-reconcile-scheduler",
                "--timeout=180s",
            ],
        )
        self.assertEqual(rollout_call.kwargs["timeout"], 200)

    def test_evidence_gated_admission_manifest_requires_terminal_evidence(self) -> None:
        runner = self.make_runner()
        runner._apply_admission("lease-evidence-gated", "evidence_gated")
        self.assertEqual(len(runner.kubectl.call_args_list), 2)
        apply_call, rollout_call = runner.kubectl.call_args_list
        manifest = apply_call.kwargs["input_text"]
        self.assertIn("image: registry/extender:test", manifest)
        self.assertIn('command: ["/usr/local/bin/gpu-reconcile-scheduler"]', manifest)
        self.assertIn("            - serve\n", manifest)
        self.assertIn("-require-terminal-evidence", manifest)
        self.assertIn(
            "-auth-config=/etc/gpu-reconcile/auth/callers.json", manifest
        )
        self.assertIn("secretName: admission-callers", manifest)
        self.assertIn("mountPath: /etc/gpu-reconcile/auth", manifest)
        self.assertIn("readOnly: true", manifest)
        self.assertIn("-margin-mib=512", manifest)
        self.assertIn("-max-age=10m", manifest)
        self.assertNotIn("timer-baseline", manifest)
        self.assertEqual(
            rollout_call.args[0],
            [
                "rollout",
                "status",
                "deployment/lease-evidence-gated",
                "--timeout=180s",
            ],
        )

    def test_timer_only_admission_manifest_uses_timer_baseline(self) -> None:
        runner = self.make_runner()
        runner._apply_admission("lease-timer-only", "timer_only")
        self.assertEqual(len(runner.kubectl.call_args_list), 2)
        apply_call, rollout_call = runner.kubectl.call_args_list
        manifest = apply_call.kwargs["input_text"]
        self.assertIn("image: registry/timer-baseline:test", manifest)
        self.assertIn('command: ["/usr/local/bin/timer-baseline"]', manifest)
        self.assertIn("-margin-mib=512", manifest)
        self.assertIn("-max-age=10m", manifest)
        self.assertNotIn("-require-terminal-evidence", manifest)
        self.assertNotIn("-auth-config", manifest)
        self.assertNotIn("            - serve\n", manifest)
        self.assertNotIn("secretName: admission-callers", manifest)
        self.assertNotIn("mountPath: /etc/gpu-reconcile/auth", manifest)
        self.assertEqual(
            rollout_call.args[0],
            [
                "rollout",
                "status",
                "deployment/lease-timer-only",
                "--timeout=180s",
            ],
        )


class PlatformLimitedArchiveTests(unittest.TestCase):
    archive = PLATFORM_LIMITED_ARCHIVE

    def read_document(self, relative_path: str) -> dict:
        return json.loads(
            (self.archive / relative_path).read_text(encoding="utf-8")
        )

    def test_archive_checksums_cover_exact_file_set(self) -> None:
        manifest = self.read_document("manifest.json")
        self.assertEqual(manifest["checksums_file"], "SHA256SUMS")
        excluded = set(manifest["checksums_exclude"])
        self.assertEqual(excluded, {"manifest.json", "SHA256SUMS"})
        checksum_path = self.archive / manifest["checksums_file"]
        listed: dict = {}
        for line_number, line in enumerate(
            checksum_path.read_text(encoding="utf-8").splitlines(), start=1
        ):
            if not line.strip():
                continue
            parts = line.split(None, 1)
            self.assertEqual(len(parts), 2, "malformed checksum line %d" % line_number)
            digest = parts[0].strip()
            relative_path = parts[1].strip()
            if relative_path.startswith("*"):
                relative_path = relative_path[1:]
            self.assertRegex(digest, r"^[0-9a-f]{64}$")
            self.assertNotIn(relative_path, listed)
            listed[relative_path] = digest
        actual_files = {
            path.relative_to(self.archive).as_posix()
            for path in self.archive.rglob("*")
            if path.is_file()
        }
        self.assertEqual(set(listed), actual_files - excluded)
        for relative_path, expected_digest in listed.items():
            actual_digest = hashlib.sha256(
                (self.archive / relative_path).read_bytes()
            ).hexdigest()
            self.assertEqual(actual_digest, expected_digest, relative_path)

    def test_archive_metadata_marks_platform_limited_scope(self) -> None:
        manifest = self.read_document("manifest.json")
        self.assertEqual(manifest["schema"], "wsl2-platform-limited-run/v1")
        self.assertEqual(manifest["platform_class"], "wsl2")
        self.assertEqual(manifest["evidence_scope"], "platform-limited-wsl2")
        self.assertFalse(manifest["claim_grade"])
        self.assertFalse(manifest["active_results_allowed"])
        self.assertFalse(manifest["paper_evidence_allowed"])
        self.assertFalse(manifest["oom_prevention_claimed"])
        self.assertEqual(
            [stage["name"] for stage in manifest["stages"]],
            ["preflight", "k3s_gpu_smoke", "lease"],
        )
        environment = self.read_document(manifest["environment_file"])
        self.assertFalse(environment["claim_grade"])
        self.assertEqual(environment["evidence_scope"], "platform-limited-wsl2")
        lease_metadata = self.read_document("lease/metadata.json")
        self.assertEqual(
            lease_metadata["schema"], "single-node-lease-only-metadata/v1"
        )
        self.assertEqual(lease_metadata["kind"], "lease-only")
        self.assertEqual(lease_metadata["mode"], "lease-only")
        self.assertEqual(lease_metadata["platform_class"], "wsl2")
        self.assertEqual(
            lease_metadata["evidence_scope"], "platform-limited-wsl2"
        )
        self.assertFalse(lease_metadata["claim_grade"])
        self.assertEqual(lease_metadata["status"], "complete")

    def test_active_results_and_pins_exclude_platform_limited_archive(self) -> None:
        results_directory = (
            REPOSITORY_ROOT / "experiments" / "single-node" / "results"
        )
        platform_limited_directories = [
            path
            for path in results_directory.rglob("*")
            if path.is_dir()
            and (
                "platform-limited" in path.name
                or path.name == PLATFORM_LIMITED_ARCHIVE.name
            )
        ]
        self.assertEqual(platform_limited_directories, [])
        self.assertFalse((results_directory / "platform-limited").exists())
        self.assertFalse(
            (results_directory / PLATFORM_LIMITED_ARCHIVE.name).exists()
        )
        script = (
            REPOSITORY_ROOT / "hack" / "verify-active-evidence.sh"
        ).read_text(encoding="utf-8")
        self.assertIn("manifest_pins = {", script)
        pins_start = script.index("manifest_pins = {")
        pins_end = script.index("}", pins_start)
        pins_block = script[pins_start:pins_end]
        self.assertNotIn(PLATFORM_LIMITED_ARCHIVE.name, pins_block)
        self.assertNotIn("platform-limited", pins_block)
        self.assertIn("platform_limited_archive_pins = {", script)
        limited_start = script.index("platform_limited_archive_pins = {")
        limited_end = script.index("}", limited_start)
        limited_block = script[limited_start:limited_end]
        self.assertIn(PLATFORM_LIMITED_ARCHIVE.name, limited_block)
        self.assertIn("SHA256SUMS", limited_block)
        self.assertIn("manifest.json", limited_block)


if __name__ == "__main__":
    unittest.main()
