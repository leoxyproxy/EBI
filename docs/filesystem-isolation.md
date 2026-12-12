# Phase 2: filesystem isolation

```
ebi run --rootfs DIR [--data-dir DIR] [-e KEY=VAL] -- COMMAND
```

- **Layers.** `DIR` is the read-only lower layer. The writable layer lives in `<data>/containers/<id>/{upper,work}` and is merged by OverlayFS. The lower layer is never written (tested by comparing a snapshot of the tree).
- **Mounting.** Inside the container's mount namespace: overlay (with `userxattr`, retried without only on EINVAL), a tmpfs `/dev` with `null zero full random urandom` bind-mounted from the host, `/dev/shm`, `/proc`. Then `pivot_root(".", ".")` and a detach of the old root, so no path to the host filesystem remains. `/proc` is mounted before the pivot because the kernel only allows an unprivileged procfs mount while an existing fully visible procfs is in the namespace.
- **Unmounting.** Mounts live in the container's mount namespace and disappear with it; the old root is detached explicitly. Tests assert no mount below the data directory ever appears in the host's mount namespace.
- **Cleanup.** The container directory (including files whose directories the workload made unwritable) is removed when the run ends. Each run holds a `flock` on `<id>/lock`. A run killed with SIGKILL leaves its directory behind; the next run prunes directories whose lock is not held.
- **Unsafe host access.** `--rootfs` must be an existing directory, not `/`, not overlapping the data directory, and free of the characters overlayfs options cannot express (`, : \`). The workload gets a clean environment (`PATH HOME HOSTNAME TERM` plus `-e`), not the host's.
- **Required feature.** `overlayfs` (probed for real, on the data directory's filesystem).
