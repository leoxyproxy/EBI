//go:build linux

package cgroups

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// rmdir removes a cgroup directory. cgroupfs allows rmdir despite its virtual
// files; tests replace it to cope with a fake tree of ordinary files.
var rmdir = os.Remove

const cgroup2Magic = 0x63677270

const (
	cgPrefix         = "ebi-"
	supervisorPrefix = "ebi-supervisor-"
	delegationHint   = "rootless limits need a delegated cgroup: run under a systemd user session with " +
		"Delegate=yes (for example `systemd-run --user --scope -p Delegate=yes ebi run ...`; on WSL2 enable systemd with " +
		"[boot] systemd=true in /etc/wsl.conf), or run as root with --allow-root"
)

// Options configures where cgroups are created. Zero values use the system.
type Options struct {
	// Root is the cgroup2 mount point (default /sys/fs/cgroup).
	Root string
	// SelfFile is /proc/self/cgroup (default).
	SelfFile string
	// Parent overrides the base cgroup directory (default: the caller's own).
	Parent string
	// IsLive reports whether a container id is still running; used to sweep
	// leftovers of killed runs.
	IsLive func(id string) bool

	mkdir func(string) error // test seam; default os.Mkdir
}

func (o Options) root() string {
	if o.Root == "" {
		return "/sys/fs/cgroup"
	}
	return o.Root
}

func (o Options) mk(p string) error {
	if o.mkdir != nil {
		return o.mkdir(p)
	}
	return os.Mkdir(p, 0o755)
}

// Cgroup is one container's cgroup.
type Cgroup struct {
	Dir      string
	Warnings []string // limits that could only be partially applied
	file     *os.File
}

// File is an open descriptor on the cgroup directory, for CLONE_INTO_CGROUP.
func (c *Cgroup) File() *os.File { return c.file }

// SelfDir returns the caller's own cgroup directory from /proc/self/cgroup.
func SelfDir(root, selfFile string) (string, error) {
	raw, err := os.ReadFile(selfFile)
	if err != nil {
		return "", err
	}
	rel, ok := parseSelf(string(raw))
	if !ok {
		return "", errors.New("no cgroup v2 entry in " + selfFile)
	}
	return filepath.Join(root, rel), nil
}

func parseSelf(data string) (string, bool) {
	for _, line := range strings.Split(data, "\n") {
		if strings.HasPrefix(line, "0::") {
			return strings.TrimPrefix(line, "0::"), true
		}
	}
	return "", false
}

// Create makes the cgroup "ebi-<id>" below the base cgroup and applies the
// limits. It never silently drops a limit: a missing controller is an error.
// If the needed controllers exist but are not enabled for child cgroups, it
// moves the caller into a leaf cgroup and enables them, which the kernel only
// allows when no other process shares the base cgroup.
func Create(o Options, id string, l Limits) (*Cgroup, error) {
	if err := l.Validate(); err != nil {
		return nil, err
	}
	base := o.Parent
	if base == "" {
		self := o.SelfFile
		if self == "" {
			self = "/proc/self/cgroup"
		}
		d, err := SelfDir(o.root(), self)
		if err != nil {
			return nil, fmt.Errorf("find own cgroup: %w", err)
		}
		base = d
	}
	if o.mkdir == nil { // production: the base must really be a cgroup2 directory
		var st syscall.Statfs_t
		if err := syscall.Statfs(base, &st); err != nil {
			return nil, fmt.Errorf("stat %s: %w", base, err)
		}
		if int64(st.Type) != cgroup2Magic {
			return nil, fmt.Errorf("%s is not on a cgroup2 filesystem (hybrid or v1 hierarchy)", base)
		}
	}
	sweep(base, o.IsLive)

	dir := filepath.Join(base, cgPrefix+id)
	need := l.needed()
	if err := o.mk(dir); err != nil {
		return nil, fmt.Errorf("create cgroup %s: %w (%s)", dir, err, delegationHint)
	}
	missing := missingControllers(dir, need)
	if len(missing) > 0 {
		rmdir(dir)
		if err := enableControllers(o, base, missing); err != nil {
			return nil, err
		}
		if err := o.mk(dir); err != nil {
			return nil, fmt.Errorf("create cgroup %s: %w", dir, err)
		}
		if still := missingControllers(dir, need); len(still) > 0 {
			rmdir(dir)
			return nil, fmt.Errorf("controllers %s were enabled in %s but are still missing in the child cgroup", strings.Join(still, ", "), base)
		}
	}
	c := &Cgroup{Dir: dir}
	if err := c.configure(l); err != nil {
		rmdir(dir)
		return nil, err
	}
	f, err := os.Open(dir)
	if err != nil {
		rmdir(dir)
		return nil, err
	}
	c.file = f
	return c, nil
}

