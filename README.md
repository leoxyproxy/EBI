<div align="center">

<img  src="./docs/_static/ebi-logo.png" width="250"  alt="EBI logo"  style="border-radius: 20%;"/>

  <p><strong>EBI is a lightweight, development-focused container runtime.</strong></p>

  <p>EBI runs containers natively on Linux and through WSL2 on Windows. It focuses on simplicity, efficient resource usage, and a smooth developer experience.</p>

  <p>
    <a href="#quick-start">Quick Start</a> ·
    <a href="docs/configuration.md">Configuration</a> ·
    <a href="docs/README.md">Documentation</a> ·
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
| Windows | Run EBI inside WSL2; the native Windows build reports that Linux is required |
| macOS | Native CLI build and unsupported-platform smoke test; container execution is not supported |

On Windows and macOS, the Linux runtime packages and their tests are excluded from native builds. Run the runtime and its full test suite on Linux or inside WSL2.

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
