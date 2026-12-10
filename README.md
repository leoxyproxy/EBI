<div align="center">

<img  src="./docs/_static/ebi-logo.png" width="250"  alt="EBI logo"  style="border-radius: 20%;"/>

  <p><strong>EBI is a lightweight, development-focused container runtime.</strong></p>

  <p>EBI runs containers natively on Linux and through WSL2 on Windows. It focuses on simplicity, efficient resource usage, and a smooth developer experience.</p>

  <p>
    <a href="https://github.com/LX-2v/Leoxy/releases"><img src="https://img.shields.io/badge/release-v1.16.0-blue" alt="Release v1.16.0" /></a>
    <a href="./LICENSE"><img src="https://img.shields.io/badge/License-Apache--2.0-blue.svg" alt="License Apache 2.0" /></a>
    <a href="https://github.com/LX-2v/Leoxy/actions/workflows/ci.yml"><img src="https://github.com/LX-2v/Leoxy/actions/workflows/ci.yml/badge.svg" alt="CI status" /></a>
    <a href="https://go.dev/dl/"><img src="https://img.shields.io/badge/Go-1.27.4-00ADD8?logo=go" alt="Go version 1.27.4" /></a>
    <a href="https://hub.docker.com/r/mohamed0699/leoxy"><img src="https://img.shields.io/docker/pulls/mohamed0699/leoxy" alt="Docker pulls" /></a>
  </p>

  <p>
    <a href="#quick-start">Quick Start</a> ·
    <a href="docs/configuration.md">Configuration</a> ·
    <a href="docs/leoxy.md">Documentation</a> ·
    <a href="security.md">Security</a>
  </p>
</div>

## CLI

```bash
ebi run [--hostname NAME] [--allow-root] [--] COMMAND [ARGS...]
ebi doctor [--json] [--data-dir DIR]
```

- `run` executes a command inside new user, PID, UTS, and mount namespaces.
- `doctor` checks available kernel capabilities and reports each feature as supported, unsupported, or unknown, including the reason.

## Platform Support

| Platform | Execution |
|---|---|
| Linux | Native Linux execution |
| Windows | Linux container execution through WSL2 |

## Build and Test

```bash
make build   # bin/ebi
make test    # go vet + unit + process-isolation tests
```

**Requirements:**
- Go 1.22+
- Linux with the required kernel capabilities.
- Windows with WSL2 and a supported Linux distribution.

## Documentation

- [docs/scope.md](docs/scope.md) — Product scope and requirements.
- [docs/wsl2.md](docs/wsl2.md) — WSL2 environment and Windows integration design.
