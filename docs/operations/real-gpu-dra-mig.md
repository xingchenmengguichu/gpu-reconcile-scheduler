# Real-GPU DRA and MIG conformance protocol (owner-gated)

> **Historical record (2026-12-28):** current scope is defined by
> [Project scope](../scope.md). This page retains the earlier G-05
> preparation as history; it is not a current requirement.
>
> Status: preparation only ｜ last updated: 2026-12-15.
>
> This page prepared G-05. It is not a real-GPU run or a MIG validation claim.
> The DRA driver fixture uses synthetic devices; real GPU backend identity and
> enforcement remain a prerequisite, not an existing feature.

## Question

When the DRA driver is pointed at real GPUs, does the scheduler-to-driver-to-
kubelet-to-CDI path allocate the intended device and keep claims consistent
across a driver restart, on a single node and a two-node setup, including MIG
instances?

## Preconditions (owner approval required)

1. Owner approves the cluster, GPU model/driver/container-toolkit versions,
   namespace, and time window.
2. A real device backend maps GPU UUID/PCI/MIG IDs to the DRA pool's device
   IDs. The shipped driver backend is synthetic; if the backend change is not
   implemented, the run stops at a recorded limitation rather than claiming
   device enforcement.
3. Kubernetes and DRA feature gates match the pinned driver API; the driver and
   kind fixtures target Kubernetes 1.35 (`resource.k8s.io/v1`, GA DRA defaults),
   so record any version deviation.
4. Every image and chart is pinned by digest; do not install a registry image
   without owner approval. Record driver, kubelet, container runtime, and CDI
   versions.
5. No production cluster; no write to the cluster without this approval.

## Test matrix

| Case | Topology | What to verify |
|---|---|---|
| Single GPU allocation | One node, one real GPU pool | One claim allocates the intended device; CDI injects the chosen device; pod sees only it |
| Two-node pools | Two nodes, one driver replica and one node-named pool each | Pools do not collide; claim resolves its node's device; restart keeps the claim |
| MIG isolation | One GPU with two MIG instances | Each instance maps to a distinct device ID; claiming one does not expose the other; capability attributes match |
| Driver restart | Same node after claim allocation | Prepared claim journal replays; CDI spec is rewritten; pool generation stays consistent |
| Device set change | Replace/recreate device set | Pool generation advances; old-generation claim fails closed; new allocation uses the new generation |
| Failure injection | Missing device / CDI write failure / state-file corruption | Prepare fails closed with no partial claim; corrupt state does not silently rewrite |

## Procedure (owner approved)

1. Record cluster/node/GPU/driver/MIG configuration and image digests in a
   run manifest (same manifest discipline as the upstream protocol).
2. Deploy the driver from the pinned manifest; collect ResourceSlice JSON.
3. Apply one workload at a time from a fixed manifest; record claim/allocation
   JSON, pod events, and device visibility output from inside the container.
4. Restart the driver pod; record whether the claim stays bound, CDI files are
   rewritten, and the generation is unchanged.
5. Tear down only the resources created for the run; preserve raw logs and
   manifests in the run bundle.

## Stop conditions

Stop and report rather than improvising if a step would:

- touch a production cluster or a non-approved namespace;
- install an unpinned image, change a node driver/runtime, or expose a secret;
- claim device enforcement from a synthetic backend or from public docs; or
- continue past a failed claim/restart without preserving the failure output.

## Acceptance and boundary

G-05 closes only after an owner-approved real-GPU run records the hardware,
driver, pinned images, raw logs, and all matrix cases (including MIG
isolation). This page prepares the protocol; it does not make the synthetic
driver real, validate MIG, or claim production enforcement.
