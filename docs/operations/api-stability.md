# API stability policy

> Status: policy ｜ last updated: 2026-12-15.

This project is pre-1.0. The root `pkg/` packages are the public library
surface; `internal/` and `cmd/` are not. The nested plugin modules are separate
surfaces with their own dependency pins.

## Compatibility rules

1. **Go packages.** Within a minor release, an exported identifier in `pkg/`
   should remain source-compatible. Removing or renaming one requires a minor
   version bump and a changelog note; changing its semantics requires a test
   and a note even when the signature is unchanged.
2. **Wire formats.** The card API, the standard extender payloads, telemetry
   snapshots, and the lease journal carry a version or an explicit schema.
   Adding an optional field is compatible; changing a field's meaning is not.
3. **Configuration.** Unknown keys are rejected where the parser is strict. A
   removed key needs a compatibility note and one release of grace where
   feasible. `config_version` identifies the runtime config shape.
4. **Experiment CSV/JSON.** These are evidence artifacts, not stable APIs.
   A schema change requires a new experiment pre-registration; old data keeps
   its old parser and pinned test.
5. **Nested modules.** `plugins/kube-scheduler` follows the pinned Kubernetes
   framework version; `plugins/dra-driver` follows its pinned Kubernetes and
   kubelet APIs. A bump is a normal dependency change with tests.

## Deprecation

Deprecations are recorded in `CHANGELOG.md` with the replacement and the
earliest removal version. A deprecated item stays tested until removed. There
is no long-term support promise before 1.0; the current release is 0.0.x.

## What is not promised

- No API freeze before a 1.0 release.
- No support for undocumented behavior, internal packages, or experiment
  artifacts.
- No guarantee that an unversioned telemetry snapshot from an older release
  remains readable after a schema change; the journal has an explicit version
  and fails closed on an unknown version.
