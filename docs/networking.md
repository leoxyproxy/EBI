# Phase 4: networking

```
ebi run --network host|none|bridge [-p [hostip:]hostport:containerport]
```

| Mode | Privileges | What it gives |
|---|---|---|
| `host` (default) | none | Shares the host network namespace. |
| `none` | none | New network namespace, only `lo` (brought up). Optional isolation. |
| `bridge` | root (`--allow-root`) | New namespace, veth pair to bridge `ebi0` (10.88.0.0/16, gateway 10.88.0.1), address, default route. Containers reach each other and the gateway. |

- **Why bridge needs root.** Creating a veth pair that reaches the host needs `CAP_NET_ADMIN` in the host network namespace, which an unprivileged user cannot have. `ebi doctor` probes this for real (`veth_host_link`); a rootless `--network bridge` fails with that report and the `--allow-root` remedy.
- **Netlink.** A small hand-written rtnetlink client (no dependencies) creates the bridge and veth pair, with the peer created directly inside the container's namespace as `eth0`, and sets addresses and routes.
- **Addresses.** Lowest free address in the subnet, recorded in the container directory under a machine-wide lock; freed when the directory goes. The bridge is removed after the last container exits.
- **Port forwarding.** Userspace and unprivileged. The host listens (default `127.0.0.1`); for each connection the container's init opens the socket inside its own network namespace and passes it back over `SCM_RIGHTS`. No iptables, works in `none` and `bridge` mode. TCP only; UDP is rejected explicitly.
- **Not provided.** Internet access from containers (needs NAT or a helper such as slirp4netns or pasta), DNS, UDP forwarding, IPv6, user-defined networks.
