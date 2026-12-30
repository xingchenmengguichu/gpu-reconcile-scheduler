#!/usr/bin/env python3
"""Validate a packaged active-loop kind e2e scenario manifest.

The manifest is written by test/e2e/active-loop/run.sh. This validator enforces
the strict scenario set, zero failed and zero pending scenarios, minimum check
counts per scenario, the synthetic functional boundary, and recorded commit,
run, and image digest metadata. It only uses the Python standard library.
"""

import argparse
import datetime
import json
import pathlib
import re
import sys
import tempfile

SCHEMA = "active-loop-e2e-scenarios/v1"
EXPECTED_SCHEMA = "active-loop-e2e-expected-scenarios/v1"
DIGEST_RE = re.compile(r"^sha256:[0-9a-f]{64}$")
REQUIRED_IMAGES = (
    "extender_admission",
    "lease_controller_observer",
    "lease_gate_controller",
    "collector",
    "kube_scheduler",
    "kind_node",
    "workload",
)


def load_json(path):
    return json.loads(pathlib.Path(path).read_text(encoding="utf-8"))


def validate_manifest(manifest, expected, expected_commit=None,
                      expected_workflow=None, expected_run_id=None,
                      expected_run_attempt=None):
    errors = []
    if manifest.get("schema") != SCHEMA:
        errors.append(f"schema is {manifest.get('schema')!r}, want {SCHEMA!r}")
    if expected.get("schema") != EXPECTED_SCHEMA:
        errors.append(f"expected schema is {expected.get('schema')!r}, want {EXPECTED_SCHEMA!r}")
    if manifest.get("evidence_class") != "synthetic_functional":
        errors.append(f"evidence_class is {manifest.get('evidence_class')!r}, want 'synthetic_functional'")
    if manifest.get("claim_grade") is not False:
        errors.append(f"claim_grade is {manifest.get('claim_grade')!r}, want false")
    if manifest.get("status") != "passed":
        errors.append(f"status is {manifest.get('status')!r}, want 'passed'")

    commit = manifest.get("commit")
    if not isinstance(commit, str) or not commit or commit == "unknown":
        errors.append(f"commit is missing or unknown: {commit!r}")
    if expected_commit is not None and commit != expected_commit:
        errors.append(f"commit {commit!r} does not match expected {expected_commit!r}")
    for field, value in (
        ("workflow", manifest.get("workflow")),
        ("run_id", manifest.get("run_id")),
        ("run_attempt", manifest.get("run_attempt")),
        ("generated_at", manifest.get("generated_at")),
    ):
        if not isinstance(value, str) or not value.strip():
            errors.append(f"{field} metadata is missing")
    if expected_workflow is not None and manifest.get("workflow") != expected_workflow:
        errors.append(
            f"workflow {manifest.get('workflow')!r} does not match expected {expected_workflow!r}"
        )
    if expected_run_id is not None and str(manifest.get("run_id")) != str(expected_run_id):
        errors.append(f"run_id {manifest.get('run_id')!r} does not match expected {expected_run_id!r}")
    if expected_run_attempt is not None and str(manifest.get("run_attempt")) != str(expected_run_attempt):
        errors.append(
            f"run_attempt {manifest.get('run_attempt')!r} does not match expected {expected_run_attempt!r}"
        )
    try:
        generated = datetime.datetime.strptime(manifest.get("generated_at", ""), "%Y-%m-%dT%H:%M:%SZ")
        if generated.year < 2020:
            errors.append("generated_at is implausible")
    except ValueError:
        errors.append(f"generated_at is not UTC RFC3339 seconds: {manifest.get('generated_at')!r}")
    if not isinstance(manifest.get("cluster"), str) or not manifest.get("cluster"):
        errors.append("cluster is missing")
    if not isinstance(manifest.get("namespace"), str) or not manifest.get("namespace"):
        errors.append("namespace is missing")

    expected_scenarios = expected.get("scenarios")
    if not isinstance(expected_scenarios, list) or not expected_scenarios:
        errors.append("expected scenarios list is empty")
        expected_scenarios = []
    expected_names = []
    minimums = {}
    for item in expected_scenarios:
        name = item.get("name")
        minimum = item.get("minimum_checks")
        if not isinstance(name, str) or not name:
            errors.append(f"expected scenario has invalid name: {item!r}")
            continue
        if name in minimums:
            errors.append(f"expected scenario {name!r} is duplicated")
            continue
        if not isinstance(minimum, int) or minimum < 2:
            errors.append(f"expected scenario {name!r} has invalid minimum_checks: {minimum!r}")
            continue
        expected_names.append(name)
        minimums[name] = minimum

    scenarios = manifest.get("scenarios")
    if not isinstance(scenarios, list):
        errors.append("scenarios is not a list")
        scenarios = []
    actual_names = []
    actual_by_name = {}
    for item in scenarios:
        name = item.get("name")
        if not isinstance(name, str) or not name:
            errors.append(f"scenario entry has invalid name: {item!r}")
            continue
        if name in actual_by_name:
            errors.append(f"scenario {name!r} is recorded more than once")
            continue
        actual_names.append(name)
        actual_by_name[name] = item
        status = item.get("status")
        if status != "passed":
            errors.append(f"scenario {name!r} status is {status!r}, want 'passed'")
        passed = item.get("checks_passed")
        total = item.get("checks_total")
        if not isinstance(passed, int) or not isinstance(total, int):
            errors.append(f"scenario {name!r} has non-integer check counts")
            continue
        if total < passed or passed < 0:
            errors.append(f"scenario {name!r} has invalid check counts passed={passed} total={total}")
        if passed != total:
            errors.append(f"scenario {name!r} has failed checks passed={passed} total={total}")
        minimum = minimums.get(name)
        if minimum is not None and (total or 0) < minimum:
            errors.append(
                f"scenario {name!r} has {total} check(s), minimum is {minimum}"
            )
        if "minimum_checks" in item and item.get("minimum_checks") != minimum:
            errors.append(
                f"scenario {name!r} recorded minimum_checks={item.get('minimum_checks')!r}, want {minimum!r}"
            )

    if actual_names != expected_names:
        missing = [name for name in expected_names if name not in actual_by_name]
        unexpected = [name for name in actual_names if name not in minimums]
        if missing:
            errors.append(f"missing expected scenario(s): {missing}")
        if unexpected:
            errors.append(f"unexpected scenario(s): {unexpected}")
        if not missing and not unexpected:
            errors.append("scenario order differs from the expected scenario contract")
    if manifest.get("expected_scenarios") != expected_names:
        errors.append("manifest expected_scenarios does not match the expected scenario contract")
    if manifest.get("scenario_set_complete") is not True:
        errors.append("scenario_set_complete is not true")

    counts = manifest.get("counts")
    if not isinstance(counts, dict):
        errors.append("counts object is missing")
        counts = {}
    expected_counts = {
        "scenarios_total": len(expected_names),
        "scenarios_expected": len(expected_names),
        "scenarios_passed": len(expected_names),
        "scenarios_failed": 0,
        "scenarios_pending_dependency": 0,
        "scenarios_missing": 0,
        "scenarios_unexpected": 0,
    }
    for key, want in expected_counts.items():
        got = counts.get(key)
        if got != want:
            errors.append(f"counts.{key} is {got!r}, want {want!r}")
    total_checks = counts.get("checks_total")
    passed_checks = counts.get("checks_passed")
    failed_checks = counts.get("checks_failed")
    if not isinstance(total_checks, int) or not isinstance(passed_checks, int) or not isinstance(failed_checks, int):
        errors.append("counts check totals are not integers")
    else:
        if failed_checks != 0:
            errors.append(f"counts.checks_failed is {failed_checks}, want 0")
        if passed_checks != total_checks:
            errors.append(f"counts.checks_passed {passed_checks} != checks_total {total_checks}")
        if total_checks < sum(minimums.values()):
            errors.append(
                f"counts.checks_total {total_checks} is below the sum of minimum checks {sum(minimums.values())}"
            )
    pending = manifest.get("pending_dependencies")
    if pending not in ([], None):
        errors.append(f"pending_dependencies must be empty, got {pending!r}")

    images = manifest.get("images")
    if not isinstance(images, dict):
        errors.append("images metadata is missing")
        images = {}
    for name in REQUIRED_IMAGES:
        item = images.get(name)
        if not isinstance(item, dict):
            errors.append(f"images.{name} is missing")
            continue
        reference = item.get("reference")
        digest = item.get("digest")
        if not isinstance(reference, str) or not reference:
            errors.append(f"images.{name}.reference is missing")
        if not isinstance(digest, str) or not DIGEST_RE.match(digest):
            errors.append(f"images.{name}.digest is not a sha256 digest: {digest!r}")
    return errors


