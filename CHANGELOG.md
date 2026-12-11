# Changelog

All notable changes to this project are documented here. The format follows
[Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and the project uses
[Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [0.0.2](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/compare/v0.0.1...v0.0.2) (2026-12-11)


### Bug Fixes

* **release:** commit the release-please manifest ([6818c1a](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/commit/6818c1af6799554723816223c5bf51a4573dd0cd))
* **release:** commit the release-please manifest ([028e6f1](https://github.com/xingchenmengguichu/gpu-reconcile-scheduler/commit/028e6f12b6cc8f84411021690d093aa4c4cbef0e))

## [0.0.1] - 2026-12-11

### Added

- Reference core with seven stage interfaces: directory, reconcile,
  feasibility, scoring, execute, lease, evaluate.
- Deterministic demos for reconciliation, interference placement, cumulative
  fairness, and the real single-GPU accounting anchor.
- HTTP extender with filter, prioritize, and preempt endpoints.
- kube-scheduler plugin scaffold, isolated behind a build tag.
- Evidence pages, skills, documentation site, and deployment skeletons.
