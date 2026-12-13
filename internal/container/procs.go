//go:build linux

package container

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
)

// Descendants lists the process rooted at pid and all its descendants, as
// seen from the host. Processes may exit while scanning; those are skipped.
func Descendants(root int) []Process {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return []Process{}
	}
	all := map[int]Process{}
	children := map[int][]int{}
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		b, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
		if err != nil {
			continue
		}
		s := string(b)
		i, j := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
		if i < 0 || j < i || j+2 >= len(s) {
			continue
		}
		f := strings.Fields(s[j+2:])
		if len(f) < 2 {
			continue
		}
		ppid, _ := strconv.Atoi(f[1])
		cmd := s[i+1 : j]
		if cl, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid)); err == nil && len(cl) > 0 {
			cmd = strings.TrimSpace(strings.ReplaceAll(strings.TrimRight(string(cl), "\x00"), "\x00", " "))
			if len(cmd) > 200 {
				cmd = cmd[:200] + "..."
			}
		}
		all[pid] = Process{PID: pid, PPID: ppid, State: f[0], Command: cmd}
		children[ppid] = append(children[ppid], pid)
	}
	out := []Process{}
	var walk func(pid int)
	walk = func(pid int) {
		if p, ok := all[pid]; ok {
			out = append(out, p)
		}
		kids := children[pid]
		sort.Ints(kids)
		for _, k := range kids {
			walk(k)
		}
	}
	walk(root)
	return out
}
