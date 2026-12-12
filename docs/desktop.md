# Phase 6: EBI Desktop

Screens: Dashboard, Containers (list, create, start, stop, delete, inspect), Container Details (configuration, state, processes, live resources, filesystem, network), Logs (live follow, filter, stream and tail selection, top/bottom), Settings (connection, defaults for new containers, theme, runtime status from `runtime.features`). Dark and light themes. All data comes from the Go runtime; an unreachable runtime shows an error, not sample data. Screenshots of the real app against real containers are in `docs/screenshots/`.

- **Architecture.** Electron only manages. It never runs containers. Main process: `electron/runtime-client.ts` (handshake, concurrent calls, timeouts, reconnect with backoff), `ipc.ts` (allowlisted handlers, validation, only the app's own page may call), `settings.ts`, `transport.ts`.
- **Connection.** `wsl.exe -d <distro> --exec <ebi> bridge` started by the main process only. `--exec` avoids the login shell so profile output cannot corrupt the stream; anything before the hello line is tolerated. Distribution names, paths and the data directory are validated against a strict pattern before they reach a command line. Nothing listens on the network. On non-Windows systems the binary is started directly (useful for development and future native Linux support).
- **Electron security.** `contextIsolation` on, `nodeIntegration` off, renderer sandbox on, `webSecurity` on, no `<webview>`, no new windows, navigation limited to the app's own page, all permission requests denied, a CSP that forbids network access, `eval` and inline scripts. The preload exposes 16 named functions and no generic invoke or `ipcRenderer`; a test keeps its channel list identical to the main process's.
- **Live updates.** Polling: containers every 2 s, statistics every 2 s per running container (CPU percent from `usage_usec` deltas), logs every 0.8 s while running by byte offset.
- **Build and run.** `cd desktop && npm install && npm run build && npm start`. Settings default to distribution `Ubuntu` and `/usr/local/bin/ebi`; `wsl.exe --exec` does not read your shell profile, so use an absolute path.

## Deliberately not included

- **Images screen.** OCI image support does not exist yet (see `scope.md`); an Images page would be a placeholder.
- **Windows installer / code signing**, auto-update.
- **Push events.** Polling is used; a server-side event stream is a possible later change.
- **Desktop-wide default limits** are stored in the app and pre-fill the create form; the runtime has no global limits.

## Verification status

| Area | Verified (Linux 6.18 VM, not WSL2, not Windows) | Not verified |
|---|---|---|
| Desktop code | `tsc` strict on both projects, production build, 60 tests: runtime client against fake bridges (noise, wrong magic, wrong protocol, timeout, crash, reconnect, backoff, concurrency), IPC validation and allowlist, preload surface, transport and settings validation, security settings, renderer helpers and pages. Main-process code against the real `ebi bridge` and real containers. The real Electron 45.7.0 binary launched under Xvfb against real containers and captured all five pages. | **Windows and `wsl.exe`**, the UTF-16 distribution list from a real `wsl.exe`, and real mouse and keyboard use. Not tested: the packaged app, high-DPI scaling, window resizing below 900 px. |
| Runtime features | The dashboard correctly shows real "unsupported" results from this sandbox (cgroup v2, veth) with reasons. | CPU, memory and pids statistics and limits (no usable cgroup v2 here). |
