# Desktop to runtime request path

```mermaid
sequenceDiagram
    participant R as Renderer (React)
    participant M as Electron main (Windows)
    participant W as wsl.exe --exec
    participant B as ebi bridge (WSL)
    participant A as ebi api (WSL, on demand)
    participant X as ebi monitor (one per container)
    R->>M: IPC via preload allowlist
    M->>M: validate arguments
    M->>W: JSON line on stdin
    W->>B: stdio
    B->>A: Unix socket (dir 0700, socket 0600, SO_PEERCRED)
    A->>A: strict decode and validation
    A->>X: start (detached), stop (SIGTERM), read state, logs, cgroup
    A-->>M: JSON line (same path back)
    M-->>R: result or {code, message}
```
