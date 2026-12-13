//go:build linux

package network

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// Default bridge network.
const (
	BridgeName    = "ebi0"
	DefaultSubnet = "10.88.0.0/16"
	ContainerIf   = "eth0"
)

// Subnet returns the default bridge subnet and its gateway (the bridge address).
func Subnet() (*net.IPNet, net.IP) {
	ip, n, _ := net.ParseCIDR(DefaultSubnet)
	gw := ip.To4()
	gw = net.IPv4(gw[0], gw[1], gw[2], 1)
	return n, gw
}

// EnsureBridge creates the bridge with the gateway address and brings it up.
// It is idempotent and safe against concurrent creators.
func EnsureBridge(name string, gw net.IP, prefix int) error {
	if err := linkAddBridge(name); err != nil && !errors.Is(err, syscall.EEXIST) {
		return fmt.Errorf("create bridge %s: %w", name, err)
	}
	idx, err := ifindex(name)
	if err != nil {
		return err
	}
	if err := addrAdd(idx, gw, prefix); err != nil && !errors.Is(err, syscall.EEXIST) {
		return fmt.Errorf("address bridge %s: %w", name, err)
	}
	return linkSetUp(idx)
}

// AttachVeth creates a veth pair whose peer is created directly inside the
// network namespace of process peerPID (named peerName there), attaches the
// host end to the bridge and brings it up. On failure nothing is left behind.
func AttachVeth(bridge, hostName, peerName string, peerPID int) error {
	if err := linkAddVeth(hostName, peerName, peerPID); err != nil {
		return fmt.Errorf("create veth pair: %w", err)
	}
	fail := func(err error) error { DeleteLink(hostName); return err }
	hostIdx, err := ifindex(hostName)
	if err != nil {
		return fail(err)
	}
	brIdx, err := ifindex(bridge)
	if err != nil {
		return fail(err)
	}
	if err := linkSetMaster(hostIdx, brIdx); err != nil {
		return fail(fmt.Errorf("attach %s to %s: %w", hostName, bridge, err))
	}
	if err := linkSetUp(hostIdx); err != nil {
		return fail(err)
	}
	return nil
}

// HostVethName returns the host-side interface name for a container id.
func HostVethName(id string) string {
	n := "ebv" + id
	if len(n) > ifaceNameSize {
		n = n[:ifaceNameSize]
	}
	return n
}

// DeleteLink removes an interface; a missing one is not an error.
func DeleteLink(name string) error {
	idx, err := ifindex(name)
	if err != nil {
		return nil
	}
	return linkDel(idx)
}

// RemoveBridgeIfEmpty deletes the bridge once no container is attached. A
// container's veth disappears asynchronously after its namespace is destroyed,
// so it waits briefly. A bridge that still has ports is left alone.
func RemoveBridgeIfEmpty(name string, wait time.Duration) {
	deadline := time.Now().Add(wait)
	for {
		ports, err := os.ReadDir(filepath.Join("/sys/class/net", name, "brif"))
		if err != nil {
			return // already gone
		}
		if len(ports) == 0 {
			DeleteLink(name)
			return
		}
		if time.Now().After(deadline) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Probe creates and deletes a veth pair and a bridge in the current network
// namespace to learn whether this process may do so. It is used by `ebi doctor`.
func Probe() error {
	pid := os.Getpid() % 100000
	a, b, br := fmt.Sprintf("ebiprb%d", pid), fmt.Sprintf("ebiprc%d", pid), fmt.Sprintf("ebiprbr%d", pid)
	var problems []string
	if err := linkAddVeth(a, b, os.Getpid()); err != nil {
		problems = append(problems, "veth: "+err.Error())
	} else {
		DeleteLink(a)
	}
	if err := linkAddBridge(br); err != nil {
		problems = append(problems, "bridge: "+err.Error())
	} else {
		DeleteLink(br)
	}
	if len(problems) > 0 {
		return &ProbeError{Problems: problems, Err: firstErrno(problems, a, br)}
	}
	return nil
}

// ProbeError carries the probe failures and the errno of the first one.
type ProbeError struct {
	Problems []string
	Err      error
}

func (e *ProbeError) Error() string { return strings.Join(e.Problems, "; ") }
func (e *ProbeError) Unwrap() error { return e.Err }

func firstErrno(problems []string, _ ...string) error {
	for _, e := range []syscall.Errno{syscall.EPERM, syscall.EOPNOTSUPP, syscall.EACCES} {
		for _, p := range problems {
			if strings.Contains(p, e.Error()) {
				return e
			}
		}
	}
	return nil
}