def build_valid_fixture(root):
    expected = {
        "schema": EXPECTED_SCHEMA,
        "scenarios": [
            {"name": "first", "minimum_checks": 2},
            {"name": "second", "minimum_checks": 2},
        ],
    }
    manifest = {
        "schema": SCHEMA,
        "generated_at": "2026-12-30T00:00:00Z",
        "status": "passed",
        "evidence_class": "synthetic_functional",
        "claim_grade": False,
        "commit": "0123456789abcdef0123456789abcdef01234567",
        "workflow": "local",
        "run_id": "local",
        "run_attempt": "local",
        "cluster": "kind-test",
        "namespace": "active-loop",
        "expected_scenarios": ["first", "second"],
        "scenario_set_complete": True,
        "pending_dependencies": [],
        "counts": {
            "scenarios_total": 2,
            "scenarios_expected": 2,
            "scenarios_passed": 2,
            "scenarios_failed": 0,
            "scenarios_pending_dependency": 0,
            "scenarios_missing": 0,
            "scenarios_unexpected": 0,
            "checks_total": 4,
            "checks_passed": 4,
            "checks_failed": 0,
        },
        "scenarios": [
            {"name": "first", "status": "passed", "checks_passed": 2, "checks_total": 2, "minimum_checks": 2},
            {"name": "second", "status": "passed", "checks_passed": 2, "checks_total": 2, "minimum_checks": 2},
        ],
        "images": {
            name: {"reference": f"example/{name}:test", "digest": "sha256:" + "a" * 64}
            for name in REQUIRED_IMAGES
        },
    }
    expected_path = root / "expected.json"
    manifest_path = root / "manifest.json"
    expected_path.write_text(json.dumps(expected), encoding="utf-8")
    manifest_path.write_text(json.dumps(manifest), encoding="utf-8")
    return manifest_path, expected_path


