# Resource management with cgroups v2

```
ebi run --cpus 0.5 --memory 128m --pids-limit 64 [--stats] -- COMMAND
```

- **Limits.** `cpu.max` (period 100 ms), `memory.max` (plus `memory.swap.max=0` and `memory.oom.group=1`, with a printed warning if the kernel lacks them), `pids.max`. A limit is never dropped silently: a missing controller stops the run with the reason.
- **Placement.** The container is started directly inside its cgroup with `CLONE_INTO_CGROUP` (no race, kernel 5.7+). The cgroup `ebi-<id>` is created below the caller's own cgroup.
- **Delegation.** Rootless limits need a delegated cgroup. If the controllers exist but are not enabled for child cgroups, EBI moves itself into a leaf cgroup and enables them; the kernel only allows that when no other process shares the cgroup. Otherwise the error says how to fix it (`systemd-run --user --scope -p Delegate=yes ...`, systemd on WSL2, or `--allow-root`).
- **Statistics.** `--stats` prints one JSON line at exit: memory current and peak, OOM kills, CPU usage, user, system and throttled time, throttled periods, pids. Files the kernel does not provide are listed under `unavailable`. An OOM kill is reported separately.
- **Cleanup.** `cgroup.kill`, then `rmdir` with retries; empty `ebi-*` cgroups of killed runs are swept by the next run.
