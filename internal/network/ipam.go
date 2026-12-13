//go:build linux

package network

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
)

// WithLock runs f while holding the machine-wide network lock for a data
// directory. It serialises bridge creation, address allocation and bridge
// removal between concurrent `ebi run` processes.
func WithLock(dataDir string, f func() error) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(dataDir, "network.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	defer syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
	return f()
}

// Allocate picks the lowest free host address in the subnet (skipping the
// gateway and every address of a live container) and records it in
// ctrDir/ip. Stale containers are pruned before a run starts, so their
// addresses are free. The caller must hold WithLock.
func Allocate(dataDir, ctrDir string, subnet *net.IPNet, gw net.IP, live func(ctrDir string) bool) (net.IP, error) {
	used := map[string]bool{gw.String(): true}
	dirs, _ := filepath.Glob(filepath.Join(dataDir, "containers", "*", "ip"))
	for _, p := range dirs {
		if live != nil && !live(filepath.Dir(p)) && filepath.Dir(p) != ctrDir {
			continue // a stopped container keeps its directory but not its address
		}
		if b, err := os.ReadFile(p); err == nil {
			used[strings.TrimSpace(string(b))] = true
		}
	}
	base := binary.BigEndian.Uint32(subnet.IP.To4())
	ones, bits := subnet.Mask.Size()
	size := uint32(1) << uint(bits-ones)
	for i := uint32(2); i < size-1; i++ {
		var ip4 [4]byte
		binary.BigEndian.PutUint32(ip4[:], base+i)
		ip := net.IP(ip4[:])
		if used[ip.String()] {
			continue
		}
		if err := os.WriteFile(filepath.Join(ctrDir, "ip"), []byte(ip.String()+"\n"), 0o600); err != nil {
			return nil, err
		}
		return ip, nil
	}
	return nil, errors.New("no free addresses left in " + subnet.String())
}

// Describe is used in messages.
func Describe(ip net.IP, subnet *net.IPNet, gw net.IP) string {
	ones, _ := subnet.Mask.Size()
	return fmt.Sprintf("%s/%d via %s", ip, ones, gw)
}
