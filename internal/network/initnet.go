//go:build linux

package network

import (
	"fmt"
	"net"
)

// ConfigureLoopback brings up lo inside a new network namespace.
func ConfigureLoopback() error {
	idx, err := ifindex("lo")
	if err != nil {
		return fmt.Errorf("find lo: %w", err)
	}
	return linkSetUp(idx)
}

// ApplyNetConfig configures the container side of a bridge network: address,
// link up, default route via the bridge.
func ApplyNetConfig(cfg NetConfig) error {
	ip, gw := net.ParseIP(cfg.IP), net.ParseIP(cfg.Gateway)
	if ip == nil || gw == nil {
		return fmt.Errorf("invalid network configuration %+v", cfg)
	}
	idx, err := ifindex(cfg.Iface)
	if err != nil {
		return fmt.Errorf("find %s: %w", cfg.Iface, err)
	}
	if err := addrAdd(idx, ip, cfg.Prefix); err != nil {
		return fmt.Errorf("address %s: %w", cfg.Iface, err)
	}
	if err := linkSetUp(idx); err != nil {
		return fmt.Errorf("bring up %s: %w", cfg.Iface, err)
	}
	if err := routeAddDefault(gw, idx); err != nil {
		return fmt.Errorf("default route via %s: %w", cfg.Gateway, err)
	}
	return nil
}
