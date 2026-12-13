//go:build linux

package cgroups

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Stats are resource statistics read from the container's cgroup.
type Stats struct {
	MemoryCurrentBytes  int64 `json:"memory_current_bytes"`
	MemoryPeakBytes     int64 `json:"memory_peak_bytes"`
	OOMKills            int64 `json:"oom_kills"`
	CPUUsageUsec        int64 `json:"cpu_usage_usec"`
	CPUUserUsec         int64 `json:"cpu_user_usec"`
	CPUSystemUsec       int64 `json:"cpu_system_usec"`
	CPUThrottledUsec    int64 `json:"cpu_throttled_usec"`
	CPUThrottledPeriods int64 `json:"cpu_throttled_periods"`
	PidsCurrent         int64 `json:"pids_current"`
	// Unavailable lists statistics files the kernel did not provide (a
	// disabled controller or an older kernel). Their fields are zero.
	Unavailable []string `json:"unavailable,omitempty"`
}

// Stats reads the current statistics.
func (c *Cgroup) Stats() Stats { return ReadStats(c.Dir) }

// ReadStats reads statistics from a cgroup directory.
func ReadStats(dir string) Stats {
	var s Stats
	miss := func(f string) { s.Unavailable = append(s.Unavailable, f) }

	if v, ok := readInt(filepath.Join(dir, "memory.current")); ok {
		s.MemoryCurrentBytes = v
	} else {
		miss("memory.current")
	}
	if v, ok := readInt(filepath.Join(dir, "memory.peak")); ok {
		s.MemoryPeakBytes = v
	} else {
		miss("memory.peak")
	}
	if kv, ok := readKV(filepath.Join(dir, "memory.events")); ok {
		s.OOMKills = kv["oom_kill"]
	} else {
		miss("memory.events")
	}
	if kv, ok := readKV(filepath.Join(dir, "cpu.stat")); ok {
		s.CPUUsageUsec = kv["usage_usec"]
		s.CPUUserUsec = kv["user_usec"]
		s.CPUSystemUsec = kv["system_usec"]
		s.CPUThrottledUsec = kv["throttled_usec"]
		s.CPUThrottledPeriods = kv["nr_throttled"]
	} else {
		miss("cpu.stat")
	}
	if v, ok := readInt(filepath.Join(dir, "pids.current")); ok {
		s.PidsCurrent = v
	} else {
		miss("pids.current")
	}
	return s
}

func readInt(path string) (int64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, false
	}
	v, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
	return v, err == nil
}

func readKV(path string) (map[string]int64, bool) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	m := map[string]int64{}
	for _, line := range strings.Split(string(b), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 {
			if v, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				m[f[0]] = v
			}
		}
	}
	return m, true
}
