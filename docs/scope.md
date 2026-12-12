# Product scope and requirement adjustments

EBI is a lightweight, development-focused container runtime. Docker remains the solution for final production deployment. EBI does **not** implement the Docker Engine API or Docker Compose.

The seven development phases are unchanged. The table lists only requirements **added** to existing phases. The existing runtime and desktop capabilities are described in [process isolation](process-isolation.md), [filesystem isolation](filesystem-isolation.md), [resource management](cgroups-v2.md), [networking](networking.md), [management API](management-api.md) and [EBI Desktop](desktop.md); the additions for Phases 2, 5, 6 and 7 below are **not implemented yet**, in particular OCI image support.

| Phase | Added requirement |
|---|---|
| 1 Process isolation | Probe-based feature detection (`ebi doctor`); WSL2 awareness. **Done.** |
| 2 Filesystem isolation | Container root filesystems come from OCI images (details below), in addition to a local rootfs directory. **Only the rootfs directory and OverlayFS layering are done; OCI pull and storage are pending.** |
| 3 Resource management | Per-container runtime overhead (memory, CPU) is measured and kept as a design constraint. (Baseline below; Phase 2-4 code has not been re-measured.) |
| 5 Management API | Image operations: pull, list, inspect, remove. Containers reference an image by name or digest. **Not implemented (needs OCI support).** |
| 6 EBI Desktop | An Images view (list, pull with progress, remove) alongside the five listed screens. **Not implemented (needs OCI support).** |
| 7 Testing and docs | Benchmarks for 10, 50 and 100 concurrent containers (start latency, memory and CPU per container, teardown). Report what the environment does not permit instead of skipping it. |

## OCI image support (Phase 2)

- OCI Image Specification: manifests, image indexes (platform selection), configs, layers.
- Pull from OCI-compatible registries, including Docker Hub.
- Local content-addressed store for blobs and manifests; layers cached and reused across images.
- Verify the sha256 digest of every blob before use.
- Layers become read-only OverlayFS lower directories; each container gets a writable upper layer.
- Extraction must reject path traversal and unsafe entries.

## Risks to resolve at Phase 2 design (not decided)

1. **Rootless file ownership.** Image layers contain files owned by many uids. A single-ID user-namespace mapping cannot represent them. Options: subuid/subgid ranges through `newuidmap`/`newgidmap`, or flattening ownership. This affects the UID/GID design from Phase 1.
2. **Overlay in a user namespace.** Needs kernel 5.11+ and `userxattr`. `ebi doctor` already probes a real overlay mount. Whiteout and opaque-directory behaviour on the target kernel still has to be probed.
3. **Compression.** The Go standard library has gzip but not zstd. Decide between one dependency and reporting zstd layers as unsupported.
4. **Registry client.** Hand-written with `net/http` (token auth flow, Docker Hub rate limits) versus a dependency. The engineering rule is stdlib first.
5. **Per-container overhead.** See the baseline below; a design with fewer processes per container may be needed for the concurrency goal.
6. **WSL2.** Image and layer storage must live on the ext4 filesystem, never `/mnt/c`.

## Phase 1 concurrency baseline (informational, not the Phase 7 benchmark)

One run of `ebi run -- sleep` per container, started concurrently, on a single-core Linux VM (not WSL2, kernel 6.18, 4 GB RAM):

| Containers | All running after | Per container | Memory per container (PSS, ebi processes) | Teardown (SIGTERM to all) |
|---|---|---|---|---|
| 10 | 126 ms | 12.6 ms | 1.5 MB | 7 ms |
| 50 | 602 ms | 12.0 ms | 1.3 MB | 29 ms |
| 100 | 1087 ms | 10.9 ms | 1.3 MB | 80 ms |

- Each container currently costs two Go processes (`ebi run` and the `ebi-init` supervisor), about 0.7 MB and 0.6 MB.
- Idle CPU was not measurable; startup CPU per container was below the 10 ms clock-tick resolution.
- The sandbox has one core, so startup is serialized. Numbers on your WSL2 machine will differ.
- Memory excludes the workload itself (`sleep`).
