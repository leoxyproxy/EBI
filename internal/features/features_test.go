//go:build linux

package features

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestParseSelfCgroup(t *testing.T) {
	if p, ok := parseSelfCgroup("0::/user.slice/user-1000.slice/session-1.scope\n"); !ok || p != "/user.slice/user-1000.slice/session-1.scope" {
		t.Errorf("v2 line: %q %v", p, ok)
	}
	// Hybrid: v1 lines come first, the v2 entry is "0::".
	if p, ok := parseSelfCgroup("12:memory:/x\n1:name=systemd:/x\n0::/x\n"); !ok || p != "/x" {
		t.Errorf("hybrid: %q %v", p, ok)
	}
	if _, ok := parseSelfCgroup("12:memory:/x\n"); ok {
		t.Error("v1-only must report no v2 entry")
	}
}

func TestMissingControllers(t *testing.T) {
	if m := missingControllers("cpuset cpu io memory hugetlb pids\n"); len(m) != 0 {
		t.Errorf("unexpected missing: %v", m)
	}
	if m := missingControllers("memory pids\n"); len(m) != 1 || m[0] != "cpu" {
		t.Errorf("want [cpu], got %v", m)
	}
	if m := missingControllers(""); len(m) != 3 {
		t.Errorf("empty must miss all three, got %v", m)
	}
}

func TestFSTypeNameAndWSL(t *testing.T) {
	if fsTypeName(0xEF53) != "ext4" || fsTypeName(0x01021997) != "9p" {
		t.Error("known names")
	}
	if got := fsTypeName(0x1234); !strings.Contains(got, "0x1234") {
		t.Errorf("unknown type must show the magic, got %q", got)
	}
	if !isWSL("5.15.167.4-microsoft-standard-WSL2") || isWSL("6.8.0-45-generic") && os.Getenv("WSL_DISTRO_NAME") == "" {
		t.Error("WSL detection")
	}
}

func fakeStatfs(m map[string]int64) func(string) (int64, error) {
	return func(p string) (int64, error) {
		if v, ok := m[p]; ok {
			return v, nil
		}
		return 0, syscall.ENOENT
	}
}

func TestCgroupV2Classification(t *testing.T) {
	p := &Prober{CgroupRoot: "/cg", OSReleaseFile: "/nonexistent"}

	p.Statfs = fakeStatfs(map[string]int64{"/cg": cgroup2Magic})
	if r := p.cgroupV2(context.Background()); r.State != Supported {
		t.Errorf("cgroup2: %+v", r)
	}

	p.Statfs = fakeStatfs(map[string]int64{"/cg": 0x01021994})
	r := p.cgroupV2(context.Background())
	if r.State != Unsupported || !strings.Contains(r.Reason, "tmpfs") || r.Remediation == "" {
		t.Errorf("tmpfs root: %+v", r)
	}

	p.Statfs = fakeStatfs(map[string]int64{"/cg": 0x01021994, "/cg/unified": cgroup2Magic})
	if r := p.cgroupV2(context.Background()); !strings.Contains(r.Reason, "hybrid") {
		t.Errorf("hybrid must be named: %+v", r)
	}

	p.Statfs = fakeStatfs(nil)
	r = p.cgroupV2(context.Background())
	if r.State != Unsupported || r.Errno != int(syscall.ENOENT) {
		t.Errorf("missing mount: %+v", r)
	}
}

func TestCgroupDelegationNeedsV2(t *testing.T) {
	p := &Prober{CgroupRoot: "/cg", OSReleaseFile: "/nonexistent", Statfs: fakeStatfs(map[string]int64{"/cg": 0x01021994})}
	rep := p.Run(context.Background(), []string{CgroupV2, CgroupV2Delegation})
	d, _ := rep.Get(CgroupV2Delegation)
	if d.State != Unknown || !strings.Contains(d.Reason, "cgroup_v2") {
		t.Errorf("delegation must be unknown with a reason when v2 is missing: %+v", d)
	}
}

