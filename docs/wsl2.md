# WSL2 development environment

WSL2 with Ubuntu is the primary development and test environment. Native Linux compatibility is a later requirement.

## Rules

- The Go runtime is built, run and tested inside WSL2, never on Windows.
- The repository, runtime data and image store live on the WSL ext4 filesystem, not `/mnt/c` (9p/drvfs: slow, wrong xattr and ownership semantics for OverlayFS).
- No dependency on Docker Desktop, Docker Engine or containerd.
- Nothing is assumed about the WSL2 kernel. `ebi doctor` attempts each operation (user, PID, UTS, mount and network namespaces, `/proc` mount, OverlayFS, cgroups v2 and delegation, seccomp) and reports supported, unsupported or unknown with the reason and a fix. `ebi run` refuses to start when a required feature is missing.
- `ebi doctor --json` is the data source for the Runtime Status section of EBI Desktop's Settings.

## Known WSL2 caveats (to verify on your build)

- cgroup v2: reported by community sources as hybrid (v1 and v2) by default. The fix is `kernelCommandLine = cgroup_no_v1=all` under `[wsl2]` in `.wslconfig`, then `wsl --shutdown`. Rootless limits also need a delegated cgroup subtree, which normally means systemd (`[boot] systemd=true` in `/etc/wsl.conf`).
- Rootless networking to the host (Phase 4) needs a helper or privileges; `ebi doctor` reports it as unknown until then.

## Windows to WSL2 connection (design for Phase 5/6, not implemented)

EBI Desktop's Electron main process (never the renderer) starts `wsl.exe -d <distro> --exec ebi bridge`. The bridge relays stdio to the runtime's Unix socket inside WSL (directory 0700, socket 0600, `SO_PEERCRED` uid check). There is no listening TCP port. Framing is JSON-RPC with a magic-string and protocol-version handshake, so noise before the handshake is tolerated. The renderer reaches the runtime only through a preload allowlist, with schema validation on both sides. When Electron exits, the pipe closes and the bridge exits.
