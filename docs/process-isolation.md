# Phase 1: process isolation

Binary: `ebi`. See also [scope.md](scope.md) and [wsl2.md](wsl2.md).

## What exists

`ebi run` creates one clone with `CLONE_NEWUSER | CLONE_NEWPID | CLONE_NEWUTS | CLONE_NEWNS` and re-execs itself (`/proc/self/exe init`) as PID 1 of the new PID namespace. Init sets the hostname, makes mounts private, mounts a fresh `/proc`, then starts the workload as its child and supervises it.

```
ebi run (host)  --clone+re-exec-->  ebi init (PID 1)  --fork/exec-->  workload
      |                                      |
      |<------ status pipe (fd 3) -----------|   one JSON line: running | {stage, errno, message}
      |------- lifeline pipe (fd 4) -------->|   EOF = parent died, init kills the workload
```

## Rootless behaviour

- Container uid/gid 0 map to the invoking user, single-ID mapping, `setgroups` denied. No setuid helpers or `/etc/subuid` needed.
- `ebi run` refuses euid 0 unless `--allow-root` is given. With `--allow-root` the mapping is 0 to 0, which gives no rootless benefit.
- If user namespaces are unavailable, `ebi` exits 125 with the cause and a fix. It never retries without `CLONE_NEWUSER`.

## Feature detection (`ebi doctor` and the `run` preflight)

Every feature is probed by attempting the real operation in a throwaway child (`ebi probe MODE`, internal) created with the real clone flags, never inferred from the environment's name. Each result is `supported`, `unsupported` or `unknown`, always with a reason; unsupported results carry a remediation. Nothing is skipped silently.

| Feature | Probe | Needed by |
|---|---|---|
| user_namespace | clone with single-ID mapping | `run` (required) |
| pid / uts / mount namespace | clone inside a user namespace, perform the namespace-specific operation | `run` (required) |
| procfs_mount | fresh `/proc` in user + PID namespace | `run` (required) |
| overlayfs | real overlay mount in a user namespace, on the data directory's filesystem | Phase 2 (report only) |
| cgroup_v2 | `statfs` magic of `/sys/fs/cgroup`; names a hybrid hierarchy | Phase 3 (report only) |
| cgroup_v2_delegation | create and remove a child cgroup, check cpu, memory and pids controllers | Phase 3 (report only) |
| network_namespace | clone inside a user namespace | Phase 4 (report only) |
| veth_host_link | create and delete a veth pair and a bridge in the host network namespace (needs CAP_NET_ADMIN) | Phase 4 `--network bridge` |
| seccomp | `prctl(PR_GET_SECCOMP)`; filter mode not probed | later (report only) |

If user_namespace fails, dependent probes are reported `unknown` ("not evaluated: user_namespace is unsupported"). `ebi doctor` exits 1 if a feature `run` requires is missing; `--json` prints the full report. The overlay probe creates and removes a temporary directory under `--data-dir` (default `$XDG_DATA_HOME/ebi` or `~/.local/share/ebi`).

## Lifecycle and signals

- Init is a supervisor, not an `exec`, because PID 1 ignores signals without handlers and must reap orphans. It reaps with `wait4(-1)`.
- Parent forwards SIGINT, SIGTERM and SIGHUP to init, which forwards them to the workload.
- First SIGTERM starts a 10 s grace timer, then SIGKILL to init. A second SIGTERM kills immediately. Killing init makes the kernel kill every process in the PID namespace.
- When the workload exits, init exits and the kernel removes remaining processes and the private `/proc` mount. There is no host-side state to clean up in Phase 1.
- If the parent dies (even by SIGKILL), the lifeline pipe reaches EOF and init kills the workload.

## Exit codes

Workload exit code, or 128+n if killed by signal.
Runtime failures: 125 (setup or usage), 126 (cannot invoke), 127 (not found). A workload that itself exits 125-127 is told apart by the absence of an error message from init.

## Linux requirements

- Kernel with `CONFIG_USER_NS`, `CONFIG_PID_NS`, `CONFIG_UTS_NS` and unprivileged user namespaces enabled.
- Ubuntu 23.10+ restricts unprivileged user namespaces via AppArmor; the binary may need an AppArmor profile or `kernel.apparmor_restrict_unprivileged_userns=0`.
- Running inside another container usually fails at the `/proc` mount.
- WSL2: see [wsl2.md](wsl2.md). Not tested on WSL2 yet.

## Limitations (not yet implemented)

- **No filesystem isolation.** The workload sees the host filesystem. Private propagation only stops its mounts from leaking out.
- No capability dropping, `no_new_privs` or seccomp. The workload has a full capability set inside its user namespace.
- No terminal handling: no pty, and Ctrl+C is delivered by the TTY to the whole foreground process group, so SIGINT can reach the workload twice (once from the TTY, once forwarded).
- Single-ID UID/GID mapping: no `chown` or user switching inside the container.
- No resource limits, networking, state, logs or API.
- Not security-tested. Do not treat this as production-grade isolation.

## Tested here

Unit and process-isolation tests run on Linux 6.18 (Ubuntu 24.04) with a root test runner that executes the binary as uid 1000. Not tested: WSL2, native non-VM Linux, kernels with the AppArmor userns restriction, a real TTY, the cgroup v2 delegation probe against a real delegated hierarchy (only against a hybrid-mode cgroup2 mount), the OverlayFS probe on 9p/drvfs.