// Exercises the real mkdir/read/rmdir path against a cgroup2 hierarchy when the
// environment has one the test may write to (root, hybrid /unified mount).
func TestCgroupDelegationRealHierarchy(t *testing.T) {
	root := "/sys/fs/cgroup/unified"
	if os.Geteuid() != 0 {
		t.Skip("needs root to create cgroups")
	}
	if tp, err := realStatfs(root); err != nil || tp != cgroup2Magic {
		t.Skip("no writable cgroup2 hierarchy at " + root)
	}
	p := NewProber("")
	p.CgroupRoot = root
	r := p.cgroupDelegation(context.Background())
	if r.State == Unknown {
		t.Fatalf("must evaluate for real, got %+v", r)
	}
	if r.Reason == "" {
		t.Fatal("every result needs a reason")
	}
	entries, _ := os.ReadDir(root)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "ebi-probe-") {
			t.Fatalf("probe cgroup %s was not removed", e.Name())
		}
	}
}

func TestDataDirFSUsesNearestExistingParent(t *testing.T) {
	p := &Prober{DataDir: "/a/b/c", Statfs: fakeStatfs(map[string]int64{"/a": 0x01021997})}
	if got := p.dataDirFS(); got != "9p" {
		t.Errorf("got %q, want 9p from /a", got)
	}
}

// With an unusable binary every clone-based probe fails. The report must say
// so explicitly: required features unavailable, dependents unknown with a
// reason, nothing silently skipped.
func TestFailedUserNSIsReportedNotSkipped(t *testing.T) {
	p := NewProber(t.TempDir())
	p.SelfExe = "/nonexistent/ebi"
	rep := p.Run(context.Background(), All)

	if len(rep.Features) != len(All) {
		t.Fatalf("report has %d features, want %d", len(rep.Features), len(All))
	}
	for i, f := range rep.Features {
		if f.Name != All[i] {
			t.Errorf("order: %d is %s, want %s", i, f.Name, All[i])
		}
		if f.State != Supported && f.Reason == "" {
			t.Errorf("%s is %s without a reason", f.Name, f.State)
		}
		if f.State == Unsupported && f.Remediation == "" && f.Name != Seccomp {
			t.Errorf("%s is unsupported without remediation", f.Name)
		}
	}
	u, _ := rep.Get(UserNamespace)
	if u.State != Unsupported || !u.Required {
		t.Errorf("user_namespace: %+v", u)
	}
	for _, n := range []string{PIDNamespace, UTSNamespace, MountNamespace, ProcfsMount, OverlayFS, NetworkNamespace} {
		if r, _ := rep.Get(n); r.State != Unknown || !strings.Contains(r.Reason, "user_namespace") {
			t.Errorf("%s: %+v", n, r)
		}
	}
	if rep.RequiredOK() {
		t.Error("RequiredOK must be false")
	}
	var ue *UnavailableError
	if !errors.As(rep.Err(), &ue) || !strings.Contains(ue.Error(), "never falls back") {
		t.Errorf("error must carry the remediation: %v", rep.Err())
	}
}

func TestRunSubsetAndRequiredFlags(t *testing.T) {
	p := NewProber("")
	p.SelfExe = "/nonexistent/ebi"
	rep := p.Run(context.Background(), []string{UserNamespace, Seccomp})
	if len(rep.Features) != 2 {
		t.Fatalf("subset: %+v", rep.Features)
	}
	if !rep.Features[0].Required || rep.Features[1].Required {
		t.Errorf("required flags: %+v", rep.Features)
	}
}

func TestOverlayProbeNeedsDataDir(t *testing.T) {
	p := NewProber("")
	// Pretend the user namespace works so the overlay probe reaches its own checks.
	p.cache = map[string]Result{UserNamespace: {State: Supported}}
	if r := p.overlay(context.Background()); r.State != Unknown || r.Reason == "" {
		t.Errorf("%+v", r)
	}
}

func TestDefaultDataDir(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/x/share")
	if got := DefaultDataDir(); got != filepath.Join("/x/share", "ebi") {
		t.Errorf("got %q", got)
	}
}

func TestRunChildRefusesDirectUse(t *testing.T) {
	t.Setenv(ProbeEnv, "")
	if RunChild("noop", nil) != 125 {
		t.Error("probe must refuse without the marker")
	}
}
