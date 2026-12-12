# Repository Guidelines

## Project Structure & Module Organization

EBI is a Go container runtime for Linux, including Linux environments under WSL2. The CLI entry point is `cmd/ebi`; runtime components live under `internal/` (namespaces, filesystem, networking, cgroups, process management, API, and container state). Go tests are colocated with packages, with broader integration tests in `tests/`. Product and phase documentation is in `docs/`; helper scripts are in `scripts/`. Keep platform-specific kernel operations in their owning internal packages.

## Build, Test, and Development Commands

- `go run ./cmd/ebi --help` runs the CLI from source on Linux or WSL2.
- `make build` builds `bin/ebi`.
- `make test` runs `go vet ./...` followed by uncached Go tests.
- `make vet` runs static analysis only.
- `make rootfs` creates the minimal BusyBox root filesystem; override its location with `ROOTFS=/path`.
- `make verify` runs the WSL2 verification script.

Container execution depends on Linux kernel features; use WSL2 for Windows development. `make clean` removes the generated `bin` directory.

## Coding Style & Naming Conventions

Format Go changes with `gofmt`. Follow standard Go naming: exported identifiers use `MixedCaps`, unexported identifiers use `mixedCaps`, and tests use `TestBehavior` names in `*_test.go` files. Keep packages focused on their runtime responsibility and return contextual errors at operation boundaries. Avoid adding dependencies when the standard library or an existing package is sufficient.

## Testing Guidelines

Use Go's standard `testing` package. Add focused unit or integration coverage alongside the affected package or in `tests/` for cross-package behavior. Run `make test` before submitting changes when the environment supports the required Linux/WSL2 features; otherwise run the narrowest applicable Go test or build and state the limitation.

## Commit & Pull Request Guidelines

Recent history uses short, imperative subjects with prefixes such as `feat:` (for example, `feat: implement feature probing and namespace management`). Use the matching `fix:`, `test:`, or `docs:` prefix where appropriate. A pull request should explain the behavior change and motivation, list verification commands and results, link related issues, and include screenshots for visible desktop or documentation changes.

## Security & Configuration

Preserve EBI's rootless-first behavior and validate user-controlled paths, arguments, and API inputs at their trust boundaries. Do not commit secrets, generated binaries, or local root filesystem contents. Document configuration changes and their security impact.

## Permissions

Global rule:

- Ask the user first before making any code change.
- Show the intended change for review when possible.
- Wait for the user to accept or reject the change before editing project code, never change code else take premition from me.
- Always keep the changes in the code to be as simple as possible, straight to the point, with no comments added

### Allow

- Read tracked project files needed for the task.
- Read source code under `src/`, configuration under `config/`, and docs such as `README.md`, `CLAUDE.md`, and this file.
- Create new source or documentation files when they are required for the requested change.
- Edit application code, route files, models, security, utilities, tests, and markdown documentation.
- Update `package.json` when the task explicitly requires script or dependency changes.
- Run safe repo-local commands such as `rg`, `ls`, `sed`, `git status`, `pnpm lint`, and `pnpm test`.

### Deny

- Do not read, print, or copy secrets from `.env`, `.env.dev`, or any credential file.
- Do not modify `.env`, `.env.dev`, or other secret-bearing files unless the user explicitly asks.
- Do not modify `node_modules/`, generated caches, or log files.
- Do not change `pnpm-lock.yaml` unless dependency work is part of the task.
- Do not delete files, rename major directories, or rewrite large parts of the codebase without explicit approval.
- Do not run destructive git or shell commands such as `git reset --hard`, `git checkout --`, or broad `rm` operations.
- Do not alter deployment/infrastructure files (`Dockerfile`, `docker-compose.yml`, `ecosystem.config.cjs`) unless the task explicitly requires it.

## Token Efficiency
- Read only files relevant to the current task.
- Avoid scanning the entire repository unless necessary.
- Avoid repeating information already established.
- Keep responses concise.
- Do not generate documentation unless requested.
- Do not perform unnecessary tool calls.
- Summarize important context when starting a new task.
