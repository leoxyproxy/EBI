# Verification status

Environment: Linux 6.18 VM, one core, not WSL2.

| Area | Verified here (Linux 6.18 VM, one core, not WSL2) | Not verified |
|---|---|---|
| Filesystem | Rootless runs on ext4 and tmpfs-backed data dirs with a busybox rootfs: overlay, pivot, isolation, cleanup, prune, 8 concurrent containers. | 9p/drvfs data dirs; kernels without unprivileged overlay mounts. |
| Resource limits | Limit validation, writing of every limit file against a fake cgroupfs, controller enabling logic, statistics parsing, real `CLONE_INTO_CGROUP` placement and cgroup removal on a real cgroup2 mount, loud failure when limits are unavailable. | **Enforcement of CPU, memory and pids limits and real statistics.** This kernel binds those controllers to cgroup v1, so the four enforcement tests skip. They need a cgroup v2 host. |
| Networking | Rootless `none` isolation, port forwarding, published-port errors; as root: bridge, veth, addresses, routes, container-to-container TCP, gateway ping, forwarding over the bridge, full cleanup. | WSL2; rootless bridge (impossible by design); NAT. |

Run `scripts/verify-wsl2.sh` on WSL2 to see the doctor report and which tests skip there.