func missingControllers(dir string, need []string) []string {
	data, _ := os.ReadFile(filepath.Join(dir, "cgroup.controllers"))
	have := map[string]bool{}
	for _, c := range strings.Fields(string(data)) {
		have[c] = true
	}
	var m []string
	for _, n := range need {
		if !have[n] {
			m = append(m, n)
		}
	}
	return m
}

// enableControllers enables controllers for children of base. The kernel's
// "no internal processes" rule forbids this while base holds processes, so the
// caller first moves itself into a leaf cgroup below base.
func enableControllers(o Options, base string, missing []string) error {
	avail, _ := os.ReadFile(filepath.Join(base, "cgroup.controllers"))
	have := map[string]bool{}
	for _, c := range strings.Fields(string(avail)) {
		have[c] = true
	}
	var add []string
	for _, m := range missing {
		if !have[m] {
			return fmt.Errorf("controller %q is not available in %s: it is not delegated to this user or is bound to a cgroup v1 hierarchy (%s)", m, base, delegationHint)
		}
		add = append(add, "+"+m)
	}
	pid := strconv.Itoa(os.Getpid())
	leaf := filepath.Join(base, supervisorPrefix+pid)
	if err := o.mk(leaf); err != nil {
		return fmt.Errorf("create supervisor cgroup %s: %w (%s)", leaf, err, delegationHint)
	}
	if err := writeFile(filepath.Join(leaf, "cgroup.procs"), pid); err != nil {
		rmdir(leaf)
		return fmt.Errorf("move into supervisor cgroup: %w (%s)", err, delegationHint)
	}
	if err := writeFile(filepath.Join(base, "cgroup.subtree_control"), strings.Join(add, " ")); err != nil {
		writeFile(filepath.Join(base, "cgroup.procs"), pid) // move back
		rmdir(leaf)
		return fmt.Errorf("enable controllers %s in %s: %w; the kernel only allows this when no other process is in that cgroup (%s)",
			strings.Join(missing, ", "), base, err, delegationHint)
	}
	return nil
}

// configure writes the limit files. cpu.max, memory.max and pids.max must
// exist (their controllers were verified); the optional hardening files only
// add a warning when absent.
func (c *Cgroup) configure(l Limits) error {
	set := func(file, val string) error {
		if err := writeFile(filepath.Join(c.Dir, file), val); err != nil {
			return fmt.Errorf("set %s=%s: %w", file, val, err)
		}
		return nil
	}
	if l.CPUs > 0 {
		quota := int64(l.CPUs * cpuPeriodUsec)
		if quota < 1000 {
			quota = 1000 // kernel minimum
		}
		if err := set("cpu.max", fmt.Sprintf("%d %d", quota, cpuPeriodUsec)); err != nil {
			return err
		}
	}
	if l.MemoryBytes > 0 {
		if err := set("memory.max", strconv.FormatInt(l.MemoryBytes, 10)); err != nil {
			return err
		}
		if err := set("memory.swap.max", "0"); err != nil {
			c.Warnings = append(c.Warnings, "swap is not limited: "+err.Error())
		}
		if err := set("memory.oom.group", "1"); err != nil {
			c.Warnings = append(c.Warnings, "OOM kills are not group-wide: "+err.Error())
		}
	}
	if l.Pids > 0 {
		if err := set("pids.max", strconv.FormatInt(l.Pids, 10)); err != nil {
			return err
		}
	}
	return nil
}

// Remove kills anything left in the cgroup and deletes it.
func (c *Cgroup) Remove() error {
	writeFile(filepath.Join(c.Dir, "cgroup.kill"), "1") // kernel 5.14+; ignored if absent
	if c.file != nil {
		c.file.Close()
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		err := rmdir(c.Dir)
		if err == nil || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if !errors.Is(err, syscall.EBUSY) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// sweep removes empty cgroups left by runs that were killed.
func sweep(base string, isLive func(string) bool) {
	entries, err := os.ReadDir(base)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.IsDir() || !strings.HasPrefix(name, cgPrefix) {
			continue
		}
		procs, err := os.ReadFile(filepath.Join(base, name, "cgroup.procs"))
		if err != nil || len(strings.TrimSpace(string(procs))) > 0 {
			continue
		}
		if !strings.HasPrefix(name, supervisorPrefix) && isLive != nil && isLive(strings.TrimPrefix(name, cgPrefix)) {
			continue
		}
		rmdir(filepath.Join(base, name))
	}
}

func writeFile(path, val string) error {
	f, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		return err
	}
	_, werr := f.WriteString(val)
	cerr := f.Close()
	if werr != nil {
		return werr
	}
	return cerr
}
