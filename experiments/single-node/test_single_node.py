"""Unit tests for the pure single-node experiment protocol logic."""

from __future__ import annotations

import json
import tempfile
import unittest
from pathlib import Path

import harness
import single_node as protocol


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


if __name__ == "__main__":
    unittest.main()
