//go:build linux

// Package cgroups implements per-container resource limits and statistics on
// the cgroup v2 unified hierarchy.
package cgroups

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
)

const (
	cpuPeriodUsec = 100000
	// MinMemory is the smallest memory limit accepted (the kernel rounds to pages).
	MinMemory = 1 << 20
	minCPUs   = 0.01
)

// Limits are per-container resource limits. A zero value means unlimited.
type Limits struct {
	CPUs        float64
	MemoryBytes int64
	Pids        int64
	// Accounting requests the cpu, memory and pids controllers even when no
	// limit is set, so statistics are available.
	Accounting bool
}

// Any reports whether at least one limit is set.
func (l Limits) Any() bool { return l.CPUs > 0 || l.MemoryBytes > 0 || l.Pids > 0 }

// NeedsCgroup reports whether a cgroup is required (limits or statistics).
func (l Limits) NeedsCgroup() bool { return l.Any() || l.Accounting }

// needed lists the cgroup controllers the limits require.
func (l Limits) needed() []string {
	var n []string
	if l.CPUs > 0 || l.Accounting {
		n = append(n, "cpu")
	}
	if l.MemoryBytes > 0 || l.Accounting {
		n = append(n, "memory")
	}
	if l.Pids > 0 || l.Accounting {
		n = append(n, "pids")
	}
	return n
}

// Validate rejects nonsensical values.
func (l Limits) Validate() error {
	if math.IsNaN(l.CPUs) || math.IsInf(l.CPUs, 0) || l.CPUs < 0 {
		return errors.New("--cpus must be a positive number")
	}
	if l.CPUs > 0 && l.CPUs < minCPUs {
		return fmt.Errorf("--cpus must be at least %v", minCPUs)
	}
	if l.MemoryBytes < 0 || (l.MemoryBytes > 0 && l.MemoryBytes < MinMemory) {
		return fmt.Errorf("--memory must be at least %d bytes (1m)", MinMemory)
	}
	if l.Pids < 0 {
		return errors.New("--pids-limit must be positive")
	}
	return nil
}

// ParseMemory parses "512k", "128m", "1g" (binary multiples, optional trailing
// "b") or a plain byte count.
func ParseMemory(s string) (int64, error) {
	t := strings.ToLower(strings.TrimSpace(s))
	t = strings.TrimSuffix(t, "b")
	mult := int64(1)
	if t != "" {
		switch t[len(t)-1] {
		case 'k':
			mult, t = 1<<10, t[:len(t)-1]
		case 'm':
			mult, t = 1<<20, t[:len(t)-1]
		case 'g':
			mult, t = 1<<30, t[:len(t)-1]
		}
	}
	n, err := strconv.ParseInt(t, 10, 64)
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("invalid memory size %q (examples: 512k, 128m, 1g)", s)
	}
	if n > math.MaxInt64/mult {
		return 0, fmt.Errorf("memory size %q is too large", s)
	}
	return n * mult, nil
}