def self_test():
    with tempfile.TemporaryDirectory(prefix="active-loop-manifest-") as directory:
        root = pathlib.Path(directory)
        manifest_path, expected_path = build_valid_fixture(root)
        manifest = load_json(manifest_path)
        expected = load_json(expected_path)
        errors = validate_manifest(manifest, expected)
        if errors:
            raise SystemExit(f"self-test valid fixture rejected: {errors}")

        cases = [
            ("claim_grade boundary", lambda m: m.__setitem__("claim_grade", True)),
            ("pending scenario", lambda m: m["counts"].__setitem__("scenarios_pending_dependency", 1)),
            ("failed count", lambda m: m["counts"].__setitem__("scenarios_failed", 1)),
            ("missing scenario", lambda m: m["scenarios"].pop()),
            ("extra scenario", lambda m: m["scenarios"].append({
                "name": "extra", "status": "passed", "checks_passed": 2, "checks_total": 2,
                "minimum_checks": 2,
            })),
            ("minimum checks", lambda m: m["scenarios"][0].__setitem__("checks_total", 1)),
            ("checks mismatch", lambda m: m["scenarios"][0].__setitem__("checks_passed", 1)),
            ("bad digest", lambda m: m["images"]["collector"].__setitem__("digest", "sha256:bad")),
            ("missing commit", lambda m: m.__setitem__("commit", "")),
            ("wrong status", lambda m: m.__setitem__("status", "failed")),
        ]
        for label, mutate in cases:
            candidate = json.loads(json.dumps(manifest))
            mutate(candidate)
            if not validate_manifest(candidate, expected):
                raise SystemExit(f"self-test mutation was accepted: {label}")
    print("verify_manifest: self-test passed")


def main(argv):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--manifest", help="scenario manifest JSON path")
    parser.add_argument(
        "--expected",
        default="test/e2e/active-loop/expected-scenarios.json",
        help="expected scenarios JSON path",
    )
    parser.add_argument("--commit", default=None, help="expected commit SHA")
    parser.add_argument("--workflow", default=None, help="expected workflow name")
    parser.add_argument("--run-id", default=None, help="expected run id")
    parser.add_argument("--run-attempt", default=None, help="expected run attempt")
    parser.add_argument("--self-test", action="store_true", help="run validator self-test and exit")
    args = parser.parse_args(argv)
    if args.self_test:
        self_test()
        return 0
    if not args.manifest:
        parser.error("--manifest is required unless --self-test is used")
    manifest = load_json(args.manifest)
    expected = load_json(args.expected)
    errors = validate_manifest(
        manifest,
        expected,
        expected_commit=args.commit,
        expected_workflow=args.workflow,
        expected_run_id=args.run_id,
        expected_run_attempt=args.run_attempt,
    )
    if errors:
        for error in errors:
            print(f"verify_manifest: {error}", file=sys.stderr)
        return 1
    counts = manifest["counts"]
    print(
        "verify_manifest: passed "
        f"{counts['scenarios_passed']}/{counts['scenarios_expected']} scenarios, "
        f"{counts['checks_passed']}/{counts['checks_total']} checks, "
        f"claim_grade=false"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
