# Partition driver

Status: **prototype**. The partition driver publishes GPU slices as DRA
`ResourceSlice` objects and prepares devices through CDI. It is not a
production device plugin.

## Scope

- Publish one `ResourceSlice` per node with card and slice attributes.
- Prepare a claim by creating the device nodes and CDI spec.
- Do not schedule pods; the scheduler owns placement.

## Boundary

The current driver uses a fake backend. Real MIG, real device nodes, and a
real kubelet require a GPU node and owner approval. The driver is intentionally
outside the core module so the scheduler stays dependency-free.
