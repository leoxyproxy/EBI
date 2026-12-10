# EBI (えび)

EBI is a lightweight, development-focused, rootless-first Linux container runtime written in Go, with **EBI Desktop** (Electron) planned for a later phase. Docker remains the solution for final production deployment; EBI does not implement the Docker Engine API or Docker Compose.

**Status: Phase 1 (process isolation) only.** No root filesystem, OCI image support, resource limits, networking, API or desktop app yet.

```
ebi run [--hostname NAME] [--allow-root] [--] COMMAND [ARGS...]
ebi doctor [--json] [--data-dir DIR]
```

- `run` executes COMMAND in new user, PID, UTS and mount namespaces as an unprivileged user.
- `doctor` probes which kernel features work in this environment and reports every one as supported, unsupported or unknown, with the reason.

## Build and test

```
make build   # bin/ebi
make test    # go vet + unit + process-isolation tests
```

Requires Go 1.22+ and Linux (WSL2 Ubuntu is the primary development environment). No third-party dependencies.

## Docs

- [docs/scope.md](docs/scope.md): product scope and how requirements change per phase
- [docs/phase1.md](docs/phase1.md): Phase 1 design, requirements, limitations
- [docs/wsl2.md](docs/wsl2.md): WSL2 development environment and the Windows connection design
"# EBI" 
