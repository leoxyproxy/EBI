//go:build linux

package cgroups

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func TestParseMemory(t *testing.T) {
	ok := map[string]int64{"1048576": 1 << 20, "512k": 512 << 10, "128m": 128 << 20, "128MB": 128 << 20, "1g": 1 << 30, " 2G ": 2 << 30}
	for in, want := range ok {
		if got, err := ParseMemory(in); err != nil || got != want {
			t.Errorf("ParseMemory(%q) = %d, %v; want %d", in, got, err, want)
		}
	}
	for _, in := range []string{"", "0", "-1m", "abc", "1.5g", "m", "9999999999999g"} {
		if _, err := ParseMemory(in); err == nil {
			t.Errorf("ParseMemory(%q) must fail", in)
		}
	}
}

func TestValidate(t *testing.T) {
	good := []Limits{{}, {CPUs: 0.5}, {MemoryBytes: MinMemory}, {Pids: 1}, {CPUs: 4, MemoryBytes: 1 << 30, Pids: 100}}
	bad := []Limits{{CPUs: -1}, {CPUs: 0.001}, {MemoryBytes: 1024}, {MemoryBytes: -5}, {Pids: -1}}
	for _, l := range good {
		if err := l.Validate(); err != nil {
			t.Errorf("%+v: %v", l, err)
		}
	}
	for _, l := range bad {
		if err := l.Validate(); err == nil {
			t.Errorf("%+v must be rejected", l)
		}
	}
	if (Limits{}).NeedsCgroup() || !(Limits{Accounting: true}).NeedsCgroup() || (Limits{Accounting: true}).Any() {
		t.Error("NeedsCgroup/Any semantics")
	}
	if n := (Limits{Accounting: true}).needed(); len(n) != 3 {
		t.Errorf("accounting needs all three controllers, got %v", n)
	}
}

func TestParseSelf(t *testing.T) {
	if p, ok := parseSelf("12:memory:/x\n0::/user.slice/a.scope\n"); !ok || p != "/user.slice/a.scope" {
		t.Fatalf("%q %v", p, ok)
	}
	if _, ok := parseSelf("12:memory:/x\n"); ok {
		t.Fatal("v1-only must have no v2 entry")
	}
}

func read(t *testing.T, p string) string {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(b))
}

// fakeKernel returns a mkdir seam that behaves like cgroupfs: a new cgroup
// gets cgroup.* files, and its cgroup.controllers is whatever the parent has
// enabled in cgroup.subtree_control.
func fakeKernel(t *testing.T) func(string) error {
	old := rmdir
	rmdir = os.RemoveAll
	t.Cleanup(func() { rmdir = old })
	return func(p string) error {
		if err := os.Mkdir(p, 0o755); err != nil {
			return err
		}
		enabled := ""
		if b, err := os.ReadFile(filepath.Join(filepath.Dir(p), "cgroup.subtree_control")); err == nil {
			for _, f := range strings.Fields(string(b)) {
				enabled += strings.TrimPrefix(f, "+") + " "
			}
		}
		os.WriteFile(filepath.Join(p, "cgroup.controllers"), []byte(enabled), 0o644)
		for _, f := range []string{"cgroup.procs", "cpu.max", "memory.max", "memory.swap.max", "memory.oom.group", "pids.max"} {
			os.WriteFile(filepath.Join(p, f), nil, 0o644)
		}
		return nil
	}
}

func fakeBase(t *testing.T, available, enabled string) string {
	base := t.TempDir()
	os.WriteFile(filepath.Join(base, "cgroup.controllers"), []byte(available), 0o644)
	os.WriteFile(filepath.Join(base, "cgroup.subtree_control"), []byte(enabled), 0o644)
	os.WriteFile(filepath.Join(base, "cgroup.procs"), nil, 0o644)
	return base
}

