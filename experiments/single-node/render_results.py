#!/usr/bin/env python3
"""Render LaTeX tables, text, and pgfplots data from a single-node collect run.

Reads ``summary.json``, ``decisions.csv``, and ``metadata.json`` from one
collect run directory, cross-checks the summary aggregates against the decision
rows, and writes deterministic LaTeX fragments and pgfplots data under
``paper/generated``. With ``--check`` it compares the expected files with the
files on disk and exits nonzero when any file is missing or has drifted.
"""

from __future__ import annotations

import argparse
import csv
import json
import re
import sys
from pathlib import Path
from typing import Any, Dict, Iterable, List, Mapping, Sequence, Tuple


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

GENERATED_FILES = (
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

PLATFORM_LABEL_ORDER = ("Windows/WDDM", "WSL2")

RAW_REQUIRED_COLUMNS = (
    "trial_id",
    "trial_kind",
    "repeat",
    "order",
    "h_mib",
    "r_mib",
    "total_mib",
    "measured_free_mib",
    "touch_pages",
    "actual_alloc_result",
    "actual_failure_code",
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


def load_decisions(path: Path) -> List[Dict[str, str]]:
    try:
        with path.open("r", encoding="utf-8", newline="") as handle:
            reader = csv.DictReader(handle)
            if reader.fieldnames is None:
                raise RenderError("missing CSV header in %s" % path)
            missing = [name for name in DECISION_COLUMNS if name not in reader.fieldnames]
            if missing:
                raise RenderError(
                    "missing CSV columns in %s: %s" % (path, ", ".join(missing))
                )
            return list(reader)
    except FileNotFoundError as error:
        raise RenderError("missing input file: %s" % path) from error


def load_raw_measurements(path: Path) -> List[Dict[str, str]]:
    try:
        with path.open("r", encoding="utf-8", newline="") as handle:
            reader = csv.DictReader(handle)
            if reader.fieldnames is None:
                raise RenderError("missing CSV header in %s" % path)
            missing = [
                name for name in RAW_REQUIRED_COLUMNS if name not in reader.fieldnames
            ]
            if missing:
                raise RenderError(
                    "missing CSV columns in %s: %s" % (path, ", ".join(missing))
                )
            return list(reader)
    except FileNotFoundError as error:
        raise RenderError("missing input file: %s" % path) from error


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


def validate_inputs(
    summary: Mapping[str, Any],
    metadata: Mapping[str, Any],
    decisions: Sequence[Mapping[str, str]],
) -> Dict[str, Any]:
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

    validity = summary.get("validity")
    require(isinstance(validity, dict), "summary is missing validity")
    margins = [int(value) for value in summary.get("margins_mib", [])]
    require(bool(margins), "summary is missing margins_mib")

    grid = metadata.get("grid")
    require(isinstance(grid, dict), "metadata is missing grid")
    meta_margins = [int(value) for value in grid.get("margins_mib", [])]
    require(
        meta_margins == margins,
        "metadata margins %r do not match summary margins %r"
        % (meta_margins, margins),
    )

    hidden = [int(value) for value in grid.get("hidden_mib", [])]
    requests = [int(value) for value in grid.get("request_mib", [])]
    repeats = int(grid.get("repeats", 0))
    require(bool(hidden) and bool(requests) and repeats > 0, "metadata grid is incomplete")
    expected_trials = len(hidden) * len(requests) * repeats
    expected_decision_rows = expected_trials * (1 + len(margins))
    expected = metadata.get("expected")
    require(isinstance(expected, dict), "metadata is missing expected counts")
    require(
        int(expected.get("grid_trials", -1)) == expected_trials,
        "metadata expected grid_trials does not match the grid",
    )
    require(
        int(expected.get("decision_rows", -1)) == expected_decision_rows,
        "metadata expected decision_rows does not match the grid",
    )

    require(len(decisions) == expected_decision_rows, "decision row count does not match the grid")

    declared_rows = [row for row in decisions if row["arm"] == "declared_only"]
    gate_rows = [row for row in decisions if row["arm"] == "gate"]
    require(
        len(declared_rows) + len(gate_rows) == len(decisions),
        "decisions contain an unknown arm",
    )
    require(
        all(row["margin_mib"] == "" for row in declared_rows),
        "declared_only rows must not carry a margin",
    )
    require(
        all(row["margin_mib"] != "" for row in gate_rows),
        "gate rows must carry a margin",
    )

    declared_summary = summary.get("declared_only")
    require(isinstance(declared_summary, dict), "summary is missing declared_only aggregates")
    computed_declared = aggregate(declared_rows)
    for key in AGGREGATE_KEYS:
        require(
            int(declared_summary.get(key, -1)) == computed_declared[key],
            "declared_only %s differs between summary and decisions" % key,
        )

    gate_summary = summary.get("gate")
    require(isinstance(gate_summary, dict), "summary is missing gate aggregates")
    require(
        sorted(int(key) for key in gate_summary) == sorted(margins),
        "summary gate margins do not match margins_mib",
    )
    computed_gate: Dict[int, Dict[str, int]] = {}
    for margin in margins:
        selected = [row for row in gate_rows if int(row["margin_mib"]) == margin]
        computed_gate[margin] = aggregate(selected)
        stored = gate_summary[str(margin)]
        for key in AGGREGATE_KEYS:
            require(
                int(stored.get(key, -1)) == computed_gate[margin][key],
                "gate margin %d %s differs between summary and decisions" % (margin, key),
            )

    trial_ids = {row["trial_id"] for row in decisions}
    require(
        len(trial_ids) == expected_trials,
        "decision trial count %d does not match grid trial count %d"
        % (len(trial_ids), expected_trials),
    )
    require(
        int(validity.get("grid_trials", -1)) == expected_trials,
        "validity grid_trials differs from the grid",
    )
    require(
        int(validity.get("decision_rows", -1)) == expected_decision_rows,
        "validity decision_rows differs from the grid",
    )

    rows_by_trial: Dict[str, List[Mapping[str, str]]] = {}
    for row in decisions:
        rows_by_trial.setdefault(row["trial_id"], []).append(row)
    failed_trials = {
        trial_id
        for trial_id, rows in rows_by_trial.items()
        if any(row["actual_alloc_result"] != "succeeded" for row in rows)
    }
    overcommit_trials = {
        trial_id
        for trial_id, rows in rows_by_trial.items()
        if rows[0]["actual_alloc_result"] == "succeeded"
        and int(rows[0]["r_mib"]) > int(rows[0]["measured_free_mib"])
    }
    require(
        len(failed_trials) == int(validity.get("actual_allocation_failures", -1)),
        "validity actual_allocation_failures differs from decisions",
    )
    require(
        len(overcommit_trials) == int(validity.get("actual_overcommit_successes", -1)),
        "validity actual_overcommit_successes differs from decisions",
    )
    require(
        int(validity.get("failure_probe_count", -1))
        == int(expected.get("failure_probes", -1)),
        "validity failure_probe_count differs from metadata",
    )
    require(
        int(validity.get("failure_probe_oom_count", -1))
        <= int(validity.get("failure_probe_count", -1)),
        "validity failure_probe_oom_count exceeds failure_probe_count",
    )

    observed = bool(summary.get("actual_startup_failure_observed"))
    require(
        observed == (int(validity.get("actual_allocation_failures", 0)) > 0),
        "actual_startup_failure_observed disagrees with actual_allocation_failures",
    )

    rejected_decision_count = int(summary["declared_only"]["rejected"]) + sum(
        int(gate_summary[str(margin)]["rejected"]) for margin in margins
    )
    rejected_with_success = int(
        summary["declared_only"]["reject_while_alloc_succeeded"]
    ) + sum(
        int(gate_summary[str(margin)]["reject_while_alloc_succeeded"])
        for margin in margins
    )
    admitted_startup_failures = int(summary["declared_only"]["startup_failures"]) + sum(
        int(gate_summary[str(margin)]["startup_failures"]) for margin in margins
    )

    return {
        "margins": margins,
        "hidden": hidden,
        "requests": requests,
        "repeats": repeats,
        "seed": int(grid.get("seed", 0)),
        "failure_probe_mib": int(grid.get("failure_probe_mib", 0)),
        "declared": computed_declared,
        "gate": computed_gate,
        "validity": validity,
        "trial_count": expected_trials,
        "decision_row_count": expected_decision_rows,
        "actual_allocation_failures": int(validity["actual_allocation_failures"]),
        "actual_overcommit_successes": int(validity["actual_overcommit_successes"]),
        "failure_probe_count": int(validity["failure_probe_count"]),
        "failure_probe_oom_count": int(validity["failure_probe_oom_count"]),
        "actual_startup_failure_observed": observed,
        "rejected_decision_count": rejected_decision_count,
        "rejected_with_success": rejected_with_success,
        "admitted_startup_failures": admitted_startup_failures,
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


def compute_probe_summary(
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
            and parse_int_value(row["r_mib"]) > parse_int_value(row["measured_free_mib"])
        ),
    }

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
        cells.append({
            "arm": arm,
            "margin_mib": None if margin_key < 0 else margin_key,
            "h_mib": h_mib,
            "r_mib": r_mib,
            **aggregate_typed(grouped[key]),
        })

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
            "observed": sum(1 for row in gate_rows if row["measured_shortfall_admit"]),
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

    return {
        "schema": "single-node-gate-summary/v1",
        "margins_mib": [int(margin) for margin in margins],
        "validity": validity,
        "declared_only": declared_aggregate,
        "gate": gate_by_margin,
        "cells": cells,
        "criteria": criteria,
        "actual_startup_failure_observed": validity["actual_failure_observed"],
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


def validate_touch_probe(
    summary: Mapping[str, Any],
    metadata: Mapping[str, Any],
    decisions: Sequence[Mapping[str, str]],
    raw_rows: Sequence[Mapping[str, str]],
    results_dir: Path,
) -> Dict[str, Any]:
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
    require(
        parse_int_value(expected.get("decision_rows"), -1)
        == len(grid_rows) * (1 + len(meta_margins)),
        "probe metadata expected decision_rows does not match its grid",
    )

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
    }


def load_touch_probe(results_dir: Path, root: Path) -> Dict[str, Any]:
    require(results_dir.is_dir(), "probe directory does not exist: %s" % results_dir)
    summary = load_json(results_dir / "summary.json")
    metadata = load_json(results_dir / "metadata.json")
    decisions = load_decisions(results_dir / "decisions.csv")
    raw_rows = load_raw_measurements(results_dir / "raw_measurements.csv")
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


def paper_references(paper_text: str, filename: str) -> bool:
    pattern = r"\\input\{[^}]*%s\}" % re.escape(filename)
    return re.search(pattern, paper_text) is not None


def check_paper_integration(paper_text: str) -> None:
    missing = [
        filename
        for filename in GENERATED_FILES
        if filename.endswith(".tex") and not paper_references(paper_text, filename)
    ]
    if missing:
        raise RenderError(
            "paper main file does not input generated file(s): %s" % ", ".join(missing)
        )


def build_files(
    results_dir: Path,
    touch_probe_dirs: Sequence[Path],
    paper_path: Path,
    root: Path,
) -> Dict[Path, str]:
    require(results_dir.is_dir(), "results directory does not exist: %s" % results_dir)
    summary = load_json(results_dir / "summary.json")
    metadata = load_json(results_dir / "metadata.json")
    decisions = load_decisions(results_dir / "decisions.csv")
    data = validate_inputs(summary, metadata, decisions)

    try:
        paper_text = paper_path.read_text(encoding="utf-8")
    except FileNotFoundError as error:
        raise RenderError("missing paper main file: %s" % paper_path) from error
    check_paper_integration(paper_text)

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
    return {Path(name): text for name, text in contents.items()}


def resolve_path(value: Path, root: Path) -> Path:
    return value if value.is_absolute() else root / value


def main(argv: Sequence[str] | None = None) -> int:
    root = Path(__file__).resolve().parents[2]
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--results-dir",
        type=Path,
        default=DEFAULT_RESULTS_DIR,
        help="collect run directory containing summary.json, decisions.csv, and metadata.json",
    )
    parser.add_argument(
        "--touch-probe-dir",
        action="append",
        type=Path,
        default=None,
        help="touch probe run directory; repeat for each probe "
        "(default: the two recorded touch probes)",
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

    results_dir = resolve_path(args.results_dir, root)
    paper_path = resolve_path(args.paper, root)
    output_dir = resolve_path(args.output_dir, root)
    probe_dirs = [
        resolve_path(value, root)
        for value in (args.touch_probe_dir or DEFAULT_TOUCH_PROBE_DIRS)
    ]
    try:
        files = build_files(results_dir, probe_dirs, paper_path, root)
    except RenderError as error:
        print("render_results: error: %s" % error, file=sys.stderr)
        return 2

    targets = {output_dir / path.name: text for path, text in files.items()}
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
