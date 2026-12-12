# Phase 5: management API

- **Processes.** Every running container has its own detached monitor (`ebi monitor`) that holds the container's lock, runs it, and records `state.json` and the log. The API server (`ebi api`) is stateless: it can exit or restart and containers keep running (tested). A server is started on demand by `ebi bridge` / `ebi call` and exits after 10 idle minutes, so there is no permanent background service.
- **Protocol.** Newline-delimited JSON over a Unix socket. The server sends `{"hello":"ebi-api","protocol":1,...}` first. Requests `{"id","method","params"}`, responses `{"id","result"}` or `{"id","error":{"code","message"}}`. Requests are answered concurrently and matched by id. Parameters are decoded strictly: unknown fields and trailing data are errors. Limits: 1 MiB per request, 16 requests in flight per connection, 32 connections, 2 minutes per request.
- **Security.** Socket directory 0700 owned by the user (tightened if loose), socket 0600, `SO_PEERCRED` uid check on every connection (a root peer is refused too), a live server is never replaced, a non-socket file is never overwritten. The server refuses to run as root without `--allow-root`.
- **Methods.** `runtime.info`, `runtime.features` (the `ebi doctor` report), `containers.list | create | start | stop | delete | inspect | logs | stats`.
- **Containers.** API-created containers always run on an isolated rootfs (never the host filesystem). Names `[A-Za-z0-9][A-Za-z0-9_.-]{0,62}`; references are id, unique id prefix or name. The writable layer persists across restarts until the container is deleted. State is trusted only while the monitor's lock is held; otherwise a dead monitor is reported as `exited` with an error.
- **Start and stop.** `start` waits until the workload runs and returns the setup error if it could not (for example a missing kernel feature), with no exit code. `stop` sends SIGTERM, then a second SIGTERM after `timeout_seconds`, then SIGKILL to the monitor (whose lifeline kills the container).
- **Logs.** One JSON line per output line (`time`, `stream`, `message`), stdout and stderr tagged, capped at 32 MiB with a marker. `containers.logs` takes `{id, tail}` or `{id, offset}` and returns `next_offset`, so a client follows the log without losing or repeating lines.
- **Stats.** Live cgroup statistics when the container runs in a cgroup; otherwise `available:false` with the reason. After exit the final values are returned.
- **CLI.** `ebi api`, `ebi bridge`, and `ebi call METHOD [JSON]` (for example `ebi call containers.list`).

## Verification status

| Area | Verified (Linux 6.18 VM, not WSL2, not Windows) | Not verified |
|---|---|---|
| API | Protocol, permissions, peer-credential refusal, strict decoding, oversize and malformed input, concurrency, idle exit, shutdown with open clients (a real bug found by the desktop end-to-end test), start failure reporting, restart persistence, escalating stop, live log following, 5 concurrent starts, bridge over real stdio. Unit tests also pass under `-race`. | Many thousands of containers; very large logs beyond the cap behaviour test. |