func TestCreateAppliesLimits(t *testing.T) {
	base := fakeBase(t, "cpu memory pids", "+cpu +memory +pids")
	cg, err := Create(Options{Parent: base, mkdir: fakeKernel(t)}, "c1", Limits{CPUs: 0.5, MemoryBytes: 64 << 20, Pids: 20})
	if err != nil {
		t.Fatal(err)
	}
	defer cg.File().Close()
	if got := read(t, filepath.Join(cg.Dir, "cpu.max")); got != "50000 100000" {
		t.Errorf("cpu.max = %q", got)
	}
	if got := read(t, filepath.Join(cg.Dir, "memory.max")); got != strconv.Itoa(64<<20) {
		t.Errorf("memory.max = %q", got)
	}
	if got := read(t, filepath.Join(cg.Dir, "memory.swap.max")); got != "0" {
		t.Errorf("memory.swap.max = %q", got)
	}
	if got := read(t, filepath.Join(cg.Dir, "memory.oom.group")); got != "1" {
		t.Errorf("memory.oom.group = %q", got)
	}
	if got := read(t, filepath.Join(cg.Dir, "pids.max")); got != "20" {
		t.Errorf("pids.max = %q", got)
	}
	if len(cg.Warnings) != 0 {
		t.Errorf("unexpected warnings %v", cg.Warnings)
	}
}

func TestCreateMinimumCPUQuota(t *testing.T) {
	base := fakeBase(t, "cpu", "+cpu")
	cg, err := Create(Options{Parent: base, mkdir: fakeKernel(t)}, "c2", Limits{CPUs: 0.01})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(cg.Dir, "cpu.max")); got != "1000 100000" {
		t.Errorf("cpu.max = %q", got)
	}
}

func TestCreateWarnsWhenOptionalFilesMissing(t *testing.T) {
	base := fakeBase(t, "memory", "+memory")
	mk := func(p string) error {
		if err := fakeKernel(t)(p); err != nil {
			return err
		}
		os.Remove(filepath.Join(p, "memory.swap.max"))
		os.Remove(filepath.Join(p, "memory.oom.group"))
		return nil
	}
	cg, err := Create(Options{Parent: base, mkdir: mk}, "c3", Limits{MemoryBytes: 8 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if len(cg.Warnings) != 2 {
		t.Fatalf("want 2 warnings (swap, oom group), got %v", cg.Warnings)
	}
}

// Controllers delegated but not enabled for children: Create moves the caller
// into a leaf cgroup and enables them.
func TestCreateEnablesControllers(t *testing.T) {
	base := fakeBase(t, "cpu memory pids", "")
	cg, err := Create(Options{Parent: base, mkdir: fakeKernel(t)}, "c4", Limits{MemoryBytes: 8 << 20})
	if err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(base, "cgroup.subtree_control")); got != "+memory" {
		t.Errorf("subtree_control = %q", got)
	}
	leaf := filepath.Join(base, supervisorPrefix+strconv.Itoa(os.Getpid()))
	if got := read(t, filepath.Join(leaf, "cgroup.procs")); got != strconv.Itoa(os.Getpid()) {
		t.Errorf("supervisor leaf procs = %q", got)
	}
	if got := read(t, filepath.Join(cg.Dir, "memory.max")); got != strconv.Itoa(8<<20) {
		t.Errorf("memory.max = %q", got)
	}
}

// A limit is never dropped silently: a controller the parent does not offer
// is an error that explains how to get one.
func TestCreateFailsWhenControllerNotDelegated(t *testing.T) {
	base := fakeBase(t, "cpu", "")
	_, err := Create(Options{Parent: base, mkdir: fakeKernel(t)}, "c5", Limits{MemoryBytes: 8 << 20})
	if err == nil || !strings.Contains(err.Error(), `"memory"`) || !strings.Contains(err.Error(), "Delegate=yes") {
		t.Fatalf("want an explanatory error about memory, got %v", err)
	}
	if entries, _ := os.ReadDir(base); len(entries) != 0 {
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), cgPrefix) {
				t.Errorf("failed Create left %s behind", e.Name())
			}
		}
	}
}

func TestSweepRemovesOnlyDeadEmptyCgroups(t *testing.T) {
	old := rmdir
	rmdir = os.RemoveAll
	t.Cleanup(func() { rmdir = old })
	base := t.TempDir()
	mk := func(name, procs string) {
		os.Mkdir(filepath.Join(base, name), 0o755)
		os.WriteFile(filepath.Join(base, name, "cgroup.procs"), []byte(procs), 0o644)
	}
	mk("ebi-dead", "")
	mk("ebi-live", "")
	mk("ebi-busy", "123\n")
	mk("ebi-supervisor-1", "")
	mk("other", "")
	sweep(base, func(id string) bool { return id == "live" })
	exists := func(n string) bool { _, err := os.Stat(filepath.Join(base, n)); return err == nil }
	if exists("ebi-dead") || exists("ebi-supervisor-1") {
		t.Error("dead empty cgroups must be removed")
	}
	if !exists("ebi-live") || !exists("ebi-busy") || !exists("other") {
		t.Error("live, busy and foreign cgroups must survive")
	}
}

func TestReadStats(t *testing.T) {
	d := t.TempDir()
	w := func(n, c string) { os.WriteFile(filepath.Join(d, n), []byte(c), 0o644) }
	w("memory.current", "4096\n")
	w("memory.peak", "8192\n")
	w("memory.events", "low 0\nhigh 0\nmax 3\noom 1\noom_kill 1\n")
	w("cpu.stat", "usage_usec 1500\nuser_usec 1000\nsystem_usec 500\nnr_periods 10\nnr_throttled 2\nthrottled_usec 900\n")
	w("pids.current", "7\n")
	s := ReadStats(d)
	want := Stats{MemoryCurrentBytes: 4096, MemoryPeakBytes: 8192, OOMKills: 1, CPUUsageUsec: 1500, CPUUserUsec: 1000,
		CPUSystemUsec: 500, CPUThrottledUsec: 900, CPUThrottledPeriods: 2, PidsCurrent: 7}
	if s.Unavailable != nil {
		t.Fatalf("unexpected unavailable: %v", s.Unavailable)
	}
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("got %+v\nwant %+v", s, want)
	}
}

func TestReadStatsReportsMissingFiles(t *testing.T) {
	s := ReadStats(t.TempDir())
	if len(s.Unavailable) != 5 {
		t.Fatalf("every missing file must be listed, got %v", s.Unavailable)
	}
}

// Exercises the real kernel: create a cgroup on a cgroup2 mount, start a
// process inside it with CLONE_INTO_CGROUP and remove the cgroup afterwards.
func TestRealCgroupPlacement(t *testing.T) {
	parent := ""
	for _, c := range []string{"/sys/fs/cgroup", "/sys/fs/cgroup/unified"} {
		var st syscall.Statfs_t
		if syscall.Statfs(c, &st) == nil && int64(st.Type) == 0x63677270 {
			parent = c
			break
		}
	}
	if parent == "" || os.Geteuid() != 0 {
		t.Skip("needs root and a cgroup2 mount")
	}
	cg, err := Create(Options{Parent: parent}, "placement-test", Limits{})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sleep", "5")
	cmd.SysProcAttr = &syscall.SysProcAttr{UseCgroupFD: true, CgroupFD: int(cg.File().Fd())}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	got := read(t, "/proc/"+strconv.Itoa(cmd.Process.Pid)+"/cgroup")
	cmd.Process.Kill()
	cmd.Wait()
	if !strings.Contains(got, "ebi-placement-test") {
		t.Fatalf("process not placed in the cgroup: %q", got)
	}
	if err := cg.Remove(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(cg.Dir); !os.IsNotExist(err) {
		t.Fatal("cgroup must be removed")
	}
}
